package type1

import (
	"encoding/hex"
	"fmt"
	"testing"

	"github.com/dh-kam/freetype-go/api"
)

func TestBuildHintContextScalesStemsAndPrivateHints(t *testing.T) {
	font := &Font{
		StdHW:            []float64{12},
		StdVW:            []float64{10},
		StemSnapH:        []float64{12, 14},
		StemSnapV:        []float64{10, 20},
		BlueValues:       []float64{-20, 0, 480, 500},
		OtherBlues:       []float64{-200, -180},
		BlueScale:        0.039625,
		HasBlueScale:     true,
		BlueShift:        7,
		HasBlueShift:     true,
		BlueFuzz:         1,
		HasBlueFuzz:      true,
		ForceBold:        true,
		HasForceBold:     true,
		LanguageGroup:    1,
		HasLanguageGroup: true,
	}
	result := &CharStringResult{
		Hints: []CharStringHint{
			{
				Kind:     CharStringHintStem,
				Operator: "hstem",
				Stems: []CharStringStemHint{
					{Orientation: CharStringStemHorizontal, Position: 20, Width: 12},
				},
			},
			{
				Kind:     CharStringHintStem,
				Operator: "vstem",
				Stems: []CharStringStemHint{
					{Orientation: CharStringStemVertical, Position: 11, Width: 10},
				},
			},
		},
	}

	context := BuildHintContext(font, result, 32<<16, 64<<16)
	if got, want := len(context.Stems), 2; got != want {
		t.Fatalf("stem count = %d, want %d", got, want)
	}
	hstem := context.Stems[0]
	if hstem.DesignMin != 20*64 || hstem.DesignMax != 32*64 || hstem.ScaledMin != 20*64 || hstem.ScaledMax != 32*64 {
		t.Fatalf("hstem edges = %+v, want design/scaled 20..32 font units", hstem)
	}
	if !hstem.PrivateWidthMatch {
		t.Fatalf("hstem PrivateWidthMatch = false, want true")
	}
	vstem := context.Stems[1]
	if vstem.DesignMin != 11*64 || vstem.DesignMax != 21*64 || vstem.ScaledMin != 11*32 || vstem.ScaledMax != 21*32 {
		t.Fatalf("vstem edges = %+v, want design 11..21 and scaled half-size", vstem)
	}
	if vstem.ScaledWidth != 10*32 || !vstem.PrivateWidthMatch {
		t.Fatalf("vstem width/match = %d/%v, want %d/true", vstem.ScaledWidth, vstem.PrivateWidthMatch, 10*32)
	}
	if got, want := len(context.Private.StdVW), 1; got != want {
		t.Fatalf("StdVW count = %d, want %d", got, want)
	}
	if context.Private.StdVW[0] != (ScaledHintMetric{Design: 10, Scaled: 10 * 32}) {
		t.Fatalf("StdVW[0] = %+v, want design 10 scaled %d", context.Private.StdVW[0], 10*32)
	}
	if got, want := len(context.Private.BlueValues), 2; got != want {
		t.Fatalf("BlueValues zones = %d, want %d", got, want)
	}
	if context.Private.BlueValues[0] != (ScaledHintZone{DesignMin: -20, DesignMax: 0, ScaledMin: -20 * 64, ScaledMax: 0}) {
		t.Fatalf("BlueValues[0] = %+v, want -20..0", context.Private.BlueValues[0])
	}
	if !context.Private.HasBlueScale || !context.Private.HasBlueShift || !context.Private.HasBlueFuzz || !context.Private.HasForceBold || !context.Private.HasLanguageGroup {
		t.Fatalf("private scalar hint flags not preserved: %+v", context.Private)
	}
}

