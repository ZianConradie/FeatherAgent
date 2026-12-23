# FeatherAgent Token Benchmark

This document records the deterministic Milestone 10C token baseline, the audit of avoidable overhead, the implemented optimizations, and the before/after comparison. All numbers below are **local `cl100k_base` estimates**, not claims about a live provider. No paid API credits were used.

For live competitor measurements, see [LIVE_BENCHMARK.md](LIVE_BENCHMARK.md).

The measurements in this document are historical deterministic results.

## How to reproduce

```sh
go test -count=1 -run TestTokenBenchmark -v ./internal/benchmark
```

The suite creates a temporary workspace and runs the real agent runtime, real tools, real session/usage accounting and real subagent/MCP lifecycle with scripted providers. It never opens a network connection or a paid provider. The tool-schema survey is part of the same test.

The fixed `CORE.md`/`SOUL.md` fixtures live in `internal/benchmark/benchmark.go`; real user prompts vary. Each run is deterministic (a regression test compares two runs).

## Measurement definitions

- **Provider request**: one model round. The scripted provider records `tokens.Counter.Request` for every request.
- **Input tokens**: cumulative local prompt estimate across all main and auxiliary requests, matching the fields persisted by `usage.Tracker` when no provider usage is reported.
- **Uncached input**: input minus provider-reported cached input. In deterministic runs cached usage is unknown, so uncached equals the local input estimate.
- **Output tokens**: cumulative local estimate of response text and tool-call arguments.
- **Initial prompt**: system prompt plus request framing for the first main request.
- **Tool schemas**: the JSON schemas sent with every request, measured individually and collectively.
- **Peak context**: the largest single request estimate seen in main or child requests.
- **Auxiliary calls**: requests whose category is not `main` (compaction, permission classification, subagent, RTK/service/`/btw` roles).
- **Cached tokens**: only recorded when a provider reports them. Deterministic scripted runs report no cache usage, so `cached=0` below is *unknown*, not "no cache saved". Uncached input is input minus cached input; with unknown cache it equals the local input estimate.
- **Provider-reported usage**: the usage wrapper preserves a provider's reported input/output/cached values instead of replacing them with estimates. A regression test verifies that path separately.

## Static initial-context survey

Standard live registry: 15 tools (`terminal`, `process`, `read_file`, `edit_file`, `write_file`, `web_search`, `web_fetch`, `memory`, `skill`, `todo`, `ask_user`, `session_search`, `load_tool`, `delegate`, `message_agent`).

| Component | Baseline tokens | Optimized tokens |
|---|---:|---:|
| Core prompt fixture | 69 | 69 |
| SOUL fixture | 14 | 14 |
| Skill index (bundled skill) | 42 | 42 |
| Subagent profile index | 24 | 24 |
| MCP integration index | 0 | 0 |
| **System prompt + framing** | **153** | **153** |
| **All tool schemas** | **1295** | **1128** |
| **Initial request total** | **1451** | **1284** |

Project memory is deliberately not injected, so its ordinary-request overhead is **0 tokens**. Project instructions are not loaded automatically; only global `CORE.md`/`SOUL.md` and the skill/subagent indexes enter the prefix. MCP integrations are discovered on demand through `load_tool` rather than listed in ordinary prompts. Tool schemas remain the dominant static cost.

### Baseline tool schemas, individually

| Tool | Tokens | Tool | Tokens |
|---|---:|---|---:|
| `terminal` | 109 | `process` | 110 |
| `read_file` | 68 | `edit_file` | 78 |
| `write_file` | 60 | `web_search` | 82 |
| `web_fetch` | 73 | `memory` | 73 |
| `skill` | 110 | `todo` | 116 |
| `ask_user` | 108 | `session_search` | 109 |
| `load_tool` | 49 | `delegate` | 84 |
| `message_agent` | 66 | | |

After compaction of redundant descriptions and defaults, the same schemas total **1128** tokens. Tool capability, required fields, enums, limits and security-relevant arguments are unchanged.

## Workloads

All workloads use the same full registry and prompt fixtures.

1. **simple_question** — one conversational answer, no tools.
2. **read_source_file** — read a small Go file and explain a function.
3. **edit_and_test** — read, exact-string edit, run a shell test, report.
4. **multi_file_bug** — investigate three related files and report.
5. **large_terminal_output** — `seq 1 20000` (about 108 KB of output).
6. **repeated_reads** — read the same unchanged file three times.
7. **long_coding_session** — ten rounds of reads, a grep, an edit, a test and a final report.
8. **subagent_delegation** — parent delegates to a worker and receives its report.
9. **context_compaction** — a threshold-triggered summary followed by a main turn.
10. **dynamic_mcp_load** — load an in-memory MCP integration, call its tool, then answer.

