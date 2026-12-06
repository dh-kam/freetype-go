package raster

import (
	"bytes"
	"math"
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

type emboldenFloatOutline struct {
	*core.Outline
	fpts [][2]float32
}

func (o *emboldenFloatOutline) GetFloatPoints() [][2]float32 {
	return o.fpts
}

func TestEmboldenOutlineXY_ExpandsCWAndCCWOuterAndShrinksHoles(t *testing.T) {
	// Outer 20x20px square at [10..30] with inner 8x8px hole at [16..24].
	// Strength (128, 64) in 26.6 -> +1.0px (64) per horizontal side, +0.5px (32) per vertical side.
	cwOuterCCWHole := &core.Outline{
		Points: []api.Vector{
			// CW outer (Y-up)
			{X: 10 << 6, Y: 10 << 6},
			{X: 10 << 6, Y: 30 << 6},
			{X: 30 << 6, Y: 30 << 6},
			{X: 30 << 6, Y: 10 << 6},
			// CCW hole (Y-up)
			{X: 16 << 6, Y: 16 << 6},
			{X: 24 << 6, Y: 16 << 6},
			{X: 24 << 6, Y: 24 << 6},
			{X: 16 << 6, Y: 24 << 6},
		},
		Tags:     []byte{1, 1, 1, 1, 1, 1, 1, 1},
		Contours: []int{3, 7},
	}

	ccwOuterCWHole := &core.Outline{
		Points: []api.Vector{
			// CCW outer (Y-up, CFF style)
			{X: 10 << 6, Y: 10 << 6},
			{X: 30 << 6, Y: 10 << 6},
			{X: 30 << 6, Y: 30 << 6},
			{X: 10 << 6, Y: 30 << 6},
			// CW hole (Y-up)
			{X: 16 << 6, Y: 16 << 6},
			{X: 16 << 6, Y: 24 << 6},
			{X: 24 << 6, Y: 24 << 6},
			{X: 24 << 6, Y: 16 << 6},
		},
		Tags:     []byte{1, 1, 1, 1, 1, 1, 1, 1},
		Contours: []int{3, 7},
	}

	for _, tc := range []struct {
		name string
		in   *core.Outline
	}{
		{"TrueType_CW_outer_CCW_hole", cwOuterCCWHole},
		{"CFF_CCW_outer_CW_hole", ccwOuterCWHole},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := EmboldenOutlineXY(tc.in, len(tc.in.Points), 128, 64)
			if out == nil || len(out.Points) != 8 {
				t.Fatalf("unexpected emboldened outline: %#v", out)
			}
			// Check outer bounding box expanded from [640..1920] to [576..1984] in X, [608..1952] in Y.
			outerMinX, outerMaxX := out.Points[0].X, out.Points[0].X
			outerMinY, outerMaxY := out.Points[0].Y, out.Points[0].Y
			for i := 1; i < 4; i++ {
				if out.Points[i].X < outerMinX {
					outerMinX = out.Points[i].X
				}
				if out.Points[i].X > outerMaxX {
					outerMaxX = out.Points[i].X
				}
				if out.Points[i].Y < outerMinY {
					outerMinY = out.Points[i].Y
				}
				if out.Points[i].Y > outerMaxY {
					outerMaxY = out.Points[i].Y
				}
			}
			if outerMinX != 9<<6 || outerMaxX != 31<<6 || outerMinY != (10<<6)-32 || outerMaxY != (30<<6)+32 {
				t.Fatalf("outer bbox = [%d..%d] x [%d..%d], want [%d..%d] x [%d..%d]",
					outerMinX, outerMaxX, outerMinY, outerMaxY, 9<<6, 31<<6, (10<<6)-32, (30<<6)+32)
			}

			// Check inner hole shrunk from [16..24] to [17..23] in X and [16.5..23.5] in Y.
			holeMinX, holeMaxX := out.Points[4].X, out.Points[4].X
			holeMinY, holeMaxY := out.Points[4].Y, out.Points[4].Y
			for i := 5; i < 8; i++ {
				if out.Points[i].X < holeMinX {
					holeMinX = out.Points[i].X
				}
				if out.Points[i].X > holeMaxX {
					holeMaxX = out.Points[i].X
				}
				if out.Points[i].Y < holeMinY {
					holeMinY = out.Points[i].Y
				}
				if out.Points[i].Y > holeMaxY {
					holeMaxY = out.Points[i].Y
				}
			}
			if holeMinX != 17<<6 || holeMaxX != 23<<6 || holeMinY != (16<<6)+32 || holeMaxY != (24<<6)-32 {
				t.Fatalf("hole bbox = [%d..%d] x [%d..%d], want [%d..%d] x [%d..%d]",
					holeMinX, holeMaxX, holeMinY, holeMaxY, 17<<6, 23<<6, (16<<6)+32, (24<<6)-32)
			}
		})
	}
}

