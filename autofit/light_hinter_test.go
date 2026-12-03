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

func TestLightHinterWithBlueZonesAndYScale(t *testing.T) {
	// Simplified arch-top glyph (like lowercase 'm') with flat corner at Y=541 and
	// rounded overshoot arch at Y=551, baseline at Y=0.
	outline := &core.Outline{
		Points: []api.Vector{
			{X: 68, Y: 0},
			{X: 153, Y: 0},
			{X: 153, Y: 541},
			{X: 110, Y: 551},
			{X: 68, Y: 541},
		},
		Tags:     []byte{1, 1, 1, 1, 1},
		Contours: []int{4},
	}
	origX := make([]int32, len(outline.Points))
	for i, p := range outline.Points {
		origX[i] = p.X
	}

	metrics := &LightFontMetrics{
		YScaleNum: 576,
		YScaleDen: 541,
		BlueZones: []LightBlueZone{
			{Ref: 0, Shoot: -10, Fitted: 0, IsTop: false},
			{Ref: 576, Shoot: 587, Fitted: 576, IsTop: true},
		},
	}
	h := NewLightHinter()
	if err := h.HintWithMetrics(outline, 16, metrics); err != nil {
		t.Fatalf("HintWithMetrics failed: %v", err)
	}

	// X coordinates must be completely untouched.
	for i, p := range outline.Points {
		if p.X != origX[i] {
			t.Fatalf("point %d X modified: got %d, want %d", i, p.X, origX[i])
		}
	}
	// Baseline stays at 0; both flat top (541->576) and overshoot arch (551->587)
	// clamp cleanly to the fitted x-height pixel 576 without protruding above the grid.
	if outline.Points[0].Y != 0 || outline.Points[1].Y != 0 {
		t.Fatalf("baseline Y = (%d, %d), want (0, 0)", outline.Points[0].Y, outline.Points[1].Y)
	}
	if outline.Points[2].Y != 576 || outline.Points[3].Y != 576 || outline.Points[4].Y != 576 {
		t.Fatalf("top Y = (%d, %d, %d), want (576, 576, 576)", outline.Points[2].Y, outline.Points[3].Y, outline.Points[4].Y)
	}
}

