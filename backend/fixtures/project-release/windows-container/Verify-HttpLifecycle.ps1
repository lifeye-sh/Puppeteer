param(
    [string]$TestExecutable,
    [string]$EvidencePath = (Join-Path (Get-Location) ('windows-container-http-' + (Get-Date -Format 'yyyyMMdd-HHmmssfff') + '.log'))
)

$ErrorActionPreference = 'Stop'
if ([Environment]::OSVersion.Platform -ne [PlatformID]::Win32NT) { throw 'Run this check on the Windows container host.' }
foreach ($key in 'NT_TEST_WINDOWS_DOCKER_BINARY','NT_TEST_WINDOWS_CONTAINER_IMAGE','NT_TEST_WINDOWS_CONTAINER_IMAGE_V2','NT_TEST_WINDOWS_CONTAINER_HOST_PORT') {
    if ([string]::IsNullOrWhiteSpace([Environment]::GetEnvironmentVariable($key))) { throw "Missing $key" }
}
$name = 'TestNativeWindowsContainerHTTPUpgradeRollback'
$log = (New-Item -ItemType File -Path $EvidencePath -ErrorAction Stop).FullName
if ($TestExecutable) {
    $exe = (Get-Item -LiteralPath $TestExecutable -ErrorAction Stop).FullName
    $output = @(& $exe "-test.run=^${name}$" '-test.v' '-test.count=1' 2>&1)
    $code = $LASTEXITCODE
} else {
    $go = (Get-Command go -CommandType Application -ErrorAction Stop).Source
    Push-Location -LiteralPath (Join-Path $PSScriptRoot '../../..')
    try {
        $output = @(& $go test -v ./internal/agent -run "^${name}$" -count=1 2>&1)
        $code = $LASTEXITCODE
    } finally {
        Pop-Location
    }
}
$lines = @($output | ForEach-Object { [string]$_ })
$lines | Set-Content -LiteralPath $log -Encoding UTF8
$lines | ForEach-Object { Write-Output $_ }
Write-Output "Evidence file: $log"
if ($code -ne 0 -or @($lines -match "^--- PASS: $name \(").Count -ne 1 -or @($lines -match "^--- SKIP: $name ").Count) {
    throw 'The named native test did not pass.'
}
$versions = @($lines | ForEach-Object {
    if ($_ -match 'host port (\d+) GET /version returned 200 and (v[12])$') { "$($Matches[1])/$($Matches[2])" }
})
$port = $env:NT_TEST_WINDOWS_CONTAINER_HOST_PORT
if (($versions -join ' ') -cne "$port/v1 $port/v2 $port/v1") { throw 'Missing ordered HTTP evidence for deploy, upgrade and rollback.' }
