# FeatherAgent quality audit resolution

Status as of 29 December 2026. Work is in progress on `codex/quality-stabilization` based on `origin/main` at `6868007`. The audit report describes Windows 11 v0.9.0 behavior. This Linux checkout cannot independently reproduce Windows desktop behavior or live-provider interactions. “Not reproduced” below means no local reproduction evidence yet, not that the report is disproven.

## Baseline

- `go test ./...` passed before changes. GTK emitted a deprecation warning for `gdk_x11_surface_get_xid`.
- Frontend baseline after dependency install: 107 tests passed, Svelte/TypeScript checks passed, production build passed, and `npm ci` reported zero vulnerabilities.
- Repository issues were reviewed. Open issues include Windows screenshot visibility (#20), Windows app integration (#19), terminal console windows (#17), distribution (#6), interface (#5), and broader product work (#3, #4).
- Audit report files and screenshots are on the tester's Windows machine and were not accessible from this Linux environment. The pasted report and its written evidence are the source for Windows observations.

## Original findings

| ID | Reproduction | Root cause | Changes / tests | Verification | Disposition |
|---|---|---|---|---|---|
| F-01 | Report observed fresh GUI configuration and session deadlock. Not reproduced locally. | Not established. | Existing first-run path needs review. | Linux unit baseline only. | Blocked, Windows GUI |
| F-02 | Report observed Save disabled without visible guidance. Not reproduced locally. | Not established. | Validation UI requires targeted follow-up. | Frontend baseline. | Blocked, Windows GUI |
| F-03 | Report reproduced opaque GUI/TUI approval. Code confirmed arguments were dropped from the public interaction. | Gateway interaction omitted `ApprovalInfo.Arguments`; TUI reconstructed incomplete approval. | Added argument propagation and GUI display, plus gateway regression test. | Targeted gateway/client/TUI tests pass. | Fixed in code, interactive review pending |
| F-04 | Report saw TUI follow-ups vanish after denial in two sessions. Not reproduced locally. | Not established. | No change yet. | Existing TUI suite passes. | Blocked, interactive repro pending |
| F-05 | Report saw config blocked until restart. Not reproduced locally. | Not established. Existing guards depend on active turns/subagents. | No change yet. | Existing tests only. | Blocked, lifecycle investigation pending |
| F-06 | Report saw reconnect to stale gateway port. Not reproduced locally. | Not established. | No change yet. | Existing reconnect tests only. | Blocked, Windows desktop pending |
| F-07 | Report saw max panes revert after Save. Not reproduced locally. | Not established. | No change yet. | Existing frontend tests only. | Blocked, persistence test pending |
| F-08 | Report reproduced transcript search replacing full history with a shorter window. | Existing navigation intentionally loads a bounded window around a record. Whether the reported view should have been labeled or whether paging was missing requires UI repro. | No change yet. | Existing transcript search tests pass. | Partially explained, UX issue unresolved |
| F-09 | Report saw a rejected concurrent submit rendered as accepted. Code confirmed the GUI inserted/cleared before gateway admission. | Optimistic insertion occurred before `Desktop.Send` admission succeeded. | GUI now keeps draft and inserts no bubble before successful Send. | Frontend suite pending new regression test. | Fixed in code, test/interactive review pending |
| F-10 | Report saw compressed usage header at 736x480. Not reproduced locally. | Not established. | No change yet. | Existing responsive tests only. | Blocked, visual review pending |
| F-11 | Report observed stale MCP validation, disabled retries and inaccessible discard. Not reproduced locally. | Not established. | No change yet. | Frontend suite baseline. | Blocked, targeted UI investigation pending |
| F-12 | Report saw missing early stream chunks after switching sessions, restored after revisit. | Not established. | No change yet. | Existing stream snapshot tests pass. | Blocked, Windows GUI pending |
| F-13 | Report saw interactive terminal disappear across session switch. | Component cleanup stops terminal processes when removed. Session-scoped persistence is not implemented. Whether to preserve or clearly disclose lifecycle needs product review. | No change yet. | Not independently verified. | Confirmed lifecycle behavior in code, UX disposition pending |
| F-14 | One model run claimed five test categories but generated three. | Model/tool behavior is not isolated by the single trial. | No inference overhead added. Independent artifact verification remains recommended. | No repeat authorized provider run. | Model limitation candidate, low confidence |

## Additional observations

| Observation | Status / next step |
|---|---|
| Install archive discovery friction | Report says explicit `-Archive` succeeded and default layout was not tested. Improve docs and installer error guidance after inspecting packaging scripts. |
| Missing first-launch onboarding | Report observed no GUI onboarding. CLI setup worked. Windows GUI flow remains to reproduce. |
| Stale gateway credentials after setup | Report recovered by gateway restart. Investigate environment refresh and service lifecycle. |
| Failed session records | Report saw failed attempts in sidebar after restart. Needs session-store inspection and reproduction. |
| Cancellation feedback | Report cancellation recovered but had no explicit notice. Review UI events and status transitions. |
| Absolute workspace paths | Report saw a workspace absolute path rejected while relative path succeeded. Check canonicalization and platform semantics. |
| Tool discovery/search | Report's claim came from one model response and is not independent product evidence. Inspect command/tool registry. |
| Permission classification | Report saw `load_tool` unassessed in Auto. Review tool risk mapping and fallback behavior. |
| Settings recovery | Report notes unclear validation/discard behavior. F-02/F-11 targeted coverage remains needed. |

## Coverage matrix and remaining work

| Area | Evidence available | Status |
|---|---|---|
| GUI, TUI, headless | Existing automated tests; pasted report has short live Windows happy paths | Partial |
| Gateway lifecycle and recovery | Existing Go tests; Windows port rediscovery reported faulty | Partial |
| Providers/models/config | Existing unit/frontend tests; one Windows provider reported | Partial |
| Sessions and persistence | Existing tests; audit reports failed records and transient history gaps | Partial |
| File and terminal tools | Audit addendum confirms bounded bypass file/shell operations | Partial, Windows constrained folder only |
| Background processes/cancellation | Automated tests; audit has no-tool cancellation only | Partial |
| RTK/token accounting | Existing tests; audit accounting was unreconciled | Partial |
| Subagents/delegation | Existing tests, no live audit run | Untested interactively |
| Skills and instruction files | Existing tests, no live audit run | Untested interactively |
| MCP | Existing tests, invalid form only in audit | Partial |
| Browser/Computer Use | No audit execution | Untested |
| Permission modes | Audit exercised manual denial, auto read/deny, plan denial, bypass writes | Partial; Allow and boundaries untested |
| Slash commands, queue/steering/context | `/usage` and simple cancellation only in audit | Partial |
| Installation/upgrade/uninstall | Checksum and explicit archive install; no upgrade/uninstall | Partial |
| Security/privacy | Deny and synthetic fixtures; no boundary/security review | Partial, not certification |
| Performance/endurance | One idle memory sample only | Not benchmarked |
| Linux/macOS/Windows acceptance | Linux tests only in this worktree | Windows/macOS blocked by environment; Linux interactive not yet run |

No user credentials were accessed or copied in this environment. No authorized live inference credentials are configured here. Do not treat the tester's copied Windows profile backup as a fixture or attempt to access it.