## Before/after results

Baseline was captured before any token-related code change on this branch. "After" includes the terminal/process output bounds, repeated-read elision and schema compaction.

| Workload | Baseline input | Optimized input | Change |
|---|---:|---:|---:|
| simple_question | 1,461 | 1,294 | −11.4% |
| read_source_file | 3,069 | 2,736 | −10.8% |
| edit_and_test | 6,661 | 5,991 | −10.1% |
| multi_file_bug | 6,419 | 5,751 | −10.4% |
| large_terminal_output | 62,043 | 22,081 | −64.4% |
| repeated_reads | 8,560 | 6,836 | −20.1% |
| long_coding_session | 23,158 | 21,468 | −7.3% |
| subagent_delegation | 3,482 | 3,093 | −11.2% |
| context_compaction | 1,669 | 1,502 | −10.0% |
| dynamic_mcp_load | 4,595 | 4,094 | −10.9% |
| **Total** | **121,117** | **74,846** | **−38.2%** |

- **Peak context** fell from **60,583** to **20,788** tokens (−65.7%), driven by the large-output workload.
- **Initial request overhead** fell from **1,451** to **1,284** tokens (−11.5%); tool schemas fell **12.9%**.
- **Output tokens** were **581 → 581**; the optimizations reduce repeated input, not the model's final answer.
- **Functional correctness:** all ten workloads completed without a runtime or tool error, and the full test/race suite passed after the changes. The fixtures intentionally check successful reads/edits/tests, a real subagent report, a triggered compaction and a dynamic MCP call.
- Excluding the deliberately extreme large-output workload, cumulative input fell from **59,074** to **52,765** (−10.7%).
- Auxiliary accounting remained visible and unchanged: the subagent workload records one `subagent` call, and compaction records one `compaction` call. Provider-reported usage is still preserved when present.

These are deterministic comparisons of prompt assembly and tool-result size. They are not measurements of a real model's billing, cache hit rate, quality or latency.

## Audit findings

Ranked by measured impact, implementation difficulty and risk.

| Finding | Measured effect | Difficulty | Risk | Decision |
|---|---|---|---|---|
| Foreground terminal output up to 4 MiB entered model context | 59,096 tool-result tokens in one workload | Low | Low: full output remains in the pane/output file | **Implemented** 32 KiB model-facing cap; full spool and process-log paging preserved |
| `process` wait/poll/log returned up to 4 MiB | Large background output could dwarf the task | Low | Low: `log` already supports offset paging and full output stays on disk | **Implemented** 32 KiB model-facing pages with an explicit continuation hint |
| Repeated reads of unchanged content returned the full file | 2 extra full copies in the repeated-read workload | Low | Low: exact repeated region is omitted only while the prior content remains in context; compaction invalidates read state | **Implemented** compact unchanged read marker; changed content and fourth-repeat guard still work |
| 15 static tool schemas | 1,295 tokens on every request | Low | Low: keep names, required fields, enums, limits and safety guidance | **Implemented** 167-token reduction (12.9%) |
| Compaction transcript up to 200k characters | Large one-off compaction request | Medium | Medium: truncating too aggressively can lose decisions | **Deferred**; measure real long sessions before choosing an adaptive budget |
| Model-based permission classification | One extra request per classified operation | High | High: changing security decisions for token savings is not acceptable | **Deferred**; consider deterministic safe cases only with separate review |
| Subagent inherits the full parent prompt/schema registry | About 1.3k static tokens per child | Medium | Medium: child tool needs differ by task | **Deferred**; design a measured child profile rather than blind trimming |
| RTK terminal compression | Can remove large command output when configured | Existing | Existing | **Verified unchanged**; no new dependency or behavior |
| Prompt prefix stability/cache efficiency | Already stable: sorted tool specs, stable prompt indexes | Low | Low | **Verified**; no reordering introduced |
| Repeated metadata in file/tool results | Small per-call cost | Low | Low | **Partially addressed** by repeated-read elision; metadata kept for correctness |

## Implemented optimizations

