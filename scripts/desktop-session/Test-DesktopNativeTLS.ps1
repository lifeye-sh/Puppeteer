#Requires -Version 7.2
param([Parameter(Mandatory)][string]$Exchange,[Parameter(Mandatory)][uri]$Server)
$ErrorActionPreference='Stop'
$tool=Join-Path $PSScriptRoot 'nt-desktop-session.ps1'
function Wait-File([string]$Name) {
    $file=Join-Path $Exchange $Name
    $limit=[DateTime]::UtcNow.AddMinutes(3)
    while(![IO.File]::Exists($file)){if([DateTime]::UtcNow -gt $limit){throw "Timed out waiting for $Name"};Start-Sleep -Milliseconds 250}
    return $file
}
function Send-File([string]$Partial,[string]$Name){[IO.File]::Move((Join-Path $Exchange $Partial),(Join-Path $Exchange $Name))}
$policy=Join-Path $Exchange 'policy.json'
$enrollment=Join-Path $Exchange 'enrollment.tmp'
$login=$false
try {
    $binding=Get-Content -LiteralPath (Wait-File 'binding.json') -Raw | ConvertFrom-Json -AsHashtable
    $binding.executablePath=Join-Path ([Environment]::SystemDirectory) 'whoami.exe'
    $binding.executableSha256=(Get-FileHash $binding.executablePath).Hash.ToLowerInvariant()
    [IO.File]::WriteAllText($policy,($binding|ConvertTo-Json))
    & $tool -Action enroll -Policy $policy -OutputFile $enrollment
    Send-File 'enrollment.tmp' 'enrollment.json'
    foreach($step in 'launch','login'){
        $challenge=Wait-File ($step+'-challenge.json')
        $operation=if($step -eq 'login'){'enable_login'}else{'launch'}
        $out=Join-Path $Exchange ($step+'-report.tmp')
        & $tool -Action $operation -Policy $policy -Challenge $challenge -OutputFile $out -Server $Server -CAFile (Wait-File 'root.cer')
        if($step -eq 'login'){
            Import-Module (Join-Path $PSScriptRoot 'DesktopLogin.psm1') -Force
            $login=(Get-DesktopLogin $policy).enabled
            if(!$login){throw 'Actual Windows startup entry missing'}
        }
        $replay=$false
        try { & $tool -Action $operation -Policy $policy -Challenge $challenge -OutputFile (Join-Path $Exchange 'unexpected.json') -Server $Server -CAFile (Wait-File 'root.cer') } catch {
            $err=$_.Exception.GetBaseException()
            if($err -is [Net.Http.HttpRequestException] -and [int]$err.StatusCode -eq 409){$replay=$true}else{throw}
        }
        if(!$replay){throw 'A consumed native action was granted twice'}
        Send-File ($step+'-report.tmp') ($step+'-report.json')
    }
} finally {
    if($login){Disable-DesktopLogin $policy}
    if([IO.File]::Exists($policy)){& $tool -Action forget -Policy $policy}
}
