#Requires -Version 7.2
[CmdletBinding()]
param([Parameter(Mandatory)][string]$Record)
$ErrorActionPreference='Stop'
Import-Module (Join-Path $PSScriptRoot 'DesktopLogin.psm1') -Force
Start-DesktopLink -Record $Record
