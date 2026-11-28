#Requires -Version 7.2
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

function Get-DesktopIdentity {
    if (!$IsWindows) { throw 'Windows desktop is required.' }
    $who = [Security.Principal.WindowsIdentity]::GetCurrent()
    $principal = [Security.Principal.WindowsPrincipal]::new($who)
    if ($who.IsSystem -or $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
        throw 'Use the intended non-elevated desktop user.'
    }
    if (!('NextTerminal.DesktopSession.DesktopProcess' -as [type])) {
        Add-Type -Path (Join-Path $PSScriptRoot 'DesktopProcess.cs')
    }
    $session = [Diagnostics.Process]::GetCurrentProcess().SessionId
    [void][NextTerminal.DesktopSession.DesktopProcess]::CheckSession($session,$who.User.Value)
    return $who.User.Value
}

function Get-DesktopPath([string]$Path) {
    $full = [IO.Path]::GetFullPath($Path)
    if ($full -notmatch '^[a-z]:\\' -or $full.Substring(2) -match '[:*?"<>|\x00-\x1f]' -or
        [IO.DriveInfo]::new([IO.Path]::GetPathRoot($full)).DriveType -ne 'Fixed') { throw 'Use a fixed local path.' }
    $part = $full
    while ($part) {
        try { $attr = [IO.File]::GetAttributes($part); if ($attr -band [IO.FileAttributes]::ReparsePoint) { throw 'Linked paths are refused.' } }
        catch [IO.FileNotFoundException] {} catch [IO.DirectoryNotFoundException] {}
        $part = [IO.Path]::GetDirectoryName($part)
    }
    return $full
}

function Read-DesktopPolicy([string]$PolicyPath) {
    $path = Get-DesktopPath $PolicyPath
    $file = [IO.FileInfo]::new($path)
    if (!$file.Exists -or $file.Length -gt 8192) { throw 'Missing or oversized desktop policy.' }
    $doc = [Text.Json.JsonDocument]::Parse([IO.File]::ReadAllText($path))
    try {
        $p = @{}
        foreach ($pair in $doc.RootElement.EnumerateObject()) {
            if ($pair.Name -cnotin @('projectId','assetId','planId','snapshotSha256','executablePath','executableSha256') -or $p.ContainsKey($pair.Name)) { throw 'Invalid desktop policy field.' }
            $p[$pair.Name] = $pair.Value.GetString()
        }
    } finally { $doc.Dispose() }
    Assert-DesktopPolicy $p
    return $p
}
function Assert-DesktopPolicy($p) {
    if ($p.Count -ne 6) { throw 'Incomplete desktop policy.' }
    foreach ($n in 'projectId','assetId','planId') {
        if ($p[$n] -cne [Guid]::ParseExact($p[$n],'D').ToString() -or $p[$n] -eq [guid]::Empty.ToString()) { throw 'Invalid project, asset or plan.' }
    }
    if ($p.executableSha256 -cnotmatch '^[0-9a-f]{64}$' -or $p.snapshotSha256 -cnotmatch '^[0-9a-f]{64}$' -or $p.executablePath -notmatch '\.exe$' -or
        $p.executablePath -cne (Get-DesktopPath $p.executablePath)) { throw 'Invalid executable approval.' }
}

