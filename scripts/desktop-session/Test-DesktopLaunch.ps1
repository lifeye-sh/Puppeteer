#Requires -Version 7.2
# Native, non-elevated user-session regression with read-only Windows utilities.
# Only the release-center claim transport is replaced in this test.
param([string]$FixtureRoot=[IO.Path]::GetTempPath())
$ErrorActionPreference='Stop'
$tool=Join-Path $PSScriptRoot 'nt-desktop-session.ps1'
$root=[IO.Directory]::CreateDirectory((Join-Path $FixtureRoot ('DesktopLaunchTest-'+[Guid]::NewGuid().ToString('N')))).FullName
$policyPath=Join-Path $root 'policy.json'
$challengePath=Join-Path $root 'challenge.json'
$output=Join-Path $root 'receipt.json'
$signer=[Security.Cryptography.RSA]::Create()
$rejectClaim=$false
function Invoke-RestMethod($Uri,$Method,$ContentType,$Headers,$Body,$MaximumRedirection,$TimeoutSec) {
    if ($rejectClaim) { throw 'Test server rejected grant.' }
    $proof=$Body|ConvertFrom-Json
    $bytes=[Convert]::FromBase64String($proof.payload)
    if (!$signer.VerifyData($bytes,[Convert]::FromBase64String($proof.signature),'SHA256',[Security.Cryptography.RSASignaturePadding]::Pkcs1)) {throw 'Invalid native claim signature.'}
    $message=[Text.Encoding]::UTF8.GetString($bytes)|ConvertFrom-Json
    if ($message.state -ne 'claim' -or $message.challengeId -ne $grant.challengeId -or $message.operation -ne $grant.operation -or $MaximumRedirection -ne 0 -or $Headers.Origin -ne 'https://release.test') { throw 'Unexpected native claim.' }
    return $grant
}
function Invoke-FixtureLaunch {
    $grant.challengeId=[Guid]::NewGuid().ToString()
    [IO.File]::WriteAllText($challengePath,($grant|ConvertTo-Json))
    & $tool -Action $grant.operation -Policy $policyPath -Challenge $challengePath -OutputFile $output -Server 'https://release.test'
    $envl=[IO.File]::ReadAllText($output)|ConvertFrom-Json
    $bytes=[Convert]::FromBase64String($envl.payload)
    if (!$signer.VerifyData($bytes,[Convert]::FromBase64String($envl.signature),'SHA256',[Security.Cryptography.RSASignaturePadding]::Pkcs1)) {throw 'Invalid native process receipt.'}
    [IO.File]::Delete($output)
    $reported=([Text.Encoding]::UTF8.GetString($bytes)|ConvertFrom-Json).state
    if ($reported -ceq 'running') {
        $follow=$grant.Clone()
        $follow.Remove('operation')
        $follow.challengeId=[guid]::NewGuid().ToString()
        [IO.File]::WriteAllText($challengePath,($follow|ConvertTo-Json))
        $observation=& $tool -Action observe -Policy $policyPath -Challenge $challengePath | ConvertFrom-Json
        $reported=([Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($observation.payload))|ConvertFrom-Json).state
    }
    return $reported
}
try {
    $exe=Join-Path ([Environment]::SystemDirectory) 'whoami.exe'
    $policy=@{projectId=[guid]::NewGuid().ToString();planId=[guid]::NewGuid().ToString();assetId=[guid]::NewGuid().ToString();executableSha256=(Get-FileHash $exe).Hash.ToLowerInvariant();snapshotSha256=('b'*64);executablePath=$exe}
    [IO.File]::WriteAllText($policyPath,($policy|ConvertTo-Json))
    $enroll=& $tool -Action enroll -Policy $policyPath|ConvertFrom-Json
    $used=0;$signer.ImportSubjectPublicKeyInfo([Convert]::FromBase64String($enroll.publicKey),[ref]$used)
    $grant=@{format='nt-desktop-challenge-v1';operation='launch';sid=$enroll.sid;sessionId=$enroll.sessionId;keySha256=$enroll.keySha256;issuedAt=[DateTime]::UtcNow.AddSeconds(-1).ToString('o');expiresAt=[DateTime]::UtcNow.AddMinutes(4).ToString('o');nonce=('c'*64)}
    foreach($k in 'projectId','planId','assetId','snapshotSha256','executableSha256'){$grant[$k]=$policy[$k]}
    $rejectClaim=$true
    $denied=$false;try{Invoke-FixtureLaunch}catch{$denied=$true}
    if (!$denied -or [IO.File]::Exists($output)) {throw 'Unexpected acceptance without authorization.'}
    $rejectClaim=$false
    if ((Invoke-FixtureLaunch) -cne 'exited') {throw 'Successful exit missing.'}
    & $tool -Action forget -Policy $policyPath
    $policy.executablePath=Join-Path ([Environment]::SystemDirectory) 'findstr.exe'
    $policy.executableSha256=(Get-FileHash $policy.executablePath).Hash.ToLowerInvariant()
    [IO.File]::WriteAllText($policyPath,($policy|ConvertTo-Json))
    $enroll=& $tool -Action enroll -Policy $policyPath|ConvertFrom-Json
    $used=0;$signer.ImportSubjectPublicKeyInfo([Convert]::FromBase64String($enroll.publicKey),[ref]$used)
    $grant.keySha256=$enroll.keySha256
    $grant.executableSha256=$policy.executableSha256
    if ((Invoke-FixtureLaunch) -cne 'failed') {throw 'Nonzero exit missing.'}
    $grant.Remove('operation')
    [IO.File]::WriteAllText($challengePath,($grant|ConvertTo-Json))
    $obs=& $tool -Action observe -Policy $policyPath -Challenge $challengePath | ConvertFrom-Json
    if (([Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($obs.payload))|ConvertFrom-Json).state -cne 'failed'){throw 'Later sample lost the observed failure.'}
    $grant.operation='enable_login'
    Import-Module (Join-Path $PSScriptRoot 'DesktopLogin.psm1') -Force
    try {
        $rejectClaim=$true;$denied=$false
        try { Invoke-FixtureLaunch } catch {$denied=$true}
        if (!$denied -or (Get-DesktopLogin $policyPath).enabled) {throw 'Login action accepted a rejected claim.'}
        $rejectClaim=$false
        if ((Invoke-FixtureLaunch) -cne 'waiting_login' -or !(Get-DesktopLogin $policyPath).enabled) {throw 'Login grant was not applied.'}
    } finally { Disable-DesktopLogin $policyPath }
    if ((Get-DesktopLogin $policyPath).enabled) {throw 'Login registration cleanup failed.'}
    Write-Output 'PASS: rejected actions, actual process start, normal and abnormal exit, signed receipts, later observation, enable login and revoke.'
} finally {
    if ([IO.File]::Exists($policyPath)) { & $tool -Action forget -Policy $policyPath }
    $signer.Dispose()
    foreach ($owned in @($policyPath,$challengePath,$output)) {
        for($attempt=0;$attempt -lt 30;$attempt++) {
            try {[IO.File]::Delete($owned); break}
            catch {if ($attempt -eq 29){throw};Start-Sleep -Milliseconds 200}
        }
    }
    [IO.Directory]::Delete($root)
}
