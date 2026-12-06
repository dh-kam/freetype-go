package color_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/color"
	"github.com/dh-kam/freetype-go/core"
	"github.com/dh-kam/freetype-go/raster"
)

func rectOutline(x0, y0, x1, y1 int32) api.Outline {
	return &core.Outline{
		Points: []api.Vector{
			{X: x0, Y: y0},
			{X: x1, Y: y0},
			{X: x1, Y: y1},
			{X: x0, Y: y1},
		},
		Tags:     []byte{1, 1, 1, 1},
		Contours: []int{3},
	}
}

func mapLoader(m map[uint16]api.Outline) color.OutlineLoader {
	return color.OutlineLoaderFunc(func(gid uint16) (api.Outline, error) {
		return m[gid], nil
	})
}

func makeCPAL(palettes ...[]color.RGBA) *color.CPAL {
	if len(palettes) == 0 {
		return &color.CPAL{}
	}
	entries := len(palettes[0])
	records := make([]color.RGBA, 0, len(palettes)*entries)
	offsets := make([]uint16, len(palettes))
	for i, pal := range palettes {
		offsets[i] = uint16(len(records))
		records = append(records, pal...)
	}
	return &color.CPAL{
		Version:           0,
		NumPaletteEntries: uint16(entries),
		NumPalettes:       uint16(len(palettes)),
		NumColorRecords:   uint16(len(records)),
		ColorRecords:      records,
		PaletteOffsets:    offsets,
	}
}

func makeVarCOLR(deltas []int32) *color.COLR {
	rows := make([][]int32, len(deltas))
	for i, d := range deltas {
		rows[i] = []int32{d}
	}
	return &color.COLR{
		Version:            1,
		BaseGlyphRecords:   make(map[uint16]color.BaseGlyphRecord),
		BaseGlyphV1Records: make(map[uint16]color.BaseGlyphV1Record),
		ItemVariationStore: &color.ItemVariationStore{
			Format: 1,
			VariationRegionList: color.VariationRegionList{
				AxisCount: 1,
				Regions: []color.VariationRegion{
					{
						Axes: []color.VariationRegionAxis{
							{StartCoord: 0, PeakCoord: 1, EndCoord: 1},
						},
					},
				},
			},
			ItemVariationData: []color.ItemVariationData{
				{
					ItemCount:        uint16(len(deltas)),
					RegionIndexCount: 1,
					RegionIndexes:    []uint16{0},
					Deltas:           rows,
				},
			},
		},
	}
}

func assertPixelNear(t *testing.T, label string, got, want color.RGBA, tol int) {
	t.Helper()
	diff := func(a, b uint8) int {
		d := int(a) - int(b)
		if d < 0 {
			return -d
		}
		return d
	}
	if diff(got.R, want.R) > tol || diff(got.G, want.G) > tol || diff(got.B, want.B) > tol || diff(got.A, want.A) > tol {
		t.Fatalf("%s: got RGBA%+v, want RGBA%+v (tol=%d)", label, got, want, tol)
	}
}

// --- COLR v0 Tests ---

func TestRenderCOLRv0_MultiLayerForegroundAndPalettes(t *testing.T) {
	cpal := makeCPAL(
		[]color.RGBA{
			{R: 255, G: 0, B: 0, A: 255}, // 0: red
			{R: 0, G: 0, B: 255, A: 128}, // 1: ~50% blue
			{R: 0, G: 255, B: 0, A: 255}, // 2: green
		},
		[]color.RGBA{
			{R: 255, G: 255, B: 0, A: 255}, // 0: yellow
			{R: 0, G: 255, B: 255, A: 128}, // 1: ~50% cyan
			{R: 255, G: 0, B: 255, A: 255}, // 2: magenta
		},
	)
	colr := &color.COLR{
		Version: 0,
		BaseGlyphRecords: map[uint16]color.BaseGlyphRecord{
			10: {GlyphID: 10, FirstLayerIndex: 0, NumLayers: 3},
		},
		LayerRecords: []color.LayerRecord{
			{GlyphID: 1, PaletteIndex: 0},                            // [0,0]-[20,20]
			{GlyphID: 2, PaletteIndex: 1},                            // [10,0]-[30,20] (overlaps [10,20])
			{GlyphID: 3, PaletteIndex: color.ForegroundPaletteIndex}, // [0,20]-[10,30]
		},
	}
	loader := mapLoader(map[uint16]api.Outline{
		1: rectOutline(0, 0, 20, 20),
		2: rectOutline(10, 0, 30, 20),
		3: rectOutline(0, 20, 10, 30),
	})

	fg := color.RGBA{R: 10, G: 20, B: 30, A: 255}
	rendered, err := colr.RenderGlyph(cpal, 10, color.RenderOptions{
		PaletteIndex:    0,
		ForegroundColor: fg,
		OutlineLoader:   loader,
		Rasterizer:      raster.NewSmoothRasterizer(),
	})
	if err != nil {
		t.Fatalf("RenderGlyph v0 failed: %v", err)
	}
	if rendered.Left != 0 || rendered.Top != 30 || rendered.Image.Width != 30 || rendered.Image.Height != 30 {
		t.Fatalf("unexpected bounds: left=%d top=%d size=%dx%d", rendered.Left, rendered.Top, rendered.Image.Width, rendered.Image.Height)
	}

	// Top-left [0,20]-[10,30] -> rows [0,10), cols [0,10): foreground color.
	assertPixelNear(t, "foreground", rendered.At(5, 5), fg, 0)
	// Empty top-right [10,20]-[30,30] -> rows [0,10), cols [10,30): transparent.
	assertPixelNear(t, "empty", rendered.At(20, 5), color.RGBA{}, 0)
	// Bottom-left [0,0]-[10,20] -> rows [10,30), cols [0,10): pure red.
	assertPixelNear(t, "layer0", rendered.At(5, 20), color.RGBA{R: 255, G: 0, B: 0, A: 255}, 0)
	// Bottom-right [20,0]-[30,20] -> rows [10,30), cols [20,30): semi-transparent blue (straight RGBA!).
	assertPixelNear(t, "layer1 straight", rendered.At(25, 20), color.RGBA{R: 0, G: 0, B: 255, A: 128}, 1)
	// Overlap [10,0]-[20,20] -> rows [10,30), cols [10,20): 50% blue over opaque red -> (127, 0, 128, 255).
	assertPixelNear(t, "overlap", rendered.At(15, 20), color.RGBA{R: 127, G: 0, B: 128, A: 255}, 1)

	// Verify Premultiplied output mode on the semi-transparent blue region.
	premul, err := colr.RenderGlyph(cpal, 10, color.RenderOptions{
		PaletteIndex:    0,
		ForegroundColor: fg,
		Premultiplied:   true,
		OutlineLoader:   loader,
		Rasterizer:      raster.NewSmoothRasterizer(),
	})
	if err != nil {
		t.Fatalf("RenderGlyph premul failed: %v", err)
	}
	assertPixelNear(t, "layer1 premul", premul.At(25, 20), color.RGBA{R: 0, G: 0, B: 128, A: 128}, 1)

	// Verify palette 1 selection.
	pal1, err := colr.RenderGlyph(cpal, 10, color.RenderOptions{
		PaletteIndex:    1,
		ForegroundColor: fg,
		OutlineLoader:   loader,
		Rasterizer:      raster.NewSmoothRasterizer(),
	})
	if err != nil {
		t.Fatalf("RenderGlyph palette 1 failed: %v", err)
	}
	assertPixelNear(t, "palette 1 layer0", pal1.At(5, 20), color.RGBA{R: 255, G: 255, B: 0, A: 255}, 0)

	// Verify out-of-range palette falls back to palette 0.
	palOOB, err := colr.RenderGlyph(cpal, 10, color.RenderOptions{
		PaletteIndex:    99,
		ForegroundColor: fg,
		OutlineLoader:   loader,
		Rasterizer:      raster.NewSmoothRasterizer(),
	})
	if err != nil {
		t.Fatalf("RenderGlyph OOB palette failed: %v", err)
	}
	assertPixelNear(t, "palette OOB fallback", palOOB.At(5, 20), color.RGBA{R: 255, G: 0, B: 0, A: 255}, 0)

	// Verify explicit transparent foreground color.
	transFG, err := colr.RenderGlyph(cpal, 10, color.RenderOptions{
		HasForegroundColor: true,
		ForegroundColor:    color.RGBA{0, 0, 0, 0},
		OutlineLoader:      loader,
		Rasterizer:         raster.NewSmoothRasterizer(),
	})
	if err != nil {
		t.Fatalf("RenderGlyph transparent fg failed: %v", err)
	}
	assertPixelNear(t, "transparent fg", transFG.At(5, 5), color.RGBA{}, 0)

	// Non-color glyph returns (nil, nil).
	none, err := colr.RenderGlyph(cpal, 999, color.RenderOptions{OutlineLoader: loader, Rasterizer: raster.NewSmoothRasterizer()})
	if err != nil || none != nil {
		t.Fatalf("expected (nil, nil) for non-color glyph, got (%v, %v)", none, err)
	}
}

func TestRenderCOLR_ForceV0AndScaling(t *testing.T) {
	cpal := makeCPAL([]color.RGBA{
		{R: 255, G: 0, B: 0, A: 255},
		{R: 0, G: 255, B: 0, A: 255},
	})
	colr := &color.COLR{
		Version: 1,
		BaseGlyphRecords: map[uint16]color.BaseGlyphRecord{
			5: {GlyphID: 5, FirstLayerIndex: 0, NumLayers: 1},
		},
		LayerRecords: []color.LayerRecord{
			{GlyphID: 1, PaletteIndex: 0}, // v0 = red
		},
		BaseGlyphV1Records: map[uint16]color.BaseGlyphV1Record{
			5: {
				GlyphID: 5,
				Paint: &color.PaintGlyph{
					GlyphID: 1,
					Paint:   &color.PaintSolid{PaletteIndex: 1, Alpha: 1}, // v1 = green
				},
			},
		},
	}
	loader := mapLoader(map[uint16]api.Outline{
		1: rectOutline(0, 0, 1000, 1000),
	})

	// Default prefers v1 (green) and scales 1000 UPM -> 20px.
	v1Img, err := colr.RenderGlyph(cpal, 5, color.RenderOptions{
		UnitsPerEm:    1000,
		PixelHeight:   20,
		OutlineLoader: loader,
		Rasterizer:    raster.NewSmoothRasterizer(),
	})
	if err != nil {
		t.Fatalf("v1 render failed: %v", err)
	}
	if v1Img.Image.Width != 20 || v1Img.Image.Height != 20 {
		t.Fatalf("expected 20x20 scaled image, got %dx%d", v1Img.Image.Width, v1Img.Image.Height)
	}
	assertPixelNear(t, "v1 preferred", v1Img.At(10, 10), color.RGBA{R: 0, G: 255, B: 0, A: 255}, 0)

	// ForceV0 selects v0 (red).
	v0Img, err := colr.RenderGlyph(cpal, 5, color.RenderOptions{
		UnitsPerEm:    1000,
		PixelHeight:   20,
		ForceV0:       true,
		OutlineLoader: loader,
		Rasterizer:    raster.NewSmoothRasterizer(),
	})
	if err != nil {
		t.Fatalf("ForceV0 render failed: %v", err)
	}
	assertPixelNear(t, "ForceV0", v0Img.At(10, 10), color.RGBA{R: 255, G: 0, B: 0, A: 255}, 0)
}

