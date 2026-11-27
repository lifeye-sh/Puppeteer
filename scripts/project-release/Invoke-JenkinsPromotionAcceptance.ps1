# Run once against a disposable PDR-12 fixture. The caller owns the input network and seed volume.
[CmdletBinding()]
param(
    [Parameter(Mandatory)][ValidatePattern('^[a-zA-Z0-9][a-zA-Z0-9_.-]+$')][string]$NetworkName,
    [Parameter(Mandatory)][ValidatePattern('^[a-zA-Z0-9][a-zA-Z0-9_.-]+$')][string]$SeedVolume,
    [Parameter(Mandatory)][string]$EvidencePath
)

$ErrorActionPreference = 'Stop'
$jenkinsImage = 'jenkins/jenkins@sha256:74401de6a6f92e1afe1b02d1c8e3d0c33f263bfb5275dd8813f9150355f2367b'
$pythonImage = 'python@sha256:07d4824036af339fa1b6ef769cc99d9c10a141769538b52b3b597c84f7a7b535'
$fixtureDir = (Resolve-Path (Join-Path $PSScriptRoot '../../backend/fixtures/project-release')).Path
$sourceClient = (Resolve-Path (Join-Path $PSScriptRoot 'send-plan-webhook.py')).Path
$evidenceFile = [IO.Path]::GetFullPath($EvidencePath)
if ([IO.Path]::GetExtension($evidenceFile) -ne '.json' -or (Test-Path -LiteralPath $evidenceFile)) {
    throw 'Provide a new .json evidence path.'
}
if (-not [IO.Directory]::Exists([IO.Path]::GetDirectoryName($evidenceFile))) {
    throw 'The evidence parent directory must already exist.'
}

function Invoke-CIEngine {
    param([string[]]$DockerArgs)
    $lines = & docker @DockerArgs
    if ($LASTEXITCODE -ne 0) { throw "Docker $($DockerArgs[0]) failed with exit code $LASTEXITCODE." }
    return $lines
}

