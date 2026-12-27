package raster

import (
	"math"
	"sync"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/autofit"
	"github.com/dh-kam/freetype-go/core"
)

// FreeTypeRenderer implements api.GlyphRenderer with standard FreeType
// rendering behavior: integer pixel placement, classic analytic coverage,
// and no forced autohinting unless explicitly configured by the caller.
type FreeTypeRenderer struct {
	mu              sync.RWMutex
	rasterizer      api.Rasterizer
	hinter          api.Hinter
	hintingDisabled bool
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

// SetHintingEnabled enables or disables outline hinting for this renderer.
// Hinting is enabled by default.
func (r *FreeTypeRenderer) SetHintingEnabled(enabled bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.hintingDisabled = !enabled
	r.mu.Unlock()
}

// HintingEnabled reports whether outline hinting is enabled for this renderer.
func (r *FreeTypeRenderer) HintingEnabled() bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	disabled := r.hintingDisabled
	r.mu.RUnlock()
	return !disabled
}

func (r *FreeTypeRenderer) Profile() api.RenderProfile {
	return api.RenderProfileFreeType
}

func (r *FreeTypeRenderer) HintOutline(outline api.Outline, req api.RenderRequest) error {
	if r == nil || outline == nil {
		return nil
	}
	r.mu.RLock()
	hinter := r.hinter
	disabled := r.hintingDisabled
	r.mu.RUnlock()
	if disabled || hinter == nil {
		return nil
	}
	if req.LoadFlags&(api.LoadNoHinting|api.LoadNoScale) != 0 {
		return nil
	}
	if req.LoadFlags&(api.LoadForceAutohint|api.LoadTargetLight) == 0 {
		return nil
	}
	return hinter.Hint(outline, req.PPEM)
}

