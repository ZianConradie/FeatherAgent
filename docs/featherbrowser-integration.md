# FeatherBrowser integration

FeatherAgent embeds a stripped copy of FeatherBrowser v0.1.0 as its default web
runtime. No separate FeatherBrowser installation, Python environment, service or
paid API key is required for search, extraction, HTTP browsing, crawling or
local storage. Chromium remains optional for JavaScript browsing, interaction
and screenshots.

- **Upstream project:** FeatherBrowser v0.1.0 (standalone development target;
  no release tag was created for this integration).
- **Upstream commit:** `9ec6349e716a1b5a1adfb219870771b936076278`.
- **Embedded location:** `internal/featherbrowser/`.
- **Provenance and exclusions:** `internal/featherbrowser/UPSTREAM.md`.
- **Notices and license texts:** `THIRD_PARTY_NOTICES.md`,
  `internal/featherbrowser/THIRD_PARTY_NOTICES.md`, and
  `internal/featherbrowser/licenses/`.

Only two copied files differ from upstream beyond import-path rewrites:
`client.go` adds `SearchProviderNames()` and cache-status constants for the
tool layer, and `search/provider_http.go` identifies the consumer in its HTTP
User-Agent while retaining FeatherBrowser attribution. Search, extraction,
networking, security, browser, crawl and storage behavior is upstream behavior.

Standalone FeatherBrowser v0.1.0 remains a separate, independently usable
product. This integration does not add standalone-only capabilities to
FeatherAgent or claim integration features as standalone FeatherBrowser
features unless they exist independently upstream.

## Installation and packaging

The embedded runtime is compiled into the FeatherAgent binary. Native
packages include the runtime automatically. Distribution scripts also include
`THIRD_PARTY_NOTICES.md` and the embedded FeatherBrowser license/notices under
`share/licenses/featherbrowser/` (installed below the FeatherAgent library
directory).

No browser is bundled or required. Configure `web.browser_executable` or have a
sandbox-capable Chromium/Chrome executable available on `PATH` or standard
system locations to enable the optional Chromium tier. Missing Chromium is
reported by `web_capabilities` and by actionable `BROWSER_UNAVAILABLE` errors;
the HTTP tier and non-browser tools continue to work.

Legacy files under `integrations/ddgs/` remain for compatibility and optional
comparison. The `web.provider: ddgs` configuration label is accepted but, as of
this integration, runtime web tools always use the embedded FeatherBrowser
backend. Python is not required for normal FeatherAgent web tools.

## Configuration

Web settings live under the `web` key in FeatherAgent's global or project YAML
configuration and are editable in `/settings`. They are validated on load;
changes require a gateway/runtime restart for new runtimes.

| Key | Values / default | Behavior |
|---|---|---|
| `web.provider` | `featherbrowser` (default), legacy `ddgs` accepted | Compatibility label; both select the embedded FeatherBrowser runtime. |
| `web.engine` | `auto` (default), `http`, `chromium` | Default browsing/crawl tier. `auto` uses the HTTP tier unless Chromium is explicitly available/selected; Chromium can still be requested per browse call. |
| `web.timeout_seconds` | `0` (uses 30s) or `1`–`300` | Per-request network timeout for embedded FeatherBrowser operations. |
| `web.cache_seconds` | `0` (uses 24h) or `1`–`86400` | Cache TTL. Default effective TTL is 24 hours (86400 seconds), aligned with FeatherBrowser's approved cache TTL. |
| `web.cache_dir` | empty (default application data path) | Cache/storage directory. Relative paths resolve against the project working directory. Default: `<FEATHERAGENT_CONFIG_HOME>/featheragent/featherbrowser/cache`. |
| `web.cache_mode` | `persistent` (default), `private`, `stateless` | `persistent` uses shared SQLite-backed cache/storage; `private` uses client-local in-memory storage for the embedded client; `stateless` disables persistent caching while still allowing extraction. |
| `web.offline` | `false` (default) | Rejects all external requests before DNS/dialing, including browser-engine traffic; cached local retrieval and recall remain available. |
| `web.allow_private_network` | `false` (default) | Explicitly trusts loopback/private destinations for local services. Keep disabled for untrusted/public use. |
| `web.max_chars` | `0` (uses embedded default 12000) or up to `200000` | Default Unicode code-point budget for `web_extract` when a call omits `max_chars`. Other tools have their own bounded budgets. |
| `web.browser_executable` | empty (system discovery) | Optional Chromium/Chrome executable path. Missing/invalid paths fail per browser operation, not runtime construction. |
| `web.python` | legacy compatibility field | Retained for older configuration/legacy tooling; not used by embedded FeatherBrowser. |