// --- COLR v1 Gradients ---

func TestRenderCOLRv1_LinearGradient_SkewAndExtendModes(t *testing.T) {
	cpal := makeCPAL([]color.RGBA{
		{R: 255, G: 0, B: 0, A: 255}, // 0: red
		{R: 0, G: 0, B: 255, A: 255}, // 1: blue
		{R: 0, G: 0, B: 0, A: 0},     // 2: transparent
	})
	canvas := color.Rect{MinX: 0, MinY: 0, MaxX: 100, MaxY: 20}

	run := func(extend uint8, stops []color.ColorStop, x0, y0, x1, y1, x2, y2 int16) *color.RenderedGlyph {
		t.Helper()
		colr := &color.COLR{
			Version: 1,
			BaseGlyphV1Records: map[uint16]color.BaseGlyphV1Record{
				1: {
					GlyphID: 1,
					Paint: &color.PaintLinearGradient{
						ColorLine: color.ColorLine{Extend: extend, ColorStops: stops},
						X0:        x0, Y0: y0, X1: x1, Y1: y1, X2: x2, Y2: y2,
					},
				},
			},
		}
		img, err := colr.RenderGlyph(cpal, 1, color.RenderOptions{Canvas: &canvas})
		if err != nil {
			t.Fatalf("linear gradient render failed: %v", err)
		}
		return img
	}

	stops := []color.ColorStop{
		{StopOffset: 0, PaletteIndex: 0, Alpha: 1},
		{StopOffset: 1, PaletteIndex: 1, Alpha: 1},
	}

	// Gradient from x=20 to x=60 (span=40).
	// Pad: x<20 -> red, x=40 -> midpoint (128,0,128), x>60 -> blue.
	pad := run(color.ExtendPad, stops, 20, 0, 60, 0, 20, 20)
	assertPixelNear(t, "linear pad left", pad.At(5, 10), color.RGBA{R: 255, G: 0, B: 0, A: 255}, 0)
	assertPixelNear(t, "linear pad mid", pad.At(40, 10), color.RGBA{R: 124, G: 0, B: 131, A: 255}, 5)
	assertPixelNear(t, "linear pad right", pad.At(80, 10), color.RGBA{R: 0, G: 0, B: 255, A: 255}, 0)

	// Repeat: x=80 -> t=(80.5-20)/40 = 1.5125 -> wraps to 0.5125 (~midpoint).
	rep := run(color.ExtendRepeat, stops, 20, 0, 60, 0, 20, 20)
	assertPixelNear(t, "linear repeat x=80", rep.At(80, 10), color.RGBA{R: 124, G: 0, B: 131, A: 255}, 5)
	// x=61 -> t=1.0375 -> wraps near 0 (mostly red).
	assertPixelNear(t, "linear repeat x=61", rep.At(61, 10), color.RGBA{R: 245, G: 0, B: 10, A: 255}, 6)

	// Reflect: x=61 -> t=1.0375 -> reflects to 0.9625 (mostly blue).
	ref := run(color.ExtendReflect, stops, 20, 0, 60, 0, 20, 20)
	assertPixelNear(t, "linear reflect x=61", ref.At(61, 10), color.RGBA{R: 10, G: 0, B: 245, A: 255}, 6)
	// x=99 -> t=(99.5-20)/40 = 1.9875 -> reflects to 0.0125 (mostly red).
	assertPixelNear(t, "linear reflect x=99", ref.At(99, 10), color.RGBA{R: 252, G: 0, B: 3, A: 255}, 6)

	// Skewed p2=(20+20, 20) = (40, 20): iso-lines have slope +1 (parallel to (20,20)).
	// Point (20, 0) has t=0; point (30, 10) is on the same iso-line so also t=0!
	// In canvas Y-up: y=10 is top-down row = 20 - 1 - 10 = 9 (center y=10.5 -> row 9).
	skewed := run(color.ExtendPad, stops, 20, 0, 60, 0, 40, 20)
	// At (x=30.5, y=10.5): (p - p0) = (10.5, 10.5) parallel to v2=(20,20) => t = 0 => pure red!
	assertPixelNear(t, "linear skewed iso-line t=0", skewed.At(30, 9), color.RGBA{R: 255, G: 0, B: 0, A: 255}, 2)
	// At (x=70.5, y=10.5): (p - p1) = (10.5, 10.5) parallel to v2=(20,20) => t = 1 => pure blue!
	assertPixelNear(t, "linear skewed iso-line t=1", skewed.At(70, 9), color.RGBA{R: 0, G: 0, B: 255, A: 255}, 2)

	// Premultiplied interpolation with transparent stop: opaque red (1,0,0,1) -> transparent (0,0,0,0)
	// At t=0.5: premul=(0.5, 0, 0, 0.5) -> straight=(255, 0, 0, 128) (NO dark fringe!).
	premulStops := []color.ColorStop{
		{StopOffset: 0, PaletteIndex: 0, Alpha: 1},
		{StopOffset: 1, PaletteIndex: 2, Alpha: 1},
	}
	fade := run(color.ExtendPad, premulStops, 0, 0, 100, 0, 0, 20)
	assertPixelNear(t, "linear premul fade mid", fade.At(50, 10), color.RGBA{R: 255, G: 0, B: 0, A: 126}, 4)
}

func TestRenderCOLRv1_RadialGradient_ConcentricEccentricAndTangent(t *testing.T) {
	cpal := makeCPAL([]color.RGBA{
		{R: 255, G: 0, B: 0, A: 255}, // 0: red
		{R: 0, G: 255, B: 0, A: 255}, // 1: green
	})
	canvas := color.Rect{MinX: 0, MinY: 0, MaxX: 100, MaxY: 100}
	stops := []color.ColorStop{
		{StopOffset: 0, PaletteIndex: 0, Alpha: 1},
		{StopOffset: 1, PaletteIndex: 1, Alpha: 1},
	}

	renderRad := func(extend uint8, x0, y0 int16, r0 uint16, x1, y1 int16, r1 uint16) *color.RenderedGlyph {
		t.Helper()
		colr := &color.COLR{
			Version: 1,
			BaseGlyphV1Records: map[uint16]color.BaseGlyphV1Record{
				1: {
					GlyphID: 1,
					Paint: &color.PaintRadialGradient{
						ColorLine: color.ColorLine{Extend: extend, ColorStops: stops},
						X0:        x0, Y0: y0, R0: r0,
						X1: x1, Y1: y1, R1: r1,
					},
				},
			},
		}
		img, err := colr.RenderGlyph(cpal, 1, color.RenderOptions{Canvas: &canvas})
		if err != nil {
			t.Fatalf("radial gradient failed: %v", err)
		}
		return img
	}

	// Concentric: center (50,50), r0=10, r1=30.
	// Note canvas row for Y-up y=50.5 is row=49.
	radPad := renderRad(color.ExtendPad, 50, 50, 10, 50, 50, 30)
	assertPixelNear(t, "radial pad center (inside r0)", radPad.At(50, 49), color.RGBA{R: 255, G: 0, B: 0, A: 255}, 0)
	// At x=70.5, y=50.5 -> d=20.5 -> t=(20.5-10)/20 = 0.525 (~midpoint).
	assertPixelNear(t, "radial pad mid", radPad.At(70, 49), color.RGBA{R: 121, G: 134, B: 0, A: 255}, 5)
	// Outside r1 (d=40.5) -> pure green.
	assertPixelNear(t, "radial pad outer", radPad.At(90, 49), color.RGBA{R: 0, G: 255, B: 0, A: 255}, 0)

	// Repeat: d=31.5 -> t=1.075 -> wraps to 0.075 (mostly red).
	radRep := renderRad(color.ExtendRepeat, 50, 50, 10, 50, 50, 30)
	assertPixelNear(t, "radial repeat outer", radRep.At(81, 49), color.RGBA{R: 236, G: 19, B: 0, A: 255}, 6)

	// Reflect: d=31.5 -> t=1.075 -> reflects to 0.925 (mostly green).
	radRef := renderRad(color.ExtendReflect, 50, 50, 10, 50, 50, 30)
	assertPixelNear(t, "radial reflect outer", radRef.At(81, 49), color.RGBA{R: 19, G: 236, B: 0, A: 255}, 6)

	// Eccentric two-circle cone: C0=(20,50), r0=5 -> C1=(60,50), r1=20.
	// Cone apex is at t = -r0/(r1-r0) = -5/15 = -1/3 => x = 20 - 40/3 = 6.67.
	// Point (2, 50) is behind the cone apex -> transparent!
	radCone := renderRad(color.ExtendPad, 20, 50, 5, 60, 50, 20)
	assertPixelNear(t, "radial outside cone", radCone.At(2, 49), color.RGBA{}, 0)
	// Center of C1 (60, 50) -> inside C1, gets circle 1 (green) or higher t (green under pad).
	assertPixelNear(t, "radial inside cone", radCone.At(60, 49), color.RGBA{R: 0, G: 255, B: 0, A: 255}, 1)

	// Tangent circles (A == 0 linear equation path!): C0=(50,50), r0=10 -> C1=(60,50), r1=20 (dx=10, dr=10 => A=0).
	// Left tangent point is at x=40; rightmost point of C0 is x=60 (t=0) and of C1 is x=80 (t=1).
	radTan := renderRad(color.ExtendPad, 50, 50, 10, 60, 50, 20)
	// Point (35, 50) is outside the tangent half-plane -> transparent.
	assertPixelNear(t, "radial tangent outside", radTan.At(35, 49), color.RGBA{}, 0)
	// Point (75.5, 50.5): rightmost point of circle t is 60 + 20*t = 75.5 => t = 0.775 -> (57, 198, 0, 255).
	assertPixelNear(t, "radial tangent mid", radTan.At(75, 49), color.RGBA{R: 57, G: 198, B: 0, A: 255}, 2)
	// Point (85, 50) is past C1 (x > 80) -> padded green.
	assertPixelNear(t, "radial tangent outer", radTan.At(85, 49), color.RGBA{R: 0, G: 255, B: 0, A: 255}, 0)

	// Coincident degenerate circles -> completely transparent.
	radDeg := renderRad(color.ExtendPad, 50, 50, 20, 50, 50, 20)
	assertPixelNear(t, "radial degenerate", radDeg.At(50, 49), color.RGBA{}, 0)
}

