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

func TestScaleAndHintCFFOutline_CJKEmBoxVirtualEnvelopeAndWideStemCentering(t *testing.T) {
	// 1. Single-bar CJK '一' (349..431) at 12ppem in LanguageGroup=1 with OS/2
	// em-box [-120..880]: virtual em-box edges (-120 -> -96, 880 -> 736) shift
	// the bar upward so bottom snaps to 320 (5px) and top lands at 382.
	one := &core.Outline{
		Points: []api.Vector{
			{X: 0, Y: 349 << 6},
			{X: 1000 << 6, Y: 431 << 6},
		},
		Tags:     []byte{1, 1},
		Contours: []int{1},
	}
	pOne := &CFFHintParams{
		UnitsPerEm:    1000,
		XPPEM:         12,
		YPPEM:         12,
		YScale266:     50332,
		BlueValues:    []float64{-250, 0, 1350, 0},
		BlueScale:     0.039625,
		BlueShift:     7,
		BlueFuzz:      1,
		LanguageGroup: 1,
		HasEmBox:      true,
		EmBoxBottomFU: -120,
		EmBoxTopFU:    880,
		HStems:        []CFFHStemFU{{Y: 349, DY: 82}},
		ApplyHints:    true,
	}
	if err := ScaleAndHintCFFOutline(one, pOne); err != nil {
		t.Fatalf("ScaleAndHintCFFOutline(一) failed: %v", err)
	}
	if one.Points[0].Y != 320 || one.Points[1].Y != 382 {
		t.Fatalf("CJK 一 at 12px = (%d, %d), want (320, 382)", one.Points[0].Y, one.Points[1].Y)
	}

	// 2. Wide CJK stem '人' (-71..809, width 880) at 12ppem: midpoint mapping
	// through the virtual em-box envelope snaps top to 640 (10px) rather than
	// locking bottom to -64.
	ren := &core.Outline{
		Points: []api.Vector{
			{X: 0, Y: -71 << 6},
			{X: 0, Y: 809 << 6},
		},
		Tags:     []byte{1, 1},
		Contours: []int{1},
	}
	pRen := *pOne
	pRen.HStems = []CFFHStemFU{{Y: -71, DY: 880}}
	if err := ScaleAndHintCFFOutline(ren, &pRen); err != nil {
		t.Fatalf("ScaleAndHintCFFOutline(人) failed: %v", err)
	}
	if ren.Points[1].Y != 640 {
		t.Fatalf("CJK wide stem top = %d, want 640 (10px)", ren.Points[1].Y)
	}
}

func TestScaleAndHintCFFOutline_OriginAnchorAndAdjacentStemSeparation(t *testing.T) {
	// 1. Bracket '[' with descender stem [-212..-140] and cap-locked stem [657..729]
	// at 12ppem: origin (0 -> 0) anchor prevents cap blue-zone boost from dragging
	// the descender stem upward; descender stays at [-184..-128].
	br := &core.Outline{
		Points: []api.Vector{
			{X: 0, Y: -212 << 6},
			{X: 0, Y: -140 << 6},
			{X: 0, Y: 657 << 6},
			{X: 0, Y: 729 << 6},
		},
		Tags:     []byte{1, 1, 1, 1},
		Contours: []int{3},
	}
	pBr := &CFFHintParams{
		UnitsPerEm: 1000,
		XPPEM:      12,
		YPPEM:      12,
		BlueValues: []float64{-23, 23, 524, 15, 190, 12, -32, 15},
		BlueScale:  0.039625,
		BlueShift:  7,
		BlueFuzz:   1,
		HStems: []CFFHStemFU{
			{Y: -212, DY: 72},
			{Y: 657, DY: 72},
		},
		ApplyHints: true,
	}
	if err := ScaleAndHintCFFOutline(br, pBr); err != nil {
		t.Fatalf("ScaleAndHintCFFOutline('[') failed: %v", err)
	}
	if br.Points[0].Y != -184 || br.Points[1].Y != -128 {
		t.Fatalf("'[' descender = (%d, %d), want (-184, -128)", br.Points[0].Y, br.Points[1].Y)
	}

	// 2. Adjacent stems in '~' ([268..336] and [371..438]) at 12ppem: Stem 0
	// snaps to [204..256]; Stem 1's unadjusted bottom (268) is < 0.5px above 256,
	// so counter separation pushes Stem 1 up to [320..371].
	tilde := &core.Outline{
		Points: []api.Vector{
			{X: 0, Y: 268 << 6},
			{X: 0, Y: 336 << 6},
			{X: 0, Y: 371 << 6},
			{X: 0, Y: 438 << 6},
		},
		Tags:     []byte{1, 1, 1, 1},
		Contours: []int{3},
	}
	pTilde := *pBr
	pTilde.HStems = []CFFHStemFU{
		{Y: 268, DY: 68},
		{Y: 371, DY: 67},
	}
	if err := ScaleAndHintCFFOutline(tilde, &pTilde); err != nil {
		t.Fatalf("ScaleAndHintCFFOutline('~') failed: %v", err)
	}
	if tilde.Points[1].Y != 256 || tilde.Points[2].Y != 320 {
		t.Fatalf("'~' stems = (s0.top=%d, s1.bot=%d), want (256, 320)", tilde.Points[1].Y, tilde.Points[2].Y)
	}
}
