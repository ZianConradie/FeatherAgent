# Computer Use activity indicator

FeatherAgent shows a blue screen tint, an outlined blue agent cursor, click feedback, and an emergency stop control while an authorized `computer_use` action is running. The tint and cursor are hidden while a screenshot is being captured so they do not affect model interpretation. Successful visible actions retain the indicator for up to 3 seconds so GNOME Shell can render the click animation and the user can see the state even when a portal call completes quickly. Failures, cancellation, authorization loss, and backend shutdown clear it immediately.

## Platform behavior

| Session | Implementation | Status and limits |
| --- | --- | --- |
| Linux GNOME Wayland | Optional user GNOME Shell extension reads a 0600 state file below `$XDG_RUNTIME_DIR/featheragent/computer-use-indicator`. The stop request includes a per-active-run token. | The compositor does not permit an ordinary Wayland client to create an unrestricted system overlay. The extension must be installed and enabled by the user. FeatherAgent does not enable it or change GNOME settings automatically. The extension source is in `integrations/gnome/computer-use-indicator@featheragent.local`. |
| Linux X11 | Transparent always-on-top Wails windows, an X Shape empty input region for the tint/cursor window, and a separate non-activating stop window. | Requires the matching GTK X11 development/runtime API. Overlay windows are omitted if click-through setup fails. |
| Windows | Transparent always-on-top Wails windows with click-through behavior and a separate no-activate stop window. | The indicator is a normal-user-desktop window and does not appear on the secure desktop. Native visual behavior needs Windows acceptance testing. |
| macOS | Transparent floating Wails windows with a non-activating stop panel. | The indicator remains within normal user-session windows and does not bypass Screen Recording or Accessibility consent. Native visual behavior needs macOS acceptance testing. |
| TUI/headless | No graphical overlay. | Computer Use backend permissions and OS restrictions still apply. |

## GNOME Wayland setup

Install the extension bundle from the repository with GNOME's extension tooling, then review and enable it in GNOME Extensions. GNOME may need to refresh the Shell session's extension list before a newly installed extension appears. FeatherAgent does not restart GNOME, toggle `disable-user-extensions`, or silently enable another installed extension. Disabling or removing the extension immediately removes its actors. To remove it, use GNOME Extensions or `gnome-extensions uninstall computer-use-indicator@featheragent.local`.

The state file is transient and is not written to the user cache. The runtime directory and state files are owner-only. The extension hides stale state after 2.5 seconds. Stop requests are accepted only when their token matches the active state. FeatherAgent continues polling after a failed stop request so the user can retry.

## Qualification

Automated Go tests cover Wayland state-file permissions, screenshot hiding, token validation, stop handling, successful-turn feedback retention, and lifecycle cleanup. Frontend type checking and production asset generation cover both indicator pages. X11 GTK3 and GTK4 builds are checked locally. On Arch GNOME Wayland, the user enabled the extension for testing and confirmed seeing the global indicator. A harmless marker action completed, but the user did not confirm clicking Stop and the subsequent capability check showed the backend remained available. Live Stop activation therefore remains unverified. The temporary extension was removed and the original GNOME extension setting restored after the test. Windows, macOS, and Linux X11 overlay behavior has not been manually exercised.