func TestLightHinterFreeTypeCrossbarAndIDotSeparation(t *testing.T) {
	// 1. Capital 'H' at 16px: baseline=0, cap=705, crossbar=327..407 (scaled ~348..433 -> w~84 in [64,96)).
	// In FreeType FT_LOAD_TARGET_LIGHT, stems in [64, 96) center on N*64 + 26 = 410 -> [368, 452].
	hOutline := &core.Outline{
		Points: []api.Vector{
			{X: 561, Y: 0},
			{X: 561, Y: 327},
			{X: 180, Y: 327},
			{X: 180, Y: 0},
			{X: 84, Y: 0},
			{X: 84, Y: 705},
			{X: 180, Y: 705},
			{X: 180, Y: 407},
			{X: 561, Y: 407},
			{X: 561, Y: 705},
			{X: 656, Y: 705},
			{X: 656, Y: 0},
		},
		Tags:     []byte{1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1},
		Contours: []int{11},
	}
	metrics16 := &LightFontMetrics{
		YScaleNum: 576,
		YScaleDen: 541,
		BlueZones: []LightBlueZone{
			{Ref: 0, Shoot: -11, Fitted: 0, IsTop: false},
			{Ref: 576, Shoot: 587, Fitted: 576, IsTop: true},
			{Ref: 750, Shoot: 761, Fitted: 768, IsTop: true},
		},
	}
	if err := NewLightHinter().HintWithMetrics(hOutline, 16, metrics16); err != nil {
		t.Fatalf("HintWithMetrics(H) failed: %v", err)
	}
	if hOutline.Points[0].Y != 0 || hOutline.Points[5].Y != 768 {
		t.Fatalf("H outer bounds = (%d, %d), want (0, 768)", hOutline.Points[0].Y, hOutline.Points[5].Y)
	}
	barBot, barTop := hOutline.Points[1].Y, hOutline.Points[7].Y
	center := (barBot + barTop) / 2
	if center%64 != 26 {
		t.Fatalf("H crossbar [%d..%d] center=%d (mod64=%d), want mod64=26", barBot, barTop, center, center%64)
	}

	// 2. Lowercase 'i' at 12px: stem 0..406 (x-height->448), dot 492..557 (ascender->576).
	// Placing dot top at 576 would put dot bottom at 506 (< 448 + 64 = 512), so
	// FreeType enforces a 1-pixel gap above the stem: dot bottom=512, top=582.
	iOutline := &core.Outline{
		Points: []api.Vector{
			// Dot (CW)
			{X: 51, Y: 492},
			{X: 51, Y: 557},
			{X: 119, Y: 557},
			{X: 119, Y: 492},
			// Stem (CW)
			{X: 51, Y: 0},
			{X: 51, Y: 406},
			{X: 119, Y: 406},
			{X: 119, Y: 0},
		},
		Tags:     []byte{1, 1, 1, 1, 1, 1, 1, 1},
		Contours: []int{3, 7},
	}
	metrics12 := &LightFontMetrics{
		YScaleNum: 448,
		YScaleDen: 406,
		BlueZones: []LightBlueZone{
			{Ref: 0, Shoot: -8, Fitted: 0, IsTop: false},
			{Ref: 448, Shoot: 456, Fitted: 448, IsTop: true},
			{Ref: 583, Shoot: 591, Fitted: 576, IsTop: true},
			{Ref: 614, Shoot: 614, Fitted: 576, IsTop: true},
		},
	}
	if err := NewLightHinter().HintWithMetrics(iOutline, 12, metrics12); err != nil {
		t.Fatalf("HintWithMetrics(i) failed: %v", err)
	}
	if iOutline.Points[5].Y != 448 {
		t.Fatalf("i stem top = %d, want 448", iOutline.Points[5].Y)
	}
	if iOutline.Points[0].Y != 512 {
		t.Fatalf("i dot bottom = %d, want 512 (1px gap above 448)", iOutline.Points[0].Y)
	}
	if iOutline.Points[1].Y < 580 || iOutline.Points[1].Y > 584 {
		t.Fatalf("i dot top = %d, want ~582", iOutline.Points[1].Y)
	}
}