func TestEmboldenOutlineXY_MiterClampAndEdgeCases(t *testing.T) {
	// Very acute apex (narrow spike) must remain bounded by miter limit.
	acute := &core.Outline{
		Points: []api.Vector{
			{X: 0, Y: 0},
			{X: 1 << 6, Y: 20 << 6},
			{X: 2 << 6, Y: 0},
		},
		Tags:     []byte{1, 1, 1},
		Contours: []int{2},
	}
	out := EmboldenOutlineXY(acute, 3, 64, 64)
	dyApex := math.Abs(float64(out.Points[1].Y - acute.Points[1].Y))
	if dyApex > 64.5 { // halfStrength=32 * miterLimit=2.0 = 64
		t.Fatalf("acute apex miter spike exceeded clamp: dy=%v", dyApex)
	}

	// Degenerate/zero-area and empty outlines must not panic.
	flat := &core.Outline{
		Points:   []api.Vector{{X: 0, Y: 0}, {X: 100, Y: 0}, {X: 200, Y: 0}},
		Tags:     []byte{1, 1, 1},
		Contours: []int{2},
	}
	if got := EmboldenOutlineXY(flat, 3, 32, 32); got == nil || len(got.Points) != 3 {
		t.Fatalf("flat outline embolden returned unexpected result: %#v", got)
	}
	if got := EmboldenOutlineXY(nil, 0, 32, 32); got != nil {
		t.Fatalf("expected nil for nil outline, got %#v", got)
	}

	// Clamping invalid/NaN/Inf/negative strengths on Canvas2DRenderer.
	r := NewCanvas2DRenderer()
	r.SetStemDarkening(math.NaN(), math.Inf(1))
	x, y := r.StemDarkening()
	if x != 0 || y != 0 {
		t.Fatalf("NaN/Inf stem darkening = (%v, %v), want (0, 0)", x, y)
	}
	r.SetStemDarkening(-1.0, 5.0)
	x, y = r.StemDarkening()
	if x != 0 || y != maxStemDarkenPx {
		t.Fatalf("clamped stem darkening = (%v, %v), want (0, %v)", x, y, maxStemDarkenPx)
	}
}

func TestCanvas2DRenderer_StemDarkeningIncreasesCoverageAndZeroIsBitExact(t *testing.T) {
	// Vertical stem bar [4..6] x [2..18] in pixels (2px wide, 16px tall).
	outline26 := &core.Outline{
		Points: []api.Vector{
			{X: 4 << 6, Y: 2 << 6},
			{X: 4 << 6, Y: 18 << 6},
			{X: 6 << 6, Y: 18 << 6},
			{X: 6 << 6, Y: 2 << 6},
		},
		Tags:     []byte{1, 1, 1, 1},
		Contours: []int{3},
	}
	floatOut := &emboldenFloatOutline{
		Outline: outline26,
		fpts: [][2]float32{
			{4.2, 2.0},
			{4.2, 18.0},
			{6.2, 18.0},
			{6.2, 2.0},
		},
	}

	req := api.RenderRequest{
		LoadFlags:  api.LoadRender,
		Mode:       api.RenderModeNormal,
		PointCount: 4,
		PPEM:       24,
	}

	sumAlpha := func(b api.Bitmap) int {
		total := 0
		for _, v := range b.GetBuffer() {
			total += int(v)
		}
		return total
	}

	base := NewCanvas2DRenderer()
	zeroExplicit := NewCanvas2DRenderer()
	zeroExplicit.SetStemDarkening(0, 0)
	darkened := NewCanvas2DRenderer()
	darkened.SetStemDarkening(0.30, 0.15)

	for _, tc := range []struct {
		name string
		out  api.Outline
	}{
		{"F26Dot6Outline", outline26},
		{"FloatOutlineProvider", floatOut},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bBase, err := base.RenderOutline(tc.out, req)
			if err != nil || bBase == nil {
				t.Fatalf("base RenderOutline failed: %v", err)
			}
			bZero, err := zeroExplicit.RenderOutline(tc.out, req)
			if err != nil || bZero == nil {
				t.Fatalf("zeroExplicit RenderOutline failed: %v", err)
			}
			if !bytes.Equal(bBase.GetBuffer(), bZero.GetBuffer()) {
				t.Fatal("SetStemDarkening(0, 0) diverged from default Canvas2DRenderer")
			}

			bDark, err := darkened.RenderOutline(tc.out, req)
			if err != nil || bDark == nil {
				t.Fatalf("darkened RenderOutline failed: %v", err)
			}
			sBase := sumAlpha(bBase)
			sDark := sumAlpha(bDark)
			if sDark <= sBase {
				t.Fatalf("expected stem darkening to increase total ink coverage: base=%d, darkened=%d", sBase, sDark)
			}
		})
	}
}
