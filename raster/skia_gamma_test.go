package raster

import (
	"sync"
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

func TestSkiaLinuxBlackMaskLUTMatchesChrome156(t *testing.T) {
	// Ground-truth (rawAlpha -> chromeAlpha) samples empirically captured from
	// headless Linux Google Chrome 156 Canvas2D (#000000, SK_GAMMA_EXPONENT=1.2,
	// SK_GAMMA_CONTRAST=0.2) across sizes 12..120px on NotoSans vertical stems.
	want := map[byte]byte{
		0: 0, 4: 4, 8: 8, 12: 12, 16: 16, 20: 20, 24: 24, 28: 28,
		32: 32, 36: 36, 40: 40, 44: 44, 48: 48, 52: 52, 56: 56, 60: 60,
		64: 64, 68: 67, 72: 71, 76: 75, 80: 79, 84: 83, 88: 87, 92: 91,
		96: 95, 100: 98, 104: 102, 108: 106, 112: 110, 116: 114, 120: 118, 124: 121,
		128: 125, 132: 129, 136: 133, 140: 137, 144: 141, 148: 144, 152: 148, 156: 152,
		160: 156, 164: 160, 168: 163, 172: 167, 176: 171, 180: 175, 184: 179, 188: 183,
		192: 187, 196: 190, 200: 194, 204: 198, 208: 202, 212: 206, 216: 210, 220: 214,
		228: 222, 232: 227, 236: 231, 240: 235, 244: 240, 248: 245, 252: 250, 255: 255,
	}

	lut := SkiaLinuxBlackMaskLUT()
	for raw, exp := range want {
		if got := lut[raw]; got != exp {
			t.Errorf("SkiaLinuxBlackMaskLUT[%d] = %d, want %d", raw, got, exp)
		}
	}
}

func TestBuildSkiaMaskGammaLUTAllLuminanceBucketsMatchChrome156(t *testing.T) {
	// Ground-truth samples captured from headless Linux Chrome 156 across all 8
	// SkTMaskGamma<3,3,3> luminance buckets (#000000 .. #ffffff) on NotoSans "H" 34px.
	inAlphas := [5]byte{52, 92, 180, 192, 220}
	buckets := []struct {
		lum  uint8
		want [5]byte
	}{
		{0x00, [5]byte{52, 91, 175, 187, 214}},
		{0x10, [5]byte{52, 91, 175, 187, 214}},
		{0x20, [5]byte{53, 94, 180, 192, 220}},
		{0x40, [5]byte{54, 95, 183, 194, 221}},
		{0x60, [5]byte{55, 96, 184, 196, 222}},
		{0x80, [5]byte{56, 98, 185, 197, 223}},
		{0xa0, [5]byte{58, 100, 186, 198, 223}},
		{0xc0, [5]byte{61, 103, 188, 199, 224}},
		{0xe0, [5]byte{67, 108, 190, 201, 225}},
		{0xff, [5]byte{67, 108, 190, 201, 225}},
	}

	for _, tc := range buckets {
		lut := BuildSkiaMaskGammaLUT(tc.lum, SkiaLinuxGammaExponent, SkiaLinuxGammaContrast)
		for i, a := range inAlphas {
			if got := lut[a]; got != tc.want[i] {
				t.Errorf("lum=0x%02x alpha=%d: got %d, want %d", tc.lum, a, got, tc.want[i])
			}
		}
	}
}

func TestSkMulDiv255RoundExhaustive(t *testing.T) {
	for a := 0; a <= 255; a++ {
		for b := 0; b <= 255; b++ {
			want := uint8((a*b + 127) / 255)
			if got := SkMulDiv255Round(uint8(a), uint8(b)); got != want {
				t.Fatalf("SkMulDiv255Round(%d, %d) = %d, want %d", a, b, got, want)
			}
		}
	}
}

func TestSkiaSrcOverAlpha(t *testing.T) {
	cases := [][3]uint8{
		{0, 0, 0},
		{0, 137, 137},
		{137, 0, 137},
		{255, 100, 255},
		{100, 255, 255},
		{128, 128, 192},
		{64, 64, 112},
		{48, 187, 199}, // SkPMSrcOver: 48 + ((187 * 208) >> 8) = 48 + 151 = 199
	}
	for _, tc := range cases {
		if got := SkiaSrcOverAlpha(tc[0], tc[1]); got != tc[2] {
			t.Errorf("SkiaSrcOverAlpha(%d, %d) = %d, want %d", tc[0], tc[1], got, tc[2])
		}
	}
}

func TestSkiaSuperScanRasterizerSubrowQuantizationAndHorizontalPrecision(t *testing.T) {
	r := NewSkiaSuperScanRasterizer()

	// 1. Non-convex path (two bars) exercises SkScan_AAAPath aaa_walk_edges:
	//    - 1/4-pixel SnapY quantization with 3/4 decomposed into 1/4 + 1/2 -> 64 + 128 = 192
	//    - 64-level horizontal precision via trapezoid_to_alpha (area >> 8 = 4*k)
	yCases := []struct {
		top26 int32
		want  byte
	}{
		{4, 0},    // snaps to 0/4
		{16, 64},  // snaps to 1/4
		{32, 128}, // snaps to 2/4
		{48, 192}, // snaps to 3/4 (1/4 + 1/2 -> 64 + 128)
		{60, 255}, // snaps to 4/4
	}
	for _, tc := range yCases {
		// Two disjoint rectangles -> multi-contour (non-convex), exercises aaa_walk_edges.
		outline := &core.Outline{
			Points: []api.Vector{
				{X: 0, Y: 0}, {X: 64, Y: 0}, {X: 64, Y: tc.top26}, {X: 0, Y: tc.top26},
				{X: 128, Y: 0}, {X: 192, Y: 0}, {X: 192, Y: tc.top26}, {X: 128, Y: tc.top26},
			},
			Tags:     []byte{1, 1, 1, 1, 1, 1, 1, 1},
			Contours: []int{3, 7},
		}
		bmp := core.NewBitmap(3, 1)
		if err := r.Render(outline, bmp); err != nil {
			t.Fatalf("Render failed: %v", err)
		}
		if got := bmp.GetBuffer()[0]; got != tc.want {
			t.Errorf("non-convex top26=%d: got coverage %d, want %d", tc.top26, got, tc.want)
		}
	}

	// Vertical edge at X = k/64 on non-convex outline yields exact 4*k via trapezoid_to_alpha.
	for _, k := range []int32{1, 5, 13, 23, 32, 45, 55, 63} {
		outline := &core.Outline{
			Points: []api.Vector{
				{X: 0, Y: 0}, {X: k, Y: 0}, {X: k, Y: 64}, {X: 0, Y: 64},
				{X: 128, Y: 0}, {X: 192, Y: 0}, {X: 192, Y: 64}, {X: 128, Y: 64},
			},
			Tags:     []byte{1, 1, 1, 1, 1, 1, 1, 1},
			Contours: []int{3, 7},
		}
		bmp := core.NewBitmap(3, 1)
		if err := r.Render(outline, bmp); err != nil {
			t.Fatalf("Render failed: %v", err)
		}
		want := byte(k * 4)
		if got := bmp.GetBuffer()[0]; got != want {
			t.Errorf("non-convex x=%d/64: got coverage %d, want %d", k, got, want)
		}
	}

	// 2. Narrow convex rectangle (< 3px wide) exercises aaa_walk_convex_edges:
	//    fixed_to_alpha(w) = SkFixedRoundToInt(255 * w).
	for _, k := range []int32{1, 5, 13, 23, 32, 45, 55, 63} {
		outline := &core.Outline{
			Points: []api.Vector{
				{X: 0, Y: 0}, {X: k, Y: 0}, {X: k, Y: 64}, {X: 0, Y: 64},
			},
			Tags:     []byte{1, 1, 1, 1},
			Contours: []int{3},
		}
		bmp := core.NewBitmap(1, 1)
		if err := r.Render(outline, bmp); err != nil {
			t.Fatalf("Render convex failed: %v", err)
		}
		want := skFixedToAlpha(k << 10)
		if got := bmp.GetBuffer()[0]; got != want {
			t.Errorf("convex x=%d/64: got coverage %d, want %d", k, got, want)
		}
	}

	// 3. Fat axis-aligned rectangle (width >= 3px) exercises SkBlitter::blitFatAntiRect:
	//    no 1/4-px SnapY, scalar_to_alpha(a) = snapAlpha(uint8(a * 255)).
	fatRect := &core.Outline{
		Points: []api.Vector{
			{X: 0, Y: 4}, {X: 256, Y: 4}, {X: 256, Y: 128}, {X: 0, Y: 128},
		},
		Tags:     []byte{1, 1, 1, 1},
		Contours: []int{3},
	}
	bmpFat := core.NewBitmap(4, 2)
	if err := r.Render(fatRect, bmpFat); err != nil {
		t.Fatalf("Render fat rect failed: %v", err)
	}
	// partialT = 1 - 4/64 = 0.9375 -> uint8(0.9375 * 255) = 239 (NOT 255 from SnapY!).
	if got := bmpFat.GetBuffer()[1]; got != 239 {
		t.Errorf("fat rect top row = %d, want 239", got)
	}
	if got := bmpFat.GetBuffer()[4+1]; got != 255 {
		t.Errorf("fat rect bottom row = %d, want 255", got)
	}
}

func TestSkiaSuperScanRasterizerCurvesAndLargeMaskSnapAlpha(t *testing.T) {
	r := NewSkiaSuperScanRasterizer()

	// Quadratic Bezier diamond/circle with non-zero winding hole (exercises
	// SkChopQuadAtYExtrema, SkAnalyticQuadraticEdge, and SafeRLEAdditiveBlitter
	// because 40x40 > MaskAdditiveBlitter::kMAX_WIDTH=32).
	outer := [][2]float32{
		{20, 1}, {39, 1}, {39, 20}, {39, 39},
		{20, 39}, {1, 39}, {1, 20}, {1, 1},
	}
	inner := [][2]float32{
		{20, 10}, {10, 10}, {10, 20}, {10, 30},
		{20, 30}, {30, 30}, {30, 20}, {30, 10},
	}
	pts := append(outer, inner...)
	tags := []byte{1, 0, 1, 0, 1, 0, 1, 0, 1, 0, 1, 0, 1, 0, 1, 0}
	contours := []int{7, 15}

	bmp := core.NewBitmap(40, 40)
	if err := r.RenderFloat(pts, tags, contours, bmp); err != nil {
		t.Fatalf("RenderFloat quad ring failed: %v", err)
	}
	buf := bmp.GetBuffer()
	// Center of hole must be 0.
	if got := buf[20*40+20]; got != 0 {
		t.Errorf("quad ring center = %d, want 0", got)
	}
	// Ring body at (20, 5) and (5, 20) must be 255.
	if got := buf[5*40+20]; got != 255 {
		t.Errorf("quad ring top = %d, want 255", got)
	}
	if got := buf[20*40+5]; got != 255 {
		t.Errorf("quad ring left = %d, want 255", got)
	}

	// Cubic Bezier circle (exercises SkChopCubicAtYExtrema + SkAnalyticCubicEdge).
	const k = float32(0.55228475 * 14.0)
	const cx, cy, rad = float32(16), float32(16), float32(14)
	cubicPts := [][2]float32{
		{cx, cy - rad},
		{cx + k, cy - rad}, {cx + rad, cy - k}, {cx + rad, cy},
		{cx + rad, cy + k}, {cx + k, cy + rad}, {cx, cy + rad},
		{cx - k, cy + rad}, {cx - rad, cy + k}, {cx - rad, cy},
		{cx - rad, cy - k}, {cx - k, cy - rad},
	}
	cubicTags := []byte{1, 2, 2, 1, 2, 2, 1, 2, 2, 1, 2, 2}
	bmpCubic := core.NewBitmap(32, 32)
	if err := r.RenderFloat(cubicPts, cubicTags, []int{11}, bmpCubic); err != nil {
		t.Fatalf("RenderFloat cubic circle failed: %v", err)
	}
	cbuf := bmpCubic.GetBuffer()
	if got := cbuf[16*32+16]; got != 255 {
		t.Errorf("cubic circle center = %d, want 255", got)
	}
	if got := cbuf[0]; got != 0 {
		t.Errorf("cubic circle corner = %d, want 0", got)
	}
}

func TestSkiaSuperScanRasterizerClippedAndConcurrentSafety(t *testing.T) {
	r := NewSkiaSuperScanRasterizer()

	// Outline partially extending outside bitmap bounds (negative Y and > w, h).
	pts := [][2]float32{
		{-4.25, -3.5}, {12.75, -2.0}, {14.5, 13.25}, {-2.5, 11.75},
	}
	tags := []byte{1, 1, 1, 1}
	contours := []int{3}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			bmp := core.NewBitmap(10, 10)
			if err := r.RenderFloat(pts, tags, contours, bmp); err != nil {
				t.Errorf("concurrent RenderFloat failed: %v", err)
			}
			if bmp.GetBuffer()[5*10+5] != 255 {
				t.Errorf("expected center pixel to be covered, got %d", bmp.GetBuffer()[5*10+5])
			}
		}()
	}
	wg.Wait()
}

