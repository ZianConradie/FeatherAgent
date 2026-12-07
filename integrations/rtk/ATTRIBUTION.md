# Upstream attribution

This directory is a stripped-down fork of **RTK** (Rust Token Killer):

- Upstream: https://github.com/rtk-ai/rtk
- Upstream revision: `15bbde24ccd73d2c823edafad5037915133fed47` (2026-12-06)
- Upstream licence: Apache License 2.0 (see `LICENSE`)
- Upstream authors: RTK AI Labs and contributors

FeatherAgent retains the command-specific output filters and the stdin `pipe`
entry point. The following upstream components are **not** included:

- Agent hooks and `rtk init` integration installers
- Token-savings analytics, `gain` and telemetry
- `discover` / `learn` integrations
- Pipeline engine (`engine/`, BUSL-1.1), plugins and proxy daemon
- Per-agent setup helpers, install script and release packaging

Because the BUSL-1.1 engine is not linked, this fork contains only Apache-2.0
licensed code. Files copied from upstream remain under the upstream Apache-2.0
licence; the original copyright and licence notices are preserved in
`LICENSE`. The `LICENSE` file is copied verbatim from the recorded upstream
revision and retains the upstream `Copyright 2026 RTK AI Labs` notice. Local
modifications are limited to pruning modules and adding a minimal `pipe`-only
command line.

The `text/` crate (`rtk-text`) is also from the upstream repository and remains
Apache-2.0.