func TestRenderCOLRv1_SweepGradient_ExtendAndReversedAngles(t *testing.T) {
	cpal := makeCPAL([]color.RGBA{
		{R: 255, G: 0, B: 0, A: 255}, // 0: red
		{R: 0, G: 0, B: 255, A: 255}, // 1: blue
	})
	canvas := color.Rect{MinX: 0, MinY: 0, MaxX: 100, MaxY: 100}
	stops := []color.ColorStop{
		{StopOffset: 0, PaletteIndex: 0, Alpha: 1},
		{StopOffset: 1, PaletteIndex: 1, Alpha: 1},
	}

	renderSweep := func(extend uint8, startA, endA color.F2Dot14) *color.RenderedGlyph {
		t.Helper()
		colr := &color.COLR{
			Version: 1,
			BaseGlyphV1Records: map[uint16]color.BaseGlyphV1Record{
				1: {
					GlyphID: 1,
					Paint: &color.PaintSweepGradient{
						ColorLine:  color.ColorLine{Extend: extend, ColorStops: stops},
						CenterX:    50,
						CenterY:    50,
						StartAngle: startA,
						EndAngle:   endA,
					},
				},
			},
		}
		img, err := colr.RenderGlyph(cpal, 1, color.RenderOptions{Canvas: &canvas})
		if err != nil {
			t.Fatalf("sweep gradient failed: %v", err)
		}
		return img
	}

	// Partial sweep: 0° (0.0) to 90° (0.5) CCW in Y-up space.
	// Note canvas center is (50, 50) in Y-up -> pixel (x, row) has center (x+0.5, 99.5-row).
	// +45° is (80, 80) -> col=80, row=19.
	// +135° is (20, 80) -> col=20, row=19.
	// +225° is (20, 20) -> col=20, row=79 (gap midpoint!).
	// +315° is (80, 20) -> col=80, row=79.
	swPad := renderSweep(color.ExtendPad, 0.0, 0.5)
	assertPixelNear(t, "sweep pad 45deg", swPad.At(80, 19), color.RGBA{R: 128, G: 0, B: 128, A: 255}, 5)
	// +135° is 45° past 90° (closer to endAngle=90°) -> blue!
	assertPixelNear(t, "sweep pad 135deg", swPad.At(20, 19), color.RGBA{R: 0, G: 0, B: 255, A: 255}, 0)
	// +315° is 45° before 0° (closer to startAngle=0°) -> red!
	assertPixelNear(t, "sweep pad 315deg", swPad.At(80, 79), color.RGBA{R: 255, G: 0, B: 0, A: 255}, 0)

	// Repeat 0..90°: +135° = 90°+45° -> midpoint, +225° = 180°+45° -> midpoint, +315° = 270°+45° -> midpoint!
	swRep := renderSweep(color.ExtendRepeat, 0.0, 0.5)
	assertPixelNear(t, "sweep repeat 135deg", swRep.At(20, 19), color.RGBA{R: 128, G: 0, B: 128, A: 255}, 5)
	assertPixelNear(t, "sweep repeat 225deg", swRep.At(20, 79), color.RGBA{R: 128, G: 0, B: 128, A: 255}, 5)
	assertPixelNear(t, "sweep repeat 315deg", swRep.At(80, 79), color.RGBA{R: 128, G: 0, B: 128, A: 255}, 5)
	// +100° (just past 90°) wraps to 10° (mostly red) under Repeat:
	// cos(100°)=-0.174, sin(100°)=0.985 -> (50-7, 50+39) = (43, 89) -> row=10.
	assertPixelNear(t, "sweep repeat 100deg", swRep.At(43, 10), color.RGBA{R: 227, G: 0, B: 28, A: 255}, 12)

	// Reflect 0..90°: +100° reflects to 80° (mostly blue)!
	swRef := renderSweep(color.ExtendReflect, 0.0, 0.5)
	assertPixelNear(t, "sweep reflect 100deg", swRef.At(43, 10), color.RGBA{R: 28, G: 0, B: 227, A: 255}, 12)

	// Reversed angles: startAngle=0.5 (90°, red) -> endAngle=0.0 (0°, blue).
	// At +10° (near 0°): mostly blue! (50+39, 50+7) = (89, 57) -> row=42.
	swRev := renderSweep(color.ExtendPad, 0.5, 0.0)
	assertPixelNear(t, "sweep reversed 10deg", swRev.At(89, 42), color.RGBA{R: 28, G: 0, B: 227, A: 255}, 12)
}

// --- COLR v1 Transforms (All 10 static + 10 Var variants) ---

func TestRenderCOLRv1_AllTransformPaints(t *testing.T) {
	cpal := makeCPAL([]color.RGBA{{R: 255, G: 0, B: 0, A: 255}})
	// Base glyph 1: 10x10 square at [0,0]-[10,10].
	loader := mapLoader(map[uint16]api.Outline{
		1: rectOutline(0, 0, 10, 10),
	})
	solid := &color.PaintGlyph{
		GlyphID: 1,
		Paint:   &color.PaintSolid{PaletteIndex: 0, Alpha: 1},
	}
	canvas := color.Rect{MinX: -50, MinY: -50, MaxX: 100, MaxY: 100}

	// Helper: convert Y-up font pixel (fx, fy) to top-down canvas coordinates.
	pxAt := func(img *color.RenderedGlyph, fx, fy int) color.RGBA {
		return img.At(fx-canvas.MinX, canvas.MaxY-1-fy)
	}

	tests := []struct {
		name     string
		paint    color.Paint
		insideX  int
		insideY  int
		outsideX int
		outsideY int
	}{
		{
			name:    "PaintTranslate",
			paint:   &color.PaintTranslate{Paint: solid, DX: 20, DY: 30},
			insideX: 25, insideY: 35,
			outsideX: 5, outsideY: 5,
		},
		{
			name:    "PaintScale",
			paint:   &color.PaintScale{Paint: solid, ScaleX: 2, ScaleY: 3},
			insideX: 15, insideY: 25,
			outsideX: 25, outsideY: 25,
		},
		{
			name:  "PaintScaleAroundCenter",
			paint: &color.PaintScaleAroundCenter{Paint: solid, ScaleX: 2, ScaleY: 2, CenterX: 10, CenterY: 10},
			// [0,10] scaled 2x around 10 -> [-10, 10]
			insideX: -5, insideY: -5,
			outsideX: 15, outsideY: 15,
		},
		{
			name:    "PaintScaleUniform",
			paint:   &color.PaintScaleUniform{Paint: solid, Scale: 3},
			insideX: 25, insideY: 25,
			outsideX: 35, outsideY: 25,
		},
		{
			name:  "PaintScaleUniformAroundCenter",
			paint: &color.PaintScaleUniformAroundCenter{Paint: solid, Scale: 2, CenterX: 5, CenterY: 5},
			// [0,10] scaled 2x around 5 -> [-5, 15]
			insideX: -3, insideY: 13,
			outsideX: -8, outsideY: 5,
		},
		{
			name:  "PaintRotate_90CCW",
			paint: &color.PaintRotate{Paint: solid, Angle: 0.5},
			// [0,10]x[0,10] rotated +90° CCW -> [-10,0]x[0,10]
			insideX: -5, insideY: 5,
			outsideX: 5, outsideY: 5,
		},
		{
			name:  "PaintRotateAroundCenter_90CCW",
			paint: &color.PaintRotateAroundCenter{Paint: solid, Angle: 0.5, CenterX: 10, CenterY: 0},
			// (0,0)->(10,-10), (10,10)->(0,0) => [0,10]x[-10,0]
			insideX: 5, insideY: -5,
			outsideX: 5, outsideY: 5,
		},
		{
			name:  "PaintSkew_45deg",
			paint: &color.PaintSkew{Paint: solid, XSkewAngle: 0.25, YSkewAngle: 0},
			// x' = x + tan(-45°)*y = x - y: at y=8, x spans [-8, 2]
			insideX: -4, insideY: 8,
			outsideX: 8, outsideY: 8,
		},
		{
			name:  "PaintSkewAroundCenter",
			paint: &color.PaintSkewAroundCenter{Paint: solid, XSkewAngle: 0, YSkewAngle: 0.25, CenterX: 0, CenterY: 0},
			// y' = y + tan(+45°)*x = y + x: at x=8, y spans [8, 18]
			insideX: 8, insideY: 14,
			outsideX: 8, outsideY: 2,
		},
		{
			name: "PaintTransform_Affine2x3",
			paint: &color.PaintTransform{
				Paint:     solid,
				Transform: color.Affine2x3{XX: 2, XY: 0, YX: 0, YY: 2, DX: 30, DY: 10},
			},
			// [0,10]x[0,10] -> [30,50]x[10,30]
			insideX: 40, insideY: 20,
			outsideX: 5, outsideY: 5,
		},
		{
			name:  "PaintScale_NegativeMirror",
			paint: &color.PaintScale{Paint: solid, ScaleX: -1, ScaleY: 1},
			// [0,10]x[0,10] -> [-10,0]x[0,10]
			insideX: -5, insideY: 5,
			outsideX: 5, outsideY: 5,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			colr := &color.COLR{
				Version: 1,
				BaseGlyphV1Records: map[uint16]color.BaseGlyphV1Record{
					10: {GlyphID: 10, Paint: tc.paint},
				},
			}
			img, err := colr.RenderGlyph(cpal, 10, color.RenderOptions{
				Canvas:        &canvas,
				OutlineLoader: loader,
				Rasterizer:    raster.NewSmoothRasterizer(),
			})
			if err != nil {
				t.Fatalf("render failed: %v", err)
			}
			assertPixelNear(t, tc.name+" inside", pxAt(img, tc.insideX, tc.insideY), color.RGBA{R: 255, G: 0, B: 0, A: 255}, 0)
			assertPixelNear(t, tc.name+" outside", pxAt(img, tc.outsideX, tc.outsideY), color.RGBA{}, 0)
		})
	}
}

