# FeatherAgent v0.9.0 — Computer Use

FeatherAgent v0.9.0 adds native Computer Use capabilities across the terminal, desktop and headless runtime interfaces.

## Highlights

- Adds the `computer_use` tool for capability and display discovery, screenshots, mouse movement, clicks, scrolling, dragging, typing, keyboard shortcuts and emergency stop.
- Adds native backends for Linux X11, Linux Wayland, Windows and macOS. Wayland uses the compositor's XDG ScreenCast and RemoteDesktop portals with PipeWire when the compositor advertises the required interfaces.
- Supports reusable Wayland ScreenCast/RemoteDesktop sessions. When the compositor supports persistent grants, the user can request persistence and restore tokens are stored only through the operating-system credential store. The compositor may still require consent, and the user can revoke access through FeatherAgent or the OS privacy controls.
- Sends screenshots to compatible multimodal providers as ephemeral in-memory image context. Screenshots are bounded and are not saved in session history.
- Adds an optional user-installed GNOME Shell extension for a system-wide blue activity tint, agent cursor and click feedback, plus an emergency Stop control. The extension is not silently installed or enabled.
- Integrates Computer Use with FeatherAgent approval modes, cancellation and emergency stopping. Screen content is treated as untrusted data.
- Fixes first-message submission in a fresh desktop workspace by creating its initial session before sending. Session paths remain inside the desktop workspace.
- Keeps the existing gateway protocol and user configuration format compatible.

## Platform support and limitations

Native compilation and automated tests pass on Linux AMD64, Windows AMD64, macOS AMD64 and macOS ARM64. Linux X11 integration is exercised in the isolated native CI fixture. A controlled Arch Linux GNOME Wayland session was used for portal, screenshot, input, persistent authorization and indicator testing.

Interactive Computer Use acceptance has not been completed on Windows or macOS. macOS may require Screen Recording and Accessibility permissions. Wayland interaction depends on compositor portal capability and consent. The GNOME indicator requires a separately installed and enabled user extension. The fresh-workspace GUI Send fix has regression tests, but a final live GUI Send submission check could not be completed. See [COMPUTER_USE.md](COMPUTER_USE.md) and [CROSS_PLATFORM.md](CROSS_PLATFORM.md).

Windows and macOS packages are unsigned. The Windows installer requires a process-scoped `RemoteSigned` execution policy or an approved equivalent.

## Upgrade

Existing configuration, credentials, sessions and usage data remain readable. Automated qualification checks upgrade paths from the published v0.6.0 through v0.8.0 packages.

See [RELEASE_QUALIFICATION_V0.9.0.md](RELEASE_QUALIFICATION_V0.9.0.md) for final build, CI, artifact and checksum results.
