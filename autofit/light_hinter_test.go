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
		{-32, 0}, // FreeType FT_PIX_ROUND(-32) == 0 (rounds half-pixel ties toward +inf)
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
	matchAFBlueZones(edges, inactiveZones, 34, 0, false)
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
	matchAFBlueZones(edges2, activeZones, 48, 0, false)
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
	matchAFBlueZones(edges3, strictZones, 34, 0, false)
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
	hintAFEdgesLight(edges, true, 0, false)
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

func TestAFComputeDirThreshold14(t *testing.T) {
	// FreeType afhints.c af_direction_compute uses 14:1 (~4.1 deg) threshold.
	cases := []struct {
		dx, dy int32
		want   afDir
	}{
		{577, 46, afDirNone},   // 577 < 14*46=644 (SourceCodePro 'a' slope)
		{577, 41, afDirRight},  // 577 >= 14*41=574
		{-24, -315, afDirNone}, // 315 < 14*24=336 (Roboto 'b'/'d' slope)
		{-22, -315, afDirDown}, // 315 >= 14*22=308
		{0, 0, afDirNone},
	}
	for _, tc := range cases {
		if got := afComputeDir(tc.dx, tc.dy); got != tc.want {
			t.Fatalf("afComputeDir(%d, %d) = %v, want %v", tc.dx, tc.dy, got, tc.want)
		}
	}
}

func TestFTCornerIsFlat(t *testing.T) {
	// Nearly collinear diagonal vectors -> flat corner (weak).
	if !ftCornerIsFlat(100, 100, 100, 105) {
		t.Fatalf("expected nearly collinear diagonal corner to be flat")
	}
	// Sharp 90-degree diagonal apex (like 'A' or 'V' tip) -> NOT flat (strong).
	if ftCornerIsFlat(100, 100, 100, -100) {
		t.Fatalf("expected sharp 90-degree diagonal apex not to be flat")
	}
}

func TestEdgeDistanceThresholdStrictLess(t *testing.T) {
	// Flat leg top (816) and round arch top (832) are exactly 16 units apart.
	// With edgeDistThresh=16 and FreeType's strict `<` comparison, they must
	// remain distinct edges rather than merging.
	segs := []afLightSeg{
		{pos: 816, minX: 100, maxX: 250, dir: afDirRight, isTop: true, isRound: false, link: -1, serif: -1},
		{pos: 832, minX: 300, maxX: 500, dir: afDirRight, isTop: true, isRound: true, link: -1, serif: -1},
	}
	edges := computeAFHorizontalEdges(segs, 16, false, 0)
	if len(edges) != 2 {
		t.Fatalf("edges at exact distance 16 merged: got %d edges, want 2", len(edges))
	}

	// Distance 15 (< 16) must merge into a single edge.
	segs[1].pos = 831
	edgesMerged := computeAFHorizontalEdges(segs, 16, false, 0)
	if len(edgesMerged) != 1 {
		t.Fatalf("edges at distance 15 (< 16) failed to merge: got %d edges, want 1", len(edgesMerged))
	}
}

func TestPass4OutermostEdgeHalfPixelSnapRelativeToAnchor(t *testing.T) {
	// Emulate 't' with a blue-aligned bottom/crossbar anchor and an unlinked
	// outermost top ascender edge (Merriweather 34px 't' / NotoSans 't').
	// anchor: fpos=0 -> pos=0; top outermost unlinked edge: fpos=1498
	// roundHalf26Dot6(1498 - 0) = (1498 + 16) &^ 31 = 1504 (23.5px), not 1472 or 1536.
	edges := []afLightEdge{
		{fpos: 0, pos: 0, isTop: false, isBlue: true, isDone: true, link: 1, serif: -1, minX: 100, maxX: 400},
		{fpos: 100, pos: 100, isTop: true, link: 0, serif: -1, minX: 100, maxX: 400},
		{fpos: 1498, pos: 1498, isTop: true, link: -1, serif: -1, minX: 100, maxX: 300},
	}
	hintAFEdgesLight(edges, true, 100, false)
	if edges[2].pos != 1504 {
		t.Fatalf("outermost top edge pos = %d, want 1504 (half-pixel snap relative to anchor)", edges[2].pos)
	}
}

