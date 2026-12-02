package type1

import (
	"encoding/hex"
	"fmt"
	"math"
	"testing"

	"github.com/dh-kam/freetype-go/api"
)

func TestParseAndEvaluateMultipleMastersTwoAxisFont(t *testing.T) {
	pfa := testMultipleMastersTwoAxisPFA()
	font, err := ParseFont(pfa)
	if err != nil {
		t.Fatalf("ParseFont MM failed: %v", err)
	}
	if !font.IsMultipleMasters() {
		t.Fatal("IsMultipleMasters = false, want true")
	}
	mm := font.MultipleMasters
	if mm.NumDesigns != 4 || mm.NumAxes != 2 {
		t.Fatalf("MM designs/axes = %d/%d, want 4/2", mm.NumDesigns, mm.NumAxes)
	}
	if len(mm.AxisTypes) != 2 || mm.AxisTypes[0] != "Weight" || mm.AxisTypes[1] != "Width" {
		t.Fatalf("AxisTypes = %v, want [Weight Width]", mm.AxisTypes)
	}
	if len(mm.DesignMap) != 2 || len(mm.DesignMap[0]) != 2 || len(mm.DesignMap[1]) != 2 {
		t.Fatalf("DesignMap = %+v, want 2 axes with 2 points each", mm.DesignMap)
	}
	// Default WeightVector = [0.25 0.25 0.25 0.25] -> FontBBox[2] blends [500 700 600 800] = 650.
	if math.Abs(font.FontBBox[2]-650) > 1e-6 {
		t.Fatalf("default blended FontBBox[2] = %v, want 650", font.FontBBox[2])
	}
	// Default blended StdHW blends [40 120 40 120] = 80.
	if len(font.StdHW) != 1 || math.Abs(font.StdHW[0]-80) > 1e-6 {
		t.Fatalf("default blended StdHW = %v, want [80]", font.StdHW)
	}

	loaded, err := NewLoader(nil).LoadFace(type1TestStream{data: pfa})
	if err != nil {
		t.Fatalf("LoadFace MM failed: %v", err)
	}
	face := loaded.(*Face)
	if !face.IsMultipleMasters() {
		t.Fatal("face.IsMultipleMasters = false, want true")
	}
	gid, err := face.GetGlyphIndex('A')
	if err != nil || gid != 1 {
		t.Fatalf("GetGlyphIndex('A') = (%d, %v), want (1, nil)", gid, err)
	}

	// Default weights [0.25, 0.25, 0.25, 0.25]:
	// Advance blends base=500 + w1*100 + w2*200 + w3*300 = 500 + 25 + 50 + 75 = 650.
	// Width of rectangle blends base=100 + w1*40 + w2*60 + w3*100 = 100 + 10 + 15 + 25 = 150.
	// Height blends base=400 + w1*0 + w2*40 + w3*40 = 400 + 0 + 10 + 10 = 420.
	slot, err := face.LoadGlyph(gid, api.LoadNoScale)
	if err != nil {
		t.Fatalf("LoadGlyph default MM failed: %v", err)
	}
	pts := slot.GetOutline().GetPoints()
	wantDefault := []api.Vector{
		{X: 0, Y: 0},
		{X: 150 * 64, Y: 0},
		{X: 150 * 64, Y: 420 * 64},
		{X: 0, Y: 420 * 64},
	}
	if !vectorsEqual(pts, wantDefault) {
		t.Fatalf("default MM points = %+v, want %+v", pts, wantDefault)
	}
	metrics, _ := api.GetGlyphSlotMetrics(slot)
	if metrics.HoriAdvance != 650*64 {
		t.Fatalf("default MM advance = %d, want %d", metrics.HoriAdvance, 650*64)
	}

	// Set design coordinates: Weight=900 (u=1.0), Width=75 (u=0.0) -> master 1: weights [0, 1, 0, 0]!
	if err := face.SetDesignCoordinates([]float64{900, 75}); err != nil {
		t.Fatalf("SetDesignCoordinates failed: %v", err)
	}
	w := face.WeightVector()
	wantW := []float64{0, 1, 0, 0}
	for i := range wantW {
		if math.Abs(w[i]-wantW[i]) > 1e-9 {
			t.Fatalf("WeightVector = %v, want %v", w, wantW)
		}
	}
	slotM1, err := face.LoadGlyph(gid, api.LoadNoScale)
	if err != nil {
		t.Fatalf("LoadGlyph master 1 failed: %v", err)
	}
	// Master 1: advance = 500+100=600, width = 100+40=140, height = 400+0=400.
	wantM1 := []api.Vector{
		{X: 0, Y: 0},
		{X: 140 * 64, Y: 0},
		{X: 140 * 64, Y: 400 * 64},
		{X: 0, Y: 400 * 64},
	}
	if got := slotM1.GetOutline().GetPoints(); !vectorsEqual(got, wantM1) {
		t.Fatalf("master 1 points = %+v, want %+v", got, wantM1)
	}
	m1Metrics, _ := api.GetGlyphSlotMetrics(slotM1)
	if m1Metrics.HoriAdvance != 600*64 {
		t.Fatalf("master 1 advance = %d, want %d", m1Metrics.HoriAdvance, 600*64)
	}

	// Set normalized blend coordinates [1.0, 1.0] -> master 3: weights [0, 0, 0, 1]!
	if err := face.SetBlendCoordinates([]float64{1.0, 1.0}); err != nil {
		t.Fatalf("SetBlendCoordinates failed: %v", err)
	}
	slotM3, err := face.LoadGlyph(gid, api.LoadNoScale)
	if err != nil {
		t.Fatalf("LoadGlyph master 3 failed: %v", err)
	}
	// Master 3: advance = 500+300=800, width = 100+100=200, height = 400+40=440.
	wantM3 := []api.Vector{
		{X: 0, Y: 0},
		{X: 200 * 64, Y: 0},
		{X: 200 * 64, Y: 440 * 64},
		{X: 0, Y: 440 * 64},
	}
	if got := slotM3.GetOutline().GetPoints(); !vectorsEqual(got, wantM3) {
		t.Fatalf("master 3 points = %+v, want %+v", got, wantM3)
	}

	// Verify blended Private BlueValues also drive hinted Y alignment when changing masters!
	// Master 0 top blue zone is [400 410], Master 3 top blue zone is [440 450].
	// At 12px: 400*0.012+boost(0.418)=5.218 -> 5px (320); 440*0.012+boost(0.418)=5.698 -> 6px (384).
	if err := face.SetPixelSizes(12, 12); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}
	if err := face.SetWeightVector([]float64{1, 0, 0, 0}); err != nil {
		t.Fatalf("SetWeightVector master 0 failed: %v", err)
	}
	hintedM0, err := face.LoadGlyph(gid, api.LoadDefault)
	if err != nil {
		t.Fatalf("LoadGlyph hinted master 0 failed: %v", err)
	}
	if got := hintedM0.GetOutline().GetPoints()[2].Y; got != 5*64 {
		t.Fatalf("hinted master 0 top Y = %d, want %d (5px blue zone)", got, 5*64)
	}

	if err := face.SetWeightVector([]float64{0, 0, 0, 1}); err != nil {
		t.Fatalf("SetWeightVector master 3 failed: %v", err)
	}
	hintedM3, err := face.LoadGlyph(gid, api.LoadDefault)
	if err != nil {
		t.Fatalf("LoadGlyph hinted master 3 failed: %v", err)
	}
	if got := hintedM3.GetOutline().GetPoints()[2].Y; got != 6*64 {
		t.Fatalf("hinted master 3 top Y = %d, want %d (6px blue zone)", got, 6*64)
	}
}