func TestRound26Dot6FreeTypePixRound(t *testing.T) {
	cases := []struct {
		in   int32
		want int32
	}{
		{0, 0},
		{31, 0},
		{32, 64},
		{-31, 0},
		{-32, 0},    // FreeType FT_PIX_ROUND(-32) == 0 (rounds half-pixel ties toward +inf)
		{-33, -64},
		{-288, -256}, // -4.5px -> -4.0px (e.g. JetBrainsMono 24px 'g' descender)
		{-480, -448}, // -7.5px -> -7.0px (e.g. FiraCode 34px 'g' descender)
		{-481, -512},
	}
	for _, tc := range cases {
		if got := round26Dot6(tc.in); got != tc.want {
			t.Fatalf("round26Dot6(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestLightHinterBlueZoneOvershootCutoffAndRoundProximity(t *testing.T) {
	// 1. Blue zone with overshoot > 48 (3/4 px) must be inactive (AF_LATIN_BLUE_ACTIVE).
	edges := []afLightEdge{
		{fpos: 1000, pos: 1000, isTop: true, isRound: true},
	}
	inactiveZones := []LightBlueZone{
		{Ref: 950, Shoot: 1000, Fitted: 960, IsTop: true}, // overshoot = 50 > 48
	}
	matchAFBlueZones(edges, inactiveZones, 34, 0)
	if edges[0].isBlue {
		t.Fatalf("expected inactive blue zone (overshoot=50 > 48) not to snap edge")
	}

	// 2. Round edge closer to Ref than Shoot (e.g. SourceCodePro 48px '0' below flat cap)
	// must snap to ref.fit (Fitted), not shoot.fit (Fitted + 32).
	edges2 := []afLightEdge{
		{fpos: 1998, pos: 1998, isTop: true, isRound: true},
	}
	activeZones := []LightBlueZone{
		{Ref: 2010, Shoot: 2046, Fitted: 2048, ShootFitted: 2080, HasShootFitted: true, IsTop: true},
	}
	matchAFBlueZones(edges2, activeZones, 48, 0)
	if !edges2[0].isBlue || edges2[0].pos != 2048 {
		t.Fatalf("round edge below ref: isBlue=%v pos=%d, want isBlue=true pos=2048", edges2[0].isBlue, edges2[0].pos)
	}

	// 3. Strict `< blueThresh` (32): edge exactly 32 units away must NOT snap.
	edges3 := []afLightEdge{
		{fpos: 1226, pos: 1226, isTop: true, isRound: false},
	}
	strictZones := []LightBlueZone{
		{Ref: 1194, Shoot: 1216, Fitted: 1216, IsTop: true},
	}
	matchAFBlueZones(edges3, strictZones, 34, 0)
	if edges3[0].isBlue {
		t.Fatalf("edge at exact distance 32 must not snap under strict < blueThresh")
	}
}

func TestLightHinterDoubleStoryAnchorPreservation(t *testing.T) {
	// Emulate a double-story 'g' vertical edge stack:
	//   edge 0 (blue bottom descender, fpos=-300 -> pos=-256, delta=+44) <-> edge 1 (fpos=-200)
	//   edge 2 (middle bowl bottom, fpos=300) <-> edge 3 (middle bowl top, fpos=420, curLen=120 >= 96)
	//   edge 4 (upper bowl bottom, fpos=900) <-> edge 5 (blue x-height top, fpos=1020 -> pos=1024)
	// Pass 1 sets anchor to edge 0 (delta=+44), so edge 2..3 gets orgPos = 300 + 44 = 344
	// and snaps pos1=round(344)=320 (delta1=24) vs pos2=round(464)-120=448-120=328 (delta2=16) -> [328, 448].
	edges := []afLightEdge{
		{fpos: -300, pos: -256, isTop: false, isBlue: true, isDone: true, link: 1, serif: -1, minX: 100, maxX: 600},
		{fpos: -200, pos: -200, isTop: true, link: 0, serif: -1, minX: 100, maxX: 600},
		{fpos: 300, pos: 300, isTop: false, link: 3, serif: -1, minX: 100, maxX: 600},
		{fpos: 420, pos: 420, isTop: true, link: 2, serif: -1, minX: 100, maxX: 600},
		{fpos: 900, pos: 900, isTop: false, link: 5, serif: -1, minX: 100, maxX: 600},
		{fpos: 1020, pos: 1024, isTop: true, isBlue: true, isDone: true, link: 4, serif: -1, minX: 100, maxX: 600},
	}
	hintAFEdgesLight(edges, true, 0)
	if edges[2].pos != 328 || edges[3].pos != 448 {
		t.Fatalf("middle stem = [%d..%d], want [328..448] anchored on first blue edge", edges[2].pos, edges[3].pos)
	}
}

func TestLightHinterPreScaledYNoDoubleRounding(t *testing.T) {
	// When PreScaledY is true, HintWithMetrics must not rescale outline Y again
	// even if YScaleNum != YScaleDen.
	outline := &core.Outline{
		Points: []api.Vector{
			{X: 100, Y: 0},
			{X: 100, Y: 816},
			{X: 500, Y: 816},
			{X: 500, Y: 0},
		},
		Tags:     []byte{1, 1, 1, 1},
		Contours: []int{3},
	}
	metrics := &LightFontMetrics{
		YScaleNum:  832,
		YScaleDen:  827,
		PreScaledY: true,
		BlueZones: []LightBlueZone{
			{Ref: 0, Shoot: 0, Fitted: 0, ShootFitted: 0, HasShootFitted: true, IsTop: false},
			{Ref: 816, Shoot: 832, Fitted: 832, ShootFitted: 832, HasShootFitted: true, IsTop: true, IsXHeight: true},
		},
	}
	if err := NewLightHinter().HintWithMetrics(outline, 24, metrics); err != nil {
		t.Fatalf("HintWithMetrics failed: %v", err)
	}
	if outline.Points[0].Y != 0 || outline.Points[1].Y != 832 {
		t.Fatalf("pre-scaled outline Y = (%d, %d), want (0, 832)", outline.Points[0].Y, outline.Points[1].Y)
	}
}
