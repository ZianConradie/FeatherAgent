# FeatherAgent v0.3.0 beta testing

This is a beta build, not a stable release. Back up important project and user data before testing. Do not submit API keys, credentials, private source code, or session contents in a bug report.

## Download and install (Windows AMD64)

1. Open the latest verified [GitHub Actions run #48954050997](https://github.com/ZianConradie/FeatherAgent/actions/runs/48954050997) and download the `featheragent-windows-amd64` artifact. This is an Actions artifact with limited retention, not a release asset.
2. Verify the included SHA-256 sidecar against the ZIP (PowerShell: `(Get-FileHash .\FeatherAgent-windows-amd64.zip -Algorithm SHA256).Hash`).
3. Extract the archive. From the extracted package, run `install.ps1` in PowerShell. The default destination is your user-local Programs directory; `-InstallDir 'C:\some path\FeatherAgent'` selects another location. No administrator rights are needed. The installer does not change execution policy.
4. Start a fresh terminal, run `featheragent setup`, then `featheragent`. Follow the interactive prompts to configure your provider. Never share your credentials file.
5. Optional web search needs Python 3.10+ and network access for DDGS provisioning. Core functions do not require Python. Use the documented `integrations\ddgs\setup.ps1` if desired.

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
