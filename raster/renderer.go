package raster

import (
	"math"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/autofit"
	"github.com/dh-kam/freetype-go/core"
)

// FreeTypeRenderer implements api.GlyphRenderer with standard FreeType
// rendering behavior: integer pixel placement, classic analytic coverage,
// and no forced autohinting unless explicitly configured by the caller.
type FreeTypeRenderer struct {
	rasterizer api.Rasterizer
	hinter     api.Hinter
}

// NewFreeTypeRenderer constructs a standard FreeType polymorphic glyph renderer.
func NewFreeTypeRenderer() *FreeTypeRenderer {
	r := NewSmoothRasterizer()
	r.SetFreeTypeFillRule(true)
	return &FreeTypeRenderer{
		rasterizer: r,
	}
}

// NewFreeTypeRendererWithServices constructs a FreeTypeRenderer using custom
// rasterizer and/or hinter implementations.
func NewFreeTypeRendererWithServices(rasterizer api.Rasterizer, hinter api.Hinter) *FreeTypeRenderer {
	if rasterizer == nil {
		r := NewSmoothRasterizer()
		r.SetFreeTypeFillRule(true)
		rasterizer = r
	}
	return &FreeTypeRenderer{
		rasterizer: rasterizer,
		hinter:     hinter,
	}
}

func (r *FreeTypeRenderer) Profile() api.RenderProfile {
	return api.RenderProfileFreeType
}

func (r *FreeTypeRenderer) HintOutline(outline api.Outline, req api.RenderRequest) error {
	if outline == nil || r.hinter == nil {
		return nil
	}
	if req.LoadFlags&(api.LoadNoHinting|api.LoadNoScale) != 0 {
		return nil
	}
	if req.LoadFlags&(api.LoadForceAutohint|api.LoadTargetLight) == 0 {
		return nil
	}
	return r.hinter.Hint(outline, req.PPEM)
}

func (r *FreeTypeRenderer) RenderOutline(outline api.Outline, req api.RenderRequest) (api.Bitmap, error) {
	if outline == nil || req.LoadFlags&api.LoadRender == 0 {
		return nil, nil
	}
	renderOutline, bitmap, _, ok := core.PrepareBitmapForOutline(outline, req.PointCount, req.Mode)
	if !ok {
		return nil, nil
	}
	if renderOutline == nil {
		return bitmap, nil
	}
	if req.PPEM > 0 && req.PPEM < 24 {
		renderOutline.Flags |= monoOutlineHighPrecision
	}
	rast := r.rasterizer
	if rast == nil {
		sr := NewSmoothRasterizer()
		sr.SetFreeTypeFillRule(true)
		rast = sr
	}
	if err := rast.Render(renderOutline, bitmap); err != nil {
		return nil, err
	}
	return bitmap, nil
}

func (r *FreeTypeRenderer) SupportsSubpixelPositioning() bool {
	return false
}

func (r *FreeTypeRenderer) QuantizeSubpixelOffset(pos26Dot6 int32) (wholePx int, subpixel26Dot6 int32) {
	if pos26Dot6 >= 0 {
		return int((pos26Dot6 + 32) >> 6), 0
	}
	return -int((-pos26Dot6 + 32) >> 6), 0
}

// Canvas2DRenderer implements api.GlyphRenderer with a Linux Chromium/Skia
// Canvas2D-compatible rendering pipeline: Adobe CFF vertical hinting
// (BlueValues + hstem/hintmask) for OpenType CFF outlines, vertical-only
// light auto-hinting (FT_LOAD_TARGET_LIGHT) for TrueType outlines, configurable
// 1/4-pixel horizontal subpixel phases, Skia 4-subrow vertical supersampled
// coverage rasterization, and Skia SkMaskGamma LUT correction.
type Canvas2DRenderer struct {
	rasterizer          api.Rasterizer
	lightHinter         *autofit.LightHinter
	customHint          api.Hinter
	gammaLUT            *[256]byte
	subpixelPositioning bool
}

