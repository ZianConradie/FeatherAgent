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
| F-01 | Report observed fresh GUI configuration and session deadlock. | Project settings need a selected session. Live session creation also failed when no main model profile existed, after a session record had already been persisted. | Empty-workspace Settings now guides users to Global scope. Live gateway session creation validates main provider/model configuration before creating a session record. Settings labels now use entered provider/profile names, explain missing default profiles, and offer a first-run Global Settings button from the empty session list. Adding the first profile selects it as the default. | Frontend first-run and validation tests pass. Gateway test verifies an invalid first-run create leaves no failed session record. | Main deadlock addressed in shared code, Windows first-run retest and onboarding review pending |
| F-02 | Report observed Save disabled without visible guidance and selectors showing generated IDs. | Invalid profile fields were implicit in the disabled button; collection selectors and cards exposed temporary IDs. | Added visible draft validation for profile name/model/description, provider URL/name, pane count, goal rounds, and a selected default model profile. New provider/profile/server drafts use readable unique names, shown in cards and selectors. | Frontend App suite passes with 79 tests and Svelte/TypeScript check passes. Full suite/build requalification pending. | Improved in code, Windows visual review pending |
| F-03 | Report reproduced opaque GUI/TUI approval. Code confirmed arguments were dropped from the public interaction. | Gateway interaction omitted `ApprovalInfo.Arguments`; TUI reconstructed incomplete approval. | Added argument propagation and GUI display, plus gateway and frontend regression tests. | Targeted Go tests and frontend suite pass. | Fixed in code, native interactive review pending |
| F-04 | Report saw TUI follow-ups vanish after denial in two sessions, while GUI follow-up recovered. | Gateway may reject a stale TUI turn start after the local turn state cleared. | TUI now admits through the gateway before adding the user message. On admission failure, it keeps the text in the composer and displays the reason. | Regression verifies a busy gateway rejects the follow-up without an accepted transcript bubble and retains the composer text. Full TUI suite passes. | Improved in shared code, native denial/recovery retest pending |
| F-05 | Report saw project settings rejected as busy until gateway restart after failed turns. | Gateway intentionally blocks project/global changes while any affected session has an active turn. The report did not establish which session remained active. | Existing gateway scope-wide active-turn guard retained. Busy errors now identify the blocking session ID. A regression verifies a cancelled turn releases the guard. This does not establish why the Windows observation required restart. | Gateway tests verify the blocking session ID and that cancellation releases the guard. Exact multi-session Windows lifecycle reproduction is unavailable. | Unresolved, targeted lifecycle investigation pending |
| F-06 | Added a desktop recovery regression that disconnects the primary gateway, then publishes a replacement loopback port through deployment metadata. | Recovery reused a `NetworkClient` pinned to the original URL/token. | Desktop recovery now refreshes connection metadata before retries; transport endpoint updates are synchronized as a URL/token pair. | `TestDesktopAutomaticWebSocketRecovery` passes normally and under `-race`. | Fixed in shared code, Windows GUI acceptance pending |
| F-07 | Report saw max panes revert after Save. Added a frontend save/readback regression. | No defect reproduced in the mocked GUI contract; backend config tests cover persistence separately. Windows-specific readback remains unverified. | Added a UI test that saves `MaxPanes: 2` and checks the reloaded setting is still 2. | Focused test passes; full frontend suite passes with 118 tests. | Not reproduced in automated UI path, Windows acceptance pending |
| F-08 | Report reproduced transcript search replacing full history with a shorter window. | Search navigation loads a bounded window around the selected record. | The view now labels this historical window, retains backward paging, and offers Return to latest messages, which reopens the session and reloads the newest bounded page. | Transcript navigation regression verifies labeling, return action, and latest-page content. Full frontend suite and production build pass. | Fixed in code, native visual acceptance pending |
| F-09 | Report saw a rejected concurrent submit rendered as accepted. | Both GUI and TUI had optimistic display before gateway admission succeeded. | GUI retains rejected drafts. TUI now starts through gateway admission before adding the prompt and restores the submitted text on rejection. | Frontend active-turn regression and full TUI suite pass. | Fixed in shared/UI code, native interactive review pending |
| F-10 | Report saw compressed usage header at 736x480. | Compact panel lacked narrow-width reflow. | Added narrow viewport reflow, constrained grid tracks, wrapped title text, and UI structure coverage. | Frontend suite passes; 736x480 visual acceptance remains pending. | Improved, visual acceptance pending |
| F-11 | Report observed stale MCP validation, disabled retries and inaccessible discard. | Save failure persisted as a form error after the relevant draft became valid. | Relevant MCP edits clear the stale server error. Draft validation runs before retry. Discard confirmation is sticky at the bottom of the scrollable settings panel. | Regression simulates the backend description rejection, corrects the draft, verifies retry success, and checks discard confirmation. Frontend suite and Svelte check pass. | Fixed for corrected-draft retry and reachability, Windows short-window visual acceptance pending |
| F-12 | Report saw missing early stream chunks after switching sessions, restored after revisit. | Not established. | No change yet. | Existing stream snapshot tests pass. | Blocked, Windows GUI pending |
| F-13 | Report saw interactive terminal disappear across session switch. | Component cleanup stops terminal processes when removed. Session-scoped persistence is not implemented. | Added a terminal pane header disclosure that it closes when switching sessions. | Frontend test confirms disclosure. Windows process lifecycle and running-command effects still need acceptance testing. | Lifecycle disclosed, persistence not implemented |
| F-14 | One model run claimed five test categories but generated three. | Model/tool behavior is not isolated by the single trial. | No inference overhead added. | Repeated an authorized low-reasoning run against the supplied `anthropic/6-luna` endpoint. The generated source included below, inside, above, inclusive-boundary, and inverted-bound tests. The artifact was inspected but not executed as requested. This single follow-up does not isolate model/provider variability. | Candidate not reproduced in one follow-up, low confidence |

