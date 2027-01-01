# FeatherAgent PR #21 Windows AMD64 manual acceptance checklist

## Final qualification status

The user reported Windows manual acceptance passed for text replacement,
multiline input, screenshot interpretation, overlay transparency, emergency
Stop, overlay cleanup, and GUI responsiveness. The report applies to the
PR #21 acceptance workflow. The exact tested build and DPI settings were not
provided in the report.

Emergency Stop intentionally remains latched until the gateway is restarted.
Restart the gateway to re-enable Computer Use. Automatic recovery is not
implemented.

The following cases remain unverified and require follow-up qualification

- Cancellation during active typing, including key release and cleanup.
- Additional DPI configurations, including mixed scaling across displays.

Earlier checklist instructions and qualification results below are historical.
The reported emergency Stop check does not establish general cancellation
coverage.


**Qualified source:** PR #21 branch `codex/quality-stabilization`; the exact commit and workflow run are recorded in `build-info.txt` in the downloaded artifact.
**Prior hosted CI:** run [52983349810](https://github.com/ZianConradie/FeatherAgent/actions/runs/52983349810) passed shared qualification plus Linux AMD64, Windows AMD64, macOS AMD64, and macOS ARM64.
**Test package:** `FeatherAgent-windows-amd64.zip` and `FeatherAgent-windows-amd64.zip.sha256`, built natively on Windows by `.github/workflows/windows-test-package.yml`.
**SHA-256:** compare `Get-FileHash` output with `FeatherAgent-windows-amd64.zip.sha256` (or `build-info.txt`).

This checklist records qualification history. PR #21 was submitted for merge without a release or tag.

## Before you begin

Use a **disposable Windows 11 AMD64 VM or clean local test profile**, a disposable workspace, synthetic files, and a non-production API key. Do not use real credentials or personal data. For Computer Use, use an interactive (unlocked) desktop session, not the secure desktop or RDP-disconnected session. Microsoft Edge WebView2 Runtime is required for `featheragent desktop`; the TUI works without it. Use a vision-capable model/profile for #20.

Record each result as **PASS** or **FAIL**. For a FAIL, record the test ID, OS build, exact action/prompt, tool/approval text, observed behavior, whether restarting helped, and a sanitized screenshot if useful. Any FAIL in a **BLOCKING** test stops final acceptance.

### Verify and install the package

In a PowerShell window in the folder containing `FeatherAgent-windows-amd64.zip` and its `.sha256` sidecar:

```powershell
Get-FileHash .\FeatherAgent-windows-amd64.zip -Algorithm SHA256
# Must equal the hash in FeatherAgent-windows-amd64.zip.sha256 / build-info.txt

Expand-Archive .\FeatherAgent-windows-amd64.zip -DestinationPath .
Set-Location .\FeatherAgent
Set-ExecutionPolicy -Scope Process -ExecutionPolicy RemoteSigned
$install = Join-Path $env:TEMP 'FeatherAgent Acceptance Install'
.\install.ps1 -InstallDir $install
```

Keep the original ZIP beside the extracted `FeatherAgent` folder when running `install.ps1`. Close and reopen PowerShell, then check:

```powershell
featheragent -h
featheragent --version
```

Expected: version `v0.9.0`; the install directory contains `featheragent.exe`, `feather-rtk.exe`, icons, `install.ps1`, `uninstall.ps1`, `FeatherAgent-SKILL.md`, DDGS files, notices, and the Start menu shortcut `FeatherAgent` exists in your user Programs folder. The package is unsigned, so an expected SmartScreen warning may appear; do not disable security controls.

## Release-blocking acceptance tests

### A. Package, installation, and Windows integration (issue #19)

| ID | Exact instructions | Expected behavior and pass/fail criteria |
|---|---|---|
| **#19a Install / Start menu / icon** | Run the install commands above using the spaced `$install` path. Open Start, type `FeatherAgent`, and launch the **FeatherAgent** shortcut. Inspect the shortcut properties if needed (`Right-click shortcut > Properties > Target` should be `...\featheragent.exe`, arguments `desktop`). Check the window title bar and Windows taskbar button. | **Expected/pass:** Start search finds FeatherAgent; shortcut launches the desktop GUI (`featheragent desktop`); shortcut targets the installed `featheragent.exe` with argument `desktop`; window/taskbar icon shows the FeatherAgent mark (not a generic Go/Wails icon); no administrator prompt or console window appears. **Fail:** missing/incorrect shortcut target or arguments, generic icon, launch failure, or console flash. |
| **#19b Upgrade / uninstall / data preservation** | After configuring a provider and creating a test session, stop the desktop app and gateway (`featheragent gateway stop`). Keep a harmless sentinel file such as `$install\acceptance-sentinel.txt` and note the current user PATH entry. In a clean PowerShell process rerun `.\install.ps1 -Archive <verified ZIP path> -InstallDir $install`. Confirm sentinel/config/session survive; confirm shortcut still works and user PATH still contains `$install` once. Then create a harmless file outside the install directory (for example under `%APPDATA%\featheragent\acceptance-outside.txt`) and run `& "$install\uninstall.ps1" -InstallDir $install`. | **Expected/pass:** upgrade preserves sentinel, credentials/configuration, sessions, Start menu shortcut, and exact PATH entries; uninstall removes `$install`, the FeatherAgent Start menu shortcut, and only its matching user PATH entry; `%APPDATA%\featheragent` data outside the install directory remains. **Fail:** lost user data, duplicate/dropped PATH entries, shortcut left behind, or install directory not removed. |

### B. First-run, settings, and compact layout

| ID | Exact instructions | Expected behavior and pass/fail criteria |
|---|---|---|
| **F-01 Fresh launch and setup** | On the clean profile, launch the installed desktop shortcut **before** running `featheragent setup`. Observe the empty workspace. Open Settings and inspect Project vs Global scope. Add a provider/profile using a disposable endpoint/key; save; create a workspace/session; send a short prompt. Check that no failed/session record was created in the session list for an invalid attempt (also try Save with missing model/profile fields first). | **Expected/pass:** no deadlock or crash; empty workspace explains that Project settings need a selected session and points to Global Settings; first-run validation explains missing required fields; saving a valid first provider/profile updates selectors and default; a session is created and a prompt completes; an invalid first-run create leaves no orphan failed session record. **Fail:** deadlock, opaque blank state without Settings path, or failed session record left after rejected create. |
| **F-02 Validation guidance and readable names** | In Settings draft, clear provider/profile name, model, description, provider URL, and enter invalid pane count/goal rounds; try Save. Then add a second provider and profile and inspect cards/selectors. | **Expected/pass:** Save is disabled or blocked with visible, specific validation messages for each invalid field; new provider/profile/server drafts receive unique readable names (no raw generated IDs shown as the only label); valid Save succeeds. **Fail:** disabled Save has no guidance, selector shows only opaque IDs, or invalid draft saves. |
| **F-07 Pane-limit persistence** | With a valid session, set Maximum visible panes to `2`, Save settings, close the desktop app fully, relaunch the app/shortcut, reopen the same project/session settings. | **Expected/pass:** value reads back as `2` after restart and matches the disk-persisted project setting. **Fail:** value reverts to default or Save reports success without readback. |
| **F-11 MCP validation, retry, and discard** | Under Settings > MCP, add an enabled stdio server with an empty command or description; attempt Save. Correct the draft; click Retry/Save again. At **736×480** (and with a short window), make another unsaved edit, click Discard/close: confirm the unsaved-changes confirmation is visible without scrolling and Escape returns to editing. | **Expected/pass:** stale backend validation clears when the relevant draft becomes valid; Retry succeeds after correction; Discard confirmation remains reachable/sticky at 736×480; Escape returns to editing and cancels any pending scope switch. **Fail:** stale error blocks corrected Save, Retry remains disabled, or Discard action is unreachable. |
| **F-10 Compact layout and accessibility** | Resize the native desktop window to **736×480** (verify it allows at least 700×480). Trigger usage/context display, Settings, search, approval prompt, and terminal pane. Use keyboard only: Tab/Shift+Tab, arrow keys and Shift+arrow on a pane divider, Escape in dialogs. Enable Narrator or another screen reader and inspect names/focus. | **Expected/pass:** top bar/usage title/controls remain readable and unclipped at 736×480; no horizontal overflow hides controls; focus ring is visible; dialogs trap focus and restore it on close; dividers expose adjustable slider name/orientation/value and move on arrow keys; errors/notices are announced via alert/status regions; controls have meaningful screen-reader names. **Fail:** clipped/unusable controls at 736×480, keyboard trap/escape failure, invisible focus, or unlabeled critical controls. |

### C. Approvals, turns, sessions, and command visibility

| ID | Exact instructions | Expected behavior and pass/fail criteria |
|---|---|---|
| **F-03 Approval details and secret handling** | Use Manual permission mode in **both** GUI and TUI (`/permissions manual` in TUI). Ask: `Use write_file to create .\approval-secret-test.txt with exactly these lines: api_key = sk-FAKE-ACCEPTANCE-123 / note = visible-note / max_tokens = 4096` and approve. Inspect the prompt, then the created file, then search `%APPDATA%\featheragent` for the fake secret (`Get-ChildItem "$env:APPDATA\featheragent" -Recurse -File | Select-String "sk-FAKE-ACCEPTANCE-123"`). Also request a second synthetic write/terminal action and deny it; confirm no approval details are blank. | **Expected/pass:** GUI and TUI approval show actual tool name (`write_file`), target path, and relevant safe details (`note = visible-note`, `max_tokens = 4096`, content); the `api_key = ...` value is masked (`[REDACTED]` or equivalent, never raw `sk-FAKE-ACCEPTANCE-123`); approval executes with original arguments (created `approval-secret-test.txt` contains the fake secret line and safe lines as requested); persisted session/archive search under `%APPDATA%\featheragent` finds **no raw fake secret** but does contain safe note/path evidence; deny blocks the action. **Fail:** blank tool name/target/arguments, raw secret in prompt/snapshot/session/archive, approval breaks tool execution, or deny still executes. *(This is security-sensitive: a raw secret leak in approval/persistence is BLOCKING.)* |
| **F-04 TUI follow-up after denial** | In TUI Manual mode, start a synthetic tool request; deny approval. Then type a follow-up prompt (and also try submitting immediately while a turn is still busy). Observe transcript and composer. | **Expected/pass:** denied tool does not insert approval as completed; follow-up is accepted after denial and gets a response; if gateway rejects a busy follow-up, the draft remains in the composer, no accepted user bubble is inserted, and the reason is visible. **Fail:** follow-up disappears, is lost from composer, or a rejected submit appears accepted. |
| **F-09 GUI rejected concurrent submit** | In GUI send a prompt that streams for several seconds (e.g. “Count slowly from 1 to 300, one number per line”). While it is still streaming, type a second prompt and submit. Also test a rejected submit after a failure/denial. | **Expected/pass:** second submission is rejected without adding an accepted user message; draft text remains in the composer for retry; terminal feedback eventually clears active state. **Fail:** rejected prompt renders as accepted or draft is cleared/lost. |
| **F-05 Failed-turn settings recovery** | In GUI/TUI, (1) complete a quick turn, immediately open project settings and Save a harmless change (e.g. Max panes `2`); (2) send a streaming prompt, cancel it, immediately Save another change; (3) using a disposable profile pointed at unreachable endpoint `http://127.0.0.1:9`, send a prompt so the turn fails, immediately Save a change. Finally start another turn and try saving concurrently while it is genuinely active. | **Expected/pass:** for complete, cancel, and fail cases, Save succeeds without gateway restart once terminal feedback appears; during a genuinely active turn, Save returns an actionable busy error naming the blocking session ID (or waits appropriately); no “busy until restart” state. **Fail:** settings remain busy after terminal feedback or require restart; active-turn busy message is opaque. |
| **F-06 Gateway reconnection** | With desktop open and a working session, in PowerShell run `featheragent gateway status`, then `featheragent gateway stop`, then `featheragent gateway start` (or `featheragent gateway restart`). Leave desktop open. Check status/connection indicator and send a short prompt after reconnection. | **Expected/pass:** desktop rediscovers the replacement loopback endpoint/token and reconnects automatically without restarting the desktop; prompt succeeds; while gateway is unavailable, a clear retry/reconnecting state appears instead of stale silent failure. **Fail:** stuck disconnected until desktop restart, uses stale port/token, or crashes. |
| **F-08 Transcript search historical window** | Open a session with many messages. Search a term from an old message; click the search hit. Inspect the notice/header, page backward, then use the return-to-latest action. | **Expected/pass:** historical result window is clearly labeled; backward paging works; “Return to latest messages” (or equivalent) reloads the newest page/messages; search query clearing restores latest transcript. **Fail:** old window looks like full history without label, return action missing/broken, or newest messages inaccessible. |
| **F-12 Streamed-session reattachment** | Start a long streaming response (e.g. “Count slowly from 1 to 300, one number per line”). Switch to another session while it is streaming, wait a moment, then switch back **before** it completes. Let it finish. Check early and late chunks. | **Expected/pass:** snapshot includes the active stream prefix; all earlier and later chunks appear exactly once (no missing prefix, no duplicated assistant delta); completion state is correct. **Fail:** missing early chunks, duplicate text, or stuck active turn. |
| **F-13 Terminal switch lifecycle** | In GUI open a personal terminal pane. Run a harmless long command such as `ping -n 30 127.0.0.1` (or PowerShell `Start-Sleep -Seconds 30`). While it runs, switch to another session. Then open a new personal terminal and immediately switch sessions again. Check disclosure text and run `Get-Process ping -ErrorAction SilentlyContinue` / Task Manager for orphaned shells. | **Expected/pass:** console text discloses personal terminals are session-scoped and close on switch; old terminal view is removed and old PTY/child process stops; late-starting terminal from the switch race is immediately stopped rather than attached to the new session; no orphan child remains. Terminal state is not expected to persist across switches. **Fail:** old terminal/shell keeps running, pane attaches to wrong session, or disclosure missing. |
| **#17 Hidden command console** | In a Manual-mode session (GUI or TUI), ask: `Use the terminal tool to run exactly: cmd /c echo FEATHER-17-OK` and approve. Repeat with `powershell -NoProfile -Command "Write-Output 'FEATHER-17-OK'; [Console]::Error.WriteLine('FEATHER-17-ERR'); exit 7"` to check error status/output. Watch the whole desktop while commands run. | **Expected/pass:** no PowerShell/cmd console window flashes or appears; redirected stdout `FEATHER-17-OK` is returned; stderr and exit code 7 are visible in tool result/transcript; app remains responsive. **Fail:** any visible console window appears or output/status is lost. *(Test also a harmless `pty:true` interactive command if offered; watch for console windows and clean cancellation.)* |
| **#20a Computer Use screenshot → model → click** | Open a synthetic green window in PowerShell (script below). Set session permission mode to **Manual** in GUI/TUI. Ask: `Use the computer_use tool with {"action":"displays"} then {"action":"screenshot"} and describe the window's background color and text.` Approve the screenshot prompt. Then ask the agent to click the **Click Me** button using desktop coordinates from the screenshot; approve the click prompt. Check transcript, indicator, and synthetic window. | **Expected/pass:** screenshot approval prompt identifies display/action before execution; after approval the model follow-up accurately describes lime-green background and `FEATHER-20-OK`; screenshot dimensions/bounds are reported; screenshot bytes/base64 are NOT displayed in transcript/panes or stored in session/archive; click approval prompt identifies display/action and coordinates/button; click lands on the button and changes label to `CLICKED`; click-through indicator does not steal focus; overlay hides during screenshot. **Fail:** no explicit permission prompt or wrong display/action, model cannot see the synthetic content despite vision-capable model, wrong click target/UI state, screenshot bytes leak into transcript/persistence, or click-through intercepts input. |
| **#20b Computer Use indicator and emergency stop** | With the desktop GUI and synthetic window open, ask the agent to use `computer_use` to type harmless text (e.g. `AAAAAAAA...` up to 512 bytes) into a disposable Notepad window. While the action is running, or during the 3-second feedback window immediately after a visible action, click the visible **Stop** control in the top-right `FeatherAgent Computer Use` window. Then attempt another `computer_use` action in the same runtime. Check Task Manager for leftover helper/child processes and check all keys are released (type in Notepad manually). | **Expected/pass:** while a visible Computer Use action runs, overhead blue tint/outlined agent cursor (and click feedback for click) plus non-activating Stop window appear; clicking Stop ends/disables Computer Use for the runtime, clears/hides indicator promptly, leaves no stuck modifier/key or held mouse button, and rejects subsequent Computer Use actions in that runtime; no helper/child processes remain (Windows backend is in-process). **Fail:** Stop does not stop/disable, indicator/overlay stays stuck, input remains held, subsequent actions still execute, or helper processes leak. |

### Synthetic window for #20a

```powershell
Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing
$form = New-Object System.Windows.Forms.Form
$form.Text = 'FEATHER-20-SYNTHETIC'
$form.BackColor = [System.Drawing.Color]::LimeGreen
$form.ClientSize = New-Object System.Drawing.Size(520,320)
$form.StartPosition = 'Manual'; $form.Left = 80; $form.Top = 80
$label = New-Object System.Windows.Forms.Label
$label.Text = 'FEATHER-20-OK'
$label.Font = New-Object System.Drawing.Font('Segoe UI', 26, [System.Drawing.FontStyle]::Bold)
$label.ForeColor = [System.Drawing.Color]::Black
$label.BackColor = [System.Drawing.Color]::Transparent
$label.AutoSize = $true; $label.Left = 60; $label.Top = 90
$button = New-Object System.Windows.Forms.Button
$button.Text = 'Click Me'; $button.Left = 180; $button.Top = 200; $button.Width = 160; $button.Height = 48
$button.Add_Click({ $label.Text = 'CLICKED' })
$form.Controls.Add($label); $form.Controls.Add($button)
[System.Windows.Forms.Application]::Run($form)
```

## Non-blocking research / future qualification probes

| ID | Instructions | Result handling |
|---|---|---|
| **F-14 (optional, non-blocking)** | Ask the configured model to create a disposable Python test file with five distinct test cases (below/inside/above bounds, inclusive endpoints, inverted bounds), then claim how many it generated. Run `python -m unittest -v` yourself. | Record actual number of methods and pass/fail; controlled scripted trials already pass 25/25 detection and 10/10 truncated controls. Original live discrepancy remains low-confidence model/tool research, not a release-blocking defect unless a deterministic FeatherAgent pipeline defect is found. |
| **Broader qualification** | No manual action required for PR #21 acceptance: adversarial DNS/rebinding/security review, mount-point/platform-specific review, Windows high-DPI Computer Use fixture verification, persistent Computer Use authorization (Wayland-only), optional DDGS provisioning, real-provider latency, and multi-hour endurance remain future qualification work. | Non-blocking known scope/limitations; do not treat as failures of this package unless reproduced as a concrete defect. |

## Defect classification

### Genuine release-blocking defects
**None currently confirmed in `177fdd1`.** Local full `verify.sh` (formatting, vet, build, full Go tests, race, diff) passed; frontend 133 tests/check/build/audit passed; hosted run 52983349810 passed shared and all four native suites.

### Release-blocking acceptance gates (any failure = blocker)
Package integrity/install/upgrade/uninstall (#19a/b), hidden console (#17), Computer Use permission/perception/click and indicator/emergency stop (#20a/b), and F-01 through F-13. Especially treat as release-blocking: raw secrets in approval/persistence (F-03), lost drafts/follow-ups (F-04/F-09), restart-length busy state (F-05), missing/duplicate stream chunks (F-12), orphaned terminal processes or wrong-session attachment (F-13), and generic/missing icon or broken shortcut/upgrade/uninstall (#19). If any gate fails, report it before release.

### Non-blocking research and future work (no confirmed product defect)
F-14 original live-model claim-generation discrepancy and live-model sampling; the disclosed absence of cross-session terminal persistence (F-13 fix intentionally stops/disposes on switch); broader adversarial security/privacy and mount-point review; Windows Computer Use high-DPI fixture verification; persistent Computer Use authorization (not implemented on Windows); optional DDGS live provisioning; real-provider latency, comparative performance, and multi-hour endurance. The package is unsigned (documented distribution limitation; code signing is future release work).

## Result record template

```text
Tester / date:
Windows edition/build: (winver)
Architecture: Windows 11 AMD64
Package SHA-256:
Provider/model (tool calling + vision for #20):
Test ID: PASS / FAIL
Exact prompt or action:
Observed:
Sanitized evidence (no secrets):
Restart/upgrade changed result?:
```
# Final Windows stabilization checks

Use a disposable Notepad document and explicit Manual permission for each
Computer Use action. Record actual results and keep unrelated windows off screen.

1. Type `FeatherAgent Windows Test 123`. Compare the document text exactly.
2. Select all and replace it with `FeatherAgent Computer Use works!`. Compare
   the document text exactly, including the final exclamation mark.
3. Type two lines with mixed case, punctuation and accented characters. Check
   the line break and use Ctrl+A to verify selection.
4. During typing, check for a translucent blue tint, blue cursor and visible
   Stop control. Confirm ordinary clicks outside Stop still reach the target.
5. Take a screenshot of a disposable colored window. Check that the model
   describes its contents and that the overlay is absent from the screenshot.
6. Click Stop during a long typing action. Confirm input stops, the overlay
   disappears, typing works normally, and another Computer Use action is rejected.
7. Restart the gateway and relaunch the desktop. Send a short prompt and confirm
   the session reconnects. Check Task Manager for leftover helper windows.

The remaining acceptance scenarios below cover installation, settings,
permissions, sessions and accessibility.

## Windows focus and scaling acceptance

1. Place FeatherAgent on the left and a disposable Notepad document on the right.
2. In FeatherAgent request a screenshot, click the Notepad text area, press
   Ctrl+A, type `FeatherAgent Computer Use works!`, then capture a screenshot.
3. Approve each intended action in Manual mode. Check that Notepad contains
   exactly the replacement and FeatherAgent has no selected transcript text.
4. Inspect each input result for desktop coordinates and matching foreground
   window and process IDs. A changed foreground must reject keyboard input.
5. Repeat at 1920×1080 and with a scaled display. Check that Stop never takes
   foreground focus and that clicking Stop ends input promptly.
