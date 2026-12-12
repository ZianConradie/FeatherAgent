# FeatherAgent v0.3.0 beta testing

This is a v0.3.0 pre-release. Linux AMD64 is supported; Windows AMD64 is beta; macOS AMD64/ARM64 are experimental. Manual Windows testing confirmed launch only, and comprehensive Windows testing was not completed. Manual macOS testing was unavailable. Back up important project and user data before testing. Do not submit API keys, credentials, private source code, or session contents in a bug report.

## Download and install (Windows AMD64)

1. Open the latest verified [GitHub Actions run](https://github.com/ZianConradie/FeatherAgent/releases/tag/v0.3.0) and download the `featheragent-windows-amd64` artifact from the **Artifacts** section. GitHub downloads it as a ZIP containing the app ZIP and checksum file.
2. Extract `FeatherAgent-windows-amd64.zip`; it contains `FeatherAgent-windows-amd64.zip`, the matching checksum sidecar, and `FeatherAgent` folder. Keep all three together. `FeatherAgent` contains `install.ps1` and `uninstall.ps1`.
3. (Recommended) Open PowerShell in the folder with the app ZIP and checksum, then run `Get-FileHash .\FeatherAgent-windows-amd64.zip -Algorithm SHA256`. Compare the `Hash` value with the text in `FeatherAgent-windows-amd64.zip.sha256`. Continue only when they match.
4. In File Explorer, open the extracted `FeatherAgent` folder. Right-click in empty space and choose **Open in Terminal** (or open PowerShell and `cd` to that folder). Run `.\install.ps1`. The installer finds the app ZIP alongside the script, installs for your Windows user, and adds its install folder to your user PATH. It does not need administrator access or change PowerShell's execution policy. If Windows blocks the unsigned beta, do not bypass security warnings; stop and report the issue.
5. Close and reopen Terminal/PowerShell, run `featheragent setup`, and follow the prompts to configure a provider. Then run `featheragent` to start. Keep API keys private.
6. To upgrade, repeat installation with the new beta package; existing user data is preserved. To uninstall, run the installed `uninstall.ps1` from the install folder, for example `& "$env:LOCALAPPDATA\Programs\FeatherAgent\uninstall.ps1"`. Back up any data stored inside the install folder first.
7. Web search is optional and requires Python 3.10+ plus network access. To enable it, run the installed `integrations\ddgs\setup.ps1`. Core functions do not require Python.

The Windows package is unsigned. Windows SmartScreen or antivirus may warn; do not disable security controls. Only proceed if you independently trust the source and verify the checksum.

macOS packages are also available from the same run: `featheragent-darwin-amd64` and `featheragent-darwin-arm64`. **macOS support is experimental**: native CI passed, but manual macOS testing has not been performed. Unsigned packages may prompt Gatekeeper; do not disable Gatekeeper or weaken system security.

## Practical test plan

Please record the OS version, architecture, package artifact name, and FeatherAgent version. Test only with a disposable project and non-production API key.

- Install into a path containing spaces; launch `featheragent -h`, then complete setup and start the TUI.
- Check shell/working-directory reporting and run a harmless command; verify stdout, stderr, and nonzero status are visible.
- Try an interactive terminal command, Unicode input/output, resize, and cancellation. Confirm the child process stops and repeated start/stop leaves no orphan process.
- Exercise file read/write only on disposable files; confirm approval prompts behave as expected in Manual mode.
- Try a small coding task and inspect the diff; verify RTK compression does not lose the complete raw output needed by the UI.
- Check sessions, project memory and configuration survive closing/reopening. Re-run the installer as an upgrade and verify your data remains.
- Try DDGS only if provisioned; otherwise confirm core functionality works without it.
- Uninstall using the included uninstaller. Back up any personal data stored inside the install folder first; data outside it is not normally removed.

No benchmark runs are requested. Token efficiency features and prefix stability are retained; beta feedback should report regressions without posting secrets or full private prompts.

## Bug report template

```text
Title:
Package artifact / Actions run:
FeatherAgent version:
OS edition and version:
Architecture:
Install path type (spaces? custom prefix?):
Shell / terminal host:
Steps to reproduce:
Expected behavior:
Actual behavior:
Frequency (always/intermittent):
Relevant sanitized error/output (remove credentials, private paths and code):
Did restart/upgrade change the result?
Is this macOS? (manual macOS support is experimental/unqualified):
```

For security vulnerabilities, do not file a public issue with exploit details or secrets; contact the maintainers privately using the repository's security reporting channel.
