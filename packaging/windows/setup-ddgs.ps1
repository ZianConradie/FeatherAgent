[CmdletBinding()]
param([string]$VenvPath)
$ErrorActionPreference = 'Stop'
if (-not $VenvPath) { $VenvPath = Join-Path $PSScriptRoot '.venv' }
$python = $env:FEATHERAGENT_DDGS_PYTHON
if (-not $python) {
  $pythonCommand = Get-Command py.exe -ErrorAction SilentlyContinue
  if ($null -ne $pythonCommand) { $python = $pythonCommand.Source }
}
if (-not $python) {
  $pythonCommand = Get-Command python.exe -ErrorAction SilentlyContinue
  if ($null -ne $pythonCommand) { $python = $pythonCommand.Source }
}
if (-not $python) { Write-Warning 'Python 3.10+ is unavailable; web tools remain disabled. Install Python or set FEATHERAGENT_DDGS_PYTHON.'; exit 1 }
if ((Split-Path -Leaf $python) -ieq 'py.exe') { $launcherArgs = @('-3') } else { $launcherArgs = @() }
& $python @launcherArgs -c 'import sys; raise SystemExit(0 if sys.version_info >= (3,10) else 1)'
if ($LASTEXITCODE -ne 0) { throw 'Python 3.10+ is required for DDGS web tools.' }
& $python @launcherArgs -m venv $VenvPath
if ($LASTEXITCODE -ne 0) { throw 'Failed to create DDGS virtual environment.' }
$venvPython = Join-Path $VenvPath 'Scripts\python.exe'
& $venvPython -m pip install --disable-pip-version-check --upgrade pip
if ($LASTEXITCODE -ne 0) { throw 'Failed to install pip in DDGS virtual environment.' }
& $venvPython -m pip install --disable-pip-version-check -r (Join-Path $PSScriptRoot 'requirements.lock')
if ($LASTEXITCODE -ne 0) { throw 'Failed to install DDGS dependencies.' }
& $venvPython -c "import ddgs, trafilatura; print('DDGS ready')"
if ($LASTEXITCODE -ne 0) { throw 'Failed to verify DDGS dependencies.' }
