# FeatherAgent v0.7.2 release qualification

## Scope

Issue #7 (PR #12) provides lazy MCP discovery through `load_tool`. This was first released in v0.7.1 and is retained here. Issue #8 (PR #13) fixes tool pane terminal states, cancellation, late events, restoration and cleanup across the TUI and desktop. No other issue is included.

## Local qualification

Linux AMD64:

| Check | Result |
|---|---|
| gofmt, git diff --check, go mod verify, go vet, go build | Pass |
| Full Go tests and race tests | Pass |
| govulncheck v1.11.0 | No vulnerabilities found |
| Frontend check, production build and tests | Pass, 103 tests |
| npm audit | 0 vulnerabilities |
| Linux package build, SHA-256 and smoke tests | Pass |
| Full, Terminal, Desktop routing/headless and Headless mode checks | Pass |
| Upgrade and uninstall from published v0.6.0, v0.6.1, v0.7.0 and v0.7.1 | Pass |

## Native qualification

The [cross-platform workflow](https://github.com/ZianConradie/FeatherAgent/actions/workflows/cross-platform.yml) runs the full native checks on Linux AMD64, Windows AMD64, macOS AMD64 and macOS ARM64. It verifies installation, uninstall and upgrades from the four pinned published releases. Tagged runs stage the tested archives and SHA-256 sidecars.

## Limitations

Linux AMD64 and Windows AMD64 remain supported. macOS AMD64 and ARM64 remain experimental. Windows and macOS packages are unsigned. Interactive macOS qualification and live-provider validation are not claimed.
