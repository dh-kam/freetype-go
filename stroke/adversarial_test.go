package stroke

import (
	"errors"
	"math"
	"sync"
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

func TestStroker_NegativeContoursExtremeCoordsAndClipBounds(t *testing.T) {
	s := NewStroker()

	// 1. M-10: Negative and MaxInt contour ends must not produce negative startIdx / panic.
	bad := &Outline{
		Points: []api.Vector{
			{X: 0, Y: 0},
			{X: 100 << 6, Y: 0},
			{X: 50 << 6, Y: 100 << 6},
		},
		Tags:     []byte{1, 1, 1},
		Contours: []int{-10, math.MaxInt, 2},
	}
	res, err := s.Stroke(bad, 4<<6)
	if err != nil {
		t.Fatalf("Stroke malformed contours failed: %v", err)
	}
	if len(res.Points) == 0 {
		t.Fatal("expected valid contour after malformed contour entries to still render")
	}

	// Direct clipOutline with malformed contour indices must not panic.
	_ = clipOutline(bad, 4<<6)

	// 2. L-07: Extreme int32 coordinates must not overflow midpoint/cross-product arithmetic.
	extreme := &Outline{
		Points: []api.Vector{
			{X: math.MinInt32 / 2, Y: math.MinInt32 / 2},
			{X: math.MaxInt32 / 2, Y: math.MinInt32 / 2},
			{X: math.MaxInt32 / 2, Y: math.MaxInt32 / 2},
			{X: math.MinInt32 / 2, Y: math.MaxInt32 / 2},
		},
		Tags:     []byte{1, 1, 1, 1},
		Contours: []int{3},
	}
	if _, err := s.Stroke(extreme, 64); err != nil {
		t.Fatalf("Stroke extreme int32 coords failed: %v", err)
	}

	// 3. H-13: High-edge outline exceeding maxStrokeClipEdges falls back cleanly without O(E^3) hang.
	const highEdges = maxStrokeClipEdges + 500
	highPts := make([]api.Vector, highEdges)
	highTags := make([]byte, highEdges)
	for i := 0; i < highEdges; i++ {
		angle := 2 * math.Pi * float64(i) / float64(highEdges)
		highPts[i] = api.Vector{
			X: int32(math.Round(math.Cos(angle) * 10000)),
			Y: int32(math.Round(math.Sin(angle) * 10000)),
		}
		highTags[i] = 1
	}
	highOutline := &Outline{Points: highPts, Tags: highTags, Contours: []int{highEdges - 1}}
	highRes, err := s.Stroke(highOutline, 4<<6)
	if err != nil || len(highRes.Points) == 0 {
		t.Fatalf("Stroke high-edge outline failed: err=%v pts=%d", err, len(highRes.Points))
	}

	// 4. H-13: Dense crossing grid (< maxStrokeClipEdges edges, > maxStrokeClipIntersections crossings)
	//    must hit intersection cap and return cleanly without OOM/hang.
	var gridPts []api.Vector
	var gridTags []byte
	var gridContours []int
	// 150 thin horizontal rectangles crossing 150 thin vertical rectangles -> 1200 edges, > 20,000 crossings.
	for i := 0; i < 150; i++ {
		y := int32(i * 64)
		base := len(gridPts)
		gridPts = append(gridPts,
			api.Vector{X: 0, Y: y},
			api.Vector{X: 150 * 64, Y: y},
			api.Vector{X: 150 * 64, Y: y + 16},
			api.Vector{X: 0, Y: y + 16},
		)
		gridTags = append(gridTags, 1, 1, 1, 1)
		gridContours = append(gridContours, base+3)
	}
	for i := 0; i < 150; i++ {
		x := int32(i * 64)
		base := len(gridPts)
		gridPts = append(gridPts,
			api.Vector{X: x, Y: 0},
			api.Vector{X: x + 16, Y: 0},
			api.Vector{X: x + 16, Y: 150 * 64},
			api.Vector{X: x, Y: 150 * 64},
		)
		gridTags = append(gridTags, 1, 1, 1, 1)
		gridContours = append(gridContours, base+3)
	}
	grid := &Outline{Points: gridPts, Tags: gridTags, Contours: gridContours}
	clipped := clipOutline(grid, 64)
	if clipped != grid {
		t.Fatal("expected clipOutline to fall back to input outline when intersection cap is exceeded")
	}

	// 5. H-13: Map-based contour chaining handles 600-edge closed polygon cleanly in O(S).
	const polyN = 300
	polyPts := make([]api.Vector, polyN)
	polyTags := make([]byte, polyN)
	for i := 0; i < polyN; i++ {
		angle := 2 * math.Pi * float64(i) / float64(polyN)
		polyPts[i] = api.Vector{
			X: int32(math.Round(math.Cos(angle) * 5000)),
			Y: int32(math.Round(math.Sin(angle) * 5000)),
		}
		polyTags[i] = 1
	}
	polyRes, err := s.Stroke(&Outline{Points: polyPts, Tags: polyTags, Contours: []int{polyN - 1}}, 4<<6)
	if err != nil {
		t.Fatalf("Stroke 300-edge circle failed: %v", err)
	}
	if len(polyRes.Contours) == 0 || len(polyRes.Points) < polyN {
		t.Fatalf("expected chained closed contours for 300-edge circle, got contours=%d pts=%d", len(polyRes.Contours), len(polyRes.Points))
	}
}

func TestStroker_HardeningNilRaceRadiusClampingBackwardsContoursAndOutputCap(t *testing.T) {
	// 1. Nil receiver guards must not panic.
	var nilStroker *Stroker
	nilStroker.SetRadius(64)
	nilStroker.SetCaps(LineCapRound)
	nilStroker.SetJoins(LineJoinRound)
	if out, err := nilStroker.Stroke(horizontalLine(), 64); err != nil || out == nil || len(out.Points) != 0 {
		t.Fatalf("nil Stroker.Stroke = (%v, %v), want empty outline & nil err", out, err)
	}
	var nilOutline *Outline
	nilOutline.Scale(1<<16, 1<<16)
	nilOutline.Translate(10, 10)
	nilOutline.Transform(&api.Matrix{XX: 1 << 16, YY: 1 << 16})

	// 2. Negative radius rejected; excessive radius clamped without int32 overflow.
	s := NewStroker()
	if _, err := s.Stroke(horizontalLine(), -10); !errors.Is(err, ErrInvalidRadius) {
		t.Fatalf("Stroke(negative radius) err = %v, want ErrInvalidRadius", err)
	}
	s.SetRadius(math.MaxInt32)
	s.SetCaps(LineCapRound)
	s.SetJoins(LineJoinRound)
	extreme := &Outline{
		Points: []api.Vector{
			{X: math.MaxInt32 - 10, Y: math.MaxInt32 - 10},
			{X: math.MaxInt32 - 10, Y: math.MaxInt32 - 1000},
			{X: math.MaxInt32 - 1000, Y: math.MaxInt32 - 1000},
		},
		Tags:     []byte{1, 1, 1},
		Contours: []int{2},
	}
	if _, err := s.Stroke(extreme, math.MaxInt32); err != nil {
		t.Fatalf("Stroke with huge radius failed: %v", err)
	}

	// Outline Scale/Translate/Transform saturate cleanly instead of wrapping int32.
	sat := &Outline{Points: []api.Vector{{X: math.MaxInt32 - 10, Y: math.MinInt32 + 10}}}
	sat.Translate(1000, -1000)
	if sat.Points[0].X != math.MaxInt32 || sat.Points[0].Y != math.MinInt32 {
		t.Fatalf("Translate wrapped: %+v", sat.Points[0])
	}
	sat.Scale(4<<16, 4<<16)
	if sat.Points[0].X != math.MaxInt32 || sat.Points[0].Y != math.MinInt32 {
		t.Fatalf("Scale wrapped: %+v", sat.Points[0])
	}
	sat.Transform(&api.Matrix{XX: 4 << 16, YY: 4 << 16})
	if sat.Points[0].X != math.MaxInt32 || sat.Points[0].Y != math.MinInt32 {
		t.Fatalf("Transform wrapped: %+v", sat.Points[0])
	}

	// 3. Concurrent Stroke calls with different explicit radii must not race or mutate s.radius.
	shared := NewStroker()
	shared.SetRadius(64)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		rad := int32((g + 1) * 64)
		go func(r int32) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				res, err := shared.Stroke(horizontalLine(), r)
				if err != nil {
					t.Errorf("concurrent Stroke(%d) failed: %v", r, err)
					return
				}
				_, _, minY, maxY := bounds(res.Points)
				if minY != -r || maxY != r {
					t.Errorf("concurrent Stroke(%d) y bounds = [%d,%d], want [%d,%d]", r, minY, maxY, -r, r)
					return
				}
			}
		}(rad)
	}
	wg.Wait()
	if shared.radius != 64 {
		t.Fatalf("Stroke mutated s.radius to %d, want 64", shared.radius)
	}

	// 4. Backwards contour amplification [0, N-1, 0, N-1, ...] does not re-process contours.
	const n = 500
	pts := make([]api.Vector, n)
	tags := make([]byte, n)
	for i := 0; i < n; i++ {
		pts[i] = api.Vector{X: int32(i * 64), Y: int32((i % 2) * 64)}
		tags[i] = 1
	}
	backContours := make([]int, 0, 2000)
	for i := 0; i < 1000; i++ {
		backContours = append(backContours, 0, n-1)
	}
	backRes, err := shared.Stroke(&Outline{Points: pts, Tags: tags, Contours: backContours}, 64)
	if err != nil {
		t.Fatalf("Stroke backwards contours failed: %v", err)
	}
	// Single contour [1..n-1] produces ~5*n vertices; with backwards-reset amplification
	// (1000 repeats) it would have blown past maxStrokeOutputPoints (~5,000,000 vertices).
	if len(backRes.Contours) > 2 || len(backRes.Points) > n*6 {
		t.Fatalf("backwards contour amplification occurred: contours=%d points=%d", len(backRes.Contours), len(backRes.Points))
	}

	// 5. Huge outline exceeding maxStrokeOutputPoints returns ErrStrokeOutputLimit cleanly.
	const hugeN = maxStrokeOutputPoints + 10
	hugePts := make([]api.Vector, hugeN)
	hugeTags := make([]byte, hugeN)
	for i := 0; i < hugeN; i++ {
		hugePts[i] = api.Vector{X: int32(i * 64), Y: int32((i % 2) * 64)}
		hugeTags[i] = 1
	}
	if _, err := shared.Stroke(&Outline{Points: hugePts, Tags: hugeTags, Contours: []int{hugeN - 1}}, 64); !errors.Is(err, ErrStrokeOutputLimit) {
		t.Fatalf("expected ErrStrokeOutputLimit, got %v", err)
	}

	// 6. L-2: Outline.Transform and Scale with MinInt32*MinInt32 + MinInt32*MinInt32
	// must not overflow int64 to negative before clamping.
	minMat := &Outline{Points: []api.Vector{{X: math.MinInt32, Y: math.MinInt32}}}
	minMat.Transform(&api.Matrix{
		XX: math.MinInt32,
		XY: math.MinInt32,
		YX: math.MinInt32,
		YY: math.MinInt32,
	})
	if minMat.Points[0].X != math.MaxInt32 || minMat.Points[0].Y != math.MaxInt32 {
		t.Fatalf("Transform(MinInt32*MinInt32 + MinInt32*MinInt32) overflowed: got %+v, want {%d %d}",
			minMat.Points[0], math.MaxInt32, math.MaxInt32)
	}
	minScale := &Outline{Points: []api.Vector{{X: math.MinInt32, Y: math.MinInt32}}}
	minScale.Scale(math.MinInt32, math.MinInt32)
	if minScale.Points[0].X != math.MaxInt32 || minScale.Points[0].Y != math.MaxInt32 {
		t.Fatalf("Scale(MinInt32, MinInt32) overflowed: got %+v, want {%d %d}",
			minScale.Points[0], math.MaxInt32, math.MaxInt32)
	}
}
