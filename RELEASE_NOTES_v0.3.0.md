# FeatherAgent v0.3.0 — draft beta release notes

**Status: beta qualification; not published.** No release tag or release assets have been created. macOS remains experimental pending manual testing.

## Cross-platform distributions

Native package builds and installation checks now cover Linux AMD64, Windows AMD64 and macOS AMD64/ARM64. Windows includes a user-local ZIP installer and uninstall script; macOS packages are architecture-specific archives. Existing Linux distribution behavior is retained. DDGS is optional and provisioned separately; core runtime does not require Python.

## Functionality and portability

- Native Windows terminal support uses ConPTY for foreground interactive sessions, with ordinary non-PTY execution supported separately.
- RTK command-output compression and token-savings reporting are retained across supported build targets.
- Existing token optimizations, including context compaction and stable cache-aware prompt assembly, remain in place.
- Credentials continue to use restrictive platform-specific protection; Windows credential ACL policy is not relaxed.

## Qualification evidence and limits

Automated native CI run [#48954050997](https://github.com/ZianConradie/FeatherAgent/actions/runs/48954050997) passed on all four target architectures, including full Go suites and native package checks. Focused local race-detector tests passed for tools, agent, TUI, RTK, web, config and usage packages. CI/package checks are automated verification, not interactive user acceptance testing. Manual Windows/macOS testing remains outstanding; macOS is experimental. Packages linked below are temporary CI artifacts, not published release downloads.

- [Linux AMD64 beta package](https://github.com/ZianConradie/FeatherAgent/actions/runs/48954050997) — `featheragent-linux-amd64`
- [Windows AMD64 beta package](https://github.com/ZianConradie/FeatherAgent/actions/runs/48954050997) — `featheragent-windows-amd64`
- [macOS AMD64 experimental package](https://github.com/ZianConradie/FeatherAgent/actions/runs/48954050997) — `featheragent-darwin-amd64`
- [macOS ARM64 experimental package](https://github.com/ZianConradie/FeatherAgent/actions/runs/48954050997) — `featheragent-darwin-arm64`

See [BETA_TESTING.md](BETA_TESTING.md) for Windows installation, practical checks and bug reporting. See [CROSS_PLATFORM.md](CROSS_PLATFORM.md) for detailed scope and evidence.
