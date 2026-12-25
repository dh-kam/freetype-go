# Performance Benchmarks and Glyph Cache

This note records benchmark coverage and the bounded LRU glyph cache integrated
into `sfnt.Face.LoadGlyph` (`sfnt/glyph_cache.go`).

## Benchmarks

The benchmark fixtures are deterministic and small enough to keep normal
`go test ./...` unchanged:

- `sfnt.BenchmarkLoadGlyphSynthetic` measures repeated `LoadGlyph` calls for a
  synthetic simple glyph and a four-component composite glyph.
- `raster.BenchmarkSmoothRasterizerScale` measures point-count and quadratic
  curve-count scaling while reusing a bitmap and rasterizer.
- `helper.BenchmarkDecodeWOFF2Synthetic` measures a small transformed
  `glyf`/`loca` WOFF2 decode and a 48-byte oversized-header rejection path.

Run representative checks with:

```sh
go test -run '^$' -bench 'BenchmarkLoadGlyphSynthetic|BenchmarkSmoothRasterizerScale|BenchmarkDecodeWOFF2Synthetic' -benchmem ./sfnt ./raster ./helper
```

### Verified `BenchmarkLoadGlyphSynthetic` Results

With the bounded per-face LRU glyph cache enabled (`DefaultGlyphCacheCapacity = 256`)
versus uncached `LoadGlyph` on the same synthetic fixtures (`linux/amd64`,
12th Gen Intel Core i7-12700K):

| Benchmark | Uncached | Cached (LRU) | Speedup | Cached Allocs |
| --- | ---: | ---: | ---: | ---: |
| `BenchmarkLoadGlyphSynthetic/simple` | ~556 ns/op | ~197 ns/op | **2.82x** | 456 B/op, 4 allocs/op |
| `BenchmarkLoadGlyphSynthetic/composite` | ~3,321 ns/op | ~312 ns/op | **10.63x** | 1,344 B/op, 4 allocs/op |

Cache hits deep-copy mutable outline/bitmap/image slices so caller mutations
never corrupt cached entries.

## Implemented Glyph Cache Design (`sfnt/glyph_cache.go`)

`sfnt.GlyphCache` is a mutex-protected, bounded LRU cache (`NewGlyphCache`,
`EnableGlyphCache`, `DisableGlyphCache`, `SetGlyphCache`, `Stats`, `Clear`)
enabled by default on faces opened via `sfnt.LoadFace` / `sfnt.LoadFaceIndex`
and safely shareable across multiple `Face` instances.

### Cache Key (`glyphCacheKey`)

Lookups are never keyed by `glyphIndex` alone. Each key combines:

- `faceID`: monotonically assigned per-face identifier (`nextGlyphCacheFaceID`)
  so distinct faces sharing one `GlyphCache` never collide.
- `sizeGen`: per-face size/state generation counter (`Face.SizeGeneration()`).
- `decoderGen`: image decoder generation counter.
- `glyphIndex` and `loadFlags`.
- `renderProfile`, `subpixelPos`, `subpixelX26`, and `subpixelY26` so render
  mode, profile, and subpixel phase variants remain isolated.

### Invalidation Rules

- `SetPixelSizes` increments `sizeGen` so size-dependent outlines, CVT/prep
  hinting effects, and metrics are isolated across resizes.
- Variation coordinate changes increment `sizeGen`, isolating outlines and
  metrics tied to previous axis coordinates.
- System renderer/rasterizer changes are tracked via `RendererGeneration()` and
  sync into `sizeGen`; `SetImageDecoder` changes track via
  `ImageDecoderGeneration()` into `decoderGen`, invalidating decoded image
  entries without colliding with outline-only entries.
- Distinct `loadFlags` produce distinct keys rather than mutating cached slots.
- Entries store immutable snapshots and return deep copies on every cache hit.

## Relationship with `package cache`

FreeType-Go intentionally separates two cache layers:

- **`sfnt.GlyphCache` (`sfnt/glyph_cache.go`)**: Built-in, generation-keyed,
  byte-and-entry-bounded LRU glyph slot cache enabled by default on every
  `sfnt.Face` (controlled by `api.CacheConfig`).
- **`package cache` (`cache/cache.go`)**: Optional standalone `FTC_Manager`-style
  face/size/glyph LRU manager for callers that want external lifecycle caching
  across multiple faces or font drivers (`sfnt`, `type1`, `bitmap`).

## Integration Status

1. [x] Add a stable per-face `faceID` and generation counter (`sizeGen`,
   `decoderGen`) around `SetPixelSizes`, variation updates, renderer switches,
   and decoder updates.
2. [x] Store immutable cache values and return deep copies on lookup so caller
   mutations of `api.Outline`, `api.Bitmap`, or `api.Image` slices cannot
   corrupt cached state.
3. [x] Wire the bounded thread-safe LRU final scaled glyph cache into
   `sfnt.Face.LoadGlyph` (`DefaultGlyphCacheCapacity = 256`, configurable and
   shareable across faces).
4. [ ] Optional future optimization: consider a raw `glyf` parse cache keyed by
   face and glyph only, then scale/hint from that copy across distinct sizes.
5. [x] Keep cache lookup cleanly scoped inside `sfnt/glyph_cache.go` without
   coupling WOFF2 decode, rasterization internals, and glyph loading caches
   into one key space.