func TestDecodeCharStringAllMMBlendOtherSubrs14Through18(t *testing.T) {
	// 2 masters, weights [0.25, 0.75] (w1 = 0.75).
	weights := []float64{0.25, 0.75}

	// Test OtherSubr 14 (1 value): base=100, d1=40 -> 130.
	cs14 := t1prog(
		t1nums(0, 500), t1ops(13),
		t1nums(100, 40, 2, 14), t1ops(12, 16, 12, 17), // pop -> 130
		t1ops(22), // hmoveto 130
		t1ops(14),
	)
	res14, err := DecodeCharStringWithWeights(cs14, nil, weights)
	if err != nil {
		t.Fatalf("OtherSubr 14 failed: %v", err)
	}
	if len(res14.Outline.Points) != 1 || res14.Outline.Points[0].X != 130*64 {
		t.Fatalf("OtherSubr 14 point = %+v, want X=130*64", res14.Outline.Points)
	}

	// Test OtherSubr 15 (2 values): base=(10,20), d1=(40,80) -> (40,80).
	cs15 := t1prog(
		t1nums(0, 500), t1ops(13),
		t1nums(10, 20, 40, 80, 4, 15), t1ops(12, 16, 12, 17, 12, 17),
		t1ops(21), // rmoveto (40, 80)
		t1ops(14),
	)
	res15, err := DecodeCharStringWithWeights(cs15, nil, weights)
	if err != nil {
		t.Fatalf("OtherSubr 15 failed: %v", err)
	}
	if got := res15.Outline.Points[0]; got != (api.Vector{X: 40 * 64, Y: 80 * 64}) {
		t.Fatalf("OtherSubr 15 point = %+v, want (40,80)*64", got)
	}

	// Test OtherSubr 16 (3 values) through a local Subr:
	// base=(10, 20, 30), d1=(4, 8, 12) -> (13, 26, 39).
	subr16 := t1prog(t1nums(6, 16), t1ops(12, 16, 12, 17, 12, 17, 12, 17, 11))
	cs16 := t1prog(
		t1nums(0, 500), t1ops(13),
		t1nums(0, 0), t1ops(21),
		t1nums(10, 20, 30, 4, 8, 12, 0), t1ops(10), // callsubr 0 -> pushes 13, 26, 39
		t1nums(40), // 4th operand for hvcurveto(13, 26, 39, 40)
		t1ops(31, 14),
	)
	res16, err := DecodeCharStringWithWeights(cs16, [][]byte{subr16}, weights)
	if err != nil {
		t.Fatalf("OtherSubr 16 failed: %v", err)
	}
	// hvcurveto(13, 26, 39, 40): p1=(13,0), p2=(39,39), p3=(39,79)
	if got := res16.Outline.Points[3]; got != (api.Vector{X: 39 * 64, Y: 79 * 64}) {
		t.Fatalf("OtherSubr 16 endpoint = %+v, want (39,79)*64", got)
	}

	// Test OtherSubr 17 (4 values): hvcurveto with 4 blended operands.
	// base=(10, 20, 30, 40), d1=(4, 4, 4, 4) -> (13, 23, 33, 43).
	cs17 := t1prog(
		t1nums(0, 500), t1ops(13),
		t1nums(0, 0), t1ops(21),
		t1nums(10, 20, 30, 40, 4, 4, 4, 4, 8, 17), t1ops(12, 16, 12, 17, 12, 17, 12, 17, 12, 17),
		t1ops(31, 14),
	)
	res17, err := DecodeCharStringWithWeights(cs17, nil, weights)
	if err != nil {
		t.Fatalf("OtherSubr 17 failed: %v", err)
	}
	// hvcurveto(13, 23, 33, 43): p1=(13,0), p2=(36,33), p3=(36,76)
	if got := res17.Outline.Points[3]; got != (api.Vector{X: 36 * 64, Y: 76 * 64}) {
		t.Fatalf("OtherSubr 17 endpoint = %+v, want (36,76)*64", got)
	}

	// Test OtherSubr 18 (6 values) with 4 masters (26 operands on stack > 24 non-MM limit!):
	// weights = [0.25, 0.25, 0.25, 0.25]
	// base = (10, 0, 20, 10, 10, 20), all deltas = 4 -> each value + 3 = (13, 3, 23, 13, 13, 23)
	weights4 := []float64{0.25, 0.25, 0.25, 0.25}
	cs18 := t1prog(
		t1nums(0, 500), t1ops(13),
		t1nums(0, 0), t1ops(21),
		t1nums(
			10, 0, 20, 10, 10, 20, // 6 bases
			4, 4, 4, // d0
			4, 4, 4, // d1
			4, 4, 4, // d2
			4, 4, 4, // d3
			4, 4, 4, // d4
			4, 4, 4, // d5
			24, 18, // argCount=24, subrNo=18 (total 26 operands on stack!)
		),
		t1ops(12, 16, 12, 17, 12, 17, 12, 17, 12, 17, 12, 17, 12, 17),
		t1ops(8, 14), // rrcurveto
	)
	res18, err := DecodeCharStringWithWeights(cs18, nil, weights4)
	if err != nil {
		t.Fatalf("OtherSubr 18 (4 masters, 26 stack operands) failed: %v", err)
	}
	// rrcurveto(13,3, 23,13, 13,23): p3 = (13+23+13, 3+13+23) = (49, 39)
	if got := res18.Outline.Points[3]; got != (api.Vector{X: 49 * 64, Y: 39 * 64}) {
		t.Fatalf("OtherSubr 18 endpoint = %+v, want (49,39)*64", got)
	}
}