1. **Bounded foreground terminal output.**
   - Model-facing output is capped at 32 KiB after RTK compression.
   - The full output remains in the terminal pane and `output_file`; the process id is included for `process log` pagination.
   - Payload metadata records `model_output_truncated` separately from the existing 4 MiB spool truncation.
   - No command, timeout, permission, sandbox or cancellation behavior changed.

2. **Bounded background-process reads.**
   - `poll`, `wait` and `log` return at most 32 KiB per model call.
   - `poll` advances its offset and `log` keeps its line/offset pagination; complete output remains on disk.
   - The 4 MiB spool cap and process lifecycle are unchanged.

3. **Repeated unchanged file reads.**
   - The first read returns the complete requested page.
   - Identical unchanged repeated reads return a short `unchanged: true` marker instead of repeating the content.
   - The human-facing pane artifact still receives the full page.
   - A changed file, a different range, a context-generation change or compaction returns full content again.
   - The fourth identical unchanged read remains blocked as before.

4. **Compact tool schemas.**
   - Redundant property descriptions and defaults that the runtime already applies were removed.
   - Required fields, enums, numeric limits, security arguments and tool descriptions remain.
   - No tool was removed, renamed or given fewer capabilities.

## Correctness and safety

- Full terminal/process output remains available through the output file, `process log` and the TUI pane.
- Repeated-read elision never references content discarded by compaction: `FileSystem.InvalidateReads` resets the read state after successful compaction.
- Stale-read protection, atomic writes, protected paths, permission checks, sandbox behavior and cancellation are unchanged.
- Regression tests cover unchanged-read elision, pane preservation, terminal/process model bounds, fourth-read blocking, determinism and provider-reported usage preservation.

## External comparison methodology

FeatherAgent can be compared fairly with Claude Code, Codex and Hermes only with a controlled harness. The repository does **not** contain fabricated competitor measurements and makes no superiority claim.

Required controls:

1. **Same workload and repository.** Use the same starting commit, file fixture, prompts and acceptance checks. Reset the workspace between runs.
2. **Same model and settings.** Use the same provider, model version, reasoning effort, temperature, max output and tool-call limits where each tool supports them. Record unavoidable differences.
3. **Equivalent permissions.** Use the same permission mode and pre-approved operations. Do not let one agent spend extra model calls on interactive approvals that another bypasses; record approval calls separately.
4. **Measure provider-reported usage.** Prefer provider input/output/cached/reasoning token fields. If unavailable, use the same tokenizer for all agents and label the result as an estimate.
5. **Count the whole session.** Include system prompt, tool schemas, conversation, tool results, retries, compaction, subagents, permission classification and other auxiliary calls.
6. **Separate cold and warm cache.** Run both, report cached and uncached input separately, and do not mix cache hits with fresh requests.
7. **Repeat and report variance.** Run at least five trials per workload; report median and range, not a single best run.
8. **Measure correctness and latency separately.** Token count is not quality. Record whether the task was completed, tests passed, and wall-clock time.
9. **Document structural differences.** System prompts, tool sets, context management, tokenizers, hidden provider prompt caching, UI/headless mode and version drift all affect results.

Unavoidable differences should be listed next to every comparison table. No competitor number should be published without the raw run configuration and workload.

## Limitations

- All numbers are deterministic local estimates using `cl100k_base`; a real provider may tokenize differently.
- Scripted providers do not exercise real reasoning, cache hits, rate limits, model choice or network variability.
- Cached input is reported as zero/unknown because the mock provider does not report cache usage. The reported-usage path is regression-tested but not benchmarked against a live service.
- The fixtures are intentionally small. The large-output workload is synthetic and one-sided; real coding sessions mix output sizes.
- The compaction workload uses a short history to keep the suite fast; its 200k-character transcript budget is not stressed here.
- Peak context is the largest single main/child request recorded; auxiliary compaction request size is not included in that peak.
- No external competitor was run as part of this deterministic suite. The comparison section is a methodology, not a result.
- A 32 KiB cap can require an extra `process log` or output-file read for unusually large output. That trade-off is intentional and covered by retrieval hints.

## Recommended next steps

1. Add an adaptive compaction transcript budget and measure it on a real long session.
2. Evaluate a subagent-specific prompt/tool profile so children do not inherit irrelevant parent indexes.
3. Consider deterministic safe-case permission classification before invoking the model, without weakening fail-closed behavior.
4. Add provider-reported real-model runs and competitor harnesses using the methodology above.
5. Consider offset-based terminal pagination so the model can request later output without a separate process call.
