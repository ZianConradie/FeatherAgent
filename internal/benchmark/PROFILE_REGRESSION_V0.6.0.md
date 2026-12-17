# Milestone 6.4 benchmark profile report (v0.6.0 efficiency)

Generated with `GO_TEST_GENERATE_PROFILES=1` on 2026-12-17. All token values are local deterministic tokenizer estimates, not live-provider measurements or paid API results. Frozen v0.5.0 baselines in `internal/benchmark/baselines/v0.5.0/` were not modified.

## Profile inventory

- Original workloads: 18 JSON files in `internal/benchmark/profile_output/`
- Qualification profiles: 5 JSON files (`changed_file_differential_read`, `changed_file_full_read_baseline`, `model_initiated_recall`, `model_initiated_recall_baseline`, `model_initiated_recall_reduced_only`)
- Cache economics comparisons: 11 JSON files in `internal/benchmark/profile_output/cache_economics/`, each verified against independent expected calculations (`expected_matches_actual: true`)

## Historical token aggregates

Historical benchmark documents (`ROADMAP.md`, `TOKEN_BENCHMARK.md`) record an earlier 10-workload local-tokenizer suite: cumulative input 121,117 -> 74,846 tokens (-38.2%), output unchanged at 581; excluding the synthetic large-terminal case, input 59,074 -> 52,765 (-10.7%). Those are historical documentation aggregates, not the 18-workload frozen baseline comparison below.


## How to rerun these checks

- Regenerate the 18 original workload profiles and 5 qualification profiles:
  `GO_TEST_GENERATE_PROFILES=1 go test ./internal/benchmark -run 'TestGenerateProfiles$|TestGenerateQualificationProfiles$' -count=1 -v`
- Regenerate the 11 cache economics comparisons:
  `GO_TEST_GENERATE_PROFILES=1 go test ./internal/benchmark -run 'TestGenerateCacheEconomicsProfiles$' -count=1 -v`
  (the generator now lives in `internal/benchmark/cache_economics_test.go` and drives `cacheeconomics.NewKeepaliveScheduler` with `cacheeconomics.FakeClock`/`Wait`)
- Regenerate the TypeScript Wails bindings from the same directory:
  `go run github.com/wailsapp/wails/v3/cmd/wails3@v3.0.0 generate bindings -ts ./internal/desktop`

Record bump: this report was generated with code changes already present in `v0.6.0-efficiency` (production keepalive lifecycle wiring, new cache/keepalive usage fields, regenerated frontend bindings, and the rewritten cache-economics benchmark). To regenerate future profiles, run the profile-generation command above from the repository root.



| workload | v0.5.0 input | current input | delta | v0.5.0 output | current output | tool schema tokens | recall schema |
|---|---:|---:|---:|---:|---:|---:|---:|
| context_compaction | 1,711 | 1,870 | +159 | 34 | 34 | 1,137 -> 1,296 | 159 |
| dynamic_mcp_load | 4,721 | 5,198 | +477 | 42 | 42 | 3,499 -> 3,976 | 477 |
| edit_and_test | 6,781 | 7,368 | +587 | 76 | 76 | 4,548 -> 5,184 | 636 |
| extended_long_coding_session | 39,451 | 40,641 | +1,190 | 279 | 279 | 15,918 -> 18,144 | 2226 |
| large_mcp_index | 4,664 | 5,141 | +477 | 48 | 48 | 3,411 -> 3,888 | 477 |
| large_skill_index | 3,629 | 3,947 | +318 | 27 | 27 | 2,274 -> 2,592 | 318 |
| large_terminal_output | 22,470 | 7,510 | -14,960 | 29 | 29 | 2,274 -> 2,592 | 318 |
| long_coding_session | 23,126 | 24,163 | +1,037 | 191 | 191 | 11,370 -> 12,960 | 1590 |
| many_subagent_delegates | 24,465 | 27,905 | +3,440 | 258 | 258 | 12,507 -> 14,256 | 1749 |
| multi_file_bug | 6,551 | 7,187 | +636 | 63 | 63 | 4,548 -> 5,184 | 636 |
| multiple_subagent_delegates | 9,914 | 11,450 | +1,536 | 112 | 112 | 5,685 -> 6,480 | 795 |
| read_source_file | 3,149 | 3,467 | +318 | 25 | 25 | 2,274 -> 2,592 | 318 |
| repeated_compaction_stress | 3,990 | 4,308 | +318 | 50 | 50 | 2,274 -> 2,592 | 318 |
| repeated_reads | 7,642 | 8,254 | +612 | 57 | 57 | 4,548 -> 5,184 | 636 |
| simple_question | 1,503 | 1,662 | +159 | 19 | 19 | 1,137 -> 1,296 | 159 |
| subagent_delegation | 3,522 | 3,995 | +473 | 45 | 45 | 2,274 -> 2,592 | 318 |
| subagent_large_context | 8,813 | 10,041 | +1,228 | 119 | 119 | 2,274 -> 2,592 | 318 |
| verbose_mcp_schemas | 7,631 | 8,267 | +636 | 57 | 57 | 5,853 -> 6,489 | 636 |
| **Total** | **183,733** | **182,374** | **-1,359** | **1,531** | **1,531** | | |