## Additional observations

| Observation | Status / next step |
|---|---|
| Install archive discovery friction | Installer now discovers a single browser-suffixed matching ZIP and gives explicit `-Archive` guidance for missing or ambiguous matches. README documents this path. Windows CI is being extended to exercise the suffix. |
| Missing first-launch onboarding | Empty session list now offers a direct Global Settings provider/model setup path with an automated UI regression. The full first-run flow still needs Windows interactive acceptance. |
| Stale gateway credentials after setup | Gateway and desktop read process environment at startup. CLI setup updates credential storage, not an already-running gateway process. Restarting the gateway is the expected way to load newly stored credentials, matching the report. Windows install instructions now call this out when setup runs beside an already-running gateway. |
| Failed session records | Root cause found for missing main-profile first-run: the gateway created the record before runtime construction rejected configuration. Live create now preflights the main runtime configuration, with an empty-store regression. Other failure causes remain uninvestigated. |
| Cancellation feedback | GUI cancellation shows a “Cancelling turn…” notice after the request succeeds, with a regression test. Headless/TUI cancellation presentation remains only partially covered. |
| Absolute workspace paths | Absolute paths inside workspace now pass canonical boundary resolution; outside paths and symlink escapes remain rejected. Added regression test. |
| Tool discovery/search | A `session_search` tool is registered with the gateway runtime. The model’s claim in the audit was one trial and does not establish lack of product search. Browser/MCP search remains untested. |
| Permission classification | Auto allows unnamed `load_tool` listing; named MCP loads remain approval-gated and Plan denies MCP discovery/loading. Regression tests pass. |
| Settings recovery | F-02 and F-11 corrected-draft retry and sticky discard coverage added. Busy-turn scope behavior remains under investigation. |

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
| Linux/macOS/Windows acceptance | Linux full Go and race suites passed. Frontend suite has 118 passing tests, checks and production build pass. Prior CI failed on the new absolute-path assertion because macOS and Windows canonicalize temp paths. The assertion now compares canonical workspace paths, and the platform matrix is being rerun. | Native acceptance pending CI and interactive checks |

Authorized provider connectivity was verified against the user-provided endpoint using `anthropic/6-luna` at low reasoning. `/v1/models` returned HTTP 200 and a one-turn completion returned the expected response. The endpoint rejected an initial request with `temperature` as unsupported, then succeeded after that parameter was removed. Credentials were not emitted to this report.

Full Go suite and race suite passed after the gateway preflight and stream-snapshot/TUI admission regressions. Frontend suite passes with 118 tests, Svelte/TypeScript check reports zero errors and warnings, and production build passes. Checked-in generated assets were restored after the build. Windows and macOS CI are rerunning after a cross-platform path-test correction. Native interactive acceptance remains pending. First-run configuration preflight has a Go regression. Installer archive discovery is covered by a new Windows CI case. No Windows interactive acceptance is claimed.

No unrelated personal data was accessed. Do not treat the tester's copied Windows profile backup as a fixture or attempt to access it.