func TestHintAFEdgesLightNoOverPushSmallDiacritic(t *testing.T) {
	// Emulate LiberationSerif 9px 'Å' ring stacked above cap-height top:
	// ring bottom stem [363..384], ring top stem [406..426] (neither blue-aligned).
	// The ring top stem must stay near [406..426] rather than being pushed up to 384+64=448.
	edges := []afLightEdge{
		{fpos: 0, pos: 0, isTop: false, isBlue: true, isDone: true, link: -1, serif: -1, minX: 100, maxX: 300},
		{fpos: 363, pos: 363, isTop: false, link: 2, serif: -1, minX: 146, maxX: 260},
		{fpos: 384, pos: 384, isTop: true, link: 1, serif: -1, minX: 168, maxX: 238},
		{fpos: 406, pos: 406, isTop: false, link: 4, serif: -1, minX: 168, maxX: 238},
		{fpos: 426, pos: 426, isTop: true, link: 3, serif: -1, minX: 146, maxX: 260},
	}
	hintAFEdgesLight(edges, true, 20, false)
	if edges[3].pos >= 440 {
		t.Fatalf("ring top stem bottom = %d, over-pushed above prevTopPos+64 (want ~406)", edges[3].pos)
	}
	if edges[3].pos < edges[2].pos {
		t.Fatalf("ring top stem bottom (%d) inverted below ring bottom top (%d)", edges[3].pos, edges[2].pos)
	}
}

