# macOS native distributions

`build.sh [output-dir]` must be run on a native macOS host; it creates a separate
`featheragent-darwin-amd64.zip` or `featheragent-darwin-arm64.zip`, with checksum.
The package contains precompiled app/RTK executables, the embedded graphical
desktop client, embedded FeatherBrowser runtime, bundled skills, legacy DDGS bridge/provisioning files, documentation and
license notices. Runtime installation requires no Go, Rust, Homebrew, or Xcode
tools. `featheragent desktop` uses the system WKWebView and needs a logged-in
graphical session; `featheragent` runs the terminal interface. Web tools use the embedded FeatherBrowser runtime; legacy DDGS itself is
optional and can be provisioned separately with Python 3.10+.

The install script targets `~/.local` by default, or `FEATHERAGENT_PREFIX`; paths
with spaces are supported. It never edits shell startup files or replaces PATH; it
prints an optional export line. Rerunning upgrades application files while retaining
configuration, credentials, sessions, and memory. Review the uninstaller before use:
data placed inside the install tree is removed with that tree. No sudo is used.

These binaries are unsigned and not notarized. Gatekeeper behavior depends on
quarantine and policy; users may see a warning or block. Do not disable Gatekeeper,
SIP, or other security controls. Only use Apple's standard per-app exception flow
after independently verifying the source and checksum. The installer does not
remove quarantine attributes or bypass policy.
