package autofit

import (
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

func TestLightHinterPreservesXAndSnapsHorizontalStems(t *testing.T) {
	// Horizontal bar outline with fractional Y bounds: bottom=-2.42px (-155), top=0.00px (0)
	// and second top bar: bottom=21.86px (1399), top=24.28px (1554), mimicking FontAwesome envelope.
	outline := &core.Outline{
		Points: []api.Vector{
			// Outer CCW rectangle: [-2.42, 24.28]
			{X: 0, Y: -155},
			{X: 1800, Y: -155},
			{X: 1800, Y: 1554},
			{X: 0, Y: 1554},
			// Inner CW cutout: [0.00, 21.86]
			{X: 155, Y: 0},
			{X: 155, Y: 1399},
			{X: 1645, Y: 1399},
			{X: 1645, Y: 0},
		},
		Tags:     []byte{1, 1, 1, 1, 1, 1, 1, 1},
		Contours: []int{3, 7},
	}

	origX := make([]int32, len(outline.Points))
	for i, p := range outline.Points {
		origX[i] = p.X
	}

	h := NewLightHinter()
	if err := h.HintWithStdHW(outline, 34, 155); err != nil {
		t.Fatalf("HintWithStdHW failed: %v", err)
	}

	// X coordinates must be 100% untouched (Y-axis only light hinting).
	for i, p := range outline.Points {
		if p.X != origX[i] {
			t.Fatalf("point %d X modified: got %d, want %d", i, p.X, origX[i])
		}
	}

	// Primary anchor edges snap cleanly to the integer 26.6 pixel grid:
	// bottom bar anchors on baseline 0 -> [-155, 0];
	// top bar anchors on inner edge 1399 (err 9) -> [1408, 1563].
	if outline.Points[4].Y != 0 {
		t.Fatalf("bottom inner edge Y = %d, want 0 (baseline)", outline.Points[4].Y)
	}
	if outline.Points[5].Y != 1408 {
		t.Fatalf("top inner edge Y = %d, want 1408 (22px)", outline.Points[5].Y)
	}

	// FT_LOAD_TARGET_LIGHT preserves true unrounded stem weight (155 units = 2.42px)
	// rather than thinning horizontal bars down to 2.00px.
	bottomThickness := outline.Points[4].Y - outline.Points[0].Y
	topThickness := outline.Points[2].Y - outline.Points[5].Y
	if bottomThickness != 155 {
		t.Fatalf("bottom bar thickness = %d, want 155 (preserved weight)", bottomThickness)
	}
	if topThickness != 155 {
		t.Fatalf("top bar thickness = %d, want 155 (preserved weight)", topThickness)
	}
}

func TestLightHinterSnapsSymmetricCurveExtremaAndInterpolatesPeak(t *testing.T) {
	// Simplified star-like contour: two symmetric rounded bottom tips at Y=-101 (-1.58px)
	// and a single narrow pointed top tip at Y=1826 (28.53px).
	outline := &core.Outline{
		Points: []api.Vector{
			{X: 1010, Y: 1826}, // top sharp tip (single extremum)
			{X: 950, Y: 1770},  // diagonal left shoulder
			{X: 480, Y: -60},   // approaching bottom-left tip
			{X: 450, Y: -101},  // off-curve handle
			{X: 416, Y: -101},  // on-curve bottom-left tip (extremum 1)
			{X: 382, Y: -101},  // off-curve handle
			{X: 1010, Y: 200},  // inner notch
			{X: 1570, Y: -101}, // off-curve handle
			{X: 1604, Y: -101}, // on-curve bottom-right tip (extremum 2)
			{X: 1638, Y: -101}, // off-curve handle
			{X: 1070, Y: 1770}, // diagonal right shoulder
		},
		Tags:     []byte{1, 1, 1, 2, 1, 2, 1, 2, 1, 2, 1},
		Contours: []int{10},
	}

	h := NewLightHinter()
	if err := h.Hint(outline, 34); err != nil {
		t.Fatalf("Hint failed: %v", err)
	}

	// Symmetric bottom tips (-101 = -1.58px) should snap to -128 (-2.00px).
	if outline.Points[4].Y != -128 || outline.Points[8].Y != -128 {
		t.Fatalf("bottom tips = (%d, %d), want (-128, -128)", outline.Points[4].Y, outline.Points[8].Y)
	}
	// Narrow pointed top tip should be shifted down cleanly by -27 units (1826 -> 1799), not snapped up to 1856.
	if outline.Points[0].Y >= 1826 {
		t.Fatalf("top tip shifted up unexpectedly: got %d, want < 1826", outline.Points[0].Y)
	}
}

func TestLightHinterHandlesNilAndTinySizesSafely(t *testing.T) {
	h := NewLightHinter()
	if err := h.Hint(nil, 34); err != nil {
		t.Fatalf("nil outline returned error: %v", err)
	}
	empty := &core.Outline{}
	if err := h.Hint(empty, 34); err != nil {
		t.Fatalf("empty outline returned error: %v", err)
	}
	small := &core.Outline{
		Points:   []api.Vector{{X: 10, Y: 33}, {X: 100, Y: 33}, {X: 100, Y: 100}},
		Tags:     []byte{1, 1, 1},
		Contours: []int{2},
	}
	if err := h.Hint(small, 4); err != nil {
		t.Fatalf("small PPEM returned error: %v", err)
	}
	if small.Points[0].Y != 33 {
		t.Fatalf("small PPEM (<6) should skip hinting, got Y=%d", small.Points[0].Y)
	}
}