func TestType1HintingSnapsExactStemEdgesOnlyWhenHintedAndScaled(t *testing.T) {
	loaded, err := NewLoader(nil).LoadFace(type1TestStream{data: testType1HintedStemPFA()})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	if err := loaded.SetPixelSizes(500, 500); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}
	gid, err := loaded.GetGlyphIndex('A')
	if err != nil {
		t.Fatalf("GetGlyphIndex failed: %v", err)
	}

	noHintSlot, err := loaded.LoadGlyph(gid, api.LoadNoHinting)
	if err != nil {
		t.Fatalf("LoadGlyph no-hinting failed: %v", err)
	}
	wantNoHint := []api.Vector{
		{X: 0, Y: 11 * 32},
		{X: 50 * 32, Y: 11 * 32},
		{X: 50 * 32, Y: 21 * 32},
		{X: 0, Y: 21 * 32},
	}
	if points := noHintSlot.GetOutline().GetPoints(); !vectorsEqual(points, wantNoHint) {
		t.Fatalf("LoadNoHinting points = %+v, want %+v", points, wantNoHint)
	}

	noScaleSlot, err := loaded.LoadGlyph(gid, api.LoadNoScale)
	if err != nil {
		t.Fatalf("LoadGlyph no-scale failed: %v", err)
	}
	wantNoScale := []api.Vector{
		{X: 0, Y: 11 * 64},
		{X: 50 * 64, Y: 11 * 64},
		{X: 50 * 64, Y: 21 * 64},
		{X: 0, Y: 21 * 64},
	}
	if points := noScaleSlot.GetOutline().GetPoints(); !vectorsEqual(points, wantNoScale) {
		t.Fatalf("LoadNoScale points = %+v, want %+v", points, wantNoScale)
	}

	// FreeType's Adobe cf2 Type 1 hinter aligns horizontal stems (Y axis) to
	// the pixel grid while preserving scaled stem width (5.5px..10.5px -> 6px..11px).
	hintedSlot, err := loaded.LoadGlyph(gid, api.LoadDefault)
	if err != nil {
		t.Fatalf("LoadGlyph hinted failed: %v", err)
	}
	wantHinted := []api.Vector{
		{X: 0, Y: 6 * 64},
		{X: 50 * 32, Y: 6 * 64},
		{X: 50 * 32, Y: 11 * 64},
		{X: 0, Y: 11 * 64},
	}
	if points := hintedSlot.GetOutline().GetPoints(); !vectorsEqual(points, wantHinted) {
		t.Fatalf("hinted points = %+v, want %+v", points, wantHinted)
	}
}

func testType1HintedStemPFA() []byte {
	notdef := encryptedTestCharString(t1prog(t1nums(0, 500), t1ops(13, 14)), 4)
	glyph := encryptedTestCharString(
		t1prog(
			t1nums(0, 500), t1ops(13),
			t1nums(11, 10), t1ops(1), // hstem at y=11..21
			t1nums(0, 11), t1ops(21),
			t1nums(50, 0, 0, 10, -50, 0), t1ops(5),
			t1ops(9, 14),
		),
		4,
	)

	private := []byte(`/Private 10 dict dup begin
/lenIV 4 def
/StdHW [10] def
/StemSnapH [10] def
/CharStrings 2 dict dup begin
/.notdef `)
	private = append(private, []byte(fmt.Sprintf("%d RD ", len(notdef)))...)
	private = append(private, notdef...)
	private = append(private, []byte(` ND
/A `)...)
	private = append(private, []byte(fmt.Sprintf("%d RD ", len(glyph)))...)
	private = append(private, glyph...)
	private = append(private, []byte(` ND
end
end
`)...)

	pfa := []byte(`%!PS-AdobeFont-1.0: HintedStem 1.0
/FontName /HintedStem def
/FontMatrix [0.001 0 0 0.001 0 0] readonly def
/FontBBox [0 0 100 100] readonly def
/Encoding 256 array
dup 65 /A put
readonly def
currentfile eexec
`)
	pfa = append(pfa, []byte(hex.EncodeToString(encryptedEexecForTest(private)))...)
	pfa = append(pfa, []byte("\n0000000000000000\ncleartomark\n")...)
	return pfa
}

