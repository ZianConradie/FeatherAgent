# Milestone 6.7 controlled cross-version qualification

## Executive result

A controlled local comparison used actual production implementations from frozen v0.5.0 commit `e9db08d21a516c680325034a409d0b4527b905d3` and current commit `bf8c393705e3cc4a72e938e544f135866348ee46`. Both were run in clean detached Git worktrees. Scripts, inputs, provider responses, generated tool outputs, Go toolchain, and dependency lockfiles were held constant. Runs were sequential with `GOMAXPROCS=1` and `-p 1`; no paid API calls ran.

The original short/medium/long zero-delta results remain unchanged. Additional workloads verify shared unchanged-read elision and basic threshold compaction; these have nonzero cross-version deltas because current prompt/schema overhead and runtime accounting differ. Do not interpret their absolute differences as savings solely caused by those mechanisms.

The original 18 frozen profile pairings remain unverified because those files lack workload digests.

## Ordinary workload results

Five samples per version. Input means total locally estimated input tokens; context means maximum estimated request context. Costs unavailable: historical v0.5 harness did not record cost or declare a price model. Cache data is unknown.

| Tier | Workload | v0.5 input range; median | Current input range; median | Median Δ (tokens; %) | v0.5 context range; median | Current context range; median | Median context Δ (tokens; %) | Output tokens | Cost |
|---|---|---:|---:|---:|---:|---:|---:|---:|---|
| Short | `simple_question` | 1,662; 1,662 | 1,662; 1,662 | 0; 0.00% | 1,662; 1,662 | 1,662; 1,662 | 0; 0.00% | 19 | unavailable |
| Medium | `edit_and_test` | 7,404–7,413; 7,413 | 7,404–7,413; 7,413 | 0; 0.00% | 1,997–2,001; 2,001 | 1,997–2,001; 2,001 | 0; 0.00% | 76 | unavailable |
| Long | `extended_long_coding_session` | 41,257–41,334; 41,334 | 41,257–41,334; 41,334 | 0; 0.00% | 3,672–3,682; 3,682 | 3,672–3,682; 3,682 | 0; 0.00% | 279 | unavailable |

These three scripts do not exercise the relevant paths: `simple_question` makes no tool calls, `edit_and_test` reads once, and `extended_long_coding_session` lacks repeated identical reads and compactor configuration. Their zero deltas are expected and do not establish general efficiency parity.

## Optimization-sensitive shared-path measurements

Five samples per version, run serially. `repeated_reads` executes three identical reads of the same unchanged file and then a final scripted response. `context_compaction` seeds history, sets a 900-token context window and 0.5 threshold, configures the basic compactor, and runs one request. Both versions passed explicit trigger tests: 3 read tool calls plus 4 model rounds for repeated reads, and exactly one auxiliary compaction call.

| Mechanism/workload | v0.5 input range; median | Current input range; median | Median Δ (tokens; %) | v0.5 peak context range; median | Current peak context range; median | Median context Δ (tokens; %) | Output tokens | Quality/trigger check |
|---|---:|---:|---:|---:|---:|---:|---:|---|
| Repeated unchanged reads | 6,866–6,872; 6,872 | 8,278–8,284; 8,284 | +1,412; +20.55% | 1,959–1,962; 1,962 | 2,302–2,305; 2,305 | +343; +17.48% | 57 both | Both replay 3 reads; output token accounting includes tool results |
| Basic threshold compaction | 1,511; 1,511 | 1,923; 1,923 | +412; +27.27% | 1,353; 1,353 | 1,734; 1,734 | +381; +28.16% | 34 both | One compaction call each; scripted summary response |

Observed positive deltas are regressions in measured input/context totals, not evidence that the optimization itself increases tokens. v0.6 adds prompt/schema/context accounting and a distinct version-aware read pipeline; the v0.5 and v0.6 values are not isolated feature-on versus feature-off arms. Both versions exercised their production read/compaction paths, but the implementations are not identical. For repeated reads, v0.5 returns an omission marker after the first read and blocks the fourth identical read; current version uses read-page/version metadata and can produce richer output. The current measurement’s `uncached=-1` means unknown, not zero.

No semantic task-quality grader or live model response was used. The scripts establish replay completion and trigger activation only. Compaction summary quality is unmeasured.

## Current-only isolated optimization comparisons

These existing tests use current production code and synthetic scripted controls. They are not cross-version results and must not be combined with the paired tables.

