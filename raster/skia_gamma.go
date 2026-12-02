package raster

import (
	"math"
	"sort"

	"github.com/dh-kam/freetype-go/api"
)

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
// using Skia's Porter-Duff SrcOver rounding: srcA + SkMulDiv255Round(dstA, 255-srcA).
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
	invSrcA := 255 - srcA
	sum := uint32(srcA) + uint32(SkMulDiv255Round(dstA, invSrcA))
	if sum > 255 {
		return 255
	}
	return uint8(sum)
}

// SkiaSuperScanRasterizer implements Skia's analytic anti-aliasing scan
// converter used by Chromium's Fontations + SkScalerContext::GenerateImageFromPath
// pipeline (SkAnalyticEdge + SkScan_AAAPath):
//   - Edge endpoints are Y-snapped to 1/4-pixel grid boundaries (SkAnalyticEdge::SnapY)
//   - Quadratic/cubic Beziers are chopped at Y extrema and subdivided with Skia's
//     flatness threshold into monotonic chords
//   - Exact non-zero winding analytic trapezoid coverage is integrated across
//     each 1/4-pixel horizontal band (giving exact 1/4-pixel vertical quantization
//     on horizontal stems and full 64-level+ horizontal precision on vertical/slanted edges).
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

type skiaScanEdge struct {
	x0, y0 float64
	x1, y1 float64
	invDY  float64
	dir    int32 // +1 downward (y1 > y0), -1 upward
}

type skiaBandEdge struct {
	xTop float64
	xBot float64
	xMid float64
	dir  int32
}

// snapSkiaY replicates SkAnalyticEdge::SnapY (kDefaultAccuracy = 2 -> 1/4px).
func snapSkiaY(y float64) float64 {
	return math.Floor(y*4.0+0.5) * 0.25
}

// Render rasterizes an outline (in bitmap-local Y-down 26.6 coordinates where
// Y in [0, rows*64] maps to bitmap rows [0 .. rows-1]) into bitmap.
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

	pts := outline.GetPoints()
	tags := outline.GetTags()
	contours := outline.GetContours()
	if len(pts) == 0 || len(contours) == 0 {
		return nil
	}

	pitch := bitmap.GetPitch()
	buf := bitmap.GetBuffer()
	if pitch < w || len(buf) < (h-1)*pitch+w {
		return nil
	}
	for y := 0; y < h; y++ {
		clear(buf[y*pitch : y*pitch+w])
	}

	edges := buildSkiaScanEdges(pts, tags, contours)
	if len(edges) == 0 {
		return nil
	}

	// Sort edges by snapped upper Y so each band scans only active edges.
	sort.Slice(edges, func(i, j int) bool {
		return edges[i].y0 < edges[j].y0
	})

	rowCov := make([]float64, w)
	active := make([]skiaBandEdge, 0, 16)
	activeStart := 0

	for py := 0; py < h; py++ {
		clear(rowCov)

		rowTop := float64(py)
		for activeStart < len(edges) && edges[activeStart].y1 <= rowTop {
			activeStart++
		}

		for band := 0; band < 4; band++ {
			by0 := rowTop + float64(band)*0.25
			by1 := by0 + 0.25
			active = active[:0]
			for i := activeStart; i < len(edges); i++ {
				e := edges[i]
				if e.y0 >= by1 {
					break
				}
				if e.y0 <= by0 && e.y1 >= by1 {
					dx := e.x1 - e.x0
					xt := e.x0 + dx*(by0-e.y0)*e.invDY
					xb := e.x0 + dx*(by1-e.y0)*e.invDY
					active = append(active, skiaBandEdge{
						xTop: xt,
						xBot: xb,
						xMid: (xt + xb) * 0.5,
						dir:  e.dir,
					})
				}
			}
			if len(active) < 2 {
				continue
			}
			// Insertion sort active band edges by midpoint X.
			for i := 1; i < len(active); i++ {
				key := active[i]
				j := i - 1
				for j >= 0 && active[j].xMid > key.xMid {
					active[j+1] = active[j]
					j--
				}
				active[j+1] = key
			}

			var winding int32
			var leftE skiaBandEdge
			for _, e := range active {
				prev := winding
				winding += e.dir
				if prev == 0 && winding != 0 {
					leftE = e
				} else if prev != 0 && winding == 0 {
					accumulateSkiaBandTrapezoid(rowCov, w, leftE.xTop, leftE.xBot, e.xTop, e.xBot, 0.25)
				}
			}
		}

		dstRow := buf[py*pitch : py*pitch+w]
		for x := 0; x < w; x++ {
			v := rowCov[x]
			if v <= 0 {
				continue
			}
			iv := int(math.Round(v * 256.0))
			if iv >= 256 {
				dstRow[x] = 255
			} else if iv > 0 {
				dstRow[x] = byte(iv)
			}
		}
	}

	return nil
}

