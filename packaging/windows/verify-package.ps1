[CmdletBinding()]
param([Parameter(Mandatory=$true)][string]$Archive,[Parameter(Mandatory=$true)][string]$OutputDir)
$ErrorActionPreference='Stop'
$root=[IO.Path]::GetFullPath((Join-Path $PSScriptRoot '../..'))
New-Item -ItemType Directory -Force -Path $OutputDir | Out-Null
$stage=Join-Path $OutputDir 'package-check'
Remove-Item $stage -Recurse -Force -ErrorAction SilentlyContinue
Expand-Archive -LiteralPath $Archive -DestinationPath $stage
$p=Join-Path $stage 'FeatherAgent'
foreach($f in @('featheragent.exe','featheragent.png','featheragent.ico','feather-rtk.exe','install.ps1','uninstall.ps1','integrations/ddgs/setup.ps1','LICENSE','THIRD_PARTY_NOTICES.md','LICENSE-RTK','RTK-ATTRIBUTION.md','share/licenses/featherbrowser/LICENSE','share/licenses/featherbrowser/THIRD_PARTY_NOTICES.md','share/licenses/featherbrowser/licenses/BurntSushi-toml-COPYING.txt','integrations/ddgs/ddgs_bridge.py','integrations/ddgs/requirements.lock','FeatherAgent-SKILL.md')) { if(!(Test-Path (Join-Path $p $f))){throw "Missing package file $f"} }
if((Get-Item (Join-Path $p 'featheragent.exe')).Length -lt 1000000){throw 'Unexpected FeatherAgent executable size'}
if(Get-ChildItem $p -Recurse -Force | Where-Object { $_.Name -match '(^credentials\.json$|\.venv|Cargo\.toml|\.git$)' }) { throw 'Forbidden developer/runtime file included' }
# Reject destructive root targets before any payload extraction or deletion.
$filesystemRoot = [IO.Path]::GetPathRoot($OutputDir)
foreach ($scriptName in @('install.ps1','uninstall.ps1')) {
  $scriptPath = Join-Path $p $scriptName
  $rejected = $false
  try {
    if ($scriptName -eq 'install.ps1') { & $scriptPath -Archive $Archive -InstallDir $filesystemRoot -NoPath }
    else { & $scriptPath -InstallDir $filesystemRoot }
  } catch { $rejected = $_.Exception.Message -match 'dedicated directory below a filesystem root' }
  if (-not $rejected) { throw "$scriptName accepted or failed unexpectedly for filesystem root '$filesystemRoot'" }
}
$install=Join-Path $OutputDir 'Installed FeatherAgent'
$userPath=[Environment]::GetEnvironmentVariable('Path','User')
& (Join-Path $p 'install.ps1') -Archive $Archive -InstallDir $install -NoPath
if(!(Test-Path (Join-Path $install 'feather-rtk.exe'))){throw 'RTK missing after install'}
$shortcutDir=Join-Path ([Environment]::GetFolderPath('Programs')) 'FeatherAgent'
$shortcutPath=Join-Path $shortcutDir 'FeatherAgent.lnk'
if(!(Test-Path -LiteralPath $shortcutPath)){throw 'Installer did not create the Start menu shortcut'}
$shortcut=(New-Object -ComObject WScript.Shell).CreateShortcut($shortcutPath)
if($shortcut.TargetPath -ine (Join-Path $install 'featheragent.exe') -or $shortcut.Arguments -ne 'desktop'){throw 'Start menu shortcut does not launch the installed desktop app'}
if($shortcut.IconLocation -notmatch [regex]::Escape((Join-Path $install 'featheragent.ico'))){throw 'Start menu shortcut does not use the FeatherAgent icon'}
$env:FEATHERAGENT_RTK_BIN = Join-Path $install 'feather-rtk.exe'
$env:FEATHERAGENT_CONFIG_HOME=Join-Path $OutputDir 'user-data'
& (Join-Path $install 'featheragent.exe') -h
if($LASTEXITCODE -ne 0){throw 'Installed executable failed'}
Set-Content (Join-Path $install 'credentials.json') 'preserve'
& (Join-Path $p 'install.ps1') -Archive $Archive -InstallDir $install -NoPath
if((Get-Content (Join-Path $install 'credentials.json')) -ne 'preserve'){throw 'Upgrade did not preserve credentials'}
if([Environment]::GetEnvironmentVariable('Path','User') -ne $userPath){throw 'NoPath changed user PATH'}
& (Join-Path $install 'uninstall.ps1') -InstallDir $install
if(Test-Path $install){throw 'Uninstall failed'}
if(Test-Path -LiteralPath $shortcutPath){throw 'Uninstall left the Start menu shortcut'}
