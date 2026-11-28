#Requires -Version 7.2
[CmdletBinding()]
param()
Set-StrictMode -Version Latest
$ErrorActionPreference='Stop'
$mod=Import-Module (Join-Path $PSScriptRoot 'DesktopLogin.psm1') -Force -PassThru
$run=[guid]::NewGuid().ToString('N')
$testPath=[IO.Path]::Combine([IO.Path]::GetTempPath(),'nt-desktop-links-'+$run)
[void][IO.Directory]::CreateDirectory($testPath)
# Exercise the real WScript shortcuts in fixture folders; the user's actual Desktop/Startup stay untouched.
& $mod {param($dir)
    $script:fixtureDirectory=$dir
    function script:Get-DesktopLinkFolder([string]$Kind){return [IO.Path]::Combine($script:fixtureDirectory,$Kind)}
    function script:Get-DesktopStore($p){return [IO.Path]::Combine($script:fixtureDirectory,$p.projectId,$p.assetId)}
} $testPath
function Assert($value,[string]$message){if(!$value){throw $message}}
function Reject([scriptblock]$action){try{& $action}catch{return};throw 'Expected rejection.'}
function Write-Zip([string]$Name,[string]$Member,[string]$Version){
    $path=Join-Path $testPath $Name
    $zip=[IO.Compression.ZipFile]::Open($path,'Create')
    try {
        [void][IO.Compression.ZipFileExtensions]::CreateEntryFromFile($zip,$image,$Member)
        $entry=$zip.CreateEntry('config/version.txt')
        $stream=$entry.Open()
        try{$bytes=[Text.Encoding]::UTF8.GetBytes($Version);$stream.Write($bytes,0,$bytes.Length)}finally{$stream.Dispose()}
    }finally{$zip.Dispose()}
    return $path
}
$beforeMarker=[Environment]::GetEnvironmentVariable('NT_DESKTOP_FIXTURE_MARKER')
try {
    $source=Join-Path $testPath 'fixture.cs';$image=Join-Path $testPath 'sample.exe'
    [IO.File]::WriteAllText($source,'using System; using System.IO; class Fixture { static void Main() { string m=Environment.GetEnvironmentVariable("NT_DESKTOP_FIXTURE_MARKER"); if(!string.IsNullOrEmpty(m))File.WriteAllText(m,"started"); } }')
    $compiler=Join-Path $env:WINDIR 'Microsoft.NET\Framework64\v4.0.30319\csc.exe'
    & $compiler /nologo /target:winexe ('/out:'+$image) $source
    if($LASTEXITCODE -ne 0){throw 'Fixture build failed.'}
    $sid=[Security.Principal.WindowsIdentity]::GetCurrent().User.Value
    $p=@{projectId=[guid]::NewGuid().ToString();assetId=[guid]::NewGuid().ToString();planId=[guid]::NewGuid().ToString();snapshotSha256=('a'*64);executableSha256=(Get-FileHash $image).Hash.ToLowerInvariant()}
    $policy=Join-Path $testPath 'policy.json'
    $root=& $mod {param($value) Get-DesktopStore $value} $p
    $env:NT_DESKTOP_FIXTURE_MARKER=Join-Path $testPath 'started.txt'
    foreach($version in @('1','2')){
        $archive=Write-Zip ('app-'+$version+'.zip') 'app.exe' $version
        $hash=(Get-FileHash $archive).Hash.ToLowerInvariant()
        $p.executablePath=[IO.Path]::Combine($root,'versions',$hash,'app.exe')
        $p.planId=[guid]::NewGuid().ToString()
        [IO.File]::WriteAllText($policy,($p|ConvertTo-Json))
        $installed=Install-DesktopPackage -PolicyPath $policy -Archive $archive -ArchiveSHA256 $hash -EntryPoint 'app.exe'
        Assert ($installed.executablePath -eq $p.executablePath) 'Incorrect package.'
        [void](Install-DesktopPackage $policy $archive $hash 'app.exe')
        Reject {Enable-DesktopLogin $policy $p.executablePath $p.executableSha256 'S-1-0-0'}
        $desktop=New-DesktopShortcut $policy
        $start=Enable-DesktopLogin $policy $p.executablePath $p.executableSha256 $sid
        $status=Get-DesktopLogin $policy
        Assert ($status.enabled -and $status.executablePath -ceq $p.executablePath) 'Incorrect login approval.'
        $info=& $mod {param($value) Get-DesktopLinkInfo $value Startup} $p
        Start-DesktopLink $info.record
        for ($i=0;$i -lt 30 -and ![IO.File]::Exists($env:NT_DESKTOP_FIXTURE_MARKER);$i++){Start-Sleep -Milliseconds 100}
        Assert ([IO.File]::Exists($env:NT_DESKTOP_FIXTURE_MARKER)) 'Approved executable was not started.'
        [IO.File]::Delete($env:NT_DESKTOP_FIXTURE_MARKER)
        Assert (@([IO.Directory]::GetFiles((Join-Path $testPath 'Desktop'),'*.lnk')).Count -eq 1) 'Upgrade duplicated the desktop shortcut.'
        Assert (@([IO.Directory]::GetFiles((Join-Path $testPath 'Startup'),'*.lnk')).Count -eq 1) 'Upgrade duplicated the login shortcut.'
    }
    $companion=Join-Path ([IO.Path]::GetDirectoryName($p.executablePath)) 'config/version.txt'
    [IO.File]::WriteAllText($companion,'changed')
    Reject {Start-DesktopLink $info.record};Reject {Install-DesktopPackage $policy $archive $hash 'app.exe'}
    [IO.File]::WriteAllText($companion,'2')
    Disable-DesktopLogin $policy
    Assert (!(Get-DesktopLogin $policy).enabled) 'Revocation failed.'
    Assert ([IO.File]::Exists($desktop.path)) 'Revocation removed the desktop shortcut.'
    Reject {Start-DesktopLink $info.record}
    $bad=Write-Zip 'bad.zip' '../escape.exe' '0'
    $badHash=(Get-FileHash $bad).Hash.ToLowerInvariant();$p.executablePath=[IO.Path]::Combine($root,'versions',$badHash,'app.exe')
    [IO.File]::WriteAllText($policy,($p|ConvertTo-Json));Reject {Install-DesktopPackage $policy $bad $badHash 'app.exe'}
    Assert (![IO.File]::Exists([IO.Path]::Combine($root,'versions','escape.exe'))) 'Traversal escaped the staging directory.'
    'Windows desktop version install, upgrade, login launch, cancellation and shortcut integrity passed.'
} finally {
    [Environment]::SetEnvironmentVariable('NT_DESKTOP_FIXTURE_MARKER',$beforeMarker)
    $checked=[IO.Path]::GetFullPath($testPath)
    if ([IO.Path]::GetDirectoryName($checked).TrimEnd('\') -ine [IO.Path]::GetTempPath().TrimEnd('\') -or [IO.Path]::GetFileName($checked) -cne ('nt-desktop-links-'+$run)){throw 'Unexpected fixture path.'}
    Remove-Item -LiteralPath $checked -Recurse -Force
}
