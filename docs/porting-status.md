# Porting Status and Remaining Gaps

This document tracks the current FreeType-Go port at an area level. It is a
working status page, not a compatibility promise. Do not read any row here as
claiming full FreeType replacement status unless its parity criteria are also
met.

## How to Read the Status

The project does not assign a single global completion percentage. A percentage
would be misleading until the corpus and pixel/reference gates are stable.
Instead, each area is tracked with these states:

- **Implemented**: Code exists and has package-level tests or harness coverage.
- **Comparable**: The conformance harness can compare this area against a C
  FreeType reference dump.
- **Expected gap**: Differences are known and should be annotated in request
  files with `expected_gaps` until they are fixed.
- **Not yet a parity claim**: The implementation may be useful, but it is not
  validated against enough FreeType behavior or real fonts to call complete.

An area should move toward "complete" only when synthetic tests, real-font
corpus runs, and FreeType reference comparisons all agree for the documented
scope.

## Current Area Status

| Area | Current status | Why it is not complete yet |
| --- | --- | --- |
| SFNT/OpenType shell | Implemented for directory parsing, common tables, collections, glyph lookup, glyph loading, and selected image/color/variation tables. | Needs broader real-font corpus coverage and more table edge cases before this can be treated as FreeType-compatible coverage. |
| TrueType outlines | Implemented and comparable for outline geometry, metrics, charmap lookups, load flags, and size/CVT/prep behavior; 0 diffs across 10,080 real Liberation glyph loads (`default`, `target-lcd`, `target-mono`, all outline tags, non-square `17x19`/`19x17`, composites) and converged `target-light` autohinting (`autofit/light_hinter.go`, `light_latin.go`, `light_cjk.go`). | Broader multi-family real-font corpus coverage and malformed-font edge cases remain ongoing before claiming universal drop-in FreeType equivalence. |
| TrueType hinting VM & light autohinter | Implemented with 0 diffs across 10,080 real Liberation glyph loads (`default`, `target-lcd`, `target-mono`, composites, non-square ppem), plus focused regression coverage for prep execution, CVT scaling/mutation, cvar-before-scaling, size-reset, MIRP CVT[-1], SDPVTL fallback, negative SLOOP, DELTAP invalid-point guards, loop preflight, and glyph-program rollback. Vertical-only `LightHinter` (`aflatin`/`afcjk` blue zones, stem widths, `FT_LOAD_TARGET_LIGHT`) achieved Chrome 156 Canvas2D and C FreeType `target-light` parity across the 30-font WASM corpus. | Broader multi-family real-font VM and autohinting sweeps across uncommon scripts, opcodes, and twilight/error-path edge cases still need sustained differential testing. |
| Smooth/mono/LCD/Canvas2D raster output | Implemented and comparable across all modes: 0 diffs on `render-normal`, `render-light`, `render-lcd`, and `render-lcd-v` (exact FreeType FIR quantization) on measured conformance slices; two-pass `ftraster.c`-compatible 1-bit mono scan converter (`raster/mono.go`) achieving 574/574 (100%) bit-exact on Liberation `{16, 24}` ppem and 5,329/5,341 (99.78%) across 8 TTF/OTF fonts × 7 sizes; Skia AAA `SkiaSuperScanRasterizer` (`raster/skia_edges.go`, `raster/skia_aaa.go`) + `SkMaskGamma` LUT (`raster/skia_gamma.go`) + stem darkening (`Canvas2DMacOSConfig`) + configurable `SubpixelPhases` achieving 30/30 font Canvas2D parity against Linux Chrome 156. | Remaining sub-1% mono cubic/9ppem edge cases and broader corpus bitmap-hash verification across additional font families and embedded/LCD combinations remain under measurement. |
| Bitmap fonts and embedded bitmaps | Standalone BDF, PCF (including `PCF_BDF_ENCODINGS`), and Windows FNT v2.0/v3.0 (including 148-byte v3 extended headers and column-major pixel bit unpacking) exposed via `bitmap.NewLoader` (`api.Driver`/`api.Face`) and wired into the SDK via `api.DriversConfig.EnableBitmap`, alongside PPEM-aware `sbix`, `CBLC`/`CBDT`, and `EBLC`/`EBDT` strike selection and payload extraction. | Bitmap bit parity against FreeType is still an expected gap; placement, pixel modes, composite embedded bitmap formats, and packed buffer layout need reference comparisons across real bitmap fonts. |
| CFF/CFF2 | Implemented and comparable: 0 diffs on `ascii-outline-request` across 4 real OTF/CID-CFF fonts (`NimbusSans`, `URWGothic`, `NimbusRoman`, `NotoSansCJK`), 100% `no-hinting` parity across 1,188 glyph loads, Adobe `cf2` 16.16 hinting, CFF2 Private DICT `blend`/`vsindex`, CFF1 raw Type1C metadata, DICT/charstring stack bounds, top-level `endchar`/subroutine-return checks, CFF2 EOF closure, and deprecated `dotsection` handling. | Broader real CFF2 variable font corpus coverage (multi-axis non-default instances) and hinted/render differential sweeps across additional CFF/CID-CFF families remain open. |
| Type 1 | Implemented and comparable: 0 diffs across 12 real system `.pfb` fonts on `type1-segments-request` and `ascii-outline-request` (both `no-hinting` and `default` hinted), `.notdef` index 0 ordering, Adobe `cf2` blue-zone/hstem hinting, extended `OtherSubrs`, Multiple Masters (`type1/mm.go`), AGL Unicode mapping, PFB/PFA/eexec parsing, Standard/ISOLatin1/Expert encodings, SEAC composition, AFM/PFM companion metrics (explicit and `FontPathStream`/`core.FileStream` path-based discovery), and native segment dump/comparison. | Path-based companion auto-attachment still requires streams exposing `Type1FontPath()` (plain `api.Stream` values require explicit attachment), and broader Multiple Masters / obscure PostScript font corpus testing remains open. |
| WOFF/WOFF2 | WOFF and WOFF2 streams decode into SFNT/TTC, including transformed `glyf`/`loca`, transformed `hmtx`, and collection directory reconstruction; fixed `woff2KnownTags` (`fdsc`/`hsty`), `sfntSearchParams` overflow/underflow, and truncated custom-tag `ReadFull` bugs, with real TTF/OTF/TTC roundtrip tests alongside synthetic malformed-input rejection coverage. | Broader real-world WOFF2 collection corpus coverage and FreeType comparison across decoded faces remain open. |
| Color fonts | Full pure-Go COLR v0 & v1 pixel renderer (`color/renderer.go`, `sfnt/color_render.go`) covering Paint formats 1–32 (solid, linear/radial/sweep gradients, 2D transforms, ClipBox, all 28 Porter-Duff & W3C composite/blend modes, cycle/depth/canvas-size guards), alongside CPAL and `sbix` helpers. | Needs real-world COLR v1 emoji/icon font pixel comparisons against C FreeType/Skia/Cairo reference outputs and variable-palette (`CPAL`/variation delta) corpus sweeps before claiming full rendering parity. |
| Variations | Selected variation tables such as `fvar`, `gvar`, `cvar`, and CFF2 Private DICT `blend`/`vsindex` are supported. | Needs more multi-axis real-font corpus coverage and FreeType comparisons for outlines, metrics, CFF2 blends, and interaction with hinting/render modes. |
| Layout | GSUB/GPOS/GDEF parsing and application helpers, full UAX #9 BiDi/RTL itemization & mirroring (`layout/bidi.go`), Arabic joining (`layout/arabic.go`), Hebrew mark reordering, and multi-face fallback shaping (`sfnt/shape_rtl.go`). | FreeType itself is not a full shaping engine, so completion must be scoped carefully. Complex Indic/SEA shaping remains out of scope; layout support is tracked as helper coverage rather than FreeType rendering parity. |
| Glyph cache | Bounded, thread-safe LRU glyph cache integrated into `sfnt/glyph_cache.go` (`DefaultGlyphCacheCapacity = 256`), keyed by face/size/decoder generation, glyph index, load flags, render profile, and subpixel offset with deep-copy isolation (**2.82x** simple / **10.63x** composite speedup in `BenchmarkLoadGlyphSynthetic`); optional external multi-face `FTC_Manager`-style LRU in `cache/`. | Optional raw `glyf` parse cache (per-face, size-independent) and broader multi-driver cache integration remain future work. |
| API facade & SDK | Root SDK (`sdk.go`, `factory.go`) with `api.Config`, thread-safe `Factory`, `Engine` (`FreeTypeConfig`, `Canvas2DConfig`, `Canvas2DMacOSConfig`), wired `SubpixelPhases` and `EnableBitmap`/`EnableSFNT`/`EnableType1` driver controls, FreeType-like load flags, render modes, errors, glyph slot metrics, optional glyph-name lookup, bitmap, and image plumbing. | Drivers may expose only subsets. API compatibility should be judged by documented behavior and conformance data, not by matching names alone. |
| Conformance harness | Go dumps, optional C FreeType dumps, batch runs, multi-font `corpus-compare` command (CGO-free default preserved), smoke discovery, render metadata, glyph names, bitmap hashes, Type 1 native segment comparison, and `expected_gaps` policy are present. | Coverage is only as strong as the request corpus and licensed fixture fonts used with it; scheduled CI against C FreeType remains an expansion item. |
| Web WASM Studio | Interactive browser playground (`wasm/`) with 30 preloaded open-source fonts (Noto Sans, Fira Code, Nerd Fonts, Font Awesome, etc.), category filtering, and browser XOR diff inspection. | Demo/diagnostic tool; not a conformance gate. |