// NewCanvas2DRenderer constructs a Canvas2D-compatible polymorphic glyph renderer.
// Subpixel horizontal positioning defaults to false to match integer glyph
// placement callers; call SetSubpixelPositioning(true) to enable 4-phase
// (1/4-pixel) horizontal subpixel quantization.
func NewCanvas2DRenderer() *Canvas2DRenderer {
	lut := SkiaLinuxBlackMaskLUT()
	return &Canvas2DRenderer{
		rasterizer:  NewSkiaSuperScanRasterizer(),
		lightHinter: autofit.NewLightHinter(),
		gammaLUT:    &lut,
	}
}

// NewCanvas2DRendererWithServices constructs a Canvas2DRenderer with custom
// rasterizer and/or hinter overrides.
func NewCanvas2DRendererWithServices(rasterizer api.Rasterizer, hinter api.Hinter) *Canvas2DRenderer {
	if rasterizer == nil {
		rasterizer = NewSkiaSuperScanRasterizer()
	}
	lut := SkiaLinuxBlackMaskLUT()
	return &Canvas2DRenderer{
		rasterizer:  rasterizer,
		lightHinter: autofit.NewLightHinter(),
		customHint:  hinter,
		gammaLUT:    &lut,
	}
}

// SetGammaLUT configures the 256-byte SkMaskGamma pre-blend lookup table applied
// to grayscale glyph bitmaps. Pass nil to disable gamma LUT adjustment.
func (r *Canvas2DRenderer) SetGammaLUT(lut *[256]byte) {
	if r == nil {
		return
	}
	if lut == nil {
		r.gammaLUT = nil
		return
	}
	cp := *lut
	r.gammaLUT = &cp
}

// GammaLUT returns a copy of the active SkMaskGamma lookup table, or nil when disabled.
func (r *Canvas2DRenderer) GammaLUT() *[256]byte {
	if r == nil || r.gammaLUT == nil {
		return nil
	}
	cp := *r.gammaLUT
	return &cp
}

// SetSubpixelPositioning toggles 4-phase (1/4-pixel) horizontal subpixel glyph
// positioning phases. When false, glyph origins snap to nearest whole pixels
// matching Skia's Linux Canvas2D default.
func (r *Canvas2DRenderer) SetSubpixelPositioning(enabled bool) {
	if r == nil {
		return
	}
	r.subpixelPositioning = enabled
}

func (r *Canvas2DRenderer) Profile() api.RenderProfile {
	return api.RenderProfileCanvas2D
}

func (r *Canvas2DRenderer) HintOutline(outline api.Outline, req api.RenderRequest) error {
	return r.HintOutlineWithMetrics(outline, req, nil)
}

// HintOutlineWithMetrics hints a glyph outline using font-level Latin blue zones
// and x-height Y-scale metrics when available, matching FreeType/Skia
// FT_LOAD_TARGET_LIGHT vertical-only auto-hinting.
func (r *Canvas2DRenderer) HintOutlineWithMetrics(outline api.Outline, req api.RenderRequest, metrics *autofit.LightFontMetrics) error {
	if outline == nil {
		return nil
	}
	if req.LoadFlags&(api.LoadNoHinting|api.LoadNoScale) != 0 {
		return nil
	}
	if r.customHint != nil {
		return r.customHint.Hint(outline, req.PPEM)
	}
	// OpenType CFF outlines follow FreeType's Adobe CFF vertical hinting engine:
	// fonts without Private DICT hinting metadata (e.g. FA6 OTF) render unhinted;
	// glyphs carrying Type 2 hstem/hintmask hints use exact Adobe CFF hintmaps.
	if req.IsCFF {
		if !req.HasFontHints {
			return nil
		}
		if req.CFFHints != nil && len(req.CFFHints.HStems) > 0 {
			return autofit.HintCFFOutline(outline, req.CFFHints)
		}
	} else if req.HasFontHints && req.LoadFlags&(api.LoadForceAutohint|api.LoadTargetLight) == 0 {
		// Hinted TrueType fonts already executed native v40 ClearType vertical-only
		// bytecode in the SFNT loader; avoid double-hinting with LightHinter.
		return nil
	}
	if r.lightHinter == nil {
		r.lightHinter = autofit.NewLightHinter()
	}
	if metrics != nil {
		return r.lightHinter.HintWithMetrics(outline, req.PPEM, metrics)
	}
	return r.lightHinter.HintWithStdHW(outline, req.PPEM, req.StdHW26)
}

