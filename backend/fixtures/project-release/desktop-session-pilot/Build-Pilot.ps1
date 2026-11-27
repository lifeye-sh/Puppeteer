[CmdletBinding()]
param([Parameter(Mandatory)][string] $OutputDirectory)

$ErrorActionPreference = 'Stop'
$destination = [IO.Path]::GetFullPath($OutputDirectory)
$compiler = Join-Path $env:WINDIR 'Microsoft.NET\Framework64\v4.0.30319\csc.exe'
if (!(Test-Path -LiteralPath $compiler -PathType Leaf)) { throw 'The x64 .NET Framework C# compiler is required.' }
if ([IO.Directory]::Exists($destination) -and [IO.Directory]::GetFileSystemEntries($destination).Length) {
    throw 'Choose an empty output directory.'
}
[void][IO.Directory]::CreateDirectory($destination)
$exe = Join-Path $destination 'NtDesktopPilotSetup.exe'
$zip = Join-Path $destination 'nt-desktop-pilot.zip'
& $compiler /nologo /target:winexe /platform:x64 /optimize+ /reference:System.Windows.Forms.dll ("/out:"+$exe) ("/win32manifest:"+(Join-Path $PSScriptRoot 'pilot.manifest')) (Join-Path $PSScriptRoot 'Pilot.cs')
if ($LASTEXITCODE -ne 0) { throw 'Fixture compilation failed.' }
Compress-Archive -LiteralPath $exe -DestinationPath $zip
[pscustomobject]@{
    artifactFile = $zip
    artifactSha256 = (Get-FileHash -LiteralPath $zip).Hash.ToLowerInvariant()
    member = 'NtDesktopPilotSetup.exe'
    memberSha256 = (Get-FileHash -LiteralPath $exe).Hash.ToLowerInvariant()
    installedExecutable = '%LOCALAPPDATA%\NtPdr18DesktopPilot\NtDesktopPilot.exe'
    publisher = 'Next Terminal test fixtures'
    version = '1.0.0'
    uninstallKey = 'NtPdr18DesktopPilot'
    registryView = 'Registry64'
} | ConvertTo-Json
