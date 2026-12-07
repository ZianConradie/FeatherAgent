# feather-rtk

A stripped-down RTK fork used by FeatherAgent for command-specific terminal
output compression. See `ATTRIBUTION.md` for upstream provenance and licensing.

## Scope

The binary reads command output on stdin and writes a compressed form to
stdout. It never executes the command itself. Filters are selected explicitly
or auto-detected from the input.

Supported filters: `cargo-test`, `pytest`, `go-test`, `go-build`, `ctest`,
`tsc`, `vitest`, `grep`, `rg`, `find`, `fd`, `git-log`, `git-diff`,
`git-status`, `log`, `mypy`, `ruff-check`, `ruff-format`, `sqlfluff-lint`,
`prettier`, `phpunit`, `pest`, `paratest`, `php-test`, `ecs`, `phpstan`,
`pint`.

## Build

Requires a Rust toolchain supporting edition 2024 (rustc 1.91 or newer).

```sh
cargo build --release
```

The binary is written to `target/release/feather-rtk`. FeatherAgent looks for
it there, on `PATH`, or at `FEATHERAGENT_RTK_BIN`.

## Usage

```sh
go test -json ./... | feather-rtk pipe -f go-test
git diff | feather-rtk pipe -f git-diff
some-command | feather-rtk pipe
some-command | feather-rtk pipe --passthrough
```

The companion never worsens output: if a filter does not reduce the input, the
original text is printed unchanged.
