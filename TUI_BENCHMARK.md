# TUI Benchmark Report

Milestone 10D measures how fast the TUI renders and resumes while a session gets long, streams, has multiple panes, resizes, and runs nested subagents. The benchmarks below are deterministic Go benchmarks against the committed-code baseline and the optimized working tree, both using the same harness with no live providers or API credits.

## Environment

- **Machine:** 13th Gen Intel(R) Core(TM) i3-1315U, linux/amd64
- **Go toolchain:** committed-code baseline and optimized tree run under the same local toolchain
- **Harness:** `internal/tui/benchmark_test.go`
- **Flags:** `-benchtime=3x -count=1 -benchmem`
- **Method:** each benchmark keeps a fresh `Model` (nil runtime), an empty message store, fixed geometry unless noted, and three warm-up iterations before the measured loop.

## Baseline and optimized numbers

All values are **per operation**, aggregated from the `3x` runs. “× faster” is the baseline latency divided by the optimized latency.

| Benchmark | Baseline ns/op | Optimized ns/op | Baseline B/op | Optimized B/op | Baseline allocs | Optimized allocs | × faster |
|---|---|---|---|---|---|---|---|
| `BenchmarkRenderChatShort` | 7,764,987 | 300,572 | 2,829,173 | 226,626 | 37,444 | 132 | 25.8× |
| `BenchmarkRenderChatLongHistory` | 740,372,205 | 871,826 | 363,610,877 | 567,509 | 5,657,379 | 160 | 849× |
| `BenchmarkRenderChatScrolledLongHistory` | 745,925,669 | 779,997 | 363,390,368 | 563,685 | 5,657,399 | 151 | 956× |
| `BenchmarkRenderStreamingText` | 43,422,693 | 923,127 | 18,658,661 | 571,421 | 279,204 | 2,502 | 47× |
| `BenchmarkRenderStreamingReasoning` | 18,735,345 | 1,126,148 | 8,084,538 | 633,002 | 114,592 | 708 | 17× |
| `BenchmarkRenderLargeTerminalPane` | 624,663 | 601,848 | 503,584 | 482,013 | 184 | 185 | 1.0× |
| `BenchmarkRenderLargeTerminalScrolled` | 584,004 | 632,193 | 480,277 | 480,277 | 183 | 183 | 0.9× |
| `BenchmarkModelViewEightPanes` | 54,128,985 | 1,091,435 | 24,439,770 | 439,357 | 287,633 | 1,851 | 49.6× |
| `BenchmarkModelViewResize` | — | 1,244,335 | — | 443,957 | — | 2,288 | — |
| `BenchmarkModelChatLongPaneView` | — | 1,885,217 | — | 1,061,458 | — | 794 | — |
| `BenchmarkIdleTick` | — | 1,242 | — | 304 | — | 6 | new |
| `BenchmarkNestedClientView` | 175,326,609 | 2,307,662 | 75,987,722 | 929,802 | 883,261 | 2,175 | 75.9× |

### Notes on the table

- Resize and long-chat pane values are medians from the independent user run (`-count=3 -benchtime=10x`). Comparable baselines are unavailable; no speedup is claimed for these rows.

- The baseline was captured from a detached worktree built from committed `HEAD`, with the same benchmark file swapped into that tree, then removed.
- The optimized rows are from the current working tree after the changes in this report. Several optimized benchmarks were run multiple times; the numbers above are one representative run and are stable within a few tens of percent across reruns.

## What changed under the numbers

- **Per-block rendered rows.** Rendered Markdown and chat rows are cached per pane, keyed by width, content, role, and expanded state, with up to four width variants per block. Repeated streaming, resizing, and rendering the same long transcript reuse those rows instead of re-rendering glamour every frame.
- **Cached glamour renderer.** One glamour renderer is cached per width behind a mutex instead of being constructed on every render.
- **Viewport-only chat rendering.** `renderChatWindow` and `renderChatTail` only produce the rows inside the visible area. Follow mode walks backwards from the newest block, so opening a long session does not render the whole transcript first. Scrolled views stop once they have filled the visible height.
- **Adaptive pane capacity.** `capacityLimit()` now derives the visible pane count from the manager's width, height, and configured maximum: `min(max, area/240, height/3)`, minimum 1. This keeps the pane layout proportional to the actual window and avoids overcommitting on small clients.
- **Queue instead of cancel.** On shrink, excess panes are queued. On grow or resize that returns enough space, queued panes are admitted automatically. Running tools and persistent todo panes are not cancelled just because the window is too small.
- **Idle tick reduction.** `tickIntervalFor(false)` is 5 seconds; the active cadence remains 1 second. `Model.isActive()` keeps the active cadence during a turn, nested work, or any running pane.

## Regression tests

Behavioral changes are covered by `internal/tui/performance_test.go` and the existing `internal/tui` tests:

- Adaptive capacity follows available client size and the hard maximum.
- Resize queues excess panes and restores them when space returns.
- Queued panes are admitted when the client grows.
- Chat panes stay at least as large as ordinary tool panes and remain usable under tightness.
- Chat render cache invalidates on content and width.
- Viewport rendering matches full-block rendering for the visible window.
- Long chat streams, resizes in both directions, selection, and copy keep working, and the per-pane cache stays bounded (max 4 width variants per block).
- Idle tick is slower than the active cadence, and `isActive()` reports the expected cadence for fresh, running, and finished states.
- Repeated resize does not destroy history, output, or the pane queue state.

## User idle measurements

These are the user's actual short-duration observations from the release machine, recorded as observations, not proof of long-term memory stability.

- **Host:** 13th Gen Intel(R) Core(TM) i3-1315U, linux/amd64
- **Observation:** approximately 40.2 MiB RSS while the TUI was idle in the working tree
- **Observation:** approximately 0.9% average utilization of one logical CPU over a ten-second measurement window
- **Observation:** RSS increased by only about 4 KiB during that measurement window

These numbers describe a brief snapshot of one idle run. They are useful as a real-machine reference point, but they are not a long-running stability measurement and should not be read as evidence that memory or CPU behavior stays flat over hours or days.

## Limitations

- These are Go benchmarks and allocation counts, not an OS-level measurement of CPU or battery while the TUI sits idle. The idle-tick change is reported as a code-path change and a per-tick benchmark; it is not a measured idle-CPU number.
- Terminal rendering is not materially faster. The terminal path was already line-splitting and layout-bound, and the optimizations here target the chat/Markdown and pane-manager hot paths.
- First resize to a new width still renders the visible window cold. After that, the cached per-width rows keep repeated resizes cheap.
- Memory numbers are per-operation heap allocations, not a full session memory profile. Long sessions do not keep unbounded render-cache growth because the cache is keyed by width/content/role/expanded and is bounded per block.
