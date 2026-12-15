# FeatherAgent v0.5.0 Token Usage Baseline

**Commit:** e9db08d21a516c680325034a409d0b4527b905d3
**Branch:** v0.6.0-efficiency
**Date:** 2026-12-15
**Tokenizer:** cl100k_base (tiktoken-go)

## Overview

This document records the actual v0.5.0 architecture token usage measurements before any optimizations. All numbers are local cl100k_base estimates, not provider-reported.

## Static Baseline (Per-Request Minimum)

From `TestTokenBenchmarkSurvey`:

| Component | Tokens |
|-----------|--------|
| Core prompt | 69 |
| Soul prompt | 14 |
| Completion prompt | ~51 |
| Shell info | ~31 |
| Skill index | 42 |
| Subagent index | 24 |
| MCP index | 0 |
| System prompt total | 353 |
| Tool schemas (15 tools) | 1,137 |
| **Total minimum per request** | **1,493** |

Tool schema breakdown (per tool):

| Tool | Schema Tokens |
|------|---------------|
| ask_user | 102 |
| delegate | 71 |
| edit_file | 73 |
| load_tool | 47 |
| memory | 67 |
| message_agent | 58 |
| process | 103 |
| read_file | 58 |
| session_search | 88 |
| skill | 92 |
| terminal | 90 |
| todo | 94 |
| web_fetch | 62 |
| web_search | 76 |
| write_file | 56 |

## Workload Measurements

From `TestTokenBenchmarkWorkloads`:

| Workload | Rounds | Tools | Input Tokens | Output Tokens | Peak Context | History Tokens | Tool Schemas |
|----------|--------|-------|--------------|---------------|--------------|----------------|--------------|
| simple_question | 1 | 0 | 1,503 | 19 | 1,503 | 6 | 1,137 |
| read_source_file | 2 | 1 | 3,154 | 25 | 1,650 | 14 | 1,137 |
| edit_and_test | 4 | 3 | 6,826 | 76 | 1,891 | 28 | 1,137 |
| multi_file_bug | 4 | 3 | 6,587 | 63 | 1,790 | 32 | 1,137 |
| large_terminal_output | 2 | 1 | 22,469 | 29 | 20,967 | 10 | 1,137 |
| repeated_reads | 4 | 3 | 7,666 | 57 | 2,159 | 36 | 1,137 |
| long_coding_session | 10 | 9 | 23,415 | 191 | 2,954 | 90 | 1,137 |
| subagent_delegation | 2 | 1 | 3,520 | 45 | 1,571 | 18 | 1,137 |
| context_compaction | 1 | 0 | 1,711 | 34 | 1,553 | 148 | 1,137 |
| dynamic_mcp_load | 3 | 2 | 4,721 | 42 | 1,619 | 24 | 1,137 |

## Extended Workload Measurements (for v0.5.0 baseline profiling)

| Workload | Rounds | Tools | Input Tokens | Output Tokens | Peak Context | History Tokens | Aux Calls |
|----------|--------|-------|--------------|---------------|--------------|----------------|-----------|
| extended_long_coding_session | 14 | 13 | 40,137 | 279 | 3,714 | 182 | 0 |
| repeated_compaction_stress | 1 | 0 | 1,916 | 34 | 1,548 | 354 | 1 (compaction) |
| large_skill_index | 2 | 1 | 3,635 | 27 | 1,891 | 14 | 0 |
| verbose_mcp_schemas | 4 | 3 | 7,631 | 57 | 2,070 | 24 | 0 |
| multiple_subagent_delegates | 5 | 4 | 9,539 | 106 | 1,741 | 123 | 3 (subagent) |
| large_mcp_index | 3 | 2 | 4,664 | 48 | 1,596 | 24 | 0 |
| subagent_large_context | 2 | 6 | 8,912 | 119 | 1,572 | 54 | 6 (subagent) |
| many_subagent_delegates | 11 | 10 | 22,630 | 234 | 2,050 | 250 | 6 (subagent) |

## Key Observations

1. **Tool schemas dominate static cost:** 1,137 tokens for 15 tools = ~76 tokens per tool schema on average
2. **Minimum overhead per request:** 1,493 tokens (353 prompt + 1,137 tool schemas + framing)
3. **Prompt composition:** System prompt includes core (69), soul (14), completion (~51), shell info (~31), skill index (42), and subagent index (24) = 231 tokens of fixed content + variable indexes
4. **History accumulation:** Workloads with many turns accumulate history tokens (e.g., many_subagent_delegates has 250 history tokens with 11 rounds)
5. **Subagent delegation:** Each subagent delegate adds auxiliary calls tracked separately
6. **Large outputs:** large_terminal_output produces 22,469 input tokens but peak context is only 20,967 (some compaction occurs)
7. **Compaction behavior:** context_compaction and repeated_compaction_stress show compaction being triggered (aux=compaction=1)
8. **Provider-reported usage:** Scripted providers don't report cache or reasoning tokens (CachedKnown/ReasoningKnown=false, UncachedTokens=-1)

## Provider-Reported Usage Status

- Scripted providers report usage when `ReportUsage=true`
- Cached tokens: unknown (not reported by scripted providers, represented as -1)
- Reasoning tokens: unknown (not reported by scripted providers, represented as -1)
- Cost: unknown (not tracked by scripted providers)
- **Important:** Unknown values are represented as -1, not fabricated as zero

## JSON Output

JSON results are written to `profile_*.json` files during benchmarking. Each JSON contains:

- Workload name and measurements
- Initial and total token breakdowns (component-level)
- Provider usage (when available)
- Latency metrics (wall clock, per-request timing)
- **Note:** Raw prompt, message, argument, and tool-result content is NOT included in JSON exports (numerical measurements only)

## Measurement Limitations

1. **Local estimates only:** All token counts are local cl100k_base estimates via tiktoken-go, not provider-reported
2. **No cache/reasoning data:** Scripted providers don't report cached or reasoning tokens; these are marked as unknown (-1)
3. **Tool schema counting:** Tool schemas are counted from the registry, including dynamically registered MCP tools when available
4. **Prompt construction:** Benchmark harness prompt construction matches production runtime (core + soul + completion + shell info + indexes)
5. **Reproducibility:** Tests verify deterministic output and JSON export reproducibility
6. **Reconciliation:** Request-component totals are verified to reconcile without double-counting

## Changed Files

- `internal/benchmark/benchmark.go`: ProfileComponents(), composePrompt(), computeDetail(), RequestDetail struct, ProfileOutputFromResult()
- `internal/benchmark/workloads.go`: Extended workloads (verbose_mcp_schemas, large_mcp_index, etc.)
- `internal/benchmark/benchmark_test.go`: Tests and assertions, TestGenerateProfiles()
- `internal/benchmark/BASELINE_V0.5.0.md`: This document

## Generated JSON Profiles

JSON profile files have been generated in `profile_output/`:

- `simple_question.json`
- `read_source_file.json`
- `edit_and_test.json`
- `multi_file_bug.json`
- `large_terminal_output.json`
- `repeated_reads.json`
- `long_coding_session.json`
- `subagent_delegation.json`
- `context_compaction.json`
- `dynamic_mcp_load.json`
- `extended_long_coding_session.json`
- `repeated_compaction_stress.json`
- `large_skill_index.json`
- `verbose_mcp_schemas.json`
- `multiple_subagent_delegates.json`
- `large_mcp_index.json`
- `subagent_large_context.json`
- `many_subagent_delegates.json`

Each JSON file contains numerical measurements only (no raw prompt, message, argument, or tool-result content).
