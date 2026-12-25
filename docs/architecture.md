# Architecture

FreeType-Go is a pure-Go (CGO-free by default) font engine organized around a
typed top-level SDK facade backed by focused, acyclic domain packages.

## High-Level Layers

```text
Root SDK Facade (package freetype: sdk.go, factory.go)
  │  api.Config · Factory · Engine · Built-in profiles (FreeType / Canvas2D / Canvas2DMacOS)
  ▼
Core Contracts & Runtime (api, core)
  │  FreetypeSystem (atomic renderer/decoder generations) · Library (driver registry)
  │  Stream · Outline · Bitmap · Load/Render flags · FT_Err codes
  ▼
Container & Format Drivers
  ├── helper  : WOFF / WOFF2 (Brotli) container auto-decoding & stream compression
  ├── sfnt    : TrueType/OpenType/TTC/OTC face & glyph orchestration
  │     ├─ loader.go          (Driver, Face lifecycle, metrics, Shape entrypoint)
  │     ├─ vm_scale.go        (TrueType VM setup, CVT/prep, scaling, MVAR sync)
  │     ├─ glyph_load.go      (LoadGlyph, simple/composite parsing, CFF/bitmap load)
  │     ├─ autofit_metrics.go (Per-script blue zones & standard stem widths)
  │     ├─ tables.go / tables_cmap.go / tables_base_jstf.go / tables_image.go
  │     ├─ glyph_cache.go     (Generation-keyed bounded per-face LRU cache)
  │     ├─ color_render.go    (SFNT COLR/CPAL pixel render bridge)
  │     └─ shape_rtl.go       (UAX #9 BiDi/RTL shaping & fallback chain)
  ├── type1   : Standalone PostScript Type 1 (PFA/PFB, eexec, SEAC, MM, AFM/PFM)
  └── bitmap  : Standalone bitmap fonts (BDF, PCF, Windows FNT) via api.Driver/api.Face
  ▼
Outline, Hinting, Layout & Rasterization Engines
  ├── truetype : TrueType v40 bytecode VM (interpreter.go, vm_helpers.go, ops.go)
  ├── cff      : OpenType CFF / CFF2 parser & Type 2 charstring interpreter
  ├── autofit  : Auto-hinting (light_hinter.go, light_latin.go, light_cjk.go, cff_hinter.go)
  ├── var      : OpenType variable font deltas (fvar, avar, gvar, cvar, HVAR, VVAR, MVAR)
  ├── layout   : OpenType GSUB/GPOS/GDEF shaping, UAX #9 BiDi, Arabic joining
  ├── color    : Pure-Go COLR v0/v1 + CPAL pixel renderer (Paint formats 1–32)
  ├── raster   : Polymorphic api.GlyphRenderer (renderer.go)
  │     ├─ raster.go          (Smooth analytic, LCD, LCD-V rasterizers)
  │     ├─ mono.go            (ftraster.c-compatible 2-pass 1-bit monochrome scan converter)
  │     ├─ skia_gamma.go      (Skia SkMaskGamma LUT & alpha blending helpers)
  │     ├─ skia_edges.go      (SkiaSuperScanRasterizer & SkAnalyticEdge curve stepper)
  │     ├─ skia_aaa.go        (SkScan_AAAPath trapezoid/convex blitters)
  │     └─ embolden.go        (Subpixel stem darkening / outline emboldening)
  ├── stroke   : Vector outline stroker
  ├── math     : 16.16 / 26.6 fixed-point arithmetic (MulFix, DivFix, trig)
  └── cache    : Optional standalone FTC_Manager-style face/size/glyph LRU helper
```

## Tooling & Apps

- `cmd/ftgo`: Command-line ASCII glyph renderer supporting FreeType and Canvas2D profiles.
- `tools/conformance`: JSON dump/compare/batch/corpus-compare harness (CGO-free by default; optional `-tags freetype_conformance` C FreeType reference comparison).
- `harness`: Optional CGo fixed-point math parity tests (`-tags freetype_harness`).
- `wasm`: Interactive browser WASM Studio with 30 preloaded open-source fonts, RTL fallbacks, and live Canvas2D XOR diff inspection.

## Data Flow

1. **Configuration & Factory**: Callers build an `api.Config` (using presets such as `api.FreeTypeConfig()`, `api.Canvas2DConfig()`, `api.Canvas2DMacOSConfig()`, or functional `With*` options) and instantiate an `Engine` via `freetype.New(cfg)` or a custom `Factory`.
2. **Engine Wiring**: `sdk.go` constructs a `core.System` with the configured rasterizer, hinter, and polymorphic `api.GlyphRenderer` (`FreeTypeRenderer` or `Canvas2DRenderer` with configurable subpixel phases, gamma LUT, and stem darkening), plus a `core.Library` populated with enabled drivers (`sfnt`, `type1`, `bitmap`).
3. **Stream & Container Loading**: `Engine.LoadFace*` optionally unwraps WOFF/WOFF2 streams via `helper.DecodeWOFFIfNeeded` and dispatches to the first matching `api.Driver`.
4. **Glyph Loading, Hinting & Caching**:
   - `sfnt.Face.LoadGlyph` checks its generation-keyed bounded LRU cache (`sfnt/glyph_cache.go`) before parsing `glyf`/CFF outlines, applying variations (`var`), running native bytecode (`truetype`) or polymorphic renderer hinting (`autofit`), and rasterizing through `api.GlyphRenderer`.
   - Callers managing multiple faces/sizes externally can optionally layer `cache.Manager` (`package cache`) on top of any `api.Face` implementation.
5. **Text Shaping**: `sfnt.Face.Shape` / `ShapeDetailed` / `ShapeWithOptions` run UAX #9 BiDi itemization, mirroring, Arabic joining, and OpenType `GSUB`/`GPOS` lookups (`layout`), with optional multi-face fallback chains (`ShapeWithFallback`).