// skiaEdgeRightIntegral computes the fraction of pixel [px, px+1] lying to the
// right of the linear edge x(t) = x0 + (x1 - x0)*t integrated over t in [0, 1].
func skiaEdgeRightIntegral(x0, x1, px float64) float64 {
	xa, xb := x0, x1
	if xb < xa {
		xa, xb = xb, xa
	}
	if xb <= px {
		return 1.0
	}
	if xa >= px+1.0 {
		return 0.0
	}
	if xb == xa {
		return (px + 1.0) - xa
	}
	lo := xa
	if px > lo {
		lo = px
	}
	hi := xb
	if px+1.0 < hi {
		hi = px + 1.0
	}
	area := (lo - xa) + (hi-lo)*((px+1.0-lo)+(px+1.0-hi))*0.5
	return area / (xb - xa)
}

func accumulateSkiaBandTrapezoid(rowCov []float64, w int, lx0, lx1, rx0, rx1, dy float64) {
	minX := lx0
	if lx1 < minX {
		minX = lx1
	}
	if rx0 < minX {
		minX = rx0
	}
	if rx1 < minX {
		minX = rx1
	}
	maxX := lx0
	if lx1 > maxX {
		maxX = lx1
	}
	if rx0 > maxX {
		maxX = rx0
	}
	if rx1 > maxX {
		maxX = rx1
	}
	if maxX <= 0 || minX >= float64(w) {
		return
	}
	ix0 := int(math.Floor(minX))
	ix1 := int(math.Floor(maxX))
	if ix0 < 0 {
		ix0 = 0
	}
	if ix1 >= w {
		ix1 = w - 1
	}
	for x := ix0; x <= ix1; x++ {
		px := float64(x)
		cov := skiaEdgeRightIntegral(lx0, lx1, px) - skiaEdgeRightIntegral(rx0, rx1, px)
		if cov > 0 {
			rowCov[x] += cov * dy
		}
	}
}