// --- COLR v1 Variable Paint Deltas ---

func TestRenderCOLRv1_VariablePaintDeltas(t *testing.T) {
	cpal := makeCPAL([]color.RGBA{
		{R: 255, G: 0, B: 0, A: 255},
		{R: 0, G: 0, B: 255, A: 255},
	})
	loader := mapLoader(map[uint16]api.Outline{
		1: rectOutline(0, 0, 10, 10),
	})
	canvas := color.Rect{MinX: 0, MinY: 0, MaxX: 40, MaxY: 40}

	// Delta table:
	// 0: +8192 (F2Dot14 +0.5 for alpha)
	// 1: +20   (int16 +20 for dx)
	// 2: +10   (int16 +10 for dy)
	// 3: +16384 (F2Dot14 +1.0 for scale)
	// 4: +65536 (Fixed1616 +1.0)
	// 5: +655360 (Fixed1616 +10.0)
	// 6: +8192  (F2Dot14 +0.5 for rotate +90°)
	colr := makeVarCOLR([]int32{8192, 20, 10, 16384, 65536, 655360, 8192})

	// Test PaintVarTranslate + PaintVarSolid:
	// At coord=0: rect at [0,10]x[0,10], alpha=0.5 (128).
	// At coord=1: rect translated by (+20, +10) -> [20,30]x[10,20], alpha=1.0 (255).
	colr.BaseGlyphV1Records[1] = color.BaseGlyphV1Record{
		GlyphID: 1,
		Paint: &color.PaintVarTranslate{
			DX: 0, DY: 0, VarIndexBase: 1,
			Paint: &color.PaintGlyph{
				GlyphID: 1,
				Paint:   &color.PaintVarSolid{PaletteIndex: 0, Alpha: 0.5, VarIndexBase: 0},
			},
		},
	}

	at0, err := colr.RenderGlyph(cpal, 1, color.RenderOptions{
		Canvas:        &canvas,
		VarCoords:     []float32{0},
		OutlineLoader: loader,
		Rasterizer:    raster.NewSmoothRasterizer(),
	})
	if err != nil {
		t.Fatalf("var render coord=0 failed: %v", err)
	}
	// (5, 5) in Y-up -> row=34, col=5
	assertPixelNear(t, "var coord=0", at0.At(5, 34), color.RGBA{R: 255, G: 0, B: 0, A: 128}, 1)
	assertPixelNear(t, "var coord=0 shifted empty", at0.At(25, 24), color.RGBA{}, 0)

	at1, err := colr.RenderGlyph(cpal, 1, color.RenderOptions{
		Canvas:        &canvas,
		VarCoords:     []float32{1},
		OutlineLoader: loader,
		Rasterizer:    raster.NewSmoothRasterizer(),
	})
	if err != nil {
		t.Fatalf("var render coord=1 failed: %v", err)
	}
	assertPixelNear(t, "var coord=1 origin empty", at1.At(5, 34), color.RGBA{}, 0)
	// (25, 15) in Y-up -> row=24, col=25
	assertPixelNear(t, "var coord=1 shifted opaque", at1.At(25, 24), color.RGBA{R: 255, G: 0, B: 0, A: 255}, 0)

	// Test VarClipBox (Format 2): base [0,0,10,10], deltas at base 1 (+20, +10, ...).
	colr.ClipList = &color.ClipList{
		Format: 1,
		Records: []color.ClipRecord{
			{
				StartGlyphID: 2,
				EndGlyphID:   2,
				ClipBox: &color.ClipBox{
					Format: 2,
					XMin:   0, YMin: 0, XMax: 10, YMax: 10,
					VarIndexBase: 1, // xMin+20, yMin+10, xMax+16384(clamped), yMax+... -> let's use exact deltas
				},
			},
		},
	}
	// Put clean clip deltas at indices 7..10: +5, +5, +15, +15.
	colr.ItemVariationStore.ItemVariationData[0].Deltas = append(
		colr.ItemVariationStore.ItemVariationData[0].Deltas,
		[]int32{5}, []int32{5}, []int32{15}, []int32{15},
	)
	colr.ItemVariationStore.ItemVariationData[0].ItemCount = uint16(len(colr.ItemVariationStore.ItemVariationData[0].Deltas))
	colr.ClipList.Records[0].ClipBox.VarIndexBase = 7
	colr.BaseGlyphV1Records[2] = color.BaseGlyphV1Record{
		GlyphID: 2,
		Paint:   &color.PaintSolid{PaletteIndex: 1, Alpha: 1},
	}

	clipImg, err := colr.RenderGlyph(cpal, 2, color.RenderOptions{
		VarCoords: []float32{1},
	})
	if err != nil {
		t.Fatalf("var clipbox render failed: %v", err)
	}
	// Effective clip box: [5, 5] - [25, 25] => 20x20, Left=5, Top=25.
	if clipImg.Left != 5 || clipImg.Top != 25 || clipImg.Image.Width != 20 || clipImg.Image.Height != 20 {
		t.Fatalf("unexpected var clipbox bounds: left=%d top=%d size=%dx%d", clipImg.Left, clipImg.Top, clipImg.Image.Width, clipImg.Image.Height)
	}
	assertPixelNear(t, "var clipbox fill", clipImg.At(10, 10), color.RGBA{R: 0, G: 0, B: 255, A: 255}, 0)

	// Smoke-test all remaining Var* paint formats (VarLinear, VarRadial, VarSweep, VarTransform, VarScale*, VarRotate*, VarSkew*).
	varPaints := []color.Paint{
		&color.PaintVarLinearGradient{
			ColorLine: color.ColorLine{ColorStops: []color.ColorStop{{StopOffset: 0, PaletteIndex: 0, Alpha: 1, VarIndexBase: color.NoVariationIndex}, {StopOffset: 1, PaletteIndex: 1, Alpha: 1, VarIndexBase: color.NoVariationIndex}}},
			X0:        0, Y0: 0, X1: 20, Y1: 0, X2: 0, Y2: 20, VarIndexBase: color.NoVariationIndex,
		},
		&color.PaintVarRadialGradient{
			ColorLine: color.ColorLine{ColorStops: []color.ColorStop{{StopOffset: 0, PaletteIndex: 0, Alpha: 1, VarIndexBase: color.NoVariationIndex}, {StopOffset: 1, PaletteIndex: 1, Alpha: 1, VarIndexBase: color.NoVariationIndex}}},
			X0:        20, Y0: 20, R0: 0, X1: 20, Y1: 20, R1: 20, VarIndexBase: color.NoVariationIndex,
		},
		&color.PaintVarSweepGradient{
			ColorLine: color.ColorLine{ColorStops: []color.ColorStop{{StopOffset: 0, PaletteIndex: 0, Alpha: 1, VarIndexBase: color.NoVariationIndex}, {StopOffset: 1, PaletteIndex: 1, Alpha: 1, VarIndexBase: color.NoVariationIndex}}},
			CenterX:   20, CenterY: 20, StartAngle: 0, EndAngle: 1, VarIndexBase: color.NoVariationIndex,
		},
		&color.PaintVarTransform{Paint: &color.PaintGlyph{GlyphID: 1, Paint: &color.PaintSolid{PaletteIndex: 0, Alpha: 1}}, Transform: color.Affine2x3{XX: 1, YY: 1}, VarIndexBase: 4},
		&color.PaintVarScale{Paint: &color.PaintGlyph{GlyphID: 1, Paint: &color.PaintSolid{PaletteIndex: 0, Alpha: 1}}, ScaleX: 1, ScaleY: 1, VarIndexBase: color.NoVariationIndex},
		&color.PaintVarScaleAroundCenter{Paint: &color.PaintGlyph{GlyphID: 1, Paint: &color.PaintSolid{PaletteIndex: 0, Alpha: 1}}, ScaleX: 1, ScaleY: 1, CenterX: 5, CenterY: 5, VarIndexBase: color.NoVariationIndex},
		&color.PaintVarScaleUniform{Paint: &color.PaintGlyph{GlyphID: 1, Paint: &color.PaintSolid{PaletteIndex: 0, Alpha: 1}}, Scale: 1, VarIndexBase: 3},
		&color.PaintVarScaleUniformAroundCenter{Paint: &color.PaintGlyph{GlyphID: 1, Paint: &color.PaintSolid{PaletteIndex: 0, Alpha: 1}}, Scale: 1, CenterX: 5, CenterY: 5, VarIndexBase: 3},
		&color.PaintVarRotate{Paint: &color.PaintGlyph{GlyphID: 1, Paint: &color.PaintSolid{PaletteIndex: 0, Alpha: 1}}, Angle: 0, VarIndexBase: 6},
		&color.PaintVarRotateAroundCenter{Paint: &color.PaintGlyph{GlyphID: 1, Paint: &color.PaintSolid{PaletteIndex: 0, Alpha: 1}}, Angle: 0, CenterX: 5, CenterY: 5, VarIndexBase: 6},
		&color.PaintVarSkew{Paint: &color.PaintGlyph{GlyphID: 1, Paint: &color.PaintSolid{PaletteIndex: 0, Alpha: 1}}, XSkewAngle: 0, YSkewAngle: 0, VarIndexBase: color.NoVariationIndex},
		&color.PaintVarSkewAroundCenter{Paint: &color.PaintGlyph{GlyphID: 1, Paint: &color.PaintSolid{PaletteIndex: 0, Alpha: 1}}, XSkewAngle: 0, YSkewAngle: 0, CenterX: 5, CenterY: 5, VarIndexBase: color.NoVariationIndex},
	}
	for i, vp := range varPaints {
		gid := uint16(100 + i)
		colr.BaseGlyphV1Records[gid] = color.BaseGlyphV1Record{GlyphID: gid, Paint: vp}
		img, err := colr.RenderGlyph(cpal, gid, color.RenderOptions{
			Canvas:        &canvas,
			VarCoords:     []float32{1},
			OutlineLoader: loader,
			Rasterizer:    raster.NewSmoothRasterizer(),
		})
		if err != nil || img == nil {
			t.Fatalf("Var paint format %d render failed: %v", vp.Format(), err)
		}
	}
}