func TestType1HintingBlueZonesOvershootSuppressionAndInterpolation(t *testing.T) {
	// Font with baseline overshoot [-14..0], x-height [450..460], cap-height [662..676].
	notdef := encryptedTestCharString(t1prog(t1nums(0, 500), t1ops(13, 14)), 4)
	// Glyph with bottom stem in baseline overshoot (-10..40), top stem in x-height (440..460),
	// and an intermediate midpoint at y=240.
	glyph := encryptedTestCharString(
		t1prog(
			t1nums(0, 500), t1ops(13),
			t1nums(-10, 50), t1ops(1),
			t1nums(440, 20), t1ops(1),
			t1nums(0, -10), t1ops(21),
			t1nums(100, 250, 0, 220, -100, 0), t1ops(5),
			t1ops(9, 14),
		),
		4,
	)

	private := []byte(`/Private 12 dict dup begin
/lenIV 4 def
/BlueValues [-14 0 450 460 662 676] def
/OtherBlues [-220 -200] def
/BlueScale 0.039625 def
/BlueShift 7 def
/BlueFuzz 1 def
/StdHW [50] def
/CharStrings 2 dict dup begin
/.notdef `)
	private = append(private, []byte(fmt.Sprintf("%d RD ", len(notdef)))...)
	private = append(private, notdef...)
	private = append(private, []byte(` ND
/a `)...)
	private = append(private, []byte(fmt.Sprintf("%d RD ", len(glyph)))...)
	private = append(private, glyph...)
	private = append(private, []byte(` ND
end
end
`)...)

	pfa := []byte(`%!PS-AdobeFont-1.0: BlueHintTest 1.0
/FontName /BlueHintTest def
/FontMatrix [0.001 0 0 0.001 0 0] readonly def
/FontBBox [0 -250 600 700] readonly def
/Encoding StandardEncoding def
currentfile eexec
`)
	pfa = append(pfa, []byte(hex.EncodeToString(encryptedEexecForTest(private)))...)
	pfa = append(pfa, []byte("\n0000000000000000\ncleartomark\n")...)

	loaded, err := NewLoader(nil).LoadFace(type1TestStream{data: pfa})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	gid, err := loaded.GetGlyphIndex('a')
	if err != nil {
		t.Fatalf("GetGlyphIndex failed: %v", err)
	}

	// At 12px (scale 0.012 < BlueScale 0.039625): overshoot is suppressed and
	// x-height boost snaps 450..460 to 6px (384) and baseline -10 to 0px (0).
	if err := loaded.SetPixelSizes(12, 12); err != nil {
		t.Fatalf("SetPixelSizes(12) failed: %v", err)
	}
	slot12, err := loaded.LoadGlyph(gid, api.LoadDefault)
	if err != nil {
		t.Fatalf("LoadGlyph(12) failed: %v", err)
	}
	pts12 := slot12.GetOutline().GetPoints()
	if pts12[0].Y != 0 {
		t.Fatalf("12px baseline overshoot Y = %d, want 0 (suppressed)", pts12[0].Y)
	}
	if pts12[2].Y != 6*64 {
		t.Fatalf("12px x-height overshoot Y = %d, want %d (boosted 6px)", pts12[2].Y, 6*64)
	}
	if pts12[1].Y <= pts12[0].Y || pts12[1].Y >= pts12[2].Y {
		t.Fatalf("12px interpolated midpoint Y = %d not strictly between %d and %d", pts12[1].Y, pts12[0].Y, pts12[2].Y)
	}

	// At 60px (scale 0.060 >= BlueScale 0.039625): overshoot is active!
	// Baseline overshoot -10 >= BlueShift 7 -> snaps to -1px (-64).
	if err := loaded.SetPixelSizes(60, 60); err != nil {
		t.Fatalf("SetPixelSizes(60) failed: %v", err)
	}
	slot60, err := loaded.LoadGlyph(gid, api.LoadDefault)
	if err != nil {
		t.Fatalf("LoadGlyph(60) failed: %v", err)
	}
	pts60 := slot60.GetOutline().GetPoints()
	if pts60[0].Y != -64 {
		t.Fatalf("60px active overshoot Y = %d, want -64 (-1px via BlueShift)", pts60[0].Y)
	}
}

