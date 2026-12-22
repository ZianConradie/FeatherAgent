# Third-party notices

FeatherBrowser is licensed under the MIT License (see `LICENSE`). Incorporated
dependencies must have compatible licenses and retain required attribution.

## Direct dependencies

| Module | Version | License | Purpose | License copy |
|---|---:|---|---|---|
| `github.com/BurntSushi/toml` | `v1.6.0` | MIT | TOML configuration parsing | [`licenses/BurntSushi-toml-COPYING.txt`](licenses/BurntSushi-toml-COPYING.txt) |
| `golang.org/x/net` | `v0.64.0` | BSD-3-Clause | HTML5 parsing and character-set decoding for extraction | [`licenses/golang-x-net-LICENSE.txt`](licenses/golang-x-net-LICENSE.txt) |
| `github.com/ledongthuc/pdf` | `v0.0.0-20261209143936-5d80f2d4399e` | BSD-3-Clause | PDF text/content extraction with application-side output limits | [`licenses/ledongthuc-pdf-LICENSE.txt`](licenses/ledongthuc-pdf-LICENSE.txt) |

## Indirect dependencies

| Module | Version | License | Purpose | License copy |
|---|---:|---|---|---|
| `golang.org/x/text` | `v0.44.0` | BSD-3-Clause | Charset/encoding support required by `x/net` HTML charset decoding and PDF text | [`licenses/golang-x-text-LICENSE.txt`](licenses/golang-x-text-LICENSE.txt) |

`github.com/BurntSushi/toml` is Copyright (c) 2013 TOML authors.
`golang.org/x/net`, `golang.org/x/text` and `github.com/ledongthuc/pdf` carry
BSD-3-Clause notices; the complete upstream license texts are retained verbatim
in `licenses/`.

The Go standard
library is used under the Go project's BSD-style license and is not vendored in
this repository.

## Storage dependencies

Milestone 4 adds the following pinned modules. The license files below are
copied from the corresponding module versions. SQLite itself is public
domain. The upstream driver’s flattened notices include additional embedded
and optional components and their attribution.

| Module | Version | License | License copy |
|---|---|---|---|
| `modernc.org/sqlite` | v1.64.0 | BSD-3-Clause; SQLite public domain | [driver](licenses/modernc.org-sqlite-v1.64.0-LICENSE), [SQLite](licenses/modernc.org-sqlite-v1.64.0-LICENSE-SQLITE), [third-party notices](licenses/modernc.org-sqlite-v1.64.0-LICENSE-3RD-PARTY.md) |
| `modernc.org/libc` | v1.80.1 | BSD-3-Clause, inherited notices | [license](licenses/modernc.org-libc-v1.80.1-LICENSE), [notices](licenses/modernc.org-libc-v1.80.1-LICENSE-3RD-PARTY.md) |
| `modernc.org/mathutil` | v1.7.1 | BSD-3-Clause | [license](licenses/modernc.org-mathutil-v1.7.1-LICENSE) |
| `modernc.org/memory` | v1.12.1 | BSD-3-Clause, inherited notices | [license](licenses/modernc.org-memory-v1.12.1-LICENSE), [Go notice](licenses/modernc.org-memory-v1.12.1-LICENSE-GO), [mmap notice](licenses/modernc.org-memory-v1.12.1-LICENSE-MMAP-GO) |
| `github.com/dustin/go-humanize` | v1.1.0 | MIT | [license](licenses/github.com-dustin-go-humanize-v1.1.0-LICENSE) |
| `github.com/google/uuid` | v1.6.0 | BSD-3-Clause | [license](licenses/github.com-google-uuid-v1.6.0-LICENSE) |
| `github.com/mattn/go-isatty` | v0.0.24 | MIT | [license](licenses/github.com-mattn-go-isatty-v0.0.24-LICENSE) |
| `github.com/ncruces/go-strftime` | v1.1.0 | MIT | [license](licenses/github.com-ncruces-go-strftime-v1.1.0-LICENSE) |
| `github.com/remyoudompheng/bigfft` | v0.0.0-20230129092748-24d4a6f8daec | BSD-3-Clause | [license](licenses/github.com-remyoudompheng-bigfft-LICENSE) |
| `golang.org/x/sys` | v0.50.0 | BSD-3-Clause | [license](licenses/golang.org-x-sys-v0.50.0-LICENSE) |

The driver’s [optional sqlite-vec license](licenses/modernc.org-sqlite-v1.64.0-LICENSE-SQLITE_VEC)
is retained with its upstream notices. FeatherBrowser does not import the
vector extension. Build-only module graph entries are recorded in `go.sum`;
this table covers modules linked by the supported platform builds.

## Browsing dependencies

| Module | Version | License | License copy |
|---|---|---|---|
| `github.com/chromedp/chromedp` | v0.24.8 | MIT | [license](licenses/chromedp-v0.24.8-LICENSE) |
| `github.com/chromedp/cdproto` | v0.161.4 | MIT | [license](licenses/cdproto-v0.161.4-LICENSE) |
| `github.com/go-json-experiment/json` (indirect) | v0.0.0-20260213210345-44df1a37e875 | BSD-3-Clause | [license](licenses/go-json-experiment-20260213-LICENSE) |

Chromium and Google Chrome are separately installed optional executables.
Chromium includes BSD-licensed and other third-party components. Google
Chrome distributions have separate terms. FeatherBrowser does not bundle or
redistribute either browser.

## Crawling

Milestone 6 reuses the existing BSD-3-Clause `golang.org/x/net` dependency
for HTML tokenization and public-suffix domain boundaries. Robots and sitemap
handling use the Go standard library and project code. No dependencies were
added for crawling. Existing license copies and attribution remain applicable.

## Benchmark-only tokenizer

The optional `scripts/benchmark-token-counts.py` uses Python tiktoken
0.14.0 (MIT, [license](licenses/tiktoken-0.14.0-LICENSE)). It is not linked
into the Go product or required for normal operation. Its encoding data may
be downloaded and cached by tiktoken on first use. Production budgets remain
Unicode character counts.
