# FreeType-Go

A work-in-progress, pure Go port inspired by the **FreeType 2.13.2** font engine. The code is organized into lower-level packages for font parsing, glyph loading, rasterization, layout experiments, and related utilities.

[![Go Reference](https://pkg.go.dev/badge/github.com/dh-kam/freetype-go.svg)](https://pkg.go.dev/github.com/dh-kam/freetype-go)
[![License: FTL](https://img.shields.io/badge/License-FTL-blue.svg)](https://www.freetype.org/license.html)

## Status

- **CGO-free by design**: Implemented in pure Go with zero C FreeType build dependency by default.
- **SDK Config + Factory**: The root package (`github.com/dh-kam/freetype-go`) provides a `Config`-driven `Factory` SDK (`freetype.New(cfg)`, `freetype.NewFreeType()`, `freetype.NewCanvas2D()`, `freetype.DefaultFactory()`, plus `api.Canvas2DMacOSConfig()`) with zero runtime environment-variable switches in the font engine and configurable `SubpixelPhases`, `Gamma`, `StemDarkening`, `Cache`, and driver flags (`EnableSFNT`, `EnableType1`, `EnableBitmap`, `AutoDecodeWOFF`).
- **Canvas2D / Skia parity profile**: `api.Canvas2DConfig()` wires Skia's `SkMaskGamma` LUT (`gamma=1.2`, `contrast=0.2`), 1/4-px `SnapY` `SkiaSuperScanRasterizer`, `FT_LOAD_TARGET_LIGHT` vertical auto-hinting (`LightHinter` for Latin/CJK), and Skia SrcOver blending, alongside macOS CoreGraphics edge calibration (`api.Canvas2DMacOSConfig()`) and live headless Chrome verification via `scripts/verify-canvas2d-parity.mjs`.
- **Broad format, layout & renderer coverage**: Includes TrueType (SFNT/VM), OpenType CFF/CFF2 (Adobe `cf2` hinting and Private DICT `blend`/`vsindex`), Type 1 (`cf2` hinting, Multiple Masters, and AFM/PFM companion metrics), standalone bitmap fonts (BDF, PCF, and Windows FNT v2.0/v3.0), WOFF/WOFF2 containers, OpenType GSUB/GPOS/GDEF with UAX #9 BiDi/RTL shaping and Arabic joining, smooth/LCD/LCD-V and two-pass `ftraster.c`-compatible 1-bit monochrome rasterizers, a pure-Go COLR v0/v1 pixel renderer, and bounded thread-safe LRU glyph caching.
- **Security & adversarial hardening**: Hardened against malformed/adversarial inputs across parsers, bytecode/charstring VMs, variable font tables (`fvar`/`gvar`/`cvar`/`HVAR`/`VVAR`/`MVAR`), OpenType layout, COLR v0/v1, embedded bitmaps (`sbix`/`CBLC`/`CBDT`), rasterizers, autohinter, WASM runtime, HTTP static server, and non-blocking Unix file loading, backed by per-package adversarial tests, fuzz smoke tests, `-race`, and 32-bit (`GOARCH=386`) CI gates.
- **Verified conformance progress**: Tested against C FreeType 2.14.2 using `tools/conformance` (including multi-font `corpus-compare`), reaching 0 diffs on measured TrueType (`default`/`target-lcd`/`target-mono`), CFF/CID-CFF, Type 1, smooth/LCD/LCD-V, and Liberation 1-bit mono benchmarks, plus `target-light` parity across the 30-font WASM corpus. Remaining gaps (such as broader multi-family corpus sweeps and bitmap/COLR reference parity) are tracked transparently in [Porting Status and Remaining Gaps](docs/porting-status.md); this is not yet a universal drop-in replacement for FreeType.
- **Interactive Web WASM Studio**: Try rendering directly in the browser with 30 preloaded open-source fonts (Noto Sans, Fira Code, Nerd Fonts, Font Awesome, etc.), RTL/BiDi fallback fonts, edge calibration, category filtering, and byte/bit XOR diff inspection.

## Quick Start

### Installation
```bash
go get github.com/dh-kam/freetype-go
```

### Basic Usage (SDK + Config + Factory)
```go
package main

import (
	freetype "github.com/dh-kam/freetype-go"
	"github.com/dh-kam/freetype-go/api"
)

func main() {
	// 1. Resolve an Engine from the SDK Factory (FreeType or Canvas2D profile)
	engine, _ := freetype.New(api.FreeTypeConfig()) // or freetype.NewCanvas2D()

	// 2. Load Font (auto-decodes WOFF/WOFF2 and dispatches SFNT, Type 1, or BDF/PCF/FNT)
	face, _ := engine.LoadFaceFromFile("font.ttf")

	// 3. Set Size and Render Glyph
	face.SetPixelSizes(64, 64)
	glyphIndex, _ := face.GetGlyphIndex('A')
	slot, _ := face.LoadGlyph(glyphIndex, api.LoadDefault|api.LoadRender)
	_ = slot.GetBitmap()
}
```

## Documentation
- [Full Feature List](docs/features.md)
- [Porting Status and Remaining Gaps](docs/porting-status.md)
- [Architecture Guide](docs/architecture.md)
- [Conformance Workflow](docs/conformance.md)
- [Performance Benchmarks & Glyph Cache](docs/performance-cache-plan.md)
- [CLI ASCII Renderer](cmd/ftgo)
- [Web Demo (WASM — 30 Preloaded Open-Source Fonts)](https://dh-kam.github.io/freetype-go/)

## Licensing
This project is released under the **FreeType License (FTL)** to maintain compatibility and respect for the original project. See [LICENSE](LICENSE) for details.

---
*Maintained by dh-kam and the Gemini CLI Panel.*
