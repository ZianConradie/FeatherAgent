# Embedded FeatherBrowser provenance

FeatherAgent embeds a stripped copy of FeatherBrowser's production Go
packages so users never need to install FeatherBrowser separately.

| Field | Value |
|---|---|
| Upstream project | FeatherBrowser |
| Upstream version | v0.1.0 (standalone development target; no release tag created) |
| Upstream commit | `9ec6349e716a1b5a1adfb219870771b936076278` |
| Copied location | `internal/featherbrowser/` |
| Commit date | 2026-12-22 |

## Copied content

The production packages were copied from the upstream commit and their import
paths were rewritten from `github.com/ZianConradie/FeatherBrowser/...` to
`github.com/featheragent/featheragent/internal/featherbrowser/...`:

- `pkg/featherbrowser`: `batch.go`, `browser.go`, `client.go`, `crawl.go`,
  `storage.go`
- `internal/config`, `internal/security`, `internal/network`,
  `internal/search`, `internal/extract`, `internal/storage`, `internal/browser`,
  `internal/crawl`, `internal/optimize`

Upstream tests, test fixtures, CLI entry points, HTTP/MCP adapters, interface
qualification harnesses, build scripts and documentation were intentionally
stripped. FeatherAgent's own tests cover the embedded runtime. Upstream's
`LICENSE`, `THIRD_PARTY_NOTICES.md` and `licenses/` attribution files are
retained alongside the copied packages. Extraction test fixtures used by
FeatherAgent tests were copied into `internal/tools/testdata/`.

## Local modifications

Only two copied files differ from the upstream commit beyond import-path
rewrites:

1. `client.go`
   - Added `SearchProviderNames()` so the capabilities tool can report
     configured providers without performing network requests.
   - Added exported search cache status constants (`CacheStatusHit`,
     `CacheStatusMiss`, `CacheStatusBypass`, `CacheStatusDisabled`) for the
     tool layer.
2. `search/provider_http.go`
   - Changed the provider HTTP `User-Agent` from
     `FeatherBrowser/0.1.0-dev (https://github.com/ZianConradie/FeatherBrowser)`
     to
     `FeatherAgent/0.7.2 (embedded FeatherBrowser/0.1.0; https://github.com/ZianConradie/FeatherBrowser)`
     to identify the embedded consumer while retaining upstream attribution.

No search, extraction, networking, security, browser, crawl or storage behavior
was changed. The copied packages remain independent of FeatherAgent code; only
FeatherAgent's `internal/tools` and `internal/runtimebuild` layers wrap them.

## Updating the embedded copy

Re-copy the packages from a qualified FeatherBrowser commit, rewrite imports,
re-apply the two local modifications above (or document replacements), update
this file and the provenance constants in `internal/tools/featherbrowser.go`,
then run `go mod tidy`, `go test ./...` and the security/cancellation test suite.