func TestSkPathPointCountSkipsDuplicatesAndCountsImpliedMidpoints(t *testing.T) {
	// Contour with duplicate consecutive on-curve point ([1]==[2]) and
	// two consecutive off-curve points ([3], [4]) producing an implied midpoint.
	pts := [][2]float32{
		{0, 0},
		{10, 0},
		{10, 0}, // degenerate duplicate lineTo -> skipped
		{10, 5}, // off-curve 1
		{5, 10}, // off-curve 2
		{0, 10}, // on-curve
	}
	tags := []byte{1, 1, 1, 0, 0, 1}
	// Expected SkPath points: moveTo(1) + lineTo(1) + quadTo(2) + quadTo(2) = 6 (close adds 0).
	if got := skPathPointCount(pts, tags, []int{5}); got != 6 {
		t.Fatalf("skPathPointCount = %d, want 6", got)
	}

	// Contour ending with an explicit point equal to contour start: closing lineTo(start)
	// is omitted because SkPath::close() already closes back to startPt.
	closedPts := [][2]float32{
		{0, 0},
		{10, 0},
		{10, 10},
		{0, 0},
	}
	closedTags := []byte{1, 1, 1, 1}
	if got := skPathPointCount(closedPts, closedTags, []int{3}); got != 3 {
		t.Fatalf("skPathPointCount(explicit closing point) = %d, want 3", got)
	}
}