function Get-DesktopStore($p) {
    return (Get-DesktopPath ([IO.Path]::Combine([Environment]::GetFolderPath('LocalApplicationData'),'NextTerminalDesktop',$p.projectId,$p.assetId)))
}
function New-DesktopDirectory([string]$Path) {
    $full = Get-DesktopPath $Path
    [void][IO.Directory]::CreateDirectory($full)
    return (Get-DesktopPath $full)
}
function Open-DesktopImage($p) {
    Test-InstalledDesktopPackage $p
    $stream = [IO.File]::Open((Get-DesktopPath $p.executablePath),'Open','Read','Read')
    try {
        if ([Convert]::ToHexString([Security.Cryptography.SHA256]::HashData($stream)) -ine $p.executableSha256) { throw 'Executable SHA-256 differs from the approved file.' }
        return $stream
    } catch { $stream.Dispose(); throw }
}
function Get-DesktopHash([string]$Value) {
    return [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData([Text.Encoding]::UTF8.GetBytes($Value))).ToLowerInvariant()
}
function Get-DesktopLinkFolder([string]$Kind) {
    return [Environment]::GetFolderPath($Kind)
}
function Get-DesktopLinkInfo($p,[ValidateSet('Desktop','Startup')]$Kind) {
    $root = Get-DesktopStore $p
    $versions = [IO.Path]::Combine($root,'versions') + '\'
    $id = $p.executablePath
    if ($id.StartsWith($versions,[StringComparison]::OrdinalIgnoreCase) -and $id.Substring($versions.Length) -match '^[a-f0-9]{64}\\(.+)$') { $id = $Matches[1] }
    $key = (Get-DesktopHash ($p.projectId+'|'+$p.assetId+'|'+$id.ToLowerInvariant())).Substring(0,20)
    $records = Join-Path $root 'links'
    $record = Get-DesktopPath ([IO.Path]::Combine($records,$key+'-'+$Kind+'.json'))
    $label = [IO.Path]::GetFileNameWithoutExtension($p.executablePath)
    $folder = Get-DesktopLinkFolder $Kind
    if (!$folder) { throw 'Desktop or Startup folder unavailable.' }
    $shortcut = Get-DesktopPath ([IO.Path]::Combine($folder,$label+' (Next Terminal '+$key+').lnk'))
    return @{root=$root;records=$records;record=$record;shortcut=$shortcut;kind=$Kind}
}
function Write-DesktopRecord([string]$Path,$Value) {
    $tmp = $Path+'.'+[Guid]::NewGuid().ToString('N')+'.tmp'
    try {
        $stream=[IO.File]::Open($tmp,'CreateNew','Write','None')
        try {$bytes=[Text.Encoding]::UTF8.GetBytes(($Value|ConvertTo-Json -Compress));$stream.Write($bytes,0,$bytes.Length);$stream.Flush($true)} finally {$stream.Dispose()}
        [IO.File]::Move($tmp,$Path,$true)
    } finally {if([IO.File]::Exists($tmp)){[IO.File]::Delete($tmp)}}
}
function Test-DesktopLinkOwner($info,[switch]$Recover) {
    if (![IO.File]::Exists($info.shortcut)) { return $false }
    $shell=New-Object -ComObject WScript.Shell
    try {
        $link=$shell.CreateShortcut($info.shortcut)
        try {
            $candidates=@($info.record)
            if ($Recover){$candidates+=($info.record+'.pending')}
            foreach ($candidate in $candidates){
                if(![IO.File]::Exists($candidate)){continue}
                $s=[IO.File]::ReadAllText((Get-DesktopPath $candidate))|ConvertFrom-Json -AsHashtable
                if ($link.TargetPath -ieq $s.launcher -and $link.Arguments -ceq $s.arguments -and $s.shortcut -ieq $info.shortcut){return $true}
            }
            throw 'Existing shortcut does not match the local registration.'
        } finally {[void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($link)}
    } finally {[void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($shell)}
}
function Set-DesktopLink($p,[string]$sid,[string]$Kind) {
    $pin = Open-DesktopImage $p
    try {
        $info=Get-DesktopLinkInfo $p $Kind
        [void](New-DesktopDirectory $info.records)
        $lock=[IO.File]::Open(($info.record+'.lock'),'OpenOrCreate','ReadWrite','None')
        try {
            $exists=Test-DesktopLinkOwner $info -Recover
            $tools=@('nt-desktop-launch.ps1','DesktopLogin.psm1','DesktopProcess.cs')
            $digests=@($tools|ForEach-Object {(Get-FileHash -LiteralPath (Join-Path $PSScriptRoot $_) -Algorithm SHA256).Hash})
            $bundle=New-DesktopDirectory ([IO.Path]::Combine($info.root,'tools',(Get-DesktopHash ($digests -join '|'))))
            for ($i=0;$i -lt $tools.Count;$i++) {
                $dst=Get-DesktopPath (Join-Path $bundle $tools[$i])
                if (![IO.File]::Exists($dst)){try{[IO.File]::Copy((Join-Path $PSScriptRoot $tools[$i]),$dst,$false)}catch [IO.IOException]{if(![IO.File]::Exists($dst)){throw}}}
                if ((Get-FileHash -LiteralPath $dst).Hash -ine $digests[$i]) {throw 'Desktop launcher bundle integrity mismatch.'}
            }
            $launcher=Get-DesktopPath (Join-Path $PSHOME 'pwsh.exe')
            $arguments='-NoProfile -NonInteractive -File "'+(Join-Path $bundle 'nt-desktop-launch.ps1')+'" -Record "'+$info.record+'"'
            $state=@{sid=$sid;kind=$Kind;policy=$p;launcher=$launcher;arguments=$arguments;shortcut=$info.shortcut}
            $parent=[IO.Path]::GetDirectoryName($info.shortcut)
            [void](New-DesktopDirectory $parent)
            $temp=[IO.Path]::Combine($parent,('NextTerminal-'+[guid]::NewGuid().ToString('N')+'.lnk'))
            try {
                $shell=New-Object -ComObject WScript.Shell
                try {
                    $link=$shell.CreateShortcut($temp)
                    try {$link.TargetPath=$launcher;$link.Arguments=$arguments;$link.Description='Next Terminal verified desktop application';$link.IconLocation=$p.executablePath+',0';$link.Save()}
                    finally {[void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($link)}
                } finally {[void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($shell)}
                Write-DesktopRecord ($info.record+'.pending') $state
                [IO.File]::Move($temp,$info.shortcut,$exists)
                [IO.File]::Move(($info.record+'.pending'),$info.record,$true)
            } finally {if([IO.File]::Exists($temp)){[IO.File]::Delete($temp)}}
            return [pscustomobject]@{kind=$Kind;path=$info.shortcut;enabled=$true}
        } finally {$lock.Dispose()}
    } finally {$pin.Dispose()}
}
function Enable-DesktopLogin([string]$PolicyPath,[string]$ExecutablePath,[string]$ExecutableSHA256,[string]$UserSid) {
    $p=Read-DesktopPolicy $PolicyPath
    $sid=Get-DesktopIdentity
    if ($UserSid -cne $sid -or $ExecutablePath -cne $p.executablePath -or $ExecutableSHA256 -cne $p.executableSha256) {throw 'Login authorization does not match the local approval.'}
    return Set-DesktopLink $p $sid Startup
}
function New-DesktopShortcut([string]$PolicyPath) {
    $p=Read-DesktopPolicy $PolicyPath
    return Set-DesktopLink $p (Get-DesktopIdentity) Desktop
}
function Get-DesktopLogin([string]$PolicyPath) {
    $p=Read-DesktopPolicy $PolicyPath
    [void](Get-DesktopIdentity)
    $info=Get-DesktopLinkInfo $p Startup
    $enabled=Test-DesktopLinkOwner $info
    $target=$null
    if ($enabled){$target=([IO.File]::ReadAllText($info.record)|ConvertFrom-Json).policy.executablePath}
    return [pscustomobject]@{enabled=$enabled;executablePath=$target;shortcut=$info.shortcut}
}
function Disable-DesktopLogin([string]$PolicyPath) {
    $p=Read-DesktopPolicy $PolicyPath
    [void](Get-DesktopIdentity)
    $info=Get-DesktopLinkInfo $p Startup
    if (![IO.Directory]::Exists($info.records)){return}
    $lock=[IO.File]::Open(($info.record+'.lock'),'OpenOrCreate','ReadWrite','None')
    try {
        if (Test-DesktopLinkOwner $info -Recover){[IO.File]::Delete($info.shortcut)}
        if ([IO.File]::Exists($info.record)){[IO.File]::Delete($info.record)}
        if ([IO.File]::Exists($info.record+'.pending')){[IO.File]::Delete($info.record+'.pending')}
    } finally {$lock.Dispose()}
}
function Start-DesktopLink([string]$Record) {
    $sid=Get-DesktopIdentity
    $full=Get-DesktopPath $Record
    $file=[IO.FileInfo]::new($full)
    if (!$file.Exists -or $file.Length -gt 16384){throw 'Local launch registration is unavailable.'}
    $lock=[IO.File]::Open((Get-DesktopPath ($full+'.lock')),'Open','ReadWrite','None')
    try {
        $s=[IO.File]::ReadAllText($full)|ConvertFrom-Json -AsHashtable
        if ($s.sid -cne $sid -or $s.kind -cnotin 'Startup','Desktop'){throw 'Registration belongs to another user.'}
        Assert-DesktopPolicy $s.policy
        $info=Get-DesktopLinkInfo $s.policy $s.kind
        if ($info.record -ine $full -or !(Test-DesktopLinkOwner $info)){throw 'Local launch approval is no longer active.'}
        $pin=Open-DesktopImage $s.policy
        try {
            if ([NextTerminal.DesktopSession.DesktopProcess]::IsRunning($s.policy.executablePath,$pin.SafeFileHandle,$sid,[Diagnostics.Process]::GetCurrentProcess().SessionId)){return}
            $start=[Diagnostics.ProcessStartInfo]::new($s.policy.executablePath)
            $start.WorkingDirectory=[IO.Path]::GetDirectoryName($s.policy.executablePath)
            $start.UseShellExecute=$false
            $process=[Diagnostics.Process]::Start($start)
            $process.Dispose()
        } finally {$pin.Dispose()}
    } finally {$lock.Dispose()}
}

function Get-DesktopMember([string]$Name) {
    if (!$Name -or $Name.Length -gt 200 -or $Name.Contains('\') -or $Name -match '[:*?"<>|\x00-\x1f]' -or $Name.StartsWith('/')) {throw 'Invalid package member name.'}
    $relative=$Name.TrimEnd('/')
    foreach($part in $relative.Split('/')){
        if (!$part -or $part -eq '.' -or $part -eq '..' -or $part -match '[. ]$' -or $part -match '^(CON|PRN|AUX|NUL|COM[1-9¹²³]|LPT[1-9¹²³])(\.|$)'){throw 'Unsafe Windows package member.'}
    }
    return $relative.Replace('/','\')
}
function Test-DesktopPackageTree($Zip,[string]$Root,[bool]$Create) {
    if ($Zip.Entries.Count -lt 1 -or $Zip.Entries.Count -gt 2000){throw 'Package must contain 1 to 2000 entries.'}
    $files=[Collections.Generic.HashSet[string]]::new([StringComparer]::OrdinalIgnoreCase)
    $declared=[Collections.Generic.HashSet[string]]::new([StringComparer]::OrdinalIgnoreCase)
    $total=[long]0
    foreach($entry in $Zip.Entries){
        $rel=Get-DesktopMember $entry.FullName
        $dest=Get-DesktopPath (Join-Path $Root $rel)
        $kind=($entry.ExternalAttributes -shr 16) -band 0xf000
        if (!$declared.Add($rel) -or $kind -notin 0,0x4000,0x8000 -or ($entry.ExternalAttributes -band 0x400)){throw 'Duplicate, linked or special package member.'}
        if ($entry.FullName.EndsWith('/')){
            if($entry.Length){throw 'Directory member contains data.'}
            if($Create){[void](New-DesktopDirectory $dest)}
            continue
        }
        $total+=$entry.Length
        if ($total -gt 512MB -or $entry.Length -gt 128MB){throw 'Expanded package too large.'}
        [void]$files.Add($dest)
        $inputStream=$entry.Open()
        try{
            if($Create){
                [void](New-DesktopDirectory ([IO.Path]::GetDirectoryName($dest)))
                $target=[IO.File]::Open($dest,'CreateNew','Write','None')
                try {
                    $buffer=[byte[]]::new(65536)
                    while(($n=$inputStream.Read($buffer,0,$buffer.Length)) -gt 0){
                        if ($target.Position+$n -gt $entry.Length){throw 'Invalid expanded member length.'}
                        $target.Write($buffer,0,$n)
                    }
                    if ($target.Length -ne $entry.Length){throw 'Truncated package.'}
                    $target.Flush($true)
                } finally {$target.Dispose()}
            }else{
                $target=[IO.File]::Open($dest,'Open','Read','Read')
                try {
                    if($target.Length -ne $entry.Length -or [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData($inputStream)) -cne [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData($target))){throw 'Installed package contents differ from the approved ZIP.'}
                } finally {$target.Dispose()}
            }
        } finally {$inputStream.Dispose()}
    }
    # Enumerate one directory at a time so a modified tree cannot lead outside the installation.
    $dirs=[Collections.Generic.Stack[string]]::new();$dirs.Push($Root)
    while($dirs.Count){
        foreach($path in [IO.Directory]::EnumerateFileSystemEntries($dirs.Pop())){
            [void](Get-DesktopPath $path)
            if([IO.Directory]::Exists($path)){$dirs.Push($path)}
            elseif(!$files.Remove($path)){throw 'Unexpected file in package directory.'}
        }
    }
    if($files.Count){throw 'Package files are missing.'}
}
function Test-InstalledDesktopPackage($p) {
    $root=Get-DesktopStore $p
    $versions=[IO.Path]::Combine($root,'versions')+'\'
    if(!$p.executablePath.StartsWith($versions,[StringComparison]::OrdinalIgnoreCase)){return}
    $relative=$p.executablePath.Substring($versions.Length)
    if($relative -notmatch '^([a-f0-9]{64})\\(.+)$'){throw 'Invalid versioned package location.'}
    $digest=$Matches[1]
    $cache=Get-DesktopPath ([IO.Path]::Combine($root,'archives',$digest+'.zip'))
    $stream=[IO.File]::Open($cache,'Open','Read','Read')
    try{
        if ($stream.Length -gt 128MB -or [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData($stream)) -ine $digest){throw 'Cached package digest mismatch.'}
        $stream.Position=0
        $zip=[IO.Compression.ZipArchive]::new($stream,'Read',$true)
        try {Test-DesktopPackageTree $zip (Join-Path $versions $digest) $false}finally{$zip.Dispose()}
    }finally{$stream.Dispose()}
}
function Install-DesktopPackage([Parameter(Mandatory)][string]$PolicyPath,[Parameter(Mandatory)][string]$Archive,[Parameter(Mandatory)][string]$ArchiveSHA256,[Parameter(Mandatory)][string]$EntryPoint) {
    [void](Get-DesktopIdentity)
    $p=Read-DesktopPolicy $PolicyPath
    $root=Get-DesktopStore $p
    if($ArchiveSHA256 -cnotmatch '^[a-f0-9]{64}$'){throw 'Use the approved ZIP SHA-256.'}
    $rel=Get-DesktopMember $EntryPoint
    $versions=[IO.Path]::Combine($root,'versions')
    $dest=[IO.Path]::Combine($versions,$ArchiveSHA256)
    if([IO.Path]::Combine($dest,$rel) -ine $p.executablePath){throw 'Executable path must match the approved version directory and entry point.'}
    $stream=[IO.File]::Open((Get-DesktopPath $Archive),'Open','Read','Read')
    try {
        if ($stream.Length -gt 128MB -or [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData($stream)) -ine $ArchiveSHA256){throw 'ZIP digest mismatch.'}
        [void](New-DesktopDirectory $versions)
        $archives=New-DesktopDirectory (Join-Path $root 'archives')
        $lock=[IO.File]::Open((Join-Path $archives ($ArchiveSHA256+'.lock')),'OpenOrCreate','ReadWrite','None')
        try {
            $cache=Get-DesktopPath (Join-Path $archives ($ArchiveSHA256+'.zip'))
            if(![IO.File]::Exists($cache)){
                $tmp=$cache+'.'+[guid]::NewGuid().ToString('N')+'.tmp'
                try{
                    $stream.Position=0
                    $copy=[IO.File]::Open($tmp,'CreateNew','Write','None')
                    try{$stream.CopyTo($copy);$copy.Flush($true)}finally{$copy.Dispose()}
                    [IO.File]::Move($tmp,$cache)
                }finally{if([IO.File]::Exists($tmp)){[IO.File]::Delete($tmp)}}
            }
            if(![IO.Directory]::Exists((Get-DesktopPath $dest))){
                $stage=New-DesktopDirectory (Join-Path $versions ('stage-'+[guid]::NewGuid().ToString('N')))
                try{
                    $stream.Position=0
                    $zip=[IO.Compression.ZipArchive]::new($stream,'Read',$true)
                    try{Test-DesktopPackageTree $zip $stage $true}finally{$zip.Dispose()}
                    $exe=Get-DesktopPath (Join-Path $stage $rel)
                    if((Get-FileHash -LiteralPath $exe).Hash -ine $p.executableSha256){throw 'Package executable differs from local approval.'}
                    [IO.Directory]::Move($stage,$dest)
                }finally{
                    if([IO.Directory]::Exists($stage)){
                        $checked=Get-DesktopPath $stage
                        if ([IO.Path]::GetDirectoryName($checked) -ine $versions -or [IO.Path]::GetFileName($checked) -cnotmatch '^stage-[0-9a-f]{32}$'){throw 'Unsafe staging path.'}
                        Remove-Item -LiteralPath $checked -Recurse -Force
                    }
                }
            }
            $pin=Open-DesktopImage $p
            $pin.Dispose()
            return [pscustomobject]@{directory=$dest;executablePath=$p.executablePath;archiveSha256=$ArchiveSHA256}
        }finally{$lock.Dispose()}
    }finally{$stream.Dispose()}
}

Export-ModuleMember -Function Install-DesktopPackage,New-DesktopShortcut,Enable-DesktopLogin,Get-DesktopLogin,Disable-DesktopLogin,Start-DesktopLink
