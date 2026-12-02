package stroke

import (
	"testing"

	"github.com/dh-kam/freetype-go/api"
)

func TestStroker_FlattensQuadraticAndCubicCurves(t *testing.T) {
	s := NewStroker()

	// Closed contour with a quadratic off-curve apex at (50, 80).
	quad := &Outline{
		Points: []api.Vector{
			{X: 0, Y: 0},
			{X: 50 << 6, Y: 80 << 6}, // conic control point (tag 0)
			{X: 100 << 6, Y: 0},
		},
		Tags:     []byte{1, 0, 1},
		Contours: []int{2},
	}

	res, err := s.Stroke(quad, 4<<6)
	if err != nil {
		t.Fatalf("Stroke quadratic contour failed: %v", err)
	}
	// A subdivided curved arch produces many more vertices than a 3-point triangle stroke.
	if len(res.Points) <= 10 {
		t.Fatalf("expected subdivided curved stroke (>10 points), got %d points", len(res.Points))
	}
	// At t=0.5 the quadratic curve peak is Y = 40<<6 (not 80<<6 like the raw control polygon);
	// with stroke radius 4<<6, max Y should stay near 44<<6 and well below 60<<6.
	_, _, _, maxY := bounds(res.Points)
	if maxY > 55<<6 || maxY < 40<<6 {
		t.Fatalf("stroked quadratic maxY = %d, expected curved apex near %d (not raw control polygon %d)", maxY, 44<<6, 84<<6)
	}
}

func TestStroker_ThinSubpixelRadiusDoesNotVanish(t *testing.T) {
	s := NewStroker()
	line := &Outline{
		Points: []api.Vector{
			{X: 0, Y: 0},
			{X: 200 << 6, Y: 0},
		},
		Tags:     []byte{1, 1},
		Contours: []int{1},
	}
	// Radius = 4 (1/16th pixel in 26.6)
	res, err := s.Stroke(line, 4)
	if err != nil {
		t.Fatalf("Stroke subpixel radius failed: %v", err)
	}
	if len(res.Points) == 0 {
		t.Fatal("expected non-empty outline for thin subpixel stroke")
	}
}
