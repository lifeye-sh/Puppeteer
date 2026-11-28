#Requires -Version 7.2
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

function Read-InstallerJson([string]$Path, [string]$ExpectedDigest, [ref]$DigestOut) {
    $item = Get-Item -LiteralPath $Path
    if ($item.PSIsContainer -or $item.Length -gt 16384 -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
        throw 'Expected a small, regular JSON file.'
    }
    $stream = [IO.File]::Open($item.FullName,'Open','Read','Read')
    try {
        if ($stream.Length -gt 16384) { throw 'JSON document exceeds the size limit.' }
        $reader = [IO.BinaryReader]::new($stream)
        try { $bytes = $reader.ReadBytes([int]$stream.Length) } finally { $reader.Dispose() }
    } finally { $stream.Dispose() }
    $digest = [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData($bytes))
    if ($ExpectedDigest -and $digest -ne $ExpectedDigest) {
        throw 'JSON file differs from the locally approved bytes.'
    }
    if ($null -ne $DigestOut) { $DigestOut.Value = $digest }
    $document = [Text.Encoding]::UTF8.GetString($bytes).TrimStart([char]0xFEFF) | ConvertFrom-Json -AsHashtable -Depth 8
    if ($document -isnot [Collections.IDictionary]) { throw 'Expected a JSON object.' }
    return $document
}

function Get-InstallerVersion([string]$Text) {
    if ($Text -notmatch '^\d{1,9}(\.\d{1,9}){1,3}$') { throw 'A numeric product version with 2 to 4 components is required.' }
    $parts = @($Text.Split('.'))
    while ($parts.Count -lt 4) { $parts += '0' }
    return [Version]($parts -join '.')
}

function Test-InstallerPolicy($Policy, $Definition, [string]$Digest, [string]$Product, [string]$Scope) {
    if ($Definition.format -ne 'nt-windows-installer-v1' -or $Policy.format -ne 'nt-local-software-policy-v1' -or
        $Policy.definitionSha256 -notmatch '^[a-fA-F0-9]{64}$' -or $Digest -ne $Policy.definitionSha256 -or
        $Definition.artifactSha256 -notmatch '^[a-fA-F0-9]{64}$' -or $Definition.snapshotSha256 -notmatch '^[a-fA-F0-9]{64}$' -or
        $Policy.memberSha256 -notmatch '^[a-fA-F0-9]{64}$' -or $Policy.product -cne $Product -or $Policy.scope -cne $Scope -or
        $Policy.assetId -ne $Definition.assetId -or $Definition.targetArch -notin 'amd64','arm64','386' -or
        $Policy.registryView -notin 'Registry32','Registry64' -or
        $Policy.uninstallKey -notmatch '^(\{[a-fA-F0-9-]{36}\}|[a-zA-Z0-9][a-zA-Z0-9 ._-]{0,99})$' -or
        [string]::IsNullOrWhiteSpace($Policy.publisher) -or $Policy.publisher.Length -gt 200) { throw 'Local authorization or installation definition mismatch.' }
    foreach ($key in 'assetId','planId','projectId','unitId','artifactId') {
        if ([guid]::ParseExact($Definition[$key],'D') -eq [guid]::Empty) { throw 'Invalid frozen identifier.' }
    }
    [void](Get-InstallerVersion $Policy.version)
    if ($Policy.Contains('manualOnly') -and $Policy.manualOnly -isnot [bool]) { throw 'manualOnly must be a boolean.' }
    if ($Policy.Contains('maintenanceReboot')) {
        if ($Scope -ne 'machine' -or $Policy.maintenanceReboot -isnot [Collections.IDictionary]) { throw 'Only machine policies can authorize a maintenance reboot.' }
        $windowStart = Get-InstallerWindowTime $Policy.maintenanceReboot.startsAtUtc
        $windowEnd = Get-InstallerWindowTime $Policy.maintenanceReboot.endsAtUtc
        if ($windowEnd -le $windowStart) { throw 'Invalid maintenance window.' }
    }
    if ($Policy.member -notmatch '^[a-zA-Z0-9][a-zA-Z0-9_-]{0,100}\.(exe|msi)$' -or $Policy.member -match '^(CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9])\.') {
        throw 'Expected one standalone MSI or EXE.'
    }
    if ($Policy.Contains('signerThumbprint') -and $Policy.signerThumbprint -notmatch '^[a-fA-F0-9]{40}$') { throw 'Invalid signer thumbprint.' }
    $actions = @($Policy.actions)
    if ($Policy.actions -isnot [array] -or !$actions.Count -or @($actions | Where-Object { $_ -cnotin 'install','upgrade','repair','uninstall','downgrade' }).Count) {
        throw 'Local policy must name its allowed operations.'
    }
    $msi = $Policy.member.EndsWith('.msi',[StringComparison]::OrdinalIgnoreCase)
    if ($msi) {
        if ($Policy.uninstallKey -notmatch '^\{[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}\}$') { throw 'MSI detection requires its exact ProductCode.' }
        if ($Policy.upgradeCode -notmatch '^\{[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}\}$') { throw 'MSI requires a locally approved UpgradeCode.' }
    } else {
        if ($Policy.Contains('manualOnly') -and $Policy.manualOnly -eq $true) { return }
        if ($Policy.silentNoRestart -isnot [bool] -or !$Policy.silentNoRestart) { throw 'EXE requires local confirmation of unattended execution without automatic restart.' }
        foreach ($action in $actions) {
            $argsForAction = $Policy.arguments[$action]
            if ($argsForAction -isnot [array] -or !$argsForAction.Count -or $argsForAction.Count -gt 16) { throw "Missing bounded silent arguments for $action." }
            foreach ($arg in $argsForAction) {
                if ($arg -isnot [string] -or !$arg.Length -or $arg.Length -gt 256 -or $arg -match '[\x00-\x1f]') { throw 'Invalid locally approved installer argument.' }
            }
        }
        if ($Policy.successCodes -isnot [array] -or !$Policy.successCodes.Count -or $Policy.rebootCodes -isnot [array]) { throw 'EXE requires explicit success and reboot code lists.' }
        foreach ($code in @($Policy.successCodes) + @($Policy.rebootCodes)) {
            if ($code -isnot [long] -and $code -isnot [int] -or $code -lt 0 -or $code -gt 65535) { throw 'Invalid installer result code.' }
        }
        if (@($Policy.successCodes | Where-Object { $_ -in $Policy.rebootCodes }).Count) { throw 'Ambiguous installer result code.' }
    }
}

