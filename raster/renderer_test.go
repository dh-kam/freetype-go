package raster

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

func TestNewGlyphRendererFactoryPolymorphism(t *testing.T) {
	ft := NewGlyphRenderer(api.RenderProfileFreeType)
	if ft.Profile() != api.RenderProfileFreeType {
		t.Fatalf("got profile %q, want %q", ft.Profile(), api.RenderProfileFreeType)
	}
	if ft.SupportsSubpixelPositioning() {
		t.Fatalf("FreeTypeRenderer should not enable subpixel positioning")
	}

	c2d := NewGlyphRenderer(api.RenderProfileCanvas2D)
	if c2d.Profile() != api.RenderProfileCanvas2D {
		t.Fatalf("got profile %q, want %q", c2d.Profile(), api.RenderProfileCanvas2D)
	}
	if c2d.SupportsSubpixelPositioning() {
		t.Fatalf("Canvas2DRenderer should default to integer glyph positioning (Linux Skia default)")
	}
	if concrete, ok := c2d.(*Canvas2DRenderer); ok {
		concrete.SetSubpixelPositioning(true)
		if !c2d.SupportsSubpixelPositioning() {
			t.Fatalf("Canvas2DRenderer should report subpixel positioning after SetSubpixelPositioning(true)")
		}
	}

	fallback := NewGlyphRenderer("unknown-profile")
	if fallback.Profile() != api.RenderProfileFreeType {
		t.Fatalf("unknown profile should fall back to FreeType, got %q", fallback.Profile())
	}
}

func TestQuantizeSubpixelOffset(t *testing.T) {
	ft := NewFreeTypeRenderer()
	c2dDefault := NewCanvas2DRenderer()
	c2dSubpixel := NewCanvas2DRenderer()
	c2dSubpixel.SetSubpixelPositioning(true)

	cases := []struct {
		pos       int32
		ftWhole   int
		c2dWhole  int
		c2dSubX26 int32
	}{
		{0, 0, 0, 0},
		{16, 0, 0, 16},     // +0.25px
		{32, 1, 0, 32},     // +0.50px (integer snaps to 1, 4-phase keeps 0 + 0.50)
		{48, 1, 0, 48},     // +0.75px
		{60, 1, 1, 0},      // +0.9375px -> rounds to 1 + 0.00
		{2720, 43, 42, 32}, // 42.50px
		{-32, -1, -1, 32},  // -0.50px = -1 + 0.50px
		{-16, 0, -1, 48},   // -0.25px = -1 + 0.75px
	}

	for _, tc := range cases {
		fw, fs := ft.QuantizeSubpixelOffset(tc.pos)
		if fw != tc.ftWhole || fs != 0 {
			t.Errorf("FreeType.QuantizeSubpixelOffset(%d) = (%d, %d), want (%d, 0)", tc.pos, fw, fs, tc.ftWhole)
		}
		dw, ds := c2dDefault.QuantizeSubpixelOffset(tc.pos)
		if dw != tc.ftWhole || ds != 0 {
			t.Errorf("Canvas2D(default).QuantizeSubpixelOffset(%d) = (%d, %d), want (%d, 0)", tc.pos, dw, ds, tc.ftWhole)
		}
		cw, cs := c2dSubpixel.QuantizeSubpixelOffset(tc.pos)
		if cw != tc.c2dWhole || cs != tc.c2dSubX26 {
			t.Errorf("Canvas2D(subpixel).QuantizeSubpixelOffset(%d) = (%d, %d), want (%d, %d)", tc.pos, cw, cs, tc.c2dWhole, tc.c2dSubX26)
		}
	}
}

