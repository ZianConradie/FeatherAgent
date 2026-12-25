# FeatherAgent v0.9.0 release qualification

## Scope

This release adds Issue #2 Computer Use capabilities and fixes first-message submission in a fresh desktop workspace. Existing provider configuration, sessions, permissions, installation data and protocol compatibility are preserved.

## Qualification matrix

| Area | Evidence | Result |
|---|---|---|
| Go tests and race detection | `bash verify.sh` | Passed locally, including all-package tests and race detection |
| Frontend checks and tests | `npm run check`, `npm test`, `npm run build` | Passed locally; 107 frontend tests |
| Linux X11 desktop fixture | Isolated CI fixture | Passed in prior Linux native CI; rerun required after release-prep changes |
| Linux GNOME Wayland | Manual controlled fixture: screenshot, authorized input, persistent authorization across Gateway restart and Stop control | Passed in prior authorized fixture run; live post-fix GUI Send remains unverified |
| Windows/macOS Computer Use | Native compilation and automated tests only | Interactive acceptance not performed |
| Installation and upgrade | Native package and upgrade checks from v0.6.0 through v0.8.0 | v0.8.0 archive hashes verified locally; native candidate run pending |
| Release archives and checksums | Tagged workflow artifacts for all four targets | Pending final tagged run |

## Security and data handling

The OS portal or native platform controls remain authoritative. The GNOME extension is optional and user-installed. Restore tokens use the OS credential store. Screenshot bytes are held in memory for multimodal provider requests and are excluded from persisted session history. Permission modes continue to gate screenshot and desktop actions. Emergency stop terminates the active runtime's desktop session.

## Final CI and publication evidence

The pre-release Computer Use change passed shared qualification and complete native Go tests plus race detection on all four targets in [CI run 51798951194](https://github.com/ZianConradie/FeatherAgent/actions/runs/51798951194). This run predates the release version bump and must not be treated as the final release run.

Final merge, tagged workflow, release asset, checksum and upgrade evidence will be recorded here after completion.
