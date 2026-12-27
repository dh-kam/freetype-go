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

// ErrSkiaEdgeOverflow is returned when an outline expands to more analytic
// edges than the Skia rasterizer's safety budget allows.
var ErrSkiaEdgeOverflow = errors.New("raster: Skia analytic edge limit exceeded")

// ErrSkiaWorkLimit is returned when Skia AAA scan conversion exceeds the
// per-render edge-walk work budget.
var ErrSkiaWorkLimit = errors.New("raster: Skia AAA edge walk work limit exceeded")

const (
	skMaxBitmapDim           = 32767
	skMaxEdgeCoord   float32 = 8191.0
	skMaxBoundsCoord float32 = 32767.0
	maxSkiaEdges             = 262144
	maxSkiaWalkOps           = 8_000_000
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
		if r != nil && r.monoFallback != nil {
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
	vb, ok, err := validateRasterBitmap(bitmap, false, skMaxBitmapDim, ErrSkiaBitmapTooLarge)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	w := vb.width
	h := vb.rows
	pitch := vb.pitch
	buf := vb.buffer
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
	edges, err := buildSkAnalyticEdges(pts, tags, contours, !isConvex)
	if err != nil {
		return err
	}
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
		if err := skAAAWalkConvexEdges(&headEdge, &blitter, startY, stopY, leftBound, rightBound, isUsingMask); err != nil {
			blitter.flush()
			return err
		}
	} else {
		skipIntersect := skPathPointCount(pts, tags, contours) > (stopY-startY)*2
		if err := skAAAWalkEdges(&headEdge, &tailEdge, &blitter, startY, stopY, leftBound, rightBound, isUsingMask, skipIntersect); err != nil {
			blitter.flush()
			return err
		}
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
	return int((int64(x) + int64(skFixed1) - 1) >> 16)
}

func skFixedRoundToInt(x int32) int {
	return int((int64(x) + int64(skFixedHalf)) >> 16)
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

func skClampS32(v int64) int32 {
	if v > int64(skMaxS32) {
		return skMaxS32
	}
	if v < int64(skMinS32) {
		return skMinS32
	}
	return int32(v)
}

func (e *skAnalyticEdge) setQuadraticWithoutUpdate(pts [3]skPoint, shift int) bool {
	for i := range pts {
		if !skIsFinite32(pts[i].x) || !skIsFinite32(pts[i].y) {
			return false
		}
	}
	scale := float32(int32(1) << (shift + 6))
	x0 := int64(int32(skClampFloat32(pts[0].x, -skMaxEdgeCoord, skMaxEdgeCoord) * scale))
	y0 := int64(int32(skClampFloat32(pts[0].y, -skMaxEdgeCoord, skMaxEdgeCoord) * scale))
	x1 := int64(int32(skClampFloat32(pts[1].x, -skMaxEdgeCoord, skMaxEdgeCoord) * scale))
	y1 := int64(int32(skClampFloat32(pts[1].y, -skMaxEdgeCoord, skMaxEdgeCoord) * scale))
	x2 := int64(int32(skClampFloat32(pts[2].x, -skMaxEdgeCoord, skMaxEdgeCoord) * scale))
	y2 := int64(int32(skClampFloat32(pts[2].y, -skMaxEdgeCoord, skMaxEdgeCoord) * scale))

	winding := int8(1)
	if y0 > y2 {
		x0, x2 = x2, x0
		y0, y2 = y2, y0
		winding = -1
	}

	top := skFDot6Round(int32(y0))
	bot := skFDot6Round(int32(y2))
	if top == bot {
		return false
	}

	dx := skClampS32(((x1 << 1) - x0 - x2) >> 2)
	dy := skClampS32(((y1 << 1) - y0 - y2) >> 2)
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

	A := (x0 - x1 - x1 + x2) << 9
	B := (x1 - x0) << 10
	e.fQx = skClampS32(x0 << 10)
	e.fQDx = skClampS32(B + (A >> shift))
	e.fQDDx = skClampS32(A >> (shift - 1))

	A = (y0 - y1 - y1 + y2) << 9
	B = (y1 - y0) << 10
	e.fQy = skClampS32(y0 << 10)
	e.fQDy = skClampS32(B + (A >> shift))
	e.fQDDy = skClampS32(A >> (shift - 1))

	e.fQLastX = skClampS32(x2 << 10)
	e.fQLastY = skClampS32(y2 << 10)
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
	x0 := int64(int32(skClampFloat32(pts[0].x, -skMaxEdgeCoord, skMaxEdgeCoord) * scale))
	y0 := int64(int32(skClampFloat32(pts[0].y, -skMaxEdgeCoord, skMaxEdgeCoord) * scale))
	x1 := int64(int32(skClampFloat32(pts[1].x, -skMaxEdgeCoord, skMaxEdgeCoord) * scale))
	y1 := int64(int32(skClampFloat32(pts[1].y, -skMaxEdgeCoord, skMaxEdgeCoord) * scale))
	x2 := int64(int32(skClampFloat32(pts[2].x, -skMaxEdgeCoord, skMaxEdgeCoord) * scale))
	y2 := int64(int32(skClampFloat32(pts[2].y, -skMaxEdgeCoord, skMaxEdgeCoord) * scale))
	x3 := int64(int32(skClampFloat32(pts[3].x, -skMaxEdgeCoord, skMaxEdgeCoord) * scale))
	y3 := int64(int32(skClampFloat32(pts[3].y, -skMaxEdgeCoord, skMaxEdgeCoord) * scale))

	winding := int8(1)
	if y0 > y3 {
		x0, x3 = x3, x0
		x1, x2 = x2, x1
		y0, y3 = y3, y0
		y1, y2 = y2, y1
		winding = -1
	}

	top := skFDot6Round(int32(y0))
	bot := skFDot6Round(int32(y3))
	if top == bot {
		return false
	}

	dx := skCubicDeltaFromLine(int32(x0), int32(x1), int32(x2), int32(x3))
	dy := skCubicDeltaFromLine(int32(y0), int32(y1), int32(y2), int32(y3))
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

	B := (3 * (x1 - x0)) << upShift
	C := (3 * (x0 - x1 - x1 + x2)) << upShift
	D := (x3 + 3*(x1-x2) - x0) << upShift

	e.fCx = skClampS32(x0 << 10)
	e.fCDx = skClampS32(B + (C >> shift) + (D >> (2 * shift)))
	e.fCDDx = skClampS32(2*C + ((3 * D) >> (shift - 1)))
	e.fCDDDx = skClampS32((3 * D) >> (shift - 1))

	B = (3 * (y1 - y0)) << upShift
	C = (3 * (y0 - y1 - y1 + y2)) << upShift
	D = (y3 + 3*(y1-y2) - y0) << upShift

	e.fCy = skClampS32(y0 << 10)
	e.fCDy = skClampS32(B + (C >> shift) + (D >> (2 * shift)))
	e.fCDDy = skClampS32(2*C + ((3 * D) >> (shift - 1)))
	e.fCDDDy = skClampS32((3 * D) >> (shift - 1))

	e.fCLastX = skClampS32(x3 << 10)
	e.fCLastY = skClampS32(y3 << 10)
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

func buildSkAnalyticEdges(pts [][2]float32, tags []byte, contours []int, canCullToTheRight bool) ([]skAnalyticEdge, error) {
	initCap := len(pts) * 2
	if initCap > maxSkiaEdges {
		initCap = maxSkiaEdges
	}
	if initCap > 4096 {
		initCap = 4096
	}
	edges := make([]skAnalyticEdge, 0, initCap)
	var overflowErr error

	addLine := func(p0, p1 skPoint) {
		if overflowErr != nil {
			return
		}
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
		if len(edges) >= maxSkiaEdges {
			overflowErr = ErrSkiaEdgeOverflow
			return
		}
		edges = append(edges, e)
	}

	addQuad := func(q [3]skPoint) {
		if overflowErr != nil {
			return
		}
		mono, n := skChopQuadAtYExtrema(q)
		for i := 0; i <= n; i++ {
			var e skAnalyticEdge
			sub := [3]skPoint{mono[i*2], mono[i*2+1], mono[i*2+2]}
			if e.setQuadratic(sub) {
				if len(edges) >= maxSkiaEdges {
					overflowErr = ErrSkiaEdgeOverflow
					return
				}
				edges = append(edges, e)
			}
		}
	}

	addCubic := func(c [4]skPoint) {
		if overflowErr != nil {
			return
		}
		mono, n := skChopCubicAtYExtrema(c)
		for i := 0; i <= n; i++ {
			var e skAnalyticEdge
			sub := [4]skPoint{mono[i*3], mono[i*3+1], mono[i*3+2], mono[i*3+3]}
			if e.setCubic(sub) {
				if len(edges) >= maxSkiaEdges {
					overflowErr = ErrSkiaEdgeOverflow
					return
				}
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
		if overflowErr != nil {
			return nil, overflowErr
		}
		if end < start || end >= len(pts) {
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
			if overflowErr != nil {
				return nil, overflowErr
			}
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

	if overflowErr != nil {
		return nil, overflowErr
	}
	return edges, nil
}