func TestAFCJKLightStemDeltaAndNoBlueFallback(t *testing.T) {
	// 1. Direct verification of FreeType afcjk.c af_hint_normal_stem light mode
	// across thin, full-pixel-preserving, flat, round, and clamped stems.
	cases := []struct {
		name           string
		pos1, pos2     int32
		round1, round2 bool
		maxGap         int32
		want           int32
	}{
		{"thin_inside_pixel", 77, 105, false, false, 15, 0},
		{"thin_straddle_push", 56, 112, false, false, 15, +8},
		{"thin_straddle_clamped", 109, 149, false, false, 15, +14},
		{"horz_flat_pull_to_5", 71, 144, false, false, 15, -2},
		{"horz_flat_push_to_59", 111, 224, false, false, 15, +12},
		{"vert_flat_push_to_61", 311, 375, false, false, 9, +6},
		{"vert_flat_full_px_keep", 427, 516, false, false, 9, 0},
		{"vert_flat_pull_to_3", 543, 656, false, false, 9, -13},
		{"vert_both_round_gap9", 816, 1904, true, true, 9, +7},
		{"vert_mixed_flat_round_tight3", -272, 1904, false, true, 9, +13},
	}
	for _, tc := range cases {
		if got := afCJKLightStemDelta(tc.pos1, tc.pos2, tc.round1, tc.round2, tc.maxGap); got != tc.want {
			t.Fatalf("%s: afCJKLightStemDelta(%d,%d,%v,%v,%d) = %d, want %d",
				tc.name, tc.pos1, tc.pos2, tc.round1, tc.round2, tc.maxGap, got, tc.want)
		}
	}

	// 2. .notdef-style hollow box with metrics=nil (no Latin blue zones):
	// Matches LiberationMono 20px gid=0: X stems [79..160] (-10) and [480..561] (-24 anchored),
	// Y stems [0..81] (0) and [388..469] (-1).
	notdef := &core.Outline{
		Points: []api.Vector{
			// Outer CW box
			{X: 79, Y: 0}, {X: 79, Y: 469}, {X: 561, Y: 469}, {X: 561, Y: 0},
			// Inner CCW hole
			{X: 480, Y: 388}, {X: 160, Y: 388}, {X: 160, Y: 81}, {X: 480, Y: 81},
		},
		Tags:     []byte{1, 1, 1, 1, 1, 1, 1, 1},
		Contours: []int{3, 7},
	}
	if err := NewLightHinter().HintWithMetrics(notdef, 20, nil); err != nil {
		t.Fatalf("HintWithMetrics(.notdef) failed: %v", err)
	}
	if notdef.Points[0].X != 69 || notdef.Points[5].X != 150 {
		t.Fatalf("left X stem = [%d..%d], want [69..150] (dx=-10)", notdef.Points[0].X, notdef.Points[5].X)
	}
	if notdef.Points[4].X != 456 || notdef.Points[2].X != 537 {
		t.Fatalf("right X stem = [%d..%d], want [456..537] (dx=-24 anchored)", notdef.Points[4].X, notdef.Points[2].X)
	}
	if notdef.Points[0].Y != 0 || notdef.Points[6].Y != 81 {
		t.Fatalf("bottom Y stem = [%d..%d], want [0..81] (dy=0)", notdef.Points[0].Y, notdef.Points[6].Y)
	}
	if notdef.Points[4].Y != 387 || notdef.Points[1].Y != 468 {
		t.Fatalf("top Y stem = [%d..%d], want [387..468] (dy=-1)", notdef.Points[4].Y, notdef.Points[1].Y)
	}

	// 3. Pixel-aligned icon (like FA6 48px) with empty BlueZones must remain untouched (dx=0, dy=0),
	// including curved/sloped points along segment runs (non-flattening shift-by-delta).
	aligned := &core.Outline{
		Points: []api.Vector{
			{X: 0, Y: 0}, {X: 0, Y: 640}, {X: 640, Y: 640}, {X: 640, Y: 0},
			{X: 512, Y: 512}, {X: 128, Y: 512}, {X: 128, Y: 128}, {X: 512, Y: 128},
		},
		Tags:     []byte{1, 1, 1, 1, 1, 1, 1, 1},
		Contours: []int{3, 7},
	}
	origPts := append([]api.Vector(nil), aligned.Points...)
	if err := NewLightHinter().HintWithMetrics(aligned, 48, &LightFontMetrics{}); err != nil {
		t.Fatalf("HintWithMetrics(aligned icon) failed: %v", err)
	}
	for i := range origPts {
		if aligned.Points[i] != origPts[i] {
			t.Fatalf("aligned icon point %d moved: got %+v, want %+v", i, aligned.Points[i], origPts[i])
		}
	}
}

