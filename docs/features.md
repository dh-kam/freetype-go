# FreeType-Go Features

This page summarizes implemented areas in the current repository. It is not a
statement of full FreeType compatibility or stable API coverage.
Use [Porting Status and Remaining Gaps](porting-status.md) for the current
parity tracking criteria, narrow next tracking items, and known incomplete
areas.

## Implemented Areas

### 1. Font Formats
- **TrueType (.ttf)**: SFNT directory parsing, common table parsing, glyph
  loading, cmap/hmtx support, and TrueType VM hinting (0 diffs across 10,080
  real Liberation glyph loads for `default`, `target-lcd`, `target-mono`,
  composites, and non-square sizes), plus size/CVT/prep/cvar and rollback
  regression coverage.
- **OpenType/CFF (.otf)**: CFF1 and CFF2 parsing and charstring evaluation
  (0 diffs on `ascii-outline-request` across 4 real OTF/CID-CFF fonts and 100%
  `no-hinting` across 1,188 glyph loads), Adobe `cf2` 16.16 hinting, CFF2
  Private DICT `blend`/`vsindex`, and DICT/charstring operand-stack guards.
- **Type 1 (.pfa/.pfb)**: PFA/PFB parsing, eexec decoding, `.notdef` index 0
  ordering, Standard/ISOLatin1/Expert encodings and AGL Unicode mapping,
  charstring outlines/metrics/Subrs/flex/SEAC/extended `OtherSubrs`, Adobe
  `cf2` blue-zone/hstem hinting (0 diffs across 12 real system `.pfb` fonts in
  both `no-hinting` and `default` hinted modes), Multiple Masters
  (`type1/mm.go`), and AFM/PFM companion metrics (explicit attachment plus
  path-based discovery for `FontPathStream`/`core.FileStream`).
- **TrueType/OpenType collections (.ttc/.otc)**: The SFNT loader opens the
  first face by default or any requested face via `sfnt.LoadFaceIndex`.
- **WOFF/WOFF2 containers**: WOFF and WOFF2 decoding to SFNT/TTC, including
  transformed `glyf`/`loca`, transformed `hmtx`, collection directory
  reconstruction, real TTF/OTF/TTC roundtrip tests, and malformed-stream
  rejection guards.
- **Bitmap Fonts**: Standalone BDF, PCF (with `PCF_BDF_ENCODINGS`), and Windows
  FNT v2.0/v3.0 (including 148-byte v3 headers and column-major pixel bit
  unpacking) exposed through `bitmap.NewLoader` (`api.Driver`/`api.Face`,
  enabled via `api.DriversConfig.EnableBitmap`), plus PPEM-aware `sbix`,
  `CBLC`/`CBDT`, and `EBLC`/`EBDT` embedded bitmap strike selection and payload
  extraction.
- **Color Fonts**: Full pure-Go COLR v0 & v1 pixel renderer
  (`color/renderer.go`, `sfnt/color_render.go`) supporting Paint formats 1–32
  (solid, linear/radial/sweep gradients, transforms, `ClipBox`, all 28
  Porter-Duff & W3C blend modes, and cycle/depth/size guards), plus `CPAL` and
  `sbix` helpers.

### 2. Rendering Engine
- **Fixed-point Math**: Go implementations for 26.6 and 16.16 fixed-point
  operations (`DivFix`, `MulFix`, etc.) with C FreeType parity tests.
- **Smooth Rasterizer**: Anti-aliased outline rasterization into `api.Bitmap`
  destinations (0 diffs on `render-normal` and `render-light` conformance
  slices).
- **Monochrome (1-bit) Rasterizer**: Two-pass `ftraster.c`-compatible B&W scan
  converter (`raster/mono.go`) with 12-bit HP / 6-bit LP precision, `SMART`
  dropout control, Pass 2 exact-center spans, and `FT_OUTLINE_SINGLE_PASS`
  support (574/574 bit-exact on Liberation `{16, 24}` ppem).
- **LCD / LCD-V Subpixel Rendering**: Horizontal (`MODE_LCD`) and vertical
  (`MODE_LCD_V`) subpixel rendering with exact FreeType FIR filter quantization
  (0 diffs on `render-lcd` and `render-lcd-v` slices).
- **Canvas2D / Skia Analytic Renderer**: Skia-compatible `SkiaSuperScanRasterizer`
  (`raster/skia_edges.go`, `raster/skia_aaa.go`), `SkMaskGamma` LUT
  (`raster/skia_gamma.go`), configurable horizontal subpixel phases
  (`api.HintingConfig.SubpixelPhases`), and optional subpixel stem darkening
  (`api.Canvas2DMacOSConfig()`).
- **Outline Stroker**: Vector path stroking support.

### 3. Typography & Layout
- **TrueType VM & Autohinter**: TrueType bytecode VM (`default`, `target-lcd`,
  `target-mono`) plus vertical-only `LightHinter` (`autofit/light_hinter.go`,
  `light_latin.go`, `light_cjk.go`) and Adobe CFF `cf2` hinter
  (`autofit/cff_hinter.go`).
- **Variation Engine**: OpenType variable font tables including `fvar`, `avar`,
  `gvar`, `cvar`, `HVAR`, `VVAR`, `MVAR`, and CFF2 Private DICT `blend`/`vsindex`.
- **OpenType Layout & BiDi/RTL**: GSUB/GPOS/GDEF parsing and shaping helpers,
  full UAX #9 BiDi itemization and mirroring (`layout/bidi.go`), Arabic joining
  (`layout/arabic.go`), Hebrew mark reordering, and multi-face fallback chains
  (`sfnt/shape_rtl.go`).

### 4. System Utilities & Tooling
- **Bounded LRU Glyph Cache**: Thread-safe per-face/shareable LRU glyph cache
  in `sfnt/glyph_cache.go` (`DefaultGlyphCacheCapacity = 256`) with
  size/variation/decoder generation invalidation and deep-copy isolation
  (**2.82x** simple / **10.63x** composite speedup in
  `BenchmarkLoadGlyphSynthetic`), alongside generic LRU helpers in `cache/`.
- **Stream I/O & Error Mapping**: File/memory `api.Stream` abstractions and
  FreeType-compatible numeric error codes.
- **Conformance Harness & Web WASM Studio**: CGO-free Go conformance dumps,
  multi-font `corpus-compare`, optional `-tags freetype_conformance` C FreeType
  comparison, and a browser WASM playground preloaded with 30 popular
  open-source fonts (Noto Sans, Fira Code, Nerd Fonts, Font Awesome, etc.),
  category filtering, and XOR diff inspection.