func TestMultipleMastersIntermediateMaster1Axis(t *testing.T) {
	mm := &MultipleMasters{
		NumDesigns:      3,
		NumAxes:         1,
		DesignPositions: [][]float64{{0}, {0.5}, {1}},
		DesignMap: [][]BlendDesignMapPoint{
			{{Design: 100, Normalized: 0}, {Design: 400, Normalized: 0.5}, {Design: 900, Normalized: 1}},
		},
	}
	// Midpoint between master 1 (400 -> 0.5) and master 2 (900 -> 1.0): 650 -> 0.75 -> weights [0, 0.5, 0.5].
	w, err := mm.WeightsForDesignCoords([]float64{650})
	if err != nil {
		t.Fatalf("WeightsForDesignCoords failed: %v", err)
	}
	want := []float64{0, 0.5, 0.5}
	for i := range want {
		if math.Abs(w[i]-want[i]) > 1e-9 {
			t.Fatalf("intermediate master weights = %v, want %v", w, want)
		}
	}
}

func TestMultipleMastersAdversarialValidation(t *testing.T) {
	// Non-MM face must reject MM coordinate setters.
	nonMM, err := NewLoader(nil).LoadFace(type1TestStream{data: testType1FacePFA()})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face := nonMM.(*Face)
	if face.IsMultipleMasters() {
		t.Fatal("non-MM face reported IsMultipleMasters=true")
	}
	if err := face.SetWeightVector([]float64{1}); err == nil {
		t.Fatal("SetWeightVector succeeded on non-MM face")
	}
	if err := face.SetBlendCoordinates([]float64{0.5}); err == nil {
		t.Fatal("SetBlendCoordinates succeeded on non-MM face")
	}
	if err := face.SetDesignCoordinates([]float64{400}); err == nil {
		t.Fatal("SetDesignCoordinates succeeded on non-MM face")
	}

	// MM face rejects NaN, Inf, wrong length.
	mmLoaded, err := NewLoader(nil).LoadFace(type1TestStream{data: testMultipleMastersTwoAxisPFA()})
	if err != nil {
		t.Fatalf("LoadFace MM failed: %v", err)
	}
	mmFace := mmLoaded.(*Face)
	if err := mmFace.SetWeightVector([]float64{1, 0}); err == nil {
		t.Fatal("SetWeightVector accepted wrong weight count")
	}
	if err := mmFace.SetWeightVector([]float64{math.NaN(), 0, 0, 1}); err == nil {
		t.Fatal("SetWeightVector accepted NaN")
	}
	if err := mmFace.SetBlendCoordinates([]float64{math.Inf(1), 0}); err == nil {
		t.Fatal("SetBlendCoordinates accepted Inf")
	}
	if err := mmFace.SetDesignCoordinates([]float64{400}); err == nil {
		t.Fatal("SetDesignCoordinates accepted wrong axis count")
	}

	// OtherSubr 14-18 rejects wrong operand count or missing weights.
	badArgs := t1prog(t1nums(10, 20, 2, 15), t1ops(12, 16, 12, 17, 12, 17, 14))
	if _, err := DecodeCharStringWithWeights(badArgs, nil, []float64{0.5, 0.5}); err == nil {
		t.Fatal("OtherSubr 15 accepted wrong argCount 2 for 2 designs (need 4)")
	}
	if _, err := DecodeCharString(badArgs, nil); err == nil {
		t.Fatal("OtherSubr 15 accepted nil weightVector")
	}
}

