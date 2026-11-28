#Requires -Version 7.2
# Run from the signed-in Windows desktop. Uses two local, harmless loopback test processes.
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$tool = Join-Path $PSScriptRoot 'nt-desktop-session.ps1'
# Packaged Windows hosts can redirect LocalAppData when an installed application is opened.
$root = Join-Path ([Environment]::GetFolderPath('LocalApplicationData')) ('nt-desktop-test-' + [Guid]::NewGuid().ToString('N'))
$other = Join-Path $root 'other'
[IO.Directory]::CreateDirectory($other) | Out-Null
$exeName = 'ntd' + [Guid]::NewGuid().ToString('N').Substring(0,8) + '.exe'
$exe = Join-Path $root $exeName
$decoy = Join-Path $other $exeName
$policyFile = Join-Path $root 'policy.json'
$challengeFile = Join-Path $root 'challenge.json'
$enrollFile = Join-Path $root 'enroll.json'
$example = $null
$otherExample = $null
$verifier = [Security.Cryptography.RSA]::Create()

function Write-Document($Path, $Value) {
    [IO.File]::WriteAllText($Path, ($Value | ConvertTo-Json -Compress))
}
function Confirm-State([string]$Expected) {
    $request.challengeId = [Guid]::NewGuid().ToString()
    $request.nonce = [Convert]::ToHexString([Security.Cryptography.RandomNumberGenerator]::GetBytes(32)).ToLowerInvariant()
    Write-Document $challengeFile $request
    $response = & $tool -Action observe -Policy $policyFile -Challenge $challengeFile | ConvertFrom-Json
    $payload = [Convert]::FromBase64String($response.payload)
    $sig = [Convert]::FromBase64String($response.signature)
    $ok = $verifier.VerifyData($payload,$sig,[Security.Cryptography.HashAlgorithmName]::SHA256,[Security.Cryptography.RSASignaturePadding]::Pkcs1)
    $claim = [Text.Encoding]::UTF8.GetString($payload) | ConvertFrom-Json
    if (!$ok -or $claim.state -cne $Expected -or $claim.sid -cne $request.sid -or
        $claim.challengeId -cne $request.challengeId -or $claim.format -cne 'nt-desktop-observation-v1') { throw 'Incorrect signed observation.' }
    $payload[0] = $payload[0] -bxor 1
    if ($verifier.VerifyData($payload,$sig,[Security.Cryptography.HashAlgorithmName]::SHA256,[Security.Cryptography.RSASignaturePadding]::Pkcs1)) {
        throw 'Changed payload passed verification.'
    }
}
function Confirm-Rejection([string]$Field, $Value) {
    $bad = $request.Clone()
    $bad[$Field] = $Value
    Write-Document $challengeFile $bad
    try { & $tool -Action observe -Policy $policyFile -Challenge $challengeFile | Out-Null }
    catch { return }
    throw "Unexpected acceptance for $Field"
}

try {
    [IO.File]::Copy((Join-Path ([Environment]::SystemDirectory) 'ping.exe'),$exe)
    [IO.File]::Copy($exe,$decoy)
    $policy = @{
        projectId=[Guid]::NewGuid().ToString();planId=[Guid]::NewGuid().ToString();assetId=[Guid]::NewGuid().ToString()
        snapshotSha256=('a'*64); executableSha256=(Get-FileHash $exe -Algorithm SHA256).Hash.ToLowerInvariant();executablePath=$exe
    }
    Write-Document $policyFile $policy
    & $tool -Action enroll -Policy $policyFile -OutputFile $enrollFile
    $enroll = [IO.File]::ReadAllText($enrollFile) | ConvertFrom-Json
    $again = & $tool -Action enroll -Policy $policyFile | ConvertFrom-Json
    $public = [Convert]::FromBase64String($enroll.publicKey)
    $used = 0
    $verifier.ImportSubjectPublicKeyInfo($public,[ref]$used)
    if ($used -ne $public.Length -or $verifier.KeySize -ne 3072 -or $again.publicKey -cne $enroll.publicKey -or
        [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData($public)).ToLowerInvariant() -cne $enroll.keySha256) { throw 'Invalid enrollment.' }

    $request = @{
        format='nt-desktop-challenge-v1';challengeId='';nonce='';projectId=$policy.projectId;planId=$policy.planId;assetId=$policy.assetId
        snapshotSha256=$policy.snapshotSha256;executableSha256=$policy.executableSha256;sid=$enroll.sid;sessionId=$enroll.sessionId;keySha256=$enroll.keySha256
        issuedAt=[DateTime]::UtcNow.AddSeconds(-1).ToString('o');expiresAt=[DateTime]::UtcNow.AddMinutes(3).ToString('o')
    }
    $otherExample = Start-Process -WindowStyle Hidden -FilePath $decoy -ArgumentList @('-n','100','127.0.0.1') -PassThru
    if ($otherExample.HasExited) { throw 'Loopback fixture exited early.' }
    Confirm-State 'not_running'
    $otherExample.Kill()
    $otherExample.WaitForExit()
    $otherExample.Dispose()
    $otherExample = $null
    [IO.File]::Delete($decoy)
    New-Item -ItemType HardLink -Path $decoy -Target $exe | Out-Null
    $otherExample = Start-Process -WindowStyle Hidden -FilePath $decoy -ArgumentList @('-n','100','127.0.0.1') -PassThru
    if ($otherExample.HasExited) { throw 'Linked fixture exited early.' }
    Confirm-State 'not_running'
    $example = Start-Process -WindowStyle Hidden -FilePath $exe -ArgumentList @('-n','100','127.0.0.1') -PassThru
    Confirm-State 'running'
    $example.Kill()
    $example.WaitForExit()
    $example.Dispose()
    $example = $null
    Confirm-State 'not_running'
    Confirm-Rejection 'sessionId' ($enroll.sessionId+1)
    Confirm-Rejection 'sid' 'S-1-5-18'
    Confirm-Rejection 'expiresAt' ([DateTime]::UtcNow.AddMinutes(-1).ToString('o'))
    Confirm-Rejection 'assetId' ([Guid]::NewGuid().ToString())
    Confirm-Rejection 'keySha256' ('0'*64)
    Confirm-Rejection 'executableSha256' ('f'*64)
    $otherExample.Kill()
    $otherExample.WaitForExit()
    $otherExample.Dispose()
    $otherExample = $null
    [IO.File]::Delete($decoy)
    [IO.File]::AppendAllText($exe,'changed fixture content')
    Confirm-Rejection 'assetId' $policy.assetId
    [IO.File]::Copy((Join-Path ([Environment]::SystemDirectory) 'ping.exe'),$exe,$true)
    & $tool -Action forget -Policy $policyFile
    Confirm-Rejection 'assetId' $policy.assetId
    Write-Output 'PASS: signed running and stopped states in LocalAppData, distinct copies and hard links, wrong session/SID/bindings, expiry, tampering and local key cleanup.'
} finally {
    foreach ($p in @($example,$otherExample)) { if ($null -ne $p) {
        if (!$p.HasExited) { $p.Kill(); $p.WaitForExit() }
        $p.Dispose()
    }}
    if ([IO.File]::Exists($policyFile)) { & $tool -Action forget -Policy $policyFile }
    $verifier.Dispose()
    foreach ($file in @($exe,$decoy,$policyFile,$challengeFile,$enrollFile)) { [IO.File]::Delete($file) }
    [IO.Directory]::Delete($other)
    [IO.Directory]::Delete($root)
}
