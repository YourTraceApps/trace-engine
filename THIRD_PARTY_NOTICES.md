# Third-party notices

Trace Engine is licensed under the Apache License 2.0 (see `LICENSE`). It
is built from, ships with, or downloads the third-party software below.
Each keeps its own licence. `THIRD_PARTY_LICENSES.txt` has the full texts of
everything inside the programs, and comes with every download
(`scripts/licences.sh` writes it).

## Go modules linked into the programs

| Module | Version | Licence |
|---|---|---|
| fyne.io/systray | v1.12.2 | Apache-2.0 |
| github.com/cenkalti/backoff | v2.2.1 | MIT |
| github.com/dustin/go-humanize | v1.1.0 | MIT |
| github.com/godbus/dbus/v5 | v5.1.0 | BSD-2-Clause |
| github.com/google/uuid | v1.6.0 | BSD-3-Clause |
| github.com/grandcat/zeroconf | v1.0.0 | MIT |
| github.com/jezek/xgb | v1.3.1 | BSD-3-Clause |
| github.com/klauspost/compress | v1.20.5 | BSD-3-Clause, with parts under Apache-2.0 and MIT |
| github.com/mattn/go-isatty | v0.0.24 | MIT |
| github.com/miekg/dns | v1.1.74 | BSD-3-Clause |
| github.com/ncruces/go-strftime | v1.1.0 | MIT |
| github.com/remyoudompheng/bigfft | 24d4a6f8daec | BSD-3-Clause |
| github.com/tetratelabs/wazero | v1.12.0 | Apache-2.0 |
| github.com/tidwall/gjson | v1.18.0 | MIT |
| github.com/tidwall/match | v1.1.1 | MIT |
| github.com/tidwall/pretty | v1.2.0 | MIT |
| github.com/tidwall/sjson | v1.2.5 | MIT |
| github.com/webview/webview_go (Windows and Linux app) | 6173450d4dd6 | MIT; includes Microsoft WebView2 headers, BSD-3-Clause |
| golang.org/x/net | v0.64.0 | BSD-3-Clause |
| golang.org/x/sys | v0.51.0 | BSD-3-Clause |
| modernc.org/libc | v1.80.1 | BSD-3-Clause |
| modernc.org/mathutil | v1.7.1 | BSD-3-Clause |
| modernc.org/memory | v1.12.1 | BSD-3-Clause |
| modernc.org/sqlite | v1.62.0 | BSD-3-Clause (SQLite itself is in the public domain) |
| rsc.io/qr | v0.2.0 | BSD-3-Clause |

The Go standard library and runtime (BSD-3-Clause, The Go Authors) are
linked into every program.

## In the Mac app

| Software | Version | Licence |
|---|---|---|
| Sparkle (automatic updates) | 2.10.1 | MIT, with bundled parts under their own permissive licences (see Sparkle's `LICENSE`) |
| Archivo (font, `app/Sources/TraceEngineUI/Fonts`) | variable, Latin subset | SIL Open Font License 1.1 |
| Newsreader (font, same folder) | variable, Latin subset | SIL Open Font License 1.1 |

## Shipped beside the programs

| Software | Version | Licence |
|---|---|---|
| llama.cpp (`llama-server`, `ggml-rpc-server` and their libraries, for running one model on several computers) | the release pinned in `packaging/llamacpp.sums` | MIT; text in `packaging/llamacpp-LICENSE`, shipped as `llama/LICENSE` |
| MinGW-w64 runtime (statically linked into the Windows app) | as in the build image, `packaging/desktop-build` | Zlib-style and public-domain parts, with the GCC runtime under GPL-3.0 with the GCC Runtime Library Exception |

## Downloaded when the person asks

Trace Engine does not contain these. It downloads them from their
publishers when the person chooses to.

| Software | Version | Licence |
|---|---|---|
| Ollama (the model runtime Trace Engine can install for itself) | v0.40.18 | MIT |
| NVIDIA CUDA runtime libraries (Windows, for combining on NVIDIA cards) | as published with the pinned llama.cpp release | NVIDIA's own licence for redistributable CUDA libraries |
| Models | as chosen | each model's own licence, shown by its publisher |

## Magnitude

Downloaded, unchanged, when a person sets up bigger models; not part of the
installer. Copyright 2026 Magnitude AI Inc. Licensed under the Apache License,
Version 2.0 (`magnitude-LICENSE`, also in the downloaded copy).
Source: https://github.com/magnitudedev/magnitude
