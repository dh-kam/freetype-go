package raster

import (
	"bytes"
	"errors"
	"math"
	"sync"
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

func TestSmoothRasterizer_ConcurrentRenderSafe(t *testing.T) {
	r := NewSmoothRasterizer()
	outline := &mockOutline{
		points: []api.Vector{
			{X: 4 * 64, Y: 4 * 64},
			{X: 28 * 64, Y: 4 * 64},
			{X: 20 * 64, Y: 28 * 64},
			{X: 8 * 64, Y: 24 * 64},
		},
		tags:     []byte{1, 0, 1, 1},
		contours: []int{3},
	}

	ref := &mockBitmap{
		rows:   32,
		width:  32,
		pitch:  32,
		buffer: make([]byte, 32*32),
	}
	if err := r.Render(outline, ref); err != nil {
		t.Fatalf("reference Render failed: %v", err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 16)
	mismatch := make(chan bool, 16)
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for iter := 0; iter < 25; iter++ {
				bmp := &mockBitmap{
					rows:   32,
					width:  32,
					pitch:  32,
					buffer: make([]byte, 32*32),
				}
				if err := r.Render(outline, bmp); err != nil {
					errs <- err
					return
				}
				if !bytes.Equal(bmp.buffer, ref.buffer) {
					mismatch <- true
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	close(mismatch)

	for err := range errs {
		t.Fatalf("concurrent Render error: %v", err)
	}
	for range mismatch {
		t.Fatal("concurrent Render produced nondeterministic pixel buffer")
	}
}

func TestSmoothRasterizer_BandSplittingBitExactParityAndSingleRowOverflow(t *testing.T) {
	// Complex outline combining lines, conics, and cubics across a 48x48 bitmap.
	outline := &mockOutline{
		points: []api.Vector{
			{X: 4 << 6, Y: 4 << 6},
			{X: 24 << 6, Y: 2 << 6},
			{X: 44 << 6, Y: 8 << 6},
			{X: 46 << 6, Y: 24 << 6},
			{X: 42 << 6, Y: 42 << 6},
			{X: 24 << 6, Y: 46 << 6},
			{X: 6 << 6, Y: 40 << 6},
			{X: 2 << 6, Y: 20 << 6},
			// Inner hole (cubic)
			{X: 16 << 6, Y: 16 << 6},
			{X: 16 << 6, Y: 32 << 6},
			{X: 32 << 6, Y: 32 << 6},
			{X: 32 << 6, Y: 16 << 6},
		},
		tags:     []byte{1, 0, 1, 0, 1, 0, 1, 0, 1, 2, 2, 1},
		contours: []int{7, 11},
	}

	for _, flipY := range []bool{false, true} {
		for _, mode := range []uint8{api.MODE_GRAY, api.MODE_LCD, api.MODE_LCD_V} {
			w, h := 48, 48
			if mode == api.MODE_LCD {
				w = 48 * 3
			}
			if mode == api.MODE_LCD_V {
				h = 48 * 3
			}
			runWithCap := func(cellCap int) []byte {
				buf := acquireWorkerBuffers(h)
				defer releaseWorkerBuffers(buf, 0, h-1)
				bmp := &mockBitmap{
					rows:   h,
					width:  w,
					pitch:  w,
					buffer: make([]byte, w*h),
					mode:   mode,
				}
				worker := TWorker{
					cellNodes:        buf.cells,
					ycells:           buf.ycells,
					rowCover:         buf.rowCover,
					rowArea:          buf.rowArea,
					touchedMinY:      h,
					touchedMaxY:      -1,
					PixelMode:        mode,
					XScale:           1,
					YScale:           1,
					FlipY:            flipY,
					FreeTypeFillRule: true,
					MinEx:            0,
					MinEy:            0,
					MaxEx:            w,
					MaxEy:            h,
					totalRows:        h,
					maxCells:         cellCap,
				}
				if mode == api.MODE_LCD {
					worker.XScale = 3
					worker.LCDLine = make([]byte, w+4)
				} else if mode == api.MODE_LCD_V {
					worker.YScale = 3
					surface := make([]byte, w*h)
					if err := worker.renderBands(outline, func(tw *TWorker) {
						if tw.NumCells > 0 {
							tw.renderGraySurfaceInto(surface, w, h)
						}
					}); err != nil {
						t.Fatalf("renderBands(mode=%d, flipY=%v, cap=%d) failed: %v", mode, flipY, cellCap, err)
					}
					worker.finishSweepLCDV(bmp, surface)
					return bmp.buffer
				}
				if err := worker.renderBands(outline, func(tw *TWorker) {
					tw.sweep(bmp)
				}); err != nil {
					t.Fatalf("renderBands(mode=%d, flipY=%v, cap=%d) failed: %v", mode, flipY, cellCap, err)
				}
				return bmp.buffer
			}

			ref := runWithCap(maxSmoothCells)
			splitCap := 64
			if mode == api.MODE_LCD {
				splitCap = 200
			}
			split := runWithCap(splitCap) // forces repeated horizontal band splitting
			if !bytes.Equal(ref, split) {
				t.Fatalf("band-split output diverged from unsplit output (mode=%d, flipY=%v)", mode, flipY)
			}
		}
	}

	// Single-row overflow must return ErrCellOverflow cleanly.
	pts := make([]api.Vector, 0, 200)
	tags := make([]byte, 0, 200)
	for i := 0; i < 100; i++ {
		pts = append(pts, api.Vector{X: 0, Y: 0}, api.Vector{X: 64 << 6, Y: 32})
		tags = append(tags, 1, 1)
	}
	denseRow := &mockOutline{points: pts, tags: tags, contours: []int{len(pts) - 1}}
	buf := acquireWorkerBuffers(1)
	defer releaseWorkerBuffers(buf, 0, 0)
	worker := TWorker{
		cellNodes:   buf.cells,
		ycells:      buf.ycells,
		touchedMinY: 1,
		touchedMaxY: -1,
		PixelMode:   api.MODE_GRAY,
		XScale:      1,
		YScale:      1,
		MinEx:       0,
		MinEy:       0,
		MaxEx:       64,
		MaxEy:       1,
		totalRows:   1,
		maxCells:    32,
	}
	err := worker.renderBands(denseRow, func(tw *TWorker) {})
	if !errors.Is(err, ErrCellOverflow) {
		t.Fatalf("expected ErrCellOverflow on overflowing single-row band, got %v", err)
	}
}

func TestSmoothRasterizer_OffscreenClippingExactAndFast(t *testing.T) {
	r := NewSmoothRasterizer()
	r.SetFreeTypeFillRule(true)

	// Huge square [-200000px, -200000px] .. [+200000px, +200000px] completely covers 32x32 bitmap.
	const far int32 = 200000 << 6
	outline := &mockOutline{
		points: []api.Vector{
			{X: -far, Y: -far},
			{X: far, Y: -far},
			{X: far, Y: far},
			{X: -far, Y: far},
		},
		tags:     []byte{1, 1, 1, 1},
		contours: []int{3},
	}
	bmp := core.NewBitmap(32, 32)
	if err := r.Render(outline, bmp); err != nil {
		t.Fatalf("Render huge offscreen square failed: %v", err)
	}
	for i, px := range bmp.GetBuffer() {
		if px != 255 {
			t.Fatalf("expected full coverage 255 at pixel %d, got %d", i, px)
		}
	}

	// Huge diagonal triangle whose edge crosses through (0,0) -> (32,32) from far off-screen.
	diag := &mockOutline{
		points: []api.Vector{
			{X: -far, Y: -far},
			{X: far, Y: far},
			{X: -far, Y: far},
		},
		tags:     []byte{1, 1, 1},
		contours: []int{2},
	}
	bmpDiag := core.NewBitmap(32, 32)
	if err := r.Render(diag, bmpDiag); err != nil {
		t.Fatalf("Render huge diagonal failed: %v", err)
	}
	// Upper-left pixel (x=2, y=28) is inside; lower-right pixel (x=28, y=2) is outside.
	if got := bmpDiag.GetBuffer()[28*32+2]; got != 255 {
		t.Fatalf("expected inside pixel (2,28) == 255, got %d", got)
	}
	if got := bmpDiag.GetBuffer()[2*32+28]; got != 0 {
		t.Fatalf("expected outside pixel (28,2) == 0, got %d", got)
	}

	// Off-screen cubic curve far outside [0, 32)x[0, 32) must cull cleanly without hanging.
	farCubic := &mockOutline{
		points: []api.Vector{
			{X: -far, Y: -far},
			{X: far, Y: -far},
			{X: far, Y: far},
			{X: -far, Y: far},
		},
		tags:     []byte{1, 2, 2, 1},
		contours: []int{3},
	}
	bmpCubic := core.NewBitmap(32, 32)
	if err := r.Render(farCubic, bmpCubic); err != nil {
		t.Fatalf("Render huge cubic failed: %v", err)
	}
}

func TestMonoRasterizer_SortProfilesBudgetAndCoordClamp(t *testing.T) {
	// 1. sortMonoProfiles handles large reverse-sorted lists efficiently in O(P log P).
	const n = 5000
	profs := make([]*monoProfile, n)
	for i := 0; i < n; i++ {
		profs[i] = &monoProfile{start: 0, xs: []int64{int64(n - i)}}
	}
	sortMonoProfiles(profs, 0)
	for i := 1; i < n; i++ {
		if profs[i-1].xs[0] > profs[i].xs[0] {
			t.Fatalf("profiles not sorted at index %d: %d > %d", i, profs[i-1].xs[0], profs[i].xs[0])
		}
	}

	// 2. Profile sample cap returns ErrMonoProfileOverflow instead of OOM.
	pts := make([]api.Vector, 0, 2000)
	tags := make([]byte, 0, 2000)
	for i := 0; i < 1000; i++ {
		pts = append(pts, api.Vector{X: 4 << 6, Y: 0}, api.Vector{X: 28 << 6, Y: 64 << 6})
		tags = append(tags, 1, 1)
	}
	outline := &mockOutline{points: pts, tags: tags, contours: []int{len(pts) - 1}}
	w := monoWorker{
		width:      32,
		rows:       64,
		pitch:      4,
		buffer:     make([]byte, 4*64),
		packedMono: true,
		maxSamples: 1024,
	}
	w.setHighPrecision(false)
	if err := w.renderPass(outline, false); !errors.Is(err, ErrMonoProfileOverflow) {
		t.Fatalf("expected ErrMonoProfileOverflow, got %v", err)
	}

	// 3. Extreme coordinates in high-precision mono mode must not overflow int64.
	r := NewSmoothRasterizer()
	extreme := &core.Outline{
		Points: []api.Vector{
			{X: math.MinInt32, Y: math.MinInt32},
			{X: math.MaxInt32, Y: 16 << 6},
			{X: math.MaxInt32, Y: math.MaxInt32},
			{X: math.MinInt32, Y: math.MaxInt32},
		},
		Tags:     []byte{1, 1, 0, 1},
		Contours: []int{3},
		Flags:    monoOutlineHighPrecision,
	}
	bmp := core.NewBitmap(32, 32)
	bmp.SetPixelMode(api.MODE_MONO)
	if err := r.Render(extreme, bmp); err != nil {
		t.Fatalf("mono Render with extreme coords failed: %v", err)
	}
}

func TestRendererAndSkia_NegativeContoursHugeBitmapAndNonFiniteCoords(t *testing.T) {
	// 1. Negative and MaxInt contour ends must not cause negative start / out-of-bounds panic.
	badContours := []int{-5, math.MaxInt, 2}
	outline := &core.Outline{
		Points: []api.Vector{
			{X: 0, Y: 0},
			{X: 10 << 6, Y: 0},
			{X: 5 << 6, Y: 10 << 6},
		},
		Tags:     []byte{0, 0, 0},
		Contours: badContours,
	}
	_ = cloneOutlineWithF26Dot6MidpointsAndShift(outline, 3, 1, 1)

	fpts := [][2]float32{{0, 0}, {10, 0}, {5, 10}}
	bmp := core.NewBitmap(16, 16)
	sk := NewSkiaSuperScanRasterizer()
	if err := sk.RenderFloat(fpts, []byte{1, 1, 1}, badContours, bmp); err != nil {
		t.Fatalf("Skia RenderFloat with malformed contour ends failed: %v", err)
	}

	// 2. Bitmap height/width >= 32768 rejected cleanly before skIntToFixed wraps negative.
	hugeBmp := &mockBitmap{rows: 32768, width: 16, pitch: 16, mode: api.MODE_GRAY}
	if err := sk.Render(outline, hugeBmp); !errors.Is(err, ErrSkiaBitmapTooLarge) {
		t.Fatalf("expected ErrSkiaBitmapTooLarge for h=32768 in Render, got %v", err)
	}
	if err := sk.RenderFloat(fpts, []byte{1, 1, 1}, []int{2}, hugeBmp); !errors.Is(err, ErrSkiaBitmapTooLarge) {
		t.Fatalf("expected ErrSkiaBitmapTooLarge for h=32768 in RenderFloat, got %v", err)
	}

	// 3. NaN / Inf / huge float32 coordinates must not panic or hang.
	nanPts := [][2]float32{{float32(math.NaN()), 0}, {10, 0}, {5, 10}}
	if err := sk.RenderFloat(nanPts, []byte{1, 1, 1}, []int{2}, bmp); err != nil {
		t.Fatalf("RenderFloat with NaN failed: %v", err)
	}
	infPts := [][2]float32{{float32(math.Inf(1)), 0}, {10, 0}, {5, 10}}
	if err := sk.RenderFloat(infPts, []byte{1, 1, 1}, []int{2}, bmp); err != nil {
		t.Fatalf("RenderFloat with Inf failed: %v", err)
	}
	giantPts := [][2]float32{{-1e30, -1e30}, {1e30, -1e30}, {1e30, 1e30}, {-1e30, 1e30}}
	if err := sk.RenderFloat(giantPts, []byte{1, 0, 1, 1}, []int{3}, bmp); err != nil {
		t.Fatalf("RenderFloat with giant quad coords failed: %v", err)
	}
	giantCubic := [][2]float32{{-1e30, -1e30}, {1e30, 0}, {-1e30, 10}, {1e30, 1e30}}
	if err := sk.RenderFloat(giantCubic, []byte{1, 2, 2, 1}, []int{3}, bmp); err != nil {
		t.Fatalf("RenderFloat with giant cubic coords failed: %v", err)
	}

	// 4. skAAAWalkConvexEdges with exhausted edges (currE == tailEdge) must not panic.
	tail := skAnalyticEdge{fUpperY: skMaxS32, fLowerY: skMaxS32}
	e2 := skAnalyticEdge{fUpperY: 0, fLowerY: skFixed1, fNext: &tail}
	e1 := skAnalyticEdge{fUpperY: 0, fLowerY: skFixed1, fNext: &e2}
	head := skAnalyticEdge{fNext: &e1}
	blitter := skAAABlitter{buf: bmp.GetBuffer(), w: 16, h: 16, pitch: 16}
	skAAAWalkConvexEdges(&head, &blitter, 0, 32767, 0, skIntToFixed(16), false)
}

func TestRaster_BackwardsContourAmplificationBlocked(t *testing.T) {
	// Alternating [0, N-1, 0, N-1, ...] previously reset start=end+1 on end<start,
	// re-processing the full contour thousands of times.
	const n = 2000
	pts := make([]api.Vector, n)
	fpts := make([][2]float32, n)
	tags := make([]byte, n)
	for i := 0; i < n; i++ {
		x := int32((i % 32) << 6)
		y := int32((i / 64) << 6)
		pts[i] = api.Vector{X: x, Y: y}
		fpts[i] = [2]float32{float32(x) / 64.0, float32(y) / 64.0}
		tags[i] = 0 // off-curve to also exercise midpoint expansion
	}
	contours := make([]int, 0, 4000)
	for i := 0; i < 2000; i++ {
		contours = append(contours, 0, n-1)
	}

	outline := &core.Outline{Points: pts, Tags: tags, Contours: contours}
	expanded := cloneOutlineWithF26Dot6MidpointsAndShift(outline, n, 16, 0)
	if expanded == nil {
		t.Fatal("expected expanded outline")
	}
	if len(expanded.Contours) > 2 {
		t.Fatalf("backwards contours were re-processed: got %d contours, want <= 2", len(expanded.Contours))
	}

	_ = EmboldenOutlineXY(outline, n, 32, 32)
	_ = emboldenFloatPoints(fpts, contours, n, 0.5, 0.5)

	if got := skPathPointCount(fpts, tags, contours); got > n*4 {
		t.Fatalf("skPathPointCount amplified to %d for %d points", got, n)
	}
	edges, err := buildSkAnalyticEdges(fpts, tags, contours, true)
	if err != nil {
		t.Fatalf("buildSkAnalyticEdges failed: %v", err)
	}
	if len(edges) > n*4 {
		t.Fatalf("buildSkAnalyticEdges amplified to %d edges for %d points", len(edges), n)
	}
}

func TestRaster_UnboundedBitmapDimensionsAndOverflowGuards(t *testing.T) {
	outline := &core.Outline{
		Points:   []api.Vector{{X: 0, Y: 0}, {X: 64, Y: 0}, {X: 64, Y: 64}, {X: 0, Y: 64}},
		Tags:     []byte{1, 1, 1, 1},
		Contours: []int{3},
		Flags:    core.OutlineOverlap,
	}

	sr := NewSmoothRasterizer()
	sk := NewSkiaSuperScanRasterizer()

	// Oversized dimensions / signed overflow in (rows-1)*pitch+width must be rejected cleanly before allocation.
	oversized := []*mockBitmap{
		{rows: maxRasterBitmapDim + 1, width: 16, pitch: 16, mode: api.MODE_GRAY, buffer: make([]byte, 256)},
		{rows: 16, width: maxRasterBitmapDim + 1, pitch: maxRasterBitmapDim + 1, mode: api.MODE_GRAY, buffer: make([]byte, 256)},
		{rows: 20000, width: 20000, pitch: 20000, mode: api.MODE_GRAY, buffer: make([]byte, 256)},
		{rows: 20000, width: 20000, pitch: 20000, mode: api.MODE_LCD, buffer: make([]byte, 256)},
		{rows: 20000, width: 20000, pitch: 20000, mode: api.MODE_LCD_V, buffer: make([]byte, 256)},
		{rows: maxRasterBitmapDim + 1, width: 16, pitch: 2, mode: api.MODE_MONO, buffer: make([]byte, 256)},
		{rows: math.MaxInt / 2, width: 16, pitch: 4, mode: api.MODE_GRAY, buffer: make([]byte, 256)},
	}
	for i, bmp := range oversized {
		if err := sr.Render(outline, bmp); !errors.Is(err, ErrBitmapTooLarge) {
			t.Fatalf("case %d: SmoothRasterizer.Render err = %v, want ErrBitmapTooLarge", i, err)
		}
		if bmp.mode == api.MODE_GRAY {
			if err := sk.Render(outline, bmp); !errors.Is(err, ErrSkiaBitmapTooLarge) {
				t.Fatalf("case %d: SkiaSuperScanRasterizer.Render err = %v, want ErrSkiaBitmapTooLarge", i, err)
			}
		}
	}

	// GraySpans != nil with huge dimensions must also be rejected before allocating ycells/spanBuf.
	srSpans := NewSmoothRasterizer()
	srSpans.SetGraySpans(func(y int, spans []Span) {})
	for _, mode := range []uint8{api.MODE_GRAY, api.MODE_MONO, api.MODE_LCD, api.MODE_LCD_V} {
		huge := &mockBitmap{rows: maxRasterBitmapDim + 1, width: 16, mode: mode}
		if err := srSpans.Render(outline, huge); !errors.Is(err, ErrBitmapTooLarge) {
			t.Fatalf("GraySpans mode=%d huge rows err = %v, want ErrBitmapTooLarge", mode, err)
		}
		hugeArea := &mockBitmap{rows: 16384, width: 16384, mode: mode}
		if err := srSpans.Render(outline, hugeArea); !errors.Is(err, ErrBitmapTooLarge) {
			t.Fatalf("GraySpans mode=%d huge area err = %v, want ErrBitmapTooLarge", mode, err)
		}
	}

	// Valid bitmap with insufficient buffer length must return nil without panic.
	shortBuf := &mockBitmap{rows: 64, width: 64, pitch: 64, mode: api.MODE_GRAY, buffer: make([]byte, 10)}
	if err := sr.Render(outline, shortBuf); err != nil {
		t.Fatalf("short buffer Render err = %v, want nil", err)
	}
	if err := sk.Render(outline, shortBuf); err != nil {
		t.Fatalf("short buffer Skia Render err = %v, want nil", err)
	}

	// Concurrent SetGraySpans + Render must be race-free (each goroutine renders into its own bitmap).
	srRace := NewSmoothRasterizer()
	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			smallBmp := core.NewBitmap(16, 16)
			for i := 0; i < 30; i++ {
				if (id+i)%2 == 0 {
					srRace.SetGraySpans(func(y int, spans []Span) {})
				} else {
					srRace.SetGraySpans(nil)
				}
				_ = srRace.Render(outline, smallBmp)
			}
		}(g)
	}
	wg.Wait()
}

func TestEmbolden_LinearTimeWithRepeatedPoints(t *testing.T) {
	const n = 20000
	pts := make([]api.Vector, n)
	fpts := make([][2]float32, n)
	tags := make([]byte, n)
	for i := 0; i < n; i++ {
		pts[i] = api.Vector{X: 100 << 6, Y: 100 << 6}
		fpts[i] = [2]float32{100, 100}
		tags[i] = 1
	}
	pts[0] = api.Vector{X: 0, Y: 0}
	pts[1] = api.Vector{X: 0, Y: 200 << 6}
	pts[2] = api.Vector{X: 200 << 6, Y: 200 << 6}
	fpts[0] = [2]float32{0, 0}
	fpts[1] = [2]float32{0, 200}
	fpts[2] = [2]float32{200, 200}

	outline := &core.Outline{Points: pts, Tags: tags, Contours: []int{n - 1}}
	out := EmboldenOutlineXY(outline, n, 64, 64)
	if out == nil || len(out.Points) != n {
		t.Fatalf("unexpected embolden output len=%d", len(out.Points))
	}
	fout := emboldenFloatPoints(fpts, []int{n - 1}, n, 1.0, 1.0)
	if len(fout) != n {
		t.Fatalf("unexpected emboldenFloatPoints len=%d", len(fout))
	}
}

func TestSkia_EdgeBudgetWalkCapAndInt32OverflowGuards(t *testing.T) {
	// 1. Edge budget returns ErrSkiaEdgeOverflow.
	const numPts = maxSkiaEdges + 1000
	pts := make([][2]float32, numPts)
	tags := make([]byte, numPts)
	for i := 0; i < numPts; i++ {
		pts[i] = [2]float32{float32(i % 16), float32((i % 2) * 10)}
		tags[i] = 1
	}
	bmp := core.NewBitmap(16, 16)
	sk := NewSkiaSuperScanRasterizer()
	if err := sk.RenderFloat(pts, tags, []int{numPts - 1}, bmp); !errors.Is(err, ErrSkiaEdgeOverflow) {
		t.Fatalf("expected ErrSkiaEdgeOverflow, got %v", err)
	}

	// 2. Crossing-edge bomb hits ErrSkiaWorkLimit cleanly instead of hanging in O(E^2).
	const pairs = 2500
	crossPts := make([][2]float32, 0, pairs*4)
	crossTags := make([]byte, 0, pairs*4)
	crossContours := make([]int, 0, pairs)
	for i := 0; i < pairs; i++ {
		x0 := float32(i%64) * 0.5
		x1 := 64.0 - x0
		base := len(crossPts)
		crossPts = append(crossPts,
			[2]float32{x0, 0},
			[2]float32{x1, 64},
			[2]float32{x1 + 0.5, 64},
			[2]float32{x0 + 0.5, 0},
		)
		crossTags = append(crossTags, 1, 1, 1, 1)
		crossContours = append(crossContours, base+3)
	}
	crossBmp := core.NewBitmap(64, 64)
	if err := sk.RenderFloat(crossPts, crossTags, crossContours, crossBmp); err != nil && !errors.Is(err, ErrSkiaWorkLimit) {
		t.Fatalf("unexpected error on crossing-edge bomb: %v", err)
	}

	// 3. skApproxIntersection must not wrap int32 on large positive/negative fixed coordinates.
	gotPos := skApproxIntersection(skMaxS32-10, skMaxS32, skMaxS32-8, skMaxS32-2)
	if gotPos <= 0 {
		t.Fatalf("skApproxIntersection wrapped negative: got %d", gotPos)
	}
	gotNeg := skApproxIntersection(skMinS32, skMinS32+10, skMinS32+2, skMinS32+8)
	if gotNeg >= 0 {
		t.Fatalf("skApproxIntersection wrapped positive: got %d", gotNeg)
	}

	// 4. Quadratic & cubic edge builders with extreme valid coordinates near skMaxEdgeCoord must not wrap.
	var qe skAnalyticEdge
	qe.setQuadratic([3]skPoint{{-skMaxEdgeCoord, 0}, {skMaxEdgeCoord, 4000}, {-skMaxEdgeCoord, 8000}})
	var ce skAnalyticEdge
	ce.setCubic([4]skPoint{{-skMaxEdgeCoord, 0}, {skMaxEdgeCoord, 2000}, {-skMaxEdgeCoord, 6000}, {skMaxEdgeCoord, 8000}})
}

func TestCanvas2DRenderer_FloatOutlineValidationAndQuantizeExtremeInt32(t *testing.T) {
	c2d := NewCanvas2DRenderer()
	c2d.SetSubpixelPositioning(true)

	// 1. Non-finite / huge float32 coordinates in FloatOutlineProvider return (nil, nil) safely.
	for _, badPts := range [][][2]float32{
		{{float32(math.NaN()), 0}, {10, 0}, {10, 10}},
		{{float32(math.Inf(1)), 0}, {10, 0}, {10, 10}},
		{{float32(math.Inf(-1)), 0}, {10, 0}, {10, 10}},
		{{-1e20, 0}, {1e20, 0}, {0, 1e20}},
		{{0, 0}, {100000, 0}, {100000, 100000}},
	} {
		fo := &testFloatOutline{
			Outline: &core.Outline{
				Points:   []api.Vector{{X: 0, Y: 0}, {X: 64, Y: 0}, {X: 64, Y: 64}},
				Tags:     []byte{1, 1, 1},
				Contours: []int{2},
			},
			floatPts: badPts,
		}
		bmp, err := c2d.RenderOutline(fo, api.RenderRequest{
			PointCount: 3,
			Mode:       api.RenderModeNormal,
			LoadFlags:  api.LoadRender,
		})
		if err != nil || bmp != nil {
			t.Fatalf("expected (nil, nil) for bad float outline %v, got (%v, %v)", badPts, bmp, err)
		}
	}

	// 2. Trailing phantom NaN points beyond PointCount must not poison or leak into RenderFloat.
	withPhantom := &testFloatOutline{
		Outline: &core.Outline{
			Points:   []api.Vector{{X: 0, Y: 0}, {X: 128, Y: 0}, {X: 128, Y: 128}, {X: 0, Y: 128}, {X: 0, Y: 0}},
			Tags:     []byte{1, 1, 1, 1, 0},
			Contours: []int{3},
		},
		floatPts: [][2]float32{{0, 0}, {2, 0}, {2, 2}, {0, 2}, {float32(math.NaN()), float32(math.Inf(1))}},
	}
	bmp, err := c2d.RenderOutline(withPhantom, api.RenderRequest{
		PointCount: 4,
		Mode:       api.RenderModeNormal,
		LoadFlags:  api.LoadRender,
	})
	if err != nil || bmp == nil || bmp.GetWidth() != 2 || bmp.GetRows() != 2 {
		t.Fatalf("expected clean 2x2 bitmap ignoring trailing NaN phantom point, got bmp=%v err=%v", bmp, err)
	}

	// 3. QuantizeSubpixelOffset at math.MinInt32 and math.MaxInt32 must not overflow.
	ft := NewFreeTypeRenderer()
	for _, pos := range []int32{math.MinInt32, math.MinInt32 + 1, math.MaxInt32 - 1, math.MaxInt32} {
		fw, fs := ft.QuantizeSubpixelOffset(pos)
		if fs != 0 || (pos < 0 && fw >= 0) || (pos > 0 && fw <= 0) {
			t.Fatalf("FreeType.QuantizeSubpixelOffset(%d) overflowed: (%d, %d)", pos, fw, fs)
		}
		for _, phases := range []int{1, 4, 8} {
			c2d.SetSubpixelPhases(phases)
			cw, cs := c2d.QuantizeSubpixelOffset(pos)
			if cs < 0 || cs >= 64 || (pos < 0 && cw >= 0) || (pos > 0 && cw <= 0) {
				t.Fatalf("Canvas2D(phases=%d).QuantizeSubpixelOffset(%d) overflowed: (%d, %d)", phases, pos, cw, cs)
			}
		}
	}

	// 4. QuantizeSkiaGammaExponent edge cases (NaN, Inf, tiny positive, negative).
	for _, g := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -2.0, 0.0} {
		if q := QuantizeSkiaGammaExponent(g); q != 1.0 {
			t.Fatalf("QuantizeSkiaGammaExponent(%v) = %v, want 1.0", g, q)
		}
	}
	if q := QuantizeSkiaGammaExponent(1e-9); q != 1.0/64.0 {
		t.Fatalf("QuantizeSkiaGammaExponent(1e-9) = %v, want %v", q, 1.0/64.0)
	}
	lut := BuildSkiaMaskGammaLUT(0, 1e-9, math.NaN())
	if lut[0] != 0 || lut[255] != 255 {
		t.Fatalf("BuildSkiaMaskGammaLUT with tiny gamma/NaN contrast broke endpoints: [0]=%d [255]=%d", lut[0], lut[255])
	}
}