func buildSkiaScanEdges(pts []api.Vector, tags []byte, contours []int) []skiaScanEdge {
	edges := make([]skiaScanEdge, 0, len(pts)*2)
	toXY := func(idx int) (float64, float64) {
		p := pts[idx]
		// core.PrepareBitmapForOutline already converts glyph outlines into
		// bitmap-local Y-down 26.6 coordinates (0 at top, rows*64 at bottom).
		return float64(p.X) / 64.0, float64(p.Y) / 64.0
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

	start := 0
	for _, end := range contours {
		if end < start || end >= len(pts) {
			start = end + 1
			continue
		}
		n := end - start + 1
		if n < 2 {
			start = end + 1
			continue
		}

		var curX, curY float64
		var iStart int
		if isOn(start) {
			curX, curY = toXY(start)
			iStart = 1
		} else if isOn(end) {
			curX, curY = toXY(end)
			iStart = 0
		} else {
			fx, fy := toXY(start)
			lx, ly := toXY(end)
			curX, curY = (fx+lx)*0.5, (fy+ly)*0.5
			iStart = 0
		}
		startX, startY := curX, curY

		for k := iStart; k < n; k++ {
			idx := start + k
			px, py := toXY(idx)
			if isOn(idx) {
				appendSkiaLineEdge(&edges, curX, curY, px, py)
				curX, curY = px, py
				continue
			}

			if isCubic(idx) {
				idx2 := start + ((k + 1) % n)
				idx3 := start + ((k + 2) % n)
				c2x, c2y := toXY(idx2)
				ex, ey := toXY(idx3)
				flattenSkiaCubic(&edges, curX, curY, px, py, c2x, c2y, ex, ey, 0)
				curX, curY = ex, ey
				k += 2
				continue
			}

			// TrueType quadratic (conic) Bezier control point.
			nextIdx := start + ((k + 1) % n)
			nx, ny := toXY(nextIdx)
			if isOn(nextIdx) {
				flattenSkiaQuadMonotonic(&edges, curX, curY, px, py, nx, ny)
				curX, curY = nx, ny
				k++
			} else {
				mx, my := (px+nx)*0.5, (py+ny)*0.5
				flattenSkiaQuadMonotonic(&edges, curX, curY, px, py, mx, my)
				curX, curY = mx, my
			}
		}

		if curX != startX || curY != startY {
			appendSkiaLineEdge(&edges, curX, curY, startX, startY)
		}
		start = end + 1
	}

	return edges
}

func appendSkiaLineEdge(out *[]skiaScanEdge, x0, y0, x1, y1 float64) {
	dir := int32(1)
	if y1 < y0 {
		x0, x1 = x1, x0
		y0, y1 = y1, y0
		dir = -1
	}
	uy := snapSkiaY(y0)
	ly := snapSkiaY(y1)
	if ly <= uy {
		return
	}
	*out = append(*out, skiaScanEdge{
		x0:    x0,
		y0:    uy,
		x1:    x1,
		y1:    ly,
		invDY: 1.0 / (ly - uy),
		dir:   dir,
	})
}

// flattenSkiaQuadMonotonic splits a quadratic Bezier at any interior Y extremum
// (matching SkEdgeBuilder::addQuad) before subdividing each monotonic half.
func flattenSkiaQuadMonotonic(out *[]skiaScanEdge, x0, y0, x1, y1, x2, y2 float64) {
	denom := y0 - 2*y1 + y2
	if math.Abs(denom) > 1e-9 {
		t := (y0 - y1) / denom
		if t > 1e-6 && t < 1.0-1e-6 {
			u := 1.0 - t
			x01, y01 := u*x0+t*x1, u*y0+t*y1
			x12, y12 := u*x1+t*x2, u*y1+t*y2
			mx, my := u*x01+t*x12, u*y01+t*y12
			flattenSkiaQuadSub(out, x0, y0, x01, y01, mx, my)
			flattenSkiaQuadSub(out, mx, my, x12, y12, x2, y2)
			return
		}
	}
	flattenSkiaQuadSub(out, x0, y0, x1, y1, x2, y2)
}

func flattenSkiaQuadSub(out *[]skiaScanEdge, x0, y0, x1, y1, x2, y2 float64) {
	dx := math.Abs(x0 - 2*x1 + x2)
	dy := math.Abs(y0 - 2*y1 + y2)
	d := dx
	if dy > d {
		d = dy
	}
	// Matches SkAnalyticQuadraticEdge flatness subdivision (error <= 1/8 px).
	n := 1
	for d > 0.5 && n < 64 {
		d *= 0.25
		n *= 2
	}
	px, py := x0, y0
	for i := 1; i <= n; i++ {
		t := float64(i) / float64(n)
		u := 1.0 - t
		nx := u*u*x0 + 2*u*t*x1 + t*t*x2
		ny := u*u*y0 + 2*u*t*y1 + t*t*y2
		appendSkiaLineEdge(out, px, py, nx, ny)
		px, py = nx, ny
	}
}

func flattenSkiaCubic(out *[]skiaScanEdge, x0, y0, x1, y1, x2, y2, x3, y3 float64, depth int) {
	d1 := math.Abs(x1-(2*x0+x3)/3.0) + math.Abs(y1-(2*y0+y3)/3.0)
	d2 := math.Abs(x2-(x0+2*x3)/3.0) + math.Abs(y2-(y0+2*y3)/3.0)
	if depth >= 8 || (d1 <= 0.125 && d2 <= 0.125) {
		appendSkiaLineEdge(out, x0, y0, x3, y3)
		return
	}
	x01, y01 := (x0+x1)*0.5, (y0+y1)*0.5
	x12, y12 := (x1+x2)*0.5, (y1+y2)*0.5
	x23, y23 := (x2+x3)*0.5, (y2+y3)*0.5
	x012, y012 := (x01+x12)*0.5, (y01+y12)*0.5
	x123, y123 := (x12+x23)*0.5, (y12+y23)*0.5
	xm, ym := (x012+x123)*0.5, (y012+y123)*0.5
	flattenSkiaCubic(out, x0, y0, x01, y01, x012, y012, xm, ym, depth+1)
	flattenSkiaCubic(out, xm, ym, x123, y123, x23, y23, x3, y3, depth+1)
}
