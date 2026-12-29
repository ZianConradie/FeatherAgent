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
| F-01 | Report observed fresh GUI configuration and session deadlock. Empty-workspace Project Settings was confirmed to call the backend without a selected session. | Project settings require a selected session, while Global settings do not. | Added explicit Project Settings guidance and a Global path, with a frontend regression test. The model-profile prerequisite for new sessions remains unresolved. | Focused test passes. Full frontend suite and type check pass. | Partially fixed, Windows first-run retest required |
| F-02 | Report observed Save disabled without visible guidance. A frontend regression test now exercises adding an incomplete profile. | Invalid profile fields had been implicit in the disabled button. | Added visible draft validation for profile name/model/description, provider URL/name, pane count, and goal rounds. | Frontend suite passes with 114 tests, Svelte/TypeScript checks and production build pass. | Fixed in code, Windows visual review pending |
| F-03 | Report reproduced opaque GUI/TUI approval. Code confirmed arguments were dropped from the public interaction. | Gateway interaction omitted `ApprovalInfo.Arguments`; TUI reconstructed incomplete approval. | Added argument propagation and GUI display, plus gateway and frontend regression tests. | Targeted Go tests and frontend suite pass. | Fixed in code, native interactive review pending |
| F-04 | Report saw TUI follow-ups vanish after denial in two sessions, while GUI follow-up recovered. | Gateway may reject a stale TUI turn start after the local turn state cleared. | TUI now admits through the gateway before adding the user message. On admission failure, it keeps the text in the composer and displays the reason. | Full TUI suite passes. Native denial/recovery retest remains pending. | Improved in shared code, Windows interactive acceptance pending |
| F-05 | Report saw project settings rejected as busy until gateway restart after failed turns. | Gateway intentionally blocks project/global changes while any affected session has an active turn. The report did not establish which session remained active. | Existing gateway scope-wide active-turn guard retained. This evidence does not explain why restart cleared the observed condition. | Gateway config tests pass; exact multi-session Windows lifecycle reproduction is unavailable. | Unresolved, targeted lifecycle investigation pending |
| F-06 | Added a desktop recovery regression that disconnects the primary gateway, then publishes a replacement loopback port through deployment metadata. | Recovery reused a `NetworkClient` pinned to the original URL/token. | Desktop recovery now refreshes connection metadata before retries; transport endpoint updates are synchronized as a URL/token pair. | `TestDesktopAutomaticWebSocketRecovery` passes normally and under `-race`. | Fixed in shared code, Windows GUI acceptance pending |
| F-07 | Report saw max panes revert after Save. Added a frontend save/readback regression. | No defect reproduced in the mocked GUI contract; backend config tests cover persistence separately. Windows-specific readback remains unverified. | Added a UI test that saves `MaxPanes: 2` and checks the reloaded setting is still 2. | Focused test passes; full frontend suite passes with 115 tests. | Not reproduced in automated UI path, Windows acceptance pending |
| F-08 | Report reproduced transcript search replacing full history with a shorter window. | Search navigation loads a bounded window around the selected record. | The view now labels this historical window, retains backward paging, and offers Return to latest messages, which reopens the session and reloads the newest bounded page. | Transcript navigation regression verifies labeling, return action, and latest-page content. Full frontend checks pending. | Fixed in code, native visual acceptance pending |
| F-09 | Report saw a rejected concurrent submit rendered as accepted. | Both GUI and TUI had optimistic display before gateway admission succeeded. | GUI retains rejected drafts. TUI now starts through gateway admission before adding the prompt and restores the submitted text on rejection. | Frontend active-turn regression and full TUI suite pass. | Fixed in shared/UI code, native interactive review pending |
| F-10 | Report saw compressed usage header at 736x480. | Compact panel lacked narrow-width reflow. | Added narrow viewport reflow, constrained grid tracks, wrapped title text, and UI structure coverage. | Frontend suite passes; 736x480 visual acceptance remains pending. | Improved, visual acceptance pending |
| F-11 | Report observed stale MCP validation, disabled retries and inaccessible discard. Not reproduced locally. | Not established. | No change yet. | Frontend suite baseline. | Blocked, targeted UI investigation pending |
| F-12 | Report saw missing early stream chunks after switching sessions, restored after revisit. | Not established. | No change yet. | Existing stream snapshot tests pass. | Blocked, Windows GUI pending |
| F-13 | Report saw interactive terminal disappear across session switch. | Component cleanup stops terminal processes when removed. Session-scoped persistence is not implemented. | Added a terminal pane header disclosure that it closes when switching sessions. | Frontend test confirms disclosure. Windows process lifecycle and running-command effects still need acceptance testing. | Lifecycle disclosed, persistence not implemented |
| F-14 | One model run claimed five test categories but generated three. | Model/tool behavior is not isolated by the single trial. | No inference overhead added. Independent artifact verification remains recommended. | No repeat authorized provider run. | Model limitation candidate, low confidence |

## Additional observations

| Observation | Status / next step |
|---|---|
| Install archive discovery friction | Report says explicit `-Archive` succeeded and default layout was not tested. Improve docs and installer error guidance after inspecting packaging scripts. |
| Missing first-launch onboarding | Report observed no GUI onboarding. CLI setup worked. Windows GUI flow remains to reproduce. |
| Stale gateway credentials after setup | Report recovered by gateway restart. Investigate environment refresh and service lifecycle. |
| Failed session records | Report saw failed attempts in sidebar after restart. Needs session-store inspection and reproduction. |
| Cancellation feedback | Report cancellation recovered but had no explicit notice. Review UI events and status transitions. |
| Absolute workspace paths | Absolute paths inside workspace now pass canonical boundary resolution; outside paths and symlink escapes remain rejected. Added regression test. |
| Tool discovery/search | Report's claim came from one model response and is not independent product evidence. Inspect command/tool registry. |
| Permission classification | Auto allows unnamed `load_tool` listing; named MCP loads remain approval-gated and Plan denies MCP discovery/loading. Regression tests pass. |
| Settings recovery | F-02 and F-11 validation/retry coverage added. Busy-turn scope behavior remains under investigation. |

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
| Linux/macOS/Windows acceptance | Linux full Go suite and frontend 114-test suite, checks, and build passed. Native CI 52527785053 shared job passed, platform matrix remained in progress at last poll. | Native acceptance pending CI and interactive checks |

Authorized provider connectivity was verified against the user-provided endpoint using `anthropic/6-luna` at low reasoning. `/v1/models` returned HTTP 200 and a one-turn completion returned the expected response. The endpoint rejected an initial request with `temperature` as unsupported, then succeeded after that parameter was removed. Credentials were not emitted to this report.

Latest qualification before the current changes: full Go suite and race suite passed, frontend suite passed with 115 tests, Svelte/TypeScript checks passed, and production build passed. The transcript/MCP targeted suite now passes with 77 App tests and Svelte check passes. Targeted Go suites for TUI, gateway, and desktop pass after F-12 and F-04 changes. Full Go, race, frontend, build, and native CI qualification are being rerun. No Windows interactive acceptance is claimed.

No unrelated personal data was accessed. Do not treat the tester's copied Windows profile backup as a fixture or attempt to access it.