$run = 'nt-pdr12-ci-' + [guid]::NewGuid().ToString('N')
$pythonVolume = "$run-python"
$privateVolume = "$run-private"
$createdVolumes = [System.Collections.Generic.List[string]]::new()
$controller = $null
try {
    $null = Invoke-CIEngine @('network','inspect','--format','{{.Name}}',$NetworkName)
    $null = Invoke-CIEngine @('volume','inspect','--format','{{.Name}}',$SeedVolume)
    foreach ($image in @($jenkinsImage,$pythonImage)) {
        $null = Invoke-CIEngine @('image','inspect','--format','{{.Id}}',$image)
    }
    foreach ($volume in @($pythonVolume,$privateVolume)) {
        $existing = Invoke-CIEngine @('volume','ls','--quiet','--filter',"name=$volume")
        if ($existing -contains $volume) { throw 'Generated CI resource name already exists.' }
        $null = Invoke-CIEngine @('volume','create','--label',"pdr12.jenkins.run=$run",$volume)
        $createdVolumes.Add($volume)
    }
    $sandbox = @('run','--rm','--pull','never','--network','none','--read-only','--cap-drop','ALL','--security-opt','no-new-privileges')
    $null = Invoke-CIEngine ($sandbox + @('--mount',"type=volume,source=$pythonVolume,target=/runtime",'--entrypoint','sh',$pythonImage,'-ec','cp -R /usr/local/. /runtime/'))
    $null = Invoke-CIEngine ($sandbox + @('--user','0:0','--cap-add','CHOWN','--cap-add','DAC_OVERRIDE',
        '--mount',"type=volume,source=$SeedVolume,target=/seed,readonly",
        '--mount',"type=volume,source=$privateVolume,target=/private",'--entrypoint','sh',$pythonImage,'-ec',
        'umask 077; for f in ca.pem hook.json secret; do test -f /seed/$f && test ! -L /seed/$f && test -s /seed/$f; install -m 0400 /seed/$f /private/$f; chown 1000:1000 /private/$f; done; chmod 0700 /private; chown 1000:1000 /private'))
    # The build uses the release sender directly with the isolated fixture CA.
    # Only Jenkins receives the private copy, and its controller listens on loopback.
    $job = 'pdr12-verified-promotion'
    $buildDir = "/var/jenkins_home/jobs/$job/builds/1"
    $controller = Invoke-CIEngine @('create','--name',$run,'--label',"pdr12.jenkins.run=$run",'--pull','never',
        '--network',$NetworkName,'--read-only','--cap-drop','ALL','--security-opt','no-new-privileges','--pids-limit','256','--memory','1024m','--cpus','1.5',
        '--tmpfs','/tmp:rw,uid=1000,gid=1000,mode=1777,size=160m','--tmpfs','/var/jenkins_home:rw,uid=1000,gid=1000,mode=0700,size=512m',
        '--mount',"type=volume,source=$pythonVolume,target=/opt/ci-python,readonly",
        '--mount',"type=volume,source=$privateVolume,target=/run/pdr12,readonly",
        '--mount',"type=bind,source=$fixtureDir/jenkins-promotion.groovy,target=/usr/share/jenkins/ref/init.groovy.d/pdr12.groovy,readonly",
        '--mount',"type=bind,source=$fixtureDir/jenkins-promotion.py,target=/fixtures/jenkins-promotion.py,readonly",
        '--mount',"type=bind,source=$sourceClient,target=/fixtures/send-plan-webhook.py,readonly",
        '--env','JAVA_OPTS=-Xms96m -Xmx448m -Djenkins.install.runSetupWizard=false -Dhudson.model.UpdateCenter.never=true',
        '--env','JENKINS_OPTS=--httpListenAddress=127.0.0.1 --httpPort=8080',$jenkinsImage)
    if ($controller -notmatch '^[0-9a-f]{64}$') { throw 'Unexpected controller identifier.' }
    $null = Invoke-CIEngine @('start',$controller)
    $deadline = [datetime]::UtcNow.AddMinutes(6)
    do {
        $state = Invoke-CIEngine @('exec',$controller,'sh','-c',"if test -f $buildDir/build.xml; then grep -Eo '<result>[A-Z_]+</result>' $buildDir/build.xml || true; fi")
        if ($state -match '<result>SUCCESS</result>') { break }
        if ($state) {
            $safe = Invoke-CIEngine @('exec',$controller,'sh','-c',"grep '^PDR12:' $buildDir/log | tail -n 2 || true")
            throw "Jenkins job finished with $state. $safe"
        }
        if ([datetime]::UtcNow -ge $deadline) { throw 'Timed out waiting for the isolated Jenkins job.' }
        Start-Sleep -Seconds 2
    } while ($true)
    $raw = (Invoke-CIEngine @('exec',$controller,'cat',"$buildDir/archive/promotion-receipt.json")) -join [Environment]::NewLine
    $receipt = $raw | ConvertFrom-Json
    $uuid = '^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$'
    if ($receipt.job -cne $job -or $receipt.build -ne 1 -or $receipt.hookId -cnotmatch $uuid -or $receipt.deliveryId -cnotmatch $uuid -or
        $receipt.deliveries.Count -ne 2 -or $receipt.deliveries[0].planId -cnotmatch $uuid -or $receipt.deliveries[0].planId -cne $receipt.deliveries[1].planId) {
        throw 'Jenkins archived an unexpected receipt.'
    }
    $deliveries = @(for ($i=0; $i -lt 2; $i++) {
        $d = $receipt.deliveries[$i]
        if ($d.httpStatus -ne 200 -or $d.replayed -isnot [bool] -or $d.replayed -ne ($i -eq 1)) { throw 'Unexpected replay sequence.' }
        [ordered]@{httpStatus=200;planId=$d.planId;replayed=$d.replayed}
    })
    $report = [ordered]@{job=$job;build=1;result='SUCCESS';finishedAtUtc=([datetimeoffset]$receipt.finishedAtUtc).ToUniversalTime().ToString('o');
        jenkinsImage=$jenkinsImage;hookId=$receipt.hookId;deliveryId=$receipt.deliveryId;deliveries=$deliveries}
    $bytes = [Text.Encoding]::UTF8.GetBytes(($report | ConvertTo-Json -Depth 4) + [Environment]::NewLine)
    $stream = [IO.File]::Open($evidenceFile, [IO.FileMode]::CreateNew, [IO.FileAccess]::Write, [IO.FileShare]::None)
    try { $stream.Write($bytes,0,$bytes.Length) } finally { $stream.Dispose() }
    Write-Output "Jenkins build #1 passed. Wrote $evidenceFile"
} finally {
    if ($controller -match '^[0-9a-f]{64}$') {
        $null = Invoke-CIEngine @('rm','--force','--volumes',$controller)
    }
    foreach ($volume in $createdVolumes) {
        $null = Invoke-CIEngine @('volume','rm',$volume)
    }
}