func (r *FreeTypeRenderer) RenderOutline(outline api.Outline, req api.RenderRequest) (api.Bitmap, error) {
	if r == nil || outline == nil || req.LoadFlags&api.LoadRender == 0 {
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
	v := int64(pos26Dot6)
	if v >= 0 {
		return int((v + 32) >> 6), 0
	}
	return -int((-v + 32) >> 6), 0
}

// Canvas2DRenderer implements api.GlyphRenderer with a Linux Chromium/Skia
// Canvas2D-compatible rendering pipeline: Adobe CFF vertical hinting
// (BlueValues + hstem/hintmask) for OpenType CFF outlines, vertical-only
// light auto-hinting (FT_LOAD_TARGET_LIGHT) for TrueType outlines, configurable
// 1/4-pixel horizontal subpixel phases, Skia 4-subrow vertical supersampled
// coverage rasterization, and Skia SkMaskGamma LUT correction.
//
// Canvas2DRenderer is safe for concurrent use across goroutines.
type Canvas2DRenderer struct {
	mu                  sync.RWMutex
	rasterizer          api.Rasterizer
	lightHinter         *autofit.LightHinter
	customHint          api.Hinter
	gammaLUT            *[256]byte
	subpixelPositioning bool
	subpixelPhases      int
	hintingDisabled     bool
	stemDarkenX         float64
	stemDarkenY         float64
}

// NewCanvas2DRenderer constructs a Canvas2D-compatible polymorphic glyph renderer.
// Subpixel horizontal positioning defaults to false to match integer glyph
// placement callers; call SetSubpixelPositioning(true) to enable discrete
// horizontal subpixel quantization (defaulting to 4 phases / 1/4 pixel).
func NewCanvas2DRenderer() *Canvas2DRenderer {
	lut := SkiaLinuxBlackMaskLUT()
	return &Canvas2DRenderer{
		rasterizer:     NewSkiaSuperScanRasterizer(),
		lightHinter:    autofit.NewLightHinter(),
		gammaLUT:       &lut,
		subpixelPhases: api.DefaultSubpixelPhases,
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
		rasterizer:     rasterizer,
		lightHinter:    autofit.NewLightHinter(),
		customHint:     hinter,
		gammaLUT:       &lut,
		subpixelPhases: api.DefaultSubpixelPhases,
	}
}

// SetGammaLUT configures the 256-byte SkMaskGamma pre-blend lookup table applied
// to grayscale glyph bitmaps. Pass nil to disable gamma LUT adjustment.
func (r *Canvas2DRenderer) SetGammaLUT(lut *[256]byte) {
	if r == nil {
		return
	}
	var cp *[256]byte
	if lut != nil {
		v := *lut
		cp = &v
	}
	r.mu.Lock()
	r.gammaLUT = cp
	r.mu.Unlock()
}

// GammaLUT returns a copy of the active SkMaskGamma lookup table, or nil when disabled.
func (r *Canvas2DRenderer) GammaLUT() *[256]byte {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	lut := r.gammaLUT
	r.mu.RUnlock()
	if lut == nil {
		return nil
	}
	cp := *lut
	return &cp
}

func (r *Canvas2DRenderer) activeGammaLUT() *[256]byte {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	lut := r.gammaLUT
	r.mu.RUnlock()
	return lut
}

const maxCanvas2DSubpixelPhases = 64

// SetSubpixelPositioning toggles discrete horizontal subpixel glyph positioning
// phases. When false, glyph origins snap to nearest whole pixels matching
// Skia's Linux Canvas2D default.
func (r *Canvas2DRenderer) SetSubpixelPositioning(enabled bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.subpixelPositioning = enabled
	r.mu.Unlock()
}

// SetSubpixelPhases configures the number of discrete horizontal subpixel
// phases used when subpixel positioning is enabled. Values <= 0 reset to
// api.DefaultSubpixelPhases (4); values above 64 are clamped to 64.
func (r *Canvas2DRenderer) SetSubpixelPhases(phases int) {
	if r == nil {
		return
	}
	if phases <= 0 {
		phases = api.DefaultSubpixelPhases
	} else if phases > maxCanvas2DSubpixelPhases {
		phases = maxCanvas2DSubpixelPhases
	}
	r.mu.Lock()
	r.subpixelPhases = phases
	r.mu.Unlock()
}

// SubpixelPhases returns the configured number of horizontal subpixel phases.
func (r *Canvas2DRenderer) SubpixelPhases() int {
	if r == nil {
		return 0
	}
	r.mu.RLock()
	phases := r.subpixelPhases
	r.mu.RUnlock()
	if phases <= 0 {
		return api.DefaultSubpixelPhases
	}
	return phases
}

// SetStemDarkening configures optional subpixel outline stem darkening in
// pixels (total stroke thickening, clamped to [0, 2.0]). Pass (0, 0) to disable.
func (r *Canvas2DRenderer) SetStemDarkening(xPx, yPx float64) {
	if r == nil {
		return
	}
	cx := clampStemDarkenPx(xPx)
	cy := clampStemDarkenPx(yPx)
	r.mu.Lock()
	r.stemDarkenX = cx
	r.stemDarkenY = cy
	r.mu.Unlock()
}

// StemDarkening returns the configured horizontal and vertical stem darkening
// strengths in pixels.
func (r *Canvas2DRenderer) StemDarkening() (float64, float64) {
	if r == nil {
		return 0, 0
	}
	r.mu.RLock()
	x, y := r.stemDarkenX, r.stemDarkenY
	r.mu.RUnlock()
	return x, y
}

// SetHintingEnabled enables or disables outline hinting for this renderer.
// Hinting is enabled by default.
func (r *Canvas2DRenderer) SetHintingEnabled(enabled bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.hintingDisabled = !enabled
	r.mu.Unlock()
}

// HintingEnabled reports whether outline hinting is enabled for this renderer.
func (r *Canvas2DRenderer) HintingEnabled() bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	disabled := r.hintingDisabled
	r.mu.RUnlock()
	return !disabled
}

