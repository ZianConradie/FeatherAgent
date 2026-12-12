# FeatherAgent v0.3.0 — The Cross-Platform Update

**Pre-release.** This update adds native distributions and platform-specific runtime/installation support. Support status and test evidence are deliberately distinguished below.

## Platform support

- **Linux AMD64 — supported.** Native CI, complete Go test suite and package/install smoke tests passed.
- **Windows AMD64 — beta.** Native CI, packaged installer, PowerShell 5.1/7 parsing and fresh-shell PATH discovery/execution checks passed. Manual beta testing confirmed that FeatherAgent launches. Comprehensive interactive manual testing was not completed; beta status reflects this limitation.
- **macOS AMD64 — experimental.** Native architecture build/package checks and complete Go suite passed in CI. Manual testing was unavailable.
- **macOS ARM64 — experimental.** Native architecture build/package checks and complete Go suite passed in CI. Manual testing was unavailable.

Native automated checks establish build, test and package behavior on their runners; they do not substitute for comprehensive manual interactive testing. macOS remains experimental for this reason. Windows remains beta because hands-on testing was limited to confirming launch.

## Cross-platform updates

- Native Windows foreground interactive terminals use ConPTY; ordinary non-PTY/background execution uses the Windows process adapter.
- Windows ZIP distribution includes PowerShell install/uninstall scripts. Installer adds the actual user-local install directory to user PATH while preserving existing entries. PowerShell 5.1 compatibility is tested. Optional DDGS provisioning remains separate; Python is not required for core use.
- Native Linux and architecture-specific macOS archives are available. macOS binaries are unsigned/not notarized; Gatekeeper may warn or block. Do not disable security controls; consult the macOS package instructions.
- RTK helper packaging and command-output compression are supported across targets. Existing token optimizations, including context compaction and cache-aware prompt assembly, remain in place.
- Existing Windows credential ACL protections are retained.

## Automated verification

Final native CI: [run #48971660459](https://github.com/ZianConradie/FeatherAgent/actions/runs/48971660459) passed Linux AMD64, Windows AMD64, macOS AMD64 and macOS ARM64, including complete Go test suites and native package checks. Windows package CI also verified the extracted installer, PATH preservation and command discovery/execution from an unrelated working directory in fresh Windows PowerShell 5.1 and PowerShell 7 processes. This evidence is automated; manual limits above still apply.

See [BETA_TESTING.md](BETA_TESTING.md) for Windows installation and [CROSS_PLATFORM.md](CROSS_PLATFORM.md) for detailed qualification scope and limitations.
