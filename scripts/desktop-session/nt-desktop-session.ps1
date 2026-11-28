#Requires -Version 7.2
[CmdletBinding()]
param(
    [Parameter(Mandatory)][ValidateSet('enroll','observe','launch','enable_login','forget')][string]$Action,
    [Parameter(Mandatory)][string]$Policy,
    [string]$Challenge,
    [string]$OutputFile,
    [uri]$Server,
    [string]$CAFile
)
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
if (!$IsWindows) { throw 'Desktop observation requires Windows.' }
if (!(('NextTerminal.DesktopSession.DesktopProcess' -as [type]))) {
    Add-Type -Path (Join-Path $PSScriptRoot 'DesktopProcess.cs')
}

function Read-DesktopFile([string]$Path, [string[]]$Fields) {
    $local = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Path)
    if ($local -notmatch '^[a-z]:\\' -or [IO.DriveInfo]::new([IO.Path]::GetPathRoot($local)).DriveType -ne 'Fixed') {
        throw 'Save the configuration and challenge on a fixed local drive.'
    }
    $item = Get-Item -LiteralPath $local
    if ($item.PSIsContainer -or $item.Attributes.HasFlag([IO.FileAttributes]::ReparsePoint)) { throw 'Expected a local JSON file.' }
    $stream = [IO.File]::Open($item.FullName, 'Open', 'Read', 'Read')
    try {
        if ($stream.Length -gt 16384) { throw 'JSON document is too large.' }
        $doc = [Text.Json.JsonDocument]::Parse($stream)
        try {
            $result = [ordered]@{}
            foreach ($field in $doc.RootElement.EnumerateObject()) {
                if ($field.Name -cnotin $Fields -or $result.Contains($field.Name)) { throw 'Unexpected or repeated field.' }
                if ($field.Name -ceq 'sessionId') { $result[$field.Name] = $field.Value.GetInt32() }
                else { $result[$field.Name] = $field.Value.GetString() }
            }
            if ($result.Count -ne $Fields.Count) { throw 'Required field missing.' }
            return $result
        } finally { $doc.Dispose() }
    } finally { $stream.Dispose() }
}

function Get-Digest([byte[]]$Bytes) {
    [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData($Bytes)).ToLowerInvariant()
}

function Publish-Result($Result) {
    $json = $Result | ConvertTo-Json -Compress
    if (!$OutputFile) { return $json }
    $out = [IO.File]::Open($ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($OutputFile), 'CreateNew', 'Write', 'None')
    try {
        $bytes = [Text.Encoding]::UTF8.GetBytes($json)
        $out.Write($bytes, 0, $bytes.Length)
        $out.Flush()
    } finally { $out.Dispose() }
}

function New-DesktopProof($Request, [string]$State, $SigningKey) {
    $message = [ordered]@{}
    foreach ($field in $Request.Keys) { $message[$field] = $Request[$field] }
    $message.format = 'nt-desktop-observation-v1'
    $message['observedAt'] = [DateTime]::UtcNow.ToString('o', [Globalization.CultureInfo]::InvariantCulture)
    $message['state'] = $State
    $payload = [Text.Encoding]::UTF8.GetBytes(($message | ConvertTo-Json -Compress))
    $signature = $SigningKey.SignData($payload,[Security.Cryptography.HashAlgorithmName]::SHA256,[Security.Cryptography.RSASignaturePadding]::Pkcs1)
    return [ordered]@{payload=[Convert]::ToBase64String($payload);signature=[Convert]::ToBase64String($signature)}
}

function Set-DesktopResult([string]$Path,[string]$State) {
    $tmp = "$Path.$([Guid]::NewGuid().ToString('N')).tmp"
    try {
        [IO.File]::WriteAllText($tmp,$State)
        [IO.File]::Move($tmp,$Path,$true)
    } finally { if ([IO.File]::Exists($tmp)) { [IO.File]::Delete($tmp) } }
}