Aggregate input: 183,733 -> 182,374 (-0.74%, -1,359 tokens). Aggregate output: 1,531 -> 1,531 (+0).

## Explicit regression analysis

- **17 of 18 workloads regressed** in cumulative input tokens; the positive workload deltas sum to +13,601 tokens (+8.06% against the baseline excluding the one large reduction).
- The regression is the newly included `recall` tool schema: +159 tokens per main request (tool schema composition increased by the recall schema; multi-request workloads show 159, 318, 477, 636, etc. depending on main-request count).
- The only improving workload is `large_terminal_output`: 22,470 -> 7,510 input tokens (-14,960, -66.6%). That single reduction more than offsets the 17 regressions, producing the aggregate -1,359 input tokens (-0.74%).
- Output totals are unchanged at 1,531 tokens, so the aggregate input improvement is not caused by output accounting changes.
- No frozen baseline file was edited; these figures are from the frozen `internal/benchmark/baselines/v0.5.0/` JSONs versus regenerated `profile_output/`.

## Qualification profiles

- `changed_file_differential_read`: input 11,780, output 85
- `changed_file_full_read_baseline`: input 13,094, output 85
- `model_initiated_recall`: input 21,559, output 90
- `model_initiated_recall_baseline`: input 22,785, output 27
- `model_initiated_recall_reduced_only`: input 7,519, output 30

Qualification test measurements (same run): `changed_file_differential_read` optimized 11,780 vs baseline 13,094 (net savings 1,314; retrieval cost 0); `model_initiated_recall` optimized 21,559 vs baseline 22,784 (retrieval cost 14,040; net savings 1,225). `model_initiated_recall_reduced_only` records the reduced-only 7,519 input baseline.

## Cache economics comparisons (scripted simulation)

All 11 scenarios now drive `cacheeconomics.KeepaliveScheduler` through a deterministic fake clock and a scripted refresh adapter. Expected values are computed independently (simple arithmetic replay) and compared field-by-field; every scenario reports `expected_matches_actual: true`. These are synthetic-pricing scripted simulations, not real provider measurements or realized savings claims.

| scenario | provider calls | input tokens | cached input | cache creation | simulated cost USD | est. cache savings USD | keepalive requests | keepalive cost USD | net keepalive savings USD | preserve-context cost USD | rebuild-context cost USD |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| cache_expiration | 5 | 52,000 | 0 | 45,200 | 0.641000 | -0.113000 | 0 | 0.000000 | 0.000000 | 0.641000 | 0.528000 |
| cache_write_premium | 5 | 46,000 | 32,100 | 8,000 | 0.339100 | 0.128900 | 0 | 0.000000 | 0.000000 | 0.339100 | 0.468000 |
| frequent_context_rebuilding | 11 | 51,600 | 20,210 | 20,090 | 0.404335 | 0.131665 | 0 | 0.000000 | 0.000000 | 0.404335 | 0.536000 |
| growing_conversation | 8 | 78,400 | 44,240 | 6,000 | 0.413640 | 0.383160 | 0 | 0.000000 | 0.000000 | 0.413640 | 0.796800 |
| high_cache_discount | 6 | 62,250 | 45,225 | 9,000 | 0.247575 | 0.384525 | 0 | 0.000000 | 0.000000 | 0.247575 | 0.632100 |
| long_idle_period | 4 | 36,600 | 16,040 | 16,020 | 0.268090 | 0.104310 | 0 | 0.000000 | 0.000000 | 0.268090 | 0.372400 |
| low_cache_discount | 6 | 62,250 | 45,225 | 9,000 | 0.609375 | 0.022725 | 0 | 0.000000 | 0.000000 | 0.609375 | 0.632100 |
| optional_keepalive | 6 | 52,620 | 40,080 | 8,000 | 0.107920 | 0.424720 | 2 | 0.016060 | 0.128120 | 0.107920 | 0.532640 |
| stable_cached_prefix | 6 | 73,500 | 50,150 | 10,000 | 0.318250 | 0.426350 | 0 | 0.000000 | 0.000000 | 0.318250 | 0.744600 |
| subagent_requests | 7 | 44,900 | 28,060 | 10,500 | 0.232710 | 0.226290 | 0 | 0.000000 | 0.000000 | 0.232710 | 0.459000 |
| unknown_pricing | 4 | 32,600 | 21,060 | 7,000 | 0.000000 | 0.000000 | 0 | 0.000000 | 0.000000 | 0.000000 | 0.000000 |

