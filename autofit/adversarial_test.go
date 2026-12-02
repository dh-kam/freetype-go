package autofit

import (
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

func TestAutoHinter_IgnoresOffCurveStemAndInterpolatesUntouchedPoints(t *testing.T) {
	h := NewAutoHinter(nil)

	// Contour with two on-curve horizontal edges at Y=10 (snaps to 0) and Y=138 (snaps to 128),
	// connected by off-curve quadratic control points at Y=74 (midpoint between 10 and 138).
	outline := &core.Outline{
		Points: []api.Vector{
			{X: 10, Y: 10},
			{X: 138, Y: 10},
			{X: 150, Y: 74}, // off-curve control point (tag 0)
			{X: 138, Y: 138},
			{X: 10, Y: 138},
			{X: -2, Y: 74}, // off-curve control point (tag 0)
		},
		Tags:     []byte{1, 1, 0, 1, 1, 0},
		Contours: []int{5},
	}

	if err := h.Hint(outline, 12); err != nil {
		t.Fatalf("Hint failed: %v", err)
	}

	// Bottom edge snapped to 0, top edge snapped to 128 -> midpoint off-curve control points
	// should smoothly interpolate to Y=64 instead of staying unshifted at Y=74.
	if outline.Points[0].Y != 0 || outline.Points[3].Y != 128 {
		t.Fatalf("snapped horizontal stems = (%d, %d), want (0, 128)", outline.Points[0].Y, outline.Points[3].Y)
	}
	if outline.Points[2].Y != 64 || outline.Points[5].Y != 64 {
		t.Fatalf("off-curve control Y = (%d, %d), want interpolated (64, 64)", outline.Points[2].Y, outline.Points[5].Y)
	}
}
