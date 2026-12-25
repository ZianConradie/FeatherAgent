# Third-party notices

FeatherAgent is licensed under the MIT License (see [`LICENSE`](LICENSE)).
Dependencies and incorporated components remain under their own licenses and
retain their attribution.

## Embedded FeatherBrowser runtime

FeatherAgent embeds a stripped copy of FeatherBrowser v0.1.0 (standalone
development target) from upstream commit
`9ec6349e716a1b5a1adfb219870771b936076278`. The copied runtime lives in
[`internal/featherbrowser/`](internal/featherbrowser/) and is covered by the
upstream MIT License in
[`internal/featherbrowser/LICENSE`](internal/featherbrowser/LICENSE). Exact
copied content and local modifications are recorded in
[`internal/featherbrowser/UPSTREAM.md`](internal/featherbrowser/UPSTREAM.md).

FeatherBrowser depends on the following pinned modules. Full notices and
upstream license texts are retained in
[`internal/featherbrowser/THIRD_PARTY_NOTICES.md`](internal/featherbrowser/THIRD_PARTY_NOTICES.md)
and [`internal/featherbrowser/licenses/`](internal/featherbrowser/licenses/).

| Component | License |
|---|---|
| `github.com/BurntSushi/toml` | MIT |
| `golang.org/x/net`, `golang.org/x/text`, `golang.org/x/sys` | BSD-3-Clause |
| `github.com/ledongthuc/pdf` | BSD-3-Clause |
| `modernc.org/sqlite`, `modernc.org/libc`, `modernc.org/mathutil`, `modernc.org/memory` | BSD-3-Clause; SQLite public domain |
| `github.com/dustin/go-humanize`, `github.com/mattn/go-isatty`, `github.com/ncruces/go-strftime` | MIT |
| `github.com/google/uuid`, `github.com/remyoudompheng/bigfft` | BSD-3-Clause |
| `github.com/chromedp/chromedp`, `github.com/chromedp/cdproto` | MIT |
| `github.com/go-json-experiment/json` | BSD-3-Clause |

Chromium and Google Chrome are separately installed optional executables and
are not bundled or redistributed by FeatherAgent.

## RTK companion

The optional `feather-rtk` companion in `integrations/rtk/` is derived from
RTK at the revision recorded in
[`integrations/rtk/ATTRIBUTION.md`](integrations/rtk/ATTRIBUTION.md) and is
licensed under the Apache License 2.0 in
[`integrations/rtk/LICENSE`](integrations/rtk/LICENSE).

## Legacy DDGS bridge

The optional legacy DDGS bridge in `integrations/ddgs/` is Python code that
downloads/uses pinned third-party Python packages listed in
`integrations/ddgs/requirements.txt` and `requirements.lock` only when a user
provisions that optional environment. It is not required by the embedded
FeatherBrowser web tools. Those packages remain under their own licenses.

## Go module dependencies

FeatherAgent's own Go module dependencies are pinned in `go.mod` and
`go.sum`; each module remains under its upstream license. The embedded
FeatherBrowser notices above cover the copied runtime's dependency set.

## Native Computer Use

| Component | License | Use |
|---|---|---|
| `github.com/kbinani/screenshot` | MIT | Native display enumeration and screenshot capture on Linux X11, Windows and macOS. |
| `github.com/jezek/xgb` | BSD-3-Clause | Linux X11 display input through the XTEST extension. |
| `github.com/lxn/win` | MIT | Windows native input event structures and `SendInput`. |
| `github.com/godbus/dbus/v5` | BSD-3-Clause | Linux desktop screenshot portal requests on Wayland. |
| PipeWire capture client portions in `internal/computeruse/pipewire/` | MIT | Linux ScreenCast portal stream decoding through the PipeWire C ABI. Derived from `github.com/alexballas/screencast` revision `a6d8f21af3bf7040d3eb9fa797de1f6efeb6f45c`; see the included `LICENSE` and `THIRD_PARTY_NOTICE`. |