| Current-only comparison | Control | Optimized | Difference | Retention/quality evidence |
|---|---:|---:|---:|---|
| Changed-file differential read | 13,114 input tokens | 11,810 | 1,304 fewer tokens (9.94%) | Scripted tool flow completes; no semantic grader |
| Archive-backed recall | 22,785 input tokens | 21,559 including 14,040 retrieval tokens | 1,226 fewer tokens net (5.38%) | Archive retrieval test passes; recalled range is checked, not model comprehension |
| Progressive compaction | Legacy 14,353 input; 2 passes; cost $0.032386 | Progressive 22,126 input; 4 passes; cost $0.048252 | +7,773 input (+54.16%); +$0.015866 (+48.99%) | Quality checks 3/7 to 7/7; archive recall true both; progressive preserved all scripted protected facts |
| Cache economics | Synthetic scheduler expectations match production scheduler | No real provider cache usage | Not measurable | Simulated policy behavior only; no provider cache-hit or savings claim |

Progressive compaction’s measured quality-retention gain costs more simulated input and cost in this test. These tests validate scripted retention criteria, not semantic equivalence. Archive-backed recall and progressive compaction are current-only because no equivalent persistent archive/recall or progressive coordinator exists in v0.5. Basic threshold compaction exists in both and is separately paired above.

## Mechanism coverage and pairing status

| Mechanism | Paired v0.5/current? | What the measurements establish |
|---|---|---|
| Tool-result deduplication / adaptive reduction | No | Current pipeline deduplicates qualifying successful terminal/process results and may reduce output after archival. v0.5 has RTK compression, not an equivalent result-dedup/adaptive-reduction path. |
| RTK compression | Not measured | Both revisions contain RTK integration, but benchmark harness does not configure a compressor; do not claim it was triggered. |
| Repeated file-read optimization | Yes, with implementation differences | Shared `repeated_reads` fixture runs production read tools in both; explicit trigger/replay tests pass. Deltas include broader version differences. |
| Archive / recall | No | Current-only qualification measures archive-backed retrieval; v0.5 memory is not an equivalent persistent output archive/recall system. |
| Progressive compaction | No | Current-only progressive coordinator comparison reports token/cost and scripted quality checks. Both have basic threshold compaction, paired separately. |
| Cache-aware context | No provider measurement | Both have stable schema/prefix structure and cache accounting fields, but scripted providers report no cache hit data. Cache values stay unknown. |

## Method and reproduction

Both exact revisions used their checked-in benchmark harnesses and actual runtime/tool implementations. Identical harness-only tests were added to detached temporary worktrees; no production code changed. The baseline was measured first, followed by current version. Each measurement used five repetitions and `GOMAXPROCS=1`, `-p 1`. The shared trigger tests passed in both worktrees. Local token estimates use the checked-in tokenizer; they are not provider-reported usage or billed cost.

Run paired workloads from each worktree root, baseline first and current second, never concurrently:

```bash
GOMAXPROCS=1 go test -p 1 ./internal/benchmark -run '^TestTokenBenchmarkWorkloads/(repeated_reads|context_compaction)$' -count=5 -v
```

Trigger tests:

```bash
GOMAXPROCS=1 go test -p 1 ./internal/benchmark -run '^(TestRepeatedReadElisionIsTriggered|TestBasicCompactionIsTriggered)$' -count=1 -v
```

Current-only comparisons:

```bash
GOMAXPROCS=1 go test -p 1 ./internal/benchmark -run '^(TestProgressiveCompactionComparisonIsDeterministic|TestQualificationWorkloadsMeasureNetSavings|TestQualificationRecallUsesArchiveRetrieval|TestCacheEconomicsExpectedMatchesProductionScheduler)$' -count=1 -v
```

Worktrees:

```text
/tmp/featheragent-v050-controlled  e9db08d21a516c680325034a409d0b4527b905d3
/tmp/featheragent-v060-controlled  bf8c393705e3cc4a72e938e544f135866348ee46
```

## Verification and limitations

- Original short/medium/long rows preserved unchanged.
- Paired optimization-sensitive workloads: 5 samples per version; all runs passed.
- Trigger checks passed on both temporary worktrees and in the primary checkout.
- Current-only checks passed; exact output appears above. Progressive test logged 2 vs 4 passes, 32 vs 34 calls, 14,353 vs 22,126 input tokens, $0.032386 vs $0.048252 estimated cost, and 3/7 vs 7/7 scripted quality checks. Qualification tests logged 13,114 vs 11,810 for changed-file reads and 22,785 vs 21,559 for archive recall.
- Frozen `internal/benchmark/baselines/v0.5.0/*.json` SHA-256 hashes matched the pre-run manifest.
- Both temp worktrees contain only the intentional harness test addition; no production code changed.
- The full release qualification is tracked separately; benchmark-specific suite and `git diff --check` passed before checkpoint.
- No provider cache hit, real cost, semantic model quality, billed savings, or live latency is claimed. No paid calls or pushes occurred.
