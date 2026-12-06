package raster

import (
	"errors"
	"math"
	"math/bits"
	"sort"

	"github.com/dh-kam/freetype-go/api"
)

// ErrSkiaBitmapTooLarge is returned when bitmap dimensions exceed Skia's
// 16.16 fixed-point coordinate limit (< 32768).
var ErrSkiaBitmapTooLarge = errors.New("raster: bitmap dimensions exceed Skia fixed-point limit")

const (
	skMaxBitmapDim           = 32767
	skMaxEdgeCoord   float32 = 8191.0
	skMaxBoundsCoord float32 = 32767.0
)

func skIsFinite32(v float32) bool {
	return !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0)
}

func skClampFloat32(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

const (
	// SkiaLinuxGammaExponent is Chromium's compile-time SK_GAMMA_EXPONENT on Linux.
	SkiaLinuxGammaExponent = 1.2
	// SkiaLinuxGammaContrast is Chromium's compile-time SK_GAMMA_CONTRAST on Linux.
	SkiaLinuxGammaContrast = 0.2
)

var defaultLinuxBlackLUT = BuildSkiaMaskGammaLUT(0, SkiaLinuxGammaExponent, SkiaLinuxGammaContrast)

// QuantizeSkiaGammaExponent replicates SkScalerContextRec's 2.6 fixed-point
// quantization of the device gamma exponent (e.g. 1.2 -> floor(1.2*64)/64 = 76/64 = 1.1875).
func QuantizeSkiaGammaExponent(gamma float64) float64 {
	if gamma <= 0 {
		return 1.0
	}
	if gamma > 3.984375 {
		gamma = 3.984375
	}
	return math.Floor(gamma*64.0) / 64.0
}

// QuantizeSkiaGammaContrast replicates SkScalerContextRec's 8-bit quantization
// of the contrast factor in [0, 1] (e.g. 0.2 -> round(0.2*255)/255 = 51/255 = 0.2).
func QuantizeSkiaGammaContrast(contrast float64) float64 {
	if contrast < 0 {
		contrast = 0
	} else if contrast > 1 {
		contrast = 1
	}
	return math.Round(contrast*255.0) / 255.0
}

// BuildSkiaMaskGammaLUT constructs Skia's exact 256-byte SkTMaskGamma
// pre-blend lookup table (matching SkTMaskGamma_build_correcting_lut in
// Skia's src/core/SkMaskGamma.cpp) for an 8-bit foreground luminance value,
// gamma exponent, and contrast factor.
//
// Skia quantizes luminance into 8 buckets (R_LUM_BITS = 3, bucket = lum >> 5)
// and expands bucket b back to srcI = (b<<5) | (b<<2) | (b>>1) in [0..255].
// For black text (#000000, lum=0), src=0, dst=1, linSrc=0, linDst=1, so:
//
//	srca   = raw + (1 - raw) * contrast * raw
//	result = 1 - (1 - srca)^(1 / quantizedGamma)
func BuildSkiaMaskGammaLUT(lum uint8, gamma, contrast float64) [256]byte {
	var table [256]byte
	g := QuantizeSkiaGammaExponent(gamma)
	c := QuantizeSkiaGammaContrast(contrast)

	bucket := int(lum >> 5)
	srcI := (bucket << 5) | (bucket << 2) | (bucket >> 1)
	src := float64(srcI) / 255.0
	dst := 1.0 - src

	linSrc := math.Pow(src, g)
	linDst := math.Pow(dst, g)
	adjustedContrast := c * linDst
	invG := 1.0 / g

	table[0] = 0
	table[255] = 255
	for i := 1; i < 255; i++ {
		rawSrca := float64(i) / 255.0
		srca := rawSrca + (1.0-rawSrca)*adjustedContrast*rawSrca
		dsta := 1.0 - srca
		linOut := linSrc*srca + dsta*linDst
		if linOut < 0 {
			linOut = 0
		} else if linOut > 1 {
			linOut = 1
		}
		out := math.Pow(linOut, invG)
		var res float64
		if src == dst {
			res = srca
		} else {
			res = (out - dst) / (src - dst)
		}
		v := int(math.Round(res * 255.0))
		if v < 0 {
			v = 0
		} else if v > 255 {
			v = 255
		}
		table[i] = byte(v)
	}
	return table
}

// SkiaLinuxBlackMaskLUT returns the precomputed 256-byte SkMaskGamma lookup
// table for Linux Chromium black (#000000) text masks (SK_GAMMA_EXPONENT=1.2
// quantized to 76/64 = 1.1875, SK_GAMMA_CONTRAST=0.2).
func SkiaLinuxBlackMaskLUT() [256]byte {
	return defaultLinuxBlackLUT
}

// ApplySkiaMaskLUT applies a 256-byte SkMaskGamma lookup table to an 8-bit
// grayscale coverage buffer in place (matching Skia's sk_apply_lut_if).
func ApplySkiaMaskLUT(buf []byte, lut *[256]byte) {
	if lut == nil {
		return
	}
	for i, a := range buf {
		if a != 0 && a != 255 {
			buf[i] = lut[a]
		}
	}
}

// SkMulDiv255Round computes Skia's exact rounded byte multiplication:
// round(a * b / 255), matching Skia's SkMulDiv255Round(a, b).
func SkMulDiv255Round(a, b uint8) uint8 {
	prod := uint32(a)*uint32(b) + 128
	return uint8((prod + (prod >> 8)) >> 8)
}

// SkAlphaMulQ multiplies an 8-bit color component by a 0..256 scale factor,
// matching Skia's SkAlphaMul(c, scale) = (c * scale) >> 8.
func SkAlphaMulQ(c, scale uint32) uint32 {
	return (c * scale) >> 8
}

// SkiaSrcOverAlpha blends a source coverage alpha over a destination alpha
// using Skia's exact SkPMSrcOver / SkARGB32_Blitter formula:
// srcA + SkAlphaMul(dstA, SkAlpha255To256(255 - srcA)) = srcA + ((dstA * (256 - srcA)) >> 8).
func SkiaSrcOverAlpha(srcA, dstA uint8) uint8 {
	if dstA == 0 {
		return srcA
	}
	if srcA == 0 {
		return dstA
	}
	if srcA == 255 || dstA == 255 {
		return 255
	}
	sum := uint32(srcA) + SkAlphaMulQ(uint32(dstA), 256-uint32(srcA))
	if sum > 255 {
		return 255
	}
	return uint8(sum)
}

// FloatOutlineProvider is an optional interface that an api.Outline may
// implement to provide unrounded float32 pixel coordinates directly to
// Canvas2DRenderer / SkiaSuperScanRasterizer without 26.6 fixed-point
// quantization. Coordinates use the same axis convention as api.Outline:
// Y-up in font space for Canvas2DRenderer.RenderOutline, and bitmap-local
// Y-down for direct calls to SkiaSuperScanRasterizer.Render.
type FloatOutlineProvider interface {
	GetFloatPoints() [][2]float32
}

// SkiaSuperScanRasterizer implements Skia's exact Analytic Anti-Aliasing (AAA)
// scan converter used by Chromium's Fontations + SkScalerContext::GenerateImageFromPath
// pipeline (src/core/SkAnalyticEdge.cpp + src/core/SkScan_AAAPath.cpp):
//   - Edges use SkAnalyticEdge 16.16 fixed-point representation with 1/4-pixel
//     SnapY, quick_inverse/quick_div slope quantization, and combineVertical.
//   - Quadratic and cubic Beziers are chopped at Y-extrema (SkChopQuadAtYExtrema /
//     SkChopCubicAtYExtrema) and stepped via SkAnalyticQuadraticEdge /
//     SkAnalyticCubicEdge forward differencing with keepContinuous.
//   - Coverage is accumulated via SkScan_AAAPath's variable-step horizontal strips,
//     trapezoid_to_alpha / partial_triangle_to_alpha / compute_alpha_{above,below}_line,
//     and MaskAdditiveBlitter vs SafeRLEAdditiveBlitter (with snapAlpha for masks
//     exceeding 32px width or 1024 aligned bytes).
//
// It is completely stateless and safe for concurrent use across goroutines.
type SkiaSuperScanRasterizer struct {
	monoFallback *SmoothRasterizer
}

// NewSkiaSuperScanRasterizer creates a Skia-compatible analytic path rasterizer.
func NewSkiaSuperScanRasterizer() *SkiaSuperScanRasterizer {
	fb := NewSmoothRasterizer()
	fb.SetFreeTypeFillRule(true)
	return &SkiaSuperScanRasterizer{monoFallback: fb}
}

// SetLCDFilter delegates LCD filter configuration to the fallback smooth rasterizer.
func (r *SkiaSuperScanRasterizer) SetLCDFilter(filterType int) {
	if r != nil && r.monoFallback != nil {
		r.monoFallback.SetLCDFilter(filterType)
	}
}

// Render rasterizes an outline (in bitmap-local Y-down 26.6 coordinates where
// Y in [0, rows*64] maps to bitmap rows [0 .. rows-1]) into bitmap. If outline
// implements FloatOutlineProvider and provides float32 coordinates, those are
// consumed directly without 26.6 truncation.
func (r *SkiaSuperScanRasterizer) Render(outline api.Outline, bitmap api.Bitmap) error {
	if outline == nil || bitmap == nil {
		return nil
	}
	w := bitmap.GetWidth()
	h := bitmap.GetRows()
	if w <= 0 || h <= 0 {
		return nil
	}
	if bitmap.GetPixelMode() != api.MODE_GRAY {
		if r.monoFallback != nil {
			return r.monoFallback.Render(outline, bitmap)
		}
		fb := NewSmoothRasterizer()
		fb.SetFreeTypeFillRule(true)
		return fb.Render(outline, bitmap)
	}
	if w > skMaxBitmapDim || h > skMaxBitmapDim {
		return ErrSkiaBitmapTooLarge
	}

	tags := outline.GetTags()
	contours := outline.GetContours()
	if len(contours) == 0 {
		return nil
	}

	if fp, ok := outline.(FloatOutlineProvider); ok {
		if fpts := fp.GetFloatPoints(); len(fpts) > 0 {
			return r.RenderFloat(fpts, tags, contours, bitmap)
		}
	}

	pts := outline.GetPoints()
	if len(pts) == 0 {
		return nil
	}

	fpts := make([][2]float32, len(pts))
	for i, p := range pts {
		fpts[i] = [2]float32{float32(p.X) * (1.0 / 64.0), float32(p.Y) * (1.0 / 64.0)}
	}
	return r.RenderFloat(fpts, tags, contours, bitmap)
}

// RenderFloat rasterizes bitmap-local Y-down float32 outline points into an
// 8-bit grayscale bitmap using Skia's exact SkAnalyticEdge + SkScan_AAAPath
// algorithm.
func (r *SkiaSuperScanRasterizer) RenderFloat(pts [][2]float32, tags []byte, contours []int, bitmap api.Bitmap) error {
	if bitmap == nil {
		return nil
	}
	w := bitmap.GetWidth()
	h := bitmap.GetRows()
	if w <= 0 || h <= 0 {
		return nil
	}
	if w > skMaxBitmapDim || h > skMaxBitmapDim {
		return ErrSkiaBitmapTooLarge
	}
	pitch := bitmap.GetPitch()
	buf := bitmap.GetBuffer()
	if pitch < w || len(buf) < (h-1)*pitch+w {
		return nil
	}
	for y := 0; y < h; y++ {
		clear(buf[y*pitch : y*pitch+w])
	}
	if len(pts) == 0 || len(contours) == 0 {
		return nil
	}

	// Validate finite coordinates and compute path control-point bounds ir = path.bounds().roundOut(),
	// matching SkScan::AntiFillPath.
	if !skIsFinite32(pts[0][0]) || !skIsFinite32(pts[0][1]) {
		return nil
	}
	minX, minY := pts[0][0], pts[0][1]
	maxX, maxY := minX, minY
	for i := 1; i < len(pts); i++ {
		px, py := pts[i][0], pts[i][1]
		if !skIsFinite32(px) || !skIsFinite32(py) {
			return nil
		}
		if px < minX {
			minX = px
		}
		if px > maxX {
			maxX = px
		}
		if py < minY {
			minY = py
		}
		if py > maxY {
			maxY = py
		}
	}
	if maxX <= 0 || minX >= float32(w) || maxY <= 0 || minY >= float32(h) {
		return nil
	}
	irLeft := int(math.Floor(float64(skClampFloat32(minX, -skMaxBoundsCoord, skMaxBoundsCoord))))
	irTop := int(math.Floor(float64(skClampFloat32(minY, -skMaxBoundsCoord, skMaxBoundsCoord))))
	irRight := int(math.Ceil(float64(skClampFloat32(maxX, -skMaxBoundsCoord, skMaxBoundsCoord))))
	irBottom := int(math.Ceil(float64(skClampFloat32(maxY, -skMaxBoundsCoord, skMaxBoundsCoord))))
	if irLeft >= irRight || irTop >= irBottom {
		return nil
	}

	// Clip bounds [0, 0, w, h].
	if irRight <= 0 || irLeft >= w || irBottom <= 0 || irTop >= h {
		return nil
	}

	// Determine whether Skia uses MaskAdditiveBlitter vs SafeRLEAdditiveBlitter
	// (SkScan_AAAPath.cpp MaskAdditiveBlitter::CanHandleRect(ir)).
	irW := irRight - irLeft
	irH := irBottom - irTop
	isUsingMask := skCanHandleMaskRect(irW, irH)

	// Fast path matching SkScan::AAAFillPath -> try_blit_fat_anti_rect
	// (SkScan_AAAPath.cpp lines 1744-1790): when MaskAdditiveBlitter would be
	// used and the path is an axis-aligned rectangle whose clipped rounded-out
	// width is >= 3, Skia calls SkBlitter::blitFatAntiRect directly without
	// 1/4-px SnapY quantization.
	if isUsingMask {
		if rx0, ry0, rx1, ry1, isRect := skPathIsAxisAlignedRect(pts, tags, contours); isRect {
			if rx0 < 0 {
				rx0 = 0
			}
			if ry0 < 0 {
				ry0 = 0
			}
			if rx1 > float32(w) {
				rx1 = float32(w)
			}
			if ry1 > float32(h) {
				ry1 = float32(h)
			}
			if rx0 < rx1 && ry0 < ry1 {
				bLeft := int(math.Floor(float64(rx0)))
				bRight := int(math.Ceil(float64(rx1)))
				if bRight-bLeft >= 3 {
					skBlitFatAntiRect(buf, w, h, pitch, rx0, ry0, rx1, ry1)
					return nil
				}
			} else {
				return nil
			}
		}
	}

	isConvex := skPathIsConvex(pts, tags, contours)

	// Build SkAnalyticEdges from contours (chopping quads/cubics at Y extrema).
	edges := buildSkAnalyticEdges(pts, tags, contours, !isConvex)
	if len(edges) == 0 {
		return nil
	}

	// Sort edges by (fUpperY, fX, fDX) and link them into a doubly-linked list
	// with headEdge / tailEdge sentinels matching SkScan_AAAPath.cpp.
	list := make([]*skAnalyticEdge, len(edges))
	for i := range edges {
		list[i] = &edges[i]
	}
	sort.SliceStable(list, func(i, j int) bool {
		return skCompareAnalyticEdges(list[i], list[j])
	})
	for i := 1; i < len(list); i++ {
		list[i-1].fNext = list[i]
		list[i].fPrev = list[i-1]
	}

	headEdge := skAnalyticEdge{
		fNext:   list[0],
		fUpperY: skMinS32,
		fLowerY: skMinS32,
		fX:      skMinS32,
		fUpperX: skMinS32,
		fDX:     0,
		fDY:     skMaxS32,
	}
	list[0].fPrev = &headEdge

	tailEdge := skAnalyticEdge{
		fPrev:   list[len(list)-1],
		fUpperY: skMaxS32,
		fLowerY: skMaxS32,
		fX:      skMaxS32,
		fUpperX: skMaxS32,
		fDX:     0,
		fDY:     skMaxS32,
	}
	list[len(list)-1].fNext = &tailEdge

	startY := irTop
	stopY := irBottom
	if startY < 0 {
		startY = 0
	}
	if stopY > h {
		stopY = h
	}
	if startY >= stopY {
		return nil
	}

	leftBound := int32(0)
	rightBound := skIntToFixed(w)
	if isUsingMask {
		if irLeft > 0 && irLeft < w {
			if lb := skIntToFixed(irLeft); lb > leftBound {
				leftBound = lb
			}
		}
		if irRight > 0 && irRight < w {
			if rb := skIntToFixed(irRight); rb < rightBound {
				rightBound = rb
			}
		}
	}

	// Clip intersection bounds for SafeRLEAdditiveBlitter / RunBasedAdditiveBlitter.
	sectLeft := irLeft
	if sectLeft < 0 {
		sectLeft = 0
	}
	sectRight := irRight
	if sectRight > w {
		sectRight = w
	}
	sectTop := startY
	sectWidth := sectRight - sectLeft
	if sectWidth <= 0 {
		return nil
	}

	blitter := skAAABlitter{
		buf:         buf,
		w:           w,
		h:           h,
		pitch:       pitch,
		isUsingMask: isUsingMask,
		rleLeft:     sectLeft,
		rleWidth:    sectWidth,
		rleTop:      sectTop,
		rleCurrY:    sectTop - 1,
	}
	if !isUsingMask {
		blitter.rleAlpha = make([]uint8, sectWidth)
	}

	if isConvex && len(list) >= 2 && irTop >= 0 {
		skAAAWalkConvexEdges(&headEdge, &blitter, startY, stopY, leftBound, rightBound, isUsingMask)
	} else {
		skipIntersect := skPathPointCount(pts, tags, contours) > (stopY-startY)*2
		skAAAWalkEdges(&headEdge, &tailEdge, &blitter, startY, stopY, leftBound, rightBound, isUsingMask, skipIntersect)
	}
	blitter.flush()
	return nil
}

// ============================================================================
// Skia SkFixed / SkFDot6 / SkAnalyticEdge / SkScan_AAAPath exact port
// ============================================================================

const (
	skFixed1          int32 = 1 << 16
	skFixedHalf       int32 = 1 << 15
	skMaxS32          int32 = 0x7FFFFFFF
	skMinS32          int32 = -0x7FFFFFFF
	skDefaultAccuracy       = 2
	skInverseTableSz  int32 = 1024 // SK_FDot6One * 16
	skMaxCoeffShift         = 6

	skMaskMaxWidth   = 32
	skMaskMaxStorage = 1024
)

func skPathPointCount(pts [][2]float32, tags []byte, contours []int) int {
	const (
		tagOnCurve = 0x01
		tagCubic   = 0x02
	)
	isOn := func(idx int) bool {
		if idx >= len(tags) {
			return true
		}
		return tags[idx]&tagOnCurve != 0
	}
	isCubic := func(idx int) bool {
		if idx >= len(tags) {
			return false
		}
		return tags[idx]&tagCubic != 0
	}
	count := 0
	start := 0
	for _, end := range contours {
		if end < start || end >= len(pts) {
			if end >= 0 && end < len(pts) {
				start = end + 1
			}
			continue
		}
		n := end - start + 1
		if n < 2 {
			start = end + 1
			continue
		}
		var cur [2]float32
		var iStart int
		if isOn(start) {
			cur = pts[start]
			iStart = 1
		} else if isOn(end) {
			cur = pts[end]
			iStart = 0
		} else {
			cur = [2]float32{(pts[start][0] + pts[end][0]) * 0.5, (pts[start][1] + pts[end][1]) * 0.5}
			iStart = 0
		}
		startPt := cur
		count++ // moveTo
		for k := iStart; k < n; k++ {
			idx := start + k
			p := pts[idx]
			if isOn(idx) {
				if (k != n-1 || p[0] != startPt[0] || p[1] != startPt[1]) && (p[0] != cur[0] || p[1] != cur[1]) {
					count++ // non-degenerate lineTo
				}
				cur = p
				continue
			}
			if isCubic(idx) {
				idx3 := start + ((k + 2) % n)
				count += 3 // cubicTo
				cur = pts[idx3]
				k += 2
				continue
			}
			nextIdx := start + ((k + 1) % n)
			np := pts[nextIdx]
			if isOn(nextIdx) {
				count += 2 // quadTo
				cur = np
				k++
			} else {
				count += 2 // quadTo implied midpoint
				cur = [2]float32{(p[0] + np[0]) * 0.5, (p[1] + np[1]) * 0.5}
			}
		}
		start = end + 1
	}
	return count
}

func skCanHandleMaskRect(width, height int) bool {
	if width <= 0 || height <= 0 || width > skMaskMaxWidth {
		return false
	}
	rb := int64((width + 3) &^ 3)
	return rb*int64(height) <= skMaskMaxStorage
}

func skAbs32(x int32) int32 {
	if x < 0 {
		return -x
	}
	return x
}

func sk32SatAdd(a, b int32) int32 {
	s := int64(a) + int64(b)
	if s > int64(skMaxS32) {
		return skMaxS32
	}
	if s < int64(skMinS32) {
		return skMinS32
	}
	return int32(s)
}

func skIntToFixed(n int) int32 {
	return int32(uint32(n) << 16)
}

func skFixedFloorToInt(x int32) int {
	return int(x >> 16)
}

func skFixedCeilToInt(x int32) int {
	return int((x + skFixed1 - 1) >> 16)
}

func skFixedRoundToInt(x int32) int {
	return int((x + skFixedHalf) >> 16)
}

func skFixedFloorToFixed(x int32) int32 {
	return int32(uint32(x) & 0xFFFF0000)
}

func skFixedCeilToFixed(x int32) int32 {
	return int32(uint32(x+skFixed1-1) & 0xFFFF0000)
}

func skFixedRoundToFixed(x int32) int32 {
	return int32(uint32(x+skFixedHalf) & 0xFFFF0000)
}

func skFixedMul(a, b int32) int32 {
	return int32((int64(a) * int64(b)) >> 16)
}

func skFixedDiv(numer, denom int32) int32 {
	if denom == 0 {
		if numer < 0 {
			return skMinS32
		}
		return skMaxS32
	}
	q := (int64(numer) << 16) / int64(denom)
	if q > int64(skMaxS32) {
		return skMaxS32
	}
	if q < int64(skMinS32) {
		return skMinS32
	}
	return int32(q)
}

func skFDot6Div(a, b int32) int32 {
	return skFixedDiv(a, b)
}

func skFixedToFDot6(x int32) int32 {
	return x >> 10
}

func skFDot6ToFixed(x int32) int32 {
	return int32(uint32(x) << 10)
}

func skFDot6ToFixedDiv2(x int32) int32 {
	return int32(uint32(x) << 9)
}

func skFDot6Round(x int32) int32 {
	return (x + 32) >> 6
}

func skSnapY(y int32) int32 {
	return int32(((uint32(y) + uint32(skFixed1>>(skDefaultAccuracy+1))) >> (16 - skDefaultAccuracy)) << (16 - skDefaultAccuracy))
}

// skQuickInverse matches SkAnalyticEdge.cpp's 1025-entry quick_inverse lookup
// table bit-for-bit: table[1024 - k] = -(1 << 22) / k.
func skQuickInverse(x int32) int32 {
	if x == 0 {
		return 0
	}
	return (1 << 22) / x
}

// skQuickDiv matches SkAnalyticEdge.cpp quick_div(SkFDot6 a, SkFDot6 b).
func skQuickDiv(a, b int32) int32 {
	const (
		kMinBits = 3
		kMaxBits = 31
		kMaxAbsA = 1 << (kMaxBits - (22 - kMinBits)) // 4096
	)
	absA := skAbs32(a)
	absB := skAbs32(b)
	if absB >= (1<<kMinBits) && absB < skInverseTableSz && absA < kMaxAbsA {
		return (a * skQuickInverse(b)) >> 6
	}
	return skFDot6Div(a, b)
}

func skCheapDistance(dx, dy int32) int32 {
	dx = skAbs32(dx)
	dy = skAbs32(dy)
	if dx > dy {
		return dx + (dy >> 1)
	}
	return dy + (dx >> 1)
}

func skDiffToShift(dx, dy int32, shiftAA int) int {
	dist := skCheapDistance(dx, dy)
	dist = (dist + (1 << (2 + shiftAA))) >> (3 + shiftAA)
	return (32 - bits.LeadingZeros32(uint32(dist))) >> 1
}

type skPoint struct {
	x, y float32
}

type skEdgeType int8

const (
	skEdgeLine  skEdgeType = 0
	skEdgeQuad  skEdgeType = 1
	skEdgeCubic skEdgeType = 2
)

type skAnalyticEdge struct {
	fNext *skAnalyticEdge
	fPrev *skAnalyticEdge

	fX      int32
	fDX     int32
	fUpperX int32
	fY      int32
	fUpperY int32
	fLowerY int32
	fDY     int32

	fEdgeType     skEdgeType
	fCurveCount   int8
	fCurveShift   uint8
	fToFixedShift uint8
	fWinding      int8 // +1 CW, -1 CCW

	// Quadratic forward-differencing state
	fQx, fQy         int32
	fQDx, fQDy       int32
	fQDDx, fQDDy     int32
	fQLastX, fQLastY int32
	fSnappedX        int32
	fSnappedY        int32

	// Cubic forward-differencing state
	fCx, fCy         int32
	fCDx, fCDy       int32
	fCDDx, fCDDy     int32
	fCDDDx, fCDDDy   int32
	fCLastX, fCLastY int32
}

func (e *skAnalyticEdge) goY(y int32) {
	if y == e.fY+skFixed1 {
		e.fX = sk32SatAdd(e.fX, e.fDX)
		e.fY = y
	} else if y != e.fY {
		v := int64(e.fUpperX) + ((int64(e.fDX) * int64(y-e.fUpperY)) >> 16)
		if v > int64(skMaxS32) {
			e.fX = skMaxS32
		} else if v < int64(skMinS32) {
			e.fX = skMinS32
		} else {
			e.fX = int32(v)
		}
		e.fY = y
	}
}

func (e *skAnalyticEdge) goYShift(y int32, yShift int) {
	e.fY = y
	e.fX = sk32SatAdd(e.fX, e.fDX>>yShift)
}

func (e *skAnalyticEdge) setLine(p0, p1 skPoint) bool {
	if !skIsFinite32(p0.x) || !skIsFinite32(p0.y) || !skIsFinite32(p1.x) || !skIsFinite32(p1.y) {
		return false
	}
	const multiplier = float32(1 << skDefaultAccuracy)
	x0 := skFDot6ToFixed(int32(skClampFloat32(p0.x, -skMaxEdgeCoord, skMaxEdgeCoord)*multiplier*64.0)) >> skDefaultAccuracy
	y0 := skSnapY(skFDot6ToFixed(int32(skClampFloat32(p0.y, -skMaxEdgeCoord, skMaxEdgeCoord)*multiplier*64.0)) >> skDefaultAccuracy)
	x1 := skFDot6ToFixed(int32(skClampFloat32(p1.x, -skMaxEdgeCoord, skMaxEdgeCoord)*multiplier*64.0)) >> skDefaultAccuracy
	y1 := skSnapY(skFDot6ToFixed(int32(skClampFloat32(p1.y, -skMaxEdgeCoord, skMaxEdgeCoord)*multiplier*64.0)) >> skDefaultAccuracy)

	winding := int8(1)
	if y0 > y1 {
		x0, x1 = x1, x0
		y0, y1 = y1, y0
		winding = -1
	}

	dy := skFixedToFDot6(y1 - y0)
	if dy == 0 {
		return false
	}
	dx := skFixedToFDot6(x1 - x0)
	slope := skQuickDiv(dx, dy)
	absSlope := skAbs32(slope)

	e.fX = x0
	e.fDX = slope
	e.fUpperX = x0
	e.fY = y0
	e.fUpperY = y0
	e.fLowerY = y1
	if dx == 0 || slope == 0 {
		e.fDY = skMaxS32
	} else if absSlope < skInverseTableSz {
		e.fDY = skQuickInverse(absSlope)
	} else {
		e.fDY = skAbs32(skQuickDiv(dy, dx))
	}
	e.fEdgeType = skEdgeLine
	e.fCurveCount = 0
	e.fWinding = winding
	e.fCurveShift = 0
	return true
}

func (e *skAnalyticEdge) updateLine(x0, y0, x1, y1, slope int32) bool {
	if y0 > y1 {
		x0, x1 = x1, x0
		y0, y1 = y1, y0
		e.fWinding = -e.fWinding
	}
	dx := skFixedToFDot6(x1 - x0)
	dy := skFixedToFDot6(y1 - y0)
	if dy == 0 {
		return false
	}
	absSlope := skAbs32(skFixedToFDot6(slope))
	e.fX = x0
	e.fDX = slope
	e.fUpperX = x0
	e.fY = y0
	e.fUpperY = y0
	e.fLowerY = y1
	if dx == 0 || slope == 0 {
		e.fDY = skMaxS32
	} else if absSlope < skInverseTableSz {
		e.fDY = skQuickInverse(absSlope)
	} else {
		e.fDY = skAbs32(skQuickDiv(dy, dx))
	}
	return true
}

func (e *skAnalyticEdge) keepQuadContinuous() {
	e.fSnappedX = e.fX
	e.fSnappedY = e.fY
}

func (e *skAnalyticEdge) keepCubicContinuous() {
	e.fCx = e.fX
	e.fSnappedY = e.fY
}

func (e *skAnalyticEdge) setQuadraticWithoutUpdate(pts [3]skPoint, shift int) bool {
	for i := range pts {
		if !skIsFinite32(pts[i].x) || !skIsFinite32(pts[i].y) {
			return false
		}
	}
	scale := float32(int32(1) << (shift + 6))
	x0 := int32(skClampFloat32(pts[0].x, -skMaxEdgeCoord, skMaxEdgeCoord) * scale)
	y0 := int32(skClampFloat32(pts[0].y, -skMaxEdgeCoord, skMaxEdgeCoord) * scale)
	x1 := int32(skClampFloat32(pts[1].x, -skMaxEdgeCoord, skMaxEdgeCoord) * scale)
	y1 := int32(skClampFloat32(pts[1].y, -skMaxEdgeCoord, skMaxEdgeCoord) * scale)
	x2 := int32(skClampFloat32(pts[2].x, -skMaxEdgeCoord, skMaxEdgeCoord) * scale)
	y2 := int32(skClampFloat32(pts[2].y, -skMaxEdgeCoord, skMaxEdgeCoord) * scale)

	winding := int8(1)
	if y0 > y2 {
		x0, x2 = x2, x0
		y0, y2 = y2, y0
		winding = -1
	}

	top := skFDot6Round(y0)
	bot := skFDot6Round(y2)
	if top == bot {
		return false
	}

	dx := ((x1 << 1) - x0 - x2) >> 2
	dy := ((y1 << 1) - y0 - y2) >> 2
	shift = skDiffToShift(dx, dy, shift)
	if shift == 0 {
		shift = 1
	} else if shift > skMaxCoeffShift {
		shift = skMaxCoeffShift
	}

	e.fWinding = winding
	e.fEdgeType = skEdgeQuad
	e.fCurveCount = int8(1 << shift)
	e.fCurveShift = uint8(shift - 1)

	A := skFDot6ToFixedDiv2(x0 - x1 - x1 + x2)
	B := skFDot6ToFixed(x1 - x0)
	e.fQx = skFDot6ToFixed(x0)
	e.fQDx = B + (A >> shift)
	e.fQDDx = A >> (shift - 1)

	A = skFDot6ToFixedDiv2(y0 - y1 - y1 + y2)
	B = skFDot6ToFixed(y1 - y0)
	e.fQy = skFDot6ToFixed(y0)
	e.fQDy = B + (A >> shift)
	e.fQDDy = A >> (shift - 1)

	e.fQLastX = skFDot6ToFixed(x2)
	e.fQLastY = skFDot6ToFixed(y2)
	return true
}

func (e *skAnalyticEdge) setQuadratic(pts [3]skPoint) bool {
	if !e.setQuadraticWithoutUpdate(pts, skDefaultAccuracy) {
		return false
	}
	e.fQx >>= skDefaultAccuracy
	e.fQy >>= skDefaultAccuracy
	e.fQDx >>= skDefaultAccuracy
	e.fQDy >>= skDefaultAccuracy
	e.fQDDx >>= skDefaultAccuracy
	e.fQDDy >>= skDefaultAccuracy
	e.fQLastX >>= skDefaultAccuracy
	e.fQLastY >>= skDefaultAccuracy
	e.fQy = skSnapY(e.fQy)
	e.fQLastY = skSnapY(e.fQLastY)

	e.fEdgeType = skEdgeQuad
	e.fSnappedX = e.fQx
	e.fSnappedY = e.fQy
	return e.updateQuadratic()
}

func (e *skAnalyticEdge) updateQuadratic() bool {
	success := false
	count := int(e.fCurveCount)
	oldx := e.fQx
	oldy := e.fQy
	dx := e.fQDx
	dy := e.fQDy
	var newx, newy, newSnappedX, newSnappedY int32
	shift := int(e.fCurveShift)

	for {
		var slope int32
		count--
		if count > 0 {
			newx = oldx + (dx >> shift)
			newy = oldy + (dy >> shift)
			if skAbs32(dy>>shift) >= skFixed1*2 && (int64(skAbs32(dy))<<6) > int64(skAbs32(dx)) {
				diffY := skFixedToFDot6(newy - e.fSnappedY)
				if diffY != 0 {
					slope = skQuickDiv(skFixedToFDot6(newx-e.fSnappedX), diffY)
				} else {
					slope = skMaxS32
				}
				newSnappedY = skFixedRoundToFixed(newy)
				if e.fQLastY < newSnappedY {
					newSnappedY = e.fQLastY
				}
				newSnappedX = newx - skFixedMul(slope, newy-newSnappedY)
			} else {
				newSnappedY = skSnapY(newy)
				if e.fQLastY < newSnappedY {
					newSnappedY = e.fQLastY
				}
				newSnappedX = newx
				diffY := skFixedToFDot6(newSnappedY - e.fSnappedY)
				if diffY != 0 {
					slope = skQuickDiv(skFixedToFDot6(newx-e.fSnappedX), diffY)
				} else {
					slope = skMaxS32
				}
			}
			dx += e.fQDDx
			dy += e.fQDDy
		} else {
			newx = e.fQLastX
			newy = e.fQLastY
			newSnappedY = newy
			newSnappedX = newx
			diffY := skFixedToFDot6(newy - e.fSnappedY)
			if diffY != 0 {
				slope = skQuickDiv(skFixedToFDot6(newx-e.fSnappedX), diffY)
			} else {
				slope = skMaxS32
			}
		}
		if slope < skMaxS32 {
			success = e.updateLine(e.fSnappedX, e.fSnappedY, newSnappedX, newSnappedY, slope)
		}
		oldx = newx
		oldy = newy
		if count <= 0 || success {
			break
		}
	}

	e.fQx = newx
	e.fQy = newy
	e.fQDx = dx
	e.fQDy = dy
	e.fSnappedX = newSnappedX
	e.fSnappedY = newSnappedY
	e.fCurveCount = int8(count)
	return success
}

func skCubicDeltaFromLine(a, b, c, d int32) int32 {
	a64, b64, c64, d64 := int64(a), int64(b), int64(c), int64(d)
	oneThird := ((a64*8 - b64*15 + 6*c64 + d64) * 19) >> 9
	twoThird := ((a64 + 6*b64 - c64*15 + d64*8) * 19) >> 9
	if oneThird < 0 {
		oneThird = -oneThird
	}
	if twoThird < 0 {
		twoThird = -twoThird
	}
	m := oneThird
	if twoThird > m {
		m = twoThird
	}
	if m > int64(skMaxS32) {
		return skMaxS32
	}
	return int32(m)
}

func (e *skAnalyticEdge) setCubicWithoutUpdate(pts [4]skPoint, shift int) bool {
	for i := range pts {
		if !skIsFinite32(pts[i].x) || !skIsFinite32(pts[i].y) {
			return false
		}
	}
	scale := float32(int32(1) << (shift + 6))
	x0 := int32(skClampFloat32(pts[0].x, -skMaxEdgeCoord, skMaxEdgeCoord) * scale)
	y0 := int32(skClampFloat32(pts[0].y, -skMaxEdgeCoord, skMaxEdgeCoord) * scale)
	x1 := int32(skClampFloat32(pts[1].x, -skMaxEdgeCoord, skMaxEdgeCoord) * scale)
	y1 := int32(skClampFloat32(pts[1].y, -skMaxEdgeCoord, skMaxEdgeCoord) * scale)
	x2 := int32(skClampFloat32(pts[2].x, -skMaxEdgeCoord, skMaxEdgeCoord) * scale)
	y2 := int32(skClampFloat32(pts[2].y, -skMaxEdgeCoord, skMaxEdgeCoord) * scale)
	x3 := int32(skClampFloat32(pts[3].x, -skMaxEdgeCoord, skMaxEdgeCoord) * scale)
	y3 := int32(skClampFloat32(pts[3].y, -skMaxEdgeCoord, skMaxEdgeCoord) * scale)

	winding := int8(1)
	if y0 > y3 {
		x0, x3 = x3, x0
		x1, x2 = x2, x1
		y0, y3 = y3, y0
		y1, y2 = y2, y1
		winding = -1
	}

	top := skFDot6Round(y0)
	bot := skFDot6Round(y3)
	if top == bot {
		return false
	}

	dx := skCubicDeltaFromLine(x0, x1, x2, x3)
	dy := skCubicDeltaFromLine(y0, y1, y2, y3)
	shift = skDiffToShift(dx, dy, 2) + 1
	if shift > skMaxCoeffShift {
		shift = skMaxCoeffShift
	}

	upShift := 6
	downShift := shift + upShift - 10
	if downShift < 0 {
		downShift = 0
		upShift = 10 - shift
	}

	e.fWinding = winding
	e.fEdgeType = skEdgeCubic
	e.fCurveCount = int8(-1 << shift)
	e.fCurveShift = uint8(shift)
	e.fToFixedShift = uint8(downShift)

	B := int32(uint32(3*(x1-x0)) << upShift)
	C := int32(uint32(3*(x0-x1-x1+x2)) << upShift)
	D := int32(uint32(x3+3*(x1-x2)-x0) << upShift)

	e.fCx = skFDot6ToFixed(x0)
	e.fCDx = B + (C >> shift) + (D >> (2 * shift))
	e.fCDDx = int32(2*int64(C) + ((3 * int64(D)) >> (shift - 1)))
	e.fCDDDx = int32((3 * int64(D)) >> (shift - 1))

	B = int32(uint32(3*(y1-y0)) << upShift)
	C = int32(uint32(3*(y0-y1-y1+y2)) << upShift)
	D = int32(uint32(y3+3*(y1-y2)-y0) << upShift)

	e.fCy = skFDot6ToFixed(y0)
	e.fCDy = B + (C >> shift) + (D >> (2 * shift))
	e.fCDDy = int32(2*int64(C) + ((3 * int64(D)) >> (shift - 1)))
	e.fCDDDy = int32((3 * int64(D)) >> (shift - 1))

	e.fCLastX = skFDot6ToFixed(x3)
	e.fCLastY = skFDot6ToFixed(y3)
	return true
}

func (e *skAnalyticEdge) setCubic(pts [4]skPoint) bool {
	if !e.setCubicWithoutUpdate(pts, skDefaultAccuracy) {
		return false
	}
	e.fCx >>= skDefaultAccuracy
	e.fCy >>= skDefaultAccuracy
	e.fCDx >>= skDefaultAccuracy
	e.fCDy >>= skDefaultAccuracy
	e.fCDDx >>= skDefaultAccuracy
	e.fCDDy >>= skDefaultAccuracy
	e.fCDDDx >>= skDefaultAccuracy
	e.fCDDDy >>= skDefaultAccuracy
	e.fCLastX >>= skDefaultAccuracy
	e.fCLastY >>= skDefaultAccuracy
	e.fCy = skSnapY(e.fCy)
	e.fSnappedY = e.fCy
	e.fCLastY = skSnapY(e.fCLastY)
	e.fEdgeType = skEdgeCubic
	return e.updateCubic()
}

func (e *skAnalyticEdge) updateCubic() bool {
	success := false
	count := int(e.fCurveCount)
	oldx := e.fCx
	oldy := e.fCy
	var newx, newy int32
	ddshift := int(e.fCurveShift)
	dshift := int(e.fToFixedShift)

	for {
		count++
		if count < 0 {
			newx = oldx + (e.fCDx >> dshift)
			e.fCDx += e.fCDDx >> ddshift
			e.fCDDx += e.fCDDDx

			newy = oldy + (e.fCDy >> dshift)
			e.fCDy += e.fCDDy >> ddshift
			e.fCDDy += e.fCDDDy
		} else {
			newx = e.fCLastX
			newy = e.fCLastY
		}

		if newy < oldy {
			newy = oldy
		}

		newSnappedY := skSnapY(newy)
		if e.fCLastY < newSnappedY {
			newSnappedY = e.fCLastY
			count = 0
		}

		var slope int32
		diffY := skFixedToFDot6(newSnappedY - e.fSnappedY)
		if diffY == 0 {
			slope = skMaxS32
		} else {
			slope = skFDot6Div(skFixedToFDot6(newx-oldx), diffY)
		}

		success = e.updateLine(oldx, e.fSnappedY, newx, newSnappedY, slope)
		oldx = newx
		oldy = newy
		e.fSnappedY = newSnappedY
		if count >= 0 || success {
			break
		}
	}

	e.fCx = newx
	e.fCy = newy
	e.fCurveCount = int8(count)
	return success
}

// ============================================================================
// SkGeometry Y-extrema chopping (exact float32 port of SkGeometry.cpp)
// ============================================================================

func skIsNotMonotonic(a, b, c float32) bool {
	ab := a - b
	bc := b - c
	if ab < 0 {
		bc = -bc
	}
	return ab == 0 || bc < 0
}

func skValidUnitDivide32(numer, denom float32) (float32, bool) {
	if numer < 0 {
		numer = -numer
		denom = -denom
	}
	if denom == 0 || numer == 0 || numer >= denom {
		return 0, false
	}
	r := numer / denom
	if math.IsNaN(float64(r)) || r == 0 || r >= 1 {
		return 0, false
	}
	return r, true
}

func skValidUnitDivide64(numer, denom float64) (float32, bool) {
	if numer < 0 {
		numer = -numer
		denom = -denom
	}
	if denom == 0 || numer == 0 || numer >= denom {
		return 0, false
	}
	r := float32(numer / denom)
	if math.IsNaN(float64(r)) || r == 0 || r >= 1 {
		return 0, false
	}
	return r, true
}

func skChopQuadAt(src [3]skPoint, t float32) (dst [5]skPoint) {
	p01 := skPoint{src[0].x + (src[1].x-src[0].x)*t, src[0].y + (src[1].y-src[0].y)*t}
	p12 := skPoint{src[1].x + (src[2].x-src[1].x)*t, src[1].y + (src[2].y-src[1].y)*t}
	dst[0] = src[0]
	dst[1] = p01
	dst[2] = skPoint{p01.x + (p12.x-p01.x)*t, p01.y + (p12.y-p01.y)*t}
	dst[3] = p12
	dst[4] = src[2]
	return dst
}

func skChopQuadAtYExtrema(src [3]skPoint) (dst [5]skPoint, count int) {
	a, b, c := src[0].y, src[1].y, src[2].y
	if skIsNotMonotonic(a, b, c) {
		if t, ok := skValidUnitDivide32(a-b, a-b-b+c); ok {
			dst = skChopQuadAt(src, t)
			dst[1].y = dst[2].y
			dst[3].y = dst[2].y
			return dst, 1
		}
		if math.Abs(float64(a-b)) < math.Abs(float64(b-c)) {
			b = a
		} else {
			b = c
		}
	}
	dst[0] = skPoint{src[0].x, a}
	dst[1] = skPoint{src[1].x, b}
	dst[2] = skPoint{src[2].x, c}
	return dst, 0
}

func skFindUnitQuadRoots(A, B, C float32) (roots [2]float32, count int) {
	if math.IsNaN(float64(A)) || math.IsInf(float64(A), 0) ||
		math.IsNaN(float64(B)) || math.IsInf(float64(B), 0) ||
		math.IsNaN(float64(C)) || math.IsInf(float64(C), 0) {
		return roots, -1
	}
	if A == 0 {
		if r, ok := skValidUnitDivide32(-C, B); ok {
			roots[0] = r
			return roots, 1
		}
		return roots, 0
	}
	dr := float64(B)*float64(B) - 4*float64(A)*float64(C)
	if dr < 0 {
		return roots, 0
	}
	dr = math.Sqrt(dr)
	var dQ float64
	if B < 0 {
		dQ = -(float64(B) - dr) * 0.5
	} else {
		dQ = -(float64(B) + dr) * 0.5
	}
	if r, ok := skValidUnitDivide64(dQ, float64(A)); ok {
		roots[count] = r
		count++
	}
	if r, ok := skValidUnitDivide64(float64(C), dQ); ok {
		roots[count] = r
		count++
	}
	if count == 2 {
		if roots[0] > roots[1] {
			roots[0], roots[1] = roots[1], roots[0]
		} else if roots[0] == roots[1] {
			count = 1
		}
	}
	return roots, count
}

func skMixPt(a, b skPoint, t float32) skPoint {
	return skPoint{(b.x-a.x)*t + a.x, (b.y-a.y)*t + a.y}
}

func skChopCubicAt1(src [4]skPoint, t float32) (dst [7]skPoint) {
	if t == 1 {
		dst[0], dst[1], dst[2], dst[3] = src[0], src[1], src[2], src[3]
		dst[4], dst[5], dst[6] = src[3], src[3], src[3]
		return dst
	}
	ab := skMixPt(src[0], src[1], t)
	bc := skMixPt(src[1], src[2], t)
	cd := skMixPt(src[2], src[3], t)
	abc := skMixPt(ab, bc, t)
	bcd := skMixPt(bc, cd, t)
	abcd := skMixPt(abc, bcd, t)
	dst[0] = src[0]
	dst[1] = ab
	dst[2] = abc
	dst[3] = abcd
	dst[4] = bcd
	dst[5] = cd
	dst[6] = src[3]
	return dst
}

func skChopCubicAt2(src [4]skPoint, t0, t1 float32) (dst [10]skPoint) {
	if t1 == 1 {
		d7 := skChopCubicAt1(src, t0)
		copy(dst[:7], d7[:])
		dst[7], dst[8], dst[9] = src[3], src[3], src[3]
		return dst
	}
	ab0 := skMixPt(src[0], src[1], t0)
	bc0 := skMixPt(src[1], src[2], t0)
	cd0 := skMixPt(src[2], src[3], t0)
	abc0 := skMixPt(ab0, bc0, t0)
	bcd0 := skMixPt(bc0, cd0, t0)
	abcd0 := skMixPt(abc0, bcd0, t0)

	ab1 := skMixPt(src[0], src[1], t1)
	bc1 := skMixPt(src[1], src[2], t1)
	cd1 := skMixPt(src[2], src[3], t1)
	abc1 := skMixPt(ab1, bc1, t1)
	bcd1 := skMixPt(bc1, cd1, t1)
	abcd1 := skMixPt(abc1, bcd1, t1)

	dst[0] = src[0]
	dst[1] = ab0
	dst[2] = abc0
	dst[3] = abcd0
	dst[4] = skMixPt(abc0, bcd0, t1)
	dst[5] = skMixPt(abc1, bcd1, t0)
	dst[6] = abcd1
	dst[7] = bcd1
	dst[8] = cd1
	dst[9] = src[3]
	return dst
}

func skChopCubicAtYExtrema(src [4]skPoint) (dst [10]skPoint, roots int) {
	a, b, c, d := src[0].y, src[1].y, src[2].y, src[3].y
	A := d - a + 3*(b-c)
	B := 2 * (a - b - b + c)
	C := b - a
	tValues, r := skFindUnitQuadRoots(A, B, C)
	if r < 0 {
		r = 0
	}
	switch r {
	case 0:
		dst[0], dst[1], dst[2], dst[3] = src[0], src[1], src[2], src[3]
	case 1:
		d7 := skChopCubicAt1(src, tValues[0])
		copy(dst[:7], d7[:])
		dst[2].y = dst[3].y
		dst[4].y = dst[3].y
	case 2:
		dst = skChopCubicAt2(src, tValues[0], tValues[1])
		dst[2].y = dst[3].y
		dst[4].y = dst[3].y
		dst[5].y = dst[6].y
		dst[7].y = dst[6].y
	}
	return dst, r
}

// ============================================================================
// SkAnalyticEdgeBuilder (exact port of SkEdgeBuilder.cpp)
// ============================================================================

type skCombineResult int

const (
	skNoCombine      skCombineResult = 0
	skPartialCombine skCombineResult = 1
	skTotalCombine   skCombineResult = 2
)

func skCombineVertical(edge, last *skAnalyticEdge, canCullToTheRight bool) skCombineResult {
	approxEq := func(a, b int32) bool {
		return skAbs32(a-b) < 0x100
	}
	if last.fEdgeType != skEdgeLine || last.fDX != 0 || edge.fX != last.fX {
		return skNoCombine
	}
	if edge.fWinding == last.fWinding {
		if edge.fLowerY == last.fUpperY {
			last.fUpperY = edge.fUpperY
			last.fY = last.fUpperY
			return skPartialCombine
		}
		if approxEq(edge.fUpperY, last.fLowerY) {
			last.fLowerY = edge.fLowerY
			return skPartialCombine
		}
		return skNoCombine
	}
	if !canCullToTheRight {
		return skNoCombine
	}
	if approxEq(edge.fUpperY, last.fUpperY) {
		if approxEq(edge.fLowerY, last.fLowerY) {
			return skTotalCombine
		}
		if edge.fLowerY < last.fLowerY {
			last.fUpperY = edge.fLowerY
			last.fY = last.fUpperY
			return skPartialCombine
		}
		last.fUpperY = last.fLowerY
		last.fY = last.fUpperY
		last.fLowerY = edge.fLowerY
		last.fWinding = edge.fWinding
		return skPartialCombine
	}
	if approxEq(edge.fLowerY, last.fLowerY) {
		if edge.fUpperY > last.fUpperY {
			last.fLowerY = edge.fUpperY
			return skPartialCombine
		}
		last.fLowerY = last.fUpperY
		last.fUpperY = edge.fUpperY
		last.fY = last.fUpperY
		last.fWinding = edge.fWinding
		return skPartialCombine
	}
	return skNoCombine
}

func buildSkAnalyticEdges(pts [][2]float32, tags []byte, contours []int, canCullToTheRight bool) []skAnalyticEdge {
	edges := make([]skAnalyticEdge, 0, len(pts)*2)

	addLine := func(p0, p1 skPoint) {
		var e skAnalyticEdge
		if !e.setLine(p0, p1) {
			return
		}
		if e.fDX == 0 && e.fEdgeType == skEdgeLine && len(edges) > 0 {
			switch skCombineVertical(&e, &edges[len(edges)-1], canCullToTheRight) {
			case skTotalCombine:
				edges = edges[:len(edges)-1]
				return
			case skPartialCombine:
				return
			}
		}
		edges = append(edges, e)
	}

	addQuad := func(q [3]skPoint) {
		mono, n := skChopQuadAtYExtrema(q)
		for i := 0; i <= n; i++ {
			var e skAnalyticEdge
			sub := [3]skPoint{mono[i*2], mono[i*2+1], mono[i*2+2]}
			if e.setQuadratic(sub) {
				edges = append(edges, e)
			}
		}
	}

	addCubic := func(c [4]skPoint) {
		mono, n := skChopCubicAtYExtrema(c)
		for i := 0; i <= n; i++ {
			var e skAnalyticEdge
			sub := [4]skPoint{mono[i*3], mono[i*3+1], mono[i*3+2], mono[i*3+3]}
			if e.setCubic(sub) {
				edges = append(edges, e)
			}
		}
	}

	const (
		tagOnCurve = 0x01
		tagCubic   = 0x02
	)
	isOn := func(idx int) bool {
		if idx >= len(tags) {
			return true
		}
		return tags[idx]&tagOnCurve != 0
	}
	isCubic := func(idx int) bool {
		if idx >= len(tags) {
			return false
		}
		return tags[idx]&tagCubic != 0
	}
	ptAt := func(idx int) skPoint {
		return skPoint{pts[idx][0], pts[idx][1]}
	}

	start := 0
	for _, end := range contours {
		if end < start || end >= len(pts) {
			if end >= 0 && end < len(pts) {
				start = end + 1
			}
			continue
		}
		n := end - start + 1
		if n < 2 {
			start = end + 1
			continue
		}

		var cur skPoint
		var iStart int
		if isOn(start) {
			cur = ptAt(start)
			iStart = 1
		} else if isOn(end) {
			cur = ptAt(end)
			iStart = 0
		} else {
			fp := ptAt(start)
			lp := ptAt(end)
			cur = skPoint{(fp.x + lp.x) * 0.5, (fp.y + lp.y) * 0.5}
			iStart = 0
		}
		startPt := cur

		for k := iStart; k < n; k++ {
			idx := start + k
			p := ptAt(idx)
			if isOn(idx) {
				addLine(cur, p)
				cur = p
				continue
			}
			if isCubic(idx) {
				idx2 := start + ((k + 1) % n)
				idx3 := start + ((k + 2) % n)
				addCubic([4]skPoint{cur, p, ptAt(idx2), ptAt(idx3)})
				cur = ptAt(idx3)
				k += 2
				continue
			}
			// TrueType quadratic (conic) control point.
			nextIdx := start + ((k + 1) % n)
			np := ptAt(nextIdx)
			if isOn(nextIdx) {
				addQuad([3]skPoint{cur, p, np})
				cur = np
				k++
			} else {
				mp := skPoint{(p.x + np.x) * 0.5, (p.y + np.y) * 0.5}
				addQuad([3]skPoint{cur, p, mp})
				cur = mp
			}
		}

		if cur.x != startPt.x || cur.y != startPt.y {
			addLine(cur, startPt)
		}
		start = end + 1
	}

	return edges
}

// ============================================================================
// SkScan_AAAPath blitter & edge walker (exact port of SkScan_AAAPath.cpp)
// ============================================================================

type skAAABlitter struct {
	buf         []byte
	w, h, pitch int
	isUsingMask bool

	// SafeRLEAdditiveBlitter single-row accumulator (used when !isUsingMask).
	rleLeft  int
	rleWidth int
	rleTop   int
	rleCurrY int
	rleDirty bool
	rleMinX  int
	rleMaxX  int
	rleAlpha []uint8
}

func skSnapAlpha(a uint8) uint8 {
	if a > 247 {
		return 0xFF
	}
	if a < 8 {
		return 0x00
	}
	return a
}

func skSafelyAddAlpha(dst *uint8, delta uint8) {
	sum := int(*dst) + int(delta)
	if sum > 0xFF {
		*dst = 0xFF
	} else {
		*dst = uint8(sum)
	}
}

func (b *skAAABlitter) maskRow(y int) []byte {
	if !b.isUsingMask || y < 0 || y >= b.h {
		return nil
	}
	return b.buf[y*b.pitch : y*b.pitch+b.w]
}

func (b *skAAABlitter) flush() {
	if b.isUsingMask || b.rleCurrY < b.rleTop {
		return
	}
	if b.rleDirty {
		y := b.rleCurrY
		if y >= 0 && y < b.h {
			dstRow := b.buf[y*b.pitch : y*b.pitch+b.w]
			for rx := b.rleMinX; rx <= b.rleMaxX; rx++ {
				a := b.rleAlpha[rx]
				if a != 0 {
					b.rleAlpha[rx] = 0
					sa := skSnapAlpha(a)
					if sa != 0 {
						gx := b.rleLeft + rx
						if gx >= 0 && gx < b.w {
							dstRow[gx] = sa
						}
					}
				}
			}
		} else {
			clear(b.rleAlpha[b.rleMinX : b.rleMaxX+1])
		}
		b.rleDirty = false
	}
	b.rleCurrY = b.rleTop - 1
}

func (b *skAAABlitter) checkY(y int) {
	if y != b.rleCurrY {
		b.flush()
		b.rleCurrY = y
	}
}

func (b *skAAABlitter) rleAddSingle(x, y int, alpha uint8) {
	b.checkY(y)
	rx := x - b.rleLeft
	if rx < 0 || rx >= b.rleWidth {
		return
	}
	if alpha == 0 {
		return
	}
	skSafelyAddAlpha(&b.rleAlpha[rx], alpha)
	if !b.rleDirty {
		b.rleDirty = true
		b.rleMinX = rx
		b.rleMaxX = rx
	} else {
		if rx < b.rleMinX {
			b.rleMinX = rx
		}
		if rx > b.rleMaxX {
			b.rleMaxX = rx
		}
	}
}

func (b *skAAABlitter) rleAddSpan(x, y, width int, alpha uint8) {
	b.checkY(y)
	rx := x - b.rleLeft
	if rx < 0 {
		width += rx
		rx = 0
	}
	if rx+width > b.rleWidth {
		width = b.rleWidth - rx
	}
	if width <= 0 || alpha == 0 {
		return
	}
	end := rx + width - 1
	for i := rx; i <= end; i++ {
		skSafelyAddAlpha(&b.rleAlpha[i], alpha)
	}
	if !b.rleDirty {
		b.rleDirty = true
		b.rleMinX = rx
		b.rleMaxX = end
	} else {
		if rx < b.rleMinX {
			b.rleMinX = rx
		}
		if end > b.rleMaxX {
			b.rleMaxX = end
		}
	}
}

func (b *skAAABlitter) rleAddSlice(x, y int, alphas []uint8) {
	b.checkY(y)
	rx := x - b.rleLeft
	src := alphas
	if rx < 0 {
		if -rx >= len(src) {
			return
		}
		src = src[-rx:]
		rx = 0
	}
	n := len(src)
	if rx+n > b.rleWidth {
		n = b.rleWidth - rx
	}
	if n <= 0 {
		return
	}
	end := rx + n - 1
	for i := 0; i < n; i++ {
		if src[i] != 0 {
			skSafelyAddAlpha(&b.rleAlpha[rx+i], src[i])
		}
	}
	if !b.rleDirty {
		b.rleDirty = true
		b.rleMinX = rx
		b.rleMaxX = end
	} else {
		if rx < b.rleMinX {
			b.rleMinX = rx
		}
		if end > b.rleMaxX {
			b.rleMaxX = end
		}
	}
}

func (b *skAAABlitter) realBlitV1(x, y int, alpha uint8) {
	if alpha == 0 || y < 0 || y >= b.h || x < 0 || x >= b.w {
		return
	}
	b.buf[y*b.pitch+x] = alpha
}

func (b *skAAABlitter) realBlitH(x, y, width int) {
	if y < 0 || y >= b.h {
		return
	}
	if x < 0 {
		width += x
		x = 0
	}
	if x+width > b.w {
		width = b.w - x
	}
	if width <= 0 {
		return
	}
	row := b.buf[y*b.pitch : y*b.pitch+b.w]
	for i := 0; i < width; i++ {
		row[x+i] = 0xFF
	}
}

func (b *skAAABlitter) realBlitAntiH(x, y int, alphas []uint8) {
	if y < 0 || y >= b.h {
		return
	}
	row := b.buf[y*b.pitch : y*b.pitch+b.w]
	for i, a := range alphas {
		if a != 0 {
			gx := x + i
			if gx >= 0 && gx < b.w {
				row[gx] = a
			}
		}
	}
}

func skTrapezoidToAlpha(l1, l2 int32) uint8 {
	area := (l1 + l2) / 2
	return uint8(area >> 8)
}

func skPartialTriangleToAlpha(a, b int32) uint8 {
	area := (a >> 11) * (a >> 11) * (b >> 11)
	return uint8((area >> 8) & 0xFF)
}

func skGetPartialAlphaFixed(alpha uint8, partialHeight int32) uint8 {
	return uint8(skFixedRoundToInt(int32(alpha) * partialHeight))
}

func skGetPartialAlpha(alpha, fullAlpha uint8) uint8 {
	return uint8((uint32(alpha) * uint32(fullAlpha)) >> 8)
}

func skFixedToAlpha(f int32) uint8 {
	return skGetPartialAlphaFixed(0xFF, f)
}

func skApproxIntersection(l1, r1, l2, r2 int32) int32 {
	if l1 > r1 {
		l1, r1 = r1, l1
	}
	if l2 > r2 {
		l2, r2 = r2, l2
	}
	lo := l1
	if l2 > lo {
		lo = l2
	}
	hi := r1
	if r2 < hi {
		hi = r2
	}
	return (lo + hi) / 2
}

func skComputeAlphaAboveLine(alphas []uint8, l, r, dY int32, fullAlpha uint8) {
	R := skFixedCeilToInt(r)
	if R <= 0 {
		return
	}
	if R == 1 {
		alphas[0] = skGetPartialAlpha(uint8(((int32(R)<<17)-l-r)>>9), fullAlpha)
		return
	}
	first := skFixed1 - l
	last := r - (int32(R-1) << 16)
	firstH := skFixedMul(first, dY)
	alphas[0] = uint8(skFixedMul(first, firstH) >> 9)
	alpha16 := sk32SatAdd(firstH, dY>>1)
	for i := 1; i < R-1; i++ {
		alphas[i] = uint8(alpha16 >> 8)
		alpha16 = sk32SatAdd(alpha16, dY)
	}
	alphas[R-1] = fullAlpha - skPartialTriangleToAlpha(last, dY)
}

func skComputeAlphaBelowLine(alphas []uint8, l, r, dY int32, fullAlpha uint8) {
	R := skFixedCeilToInt(r)
	if R <= 0 {
		return
	}
	if R == 1 {
		alphas[0] = skGetPartialAlpha(skTrapezoidToAlpha(l, r), fullAlpha)
		return
	}
	first := skFixed1 - l
	last := r - (int32(R-1) << 16)
	lastH := skFixedMul(last, dY)
	alphas[R-1] = uint8(skFixedMul(last, lastH) >> 9)
	alpha16 := sk32SatAdd(lastH, dY>>1)
	for i := R - 2; i > 0; i-- {
		alphas[i] = uint8((alpha16 >> 8) & 0xFF)
		alpha16 = sk32SatAdd(alpha16, dY)
	}
	alphas[0] = fullAlpha - skPartialTriangleToAlpha(first, dY)
}

func skBlitSingleAlpha(blitter *skAAABlitter, y, x int, alpha, fullAlpha uint8, maskRow []byte, noRealBlitter bool) {
	if blitter.isUsingMask {
		if maskRow != nil && x >= 0 && x < len(maskRow) {
			if fullAlpha == 0xFF && !noRealBlitter {
				maskRow[x] = alpha
			} else {
				skSafelyAddAlpha(&maskRow[x], skGetPartialAlpha(alpha, fullAlpha))
			}
		}
		return
	}
	if fullAlpha == 0xFF && !noRealBlitter {
		blitter.realBlitV1(x, y, alpha)
	} else {
		blitter.rleAddSingle(x, y, skGetPartialAlpha(alpha, fullAlpha))
	}
}

func skBlitTwoAlphas(blitter *skAAABlitter, y, x int, a1, a2, fullAlpha uint8, maskRow []byte, noRealBlitter bool) {
	if blitter.isUsingMask {
		if maskRow != nil {
			if x >= 0 && x < len(maskRow) {
				skSafelyAddAlpha(&maskRow[x], a1)
			}
			if x+1 >= 0 && x+1 < len(maskRow) {
				skSafelyAddAlpha(&maskRow[x+1], a2)
			}
		}
		return
	}
	if fullAlpha == 0xFF && !noRealBlitter {
		blitter.realBlitV1(x, y, a1)
		blitter.realBlitV1(x+1, y, a2)
	} else {
		blitter.rleAddSingle(x, y, a1)
		blitter.rleAddSingle(x+1, y, a2)
	}
}

func skBlitFullAlpha(blitter *skAAABlitter, y, x, length int, fullAlpha uint8, maskRow []byte, noRealBlitter bool) {
	if length <= 0 {
		return
	}
	if blitter.isUsingMask {
		if maskRow != nil {
			start := x
			end := x + length
			if start < 0 {
				start = 0
			}
			if end > len(maskRow) {
				end = len(maskRow)
			}
			for i := start; i < end; i++ {
				skSafelyAddAlpha(&maskRow[i], fullAlpha)
			}
		}
		return
	}
	if fullAlpha == 0xFF && !noRealBlitter {
		blitter.realBlitH(x, y, length)
	} else {
		blitter.rleAddSpan(x, y, length, fullAlpha)
	}
}

func skBlitAAATrapezoidRow(blitter *skAAABlitter, y int, ul, ur, ll, lr, lDY, rDY int32, fullAlpha uint8, maskRow []byte, noRealBlitter bool) {
	L := skFixedFloorToInt(ul)
	R := skFixedCeilToInt(lr)
	length := R - L
	if length <= 0 {
		return
	}
	if length == 1 {
		alpha := skTrapezoidToAlpha(ur-ul, lr-ll)
		skBlitSingleAlpha(blitter, y, L, alpha, fullAlpha, maskRow, noRealBlitter)
		return
	}

	var stackAlphas [32]uint8
	var stackTemp [32]uint8
	var alphas, tempAlphas []uint8
	if length <= len(stackAlphas) {
		alphas = stackAlphas[:length]
		tempAlphas = stackTemp[:length]
	} else {
		alphas = make([]uint8, length)
		tempAlphas = make([]uint8, length)
	}
	for i := 0; i < length; i++ {
		alphas[i] = fullAlpha
	}

	uL := skFixedFloorToInt(ul)
	lL := skFixedCeilToInt(ll)
	if uL+2 == lL {
		first := skIntToFixed(uL) + skFixed1 - ul
		second := ll - ul - first
		a1 := fullAlpha - skPartialTriangleToAlpha(first, lDY)
		a2 := skPartialTriangleToAlpha(second, lDY)
		if alphas[0] > a1 {
			alphas[0] -= a1
		} else {
			alphas[0] = 0
		}
		if alphas[1] > a2 {
			alphas[1] -= a2
		} else {
			alphas[1] = 0
		}
	} else if lL > uL && uL-L >= 0 && lL-L <= length {
		skComputeAlphaBelowLine(tempAlphas[uL-L:], ul-skIntToFixed(uL), ll-skIntToFixed(uL), lDY, fullAlpha)
		for i := uL; i < lL; i++ {
			idx := i - L
			if alphas[idx] > tempAlphas[idx] {
				alphas[idx] -= tempAlphas[idx]
			} else {
				alphas[idx] = 0
			}
		}
	}

	uR := skFixedFloorToInt(ur)
	lR := skFixedCeilToInt(lr)
	if uR+2 == lR {
		first := skIntToFixed(uR) + skFixed1 - ur
		second := lr - ur - first
		a1 := skPartialTriangleToAlpha(first, rDY)
		a2 := fullAlpha - skPartialTriangleToAlpha(second, rDY)
		if alphas[length-2] > a1 {
			alphas[length-2] -= a1
		} else {
			alphas[length-2] = 0
		}
		if alphas[length-1] > a2 {
			alphas[length-1] -= a2
		} else {
			alphas[length-1] = 0
		}
	} else if lR > uR && uR-L >= 0 && lR-L <= length {
		skComputeAlphaAboveLine(tempAlphas[uR-L:], ur-skIntToFixed(uR), lr-skIntToFixed(uR), rDY, fullAlpha)
		for i := uR; i < lR; i++ {
			idx := i - L
			if alphas[idx] > tempAlphas[idx] {
				alphas[idx] -= tempAlphas[idx]
			} else {
				alphas[idx] = 0
			}
		}
	}

	if blitter.isUsingMask {
		if maskRow != nil {
			for i := 0; i < length; i++ {
				gx := L + i
				if gx >= 0 && gx < len(maskRow) {
					skSafelyAddAlpha(&maskRow[gx], alphas[i])
				}
			}
		}
		return
	}
	if fullAlpha == 0xFF && !noRealBlitter {
		blitter.realBlitAntiH(L, y, alphas)
	} else {
		blitter.rleAddSlice(L, y, alphas)
	}
}

func skBlitTrapezoidRow(blitter *skAAABlitter, y int, ul, ur, ll, lr, lDY, rDY int32, fullAlpha uint8, maskRow []byte, noRealBlitter bool) {
	if ul > ur {
		return
	}
	if ll > lr {
		mid := skApproxIntersection(ul, ll, ur, lr)
		ll = mid
		lr = mid
	}
	if ul == ur && ll == lr {
		return
	}
	if ul > ll {
		ul, ll = ll, ul
	}
	if ur > lr {
		ur, lr = lr, ur
	}

	joinLeft := skFixedCeilToFixed(ll)
	joinRite := skFixedFloorToFixed(ur)
	if joinLeft <= joinRite {
		if ul < joinLeft {
			length := skFixedCeilToInt(joinLeft - ul)
			if length == 1 {
				alpha := skTrapezoidToAlpha(joinLeft-ul, joinLeft-ll)
				skBlitSingleAlpha(blitter, y, skFixedFloorToInt(ul), alpha, fullAlpha, maskRow, noRealBlitter)
			} else if length == 2 {
				first := joinLeft - skFixed1 - ul
				second := ll - ul - first
				a1 := skPartialTriangleToAlpha(first, lDY)
				a2 := fullAlpha - skPartialTriangleToAlpha(second, lDY)
				skBlitTwoAlphas(blitter, y, skFixedFloorToInt(ul), a1, a2, fullAlpha, maskRow, noRealBlitter)
			} else {
				skBlitAAATrapezoidRow(blitter, y, ul, joinLeft, ll, joinLeft, lDY, skMaxS32, fullAlpha, maskRow, noRealBlitter)
			}
		}
		if joinLeft < joinRite {
			skBlitFullAlpha(blitter, y, skFixedFloorToInt(joinLeft), skFixedFloorToInt(joinRite-joinLeft), fullAlpha, maskRow, noRealBlitter)
		}
		if lr > joinRite {
			length := skFixedCeilToInt(lr - joinRite)
			if length == 1 {
				alpha := skTrapezoidToAlpha(ur-joinRite, lr-joinRite)
				skBlitSingleAlpha(blitter, y, skFixedFloorToInt(joinRite), alpha, fullAlpha, maskRow, noRealBlitter)
			} else if length == 2 {
				first := joinRite + skFixed1 - ur
				second := lr - ur - first
				a1 := fullAlpha - skPartialTriangleToAlpha(first, rDY)
				a2 := skPartialTriangleToAlpha(second, rDY)
				skBlitTwoAlphas(blitter, y, skFixedFloorToInt(joinRite), a1, a2, fullAlpha, maskRow, noRealBlitter)
			} else {
				skBlitAAATrapezoidRow(blitter, y, joinRite, ur, joinRite, lr, skMaxS32, rDY, fullAlpha, maskRow, noRealBlitter)
			}
		}
	} else {
		skBlitAAATrapezoidRow(blitter, y, ul, ur, ll, lr, lDY, rDY, fullAlpha, maskRow, noRealBlitter)
	}
}

func skCompareAnalyticEdges(a, b *skAnalyticEdge) bool {
	if a.fUpperY != b.fUpperY {
		return a.fUpperY < b.fUpperY
	}
	if a.fX != b.fX {
		return a.fX < b.fX
	}
	return a.fDX < b.fDX
}

func skRemoveEdge(edge *skAnalyticEdge) {
	edge.fPrev.fNext = edge.fNext
	edge.fNext.fPrev = edge.fPrev
}

func skInsertEdgeAfter(edge, afterMe *skAnalyticEdge) {
	edge.fPrev = afterMe
	edge.fNext = afterMe.fNext
	afterMe.fNext.fPrev = edge
	afterMe.fNext = edge
}

func skBackwardInsertEdgeByX(edge *skAnalyticEdge) {
	x := edge.fX
	prev := edge.fPrev
	for prev.fPrev != nil && prev.fX > x {
		prev = prev.fPrev
	}
	if prev.fNext != edge {
		skRemoveEdge(edge)
		skInsertEdgeAfter(edge, prev)
	}
}

func skBackwardInsertStart(prev *skAnalyticEdge, x int32) *skAnalyticEdge {
	for prev.fPrev != nil && prev.fX > x {
		prev = prev.fPrev
	}
	return prev
}

func skUpdateNextNextY(y, nextY int32, nextNextY *int32) {
	if y > nextY && y < *nextNextY {
		*nextNextY = y
	}
}

func skCheckIntersection(edge *skAnalyticEdge, nextY int32, nextNextY *int32) {
	if edge.fPrev.fPrev != nil && int64(edge.fPrev.fX)+int64(edge.fPrev.fDX) > int64(edge.fX)+int64(edge.fDX) {
		*nextNextY = nextY + (skFixed1 >> skDefaultAccuracy)
	}
}

func skCheckIntersectionFwd(edge *skAnalyticEdge, nextY int32, nextNextY *int32) {
	if edge.fNext.fNext != nil && int64(edge.fX)+int64(edge.fDX) > int64(edge.fNext.fX)+int64(edge.fNext.fDX) {
		*nextNextY = nextY + (skFixed1 >> skDefaultAccuracy)
	}
}

func skInsertNewEdges(newEdge *skAnalyticEdge, y int32, nextNextY *int32) {
	if newEdge.fUpperY > y {
		skUpdateNextNextY(newEdge.fUpperY, y, nextNextY)
		return
	}
	prev := newEdge.fPrev
	if prev.fX <= newEdge.fX {
		for newEdge.fUpperY <= y {
			skCheckIntersection(newEdge, y, nextNextY)
			skUpdateNextNextY(newEdge.fLowerY, y, nextNextY)
			newEdge = newEdge.fNext
		}
		skUpdateNextNextY(newEdge.fUpperY, y, nextNextY)
		return
	}
	start := skBackwardInsertStart(prev, newEdge.fX)
	for {
		next := newEdge.fNext
		inserted := false
		for {
			if start.fNext == newEdge {
				inserted = true
				break
			}
			after := start.fNext
			if after.fX >= newEdge.fX {
				break
			}
			start = after
		}
		if !inserted {
			skRemoveEdge(newEdge)
			skInsertEdgeAfter(newEdge, start)
		}
		skCheckIntersection(newEdge, y, nextNextY)
		skCheckIntersectionFwd(newEdge, y, nextNextY)
		skUpdateNextNextY(newEdge.fLowerY, y, nextNextY)
		start = newEdge
		newEdge = next
		if newEdge.fUpperY > y {
			break
		}
	}
	skUpdateNextNextY(newEdge.fUpperY, y, nextNextY)
}

func skEdgesTooClose(prev, next *skAnalyticEdge, lowerY int32) bool {
	const slack = skFixed1
	return next != nil && prev != nil && next.fUpperY < lowerY &&
		int64(prev.fX)+int64(slack) >= int64(next.fX)-int64(skAbs32(next.fDX))
}

func skPrevRiteTooClose(prevRite int, ul, ll int32) bool {
	return prevRite > skFixedFloorToInt(ul) || prevRite > skFixedFloorToInt(ll)
}

func skAAAWalkEdges(
	prevHead, nextTail *skAnalyticEdge,
	blitter *skAAABlitter,
	startY, stopY int,
	leftClip, rightClip int32,
	isUsingMask, skipIntersect bool,
) {
	prevHead.fX = leftClip
	prevHead.fUpperX = leftClip
	nextTail.fX = rightClip
	nextTail.fUpperX = rightClip

	y := skIntToFixed(startY)
	if prevHead.fNext.fUpperY > y {
		y = prevHead.fNext.fUpperY
	}
	stopYFixed := skIntToFixed(stopY)
	if y >= stopYFixed {
		return
	}

	nextNextY := skMaxS32
	{
		edge := prevHead.fNext
		for edge.fUpperY <= y {
			next := edge.fNext
			// Advance or remove any edges that end at or before y (can happen if
			// caller passes an outline extending above y=0).
			for edge.fLowerY <= y {
				if edge.fCurveCount < 0 {
					edge.goY(edge.fLowerY)
					edge.keepCubicContinuous()
					if !edge.updateCubic() {
						break
					}
				} else if edge.fCurveCount > 0 {
					edge.goY(edge.fLowerY)
					edge.keepQuadContinuous()
					if !edge.updateQuadratic() {
						break
					}
				} else {
					break
				}
			}
			if edge.fLowerY <= y {
				skRemoveEdge(edge)
			} else {
				edge.goY(y)
				if edge.fPrev != prevHead && edge.fX < edge.fPrev.fX {
					skBackwardInsertEdgeByX(edge)
				}
				skUpdateNextNextY(edge.fLowerY, y, &nextNextY)
			}
			edge = next
		}
		skUpdateNextNextY(edge.fUpperY, y, &nextNextY)
	}

	for {
		w := 0
		inInterval := false
		prevX := prevHead.fX
		nextY := skFixedCeilToFixed(y + 1)
		if nextNextY < nextY {
			nextY = nextNextY
		}
		currE := prevHead.fNext
		leftE := prevHead
		left := leftClip
		leftDY := int32(0)
		prevRite := skFixedFloorToInt(leftClip)

		nextNextY = skMaxS32

		yShift := 0
		if (nextY-y)&(skFixed1>>2) != 0 {
			yShift = 2
			nextY = y + (skFixed1 >> 2)
		} else if (nextY-y)&(skFixed1>>1) != 0 {
			yShift = 1
		}

		fullAlpha := skFixedToAlpha(nextY - y)
		var maskRow []byte
		if isUsingMask {
			maskRow = blitter.maskRow(skFixedFloorToInt(y))
		}

		for currE.fUpperY <= y {
			w += int(currE.fWinding)
			prevInInterval := inInterval
			inInterval = w != 0

			isLeft := inInterval && !prevInInterval
			isRite := !inInterval && prevInInterval

			if isRite {
				rite := currE.fX
				currE.goYShift(nextY, yShift)
				nextLeft := leftE.fX
				if leftClip > nextLeft {
					nextLeft = leftClip
				}
				if rightClip < rite {
					rite = rightClip
				}
				nextRite := currE.fX
				if rightClip < nextRite {
					nextRite = rightClip
				}
				noReal := fullAlpha == 0xFF &&
					(skPrevRiteTooClose(prevRite, left, leftE.fX) ||
						skEdgesTooClose(currE, currE.fNext, nextY))
				skBlitTrapezoidRow(
					blitter,
					skFixedFloorToInt(y),
					left,
					rite,
					nextLeft,
					nextRite,
					leftDY,
					currE.fDY,
					fullAlpha,
					maskRow,
					noReal,
				)
				maxRite := rite
				if currE.fX > maxRite {
					maxRite = currE.fX
				}
				prevRite = skFixedCeilToInt(maxRite)
			} else {
				if isLeft {
					left = currE.fX
					if leftClip > left {
						left = leftClip
					}
					leftDY = currE.fDY
					leftE = currE
				}
				currE.goYShift(nextY, yShift)
			}

			next := currE.fNext
			for currE.fLowerY <= nextY {
				if currE.fCurveCount < 0 {
					currE.keepCubicContinuous()
					if !currE.updateCubic() {
						break
					}
				} else if currE.fCurveCount > 0 {
					currE.keepQuadContinuous()
					if !currE.updateQuadratic() {
						break
					}
				} else {
					break
				}
			}

			if currE.fLowerY <= nextY {
				skRemoveEdge(currE)
			} else {
				skUpdateNextNextY(currE.fLowerY, nextY, &nextNextY)
				newX := currE.fX
				if newX < prevX {
					skBackwardInsertEdgeByX(currE)
				} else {
					prevX = newX
				}
				if !skipIntersect {
					skCheckIntersection(currE, nextY, &nextNextY)
				}
			}

			currE = next
		}

		if inInterval {
			nextLeft := leftE.fX
			if leftClip > nextLeft {
				nextLeft = leftClip
			}
			noReal := fullAlpha == 0xFF && skEdgesTooClose(leftE.fPrev, leftE, nextY)
			skBlitTrapezoidRow(
				blitter,
				skFixedFloorToInt(y),
				left,
				rightClip,
				nextLeft,
				rightClip,
				leftDY,
				0,
				fullAlpha,
				maskRow,
				noReal,
			)
		}

		y = nextY
		if y >= stopYFixed {
			break
		}

		skInsertNewEdges(currE, y, &nextNextY)
	}
}

// ============================================================================
// Skia convex path & fat anti-aliased rect fast paths (SkBlitter.cpp + SkScan_AAAPath.cpp)
// ============================================================================

func skScalarToAlpha(a float32) uint8 {
	if a <= 0 {
		return 0
	}
	if a >= 1 {
		return 0xFF
	}
	alpha := uint8(a * 255.0)
	if alpha > 247 {
		return 0xFF
	}
	if alpha < 8 {
		return 0
	}
	return alpha
}

// skBlitFatAntiRect matches SkBlitter::blitFatAntiRect (src/core/SkBlitter.cpp).
func skBlitFatAntiRect(buf []byte, w, h, pitch int, rx0, ry0, rx1, ry1 float32) {
	bLeft := int(math.Floor(float64(rx0)))
	bTop := int(math.Floor(float64(ry0)))
	bRight := int(math.Ceil(float64(rx1)))
	bBottom := int(math.Ceil(float64(ry1)))
	bw := bRight - bLeft
	bh := bBottom - bTop
	if bw < 3 || bh <= 0 {
		return
	}

	partialL := float32(bLeft+1) - rx0
	partialR := rx1 - float32(bRight-1)
	partialT := float32(bTop+1) - ry0
	partialB := ry1 - float32(bBottom-1)
	if bh == 1 {
		partialT = ry1 - ry0
	}

	blitRow := func(y int, aL, aMid, aR uint8) {
		if y < 0 || y >= h {
			return
		}
		row := buf[y*pitch : y*pitch+w]
		if aL != 0 && bLeft >= 0 && bLeft < w {
			row[bLeft] = aL
		}
		if aMid != 0 {
			x0 := bLeft + 1
			x1 := bRight - 1
			if x0 < 0 {
				x0 = 0
			}
			if x1 > w {
				x1 = w
			}
			for x := x0; x < x1; x++ {
				row[x] = aMid
			}
		}
		if aR != 0 && bRight-1 >= 0 && bRight-1 < w {
			row[bRight-1] = aR
		}
	}

	blitRow(bTop, skScalarToAlpha(partialL*partialT), skScalarToAlpha(partialT), skScalarToAlpha(partialR*partialT))

	if bh > 2 {
		aL := skScalarToAlpha(partialL)
		aR := skScalarToAlpha(partialR)
		for y := bTop + 1; y < bBottom-1; y++ {
			blitRow(y, aL, 0xFF, aR)
		}
	}

	if bh > 1 {
		blitRow(bBottom-1, skScalarToAlpha(partialL*partialB), skScalarToAlpha(partialB), skScalarToAlpha(partialR*partialB))
	}
}

// skPathIsAxisAlignedRect detects a single-contour axis-aligned rectangle
// (matching SkPathRaw::isRect used by try_blit_fat_anti_rect).
func skPathIsAxisAlignedRect(pts [][2]float32, tags []byte, contours []int) (x0, y0, x1, y1 float32, ok bool) {
	if len(contours) != 1 {
		return 0, 0, 0, 0, false
	}
	end := contours[0]
	if end < 3 || end >= len(pts) {
		return 0, 0, 0, 0, false
	}
	n := end + 1
	for i := 0; i < n; i++ {
		if i < len(tags) && tags[i]&0x01 == 0 {
			return 0, 0, 0, 0, false
		}
	}

	// Collect non-zero axis-aligned edge directions (1=H, 2=V) merging collinear steps.
	var dirs [8]uint8
	dirCount := 0
	minX, minY := pts[0][0], pts[0][1]
	maxX, maxY := minX, minY
	for i := 0; i < n; i++ {
		p0 := pts[i]
		p1 := pts[(i+1)%n]
		if p0[0] < minX {
			minX = p0[0]
		}
		if p0[0] > maxX {
			maxX = p0[0]
		}
		if p0[1] < minY {
			minY = p0[1]
		}
		if p0[1] > maxY {
			maxY = p0[1]
		}
		dx := p1[0] - p0[0]
		dy := p1[1] - p0[1]
		if dx == 0 && dy == 0 {
			continue
		}
		var d uint8
		if dy == 0 {
			d = 1
		} else if dx == 0 {
			d = 2
		} else {
			return 0, 0, 0, 0, false
		}
		if dirCount > 0 && dirs[dirCount-1] == d {
			continue
		}
		if dirCount >= len(dirs) {
			return 0, 0, 0, 0, false
		}
		dirs[dirCount] = d
		dirCount++
	}
	// Merge wrap-around collinear edge if first and last directions match.
	if dirCount > 1 && dirs[0] == dirs[dirCount-1] {
		dirCount--
	}
	if dirCount != 4 || minX >= maxX || minY >= maxY {
		return 0, 0, 0, 0, false
	}
	// Verify every point lies on the boundary of [minX,maxX] x [minY,maxY].
	for i := 0; i < n; i++ {
		p := pts[i]
		if p[0] != minX && p[0] != maxX && p[1] != minY && p[1] != maxY {
			return 0, 0, 0, 0, false
		}
	}
	return minX, minY, maxX, maxY, true
}

// skPathIsConvex replicates SkPathPriv::ComputeConvexity (src/core/SkPathPriv.cpp)
// on a single-contour glyph path using exact float32 Convexicator +
// IsConcaveBySign over the SkPath verb point stream (including implied TrueType
// on-curve midpoints).
func skPathIsConvex(pts [][2]float32, tags []byte, contours []int) bool {
	if len(contours) != 1 {
		return false
	}
	end := contours[0]
	if end < 2 || end >= len(pts) {
		return false
	}
	n := end + 1

	const (
		tagOnCurve = 0x01
		tagCubic   = 0x02
	)
	isOn := func(idx int) bool {
		if idx >= len(tags) {
			return true
		}
		return tags[idx]&tagOnCurve != 0
	}
	isCubic := func(idx int) bool {
		if idx >= len(tags) {
			return false
		}
		return tags[idx]&tagCubic != 0
	}
	ptAt := func(idx int) skPoint {
		return skPoint{pts[idx][0], pts[idx][1]}
	}

	// Expand contour into the exact SkPath verb point sequence (moveTo + lineTo/quadTo/cubicTo).
	var stackPts [48]skPoint
	pathPts := stackPts[:0]
	var cur skPoint
	var iStart int
	if isOn(0) {
		cur = ptAt(0)
		iStart = 1
	} else if isOn(end) {
		cur = ptAt(end)
		iStart = 0
	} else {
		fp := ptAt(0)
		lp := ptAt(end)
		cur = skPoint{(fp.x + lp.x) * 0.5, (fp.y + lp.y) * 0.5}
		iStart = 0
	}
	pathPts = append(pathPts, cur)

	for k := iStart; k < n; k++ {
		p := ptAt(k)
		if isOn(k) {
			pathPts = append(pathPts, p)
			cur = p
			continue
		}
		if isCubic(k) {
			idx2 := (k + 1) % n
			idx3 := (k + 2) % n
			pathPts = append(pathPts, p, ptAt(idx2), ptAt(idx3))
			cur = ptAt(idx3)
			k += 2
			continue
		}
		nextIdx := (k + 1) % n
		np := ptAt(nextIdx)
		if isOn(nextIdx) {
			pathPts = append(pathPts, p, np)
			cur = np
			k++
		} else {
			mp := skPoint{(p.x + np.x) * 0.5, (p.y + np.y) * 0.5}
			pathPts = append(pathPts, p, mp)
			cur = mp
		}
	}
	_ = cur

	if len(pathPts) < 3 {
		return false
	}

	// Convexicator::IsConcaveBySign (SkPathPriv.cpp lines 464-503).
	if len(pathPts) > 3 {
		currPt := pathPts[0]
		firstPt := currPt
		dxes, dyes := 0, 0
		lastSx, lastSy := 2, 2
		checkPt := func(pt skPoint) bool {
			vx := pt.x - currPt.x
			vy := pt.y - currPt.y
			if vx != 0 || vy != 0 {
				sx := 0
				if vx < 0 {
					sx = 1
				}
				sy := 0
				if vy < 0 {
					sy = 1
				}
				if sx != lastSx {
					dxes++
				}
				if sy != lastSy {
					dyes++
				}
				if dxes > 3 || dyes > 3 {
					return false
				}
				lastSx = sx
				lastSy = sy
			}
			currPt = pt
			return true
		}
		for i := 1; i < len(pathPts); i++ {
			if !checkPt(pathPts[i]) {
				return false
			}
		}
		if !checkPt(firstPt) {
			return false
		}
	}

	// Convexicator (SkPathPriv.cpp lines 438-575) in float32.
	firstPt := pathPts[0]
	lastPt := firstPt
	var firstVec, lastVec skPoint
	expectedDir := 0 // 0=invalid, +1=right, -1=left
	reversals := 0

	addVec := func(curVec skPoint) bool {
		cross := lastVec.x*curVec.y - lastVec.y*curVec.x
		if math.IsNaN(float64(cross)) || math.IsInf(float64(cross), 0) {
			return false
		}
		if cross == 0 {
			dot := lastVec.x*curVec.x + lastVec.y*curVec.y
			if dot < 0 {
				lastVec = curVec
				reversals++
				return reversals < 3
			}
			return true
		}
		dir := 1
		if cross < 0 {
			dir = -1
		}
		if expectedDir == 0 {
			expectedDir = dir
		} else if dir != expectedDir {
			return false
		}
		lastVec = curVec
		return true
	}

	addPt := func(pt skPoint) bool {
		if lastPt == pt {
			return true
		}
		v := skPoint{pt.x - lastPt.x, pt.y - lastPt.y}
		if firstPt == lastPt && expectedDir == 0 && lastVec.x == 0 && lastVec.y == 0 {
			lastVec = v
			firstVec = v
		} else if !addVec(v) {
			return false
		}
		lastPt = pt
		return true
	}

	for i := 1; i < len(pathPts); i++ {
		if !addPt(pathPts[i]) {
			return false
		}
	}
	if !addPt(firstPt) || !addVec(firstVec) {
		return false
	}
	if expectedDir == 0 && reversals >= 3 {
		return false
	}
	return expectedDir != 0
}

func (e *skAnalyticEdge) update(lastY int32) bool {
	if e.fCurveCount < 0 {
		return e.updateCubic()
	}
	if e.fCurveCount > 0 {
		return e.updateQuadratic()
	}
	return false
}

func (b *skAAABlitter) flushIfYChanged(y, nextY int32) {
	if !b.isUsingMask && skFixedFloorToInt(y) != skFixedFloorToInt(nextY) {
		b.flush()
	}
}

func (b *skAAABlitter) convexBlitAntiHSingle(x, y int, alpha uint8) {
	if b.isUsingMask {
		row := b.maskRow(y)
		if row != nil && x >= 0 && x < len(row) {
			skSafelyAddAlpha(&row[x], alpha)
		}
		return
	}
	b.rleAddSingle(x, y, alpha)
}

func (b *skAAABlitter) convexBlitAntiHSpan(x, y, width int, alpha uint8) {
	if width <= 0 {
		return
	}
	if b.isUsingMask {
		row := b.maskRow(y)
		if row != nil {
			x0 := x
			x1 := x + width
			if x0 < 0 {
				x0 = 0
			}
			if x1 > len(row) {
				x1 = len(row)
			}
			for i := x0; i < x1; i++ {
				skSafelyAddAlpha(&row[i], alpha)
			}
		}
		return
	}
	b.rleAddSpan(x, y, width, alpha)
}

func (b *skAAABlitter) realBlitV(x, y, height int, alpha uint8) {
	if alpha == 0 || height <= 0 || x < 0 || x >= b.w {
		return
	}
	for i := 0; i < height; i++ {
		gy := y + i
		if gy >= 0 && gy < b.h {
			b.buf[gy*b.pitch+x] = alpha
		}
	}
}

func (b *skAAABlitter) realBlitRect(x, y, width, height int) {
	if width <= 0 || height <= 0 {
		return
	}
	x0 := x
	x1 := x + width
	if x0 < 0 {
		x0 = 0
	}
	if x1 > b.w {
		x1 = b.w
	}
	if x0 >= x1 {
		return
	}
	for i := 0; i < height; i++ {
		gy := y + i
		if gy >= 0 && gy < b.h {
			row := b.buf[gy*b.pitch : gy*b.pitch+b.w]
			for gx := x0; gx < x1; gx++ {
				row[gx] = 0xFF
			}
		}
	}
}

func (b *skAAABlitter) realBlitAntiRect(x, y, width, height int, leftAlpha, rightAlpha uint8) {
	b.realBlitV(x, y, height, leftAlpha)
	b.realBlitV(x+1+width, y, height, rightAlpha)
	b.realBlitRect(x+1, y, width, height)
}

func skIsSmoothEnoughEdge(thisEdge, nextEdge *skAnalyticEdge) bool {
	if thisEdge.fCurveCount < 0 {
		ddshift := int(thisEdge.fCurveShift)
		return (skAbs32(thisEdge.fCDx)>>1) >= (skAbs32(thisEdge.fCDDx)>>ddshift) &&
			(skAbs32(thisEdge.fCDy)>>1) >= (skAbs32(thisEdge.fCDDy)>>ddshift) &&
			((thisEdge.fCDy-(thisEdge.fCDDy>>ddshift))>>thisEdge.fToFixedShift) >= skFixed1
	}
	if thisEdge.fCurveCount > 0 {
		return (skAbs32(thisEdge.fQDx)>>1) >= skAbs32(thisEdge.fQDDx) &&
			(skAbs32(thisEdge.fQDy)>>1) >= skAbs32(thisEdge.fQDDy) &&
			((thisEdge.fQDy-thisEdge.fQDDy)>>thisEdge.fCurveShift) >= skFixed1
	}
	diff := int64(nextEdge.fDX) - int64(thisEdge.fDX)
	if diff > int64(skMaxS32) {
		diff = int64(skMaxS32)
	} else if diff < int64(skMinS32) {
		diff = int64(skMinS32)
	}
	return skAbs32(int32(diff)) <= skFixed1 &&
		nextEdge.fLowerY-nextEdge.fUpperY >= skFixed1
}

func skIsSmoothEnoughPair(leftE, riteE, currE *skAnalyticEdge, stopY int) bool {
	stopYFixed := skIntToFixed(stopY)
	if currE == nil || currE.fUpperY == skMaxS32 || currE.fUpperY >= stopYFixed {
		return false
	}
	if leftE.fLowerY+skFixed1 < riteE.fLowerY {
		return skIsSmoothEnoughEdge(leftE, currE)
	}
	if leftE.fLowerY > riteE.fLowerY+skFixed1 {
		return skIsSmoothEnoughEdge(riteE, currE)
	}
	nextCurrE := currE.fNext
	if nextCurrE == nil || nextCurrE.fUpperY >= stopYFixed {
		return false
	}
	if nextCurrE.fUpperX < currE.fUpperX {
		currE, nextCurrE = nextCurrE, currE
	}
	return skIsSmoothEnoughEdge(leftE, currE) && skIsSmoothEnoughEdge(riteE, nextCurrE)
}

func skClampFixed(v, lo, hi int32) int32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// skAAAWalkConvexEdges matches SkScan_AAAPath.cpp aaa_walk_convex_edges.
func skAAAWalkConvexEdges(
	prevHead *skAnalyticEdge,
	blitter *skAAABlitter,
	startY, stopY int,
	leftBound, riteBound int32,
	isUsingMask bool,
) {
	leftE := prevHead.fNext
	if leftE == nil || leftE.fUpperY == skMaxS32 {
		return
	}
	riteE := leftE.fNext
	if riteE == nil || riteE.fUpperY == skMaxS32 {
		return
	}
	currE := riteE.fNext

	y := leftE.fUpperY
	if riteE.fUpperY > y {
		y = riteE.fUpperY
	}
	stopYFixed := skIntToFixed(stopY)

	for {
		for leftE.fLowerY <= y || riteE.fLowerY <= y {
			for leftE.fLowerY <= y {
				if !leftE.update(y) {
					if currE == nil || currE.fUpperY == skMaxS32 || skFixedFloorToInt(currE.fUpperY) >= stopY {
						return
					}
					leftE = currE
					currE = currE.fNext
				}
			}
			for riteE.fLowerY <= y {
				if !riteE.update(y) {
					if currE == nil || currE.fUpperY == skMaxS32 || skFixedFloorToInt(currE.fUpperY) >= stopY {
						return
					}
					riteE = currE
					currE = currE.fNext
				}
			}
			prevY := y
			if leftE.fUpperY > y {
				y = leftE.fUpperY
			}
			if riteE.fUpperY > y {
				y = riteE.fUpperY
			}
			blitter.flushIfYChanged(prevY, y)
		}

		if skFixedFloorToInt(y) >= stopY {
			break
		}

		leftE.goY(y)
		riteE.goY(y)

		if leftE.fX > riteE.fX || (leftE.fX == riteE.fX && leftE.fDX > riteE.fDX) {
			leftE, riteE = riteE, leftE
		}

		localBotFixed := leftE.fLowerY
		if riteE.fLowerY < localBotFixed {
			localBotFixed = riteE.fLowerY
		}
		if skIsSmoothEnoughPair(leftE, riteE, currE, stopY) {
			localBotFixed = skFixedCeilToFixed(localBotFixed)
		}
		if stopYFixed < localBotFixed {
			localBotFixed = stopYFixed
		}

		left := skClampFixed(leftE.fX, leftBound, riteBound)
		dLeft := leftE.fDX
		rite := skClampFixed(riteE.fX, leftBound, riteBound)
		dRite := riteE.fDX

		if (dLeft | dRite) == 0 {
			fullLeft := skFixedCeilToInt(left)
			fullRite := skFixedFloorToInt(rite)
			partialLeft := skIntToFixed(fullLeft) - left
			partialRite := rite - skIntToFixed(fullRite)
			fullTop := skFixedCeilToInt(y)
			fullBot := skFixedFloorToInt(localBotFixed)
			partialTop := skIntToFixed(fullTop) - y
			partialBot := localBotFixed - skIntToFixed(fullBot)
			if fullTop > fullBot {
				partialTop -= (skFixed1 - partialBot)
				partialBot = 0
			}

			if fullRite >= fullLeft {
				if partialTop > 0 {
					if partialLeft > 0 {
						blitter.convexBlitAntiHSingle(fullLeft-1, fullTop-1, skFixedToAlpha(skFixedMul(partialTop, partialLeft)))
					}
					blitter.convexBlitAntiHSpan(fullLeft, fullTop-1, fullRite-fullLeft, skFixedToAlpha(partialTop))
					if partialRite > 0 {
						blitter.convexBlitAntiHSingle(fullRite, fullTop-1, skFixedToAlpha(skFixedMul(partialTop, partialRite)))
					}
					blitter.flushIfYChanged(y, y+partialTop)
				}
				if fullBot > fullTop &&
					(fullRite > fullLeft || skFixedToAlpha(partialLeft) > 0 || skFixedToAlpha(partialRite) > 0) {
					blitter.realBlitAntiRect(fullLeft-1, fullTop, fullRite-fullLeft, fullBot-fullTop,
						skFixedToAlpha(partialLeft), skFixedToAlpha(partialRite))
				}
				if partialBot > 0 {
					if partialLeft > 0 {
						blitter.convexBlitAntiHSingle(fullLeft-1, fullBot, skFixedToAlpha(skFixedMul(partialBot, partialLeft)))
					}
					blitter.convexBlitAntiHSpan(fullLeft, fullBot, fullRite-fullLeft, skFixedToAlpha(partialBot))
					if partialRite > 0 {
						blitter.convexBlitAntiHSingle(fullRite, fullBot, skFixedToAlpha(skFixedMul(partialBot, partialRite)))
					}
				}
			} else {
				width := rite - left
				if width > 0 {
					if partialTop > 0 {
						blitter.convexBlitAntiHSpan(fullLeft-1, fullTop-1, 1, skFixedToAlpha(skFixedMul(partialTop, width)))
						blitter.flushIfYChanged(y, y+partialTop)
					}
					if fullBot > fullTop {
						blitter.realBlitV(fullLeft-1, fullTop, fullBot-fullTop, skFixedToAlpha(width))
					}
					if partialBot > 0 {
						blitter.convexBlitAntiHSpan(fullLeft-1, fullBot, 1, skFixedToAlpha(skFixedMul(partialBot, width)))
					}
				}
			}
			y = localBotFixed
		} else {
			const (
				kSnapDigit = skFixed1 >> 4
				kSnapHalf  = kSnapDigit >> 1
				kSnapMask  = ^int32(kSnapDigit - 1)
			)
			left += kSnapHalf
			rite += kSnapHalf
			minX := leftBound + kSnapHalf
			maxX := riteBound + kSnapHalf

			count := skFixedCeilToInt(localBotFixed) - skFixedFloorToInt(y)
			var maskRow []byte
			if isUsingMask {
				maskRow = blitter.maskRow(skFixedFloorToInt(y))
			}

			if count > 1 {
				if (y & 0xFFFF) != 0 {
					count--
					nextY := skFixedCeilToFixed(y + 1)
					dY := nextY - y
					nextLeft := skClampFixed(sk32SatAdd(left, skFixedMul(dLeft, dY)), minX, maxX)
					nextRite := skClampFixed(sk32SatAdd(rite, skFixedMul(dRite, dY)), minX, maxX)
					skBlitTrapezoidRow(blitter, skFixedFloorToInt(y),
						left&kSnapMask, rite&kSnapMask, nextLeft&kSnapMask, nextRite&kSnapMask,
						leftE.fDY, riteE.fDY, skGetPartialAlphaFixed(0xFF, dY), maskRow, false)
					blitter.flushIfYChanged(y, nextY)
					left = nextLeft
					rite = nextRite
					y = nextY
				}
				for count > 1 {
					count--
					if isUsingMask {
						maskRow = blitter.maskRow(skFixedFloorToInt(y))
					}
					nextY := y + skFixed1
					nextLeft := skClampFixed(sk32SatAdd(left, dLeft), minX, maxX)
					nextRite := skClampFixed(sk32SatAdd(rite, dRite), minX, maxX)
					skBlitTrapezoidRow(blitter, skFixedFloorToInt(y),
						left&kSnapMask, rite&kSnapMask, nextLeft&kSnapMask, nextRite&kSnapMask,
						leftE.fDY, riteE.fDY, 0xFF, maskRow, false)
					blitter.flushIfYChanged(y, nextY)
					left = nextLeft
					rite = nextRite
					y = nextY
				}
			}

			if isUsingMask {
				maskRow = blitter.maskRow(skFixedFloorToInt(y))
			}
			dY := localBotFixed - y
			nextLeft := skClampFixed(sk32SatAdd(left, skFixedMul(dLeft, dY)), minX, maxX)
			nextRite := skClampFixed(sk32SatAdd(rite, skFixedMul(dRite, dY)), minX, maxX)
			skBlitTrapezoidRow(blitter, skFixedFloorToInt(y),
				left&kSnapMask, rite&kSnapMask, nextLeft&kSnapMask, nextRite&kSnapMask,
				leftE.fDY, riteE.fDY, skGetPartialAlphaFixed(0xFF, dY), maskRow, false)
			blitter.flushIfYChanged(y, localBotFixed)
			left = nextLeft - kSnapHalf
			rite = nextRite - kSnapHalf
			y = localBotFixed
		}

		leftE.fX = left
		riteE.fX = rite
		leftE.fY = y
		riteE.fY = y
	}
}
