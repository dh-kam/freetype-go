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

func TestAutofit_DetectEdgesSpatialBucketBlueZonesCapAndIntOverflowGuards(t *testing.T) {
	// 1. M-7: AutoHinter.detectEdges stays O(N) via spatial buckets even after hitting
	// maxAutofitEdges with tens of thousands of distinct-coordinate segments.
	ah := NewAutoHinter(nil).(*AutoHinter)
	const distinctSegs = 25000
	pts := make([]api.Vector, 0, distinctSegs*2)
	tags := make([]byte, 0, distinctSegs*2)
	for i := 0; i < distinctSegs; i++ {
		y := int32((i - 5000) * 64) // distinct positions >= 64 apart, spanning negative & positive
		pts = append(pts,
			api.Vector{X: 0, Y: y},
			api.Vector{X: 128, Y: y},
		)
		tags = append(tags, 1, 1)
	}
	edges := ah.detectEdges(pts, tags, []int{len(pts) - 1}, false)
	if len(edges) != maxAutofitEdges {
		t.Fatalf("detectEdges len = %d, want %d", len(edges), maxAutofitEdges)
	}

	// Verify spatial bucket merging matches exact earliest-edge linear-scan precedence
	// across negative, zero, and boundary (+/-31, +/-32) positions.
	testPositions := []int32{-33, -2, 0, -1, 30, 31, 32, 63, -65, -64, -34, 15, -17}
	var bucketPts []api.Vector
	var bucketTags []byte
	for _, y := range testPositions {
		bucketPts = append(bucketPts,
			api.Vector{X: 0, Y: y},
			api.Vector{X: 128, Y: y},
			api.Vector{X: 128, Y: y}, // off-curve separator prevents connecting edges
		)
		bucketTags = append(bucketTags, 1, 1, 0)
	}
	bucketEdges := ah.detectEdges(bucketPts, bucketTags, []int{len(bucketPts) - 1}, false)
	// Reference linear-scan oracle.
	var wantEdges []Edge
	for idx, pos := range testPositions {
		p1, p2 := idx*3, idx*3+1
		merged := false
		for j := range wantEdges {
			if absDiff32(wantEdges[j].Pos, pos) < 32 {
				wantEdges[j].Points = append(wantEdges[j].Points, p1, p2)
				merged = true
				break
			}
		}
		if !merged {
			wantEdges = append(wantEdges, Edge{Pos: pos, Points: []int{p1, p2}})
		}
	}
	if len(bucketEdges) != len(wantEdges) {
		t.Fatalf("spatial bucket edges len = %d, want %d", len(bucketEdges), len(wantEdges))
	}
	for i := range wantEdges {
		if bucketEdges[i].Pos != wantEdges[i].Pos || len(bucketEdges[i].Points) != len(wantEdges[i].Points) {
			t.Fatalf("edge[%d] = %+v, want %+v", i, bucketEdges[i], wantEdges[i])
		}
		for k := range wantEdges[i].Points {
			if bucketEdges[i].Points[k] != wantEdges[i].Points[k] {
				t.Fatalf("edge[%d].Points[%d] = %d, want %d", i, k, bucketEdges[i].Points[k], wantEdges[i].Points[k])
			}
		}
	}

	// 2. L-2: AutoHinter.detectStems must not wrap int32 difference on extreme edge positions.
	extremeStems := ah.detectStems([]Edge{
		{Pos: math.MaxInt32, Points: []int{0, 1}},
		{Pos: math.MinInt32 + 100, Points: []int{2, 3}},
	})
	if len(extremeStems) != 0 {
		t.Fatalf("detectStems falsely detected wrapped stem on extreme positions: %+v", extremeStems)
	}

	// 3. L-2: AutoHinter.applySnapping handles extreme MinInt32/MaxInt32 coordinates without overflow.
	extremeSnap := &core.Outline{
		Points: []api.Vector{
			{X: 0, Y: math.MinInt32 + 100},
			{X: 256, Y: math.MinInt32 + 100},
			{X: 256, Y: 0}, // untouched interior point interpolated across huge span
			{X: 256, Y: math.MaxInt32 - 100},
			{X: 0, Y: math.MaxInt32 - 100},
		},
		Tags:     []byte{1, 1, 0, 1, 1},
		Contours: []int{4},
	}
	if err := ah.Hint(extremeSnap, 16); err != nil {
		t.Fatalf("AutoHinter.Hint extreme interpolation failed: %v", err)
	}

	// 4. L-2: BlueZones capped at maxLightBlueZones (64) across all light hinter entrypoints.
	manyBlues := make([]LightBlueZone, 2000)
	for i := range manyBlues {
		manyBlues[i] = LightBlueZone{
			Ref:    int32(i * 64),
			Shoot:  int32(i * 64),
			Fitted: int32(i * 64),
			RefFU:  int32(i * 50),
			IsTop:  i%2 == 1,
		}
	}
	adjZones, _, _, _ := adjustLightMetricsForFreeType(&LightFontMetrics{BlueZones: manyBlues})
	if len(adjZones) > maxLightBlueZones {
		t.Fatalf("adjustLightMetricsForFreeType returned %d zones, want <= %d", len(adjZones), maxLightBlueZones)
	}
	boxOutline := &core.Outline{
		Points:   []api.Vector{{X: 0, Y: 0}, {X: 256, Y: 0}, {X: 256, Y: 512}, {X: 0, Y: 512}},
		Tags:     []byte{1, 1, 1, 1},
		Contours: []int{3},
	}
	lh := NewLightHinter()
	if err := lh.HintWithMetrics(boxOutline, 16, &LightFontMetrics{
		BlueZones:  manyBlues,
		PreScaledY: true,
	}); err != nil {
		t.Fatalf("LightHinter.HintWithMetrics with 2000 blue zones failed: %v", err)
	}
	// Direct calls to matchAFBlueZones / matchAFBlueZonesFU / snapLightEdgesWithBlues also cap at 64.
	afEdges := []afLightEdge{{fpos: 100 * 64, fposFU: 100 * 50, isTop: false}}
	matchAFBlueZones(afEdges, manyBlues, 16, 0, false)
	if afEdges[0].isBlue {
		t.Fatal("matchAFBlueZones matched zone beyond maxLightBlueZones cap")
	}
	afEdgesFU := []afLightEdge{{fposFU: 100 * 50, dir: afDirLeft}}
	matchAFBlueZonesFU(afEdgesFU, manyBlues, 1000, 65536, afDirRight)
	if afEdgesFU[0].isBlue {
		t.Fatal("matchAFBlueZonesFU matched zone beyond maxLightBlueZones cap")
	}
	_ = snapLightEdgesWithBlues([]lightEdge{{origY: 100 * 64, minY: 100 * 64, maxY: 100 * 64, flatWeight: 100}}, 64, manyBlues)

	// 5. L-2: detectHorizontalFeatures midpoint must not overflow int32 near MaxInt32/MinInt32.
	feats := detectHorizontalFeatures(
		[]api.Vector{
			{X: 0, Y: math.MaxInt32},
			{X: 200, Y: math.MaxInt32 - 2},
			{X: 200, Y: math.MaxInt32 - 200},
		},
		[]byte{1, 1, 1},
		[]int{2},
	)
	if len(feats) == 0 || feats[0].y != math.MaxInt32-1 {
		t.Fatalf("detectHorizontalFeatures near MaxInt32 = %+v, want y=%d", feats, math.MaxInt32-1)
	}

	// 6. L-2: linkAFCJKSegmentsAxis overlap == math.MaxInt32 must not wrap overlap+1 negative.
	cjkSegs := []afLightSeg{
		{pos: 0, minX: 0, maxX: math.MaxInt32, isTop: false, link: -1, serif: -1},
		{pos: 64, minX: 0, maxX: math.MaxInt32, isTop: true, link: -1, serif: -1},
	}
	linkAFCJKSegmentsAxis(cjkSegs, 16, false, 1000)
	if cjkSegs[0].link != 1 || cjkSegs[0].linkScore < 0 {
		t.Fatalf("linkAFCJKSegmentsAxis with MaxInt32 overlap produced link=%d score=%d", cjkSegs[0].link, cjkSegs[0].linkScore)
	}

	// 7. L-2: afReloadPointsFU with upm == math.MaxInt32 and linkAFHorizontalSegments with size == math.MaxInt32.
	_, _, isWeak := afReloadPointsFU(
		[]api.Vector{{X: 0, Y: 0}},
		[]byte{1},
		[]int{0},
		math.MaxInt32,
	)
	if len(isWeak) != 1 || !isWeak[0] {
		t.Fatalf("afReloadPointsFU(upm=MaxInt32) wrapped nearLimit: isWeak=%v", isWeak)
	}
	latinSegs := []afLightSeg{
		{pos: 0, minX: 0, maxX: 1000, isTop: false, link: -1, serif: -1},
		{pos: 64, minX: 0, maxX: 1000, isTop: true, link: -1, serif: -1},
	}
	linkAFHorizontalSegments(latinSegs, 256, 128, 8, math.MaxInt32)
	if latinSegs[0].link != 1 || latinSegs[0].linkScore < 0 {
		t.Fatalf("linkAFHorizontalSegments(size=MaxInt32) wrapped score: link=%d score=%d", latinSegs[0].link, latinSegs[0].linkScore)
	}
}