func TestCustomOtherSubrDeclaredInPrivatePassesOperandsSafely(t *testing.T) {
	// Custom OtherSubr 20 declared in /OtherSubrs array of length 21:
	// calling `42 1 20 callothersubr pop hmoveto` safely passes 42 through without executing PS.
	opts := CharStringDecodeOptions{OtherSubrsCount: 21}
	cs := t1prog(
		t1nums(0, 500), t1ops(13),
		t1nums(42, 1, 20), t1ops(12, 16, 12, 17),
		t1ops(22, 14),
	)
	res, err := DecodeCharStringWithOptions(cs, nil, opts)
	if err != nil {
		t.Fatalf("declared custom OtherSubr failed: %v", err)
	}
	if len(res.Outline.Points) != 1 || res.Outline.Points[0].X != 42*64 {
		t.Fatalf("custom OtherSubr point = %+v, want X=42*64", res.Outline.Points)
	}
	// Undeclared custom OtherSubr 20 must still error.
	if _, err := DecodeCharString(cs, nil); err == nil {
		t.Fatal("undeclared OtherSubr 20 unexpectedly succeeded")
	}
}

func TestNotdefSwapAndDuplicateClosingPointAndCurlyFontBBox(t *testing.T) {
	// CharStrings order: /A, /B, /space, /.notdef -> FreeType swaps index 0 and index 3:
	// [/.notdef, /B, /space, /A]
	notdef := t1prog(t1nums(0, 250), t1ops(13, 14))
	space := t1prog(t1nums(125, 250), t1ops(13, 14)) // non-zero sbx, empty outline!
	// Closed triangle with explicit closing edge back to start point (0,0):
	glyphA := t1prog(
		t1nums(0, 500), t1ops(13),
		t1nums(0, 0), t1ops(21),
		t1nums(100, 0, -50, 100, -50, -100), t1ops(5), // returns to (0,0)!
		t1ops(9, 14),
	)
	glyphB := t1prog(t1nums(0, 500), t1ops(13, 14))

	private := fmt.Sprintf(`/Private 8 dict dup begin
/lenIV -1 def
/CharStrings 4 dict dup begin
/A %d RD %s ND
/B %d RD %s ND
/space %d RD %s ND
/.notdef %d RD %s ND
end
end
`, len(glyphA), glyphA, len(glyphB), glyphB, len(space), space, len(notdef), notdef)

	pfa := []byte(`%!PS-AdobeFont-1.0: NotdefSwapTest 1.0
/FontName /NotdefSwapTest def
/FontMatrix [0.001 0 0 0.001 0 0] readonly def
/FontBBox {-10 -20 500 700} readonly def
/Encoding StandardEncoding def
currentfile eexec
`)
	pfa = append(pfa, []byte(hex.EncodeToString(encryptedEexecForTest([]byte(private))))...)
	pfa = append(pfa, []byte("\n0000000000000000\ncleartomark\n")...)

	font, err := ParseFont(pfa)
	if err != nil {
		t.Fatalf("ParseFont failed: %v", err)
	}
	if font.FontBBox != ([4]float64{-10, -20, 500, 700}) {
		t.Fatalf("curly-brace FontBBox = %v, want [-10 -20 500 700]", font.FontBBox)
	}
	wantOrder := []string{".notdef", "B", "space", "A"}
	if !parserEdgeStringSlicesEqual(font.GlyphNames, wantOrder) {
		t.Fatalf("GlyphNames = %v, want %v", font.GlyphNames, wantOrder)
	}

	loaded, err := NewLoader(nil).LoadFace(type1TestStream{data: pfa})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	if err := loaded.SetPixelSizes(12, 12); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}
	gidA, _ := loaded.GetGlyphIndex('A')
	if gidA != 3 {
		t.Fatalf("GID('A') = %d, want 3 (swapped with .notdef)", gidA)
	}
	slotA, err := loaded.LoadGlyph(gidA, api.LoadNoHinting)
	if err != nil {
		t.Fatalf("LoadGlyph('A') failed: %v", err)
	}
	// Duplicate closing point (0,0) must be dropped, leaving 3 triangle vertices.
	if got := len(slotA.GetOutline().GetPoints()); got != 3 {
		t.Fatalf("triangle point count = %d, want 3 (duplicate closing point dropped)", got)
	}

	// Empty glyph 'space' with hsbw sbx=125 must report horiBearingX=0 and LSB=0 like C FreeType.
	gidSpace, _ := loaded.GetGlyphIndex(' ')
	slotSpace, err := loaded.LoadGlyph(gidSpace, api.LoadNoHinting)
	if err != nil {
		t.Fatalf("LoadGlyph(' ') failed: %v", err)
	}
	sm, _ := api.GetGlyphSlotMetrics(slotSpace)
	if sm.HoriBearingX != 0 {
		t.Fatalf("space HoriBearingX = %d, want 0", sm.HoriBearingX)
	}
	_, lsb, err := loaded.GetGlyphMetrics(gidSpace)
	if err != nil || lsb != 0 {
		t.Fatalf("space GetGlyphMetrics lsb = (%d, %v), want (0, nil)", lsb, err)
	}
}

