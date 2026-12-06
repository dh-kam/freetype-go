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