## Recent Work Reflected Here

Recent conformance-driven waves closed major parity gaps against C FreeType 2.14.2 across TrueType, CFF/CFF2, Type 1, rasterization, COLR rendering, WOFF2, caching, and tooling. These verified milestones narrow the remaining gaps substantially, while still adhering to the rule that broad parity claims require sustained multi-family corpus coverage:

- **TrueType VM & Size Model**: Reached **0 diffs across 10,080 real Liberation glyph loads** covering `default`, `target-lcd`, and `target-mono`, all outline tags, non-square sizes (`17x19`/`19x17`), and composites. The remaining TrueType hinting delta is narrowed specifically to `target-light` autohinting (`autofit`).
- **Smooth, LCD, LCD-V, and Monochrome Raster Output**: Reached **0 diffs** on `render-normal`, `render-light`, `render-lcd`, and `render-lcd-v` (exact FreeType FIR quantization) and fixed `TestParityDivFix`. Added a two-pass `ftraster.c`-compatible 1-bit monochrome scan converter (`raster/mono.go`) with 12-bit high-precision (`precision_bits=12`) and 6-bit low-precision modes, FreeType's `SMART(p, q)` dropout rounding, two-loop span-before-dropout sweeps, Pass 2 exact-center `Horizontal_Sweep_Span` handling (`FT_OUTLINE_SINGLE_PASS`), symmetric leaf `Bezier_Up` ceiling interpolation, and arithmetic-shift `Split_Cubic` — achieving **574 / 574 (100.00%)** bit-exact parity on the Liberation `{16, 24}` ppem mono benchmark (and **5,329 / 5,341 = 99.78%** across 6 Liberation TTFs + 2 cubic OTFs × 7 sizes `{9, 12, 16, 20, 24, 32, 48}`).
- **CFF & CFF2**: Reached **0 diffs** on `ascii-outline-request` across 4 real OTF/CID-CFF fonts (`NimbusSans`, `URWGothic`, `NimbusRoman`, `NotoSansCJK`), **100% `no-hinting` parity across 1,188 glyph loads**, Adobe `cf2` 16.16 hinting, and CFF2 Private DICT `blend`/`vsindex` support.
- **Type 1**: Reached **0 diffs across 12 real system `.pfb` fonts** on both `type1-segments-request` and `ascii-outline-request` (`no-hinting` and `default` hinted), adding `.notdef` index 0 ordering, Adobe `cf2` blue-zone/hstem hinting, extended `OtherSubrs`, Multiple Masters (`type1/mm.go`), and AGL Unicode mapping.
- **Color Fonts (COLR v0/v1)**: Implemented a pure-Go COLR v0 & v1 pixel renderer (`color/renderer.go`, `sfnt/color_render.go`) covering Paint formats 1–32 (solid, linear/radial/sweep gradients, transforms, `ClipBox`, all 28 Porter-Duff & W3C composite/blend modes, plus cycle, depth, and canvas-size guards).
- **WOFF/WOFF2**: Fixed three specification/robustness bugs (`woff2KnownTags` `fdsc`/`hsty`, `sfntSearchParams` overflow/underflow, and truncated custom-tag `ReadFull` handling) and added real TTF/OTF/TTC roundtrip tests.
- **Glyph Cache**: Integrated a bounded, thread-safe LRU glyph cache in `sfnt/glyph_cache.go` with generation-based invalidation and deep-copy isolation, achieving **2.82x** speedup on simple glyphs and **10.63x** speedup on composites in `BenchmarkLoadGlyphSynthetic`.
- **Conformance Harness & Web WASM Studio**: Added the `corpus-compare` multi-font comparison command in `tools/conformance` (preserving the CGO-free default build) and preloaded 30 popular open-source fonts (Noto Sans, Fira Code, Nerd Fonts, Font Awesome, etc.) in the Web WASM Studio with category filtering and browser XOR diff.
- **Earlier Regression Hardening**: Retained focused package coverage for Type 1 companion metrics (`SetAFM`/`SetPFM`/`FontPathStream`/`core.FileStream`), charstring stack/terminator/flex guards, CFF `dotsection`, WOFF2 transformed `glyf`/`loca`/`hmtx` & collection edge cases, PPEM-aware `sbix`/`CBLC`/`EBLC` strike selection, and TrueType VM rollback/preflight guards.