function Get-DesktopGrant([uri]$Endpoint,[string]$Origin,$Proof) {
    $json = $Proof | ConvertTo-Json -Compress
    if (!$CAFile) {
        return Invoke-RestMethod -Uri $Endpoint -Method Post -ContentType 'application/json' -Headers @{Origin=$Origin} -Body $json -MaximumRedirection 0 -TimeoutSec 10
    }
    # Trust an independently supplied private CA for this HTTPS request. Native
    # hostname, chain and expiry checks still apply. The OS trust store is untouched.
    $ca = [Security.Cryptography.X509Certificates.X509Certificate2]::new((Resolve-Path -LiteralPath $CAFile).Path)
    $handler = [Net.Http.SocketsHttpHandler]::new()
    $client = [Net.Http.HttpClient]::new($handler)
    try {
        $chain = [Security.Cryptography.X509Certificates.X509ChainPolicy]::new()
        $chain.TrustMode = [Security.Cryptography.X509Certificates.X509ChainTrustMode]::CustomRootTrust
        [void]$chain.CustomTrustStore.Add($ca)
        $handler.SslOptions.CertificateChainPolicy = $chain
        $handler.AllowAutoRedirect = $false
        $client.Timeout = [TimeSpan]::FromSeconds(10)
        $client.DefaultRequestHeaders.Add('Origin',$Origin)
        $body = [Net.Http.StringContent]::new($json,[Text.Encoding]::UTF8,'application/json')
        try {
            $response=$client.PostAsync($Endpoint,$body).GetAwaiter().GetResult()
            try {
                [void]$response.EnsureSuccessStatusCode()
                return $response.Content.ReadAsStringAsync().GetAwaiter().GetResult() | ConvertFrom-Json
            } finally { $response.Dispose() }
        } finally { $body.Dispose() }
    } finally { $client.Dispose();$ca.Dispose() }
}

$bindingFields = @('projectId','planId','assetId','snapshotSha256','executableSha256')
$config = Read-DesktopFile $Policy ($bindingFields + 'executablePath')
foreach ($id in @('projectId','planId','assetId')) {
    if ($config[$id] -cnotmatch '^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$') { throw "Invalid $id." }
}
foreach ($digest in @('snapshotSha256','executableSha256')) {
    if ($config[$digest] -cnotmatch '^[a-f0-9]{64}$') { throw "Invalid $digest." }
}
$exe = $config.executablePath
if ($exe -notmatch '^[a-z]:\\[^:*?"<>|\x00-\x1F]+\.exe$' -or $exe -cne [IO.Path]::GetFullPath($exe) -or
    [IO.DriveInfo]::new([IO.Path]::GetPathRoot($exe)).DriveType -ne 'Fixed') {
    throw 'Choose an absolute executable path on a fixed local drive.'
}
$sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$session = [Diagnostics.Process]::GetCurrentProcess().SessionId
$logon = [NextTerminal.DesktopSession.DesktopProcess]::CheckSession($session, $sid)
$identity = @('nt-desktop-v1', $sid, $session, $logon, $config.projectId, $config.planId, $config.assetId,
              $config.snapshotSha256, $config.executableSha256, $exe) -join '|'
