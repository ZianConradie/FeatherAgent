[CmdletBinding()]
param(
  [string]$InstallDir = (Join-Path $env:LOCALAPPDATA 'Programs\FeatherAgent'),
  [switch]$NoPath,
  [switch]$ProvisionDDGS,
  [string]$Archive
)
$ErrorActionPreference = 'Stop'
$InstallDir = [IO.Path]::GetFullPath($InstallDir)
if (-not $Archive) {
  $Archive = Join-Path $PSScriptRoot 'FeatherAgent-windows-amd64.zip'
  if (-not (Test-Path -LiteralPath $Archive -PathType Leaf)) {
    # A single distribution ZIP extracts to a FeatherAgent subdirectory. The
    # original ZIP is then beside that directory, not beside install.ps1.
    $Archive = Join-Path (Split-Path -Parent $PSScriptRoot) 'FeatherAgent-windows-amd64.zip'
  }
}
if (-not (Test-Path -LiteralPath $Archive -PathType Leaf)) { throw "Distribution ZIP not found beside installer: $Archive" }
$parent = Split-Path -Parent $InstallDir
New-Item -ItemType Directory -Force -Path $parent | Out-Null
$stage = Join-Path $parent ('.featheragent-stage-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $stage | Out-Null
try {
  Expand-Archive -LiteralPath $Archive -DestinationPath $stage -Force
  $payload = Join-Path $stage 'FeatherAgent'
  if (-not (Test-Path -LiteralPath (Join-Path $payload 'featheragent.exe'))) { throw 'ZIP is missing FeatherAgent/featheragent.exe' }
  foreach ($script in @('install.ps1','uninstall.ps1')) {
    if (-not (Test-Path -LiteralPath (Join-Path $payload $script))) { throw "ZIP is missing FeatherAgent/$script" }
  }
  if (Test-Path -LiteralPath $InstallDir) {
    $backup = Join-Path $stage 'preserved'
    New-Item -ItemType Directory -Path $backup | Out-Null
    foreach ($name in @('config','credentials.json','memory','sessions','usage','.featheragent')) {
      $existing = Join-Path $InstallDir $name
      if (Test-Path -LiteralPath $existing) { Move-Item -LiteralPath $existing -Destination (Join-Path $backup $name) }
    }
    # Keep existing user-owned data in place while replacing only packaged files.
    foreach ($item in Get-ChildItem -LiteralPath $payload -Force) {
      $dest = Join-Path $InstallDir $item.Name
      if (Test-Path -LiteralPath $dest) {
        if ($item.PSIsContainer) {
          New-Item -ItemType Directory -Force -Path $dest | Out-Null
          Copy-Item -Path (Join-Path $item.FullName '*') -Destination $dest -Recurse -Force
        } else { Copy-Item -LiteralPath $item.FullName -Destination $dest -Force }
      } else { Move-Item -LiteralPath $item.FullName -Destination $dest }
    }
    Remove-Item -LiteralPath $payload -Recurse -Force
    foreach ($saved in Get-ChildItem -LiteralPath $backup -Force) {
      $dest = Join-Path $InstallDir $saved.Name
      if (Test-Path -LiteralPath $dest) { Remove-Item -LiteralPath $dest -Recurse -Force }
      Move-Item -LiteralPath $saved.FullName -Destination $dest
    }
  } else {
    Move-Item -LiteralPath $payload -Destination $InstallDir
  }
} finally { Remove-Item -LiteralPath $stage -Recurse -Force -ErrorAction SilentlyContinue }
if (-not $NoPath) {
  $bin = $InstallDir.TrimEnd('\')
  if (-not $bin) { $bin = [IO.Path]::GetPathRoot($InstallDir) }
  $current = [Environment]::GetEnvironmentVariable('Path','User')
  $entries = @($current -split ';' | Where-Object { -not [string]::IsNullOrWhiteSpace($_) })
  $present = $false
  foreach ($entry in $entries) {
    $normalized = $entry.Trim().Trim('"').TrimEnd('\')
    if ($normalized -ieq $bin) { $present = $true; break }
  }
  if (-not $present) {
    $newPath = (@($entries) + $bin) -join ';'
    [Environment]::SetEnvironmentVariable('Path', $newPath, 'User')
    # Update this PowerShell process too so child-process tests and immediate use see it.
    $env:Path = (@($env:Path -split ';' | Where-Object { -not [string]::IsNullOrWhiteSpace($_) }) + $bin) -join ';'
  }
}
Write-Host "FeatherAgent installed to: $InstallDir"
$webview2Keys = @(
  'HKLM:\SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}',
  'HKLM:\SOFTWARE\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}',
  'HKCU:\SOFTWARE\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}'
)
if (-not ($webview2Keys | Where-Object { Test-Path -LiteralPath $_ })) {
  Write-Warning 'Microsoft Edge WebView2 Runtime was not detected. The TUI works without it; install WebView2 to use featheragent desktop.'
}
Write-Host 'Run featheragent desktop for the graphical interface (requires WebView2).'
if ($ProvisionDDGS) {
  $provisioner = Join-Path $InstallDir 'integrations\ddgs\setup.ps1'
  if (Test-Path -LiteralPath $provisioner) { & $provisioner }
  else { Write-Warning 'DDGS provisioning files are absent; core application remains usable.' }
} else { Write-Host 'Web search is optional. Run integrations\ddgs\setup.ps1 to provision it.' }
Write-Host 'Upgrade by rerunning this installer; existing config and user data are preserved.'
Write-Host "Uninstall: run '$InstallDir\uninstall.ps1' -InstallDir '$InstallDir'."