func TestQuantizeSubpixelOffsetCustomPhases(t *testing.T) {
	c2d := NewCanvas2DRenderer()
	c2d.SetSubpixelPositioning(true)

	if got := c2d.SubpixelPhases(); got != api.DefaultSubpixelPhases {
		t.Fatalf("default SubpixelPhases() = %d, want %d", got, api.DefaultSubpixelPhases)
	}

	// Out-of-range normalization/clamping.
	c2d.SetSubpixelPhases(0)
	if got := c2d.SubpixelPhases(); got != api.DefaultSubpixelPhases {
		t.Fatalf("SetSubpixelPhases(0) -> %d, want %d", got, api.DefaultSubpixelPhases)
	}
	c2d.SetSubpixelPhases(128)
	if got := c2d.SubpixelPhases(); got != 64 {
		t.Fatalf("SetSubpixelPhases(128) -> %d, want 64", got)
	}

	cases := []struct {
		phases int
		pos    int32
		whole  int
		sub    int32
	}{
		// 1 phase: integer snap
		{1, 32, 1, 0},
		{1, -32, -1, 0},
		// 2 phases: half-pixel steps (0, 32)
		{2, 15, 0, 0},
		{2, 16, 0, 32},
		{2, 47, 0, 32},
		{2, 48, 1, 0},
		{2, -16, 0, 0},
		{2, -17, -1, 32},
		// 8 phases: 1/8-pixel steps (0, 8, 16, ..., 56)
		{8, 4, 0, 8},
		{8, 3, 0, 0},
		{8, 60, 1, 0},
		{8, -5, -1, 56},
		{8, -64, -1, 0},
		// 64 phases: exact 26.6 subpixel units
		{64, 19, 0, 19},
		{64, -1, -1, 63},
		// Non-power-of-two (3 phases -> 0, 21, 43)
		{3, 0, 0, 0},
		{3, 21, 0, 21},
		{3, 43, 0, 43},
		{3, 60, 1, 0},
	}

	for _, tc := range cases {
		c2d.SetSubpixelPhases(tc.phases)
		w, s := c2d.QuantizeSubpixelOffset(tc.pos)
		if w != tc.whole || s != tc.sub {
			t.Errorf("phases=%d pos=%d: got (%d, %d), want (%d, %d)", tc.phases, tc.pos, w, s, tc.whole, tc.sub)
		}
		if s < 0 || s >= 64 {
			t.Errorf("phases=%d pos=%d: subpixel %d out of [0,63]", tc.phases, tc.pos, s)
		}
	}
}

func TestCanvas2DRendererSubpixelPhaseShiftsCoverageWithoutMutatingOutline(t *testing.T) {
	// 2x4px solid vertical bar at X in [0, 128], Y in [0, 256]
	outline := &core.Outline{
		Points: []api.Vector{
			{X: 0, Y: 0},
			{X: 128, Y: 0},
			{X: 128, Y: 256},
			{X: 0, Y: 256},
		},
		Tags:     []byte{1, 1, 1, 1},
		Contours: []int{3},
	}

	c2d := NewCanvas2DRenderer()
	bmp0, err := c2d.RenderOutline(outline, api.RenderRequest{
		PointCount:  4,
		Mode:        api.RenderModeNormal,
		LoadFlags:   api.LoadRender,
		SubpixelX26: 0,
	})
	if err != nil {
		t.Fatalf("phase 0 render failed: %v", err)
	}
	bmpHalf, err := c2d.RenderOutline(outline, api.RenderRequest{
		PointCount:  4,
		Mode:        api.RenderModeNormal,
		LoadFlags:   api.LoadRender,
		SubpixelX26: 32, // +0.5px shift
	})
	if err != nil {
		t.Fatalf("phase 0.5 render failed: %v", err)
	}

	// Original outline coordinates must NOT be mutated by subpixel rendering.
	if outline.Points[0].X != 0 || outline.Points[1].X != 128 {
		t.Fatalf("RenderOutline mutated input outline: X=(%d,%d)", outline.Points[0].X, outline.Points[1].X)
	}

	// At phase 0, 2px bar fits in 2 columns (255, 255). At phase +0.5px, bar spans 3 columns (~127, 255, ~128).
	if bmp0.GetWidth() != 2 {
		t.Fatalf("phase 0 width = %d, want 2", bmp0.GetWidth())
	}
	if bmpHalf.GetWidth() != 3 {
		t.Fatalf("phase +0.5 width = %d, want 3", bmpHalf.GetWidth())
	}
	row := bmpHalf.GetBuffer()[:3]
	if row[0] < 100 || row[0] > 155 || row[1] != 255 || row[2] < 100 || row[2] > 155 {
		t.Fatalf("unexpected half-pixel coverage row: %v", row)
	}
}

type testFloatOutline struct {
	*core.Outline
	floatPts [][2]float32
}

func (o *testFloatOutline) GetFloatPoints() [][2]float32 {
	return o.floatPts
}

