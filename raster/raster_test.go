package raster

import (
	"math"
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

type mockOutline struct {
	points   []api.Vector
	tags     []byte
	contours []int
}

func (o *mockOutline) GetPoints() []api.Vector    { return o.points }
func (o *mockOutline) GetTags() []byte            { return o.tags }
func (o *mockOutline) GetContours() []int         { return o.contours }
func (o *mockOutline) Scale(xScale, yScale int32) {}
func (o *mockOutline) Translate(dx, dy int32)     {}
func (o *mockOutline) Transform(m *api.Matrix)    {}

type mockBitmap struct {
	rows   int
	width  int
	pitch  int
	buffer []byte
	mode   uint8
}

func (b *mockBitmap) GetRows() int         { return b.rows }
func (b *mockBitmap) GetWidth() int        { return b.width }
func (b *mockBitmap) GetPitch() int        { return b.pitch }
func (b *mockBitmap) GetBuffer() []byte    { return b.buffer }
func (b *mockBitmap) GetPixelMode() uint8  { return b.mode }
func (b *mockBitmap) SetPixelMode(m uint8) { b.mode = m }

func TestSmoothRasterizer(t *testing.T) {
	rasterizer := NewSmoothRasterizer()

	// A simple square outline: (10,10) to (20,10) to (20,20) to (10,20)
	outline := &mockOutline{
		points: []api.Vector{
			{X: 10 * 64, Y: 10 * 64},
			{X: 20 * 64, Y: 10 * 64},
			{X: 20 * 64, Y: 20 * 64},
			{X: 10 * 64, Y: 20 * 64},
		},
		tags:     []byte{1, 1, 1, 1},
		contours: []int{3},
	}

	bitmap := &mockBitmap{
		rows:   32,
		width:  32,
		pitch:  32,
		buffer: make([]byte, 32*32),
	}

	err := rasterizer.Render(outline, bitmap)
	if err != nil {
		t.Fatalf("Render failed: %v", err)
	}

	// Check a pixel inside the square (15, 15)
	val := bitmap.buffer[15*32+15]
	if val != 255 {
		t.Errorf("Pixel at (15,15) should be 255, got %d", val)
	}

	// Check a pixel outside (5, 5)
	val = bitmap.buffer[5*32+5]
	if val != 0 {
		t.Errorf("Pixel at (5,5) should be 0, got %d", val)
	}
}

func TestSmoothRasterizerAntiAliasing(t *testing.T) {
	rasterizer := NewSmoothRasterizer()

	// A rectangle from x=10.5 to x=11.5, y=10 to y=20
	outline := &mockOutline{
		points: []api.Vector{
			{X: 10*64 + 32, Y: 10 * 64},
			{X: 11*64 + 32, Y: 10 * 64},
			{X: 11*64 + 32, Y: 20 * 64},
			{X: 10*64 + 32, Y: 20 * 64},
		},
		tags:     []byte{1, 1, 1, 1},
		contours: []int{3},
	}

	bitmap := &mockBitmap{
		rows:   32,
		width:  32,
		pitch:  32,
		buffer: make([]byte, 32*32),
	}

	rasterizer.Render(outline, bitmap)

	// Pixel at x=10 should be roughly 128 (half-filled)
	val10 := bitmap.buffer[15*32+10]
	val11 := bitmap.buffer[15*32+11]
	t.Logf("val10 = %d, val11 = %d", val10, val11)

	if val10 < 120 || val10 > 135 {
		t.Errorf("Pixel at x=10 should be ~128, got %d", val10)
	}

	// Pixel at x=11 should be roughly 128 (half-filled)
	if val11 < 120 || val11 > 135 {
		t.Errorf("Pixel at x=11 should be ~128, got %d", val11)
	}
}

func TestSmoothRasterizerWinding(t *testing.T) {
	rasterizer := NewSmoothRasterizer()

	// Two squares: one inside another with opposite winding should create a hole.
	// Outer: (10,10) to (30,10) to (30,30) to (10,30) - Clockwise
	// Inner: (15,15) to (15,25) to (25,25) to (25,15) - Counter-clockwise
	outline := &mockOutline{
		points: []api.Vector{
			// Outer
			{X: 10 * 64, Y: 10 * 64},
			{X: 30 * 64, Y: 10 * 64},
			{X: 30 * 64, Y: 30 * 64},
			{X: 10 * 64, Y: 30 * 64},
			// Inner
			{X: 15 * 64, Y: 15 * 64},
			{X: 15 * 64, Y: 25 * 64},
			{X: 25 * 64, Y: 25 * 64},
			{X: 25 * 64, Y: 15 * 64},
		},
		tags:     []byte{1, 1, 1, 1, 1, 1, 1, 1},
		contours: []int{3, 7},
	}

	bitmap := &mockBitmap{
		rows:   40,
		width:  40,
		pitch:  40,
		buffer: make([]byte, 40*40),
	}

	rasterizer.Render(outline, bitmap)

	// Pixel at (12, 12) should be filled
	val12 := bitmap.buffer[12*40+12]
	if val12 != 255 {
		t.Errorf("Pixel at (12,12) should be 255, got %d", val12)
	}

	// Pixel at (20, 20) should be 0 (the hole)
	val20 := bitmap.buffer[20*40+20]
	if val20 != 0 {
		t.Errorf("Pixel at (20,20) should be 0 (hole), got %d", val20)
	}
}

func TestSmoothRasterizerSameWindingContoursFill(t *testing.T) {
	rasterizer := NewSmoothRasterizer()

	outline := &mockOutline{
		points: []api.Vector{
			{X: 10 * 64, Y: 10 * 64},
			{X: 30 * 64, Y: 10 * 64},
			{X: 30 * 64, Y: 30 * 64},
			{X: 10 * 64, Y: 30 * 64},
			{X: 15 * 64, Y: 15 * 64},
			{X: 25 * 64, Y: 15 * 64},
			{X: 25 * 64, Y: 25 * 64},
			{X: 15 * 64, Y: 25 * 64},
		},
		tags:     []byte{1, 1, 1, 1, 1, 1, 1, 1},
		contours: []int{3, 7},
	}

	bitmap := core.NewBitmap(40, 40)

	if err := rasterizer.Render(outline, bitmap); err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	if got := bitmap.Buffer[20*bitmap.Pitch+20]; got != 255 {
		t.Fatalf("same-winding nested contour pixel = %d, want 255 for non-zero fill", got)
	}
}

func TestSmoothRasterizerEmptyOutlineLeavesBitmapUnchanged(t *testing.T) {
	rasterizer := NewSmoothRasterizer()
	bitmap := core.NewBitmap(8, 8)
	for i := range bitmap.Buffer {
		bitmap.Buffer[i] = 0x5a
	}

	err := rasterizer.Render(&core.Outline{}, bitmap)
	if err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	for i, got := range bitmap.Buffer {
		if got != 0x5a {
			t.Fatalf("buffer[%d] changed to %#02x, want sentinel 0x5a", i, got)
		}
	}
}

func TestSmoothRasterizerNilOutlineLeavesBitmapUnchanged(t *testing.T) {
	rasterizer := NewSmoothRasterizer()
	bitmap := core.NewBitmap(4, 4)
	for i := range bitmap.Buffer {
		bitmap.Buffer[i] = 0xa5
	}

	if err := rasterizer.Render(nil, bitmap); err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	for i, got := range bitmap.Buffer {
		if got != 0xa5 {
			t.Fatalf("buffer[%d] changed to %#02x, want sentinel 0xa5", i, got)
		}
	}
}

func TestSmoothRasterizerDegenerateContourLeavesBitmapUnchanged(t *testing.T) {
	rasterizer := NewSmoothRasterizer()
	outline := &core.Outline{
		Points: []api.Vector{
			{X: 2 << 6, Y: 2 << 6},
			{X: 2 << 6, Y: 2 << 6},
			{X: 2 << 6, Y: 2 << 6},
		},
		Tags:     []byte{1, 1, 1},
		Contours: []int{2},
	}
	bitmap := core.NewBitmap(8, 8)
	for i := range bitmap.Buffer {
		bitmap.Buffer[i] = 0x3c
	}

	if err := rasterizer.Render(outline, bitmap); err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	for i, got := range bitmap.Buffer {
		if got != 0x3c {
			t.Fatalf("buffer[%d] changed to %#02x, want sentinel 0x3c", i, got)
		}
	}
}

func TestSmoothRasterizerNegativeBoundsClipToBitmap(t *testing.T) {
	rasterizer := NewSmoothRasterizer()
	outline := &core.Outline{
		Points: []api.Vector{
			{X: -4 << 6, Y: -4 << 6},
			{X: 4 << 6, Y: -4 << 6},
			{X: 4 << 6, Y: 4 << 6},
			{X: -4 << 6, Y: 4 << 6},
		},
		Tags:     []byte{1, 1, 1, 1},
		Contours: []int{3},
	}
	bitmap := core.NewBitmap(8, 8)

	if err := rasterizer.Render(outline, bitmap); err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	if got := bitmap.Buffer[2*bitmap.Pitch+2]; got != 255 {
		t.Fatalf("clipped interior pixel = %d, want 255", got)
	}
	if got := bitmap.Buffer[6*bitmap.Pitch+6]; got != 0 {
		t.Fatalf("outside pixel = %d, want 0", got)
	}
}

func TestSmoothRasterizerOutsideNegativeBoundsLeavesBitmapEmpty(t *testing.T) {
	rasterizer := NewSmoothRasterizer()
	outline := &core.Outline{
		Points: []api.Vector{
			{X: -12 << 6, Y: -12 << 6},
			{X: -4 << 6, Y: -12 << 6},
			{X: -4 << 6, Y: -4 << 6},
			{X: -12 << 6, Y: -4 << 6},
		},
		Tags:     []byte{1, 1, 1, 1},
		Contours: []int{3},
	}
	bitmap := core.NewBitmap(8, 8)

	if err := rasterizer.Render(outline, bitmap); err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	for i, got := range bitmap.Buffer {
		if got != 0 {
			t.Fatalf("buffer[%d] = %d, want 0 for fully clipped outline", i, got)
		}
	}
}

func TestSmoothRasterizerOverlapRenderToggle(t *testing.T) {
	var nilRasterizer *SmoothRasterizer
	if nilRasterizer.OverlapRender() {
		t.Fatal("nil SmoothRasterizer.OverlapRender() = true, want false")
	}
	nilRasterizer.SetOverlapRender(true) // must not panic

	rasterizer := NewSmoothRasterizer()
	rasterizer.SetFreeTypeFillRule(true)
	if !rasterizer.OverlapRender() {
		t.Fatal("NewSmoothRasterizer().OverlapRender() = false, want true by default")
	}

	// Two identical overlapping rectangles covering the left half [2.0, 2.5] of column x=2.
	// With overlap rendering enabled (4x oversampling), coverage stays near half (~128).
	// With overlap rendering disabled, non-zero winding doubles the half-pixel coverage (~255).
	outline := &core.Outline{
		Points: []api.Vector{
			// First contour
			{X: 2 << 6, Y: 2 << 6},
			{X: (2 << 6) + 32, Y: 2 << 6},
			{X: (2 << 6) + 32, Y: 6 << 6},
			{X: 2 << 6, Y: 6 << 6},
			// Identical overlapping second contour with same winding
			{X: 2 << 6, Y: 2 << 6},
			{X: (2 << 6) + 32, Y: 2 << 6},
			{X: (2 << 6) + 32, Y: 6 << 6},
			{X: 2 << 6, Y: 6 << 6},
		},
		Tags:     []byte{1, 1, 1, 1, 1, 1, 1, 1},
		Contours: []int{3, 7},
		Flags:    core.OutlineOverlap,
	}

	renderAt := func() byte {
		bmp := core.NewBitmap(8, 8)
		if err := rasterizer.Render(outline, bmp); err != nil {
			t.Fatalf("Render failed: %v", err)
		}
		return bmp.Buffer[4*bmp.Pitch+2]
	}

	defaultCov := renderAt()
	if defaultCov < 120 || defaultCov > 136 {
		t.Fatalf("default overlap-enabled coverage = %d, want ~128", defaultCov)
	}

	rasterizer.SetOverlapRender(false)
	if rasterizer.OverlapRender() {
		t.Fatal("OverlapRender() = true after SetOverlapRender(false), want false")
	}
	disabledCov := renderAt()
	if disabledCov < 245 {
		t.Fatalf("overlap-disabled coverage = %d, want ~255 from direct non-zero winding", disabledCov)
	}

	rasterizer.SetOverlapRender(true)
	if !rasterizer.OverlapRender() {
		t.Fatal("OverlapRender() = false after SetOverlapRender(true), want true")
	}
	reenabledCov := renderAt()
	if reenabledCov != defaultCov {
		t.Fatalf("overlap-reenabled coverage = %d, want %d", reenabledCov, defaultCov)
	}
}

func TestSmoothRasterizer_ExtremeCoordinatesTerminateWithoutOverflow(t *testing.T) {
	rasterizer := NewSmoothRasterizer()
	outline := &core.Outline{
		Points: []api.Vector{
			{X: math.MinInt32 / 2, Y: 0},
			{X: math.MaxInt32 / 2, Y: 16 << 6},
			{X: math.MaxInt32 / 2, Y: math.MaxInt32 / 2},
			{X: math.MinInt32 / 2, Y: math.MinInt32 / 2},
		},
		Tags:     []byte{1, 1, 0, 1},
		Contours: []int{3},
	}
	bitmap := core.NewBitmap(32, 32)
	if err := rasterizer.Render(outline, bitmap); err != nil {
		t.Fatalf("Render with extreme coordinates failed: %v", err)
	}
}

func TestWorkerRenderLineAndScanline_Int32SubtractionOverflowTerminates(t *testing.T) {
	buf := acquireWorkerBuffers(16)
	defer releaseWorkerBuffers(buf, 0, 15)

	w := TWorker{
		cellNodes:   buf.cells,
		ycells:      buf.ycells,
		touchedMinY: 16,
		touchedMaxY: -1,
		MinEx:       0,
		MinEy:       0,
		MaxEx:       16,
		MaxEy:       16,
	}

	// Previously int32(toX - w.x) wrapped negative for toX=1<<30, w.x=-1<<30,
	// causing an infinite loop stepping ex1 away from ex2.
	w.x = -1 << 29
	w.y = 1 * onePixel
	w.X = int(w.x >> pixelBits)
	w.Y = int(w.y >> pixelBits)
	w.renderLine(1<<29, 3*onePixel)

	w.renderScanline(2, -1<<29, 0, 1<<29, onePixel)
}
