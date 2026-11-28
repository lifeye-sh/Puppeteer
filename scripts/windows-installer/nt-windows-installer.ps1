#Requires -Version 7.2
[CmdletBinding()]
param(
    [Parameter(Mandatory)][ValidateSet('initialize','check','install','upgrade','repair','uninstall','downgrade','reconcile','cancel-handoff','preview-reboot','request-reboot')][string]$Action,
    [Parameter(Mandatory)][ValidateSet('machine','user')][string]$Scope,
    [Parameter(Mandatory)][ValidatePattern('^[a-z][a-z0-9-]{0,47}$')][string]$Product,
    [string]$Definition,
    [string]$Archive
)
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
Import-Module (Join-Path $PSScriptRoot 'InstallerCore.psm1') -Force
Import-Module (Join-Path $PSScriptRoot 'InstallerWindows.psm1') -Force

$store = Get-InstallerStore $Scope
$maintenance = $Action -in 'preview-reboot','request-reboot'
if ($maintenance -and ![IO.Directory]::Exists((Join-Path $store.root ('product-' + $Product)))) { throw 'No locally enrolled software.' }
$root = Open-InstallerDirectory $store $store.root
$directory = Open-InstallerDirectory $store (Join-Path $root ('product-' + $Product))
$policyFile = Join-Path $directory 'policy.json'
if ($Action -eq 'initialize') {
    [ordered]@{policyFile=$policyFile; computer=[Environment]::MachineName; userSid=[Security.Principal.WindowsIdentity]::GetCurrent().User.Value} | ConvertTo-Json
    return
}
Assert-InstallerAccess $store $policyFile
$policyHash = ''
$policy = Read-InstallerJson $policyFile -DigestOut ([ref]$policyHash)
$definitionData = Read-InstallerJson $Definition $policy.definitionSha256
Test-InstallerPolicy $policy $definitionData $policy.definitionSha256 $Product $Scope
$architecture = [Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString().ToLowerInvariant()
$archName = @{x64='amd64'; arm64='arm64'; x86='386'}[$architecture]
if ($definitionData.targetArch -ne $archName -or $policy.computer -ine [Environment]::MachineName) { throw 'Target computer or architecture differs from the approved asset.' }
if ($Scope -eq 'user' -and $policy.userSid -ne [Security.Principal.WindowsIdentity]::GetCurrent().User.Value) { throw 'Wrong target user SID.' }

# Aliases for the same uninstall key share the lock and journal across plans.
$lineage = $policy.member -like '*.msi' ? $policy.upgradeCode : $policy.uninstallKey
$identity = ($policy.registryView + '|' + $lineage).ToUpperInvariant()
$identityHash = [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData([Text.Encoding]::UTF8.GetBytes($identity)))
$stateDir = Join-Path $root ('state-' + $identityHash)
if ($maintenance -and ![IO.File]::Exists((Join-Path $stateDir 'journal.json'))) {
    [ordered]@{action=$Action; state='no_pending_reboot_this_boot'} | ConvertTo-Json
    return
}
$stateDir = Open-InstallerDirectory $store $stateDir
$stateFile = Join-Path $stateDir 'journal.json'
$lockMode = $maintenance ? 'Open' : 'OpenOrCreate'
$lock = [IO.File]::Open((Join-Path $stateDir 'lock'),$lockMode,'ReadWrite','None')
try {
    $journal = $null
    if ([IO.File]::Exists($stateFile)) {
        Assert-InstallerAccess $store $stateFile
        $journal = Read-InstallerJson $stateFile
    }
    $sameApproval = $journal -and $journal.policySha256 -eq $policyHash -and $journal.definitionSha256 -eq $policy.definitionSha256 -and
        $journal.product -ceq $Product -and $journal.scope -ceq $Scope -and $journal.assetId -eq $definitionData.assetId -and
        $journal.planId -eq $definitionData.planId -and $journal.snapshotSha256 -eq $definitionData.snapshotSha256 -and $journal.artifactSha256 -eq $definitionData.artifactSha256
    if ($maintenance) {
        if (!$sameApproval) {
            throw 'Use the original locally approved definition and policy.'
        }
        $decision = Get-InstallerRebootDecision $policy $journal (Get-InstallerBoot) ([DateTimeOffset]::UtcNow)
        if ($Action -eq 'request-reboot' -and $decision -eq 'ready_to_request_reboot') {
            $journal.rebootRequestedAt = [DateTimeOffset]::UtcNow.ToString('o')
            Save-InstallerJournal $stateFile $journal
            # Recheck the time after the durable checkpoint. A failed or
            # interrupted call consumes this attempt and requires local review.
            if ((Get-InstallerWindowTime $policy.maintenanceReboot.endsAtUtc) -le [DateTimeOffset]::UtcNow) { throw 'Maintenance window ended before shutdown.' }
            Request-InstallerMaintenanceReboot
            $decision = 'reboot_requested'
        }
        [ordered]@{planId=$journal.planId; assetId=$journal.assetId; product=$Product; action=$Action; state=$decision} | ConvertTo-Json
        return
    }
    $handoff = $journal -and $journal.state -in 'manual_required','manual_verified','manual_cancelled'
    if ($Action -eq 'cancel-handoff' -and !($sameApproval -and $handoff)) { throw 'No manual handoff matches this local approval.' }
    if ($handoff -and $Action -ne 'check' -and ($Action -in 'reconcile','cancel-handoff' -or $journal.state -eq 'manual_required' -or ($sameApproval -and $Action -eq $journal.action))) {
        if (!$sameApproval) { throw 'Use the original definition and policy to reconcile or cancel this handoff.' }
        if ($policy.member -notlike '*.exe' -or !$policy.Contains('manualOnly') -or !$policy.manualOnly -or $journal.action -notin 'install','upgrade','uninstall' -or $journal.action -notin $policy.actions) {
            throw 'This software approval does not authorize the recorded manual handoff.'
        }
        if ($Action -eq 'cancel-handoff') {
            if ($journal.state -eq 'manual_verified') { throw 'A verified handoff cannot be cancelled.' }
            if ($journal.state -eq 'manual_required') {
                $journal.state = 'manual_cancelled'
                Save-InstallerJournal $stateFile $journal
            }
        } elseif ($Action -eq 'reconcile' -and $journal.state -eq 'manual_required') {
            $installed = Get-InstallerDetection $policy
            $uninstall = $journal.action -eq 'uninstall'
            $matches = $uninstall ? ($null -eq $installed) : ($installed -eq (Get-InstallerVersion $policy.version))
            if ($matches) {
                $journal.state = 'manual_verified'
                $journal.detectedVersion = $uninstall ? $null : $installed.ToString()
                if ($uninstall) { $journal.absenceConfirmed = $true }
                Save-InstallerJournal $stateFile $journal
            }
        } elseif ($Action -ne 'reconcile' -and $Action -ne $journal.action) {
            throw 'Reconcile or cancel the pending handoff before starting another operation.'
        }
        $journal | ConvertTo-Json
        return
    }
    $installed = Get-InstallerDetection $policy
    $pending = $null -ne $journal -and $journal.state -in 'running','reboot_pending','verifying'
    if ($Action -eq 'reconcile' -or $pending) {
        if (!$sameApproval) {
            throw 'Resume using the original locally approved definition and policy.'
        }
        $journal.state = Resolve-InstallerJournal $journal (Get-InstallerBoot) $installed
        $journal.detectedVersion = $installed ? $installed.ToString() : $null
        Save-InstallerJournal $stateFile $journal
        $journal | ConvertTo-Json
        return
    }
    $decision = Get-InstallerDecision $policy $Action $installed
    $manualStart = $decision -eq 'manual_required' -and $policy.member -like '*.exe' -and $Action -in 'install','upgrade','uninstall'
    if ($decision -ne 'ready' -and !$manualStart) {
        [ordered]@{planId=$definitionData.planId; product=$Product; action=$Action; state=$decision; expectedVersion=$policy.version; detectedVersion=($installed ? $installed.ToString() : $null)} | ConvertTo-Json
        return
    }
    if ($journal -and $journal.definitionSha256 -eq $policy.definitionSha256 -and $journal.action -eq $Action) {
        if (!$sameApproval) { throw 'Use a fresh definition for a changed local approval.' }
        $journal | ConvertTo-Json
        return
    }
    if (!$Archive) { throw 'The approved artifact ZIP is required.' }
    $expires = [DateTimeOffset]$definitionData.expiresAt
    if ($expires -le [DateTimeOffset]::UtcNow) { throw 'Export expired. Download and approve a fresh definition before a new operation.' }
    $workDir = Open-InstallerDirectory $store (Join-Path $stateDir ([Guid]::NewGuid().ToString('N')))
    $file = Join-Path $workDir $policy.member
    try {
        Copy-InstallerMember $Archive $file $policy $definitionData
        $pin = [IO.File]::Open($file,'Open','Read','Read')
        try {
            $journal = [ordered]@{planId=$definitionData.planId; assetId=$definitionData.assetId; snapshotSha256=$definitionData.snapshotSha256;
                definitionSha256=$policy.definitionSha256; policySha256=$policyHash; artifactSha256=$definitionData.artifactSha256; product=$Product; scope=$Scope;
                action=$Action; expectedVersion=$policy.version; previousVersion=($installed ? $installed.ToString() : $null);
                detectedVersion=$null; boot=(Get-InstallerBoot); state='running'; exitCode=$null; updatedAt=$null}
            if ($manualStart) {
                Assert-InstallerSignature $file $policy
                $journal.state = 'manual_required'
                $journal.detectedVersion = $journal.previousVersion
            } else {
                $info = New-InstallerProcess $file $Action $policy
            }
            if ($expires -le [DateTimeOffset]::UtcNow) { throw 'Export expired during package validation.' }
            Save-InstallerJournal $stateFile $journal
            if ($manualStart) {
                $journal | ConvertTo-Json
                return
            }
            try { $process = [Diagnostics.Process]::Start($info) }
            catch {
                $journal.state = 'failed_to_start'
                Save-InstallerJournal $stateFile $journal
                throw
            }
            try { $process.WaitForExit(); $journal.exitCode = $process.ExitCode }
            finally { $process.Dispose() }
            $journal.state = Get-InstallerExitState $policy $journal.exitCode
            Save-InstallerJournal $stateFile $journal
            $installed = Get-InstallerDetection $policy
            $journal.detectedVersion = $installed ? $installed.ToString() : $null
            $journal.state = Resolve-InstallerJournal $journal (Get-InstallerBoot) $installed
            Save-InstallerJournal $stateFile $journal
            $journal | ConvertTo-Json
        } finally { $pin.Dispose() }
    } finally {
        if ([IO.File]::Exists($file)) { [IO.File]::Delete($file) }
        # A vendor installer may leave diagnostic files. Preserve them.
        if ([IO.Directory]::GetFileSystemEntries($workDir).Length -eq 0) { [IO.Directory]::Delete($workDir,$false) }
    }
} finally { $lock.Dispose() }