Cumulative strategy costs per scenario are reported under `cumulative_strategy_costs_usd` (`actual`, `preserve_context`, `rebuild_context`). `optional_keepalive` exercises the production scheduler with 2 bounded refreshes across an idle gap (keepalive cost $0.016060, estimated net keepalive savings $0.128120), while all other scenarios record keepalive 0. `unknown_pricing` reports `cost_known: false` and `savings_known: false` with zero monetary conclusions.
## Milestone 6.5 progressive compaction comparison (v0.6.0 runtime)

Generated deterministically by:

```
GO_TEST_GENERATE_PROFILES=1 go test ./internal/benchmark -run 'TestGenerateProgressiveCompactionComparison$' -count=1 -v
```

This writes `profile_output/progressive_compaction_comparison.json` (30 turns), `profile_output/progressive_compaction_comparison_100.json` (100 turns), and `profile_output/progressive_compaction_comparison_300.json` (300 turns). These are scripted long-session simulations with local tokenizer estimates and fixed synthetic pricing (`$2/M` input, `$8/M` output), not live-provider measurements or realized savings claims. The frozen v0.5.0 baselines were not modified.

Configuration for each horizon: 20-message seeded history with protected objective, constraint, unresolved tool error, decision and older archive-origin content; context window 1600, compact at 0.5, keep recent 4. Legacy ran with `DisableProgressiveCompaction` (single-shot request shape); progressive ran the production runtime request shape with preservation rules. Both modes retained original seeded messages unmutated and used archive preservation before replacing model-facing context.

### 30 / 100 / 300-turn cumulative comparison

| turns | mode | compaction passes | total provider calls | input tokens | output tokens | estimated cost USD | compaction input tokens | compaction cost USD | compaction cost share | avg context tokens | peak context tokens | final context tokens | final context messages | quality checks |
|---:|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| 30 | legacy single-shot | 2 | 32 | 14,353 | 460 | 0.032386 | 1,708 | 0.003736 | 11.5% | 421 | 800 | 413 | 24 | 3 / 7 |
| 30 | progressive | 4 | 34 | 22,126 | 500 | 0.048252 | 2,405 | 0.005450 | 11.3% | 657 | 797 | 628 | 35 | 7 / 7 |
| 100 | legacy single-shot | 6 | 106 | 53,053 | 1,520 | 0.118266 | 4,270 | 0.009500 | 8.0% | 487 | 800 | 265 | 12 | 3 / 7 |
| 100 | progressive | 12 | 112 | 72,678 | 1,640 | 0.158476 | 6,661 | 0.015242 | 9.6% | 660 | 797 | 564 | 31 | 7 / 7 |
| 300 | legacy single-shot | 42 | 342 | 191,193 | 5,040 | 0.422706 | 12,770 | 0.032260 | 7.6% | 594 | 1,237 | 1,237 | 48 | 3 / 7 |
| 300 | progressive | 34 | 334 | 216,286 | 4,880 | 0.471612 | 18,365 | 0.042170 | 8.9% | 659 | 797 | 628 | 35 | 7 / 7 |

Deltas (progressive minus legacy):

| turns | input token delta | output token delta | cost delta USD | cost delta % | quality delta |
|---:|---:|---:|---:|---:|---:|
| 30 | +7,773 (+54.2%) | +40 | +0.015866 | +49.0% | +4 checks (+0.571) |
| 100 | +19,625 (+37.0%) | +120 | +0.040210 | +34.0% | +4 checks (+0.571) |
| 300 | +25,093 (+13.1%) | -160 | +0.048906 | +11.6% | +4 checks (+0.571) |

Progressive preserved all seven synthetic quality checks at every horizon (active objective, user constraint, unresolved error, important decision, intact tool-call pairings, recent turn, archived-origin recall). Legacy preserved three checks: both modes kept tool pairings, latest turn and archive recall; legacy lost the earlier objective, constraint, unresolved error and decision from model-facing context.

### Cost explanation and measured break-even

The 30/100/300-turn cost increase is caused by deliberately retained model-facing context, not by increased compaction cost share. Progressive pins protected categories (`ACTIVE_OBJECTIVE`, `CONSTRAINT`, unresolved tool error, decision and tool pairing) alongside the summary and recent messages, so each ordinary main request carries more tokens: average model-facing context is 657-660 tokens versus 421-594 for legacy in these checkpoints. Compaction's share of total estimated cost remains 8.9-11.3% in progressive mode and does not explain the higher main-request cost.