// --- COLR v1 PaintColrLayers, PaintGlyph, PaintColrGlyph & ClipBox ---

func TestRenderCOLRv1_LayersColrGlyphAndClipBox(t *testing.T) {
	cpal := makeCPAL([]color.RGBA{
		{R: 255, G: 0, B: 0, A: 255}, // 0: red
		{R: 0, G: 255, B: 0, A: 255}, // 1: green
	})
	loader := mapLoader(map[uint16]api.Outline{
		1: rectOutline(0, 0, 10, 10),
		2: rectOutline(0, 0, 30, 30),
	})

	colr := &color.COLR{
		Version: 1,
		LayerList: []color.Paint{
			&color.PaintGlyph{GlyphID: 1, Paint: &color.PaintSolid{PaletteIndex: 0, Alpha: 1}},
			&color.PaintTranslate{DX: 15, DY: 0, Paint: &color.PaintColrGlyph{GlyphID: 2}},
		},
		BaseGlyphV1Records: map[uint16]color.BaseGlyphV1Record{
			// Sub-glyph 2 has its own ClipBox [0,0,5,5], which MUST NOT apply when referenced by PaintColrGlyph!
			2: {
				GlyphID: 2,
				Paint:   &color.PaintGlyph{GlyphID: 1, Paint: &color.PaintSolid{PaletteIndex: 1, Alpha: 1}},
			},
			// Root glyph 10 composites layer 0 (red [0,10]) and layer 1 (green [15,25]) clipped to [0,0,22,10].
			10: {
				GlyphID: 10,
				Paint:   &color.PaintColrLayers{FirstLayerIndex: 0, NumLayers: 2},
			},
		},
		ClipList: &color.ClipList{
			Format: 1,
			Records: []color.ClipRecord{
				{StartGlyphID: 2, EndGlyphID: 2, ClipBox: &color.ClipBox{Format: 1, XMin: 0, YMin: 0, XMax: 5, YMax: 5}},
				{StartGlyphID: 10, EndGlyphID: 10, ClipBox: &color.ClipBox{Format: 1, XMin: 0, YMin: 0, XMax: 22, YMax: 10}},
			},
		},
	}

	// Render glyph 10 on a larger caller canvas [0,0,30,10]: root ClipBox [0,0,22,10] MUST clip x >= 22,
	// while sub-glyph 2's ClipBox [0,0,5,5] must NOT clip x=20 (which is x_local=5 inside glyph 2 -> would be clipped if sub-glyph ClipBox wrongly applied!).
	canvas := color.Rect{MinX: 0, MinY: 0, MaxX: 30, MaxY: 10}
	img, err := colr.RenderGlyph(cpal, 10, color.RenderOptions{
		Canvas:        &canvas,
		OutlineLoader: loader,
		Rasterizer:    raster.NewSmoothRasterizer(),
	})
	if err != nil {
		t.Fatalf("render glyph 10 failed: %v", err)
	}
	assertPixelNear(t, "layer 0 red", img.At(5, 5), color.RGBA{R: 255, G: 0, B: 0, A: 255}, 0)
	assertPixelNear(t, "gap transparent", img.At(12, 5), color.RGBA{}, 0)
	assertPixelNear(t, "subglyph green at x=21 (past subglyph clipbox)", img.At(21, 5), color.RGBA{R: 0, G: 255, B: 0, A: 255}, 0)
	assertPixelNear(t, "clipped by root ClipBox at x=23", img.At(23, 5), color.RGBA{}, 0)

	// Nested PaintGlyph masking a PaintColrLayers.
	colr.BaseGlyphV1Records[11] = color.BaseGlyphV1Record{
		GlyphID: 11,
		Paint: &color.PaintGlyph{
			GlyphID: 1, // [0,10]x[0,10]
			Paint:   &color.PaintColrLayers{FirstLayerIndex: 0, NumLayers: 2},
		},
	}
	nested, err := colr.RenderGlyph(cpal, 11, color.RenderOptions{
		Canvas:        &canvas,
		OutlineLoader: loader,
		Rasterizer:    raster.NewSmoothRasterizer(),
	})
	if err != nil {
		t.Fatalf("render masked layers failed: %v", err)
	}
	assertPixelNear(t, "masked layers inside", nested.At(5, 5), color.RGBA{R: 255, G: 0, B: 0, A: 255}, 0)
	assertPixelNear(t, "masked layers outside mask", nested.At(18, 5), color.RGBA{}, 0)
}

// --- COLR v1 All 28 Composite & Blend Modes (0..27) ---

func TestRenderCOLRv1_All28CompositeModes(t *testing.T) {
	// Distinct semi-transparent source and backdrop colors to exercise alpha + RGB math.
	srcRGBA := color.RGBA{R: 204, G: 51, B: 102, A: 180} // cs = (0.8, 0.2, 0.4), sa = 180/255
	dstRGBA := color.RGBA{R: 51, G: 179, B: 230, A: 153} // cb = (0.2, 0.7, 0.9), da = 0.6

	cpal := makeCPAL([]color.RGBA{srcRGBA, dstRGBA})
	canvas := color.Rect{MinX: 0, MinY: 0, MaxX: 4, MaxY: 4}

	// Independent reference W3C compositor for verification.
	refComposite := func(mode uint8) color.RGBA {
		sa := float64(srcRGBA.A) / 255.0
		da := float64(dstRGBA.A) / 255.0
		cs := [3]float64{float64(srcRGBA.R) / 255.0, float64(srcRGBA.G) / 255.0, float64(srcRGBA.B) / 255.0}
		cb := [3]float64{float64(dstRGBA.R) / 255.0, float64(dstRGBA.G) / 255.0, float64(dstRGBA.B) / 255.0}
		sp := [3]float64{cs[0] * sa, cs[1] * sa, cs[2] * sa}
		dp := [3]float64{cb[0] * da, cb[1] * da, cb[2] * da}

		var out [3]float64
		var ao float64

		pd := func(fs, fb float64) {
			ao = math.Min(1, math.Max(0, fs*sa+fb*da))
			for i := 0; i < 3; i++ {
				out[i] = math.Min(1, math.Max(0, fs*sp[i]+fb*dp[i]))
			}
		}

		switch mode {
		case color.CompositeClear:
			pd(0, 0)
		case color.CompositeSrc:
			pd(1, 0)
		case color.CompositeDest:
			pd(0, 1)
		case color.CompositeSrcOver:
			pd(1, 1-sa)
		case color.CompositeDestOver:
			pd(1-da, 1)
		case color.CompositeSrcIn:
			pd(da, 0)
		case color.CompositeDestIn:
			pd(0, sa)
		case color.CompositeSrcOut:
			pd(1-da, 0)
		case color.CompositeDestOut:
			pd(0, 1-sa)
		case color.CompositeSrcAtop:
			pd(da, 1-sa)
		case color.CompositeDestAtop:
			pd(1-da, sa)
		case color.CompositeXor:
			pd(1-da, 1-sa)
		case color.CompositePlus:
			pd(1, 1)
		default:
			var b [3]float64
			for i := 0; i < 3; i++ {
				x, y := cb[i], cs[i]
				switch mode {
				case color.CompositeScreen:
					b[i] = x + y - x*y
				case color.CompositeOverlay:
					if x <= 0.5 {
						b[i] = 2 * x * y
					} else {
						b[i] = 1 - 2*(1-x)*(1-y)
					}
				case color.CompositeDarken:
					b[i] = math.Min(x, y)
				case color.CompositeLighten:
					b[i] = math.Max(x, y)
				case color.CompositeColorDodge:
					b[i] = math.Min(1, x/(1-y))
				case color.CompositeColorBurn:
					b[i] = 1 - math.Min(1, (1-x)/y)
				case color.CompositeHardLight:
					if y <= 0.5 {
						b[i] = 2 * x * y
					} else {
						b[i] = 1 - 2*(1-x)*(1-y)
					}
				case color.CompositeSoftLight:
					if y <= 0.5 {
						b[i] = x - (1-2*y)*x*(1-x)
					} else {
						var d float64
						if x <= 0.25 {
							d = ((16*x-12)*x + 4) * x
						} else {
							d = math.Sqrt(x)
						}
						b[i] = x + (2*y-1)*(d-x)
					}
				case color.CompositeDifference:
					b[i] = math.Abs(x - y)
				case color.CompositeExclusion:
					b[i] = x + y - 2*x*y
				case color.CompositeMultiply:
					b[i] = x * y
				}
			}
			if mode >= color.CompositeHSLHue {
				lum := func(c [3]float64) float64 { return 0.3*c[0] + 0.59*c[1] + 0.11*c[2] }
				sat := func(c [3]float64) float64 {
					return math.Max(c[0], math.Max(c[1], c[2])) - math.Min(c[0], math.Min(c[1], c[2]))
				}
				setLum := func(c [3]float64, l float64) [3]float64 {
					d := l - lum(c)
					c = [3]float64{c[0] + d, c[1] + d, c[2] + d}
					ll := lum(c)
					n := math.Min(c[0], math.Min(c[1], c[2]))
					x := math.Max(c[0], math.Max(c[1], c[2]))
					if n < 0 {
						for j := 0; j < 3; j++ {
							c[j] = ll + ((c[j]-ll)*ll)/(ll-n)
						}
					}
					if x > 1 {
						for j := 0; j < 3; j++ {
							c[j] = ll + ((c[j]-ll)*(1-ll))/(x-ll)
						}
					}
					return c
				}
				setSat := func(c [3]float64, s float64) [3]float64 {
					idx := [3]int{0, 1, 2}
					if c[idx[0]] > c[idx[1]] {
						idx[0], idx[1] = idx[1], idx[0]
					}
					if c[idx[1]] > c[idx[2]] {
						idx[1], idx[2] = idx[2], idx[1]
					}
					if c[idx[0]] > c[idx[1]] {
						idx[0], idx[1] = idx[1], idx[0]
					}
					if c[idx[2]] > c[idx[0]] {
						c[idx[1]] = ((c[idx[1]] - c[idx[0]]) * s) / (c[idx[2]] - c[idx[0]])
						c[idx[2]] = s
					} else {
						c[idx[1]], c[idx[2]] = 0, 0
					}
					c[idx[0]] = 0
					return c
				}
				switch mode {
				case color.CompositeHSLHue:
					b = setLum(setSat(cs, sat(cb)), lum(cb))
				case color.CompositeHSLSaturation:
					b = setLum(setSat(cb, sat(cs)), lum(cb))
				case color.CompositeHSLColor:
					b = setLum(cs, lum(cb))
				case color.CompositeHSLLuminosity:
					b = setLum(cb, lum(cs))
				}
			}
			ao = sa + da - sa*da
			for i := 0; i < 3; i++ {
				out[i] = (1-da)*sp[i] + (1-sa)*dp[i] + sa*da*b[i]
			}
		}

		if ao <= 0 {
			return color.RGBA{}
		}
		toU8 := func(v float64) uint8 {
			if v < 0 {
				v = 0
			}
			if v > 1 {
				v = 1
			}
			return uint8(math.Round(v * 255))
		}
		return color.RGBA{
			R: toU8(out[0] / ao),
			G: toU8(out[1] / ao),
			B: toU8(out[2] / ao),
			A: toU8(ao),
		}
	}

	for mode := uint8(0); mode <= color.CompositeHSLLuminosity; mode++ {
		colr := &color.COLR{
			Version: 1,
			BaseGlyphV1Records: map[uint16]color.BaseGlyphV1Record{
				1: {
					GlyphID: 1,
					Paint: &color.PaintComposite{
						SourcePaint:   &color.PaintSolid{PaletteIndex: 0, Alpha: 1},
						BackdropPaint: &color.PaintSolid{PaletteIndex: 1, Alpha: 1},
						CompositeMode: mode,
					},
				},
			},
		}
		img, err := colr.RenderGlyph(cpal, 1, color.RenderOptions{Canvas: &canvas})
		if err != nil {
			t.Fatalf("mode %d failed: %v", mode, err)
		}
		want := refComposite(mode)
		assertPixelNear(t, "composite mode "+string(rune('0'+mode/10))+string(rune('0'+mode%10)), img.At(1, 1), want, 1)
	}
}

