[CmdletBinding()]
param([string]$OutputDir)
$ErrorActionPreference = 'Stop'
$root = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '../..'))
if (-not $OutputDir) { $OutputDir = Join-Path $PSScriptRoot 'dist' }
$OutputDir = [IO.Path]::GetFullPath($OutputDir)
$payload = Join-Path $OutputDir 'FeatherAgent'
$archive = Join-Path $OutputDir 'FeatherAgent-windows-amd64.zip'
New-Item -ItemType Directory -Force -Path $OutputDir | Out-Null
if (Test-Path $payload) { Remove-Item $payload -Recurse -Force }
$oldGoos = $env:GOOS; $oldGoarch = $env:GOARCH
New-Item -ItemType Directory -Path $payload | Out-Null
Push-Location $root
try {
  go build -trimpath -ldflags='-s -w' -o (Join-Path $payload 'featheragent.exe') ./cmd/featheragent
  cargo build --manifest-path integrations/rtk/Cargo.toml --release --locked --bin feather-rtk
} finally {
  Pop-Location
  if ($null -eq $oldGoos) { Remove-Item Env:GOOS -ErrorAction SilentlyContinue } else { $env:GOOS=$oldGoos }
  if ($null -eq $oldGoarch) { Remove-Item Env:GOARCH -ErrorAction SilentlyContinue } else { $env:GOARCH=$oldGoarch }
}
Copy-Item (Join-Path $root 'internal/skills/bundled/featheragent/SKILL.md') (Join-Path $payload 'FeatherAgent-SKILL.md')
Copy-Item (Join-Path $root 'internal/desktop/featheragent.png') (Join-Path $payload 'featheragent.png')
Copy-Item (Join-Path $root 'internal/desktop/featheragent.ico') (Join-Path $payload 'featheragent.ico')
Copy-Item (Join-Path $root 'integrations/rtk/target/release/feather-rtk.exe') (Join-Path $payload 'feather-rtk.exe')
New-Item -ItemType Directory -Path (Join-Path $payload 'integrations/ddgs') -Force | Out-Null
Copy-Item (Join-Path $root 'integrations/ddgs/ddgs_bridge.py') (Join-Path $payload 'integrations/ddgs/')
Copy-Item (Join-Path $root 'integrations/ddgs/requirements.lock') (Join-Path $payload 'integrations/ddgs/')
Copy-Item (Join-Path $PSScriptRoot 'setup-ddgs.ps1') (Join-Path $payload 'integrations/ddgs/setup.ps1')
Copy-Item (Join-Path $root 'LICENSE') (Join-Path $payload 'LICENSE')
Copy-Item (Join-Path $root 'THIRD_PARTY_NOTICES.md') (Join-Path $payload 'THIRD_PARTY_NOTICES.md')
$fbLicenses = Join-Path $payload 'share/licenses/featherbrowser'
New-Item -ItemType Directory -Path $fbLicenses -Force | Out-Null
Copy-Item (Join-Path $root 'internal/featherbrowser/LICENSE') (Join-Path $fbLicenses 'LICENSE')
Copy-Item (Join-Path $root 'internal/featherbrowser/THIRD_PARTY_NOTICES.md') (Join-Path $fbLicenses 'THIRD_PARTY_NOTICES.md')
Copy-Item (Join-Path $root 'internal/featherbrowser/UPSTREAM.md') (Join-Path $fbLicenses 'UPSTREAM.md')
Copy-Item (Join-Path $root 'internal/featherbrowser/licenses') (Join-Path $fbLicenses 'licenses') -Recurse
Copy-Item (Join-Path $root 'README.md') (Join-Path $payload 'README.md')
Copy-Item (Join-Path $root 'SERVICE.md') (Join-Path $payload 'SERVICE.md')
Copy-Item (Join-Path $root 'PROTOCOL.md') (Join-Path $payload 'PROTOCOL.md')
Copy-Item (Join-Path $root 'CHANGELOG.md') (Join-Path $payload 'CHANGELOG.md')
Get-ChildItem -Path $root -Filter 'RELEASE_NOTES_v*.md' | ForEach-Object { Copy-Item $_.FullName (Join-Path $payload $_.Name) }
Copy-Item (Join-Path $root 'integrations/rtk/LICENSE') (Join-Path $payload 'LICENSE-RTK')
Copy-Item (Join-Path $root 'integrations/rtk/ATTRIBUTION.md') (Join-Path $payload 'RTK-ATTRIBUTION.md')
Copy-Item (Join-Path $PSScriptRoot 'install.ps1') (Join-Path $payload 'install.ps1')
Copy-Item (Join-Path $PSScriptRoot 'uninstall.ps1') (Join-Path $payload 'uninstall.ps1')
if (Test-Path $archive) { Remove-Item $archive -Force }
$checksum = $archive + '.sha256'
if (Test-Path $checksum) { Remove-Item $checksum -Force }
Compress-Archive -Path $payload -DestinationPath $archive -CompressionLevel Optimal
$hash = (Get-FileHash -Algorithm SHA256 $archive).Hash.ToLowerInvariant()
"$hash  FeatherAgent-windows-amd64.zip" | Set-Content -NoNewline $checksum
# Keep convenient build outputs too; the downloadable archive is self-contained.
Copy-Item (Join-Path $payload 'install.ps1') (Join-Path $OutputDir 'install.ps1') -Force
Copy-Item (Join-Path $payload 'uninstall.ps1') (Join-Path $OutputDir 'uninstall.ps1') -Force
Write-Host "Created $archive"
