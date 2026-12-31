[CmdletBinding()]
param(
  [string]$InstallDir = (Join-Path $env:LOCALAPPDATA 'Programs\FeatherAgent'),
  [switch]$NoPath,
  [switch]$ProvisionDDGS,
  [string]$Archive
)
$ErrorActionPreference = 'Stop'
$InstallDir = [IO.Path]::GetFullPath($InstallDir)
$installRoot = [IO.Path]::GetPathRoot($InstallDir)
if ([string]::IsNullOrWhiteSpace($InstallDir) -or $InstallDir.TrimEnd('\', '/') -ieq $installRoot.TrimEnd('\', '/')) {
  throw "InstallDir must be a dedicated directory below a filesystem root, not '$InstallDir'."
}
if (-not $Archive) {
  # A single distribution ZIP extracts to a FeatherAgent subdirectory. The
  # original ZIP is then beside that directory, not beside install.ps1.
  $roots = @($PSScriptRoot, (Split-Path -Parent $PSScriptRoot)) | Select-Object -Unique
  $exact = @($roots | ForEach-Object { Join-Path $_ 'FeatherAgent-windows-amd64.zip' } | Where-Object { Test-Path -LiteralPath $_ -PathType Leaf })
  if ($exact.Count -gt 0) {
    $Archive = $exact[0]
  } else {
    $candidates = @($roots | ForEach-Object { Get-ChildItem -LiteralPath $_ -File -Filter 'FeatherAgent-windows-amd64*.zip' -ErrorAction SilentlyContinue } | Sort-Object -Property FullName -Unique)
    if ($candidates.Count -eq 1) { $Archive = $candidates[0].FullName }
    elseif ($candidates.Count -gt 1) { throw "Multiple FeatherAgent distribution ZIPs found. Rerun with -Archive and the ZIP you verified: $($candidates.FullName -join ', ')" }
    else { throw "FeatherAgent distribution ZIP not found. Keep FeatherAgent-windows-amd64.zip beside the extracted FeatherAgent folder, or rerun with -Archive '<verified ZIP path>'." }
  }
}
if (-not (Test-Path -LiteralPath $Archive -PathType Leaf)) { throw "Distribution ZIP not found at '$Archive'. Check the path or rerun with -Archive '<verified ZIP path>'." }
$parent = Split-Path -Parent $InstallDir
New-Item -ItemType Directory -Force -Path $parent | Out-Null
$stage = Join-Path $parent ('.featheragent-stage-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $stage | Out-Null
try {
  Expand-Archive -LiteralPath $Archive -DestinationPath $stage -Force
  $payload = Join-Path $stage 'FeatherAgent'
  if (-not (Test-Path -LiteralPath (Join-Path $payload 'featheragent.exe'))) { throw 'ZIP is missing FeatherAgent/featheragent.exe' }
  foreach ($icon in @('featheragent.png','featheragent.ico')) {
    if (-not (Test-Path -LiteralPath (Join-Path $payload $icon) -PathType Leaf)) { throw "ZIP is missing FeatherAgent/$icon" }
  }
  foreach ($script in @('install.ps1','uninstall.ps1')) {
    if (-not (Test-Path -LiteralPath (Join-Path $payload $script))) { throw "ZIP is missing FeatherAgent/$script" }
  }
  if (Test-Path -LiteralPath $InstallDir) {
    # Keep existing user-owned data in place while replacing only packaged files.
    foreach ($item in Get-ChildItem -LiteralPath $payload -Force) {
      if ($item.Name -in @('config','credentials.json','memory','sessions','usage','.featheragent')) {
        throw "Distribution contains reserved user-data path: $($item.Name)"
      }
      $dest = Join-Path $InstallDir $item.Name
      if (Test-Path -LiteralPath $dest) {
        if ($item.PSIsContainer) {
          New-Item -ItemType Directory -Force -Path $dest | Out-Null
          Copy-Item -Path (Join-Path $item.FullName '*') -Destination $dest -Recurse -Force
        } else { Copy-Item -LiteralPath $item.FullName -Destination $dest -Force }
      } else { Move-Item -LiteralPath $item.FullName -Destination $dest }
    }
    Remove-Item -LiteralPath $payload -Recurse -Force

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
try {
  $programs = [Environment]::GetFolderPath('Programs')
  $shortcutDir = Join-Path $programs 'FeatherAgent'
  New-Item -ItemType Directory -Force -Path $shortcutDir | Out-Null
  $shortcutPath = Join-Path $shortcutDir 'FeatherAgent.lnk'
  $shortcut = (New-Object -ComObject WScript.Shell).CreateShortcut($shortcutPath)
  $shortcut.TargetPath = Join-Path $InstallDir 'featheragent.exe'
  $shortcut.Arguments = 'desktop'
  $shortcut.WorkingDirectory = $InstallDir
  $shortcut.IconLocation = (Join-Path $InstallDir 'featheragent.ico') + ',0'
  $shortcut.Description = 'Launch the FeatherAgent desktop application'
  $shortcut.Save()
  Write-Host "Start menu shortcut: $shortcutPath"
} catch {
  Write-Warning "Could not create the FeatherAgent Start menu shortcut: $($_.Exception.Message)"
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