$name = 'NextTerminal.Desktop.' + (Get-Digest ([Text.Encoding]::UTF8.GetBytes($identity)))
$stateDir = Join-Path ([Environment]::GetFolderPath('LocalApplicationData')) 'NextTerminalDesktop'
$stateFile = Join-Path $stateDir ($name + '.state')
$provider = [Security.Cryptography.CngProvider]::MicrosoftSoftwareKeyStorageProvider
$exists = [Security.Cryptography.CngKey]::Exists($name, $provider)
if ($Action -eq 'forget') {
    if ([IO.Directory]::Exists($stateDir) -and ![IO.File]::GetAttributes($stateDir).HasFlag([IO.FileAttributes]::ReparsePoint)) {
        foreach ($suffix in '','.launch.lock','.enable_login.lock') {
            $owned = $stateFile + $suffix
            if ([IO.File]::Exists($owned)) { [IO.File]::Delete($owned) }
        }
    }
    if ($exists) {
        $old = [Security.Cryptography.CngKey]::Open($name,$provider)
        try { $old.Delete() } finally { $old.Dispose() }
    }
    return
}
$execute = $Action -in 'launch','enable_login'
if (($Action -eq 'observe' -or $execute) -and (!$Challenge -or !$exists)) { throw 'Enroll in this Windows logon and supply a fresh challenge.' }
if ($execute) {
    if (!$Server -or !$Server.IsAbsoluteUri -or $Server.Scheme -cne 'https' -or $Server.AbsolutePath -ne '/' -or $Server.UserInfo -or $Server.Query -or $Server.Fragment) {
        throw 'Supply the independently verified HTTPS origin of your release center.'
    }
    $principal = [Security.Principal.WindowsPrincipal]::new([Security.Principal.WindowsIdentity]::GetCurrent())
    if ($principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) { throw 'Run desktop actions in the ordinary signed-in user session.' }
    if (!$OutputFile -or (Test-Path -LiteralPath $OutputFile)) { throw 'Choose a new output file for this action.' }
}
if ($Action -eq 'enroll' -and $Challenge) { throw 'Enrollment does not take a challenge.' }
$image = [IO.FileInfo]::new($exe)
if (!$image.Exists -or $image.Attributes.HasFlag([IO.FileAttributes]::ReparsePoint)) { throw 'Approved executable is missing or linked.' }
$dir = $image.Directory
while ($null -ne $dir) {
    if ($dir.Attributes.HasFlag([IO.FileAttributes]::ReparsePoint)) { throw 'Linked executable directories are not supported.' }
    $dir = $dir.Parent
}
$pin = [IO.File]::Open($exe, 'Open', 'Read', 'Read')
try {
    $sha = [Security.Cryptography.SHA256]::Create()
    try { $digest = [Convert]::ToHexString($sha.ComputeHash($pin)).ToLowerInvariant() } finally { $sha.Dispose() }
    if ($digest -cne $config.executableSha256) { throw 'Executable differs from the locally approved file digest.' }
    if ($exists) { $key = [Security.Cryptography.CngKey]::Open($name, $provider) }
    else {
        $options = [Security.Cryptography.CngKeyCreationParameters]::new()
        $options.ExportPolicy = [Security.Cryptography.CngExportPolicies]::None
        $options.KeyUsage = [Security.Cryptography.CngKeyUsages]::Signing
        $options.Provider = $provider
        $options.Parameters.Add([Security.Cryptography.CngProperty]::new('Length', [BitConverter]::GetBytes([int]3072), 0))
        $key = [Security.Cryptography.CngKey]::Create([Security.Cryptography.CngAlgorithm]::Rsa, $name, $options)
    }
    try {
        if ($key.IsMachineKey -or $key.ExportPolicy -ne 'None' -or $key.KeyUsage -ne 'Signing' -or $key.KeySize -ne 3072) { throw 'Unexpected local signing key policy.' }
        $rsa = [Security.Cryptography.RSACng]::new($key)
        try {
            $public = $rsa.ExportSubjectPublicKeyInfo()
            $fingerprint = Get-Digest $public
            if ($Action -eq 'enroll') {
                [Console]::Error.WriteLine("Desktop public key SHA-256: $fingerprint")
                Publish-Result ([ordered]@{sid=$sid;sessionId=$session;executableSha256=$digest;publicKey=[Convert]::ToBase64String($public);keySha256=$fingerprint})
                return
            }
            $fields = @('format','challengeId','nonce','sid','sessionId','keySha256','issuedAt','expiresAt') + $bindingFields
            if ($execute) { $fields += 'operation' }
            $request = Read-DesktopFile $Challenge $fields
            if ($execute -and $request.operation -cne $Action) { throw 'Challenge authorizes a different operation.' }
            if ($request.format -cne 'nt-desktop-challenge-v1' -or $request.challengeId -cnotmatch '^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$' -or
                $request.nonce -cnotmatch '^[a-f0-9]{64}$' -or $request.sid -cne $sid -or $request.sessionId -ne $session -or $request.keySha256 -cne $fingerprint) {
                throw 'Challenge does not match this enrolled desktop session.'
            }
            foreach ($field in $bindingFields) {
                if ($request[$field] -cne $config[$field]) { throw "Challenge differs from the approved $field." }
            }
            foreach ($field in @('issuedAt','expiresAt')) {
                if ($request[$field] -cnotmatch '^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d{1,9})?Z$') { throw "Expected UTC $field." }
            }
            $start = [DateTimeOffset]::Parse($request.issuedAt, [Globalization.CultureInfo]::InvariantCulture)
            $end = [DateTimeOffset]::Parse($request.expiresAt, [Globalization.CultureInfo]::InvariantCulture)
            $now = [DateTimeOffset]::UtcNow
            if ($now -lt $start -or $now -ge $end -or ($end-$start).TotalMinutes -gt 10) { throw 'Challenge is outside its observation window.' }
            $running = [NextTerminal.DesktopSession.DesktopProcess]::IsRunning($exe, $pin.SafeFileHandle, $sid, $session)
            if ([NextTerminal.DesktopSession.DesktopProcess]::CheckSession($session, $sid) -cne $logon) { throw 'The desktop logon changed.' }
            $now = [DateTimeOffset]::UtcNow
            if ($now -lt $start -or $now -ge $end) { throw 'Challenge expired during observation.' }
            if (!$execute) {
                $state = if ($running) { 'running' } else { 'not_running' }
                if (!$running -and [IO.File]::Exists($stateFile) -and (Get-Item -LiteralPath $stateFile).Length -le 16 -and
                    ![IO.File]::GetAttributes($stateFile).HasFlag([IO.FileAttributes]::ReparsePoint)) {
                    $last = [IO.File]::ReadAllText($stateFile)
                    if ($last -cin 'exited','failed') { $state = $last }
                }
                Publish-Result (New-DesktopProof $request $state $rsa)
                return
            }
            $origin = $Server.GetLeftPart([UriPartial]::Authority)
            $endpoint = "$origin/api/projects/$($config.projectId)/plans/$($config.planId)/desktop-session/claim"
            $proof = New-DesktopProof $request 'claim' $rsa
            $claim = Get-DesktopGrant $endpoint $origin $proof
            foreach ($field in @('operation','challengeId','nonce','assetId','planId','projectId','snapshotSha256','executableSha256','sid','sessionId','keySha256','format')) {
                if ($claim.$field -cne $request[$field]) { throw 'Server confirmation differs from the requested desktop action.' }
            }
            if ([DateTimeOffset]::UtcNow -ge $end -or [NextTerminal.DesktopSession.DesktopProcess]::CheckSession($session,$sid) -cne $logon) { throw 'Grant expired or Windows logon changed.' }
            $child = $null
            $lock = $null
            $dirs = $null
            $launchPin = $null
            try {
                $folder = [IO.Directory]::CreateDirectory($stateDir)
                if ($folder.Attributes.HasFlag([IO.FileAttributes]::ReparsePoint)) { throw 'Linked desktop state directory.' }
                $lock = [IO.File]::Open($stateFile+'.'+$Action+'.lock','OpenOrCreate','ReadWrite','None')
                $dirs = [NextTerminal.DesktopSession.DesktopProcess]::PinImageDirectory($exe)
                $launchPin = [IO.File]::Open($exe,'Open','Read','Read')
                if ([IO.File]::GetAttributes($exe).HasFlag([IO.FileAttributes]::ReparsePoint) -or
                    [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData($launchPin)).ToLowerInvariant() -cne $digest) { throw 'Executable changed before launch.' }
                if ([DateTimeOffset]::UtcNow -ge $end -or [NextTerminal.DesktopSession.DesktopProcess]::CheckSession($session,$sid) -cne $logon) { throw 'Grant expired or Windows logon changed during file verification.' }
                if ($Action -eq 'enable_login') {
                    Import-Module (Join-Path $PSScriptRoot 'DesktopLogin.psm1') -Force
                    Enable-DesktopLogin -PolicyPath (Resolve-Path -LiteralPath $Policy).Path -ExecutablePath $exe -ExecutableSHA256 $digest -UserSid $sid | Out-Null
                    $state = 'waiting_login'
                } elseif ([NextTerminal.DesktopSession.DesktopProcess]::IsRunning($exe,$pin.SafeFileHandle,$sid,$session)) {
                    $state = 'running'
                } else {
                    $info = [Diagnostics.ProcessStartInfo]::new($exe)
                    $info.UseShellExecute = $false
                    $info.WorkingDirectory = $image.DirectoryName
                    $child = [Diagnostics.Process]::Start($info)
                    if ($child.WaitForExit(500)) { $state = $child.ExitCode -eq 0 ? 'exited' : 'failed' }
                    elseif ([NextTerminal.DesktopSession.DesktopProcess]::IsRunning($exe,$pin.SafeFileHandle,$sid,$session)) { $state = 'running' }
                    elseif ($child.HasExited) { $state = $child.ExitCode -eq 0 ? 'exited' : 'failed' }
                    else { $state = 'failed' }
                    Set-DesktopResult $stateFile $state
                }
            } catch {
                $state = 'failed'
                if ($Action -eq 'launch' -and !$lock -and [NextTerminal.DesktopSession.DesktopProcess]::IsRunning($exe,$pin.SafeFileHandle,$sid,$session)) { $state='running' }
                [Console]::Error.WriteLine($_.Exception.Message)
            }
            finally {
                if ($null -ne $launchPin) { $launchPin.Dispose() }
                if ($null -ne $dirs) { $dirs.Dispose() }
            }
            try {
                Publish-Result (New-DesktopProof $request $state $rsa)
                if ($child -and $state -eq 'running') {
                    $child.WaitForExit()
                    Set-DesktopResult $stateFile ($child.ExitCode -eq 0 ? 'exited' : 'failed')
                }
            } finally {
                if ($null -ne $child) { $child.Dispose() }
                if ($null -ne $lock) { $lock.Dispose() }
            }
        } finally { $rsa.Dispose() }
    } finally { $key.Dispose() }
} finally { $pin.Dispose() }
