#Requires -Version 7.2
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

function Get-InstallerStore([string]$Scope) {
    if (!$IsWindows) { throw 'Windows is required.' }
    $identity = [Security.Principal.WindowsIdentity]::GetCurrent()
    $principal = [Security.Principal.WindowsPrincipal]::new($identity)
    $admin = $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
    if (($Scope -eq 'machine') -ne $admin) { throw 'Machine scope requires an elevated token. User scope requires the intended non-elevated account.' }
    $folder = if ($admin) { [Environment]::GetFolderPath('ProgramFiles') } else { [Environment]::GetFolderPath('LocalApplicationData') }
    $root = [IO.Path]::Combine($folder,'NextTerminalInstaller')
    $parent = [IO.DirectoryInfo]::new($folder)
    while ($null -ne $parent) {
        if (!$parent.Exists -or ($parent.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw 'Unsafe policy parent.' }
        $parent = $parent.Parent
    }
    $allowed = @('S-1-5-18','S-1-5-32-544')
    if (!$admin) { $allowed += $identity.User.Value }
    return @{root=$root; allowed=$allowed; owner=($admin ? 'S-1-5-32-544' : $identity.User.Value)}
}

function Open-InstallerDirectory($Store, [string]$Path) {
    $dir = [IO.DirectoryInfo]::new($Path)
    if (!$dir.Exists) {
        $acl = [Security.AccessControl.DirectorySecurity]::new()
        $acl.SetAccessRuleProtection($true,$false)
        $acl.SetOwner([Security.Principal.SecurityIdentifier]::new($Store.owner))
        foreach ($id in $Store.allowed) {
            $sid = [Security.Principal.SecurityIdentifier]::new($id)
            $rule = [Security.AccessControl.FileSystemAccessRule]::new($sid,'FullControl','ContainerInherit, ObjectInherit','None','Allow')
            $acl.AddAccessRule($rule)
        }
        [IO.FileSystemAclExtensions]::Create($dir,$acl)
        $dir.Refresh()
    }
    Assert-InstallerAccess $Store $dir.FullName
    return $dir.FullName
}

function Assert-InstallerAccess($Store, [string]$Path) {
    $item = Get-Item -LiteralPath $Path -Force
    if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'Linked installer storage is refused.' }
    $acl = Get-Acl -LiteralPath $Path
    $sidType = [Security.Principal.SecurityIdentifier]
    if ($acl.GetOwner($sidType).Value -notin $Store.allowed) { throw 'Installer storage has an untrusted owner.' }
    $rules = $acl.GetAccessRules($true,$true,$sidType)
    if (!$rules.Count) { throw 'Installer storage lacks a private access list.' }
    foreach ($rule in $rules) {
        if ($rule.AccessControlType -eq 'Allow' -and $rule.IdentityReference.Value -notin $Store.allowed) { throw 'Installer storage has an untrusted access rule.' }
    }
}

function Assert-InstallerKeyAbsent($Base, [string]$Product) {
    # A null OpenSubKey alone is insufficient evidence for a manual removal.
    # Confirm that a readable ancestor no longer lists the next path component.
    $parent = $Base
    try {
        foreach ($name in @('SOFTWARE','Microsoft','Windows','CurrentVersion','Uninstall',$Product)) {
            if ($parent.GetSubKeyNames() -notcontains $name) { return }
            $child = $parent.OpenSubKey($name,$false)
            if ($null -eq $child) { throw 'Uninstall registration could not be read. Retry detection.' }
            if ($parent -ne $Base) { $parent.Dispose() }
            $parent = $child
        }
        throw 'Uninstall registration is present. Retry detection.'
    } finally {
        if ($parent -ne $Base) { $parent.Dispose() }
    }
}

