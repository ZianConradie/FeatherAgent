# FeatherAgent v0.9.1 release qualification

## Scope

The release contains the quality stabilization changes since v0.9.0, followed by version, packaging, workflow and documentation updates. No unrelated application features are included.

## Qualification

| Area | Evidence |
|---|---|
| Windows manual acceptance | Reported passed for text replacement, multiline input, screenshot interpretation, overlay transparency, emergency Stop, overlay cleanup and GUI responsiveness |
| Emergency Stop | Intentionally latched until gateway restart |
| Remaining Windows cases | Cancellation during active typing and additional DPI configurations remain unverified |
| macOS | Native automated qualification; interactive Computer Use acceptance remains outstanding |
| Previous main CI | [Post-merge qualification](https://github.com/ZianConradie/FeatherAgent/actions/runs/53117310850) passed shared checks and Linux AMD64, Windows AMD64, macOS AMD64 and macOS ARM64 |
| Release evidence | Tagged CI verifies native packages, upgrade paths and the complete set of SHA-256 checksums. Published asset verification is recorded in the release process. |

## Data handling

Screenshots remain ephemeral model context and are excluded from persisted history. Native platform permissions remain authoritative. Emergency Stop requires a gateway restart before further Computer Use actions.