func TestLightHinterAFNearMergesAndSuppressesMicroSteps(t *testing.T) {
	// 1. Short step (dy=-13 <= nearLimit=15 at 24px) before a long horizontal bar
	// (like FiraCode 24px 'e' pt[23]->pt[24]->pt[0]): anchor-to-successor is
	// (-560, -13), which satisfies |dx| >= 14*|dy|, so the near point merges into
	// the horizontal segment with midpoint pos = (368 + 381) >> 1 = 374.
	nearMerge := &core.Outline{
		Points: []api.Vector{
			{X: 260, Y: 368}, // [0] end of bar
			{X: 260, Y: 0},   // [1] bottom-left
			{X: 820, Y: 0},   // [2] bottom-right
			{X: 820, Y: 600}, // [3] top-right
			{X: 260, Y: 600}, // [4] top-left
			{X: 260, Y: 470}, // [5] inner crossbar top-left
			{X: 820, Y: 470}, // [6] inner crossbar top-right
			{X: 820, Y: 381}, // [7] near predecessor (13 units above [8])
			{X: 820, Y: 368}, // [8] start of bar
		},
		Tags:     []byte{1, 1, 1, 1, 1, 1, 1, 0, 1},
		Contours: []int{8},
	}
	metrics24 := &LightFontMetrics{
		PreScaledY: true,
		YScaleFix:  49152,
		StdHW26:    100,
		BlueZones: []LightBlueZone{
			{Ref: 0, Shoot: -15, Fitted: 0, ShootFitted: 0, HasShootFitted: true, IsTop: false},
			{Ref: 600, Shoot: 600, Fitted: 576, ShootFitted: 576, HasShootFitted: true, IsTop: true},
		},
	}
	if err := NewLightHinter().HintWithMetrics(nearMerge, 24, metrics24); err != nil {
		t.Fatalf("HintWithMetrics(nearMerge) failed: %v", err)
	}
	// [7] must be pulled into the horizontal segment along with [8] and [0].
	if nearMerge.Points[7].Y != nearMerge.Points[8].Y || nearMerge.Points[8].Y != nearMerge.Points[0].Y {
		t.Fatalf("near predecessor not merged into segment: pt7=%d pt8=%d pt0=%d",
			nearMerge.Points[7].Y, nearMerge.Points[8].Y, nearMerge.Points[0].Y)
	}

	// 2. Short step (dy=-24 <= nearLimit=30 at 48px) before a shorter foot where
	// anchor-to-successor (-289, -24) fails |dx| >= 14*|dy| (289 < 336), matching
	// Roboto 48px 'a' pt[23]->pt[24]->pt[25]: NO baseline edge is emitted at Y=0,
	// so [pt24, pt25] interpolate upward with the bowl bottom (-30 -> 0, delta +30).
	nearSuppress := &core.Outline{
		Points: []api.Vector{
			// Bowl-like CW contour with round bottom at Y=-30 and near-preceded foot at Y=0.
			{X: 100, Y: 1653},
			{X: 1500, Y: 1653},
			{X: 1503, Y: 24},  // [2] near predecessor (24 <= 30)
			{X: 1503, Y: 0},   // [3] foot right
			{X: 1214, Y: 0},   // [4] foot left (dx=-289, combined dy=-24 -> dirNone)
			{X: 1100, Y: 200}, // [5] notch
			{X: 845, Y: -30},  // [6] bowl bottom right
			{X: 548, Y: -30},  // [7] bowl bottom left
			{X: 100, Y: 400},  // [8] left side
		},
		Tags:     []byte{1, 1, 1, 1, 1, 1, 0, 0, 1},
		Contours: []int{8},
	}
	metrics48 := &LightFontMetrics{
		PreScaledY: true,
		YScaleFix:  98304,
		StdHW26:    240,
		BlueZones: []LightBlueZone{
			{Ref: 0, Shoot: -30, Fitted: 0, IsTop: false},
			{Ref: 1653, Shoot: 1653, Fitted: 1664, IsTop: true},
		},
	}
	if err := NewLightHinter().HintWithMetrics(nearSuppress, 48, metrics48); err != nil {
		t.Fatalf("HintWithMetrics(nearSuppress) failed: %v", err)
	}
	if nearSuppress.Points[3].Y <= 0 || nearSuppress.Points[4].Y <= 0 {
		t.Fatalf("near-suppressed foot snapped to baseline 0 unexpectedly: pt3=%d pt4=%d, want > 0",
			nearSuppress.Points[3].Y, nearSuppress.Points[4].Y)
	}

	// 3. Manhattan near check (like Merriweather 34px 't' pt[12]->pt[13]->pt[14]):
	// dx=4, dy=18 gives Euclidean 18.4 <= 21 but Manhattan |4|+|18| = 22 > 21,
	// so the top horizontal bar [13..14] must NOT be suppressed.
	manhattanKeep := &core.Outline{
		Points: []api.Vector{
			{X: 300, Y: 0},
			{X: 316, Y: 1504}, // [1]
			{X: 320, Y: 1522}, // [2] dx=+4, dy=+18 -> |dx|+|dy|=22 > nearLimit(34)=21
			{X: 448, Y: 1522}, // [3] top bar right
			{X: 453, Y: 0},    // [4]
		},
		Tags:     []byte{1, 0, 1, 1, 1},
		Contours: []int{4},
	}
	metrics34 := &LightFontMetrics{
		PreScaledY: true,
		YScaleFix:  70000,
		StdHW26:    140,
		BlueZones: []LightBlueZone{
			{Ref: 0, Shoot: 0, Fitted: 0, IsTop: false},
			{Ref: 1522, Shoot: 1522, Fitted: 1536, IsTop: true},
		},
	}
	if err := NewLightHinter().HintWithMetrics(manhattanKeep, 34, metrics34); err != nil {
		t.Fatalf("HintWithMetrics(manhattanKeep) failed: %v", err)
	}
	if manhattanKeep.Points[2].Y != 1536 || manhattanKeep.Points[3].Y != 1536 {
		t.Fatalf("Manhattan-separated top bar suppressed: pt2=%d pt3=%d, want 1536",
			manhattanKeep.Points[2].Y, manhattanKeep.Points[3].Y)
	}
}