Embedded state defaults to the FeatherAgent application-data directory:

```text
<FEATHERAGENT_CONFIG_HOME>/featheragent/featherbrowser/
├── cache/          # SQLite cache, extracted documents, revisions, crawl index
└── screenshots/    # bounded Chromium screenshot artifacts (max 32 retained)
```

Storage is intentionally separate from a standalone FeatherBrowser cache. The
embedded runtime does not read or write standalone FeatherBrowser state.
Session state is per FeatherAgent runtime (one client per live runtime), not
shared between sessions or subagents.

## Tool surface and structured outputs

The production runtime registers these tools through FeatherAgent's normal
tool registry (replacing the earlier Python DDGS shell bridge):

| Tool | Purpose | Key inputs | Output/provenance |
|---|---|---|---|
| `web_search` | Keyless multi-provider metasearch with adaptive selection | `query` (unchanged, required), `max_results`/`limit` (1–100), `mode` (`auto`, `selected`, `all`), `providers`, `category`, `depth`, `force_refresh`, `response_format` (`compact`, `json`) | Query, ranked results with canonical URLs, title, description, rank, score, provider attribution (`providers`), partial flag, per-provider status/error, retrieval timestamp, cache status. No automatic page fetching. |
| `web_extract` | Fetch and deterministically extract/convert one public URL or supported document | `url`, `format` (`markdown`, `plain`, `json`, `html`), `mode` (`raw`, `full`, `main`, `focused`), `query`, `max_chars` (0–200000 Unicode code points), `page`, `sections`, `include_comments`, `include_navigation`, `diagnostics`, `private`, `response_format` | Bounded content, final URL, document ID, revision, title, author, published date, source format, truncation/omission metadata, cache status. Supports HTML, text, Markdown, JSON, XML, CSV, PDF, DOCX and PPTX. Content is marked untrusted in compact output. |
| `web_fetch` | Compatibility paginated Markdown fetch | URL/output options compatible with earlier agent usage | Preserves earlier interface while using embedded extraction; bounded output and provenance. |
| `web_browse` | Isolated HTTP or optional Chromium browser session | `url`, `session`, `close_session`, `engine` (`auto`/`http`/`chromium`), `max_chars` (default 6000), `response_format`, `screenshot`, `actions` (`back`, `forward`, `wait`, `scroll`, `click`, `type`, `select`; a `click` may include `allow_submit` plus same-origin `submit_url`) | Session URL/title/revision/text/elements (capped at 80), changed/removed markers (capped at 80), optional screenshot path; untrusted content. Omit `session` for a one-call ephemeral session. Reuse a stable session name across calls for interaction. When an action uses a reference from the current page, omit `url` so the page is not reloaded before the action. |
| `web_crawl` | Bounded scoped crawl and background job control | `action` (`run`, `start`, `status`, `pause`, `resume`, `cancel`), `job_id`, `url`, `scope` (`domain`, `subtree`, `unrestricted`), `engine`, `max_pages`, `max_depth`, `workers`, limits, timeouts, `delay`, `retries`, `disable_sitemaps`, `private`, `response_format`, `max_chars` | Crawl state, attributed index entries and bounded output; jobs are process-local and bounded per runtime. |
| `web_recall` | Local stored-document/cache retrieval | `action` (`search`, `recall`, `revisions`, `diff`, `stats`, `clear`), `query`, `limit`, `document_id`, `revision`, `from`, `to`, `max_chars` (default 12000), `expired_only`, `authorized`, `response_format` | Local full-text search or revision/recall content with provenance and bounded compact output; supports offline retrieval. `clear` is state-changing and requires approval. |
| `web_capabilities` | Capability and provenance discovery without network requests | none | JSON report: upstream name/version/commit/embedded flag, available tools, search providers/modes/categories, extraction formats/input types/budget/count unit, browse engine/Chromium availability/actions/screenshots, crawl scopes/orders/engines, storage mode/directory/offline flag, and security limits. |

Tool arguments reject unknown fields and trailing data. Outputs are bounded;
default compact outputs use concise text, while `response_format: "json"`
returns the structured FeatherBrowser response for agent/tool consumers.

Cancellation propagates from FeatherAgent's turn context into embedded network,
extraction, search, browser and crawl operations. Background crawl jobs are tied
to the runtime and cancelled on `FeatherBrowserTools.Close()` or runtime
shutdown. Bounded retries apply to read-only requests with backoff and
`Retry-After`; state-changing browser actions are never automatically retried.

## Permissions and security boundaries

FeatherAgent does not gain broader permissions because it uses FeatherBrowser.
FeatherAgent's permission evaluator classifies web operations before execution:

- **Deterministically read-only/safe:** `web_search`, `web_extract`,
  `web_fetch`, `web_capabilities`, `web_crawl`, read-only `web_browse`
  navigation actions (`back`, `forward`, `wait`, `scroll`) and read-only
  `web_recall` actions (`search`, `recall`, `revisions`, `diff`, `stats`).
- **Requires explicit approval (not auto-approved):** `web_browse`
  `click`/`type`/`select` (can change remote page state) and `web_recall
  clear` (removes local cached documents). Unknown browser actions or malformed
  arguments fail closed. Plan and Auto modes deny these without configured
  approval; Bypass permits them only under that explicit permission mode.
- **Bypass does not bypass the embedded runtime's own security policy.**
  FeatherAgent permissions control whether a tool call executes; FeatherBrowser
  still enforces URL validation, private-network blocking, TLS verification,
  offline mode and resource bounds.

Embedded security behavior inherited from FeatherBrowser:

- Fetched content is untrusted input; prompt-injection-like text is not
  sanitized into trusted instructions.
- Loopback, private, link-local, multicast, unspecified, carrier-grade NAT,
  documentation/benchmark/reserved ranges are blocked by default unless
  `web.allow_private_network` is explicitly enabled.
- DNS rebinding is mitigated by resolving and validating every destination
  before dialing the validated IP.
- TLS certificate verification is always enabled (no insecure-skip-verify
  option); redirects are bounded and validated to HTTP(S).
- Offline mode prevents all external requests, including browser-engine
  traffic, before DNS/dialing.
- Request bytes, decompressed bytes, redirects, concurrency, timeouts,
  browse sessions (max 4 active per runtime), background crawls (bounded job
  registry with retention/limits), screenshots (max 32 retained) and output
  characters are bounded. Downloaded files are never executed.
- Authenticated browser sessions are isolated per session key; ephemeral
  sessions use internal keys that cannot collide with named sessions; private
  storage mode keeps documents out of shared persistent storage. Credentials,
  cookies and authorization headers are not placed in ordinary tool outputs or
  logs.

## Issue #1 scope mapping

| Issue #1 goal | Implementation / evidence |
|---|---|
| Integrate FeatherBrowser into the agent runtime | Live `runtimebuild.Build` constructs `FeatherBrowserTools`; production registry registers all web tools; `internal/runtimebuild/featherbrowser_test.go` verifies production wiring/config/capabilities. |
| Replace existing web search/extraction implementation | Legacy `internal/tools/webtools.go` removed from runtime; embedded tools replace it. Legacy DDGS bridge files/label retained for compatibility/comparison. |
| Improve search result quality and reliability | Multi-provider keyless metasearch, canonical URL deduplication, deterministic reciprocal-rank fusion, provider health/cooldowns, explicit partial-success/provider error reporting, attribution. Live comparative observations are recorded below. |
| Intelligent extraction and removal of irrelevant/repetitive content | Staged fetch/parse/clean/extract/normalize/optimize/render pipeline removes navigation, ads, cookie banners, comments (unless requested), footers and scripts while retaining useful structure, metadata and source wording. |
| Selective content retrieval | `web_extract` supports `mode`, `query` focused selection, `sections`, pagination (`page`) and Unicode character budgets (`max_chars`), avoiding unnecessary context. |
| Source attribution and document structure | Search results retain provider attribution; extraction returns final URL, document/revision IDs, title/author/date and structured Markdown/JSON; crawl index entries and artifacts preserve source URLs. |
| Web content caching | Shared SQLite cache with 24h default TTL, persistent/private/stateless modes, cache-status reporting, revision history, diff and local full-text recall. Tests verify persistence across client restart and private isolation. |
| Document ingestion including PDFs | HTML, text, Markdown, JSON, XML, CSV, PDF, DOCX and PPTX ingestion; PDF/DOCX/PPTX fixtures tested through extraction and agent runtime; bounded parser behavior documented as a limitation. |
| Avoid unnecessary context/token consumption | Compact text output by default, explicit character budgets (Unicode code points, no production tokenizer), section/pagination/focused retrieval, bounded snippets and tools that do not auto-fetch search result pages. |
| Modularity/independent maintainability | Copied packages remain independent of FeatherAgent code; wrappers live in `internal/tools`/`internal/runtimebuild`; provenance and update procedure are in `UPSTREAM.md`; standalone FeatherBrowser remains separate. |

## Comparative evidence (DDGS baseline vs embedded FeatherBrowser)

