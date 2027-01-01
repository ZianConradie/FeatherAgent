# FeatherAgent v0.9.1 — Quality stabilization

This patch release stabilizes the Computer Use and desktop workflows introduced in v0.9.0.

## Highlights

- Windows Computer Use maps screenshot coordinates to the native desktop and checks foreground identity before keyboard input. Input results include foreground diagnostics.
- Windows typing handles Unicode and logical line breaks, and the native overlay and Stop control preserve foreground focus.
- Windows gateway and desktop entry points load protected credentials. Captured terminal commands run without a visible console, and Windows packages include the application icon and Start menu shortcut.
- Session, permission, transport, workspace boundary and desktop accessibility fixes improve reliability across supported platforms.
- Screenshot images remain turn-local for compatible multimodal providers.

## Emergency Stop and limitations

Emergency Stop remains latched until the gateway is restarted. Restart the gateway to re-enable Computer Use. Automatic recovery is intentionally absent.

Windows manual acceptance passed for text replacement, multiline input, screenshot interpretation, overlay transparency, emergency Stop, overlay cleanup and GUI responsiveness. Cancellation during active typing and additional DPI configurations remain unverified. macOS interactive Computer Use acceptance remains outstanding. Wayland capabilities depend on compositor portals and consent. Windows and macOS packages are unsigned.

## Upgrade

Existing configuration, credentials, sessions and gateway protocol remain compatible. Native package checks cover upgrades from earlier published releases, including v0.9.0. See [qualification](RELEASE_QUALIFICATION_V0.9.1.md) and [Computer Use](COMPUTER_USE.md).