func TestComputeAFHorizontalEdgesOutlineOrderAndFposPreservation(t *testing.T) {
	// Emulate OpenSans 24px 'm' where a round arch top at Y=837 wraps around
	// contour index 0 (first in outline order) and a flat leg top at Y=822
	// appears later within edgeDistThresh=16 (837-822=15 < 16).
	// FreeType keeps the wrapping round segment first and preserves edge.fpos=837
	// rather than overwriting it with 822.
	pts := []api.Vector{
		{X: 500, Y: 837}, // [0] middle of round top segment
		{X: 700, Y: 837}, // [1] end of round top segment
		{X: 700, Y: 0},   // [2]
		{X: 600, Y: 0},   // [3]
		{X: 600, Y: 732}, // [4] inner arch
		{X: 400, Y: 732}, // [5]
		{X: 400, Y: 0},   // [6]
		{X: 131, Y: 0},   // [7]
		{X: 131, Y: 822}, // [8] flat leg top
		{X: 232, Y: 822}, // [9]
		{X: 300, Y: 700}, // [10] crotch
		{X: 450, Y: 837}, // [11] start of round top segment (wraps to [0])
	}
	tags := []byte{1, 0, 1, 1, 0, 0, 1, 1, 1, 1, 1, 0}
	contours := []int{11}
	inDir := make([]afDir, len(pts))
	outDir := make([]afDir, len(pts))
	for i := range pts {
		prev := (i + len(pts) - 1) % len(pts)
		next := (i + 1) % len(pts)
		inDir[i] = afComputeDir(pts[i].X-pts[prev].X, pts[i].Y-pts[prev].Y)
		outDir[i] = afComputeDir(pts[next].X-pts[i].X, pts[next].Y-pts[i].Y)
	}
	segs := detectAFHorizontalSegments(pts, tags, contours, inDir, outDir, true, false, 0, 0)
	if len(segs) == 0 || segs[0].pos != 837 {
		t.Fatalf("expected wrapping round segment (pos=837) first in outline order, got segs=%+v", segs)
	}
	edges := computeAFHorizontalEdges(segs, 16, false, 0)
	var topEdge *afLightEdge
	for i := range edges {
		if edges[i].isTop {
			topEdge = &edges[i]
			break
		}
	}
	if topEdge == nil {
		t.Fatalf("no top edge found")
	}
	if topEdge.fpos != 837 {
		t.Fatalf("merged top edge fpos = %d, want 837 (must not be overwritten by later flat segment 822)", topEdge.fpos)
	}
	if !topEdge.isRound {
		t.Fatalf("merged top edge isRound = false, want true (roundCnt=1 >= flatCnt=1)")
	}
}

