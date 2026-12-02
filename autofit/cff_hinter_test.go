package autofit

import (
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

func TestHintCFFOutline_PreservesXAndSnapsCloserStemEdge(t *testing.T) {
	// Mimics a tall icon stem [-2.43px, +26.71px] = [-155, +1710] in 26.6.
	// Top edge (+26.71px, err 0.29px) is closer to an integer pixel than bottom
	// edge (-2.43px, err 0.43px), so the stem should move up by +0.29px while
	// preserving exact stem height and leaving X untouched.
	outline := &core.Outline{
		Points: []api.Vector{
			{X: 123, Y: -155},
			{X: 987, Y: -155},
			{X: 987, Y: 1710},
			{X: 123, Y: 1710},
		},
		Tags:     []byte{1, 1, 1, 1},
		Contours: []int{3},
	}
	hints := &api.CFFHintData{
		HStems: []api.CFFHStem{
			{Bottom26: -155, Top26: 1710, GhostKind: 0},
		},
		SuppressOvershoot: true,
	}

	if err := HintCFFOutline(outline, hints); err != nil {
		t.Fatalf("HintCFFOutline failed: %v", err)
	}

	// X coordinates must be 100% unchanged.
	if outline.Points[0].X != 123 || outline.Points[1].X != 987 {
		t.Fatalf("X coordinates mutated: got %d, %d", outline.Points[0].X, outline.Points[1].X)
	}
	// Top snaps to 27*64 = 1728 (+18 units).
	if outline.Points[2].Y != 1728 {
		t.Fatalf("expected top edge snapped to 1728, got %d", outline.Points[2].Y)
	}
	// Stem height (1710 - (-155) = 1865) is preserved.
	gotHeight := outline.Points[2].Y - outline.Points[0].Y
	if gotHeight != 1865 {
		t.Fatalf("expected preserved stem height 1865, got %d", gotHeight)
	}
}

func TestHintCFFOutline_BottomGhostCapturesBaselineBlueZone(t *testing.T) {
	// Bottom ghost stem (-21) at -18 FUnits (~ -22 in 26.6) inside baseline
	// BlueValues [-33, 0] should lock to Y=0 and shift outline up by +22.
	outline := &core.Outline{
		Points: []api.Vector{
			{X: 64, Y: -22},
			{X: 640, Y: 1200},
		},
		Tags:     []byte{1, 1},
		Contours: []int{1},
	}
	hints := &api.CFFHintData{
		BlueZones: []api.CFFBlueZone{
			{Flat26: 0, Overshoot26: -33, IsBottom: true},
		},
		HStems: []api.CFFHStem{
			{Bottom26: 4, Top26: -22, GhostKind: -21},
		},
		BlueFuzz26:        2,
		SuppressOvershoot: true,
	}

	if err := HintCFFOutline(outline, hints); err != nil {
		t.Fatalf("HintCFFOutline failed: %v", err)
	}

	if outline.Points[0].Y != 0 {
		t.Fatalf("expected bottom ghost stem locked to baseline 0, got %d", outline.Points[0].Y)
	}
	if outline.Points[1].Y != 1222 {
		t.Fatalf("expected upper point shifted by +22 to 1222, got %d", outline.Points[1].Y)
	}
}

func TestHintCFFOutline_HintMaskSpansApplySelectively(t *testing.T) {
	// Two stems: stem 0 shifts +16 (48->64), stem 1 shifts -16 (144->128).
	// Mask 0 activates stem 0 for points [0..2); Mask 1 activates stem 1 for [2..4).
	outline := &core.Outline{
		Points: []api.Vector{
			{X: 0, Y: 48},
			{X: 100, Y: 112},
			{X: 0, Y: 144},
			{X: 100, Y: 208},
		},
		Tags:     []byte{1, 1, 1, 1},
		Contours: []int{3},
	}
	hints := &api.CFFHintData{
		HStems: []api.CFFHStem{
			{Bottom26: 48, Top26: 112, GhostKind: 0},
			{Bottom26: 144, Top26: 208, GhostKind: 0},
		},
		HintMasks: []api.CFFHintMaskSpan{
			{PointStart: 0, Mask: []byte{0x80}}, // bit 0 only
			{PointStart: 2, Mask: []byte{0x40}}, // bit 1 only
		},
		SuppressOvershoot: true,
	}

	if err := HintCFFOutline(outline, hints); err != nil {
		t.Fatalf("HintCFFOutline failed: %v", err)
	}

	if outline.Points[0].Y != 64 || outline.Points[1].Y != 128 {
		t.Fatalf("span 0 mismatch: got (%d, %d), want (64, 128)", outline.Points[0].Y, outline.Points[1].Y)
	}
	if outline.Points[2].Y != 128 || outline.Points[3].Y != 192 {
		t.Fatalf("span 1 mismatch: got (%d, %d), want (128, 192)", outline.Points[2].Y, outline.Points[3].Y)
	}
}