func TestSkiaSuperScanOverlappingOppositeEdgesStableOrder(t *testing.T) {
	// Emulate FA6 U+F000 inner cutout with coincident opposite-winding diagonal edges
	// followed by a nearby inner edge; stable edge sort preserves contour order so the
	// main solid diagonal uses realBlitAntiH without RLE snapAlpha distortion.
	pts := [][2]float32{
		// Outer CCW (Y-down, winding +1) box [0..36] x [0..35] (forces RLE path since width > 32)
		{0, 0}, {0, 35}, {36, 35}, {36, 0},
		// Inner CW (Y-down, winding -1) triangle with coincident opposite diagonal [5]->[6] (+1) and [6]->[7] (-1)
		{17.78125, 14.046875}, // [4]
		{8.015625, 4.28125},   // [5]
		{17.78125, 14.125},    // [6]
		{8.015625, 4.28125},   // [7]
		{27.546875, 4.28125},  // [8]
	}
	tags := []byte{1, 1, 1, 1, 1, 1, 1, 1, 1}
	bmp := core.NewBitmap(36, 35)
	if err := NewSkiaSuperScanRasterizer().RenderFloat(pts, tags, []int{3, 8}, bmp); err != nil {
		t.Fatalf("RenderFloat failed: %v", err)
	}
	// Row y=5, x=8 lies on the inner diagonal with ~98% coverage (raw 250, unsnapped).
	if got := bmp.GetBuffer()[5*36+8]; got != 250 {
		t.Fatalf("diagonal pixel (8,5) = %d, want 250 (unsnapped via stable edge ordering)", got)
	}
}