func TestLinkAFHorizontalSegmentsThresholdAndMaxSpan(t *testing.T) {
	// 1. Narrow overlap >= len_threshold (23 >= 6 at 24px, like FiraCode 24px ';')
	// must link as a stem when distance <= 0.80 EM.
	segs := []afLightSeg{
		{pos: -279, minX: 321, maxX: 440, dir: afDirLeft, isTop: false, link: -1, serif: -1},
		{pos: 256, minX: 417, maxX: 526, dir: afDirRight, isTop: true, link: -1, serif: -1},
	}
	linkAFHorizontalSegments(segs, (24*64*4)/5, 24*64/3, (24*64)/256, 24)
	if segs[0].link != 1 || segs[1].link != 0 {
		t.Fatalf("expected semicolon comma segments to mutually link, got link0=%d link1=%d", segs[0].link, segs[1].link)
	}

	// 2. Full-height span > 0.80 EM (like OpenSans 24px '(' spanning 1340 > 1228)
	// must NOT form a stem link.
	parenSegs := []afLightSeg{
		{pos: -243, minX: 287, maxX: 405, dir: afDirLeft, isTop: false, link: -1, serif: -1},
		{pos: 1097, minX: 287, maxX: 407, dir: afDirRight, isTop: true, link: -1, serif: -1},
	}
	linkAFHorizontalSegments(parenSegs, (24*64*4)/5, 24*64/3, (24*64)/256, 24)
	if parenSegs[0].link != -1 || parenSegs[1].link != -1 {
		t.Fatalf("expected tall parenthesis (>0.80 EM) not to link, got link0=%d link1=%d", parenSegs[0].link, parenSegs[1].link)
	}
}

func TestHintAFEdgesLightLowerAnchorOnBlueTopStem(t *testing.T) {
	// Emulate JetBrainsMono 24px ';':
	//   edges[0] = comma bottom (-256, unlinked)
	//   edges[1] = comma top (242, unlinked)
	//   edges[2] = dot bottom (656, linked to edges[3])
	//   edges[3] = dot top (896, blue-aligned)
	// Pass 2 aligns edges[2] from edges[3] and moves anchor down to edges[2] (656),
	// so Pass 4 snaps edges[0] to 656 + roundHalf(-256 - 656) = 656 - 896 = -240.
	edges := []afLightEdge{
		{fpos: -256, pos: -256, isTop: false, link: -1, serif: -1, minX: 261, maxX: 384},
		{fpos: 242, pos: 242, isTop: true, link: -1, serif: -1, minX: 384, maxX: 584},
		{fpos: 656, pos: 656, isTop: false, link: 3, serif: -1, minX: 395, maxX: 527},
		{fpos: 896, pos: 896, isTop: true, isBlue: true, isDone: true, link: 2, serif: -1, minX: 396, maxX: 525},
	}
	hintAFEdgesLight(edges, true, 160, false)
	if edges[0].pos != -240 {
		t.Fatalf("semicolon comma bottom pos = %d, want -240 (anchored on dot bottom 656)", edges[0].pos)
	}
	if edges[1].pos != 249 {
		t.Fatalf("semicolon comma top pos = %d, want 249 (interpolated between -240 and 656)", edges[1].pos)
	}
}

