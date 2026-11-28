# Read-only PDR-00 discovery. Does not install software, change services, or enable IIS.
[CmdletBinding()]
param()
$ErrorActionPreference = 'Stop'
if ([Environment]::OSVersion.Platform -ne [PlatformID]::Win32NT) {
    throw 'This probe requires Windows.'
}
$serviceStatus = 'unknown'
try {
    $null = Get-Service -Name EventLog -ErrorAction Stop
    $serviceStatus = 'readable'
} catch { $serviceStatus = 'unknown' }
$iisModule = @(Get-Module -ListAvailable -Name WebAdministration,IISAdministration -ErrorAction SilentlyContinue).Count -gt 0
$toolsFound = [ordered]@{}
foreach ($toolName in @('node','python','go','dotnet','docker','ssh')) {
    $toolsFound[$toolName] = [bool](Get-Command $toolName -CommandType Application -ErrorAction SilentlyContinue)
}
[ordered]@{
    probeVersion = 1
    collectedAt = [DateTime]::UtcNow.ToString('o')
    os = 'windows'
    osVersion = [Environment]::OSVersion.Version.ToString()
    architecture = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString().ToLowerInvariant()
    powerShellVersion = $PSVersionTable.PSVersion.ToString()
    serviceManager = $serviceStatus
    iisModulePresent = $iisModule
    toolsFound = $toolsFound
    deploymentExecution = 'not_implemented'
    privilegedOperationsValidated = $false
} | ConvertTo-Json -Depth 4