func TestRenderCOLRv1_CompositeIsolationInsideLayers(t *testing.T) {
	cpal := makeCPAL([]color.RGBA{
		{R: 255, G: 0, B: 0, A: 255}, // 0: red
		{R: 0, G: 0, B: 255, A: 255}, // 1: blue
	})
	colr := &color.COLR{
		Version: 1,
		LayerList: []color.Paint{
			&color.PaintSolid{PaletteIndex: 0, Alpha: 1},
			&color.PaintComposite{
				SourcePaint:   &color.PaintSolid{PaletteIndex: 1, Alpha: 1},
				BackdropPaint: &color.PaintSolid{PaletteIndex: 1, Alpha: 1},
				CompositeMode: color.CompositeClear,
			},
		},
		BaseGlyphV1Records: map[uint16]color.BaseGlyphV1Record{
			1: {GlyphID: 1, Paint: &color.PaintColrLayers{FirstLayerIndex: 0, NumLayers: 2}},
		},
	}
	canvas := color.Rect{MinX: 0, MinY: 0, MaxX: 8, MaxY: 8}
	img, err := colr.RenderGlyph(cpal, 1, color.RenderOptions{Canvas: &canvas})
	if err != nil {
		t.Fatalf("render failed: %v", err)
	}
	// CompositeClear only clears its own isolated group, leaving layer 0 red intact!
	assertPixelNear(t, "isolated composite preserves layer 0", img.At(4, 4), color.RGBA{R: 255, G: 0, B: 0, A: 255}, 0)
}

// --- Adversarial Tests ---

func TestRenderCOLRv1_AdversarialCyclesAndDepth(t *testing.T) {
	cpal := makeCPAL([]color.RGBA{{R: 255, G: 0, B: 0, A: 255}})
	canvas := color.Rect{MinX: 0, MinY: 0, MaxX: 16, MaxY: 16}

	// 1. Direct PaintColrGlyph self-cycle (1 -> 1).
	selfCycle := &color.COLR{
		Version: 1,
		BaseGlyphV1Records: map[uint16]color.BaseGlyphV1Record{
			1: {GlyphID: 1, Paint: &color.PaintColrGlyph{GlyphID: 1}},
		},
	}
	if _, err := selfCycle.RenderGlyph(cpal, 1, color.RenderOptions{Canvas: &canvas}); !errors.Is(err, color.ErrPaintCycle) {
		t.Fatalf("expected ErrPaintCycle for self-cycle, got %v", err)
	}
	// Also test auto-bounds path (Canvas == nil).
	if _, err := selfCycle.RenderGlyph(cpal, 1, color.RenderOptions{}); !errors.Is(err, color.ErrPaintCycle) {
		t.Fatalf("expected ErrPaintCycle for self-cycle auto-bounds, got %v", err)
	}

	// 2. Mutual PaintColrGlyph cycle (1 -> 2 -> 1).
	mutualCycle := &color.COLR{
		Version: 1,
		BaseGlyphV1Records: map[uint16]color.BaseGlyphV1Record{
			1: {GlyphID: 1, Paint: &color.PaintColrGlyph{GlyphID: 2}},
			2: {GlyphID: 2, Paint: &color.PaintColrGlyph{GlyphID: 1}},
		},
	}
	if _, err := mutualCycle.RenderGlyph(cpal, 1, color.RenderOptions{Canvas: &canvas}); !errors.Is(err, color.ErrPaintCycle) {
		t.Fatalf("expected ErrPaintCycle for mutual cycle, got %v", err)
	}

	// 3. Pointer cycle in Paint tree.
	cyclicTranslate := &color.PaintTranslate{DX: 1, DY: 1}
	cyclicTranslate.Paint = cyclicTranslate
	ptrCycle := &color.COLR{
		Version: 1,
		BaseGlyphV1Records: map[uint16]color.BaseGlyphV1Record{
			1: {GlyphID: 1, Paint: cyclicTranslate},
		},
	}
	if _, err := ptrCycle.RenderGlyph(cpal, 1, color.RenderOptions{Canvas: &canvas}); !errors.Is(err, color.ErrPaintCycle) {
		t.Fatalf("expected ErrPaintCycle for pointer cycle, got %v", err)
	}

	// 4. Excessive recursion depth (> 32).
	var deep color.Paint = &color.PaintSolid{PaletteIndex: 0, Alpha: 1}
	for i := 0; i < 40; i++ {
		deep = &color.PaintTranslate{Paint: deep, DX: 1}
	}
	deepCOLR := &color.COLR{
		Version: 1,
		BaseGlyphV1Records: map[uint16]color.BaseGlyphV1Record{
			1: {GlyphID: 1, Paint: deep},
		},
	}
	if _, err := deepCOLR.RenderGlyph(cpal, 1, color.RenderOptions{Canvas: &canvas}); !errors.Is(err, color.ErrPaintDepthExceeded) {
		t.Fatalf("expected ErrPaintDepthExceeded, got %v", err)
	}

	// 5. Diamond DAG explosion (20 levels of PaintComposite = 2^20 nodes) must stop at ErrPaintNodeLimitExceeded.
	var dag color.Paint = &color.PaintSolid{PaletteIndex: 0, Alpha: 1}
	for i := 0; i < 20; i++ {
		dag = &color.PaintComposite{SourcePaint: dag, BackdropPaint: dag, CompositeMode: color.CompositeSrcOver}
	}
	dagCOLR := &color.COLR{
		Version: 1,
		BaseGlyphV1Records: map[uint16]color.BaseGlyphV1Record{
			1: {GlyphID: 1, Paint: dag},
		},
	}
	if _, err := dagCOLR.RenderGlyph(cpal, 1, color.RenderOptions{Canvas: &canvas}); !errors.Is(err, color.ErrPaintNodeLimitExceeded) {
		t.Fatalf("expected ErrPaintNodeLimitExceeded for exponential DAG, got %v", err)
	}
}