func TestAFCJKDuplicatePointWeakAndMidpointFloor(t *testing.T) {
	// Emulate FA6 U+F000 inner triangle cutout where contour point [0] and last
	// point [4] share identical coordinates (1088, 1007) while top edge shifts +14.
	// Both [0] (idx==0) and [4] (zero-length step to [0]) must be weak and IUP
	// with the top edge's +14 shift (1007 -> 1021).
	outline := &core.Outline{
		Points: []api.Vector{
			// Outer CW box with top bar shifted by +14 (1632 -> 1646 via CJK stem)
			{X: 0, Y: 0}, {X: 0, Y: 1632}, {X: 2000, Y: 1632}, {X: 2000, Y: 0},
			// Inner triangle with duplicate apex at [4] and [8]
			{X: 1088, Y: 1007}, // [4] idx==0 (weak)
			{X: 463, Y: 1632},  // [5]
			{X: 1713, Y: 1632}, // [6]
			{X: 1088, Y: 1007}, // [7] duplicate of [4] (weak via immNext==curr)
		},
		Tags:     []byte{1, 1, 1, 1, 1, 1, 1, 1},
		Contours: []int{3, 7},
	}
	if err := NewLightHinter().HintWithMetrics(outline, 34, &LightFontMetrics{}); err != nil {
		t.Fatalf("HintWithMetrics(duplicate apex) failed: %v", err)
	}
	if outline.Points[4].Y != outline.Points[7].Y {
		t.Fatalf("duplicate apex points diverged: pt4=%d pt7=%d", outline.Points[4].Y, outline.Points[7].Y)
	}
}

func TestLightHinterExactFreeTypeBoundaryRules(t *testing.T) {
	// 1. afComputeDir strict `>` at exact 14:1 boundary (e.g. Roboto 'g' pt[19]->pt[0]: dx=17, dy=238).
	if got := afComputeDir(17, 238); got != afDirNone {
		t.Fatalf("afComputeDir(17, 238) = %v, want afDirNone (strict > 14*adx)", got)
	}
	if got := afComputeDir(17, 239); got != afDirUp {
		t.Fatalf("afComputeDir(17, 239) = %v, want afDirUp", got)
	}

	// 2. ftCornerIsFlat strict `<` boundary matching FreeType src/base/ftcalc.c:1062
	// ((dIn+dOut-dHypot) < (dHypot>>4)): at (-48,8,-49,-27), LHS==RHS==6 -> false;
	// at (-48,8,-49,-7), LHS==5 < RHS==6 -> true.
	if ftCornerIsFlat(-48, 8, -49, -27) {
		t.Fatalf("expected ftCornerIsFlat(-48, 8, -49, -27) to be false at strict < boundary")
	}
	if !ftCornerIsFlat(-48, 8, -49, -7) {
		t.Fatalf("expected ftCornerIsFlat(-48, 8, -49, -7) to be true below < boundary")
	}

	// 3. Zero-touched contour left untouched in alignAFContourWeakPoints / alignAFContourWeakCoord
	// (matching FreeType af_glyph_hints_align_weak_points, e.g. FA6 U+F013 inner circle).
	origPts := []api.Vector{{X: 100, Y: 200}, {X: 150, Y: 250}, {X: 100, Y: 300}}
	pts := append([]api.Vector(nil), origPts...)
	origY := []int32{200, 250, 300}
	touched := []bool{false, false, false}
	shiftedEdges := []afLightEdge{{fpos: 0, pos: 64}, {fpos: 500, pos: 564}}
	alignAFContourWeakPoints(pts, origY, nil, touched, 0, 3, shiftedEdges, false)
	for i := range pts {
		if pts[i].Y != origPts[i].Y {
			t.Fatalf("untouched contour pt[%d].Y moved to %d, want %d", i, pts[i].Y, origPts[i].Y)
		}
	}

	outCoord := []int32{200, 250, 300}
	alignAFContourWeakCoord(outCoord, origY, nil, touched, 0, 3, shiftedEdges, false)
	for i := range outCoord {
		if outCoord[i] != origY[i] {
			t.Fatalf("untouched contour coord[%d] moved to %d, want %d", i, outCoord[i], origY[i])
		}
	}
}

