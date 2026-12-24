# FeatherAgent v0.8.0 — Native Project Instructions

FeatherAgent v0.8.0 adds native, scoped project guidance while retaining the v0.7.2 tool-pane fixes and v0.7.1 lazy MCP discovery.

## Highlights

- Automatically discovers root and nested FEATHER.md and AGENTS.md files. Existing AGENTS.md repositories work without changes.
- Root instructions apply across the project. Nested instructions are loaded for the relevant directory before a path-targeted operation runs.
- When both formats exist in one directory, both are available and FEATHER.md has precedence. Nested instructions take precedence over root guidance.
- Instructions refresh when files change and nested scope resets between turns. Active files can be inspected with /instructions in the local TUI or the project_instructions tool in GUI and headless sessions.
- The shared runtime applies the feature across TUI, GUI, headless runs, subagents, resumed sessions and worktrees.

Project instruction files are untrusted guidance. They cannot change system security rules, permission modes or approval requirements. Explicit user instructions take precedence. For directory-specific operations, FeatherAgent uses explicit file paths or terminal working directories to determine scope.

## Upgrade

Existing configuration, credentials, sessions and usage data remain readable. Gateway protocol v1 is unchanged. Automated upgrade qualification covers published v0.6.0, v0.6.1, v0.7.0, v0.7.1 and v0.7.2 distributions.

Linux AMD64 and Windows AMD64 remain supported. macOS AMD64 and ARM64 remain experimental. Windows and macOS packages are unsigned. The Windows installer requires a process-scoped RemoteSigned execution policy or an approved equivalent.

See RELEASE_QUALIFICATION_V0.8.0.md for qualification results and limitations.