func TestCanvas2DRendererFloatOutlineProviderPrecisionAndPlacement(t *testing.T) {
	// Two disjoint bars (non-convex) whose X coordinate has sub-1/64 fractional precision
	// (0.25390625 = 65/256) that would truncate in 26.6.
	base := &core.Outline{
		Points: []api.Vector{
			{X: 16, Y: 0}, {X: 64, Y: 0}, {X: 64, Y: 128}, {X: 16, Y: 128},
			{X: 192, Y: 0}, {X: 256, Y: 0}, {X: 256, Y: 128}, {X: 192, Y: 128},
		},
		Tags:     []byte{1, 1, 1, 1, 1, 1, 1, 1},
		Contours: []int{3, 7},
	}
	fo := &testFloatOutline{
		Outline: base,
		floatPts: [][2]float32{
			{1.25390625, 0.0}, {2.0, 0.0}, {2.0, 2.0}, {1.25390625, 2.0},
			{4.0, 0.0}, {5.0, 0.0}, {5.0, 2.0}, {4.0, 2.0},
		},
	}

	c2d := NewCanvas2DRenderer()
	c2d.SetGammaLUT(nil)
	bmp, err := c2d.RenderOutline(fo, api.RenderRequest{
		PointCount: 8,
		Mode:       api.RenderModeNormal,
		LoadFlags:  api.LoadRender,
	})
	if err != nil {
		t.Fatalf("RenderOutline(FloatOutlineProvider) failed: %v", err)
	}
	left, top, placed := api.GetBitmapPlacement(bmp)
	if !placed || left != 1 || top != 2 {
		t.Fatalf("placement = (%d,%d,placed=%v), want (1,2,placed=true)", left, top, placed)
	}
	if bmp.GetWidth() != 4 || bmp.GetRows() != 2 {
		t.Fatalf("size = %dx%d, want 4x2", bmp.GetWidth(), bmp.GetRows())
	}
	// Left bar spans [0.25390625, 1.0] -> width = 191/256 -> trapezoid_to_alpha = 191.
	if got := bmp.GetBuffer()[0]; got != 191 {
		t.Errorf("float sub-1/64 pixel coverage = %d, want 191", got)
	}
}

func TestCloneOutlineWithF26Dot6MidpointsAndShift(t *testing.T) {
	// Straight-line outline without shift hits zero-alloc fast path (returns nil).
	rect := &core.Outline{
		Points:   []api.Vector{{X: 0, Y: 0}, {X: 64, Y: 0}, {X: 64, Y: 64}, {X: 0, Y: 64}},
		Tags:     []byte{1, 1, 1, 1},
		Contours: []int{3},
	}
	if got := cloneOutlineWithF26Dot6MidpointsAndShift(rect, 4, 0, 0); got != nil {
		t.Fatalf("expected nil fast-path for outline without consecutive off-curve points, got %+v", got)
	}

	// Consecutive off-curve quadratic points must truncate midpoints toward zero
	// in Y-up F26Dot6 arithmetic (matching skrifa PointCoord::midpoint for F26Dot6)
	// before applying subpixel shift:
	//   positive odd sum: (780 + 261) / 2 = 520, (357 + 324) / 2 = 340
	//   negative odd sum: (-11 + -4) / 2 = -7 (not floor -8!)
	quad := &core.Outline{
		Points: []api.Vector{
			{X: 357, Y: 780},
			{X: 324, Y: 261},
			{X: -11, Y: -11},
			{X: -4, Y: -4},
		},
		Tags:     []byte{0, 0, 0, 0},
		Contours: []int{3},
	}
	expanded := cloneOutlineWithF26Dot6MidpointsAndShift(quad, 4, 16, 0)
	if expanded == nil {
		t.Fatal("expected expanded outline for consecutive off-curve points")
	}
	// Find inserted on-curve midpoints and verify exact truncation toward zero + subpixel shift (+16 in X).
	wantMid01 := api.Vector{X: (357+324)/2 + 16, Y: (780 + 261) / 2}
	wantMid23 := api.Vector{X: (-11-4)/2 + 16, Y: (-11 - 4) / 2}
	found01, found23 := false, false
	for i, p := range expanded.Points {
		if expanded.Tags[i]&1 == 0 {
			continue
		}
		if p == wantMid01 {
			found01 = true
		}
		if p == wantMid23 {
			found23 = true
		}
	}
	if !found01 {
		t.Errorf("missing positive F26Dot6 midpoint %+v in %+v", wantMid01, expanded.Points)
	}
	if !found23 {
		t.Errorf("missing negative trunc-toward-zero F26Dot6 midpoint %+v in %+v", wantMid23, expanded.Points)
	}
}

type countingHinter struct {
	calls atomic.Int64
}

func (h *countingHinter) Hint(outline api.Outline, size int32) error {
	h.calls.Add(1)
	return nil
}

