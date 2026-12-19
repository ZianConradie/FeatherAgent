# FeatherAgent v0.6.0 release qualification

## Scope

Qualifies the v0.6.0 release candidate from the 6.7 efficiency checkpoint, including the milestone 6.8 Linux release qualification. No provider calls, push, tag, publication, or v0.7.0 work.

## Local automated verification

| Gate | Result |
|---|---|
| Go test suite | Passed after version update; 1,009 tests, 41 packages |
| Go race suite | Passed after version update; 1,009 tests, 41 packages |
| `go vet` | Passed after version update |
| Go build | Passed after version update |
| Frontend tests | Passed after version update; 88 tests |
| Svelte/TypeScript checks | Passed after version update; 344 files, 0 errors/warnings |
| Frontend production build | Passed after version update; 218 modules |
| Wails binding integrity | Passed after version update; 2 tests |
| Benchmark suite | Passed after version update; 40 tests |
| Packaging smoke checks | Passed on rebuilt Linux AMD64 package; extraction, install, help/version, dynamic libraries, RTK, reinstall preservation and cleanup passed, plus independent Full, Terminal, Desktop and Headless mode qualification in isolated directories |
| Gateway, deployment, desktop and transport focused tests | Passed; 58 tests across 4 packages |
| Wails binding integrity rerun | Passed; 2 tests |
| Post-6.8 packaging and deployment rerun | Passed; `cmd/featheragent`, `internal/deployment`, `internal/desktop` with `GOMAXPROCS=1`, `-p 1`, `-parallel 1`; includes new stale-packaging regression tests |
| Post-6.8 Linux packaging smoke rerun | Passed; rebuilt `featheragent-arch-x86_64.tar.gz` checksum and all existing plus new mode checks |

## Platform and manual verification

- Linux AMD64: isolated package smoke passed from the rebuilt package. Verified archive checksum, package contents and architecture, isolated installation under a spaced path, executable help/version, resolved shared libraries, real RTK compression, reinstall preservation of credentials/session files, and cleanup. Original failure cause: stale ignored `bin/featheragent` was v0.5.0, so package was assembled from the wrong build artifact; a fresh v0.6.0 build fixed it. `pack-dist.sh` now derives the intended application version from `cmd/featheragent/main.go` and the RTK version from `integrations/rtk/Cargo.toml`, rejects stale `bin/featheragent` or `feather-rtk` before replacing `dist/featheragent`, and rechecks the copied package binaries before creating the archive. Regression tests cover stale application and RTK binaries, preservation of an existing distribution on failure, and successful matching-version packaging.
- Linux Full mode: installed independently in its own temporary package, prefix, HOME and configuration directory. Verified executable launcher and installed payload, version `v0.6.0`, help, resolved shared libraries, RTK `feather-rtk 0.1.0` and compression, mock runtime turn, session listing, gateway `status`/`start`/`status`/`restart`/`status`/`stop`/`status` with the stopped PID gone, and the live fullscreen TUI routed through the gateway in a pseudo-terminal using an isolated localhost-only config. `/quit` exited cleanly; the gateway remained running until `gateway stop`, then reported stopped. No provider request was made.
- Linux Terminal mode: installed independently and exercised with `featheragent --mock --tui` and `featheragent --demo` in a pseudo-terminal. Verified TUI rendering (`mode mock`/`mode demo`), a completed mock turn (`FeatherAgent mock run`), simulated demo output, and clean `/quit` exit with no gateway process or connection metadata created.
- Linux Desktop mode: installed independently, verified `featheragent desktop extra` argument rejection, and verified `featheragent desktop` reaches the native Wails/GTK window layer (`Platform Info`) and fails cleanly with a non-zero status when `DISPLAY=:9999` is unavailable; gateway cleanup left status stopped. Interactive window rendering, mouse/keyboard interaction, prompt entry, settings and relaunch were not verified by a human and remain manual.
- Linux Headless mode: installed independently and ran `featheragent --headless --mock "safe local prompt"`. Verified completion output, session ID, persisted session under the isolated config root, no alternate-screen TUI escape sequences, no gateway or connection metadata, and session listing.
- Windows AMD64: beta; native build/package and interactive GUI/runtime checks require Windows.
- macOS AMD64 and ARM64: experimental; native build/package and interactive GUI checks require macOS.
- Provider behavior, live cache hits, billed cost, and semantic model quality were not tested. No paid provider requests were made.