These milestones make the remaining work narrow and concrete. They still do not justify claiming universal drop-in FreeType parity across arbitrary untested fonts.

## Type 1 Status

Type 1 support now passes differential testing against C FreeType across 12 real
system `.pfb` fonts (`0 diffs` on both `type1-segments-request` and
`ascii-outline-request` in both `no-hinting` and `default` hinted modes).

Implemented and verified:

- PFB and PFA container/input handling, eexec decryption, and top-level/private
  dictionary parsing with `.notdef` index 0 ordering.
- StandardEncoding, ISOLatin1Encoding, ExpertEncoding, custom encoding
  overrides, and Adobe Glyph List (AGL) Unicode mapping.
- Standalone AFM/PFM companion metric parsers, explicit attachment
  (`SetAFM`/`SetPFM`/`SetCompanionMetrics`/`SetCompanionMetricsFiles`),
  same-stem adjacent discovery (`SetCompanionMetricsForFont`), optional
  `LoadFace` auto-attachment for `FontPathStream` (including
  `core.FileStream.Type1FontPath()`), and AFM KPX kerning in `Shape`.
- Charstring outline construction, native cubic path segment inspection and
  conformance comparison, SEAC composite glyph composition, Subrs, flex,
  extended `OtherSubrs`, and bounded stack/terminator/queue guards.