Evidence was collected on 2026-12-22 on the local Linux environment with
network access using identical queries and local fixtures. Raw outputs and
method notes are recorded in FeatherBrowser
`benchmarks/results/m9-live-search-comparison.txt` and
`benchmarks/results/m9-extraction-comparison.txt`. This is a small observation,
not a general quality or performance guarantee.

### Live search (limit 10, standard depth)

Two fixed queries were run against the legacy Python DDGS bridge
(`ddgs==9.16.1`) and FeatherBrowser adaptive search (`freeserp` + `tavily`
keyless; requested 10 results):

- `Go context cancellation`: both returned 10 results with relevant top results
  (Go documentation/blog/Stack Overflow). FeatherBrowser returned 10/10 direct
  canonical URLs with provider attribution; 4 of 10 DDGS results had opaque
  `/go/v1/...` redirection URLs rather than usable destination URLs.
  FeatherBrowser reported `partial: true` because Tavily's keyless endpoint
  returned HTTP 429 (`RATE_LIMITED`, retryable), while FreeSerp returned 10
  results with explicit provider status.
- `SQLite transaction isolation`: DDGS ranked SQLite's isolation page first,
  but 9 of 10 results used opaque redirection URLs. FeatherBrowser returned
  10/10 direct URLs and ranked `sqlite.org/isolation.html` at position 6
  behind several less-focused results, while including SQLAlchemy transaction
  documentation and SQLite transaction-control material. FeatherBrowser again
  reported partial success due to Tavily 429 and retained explicit attribution.

Overall: the one-shot observation supports using embedded FeatherBrowser for
the integrated agent because its result URLs are directly usable for follow-up
extraction, it reports partial failures and provenance structurally, and it
provides the cache/PDF/document capabilities the agent needs. It does **not**
establish that FeatherBrowser search relevance is uniformly better than DDGS;
ranking quality varies by query and live provider reliability/rate limits
remain external. DDGS search can be competitive for raw web relevance, but its
observed opaque URLs, lack of structured attribution/partial status and lack of
document extraction make it weaker as the integrated runtime. Legacy DDGS
files remain available for optional comparison; Python is not required.

### Extraction (deterministic local fixtures)

Using `internal/tools/testdata` served from a local HTTP server:

- `article.html`: DDGS/trafilatura retained the main article and table but
  included the comments section (`Great post, thanks!`) and omitted the byline,
  figure caption and code fence details. FeatherBrowser retained the byline,
  figure/caption and code fence, removed navigation/cookie banner/sidebar/
  comments/ad/footer/script noise, and returned document/revision provenance.
- `complex.html`: both retained multilingual text, nested lists, table, blockquote
  and code. FeatherBrowser retained the image reference and removed
  advertisement/cookie/footer noise; DDGS retained the core content.
- Document formats: FeatherBrowser successfully extracted the local `sample.pdf`
  (195 characters, title `Feather PDF Sample`), `sample.docx`, `slides.pptx`,
  `notes.md`, `table.csv` and `data.json` with source format, document ID and
  revision. The DDGS bridge's HTML-only trafilatura path exited non-zero on the
  binary PDF fixture (`page contained no extractable content`).

## Verification and tests

Deterministic tests (local servers, fixtures and scripted providers) cover:

- `internal/tools/featherbrowser_tools_test.go`: tool validation, search
  attribution/cache/partial failures, extraction provenance/focused/bounded
  output, `web_fetch` compatibility, browse actions/sessions and Chromium
  unavailability, crawl lifecycle/recall/revisions/diff/offline, private-network and bad-URL blocking, cancellation/cleanup, persistence across restarts,
  private isolation, ephemeral-session collisions, screenshot retention, crawl
  limits and background-job caps, schema coverage for all seven tools, and
  browse/recall output bounds.
- `internal/runtimebuild/featherbrowser_test.go`: live `Build` wiring, config
  mapping, default application data path, capabilities report, graceful missing
  Chromium error and offline uncached rejection.
- `internal/integration/featherbrowser_integration_test.go`: end-to-end tests
  through the real FeatherAgent agent loop, registry and permission manager:
  search, HTML/PDF extraction, browser navigation, crawl run/index, local
  recall, capabilities/provenance, Plan and Auto permission denial of
  click/clear, context cancellation during blocking search, Chromium
  unavailability, and concurrent tool calls.
- `internal/permissions/permissions_test.go`: deterministic classification of
  web tool arguments, including side-effecting actions and fail-closed parsing.

Run targeted tests with:

```sh
go test ./internal/tools ./internal/config ./internal/permissions ./internal/runtimebuild ./internal/integration
go test -race ./internal/tools ./internal/runtimebuild ./internal/integration
```

