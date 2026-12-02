# FreeType-Go

A work-in-progress, pure Go port inspired by the **FreeType 2.13.2** font engine. The code is organized into lower-level packages for font parsing, glyph loading, rasterization, layout experiments, and related utilities.

[![Go Reference](https://pkg.go.dev/badge/github.com/dh-kam/freetype-go.svg)](https://pkg.go.dev/github.com/dh-kam/freetype-go)
[![License: FTL](https://img.shields.io/badge/License-FTL-blue.svg)](https://www.freetype.org/license.html)

## Status

- **CGO-free by design**: Implemented in pure Go with zero C FreeType build dependency by default.
- **Experimental API**: Import the subpackages you need. The root package currently provides documentation only so `go list .` and pkg.go.dev can discover the module.
- **Broad format & renderer coverage**: Includes TrueType (SFNT/VM), OpenType CFF/CFF2 (with Adobe `cf2` hinting and Private DICT `blend`/`vsindex`), Type 1 (including `cf2` hinting and Multiple Masters), WOFF/WOFF2, smooth/LCD/LCD-V and two-pass `ftraster.c`-compatible 1-bit monochrome rasterizers, a pure-Go COLR v0/v1 pixel renderer, bounded LRU glyph caching, and OpenType layout helpers.
- **Verified conformance progress**: Tested against C FreeType 2.14.2 using `tools/conformance` (including multi-font `corpus-compare`), reaching 0 diffs on measured TrueType (`default`/`target-lcd`/`target-mono`), CFF/CID-CFF, Type 1, smooth/LCD/LCD-V, and Liberation 1-bit mono benchmarks. Remaining gaps (such as `target-light` autohinting and broader corpus sweeps) are tracked transparently; this is not yet a universal drop-in replacement for FreeType.
- **Porting status is tracked by area**: See [Porting Status and Remaining Gaps](docs/porting-status.md) for verified benchmarks, parity criteria, and remaining gaps.
- **Interactive Web WASM Studio**: Try rendering directly in the browser with 30 preloaded open-source fonts (Noto Sans, Fira Code, Nerd Fonts, Font Awesome, etc.), category filtering, and XOR diff inspection.

## Quick Start

### Installation
```bash
go get github.com/dh-kam/freetype-go
```

### Basic Usage
```go
package main

import (
	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
	"github.com/dh-kam/freetype-go/helper"
	"github.com/dh-kam/freetype-go/raster"
	"github.com/dh-kam/freetype-go/sfnt"
	"os"
)

func main() {
	f, _ := os.Open("font.ttf") // TTF, OTF, TTC/OTC, WOFF, or WOFF2
	defer f.Close()

	// 1. Load Font
	fileStream, _ := core.NewFileStream(f)
	var stream api.Stream = fileStream
	stream, _ = helper.DecodeWOFFIfNeeded(stream)
	face, _ := sfnt.LoadFaceIndex(core.NewSystem(), stream, 0)

	// 2. Set Size and Load Glyph
	face.SetPixelSizes(64, 64)
	glyphIndex, _ := face.GetGlyphIndex('A')
	slot, _ := face.LoadGlyph(glyphIndex, api.LoadDefault)

	// 3. Render to Bitmap
	outline := slot.GetOutline()
	bitmap := core.NewBitmap(64, 64)
	rasterizer := raster.NewSmoothRasterizer()
	rasterizer.Render(outline, bitmap)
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