func TestRenderCOLRv1_AdversarialDegeneratesExtremeTransformsAndOversizedClipBox(t *testing.T) {
	cpal := makeCPAL([]color.RGBA{
		{R: 255, G: 0, B: 0, A: 255},
		{R: 0, G: 0, B: 255, A: 255},
	})
	loader := mapLoader(map[uint16]api.Outline{
		1: rectOutline(0, 0, 100, 100),
	})
	canvas := color.Rect{MinX: 0, MinY: 0, MaxX: 32, MaxY: 32}

	// 1. Oversized ClipBox [-32768, -32768, 32767, 32767] -> ErrCanvasTooLarge without OOM.
	oversized := &color.COLR{
		Version: 1,
		BaseGlyphV1Records: map[uint16]color.BaseGlyphV1Record{
			1: {GlyphID: 1, Paint: &color.PaintSolid{PaletteIndex: 0, Alpha: 1}},
		},
		ClipList: &color.ClipList{
			Format: 1,
			Records: []color.ClipRecord{
				{StartGlyphID: 1, EndGlyphID: 1, ClipBox: &color.ClipBox{Format: 1, XMin: -32768, YMin: -32768, XMax: 32767, YMax: 32767}},
			},
		},
	}
	if _, err := oversized.RenderGlyph(cpal, 1, color.RenderOptions{}); !errors.Is(err, color.ErrCanvasTooLarge) {
		t.Fatalf("expected ErrCanvasTooLarge for oversized clip box, got %v", err)
	}

	// 2. Extreme transform (10000x scale) on fixed canvas: polygon clipping keeps it instant & accurate!
	extreme := &color.COLR{
		Version: 1,
		BaseGlyphV1Records: map[uint16]color.BaseGlyphV1Record{
			1: {
				GlyphID: 1,
				Paint: &color.PaintTransform{
					Transform: color.Affine2x3{XX: 10000, YY: 10000},
					Paint:     &color.PaintGlyph{GlyphID: 1, Paint: &color.PaintSolid{PaletteIndex: 0, Alpha: 1}},
				},
			},
		},
	}
	extImg, err := extreme.RenderGlyph(cpal, 1, color.RenderOptions{
		Canvas:        &canvas,
		OutlineLoader: loader,
		Rasterizer:    raster.NewSmoothRasterizer(),
	})
	if err != nil {
		t.Fatalf("extreme transform with fixed canvas failed: %v", err)
	}
	assertPixelNear(t, "extreme zoom fills canvas", extImg.At(16, 16), color.RGBA{R: 255, G: 0, B: 0, A: 255}, 0)

	// Extreme transform with auto-bounds -> ErrCanvasTooLarge.
	if _, err := extreme.RenderGlyph(cpal, 1, color.RenderOptions{
		OutlineLoader: loader,
		Rasterizer:    raster.NewSmoothRasterizer(),
	}); !errors.Is(err, color.ErrCanvasTooLarge) {
		t.Fatalf("expected ErrCanvasTooLarge for extreme auto-bounds, got %v", err)
	}

	// 3. Zero-scale singular transform & 90° skew (tan(pi/2)=Inf) -> transparent, no panic/NaN.
	for _, p := range []color.Paint{
		&color.PaintScale{ScaleX: 0, ScaleY: 1, Paint: &color.PaintGlyph{GlyphID: 1, Paint: &color.PaintSolid{PaletteIndex: 0, Alpha: 1}}},
		&color.PaintSkew{XSkewAngle: 0.5, YSkewAngle: 0, Paint: &color.PaintGlyph{GlyphID: 1, Paint: &color.PaintSolid{PaletteIndex: 0, Alpha: 1}}},
		// Zero-area collinear linear gradient:
		&color.PaintLinearGradient{
			ColorLine: color.ColorLine{ColorStops: []color.ColorStop{{StopOffset: 0, PaletteIndex: 0, Alpha: 1}, {StopOffset: 1, PaletteIndex: 1, Alpha: 1}}},
			X0:        0, Y0: 0, X1: 10, Y1: 10, X2: 20, Y2: 20,
		},
		// Zero-span sweep gradient with Repeat:
		&color.PaintSweepGradient{
			ColorLine: color.ColorLine{Extend: color.ExtendRepeat, ColorStops: []color.ColorStop{{StopOffset: 0, PaletteIndex: 0, Alpha: 1}, {StopOffset: 1, PaletteIndex: 1, Alpha: 1}}},
			CenterX:   16, CenterY: 16, StartAngle: 0.25, EndAngle: 0.25,
		},
		// Empty color line:
		&color.PaintLinearGradient{X0: 0, Y0: 0, X1: 10, Y1: 0, X2: 0, Y2: 10},
	} {
		colr := &color.COLR{
			Version: 1,
			BaseGlyphV1Records: map[uint16]color.BaseGlyphV1Record{
				1: {GlyphID: 1, Paint: p},
			},
		}
		img, err := colr.RenderGlyph(cpal, 1, color.RenderOptions{
			Canvas:        &canvas,
			OutlineLoader: loader,
			Rasterizer:    raster.NewSmoothRasterizer(),
		})
		if err != nil {
			t.Fatalf("degenerate paint %T returned unexpected error: %v", p, err)
		}
		assertPixelNear(t, "degenerate paint transparent", img.At(16, 16), color.RGBA{}, 0)
	}

	// 4. Nil COLR and missing Rasterizer errors.
	var nilCOLR *color.COLR
	if _, err := nilCOLR.RenderGlyph(cpal, 1, color.RenderOptions{}); !errors.Is(err, color.ErrNilCOLR) {
		t.Fatalf("expected ErrNilCOLR, got %v", err)
	}
	needsRaster := &color.COLR{
		Version: 1,
		BaseGlyphV1Records: map[uint16]color.BaseGlyphV1Record{
			1: {GlyphID: 1, Paint: &color.PaintGlyph{GlyphID: 1, Paint: &color.PaintSolid{PaletteIndex: 0, Alpha: 1}}},
		},
	}
	if _, err := needsRaster.RenderGlyph(cpal, 1, color.RenderOptions{Canvas: &canvas, OutlineLoader: loader}); !errors.Is(err, color.ErrNilRasterizer) {
		t.Fatalf("expected ErrNilRasterizer, got %v", err)
	}
}

type bytesStream []byte

func (b bytesStream) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || int(off) >= len(b) {
		return 0, nil
	}
	return copy(p, b[off:]), nil
}

func (b bytesStream) Size() int64 { return int64(len(b)) }

func buildBinaryCOLRV1WithAffineTransform(glyphID uint16, xx, yx, xy, yy, dx, dy float64) []byte {
	var b bytes.Buffer
	wu16 := func(v uint16) { _ = binary.Write(&b, binary.BigEndian, v) }
	wu32 := func(v uint32) { _ = binary.Write(&b, binary.BigEndian, v) }
	wFixed := func(v float64) { _ = binary.Write(&b, binary.BigEndian, int32(math.Round(v*65536.0))) }
	wOff24 := func(v uint32) { b.Write([]byte{byte(v >> 16), byte(v >> 8), byte(v)}) }

	// COLR v1 header (34 bytes)
	wu16(1)
	wu16(0)
	wu32(0)
	wu32(0)
	wu16(0)
	wu32(34) // baseGlyphListOffset
	wu32(0)
	wu32(0)
	wu32(0)
	wu32(0)

	// BaseGlyphList (10 bytes): 1 record pointing to PaintTransform at +10
	wu32(1)
	wu16(glyphID)
	wu32(10)

	// PaintTransform (format 12, 7 bytes):
	//   paintOffset = 7 (PaintGlyph at +7, 6 bytes -> ends at 13; PaintSolid at +13, 5 bytes -> ends at 18)
	//   transformOffset = 18 (Affine2x3 at +18, 24 bytes)
	b.WriteByte(12)
	wOff24(7)
	wOff24(18)

	// PaintGlyph (format 10, 6 bytes): paintOffset = 6 -> PaintSolid, glyphID = 1
	b.WriteByte(10)
	wOff24(6)
	wu16(1)

	// PaintSolid (format 2, 5 bytes): paletteIndex = 0, alpha = 1.0
	b.WriteByte(2)
	wu16(0)
	_ = binary.Write(&b, binary.BigEndian, int16(16384))

	// Affine2x3 (24 bytes) in OpenType COLR v1 wire order: xx, yx, xy, yy, dx, dy (all Fixed 16.16)
	wFixed(xx)
	wFixed(yx)
	wFixed(xy)
	wFixed(yy)
	wFixed(dx)
	wFixed(dy)

	return b.Bytes()
}

func TestRenderCOLRv1_PaintTransformWireOrderRotationSkewTranslation(t *testing.T) {
	cpal := makeCPAL([]color.RGBA{{R: 255, G: 0, B: 0, A: 255}})
	// Asymmetric 10x4 rectangle at [0,0]-[10,4] so rotation vs transpose and skew direction are unmistakable.
	loader := mapLoader(map[uint16]api.Outline{
		1: rectOutline(0, 0, 10, 4),
	})
	canvas := color.Rect{MinX: -30, MinY: -30, MaxX: 50, MaxY: 50}
	pxAt := func(img *color.RenderedGlyph, fx, fy int) color.RGBA {
		return img.At(fx-canvas.MinX, canvas.MaxY-1-fy)
	}

	// 1. 90° CCW rotation + translation (dx=20, dy=10):
	//    xx=0, yx=1, xy=-1, yy=0, dx=20, dy=10
	//    Maps (x, y) -> (-y + 20, x + 10)
	//    So [0,10]x[0,4] -> [16,20]x[10,20]!
	//    (With the old XY/YX swap bug, it rotated -90° CW into [20,24]x[0,10],
	//     and with the old Fixed248 DX/DY bug, dx=20*65536 became 5120!)
	rotBytes := buildBinaryCOLRV1WithAffineTransform(10, 0, 1, -1, 0, 20, 10)
	rotCOLR, err := color.ParseCOLR(bytesStream(rotBytes))
	if err != nil {
		t.Fatalf("ParseCOLR rotation failed: %v", err)
	}
	rotImg, err := rotCOLR.RenderGlyph(cpal, 10, color.RenderOptions{
		Canvas:        &canvas,
		OutlineLoader: loader,
		Rasterizer:    raster.NewSmoothRasterizer(),
	})
	if err != nil {
		t.Fatalf("RenderGlyph rotation failed: %v", err)
	}
	// Inside rotated+translated box [16,20]x[10,20]: (18, 15) must be opaque red.
	assertPixelNear(t, "binary PaintTransform 90CCW+translate inside", pxAt(rotImg, 18, 15), color.RGBA{R: 255, G: 0, B: 0, A: 255}, 0)
	// Where the buggy transposed matrix (-90° CW) would have placed it [20,24]x[0,10]: must be empty.
	assertPixelNear(t, "binary PaintTransform transposed spot empty", pxAt(rotImg, 22, 5), color.RGBA{}, 0)

	// 2. Vertical shear (yx = 2.0, xy = 0):
	//    Maps (x, y) -> (x, 2*x + y)
	//    At x=8, y spans [16, 20]. If yx/xy were swapped, x would skew instead and (8, 18) would be empty!
	skewBytes := buildBinaryCOLRV1WithAffineTransform(10, 1, 2, 0, 1, 0, 0)
	skewCOLR, err := color.ParseCOLR(bytesStream(skewBytes))
	if err != nil {
		t.Fatalf("ParseCOLR skew failed: %v", err)
	}
	skewImg, err := skewCOLR.RenderGlyph(cpal, 10, color.RenderOptions{
		Canvas:        &canvas,
		OutlineLoader: loader,
		Rasterizer:    raster.NewSmoothRasterizer(),
	})
	if err != nil {
		t.Fatalf("RenderGlyph skew failed: %v", err)
	}
	assertPixelNear(t, "binary PaintTransform yx vertical shear inside", pxAt(skewImg, 8, 18), color.RGBA{R: 255, G: 0, B: 0, A: 255}, 0)
	assertPixelNear(t, "binary PaintTransform horizontal shear spot empty", pxAt(skewImg, 15, 2), color.RGBA{}, 0)

	// 3. PaintVarTransform delta order: +0=xx, +1=yx, +2=xy, +3=yy, +4=dx, +5=dy (all Fixed 16.16).
	//    Base identity {XX:1, YY:1}, deltas turn it into 90° CCW + translate(20, 10):
	//    dXX = -1.0 (-65536), dYX = +1.0 (+65536), dXY = -1.0 (-65536), dYY = -1.0 (-65536),
	//    dDX = +20.0 (+1310720), dDY = +10.0 (+655360).
	varCOLR := makeVarCOLR([]int32{-65536, 65536, -65536, -65536, 20 * 65536, 10 * 65536})
	varCOLR.BaseGlyphV1Records[10] = color.BaseGlyphV1Record{
		GlyphID: 10,
		Paint: &color.PaintVarTransform{
			Transform:    color.Affine2x3{XX: 1, YY: 1},
			VarIndexBase: 0,
			Paint:        &color.PaintGlyph{GlyphID: 1, Paint: &color.PaintSolid{PaletteIndex: 0, Alpha: 1}},
		},
	}
	varImg, err := varCOLR.RenderGlyph(cpal, 10, color.RenderOptions{
		Canvas:        &canvas,
		VarCoords:     []float32{1},
		OutlineLoader: loader,
		Rasterizer:    raster.NewSmoothRasterizer(),
	})
	if err != nil {
		t.Fatalf("RenderGlyph PaintVarTransform failed: %v", err)
	}
	assertPixelNear(t, "PaintVarTransform 90CCW+translate inside", pxAt(varImg, 18, 15), color.RGBA{R: 255, G: 0, B: 0, A: 255}, 0)
	assertPixelNear(t, "PaintVarTransform transposed spot empty", pxAt(varImg, 22, 5), color.RGBA{}, 0)
}

