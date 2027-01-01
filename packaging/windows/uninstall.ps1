[CmdletBinding()]
param([string]$InstallDir = (Join-Path $env:LOCALAPPDATA 'Programs\FeatherAgent'), [switch]$RemoveUserData)
$ErrorActionPreference = 'Stop'
$InstallDir = [IO.Path]::GetFullPath($InstallDir)
$installRoot = [IO.Path]::GetPathRoot($InstallDir)
if ([string]::IsNullOrWhiteSpace($InstallDir) -or $InstallDir.TrimEnd('\', '/') -ieq $installRoot.TrimEnd('\', '/')) {
  throw "InstallDir must be a dedicated directory below a filesystem root, not '$InstallDir'. Refusing recursive removal."
}
$current = [Environment]::GetEnvironmentVariable('Path','User')
$entries = @($current -split ';' | Where-Object { $_ -and $_.TrimEnd('\') -ine $InstallDir.TrimEnd('\') })
[Environment]::SetEnvironmentVariable('Path', ($entries -join ';'), 'User')
$shortcutDir = Join-Path ([Environment]::GetFolderPath('Programs')) 'FeatherAgent'
$shortcutPath = Join-Path $shortcutDir 'FeatherAgent.lnk'
if (Test-Path -LiteralPath $shortcutPath) {
  try {
    $shortcut = (New-Object -ComObject WScript.Shell).CreateShortcut($shortcutPath)
    if ($shortcut.TargetPath -ieq (Join-Path $InstallDir 'featheragent.exe')) { Remove-Item -LiteralPath $shortcutPath -Force }
  } catch {
    Write-Warning "Could not inspect the FeatherAgent Start menu shortcut: $($_.Exception.Message)"
  }
}
if ((Test-Path -LiteralPath $shortcutDir) -and -not (Get-ChildItem -LiteralPath $shortcutDir -Force | Select-Object -First 1)) {
  Remove-Item -LiteralPath $shortcutDir -Force
}
if (Test-Path -LiteralPath $InstallDir) {
  if (-not $RemoveUserData) {
    Write-Warning 'Configuration and data are preserved. Copy config, credentials and .featheragent before removal if needed.'
  }
  Remove-Item -LiteralPath $InstallDir -Recurse -Force
}
Write-Host 'FeatherAgent binaries and Start menu shortcut removed. User configuration and data outside the install directory are untouched.'
