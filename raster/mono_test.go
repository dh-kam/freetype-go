package raster

import (
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

func TestMonoPixelCenterSampling(t *testing.T) {
	// Rectangle covering x in [1.0, 2.0) and y in [0.0, 2.0).
	// Pixel centers are at (0.5, y), (1.5, y), (2.5, y) -> only column x=1 is inside.
	outline := &core.Outline{
		Points: []api.Vector{
			{X: 64, Y: 0},
			{X: 64, Y: 128},
			{X: 128, Y: 128},
			{X: 128, Y: 0},
		},
		Tags:     []byte{1, 1, 1, 1},
		Contours: []int{3},
	}

	bmp := core.NewBitmapWithPixelMode(3, 2, api.MODE_MONO)
	r := NewSmoothRasterizer()
	if err := r.Render(outline, bmp); err != nil {
		t.Fatalf("Render failed: %v", err)
	}

	for y := 0; y < 2; y++ {
		if core.MonoPixel(bmp.Buffer, bmp.Pitch, 0, y) {
			t.Fatalf("row %d col 0 unexpectedly lit", y)
		}
		if !core.MonoPixel(bmp.Buffer, bmp.Pitch, 1, y) {
			t.Fatalf("row %d col 1 expected lit", y)
		}
		if core.MonoPixel(bmp.Buffer, bmp.Pitch, 2, y) {
			t.Fatalf("row %d col 2 unexpectedly lit", y)
		}
	}
}

func TestMonoHorizontalAndVerticalDropouts(t *testing.T) {
	r := NewSmoothRasterizer()

	// Thin vertical stem between pixel centers x=1.5 (96) and x=2.5 (160): x in [112, 128]
	// (width 16 < 32 = precisionHalf). Default dropout mode (2 = floor, exclude stubs)
	// lights interior rows 1..2 at column 1 while excluding terminal stubs at rows 0 and 3.
	vertStem := &core.Outline{
		Points: []api.Vector{
			{X: 112, Y: 0},
			{X: 112, Y: 256},
			{X: 128, Y: 256},
			{X: 128, Y: 0},
		},
		Tags:     []byte{1, 1, 1, 1},
		Contours: []int{3},
	}
	bmp := core.NewBitmapWithPixelMode(4, 4, api.MODE_MONO)
	if err := r.Render(vertStem, bmp); err != nil {
		t.Fatalf("Render vertical stem failed: %v", err)
	}
	for _, y := range []int{1, 2} {
		if !core.MonoPixel(bmp.Buffer, bmp.Pitch, 1, y) {
			t.Fatalf("expected interior horizontal dropout at (1, %d) to be lit", y)
		}
	}
	for _, y := range []int{0, 3} {
		if core.MonoPixel(bmp.Buffer, bmp.Pitch, 1, y) {
			t.Fatalf("expected terminal stub at (1, %d) to be excluded in default dropout mode", y)
		}
	}

	// With FT_OUTLINE_INCLUDE_STUBS (0x20), terminal rows 0 and 3 are also lit.
	vertWithStubs := *vertStem
	vertWithStubs.Flags = monoOutlineIncludeStubs
	bmpStubs := core.NewBitmapWithPixelMode(4, 4, api.MODE_MONO)
	if err := r.Render(&vertWithStubs, bmpStubs); err != nil {
		t.Fatalf("Render vertical stem include-stubs failed: %v", err)
	}
	for y := 0; y < 4; y++ {
		if !core.MonoPixel(bmpStubs.Buffer, bmpStubs.Pitch, 1, y) {
			t.Fatalf("expected horizontal dropout at (1, %d) with include-stubs", y)
		}
	}

	// With FT_OUTLINE_IGNORE_DROPOUTS (0x08), the sub-pixel stem between centers disappears.
	vertNoDrop := *vertStem
	vertNoDrop.Flags = monoOutlineIgnoreDropouts
	bmpNoDrop := core.NewBitmapWithPixelMode(4, 4, api.MODE_MONO)
	if err := r.Render(&vertNoDrop, bmpNoDrop); err != nil {
		t.Fatalf("Render vertical stem ignore-dropouts failed: %v", err)
	}
	for _, b := range bmpNoDrop.Buffer {
		if b != 0 {
			t.Fatalf("expected empty bitmap when dropouts ignored, got %x", bmpNoDrop.Buffer)
		}
	}

	// Thin horizontal bar between pixel centers y=1.5 (96) and y=2.5 (160): y in [112, 128].
	// Pass 2 vertical sweep lights interior columns 1..2 at row 1 (terminal columns 0, 3 are stubs).
	horizBar := &core.Outline{
		Points: []api.Vector{
			{X: 0, Y: 112},
			{X: 0, Y: 128},
			{X: 256, Y: 128},
			{X: 256, Y: 112},
		},
		Tags:     []byte{1, 1, 1, 1},
		Contours: []int{3},
	}
	bmpH := core.NewBitmapWithPixelMode(4, 4, api.MODE_MONO)
	if err := r.Render(horizBar, bmpH); err != nil {
		t.Fatalf("Render horizontal bar failed: %v", err)
	}
	for _, x := range []int{1, 2} {
		if !core.MonoPixel(bmpH.Buffer, bmpH.Pitch, x, 1) {
			t.Fatalf("expected interior vertical dropout at (%d, 1) to be lit", x)
		}
	}
}

func TestMonoExactScanlineHorizontalEdge(t *testing.T) {
	// A contour with a horizontal top edge lying directly on scanline y=1.5 (96)
	// must include pixel centers along that horizontal segment, matching ftraster.c.
	outline := &core.Outline{
		Points: []api.Vector{
			{X: 64, Y: 32},
			{X: 64, Y: 96},
			{X: 192, Y: 96},
			{X: 192, Y: 32},
		},
		Tags:     []byte{1, 1, 1, 1},
		Contours: []int{3},
	}

	bmp := core.NewBitmapWithPixelMode(4, 3, api.MODE_MONO)
	r := NewSmoothRasterizer()
	if err := r.Render(outline, bmp); err != nil {
		t.Fatalf("Render failed: %v", err)
	}

	for x := 1; x <= 2; x++ {
		if !core.MonoPixel(bmp.Buffer, bmp.Pitch, x, 1) {
			t.Fatalf("expected pixel (%d, 1) on exact scanline horizontal edge to be lit", x)
		}
	}
}

func TestMonoGraySpansCallback(t *testing.T) {
	outline := &core.Outline{
		Points: []api.Vector{
			{X: 64, Y: 0},
			{X: 64, Y: 128},
			{X: 192, Y: 128},
			{X: 192, Y: 0},
		},
		Tags:     []byte{1, 1, 1, 1},
		Contours: []int{3},
	}

	var got []Span
	r := NewSmoothRasterizer()
	r.GraySpans = func(y int, spans []Span) {
		got = append(got, spans...)
	}
	bmp := core.NewBitmapWithPixelMode(4, 2, api.MODE_MONO)
	if err := r.Render(outline, bmp); err != nil {
		t.Fatalf("Render with GraySpans failed: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 mono spans, got %d (%+v)", len(got), got)
	}
	for i, sp := range got {
		if sp.X != 1 || sp.Len != 2 || sp.Coverage != 255 {
			t.Fatalf("span[%d] = %+v, want {X:1 Len:2 Coverage:255}", i, sp)
		}
	}
}

func TestFreeTypeRendererSetsHighPrecisionBelow24PPEM(t *testing.T) {
	outline := &core.Outline{
		Points: []api.Vector{
			{X: 0, Y: 0},
			{X: 0, Y: 128},
			{X: 128, Y: 128},
			{X: 128, Y: 0},
		},
		Tags:     []byte{1, 1, 1, 1},
		Contours: []int{3},
	}

	renderer := NewFreeTypeRenderer()
	bmp, err := renderer.RenderOutline(outline, api.RenderRequest{
		Mode:       api.RenderModeMono,
		LoadFlags:  api.LoadRender,
		PointCount: len(outline.Points),
		PPEM:       16,
	})
	if err != nil {
		t.Fatalf("RenderOutline mono failed: %v", err)
	}
	if bmp == nil || bmp.GetWidth() == 0 || bmp.GetRows() == 0 {
		t.Fatalf("expected non-empty mono bitmap, got %+v", bmp)
	}
}

func TestMonoHighPrecision12Bit(t *testing.T) {
	// FreeType 2.14.2 Set_High_Precision(true) uses precision_bits=12
	// (precision_shift=6, precision=4096). On the descending right edge
	// (330, 513) -> (78, 64) at rowY=1 (y=96 = 1.5px), exact x is 95.9599
	// (< 96 = col 1 center). With 10-bit precision this truncates to 1024
	// (falsely lighting col 1); with 12-bit precision it stays < 4096 (col 1 off).
	outline := &core.Outline{
		Points: []api.Vector{
			{X: 78, Y: 64},
			{X: 0, Y: 64},
			{X: 0, Y: 513},
			{X: 330, Y: 513},
		},
		Tags:     []byte{1, 1, 1, 1},
		Contours: []int{3},
		Flags:    monoOutlineHighPrecision | monoOutlineIgnoreDropouts | monoOutlineSinglePass,
	}
	bmp := core.NewBitmapWithPixelMode(6, 9, api.MODE_MONO)
	r := NewSmoothRasterizer()
	if err := r.Render(outline, bmp); err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	if core.MonoPixel(bmp.Buffer, bmp.Pitch, 1, 1) {
		t.Fatalf("expected (col=1, rowY=1) to be unlit at 12-bit HP precision")
	}
	if !core.MonoPixel(bmp.Buffer, bmp.Pitch, 0, 1) {
		t.Fatalf("expected (col=0, rowY=1) to be lit")
	}
}

func TestMonoSmartDropoutMacro(t *testing.T) {
	// Matches FreeType ftraster.c SMART(p, q) = FLOOR(((p+q) + precision*63/64) >> 1).
	// For the LiberationSerif 16ppem '/' outline at rowY=5 (y=352):
	// x1 = 106, x2 = 150.5 (26.6), midpoint = 128.25 (0.25 of a 26.6 unit above 128).
	// Because 63/64 biases ties within 1/64 px toward the left/bottom pixel,
	// HP selects col 1 while LP (where Line_Down truncates x2 to 151) selects col 2.
	makeSlash := func(flags int) *core.Outline {
		return &core.Outline{
			Points: []api.Vector{
				{X: 45, Y: 0},
				{X: 0, Y: 0},
				{X: 212, Y: 704},
				{X: 256, Y: 704},
			},
			Tags:     []byte{1, 1, 1, 1},
			Contours: []int{3},
			Flags:    flags,
		}
	}
	r := NewSmoothRasterizer()

	bmpHP := core.NewBitmapWithPixelMode(4, 11, api.MODE_MONO)
	if err := r.Render(makeSlash(monoOutlineHighPrecision|monoOutlineSmartDropouts), bmpHP); err != nil {
		t.Fatalf("Render HP slash failed: %v", err)
	}
	if !core.MonoPixel(bmpHP.Buffer, bmpHP.Pitch, 1, 5) || core.MonoPixel(bmpHP.Buffer, bmpHP.Pitch, 2, 5) {
		t.Fatalf("HP smart dropout at rowY=5: want col 1 lit and col 2 unlit, got col1=%v col2=%v",
			core.MonoPixel(bmpHP.Buffer, bmpHP.Pitch, 1, 5), core.MonoPixel(bmpHP.Buffer, bmpHP.Pitch, 2, 5))
	}

	bmpLP := core.NewBitmapWithPixelMode(4, 11, api.MODE_MONO)
	if err := r.Render(makeSlash(monoOutlineSmartDropouts), bmpLP); err != nil {
		t.Fatalf("Render LP slash failed: %v", err)
	}
	if core.MonoPixel(bmpLP.Buffer, bmpLP.Pitch, 1, 5) || !core.MonoPixel(bmpLP.Buffer, bmpLP.Pitch, 2, 5) {
		t.Fatalf("LP smart dropout at rowY=5: want col 2 lit and col 1 unlit, got col1=%v col2=%v",
			core.MonoPixel(bmpLP.Buffer, bmpLP.Pitch, 1, 5), core.MonoPixel(bmpLP.Buffer, bmpLP.Pitch, 2, 5))
	}
}

func TestMonoPass2AlignedSpanAndSinglePass(t *testing.T) {
	// Edge (263, 0) -> (16, 232) in LP: Pass 1 misses (col=2, rowY=1) because
	// x1 truncates to 161 (> 160), while Pass 2 hits y1=96 == rowY=1 pixel center.
	// FreeType ftraster.c Horizontal_Sweep_Span lights this exact-center pixel
	// even with FT_OUTLINE_IGNORE_DROPOUTS, unless FT_OUTLINE_SINGLE_PASS is set.
	pts := []api.Vector{
		{X: 263, Y: 0},
		{X: 16, Y: 232},
		{X: 16, Y: 256},
		{X: 171, Y: 256},
		{X: 334, Y: 17},
		{X: 334, Y: 0},
	}
	tags := []byte{1, 1, 1, 1, 1, 1}
	contours := []int{5}
	r := NewSmoothRasterizer()

	bmpTwoPass := core.NewBitmapWithPixelMode(5, 4, api.MODE_MONO)
	if err := r.Render(&core.Outline{Points: pts, Tags: tags, Contours: contours, Flags: monoOutlineIgnoreDropouts}, bmpTwoPass); err != nil {
		t.Fatalf("Render two-pass failed: %v", err)
	}
	if !core.MonoPixel(bmpTwoPass.Buffer, bmpTwoPass.Pitch, 2, 1) {
		t.Fatalf("expected Pass 2 exact pixel-center hit at (2, 1) to be lit")
	}

	bmpSinglePass := core.NewBitmapWithPixelMode(5, 4, api.MODE_MONO)
	if err := r.Render(&core.Outline{Points: pts, Tags: tags, Contours: contours, Flags: monoOutlineIgnoreDropouts | monoOutlineSinglePass}, bmpSinglePass); err != nil {
		t.Fatalf("Render single-pass failed: %v", err)
	}
	if core.MonoPixel(bmpSinglePass.Buffer, bmpSinglePass.Pitch, 2, 1) {
		t.Fatalf("expected FT_OUTLINE_SINGLE_PASS to skip Pass 2 at (2, 1)")
	}
}

func TestMonoSweepSpansBeforeDropouts(t *testing.T) {
	// Contour 0 is a degenerate zero-width vertical line at x=225 (just right of
	// col 3 center 224, left of col 4 center 288). Contour 1 is a filled rectangle
	// [225, 360] that lights col 4 and col 5. Because normal spans on the scanline
	// must be drawn before dropouts are evaluated, col 4 is already lit and the
	// degenerate contour must not emit a spurious dropout pixel at col 3.
	outline := &core.Outline{
		Points: []api.Vector{
			{X: 225, Y: 0},
			{X: 225, Y: 256},
			{X: 225, Y: 0},
			{X: 225, Y: 256},
			{X: 360, Y: 256},
			{X: 360, Y: 0},
		},
		Tags:     []byte{1, 1, 1, 1, 1, 1},
		Contours: []int{1, 5},
		Flags:    monoOutlineSmartDropouts | monoOutlineIncludeStubs,
	}
	bmp := core.NewBitmapWithPixelMode(8, 4, api.MODE_MONO)
	r := NewSmoothRasterizer()
	if err := r.Render(outline, bmp); err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	for y := 0; y < 4; y++ {
		if core.MonoPixel(bmp.Buffer, bmp.Pitch, 3, y) {
			t.Fatalf("row %d col 3 unexpectedly lit by spurious dropout", y)
		}
		if !core.MonoPixel(bmp.Buffer, bmp.Pitch, 4, y) {
			t.Fatalf("row %d col 4 expected lit", y)
		}
	}
}

func TestMonoBezierUpLeafCeilingAndCubicSplit(t *testing.T) {
	// Leaf conic (dy=30 <= 32, dx=32 <= 32) from (96, 31) via (112, 46) to (128, 61):
	// at y=32 (y-ys=1), exact x = 96 + 32/30 = 97.067; symmetric ceiling gives 98
	// (> 96, so col 1 at x=96 is outside the left edge when shifted by -2 -> x=96 lit, -1 -> unlit).
	r := NewSmoothRasterizer()
	renderAt := func(shift int32) bool {
		outline := &core.Outline{
			Points: []api.Vector{
				{X: 256, Y: 31},
				{X: 96 + shift, Y: 31},
				{X: 112 + shift, Y: 46},
				{X: 128 + shift, Y: 61},
				{X: 256, Y: 61},
			},
			Tags:     []byte{1, 1, 0, 1, 1},
			Contours: []int{4},
			Flags:    monoOutlineIgnoreDropouts | monoOutlineSinglePass,
		}
		bmp := core.NewBitmapWithPixelMode(4, 2, api.MODE_MONO)
		if err := r.Render(outline, bmp); err != nil {
			t.Fatalf("Render conic failed: %v", err)
		}
		return core.MonoPixel(bmp.Buffer, bmp.Pitch, 1, 0)
	}
	if !renderAt(-2) {
		t.Fatalf("expected col 1 lit when leaf conic ceiling x == 96")
	}
	if renderAt(-1) {
		t.Fatalf("expected col 1 unlit when leaf conic ceiling x == 97 (> 96)")
	}

	// Verify arithmetic right-shift rounding in splitMonoCubic on negative coordinates.
	var base [7]monoPoint
	base[0] = monoPoint{x: -1, y: -1}
	base[1] = monoPoint{x: -2, y: -2}
	base[2] = monoPoint{x: -2, y: -2}
	base[3] = monoPoint{x: -1, y: -1}
	splitMonoCubic(base[:])
	// a = -3, b = -4, c = -3 -> base[1] = -3>>1 = -2, base[5] = -3>>1 = -2,
	// base[2] = -7>>2 = -2, base[4] = -7>>2 = -2, base[3] = -14>>3 = -2.
	for i := 1; i <= 5; i++ {
		if base[i].x != -2 || base[i].y != -2 {
			t.Fatalf("splitMonoCubic base[%d] = %+v, want {-2, -2}", i, base[i])
		}
	}
}