function Get-InstallerDetection($Policy) {
    $hive = $Policy.scope -eq 'machine' ? 'LocalMachine' : 'CurrentUser'
    $base = [Microsoft.Win32.RegistryKey]::OpenBaseKey($hive,$Policy.registryView)
    try {
        $product = $Policy.uninstallKey
        $registeredMsi = $false
        if ($Policy.member.EndsWith('.msi',[StringComparison]::OrdinalIgnoreCase)) {
            $installer = New-Object -ComObject WindowsInstaller.Installer
            try {
                $list = $installer.RelatedProducts($Policy.upgradeCode)
                try {
                    if ($list.Count -gt 1) { throw 'Multiple related MSI products require local reconciliation.' }
                    if ($list.Count -eq 1) { $registeredMsi = $true; $product = [string]$list.Item(0) }
                } finally { [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($list) }
            } finally { [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($installer) }
            if ($product -ne $Policy.uninstallKey -and
                (!$Policy.Contains('previousProductCodes') -or $product -notin $Policy.previousProductCodes)) { throw 'An unapproved related MSI is installed.' }
        }
        $key = $base.OpenSubKey(('SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\' + $product),$false)
        if ($registeredMsi -and $null -eq $key) { throw 'Related MSI is outside the approved registry scope or view.' }
        if ($null -eq $key) {
            if ($Policy.member -like '*.exe' -and $Policy.Contains('manualOnly') -and $Policy.manualOnly -and 'uninstall' -in $Policy.actions) {
                Assert-InstallerKeyAbsent $base $product
            }
            return $null
        }
        try {
            if ([string]$key.GetValue('Publisher') -cne $Policy.publisher) { throw 'Detected software belongs to another publisher.' }
            $version = Get-InstallerVersion ([string]$key.GetValue('DisplayVersion'))
            if ($product -ne $Policy.uninstallKey -and $version -eq (Get-InstallerVersion $Policy.version)) { throw 'Expected MSI ProductCode differs at the same version.' }
            return $version
        } finally { $key.Dispose() }
    } finally { $base.Dispose() }
}

function Get-InstallerBoot {
    $os = Get-CimInstance -ClassName Win32_OperatingSystem -Property LastBootUpTime
    if (!$os.LastBootUpTime) { throw 'Boot identity unavailable.' }
    return $os.LastBootUpTime.ToUniversalTime().Ticks.ToString()
}

function Save-InstallerJournal([string]$Path, $Journal) {
    $Journal.updatedAt = [DateTimeOffset]::UtcNow.ToString('o')
    $bytes = [Text.Encoding]::UTF8.GetBytes(($Journal | ConvertTo-Json -Compress))
    $tmp = $Path + '.' + [Guid]::NewGuid().ToString('N') + '.tmp'
    try {
        $file = [IO.FileStream]::new($tmp,'CreateNew','Write','None',4096,'WriteThrough')
        try { $file.Write($bytes,0,$bytes.Length); $file.Flush($true) } finally { $file.Dispose() }
        [IO.File]::Move($tmp,$Path,$true)
    } finally { if ([IO.File]::Exists($tmp)) { [IO.File]::Delete($tmp) } }
}

function Copy-InstallerMember([string]$Archive, [string]$Destination, $Policy, $Definition) {
    $inputFile = [IO.File]::Open((Get-Item -LiteralPath $Archive).FullName,'Open','Read','Read')
    try {
        if (!$inputFile.Length -or $inputFile.Length -gt 32MB -or
            [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData($inputFile)) -ne $Definition.artifactSha256) { throw 'Frozen artifact mismatch.' }
        $inputFile.Position = 0
        $zip = [IO.Compression.ZipArchive]::new($inputFile,'Read',$true)
        try {
            if ($zip.Entries.Count -ne 1) { throw 'Expected a ZIP containing only the locally approved installer.' }
            $entry = $zip.Entries[0]
            if ($entry.FullName -cne $Policy.member -or !$entry.Length -or $entry.Length -gt 128MB) { throw 'Unexpected installer entry.' }
            $source = $entry.Open()
            try {
                $dest = [IO.File]::Open($Destination,'CreateNew','ReadWrite','None')
                try {
                    $buffer = [byte[]]::new(65536)
                    while (($n = $source.Read($buffer,0,$buffer.Length)) -gt 0) {
                        if ($dest.Length + $n -gt $entry.Length) { throw 'Installer exceeds declared size.' }
                        $dest.Write($buffer,0,$n)
                    }
                    $dest.Position = 0
                    if ($dest.Length -ne $entry.Length -or [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData($dest)) -ne $Policy.memberSha256) { throw 'Locally approved package digest mismatch.' }
                } finally { $dest.Dispose() }
            } finally { $source.Dispose() }
        } finally { $zip.Dispose() }
    } finally { $inputFile.Dispose() }
}

function Get-MsiProperty($DB,[string]$Property) {
    $q = [char]96
    $view = $DB.OpenView("SELECT "+$q+"Value"+$q+" FROM "+$q+"Property"+$q+" WHERE "+$q+"Property"+$q+" = '"+$Property+"'")
    try {
        [void]$view.Execute()
        $record = $view.Fetch()
        if ($null -eq $record) { throw 'MSI identity property missing.' }
        try { return $record.StringData(1) } finally { [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($record) }
    } finally { [void]$view.Close(); [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($view) }
}

function Assert-InstallerSignature([string]$File, $Policy) {
    if ($Policy.Contains('signerThumbprint')) {
        $signature = Get-AuthenticodeSignature -LiteralPath $File
        if ($signature.Status -ne 'Valid' -or $signature.SignerCertificate.Thumbprint -ne $Policy.signerThumbprint) { throw 'Publisher signature is invalid.' }
    }
}

function New-InstallerProcess([string]$File, [string]$Action, $Policy) {
    if ($Policy.Contains('manualOnly') -and $Policy.manualOnly -eq $true) { throw 'This policy requires an operator at the Windows desktop.' }
    Assert-InstallerSignature $File $Policy
    $info = [Diagnostics.ProcessStartInfo]::new()
    $info.UseShellExecute = $false
    $info.CreateNoWindow = $true
    $info.WorkingDirectory = [IO.Path]::GetDirectoryName($File)
    if ($Policy.member.EndsWith('.msi',[StringComparison]::OrdinalIgnoreCase)) {
        $installer = New-Object -ComObject WindowsInstaller.Installer
        try {
            $db = $installer.OpenDatabase($File,0)
            try {
                foreach ($field in @{ProductCode='uninstallKey'; UpgradeCode='upgradeCode'; Manufacturer='publisher'}.GetEnumerator()) {
                    $actual = Get-MsiProperty $db $field.Key
                    if (($field.Key -eq 'Manufacturer' -and $actual -cne $Policy[$field.Value]) -or $actual -ne $Policy[$field.Value]) {
                        throw "MSI $($field.Key) differs from local software authorization."
                    }
                }
                if ((Get-InstallerVersion (Get-MsiProperty $db 'ProductVersion')) -ne (Get-InstallerVersion $Policy.version)) { throw 'MSI version differs from local software authorization.' }
                # Major upgrades can name other product families in the Upgrade
                # table. Only this locally enrolled family may be affected.
                $q = [char]96
                $tables = $db.OpenView("SELECT "+$q+"Name"+$q+" FROM "+$q+"_Tables"+$q+" WHERE "+$q+"Name"+$q+" = 'Upgrade'")
                try {
                    [void]$tables.Execute()
                    $table = $tables.Fetch()
                    if ($null -ne $table) {
                        [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($table)
                        $rows = $db.OpenView("SELECT "+$q+"UpgradeCode"+$q+" FROM "+$q+"Upgrade"+$q)
                        try {
                            [void]$rows.Execute()
                            while ($row = $rows.Fetch()) {
                                try { if ($row.StringData(1) -ne $Policy.upgradeCode) { throw 'MSI targets a different product family.' } }
                                finally { [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($row) }
                            }
                        } finally { [void]$rows.Close(); [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($rows) }
                    }
                } finally { [void]$tables.Close(); [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($tables) }
            } finally { [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($db) }
        } finally { [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($installer) }
        $system = [Environment]::GetFolderPath('System')
        $info.FileName = [IO.Path]::Combine($system,'msiexec.exe')
        $verb = switch ($Action) { repair { '/fa' } uninstall { '/x' } default { '/i' } }
        $target = $Action -eq 'uninstall' ? $Policy.uninstallKey : $File
        $arguments = @($verb,$target,'/qn','/norestart','REBOOT=ReallySuppress')
        if ($Action -ne 'uninstall') {
            $arguments += $Policy.scope -eq 'machine' ? @('ALLUSERS=1') : @('ALLUSERS=2','MSIINSTALLPERUSER=1')
        }
    } else {
        $info.FileName = $File
        $arguments = $Policy.arguments[$Action]
    }
    foreach ($argument in $arguments) { $info.ArgumentList.Add($argument) }
    return $info
}

function Request-InstallerMaintenanceReboot {
    $start = [Diagnostics.ProcessStartInfo]::new()
    $start.FileName = [IO.Path]::Combine([Environment]::GetFolderPath('System'),'shutdown.exe')
    $start.UseShellExecute = $false
    $start.CreateNoWindow = $true
    # A positive shutdown timeout implies forced application closure on Windows.
    foreach ($arg in '/r','/t','0','/d','p:4:1') { $start.ArgumentList.Add($arg) }
    $process = [Diagnostics.Process]::Start($start)
    try {
        $process.WaitForExit()
        if ($process.ExitCode -ne 0) { throw 'Windows declined the maintenance reboot request.' }
    } finally { $process.Dispose() }
}

Export-ModuleMember -Function Get-InstallerStore, Open-InstallerDirectory, Assert-InstallerAccess, Get-InstallerDetection, Get-InstallerBoot, Save-InstallerJournal, Copy-InstallerMember, Assert-InstallerSignature, New-InstallerProcess, Request-InstallerMaintenanceReboot