func TestLightHinterDisableHintingAndAFCJK(t *testing.T) {
	// 1. DisableHinting (AF_STYLE_NONE_DFLT / af_dummy) leaves all points untouched.
	orig := []api.Vector{
		{X: 100, Y: 120},
		{X: 100, Y: 600},
		{X: 500, Y: 600},
		{X: 500, Y: 120},
	}
	outline := &core.Outline{
		Points:   append([]api.Vector(nil), orig...),
		Tags:     []byte{1, 1, 1, 1},
		Contours: []int{3},
	}
	if err := NewLightHinter().HintWithMetrics(outline, 24, &LightFontMetrics{DisableHinting: true}); err != nil {
		t.Fatalf("HintWithMetrics(DisableHinting) failed: %v", err)
	}
	for i := range orig {
		if outline.Points[i] != orig[i] {
			t.Fatalf("DisableHinting modified pt[%d]: got %+v, want %+v", i, outline.Points[i], orig[i])
		}
	}

	// 2. ComputeStandardHorzWidthsFU measures horizontal stem width on a hollow CW/CCW box.
	boxFU := []api.Vector{
		{X: 0, Y: 0}, {X: 0, Y: 1000}, {X: 1000, Y: 1000}, {X: 1000, Y: 0}, // outer CW
		{X: 150, Y: 120}, {X: 850, Y: 120}, {X: 850, Y: 880}, {X: 150, Y: 880}, // inner CCW (120 FU horz stems)
	}
	boxTags := []byte{1, 1, 1, 1, 1, 1, 1, 1}
	stdHW, maxHW := ComputeStandardHorzWidthsFU(boxFU, boxTags, []int{3, 7}, 2048)
	if stdHW != 120 || maxHW != 120 {
		t.Fatalf("ComputeStandardHorzWidthsFU = (std=%d, max=%d), want (120, 120)", stdHW, maxHW)
	}

	// 3. af_cjk light hinting (UseLatinStyle=false, empty BlueZones) hints stems on
	// both X and Y axes with bounded delta (|delta| <= 14) and preserves
	// af_latin_hints_compute_segments roundness (matching FreeType afcjk.c:807-841).
	const upm int32 = 2048
	const scale int32 = 69632 // ~34px / 2048 UPM in 16.16
	cjkFU := []api.Vector{
		// Outer CW rounded-cap bar with narrow flat top (|628-572| = 56 < 2048/14 = 146 -> round)
		{X: 458, Y: 1600}, {X: 572, Y: 1600}, {X: 628, Y: 1600}, {X: 742, Y: 1600},
		{X: 742, Y: 1473}, {X: 612, Y: 1473}, {X: 588, Y: 1473}, {X: 458, Y: 1473},
	}
	cjkTags := []byte{0, 1, 1, 0, 0, 1, 1, 0}
	cjkPts := make([]api.Vector, len(cjkFU))
	for i, p := range cjkFU {
		cjkPts[i] = api.Vector{X: afMulFix16(p.X, scale), Y: afMulFix16(p.Y, scale)}
	}
	cjkOutline := &core.Outline{
		Points:   append([]api.Vector(nil), cjkPts...),
		Tags:     cjkTags,
		Contours: []int{7},
	}
	metrics := &LightFontMetrics{
		OrigFU:     cjkFU,
		UnitsPerEm: upm,
		XScaleFix:  scale,
		YScaleFix:  scale,
		PreScaledY: true,
	}
	if err := NewLightHinter().HintWithMetrics(cjkOutline, 34, metrics); err != nil {
		t.Fatalf("HintWithMetrics(af_cjk) failed: %v", err)
	}
	for i, pt := range cjkOutline.Points {
		if d := abs(pt.X - cjkPts[i].X); d > 14 {
			t.Fatalf("af_cjk pt[%d] X delta = %d, exceeds AF_LIGHT_MODE_MAX_DELTA_ABS (14)", i, d)
		}
		if d := abs(pt.Y - cjkPts[i].Y); d > 14 {
			t.Fatalf("af_cjk pt[%d] Y delta = %d, exceeds AF_LIGHT_MODE_MAX_DELTA_ABS (14)", i, d)
		}
	}
}
