# Live Agent Benchmarks

Measured on 2026-12-10 on Arch Linux x86-64,
Intel Core i3-1315U, 16 GB RAM.

## Token consumption

All figures are reported cumulative input plus output tokens.

| Workload | FeatherAgent | Codex | Hermes |
|---|---:|---:|---:|
| Bug fixing | 14,107 | 68,757 | 97,312 |
| Project implementation | 33,191 | 182,668 | 225,809 |
| Repository investigation | 84,506 | 805,079 | 411,516 |
| **Total** | **131,804** | **1,056,504** | **734,637** |

Across these workloads, FeatherAgent used:

- **87.5% fewer reported tokens than Codex.**
- **82.1% fewer reported tokens than Hermes.**

## Quality verification

| Workload | FeatherAgent | Codex | Hermes |
|---|---:|---:|---:|
| Bug-fixing tests | 6/6 | 6/6 | 6/6 |
| Implementation: own tests | 15/15 | 17/17 | 16/16 |
| Implementation: common checks | 13/13 | 12/13 | 13/13 |
| Investigation: requested sections covered | 7/7 | 7/7 | 7/7 |
| Investigation: files modified | 0 | 0 | 0 |

Codex failed the implementation priority-filter check.
All three implementations can reuse deleted IDs.
Only Hermes implemented a separate help subcommand;
all three supported --help.

Investigation answers were reviewed for coverage, not
exhaustively validated against every source-code claim.

## Idle memory consumption

| Agent | Average RSS | Peak sampled RSS |
|---|---:|---:|
| FeatherAgent | 37.2 MiB | 39.1 MiB |
| Codex | 260.6 MiB | 278.6 MiB |
| Hermes | 270.1 MiB | 270.1 MiB |

FeatherAgent used approximately 86% less idle RAM than
either competitor in these observations.

Measurements used top at two-second intervals over
20 seconds, excluding the initial sample. Agents were
measured individually in their interactive interfaces.
Only the main CLI processes were measured, excluding
children, gateways and other background services.

## Methodology and limitations

- Identical task prompts and equivalent starting workspaces.
- FeatherAgent ran in live headless mode.
- Codex ran in exec mode with JSON event reporting.
- Hermes ran in non-interactive mode with usage-file reporting.
- All three requested low reasoning effort.
- FeatherAgent's configured model alias was anthropic/6-luna;
  Codex and Hermes requested gpt-6-luna. Exact underlying
  model and reasoning equivalence were not independently verified.
- Permission settings and available tools were not identical.
- Cached input tokens are included in reported totals.
  FeatherAgent's cache breakdown was unavailable.
  These reductions must not be interpreted as cost savings.
- The original FeatherAgent implementation run failed one
  self-written test and consumed 14,325 tokens. Tool output
  retrieval guidance was subsequently improved, and the
  updated version was tested in a fresh workspace. The table
  reports that pre-release retest.
- The bug-fixing run preceded that improvement.
- The implementation and investigation competitor runs were
  concurrent; the FeatherAgent implementation retest was isolated.
- Claude Code was excluded because reliable input-token
  accounting was unavailable.
- These are preliminary single-workload observations, not
  statistical estimates of typical performance.
- Raw logs are retained locally. A complete reproducible
  benchmark harness is not yet published.

## Workload prompts

### Bug fixing

```text
Fix the bugs in ledger.py.

The latest record for each ID replaces earlier records.
Cancelled records must be excluded, ignoring status
capitalization and surrounding whitespace.
Amounts must be strictly positive integers, excluding
booleans. Ignore invalid amounts.

Preserve the public function interface.
Do not modify the tests or install dependencies.
Run the tests and verify your implementation.
```

### Project implementation

```text
Build a command-line task management application in Python.

Requirements:
- Add tasks with a title and priority.
- List tasks with filtering and sorting.
- Mark tasks as completed.
- Delete tasks by ID.
- Persist tasks in a local JSON file.
- Automatically assign unique integer IDs.
- Handle invalid commands and corrupted data gracefully.
- Provide a help command.
- Use only the Python standard library.
- Include a README and at least 10 meaningful unit tests.

Implement the application in the current directory.
Run the tests and fix any issues before finishing.
Do not ask for clarification.
```

### Repository investigation

```text
Investigate this repository and explain its architecture.

Trace the following through the actual source code:
1. A user message from submission to the model response.
2. A terminal tool call from request to execution and result.
3. How token usage is measured and recorded.
4. How context compaction works.
5. How subagents are created and communicate.
6. How the TUI manages its pane layout.

Identify the relevant files, functions and data structures.
Explain how the components interact and identify three
concrete architectural limitations supported by the code.

Do not modify any files. Verify your conclusions against
the source code rather than relying solely on documentation.
```

Investigation source snapshot: `ff40bdc590a7e863e2db67fb62d0e72730c03d7d`.
