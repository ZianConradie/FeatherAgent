[CmdletBinding()]
param([string]$InstallDir = (Join-Path $env:LOCALAPPDATA 'Programs\FeatherAgent'), [switch]$RemoveUserData)
$ErrorActionPreference = 'Stop'
$InstallDir = [IO.Path]::GetFullPath($InstallDir)
$current = [Environment]::GetEnvironmentVariable('Path','User')
$entries = @($current -split ';' | Where-Object { $_ -and $_.TrimEnd('\') -ine $InstallDir.TrimEnd('\') })
[Environment]::SetEnvironmentVariable('Path', ($entries -join ';'), 'User')
if (Test-Path -LiteralPath $InstallDir) {
  if (-not $RemoveUserData) {
    Write-Warning 'Configuration and data are preserved. Copy config, credentials and .featheragent before removal if needed.'
  }
  Remove-Item -LiteralPath $InstallDir -Recurse -Force
}
Write-Host 'FeatherAgent binaries removed. User configuration and data outside the install directory are untouched.'
