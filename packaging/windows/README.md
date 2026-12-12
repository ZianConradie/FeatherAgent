# Windows AMD64 ZIP distribution

For beta user instructions, test steps and bug-report template, see the repository [BETA_TESTING.md](../../BETA_TESTING.md). Automated native CI is not manual testing; Windows tester feedback is still needed. The package is unsigned and is not a published release.

On a Windows build host with Go and Rust toolchains, run `pwsh -NoProfile -File packaging/windows/build.ps1`. The output is a `FeatherAgent-windows-amd64.zip` containing the prebuilt app, RTK, bundled skills, DDGS bridge/lock/provisioner, and license notices, alongside installer/uninstaller scripts. This script is a maintainer build tool; users need only Windows and PowerShell.

Extract the ZIP's sibling `install.ps1` and run `pwsh -NoProfile -File .\install.ps1`. This uses the current-user Programs directory and appends that directory to the user PATH without replacing unrelated entries. `-InstallDir 'C:\some path\FeatherAgent'` selects an isolated/custom location; `-NoPath` suppresses PATH configuration. Existing local application data is kept on upgrades. DDGS is optional; use `-ProvisionDDGS` or run `integrations\ddgs\setup.ps1` after installing (requires Python 3.10+ and network access only for package installation). Core functionality does not require Python.

No execution policy is changed. If local policy blocks scripts, follow your organization's approved process or invoke the script with an allowed process-scoped policy; do not change LocalMachine policy. Uninstall with `uninstall.ps1`; it removes the install directory and only its matching user PATH entry. Copy any data located inside the install directory first; normal user configuration and data outside it are not removed.