- Adobe `cf2` blue-zone and hstem hinting matching C FreeType on tested `.pfb`
  corpora.
- Multiple Masters Type 1 support (`type1/mm.go`).
- Public `api.Face` loader integration and Go conformance smoke coverage.

Still narrow or open:

- Automatic discovery/loading of `.afm` and `.pfm` companion files for plain
  public `api.Stream` values that do not expose `Type1FontPath()`.
- Broader Multiple Masters and obscure legacy PostScript font differential
  corpus testing beyond the current 12-font `.pfb` suite.

## Minimum Criteria Before Claiming Completion

Do not describe the port, or a major rendering/font area, as complete until all
applicable criteria are true:

- The area has package tests for normal cases, boundary cases, and malformed
  inputs that the parser or renderer is expected to reject.
- The conformance corpus includes licensed real fonts, not only synthetic
  fixtures or locally discovered fonts.
- The same corpus can be dumped with the Go engine and with C FreeType, then
  compared with zero unexpected differences for the scoped fields.
- Any remaining expected gaps are narrow, documented, and intentionally outside
  the claimed scope.
- Rendered output claims include bitmap geometry, placement, pixel mode, pitch,
  and buffer/hash comparisons for every claimed render mode.
- Hinting claims include VM behavior under relevant load flags and target modes,
  not only unhinted outline parity.

