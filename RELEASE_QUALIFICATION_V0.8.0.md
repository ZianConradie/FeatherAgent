# FeatherAgent v0.8.0 release qualification

## Scope

This release includes Issue #9 (PR #14), native root and nested FEATHER.md and AGENTS.md support. It retains the completed Issue #8 tool-pane lifecycle fixes and Issue #7 lazy MCP discovery from v0.7.2. No other issue is included.

## Local qualification

On the release candidate, gofmt, `git diff --check`, module verification, `go vet ./...`, `go build ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...` and govulncheck all passed. Frontend `npm run check`, all 103 tests, production build and `npm audit --audit-level=low` passed with zero reported vulnerabilities. The Linux AMD64 archive checksum, install/uninstall smoke tests and Full, Terminal, Desktop and Headless package-mode checks passed. Upgrade/install/uninstall checks passed from v0.6.0, v0.6.1, v0.7.0, v0.7.1 and v0.7.2, preserving user data.

The Rust companion build emitted existing upstream warnings for unused code and unexpected cfg features. These warnings did not fail the locked build.

## Native qualification and artifacts

The Cross-platform Go CI workflow runs on Linux AMD64, Windows AMD64, macOS AMD64 and macOS ARM64. It validates final packages, installation/uninstallation and upgrades from published v0.6.0, v0.6.1, v0.7.0, v0.7.1 and v0.7.2 releases. Successful tagged runs stage the verified platform archives and SHA-256 sidecars.

The final Issue #9 implementation source passed all four native targets in [CI run 51448273399](https://github.com/ZianConradie/FeatherAgent/actions/runs/51448273399). The first post-merge main run passed Linux AMD64, Windows AMD64 and macOS AMD64. macOS ARM64 was cancelled before runner allocation after repeated hosted-runner capacity retries in [CI run 51456094166](https://github.com/ZianConradie/FeatherAgent/actions/runs/51456094166). The v0.8.0 release-preparation commit passed Linux AMD64, Windows AMD64, macOS AMD64 and macOS ARM64 in [CI run 51470723781](https://github.com/ZianConradie/FeatherAgent/actions/runs/51470723781), after two macOS ARM64 runner-allocation cancellations and successful retries. All five upgrade paths passed on every platform.

## Limitations

Linux AMD64 and Windows AMD64 remain supported. macOS AMD64 and ARM64 remain experimental. Windows and macOS packages are unsigned. Interactive macOS and live-provider validation are not claimed.
