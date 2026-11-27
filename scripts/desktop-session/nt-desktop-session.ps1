#Requires -Version 7.2
[CmdletBinding()]
param(
    [Parameter(Mandatory)][ValidateSet('enroll','observe','forget')][string]$Action,
    [Parameter(Mandatory)][string]$Policy,
    [string]$Challenge,
    [string]$OutputFile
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
$provider = [Security.Cryptography.CngProvider]::MicrosoftSoftwareKeyStorageProvider
$exists = [Security.Cryptography.CngKey]::Exists($name, $provider)
if ($Action -eq 'forget') {
    if ($exists) {
        $old = [Security.Cryptography.CngKey]::Open($name,$provider)
        try { $old.Delete() } finally { $old.Dispose() }
    }
    return
}
if ($Action -eq 'observe' -and (!$Challenge -or !$exists)) { throw 'Enroll in this Windows logon and supply a fresh challenge.' }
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
            $request = Read-DesktopFile $Challenge $fields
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
            $request.format = 'nt-desktop-observation-v1'
            $request['observedAt'] = $now.UtcDateTime.ToString('o', [Globalization.CultureInfo]::InvariantCulture)
            $request['state'] = if ($running) { 'running' } else { 'not_running' }
            $payload = [Text.Encoding]::UTF8.GetBytes(($request | ConvertTo-Json -Compress))
            $signature = $rsa.SignData($payload, [Security.Cryptography.HashAlgorithmName]::SHA256, [Security.Cryptography.RSASignaturePadding]::Pkcs1)
            Publish-Result ([ordered]@{payload=[Convert]::ToBase64String($payload);signature=[Convert]::ToBase64String($signature)})
        } finally { $rsa.Dispose() }
    } finally { $key.Dispose() }
} finally { $pin.Dispose() }