## Primary Remaining Gaps

- **Broader multi-family hinting & script autohinter sweeps**: TrueType VM
  hinting (`default`, `target-lcd`, `target-mono`) reached 0 diffs across
  10,080 real Liberation glyph loads and `LightHinter` (`target-light`) reached
  Chrome 156 Canvas2D & C FreeType parity on the 30-font WASM corpus; broader
  non-Latin scripts and uncommon VM opcode/twilight edge cases remain under
  ongoing differential testing.
- **Broad multi-family bitmap & strike bit parity**: `render-normal`,
  `render-light`, `render-lcd`, `render-lcd-v`, and the 574-glyph Liberation
  mono benchmark now achieve 0 diffs; remaining work covers rare sub-1% cubic
  OTF/9ppem mono edge cases, embedded bitmap strikes (BDF/PCF/FNT/CBLC/EBLC),
  and broader font family sweeps.
- **COLR v0/v1 reference pixel comparisons**: The pure-Go COLR v0/v1 pixel
  renderer implements Paint formats 1–32 and all 28 blend modes, but still
  needs automated pixel comparisons against C FreeType/Skia on real COLR v1
  fonts (including variable color palettes).
- **Multi-axis variation & CFF2 corpus coverage**: CFF1/CID-CFF `no-hinting`
  and `ascii-outline-request` reached 0 diffs on 4 real fonts and CFF2 Private
  DICT `blend`/`vsindex` is implemented, but broader non-default multi-axis
  CFF2/TrueType variable font comparisons remain open.
- **WOFF2 collection & real corpus comparisons**: Spec bugs and real
  TTF/OTF/TTC roundtrip tests are in place, while broader real-world WOFF2
  collection comparisons against FreeType remain open.
- **Scheduled CI & licensed fixture corpus**: Checked-in requests avoid
  bundling font binaries; scheduled FreeType differential CI using
  `corpus-compare` against licensed fixtures remains an expansion item.
- **Stable public API semantics**: Driver-level behavior and supported flag
  combinations continue to mature alongside conformance gates.

## Suggested Tracking Workflow

1. Add or update a request JSON file that isolates the area being measured.
2. Run the Go dump and optional FreeType dump for the same licensed font set.
3. Compare with zero tolerances first.
4. Add `expected_gaps` only for known, intentional differences.
5. Treat stale expected gaps as cleanup work or evidence that an area may be
   ready for a narrower parity claim.

The checked-in request templates now include dedicated tracking slices for
Type 1 native segment/outline deltas, WOFF2 transformed table and collection
decode coverage, and hinted TrueType size/VM behavior. These templates are
measurement scopes only: they require suitable out-of-band licensed fonts and
do not by themselves prove parity.
