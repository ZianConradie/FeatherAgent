# Windows AMD64 ZIP distribution

Windows AMD64 is a **supported** platform as of v0.6.1. Native automated qualification and maintainer-reported interactive manual qualification passed on Windows 11 Pro AMD64 (including the interactive TUI/GUI checklist on December 21, 2026); v0.7.0 retains those fixes and adds the embedded FeatherBrowser web runtime, and v0.7.1 adds lazy on-demand MCP integration discovery. v0.7.2 fixes tool pane lifecycle handling. v0.8.0 adds native project instruction files. See [RELEASE_NOTES_v0.8.0.md](../../RELEASE_NOTES_v0.8.0.md), [RELEASE_QUALIFICATION_V0.8.0.md](../../RELEASE_QUALIFICATION_V0.8.0.md), [RELEASE_NOTES_v0.7.2.md](../../RELEASE_NOTES_v0.7.2.md), [RELEASE_QUALIFICATION_V0.7.2.md](../../RELEASE_QUALIFICATION_V0.7.2.md), [RELEASE_NOTES_v0.7.1.md](../../RELEASE_NOTES_v0.7.1.md), [RELEASE_QUALIFICATION_V0.7.1.md](../../RELEASE_QUALIFICATION_V0.7.1.md), [RELEASE_NOTES_v0.7.0.md](../../RELEASE_NOTES_v0.7.0.md), [RELEASE_QUALIFICATION_V0.7.0.md](../../RELEASE_QUALIFICATION_V0.7.0.md), [RELEASE_NOTES_v0.6.1.md](../../RELEASE_NOTES_v0.6.1.md) and [RELEASE_QUALIFICATION_V0.6.1.md](../../RELEASE_QUALIFICATION_V0.6.1.md). The package is unsigned.

## Build (maintainers)

On a Windows build host with Go and Rust toolchains, run `pwsh -NoProfile -File packaging/windows/build.ps1` (Windows PowerShell 5.1 is also supported). The output is `FeatherAgent-windows-amd64.zip` with a SHA-256 sidecar, containing the prebuilt app (including the embedded graphical desktop client), RTK, bundled skills, DDGS bridge/lock/provisioner, documentation and license notices, alongside installer/uninstaller scripts. This script is a maintainer build tool; users need only Windows and PowerShell. The graphical client (`featheragent desktop`) requires the Microsoft Edge WebView2 Runtime, which is normally present on current Windows; the installer warns if it is not detected. The TUI (`featheragent`) works without WebView2.

## Install (users)

1. Download `FeatherAgent-windows-amd64.zip` and its `.sha256` sidecar. Verify the ZIP hash with `Get-FileHash -Algorithm SHA256 .\FeatherAgent-windows-amd64.zip`.
2. Extract the ZIP. Keep the original ZIP beside the extracted `FeatherAgent` folder. The folder contains `featheragent.exe`, `install.ps1`, `uninstall.ps1`, `feather-rtk.exe`, the bundled skill, DDGS files, licenses and documentation.
3. In Windows PowerShell, from inside the extracted `FeatherAgent` folder, run the installer:

   ```powershell
   Set-ExecutionPolicy -Scope Process -ExecutionPolicy RemoteSigned
   .\install.ps1
   ```

   The installer requires a process-scoped `RemoteSigned` execution policy (or an approved equivalent). The maintainer qualified the installer under this policy. The change applies only to the current PowerShell process; the installer does not change `LocalMachine` or `CurrentUser` execution policy and does not need administrator access. Alternatively run `powershell -NoProfile -ExecutionPolicy RemoteSigned -File .\install.ps1`, or `pwsh -NoProfile -File .\install.ps1` where permitted by local policy. If local policy blocks scripts, follow your organization's approved process; do not change machine-wide policy or bypass security controls.

The installer locates `FeatherAgent-windows-amd64.zip` in the parent directory when run from the extracted `FeatherAgent` folder. It uses the current-user Programs directory and appends that directory to the user PATH without replacing unrelated entries. `-InstallDir 'C:\some path\FeatherAgent'` selects an isolated/custom location; `-NoPath` suppresses PATH configuration. Existing local application data is kept on upgrades. After installation, run `featheragent setup`, then `featheragent desktop` for the graphical interface or `featheragent` for the TUI.

Web tools use the embedded FeatherBrowser runtime and require neither Python nor a separate FeatherBrowser installation. The legacy DDGS integration remains optional; use `-ProvisionDDGS` or run `integrations\ddgs\setup.ps1` after installing (requires Python 3.10+ and network access only for package installation). Core functionality does not require Python. Optional manual DDGS provisioning was skipped during v0.6.1 manual qualification because automated provisioning passed; no live DDGS search validation is claimed. Runtime web tools no longer require DDGS or Python.

Uninstall with `uninstall.ps1`; it removes the install directory and only its matching user PATH entry. Copy any data located inside the install directory first; normal user configuration and data outside it are not removed.

For the optional general test plan and bug-report template, see [BETA_TESTING.md](../../BETA_TESTING.md).