func (r *Canvas2DRenderer) getOrInitLightHinter() *autofit.LightHinter {
	r.mu.RLock()
	lh := r.lightHinter
	r.mu.RUnlock()
	if lh != nil {
		return lh
	}
	r.mu.Lock()
	if r.lightHinter == nil {
		r.lightHinter = autofit.NewLightHinter()
	}
	lh = r.lightHinter
	r.mu.Unlock()
	return lh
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
	if r == nil || outline == nil {
		return nil
	}
	if req.LoadFlags&(api.LoadNoHinting|api.LoadNoScale) != 0 {
		return nil
	}
	r.mu.RLock()
	disabled := r.hintingDisabled
	customHint := r.customHint
	r.mu.RUnlock()
	if disabled {
		return nil
	}
	if customHint != nil {
		return customHint.Hint(outline, req.PPEM)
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
	lh := r.getOrInitLightHinter()
	if metrics != nil {
		return lh.HintWithMetrics(outline, req.PPEM, metrics)
	}
	return lh.HintWithStdHW(outline, req.PPEM, req.StdHW26)
}

func (r *Canvas2DRenderer) RenderOutline(outline api.Outline, req api.RenderRequest) (api.Bitmap, error) {
	if r == nil || outline == nil || req.LoadFlags&api.LoadRender == 0 {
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
	ptCount := req.PointCount
	if _, isSkia := rast.(*SkiaSuperScanRasterizer); isSkia && !req.IsCFF && (req.Mode == api.RenderModeNormal || req.Mode == api.RenderModeLight) {
		expanded := cloneOutlineWithF26Dot6MidpointsAndShift(outline, req.PointCount, req.SubpixelX26, req.SubpixelY26)
		if expanded != nil {
			target = expanded
			ptCount = len(expanded.Points)
		}
	} else if req.SubpixelX26 != 0 || req.SubpixelY26 != 0 {
		shifted := cloneOutlineWithShift(outline, req.SubpixelX26, req.SubpixelY26)
		target = shifted
	}

	if req.Mode == api.RenderModeNormal || req.Mode == api.RenderModeLight {
		darkenX, darkenY := r.StemDarkening()
		if darkenX > 0 || darkenY > 0 {
			sx26 := int32(math.Round(darkenX * 64.0))
			sy26 := int32(math.Round(darkenY * 64.0))
			if sx26 > 0 || sy26 > 0 {
				if emboldened := EmboldenOutlineXY(target, ptCount, sx26, sy26); emboldened != nil {
					target = emboldened
					ptCount = len(emboldened.Points)
				}
			}
		}
	}

	renderOutline, bitmap, _, ok := core.PrepareBitmapForOutline(target, ptCount, req.Mode)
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
	if bitmap.GetPixelMode() == api.MODE_GRAY {
		if lut := r.activeGammaLUT(); lut != nil {
			ApplySkiaMaskLUT(bitmap.GetBuffer(), lut)
		}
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

	// Validate finite coordinates for all active points before bounds/embolden.
	for i := 0; i < ptCount; i++ {
		if !skIsFinite32(fpts[i][0]) || !skIsFinite32(fpts[i][1]) {
			return nil, nil
		}
	}

	darkenX, darkenY := r.StemDarkening()
	if darkenX > 0 || darkenY > 0 {
		fpts = emboldenFloatPoints(fpts[:ptCount], contours, ptCount, float32(darkenX), float32(darkenY))
		for i := 0; i < ptCount; i++ {
			if !skIsFinite32(fpts[i][0]) || !skIsFinite32(fpts[i][1]) {
				return nil, nil
			}
		}
	}

	dx := float64(req.SubpixelX26) * (1.0 / 64.0)
	dy := float64(req.SubpixelY26) * (1.0 / 64.0)

	minX := float64(fpts[0][0]) + dx
	maxX := minX
	minY := float64(fpts[0][1]) + dy
	maxY := minY
	for i := 1; i < ptCount; i++ {
		x := float64(fpts[i][0]) + dx
		y := float64(fpts[i][1]) + dy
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

	const (
		minPixelCoord = -(1 << 25)
		maxPixelCoord = (1 << 25) - 1
	)
	leftF64 := math.Floor(minX)
	rightF64 := math.Ceil(maxX)
	bottomF64 := math.Floor(minY)
	topF64 := math.Ceil(maxY)
	if leftF64 < minPixelCoord || rightF64 > maxPixelCoord || bottomF64 < minPixelCoord || topF64 > maxPixelCoord {
		return nil, nil
	}
	left := int64(leftF64)
	right := int64(rightF64)
	bottom := int64(bottomF64)
	top := int64(topF64)
	width64 := right - left
	rows64 := top - bottom
	if width64 < 0 || rows64 < 0 || width64 > maxRasterBitmapDim || rows64 > maxRasterBitmapDim {
		return nil, nil
	}

	// Allocate properly placed *core.Bitmap using validated integer pixel bounds.
	boundsOutline := &core.Outline{
		Points: []api.Vector{
			{X: int32(left << 6), Y: int32(bottom << 6)},
			{X: int32(right << 6), Y: int32(top << 6)},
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

	// Translate active points [0..ptCount) into bitmap-local Y-down float32
	// coordinates so trailing phantom/garbage points cannot leak into RenderFloat.
	bmpPts := make([][2]float32, ptCount)
	for i := 0; i < ptCount; i++ {
		px := float32((float64(fpts[i][0]) + dx) - leftF64)
		py := float32(topF64 - (float64(fpts[i][1]) + dy))
		if !skIsFinite32(px) || !skIsFinite32(py) {
			return nil, nil
		}
		bmpPts[i] = [2]float32{px, py}
	}

	if err := skiaRast.RenderFloat(bmpPts, tags[:ptCount], contours, bitmap); err != nil {
		return nil, err
	}
	if bitmap.GetPixelMode() == api.MODE_GRAY {
		if lut := r.activeGammaLUT(); lut != nil {
			ApplySkiaMaskLUT(bitmap.GetBuffer(), lut)
		}
	}
	return bitmap, nil
}

func (r *Canvas2DRenderer) SupportsSubpixelPositioning() bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	enabled := r.subpixelPositioning
	r.mu.RUnlock()
	return enabled
}

// QuantizeSubpixelOffset decomposes a 26.6 pen coordinate into a whole-pixel
// origin and an optional discrete subpixel phase (defaulting to 4 phases /
// 1/4-pixel = 16 units in 26.6) when subpixel positioning is enabled.
func (r *Canvas2DRenderer) QuantizeSubpixelOffset(pos26Dot6 int32) (wholePx int, subpixel26Dot6 int32) {
	v := int64(pos26Dot6)
	if r == nil {
		if v >= 0 {
			return int((v + 32) >> 6), 0
		}
		return -int((-v + 32) >> 6), 0
	}
	r.mu.RLock()
	enabled := r.subpixelPositioning
	phases := r.subpixelPhases
	r.mu.RUnlock()
	if phases <= 0 {
		phases = api.DefaultSubpixelPhases
	}
	if !enabled || phases <= 1 {
		if v >= 0 {
			return int((v + 32) >> 6), 0
		}
		return -int((-v + 32) >> 6), 0
	}
	if phases == 4 {
		// Round to nearest 1/4 pixel (16 units in 26.6) using floor-half arithmetic in int64.
		q := floorDiv16(v+8) << 4
		whole := q >> 6
		sub := q & 63
		return int(whole), int32(sub)
	}
	num := v*int64(phases) + 32
	p := floorDiv64(num, 64)
	whole := floorDiv64(p, int64(phases))
	rem := p - whole*int64(phases)
	sub := (rem*64 + int64(phases)/2) / int64(phases)
	return int(whole), int32(sub)
}

func floorDiv16(v int64) int64 {
	if v >= 0 {
		return v >> 4
	}
	return -((-v + 15) >> 4)
}

func floorDiv64(a, b int64) int64 {
	q := a / b
	r := a % b
	if r < 0 {
		q--
	}
	return q
}

// cloneOutlineWithF26Dot6MidpointsAndShift materializes implied TrueType
// on-curve quadratic midpoints in Y-up 26.6 integer arithmetic matching
// Skia Fontations / skrifa's PointCoord::midpoint for F26Dot6 before applying
// the subpixel phase shift.
func cloneOutlineWithF26Dot6MidpointsAndShift(outline api.Outline, reqPointCount int, dx26, dy26 int32) *core.Outline {
	pts := outline.GetPoints()
	tags := outline.GetTags()
	contours := outline.GetContours()
	ptCount := len(pts)
	if reqPointCount >= 0 && reqPointCount < ptCount {
		ptCount = reqPointCount
	}
	if ptCount > len(tags) {
		ptCount = len(tags)
	}
	if ptCount == 0 || len(contours) == 0 {
		if dx26 == 0 && dy26 == 0 {
			return nil
		}
		return cloneOutlineWithShift(outline, dx26, dy26)
	}

	const (
		tagOnCurve = 0x01
		tagCubic   = 0x02
	)
	isOn := func(idx int) bool { return tags[idx]&tagOnCurve != 0 }
	isCubic := func(idx int) bool { return tags[idx]&tagCubic != 0 }
	mid := func(a, b int32) int32 { return int32((int64(a) + int64(b)) / 2) }

	// Fast path: skip expansion when no contour contains consecutive off-curve
	// quadratic control points.
	hasImpliedMidpoint := false
	{
		start := 0
		for _, end := range contours {
			if end < start || end >= ptCount {
				continue
			}
			n := end - start + 1
			if n >= 2 {
				for k := 0; k < n; k++ {
					idx := start + k
					if !isOn(idx) && !isCubic(idx) {
						nextIdx := start + ((k + 1) % n)
						if !isOn(nextIdx) && !isCubic(nextIdx) {
							hasImpliedMidpoint = true
							break
						}
					}
				}
			}
			if hasImpliedMidpoint {
				break
			}
			start = end + 1
		}
	}
	if !hasImpliedMidpoint {
		if dx26 == 0 && dy26 == 0 {
			return nil
		}
		return cloneOutlineWithShift(outline, dx26, dy26)
	}

	newPts := make([]api.Vector, 0, ptCount+16)
	newTags := make([]byte, 0, ptCount+16)
	newContours := make([]int, 0, len(contours))

	start := 0
	for _, end := range contours {
		if end < start || end >= ptCount {
			continue
		}
		n := end - start + 1
		if n < 2 {
			start = end + 1
			continue
		}
		var first api.Vector
		var iStart int
		if isOn(start) {
			first = pts[start]
			iStart = 1
		} else if isOn(end) {
			first = pts[end]
			iStart = 0
		} else {
			first = api.Vector{
				X: mid(pts[start].X, pts[end].X),
				Y: mid(pts[start].Y, pts[end].Y),
			}
			iStart = 0
		}
		newPts = append(newPts, api.Vector{X: satAddInt32(first.X, dx26), Y: satAddInt32(first.Y, dy26)})
		newTags = append(newTags, tagOnCurve)

		for k := iStart; k < n; k++ {
			idx := start + k
			p := pts[idx]
			if isOn(idx) {
				newPts = append(newPts, api.Vector{X: satAddInt32(p.X, dx26), Y: satAddInt32(p.Y, dy26)})
				newTags = append(newTags, tags[idx])
				continue
			}
			if isCubic(idx) {
				idx2 := start + ((k + 1) % n)
				idx3 := start + ((k + 2) % n)
				p2 := pts[idx2]
				p3 := pts[idx3]
				newPts = append(newPts,
					api.Vector{X: satAddInt32(p.X, dx26), Y: satAddInt32(p.Y, dy26)},
					api.Vector{X: satAddInt32(p2.X, dx26), Y: satAddInt32(p2.Y, dy26)},
					api.Vector{X: satAddInt32(p3.X, dx26), Y: satAddInt32(p3.Y, dy26)},
				)
				newTags = append(newTags, tags[idx], tags[idx2], tags[idx3])
				k += 2
				continue
			}
			nextIdx := start + ((k + 1) % n)
			np := pts[nextIdx]
			if isOn(nextIdx) {
				newPts = append(newPts,
					api.Vector{X: satAddInt32(p.X, dx26), Y: satAddInt32(p.Y, dy26)},
					api.Vector{X: satAddInt32(np.X, dx26), Y: satAddInt32(np.Y, dy26)},
				)
				newTags = append(newTags, tags[idx], tags[nextIdx])
				k++
			} else {
				mp := api.Vector{
					X: mid(p.X, np.X),
					Y: mid(p.Y, np.Y),
				}
				newPts = append(newPts,
					api.Vector{X: satAddInt32(p.X, dx26), Y: satAddInt32(p.Y, dy26)},
					api.Vector{X: satAddInt32(mp.X, dx26), Y: satAddInt32(mp.Y, dy26)},
				)
				newTags = append(newTags, tags[idx], tagOnCurve)
			}
		}
		newContours = append(newContours, len(newPts)-1)
		start = end + 1
	}

	return &core.Outline{
		Points:   newPts,
		Tags:     newTags,
		Contours: newContours,
		Flags:    core.OutlineFlags(outline),
	}
}

func satAddInt32(a, b int32) int32 {
	sum := int64(a) + int64(b)
	if sum > math.MaxInt32 {
		return math.MaxInt32
	}
	if sum < math.MinInt32 {
		return math.MinInt32
	}
	return int32(sum)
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
			X: satAddInt32(p.X, dx26),
			Y: satAddInt32(p.Y, dy26),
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