## Manual Linux GUI and TUI checklist

Run these on a real Linux desktop session with GTK4/WebKitGTK 6 installed. Keep everything inside a disposable prefix and do not enter a prompt against a paid provider.

```sh
export WORK="$(mktemp -d /tmp/featheragent-manual.XXXXXX)"
export HOME="$WORK/home"
export FEATHERAGENT_CONFIG_HOME="$WORK/config"
export FEATHERAGENT_PREFIX="$WORK/prefix"
mkdir -p "$HOME" "$FEATHERAGENT_CONFIG_HOME/featheragent" "$WORK/project"
tar -xzf dist/featheragent-arch-x86_64.tar.gz -C "$WORK"
bash "$WORK/featheragent/install.sh"
export PATH="$FEATHERAGENT_PREFIX/bin:$PATH"
cd "$WORK/project"
featheragent --version
```

1. Verify the isolated install reports `v0.6.0` and `featheragent --help` exits cleanly. Check `ldd "$FEATHERAGENT_PREFIX/lib/featheragent/bin/featheragent" | grep 'not found'` prints nothing.
2. Terminal demo TUI: run `featheragent --demo`. Verify animated simulated panes render without executing real commands, then type `/quit` + Enter and confirm exit code 0.
3. Terminal mock TUI: run `featheragent --mock --tui`, type `/help` + Enter and close with Esc, then type `hello` + Enter. Verify `FeatherAgent mock run complete.` and a tool/chat pane update, then `/quit` + Enter and confirm exit code 0. Verify `featheragent gateway status` reports `Gateway stopped`.
4. Full live TUI without a provider call:
   ```sh
   cat > "$FEATHERAGENT_CONFIG_HOME/featheragent/config.yaml" <<'EOF'
   providers:
     local:
       base_url: http://127.0.0.1:1/v1
       api_key_env: FEATHER_QA_KEY
   models:
     main: main
   subagents:
     main:
       model: local-test-model
       provider: local
       description: Local QA model
   EOF
   export FEATHER_QA_KEY=unused
   featheragent
   ```
   Verify `READY`, `mode gateway`, tiled panes, `/settings` opening/closing with Esc, input editing and `/quit` + Enter. Then run `featheragent gateway status` (still running), `featheragent gateway stop`, and `featheragent gateway status` (stopped).
5. Headless mode: run `featheragent --headless --mock "safe local prompt"`. Verify `FeatherAgent mock run complete.` and one `[session ...]` line appear without a fullscreen UI, then `featheragent --list-sessions` lists the session.
6. Desktop GUI: with `DISPLAY` or `WAYLAND_DISPLAY` set to a working graphical session, run `featheragent desktop`. Verify the window renders, session creation/selection works, Settings opens/closes, permission/model controls respond, and no missing-library or WebKit error appears. Do not send a prompt to a paid provider. Close the window, confirm `featheragent gateway status`, relaunch `featheragent desktop` against the same session, then close and run `featheragent gateway stop`.
7. Cleanup: run `featheragent gateway stop`, then `rm -rf "$WORK"`. Confirm no `featheragent` gateway process remains.
8. Repeat native install, upgrade-preservation, gateway and GUI/TUI checks on Windows AMD64 and macOS AMD64/ARM64 and record OS versions and results.

## Release readiness

Automated Linux package and non-interactive mode qualification passed, including stale-binary rejection and isolated Full, Terminal, Desktop-routing and Headless checks. Interactive Linux GUI/TTY verification (human window/TUI interaction), native Windows/macOS qualification, and live-provider checks remain outstanding; do not describe v0.6.0 as fully release-qualified until those checks pass.
