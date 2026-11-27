$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)
[Console]::InputEncoding = New-Object System.Text.UTF8Encoding($false)
$stage = 'request'
$nativeCode = 0
$mutated = $false
$manager = $null
try {
    $raw = [Console]::In.ReadToEnd()
    if ($raw.Length -gt 131072) { throw 'conflict' }
    $request = ConvertFrom-Json -InputObject $raw
    $assembly = Join-Path $env:WINDIR 'System32\inetsrv\Microsoft.Web.Administration.dll'
    if (-not (Test-Path -LiteralPath $assembly -PathType Leaf)) { throw 'unsupported' }
    Add-Type -Path $assembly
    $manager = New-Object Microsoft.Web.Administration.ServerManager
    $desired = $request.Desired
    if ($request.RequireProxy) {
        try {
            $config = $manager.GetApplicationHostConfiguration()
            $modules = $config.GetSection('system.webServer/globalModules').GetCollection()
            $names = @($modules | ForEach-Object { $_.GetAttributeValue('name') })
            $enabled = $config.GetSection('system.webServer/proxy').GetAttributeValue('enabled')
            if ($names -notcontains 'RewriteModule' -or $names -notcontains 'ApplicationRequestRouting' -or $enabled -isnot [bool] -or -not $enabled) { throw 'unsupported' }
        } catch { throw 'unsupported' }
    }

    function Binding-Information($binding) {
        $ip = $binding.ipAddress
        if ($ip.Contains(':')) { $ip = '[' + $ip + ']' }
        return ('{0}:{1}:{2}' -f $ip, $binding.port, $binding.hostname)
    }
    function Assert-Owned($definition) {
        $site = $manager.Sites[$definition.SiteName]
        $pool = $manager.ApplicationPools[$definition.PoolName]
        if ($null -eq $site -or $null -eq $pool) { throw 'conflict' }
        if ($site.Applications.Count -ne 1 -or $site.Applications['/'].VirtualDirectories.Count -ne 1) { throw 'conflict' }
        $app = $site.Applications['/']
        if ($app.ApplicationPoolName -cne $definition.PoolName -or $app.VirtualDirectories['/'].PhysicalPath -cne $definition.Spec.PhysicalPath) { throw 'conflict' }
        $runtime = $definition.Spec.ManagedRuntimeVersion
        if ($runtime -eq 'none') { $runtime = '' }
        if ($pool.ManagedRuntimeVersion -cne $runtime -or $pool.ManagedPipelineMode.ToString() -cne $definition.Spec.PipelineMode -or $pool.Enable32BitAppOnWin64 -or $pool.ProcessModel.IdentityType.ToString() -ne 'ApplicationPoolIdentity' -or $pool.ProcessModel.MaxProcesses -ne 1 -or $pool.AutoStart -or $site.ServerAutoStart) { throw 'conflict' }
        foreach ($other in $manager.Sites) {
            foreach ($application in $other.Applications) {
                if ($application.ApplicationPoolName -eq $definition.PoolName -and ($other.Name -ne $definition.SiteName -or $application.Path -ne '/')) { throw 'conflict' }
            }
        }
        if ($site.Bindings.Count -ne @($definition.Spec.Bindings).Count) { throw 'conflict' }
        foreach ($want in $definition.Spec.Bindings) {
            $matches = @($site.Bindings | Where-Object { $_.Protocol -ceq $want.protocol -and $_.BindingInformation -ceq (Binding-Information $want) })
            if ($matches.Count -ne 1) { throw 'conflict' }
            if ($want.protocol -eq 'https') {
                $b = $matches[0]
                $hash = [BitConverter]::ToString($b.CertificateHash).Replace('-', '')
                $flags = 0
                if ($want.sni) { $flags = 1 }
                if ($hash -cne $want.certificateThumbprint -or $b.CertificateStoreName -ine 'My' -or [int]$b.SslFlags -ne $flags) { throw 'conflict' }
            }
        }
    }
    function Assert-AvailableBindings {
        foreach ($site in $manager.Sites) {
            if ($site.Name -eq $desired.SiteName) { continue }
            foreach ($bound in $site.Bindings) {
                foreach ($want in $desired.Spec.Bindings) {
                    if ($bound.Protocol -ne $want.protocol -or $bound.EndPoint.Port -ne $want.port) { continue }
                    $ip = $bound.EndPoint.Address.ToString()
                    $wild = @('*', '0.0.0.0', '::')
                    if ($ip -ne $want.ipAddress -and $ip -notin $wild -and $want.ipAddress -notin $wild) { continue }
                    if ($bound.Host -eq $want.hostname -or $bound.Host -eq '' -or $want.hostname -eq '' -or ($want.protocol -eq 'https' -and (([int]$bound.SslFlags -band 1) -eq 0 -or -not $want.sni))) { throw 'conflict' }
                }
            }
        }
    }
    function Assert-Certificates {
        $store = New-Object -TypeName System.Security.Cryptography.X509Certificates.X509Store -ArgumentList @('My', 'LocalMachine')
        try {
            $store.Open([System.Security.Cryptography.X509Certificates.OpenFlags]::ReadOnly)
            foreach ($binding in $desired.Spec.Bindings) {
                if ($binding.protocol -ne 'https') { continue }
                $found = @($store.Certificates | Where-Object { $_.Thumbprint -ceq $binding.certificateThumbprint })
                if ($found.Count -ne 1 -or -not $found[0].HasPrivateKey -or $found[0].NotBefore -gt (Get-Date) -or $found[0].NotAfter -le (Get-Date)) { throw 'conflict' }
                foreach ($extension in $found[0].Extensions) {
                    if ($extension.Oid.Value -eq '2.5.29.37') {
                        $serverAuth = @($extension.EnhancedKeyUsages | Where-Object { $_.Value -in @('1.3.6.1.5.5.7.3.1', '2.5.29.37.0') })
                        if ($serverAuth.Count -eq 0) { throw 'conflict' }
                    }
                }
            }
        } finally { $store.Close() }
    }
    if ($request.Action -eq 'apply') {
        if ($null -eq $request.Previous) {
            if ($null -ne $manager.Sites[$desired.SiteName] -or $null -ne $manager.ApplicationPools[$desired.PoolName]) { throw 'conflict' }
        } else {
            Assert-Owned $request.Previous
            if ($manager.Sites[$desired.SiteName].State.ToString() -ne 'Stopped' -or $manager.ApplicationPools[$desired.PoolName].State.ToString() -ne 'Stopped') { throw 'conflict' }
        }
        $stage = 'bindings'
        Assert-AvailableBindings
        $stage = 'certificates'
        Assert-Certificates
        $stage = 'directory'
        if (-not (Test-Path -LiteralPath $desired.Spec.PhysicalPath -PathType Container)) { throw 'conflict' }
        # HTTP.sys add is exclusive. A registration belonging to an IIS or
        # non-IIS consumer must never be replaced, even for the same certificate.
        if ($null -eq $request.Previous) {
            foreach ($binding in $desired.Spec.Bindings) {
                if ($binding.protocol -ne 'https') { continue }
                $address = $binding.ipAddress
                if ($address -eq '*') { $address = '0.0.0.0' }
                if ($address.Contains(':')) { $address = '[' + $address + ']' }
                $key = 'ipport={0}:{1}' -f $address,$binding.port
                if ($binding.sni) { $key = 'hostnameport={0}:{1}' -f $binding.hostname,$binding.port }
                $netsh = Join-Path $env:WINDIR 'System32\netsh.exe'
                $stage = 'tls-registration'
                $start = New-Object System.Diagnostics.ProcessStartInfo
                $start.FileName = $netsh
                $start.UseShellExecute = $false
                $start.CreateNoWindow = $true
                $start.RedirectStandardOutput = $true
                $start.Arguments = 'http add sslcert {0} certhash={1} appid={{{2}}} certstorename=MY' -f $key,$binding.certificateThumbprint,$desired.Spec.Identity.UnitID
                $hadMutated = $mutated
                $proc = [Diagnostics.Process]::Start($start)
                $mutated = $true
                try {
                    $outputRead = $proc.StandardOutput.ReadToEndAsync()
                    if (-not $proc.WaitForExit(15000)) {
                        $proc.Kill()
                        throw 'timeout'
                    }
                    $null = $outputRead.GetAwaiter().GetResult()
                    $nativeCode = $proc.ExitCode
                    if ($nativeCode -ne 0) { $mutated = $hadMutated; throw 'conflict' }
                } finally { $proc.Dispose() }
            }
        }
        $mutated = $true
        $stage = 'pool'
        $pool = $manager.ApplicationPools[$desired.PoolName]
        if ($null -eq $pool) { $pool = $manager.ApplicationPools.Add($desired.PoolName) }
        $pool.ManagedRuntimeVersion = $desired.Spec.ManagedRuntimeVersion
        if ($pool.ManagedRuntimeVersion -eq 'none') { $pool.ManagedRuntimeVersion = '' }
        $pool.ManagedPipelineMode = [Enum]::Parse([Microsoft.Web.Administration.ManagedPipelineMode], $desired.Spec.PipelineMode)
        $pool.ProcessModel.IdentityType = [Microsoft.Web.Administration.ProcessModelIdentityType]::ApplicationPoolIdentity
        $pool.ProcessModel.MaxProcesses = 1
        $pool.Enable32BitAppOnWin64 = $false
        $pool.AutoStart = $false
        $site = $manager.Sites[$desired.SiteName]
        if ($null -eq $site) {
            $first = $desired.Spec.Bindings[0]
            $site = $manager.Sites.Add($desired.SiteName, $first.protocol, (Binding-Information $first), $desired.Spec.PhysicalPath)
            $auth = $manager.GetApplicationHostConfiguration().GetSection('system.webServer/security/authentication/anonymousAuthentication', $desired.SiteName)
            $auth.SetAttributeValue('userName', '')
        }
        $site.ServerAutoStart = $false
        $site.Applications['/'].ApplicationPoolName = $desired.PoolName
        $site.Applications['/'].VirtualDirectories['/'].PhysicalPath = $desired.Spec.PhysicalPath
        if (-not $request.PreserveBindings) {
            # On a new site the first binding was just added above. Keep that
            # element so IIS never removes its registration during this commit.
            if ($null -ne $request.Previous) { $site.Bindings.Clear() }
            foreach ($binding in $desired.Spec.Bindings) {
                $info = Binding-Information $binding
                $entry = @($site.Bindings | Where-Object { $_.Protocol -eq $binding.protocol -and $_.BindingInformation -eq $info }) | Select-Object -First 1
                if ($null -eq $entry) { $entry = $site.Bindings.Add($info, $binding.protocol) }
                if ($binding.sni) { $entry.SslFlags = [Microsoft.Web.Administration.SslFlags]::Sni }
            }
        }
        $stage = 'commit'
        $manager.CommitChanges()
        $manager.Dispose()
        $manager = New-Object Microsoft.Web.Administration.ServerManager
        $stage = 'ownership'
        Assert-Owned $desired
    } else {
        $stage = 'ownership'
        Assert-Owned $desired
        if ($request.Action -eq 'start') {
            Assert-AvailableBindings
            Assert-Certificates
            $mutated = $true
            if ($manager.ApplicationPools[$desired.PoolName].State.ToString() -ne 'Started') { $null = $manager.ApplicationPools[$desired.PoolName].Start() }
            if ($manager.Sites[$desired.SiteName].State.ToString() -ne 'Started') { $null = $manager.Sites[$desired.SiteName].Start() }
        } elseif ($request.Action -eq 'stop') {
            $mutated = $true
            if ($manager.Sites[$desired.SiteName].State.ToString() -ne 'Stopped') { $null = $manager.Sites[$desired.SiteName].Stop() }
            if ($manager.ApplicationPools[$desired.PoolName].State.ToString() -ne 'Stopped') { $null = $manager.ApplicationPools[$desired.PoolName].Stop() }
        } elseif ($request.Action -ne 'inspect') { throw 'conflict' }
        if ($mutated) {
            $state = if ($request.Action -eq 'start') { 'Started' } else { 'Stopped' }
            $until = [DateTime]::UtcNow.AddSeconds(20)
            while ($manager.Sites[$desired.SiteName].State.ToString() -ne $state -or $manager.ApplicationPools[$desired.PoolName].State.ToString() -ne $state) {
                if ([DateTime]::UtcNow -ge $until) { throw 'timeout' }
                Start-Sleep -Milliseconds 150
            }
        }
    }
    # Authentication observations contain no configured account names or passwords.
    $anonymousIdentity = 'unavailable'
    try {
        $anonymous = $manager.GetWebConfiguration($desired.SiteName).GetSection('system.webServer/security/authentication/anonymousAuthentication')
        $anonymousIdentity = 'disabled'
        if ([bool]$anonymous.GetAttributeValue('enabled')) {
            $anonymousIdentity = 'configured-account'
            if ([string]$anonymous.GetAttributeValue('userName') -eq '') { $anonymousIdentity = 'application-pool' }
        }
    } catch { $anonymousIdentity = 'unavailable' }
    $virtualDirectory = $manager.Sites[$desired.SiteName].Applications['/'].VirtualDirectories['/']
    $result = @{
        anonymousIdentity = $anonymousIdentity
        usesVirtualDirectoryCredentials = ($virtualDirectory.UserName -ne '' -or $virtualDirectory.Password -ne '')
        sha256 = $desired.SHA256
        siteState = $manager.Sites[$desired.SiteName].State.ToString()
        poolState = $manager.ApplicationPools[$desired.PoolName].State.ToString()
        physicalPath = $manager.Sites[$desired.SiteName].Applications['/'].VirtualDirectories['/'].PhysicalPath
    }
    @{ result = $result; error = ''; mutated = $mutated } | ConvertTo-Json -Depth 6 -Compress
} catch {
    $code = 'conflict'
    if ($_.Exception.Message -eq 'unsupported') { $code = 'unsupported' }
    @{ result = $null; error = $code; stage = $stage; nativeCode = $nativeCode; mutated = $mutated } | ConvertTo-Json -Compress
} finally {
    if ($null -ne $manager) { $manager.Dispose() }
}