func TestAutofit_ApplySnappingAndLightHinterInt32OverflowGuards(t *testing.T) {
	// 2C-3: AutoHinter.applySnapping Steps 1 & 2 must saturate instead of wrapping int32.
	ah := NewAutoHinter(nil).(*AutoHinter)
	snapPts := []api.Vector{
		{X: 0, Y: math.MaxInt32 - 140},  // stem1 e1
		{X: 128, Y: math.MaxInt32 - 12}, // stem1 e2 (+128 pushes past MaxInt32)
		{X: 0, Y: math.MinInt32 + 64},   // stem2 e1
		{X: 128, Y: math.MinInt32},      // stem2 e2 (-128 pushes below MinInt32)
		{X: 0, Y: math.MaxInt32 - 10},   // unpaired Step 2 edge (+32 wraps without int64)
	}
	origSnapPts := append([]api.Vector(nil), snapPts...)
	snapEdges := []Edge{
		{Pos: math.MaxInt32 - 140, Points: []int{0}},
		{Pos: math.MaxInt32 - 12, Points: []int{1}},
		{Pos: math.MinInt32 + 64, Points: []int{2}},
		{Pos: math.MinInt32, Points: []int{3}},
		{Pos: math.MaxInt32 - 10, Points: []int{4}},
	}
	snapStems := []Stem{
		{E1: 0, E2: 1, Width: 128},
		{E1: 2, E2: 3, Width: 128},
	}
	ah.applySnapping(snapPts, origSnapPts, []int{4}, snapEdges, snapStems, false)
	if snapPts[0].Y < 0 || snapPts[1].Y != math.MaxInt32 {
		t.Fatalf("applySnapping stem near MaxInt32 wrapped: p0=%d p1=%d", snapPts[0].Y, snapPts[1].Y)
	}
	if snapPts[2].Y > 0 || snapPts[3].Y != math.MinInt32 {
		t.Fatalf("applySnapping stem near MinInt32 wrapped: p2=%d p3=%d", snapPts[2].Y, snapPts[3].Y)
	}
	if snapPts[4].Y != math.MaxInt32 {
		t.Fatalf("applySnapping Step 2 edge near MaxInt32 wrapped: p4=%d, want %d", snapPts[4].Y, math.MaxInt32)
	}

	// 2C-4a: detectHorizontalFeatures extremum dx/dy/span must not overflow int32.
	extFeats := detectHorizontalFeatures(
		[]api.Vector{
			{X: math.MinInt32, Y: 0},
			{X: math.MaxInt32, Y: 100}, // curved local max with dxPrev/dxNext > MaxInt32
			{X: math.MinInt32, Y: 0},
		},
		[]byte{0, 1, 0},
		[]int{2},
	)
	if len(extFeats) != 1 || extFeats[0].weight != math.MaxInt32 {
		t.Fatalf("detectHorizontalFeatures extremum overflowed: %+v", extFeats)
	}

	// 2C-4b: clusterHorizontalEdges must not falsely merge MinInt32/MaxInt32 edges
	// and must not wrap totalWeight/flatWeight negative when summing MaxInt32 weights.
	disjoint := clusterHorizontalEdges([]lightFeature{
		{y: math.MinInt32, weight: math.MaxInt32, kind: lightFeatureFlat, isTop: false},
		{y: math.MaxInt32, weight: math.MaxInt32, kind: lightFeatureFlat, isTop: true},
	})
	if len(disjoint) != 2 {
		t.Fatalf("clusterHorizontalEdges falsely merged MinInt32 and MaxInt32: %+v", disjoint)
	}
	merged := clusterHorizontalEdges([]lightFeature{
		{y: math.MaxInt32 - 10, weight: math.MaxInt32, kind: lightFeatureFlat, isTop: true},
		{y: math.MaxInt32 - 5, weight: math.MaxInt32, kind: lightFeatureFlat, isTop: true},
		{y: math.MaxInt32, weight: math.MaxInt32, kind: lightFeatureFlat, isTop: true},
	})
	if len(merged) != 1 {
		t.Fatalf("expected 1 merged edge, got %+v", merged)
	}
	wantW := int64(3) * int64(math.MaxInt32)
	if merged[0].totalWeight != wantW || merged[0].flatWeight != wantW {
		t.Fatalf("merged weights = (%d, %d), want (%d, %d)", merged[0].totalWeight, merged[0].flatWeight, wantW, wantW)
	}
	if merged[0].origY < math.MaxInt32-10 || merged[0].origY > math.MaxInt32 {
		t.Fatalf("merged origY overflowed: %d", merged[0].origY)
	}

	// 2C-4c: snapLightEdgesWithBlues must compute w in int64 without false pairing or score wrap.
	snappedEdges := snapLightEdgesWithBlues([]lightEdge{
		{origY: math.MinInt32, minY: math.MinInt32, maxY: math.MinInt32, totalWeight: wantW, flatWeight: wantW, bottomVotes: 1},
		{origY: 100, minY: 100, maxY: 100, totalWeight: wantW, flatWeight: wantW, topVotes: 1},
	}, 64, nil)
	if len(snappedEdges) == 0 {
		t.Fatal("expected at least one snapped edge")
	}

	// 2C-4d: applyLightYInterpolation widens spans/offsets and clamps outputs safely.
	interpPts := []api.Vector{
		{X: 0, Y: math.MinInt32},
		{X: 0, Y: math.MinInt32 + 10},
		{X: 0, Y: 0},
		{X: 0, Y: math.MaxInt32 - 10},
		{X: 0, Y: math.MaxInt32},
	}
	applyLightYInterpolation(interpPts, []snappedYEdge{
		{origY: math.MinInt32 + 100, snappedY: math.MinInt32},
		{origY: math.MaxInt32 - 100, snappedY: math.MaxInt32},
	})
	if interpPts[0].Y != math.MinInt32 || interpPts[1].Y != math.MinInt32 {
		t.Fatalf("applyLightYInterpolation underflowed lower tail: %d, %d", interpPts[0].Y, interpPts[1].Y)
	}
	if interpPts[3].Y != math.MaxInt32 || interpPts[4].Y != math.MaxInt32 {
		t.Fatalf("applyLightYInterpolation overflowed upper tail: %d, %d", interpPts[3].Y, interpPts[4].Y)
	}
	if interpPts[2].Y < -2 || interpPts[2].Y > 2 {
		t.Fatalf("applyLightYInterpolation midpoint = %d, want ~0", interpPts[2].Y)
	}

	// 2C-4e: afComputeDir must not wrap 14*ady or 14*adx in int32.
	if got := afComputeDir(1, 200_000_000); got != afDirUp {
		t.Fatalf("afComputeDir(1, 200M) = %v, want afDirUp", got)
	}
	if got := afComputeDir(200_000_000, 1); got != afDirRight {
		t.Fatalf("afComputeDir(200M, 1) = %v, want afDirRight", got)
	}
	if got := afComputeDir(1, math.MinInt32); got != afDirDown {
		t.Fatalf("afComputeDir(1, MinInt32) = %v, want afDirDown", got)
	}
	if got := afComputeDir(math.MinInt32, 1); got != afDirLeft {
		t.Fatalf("afComputeDir(MinInt32, 1) = %v, want afDirLeft", got)
	}

	// 2C-4f: linkAFHorizontalSegmentsFU with upm=MaxInt32, huge overlap, and reversed extreme posFU.
	latinFUSegs := []afLightSeg{
		{posFU: math.MinInt32, minX: math.MinInt32, maxX: math.MaxInt32, dir: afDirRight, link: -1, serif: -1},
		{posFU: math.MinInt32 + 100, minX: math.MinInt32, maxX: math.MaxInt32, dir: afDirLeft, link: -1, serif: -1},
		{posFU: math.MaxInt32, minX: math.MinInt32, maxX: math.MaxInt32, dir: afDirRight, link: -1, serif: -1},
	}
	linkAFHorizontalSegmentsFU(latinFUSegs, math.MaxInt32, 200, afDirRight)
	if latinFUSegs[0].link != 1 || latinFUSegs[1].link != 0 {
		t.Fatalf("linkAFHorizontalSegmentsFU failed with extreme overlap/upm: seg0=%+v seg1=%+v", latinFUSegs[0], latinFUSegs[1])
	}
	if latinFUSegs[2].link == 1 {
		t.Fatalf("linkAFHorizontalSegmentsFU falsely linked reversed MaxInt32->MinInt32+100: seg2=%+v", latinFUSegs[2])
	}

	// 2C-4g: linkAFCJKSegmentsFU with upm=MaxInt32, huge overlap, and reversed extreme posFU.
	cjkFUSegs := []afLightSeg{
		{posFU: math.MinInt32, minX: math.MinInt32, maxX: math.MaxInt32, dir: afDirRight, link: -1, serif: -1},
		{posFU: math.MinInt32 + 100, minX: math.MinInt32, maxX: math.MaxInt32, dir: afDirLeft, link: -1, serif: -1},
		{posFU: math.MaxInt32, minX: math.MinInt32, maxX: math.MaxInt32, dir: afDirRight, link: -1, serif: -1},
	}
	linkAFCJKSegmentsFU(cjkFUSegs, math.MaxInt32, 65536, afDirRight)
	if cjkFUSegs[0].link != 1 || cjkFUSegs[1].link != 0 {
		t.Fatalf("linkAFCJKSegmentsFU failed with extreme overlap/upm: seg0=%+v seg1=%+v", cjkFUSegs[0], cjkFUSegs[1])
	}
	if cjkFUSegs[2].link == 1 {
		t.Fatalf("linkAFCJKSegmentsFU falsely linked reversed MaxInt32->MinInt32+100: seg2=%+v", cjkFUSegs[2])
	}

	// 2C-4h: Latin non-FU path with huge size must not wrap nearLimit or isNearDist.
	bigSizeOutline := &core.Outline{
		Points: []api.Vector{
			{X: math.MinInt32, Y: 0},
			{X: math.MaxInt32, Y: 0},
			{X: math.MaxInt32, Y: 256},
			{X: math.MinInt32, Y: 256},
		},
		Tags:     []byte{1, 1, 1, 1},
		Contours: []int{3},
	}
	if err := NewLightHinter().HintWithMetrics(bigSizeOutline, math.MaxInt32, &LightFontMetrics{
		BlueZones:  []LightBlueZone{{Ref: 0, Shoot: 0, Fitted: 0, IsTop: false}},
		PreScaledY: true,
	}); err != nil {
		t.Fatalf("LightHinter Latin non-FU with size=MaxInt32 failed: %v", err)
	}
}