func TestRenderersSetHintingEnabled(t *testing.T) {
	outline := &core.Outline{
		Points: []api.Vector{
			{X: 0, Y: 10},
			{X: 256, Y: 10},
			{X: 256, Y: 520},
			{X: 0, Y: 520},
		},
		Tags:     []byte{1, 1, 1, 1},
		Contours: []int{3},
	}

	ftHinter := &countingHinter{}
	ft := NewFreeTypeRendererWithServices(nil, ftHinter)
	if !ft.HintingEnabled() {
		t.Fatal("FreeTypeRenderer.HintingEnabled() = false, want true by default")
	}
	ft.SetHintingEnabled(false)
	if ft.HintingEnabled() {
		t.Fatal("FreeTypeRenderer.HintingEnabled() = true, want false after SetHintingEnabled(false)")
	}
	if err := ft.HintOutline(outline, api.RenderRequest{PPEM: 16, LoadFlags: api.LoadForceAutohint}); err != nil {
		t.Fatalf("FreeTypeRenderer.HintOutline failed: %v", err)
	}
	if ftHinter.calls.Load() != 0 {
		t.Fatalf("FreeTypeRenderer called hinter %d times while hinting disabled, want 0", ftHinter.calls.Load())
	}
	ft.SetHintingEnabled(true)
	if err := ft.HintOutline(outline, api.RenderRequest{PPEM: 16, LoadFlags: api.LoadForceAutohint}); err != nil {
		t.Fatalf("FreeTypeRenderer.HintOutline failed after re-enable: %v", err)
	}
	if ftHinter.calls.Load() != 1 {
		t.Fatalf("FreeTypeRenderer called hinter %d times after re-enable, want 1", ftHinter.calls.Load())
	}

	c2dHinter := &countingHinter{}
	c2d := NewCanvas2DRendererWithServices(nil, c2dHinter)
	if !c2d.HintingEnabled() {
		t.Fatal("Canvas2DRenderer.HintingEnabled() = false, want true by default")
	}
	c2d.SetHintingEnabled(false)
	if c2d.HintingEnabled() {
		t.Fatal("Canvas2DRenderer.HintingEnabled() = true, want false after SetHintingEnabled(false)")
	}
	if err := c2d.HintOutline(outline, api.RenderRequest{PPEM: 16, LoadFlags: api.LoadDefault}); err != nil {
		t.Fatalf("Canvas2DRenderer.HintOutline failed: %v", err)
	}
	if c2dHinter.calls.Load() != 0 {
		t.Fatalf("Canvas2DRenderer called hinter %d times while hinting disabled, want 0", c2dHinter.calls.Load())
	}
	c2d.SetHintingEnabled(true)
	if err := c2d.HintOutline(outline, api.RenderRequest{PPEM: 16, LoadFlags: api.LoadDefault}); err != nil {
		t.Fatalf("Canvas2DRenderer.HintOutline failed after re-enable: %v", err)
	}
	if c2dHinter.calls.Load() != 1 {
		t.Fatalf("Canvas2DRenderer called hinter %d times after re-enable, want 1", c2dHinter.calls.Load())
	}
}

func TestCanvas2DRendererConcurrentAccess(t *testing.T) {
	// Deliberately start with a zero-value Canvas2DRenderer (lightHinter == nil)
	// to exercise concurrent lazy lightHinter initialization alongside mutations
	// to gammaLUT, subpixelPositioning, and hintingDisabled.
	c2d := &Canvas2DRenderer{rasterizer: NewSkiaSuperScanRasterizer()}
	lutA := SkiaLinuxBlackMaskLUT()
	lutB := BuildSkiaMaskGammaLUT(0, 1.8, 0.4)

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				if (id+i)%3 == 0 {
					c2d.SetGammaLUT(&lutA)
				} else if (id+i)%3 == 1 {
					c2d.SetGammaLUT(&lutB)
				} else {
					c2d.SetGammaLUT(nil)
				}
				_ = c2d.GammaLUT()
				c2d.SetSubpixelPositioning((id+i)%2 == 0)
				_ = c2d.SupportsSubpixelPositioning()
				_, _ = c2d.QuantizeSubpixelOffset(int32(i * 17))
				c2d.SetHintingEnabled((id+i)%4 != 0)
				_ = c2d.HintingEnabled()

				outline := &core.Outline{
					Points: []api.Vector{
						{X: 16, Y: 10},
						{X: 144, Y: 10},
						{X: 144, Y: 260},
						{X: 16, Y: 260},
					},
					Tags:     []byte{1, 1, 1, 1},
					Contours: []int{3},
				}
				if err := c2d.HintOutline(outline, api.RenderRequest{PPEM: 16, LoadFlags: api.LoadDefault}); err != nil {
					t.Errorf("concurrent HintOutline failed: %v", err)
					return
				}
				bmp, err := c2d.RenderOutline(outline, api.RenderRequest{
					PointCount: 4,
					Mode:       api.RenderModeNormal,
					LoadFlags:  api.LoadRender,
					PPEM:       16,
				})
				if err != nil {
					t.Errorf("concurrent RenderOutline failed: %v", err)
					return
				}
				if bmp == nil || bmp.GetWidth() == 0 {
					t.Errorf("concurrent RenderOutline returned empty bitmap")
					return
				}
			}
		}(g)
	}
	wg.Wait()
}
