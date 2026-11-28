#Requires -Version 7.2
param([string]$ReceiptFixtureDirectory)
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
Import-Module (Join-Path $PSScriptRoot 'InstallerCore.psm1') -Force
Import-Module (Join-Path $PSScriptRoot 'InstallerWindows.psm1') -Force
function Equal($actual,$expected) {
    if ($actual -ne $expected) { throw "Expected $expected, got $actual." }
}
function Rejected([scriptblock]$Operation) {
    try { & $Operation } catch { return }
    throw 'Expected refusal.'
}
function Assert-FixtureReceipt([string]$File,[string]$Name,[bool]$Maintenance,[switch]$Manual,[switch]$Absent) {
    $required = @('planId','assetId','snapshotSha256','definitionSha256','policySha256','artifactSha256','product','scope','action','expectedVersion','previousVersion','detectedVersion','boot','state','exitCode','updatedAt')
    if ($Maintenance) { $required += 'rebootRequestedAt' }
    if ($Absent) { $required += 'absenceConfirmed' }
    $json = [Text.Json.JsonDocument]::Parse([IO.File]::ReadAllText($File))
    try {
        $properties = @($json.RootElement.EnumerateObject())
        Equal $properties.Count $required.Count
        foreach ($item in $properties) {
            if ($item.Name -notin $required) { throw 'Unexpected installer observation property.' }
            $kind = $item.Value.ValueKind.ToString()
            if ($item.Name -eq 'exitCode') { Equal $kind ($Manual ? 'Null' : 'Number') }
            elseif ($item.Name -eq 'absenceConfirmed') { Equal $kind True }
            elseif ($Absent -and $item.Name -eq 'detectedVersion') { Equal $kind Null }
            elseif ($item.Name -in 'previousVersion','detectedVersion' -and $kind -eq 'Null') { continue }
            else { Equal $kind String }
        }
    } finally { $json.Dispose() }
    if ($ReceiptFixtureDirectory) {
        [IO.File]::Copy($File,(Join-Path $ReceiptFixtureDirectory ($Name+'.json')),$false)
    }
}
$serial = [guid]::NewGuid().ToString('N')
$tmpRoot = [IO.Path]::GetFullPath([IO.Path]::GetTempPath())
$tmp = [IO.Path]::Combine($tmpRoot,'nt-pdr14-'+$serial)
$null = [IO.Directory]::CreateDirectory($tmp)
try {
    $product = [guid]::NewGuid().ToString('B')
    $family = [guid]::NewGuid().ToString('B')
    $id = [guid]::NewGuid().ToString()
    $digest = 'a' * 64
    $policy = @{format='nt-local-software-policy-v1'; product='fixture'; scope='user'; publisher='NT acceptance'; version='2.0';
        assetId=$id; registryView='Registry64'; uninstallKey=$product; upgradeCode=$family; member='fixture.msi';
        memberSha256=$digest; definitionSha256=$digest; actions=@('install','repair','upgrade','uninstall','downgrade')}
    $def = @{format='nt-windows-installer-v1'; artifactId=$id; assetId=$id; projectId=$id; unitId=$id; planId=$id; artifactSha256=$digest; snapshotSha256=$digest; targetArch='amd64'}
    Test-InstallerPolicy $policy $def $digest fixture user
    Rejected { Test-InstallerPolicy $policy $def ('b'*64) fixture user }
    Rejected { Test-InstallerPolicy $policy $def $digest fixture machine }
    $old = Get-InstallerVersion '1.9'
    $current = Get-InstallerVersion '2.0.0'
    $newer = Get-InstallerVersion '2.1'
    Equal (Get-InstallerDecision $policy install $null) ready
    Equal (Get-InstallerDecision $policy install $current) already_installed
    Equal (Get-InstallerDecision $policy check $old) version_drift
    Equal (Get-InstallerDecision $policy upgrade $old) ready
    Equal (Get-InstallerDecision $policy downgrade $newer) ready
    Equal (Get-InstallerDecision $policy repair $current) ready
    Equal (Get-InstallerDecision $policy uninstall $current) ready
    Equal (Get-InstallerDecision $policy uninstall $null) already_absent
    Rejected { Get-InstallerDecision $policy install $old }
    Rejected { Get-InstallerDecision $policy upgrade $newer }
    Rejected { Get-InstallerDecision $policy downgrade $old }
    Rejected { Get-InstallerDecision $policy uninstall $old }
    Equal (Get-InstallerExitState $policy 3010) reboot_pending
    Equal (Get-InstallerExitState $policy 1641) reboot_pending
    Equal (Get-InstallerExitState $policy 1603) failed
    $journal = @{state='reboot_pending'; action='install'; boot='boot-a'; expectedVersion='2.0'; updatedAt=$null}
    Equal (Resolve-InstallerJournal $journal boot-a $current) reboot_pending
    Equal (Resolve-InstallerJournal $journal boot-b $old) detection_failed
    Equal (Resolve-InstallerJournal $journal boot-b $current) succeeded
    $journal.state = 'running'
    Equal (Resolve-InstallerJournal $journal boot-a $current) running
    Equal (Resolve-InstallerJournal $journal boot-b $current) recovered_by_detection
    $journal.state = 'verifying'; $journal.action = 'uninstall'
    Equal (Resolve-InstallerJournal $journal boot-a $current) detection_failed
    Equal (Resolve-InstallerJournal $journal boot-a $null) succeeded
    $file = Join-Path $tmp 'journal.json'
    Save-InstallerJournal $file $journal
    $journal.state = 'succeeded'
    Save-InstallerJournal $file $journal
    Equal (Read-InstallerJson $file).state succeeded
    Rejected { Read-InstallerJson $file $digest }
    # Build a tiny local MSI metadata fixture. Inspect it without installing.
    $msi = Join-Path $tmp 'fixture.msi'
    $com = New-Object -ComObject WindowsInstaller.Installer
    $db = $com.OpenDatabase($msi,3)
    $q = [char]96
    $create = $db.OpenView("CREATE TABLE "+$q+"Property"+$q+" ("+$q+"Property"+$q+" CHAR(72) NOT NULL, "+$q+"Value"+$q+" CHAR(0) NOT NULL PRIMARY KEY "+$q+"Property"+$q+")")
    $create.Execute(); $create.Close()
    [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($create)
    $fields = @{ProductCode=$product; UpgradeCode=$family; ProductVersion='2.0'; Manufacturer='NT acceptance'}
    foreach ($name in $fields.Keys) {
        $query = $db.OpenView("INSERT INTO "+$q+"Property"+$q+" ("+$q+"Property"+$q+","+$q+"Value"+$q+") VALUES ('"+$name+"','"+$fields[$name]+"')")
        $query.Execute(); $query.Close()
        [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($query)
    }
    $db.Commit()
    [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($db)
    [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($com)
    $info = New-InstallerProcess $msi install $policy
    Equal $info.ArgumentList[0] '/i'
    Equal $info.ArgumentList.Contains('/norestart') $true
    Equal $info.ArgumentList.Contains('MSIINSTALLPERUSER=1') $true
    Equal (New-InstallerProcess $msi uninstall $policy).ArgumentList[1] $product
    $policy.publisher = 'Other publisher'
    Rejected { New-InstallerProcess $msi install $policy }
    $policy.publisher = 'NT acceptance'
    Equal (Get-InstallerDetection $policy) $null
    # A listed but unreadable registry path and a failed enumeration are both
    # inconclusive. These read-only doubles never create registry entries.
    $registry = Get-Module InstallerWindows
    $unreadable = [pscustomobject]@{}
    $unreadable | Add-Member ScriptMethod GetSubKeyNames { return @('SOFTWARE') }
    $unreadable | Add-Member ScriptMethod OpenSubKey { param($name,$writable) return $null }
    Rejected { & $registry { param($key,$product) Assert-InstallerKeyAbsent $key $product } $unreadable $product }
    $unreadable | Add-Member ScriptMethod GetSubKeyNames { throw [UnauthorizedAccessException]::new() } -Force
    Rejected { & $registry { param($key,$product) Assert-InstallerKeyAbsent $key $product } $unreadable $product }
    if (!(Get-InstallerBoot)) { throw 'Native boot identity missing.' }
    # Compile a harmless EXE which checks distinct argv and returns a vendor
    # reboot code. It has no registry, filesystem, service, or reboot actions.
    $cs = Join-Path $tmp 'fixture.cs'
    $exe = Join-Path $tmp 'fixture.exe'
    [IO.File]::WriteAllText($cs,'class Fixture { static int Main(string[] a) { if (a.Length != 2 || a[1] != "one argument") return 7; switch (a[0]) { case "/silent": return 42; case "/ok": return 0; default: return 1603; } } }')
    $compiler = Join-Path ([Environment]::GetFolderPath('Windows')) 'Microsoft.NET/Framework64/v4.0.30319/csc.exe'
    & $compiler /nologo /target:exe ("/out:"+$exe) $cs
    if ($LASTEXITCODE -ne 0) { throw 'Fixture compilation failed.' }
    $zipFile = Join-Path $tmp 'artifact.zip'
    $zip = [IO.Compression.ZipFile]::Open($zipFile,'Create')
    try { [void][IO.Compression.ZipFileExtensions]::CreateEntryFromFile($zip,$exe,'fixture.exe') } finally { $zip.Dispose() }
    $def.artifactSha256 = (Get-FileHash $zipFile).Hash
    $policy.member = 'fixture.exe'; $policy.memberSha256 = (Get-FileHash $exe).Hash
    $policy.actions = @('install'); $policy.arguments = @{install=@('/silent','one argument')}
    $policy.silentNoRestart = $true; $policy.successCodes = @(0); $policy.rebootCodes = @(42)
    Test-InstallerPolicy $policy $def $digest fixture user
    Rejected { Get-InstallerDecision $policy uninstall $current }
    $policy.manualOnly = $true
    Equal (Get-InstallerDecision $policy install $null) manual_required
    Equal (Get-InstallerDecision $policy install $current) already_installed
    Rejected { Get-InstallerDecision $policy install $old }
    Rejected { New-InstallerProcess $exe install $policy }
    $policy.manualOnly = 'true'
    Rejected { Test-InstallerPolicy $policy $def $digest fixture user }
    $policy.manualOnly = $false
    $payload = Join-Path $tmp 'extracted.exe'
    Copy-InstallerMember $zipFile $payload $policy $def
    $proc = [Diagnostics.Process]::Start((New-InstallerProcess $payload install $policy))
    try { $proc.WaitForExit(); Equal (Get-InstallerExitState $policy $proc.ExitCode) reboot_pending } finally { $proc.Dispose() }
    # Exercise the same protected state directory and command used by operators
    # with a random software identity. The EXE never changes the registry.
    $entry = Join-Path $PSScriptRoot 'nt-windows-installer.ps1'
    $identity = [Security.Principal.WindowsIdentity]::GetCurrent()
    $elevated = [Security.Principal.WindowsPrincipal]::new($identity).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
    $scope = $elevated ? 'machine' : 'user'
    $label = 'pdr14test-'+$serial
    $store = Get-InstallerStore $scope
    $hadRoot = [IO.Directory]::Exists($store.root)
    $enrolled = & $entry -Action initialize -Scope $scope -Product $label | ConvertFrom-Json
    $policyPath = $enrolled.policyFile
    $testPolicyDir = [IO.Path]::GetDirectoryName($policyPath)
    $familyKey = ($policy.registryView+'|'+$product).ToUpperInvariant()
    $stateName = 'state-'+[Convert]::ToHexString([Security.Cryptography.SHA256]::HashData([Text.Encoding]::UTF8.GetBytes($familyKey)))
    $testStateDir = Join-Path $store.root $stateName
    try {
        $def.expiresAt = [DateTimeOffset]::UtcNow.AddMinutes(10).ToString('o')
        $arch = [Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()
        $def.targetArch = @{X64='amd64'; Arm64='arm64'; X86='386'}[$arch]
        $definitionPath = Join-Path $tmp 'definition.json'
        [IO.File]::WriteAllText($definitionPath,($def | ConvertTo-Json))
        $policy.computer = $enrolled.computer; $policy.userSid = $enrolled.userSid
        $policy.scope = $scope; $policy.product = $label
        $policy.definitionSha256 = (Get-FileHash $definitionPath).Hash
        [IO.File]::WriteAllText($policyPath,($policy | ConvertTo-Json))
        $params = @{Scope=$scope; Product=$label; Definition=$definitionPath}
        Equal ((& $entry @params -Action check | ConvertFrom-Json).state) absent
        $applied = & $entry @params -Action install -Archive $zipFile | ConvertFrom-Json
        Equal $applied.state reboot_pending
        Equal $applied.exitCode 42
        Equal ((& $entry @params -Action reconcile | ConvertFrom-Json).state) reboot_pending
        Equal ((& $entry @params -Action install -Archive $zipFile | ConvertFrom-Json).state) reboot_pending

        # Keep the real CLI, packaging, ACL checks, exclusive journal and EXE.
        # Substitute only the two read-only OS observations in a private test
        # copy of the module to exercise product drift and distinct boots.
        $fixtureDir = [IO.Directory]::CreateDirectory((Join-Path $tmp 'host-fixture')).FullName
        $fixtureEntry = Join-Path $fixtureDir 'nt-windows-installer.ps1'
        [IO.File]::Copy($entry,$fixtureEntry)
        [IO.File]::Copy((Join-Path $PSScriptRoot 'InstallerCore.psm1'),(Join-Path $fixtureDir 'InstallerCore.psm1'))
        $nativeSource = [IO.File]::ReadAllText((Join-Path $PSScriptRoot 'InstallerWindows.psm1'))
        $observers = @'

function Get-InstallerDetection($Policy) {
    $path = Join-Path $PSScriptRoot 'version.txt'
    $values = [IO.File]::ReadAllLines($path)
    if ($values.Length -gt 1) { [IO.File]::WriteAllLines($path,$values[1..($values.Length-1)]) }
    if ($values[0] -eq 'absent') { return $null }
    return Get-InstallerVersion $values[0]
}
function Get-InstallerBoot { return [IO.File]::ReadAllText((Join-Path $PSScriptRoot 'boot.txt')) }
function Get-InstallerStore([string]$Scope) {
    return [IO.File]::ReadAllText((Join-Path $PSScriptRoot 'store.json')) | ConvertFrom-Json -AsHashtable
}
function Request-InstallerMaintenanceReboot {
    [IO.File]::AppendAllText((Join-Path $PSScriptRoot 'reboot-fixture.txt'),'requested;')
}
Export-ModuleMember -Function Get-InstallerDetection,Get-InstallerBoot,Get-InstallerStore,Request-InstallerMaintenanceReboot
'@
        [IO.File]::WriteAllText((Join-Path $fixtureDir 'InstallerWindows.psm1'),$nativeSource+$observers)
        [IO.File]::WriteAllText((Join-Path $fixtureDir 'store.json'),($store | ConvertTo-Json))
        $bootFile = Join-Path $fixtureDir 'boot.txt'
        $versionFile = Join-Path $fixtureDir 'version.txt'
        $journalFile = Join-Path $testStateDir 'journal.json'
        Assert-FixtureReceipt $journalFile 'actual-native-reboot-pending' $false
        $receipt = [IO.File]::ReadAllText($journalFile)
        $firstBoot = [long]($receipt | ConvertFrom-Json).boot
        $fixtureBoot = ($firstBoot + [TimeSpan]::TicksPerHour).ToString()
        $nextBoot = ($firstBoot + 2 * [TimeSpan]::TicksPerHour).ToString()
        [IO.File]::WriteAllText($bootFile,$fixtureBoot)
        [IO.File]::WriteAllText($versionFile,'1.9')
        Equal ((& $fixtureEntry @params -Action reconcile | ConvertFrom-Json).state) detection_failed
        [IO.File]::WriteAllText($journalFile,$receipt)
        [IO.File]::WriteAllText($versionFile,'2.0')
        Equal ((& $fixtureEntry @params -Action reconcile | ConvertFrom-Json).state) succeeded
        function Set-FixtureAuthorization([string]$Allowed,[string]$Switch) {
            $def.planId = [guid]::NewGuid().ToString()
            [IO.File]::WriteAllText($definitionPath,($def | ConvertTo-Json))
            $policy.definitionSha256 = (Get-FileHash $definitionPath).Hash
            $policy.actions = @($Allowed)
            $policy.arguments = @{$Allowed=@($Switch,'one argument')}
            [IO.File]::WriteAllText($policyPath,($policy | ConvertTo-Json))
        }
        Set-FixtureAuthorization downgrade '/ok'
        [IO.File]::WriteAllLines($versionFile,@('3.0','2.0'))
        $down = & $fixtureEntry @params -Action downgrade -Archive $zipFile | ConvertFrom-Json
        Equal $down.state succeeded
        Equal $down.previousVersion '3.0.0.0'
        Equal $down.detectedVersion '2.0.0.0'
        Rejected { & $fixtureEntry @params -Action uninstall -Archive $zipFile }
        Set-FixtureAuthorization uninstall '/ok'
        [IO.File]::WriteAllText($versionFile,'2.1')
        Rejected { & $fixtureEntry @params -Action uninstall -Archive $zipFile }
        [IO.File]::WriteAllLines($versionFile,@('2.0','absent'))
        $removed = & $fixtureEntry @params -Action uninstall -Archive $zipFile | ConvertFrom-Json
        Equal $removed.state succeeded
        Equal $removed.detectedVersion $null
        Equal ((& $fixtureEntry @params -Action uninstall -Archive $zipFile | ConvertFrom-Json).state) already_absent
        Set-FixtureAuthorization install '/error'
        $failed = & $fixtureEntry @params -Action install -Archive $zipFile | ConvertFrom-Json
        Equal $failed.state failed
        Equal $failed.exitCode 1603
        Equal ((& $fixtureEntry @params -Action reconcile | ConvertFrom-Json).state) failed
        $params.Scope = 'machine'
        $policy.scope = 'machine'
        $policy.maintenanceReboot = @{startsAtUtc=[datetime]::UtcNow.AddMinutes(-5).ToString('o'); endsAtUtc=[datetime]::UtcNow.AddMinutes(5).ToString('o')}
        Set-FixtureAuthorization install '/silent'
        Equal ((& $fixtureEntry @params -Action install -Archive $zipFile | ConvertFrom-Json).state) reboot_pending
        $beforePreview = (Get-FileHash $journalFile).Hash
        Equal ((& $fixtureEntry @params -Action preview-reboot | ConvertFrom-Json).state) ready_to_request_reboot
        Equal (Get-FileHash $journalFile).Hash $beforePreview
        $pending = Read-InstallerJson $journalFile
        Equal (Get-InstallerRebootDecision $policy $pending $fixtureBoot ([DateTimeOffset]::UtcNow.AddHours(-1))) before_maintenance_window
        Equal (Get-InstallerRebootDecision $policy $pending $fixtureBoot ([DateTimeOffset]::UtcNow.AddHours(1))) maintenance_window_closed
        Equal (Get-InstallerRebootDecision $policy $pending $nextBoot ([DateTimeOffset]::UtcNow)) no_pending_reboot_this_boot
        $userPolicy = $policy.Clone(); $userPolicy.scope = 'user'
        Equal (Get-InstallerRebootDecision $userPolicy $pending $fixtureBoot ([DateTimeOffset]::UtcNow)) manual_reboot
        $manualPolicy = $policy.Clone(); $manualPolicy.Remove('maintenanceReboot')
        Equal (Get-InstallerRebootDecision $manualPolicy $pending $fixtureBoot ([DateTimeOffset]::UtcNow)) manual_reboot
        Equal ((& $fixtureEntry @params -Action request-reboot | ConvertFrom-Json).state) reboot_requested
        Assert-FixtureReceipt $journalFile 'maintenance-checkpoint' $true
        Equal ((& $fixtureEntry @params -Action request-reboot | ConvertFrom-Json).state) reboot_already_requested
        Equal ([IO.File]::ReadAllText((Join-Path $fixtureDir 'reboot-fixture.txt'))) 'requested;'
        [IO.File]::WriteAllText($bootFile,$nextBoot)
        [IO.File]::WriteAllText($versionFile,'2.0')
        Equal ((& $fixtureEntry @params -Action reconcile | ConvertFrom-Json).state) succeeded
        Assert-FixtureReceipt $journalFile 'confirmed-after-boot' $true
        Equal ((& $fixtureEntry @params -Action preview-reboot | ConvertFrom-Json).state) no_pending_reboot_this_boot

        $beforeHandoff = (Get-FileHash $journalFile).Hash
        Rejected { & $fixtureEntry @params -Action cancel-handoff }
        $params.Scope = $scope
        $policy.scope = $scope
        if ($scope -eq 'user') { $policy.Remove('maintenanceReboot') }
        $policy.manualOnly = $true
        Set-FixtureAuthorization install '/unused'
        $policy.Remove('arguments')
        [IO.File]::WriteAllText($policyPath,($policy | ConvertTo-Json))
        Equal ((& $fixtureEntry @params -Action install | ConvertFrom-Json).state) already_installed
        [IO.File]::WriteAllText($versionFile,'absent')
        Rejected { & $fixtureEntry @params -Action install }
        Rejected { & $fixtureEntry @params -Action install -Archive $exe }
        $policy.signerThumbprint = 'a' * 40
        [IO.File]::WriteAllText($policyPath,($policy | ConvertTo-Json))
        Rejected { & $entry @params -Action install -Archive $zipFile }
        $policy.Remove('signerThumbprint')
        [IO.File]::WriteAllText($policyPath,($policy | ConvertTo-Json))
        Equal (Get-FileHash $journalFile).Hash $beforeHandoff
        # Start the handoff against the actual host registry; stage the later version change.
        $handoff = & $entry @params -Action install -Archive $zipFile | ConvertFrom-Json
        Equal $handoff.state manual_required
        Equal $handoff.previousVersion $null
        Equal $handoff.detectedVersion $null
        Assert-FixtureReceipt $journalFile 'manual-install-required' $false -Manual
        $waitingDigest = (Get-FileHash $journalFile).Hash
        [IO.File]::WriteAllText($versionFile,'1.9')
        Equal ((& $fixtureEntry @params -Action reconcile | ConvertFrom-Json).state) manual_required
        $originalPolicy = [IO.File]::ReadAllText($policyPath)
        $originalDefinition = [IO.File]::ReadAllText($definitionPath)
        $def.assetId = [guid]::NewGuid().ToString()
        $policy.assetId = $def.assetId
        $policy.manualOnly = $false
        Set-FixtureAuthorization install '/ok'
        Rejected { & $fixtureEntry @params -Action reconcile }
        Rejected { & $fixtureEntry @params -Action cancel-handoff }
        Rejected { & $fixtureEntry @params -Action install -Archive $zipFile }
        [IO.File]::WriteAllText($policyPath,$originalPolicy)
        [IO.File]::WriteAllText($definitionPath,$originalDefinition)
        $def.assetId = $id
        $policy.assetId = $id
        $policy.manualOnly = $true
        [IO.File]::WriteAllText($versionFile,'2.0')
        Equal ((& $fixtureEntry @params -Action check | ConvertFrom-Json).state) installed
        Equal ((& $fixtureEntry @params -Action install | ConvertFrom-Json).state) manual_required
        Equal ((& $fixtureEntry @params -Action request-reboot | ConvertFrom-Json).state) ($scope -eq 'machine' ? 'no_pending_reboot_this_boot' : 'manual_reboot')
        Equal (Get-FileHash $journalFile).Hash $waitingDigest
        $verified = & $fixtureEntry @params -Action reconcile | ConvertFrom-Json
        Equal $verified.state manual_verified
        Equal $verified.previousVersion $null
        Equal $verified.detectedVersion '2.0.0.0'
        Equal $verified.boot $handoff.boot
        Assert-FixtureReceipt $journalFile 'manual-install-verified' $false -Manual
        $verifiedDigest = (Get-FileHash $journalFile).Hash
        [IO.File]::WriteAllText($versionFile,'1.8')
        Equal ((& $fixtureEntry @params -Action reconcile | ConvertFrom-Json).detectedVersion) '2.0.0.0'
        Rejected { & $fixtureEntry @params -Action cancel-handoff }
        Equal (Get-FileHash $journalFile).Hash $verifiedDigest

        Set-FixtureAuthorization upgrade '/unused'
        [IO.File]::WriteAllText($versionFile,'2.1')
        Rejected { & $fixtureEntry @params -Action upgrade -Archive $zipFile }
        [IO.File]::WriteAllText($versionFile,'1.8')
        $upgrade = & $fixtureEntry @params -Action upgrade -Archive $zipFile | ConvertFrom-Json
        Equal $upgrade.state manual_required
        Equal $upgrade.previousVersion '1.8.0.0'
        Equal $upgrade.detectedVersion $upgrade.previousVersion
        Assert-FixtureReceipt $journalFile 'manual-upgrade-required' $false -Manual
        [IO.File]::WriteAllText($versionFile,'2.0')
        $cancelled = & $fixtureEntry @params -Action cancel-handoff | ConvertFrom-Json
        Equal $cancelled.state manual_cancelled
        Equal $cancelled.previousVersion $upgrade.previousVersion
        Equal $cancelled.detectedVersion $upgrade.detectedVersion
        Assert-FixtureReceipt $journalFile 'manual-upgrade-cancelled' $false -Manual
        $cancelledDigest = (Get-FileHash $journalFile).Hash
        Equal ((& $fixtureEntry @params -Action cancel-handoff | ConvertFrom-Json).state) manual_cancelled
        Equal ((& $fixtureEntry @params -Action upgrade | ConvertFrom-Json).state) manual_cancelled
        Equal ((& $fixtureEntry @params -Action reconcile | ConvertFrom-Json).state) manual_cancelled
        Equal (Get-FileHash $journalFile).Hash $cancelledDigest
        Set-FixtureAuthorization repair '/unused'
        $simple = & $fixtureEntry @params -Action repair | ConvertFrom-Json
        Equal $simple.state manual_required
        Equal ($simple.PSObject.Properties.Name -contains 'policySha256') $false
        Equal (Get-FileHash $journalFile).Hash $cancelledDigest

        Set-FixtureAuthorization uninstall '/unused'
        $policy.Remove('arguments')
        [IO.File]::WriteAllText($policyPath,($policy | ConvertTo-Json))
        [IO.File]::WriteAllText($versionFile,'2.1')
        Rejected { & $fixtureEntry @params -Action uninstall -Archive $zipFile }
        [IO.File]::WriteAllText($versionFile,'absent')
        Equal ((& $fixtureEntry @params -Action uninstall | ConvertFrom-Json).state) already_absent
        Equal (Get-FileHash $journalFile).Hash $cancelledDigest
        [IO.File]::WriteAllText($versionFile,'2.0')
        Rejected { & $fixtureEntry @params -Action uninstall -Archive $exe }
        $handoff = & $fixtureEntry @params -Action uninstall -Archive $zipFile | ConvertFrom-Json
        Equal $handoff.state manual_required
        Equal $handoff.previousVersion '2.0.0.0'
        Equal $handoff.detectedVersion $handoff.previousVersion
        Assert-FixtureReceipt $journalFile 'manual-uninstall-required' $false -Manual
        $pendingRemoval = [IO.File]::ReadAllText($journalFile)
        $pendingDigest = (Get-FileHash $journalFile).Hash
        foreach ($version in '2.0','2.1') {
            [IO.File]::WriteAllText($versionFile,$version)
            Equal ((& $fixtureEntry @params -Action reconcile | ConvertFrom-Json).state) manual_required
            Equal ((& $fixtureEntry @params -Action uninstall | ConvertFrom-Json).state) manual_required
        }
        [IO.File]::WriteAllText($versionFile,'unknown')
        Rejected { & $fixtureEntry @params -Action reconcile }
        Equal (Get-FileHash $journalFile).Hash $pendingDigest
        $cancelled = & $fixtureEntry @params -Action cancel-handoff | ConvertFrom-Json
        Equal $cancelled.state manual_cancelled
        Equal $cancelled.detectedVersion $handoff.detectedVersion
        Assert-FixtureReceipt $journalFile 'manual-uninstall-cancelled' $false -Manual
        Equal ((& $fixtureEntry @params -Action reconcile | ConvertFrom-Json).state) manual_cancelled

        # Exercise the other terminal branch of the same test handoff. The native
        # registry lookup reads the random fixture identity, which was never installed.
        [IO.File]::WriteAllText($journalFile,$pendingRemoval)
        $verified = & $entry @params -Action reconcile | ConvertFrom-Json
        Equal $verified.state manual_verified
        Equal $verified.previousVersion $handoff.previousVersion
        Equal $verified.detectedVersion $null
        Assert-FixtureReceipt $journalFile 'manual-uninstall-verified' $false -Manual -Absent
        $verifiedDigest = (Get-FileHash $journalFile).Hash
        [IO.File]::WriteAllText($versionFile,'2.0')
        Equal ((& $fixtureEntry @params -Action reconcile | ConvertFrom-Json).state) manual_verified
        Rejected { & $fixtureEntry @params -Action cancel-handoff }
        Equal (Get-FileHash $journalFile).Hash $verifiedDigest
        $policy.manualOnly = $false
    } finally {
        foreach ($pair in @(@($testPolicyDir,('product-'+$label)),@($testStateDir,$stateName))) {
            if (![IO.Directory]::Exists($pair[0])) { continue }
            $candidate = (Resolve-Path -LiteralPath $pair[0]).ProviderPath
            if ([IO.Path]::GetDirectoryName($candidate) -ne $store.root -or [IO.Path]::GetFileName($candidate) -ne $pair[1]) { throw 'Unexpected test store path.' }
            Remove-Item -LiteralPath $candidate -Recurse -Force
        }
        if (!$hadRoot -and [IO.Directory]::GetFileSystemEntries($store.root).Length -eq 0) { [IO.Directory]::Delete($store.root,$false) }
    }
    $policy.product = 'fixture'; $policy.scope = 'user'; $policy.definitionSha256 = $digest
    $policy.Remove('maintenanceReboot')
    $policy.memberSha256 = $digest
    Rejected { Copy-InstallerMember $zipFile (Join-Path $tmp 'bad.exe') $policy $def }
    $policy.rebootCodes = @(0)
    Rejected { Test-InstallerPolicy $policy $def $digest fixture user }
    'PASS: native MSI/EXE dispatch, boot reconciliation, manual handoff verification and cancellation, policy binding and immutable terminal receipts.'
} finally {
    $resolved = (Resolve-Path -LiteralPath $tmp).ProviderPath
    if ([IO.Path]::GetDirectoryName($resolved).TrimEnd('\') -ne $tmpRoot.TrimEnd('\') -or [IO.Path]::GetFileName($resolved) -ne ('nt-pdr14-'+$serial)) {
        throw 'Unexpected fixture root.'
    }
    Remove-Item -LiteralPath $resolved -Recurse -Force
}
