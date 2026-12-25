# FeatherAgent beta testing

This document covers optional platform testing and the bug-report template. As of v0.9.0, Linux AMD64 and Windows AMD64 remain supported, while macOS AMD64/ARM64 remain experimental. Native automated qualification passed on Linux AMD64, Windows AMD64, macOS AMD64 and macOS ARM64. Computer Use was manually exercised on Arch Linux GNOME Wayland, including screenshot capture, authorized pointer/keyboard input, persistent portal authorization across a Gateway restart and the GNOME indicator's Stop control. Interactive Computer Use acceptance has not been completed on Windows or macOS, and the fresh-workspace GUI Send fix has automated coverage but no completed live submission check. See [Computer Use limitations](COMPUTER_USE.md). v0.7.0 embeds the FeatherBrowser web runtime, v0.7.1 makes MCP integration discovery lazy through `load_tool`, v0.7.2 fixes tool pane lifecycle, and v0.8.0 adds scoped project instructions. Back up important project and user data before testing. Do not submit API keys, credentials, private source code, or session contents in a bug report.

## Download and install (Windows AMD64)

1. Open the verified GitHub Actions run or release page for the version under test (see the current release notes) and download the `featheragent-windows-amd64` artifact from the **Artifacts** section. GitHub downloads it as a ZIP containing the app ZIP and checksum file.
2. Extract the downloaded package ZIP. It contains the `FeatherAgent` folder with `install.ps1`, `uninstall.ps1` and application files; keep the original ZIP and checksum sidecar in the parent folder.
3. (Recommended) Open PowerShell in the folder with the package ZIP and checksum, then run `Get-FileHash .\FeatherAgent-windows-amd64.zip -Algorithm SHA256`. Compare the `Hash` value with the text in `FeatherAgent-windows-amd64.zip.sha256`. Continue only when they match.
4. In File Explorer, open the extracted `FeatherAgent` folder. Right-click in empty space and choose **Open in Terminal** (or open PowerShell and `cd` to that folder). The installer requires a process-scoped `RemoteSigned` execution policy (or an approved equivalent). Run `Set-ExecutionPolicy -Scope Process -ExecutionPolicy RemoteSigned` in that PowerShell window, then run `.\install.ps1` (or run `powershell -NoProfile -ExecutionPolicy RemoteSigned -File .\install.ps1`). This changes only the current process and does not need administrator access. The installer finds the original package ZIP in the parent folder, installs for your Windows user, and adds its install folder to your user PATH. If Windows blocks the unsigned package, do not bypass security warnings; stop and report the issue.
5. Close and reopen Terminal/PowerShell, run `featheragent setup`, and follow the prompts to configure a provider. Then run `featheragent` to start. Keep API keys private.
6. To upgrade, repeat installation with the new package; existing user data is preserved. To uninstall, run the installed `uninstall.ps1` from the install folder, for example `& "$env:LOCALAPPDATA\Programs\FeatherAgent\uninstall.ps1"`. Back up any data stored inside the install folder first.
7. Web tools use the embedded FeatherBrowser runtime and work without a separate FeatherBrowser installation or Python. Live web access needs network access; Chromium is optional for JavaScript browsing. The legacy DDGS files remain optional and are not required.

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
- Confirm web search/extract/browse/crawl work without provisioning DDGS or Python.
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
