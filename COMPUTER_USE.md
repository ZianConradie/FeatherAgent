# Computer Use

FeatherAgent registers `computer_use` through the standard tool registry. `internal/computeruse.Backend` is the replacement boundary. The runtime selects a native backend while tests can inject deterministic mocks.

The tool supports capability discovery, display enumeration, screenshot capture, pointer movement, clicks, scrolling, dragging, text entry and key chords. Coordinates use the selected display's reported desktop coordinate bounds. Screenshot images are capped at 8 MiB after JPEG compression and resized to at most 1280×900 before delivery. Screenshot results include the delivered image dimensions and the display's desktop bounds. For a delivered image point `(px, py)`, use `x = display_bounds.Min.X + px * (display_bounds.Max.X - display_bounds.Min.X) / screenshot_width` and `y = display_bounds.Min.Y + py * (display_bounds.Max.Y - display_bounds.Min.Y) / screenshot_height` to recover desktop coordinates. This mapping accounts for screenshot downscaling.

Screenshots are sent in the next model request as an OpenAI-compatible multimodal `image_url` part. This requires a configured multimodal model or endpoint. Image bytes are omitted from message JSON, gateway snapshots and session archives; stale screenshots are dropped after one successful provider round. Screenshots are not logged as tool output. Visible screen content is untrusted data.

Desktop-changing actions use FeatherAgent's normal permission authorizer. In manual mode they require approval; in auto mode deterministic classification routes them to approval; plan mode blocks them. Bypass mode follows the user's configured bypass setting. Capability and display geometry requests are read-only. Screenshots are treated as sensitive: manual and auto modes require approval, plan mode blocks them, and bypass follows the user's configured bypass setting. OS-specific portal and accessibility grants still apply.

## Platform capability matrix

| Platform/session | Implemented capability | Verification status | Notes |
|---|---|---|---|
| Linux X11 | Screenshot via `kbinani/screenshot`; pointer/keyboard via XTEST | Verified against isolated 800×600 Xvfb fixture on this host | Fixture verifies captured controlled window pixels, root-bound clipping, click and key events, pointer coordinates, and cancellation. Requires an authorized `DISPLAY` and XTEST. Text entry currently supports US-layout ASCII; key mappings assume common Xorg keycodes. |
| Linux Wayland | Reusable XDG RemoteDesktop + ScreenCast session, PipeWire capture and portal input notifications when advertised by the compositor | Compile-tested on Linux. This host's portal currently advertises no ScreenCast sources or RemoteDesktop devices, so it falls back to the existing per-capture Screenshot portal and reports input unavailable. | One OS consent flow covers the selected monitor, pointer and keyboard. Session is reused for the runtime lifetime. Persistent authorization is requested where supported, and the single-use restore token stays in memory only. `computer_use stop` terminates and disables the session for this runtime. PipeWire capture is capped at 15 fps, two queued frames and 32 MiB per raw frame. Revoked or closed sessions fail closed. |
| Windows | GDI screenshot; `SendInput` mouse/keyboard | Cross-compiled only; native fixture test pending Windows CI | Display bounds use native monitor enumeration. Secure desktop and other sessions are inaccessible. |
| macOS | CoreGraphics screenshot; CGEvent input | Native CGO source implemented; not compiled or exercised on this Linux host | Requires CGO, Screen Recording permission for capture, and Accessibility permission for input. Native macOS CI is needed. |
| Headless | Capability reporting | Verified by unit tests | Reports no graphical session and rejects capture/input. |

Native adapters operate only in the process's current authorized desktop session and do not attempt to switch sessions or bypass OS permissions. Window-specific capture is not implemented. Linux text entry rejects characters it cannot map safely. Wayland reports the PipeWire stream-to-logical-display scale ratio. Other native display backends currently report scale 1; their high-DPI behavior needs platform fixture verification. Linux X11 display rectangles are clipped to the server root drawable so Xinerama geometry cannot expose unreachable coordinates.

Linux CGO builds need PipeWire development headers (`libpipewire-0.3-dev` on Debian/Ubuntu, or the `pipewire` development package on Arch). The PipeWire C ABI is loaded dynamically, so binaries can report the capability unavailable when the runtime library is absent and retain the single-capture Screenshot portal fallback. Linux builds with CGO disabled also retain that fallback while reporting reusable capture/input unavailable. Windows and macOS do not compile or link the Wayland adapter.

## Qualification

Automated mock tests cover backend failures, cancellation, coordinate bounds, display selection, image handoff and image omission from serialized history. Provider tests verify multimodal request serialization. Cross compilation is used for Windows and macOS compile-only checks. Native desktop interaction requires isolated fixtures; no purchase, message or external-account actions are part of qualification.