func (r *Canvas2DRenderer) RenderOutline(outline api.Outline, req api.RenderRequest) (api.Bitmap, error) {
	if outline == nil || req.LoadFlags&api.LoadRender == 0 {
		return nil, nil
	}

	rast := r.rasterizer
	if rast == nil {
		rast = NewSkiaSuperScanRasterizer()
	}

	// Fast path when the outline supplies unrounded float32 pixel coordinates
	// (FloatOutlineProvider) and we are rendering grayscale via SkiaSuperScanRasterizer:
	// compute Skia SkIRect::roundOut() bounds directly in float32 space and pass
	// bitmap-local Y-down float32 coordinates without 26.6 truncation.
	if skiaRast, ok := rast.(*SkiaSuperScanRasterizer); ok && (req.Mode == api.RenderModeNormal || req.Mode == api.RenderModeLight) {
		if fp, ok := outline.(FloatOutlineProvider); ok {
			if fpts := fp.GetFloatPoints(); len(fpts) > 0 {
				return r.renderFloatOutline(skiaRast, fpts, outline.GetTags(), outline.GetContours(), req)
			}
		}
	}

	target := outline
	if req.SubpixelX26 != 0 || req.SubpixelY26 != 0 {
		shifted := cloneOutlineWithShift(outline, req.SubpixelX26, req.SubpixelY26)
		target = shifted
	}

	renderOutline, bitmap, _, ok := core.PrepareBitmapForOutline(target, req.PointCount, req.Mode)
	if !ok {
		return nil, nil
	}
	if renderOutline == nil {
		return bitmap, nil
	}
	if req.PPEM > 0 && req.PPEM < 24 {
		renderOutline.Flags |= monoOutlineHighPrecision
	}
	if err := rast.Render(renderOutline, bitmap); err != nil {
		return nil, err
	}
	if bitmap.GetPixelMode() == api.MODE_GRAY && r.gammaLUT != nil {
		ApplySkiaMaskLUT(bitmap.GetBuffer(), r.gammaLUT)
	}
	return bitmap, nil
}