function Get-InstallerDecision($Policy, [string]$Action, $Installed) {
    $expected = Get-InstallerVersion $Policy.version
    if ($Action -eq 'check') {
        if ($null -eq $Installed) { return 'absent' }
        if ($Installed -eq $expected) { return 'installed' }
        return 'version_drift'
    }
    if ($Action -cnotin $Policy.actions) { throw 'Requested operation is not authorized by local policy.' }
    $manual = $Policy.Contains('manualOnly') -and $Policy.manualOnly -eq $true
    if ($manual -and ($Policy.member -notlike '*.exe' -or $Action -notin 'install','upgrade','uninstall')) { return 'manual_required' }
    if ($Action -eq 'uninstall' -and $null -eq $Installed) { return 'already_absent' }
    if (($Action -eq 'install' -or $Action -eq 'upgrade') -and $Installed -eq $expected) { return 'already_installed' }
    switch ($Action) {
        'install' { if ($null -ne $Installed) { throw 'Existing software requires an explicit upgrade or downgrade.' } }
        'upgrade' { if ($null -eq $Installed -or $Installed -ge $expected) { throw 'Upgrade requires a detected older version.' } }
        'downgrade' { if ($null -eq $Installed -or $Installed -le $expected) { throw 'Downgrade requires a detected newer version.' } }
        'repair' { if ($Installed -ne $expected) { throw 'Repair requires the authorized installed version.' } }
        'uninstall' { if ($Installed -ne $expected) { throw 'Uninstall requires the authorized installed version.' } }
        default { throw 'Unknown action.' }
    }
    return $manual ? 'manual_required' : 'ready'
}

function Get-InstallerExitState($Policy, [int]$Code) {
    if ($Policy.member.EndsWith('.msi',[StringComparison]::OrdinalIgnoreCase)) {
        if ($Code -in 3010,1641) { return 'reboot_pending' }
        if ($Code -eq 0) { return 'verifying' }
    } else {
        if ($Code -in $Policy.rebootCodes) { return 'reboot_pending' }
        if ($Code -in $Policy.successCodes) { return 'verifying' }
    }
    return 'failed'
}

function Resolve-InstallerJournal($Journal, [string]$Boot, $Installed) {
    if ($Journal.state -in 'running','reboot_pending' -and $Boot -eq $Journal.boot) { return $Journal.state }
    if ($Journal.state -notin 'running','reboot_pending','verifying') { return $Journal.state }
    if ($Journal.action -eq 'uninstall') { $matches = $null -eq $Installed }
    else { $matches = $Installed -eq (Get-InstallerVersion $Journal.expectedVersion) }
    if (!$matches) { return 'detection_failed' }
    # A boot boundary prevents re-execution of an interrupted installer. Its
    # missing receipt is retained explicitly even when detection now matches.
    if ($Journal.state -eq 'running') { return 'recovered_by_detection' }
    return 'succeeded'
}

function Get-InstallerWindowTime($Value) {
    if ($Value -is [datetime] -and $Value.Kind -eq [DateTimeKind]::Utc) { return [DateTimeOffset]$Value }
    if ($Value -isnot [string] -or $Value -notmatch '^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d{1,7})?Z$') { throw 'Maintenance window requires explicit UTC timestamps ending in Z.' }
    return [DateTimeOffset]::Parse($Value,[Globalization.CultureInfo]::InvariantCulture)
}

function Get-InstallerRebootDecision($Policy,$Journal,[string]$Boot,[DateTimeOffset]$Now) {
    if ($Policy.scope -ne 'machine' -or !$Policy.Contains('maintenanceReboot')) { return 'manual_reboot' }
    $window = $Policy.maintenanceReboot
    $start = Get-InstallerWindowTime $window.startsAtUtc
    $end = Get-InstallerWindowTime $window.endsAtUtc
    if ($end -le $start) { throw 'Invalid maintenance window.' }
    if (!$Journal -or $Journal.scope -ne 'machine' -or $Journal.state -ne 'reboot_pending' -or $Journal.boot -ne $Boot) { return 'no_pending_reboot_this_boot' }
    if ($Journal.Contains('rebootRequestedAt')) { return 'reboot_already_requested' }
    if ($Now -lt $start) { return 'before_maintenance_window' }
    if ($Now -ge $end) { return 'maintenance_window_closed' }
    return 'ready_to_request_reboot'
}

Export-ModuleMember -Function Read-InstallerJson, Get-InstallerVersion, Test-InstallerPolicy, Get-InstallerDecision, Get-InstallerExitState, Resolve-InstallerJournal, Get-InstallerRebootDecision, Get-InstallerWindowTime
