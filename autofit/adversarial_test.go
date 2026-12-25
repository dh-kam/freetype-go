package autofit

import (
	"math"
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

func TestAutofit_AbsMinInt32AndNegativeContoursAndExtremeAlignStrongFU(t *testing.T) {
	// L-07: abs(math.MinInt32) must not return a negative value.
	if got := abs(math.MinInt32); got <= 0 {
		t.Fatalf("abs(MinInt32) = %d, expected positive", got)
	}

	// M-10: Negative and MaxInt contour ends must not produce negative start / slice panic.
	badContours := []int{-10, math.MaxInt, 3}
	makeOutline := func() *core.Outline {
		return &core.Outline{
			Points: []api.Vector{
				{X: 0, Y: 0},
				{X: 256, Y: 0},
				{X: 256, Y: 256},
				{X: 0, Y: 256},
			},
			Tags:     []byte{1, 1, 1, 1},
			Contours: append([]int(nil), badContours...),
		}
	}

	if err := NewAutoHinter(nil).Hint(makeOutline(), 16); err != nil {
		t.Fatalf("AutoHinter.Hint malformed contours failed: %v", err)
	}
	lh := NewLightHinter()
	if err := lh.Hint(makeOutline(), 16); err != nil {
		t.Fatalf("LightHinter.Hint malformed contours failed: %v", err)
	}
	// Latin non-FU
	if err := lh.HintWithMetrics(makeOutline(), 16, &LightFontMetrics{
		BlueZones: []LightBlueZone{{Ref: 0, Shoot: 0, Fitted: 0, IsTop: false}},
	}); err != nil {
		t.Fatalf("LightHinter.HintWithMetrics Latin non-FU malformed contours failed: %v", err)
	}
	// Latin FU
	origFU := []api.Vector{{X: 0, Y: 0}, {X: 500, Y: 0}, {X: 500, Y: 500}, {X: 0, Y: 500}}
	if err := lh.HintWithMetrics(makeOutline(), 16, &LightFontMetrics{
		BlueZones:  []LightBlueZone{{Ref: 0, Shoot: 0, Fitted: 0, RefFU: 0, ShootFU: 0, IsTop: false}},
		UnitsPerEm: 1000,
		XScaleFix:  65536,
		YScaleFix:  65536,
		OrigFU:     origFU,
	}); err != nil {
		t.Fatalf("LightHinter.HintWithMetrics Latin FU malformed contours failed: %v", err)
	}
	// CJK FU
	if err := lh.HintWithMetrics(makeOutline(), 16, &LightFontMetrics{
		UnitsPerEm: 1000,
		XScaleFix:  65536,
		YScaleFix:  65536,
		OrigFU:     origFU,
	}); err != nil {
		t.Fatalf("LightHinter.HintWithMetrics CJK FU malformed contours failed: %v", err)
	}

	// M-10: alignStrongPointsFU and alignStrongPointsAxisFU with MinInt32 / MaxInt32 origFU must not overflow or panic.
	edges := []afLightEdge{
		{fposFU: 100, fpos: 64, pos: 64},
		{fposFU: 500, fpos: 320, pos: 320},
	}
	pts := []api.Vector{{X: 0, Y: 0}, {X: 0, Y: 0}, {X: 0, Y: 0}}
	origY := []int32{0, 200, 400}
	extremeFU := []api.Vector{
		{X: math.MinInt32, Y: math.MinInt32},
		{X: 300, Y: 300},
		{X: math.MaxInt32, Y: math.MaxInt32},
	}
	touched := make([]bool, 3)
	isWeak := make([]bool, 3)
	alignStrongPointsFU(pts, origY, extremeFU, touched, isWeak, edges)

	outCoord := make([]int32, 3)
	touched2 := make([]bool, 3)
	alignStrongPointsAxisFU(outCoord, origY, extremeFU, touched2, isWeak, edges, false)
}

func TestAutofit_LinearTimeNeighborSearchAndSegmentCaps(t *testing.T) {
	// 1. Verify contourYNeighborFinder matches findDistinctNeighborY exhaustively for n > 64.
	const n = 100
	pts := make([]api.Vector, n)
	for i := 0; i < n; i++ {
		y := int32(100)
		if i == 0 || i == 37 || i == 99 {
			y = int32(100 + (i%5+1)*10)
		} else if i%7 == 0 {
			y = 101 // within tolerance <= 2
		}
		pts[i] = api.Vector{X: int32(i * 10), Y: y}
	}
	finder := newContourYNeighborFinder(pts, 0, n)
	for i := 0; i < n; i++ {
		for _, step := range []int{-1, +1} {
			wantY, wantOK := findDistinctNeighborY(pts, 0, n, i, step)
			gotY, gotOK := finder.find(i, step)
			if gotY != wantY || gotOK != wantOK {
				t.Fatalf("idx=%d step=%d: finder=(%d,%v), want=(%d,%v)", i, step, gotY, gotOK, wantY, wantOK)
			}
		}
	}

	// 2. Large 20,000-point flat/duplicate contour completes quickly without O(N^2) hang.
	const bigN = 20000
	dupPts := make([]api.Vector, bigN)
	dupTags := make([]byte, bigN)
	for i := 0; i < bigN; i++ {
		dupPts[i] = api.Vector{X: 100, Y: 100}
		dupTags[i] = 1
	}
	dupPts[bigN-1] = api.Vector{X: 200, Y: 200}
	dupOutline := &core.Outline{Points: dupPts, Tags: dupTags, Contours: []int{bigN - 1}}
	if err := NewLightHinter().Hint(dupOutline, 16); err != nil {
		t.Fatalf("LightHinter on 20k duplicate-point CJK contour failed: %v", err)
	}
	if err := NewLightHinter().HintWithMetrics(dupOutline, 16, &LightFontMetrics{
		BlueZones: []LightBlueZone{{Ref: 0, Shoot: 0, Fitted: 0, IsTop: false}},
	}); err != nil {
		t.Fatalf("LightHinter Latin non-FU on 20k plateau contour failed: %v", err)
	}

	// 3. Zig-zag with > 2,000 horizontal segments triggers segment/edge caps cleanly in AutoHinter & LightHinter.
	const zigPairs = 1500
	zigPts := make([]api.Vector, 0, zigPairs*4)
	zigTags := make([]byte, 0, zigPairs*4)
	for i := 0; i < zigPairs; i++ {
		y := int32(i * 64)
		zigPts = append(zigPts,
			api.Vector{X: 0, Y: y},
			api.Vector{X: 256, Y: y},
			api.Vector{X: 256, Y: y + 32},
			api.Vector{X: 0, Y: y + 32},
		)
		zigTags = append(zigTags, 1, 1, 1, 1)
	}
	zigOutline := &core.Outline{Points: zigPts, Tags: zigTags, Contours: []int{len(zigPts) - 1}}
	if err := NewAutoHinter(nil).Hint(zigOutline, 16); err != nil {
		t.Fatalf("AutoHinter on high-segment zig-zag failed: %v", err)
	}
	if err := NewLightHinter().Hint(zigOutline, 16); err != nil {
		t.Fatalf("LightHinter CJK non-FU on high-segment zig-zag failed: %v", err)
	}
	if err := NewLightHinter().HintWithMetrics(zigOutline, 16, &LightFontMetrics{
		BlueZones: []LightBlueZone{{Ref: 0, Shoot: 0, Fitted: 0, IsTop: false}},
	}); err != nil {
		t.Fatalf("LightHinter Latin non-FU on high-segment zig-zag failed: %v", err)
	}
}

func TestCFFHinter_CapsStemsAndHintMaskSpansDefensively(t *testing.T) {
	const numPts = 2000
	pts := make([]api.Vector, numPts)
	tags := make([]byte, numPts)
	for i := 0; i < numPts; i++ {
		pts[i] = api.Vector{X: int32(i * 64), Y: int32((i % 500) << 6)}
		tags[i] = 1
	}
	outline := &core.Outline{Points: pts, Tags: tags, Contours: []int{numPts - 1}}

	hStems := make([]CFFHStemFU, 2000)
	for i := range hStems {
		hStems[i] = CFFHStemFU{Y: float64(i * 10), DY: 5}
	}
	masks := make([]api.CFFHintMaskSpan, 2000)
	for i := range masks {
		masks[i] = api.CFFHintMaskSpan{PointStart: i, Mask: []byte{0xFF}}
	}

	if err := ScaleAndHintCFFOutline(outline, &CFFHintParams{
		UnitsPerEm: 1000,
		XPPEM:      16,
		YPPEM:      16,
		ApplyHints: true,
		HStems:     hStems,
		HintMasks:  masks,
	}); err != nil {
		t.Fatalf("ScaleAndHintCFFOutline with 2000 stems/masks failed: %v", err)
	}

	// Direct call to buildCF2HintMap16 with > cf2MaxHints stems stays bounded.
	rawStems := make([]cf2Stem16, 2000)
	for i := range rawStems {
		rawStems[i] = cf2Stem16{
			bottomCS16: int32(i * 655360),
			topCS16:    int32(i*655360 + 65536),
			bottomDS0:  int32(i * 65536),
			topDS0:     int32(i*65536 + 65536),
			widthFU:    10,
		}
	}
	blues := cf2Blues16{}
	hmap := buildCF2HintMap16(rawStems, nil, &blues, 65536)
	if len(hmap) > cf2MaxHints*2+4 {
		t.Fatalf("buildCF2HintMap16 produced %d edges, exceeding cap", len(hmap))
	}
}

func TestAutofit_BackwardsContoursNilReceiversEdgeCapAndNonFiniteCFF(t *testing.T) {
	// 1. Nil receiver guards must not panic.
	var nilAuto *AutoHinter
	if err := nilAuto.Hint(&core.Outline{}, 16); err != nil {
		t.Fatalf("nil AutoHinter.Hint err = %v", err)
	}
	var nilLight *LightHinter
	if err := nilLight.Hint(&core.Outline{}, 16); err != nil {
		t.Fatalf("nil LightHinter.Hint err = %v", err)
	}
	if err := nilLight.HintWithStdHW(&core.Outline{}, 16, 64); err != nil {
		t.Fatalf("nil LightHinter.HintWithStdHW err = %v", err)
	}
	if err := nilLight.HintWithMetrics(&core.Outline{}, 16, nil); err != nil {
		t.Fatalf("nil LightHinter.HintWithMetrics err = %v", err)
	}

	// 2. Backwards-reset contour amplification [0, N-1, 0, N-1, ...] stays O(N + C).
	const n = 500
	pts := make([]api.Vector, n)
	origFU := make([]api.Vector, n)
	tags := make([]byte, n)
	for i := 0; i < n; i++ {
		pts[i] = api.Vector{X: int32((i % 20) * 64), Y: int32((i / 20) * 64)}
		origFU[i] = api.Vector{X: int32((i % 20) * 50), Y: int32((i / 20) * 50)}
		tags[i] = 1
	}
	contours := make([]int, 0, 2000)
	for i := 0; i < 1000; i++ {
		contours = append(contours, 0, n-1)
	}
	makeBackOutline := func() *core.Outline {
		return &core.Outline{
			Points:   append([]api.Vector(nil), pts...),
			Tags:     append([]byte(nil), tags...),
			Contours: append([]int(nil), contours...),
		}
	}
	if err := NewAutoHinter(nil).Hint(makeBackOutline(), 16); err != nil {
		t.Fatalf("AutoHinter backwards contours failed: %v", err)
	}
	lh := NewLightHinter()
	if err := lh.Hint(makeBackOutline(), 16); err != nil {
		t.Fatalf("LightHinter backwards contours failed: %v", err)
	}
	if err := lh.HintWithMetrics(makeBackOutline(), 16, &LightFontMetrics{
		BlueZones: []LightBlueZone{{Ref: 0, Shoot: 0, Fitted: 0, IsTop: false}},
	}); err != nil {
		t.Fatalf("LightHinter Latin non-FU backwards contours failed: %v", err)
	}
	if err := lh.HintWithMetrics(makeBackOutline(), 16, &LightFontMetrics{
		BlueZones:  []LightBlueZone{{Ref: 0, Shoot: 0, Fitted: 0, RefFU: 0, ShootFU: 0, IsTop: false}},
		UnitsPerEm: 1000,
		XScaleFix:  65536,
		YScaleFix:  65536,
		OrigFU:     origFU,
	}); err != nil {
		t.Fatalf("LightHinter Latin FU backwards contours failed: %v", err)
	}
	if err := lh.HintWithMetrics(makeBackOutline(), 16, &LightFontMetrics{
		UnitsPerEm: 1000,
		XScaleFix:  65536,
		YScaleFix:  65536,
		OrigFU:     origFU,
	}); err != nil {
		t.Fatalf("LightHinter CJK FU backwards contours failed: %v", err)
	}

	// 3. AutoHinter.detectEdges caps total accumulated edge points.
	ah := NewAutoHinter(nil).(*AutoHinter)
	const manyPts = maxAutofitEdgePoints + 2000
	linePts := make([]api.Vector, manyPts)
	lineTags := make([]byte, manyPts)
	for i := 0; i < manyPts; i++ {
		linePts[i] = api.Vector{X: int32((i % 2) * 128), Y: 64}
		lineTags[i] = 1
	}
	edges := ah.detectEdges(linePts, lineTags, []int{manyPts - 1}, false)
	totalEdgePts := 0
	for _, e := range edges {
		totalEdgePts += len(e.Points)
	}
	if totalEdgePts > maxAutofitEdgePoints {
		t.Fatalf("AutoHinter.detectEdges accumulated %d points, exceeds cap %d", totalEdgePts, maxAutofitEdgePoints)
	}

	// 4. ScaleAndHintCFFOutline rejects non-positive PPEM and sanitizes NaN/Inf Blue params/values/stems.
	cffOutline := &core.Outline{
		Points:   []api.Vector{{X: 100 << 6, Y: 200 << 6}, {X: 500 << 6, Y: 700 << 6}},
		Tags:     []byte{1, 1},
		Contours: []int{1},
	}
	if err := ScaleAndHintCFFOutline(cffOutline, &CFFHintParams{UnitsPerEm: 1000, XPPEM: 0, YPPEM: 16, ApplyHints: true}); err != nil {
		t.Fatalf("ScaleAndHintCFFOutline(XPPEM=0) err = %v", err)
	}
	if cffOutline.Points[0].X != 100<<6 {
		t.Fatalf("ScaleAndHintCFFOutline mutated points with XPPEM=0: %+v", cffOutline.Points[0])
	}
	if err := ScaleAndHintCFFOutline(cffOutline, &CFFHintParams{
		UnitsPerEm: 1000,
		XPPEM:      16,
		YPPEM:      16,
		BlueScale:  math.NaN(),
		BlueShift:  math.Inf(1),
		BlueFuzz:   math.Inf(-1),
		BlueValues: []float64{math.NaN(), 10, math.Inf(1), 20},
		OtherBlues: []float64{-10, math.Inf(-1)},
		HStems:     []CFFHStemFU{{Y: math.NaN(), DY: 50}, {Y: 100, DY: math.Inf(1)}, {Y: 200, DY: 50}},
		ApplyHints: true,
	}); err != nil {
		t.Fatalf("ScaleAndHintCFFOutline with NaN/Inf params failed: %v", err)
	}
}