func TestRenderCOLRv1_UnsupportedCompositeModeRejected(t *testing.T) {
	cpal := makeCPAL([]color.RGBA{
		{R: 255, G: 0, B: 0, A: 255},
		{R: 0, G: 0, B: 255, A: 255},
	})
	canvas := color.Rect{MinX: 0, MinY: 0, MaxX: 8, MaxY: 8}

	for _, badMode := range []uint8{28, 255} {
		colr := &color.COLR{
			Version: 1,
			BaseGlyphV1Records: map[uint16]color.BaseGlyphV1Record{
				1: {
					GlyphID: 1,
					Paint: &color.PaintComposite{
						SourcePaint:   &color.PaintSolid{PaletteIndex: 0, Alpha: 1},
						BackdropPaint: &color.PaintSolid{PaletteIndex: 1, Alpha: 1},
						CompositeMode: badMode,
					},
				},
			},
		}
		if _, err := colr.RenderGlyph(cpal, 1, color.RenderOptions{Canvas: &canvas}); !errors.Is(err, color.ErrUnsupportedCompositeMode) {
			t.Fatalf("mode %d with Canvas: expected ErrUnsupportedCompositeMode, got %v", badMode, err)
		}
		if _, err := colr.RenderGlyph(cpal, 1, color.RenderOptions{}); !errors.Is(err, color.ErrUnsupportedCompositeMode) {
			t.Fatalf("mode %d auto-bounds: expected ErrUnsupportedCompositeMode, got %v", badMode, err)
		}
	}
}

func TestRenderCOLRv1_PaintCompositeSurfaceMemoryBudgetAndTightRegion(t *testing.T) {
	cpal := makeCPAL([]color.RGBA{
		{R: 255, G: 0, B: 0, A: 255},
		{R: 0, G: 0, B: 255, A: 128},
	})

	// 1. Deep PaintComposite stack on a 1024x1024 canvas (16 MiB per temp surface):
	//    Each nested PaintComposite holds a live 16 MiB backdrop while recursing into BackdropPaint.
	//    At depth 5, active temporary surfaces would reach 80 MiB > default 64 MiB budget,
	//    so rendering MUST fail fast with ErrSurfaceMemoryBudgetExceeded before OOM!
	var deepComp color.Paint = &color.PaintSolid{PaletteIndex: 0, Alpha: 1}
	for i := 0; i < 8; i++ {
		deepComp = &color.PaintComposite{
			BackdropPaint: deepComp,
			SourcePaint:   &color.PaintSolid{PaletteIndex: 1, Alpha: 1},
			CompositeMode: color.CompositeSrcOver,
		}
	}
	deepCOLR := &color.COLR{
		Version: 1,
		BaseGlyphV1Records: map[uint16]color.BaseGlyphV1Record{
			1: {GlyphID: 1, Paint: deepComp},
		},
	}
	largeCanvas := color.Rect{MinX: 0, MinY: 0, MaxX: 1024, MaxY: 1024}
	if _, err := deepCOLR.RenderGlyph(cpal, 1, color.RenderOptions{Canvas: &largeCanvas}); !errors.Is(err, color.ErrSurfaceMemoryBudgetExceeded) {
		t.Fatalf("expected ErrSurfaceMemoryBudgetExceeded for deep 1024x1024 PaintComposite stack, got %v", err)
	}

	// 2. Sequential (non-nested) PaintComposite layers must release active bytes on completion:
	//    10 layers on 256x256 (1 MiB per surface -> 2 MiB peak per layer, 20 MiB cumulative).
	//    With a 3 MiB budget, sequential layers MUST succeed!
	layers := make([]color.Paint, 10)
	for i := range layers {
		layers[i] = &color.PaintComposite{
			BackdropPaint: &color.PaintSolid{PaletteIndex: 0, Alpha: 1},
			SourcePaint:   &color.PaintSolid{PaletteIndex: 1, Alpha: 1},
			CompositeMode: color.CompositeSrcOver,
		}
	}
	seqCOLR := &color.COLR{
		Version:   1,
		LayerList: layers,
		BaseGlyphV1Records: map[uint16]color.BaseGlyphV1Record{
			1: {GlyphID: 1, Paint: &color.PaintColrLayers{FirstLayerIndex: 0, NumLayers: 10}},
		},
	}
	medCanvas := color.Rect{MinX: 0, MinY: 0, MaxX: 256, MaxY: 256}
	if _, err := seqCOLR.RenderGlyph(cpal, 1, color.RenderOptions{
		Canvas:                &medCanvas,
		MaxSurfaceMemoryBytes: 3 << 20,
	}); err != nil {
		t.Fatalf("sequential PaintComposite layers should release surface budget, got error: %v", err)
	}

	// 3. Tight-region allocation: a 16x16 PaintGlyph wrapping an 8-deep PaintComposite
	//    inside a 1024x1024 canvas MUST succeed under a 21 MiB budget (root dst 16 MiB +
	//    output RGBA 4 MiB + tiny 16x16 glyph mask and composite temp surfaces ~32 KiB;
	//    an untight composite surface would require >= 32 MiB and fail).
	loader := mapLoader(map[uint16]api.Outline{
		1: rectOutline(500, 500, 516, 516),
	})
	tightCOLR := &color.COLR{
		Version: 1,
		BaseGlyphV1Records: map[uint16]color.BaseGlyphV1Record{
			1: {
				GlyphID: 1,
				Paint: &color.PaintGlyph{
					GlyphID: 1,
					Paint:   deepComp,
				},
			},
		},
	}
	tightImg, err := tightCOLR.RenderGlyph(cpal, 1, color.RenderOptions{
		Canvas:                &largeCanvas,
		OutlineLoader:         loader,
		Rasterizer:            raster.NewSmoothRasterizer(),
		MaxSurfaceMemoryBytes: 21 << 20,
	})
	if err != nil {
		t.Fatalf("tight-region PaintGlyph+PaintComposite failed under 21 MiB budget: %v", err)
	}
	// Y-up (508, 508) -> top-down (508, 1024-1-508) = (508, 515) must be painted; (10, 10) empty.
	if p := tightImg.At(508, 515); p.A != 255 {
		t.Fatalf("expected opaque pixel inside 16x16 tight region, got %+v", p)
	}
	assertPixelNear(t, "outside tight region empty", tightImg.At(10, 10), color.RGBA{}, 0)
}

type outline266MapLoader map[uint16]api.Outline

func (m outline266MapLoader) LoadGlyphOutline(gid uint16) (api.Outline, error) {
	return m[gid], nil
}

func (m outline266MapLoader) LoadGlyphOutline26Dot6(gid uint16) (api.Outline, error) {
	return m[gid], nil
}

func TestRenderCOLRv1_Outline26Dot6LoaderPreservesSubFUnitPrecision(t *testing.T) {
	cpal := makeCPAL([]color.RGBA{{R: 0, G: 255, B: 0, A: 255}})
	// Rectangle [0.25, 0.25] - [0.75, 0.75] in FUnits = [16, 16] - [48, 48] in 26.6 FUnits.
	// Scaled by 40 px/FUnit, it covers [10, 10] - [30, 30] pixels!
	// Integer FUnit rounding would collapse [0.25, 0.75] into [0, 1] -> [0, 40] pixels!
	loader := outline266MapLoader{
		1: rectOutline(16, 16, 48, 48),
	}
	colr := &color.COLR{
		Version: 1,
		BaseGlyphV1Records: map[uint16]color.BaseGlyphV1Record{
			1: {
				GlyphID: 1,
				Paint:   &color.PaintGlyph{GlyphID: 1, Paint: &color.PaintSolid{PaletteIndex: 0, Alpha: 1}},
			},
		},
	}
	canvas := color.Rect{MinX: 0, MinY: 0, MaxX: 40, MaxY: 40}
	img, err := colr.RenderGlyph(cpal, 1, color.RenderOptions{
		ScaleX:        40,
		ScaleY:        40,
		Canvas:        &canvas,
		OutlineLoader: loader,
		Rasterizer:    raster.NewSmoothRasterizer(),
	})
	if err != nil {
		t.Fatalf("RenderGlyph with Outline26Dot6Loader failed: %v", err)
	}
	assertPixelNear(t, "sub-funit inside [10,30)", img.At(20, 20), color.RGBA{R: 0, G: 255, B: 0, A: 255}, 0)
	assertPixelNear(t, "sub-funit outside left x=5", img.At(5, 20), color.RGBA{}, 0)
	assertPixelNear(t, "sub-funit outside right x=35", img.At(35, 20), color.RGBA{}, 0)
}