func TestType1HintingSubstitutionAndGhostStems(t *testing.T) {
	// Subr 0: hint replacement helper (`1 3 callothersubr pop callsubr return`)
	// Subr 1: replacement stem at y=200..220 (no top blue stem)
	subr0 := encryptedTestCharString(t1prog(t1nums(1, 3), t1ops(12, 16, 12, 17, 10, 11)), 4)
	subr1 := encryptedTestCharString(t1prog(t1nums(-10, -21), t1ops(1, 11)), 4) // bottom ghost stem at -10
	notdef := encryptedTestCharString(t1prog(t1nums(0, 500), t1ops(13, 14)), 4)
	glyph := encryptedTestCharString(
		t1prog(
			t1nums(0, 500), t1ops(13),
			t1nums(-10, -21), t1ops(1), // bottom ghost stem
			t1nums(460, -20), t1ops(1), // top ghost stem in x-height blue zone
			t1nums(0, -10), t1ops(21),
			t1nums(0, 470), t1ops(5), // y=460 under group 0 -> snapped to 384 (6px at 12px)
			t1nums(1, 0), t1ops(10), // replace hints via subr 0 -> subr 1 (only bottom ghost, no top stem!)
			t1nums(100, 0), t1ops(5), // y=460 under group 1 -> shifted only by bottom ghost (+8), NOT snapped to 384!
			t1ops(9, 14),
		),
		4,
	)

	private := []byte(fmt.Sprintf(`/Private 12 dict dup begin
/lenIV 4 def
/BlueValues [-14 0 450 460] def
/BlueScale 0.039625 def
/Subrs 2 array
dup 0 %d RD `, len(subr0)))
	private = append(private, subr0...)
	private = append(private, []byte(fmt.Sprintf(` NP
dup 1 %d RD `, len(subr1)))...)
	private = append(private, subr1...)
	private = append(private, []byte(fmt.Sprintf(` NP
/CharStrings 2 dict dup begin
/.notdef %d RD `, len(notdef)))...)
	private = append(private, notdef...)
	private = append(private, []byte(fmt.Sprintf(` ND
/A %d RD `, len(glyph)))...)
	private = append(private, glyph...)
	private = append(private, []byte(` ND
end
end
`)...)

	pfa := []byte(`%!PS-AdobeFont-1.0: HintSubGhost 1.0
/FontName /HintSubGhost def
/FontMatrix [0.001 0 0 0.001 0 0] readonly def
/FontBBox [0 -20 500 500] readonly def
/Encoding StandardEncoding def
currentfile eexec
`)
	pfa = append(pfa, []byte(hex.EncodeToString(encryptedEexecForTest(private)))...)
	pfa = append(pfa, []byte("\n0000000000000000\ncleartomark\n")...)

	loaded, err := NewLoader(nil).LoadFace(type1TestStream{data: pfa})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	if err := loaded.SetPixelSizes(12, 12); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}
	gid, _ := loaded.GetGlyphIndex('A')
	slot, err := loaded.LoadGlyph(gid, api.LoadDefault)
	if err != nil {
		t.Fatalf("LoadGlyph failed: %v", err)
	}
	pts := slot.GetOutline().GetPoints()
	if len(pts) != 3 {
		t.Fatalf("point count = %d, want 3", len(pts))
	}
	// pt[0]: y=-10 captured by bottom ghost stem -> 0
	if pts[0].Y != 0 {
		t.Fatalf("pt[0].Y = %d, want 0", pts[0].Y)
	}
	// pt[1]: y=460 under group 0 captured by top ghost stem -> 384 (6px)
	if pts[1].Y != 6*64 {
		t.Fatalf("pt[1].Y = %d, want %d", pts[1].Y, 6*64)
	}
	// pt[2]: y=460 under group 1 (after OtherSubr 3 replaced hints, removing top ghost)
	// maps to 0 + (460 - (-10)) * yScale16 = 470 * 786 >> 10 = 360.
	if pts[2].Y == pts[1].Y || pts[2].Y != 360 {
		t.Fatalf("pt[2].Y after hint substitution = %d, want 360 (distinct from group 0 %d)", pts[2].Y, pts[1].Y)
	}
}

func TestType1HintingFamilyBluesAlignment(t *testing.T) {
	// Font has BlueValues [-14 0 448 458], FamilyBlues [-14 0 470 480].
	// At 12px (yScale16 = 786): |470-448| * 786 / 65536 = 0.264 px < 1.0 px -> aligns to FamilyBlues!
	font := &Font{
		BlueValues:  []float64{-14, 0, 448, 458},
		FamilyBlues: []float64{-14, 0, 470, 480},
		BlueScale:   0.039625,
		HasBlueScale: true,
	}
	yScale16 := type1Scale26Dot6To16Dot16(50332) // 12px at 1000 upem -> 786
	bz := buildType1BlueZones(font, yScale16)
	if len(bz.zones) != 2 {
		t.Fatalf("zones = %d, want 2", len(bz.zones))
	}
	// 470 * 786 = 369420 (5.637 px) + boost (0.418) = 6.055 px -> rounds to 6 px (6<<16).
	if got, want := bz.zones[1].dsFlat, int64(6<<16); got != want {
		t.Fatalf("FamilyBlues aligned dsFlat = %d, want %d", got, want)
	}
}