func (r *Canvas2DRenderer) renderFloatOutline(
	skiaRast *SkiaSuperScanRasterizer,
	fpts [][2]float32,
	tags []byte,
	contours []int,
	req api.RenderRequest,
) (api.Bitmap, error) {
	ptCount := len(fpts)
	if req.PointCount >= 0 && req.PointCount < ptCount {
		ptCount = req.PointCount
	}
	if ptCount > len(tags) {
		ptCount = len(tags)
	}
	if ptCount <= 0 {
		_, bitmap, _, ok := core.PrepareBitmapForOutline(&core.Outline{}, 0, req.Mode)
		if !ok {
			return nil, nil
		}
		return bitmap, nil
	}

	dx := float32(req.SubpixelX26) * (1.0 / 64.0)
	dy := float32(req.SubpixelY26) * (1.0 / 64.0)

	minX := fpts[0][0] + dx
	maxX := minX
	minY := fpts[0][1] + dy
	maxY := minY
	for i := 1; i < ptCount; i++ {
		x := fpts[i][0] + dx
		y := fpts[i][1] + dy
		if x < minX {
			minX = x
		}
		if x > maxX {
			maxX = x
		}
		if y < minY {
			minY = y
		}
		if y > maxY {
			maxY = y
		}
	}

	left := int(math.Floor(float64(minX)))
	right := int(math.Ceil(float64(maxX)))
	bottom := int(math.Floor(float64(minY)))
	top := int(math.Ceil(float64(maxY)))

	// Use core.PrepareBitmapForOutline with integer-pixel bounds so we obtain a
	// properly placed *core.Bitmap (with bitmap.placed = true).
	boundsOutline := &core.Outline{
		Points: []api.Vector{
			{X: int32(left) << 6, Y: int32(bottom) << 6},
			{X: int32(right) << 6, Y: int32(top) << 6},
		},
		Tags:     []byte{1, 1},
		Contours: []int{1},
	}
	_, bitmap, _, ok := core.PrepareBitmapForOutline(boundsOutline, 2, req.Mode)
	if !ok {
		return nil, nil
	}
	if bitmap.GetWidth() == 0 || bitmap.GetRows() == 0 {
		return bitmap, nil
	}

	// Translate into bitmap-local Y-down float32 coordinates.
	leftF := float32(left)
	topF := float32(top)
	bmpPts := make([][2]float32, len(fpts))
	for i, p := range fpts {
		bmpPts[i] = [2]float32{
			(p[0] + dx) - leftF,
			topF - (p[1] + dy),
		}
	}

	if err := skiaRast.RenderFloat(bmpPts, tags, contours, bitmap); err != nil {
		return nil, err
	}
	if bitmap.GetPixelMode() == api.MODE_GRAY && r.gammaLUT != nil {
		ApplySkiaMaskLUT(bitmap.GetBuffer(), r.gammaLUT)
	}
	return bitmap, nil
}

func (r *Canvas2DRenderer) SupportsSubpixelPositioning() bool {
	return r != nil && r.subpixelPositioning
}

// QuantizeSubpixelOffset decomposes a 26.6 pen coordinate into a whole-pixel
// origin and optional 4-phase (1/4-pixel = 16 units in 26.6) subpixel phase
// when subpixel positioning is enabled.
func (r *Canvas2DRenderer) QuantizeSubpixelOffset(pos26Dot6 int32) (wholePx int, subpixel26Dot6 int32) {
	if !r.subpixelPositioning {
		if pos26Dot6 >= 0 {
			return int((pos26Dot6 + 32) >> 6), 0
		}
		return -int((-pos26Dot6 + 32) >> 6), 0
	}
	// Round to nearest 1/4 pixel (16 units in 26.6) using floor-half arithmetic.
	q := floorDiv16(pos26Dot6+8) << 4
	whole := q >> 6
	sub := q & 63
	return int(whole), sub
}

func floorDiv16(v int32) int32 {
	if v >= 0 {
		return v >> 4
	}
	return -((-v + 15) >> 4)
}

func cloneOutlineWithShift(outline api.Outline, dx26, dy26 int32) *core.Outline {
	pts := outline.GetPoints()
	shifted := &core.Outline{
		Points:   make([]api.Vector, len(pts)),
		Tags:     append([]byte(nil), outline.GetTags()...),
		Contours: append([]int(nil), outline.GetContours()...),
		Flags:    core.OutlineFlags(outline),
	}
	for i, p := range pts {
		shifted.Points[i] = api.Vector{
			X: p.X + dx26,
			Y: p.Y + dy26,
		}
	}
	return shifted
}

// NewGlyphRenderer is the polymorphic factory returning an api.GlyphRenderer
// implementation for the requested RenderProfile. Unknown profiles fall back to
// RenderProfileFreeType.
func NewGlyphRenderer(profile api.RenderProfile) api.GlyphRenderer {
	switch profile {
	case api.RenderProfileCanvas2D:
		return NewCanvas2DRenderer()
	default:
		return NewFreeTypeRenderer()
	}
}