Live-provider checks are opt-in and separate from ordinary deterministic tests;
they do not gate CI.

## Native CI qualification

Implementation commit `eec95aad52e2dcb66564b8ee75b904866a00fc7b` passed
FeatherAgent's native cross-platform CI run
[51023447611](https://github.com/ZianConradie/FeatherAgent/actions/runs/51023447611)
on 2026-12-22 on Linux AMD64, Windows AMD64, macOS AMD64 and macOS ARM64.
An earlier run on implementation commit
`eeafaf28db7aca8c8bc4f2a1926063aa61ddc27f` failed on Windows/macOS because a
PDF test fixture was line-ending converted on Windows and the recall
qualification benchmark's single-output token margin was narrower than
per-platform metadata variance. Commit `eec95aad52e2dcb66564b8ee75b904866a00fc7b`
marked binary fixtures via `.gitattributes`, ordered screenshot retention
chronologically, and widened the recall qualification workload to two terminal
outputs while keeping exact tool-call assertions. The first two attempts of run
`51023447611` had the macOS ARM64 job cancelled while queued by GitHub-hosted
runner availability; rerunning the failed job (attempt 3) completed all four
targets successfully. Full Go tests, targeted race tests and the other local
checks recorded in FeatherBrowser `docs/milestone9-report.md` passed; final
documentation-only changes are verified by the repository's native workflow.

## Remaining limitations

- Search providers are keyless public services; availability, ranking, result
  freshness and keyless rate limits (for example Tavily HTTP 429) are external.
  Partial success is explicit, not hidden, but a provider outage reduces
  coverage. No query rewriting or access-control bypass is performed.
- Live comparative evidence is a small two-query observation plus local
  fixtures, not a large-scale relevance or latency qualification; no general
  search-quality superiority is claimed.
- Chromium is optional and not bundled. JavaScript rendering, interaction and
  screenshots require a compatible installed Chromium; native Windows/macOS
  browser qualification remains outstanding as documented in FeatherBrowser's
  milestone reports. Application-level browser controls are not OS sandboxing.
- PDF/DOCX/PPTX parsing is bounded in application code but does not provide
  OS-level resource isolation for parser edge cases; treat documents as
  untrusted and rely on download/output limits.
- SQLite storage enforces logical quotas; physical WAL/filesystem overhead is
  not strictly capped. Crawl pause/resume state is process-local and does not
  survive gateway/runtime restart.
- Historical session/tool outputs may contain fetched untrusted text; no general
  HTML sanitizer or content-attestation layer exists.
- Standalone FeatherBrowser and embedded integration are versioned separately;
  integration behavior here is not a claim about standalone capabilities beyond
  the copied upstream code.

## Troubleshooting

- **`BROWSER_UNAVAILABLE`**: Chromium was requested but not found or failed to
  start. Install a sandbox-capable Chromium/Chrome, set
  `web.browser_executable`, or omit `engine: "chromium"`/screenshots to use the
  HTTP tier. Check `web_capabilities` for `browse.chromium`.
- **Private-network/SSRF rejection**: local/private destinations are blocked by
  default. For a trusted local service only, set `web.allow_private_network:
  true` in configuration (or use the test harness); do not enable it for
  untrusted content.
- **Offline errors**: when `web.offline: true`, uncached URLs fail before
  network access. Use cached documents, `web_recall`, or disable offline mode
  for new external requests.
- **Permission denied on `web_browse` click/type/select or `web_recall clear`**:
  these are intentionally classified as side-effecting. Use Manual/Auto
  approval where the active policy permits it, or Bypass only when explicitly
  trusted. Plan mode denies them.
- **Cache/storage location or reset**: check `web_capabilities.storage` and
  `web.cache_dir`. Default embedded state is under
  `<FEATHERAGENT_CONFIG_HOME>/featheragent/featherbrowser/` and is separate from
  standalone FeatherBrowser. Set `web.cache_mode: private` or `stateless` for
  less persistent storage.
- **Provider rate limits/partial results**: inspect `partial` and per-provider
  status in JSON output (or `providers:` line in compact output). Wait for
  `Retry-After`/cooldown; do not bypass provider restrictions. Use another
  configured public provider/category or retry later.
- **Legacy DDGS expectation**: `web.provider: ddgs` is accepted as a
  compatibility label but does not invoke Python. If a tool reports
  `WEB_UNAVAILABLE`, ensure the runtime was built with the embedded web tools
  (production `runtimebuild.Build` does this) rather than the mock runtime.
- **Gateway/config changes**: `web.*` changes require a gateway restart before
  new runtimes use them; active sessions may report restart-required behavior as
  described in the main README.