func testMultipleMastersTwoAxisPFA() []byte {
	notdef := encryptedTestCharString(t1prog(t1nums(0, 500), t1ops(13, 14)), 4)
	// Subr 0: 1-value blend for 4 masters (`4 14 callothersubr pop return`)
	subrBlend1 := encryptedTestCharString(t1prog(t1nums(4, 14), t1ops(12, 16, 12, 17, 11)), 4)
	// Subr 1: 2-value blend for 4 masters (`8 15 callothersubr pop pop return`)
	subrBlend2 := encryptedTestCharString(t1prog(t1nums(8, 15), t1ops(12, 16, 12, 17, 12, 17, 11)), 4)

	// Glyph A:
	// - hsbw: sbx=0, wx = blend(500, +100, +200, +300)
	// - hstem: y=0, dy=20; y=blend(380, 0, +40, +40), dy=20
	// - rectangle: width = blend(100, +40, +60, +100), height = blend(400, 0, +40, +40)
	glyphA := encryptedTestCharString(
		t1prog(
			t1nums(0, 500, 100, 200, 300, 0), t1ops(10, 13), // hsbw(0, blended wx)
			t1nums(0, 20), t1ops(1), // baseline hstem
			t1nums(380, 0, 40, 40, 0), t1ops(10), t1nums(20), t1ops(1), // top hstem in blended BlueValues!
			t1nums(0, 0), t1ops(21),
			// rlineto(width, 0): blend 1 value for hlineto
			t1nums(100, 40, 60, 100, 0), t1ops(10, 6),
			// vlineto(height)
			t1nums(400, 0, 40, 40, 0), t1ops(10, 7),
			// hlineto(-width) using 2-value blend (-width, 0) + rlineto
			t1nums(-100, 0, -40, -60, -100, 0, 0, 0, 1), t1ops(10, 5),
			t1ops(9, 14),
		),
		4,
	)

	private := []byte(fmt.Sprintf(`/Private 14 dict dup begin
/lenIV 4 def
/BlueScale 0.039625 def
/Blend 6 dict dup begin
/BlueValues [[-10 -10 -10 -10] [0 0 0 0] [400 400 440 440] [410 410 450 450]] def
/StdHW [[40 120 40 120]] def
/StdVW [[50 130 60 150]] def
/BlueShift [7 7 7 7] def
/BlueFuzz [1 1 1 1] def
/ForceBold [false true false true] def
end def
/Subrs 2 array
dup 0 %d RD `, len(subrBlend1)))
	private = append(private, subrBlend1...)
	private = append(private, []byte(fmt.Sprintf(` NP
dup 1 %d RD `, len(subrBlend2)))...)
	private = append(private, subrBlend2...)
	private = append(private, []byte(fmt.Sprintf(` NP
/CharStrings 2 dict dup begin
/.notdef %d RD `, len(notdef)))...)
	private = append(private, notdef...)
	private = append(private, []byte(fmt.Sprintf(` ND
/A %d RD `, len(glyphA)))...)
	private = append(private, glyphA...)
	private = append(private, []byte(` ND
end
end
`)...)

	pfa := []byte(`%!PS-AdobeFont-1.0: TestMM 1.0
/FontName /TestMM def
/FontMatrix [0.001 0 0 0.001 0 0] readonly def
/FontBBox [0 0 500 500] readonly def
/WeightVector [0.25 0.25 0.25 0.25] def
/BlendDesignPositions [[0 0] [1 0] [0 1] [1 1]] def
/BlendDesignMap [[[200 0] [900 1]] [[75 0] [125 1]]] def
/BlendAxisTypes [/Weight /Width] def
/Blend 2 dict dup begin
/FontBBox [[0 0 0 0] [0 0 0 0] [500 700 600 800] [400 400 440 440]] def
end def
/Encoding StandardEncoding def
currentfile eexec
`)
	pfa = append(pfa, []byte(hex.EncodeToString(encryptedEexecForTest(private)))...)
	pfa = append(pfa, []byte("\n0000000000000000\ncleartomark\n")...)
	return pfa
}