Continuing the same deterministic scripted comparison past 300 turns gives a measured break-even at **325 turns**:

| turns | legacy passes | legacy final context tokens | legacy cost USD | progressive passes | progressive final context tokens | progressive cost USD | cost delta USD (progressive - legacy) |
|---:|---:|---:|---:|---:|---:|---:|---:|
| 300 | 42 | 1,237 | 0.422706 | 34 | 628 | 0.471612 | +0.048906 |
| 323 | 65 | 1,858 | 0.505552 | 36 | 788 | 0.507636 | +0.002084 |
| 324 | 66 | 1,885 | 0.509802 | 37 | 532 | 0.510036 | +0.000234 |
| 325 | 67 | 1,912 | 0.514106 | 37 | 564 | 0.511276 | -0.002830 |
| 500 | 242 | 6,637 | 2.098906 | 56 | 692 | 0.785004 | -1.313902 |

At 325 turns (the first tested integer turn with progressive cost below legacy), legacy cost falls progressively behind as its model-facing context grows and triggers repeated compaction; by 500 turns the gap is large in the scripted model. This break-even is specific to the synthetic workload, tokenizer estimate, threshold and fixed pricing above; it is not a general guarantee or realized provider saving.

### Repeated compaction and retained-context investigation

- Progressive mode folds prior summaries into the next summary instead of stacking system summary messages. Its model-facing context stays bounded below the 800-token trigger at every checkpoint (`peak context tokens` 797 at 30/100/300/325 turns), and all required protected categories remain present.
- Progressive repeated compaction is driven by the minimum retained set (summary + pinned protected messages + recent messages, roughly 547-583 tokens after a pass in this scenario) plus ordinary turn growth to the 800-token trigger, about every 8-9 turns. Removing more would drop required protected context; retaining recent tool pairing and protected categories also accounts for the higher average context versus legacy.
- Legacy single-shot mode does not fold prior summaries, so summaries accumulate as leading system messages. By 300 turns its final model-facing context reached 1,237 tokens over 48 messages and it was compacting nearly every turn near the end, producing 42 passes versus 34 progressive passes. Progressive fixes this retained-context/summary-growth behavior while still keeping legacy single-shot behavior available through `DisableProgressiveCompaction`.
- Archive preservation is a precondition for replacement: failures/cancellation keep the original model-facing context, and archived originals remain recallable after compaction and restart.

### Production runtime verification

- `internal/integration/progressive_compaction_integration_test.go`: `TestProgressiveCompactionProductionArchiveRestartAndRecall` drives the `runtimebuild.Build` + `sessions.Resume` production runtime path, verifies one `context.compacted` event, protected model-facing context, archived original recall through the `recall` tool, retained original JSONL records, and restart/resume with the persisted compaction record. `TestProgressiveCompactionSubagentArchiveIsolation` verifies parent/worker archive isolation and recall after compaction.
- `internal/integration/progressive_compaction_subagent_test.go`: `TestProgressiveCompactionThroughSubagentManager` drives compaction through `runtimebuild.BuildSubagentManager`, `Manager.Delegate` and the real subagent `Worker` runtime, verifying the subagent's own archive is preserved before replacement, protected context and tool pairing survive, archived originals are recallable by the worker, and the parent archive cannot see them.
- Additional regression coverage: `internal/agent/progressive_test.go` (preservation contract, legacy request shape, archive gate failure, disabled-archive skip, duplicate/failure suppression, cancellation), `internal/compaction/compaction_test.go` (protected context and bounded removal, summary folding across passes, all-protected no-op, max-removed refusal), `internal/contextengine/progressive_compaction_test.go` (coordinator strategies, expiry/non-repetition, over-removal/archive failure rejection, coordinated compactor archive-before-replacement and cancellation), and `internal/benchmark/progressive_compaction_test.go` (determinism and 30/100/300 generation).

Limitations: benchmark quality is a seven-check synthetic contract, not end-to-end task success on a paid model; token and cost figures are local tokenizer estimates under fixed synthetic pricing; the comparison uses the scripted agent runtime path with an in-process archive; provider/network errors and archive failures are covered by unit/integration tests rather than the scripted comparison. The exported `ProgressiveCompactionCoordinator`/`NewCoordinatedCompactor` wrapper remains optional and is not wired into `runtimebuild` because the production agent and sessions paths already persist compaction events and archive records; wiring it directly would duplicate events/records.
