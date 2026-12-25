package sfnt

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/autofit"
	"github.com/dh-kam/freetype-go/core"
	ftvar "github.com/dh-kam/freetype-go/var"
)

func TestLoadFace(t *testing.T) {
	// Create a dummy SFNT
	data := make([]byte, 200)

	// Offset Table
	binary.BigEndian.PutUint32(data[0:4], 0x00010000)
	binary.BigEndian.PutUint16(data[4:6], 2) // numTables

	// Table Directory
	// head
	copy(data[12:16], "head")
	binary.BigEndian.PutUint32(data[20:24], 44) // offset
	binary.BigEndian.PutUint32(data[24:28], 54) // length

	// maxp
	copy(data[28:32], "maxp")
	binary.BigEndian.PutUint32(data[36:40], 98) // offset
	binary.BigEndian.PutUint32(data[40:44], 6)  // length

	// head table data (at 44)
	binary.BigEndian.PutUint16(data[44+50:44+52], 1) // indexToLocFormat = 1 (long)

	// maxp table data (at 98)
	binary.BigEndian.PutUint16(data[98+4:98+6], 42) // numGlyphs = 42

	stream := &mockStream{data: data}
	sys := &mockSystem{}
	loader := NewLoader(sys)

	f, err := loader.LoadFace(stream)
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}

	if f.GetNumGlyphs() != 42 {
		t.Errorf("expected 42 glyphs, got %d", f.GetNumGlyphs())
	}

	// Verify indexToLocFormat
	sfntFace := f.(*Face)
	if sfntFace.head.IndexToLocFormat != 1 {
		t.Errorf("expected indexToLocFormat 1, got %d", sfntFace.head.IndexToLocFormat)
	}
}

func TestFaceGetGlyphNameUsesPostTable(t *testing.T) {
	tables := []sfntTestTable{
		{tag: "head", data: buildMetricsTestHeadTable()},
		{tag: "maxp", data: buildMetricsTestMaxpTable(2)},
		{tag: "post", data: buildGlyphNamePostTable()},
	}
	loaded, err := NewLoader(&mockSystem{}).LoadFace(&mockStream{data: buildSFNTTestData(t, tables)})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face := loaded.(*Face)
	if name, ok := face.GetGlyphName(0); !ok || name != "A.alt" {
		t.Fatalf("GetGlyphName(0) = %q, %v; want A.alt, true", name, ok)
	}
	if name, ok := face.GetGlyphName(1); !ok || name != "A" {
		t.Fatalf("GetGlyphName(1) = %q, %v; want A, true", name, ok)
	}
	if _, ok := face.GetGlyphName(2); ok {
		t.Fatal("GetGlyphName succeeded for out-of-range glyph")
	}
	if name, ok := api.GetGlyphName(face, 0); !ok || name != "A.alt" {
		t.Fatalf("api.GetGlyphName = %q, %v; want A.alt, true", name, ok)
	}
}

func TestLoadFaceTTCFirstFace(t *testing.T) {
	data := testTTCData([]ttcFaceSpec{
		{offset: 32, headOffset: 300, maxpOffset: 354, numGlyphs: 7, indexToLocFormat: 1},
	})

	stream := &mockStream{data: data}
	loader := NewLoader(&mockSystem{})
	if !loader.Handles(stream) {
		t.Fatal("loader should handle TTC streams")
	}

	f, err := loader.LoadFace(stream)
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	if f.GetNumGlyphs() != 7 {
		t.Fatalf("numGlyphs = %d, want 7", f.GetNumGlyphs())
	}
	sfntFace := f.(*Face)
	if sfntFace.directoryOffset != 32 {
		t.Fatalf("directoryOffset = %d, want %d", sfntFace.directoryOffset, 32)
	}
	if sfntFace.head.IndexToLocFormat != 1 {
		t.Fatalf("indexToLocFormat = %d, want 1", sfntFace.head.IndexToLocFormat)
	}
}

func TestLoadFaceTTCFaceIndex(t *testing.T) {
	data := testTTCData([]ttcFaceSpec{
		{offset: 32, headOffset: 300, maxpOffset: 354, numGlyphs: 7, indexToLocFormat: 0},
		{offset: 128, headOffset: 420, maxpOffset: 474, numGlyphs: 13, indexToLocFormat: 1},
	})
	stream := &mockStream{data: data}

	numFaces, err := NumFaces(stream)
	if err != nil {
		t.Fatalf("NumFaces failed: %v", err)
	}
	if numFaces != 2 {
		t.Fatalf("NumFaces = %d, want 2", numFaces)
	}

	first, err := LoadFaceIndex(&mockSystem{}, stream, 0)
	if err != nil {
		t.Fatalf("LoadFaceIndex(0) failed: %v", err)
	}
	if first.GetNumGlyphs() != 7 {
		t.Fatalf("first face numGlyphs = %d, want 7", first.GetNumGlyphs())
	}

	second, err := LoadFaceIndex(&mockSystem{}, stream, 1)
	if err != nil {
		t.Fatalf("LoadFaceIndex(1) failed: %v", err)
	}
	if second.GetNumGlyphs() != 13 {
		t.Fatalf("second face numGlyphs = %d, want 13", second.GetNumGlyphs())
	}
	sfntFace := second.(*Face)
	if sfntFace.directoryOffset != 128 {
		t.Fatalf("second face directoryOffset = %d, want 128", sfntFace.directoryOffset)
	}
	if sfntFace.head.IndexToLocFormat != 1 {
		t.Fatalf("second face indexToLocFormat = %d, want 1", sfntFace.head.IndexToLocFormat)
	}
}

func TestLoadFaceIndexRejectsOutOfRange(t *testing.T) {
	data := testTTCData([]ttcFaceSpec{
		{offset: 32, headOffset: 300, maxpOffset: 354, numGlyphs: 7},
	})
	_, err := LoadFaceIndex(&mockSystem{}, &mockStream{data: data}, 1)
	if err == nil {
		t.Fatal("expected out-of-range face index to fail")
	}

	data = make([]byte, 200)
	binary.BigEndian.PutUint32(data[0:4], 0x00010000)
	_, err = LoadFaceIndex(&mockSystem{}, &mockStream{data: data}, 1)
	if err == nil {
		t.Fatal("expected non-collection face index to fail")
	}
}

func TestNumFacesNonCollection(t *testing.T) {
	data := make([]byte, 16)
	binary.BigEndian.PutUint32(data[0:4], 0x00010000)
	numFaces, err := NumFaces(&mockStream{data: data})
	if err != nil {
		t.Fatalf("NumFaces failed: %v", err)
	}
	if numFaces != 1 {
		t.Fatalf("NumFaces = %d, want 1", numFaces)
	}
}

type ttcFaceSpec struct {
	offset           uint32
	headOffset       uint32
	maxpOffset       uint32
	numGlyphs        uint16
	indexToLocFormat uint16
}

func testTTCData(faces []ttcFaceSpec) []byte {
	size := 16
	for _, face := range faces {
		for _, end := range []uint32{face.offset + 44, face.headOffset + 54, face.maxpOffset + 6} {
			if int(end) > size {
				size = int(end)
			}
		}
	}
	data := make([]byte, size)
	copy(data[0:4], "ttcf")
	binary.BigEndian.PutUint32(data[4:8], 0x00010000)
	binary.BigEndian.PutUint32(data[8:12], uint32(len(faces)))
	for i, face := range faces {
		binary.BigEndian.PutUint32(data[12+i*4:16+i*4], face.offset)
	}
	for _, face := range faces {
		base := int(face.offset)
		binary.BigEndian.PutUint32(data[base:base+4], 0x00010000)
		binary.BigEndian.PutUint16(data[base+4:base+6], 2)

		copy(data[base+12:base+16], "head")
		binary.BigEndian.PutUint32(data[base+20:base+24], face.headOffset)
		binary.BigEndian.PutUint32(data[base+24:base+28], 54)

		copy(data[base+28:base+32], "maxp")
		binary.BigEndian.PutUint32(data[base+36:base+40], face.maxpOffset)
		binary.BigEndian.PutUint32(data[base+40:base+44], 6)

		binary.BigEndian.PutUint16(data[face.headOffset+50:face.headOffset+52], face.indexToLocFormat)
		binary.BigEndian.PutUint16(data[face.maxpOffset+4:face.maxpOffset+6], face.numGlyphs)
	}
	return data
}

func TestLoadFaceTTCRejectsEmptyCollection(t *testing.T) {
	data := make([]byte, 16)
	copy(data[0:4], "ttcf")
	binary.BigEndian.PutUint32(data[4:8], 0x00010000)

	loader := NewLoader(&mockSystem{})
	_, err := loader.LoadFace(&mockStream{data: data})
	if err == nil {
		t.Fatal("expected empty TTC collection to fail")
	}
}

func TestReadUint16RejectsShortRead(t *testing.T) {
	_, err := readUint16(&mockStream{data: []byte{0x12}}, 0)
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("got %v, want %v", err, io.ErrUnexpectedEOF)
	}
}

func TestSetPixelSizes(t *testing.T) {
	f := &Face{}
	if err := f.SetPixelSizes(0, 19); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}
	if f.xPPEM != 19 || f.yPPEM != 19 || f.pointSize != 19 {
		t.Fatalf("unexpected size state: xPPEM=%d yPPEM=%d pointSize=%d", f.xPPEM, f.yPPEM, f.pointSize)
	}
	if err := f.SetPixelSizes(12, 34); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}
	if f.xPPEM != 12 || f.yPPEM != 34 || f.pointSize != 34 {
		t.Fatalf("unexpected size state: xPPEM=%d yPPEM=%d pointSize=%d", f.xPPEM, f.yPPEM, f.pointSize)
	}
	if err := f.SetPixelSizes(0, 0); err == nil {
		t.Fatal("expected zero pixel size to fail")
	}
	if err := f.SetPixelSizes(-1, 12); err == nil {
		t.Fatal("expected negative pixel size to fail")
	}
}

func TestScaleCFFOutlineUsesFreeTypeDesignUnitRounding(t *testing.T) {
	f := &Face{head: HeadTable{UnitsPerEm: 1000}}
	if err := f.SetPixelSizes(25, 25); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}
	outline := &core.Outline{
		Points: []api.Vector{
			{X: 261 << 6, Y: 647 << 6},
		},
	}

	f.scaleCFFOutline(outline)

	if got, want := outline.Points[0].X, int32(418); got != want {
		t.Fatalf("scaled CFF X = %d, want %d", got, want)
	}
	if got, want := outline.Points[0].Y, int32(1035); got != want {
		t.Fatalf("scaled CFF Y = %d, want %d", got, want)
	}
}

func TestSetPixelSizesScalesCVTAndRunsPrep(t *testing.T) {
	f := &Face{
		head:   HeadTable{UnitsPerEm: 1000},
		maxp:   MaxpTable{MaxStackElements: 8, MaxStorage: 1},
		cvt:    []int32{100, 200},
		prep:   []byte{0xB0, 1, 0xB0, 77, 0x44}, // PUSHB 1; PUSHB 77; WCVTP
		funcs:  make(map[int32][]byte),
		instrs: make(map[int32][]byte),
	}

	if err := f.SetPixelSizes(20, 20); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}
	if got, want := f.scaledCVT[0], int32(128); got != want {
		t.Fatalf("scaled CVT[0]: got %d, want %d", got, want)
	}
	if got, want := f.scaledCVT[1], int32(77); got != want {
		t.Fatalf("prep-adjusted CVT[1]: got %d, want %d", got, want)
	}

	f.scaledCVT[1] = 999
	if err := f.SetPixelSizes(10, 10); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}
	if got, want := f.scaledCVT[0], int32(64); got != want {
		t.Fatalf("rescaled CVT[0]: got %d, want %d", got, want)
	}
	if got, want := f.scaledCVT[1], int32(77); got != want {
		t.Fatalf("prep did not rerun for CVT[1]: got %d, want %d", got, want)
	}
}

func TestSetPixelSizesAppliesCvarBeforeScaling(t *testing.T) {
	cvar, err := ftvar.ParseCvar(&mockStream{data: buildCvarOneAxisDeltaTable(50)}, 1)
	if err != nil {
		t.Fatalf("ParseCvar failed: %v", err)
	}
	ve := ftvar.NewVariationEngine(&ftvar.FvarTable{
		Axes: []ftvar.AxisRecord{{Tag: stringToTag("wght"), MinValue: -1 << 16, MaxValue: 1 << 16}},
	}, nil, nil, nil)
	ve.SetCvar(cvar)
	ve.SetNormalizedCoordinates([]float32{1})

	f := &Face{
		head:      HeadTable{UnitsPerEm: 1000},
		maxp:      MaxpTable{MaxStackElements: 8, MaxStorage: 1},
		cvt:       []int32{100},
		funcs:     make(map[int32][]byte),
		instrs:    make(map[int32][]byte),
		varEngine: ve,
	}

	if err := f.SetPixelSizes(20, 20); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}
	if got, want := f.scaledCVT[0], int32(192); got != want {
		t.Fatalf("cvar-adjusted scaled CVT[0] = %d, want %d", got, want)
	}

	if err := f.SetVariationNormalizedCoordinates([]float32{0}); err != nil {
		t.Fatalf("reset variation coordinates failed: %v", err)
	}
	if got, want := f.scaledCVT[0], int32(128); got != want {
		t.Fatalf("reset scaled CVT[0] = %d, want %d", got, want)
	}
}

func TestLoadFaceParsesGDEFAndLinksLayoutTables(t *testing.T) {
	head := make([]byte, 54)
	binary.BigEndian.PutUint16(head[18:20], 1000)

	maxp := make([]byte, 6)
	binary.BigEndian.PutUint16(maxp[4:6], 1)

	gdef := make([]byte, 12)
	binary.BigEndian.PutUint16(gdef[0:2], 1)

	loaded, err := NewLoader(&mockSystem{}).LoadFace(&mockStream{data: buildSFNTTestData(t, []sfntTestTable{
		{tag: "head", data: head},
		{tag: "maxp", data: maxp},
		{tag: "GDEF", data: gdef},
		{tag: "GSUB", data: buildMinimalOpenTypeLayoutTable(1)},
		{tag: "GPOS", data: buildMinimalOpenTypeLayoutTable(2)},
	})})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}

	face := loaded.(*Face)
	if face.gdef == nil {
		t.Fatalf("GDEF was not parsed")
	}
	if face.gsub == nil {
		t.Fatalf("GSUB was not parsed")
	}
	if face.gsub.GDEF != face.gdef {
		t.Fatalf("GSUB GDEF link = %p, want %p", face.gsub.GDEF, face.gdef)
	}
	if face.gpos == nil {
		t.Fatalf("GPOS was not parsed")
	}
	if face.gpos.GDEF != face.gdef {
		t.Fatalf("GPOS GDEF link = %p, want %p", face.gpos.GDEF, face.gdef)
	}
}

func buildMinimalOpenTypeLayoutTable(lookupType uint16) []byte {
	data := make([]byte, 24)
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[4:6], 10)
	binary.BigEndian.PutUint16(data[6:8], 12)
	binary.BigEndian.PutUint16(data[8:10], 14)
	binary.BigEndian.PutUint16(data[14:16], 1)
	binary.BigEndian.PutUint16(data[16:18], 4)
	binary.BigEndian.PutUint16(data[18:20], lookupType)
	return data
}

func TestCFF2LoadGlyphUsesSFNTVariationCoordinates(t *testing.T) {
	head := make([]byte, 54)
	binary.BigEndian.PutUint16(head[18:20], 1000)

	maxp := make([]byte, 6)
	binary.BigEndian.PutUint32(maxp[0:4], 0x00005000)
	binary.BigEndian.PutUint16(maxp[4:6], 2)

	loaded, err := NewLoader(&mockSystem{}).LoadFace(&mockStream{data: buildSFNTTestData(t, []sfntTestTable{
		{tag: "head", data: head},
		{tag: "maxp", data: maxp},
		{tag: "fvar", data: buildFvarOneAxisTable()},
		{tag: "CFF2", data: buildCFF2VariationTestTable()},
	})})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face := loaded.(*Face)
	if face.cff == nil || face.cff.Major != 2 {
		t.Fatalf("CFF2 table was not parsed")
	}

	slot, err := face.LoadGlyph(1, api.LoadNoScale)
	if err != nil {
		t.Fatalf("LoadGlyph default coordinates failed: %v", err)
	}
	assertSlotPoint(t, slot, 0, 10<<6, 20<<6)

	if err := face.SetVariationNormalizedCoordinates([]float32{1}); err != nil {
		t.Fatalf("SetVariationNormalizedCoordinates failed: %v", err)
	}
	slot, err = face.LoadGlyph(1, api.LoadNoScale)
	if err != nil {
		t.Fatalf("LoadGlyph varied coordinates failed: %v", err)
	}
	assertSlotPoint(t, slot, 0, 15<<6, 17<<6)
}

func assertSlotPoint(t *testing.T, slot api.GlyphSlot, index int, x, y int32) {
	t.Helper()
	points := slot.GetOutline().GetPoints()
	if index >= len(points) {
		t.Fatalf("point %d missing; outline has %d points", index, len(points))
	}
	if points[index].X != x || points[index].Y != y {
		t.Fatalf("point %d = (%d,%d), want (%d,%d)", index, points[index].X, points[index].Y, x, y)
	}
}

func TestSetPixelSizesPassesUnitsPerEmToPrepVM(t *testing.T) {
	f := &Face{
		head:   HeadTable{UnitsPerEm: 1000},
		maxp:   MaxpTable{MaxStackElements: 8, MaxStorage: 1},
		cvt:    []int32{0},
		prep:   []byte{0xB0, 0, 0xB0, 100, 0x70}, // PUSHB 0; PUSHB 100; WCVTF
		funcs:  make(map[int32][]byte),
		instrs: make(map[int32][]byte),
	}

	if err := f.SetPixelSizes(20, 20); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}
	if got, want := f.scaledCVT[0], int32(128); got != want {
		t.Fatalf("prep WCVTF CVT[0] = %d, want %d", got, want)
	}
}

func TestSizeScalesMetricsAndOutline(t *testing.T) {
	f := &Face{
		head: HeadTable{UnitsPerEm: 1000},
		maxp: MaxpTable{NumGlyphs: 1},
		hhea: HheaTable{NumberOfHMetrics: 1},
		hmtx: HmtxTable{
			HMetrics: []HMetric{{AdvanceWidth: 1000, LeftSideBearing: 100}},
		},
	}
	if err := f.SetPixelSizes(20, 10); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}

	advance, lsb, err := f.GetGlyphMetrics(0)
	if err != nil {
		t.Fatalf("GetGlyphMetrics failed: %v", err)
	}
	if advance != 20<<6 || lsb != 2<<6 {
		t.Fatalf("metrics got advance=%d lsb=%d, want %d %d", advance, lsb, 20<<6, 2<<6)
	}

	outline := &core.Outline{
		Points: []api.Vector{
			{X: 1000 << 6, Y: 500 << 6},
			{X: 100 << 6, Y: 100 << 6},
		},
		Tags:     []byte{1, 1},
		Contours: []int{1},
	}
	f.scaleOutline(outline)

	if got, want := outline.Points[0], (api.Vector{X: 20 << 6, Y: 5 << 6}); got != want {
		t.Fatalf("point 0: got %+v, want %+v", got, want)
	}
	if got, want := outline.Points[1], (api.Vector{X: 2 << 6, Y: 1 << 6}); got != want {
		t.Fatalf("point 1: got %+v, want %+v", got, want)
	}
}

func TestLoadedFaceSetPixelSizesRescalesGlyphMetricsAndOutline(t *testing.T) {
	glyph := simpleRectGlyphData(50, -100, 550, 700)
	face := loadGlyphMetricsTestFace(t, []uint32{0, uint32(len(glyph))}, glyph, []metricsGlyph{
		{advance: 800, lsb: 50},
	})

	if err := face.SetPixelSizes(20, 40); err != nil {
		t.Fatalf("SetPixelSizes 20x40 failed: %v", err)
	}
	slot, err := face.LoadGlyph(0, api.LoadNoHinting)
	if err != nil {
		t.Fatalf("LoadGlyph at 20x40 failed: %v", err)
	}
	assertSlotPoint(t, slot, 0, 64, -256)
	assertSlotPoint(t, slot, 2, 704, 1792)

	advance, lsb, err := face.GetGlyphMetrics(0)
	if err != nil {
		t.Fatalf("GetGlyphMetrics at 20x40 failed: %v", err)
	}
	if advance != 1024 || lsb != 64 {
		t.Fatalf("20x40 metrics got advance=%d lsb=%d, want 1024 64", advance, lsb)
	}

	if err := face.SetPixelSizes(10, 20); err != nil {
		t.Fatalf("SetPixelSizes 10x20 failed: %v", err)
	}
	advance, lsb, err = face.GetGlyphMetrics(0)
	if err != nil {
		t.Fatalf("GetGlyphMetrics after resize failed: %v", err)
	}
	if advance != 512 || lsb != 32 {
		t.Fatalf("resized metrics got advance=%d lsb=%d, want 512 32", advance, lsb)
	}

	slot, err = face.LoadGlyph(0, api.LoadNoHinting)
	if err != nil {
		t.Fatalf("LoadGlyph at 10x20 failed: %v", err)
	}
	assertSlotPoint(t, slot, 0, 32, -128)
	assertSlotPoint(t, slot, 2, 352, 896)
}

func TestLoadGlyphSlotMetricsUseNonSquarePixelScales(t *testing.T) {
	glyph := simpleRectGlyphData(50, -100, 550, 700)
	face := loadGlyphMetricsTestFace(t, []uint32{0, uint32(len(glyph))}, glyph, []metricsGlyph{
		{advance: 800, lsb: 50},
	})
	face.vhea.NumOfLongVerMetrics = 1
	face.vmtx = VmtxTable{VMetrics: []VMetric{{AdvanceHeight: 900, TopSideBearing: 100}}}

	if err := face.SetPixelSizes(20, 40); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}
	slot, err := face.LoadGlyph(0, api.LoadNoHinting)
	if err != nil {
		t.Fatalf("LoadGlyph failed: %v", err)
	}
	metrics, ok := api.GetGlyphSlotMetrics(slot)
	if !ok {
		t.Fatal("glyph slot metrics unavailable")
	}

	want := api.GlyphMetrics{
		Width:        640,
		Height:       2048,
		HoriBearingX: 64,
		HoriBearingY: 1792,
		HoriAdvance:  1024,
		VertBearingX: -448,
		VertBearingY: 256,
		VertAdvance:  2304,
	}
	if metrics != want {
		t.Fatalf("non-square slot metrics got %+v, want %+v", metrics, want)
	}
}

func TestLoadGlyphPreservesSimpleOverlapFlag(t *testing.T) {
	glyph := simpleRectGlyphData(0, 0, 100, 100)
	glyph[14] |= OVERLAP_SIMPLE
	face := loadGlyphMetricsTestFace(t, []uint32{0, uint32(len(glyph))}, glyph, []metricsGlyph{
		{advance: 100, lsb: 0},
	})

	slot, err := face.LoadGlyph(0, api.LoadNoHinting)
	if err != nil {
		t.Fatalf("LoadGlyph failed: %v", err)
	}
	if flags := core.OutlineFlags(slot.GetOutline()); flags&core.OutlineOverlap == 0 {
		t.Fatalf("outline flags = 0x%x, want OutlineOverlap set", flags)
	}
}

func TestLoadGlyphPreservesCompositeOverlapFlag(t *testing.T) {
	composite := compositeGlyphData(1)
	binary.BigEndian.PutUint16(composite[10:12], ARGS_ARE_XY_VALUES|OVERLAP_COMPOUND)
	simple := simpleRectGlyphData(0, 0, 100, 100)
	glyf := append(append([]byte{}, composite...), simple...)
	face := loadGlyphMetricsTestFace(t, []uint32{0, uint32(len(composite)), uint32(len(glyf))}, glyf, []metricsGlyph{
		{advance: 100, lsb: 0},
		{advance: 100, lsb: 0},
	})

	slot, err := face.LoadGlyph(0, api.LoadNoHinting)
	if err != nil {
		t.Fatalf("LoadGlyph failed: %v", err)
	}
	if flags := core.OutlineFlags(slot.GetOutline()); flags&core.OutlineOverlap == 0 {
		t.Fatalf("outline flags = 0x%x, want OutlineOverlap set", flags)
	}
}

func TestLoadedFaceSetPixelSizesRerunsPrepBeforeHinting(t *testing.T) {
	glyph := simpleOnePointGlyphData(50, 20, []byte{
		0x00,    // SVTCA[y] (vectors reset to X at glyph start per TrueType spec / FreeType)
		0xB0, 0, // PUSHB point 0
		0xB0, 0, // PUSHB CVT index 0
		0x3E, // MIAP[0]
	})
	prep := []byte{
		0x00,    // SVTCA[y]
		0xB0, 0, // PUSHB CVT index 0
		0xB0, 100, // PUSHB 100 FUnits
		0x70, // WCVTF
	}
	face := loadSingleGlyphProgramFaceWithPrograms(t, glyph, prep, make([]byte, 2))

	for _, tc := range []struct {
		width int
		wantX int32
		wantY int32
	}{
		{width: 20, wantX: 26, wantY: 128},
		{width: 10, wantX: 13, wantY: 64},
	} {
		if err := face.SetPixelSizes(tc.width, tc.width); err != nil {
			t.Fatalf("SetPixelSizes %d failed: %v", tc.width, err)
		}
		slot, err := face.LoadGlyph(0, api.LoadTargetMono)
		if err != nil {
			t.Fatalf("LoadGlyph at %d ppem failed: %v", tc.width, err)
		}
		assertSlotPoint(t, slot, 0, tc.wantX, tc.wantY)
	}
}

func TestGetGlyphMetricsRejectsMissingOrShortHmtx(t *testing.T) {
	f := &Face{
		maxp: MaxpTable{NumGlyphs: 2},
		hhea: HheaTable{NumberOfHMetrics: 2},
	}
	if _, _, err := f.GetGlyphMetrics(0); err == nil {
		t.Fatal("expected missing hmtx to fail")
	}

	f.hmtx = HmtxTable{
		HMetrics: []HMetric{{AdvanceWidth: 1000, LeftSideBearing: 20}},
	}
	if _, _, err := f.GetGlyphMetrics(1); err == nil {
		t.Fatal("expected short hmtx to fail")
	}
}

func loadGlyphBoundsTestFace(t *testing.T, indexToLocFormat int16, offsets []uint32, glyf []byte) *Face {
	t.Helper()
	if len(offsets) < 2 {
		t.Fatal("glyph bounds fixture requires at least two loca offsets")
	}

	align4 := func(v uint32) uint32 {
		return (v + 3) &^ 3
	}

	numGlyphs := len(offsets) - 1
	var locaLen uint32
	if indexToLocFormat == 0 {
		locaLen = uint32(len(offsets) * 2)
	} else {
		locaLen = uint32(len(offsets) * 4)
	}

	glyfOffset := uint32(128)
	headOffset := align4(glyfOffset + uint32(len(glyf)))
	maxpOffset := align4(headOffset + 54)
	locaOffset := align4(maxpOffset + 32)
	data := make([]byte, locaOffset+locaLen)

	binary.BigEndian.PutUint32(data[0:4], 0x00010000)
	binary.BigEndian.PutUint16(data[4:6], 4)

	writeTable := func(index int, tag string, offset, length uint32) {
		entry := 12 + index*16
		copy(data[entry:entry+4], tag)
		binary.BigEndian.PutUint32(data[entry+8:entry+12], offset)
		binary.BigEndian.PutUint32(data[entry+12:entry+16], length)
	}
	writeTable(0, "glyf", glyfOffset, uint32(len(glyf)))
	writeTable(1, "head", headOffset, 54)
	writeTable(2, "loca", locaOffset, locaLen)
	writeTable(3, "maxp", maxpOffset, 32)

	copy(data[glyfOffset:glyfOffset+uint32(len(glyf))], glyf)

	head := int(headOffset)
	binary.BigEndian.PutUint16(data[head+18:head+20], 1000)
	binary.BigEndian.PutUint16(data[head+50:head+52], uint16(indexToLocFormat))

	maxp := int(maxpOffset)
	binary.BigEndian.PutUint32(data[maxp:maxp+4], 0x00010000)
	binary.BigEndian.PutUint16(data[maxp+4:maxp+6], uint16(numGlyphs))

	loca := int(locaOffset)
	for i, offset := range offsets {
		if indexToLocFormat == 0 {
			if offset%2 != 0 {
				t.Fatalf("short loca offset %d is not even", offset)
			}
			binary.BigEndian.PutUint16(data[loca+i*2:loca+i*2+2], uint16(offset/2))
		} else {
			binary.BigEndian.PutUint32(data[loca+i*4:loca+i*4+4], offset)
		}
	}

	f, err := NewLoader(&mockSystem{}).LoadFace(&mockStream{data: data})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	return f.(*Face)
}

func compositeGlyphData(subGlyph uint16) []byte {
	data := make([]byte, 16)
	binary.BigEndian.PutUint16(data[0:2], 0xffff)
	binary.BigEndian.PutUint16(data[10:12], ARGS_ARE_XY_VALUES)
	binary.BigEndian.PutUint16(data[12:14], subGlyph)
	return data
}

func compositeGlyphWithComponents(subGlyph uint16, count int) []byte {
	data := make([]byte, 10+count*6)
	binary.BigEndian.PutUint16(data[0:2], 0xffff)
	offset := 10
	for i := 0; i < count; i++ {
		flags := uint16(ARGS_ARE_XY_VALUES)
		if i < count-1 {
			flags |= MORE_COMPONENTS
		}
		binary.BigEndian.PutUint16(data[offset:offset+2], flags)
		binary.BigEndian.PutUint16(data[offset+2:offset+4], subGlyph)
		offset += 6
	}
	return data
}

func onePointGlyphData() []byte {
	data := make([]byte, 15)
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[10:12], 0)
	binary.BigEndian.PutUint16(data[12:14], 0)
	data[14] = 0x01 | 0x10 | 0x20
	return data
}

type metricsGlyph struct {
	advance uint16
	lsb     int16
}

func loadGlyphMetricsTestFace(t *testing.T, offsets []uint32, glyf []byte, metrics []metricsGlyph) *Face {
	t.Helper()
	if len(offsets) < 2 {
		t.Fatal("glyph metrics fixture requires at least two loca offsets")
	}
	numGlyphs := len(offsets) - 1
	if len(metrics) != numGlyphs {
		t.Fatalf("metrics count = %d, want %d", len(metrics), numGlyphs)
	}

	align4 := func(v uint32) uint32 {
		return (v + 3) &^ 3
	}

	const numTables = 6
	glyfOffset := uint32(160)
	headOffset := align4(glyfOffset + uint32(len(glyf)))
	hheaOffset := align4(headOffset + 54)
	hmtxOffset := align4(hheaOffset + 36)
	hmtxLen := uint32(len(metrics) * 4)
	locaOffset := align4(hmtxOffset + hmtxLen)
	locaLen := uint32(len(offsets) * 4)
	maxpOffset := align4(locaOffset + locaLen)
	data := make([]byte, maxpOffset+32)

	binary.BigEndian.PutUint32(data[0:4], 0x00010000)
	binary.BigEndian.PutUint16(data[4:6], numTables)
	writeTable := func(index int, tag string, offset, length uint32) {
		entry := 12 + index*16
		copy(data[entry:entry+4], tag)
		binary.BigEndian.PutUint32(data[entry+8:entry+12], offset)
		binary.BigEndian.PutUint32(data[entry+12:entry+16], length)
	}
	writeTable(0, "glyf", glyfOffset, uint32(len(glyf)))
	writeTable(1, "head", headOffset, 54)
	writeTable(2, "hhea", hheaOffset, 36)
	writeTable(3, "hmtx", hmtxOffset, hmtxLen)
	writeTable(4, "loca", locaOffset, locaLen)
	writeTable(5, "maxp", maxpOffset, 32)

	copy(data[glyfOffset:glyfOffset+uint32(len(glyf))], glyf)

	head := int(headOffset)
	binary.BigEndian.PutUint16(data[head+18:head+20], 1000)
	binary.BigEndian.PutUint16(data[head+50:head+52], 1)

	hhea := int(hheaOffset)
	binary.BigEndian.PutUint16(data[hhea+34:hhea+36], uint16(numGlyphs))

	hmtx := int(hmtxOffset)
	for i, metric := range metrics {
		binary.BigEndian.PutUint16(data[hmtx+i*4:hmtx+i*4+2], metric.advance)
		binary.BigEndian.PutUint16(data[hmtx+i*4+2:hmtx+i*4+4], uint16(metric.lsb))
	}

	loca := int(locaOffset)
	for i, offset := range offsets {
		binary.BigEndian.PutUint32(data[loca+i*4:loca+i*4+4], offset)
	}

	maxp := int(maxpOffset)
	binary.BigEndian.PutUint32(data[maxp:maxp+4], 0x00010000)
	binary.BigEndian.PutUint16(data[maxp+4:maxp+6], uint16(numGlyphs))

	f, err := NewLoader(&mockSystem{}).LoadFace(&mockStream{data: data})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face := f.(*Face)
	if err := face.SetPixelSizes(1000, 1000); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}
	return face
}

func loadCFFSlotMetricsTestFace(t *testing.T) *Face {
	t.Helper()
	tables := []sfntTestTable{
		{tag: "head", data: buildMetricsTestHeadTable()},
		{tag: "maxp", data: buildMetricsTestMaxpTable(2)},
		{tag: "hhea", data: buildMetricsTestHheaTable(2)},
		{tag: "hmtx", data: buildMetricsTestHmtxTable([]metricsGlyph{
			{advance: 500, lsb: 0},
			{advance: 300, lsb: 20},
		})},
		{tag: "vhea", data: buildMetricsTestVheaTable(2)},
		{tag: "vmtx", data: buildMetricsTestVmtxTable([]VMetric{
			{AdvanceHeight: 600, TopSideBearing: 10},
			{AdvanceHeight: 700, TopSideBearing: 30},
		})},
		{tag: "VORG", data: buildMetricsTestVORGTable(880, []VertOriginYMetric{
			{GlyphIndex: 1, VertOriginY: 900},
		})},
		{tag: "CFF2", data: buildCFF2VariationTestTable()},
	}
	loaded, err := NewLoader(&mockSystem{}).LoadFace(&mockStream{data: buildSFNTTestData(t, tables)})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	return loaded.(*Face)
}

func buildMetricsTestHeadTable() []byte {
	data := make([]byte, 54)
	binary.BigEndian.PutUint32(data[0:4], 0x00010000)
	binary.BigEndian.PutUint32(data[12:16], 0x5F0F3CF5)
	binary.BigEndian.PutUint16(data[18:20], 1000)
	binary.BigEndian.PutUint16(data[50:52], 1)
	return data
}

func buildMetricsTestMaxpTable(numGlyphs int) []byte {
	data := make([]byte, 32)
	binary.BigEndian.PutUint32(data[0:4], 0x00010000)
	binary.BigEndian.PutUint16(data[4:6], uint16(numGlyphs))
	return data
}

func buildGlyphNamePostTable() []byte {
	data := make([]byte, 32+2+2*2+1+5)
	binary.BigEndian.PutUint32(data[0:4], 0x00020000)
	binary.BigEndian.PutUint16(data[32:34], 2)
	binary.BigEndian.PutUint16(data[34:36], 258)
	binary.BigEndian.PutUint16(data[36:38], 36)
	data[38] = 5
	copy(data[39:44], "A.alt")
	return data
}

func buildMetricsTestHheaTable(numHMetrics int) []byte {
	data := make([]byte, 36)
	binary.BigEndian.PutUint32(data[0:4], 0x00010000)
	binary.BigEndian.PutUint16(data[34:36], uint16(numHMetrics))
	return data
}

func buildMetricsTestHmtxTable(metrics []metricsGlyph) []byte {
	data := make([]byte, len(metrics)*4)
	for i, metric := range metrics {
		binary.BigEndian.PutUint16(data[i*4:i*4+2], metric.advance)
		binary.BigEndian.PutUint16(data[i*4+2:i*4+4], uint16(metric.lsb))
	}
	return data
}

func buildMetricsTestVheaTable(numVMetrics int) []byte {
	data := make([]byte, 36)
	binary.BigEndian.PutUint32(data[0:4], 0x00011000)
	binary.BigEndian.PutUint16(data[34:36], uint16(numVMetrics))
	return data
}

func buildMetricsTestVmtxTable(metrics []VMetric) []byte {
	data := make([]byte, len(metrics)*4)
	for i, metric := range metrics {
		binary.BigEndian.PutUint16(data[i*4:i*4+2], metric.AdvanceHeight)
		binary.BigEndian.PutUint16(data[i*4+2:i*4+4], uint16(metric.TopSideBearing))
	}
	return data
}

func buildMetricsTestVORGTable(defaultOrigin int16, metrics []VertOriginYMetric) []byte {
	data := make([]byte, 8+len(metrics)*4)
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 0)
	binary.BigEndian.PutUint16(data[4:6], uint16(defaultOrigin))
	binary.BigEndian.PutUint16(data[6:8], uint16(len(metrics)))
	for i, metric := range metrics {
		offset := 8 + i*4
		binary.BigEndian.PutUint16(data[offset:offset+2], metric.GlyphIndex)
		binary.BigEndian.PutUint16(data[offset+2:offset+4], uint16(metric.VertOriginY))
	}
	return data
}

func loadSingleGlyphProgramFace(t *testing.T, glyph []byte) *Face {
	return loadSingleGlyphProgramFaceWithPrograms(t, glyph, nil, make([]byte, 2))
}

func loadSingleGlyphProgramFaceWithPrograms(t *testing.T, glyph []byte, prep []byte, cvt []byte) *Face {
	t.Helper()

	head := make([]byte, 54)
	binary.BigEndian.PutUint16(head[18:20], 1000)
	binary.BigEndian.PutUint16(head[50:52], 1)

	hhea := make([]byte, 36)
	binary.BigEndian.PutUint16(hhea[34:36], 1)

	hmtx := make([]byte, 4)
	binary.BigEndian.PutUint16(hmtx[0:2], 300)
	binary.BigEndian.PutUint16(hmtx[2:4], 20)

	loca := make([]byte, 8)
	binary.BigEndian.PutUint32(loca[4:8], uint32(len(glyph)))

	maxp := make([]byte, 32)
	binary.BigEndian.PutUint32(maxp[0:4], 0x00010000)
	binary.BigEndian.PutUint16(maxp[4:6], 1)

	tables := []sfntTestTable{
		{tag: "glyf", data: glyph},
		{tag: "head", data: head},
		{tag: "hhea", data: hhea},
		{tag: "hmtx", data: hmtx},
		{tag: "loca", data: loca},
		{tag: "maxp", data: maxp},
		{tag: "cvt ", data: cvt},
	}
	if prep != nil {
		tables = append(tables, sfntTestTable{tag: "prep", data: prep})
	}

	loaded, err := NewLoader(&mockSystem{}).LoadFace(&mockStream{data: buildSFNTTestData(t, tables)})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face := loaded.(*Face)
	if err := face.SetPixelSizes(1000, 1000); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}
	return face
}

func simpleOnePointGlyphData(x, y int16, instructions []byte) []byte {
	data := make([]byte, 19+len(instructions))
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], uint16(x))
	binary.BigEndian.PutUint16(data[4:6], uint16(y))
	binary.BigEndian.PutUint16(data[6:8], uint16(x))
	binary.BigEndian.PutUint16(data[8:10], uint16(y))
	binary.BigEndian.PutUint16(data[10:12], 0)
	binary.BigEndian.PutUint16(data[12:14], uint16(len(instructions)))
	copy(data[14:14+len(instructions)], instructions)
	flagsOffset := 14 + len(instructions)
	data[flagsOffset] = 0x01
	binary.BigEndian.PutUint16(data[flagsOffset+1:flagsOffset+3], uint16(x))
	binary.BigEndian.PutUint16(data[flagsOffset+3:flagsOffset+5], uint16(y))
	return data
}

func simpleRectGlyphData(xMin, yMin, xMax, yMax int16) []byte {
	data := make([]byte, 34)
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], uint16(xMin))
	binary.BigEndian.PutUint16(data[4:6], uint16(yMin))
	binary.BigEndian.PutUint16(data[6:8], uint16(xMax))
	binary.BigEndian.PutUint16(data[8:10], uint16(yMax))
	binary.BigEndian.PutUint16(data[10:12], 3)
	binary.BigEndian.PutUint16(data[12:14], 0)

	for i := 0; i < 4; i++ {
		data[14+i] = 0x01
	}

	offset := 18
	for _, dx := range []int16{xMin, xMax - xMin, 0, xMin - xMax} {
		binary.BigEndian.PutUint16(data[offset:offset+2], uint16(dx))
		offset += 2
	}
	for _, dy := range []int16{yMin, 0, yMax - yMin, 0} {
		binary.BigEndian.PutUint16(data[offset:offset+2], uint16(dy))
		offset += 2
	}
	return data
}

type compositeMetricComponent struct {
	glyph uint16
	flags uint16
	dx    int16
	dy    int16
}

func compositeGlyphWithMetricComponents(components []compositeMetricComponent) []byte {
	data := make([]byte, 10+len(components)*8)
	binary.BigEndian.PutUint16(data[0:2], 0xffff)
	offset := 10
	for i, component := range components {
		flags := component.flags | ARG_1_AND_2_ARE_WORDS | ARGS_ARE_XY_VALUES
		if i < len(components)-1 {
			flags |= MORE_COMPONENTS
		}
		binary.BigEndian.PutUint16(data[offset:offset+2], flags)
		binary.BigEndian.PutUint16(data[offset+2:offset+4], component.glyph)
		binary.BigEndian.PutUint16(data[offset+4:offset+6], uint16(component.dx))
		binary.BigEndian.PutUint16(data[offset+6:offset+8], uint16(component.dy))
		offset += 8
	}
	return data
}

type sfntTestTable struct {
	tag  string
	data []byte
}

func align4Test(v uint32) uint32 {
	return (v + 3) &^ 3
}

func buildSFNTTestData(t *testing.T, tables []sfntTestTable) []byte {
	t.Helper()
	headerLen := align4Test(uint32(12 + len(tables)*16))
	data := make([]byte, headerLen)
	binary.BigEndian.PutUint32(data[0:4], 0x00010000)
	binary.BigEndian.PutUint16(data[4:6], uint16(len(tables)))

	offset := headerLen
	for i, table := range tables {
		if len(table.tag) != 4 {
			t.Fatalf("table tag %q is not 4 bytes", table.tag)
		}
		offset = align4Test(offset)
		for uint32(len(data)) < offset {
			data = append(data, 0)
		}
		tableOffset := offset
		data = append(data, table.data...)

		entry := 12 + i*16
		copy(data[entry:entry+4], table.tag)
		binary.BigEndian.PutUint32(data[entry+8:entry+12], tableOffset)
		binary.BigEndian.PutUint32(data[entry+12:entry+16], uint32(len(table.data)))
		offset = tableOffset + uint32(len(table.data))
	}
	return data
}

type loaderTestImageDecoder struct{}

func (loaderTestImageDecoder) Decode(data []byte) (*api.Image, error) {
	if bytes.Equal(data, []byte("mock_png_data")) {
		return &api.Image{Width: 10, Height: 10, Pixels: []byte{1, 2, 3}}, nil
	}
	return nil, errors.New("invalid data")
}

func testSbixData() []byte {
	buf := new(bytes.Buffer)
	binary.Write(buf, binary.BigEndian, uint16(1))
	binary.Write(buf, binary.BigEndian, uint16(1))
	binary.Write(buf, binary.BigEndian, uint32(1))
	binary.Write(buf, binary.BigEndian, uint32(12))

	binary.Write(buf, binary.BigEndian, uint16(109))
	binary.Write(buf, binary.BigEndian, uint16(72))
	binary.Write(buf, binary.BigEndian, uint32(12))
	binary.Write(buf, binary.BigEndian, uint32(33))

	binary.Write(buf, binary.BigEndian, int16(0))
	binary.Write(buf, binary.BigEndian, int16(0))
	binary.Write(buf, binary.BigEndian, uint32(0x706e6720))
	buf.Write([]byte("mock_png_data"))
	return buf.Bytes()
}

func hasNonZeroByte(buf []byte) bool {
	for _, b := range buf {
		if b != 0 {
			return true
		}
	}
	return false
}

func testF2Dot14Bits(v float32) uint16 {
	return uint16(int16(v * 16384))
}

func buildFvarOneAxisTable() []byte {
	data := make([]byte, 36)
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[4:6], 16)
	binary.BigEndian.PutUint16(data[6:8], 2)
	binary.BigEndian.PutUint16(data[8:10], 1)
	binary.BigEndian.PutUint16(data[10:12], 20)
	binary.BigEndian.PutUint16(data[14:16], 4)
	copy(data[16:20], "wght")
	minValue := int32(-1 << 16)
	binary.BigEndian.PutUint32(data[20:24], uint32(minValue))
	binary.BigEndian.PutUint32(data[24:28], 0)
	binary.BigEndian.PutUint32(data[28:32], uint32(int32(1<<16)))
	return data
}

func buildAvarOneAxisHalfToOneTable() []byte {
	data := make([]byte, 26)
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[6:8], 1)
	binary.BigEndian.PutUint16(data[8:10], 4)
	offset := 10
	for _, pair := range [][2]float32{
		{-1, -1},
		{0, 0},
		{0.5, 1},
		{1, 1},
	} {
		binary.BigEndian.PutUint16(data[offset:offset+2], testF2Dot14Bits(pair[0]))
		binary.BigEndian.PutUint16(data[offset+2:offset+4], testF2Dot14Bits(pair[1]))
		offset += 4
	}
	return data
}

const (
	testCFFOpCharStrings    = 17
	testCFFOpPrivate        = 18
	testCFFOpVariationStore = 24
	testCFFOpFDArray        = 12<<8 | 36
	testCFFOpFDSelect       = 12<<8 | 37
	testCFFOpPrivateVSIndex = 22
)

func buildCFF2VariationTestTable() []byte {
	n := testCFF2CharStringNumber
	globalSubrs := testCFF2Index32Bytes()
	charStrings := testCFF2Index32Bytes(
		[]byte{n(0), n(0), 21},
		[]byte{n(10), n(20), n(5), n(7), n(-3), n(11), n(2), 16, 21},
	)
	fdSelect := []byte{0, 0, 1}
	private1 := append(testCFF2DictInt32(1), byte(testCFFOpPrivateVSIndex))
	vstore := testCFF2VariationStoreBytes()

	const topDictSize = 26
	charStringsOffset := 5 + topDictSize + len(globalSubrs)
	fdSelectOffset := charStringsOffset + len(charStrings)
	fdArrayOffset := fdSelectOffset + len(fdSelect)

	fd0 := testCFF2DictEntry(testCFFOpPrivate, 0, 0)
	fd1Placeholder := testCFF2DictEntry(testCFFOpPrivate, len(private1), 0)
	fdArrayLen := len(testCFF2Index32Bytes(fd0, fd1Placeholder))
	private1Offset := fdArrayOffset + fdArrayLen
	fd1 := testCFF2DictEntry(testCFFOpPrivate, len(private1), private1Offset)
	fdArray := testCFF2Index32Bytes(fd0, fd1)
	vstoreOffset := private1Offset + len(private1)

	topDict := make([]byte, 0, topDictSize)
	topDict = append(topDict, testCFF2DictEntry(testCFFOpCharStrings, charStringsOffset)...)
	topDict = append(topDict, testCFF2DictEntry(testCFFOpVariationStore, vstoreOffset)...)
	topDict = append(topDict, testCFF2DictEntry(testCFFOpFDArray, fdArrayOffset)...)
	topDict = append(topDict, testCFF2DictEntry(testCFFOpFDSelect, fdSelectOffset)...)

	header := []byte{2, 0, 5, 0, topDictSize}
	data := append([]byte{}, header...)
	data = append(data, topDict...)
	data = append(data, globalSubrs...)
	data = append(data, charStrings...)
	data = append(data, fdSelect...)
	data = append(data, fdArray...)
	data = append(data, private1...)
	data = append(data, vstore...)
	return data
}

func testCFF2CharStringNumber(v int) byte {
	if v < -107 || v > 107 {
		panic("test charstring number out of single-byte range")
	}
	return byte(v + 139)
}

func testCFF2Index32Bytes(objects ...[]byte) []byte {
	total := 0
	for _, obj := range objects {
		total += len(obj)
	}
	if total > 254 {
		panic("test INDEX data too large for offSize 1")
	}

	data := make([]byte, 4, 4+1+len(objects)+1+total)
	binary.BigEndian.PutUint32(data, uint32(len(objects)))
	if len(objects) == 0 {
		return data
	}
	data = append(data, 1)
	next := 1
	data = append(data, byte(next))
	for _, obj := range objects {
		next += len(obj)
		data = append(data, byte(next))
	}
	for _, obj := range objects {
		data = append(data, obj...)
	}
	return data
}

func testCFF2DictInt32(v int) []byte {
	return []byte{
		29,
		byte(v >> 24),
		byte(v >> 16),
		byte(v >> 8),
		byte(v),
	}
}

func testCFF2DictOperator(op int) []byte {
	if op >= 12<<8 {
		return []byte{12, byte(op - (12 << 8))}
	}
	return []byte{byte(op)}
}

func testCFF2DictEntry(op int, values ...int) []byte {
	data := make([]byte, 0, len(values)*5+2)
	for _, v := range values {
		data = append(data, testCFF2DictInt32(v)...)
	}
	return append(data, testCFF2DictOperator(op)...)
}

func testCFF2VariationStoreBytes() []byte {
	itemStore := make([]byte, 0, 50)
	itemStore = append(itemStore, 0, 1)
	itemStore = append(itemStore, 0, 0, 0, 16)
	itemStore = append(itemStore, 0, 2)
	itemStore = append(itemStore, 0, 0, 0, 32)
	itemStore = append(itemStore, 0, 0, 0, 40)

	itemStore = append(itemStore, 0, 1)
	itemStore = append(itemStore, 0, 2)
	itemStore = appendCFF2F2Dot14(itemStore, 0, 1, 1)
	itemStore = appendCFF2F2Dot14(itemStore, 0, 0.5, 1)

	itemStore = append(itemStore, 0, 0)
	itemStore = append(itemStore, 0, 0)
	itemStore = append(itemStore, 0, 1)
	itemStore = append(itemStore, 0, 0)

	itemStore = append(itemStore, 0, 0)
	itemStore = append(itemStore, 0, 0)
	itemStore = append(itemStore, 0, 2)
	itemStore = append(itemStore, 0, 0)
	itemStore = append(itemStore, 0, 1)

	data := make([]byte, 2, 2+len(itemStore))
	binary.BigEndian.PutUint16(data, uint16(len(itemStore)))
	return append(data, itemStore...)
}

func appendCFF2F2Dot14(data []byte, values ...float64) []byte {
	for _, v := range values {
		raw := int16(v * 16384)
		data = append(data, byte(raw>>8), byte(raw))
	}
	return data
}

func buildCvarOneAxisDeltaTable(delta int8) []byte {
	data := make([]byte, 16)
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[4:6], 1)
	binary.BigEndian.PutUint16(data[6:8], 14)
	binary.BigEndian.PutUint16(data[8:10], 2)
	binary.BigEndian.PutUint16(data[10:12], 0x8000)
	binary.BigEndian.PutUint16(data[12:14], testF2Dot14Bits(1))
	data[14] = 0
	data[15] = byte(delta)
	return data
}

type mvarTestRecord struct {
	tag   string
	delta int16
}

func buildMvarOneAxisTable(records []mvarTestRecord) []byte {
	headerLen := 12 + len(records)*8
	data := make([]byte, headerLen+26+8+len(records)*2)
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[6:8], 8)
	binary.BigEndian.PutUint16(data[8:10], uint16(len(records)))
	binary.BigEndian.PutUint16(data[10:12], uint16(headerLen))
	for i, record := range records {
		off := 12 + i*8
		copy(data[off:off+4], record.tag)
		binary.BigEndian.PutUint16(data[off+6:off+8], uint16(i))
	}

	ivs := headerLen
	binary.BigEndian.PutUint16(data[ivs:ivs+2], 1)
	binary.BigEndian.PutUint32(data[ivs+2:ivs+6], 16)
	binary.BigEndian.PutUint16(data[ivs+6:ivs+8], 1)
	binary.BigEndian.PutUint32(data[ivs+8:ivs+12], 26)

	regionList := ivs + 16
	binary.BigEndian.PutUint16(data[regionList:regionList+2], 1)
	binary.BigEndian.PutUint16(data[regionList+2:regionList+4], 1)
	binary.BigEndian.PutUint16(data[regionList+6:regionList+8], testF2Dot14Bits(1))
	binary.BigEndian.PutUint16(data[regionList+8:regionList+10], testF2Dot14Bits(1))

	variationData := ivs + 26
	binary.BigEndian.PutUint16(data[variationData:variationData+2], uint16(len(records)))
	binary.BigEndian.PutUint16(data[variationData+2:variationData+4], 1)
	binary.BigEndian.PutUint16(data[variationData+4:variationData+6], 1)
	deltaOffset := variationData + 8
	for i, record := range records {
		binary.BigEndian.PutUint16(data[deltaOffset+i*2:deltaOffset+i*2+2], uint16(record.delta))
	}
	return data
}

func buildGvarOneGlyphDeltasTable() []byte {
	glyphData := []byte{
		0, 1, // tupleVariationCount
		0, 10, // dataOffset
		0, 7, // variationDataSize
		0x80, 0, // embedded peak tuple
		0x40, 0, // peak = 1.0
		4, 10, 0, 30, 0, 0, // five X byte deltas: contour, left, right, top, bottom
		0x84, // five zero Y deltas
	}
	if len(glyphData)%2 != 0 {
		glyphData = append(glyphData, 0)
	}

	data := make([]byte, 24)
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[4:6], 1)
	binary.BigEndian.PutUint16(data[12:14], 1)
	binary.BigEndian.PutUint32(data[16:20], 24)
	binary.BigEndian.PutUint16(data[22:24], uint16(len(glyphData)/2))
	return append(data, glyphData...)
}

func buildGvarCompositePseudoDeltasTable() []byte {
	glyphData := []byte{
		0, 1, // tupleVariationCount
		0, 10, // dataOffset
		0, 8, // variationDataSize
		0x80, 0, // embedded peak tuple
		0x40, 0, // peak = 1.0
		5, 10, 246, 0, 40, 0, 0, // component0 +10, component1 -10, right phantom +40
		0x85, // six zero Y deltas
	}
	if len(glyphData)%2 != 0 {
		glyphData = append(glyphData, 0)
	}

	data := make([]byte, 28)
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[4:6], 1)
	binary.BigEndian.PutUint16(data[12:14], 3)
	binary.BigEndian.PutUint32(data[16:20], 28)
	endOffset := uint16(len(glyphData) / 2)
	binary.BigEndian.PutUint16(data[22:24], endOffset)
	binary.BigEndian.PutUint16(data[24:26], endOffset)
	binary.BigEndian.PutUint16(data[26:28], endOffset)
	return append(data, glyphData...)
}

func buildHvarAdvanceDeltaTable(delta int16) []byte {
	data := make([]byte, 56)
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint32(data[4:8], 20)

	ivs := 20
	binary.BigEndian.PutUint16(data[ivs:ivs+2], 1)
	binary.BigEndian.PutUint32(data[ivs+2:ivs+6], 16)
	binary.BigEndian.PutUint16(data[ivs+6:ivs+8], 1)
	binary.BigEndian.PutUint32(data[ivs+8:ivs+12], 26)

	regionList := ivs + 16
	binary.BigEndian.PutUint16(data[regionList:regionList+2], 1)
	binary.BigEndian.PutUint16(data[regionList+2:regionList+4], 1)
	binary.BigEndian.PutUint16(data[regionList+6:regionList+8], 0x4000)
	binary.BigEndian.PutUint16(data[regionList+8:regionList+10], 0x4000)

	variationData := ivs + 26
	binary.BigEndian.PutUint16(data[variationData:variationData+2], 1)
	binary.BigEndian.PutUint16(data[variationData+2:variationData+4], 1)
	binary.BigEndian.PutUint16(data[variationData+4:variationData+6], 1)
	binary.BigEndian.PutUint16(data[variationData+8:variationData+10], uint16(delta))
	return data
}

func loadVariableGlyphTestFace(t *testing.T, gvar []byte, hvar []byte) *Face {
	return loadVariableGlyphTestFaceWithTables(t, gvar, hvar)
}

func loadVariableGlyphTestFaceWithTables(t *testing.T, gvar []byte, hvar []byte, extraTables ...sfntTestTable) *Face {
	t.Helper()
	glyph := simpleOnePointGlyphData(50, 0, nil)

	head := make([]byte, 54)
	binary.BigEndian.PutUint16(head[18:20], 1000)
	binary.BigEndian.PutUint16(head[50:52], 1)

	hhea := make([]byte, 36)
	binary.BigEndian.PutUint16(hhea[34:36], 1)

	hmtx := make([]byte, 4)
	binary.BigEndian.PutUint16(hmtx[0:2], 300)
	binary.BigEndian.PutUint16(hmtx[2:4], 20)

	loca := make([]byte, 8)
	binary.BigEndian.PutUint32(loca[4:8], uint32(len(glyph)))

	maxp := make([]byte, 32)
	binary.BigEndian.PutUint32(maxp[0:4], 0x00010000)
	binary.BigEndian.PutUint16(maxp[4:6], 1)

	tables := []sfntTestTable{
		{tag: "glyf", data: glyph},
		{tag: "head", data: head},
		{tag: "hhea", data: hhea},
		{tag: "hmtx", data: hmtx},
		{tag: "loca", data: loca},
		{tag: "maxp", data: maxp},
		{tag: "fvar", data: buildFvarOneAxisTable()},
	}
	if gvar != nil {
		tables = append(tables, sfntTestTable{tag: "gvar", data: gvar})
	}
	if hvar != nil {
		tables = append(tables, sfntTestTable{tag: "HVAR", data: hvar})
	}
	tables = append(tables, extraTables...)

	loaded, err := NewLoader(&mockSystem{}).LoadFace(&mockStream{data: buildSFNTTestData(t, tables)})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face := loaded.(*Face)
	if err := face.SetPixelSizes(1000, 1000); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}
	return face
}

func TestLoadGlyphAppliesGvarDeltas(t *testing.T) {
	face := loadVariableGlyphTestFace(t, buildGvarOneGlyphDeltasTable(), nil)
	if err := face.SetVariationNormalizedCoordinates([]float32{1}); err != nil {
		t.Fatalf("SetVariationNormalizedCoordinates failed: %v", err)
	}

	advance, lsb, err := face.GetGlyphMetrics(0)
	if err != nil {
		t.Fatalf("GetGlyphMetrics failed: %v", err)
	}
	if advance != 300<<6 || lsb != 20<<6 {
		t.Fatalf("pre-load metrics got advance=%d lsb=%d, want %d %d", advance, lsb, 300<<6, 20<<6)
	}

	slot, err := face.LoadGlyph(0, api.LoadNoHinting)
	if err != nil {
		t.Fatalf("LoadGlyph failed: %v", err)
	}
	points := slot.GetOutline().GetPoints()
	if len(points) != 1 {
		t.Fatalf("point count = %d, want 1", len(points))
	}
	if got, want := points[0].X, int32(30<<6); got != want {
		t.Fatalf("gvar-adjusted point X = %d, want %d", got, want)
	}

	advance, lsb, err = face.GetGlyphMetrics(0)
	if err != nil {
		t.Fatalf("GetGlyphMetrics after LoadGlyph failed: %v", err)
	}
	if advance != 330<<6 || lsb != 30<<6 {
		t.Fatalf("gvar-adjusted metrics got advance=%d lsb=%d, want %d %d", advance, lsb, 330<<6, 30<<6)
	}
}

func TestVariationCoordinatesApplyHVARAdvanceAndClearMetricsCache(t *testing.T) {
	face := loadVariableGlyphTestFace(t, nil, buildHvarAdvanceDeltaTable(40))
	if err := face.SetVariationNormalizedCoordinates([]float32{1}); err != nil {
		t.Fatalf("SetVariationNormalizedCoordinates failed: %v", err)
	}

	advance, lsb, err := face.GetGlyphMetrics(0)
	if err != nil {
		t.Fatalf("GetGlyphMetrics failed: %v", err)
	}
	if advance != 340<<6 || lsb != 20<<6 {
		t.Fatalf("HVAR metrics got advance=%d lsb=%d, want %d %d", advance, lsb, 340<<6, 20<<6)
	}

	if _, err := face.LoadGlyph(0, api.LoadNoHinting); err != nil {
		t.Fatalf("LoadGlyph failed: %v", err)
	}
	if err := face.SetVariationNormalizedCoordinates([]float32{0}); err != nil {
		t.Fatalf("reset variation coordinates failed: %v", err)
	}

	advance, lsb, err = face.GetGlyphMetrics(0)
	if err != nil {
		t.Fatalf("GetGlyphMetrics after reset failed: %v", err)
	}
	if advance != 300<<6 || lsb != 20<<6 {
		t.Fatalf("reset metrics got advance=%d lsb=%d, want %d %d", advance, lsb, 300<<6, 20<<6)
	}
}

func TestVariationDesignCoordinatesUseLoadedAvarMapping(t *testing.T) {
	face := loadVariableGlyphTestFaceWithTables(
		t,
		nil,
		buildHvarAdvanceDeltaTable(40),
		sfntTestTable{tag: "avar", data: buildAvarOneAxisHalfToOneTable()},
	)
	if err := face.SetVariationDesignCoordinates([]ftvar.Fixed{ftvar.FloatToFixed(0.5)}); err != nil {
		t.Fatalf("SetVariationDesignCoordinates failed: %v", err)
	}

	advance, lsb, err := face.GetGlyphMetrics(0)
	if err != nil {
		t.Fatalf("GetGlyphMetrics failed: %v", err)
	}
	if advance != 340<<6 || lsb != 20<<6 {
		t.Fatalf("avar-adjusted HVAR metrics got advance=%d lsb=%d, want %d %d", advance, lsb, 340<<6, 20<<6)
	}
}

func TestMVARMetricDeltasRefreshWithVariationCoordinates(t *testing.T) {
	mvar, err := ftvar.ParseMVAR(&mockStream{data: buildMvarOneAxisTable([]mvarTestRecord{
		{tag: "cpht", delta: 4},
		{tag: "hasc", delta: 20},
		{tag: "hcof", delta: 2},
		{tag: "unds", delta: 3},
		{tag: "vasc", delta: 10},
	})})
	if err != nil {
		t.Fatalf("ParseMVAR failed: %v", err)
	}
	ve := ftvar.NewVariationEngine(&ftvar.FvarTable{
		Axes: []ftvar.AxisRecord{{Tag: stringToTag("wght"), MinValue: -1 << 16, MaxValue: 1 << 16}},
	}, nil, nil, nil)
	ve.SetMVAR(mvar)

	baseHhea := HheaTable{CaretOffset: 5}
	baseVhea := VheaTable{Ascent: 700}
	baseOS2 := OS2Table{STypoAscender: 800, SCapHeight: 600}
	basePost := PostTable{UnderlineThickness: 50}
	face := &Face{
		varEngine:   ve,
		hhea:        baseHhea,
		baseHhea:    baseHhea,
		hasBaseHhea: true,
		vhea:        baseVhea,
		baseVhea:    baseVhea,
		hasBaseVhea: true,
		os2:         baseOS2,
		baseOS2:     baseOS2,
		hasBaseOS2:  true,
		post:        basePost,
		basePost:    basePost,
		hasBasePost: true,
	}

	if err := face.SetVariationNormalizedCoordinates([]float32{1}); err != nil {
		t.Fatalf("SetVariationNormalizedCoordinates failed: %v", err)
	}
	if face.os2.STypoAscender != 820 || face.os2.SCapHeight != 604 {
		t.Fatalf("OS/2 MVAR metrics = ascender %d capHeight %d, want 820 604", face.os2.STypoAscender, face.os2.SCapHeight)
	}
	if face.vhea.Ascent != 710 {
		t.Fatalf("vhea ascent = %d, want 710", face.vhea.Ascent)
	}
	if face.hhea.CaretOffset != 7 {
		t.Fatalf("hhea caret offset = %d, want 7", face.hhea.CaretOffset)
	}
	if face.post.UnderlineThickness != 53 {
		t.Fatalf("post underline thickness = %d, want 53", face.post.UnderlineThickness)
	}

	if err := face.SetVariationNormalizedCoordinates([]float32{0}); err != nil {
		t.Fatalf("reset variation coordinates failed: %v", err)
	}
	if face.os2.STypoAscender != 800 || face.vhea.Ascent != 700 || face.hhea.CaretOffset != 5 || face.post.UnderlineThickness != 50 {
		t.Fatalf("MVAR reset did not restore base metrics: os2=%+v vhea=%+v hhea=%+v post=%+v", face.os2, face.vhea, face.hhea, face.post)
	}
}

func TestCompositeGlyphAppliesGvarPseudoPointDeltas(t *testing.T) {
	composite := compositeGlyphWithMetricComponents([]compositeMetricComponent{
		{glyph: 1},
		{glyph: 2},
	})
	component1 := simpleOnePointGlyphData(30, 0, nil)
	component2 := simpleOnePointGlyphData(90, 0, nil)
	glyf := append(append(append([]byte{}, composite...), component1...), component2...)

	head := make([]byte, 54)
	binary.BigEndian.PutUint16(head[18:20], 1000)
	binary.BigEndian.PutUint16(head[50:52], 1)

	hhea := make([]byte, 36)
	binary.BigEndian.PutUint16(hhea[34:36], 3)

	hmtx := make([]byte, 12)
	binary.BigEndian.PutUint16(hmtx[0:2], 100)
	binary.BigEndian.PutUint16(hmtx[2:4], 5)
	binary.BigEndian.PutUint16(hmtx[4:6], 300)
	binary.BigEndian.PutUint16(hmtx[6:8], 30)
	binary.BigEndian.PutUint16(hmtx[8:10], 700)
	binary.BigEndian.PutUint16(hmtx[10:12], 70)

	loca := make([]byte, 16)
	binary.BigEndian.PutUint32(loca[4:8], uint32(len(composite)))
	binary.BigEndian.PutUint32(loca[8:12], uint32(len(composite)+len(component1)))
	binary.BigEndian.PutUint32(loca[12:16], uint32(len(glyf)))

	maxp := make([]byte, 32)
	binary.BigEndian.PutUint32(maxp[0:4], 0x00010000)
	binary.BigEndian.PutUint16(maxp[4:6], 3)

	tables := []sfntTestTable{
		{tag: "glyf", data: glyf},
		{tag: "head", data: head},
		{tag: "hhea", data: hhea},
		{tag: "hmtx", data: hmtx},
		{tag: "loca", data: loca},
		{tag: "maxp", data: maxp},
		{tag: "fvar", data: buildFvarOneAxisTable()},
		{tag: "gvar", data: buildGvarCompositePseudoDeltasTable()},
	}
	loaded, err := NewLoader(&mockSystem{}).LoadFace(&mockStream{data: buildSFNTTestData(t, tables)})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face := loaded.(*Face)
	if err := face.SetPixelSizes(1000, 1000); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}
	if err := face.SetVariationNormalizedCoordinates([]float32{1}); err != nil {
		t.Fatalf("SetVariationNormalizedCoordinates failed: %v", err)
	}

	slot, err := face.LoadGlyph(0, api.LoadNoHinting)
	if err != nil {
		t.Fatalf("LoadGlyph failed: %v", err)
	}
	points := slot.GetOutline().GetPoints()
	if len(points) != 2 {
		t.Fatalf("composite point count = %d, want 2", len(points))
	}
	if got, want := points[0].X, int32(45<<6); got != want {
		t.Fatalf("component 0 X = %d, want %d", got, want)
	}
	if got, want := points[1].X, int32(85<<6); got != want {
		t.Fatalf("component 1 X = %d, want %d", got, want)
	}

	advance, lsb, err := face.GetGlyphMetrics(0)
	if err != nil {
		t.Fatalf("GetGlyphMetrics failed: %v", err)
	}
	if advance != 140<<6 || lsb != 45<<6 {
		t.Fatalf("composite gvar metrics got advance=%d lsb=%d, want %d %d", advance, lsb, 140<<6, 45<<6)
	}
}

func TestLoadGlyphUnhintedMetricsUseBBoxLSBPhantoms(t *testing.T) {
	glyph := simpleOnePointGlyphData(50, 0, nil)
	face := loadGlyphMetricsTestFace(t, []uint32{0, uint32(len(glyph))}, glyph, []metricsGlyph{
		{advance: 300, lsb: 20},
	})

	advance, lsb, err := face.GetGlyphMetrics(0)
	if err != nil {
		t.Fatalf("GetGlyphMetrics failed: %v", err)
	}
	if advance != 300<<6 || lsb != 20<<6 {
		t.Fatalf("table metrics got advance=%d lsb=%d, want %d %d", advance, lsb, 300<<6, 20<<6)
	}

	slot, err := face.LoadGlyph(0, api.LoadNoHinting)
	if err != nil {
		t.Fatalf("LoadGlyph failed: %v", err)
	}
	points := slot.GetOutline().GetPoints()
	if len(points) != 1 {
		t.Fatalf("external outline point count = %d, want 1", len(points))
	}
	if got, want := points[0].X, int32(20<<6); got != want {
		t.Fatalf("origin-translated point X = %d, want %d", got, want)
	}

	advance, lsb, err = face.GetGlyphMetrics(0)
	if err != nil {
		t.Fatalf("GetGlyphMetrics after LoadGlyph failed: %v", err)
	}
	if advance != 300<<6 || lsb != 20<<6 {
		t.Fatalf("loaded metrics got advance=%d lsb=%d, want %d %d", advance, lsb, 300<<6, 20<<6)
	}
}

func TestLoadGlyphHintedPhantomAdvanceUpdatesMetrics(t *testing.T) {
	instructions := []byte{
		0xB1, 2, 64, // PUSHB[2] point 2, 1px distance
		0x38, // SHPIX
	}
	glyph := simpleOnePointGlyphData(20, 0, instructions)
	face := loadGlyphMetricsTestFace(t, []uint32{0, uint32(len(glyph))}, glyph, []metricsGlyph{
		{advance: 300, lsb: 20},
	})

	slot, err := face.LoadGlyph(0, api.LoadTargetMono)
	if err != nil {
		t.Fatalf("LoadGlyph failed: %v", err)
	}
	points := slot.GetOutline().GetPoints()
	if len(points) != 1 {
		t.Fatalf("external outline point count = %d, want 1", len(points))
	}

	advance, lsb, err := face.GetGlyphMetrics(0)
	if err != nil {
		t.Fatalf("GetGlyphMetrics failed: %v", err)
	}
	if advance != 301<<6 || lsb != 20<<6 {
		t.Fatalf("hinted metrics got advance=%d lsb=%d, want %d %d", advance, lsb, 301<<6, 20<<6)
	}
	if concrete, ok := slot.(*GlyphSlot); !ok || !concrete.hasMetrics || concrete.metrics.advance != 301<<6 {
		t.Fatalf("slot metrics were not updated from hinted phantoms: %#v", slot)
	}
}

func TestLoadGlyphHintedMetricsArePixelFitted(t *testing.T) {
	glyph := simpleRectGlyphData(50, -150, 550, 700)
	face := loadGlyphMetricsTestFace(t, []uint32{0, uint32(len(glyph))}, glyph, []metricsGlyph{
		{advance: 755, lsb: 50},
	})
	if err := face.SetPixelSizes(12, 12); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}

	slot, err := face.LoadGlyph(0, api.LoadDefault)
	if err != nil {
		t.Fatalf("LoadGlyph failed: %v", err)
	}
	metrics, ok := api.GetGlyphSlotMetrics(slot)
	if !ok {
		t.Fatal("glyph slot metrics unavailable")
	}

	scaledMinX := face.scaleFUnitsX(50)
	scaledMinY := face.scaleFUnitsY(-150)
	scaledMaxX := face.scaleFUnitsX(550)
	scaledMaxY := face.scaleFUnitsY(700)
	wantBearingX := floorToPixel26Dot6(scaledMinX)
	wantBearingY := ceilToPixel26Dot6(scaledMaxY)
	wantWidth := ceilToPixel26Dot6(scaledMaxX) - wantBearingX
	wantHeight := wantBearingY - floorToPixel26Dot6(scaledMinY)
	wantAdvance := roundToPixel26Dot6(face.scaleFUnitsX(755))

	if metrics.Width != wantWidth || metrics.Height != wantHeight {
		t.Fatalf("pixel-fitted bounds got width=%d height=%d, want %d %d", metrics.Width, metrics.Height, wantWidth, wantHeight)
	}
	if metrics.HoriBearingX != wantBearingX || metrics.HoriBearingY != wantBearingY || metrics.HoriAdvance != wantAdvance {
		t.Fatalf("pixel-fitted horizontal metrics mismatch: %+v, want bearingX=%d bearingY=%d advance=%d",
			metrics, wantBearingX, wantBearingY, wantAdvance)
	}

	advance, lsb, err := face.GetGlyphMetrics(0)
	if err != nil {
		t.Fatalf("GetGlyphMetrics failed: %v", err)
	}
	if advance != wantAdvance || lsb != wantBearingX {
		t.Fatalf("loaded hinted metrics got advance=%d lsb=%d, want %d %d", advance, lsb, wantAdvance, wantBearingX)
	}
}

func TestGlyphSlotMetricsProviderUsesLoadedPhantoms(t *testing.T) {
	glyph := simpleRectGlyphData(50, -10, 90, 40)
	face := loadGlyphMetricsTestFace(t, []uint32{0, uint32(len(glyph))}, glyph, []metricsGlyph{
		{advance: 300, lsb: 20},
	})

	slot, err := face.LoadGlyph(0, api.LoadNoHinting)
	if err != nil {
		t.Fatalf("LoadGlyph failed: %v", err)
	}

	metrics, ok := api.GetGlyphSlotMetrics(slot)
	if !ok {
		t.Fatal("glyph slot metrics unavailable")
	}
	if metrics.Width != 40<<6 || metrics.Height != 50<<6 {
		t.Fatalf("slot bounds got width=%d height=%d, want %d %d", metrics.Width, metrics.Height, 40<<6, 50<<6)
	}
	if metrics.HoriBearingX != 20<<6 || metrics.HoriBearingY != 40<<6 || metrics.HoriAdvance != 300<<6 {
		t.Fatalf("horizontal slot metrics mismatch: %+v", metrics)
	}
	if metrics.VertAdvance != 1000<<6 {
		t.Fatalf("vertical advance = %d, want %d", metrics.VertAdvance, 1000<<6)
	}
	if metrics.VertBearingX != (20<<6)-(300<<6)/2 {
		t.Fatalf("synthetic vertical bearing X = %d", metrics.VertBearingX)
	}
	if metrics.VertBearingY != ((1000<<6)-(50<<6))/2 {
		t.Fatalf("synthetic vertical bearing Y = %d", metrics.VertBearingY)
	}
}

func TestGlyphSlotMetricsUseExplicitVerticalMetrics(t *testing.T) {
	glyph := simpleRectGlyphData(50, -10, 90, 40)
	face := loadGlyphMetricsTestFace(t, []uint32{0, uint32(len(glyph))}, glyph, []metricsGlyph{
		{advance: 300, lsb: 20},
	})
	face.vhea.NumOfLongVerMetrics = 1
	face.vmtx = VmtxTable{VMetrics: []VMetric{{AdvanceHeight: 700, TopSideBearing: 30}}}

	slot, err := face.LoadGlyph(0, api.LoadNoHinting|api.LoadVerticalLayout)
	if err != nil {
		t.Fatalf("LoadGlyph failed: %v", err)
	}
	metrics, ok := api.GetGlyphSlotMetrics(slot)
	if !ok {
		t.Fatal("glyph slot metrics unavailable")
	}
	if metrics.VertAdvance != 700<<6 {
		t.Fatalf("vertical advance = %d, want %d", metrics.VertAdvance, 700<<6)
	}
	if metrics.VertBearingX != (20<<6)-(300<<6)/2 {
		t.Fatalf("vertical bearing X = %d, want %d", metrics.VertBearingX, (20<<6)-(300<<6)/2)
	}
	if metrics.VertBearingY != 30<<6 {
		t.Fatalf("vertical bearing Y = %d, want %d", metrics.VertBearingY, 30<<6)
	}
}

func TestGlyphSlotMetricsExplicitVerticalNoScaleStaysUnscaled(t *testing.T) {
	glyph := simpleRectGlyphData(50, -10, 90, 40)
	face := loadGlyphMetricsTestFace(t, []uint32{0, uint32(len(glyph))}, glyph, []metricsGlyph{
		{advance: 300, lsb: 20},
	})
	face.vhea.NumOfLongVerMetrics = 1
	face.vmtx = VmtxTable{VMetrics: []VMetric{{AdvanceHeight: 701, TopSideBearing: 31}}}
	if err := face.SetPixelSizes(333, 333); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}

	scaledSlot, err := face.LoadGlyph(0, api.LoadNoHinting)
	if err != nil {
		t.Fatalf("LoadGlyph scaled failed: %v", err)
	}
	scaledMetrics, ok := api.GetGlyphSlotMetrics(scaledSlot)
	if !ok {
		t.Fatal("scaled glyph slot metrics unavailable")
	}
	if scaledMetrics.VertAdvance != face.scaleFUnitsY(701) || scaledMetrics.VertBearingY != face.scaleFUnitsY(31) {
		t.Fatalf("scaled vertical metrics mismatch: %+v", scaledMetrics)
	}

	noScaleSlot, err := face.LoadGlyph(0, api.LoadNoScale|api.LoadVerticalLayout)
	if err != nil {
		t.Fatalf("LoadGlyph no-scale failed: %v", err)
	}
	noScaleMetrics, ok := api.GetGlyphSlotMetrics(noScaleSlot)
	if !ok {
		t.Fatal("no-scale glyph slot metrics unavailable")
	}
	if noScaleMetrics.VertAdvance != 701<<6 || noScaleMetrics.VertBearingY != 31<<6 {
		t.Fatalf("no-scale vertical metrics mismatch: %+v", noScaleMetrics)
	}
	if noScaleMetrics.VertBearingX != (20<<6)-(300<<6)/2 {
		t.Fatalf("no-scale vertical bearing X = %d, want %d", noScaleMetrics.VertBearingX, (20<<6)-(300<<6)/2)
	}
}

func TestCFFSlotMetricsUseVORGVerticalOrigin(t *testing.T) {
	face := loadCFFSlotMetricsTestFace(t)
	if err := face.SetPixelSizes(500, 500); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}

	slot, err := face.LoadGlyph(1, api.LoadNoScale|api.LoadVerticalLayout)
	if err != nil {
		t.Fatalf("LoadGlyph failed: %v", err)
	}
	metrics, ok := api.GetGlyphSlotMetrics(slot)
	if !ok {
		t.Fatal("glyph slot metrics unavailable")
	}
	// For CFF/CFF2 faces, FreeType sets HoriBearingX from the outline cbox.xMin
	// (10<<6 for buildCFF2VariationTestTable glyph 1) rather than hmtx.lsb.
	if metrics.HoriBearingX != 10<<6 || metrics.HoriAdvance != 300<<6 {
		t.Fatalf("horizontal CFF slot metrics mismatch: %+v", metrics)
	}
	if metrics.VertAdvance != 700<<6 {
		t.Fatalf("CFF vertical advance = %d, want %d", metrics.VertAdvance, 700<<6)
	}
	if metrics.VertBearingX != (10<<6)-(300<<6)/2 {
		t.Fatalf("CFF vertical bearing X = %d, want %d", metrics.VertBearingX, (10<<6)-(300<<6)/2)
	}
	if metrics.VertBearingY != (900<<6)-metrics.HoriBearingY {
		t.Fatalf("CFF VORG vertical bearing Y = %d, want %d", metrics.VertBearingY, (900<<6)-metrics.HoriBearingY)
	}
}

func TestLoadGlyphNoScaleLeavesMetricsUnscaledAndAppliesOriginTranslation(t *testing.T) {
	glyph := simpleRectGlyphData(50, 0, 90, 40)
	face := loadGlyphMetricsTestFace(t, []uint32{0, uint32(len(glyph))}, glyph, []metricsGlyph{
		{advance: 300, lsb: 20},
	})
	if err := face.SetPixelSizes(500, 500); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}

	slot, err := face.LoadGlyph(0, api.LoadNoScale)
	if err != nil {
		t.Fatalf("LoadGlyph failed: %v", err)
	}
	points := slot.GetOutline().GetPoints()
	if got, want := points[0].X, int32(20<<6); got != want {
		t.Fatalf("NoScale point X = %d, want %d", got, want)
	}

	metrics, ok := api.GetGlyphSlotMetrics(slot)
	if !ok {
		t.Fatal("glyph slot metrics unavailable")
	}
	if metrics.Width != 40<<6 || metrics.HoriBearingX != 20<<6 || metrics.HoriAdvance != 300<<6 {
		t.Fatalf("NoScale slot metrics mismatch: %+v", metrics)
	}

	advance, lsb, err := face.GetGlyphMetrics(0)
	if err != nil {
		t.Fatalf("GetGlyphMetrics failed: %v", err)
	}
	if advance != 150<<6 || lsb != 10<<6 {
		t.Fatalf("NoScale load polluted scaled metrics: advance=%d lsb=%d", advance, lsb)
	}
}

func TestLoadGlyphRenderStoresBitmap(t *testing.T) {
	glyph := simpleRectGlyphData(0, 0, 10, 10)
	face := loadGlyphMetricsTestFace(t, []uint32{0, uint32(len(glyph))}, glyph, []metricsGlyph{
		{advance: 12, lsb: 0},
	})

	slot, err := face.LoadGlyph(0, api.LoadRender|api.LoadNoHinting|api.LoadTargetMono)
	if err != nil {
		t.Fatalf("LoadGlyph failed: %v", err)
	}
	bitmap := slot.GetBitmap()
	if bitmap == nil {
		t.Fatal("rendered bitmap is nil")
	}
	if bitmap.GetPixelMode() != api.MODE_MONO {
		t.Fatalf("bitmap pixel mode = %d, want MODE_MONO", bitmap.GetPixelMode())
	}
	if bitmap.GetWidth() != 10 || bitmap.GetRows() != 10 || bitmap.GetPitch() != 2 {
		t.Fatalf("bitmap geometry got width=%d rows=%d pitch=%d", bitmap.GetWidth(), bitmap.GetRows(), bitmap.GetPitch())
	}
	if left, top, ok := api.GetBitmapPlacement(bitmap); !ok || left != 0 || top != 10 {
		t.Fatalf("bitmap placement got left=%d top=%d ok=%v, want 0 10 true", left, top, ok)
	}
	if !hasNonZeroByte(bitmap.GetBuffer()) {
		t.Fatal("rendered bitmap buffer is empty")
	}
}

func TestLoadGlyphRenderModesUseFreeTypeBitmapSurfaces(t *testing.T) {
	glyph := simpleRectGlyphData(-4, -2, 6, 8)
	tests := []struct {
		name      string
		flags     int
		width     int
		rows      int
		pitch     int
		pixelMode uint8
		left      int
		top       int
	}{
		{name: "normal", flags: api.LoadRender | api.LoadNoHinting, width: 10, rows: 10, pitch: 10, pixelMode: api.MODE_GRAY, left: -4, top: 8},
		{name: "lcd", flags: api.LoadRender | api.LoadNoHinting | api.LoadTargetLCD, width: 36, rows: 10, pitch: 36, pixelMode: api.MODE_LCD, left: -5, top: 8},
		{name: "lcd-v", flags: api.LoadRender | api.LoadNoHinting | api.LoadTargetLCDV, width: 10, rows: 36, pitch: 10, pixelMode: api.MODE_LCD_V, left: -4, top: 9},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			face := loadGlyphMetricsTestFace(t, []uint32{0, uint32(len(glyph))}, glyph, []metricsGlyph{
				{advance: 12, lsb: -4},
			})
			slot, err := face.LoadGlyph(0, tc.flags)
			if err != nil {
				t.Fatalf("LoadGlyph failed: %v", err)
			}
			bitmap := slot.GetBitmap()
			if bitmap == nil {
				t.Fatal("rendered bitmap is nil")
			}
			if bitmap.GetWidth() != tc.width || bitmap.GetRows() != tc.rows || bitmap.GetPitch() != tc.pitch || bitmap.GetPixelMode() != tc.pixelMode {
				t.Fatalf("bitmap got width=%d rows=%d pitch=%d mode=%d, want %d %d %d %d",
					bitmap.GetWidth(), bitmap.GetRows(), bitmap.GetPitch(), bitmap.GetPixelMode(), tc.width, tc.rows, tc.pitch, tc.pixelMode)
			}
			if left, top, ok := api.GetBitmapPlacement(bitmap); !ok || left != tc.left || top != tc.top {
				t.Fatalf("bitmap placement got left=%d top=%d ok=%v, want %d %d true", left, top, ok, tc.left, tc.top)
			}
		})
	}
}

func TestLoadGlyphPassesTagsToVM(t *testing.T) {
	glyph := simpleOnePointGlyphData(50, 0, []byte{
		0xB0, 0, // PUSHB point 0
		0x80, // FLIPPT
	})
	face := loadSingleGlyphProgramFace(t, glyph)

	slot, err := face.LoadGlyph(0, api.LoadTargetMono)
	if err != nil {
		t.Fatalf("LoadGlyph failed: %v", err)
	}
	tags := slot.GetOutline().GetTags()
	if len(tags) != 1 {
		t.Fatalf("tag count = %d, want 1", len(tags))
	}
	if tags[0]&0x01 != 0 {
		t.Fatalf("FLIPPT did not update glyph tag: %#x", tags[0])
	}
}

func TestLoadGlyphPropagatesScanModeTagFromVM(t *testing.T) {
	glyph := simpleOnePointGlyphData(50, 0, []byte{
		0xB0, 0x02, // PUSHB scan type 2
		0x8D,       // SCANTYPE
		0xB0, 0xFF, // PUSHB always enable scan conversion control
		0x85, // SCANCTRL
	})
	face := loadSingleGlyphProgramFace(t, glyph)

	slot, err := face.LoadGlyph(0, api.LoadTargetMono)
	if err != nil {
		t.Fatalf("LoadGlyph failed: %v", err)
	}
	tags := slot.GetOutline().GetTags()
	if len(tags) != 1 {
		t.Fatalf("tag count = %d, want 1", len(tags))
	}
	if got, want := tags[0], byte(0x45); got != want {
		t.Fatalf("scan mode tag = %#x, want %#x", got, want)
	}
}

func TestLoadGlyphDoesNotSetScanModeTagWhenScanControlDisabled(t *testing.T) {
	glyph := simpleOnePointGlyphData(50, 0, []byte{
		0xB0, 0x02, // PUSHB scan type 2
		0x8D, // SCANTYPE
	})
	face := loadSingleGlyphProgramFace(t, glyph)

	slot, err := face.LoadGlyph(0, api.LoadTargetMono)
	if err != nil {
		t.Fatalf("LoadGlyph failed: %v", err)
	}
	tags := slot.GetOutline().GetTags()
	if len(tags) != 1 {
		t.Fatalf("tag count = %d, want 1", len(tags))
	}
	if got, want := tags[0], byte(0x01); got != want {
		t.Fatalf("scan mode tag = %#x, want %#x", got, want)
	}
}

func TestLoadGlyphPassesRenderTargetToVM(t *testing.T) {
	glyph := simpleOnePointGlyphData(50, 0, []byte{
		0xB0, 0, // PUSHB CVT index 0
		0xB0, 0x20, // PUSHB GETINFO grayscale selector
		0x88,    // GETINFO (returns 1<<12 = 4096 for LCD)
		0x44,    // WCVTP (writes 4096 into glyph-local VM CVT[0])
		0x00,    // SVTCA[y] (Y-axis moves are permitted under v40 LCD subpixel hinting)
		0xB0, 0, // PUSHB point 0
		0xB0, 0, // PUSHB CVT index 0
		0x3E, // MIAP[0] (moves point 0 Y to VM CVT[0])
	})
	face := loadSingleGlyphProgramFace(t, glyph)

	slot, err := face.LoadGlyph(0, api.LoadTargetLCD)
	if err != nil {
		t.Fatalf("LoadGlyph failed: %v", err)
	}
	pts := slot.GetOutline().GetPoints()
	if len(pts) != 1 || pts[0].Y != int32(1<<12) {
		t.Fatalf("GETINFO grayscale point Y = %+v, want %d", pts, int32(1<<12))
	}
	if got := face.scaledCVT[0]; got != 0 {
		t.Fatalf("glyph WCVTP polluted shared face.scaledCVT[0] = %d, want 0", got)
	}
}

func TestLoadGlyphUsesPrepGraphicsState(t *testing.T) {
	// Per TrueType spec & FreeType TT_Run_Context:
	// - Persistent GS fields (like RoundState via RTHG) ARE inherited from prep.
	// - Projection/freedom/dual vectors are ALWAYS reset to default X at glyph start.
	glyph := simpleOnePointGlyphData(50, 20, []byte{
		0x00,    // SVTCA[y]
		0xB0, 0, // PUSHB point 0
		0xB0, 0, // PUSHB CVT index 0
		0x3F, // MIAP[1] (rounds using prep's RTHG -> half-grid 64*100+32 = 6432)
	})
	cvt := make([]byte, 2)
	binary.BigEndian.PutUint16(cvt, 100)
	// prep sets RTHG (0x19) and SVTCA[y] (0x00); RTHG persists, SVTCA[y] resets.
	face := loadSingleGlyphProgramFaceWithPrograms(t, glyph, []byte{0x19, 0x00}, cvt)
	// Use SCVTCI large enough that MIAP[1] accepts CVT[0] (100px vs original 20px).
	face.prep = []byte{
		0xB8, 0x40, 0x00, // PUSHW 16384 (256px cut-in)
		0x1D, // SCVTCI
		0x19, // RTHG (round to half-grid)
		0x00, // SVTCA[y] (must NOT leak to glyph programs)
	}
	if err := face.SetPixelSizes(1000, 1000); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}

	slot, err := face.LoadGlyph(0, api.LoadTargetMono)
	if err != nil {
		t.Fatalf("LoadGlyph failed: %v", err)
	}
	points := slot.GetOutline().GetPoints()
	if len(points) != 1 {
		t.Fatalf("outline point count = %d, want 1", len(points))
	}
	if got, want := points[0].X, int32(20<<6); got != want {
		t.Fatalf("X = %d, want %d", got, want)
	}
	if got, want := points[0].Y, int32(100<<6+32); got != want {
		t.Fatalf("prep-inherited RTHG Y = %d, want %d", got, want)
	}

	// Verify prep's trailing SVTCA[y] does NOT leak into a glyph that relies on default X freedom vector.
	glyphDefaultX := simpleOnePointGlyphData(50, 20, []byte{
		0xB0, 0, // point 0
		0xB0, 64, // +1px along default X freedom vector
		0x38, // SHPIX
	})
	faceDefaultX := loadSingleGlyphProgramFaceWithPrograms(t, glyphDefaultX, []byte{0x00}, nil)
	slotX, err := faceDefaultX.LoadGlyph(0, api.LoadTargetMono)
	if err != nil {
		t.Fatalf("LoadGlyph (default X) failed: %v", err)
	}
	ptsX := slotX.GetOutline().GetPoints()
	if got, want := ptsX[0].X, int32(20<<6+64); got != want {
		t.Fatalf("default X after prep SVTCA[y] = %d, want %d", got, want)
	}
	if got, want := ptsX[0].Y, int32(20<<6); got != want {
		t.Fatalf("Y after prep SVTCA[y] = %d, want %d", got, want)
	}
}

func TestLoadGlyphNoBitmapSkipsEmbeddedImages(t *testing.T) {
	sys := core.NewSystem()
	sys.SetImageDecoder(loaderTestImageDecoder{})
	sbix, err := parseSbix(&mockStream{data: testSbixData()})
	if err != nil {
		t.Fatalf("parseSbix failed: %v", err)
	}
	face := &Face{sys: sys, sbix: &sbix}

	slot, err := face.LoadGlyph(0, 0)
	if err != nil {
		t.Fatalf("LoadGlyph with bitmap failed: %v", err)
	}
	if slot.GetImage() == nil {
		t.Fatal("expected embedded image")
	}
	if _, err := face.LoadGlyph(0, api.LoadNoBitmap); err == nil {
		t.Fatal("expected LoadNoBitmap to skip embedded image and expose missing outline error")
	}
}

func TestCompositeUseMyMetricsUsesComponentPhantoms(t *testing.T) {
	composite := compositeGlyphWithMetricComponents([]compositeMetricComponent{
		{glyph: 1},
		{glyph: 2, flags: USE_MY_METRICS, dx: 8},
	})
	component1 := simpleOnePointGlyphData(30, 0, nil)
	component2 := simpleOnePointGlyphData(90, 0, nil)
	glyf := append(append(append([]byte{}, composite...), component1...), component2...)
	offsets := []uint32{0, uint32(len(composite)), uint32(len(composite) + len(component1)), uint32(len(glyf))}
	face := loadGlyphMetricsTestFace(t, offsets, glyf, []metricsGlyph{
		{advance: 100, lsb: 5},
		{advance: 300, lsb: 30},
		{advance: 700, lsb: 70},
	})

	advance, lsb, err := face.GetGlyphMetrics(0)
	if err != nil {
		t.Fatalf("GetGlyphMetrics before LoadGlyph failed: %v", err)
	}
	if advance != 700<<6 || lsb != 70<<6 {
		t.Fatalf("pre-load composite metrics got advance=%d lsb=%d, want %d %d", advance, lsb, 700<<6, 70<<6)
	}

	slot, err := face.LoadGlyph(0, api.LoadNoHinting)
	if err != nil {
		t.Fatalf("LoadGlyph failed: %v", err)
	}
	points := slot.GetOutline().GetPoints()
	if len(points) != 2 {
		t.Fatalf("external composite outline point count = %d, want 2", len(points))
	}

	advance, lsb, err = face.GetGlyphMetrics(0)
	if err != nil {
		t.Fatalf("GetGlyphMetrics after LoadGlyph failed: %v", err)
	}
	if advance != 700<<6 || lsb != 10<<6 {
		t.Fatalf("USE_MY_METRICS got advance=%d lsb=%d, want %d %d", advance, lsb, 700<<6, 10<<6)
	}
	metrics, ok := api.GetGlyphSlotMetrics(slot)
	if !ok {
		t.Fatal("glyph slot metrics unavailable")
	}
	if metrics.HoriAdvance != 700<<6 || metrics.HoriBearingX != 10<<6 {
		t.Fatalf("USE_MY_METRICS slot metrics mismatch: %+v", metrics)
	}
	if metrics.VertBearingX != (10<<6)-(700<<6)/2 {
		t.Fatalf("USE_MY_METRICS vertical bearing X = %d, want %d", metrics.VertBearingX, (10<<6)-(700<<6)/2)
	}
}

func TestLoadGlyphRejectsDecreasingLocaOffsets(t *testing.T) {
	tests := []struct {
		name             string
		indexToLocFormat int16
	}{
		{name: "short", indexToLocFormat: 0},
		{name: "long", indexToLocFormat: 1},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			face := loadGlyphBoundsTestFace(t, tc.indexToLocFormat, []uint32{20, 10}, make([]byte, 20))
			if _, err := face.LoadGlyph(0, 0); err == nil {
				t.Fatal("expected decreasing loca offsets to fail")
			}
		})
	}
}

func TestLoadGlyphRejectsGlyfRangeOutOfBounds(t *testing.T) {
	face := loadGlyphBoundsTestFace(t, 1, []uint32{4, 20}, make([]byte, 10))
	if _, err := face.LoadGlyph(0, 0); err == nil {
		t.Fatal("expected glyph range outside glyf table to fail")
	}
}

func TestLoadGlyphHonorsLocaLength(t *testing.T) {
	face := loadGlyphBoundsTestFace(t, 1, []uint32{0, 12}, onePointGlyphData())
	if _, err := face.LoadGlyph(0, 0); err == nil {
		t.Fatal("expected glyph parser to reject reads past loca length")
	}
}

func TestLoadGlyphRejectsCompositeCycles(t *testing.T) {
	t.Run("self", func(t *testing.T) {
		glyf := compositeGlyphData(0)
		face := loadGlyphBoundsTestFace(t, 1, []uint32{0, uint32(len(glyf))}, glyf)
		if _, err := face.LoadGlyph(0, 0); err == nil {
			t.Fatal("expected self-referential composite glyph to fail")
		}
	})

	t.Run("mutual", func(t *testing.T) {
		glyph0 := compositeGlyphData(1)
		glyph1 := compositeGlyphData(0)
		glyf := append(append([]byte{}, glyph0...), glyph1...)
		face := loadGlyphBoundsTestFace(t, 1, []uint32{0, uint32(len(glyph0)), uint32(len(glyf))}, glyf)
		if _, err := face.LoadGlyph(0, 0); err == nil {
			t.Fatal("expected mutually recursive composite glyphs to fail")
		}
	})
}

func TestLoadGlyphRejectsCompositeDepthLimit(t *testing.T) {
	numGlyphs := maxCompositeGlyphDepth + 2
	offsets := make([]uint32, numGlyphs+1)
	var glyf []byte
	for i := 0; i < numGlyphs-1; i++ {
		offsets[i] = uint32(len(glyf))
		glyf = append(glyf, compositeGlyphData(uint16(i+1))...)
	}
	offsets[numGlyphs-1] = uint32(len(glyf))
	offsets[numGlyphs] = uint32(len(glyf))

	face := loadGlyphBoundsTestFace(t, 1, offsets, glyf)
	if _, err := face.LoadGlyph(0, 0); err == nil {
		t.Fatal("expected excessive composite glyph depth to fail")
	}
}

func TestLoadGlyphRejectsCompositeComponentLimit(t *testing.T) {
	glyph0 := compositeGlyphWithComponents(1, maxCompositeGlyphComponents+1)
	glyf := append([]byte{}, glyph0...)
	face := loadGlyphBoundsTestFace(t, 1, []uint32{0, uint32(len(glyph0)), uint32(len(glyf))}, glyf)
	if _, err := face.LoadGlyph(0, 0); err == nil {
		t.Fatal("expected excessive composite glyph components to fail")
	}
}

func TestLoadGlyphSimple(t *testing.T) {
	// Create a dummy SFNT with head, maxp, loca, and glyf
	data := make([]byte, 1000)

	// Offset Table
	binary.BigEndian.PutUint32(data[0:4], 0x00010000)
	binary.BigEndian.PutUint16(data[4:6], 4) // numTables

	// Table Directory entries (sorted by tag: glyf, head, loca, maxp)
	// glyf
	copy(data[12:16], "glyf")
	binary.BigEndian.PutUint32(data[20:24], 200)
	binary.BigEndian.PutUint32(data[24:28], 100)
	// head
	copy(data[28:32], "head")
	binary.BigEndian.PutUint32(data[36:40], 300)
	binary.BigEndian.PutUint32(data[40:44], 54)
	// loca
	copy(data[44:48], "loca")
	binary.BigEndian.PutUint32(data[52:56], 400)
	binary.BigEndian.PutUint32(data[56:60], 20)
	// maxp
	copy(data[60:64], "maxp")
	binary.BigEndian.PutUint32(data[68:72], 500)
	binary.BigEndian.PutUint32(data[72:76], 6)

	// head table data (indexToLocFormat = 0, short)
	binary.BigEndian.PutUint16(data[300+50:300+52], 0)

	// maxp table data (numGlyphs = 2)
	binary.BigEndian.PutUint16(data[500+4:500+6], 2)

	// loca table data (offsets for glyph 0, 1, and end of 1)
	// Glyph 0: offset 0, Glyph 1: offset 10, end: offset 50
	binary.BigEndian.PutUint16(data[400:402], 0)
	binary.BigEndian.PutUint16(data[402:404], 5)  // 10 / 2
	binary.BigEndian.PutUint16(data[404:406], 25) // 50 / 2

	// glyf table data for Glyph 1 (starts at glyfOffset + 10)
	glyphOffset := 200 + 10
	// numberOfContours = 1
	binary.BigEndian.PutUint16(data[glyphOffset:glyphOffset+2], 1)
	// Bounding box (xMin, yMin, xMax, yMax)
	binary.BigEndian.PutUint16(data[glyphOffset+2:glyphOffset+4], 0)
	binary.BigEndian.PutUint16(data[glyphOffset+4:glyphOffset+6], 0)
	binary.BigEndian.PutUint16(data[glyphOffset+6:glyphOffset+8], 100)
	binary.BigEndian.PutUint16(data[glyphOffset+8:glyphOffset+10], 100)

	// endPtsOfContours[0] = 2 (3 points: 0, 1, 2)
	binary.BigEndian.PutUint16(data[glyphOffset+10:glyphOffset+12], 2)
	// instructionLength = 0
	binary.BigEndian.PutUint16(data[glyphOffset+12:glyphOffset+14], 0)

	// Flags (3 points)
	data[glyphOffset+14] = 0x01 | 0x02 | 0x04 | 0x10 | 0x20 // 0x37
	data[glyphOffset+15] = 0x01 | 0x02 | 0x04 | 0x00 | 0x20 // 0x25
	data[glyphOffset+16] = 0x01 | 0x02 | 0x04 | 0x10 | 0x00 // 0x17

	// X coordinates (3 bytes)
	data[glyphOffset+17] = 10 // x0 = 10
	data[glyphOffset+18] = 5  // x1 = 10 - 5 = 5
	data[glyphOffset+19] = 20 // x2 = 5 + 20 = 25

	// Y coordinates (3 bytes)
	data[glyphOffset+20] = 30 // y0 = 30
	data[glyphOffset+21] = 10 // y1 = 30 + 10 = 40
	data[glyphOffset+22] = 15 // y2 = 40 - 15 = 25

	stream := &mockStream{data: data}
	sys := &mockSystem{}
	loader := NewLoader(sys)
	f, _ := loader.LoadFace(stream)

	slot, err := f.LoadGlyph(1, 0)
	if err != nil {
		t.Fatalf("LoadGlyph failed: %v", err)
	}
	got := f.GetGlyphSlot()
	if got == nil || got.GetOutline() == nil {
		t.Fatalf("GetGlyphSlot returned %T without loaded outline", got)
	}
	if gotPts, wantPts := got.GetOutline().GetPoints(), slot.GetOutline().GetPoints(); len(gotPts) != len(wantPts) {
		t.Fatalf("GetGlyphSlot point count = %d, want %d", len(gotPts), len(wantPts))
	} else {
		for i := range wantPts {
			if gotPts[i] != wantPts[i] {
				t.Fatalf("GetGlyphSlot point[%d] = %+v, want %+v", i, gotPts[i], wantPts[i])
			}
		}
	}

	outline := slot.GetOutline()
	if outline == nil {
		t.Fatal("Outline is nil")
	}

	points := outline.GetPoints()
	if len(points) != 3 {
		t.Errorf("expected 3 points, got %d", len(points))
	}

	// Point 0: (10, 30) -> (640, 1920) in 26.6
	if points[0].X != 640 || points[0].Y != 1920 {
		t.Errorf("point 0 mismatch: got (%d, %d)", points[0].X, points[0].Y)
	}
	// Point 1: (5, 40) -> (320, 2560)
	if points[1].X != 320 || points[1].Y != 2560 {
		t.Errorf("point 1 mismatch: got (%d, %d)", points[1].X, points[1].Y)
	}
	// Point 2: (25, 25) -> (1600, 1600)
	if points[2].X != 1600 || points[2].Y != 1600 {
		t.Errorf("point 2 mismatch: got (%d, %d)", points[2].X, points[2].Y)
	}
}

func TestScaleCFFOutlinePreservesFractional26Dot6Coordinates(t *testing.T) {
	face := &Face{
		head:  HeadTable{UnitsPerEm: 1000},
		xPPEM: 64,
		yPPEM: 64,
	}
	// Fractional 26.6 coordinates: 10.5 FUnits (672) and -2.25 FUnits (-144)
	outline := &core.Outline{
		Points: []api.Vector{
			{X: 10*64 + 32, Y: -(2*64 + 16)},
			{X: 500 << 6, Y: 0},
		},
	}
	face.scaleCFFOutline(outline)

	// 10.5 * 64 / 1000 = 0.672px -> 43.008 in 26.6 => 43 (old truncation gave 10*64/1000 => 41)
	if got, want := outline.Points[0].X, int32(43); got != want {
		t.Fatalf("fractional X = %d, want %d", got, want)
	}
	// -2.25 * 64 / 1000 = -0.144px -> -9.216 in 26.6 => -9
	if got, want := outline.Points[0].Y, int32(-9); got != want {
		t.Fatalf("fractional Y = %d, want %d", got, want)
	}
	// Integer design unit 500 -> exact MulFix path (500 * 64 / 1000 = 32px = 2048)
	if got, want := outline.Points[1].X, int32(2048); got != want {
		t.Fatalf("integer design-unit X = %d, want %d", got, want)
	}
}

func TestCFFLoadGlyphGridFitsAdvanceWhenHinted(t *testing.T) {
	face := loadCFFSlotMetricsTestFace(t)
	// Use a pixel size that produces a fractional scaled horizontal advance:
	// advance=300, unitsPerEm=1000, ppem=34 => 300*34/1000 = 10.2px = 653 in 26.6 (unrounded) -> 640 (rounded)
	if err := face.SetPixelSizes(34, 34); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}

	unhintedSlot, err := face.LoadGlyph(1, api.LoadNoHinting)
	if err != nil {
		t.Fatalf("LoadGlyph(LoadNoHinting) failed: %v", err)
	}
	unhintedMetrics, ok := api.GetGlyphSlotMetrics(unhintedSlot)
	if !ok {
		t.Fatal("unhinted CFF slot metrics unavailable")
	}
	wantUnhinted := face.scaleFUnitsX(300)
	if unhintedMetrics.HoriAdvance != wantUnhinted {
		t.Fatalf("unhinted CFF HoriAdvance = %d, want %d", unhintedMetrics.HoriAdvance, wantUnhinted)
	}

	hintedSlot, err := face.LoadGlyph(1, api.LoadDefault)
	if err != nil {
		t.Fatalf("LoadGlyph(LoadDefault) failed: %v", err)
	}
	hintedMetrics, ok := api.GetGlyphSlotMetrics(hintedSlot)
	if !ok {
		t.Fatal("hinted CFF slot metrics unavailable")
	}
	wantHinted := roundToPixel26Dot6(wantUnhinted)
	if hintedMetrics.HoriAdvance != wantHinted {
		t.Fatalf("hinted CFF HoriAdvance = %d, want %d", hintedMetrics.HoriAdvance, wantHinted)
	}
	if hintedMetrics.HoriAdvance&63 != 0 {
		t.Fatalf("hinted CFF HoriAdvance = %d is not pixel grid-fitted", hintedMetrics.HoriAdvance)
	}

	// Verify rememberLoadedMetrics stored the grid-fitted advance
	gotAdv, _, err := face.GetGlyphMetrics(1)
	if err != nil {
		t.Fatalf("GetGlyphMetrics failed: %v", err)
	}
	if gotAdv != wantHinted {
		t.Fatalf("remembered CFF advance = %d, want %d", gotAdv, wantHinted)
	}
}

func TestScaleCVTUsesFreeType26Dot6Scale(t *testing.T) {
	// For unitsPerEm=1000 at 24px:
	//   yScale266 = FT_MulDiv(24<<6, 1<<16, 1000) = 100663
	//   FreeType tt_size_ready_bytecode scales face->cvt (stored as 26.6 FUnits) via
	//   FT_MulFix(raw<<6, yScale266>>6). For raw=546, that yields 838 (vs 839 with full yScale266).
	face := &Face{
		head: HeadTable{UnitsPerEm: 1000},
		cvt:  []int32{546, -546, 0, 1000},
	}
	if err := face.SetPixelSizes(24, 24); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}
	if len(face.scaledCVT) != 4 {
		t.Fatalf("scaled CVT len = %d, want 4", len(face.scaledCVT))
	}
	if got, want := face.scaledCVT[0], int32(838); got != want {
		t.Fatalf("scaled CVT[0] (546 at 24px/1000upm) = %d, want %d", got, want)
	}
	if got, want := face.scaledCVT[1], int32(-838); got != want {
		t.Fatalf("scaled CVT[1] (-546 at 24px/1000upm) = %d, want %d", got, want)
	}
	if got := face.scaledCVT[2]; got != 0 {
		t.Fatalf("scaled CVT[2] = %d, want 0", got)
	}
	if got, want := face.scaledCVT[3], int32(1535); got != want {
		t.Fatalf("scaled CVT[3] (1000 at 24px/1000upm) = %d, want %d", got, want)
	}
}

func TestPrepPersistsStorageAndTwilightAndHonorsInstructControl(t *testing.T) {
	t.Run("prep_storage_persists_to_glyph_program", func(t *testing.T) {
		// prep writes 128 (2px in 26.6) into Storage[0].
		prep := []byte{
			0xB1, 0x00, 0x80, // PUSHB[2]: index=0, value=128
			0x42, // WS
		}
		// glyph program reads Storage[0] and shifts point 0 (x=50, y=20) along Y by that amount.
		glyph := simpleOnePointGlyphData(50, 20, []byte{
			0x00,       // SVTCA[y]
			0xB0, 0x00, // point 0
			0xB0, 0x00, // storage index 0
			0x43, // RS -> pushes 128
			0x38, // SHPIX -> shifts point 0 Y by +128
		})
		face := loadSingleGlyphProgramFaceWithPrograms(t, glyph, prep, nil)
		slot, err := face.LoadGlyph(0, api.LoadTargetMono)
		if err != nil {
			t.Fatalf("LoadGlyph failed: %v", err)
		}
		pts := slot.GetOutline().GetPoints()
		if len(pts) != 1 {
			t.Fatalf("point count = %d, want 1", len(pts))
		}
		if got, want := pts[0].Y, int32(20<<6+128); got != want {
			t.Fatalf("point 0 Y = %d, want %d (prep Storage[0] not persisted)", got, want)
		}
	})

	t.Run("prep_twilight_persists_to_glyph_program", func(t *testing.T) {
		// prep sets ZP0=0 (twilight), moves twilight point 0 to CVT[0] (100px = 6400) on Y.
		prep := []byte{
			0x00,       // SVTCA[y]
			0xB0, 0x00, // zone 0 (twilight)
			0x13,             // SZP0
			0xB1, 0x00, 0x00, // point 0, cvt 0
			0x3E, // MIAP[0] -> twilight[0].Y = 6400
		}
		// glyph program reads twilight[0].Y via GC[0] (with ZP2=0), switches ZP2=1, and shifts glyph point 0 Y by that delta.
		glyph := simpleOnePointGlyphData(50, 20, []byte{
			0x00,       // SVTCA[y]
			0xB0, 0x00, // zone 0 (twilight) for GC
			0x15,       // SZP2
			0xB0, 0x00, // glyph point 0 (for SHPIX)
			0xB0, 0x00, // twilight point 0 (for GC)
			0x46,       // GC[0] -> pushes twilight[0].Y (6400)
			0xB0, 0x01, // zone 1 (glyph) for SHPIX
			0x15, // SZP2
			0x38, // SHPIX -> pops dist=6400, point=0 in ZP2 (glyph zone)
		})
		cvt := make([]byte, 2)
		binary.BigEndian.PutUint16(cvt, 100)
		face := loadSingleGlyphProgramFaceWithPrograms(t, glyph, prep, cvt)
		face.maxp.MaxTwilightPoints = 4
		if err := face.SetPixelSizes(1000, 1000); err != nil {
			t.Fatalf("SetPixelSizes failed: %v", err)
		}
		slot, err := face.LoadGlyph(0, api.LoadTargetMono)
		if err != nil {
			t.Fatalf("LoadGlyph failed: %v", err)
		}
		pts := slot.GetOutline().GetPoints()
		if len(pts) != 1 {
			t.Fatalf("point count = %d, want 1", len(pts))
		}
		if got, want := pts[0].Y, int32(20<<6+100<<6); got != want {
			t.Fatalf("point 0 Y = %d, want %d (prep Twilight point 0 not persisted)", got, want)
		}
	})

	t.Run("prep_instctrl_bit0_inhibits_glyph_bytecode", func(t *testing.T) {
		// prep executes INSTCTRL(value=1, selector=1) -> bit 0 set: inhibit grid-fitting.
		prep := []byte{
			0xB1, 0x01, 0x01, // value=1, selector=1
			0x8E, // INSTCTRL
		}
		glyph := simpleOnePointGlyphData(50, 20, []byte{
			0x00,       // SVTCA[y]
			0xB0, 0x00, // point 0
			0xB0, 0x80, // +128
			0x38, // SHPIX (must be skipped!)
		})
		face := loadSingleGlyphProgramFaceWithPrograms(t, glyph, prep, nil)
		slot, err := face.LoadGlyph(0, api.LoadTargetMono)
		if err != nil {
			t.Fatalf("LoadGlyph failed: %v", err)
		}
		pts := slot.GetOutline().GetPoints()
		if got, want := pts[0].Y, int32(20<<6); got != want {
			t.Fatalf("point 0 Y = %d, want %d (INSTCTRL bit 0 did not inhibit glyph bytecode)", got, want)
		}
	})

	t.Run("prep_instctrl_bit1_resets_glyph_graphics_state_to_defaults", func(t *testing.T) {
		// prep sets SVTCA[y] AND INSTCTRL(value=2, selector=2) -> glyph programs ignore prep GS changes
		// and start with default X-axis projection/freedom vectors.
		prep := []byte{
			0x00,             // SVTCA[y]
			0xB1, 0x02, 0x02, // value=2, selector=2
			0x8E, // INSTCTRL
		}
		glyph := simpleOnePointGlyphData(50, 20, []byte{
			0xB0, 0x00, // point 0
			0xB0, 0x40, // +64 along current freedom vector (must be default X, not prep's Y)
			0x38, // SHPIX
		})
		face := loadSingleGlyphProgramFaceWithPrograms(t, glyph, prep, nil)
		slot, err := face.LoadGlyph(0, api.LoadTargetMono)
		if err != nil {
			t.Fatalf("LoadGlyph failed: %v", err)
		}
		pts := slot.GetOutline().GetPoints()
		if got, want := pts[0].X, int32(20<<6+64); got != want {
			t.Fatalf("point 0 X = %d, want %d (INSTCTRL bit 1 should reset freedom vector to default X)", got, want)
		}
		if got, want := pts[0].Y, int32(20<<6); got != want {
			t.Fatalf("point 0 Y = %d, want %d (INSTCTRL bit 1 should not inherit prep Y vector)", got, want)
		}
	})
}

func TestPrepRerunsWhenLoadTargetSwitchesBetweenDefaultAndMono(t *testing.T) {
	// prep queries GETINFO(grayscale=0x20) and writes 128 to Storage[0] if grayscale,
	// else 256 if monochrome.
	prep := []byte{
		0xB0, 0x20, // selector = 0x20 (grayscale)
		0x88,                   // GETINFO
		0x58,                   // IF (grayscale)
		0xB1, 0x00, 0x80, 0x42, // Storage[0] = 128
		0x1B,                               // ELSE (mono)
		0xB0, 0x00, 0xB8, 0x01, 0x00, 0x42, // Storage[0] = 256
		0x59, // EIF
	}
	glyph := simpleOnePointGlyphData(50, 20, []byte{
		0x00,       // SVTCA[y]
		0xB0, 0x00, // point 0
		0x2E,       // MDAP[0] (touch Y so BackwardCompatibility allows SHPIX in default mode)
		0xB0, 0x00, // point 0
		0xB0, 0x00, // Storage[0]
		0x43, // RS
		0x38, // SHPIX along Y
	})
	face := loadSingleGlyphProgramFaceWithPrograms(t, glyph, prep, nil)

	slotDefault, err := face.LoadGlyph(0, api.LoadDefault)
	if err != nil {
		t.Fatalf("LoadGlyph(default) failed: %v", err)
	}
	if got, want := slotDefault.GetOutline().GetPoints()[0].Y, int32(20<<6+128); got != want {
		t.Fatalf("default Y = %d, want %d", got, want)
	}

	slotMono, err := face.LoadGlyph(0, api.LoadTargetMono)
	if err != nil {
		t.Fatalf("LoadGlyph(target-mono) failed: %v", err)
	}
	if got, want := slotMono.GetOutline().GetPoints()[0].Y, int32(20<<6+256); got != want {
		t.Fatalf("target-mono Y = %d, want %d (prep did not rerun for mono mode)", got, want)
	}

	// Switching back to default must rerun prep again with grayscale enabled.
	slotDefaultAgain, err := face.LoadGlyph(0, api.LoadDefault)
	if err != nil {
		t.Fatalf("LoadGlyph(default again) failed: %v", err)
	}
	if got, want := slotDefaultAgain.GetOutline().GetPoints()[0].Y, int32(20<<6+128); got != want {
		t.Fatalf("default again Y = %d, want %d", got, want)
	}
}

func TestCompositeClearsSubglyphTouchFlagsAndHonorsRoundXYToGrid(t *testing.T) {
	// Subglyph 0: simple 1-point glyph with bytecode that touches point 0 in X and Y
	// and sets scan mode tag (SCANTYPE=5, SCANCTRL=0xFF -> 0x04 | 0xA0 = 0xA4).
	subGlyph := simpleOnePointGlyphData(50, 20, []byte{
		0xB0, 0x05, 0x8D, // SCANTYPE 5
		0xB0, 0xFF, 0x85, // SCANCTRL 0xFF
		0x01, 0xB0, 0x00, 0x2E, // SVTCA[x]; MDAP[0] -> TOUCH_X
		0x00, 0xB0, 0x00, 0x2E, // SVTCA[y]; MDAP[0] -> TOUCH_Y
	})

	// Composite glyph 1: places subglyph 0 at (arg1=10, arg2=10) with ROUND_XY_TO_GRID,
	// plus composite instruction that only touches point 0 in Y (not X).
	compInstr := []byte{
		0x00,             // SVTCA[y]
		0xB0, 0x00, 0x2E, // MDAP[0] -> TOUCH_Y only
	}
	var comp []byte
	comp = binary.BigEndian.AppendUint16(comp, 0xFFFF) // numberOfContours = -1
	comp = binary.BigEndian.AppendUint16(comp, 50)     // xMin
	comp = binary.BigEndian.AppendUint16(comp, 20)     // yMin
	comp = binary.BigEndian.AppendUint16(comp, 50)     // xMax
	comp = binary.BigEndian.AppendUint16(comp, 20)     // yMax
	flags := uint16(ARGS_ARE_XY_VALUES | ROUND_XY_TO_GRID | WE_HAVE_INSTRUCTIONS)
	comp = binary.BigEndian.AppendUint16(comp, flags)
	comp = binary.BigEndian.AppendUint16(comp, 0) // subglyph index 0
	comp = append(comp, 10, 10)                   // dx=10, dy=10 FUnits
	comp = binary.BigEndian.AppendUint16(comp, uint16(len(compInstr)))
	comp = append(comp, compInstr...)

	// Build a 2-glyph face with unitsPerEm=1000 at 20x20 (10 FU -> 13 in 26.6 -> rounds to 0).
	loca := make([]byte, 12)
	binary.BigEndian.PutUint32(loca[0:4], 0)
	binary.BigEndian.PutUint32(loca[4:8], uint32(len(subGlyph)))
	binary.BigEndian.PutUint32(loca[8:12], uint32(len(subGlyph)+len(comp)))
	glyf := append(append([]byte{}, subGlyph...), comp...)

	face := &Face{
		stream: &mockStream{data: append(append([]byte{}, loca...), glyf...)},
		tables: map[uint32]Table{
			tagLoca: {Tag: tagLoca, Offset: 0, Length: uint32(len(loca))},
			tagGlyf: {Tag: tagGlyf, Offset: uint32(len(loca)), Length: uint32(len(glyf))},
		},
		head: HeadTable{UnitsPerEm: 1000, IndexToLocFormat: 1},
		maxp: MaxpTable{NumGlyphs: 2, MaxTwilightPoints: 16, MaxStorage: 64, MaxStackElements: 64},
		hhea: HheaTable{NumberOfHMetrics: 2},
		hmtx: HmtxTable{HMetrics: []HMetric{
			{AdvanceWidth: 500, LeftSideBearing: 50},
			{AdvanceWidth: 500, LeftSideBearing: 50},
		}},
		sys:       core.NewSystem(),
		glyphSlot: &GlyphSlot{},
	}
	if err := face.SetPixelSizes(20, 20); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}

	// In default mode: subglyph TOUCH_X must be cleared before composite instructions,
	// leaving only ON (0x01) | HAS_SCANMODE|5<<5 (0xA4) | TOUCH_Y (0x10) = 0xB5 (181).
	// And ROUND_XY_TO_GRID keeps fractional X offset (+13) in subpixel mode while rounding Y (+13 -> 0).
	slotDef, err := face.LoadGlyph(1, api.LoadDefault)
	if err != nil {
		t.Fatalf("LoadGlyph(default) failed: %v", err)
	}
	if got, want := slotDef.GetOutline().GetTags()[0], byte(0x01|outlineTagHasScanMode|(5<<5)|outlineTagTouchY); got != want {
		t.Fatalf("composite default tag[0] = %#x, want %#x (TOUCH_X should be cleared)", got, want)
	}
	if got, want := slotDef.GetOutline().GetPoints()[0].X, int32(64+13); got != want {
		t.Fatalf("composite default X = %d, want %d (subpixel ROUND_XY_TO_GRID preserves X)", got, want)
	}
	if got, want := slotDef.GetOutline().GetPoints()[0].Y, int32(26); got != want {
		t.Fatalf("composite default Y = %d, want %d (ROUND_XY_TO_GRID rounds Y offset 13->0)", got, want)
	}

	// In target-mono mode: ROUND_XY_TO_GRID rounds BOTH X (+13 -> 0) and Y (+13 -> 0).
	slotMono, err := face.LoadGlyph(1, api.LoadTargetMono)
	if err != nil {
		t.Fatalf("LoadGlyph(target-mono) failed: %v", err)
	}
	if got, want := slotMono.GetOutline().GetPoints()[0].X, int32(64); got != want {
		t.Fatalf("composite mono X = %d, want %d (mono ROUND_XY_TO_GRID rounds X offset 13->0)", got, want)
	}
}

func TestLoadTargetLightBypassesBytecodeAndPreservesCleanTags(t *testing.T) {
	// Verify LoadTargetLCD (3<<16) does NOT falsely match isLoadTargetLight (1<<16).
	if isLoadTargetLight(api.LoadTargetLCD) {
		t.Fatalf("isLoadTargetLight(LoadTargetLCD) = true, want false")
	}
	if !isLoadTargetLight(api.LoadTargetLight) {
		t.Fatalf("isLoadTargetLight(LoadTargetLight) = false, want true")
	}

	// Glyph with bytecode that sets SCANTYPE/SCANCTRL and touches X+Y and moves point 0 Y by +128.
	glyph := simpleOnePointGlyphData(50, 20, []byte{
		0xB0, 0x05, 0x8D, // SCANTYPE 5
		0xB0, 0xFF, 0x85, // SCANCTRL 0xFF
		0x00,             // SVTCA[y]
		0xB0, 0x00, 0x2E, // MDAP[0]
		0xB0, 0x00, 0xB0, 0x80, 0x38, // SHPIX +128
	})
	face := loadSingleGlyphProgramFace(t, glyph)

	slotLight, err := face.LoadGlyph(0, api.LoadTargetLight)
	if err != nil {
		t.Fatalf("LoadGlyph(target-light) failed: %v", err)
	}
	tags := slotLight.GetOutline().GetTags()
	if len(tags) != 1 || tags[0] != 0x01 {
		t.Fatalf("target-light tags = %v, want [1] (no TT touch/scanmode bits)", tags)
	}
	pts := slotLight.GetOutline().GetPoints()
	if pts[0].Y != int32(20<<6) {
		t.Fatalf("target-light point 0 Y = %d, want %d (bytecode SHPIX must be bypassed)", pts[0].Y, int32(20<<6))
	}
}

func TestCFFSlotMetricsWithoutVMTXLeaveVerticalBearingsZero(t *testing.T) {
	tables := []sfntTestTable{
		{tag: "head", data: buildMetricsTestHeadTable()},
		{tag: "maxp", data: buildMetricsTestMaxpTable(2)},
		{tag: "hhea", data: buildMetricsTestHheaTable(2)},
		{tag: "hmtx", data: buildMetricsTestHmtxTable([]metricsGlyph{
			{advance: 500, lsb: 0},
			{advance: 300, lsb: 99}, // deliberately differs from outline xMin (10)
		})},
		{tag: "CFF2", data: buildCFF2VariationTestTable()},
	}
	loaded, err := NewLoader(&mockSystem{}).LoadFace(&mockStream{data: buildSFNTTestData(t, tables)})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face := loaded.(*Face)
	if err := face.SetPixelSizes(16, 16); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}

	slot, err := face.LoadGlyph(1, api.LoadNoHinting)
	if err != nil {
		t.Fatalf("LoadGlyph failed: %v", err)
	}
	metrics, ok := api.GetGlyphSlotMetrics(slot)
	if !ok {
		t.Fatal("CFF slot metrics unavailable")
	}
	if metrics.VertAdvance == 0 {
		t.Fatalf("expected non-zero synthetic VertAdvance for CFF face without vmtx")
	}
	if metrics.VertBearingX != 0 || metrics.VertBearingY != 0 {
		t.Fatalf("expected zero VertBearingX/VertBearingY without vmtx (FreeType cff_slot_load parity), got (%d, %d)",
			metrics.VertBearingX, metrics.VertBearingY)
	}
	wantHoriBearingX := face.scaleFUnitsX(10)
	if metrics.HoriBearingX != wantHoriBearingX {
		t.Fatalf("CFF HoriBearingX = %d, want %d (from outline cbox.xMin, not hmtx.lsb)", metrics.HoriBearingX, wantHoriBearingX)
	}
}

func TestScaleAndHintCFFOutline_BlueBoostTwoPassAndCJKEmBox(t *testing.T) {
	t.Run("top_and_descender_blue_boost_and_16_16_x_truncation", func(t *testing.T) {
		// At 16ppem/1000upm: flat x-height 524 -> 8.384px; with Adobe cf2 blue boost (~0.358px)
		// rounds to 9px (576), while X=541 scales via FT_DivFix(16,1000)=1049 -> (541*1049)>>10 = 554.
		outline := &core.Outline{
			Points: []api.Vector{
				{X: 541 << 6, Y: -23 << 6},
				{X: 541 << 6, Y: 539 << 6},
			},
			Tags:     []byte{1, 1},
			Contours: []int{1},
		}
		params := &autofit.CFFHintParams{
			UnitsPerEm: 1000,
			XPPEM:      16,
			YPPEM:      16,
			BlueValues: []float64{-23, 23, 524, 15},
			BlueScale:  0.039625,
			BlueShift:  7,
			BlueFuzz:   1,
			HStems: []autofit.CFFHStemFU{
				{Y: -23, DY: 73},
				{Y: 462, DY: 77},
			},
			ApplyHints: true,
		}
		if err := autofit.ScaleAndHintCFFOutline(outline, params); err != nil {
			t.Fatalf("ScaleAndHintCFFOutline failed: %v", err)
		}
		if outline.Points[0].X != 554 {
			t.Fatalf("X = %d, want 554", outline.Points[0].X)
		}
		if outline.Points[0].Y != 0 {
			t.Fatalf("baseline overshoot Y = %d, want 0", outline.Points[0].Y)
		}
		if outline.Points[1].Y != 576 {
			t.Fatalf("boosted x-height Y = %d, want 576 (9px)", outline.Points[1].Y)
		}

		// Descender OtherBlues [-250, -229] at 24ppem: -229*0.024 = -5.496px; with -boost (-0.237px)
		// rounds to -6px (-384).
		descOutline := &core.Outline{
			Points:   []api.Vector{{X: 0, Y: -229 << 6}},
			Tags:     []byte{1},
			Contours: []int{0},
		}
		descParams := &autofit.CFFHintParams{
			UnitsPerEm: 1000,
			XPPEM:      24,
			YPPEM:      24,
			OtherBlues: []float64{-250, 21},
			BlueScale:  0.039625,
			BlueShift:  7,
			BlueFuzz:   1,
			HStems:     []autofit.CFFHStemFU{{Y: -208, DY: -21}},
			ApplyHints: true,
		}
		if err := autofit.ScaleAndHintCFFOutline(descOutline, descParams); err != nil {
			t.Fatalf("ScaleAndHintCFFOutline(descender) failed: %v", err)
		}
		if descOutline.Points[0].Y != -384 {
			t.Fatalf("boosted descender Y = %d, want -384 (-6px)", descOutline.Points[0].Y)
		}
	})

	t.Run("two_pass_middle_stem_and_unbracketed_descender", func(t *testing.T) {
		// URWGothic 'E' at 16ppem: baseline [0,20], middle bar [340,407], cap [719,739].
		// Pass 1 stretches cap 719->768 (+11); Pass 2 maps middle bar upward before snapping,
		// so top edge 407 snaps to 448 (7px) instead of bottom edge snapping down to 320 (5px).
		outline := &core.Outline{
			Points: []api.Vector{
				{X: 0, Y: 0},
				{X: 0, Y: 340 << 6},
				{X: 0, Y: 407 << 6},
				{X: 0, Y: 739 << 6},
			},
			Tags:     []byte{1, 1, 1, 1},
			Contours: []int{3},
		}
		params := &autofit.CFFHintParams{
			UnitsPerEm: 1000,
			XPPEM:      16,
			YPPEM:      16,
			BlueValues: []float64{-13, 13, 547, 13, 179, 13},
			BlueScale:  0.039625,
			BlueShift:  7,
			BlueFuzz:   1,
			HStems: []autofit.CFFHStemFU{
				{Y: 0, DY: 20},
				{Y: 340, DY: 67},
				{Y: 719, DY: 20},
			},
			ApplyHints: true,
		}
		if err := autofit.ScaleAndHintCFFOutline(outline, params); err != nil {
			t.Fatalf("ScaleAndHintCFFOutline failed: %v", err)
		}
		if outline.Points[2].Y != 448 {
			t.Fatalf("two-pass middle bar top Y = %d, want 448 (7px)", outline.Points[2].Y)
		}
	})

	t.Run("cjk_language_group_1_em_box_hints", func(t *testing.T) {
		// At 12ppem, width 50 FUnits = 0.60px (> 0.45px): outer em-box edges lock to -64 (-1px) and 704 (11px).
		out12 := &core.Outline{
			Points: []api.Vector{
				{X: 0, Y: -120 << 6},
				{X: 0, Y: -70 << 6},
				{X: 0, Y: 830 << 6},
				{X: 0, Y: 880 << 6},
			},
			Tags:     []byte{1, 1, 1, 1},
			Contours: []int{3},
		}
		p12 := &autofit.CFFHintParams{
			UnitsPerEm:    1000,
			XPPEM:         12,
			YPPEM:         12,
			YScale266:     50332,
			BlueScale:     0.039625,
			BlueShift:     7,
			BlueFuzz:      1,
			LanguageGroup: 1,
			HasEmBox:      true,
			EmBoxBottomFU: -120,
			EmBoxTopFU:    880,
			HStems: []autofit.CFFHStemFU{
				{Y: -120, DY: 50},
				{Y: 830, DY: 50},
			},
			ApplyHints: true,
		}
		if err := autofit.ScaleAndHintCFFOutline(out12, p12); err != nil {
			t.Fatalf("ScaleAndHintCFFOutline(12px) failed: %v", err)
		}
		if out12.Points[0].Y != -64 || out12.Points[3].Y != 704 {
			t.Fatalf("12px em-box outer lock got (%d, %d), want (-64, 704)", out12.Points[0].Y, out12.Points[3].Y)
		}

		// At 24ppem, width 50 FUnits = 1.20px (frac 0.20 <= 0.45): inner edges snap to -128 (-2px) and 1280 (20px).
		out24 := &core.Outline{
			Points: []api.Vector{
				{X: 0, Y: -120 << 6},
				{X: 0, Y: -70 << 6},
				{X: 0, Y: 830 << 6},
				{X: 0, Y: 880 << 6},
			},
			Tags:     []byte{1, 1, 1, 1},
			Contours: []int{3},
		}
		p24 := *p12
		p24.XPPEM = 24
		p24.YPPEM = 24
		p24.YScale266 = 100663
		if err := autofit.ScaleAndHintCFFOutline(out24, &p24); err != nil {
			t.Fatalf("ScaleAndHintCFFOutline(24px) failed: %v", err)
		}
		if out24.Points[1].Y != -128 || out24.Points[2].Y != 1280 {
			t.Fatalf("24px em-box inner snap got (%d, %d), want (-128, 1280)", out24.Points[1].Y, out24.Points[2].Y)
		}
	})
}

type spyOutlineFlagsRasterizer struct {
	called bool
	flags  int
}

func (r *spyOutlineFlagsRasterizer) Render(outline api.Outline, bitmap api.Bitmap) error {
	r.called = true
	r.flags = core.OutlineFlags(outline)
	return nil
}

func (r *spyOutlineFlagsRasterizer) SetLCDFilter(int) {}

type spyRasterizerSystem struct {
	mockSystem
	rast api.Rasterizer
}

func (s *spyRasterizerSystem) Rasterizer() api.Rasterizer {
	return s.rast
}

func TestDefaultRenderPathSetsOutlineHighPrecisionBelow24PPEM(t *testing.T) {
	outline := &core.Outline{
		Points: []api.Vector{
			{X: 0, Y: 0},
			{X: 8 << 6, Y: 0},
			{X: 8 << 6, Y: 8 << 6},
			{X: 0, Y: 8 << 6},
		},
		Tags:     []byte{1, 1, 1, 1},
		Contours: []int{3},
	}

	for _, tc := range []struct {
		name              string
		yPPEM             int
		wantHighPrecision bool
	}{
		{name: "ppem_16", yPPEM: 16, wantHighPrecision: true},
		{name: "ppem_23", yPPEM: 23, wantHighPrecision: true},
		{name: "ppem_24", yPPEM: 24, wantHighPrecision: false},
		{name: "ppem_32", yPPEM: 32, wantHighPrecision: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spy := &spyOutlineFlagsRasterizer{}
			face := &Face{
				sys:   &spyRasterizerSystem{rast: spy},
				xPPEM: tc.yPPEM,
				yPPEM: tc.yPPEM,
			}
			bmp, err := face.renderGlyphBitmap(outline, api.LoadRender|api.LoadTargetMono)
			if err != nil {
				t.Fatalf("renderGlyphBitmap failed: %v", err)
			}
			if bmp == nil {
				t.Fatal("renderGlyphBitmap returned nil bitmap")
			}
			if !spy.called {
				t.Fatal("default render path did not invoke rasterizer")
			}
			got := spy.flags&outlineHighPrecision != 0
			if got != tc.wantHighPrecision {
				t.Fatalf("FT_OUTLINE_HIGH_PRECISION (0x100) at yPPEM=%d = %v (flags=%#x), want %v", tc.yPPEM, got, spy.flags, tc.wantHighPrecision)
			}
			if outline.Flags&outlineHighPrecision != 0 {
				t.Fatalf("caller outline flags mutated: %#x", outline.Flags)
			}
		})
	}
}

func TestDefaultRenderPathEmptyGlyphBitmapParity(t *testing.T) {
	face := &Face{xPPEM: 16, yPPEM: 16}

	// Nil outline must return nil bitmap cleanly.
	if bmp, err := face.renderGlyphBitmap(nil, api.LoadRender|api.LoadTargetNormal); err != nil || bmp != nil {
		t.Fatalf("nil outline render = (%v, %v), want (nil, nil)", bmp, err)
	}

	empty := &core.Outline{}
	for _, tc := range []struct {
		name      string
		loadFlags int
		wantW     int
		wantH     int
		wantPitch int
		wantLeft  int
		wantTop   int
		wantMode  uint8
	}{
		{name: "normal", loadFlags: api.LoadRender | api.LoadTargetNormal, wantW: 0, wantH: 0, wantPitch: 0, wantLeft: 0, wantTop: 0, wantMode: api.MODE_GRAY},
		{name: "light", loadFlags: api.LoadRender | api.LoadTargetLight, wantW: 0, wantH: 0, wantPitch: 0, wantLeft: 0, wantTop: 0, wantMode: api.MODE_GRAY},
		{name: "lcd", loadFlags: api.LoadRender | api.LoadTargetLCD, wantW: 0, wantH: 0, wantPitch: 0, wantLeft: 0, wantTop: 0, wantMode: api.MODE_LCD},
		{name: "lcd-v", loadFlags: api.LoadRender | api.LoadTargetLCDV, wantW: 0, wantH: 0, wantPitch: 0, wantLeft: 0, wantTop: 0, wantMode: api.MODE_LCD_V},
		{name: "mono", loadFlags: api.LoadRender | api.LoadTargetMono, wantW: 1, wantH: 1, wantPitch: 2, wantLeft: 0, wantTop: 1, wantMode: api.MODE_MONO},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bmp, err := face.renderGlyphBitmap(empty, tc.loadFlags)
			if err != nil {
				t.Fatalf("renderGlyphBitmap(%s) failed: %v", tc.name, err)
			}
			if bmp == nil {
				t.Fatalf("renderGlyphBitmap(%s) returned nil bitmap for empty outline", tc.name)
			}
			if bmp.GetWidth() != tc.wantW || bmp.GetRows() != tc.wantH || bmp.GetPitch() != tc.wantPitch || bmp.GetPixelMode() != tc.wantMode {
				t.Fatalf("geometry = %dx%d pitch=%d mode=%d, want %dx%d pitch=%d mode=%d",
					bmp.GetWidth(), bmp.GetRows(), bmp.GetPitch(), bmp.GetPixelMode(),
					tc.wantW, tc.wantH, tc.wantPitch, tc.wantMode)
			}
			if left, top, ok := api.GetBitmapPlacement(bmp); !ok || left != tc.wantLeft || top != tc.wantTop {
				t.Fatalf("placement = (%d,%d) ok=%v, want (%d,%d) ok=true", left, top, ok, tc.wantLeft, tc.wantTop)
			}
		})
	}
}

func TestLightFontMetricsSingleScaleAndActiveCutoff(t *testing.T) {
	// 1. LiberationSans-like UPM=2048 at 24px: x-height ref=1082, shoot=1102,
	//    collapsed ascender ref=shoot=1483. FreeType's single-scale y_scale
	//    (832/827 * 49152 = 49449) maps 1483 -> 1119 -> Fitted=1088 (not 1152).
	faceLib := &Face{
		head:            HeadTable{UnitsPerEm: 2048},
		latinBluesReady: true,
		latinBlues: []latinBlueZoneFU{
			{ref: 1409, shoot: 1430, isTop: true, isCap: true},
			{ref: 0, shoot: -20, isTop: false, isBase: true},
			{ref: 1483, shoot: 1483, isTop: true, isAsc: true},
			{ref: 1082, shoot: 1102, isTop: true, isXHeight: true},
		},
	}
	if err := faceLib.SetPixelSizes(24, 24); err != nil {
		t.Fatalf("SetPixelSizes(24) failed: %v", err)
	}
	metrics24, adjScale24 := faceLib.lightFontMetricsLocked(1)
	if metrics24 == nil {
		t.Fatal("expected non-nil LightFontMetrics")
	}
	if adjScale24 != 49449 {
		t.Fatalf("adjYScale = %d, want 49449", adjScale24)
	}
	if len(metrics24.BlueZones) != 4 {
		t.Fatalf("blue zone count = %d, want 4", len(metrics24.BlueZones))
	}
	ascZone := metrics24.BlueZones[2]
	if ascZone.Ref != 1119 || ascZone.Fitted != 1088 {
		t.Fatalf("ascender zone = (Ref=%d, Fitted=%d), want (1119, 1088)", ascZone.Ref, ascZone.Fitted)
	}

	// 2. JetBrainsMono-like UPM=1000: x-height ref=550, shoot=560; ascender ref=730, shoot=777 (delta=47).
	//    At 16px: MulFix(47, adjYScale) == 48 (<= 48 -> ACTIVE, Fitted=768, ShootFitted=832).
	//    At 24px: MulFix(47, adjYScale) > 48 (-> INACTIVE, omitted).
	faceJB := &Face{
		head:            HeadTable{UnitsPerEm: 1000},
		latinBluesReady: true,
		latinBlues: []latinBlueZoneFU{
			{ref: 730, shoot: 777, isTop: true, isAsc: true},
			{ref: 550, shoot: 560, isTop: true, isXHeight: true},
		},
	}
	if err := faceJB.SetPixelSizes(16, 16); err != nil {
		t.Fatalf("SetPixelSizes(16) failed: %v", err)
	}
	m16, _ := faceJB.lightFontMetricsLocked(1)
	if len(m16.BlueZones) != 2 {
		t.Fatalf("16px active blue zones = %d, want 2 (ascender delta2=48 must stay active)", len(m16.BlueZones))
	}
	if !m16.BlueZones[0].HasShootFitted || m16.BlueZones[0].Fitted != 768 || m16.BlueZones[0].ShootFitted != 832 {
		t.Fatalf("16px ascender zone = %+v, want Fitted=768 ShootFitted=832", m16.BlueZones[0])
	}

	if err := faceJB.SetPixelSizes(24, 24); err != nil {
		t.Fatalf("SetPixelSizes(24) failed: %v", err)
	}
	m24, _ := faceJB.lightFontMetricsLocked(1)
	if len(m24.BlueZones) != 1 || !m24.BlueZones[0].IsXHeight {
		t.Fatalf("24px active blue zones = %+v, want only x-height zone (ascender delta2>48 inactive)", m24.BlueZones)
	}
}

func TestGlyphProgramCVTWritesDoNotPolluteSubsequentGlyphs(t *testing.T) {
	// Glyph 0 writes 5120 into CVT[0] via WCVTP, then applies MIAP[0].
	g0 := simpleOnePointGlyphData(10, 0, []byte{
		0xB0, 0, // PUSHB CVT index 0
		0xB8, 0x14, 0x00, // PUSHW 5120
		0x44,    // WCVTP
		0x01,    // SVTCA[x]
		0xB0, 0, // PUSHB point 0
		0xB0, 0, // PUSHB CVT index 0
		0x3E, // MIAP[0]
	})
	// Glyph 1 reads CVT[0] via MIAP[0] without writing it; must see prep's 128, not glyph 0's 5120.
	g1 := simpleOnePointGlyphData(10, 0, []byte{
		0x01,    // SVTCA[x]
		0xB0, 0, // PUSHB point 0
		0xB0, 0, // PUSHB CVT index 0
		0x3E, // MIAP[0]
	})
	prep := []byte{
		0xB0, 0, // PUSHB CVT index 0
		0xB0, 128, // PUSHB 128
		0x44, // WCVTP
	}
	cvt := make([]byte, 2)
	glyf, loca := buildGlyfAndLongLoca(g0, g1)
	font := buildMinimalSFNT(t, []sfntTestTable{
		{tag: "head", data: buildTestHead(1000, 1)},
		{tag: "maxp", data: buildTestMaxp(2)},
		{tag: "hhea", data: buildTestHhea(2)},
		{tag: "hmtx", data: buildTestHmtx([]HMetric{{AdvanceWidth: 500}, {AdvanceWidth: 500}})},
		{tag: "loca", data: loca},
		{tag: "glyf", data: glyf},
		{tag: "cvt ", data: cvt},
		{tag: "prep", data: prep},
	})
	loader := NewLoader(core.NewSystem())
	loaded, err := loader.LoadFace(&mockStream{data: font})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face := loaded.(*Face)
	if err := face.SetPixelSizes(16, 16); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}

	slot0, err := face.LoadGlyph(0, api.LoadTargetMono)
	if err != nil {
		t.Fatalf("LoadGlyph(0) failed: %v", err)
	}
	if got := slot0.GetOutline().GetPoints()[0].X; got != 5120 {
		t.Fatalf("glyph 0 X = %d, want 5120", got)
	}
	if got := face.scaledCVT[0]; got != 128 {
		t.Fatalf("face.scaledCVT[0] after glyph 0 = %d, want prep value 128", got)
	}

	slot1, err := face.LoadGlyph(1, api.LoadTargetMono)
	if err != nil {
		t.Fatalf("LoadGlyph(1) failed: %v", err)
	}
	if got := slot1.GetOutline().GetPoints()[0].X; got != 128 {
		t.Fatalf("glyph 1 X = %d, want prep value 128 (glyph 0 polluted CVT!)", got)
	}
}

func TestCompositeGlyphTwoByTwoAndScaledComponentOffset(t *testing.T) {
	// Matches C FreeType verified outputs on point (100, 200) with offset (40, 80):
	//   2x2 unscaled_off (a=1, b=0.5, c=0.25, d=1):          (190, 330)
	//   2x2 SCALED_OFF   (a=1, b=0.5, c=0.25, d=1):          (191, 339)
	//   scale 0.5 unscaled_off:                              (90, 180)
	//   scale 0.5 SCALED_OFF:                                (70, 140)
	//   xy_scale (0.5, 1.5) SCALED_OFF:                      (70, 420)
	//   2x2 rot90 (a=0, b=1, c=-1, d=0) SCALED_OFF:          (-160, 180)
	buildComp := func(flags uint16, arg1, arg2 int16, matrix ...int16) []byte {
		buf := make([]byte, 10+4+4+len(matrix)*2)
		binary.BigEndian.PutUint16(buf[0:2], 0xFFFF) // composite
		off := 10
		binary.BigEndian.PutUint16(buf[off:off+2], flags)
		binary.BigEndian.PutUint16(buf[off+2:off+4], 0) // subGlyphIndex = 0
		off += 4
		binary.BigEndian.PutUint16(buf[off:off+2], uint16(arg1))
		binary.BigEndian.PutUint16(buf[off+2:off+4], uint16(arg2))
		off += 4
		for _, m := range matrix {
			binary.BigEndian.PutUint16(buf[off:off+2], uint16(m))
			off += 2
		}
		return buf
	}

	g0 := simpleOnePointGlyphData(100, 200, nil)
	cases := []struct {
		name  string
		glyph []byte
		wantX int32
		wantY int32
	}{
		{
			name:  "2x2_unscaled_offset",
			glyph: buildComp(ARG_1_AND_2_ARE_WORDS|ARGS_ARE_XY_VALUES|WE_HAVE_A_TWO_BY_TWO, 40, 80, 16384, 8192, 4096, 16384),
			wantX: 190, wantY: 330,
		},
		{
			name:  "2x2_scaled_offset",
			glyph: buildComp(ARG_1_AND_2_ARE_WORDS|ARGS_ARE_XY_VALUES|WE_HAVE_A_TWO_BY_TWO|SCALED_COMPONENT_OFFSET, 40, 80, 16384, 8192, 4096, 16384),
			wantX: 191, wantY: 339,
		},
		{
			name:  "scale_unscaled_offset",
			glyph: buildComp(ARG_1_AND_2_ARE_WORDS|ARGS_ARE_XY_VALUES|WE_HAVE_A_SCALE, 40, 80, 8192),
			wantX: 90, wantY: 180,
		},
		{
			name:  "scale_scaled_offset",
			glyph: buildComp(ARG_1_AND_2_ARE_WORDS|ARGS_ARE_XY_VALUES|WE_HAVE_A_SCALE|SCALED_COMPONENT_OFFSET, 40, 80, 8192),
			wantX: 70, wantY: 140,
		},
		{
			name:  "xy_scale_scaled_offset",
			glyph: buildComp(ARG_1_AND_2_ARE_WORDS|ARGS_ARE_XY_VALUES|WE_HAVE_AN_X_AND_Y_SCALE|SCALED_COMPONENT_OFFSET, 40, 80, 8192, 24576),
			wantX: 70, wantY: 420,
		},
		{
			name:  "rot90_scaled_offset",
			glyph: buildComp(ARG_1_AND_2_ARE_WORDS|ARGS_ARE_XY_VALUES|WE_HAVE_A_TWO_BY_TWO|SCALED_COMPONENT_OFFSET, 40, 80, 0, 16384, -16384, 0),
			wantX: -160, wantY: 180,
		},
	}

	glyphs := make([][]byte, 1+len(cases))
	glyphs[0] = g0
	hmetrics := make([]HMetric, 1+len(cases))
	hmetrics[0] = HMetric{AdvanceWidth: 500}
	for i, tc := range cases {
		glyphs[1+i] = tc.glyph
		hmetrics[1+i] = HMetric{AdvanceWidth: 500}
	}

	glyf, loca := buildGlyfAndLongLoca(glyphs...)
	font := buildMinimalSFNT(t, []sfntTestTable{
		{tag: "head", data: buildTestHead(1000, 1)},
		{tag: "maxp", data: buildTestMaxp(uint16(len(glyphs)))},
		{tag: "hhea", data: buildTestHhea(uint16(len(glyphs)))},
		{tag: "hmtx", data: buildTestHmtx(hmetrics)},
		{tag: "loca", data: loca},
		{tag: "glyf", data: glyf},
	})
	loader := NewLoader(core.NewSystem())
	face, err := loader.LoadFace(&mockStream{data: font})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			slot, err := face.LoadGlyph(1+i, api.LoadNoScale)
			if err != nil {
				t.Fatalf("LoadGlyph(%d) failed: %v", 1+i, err)
			}
			pts := slot.GetOutline().GetPoints()
			if len(pts) != 1 {
				t.Fatalf("point count = %d, want 1", len(pts))
			}
			gotX := pts[0].X >> 6
			gotY := pts[0].Y >> 6
			if gotX != tc.wantX || gotY != tc.wantY {
				t.Fatalf("got (%d, %d), want (%d, %d)", gotX, gotY, tc.wantX, tc.wantY)
			}
		})
	}
}

func TestDriverHandlesAppleSFNTMagic(t *testing.T) {
	loader := NewLoader(core.NewSystem())
	for _, tc := range []struct {
		name  string
		magic uint32
		want  bool
	}{
		{"ttf", 0x00010000, true},
		{"otto", 0x4F54544F, true},
		{"ttcf", tagTTCF, true},
		{"apple_true", 0x74727565, true},
		{"apple_typ1", 0x74797031, true},
		{"invalid", 0xDEADBEEF, false},
	} {
		buf := make([]byte, 4)
		binary.BigEndian.PutUint32(buf, tc.magic)
		if got := loader.Handles(&mockStream{data: buf}); got != tc.want {
			t.Errorf("Handles(%s %#x) = %v, want %v", tc.name, tc.magic, got, tc.want)
		}
	}

	// Verify an Apple 'true' SFNT actually loads via LoadFace.
	font := buildMinimalSFNT(t, []sfntTestTable{
		{tag: "head", data: buildTestHead(1000, 1)},
		{tag: "maxp", data: buildTestMaxp(1)},
	})
	binary.BigEndian.PutUint32(font[0:4], 0x74727565) // 'true'
	if !loader.Handles(&mockStream{data: font}) {
		t.Fatal("expected loader to handle 'true' font")
	}
	if _, err := loader.LoadFace(&mockStream{data: font}); err != nil {
		t.Fatalf("LoadFace on 'true' SFNT failed: %v", err)
	}
}

func TestFaceGetGlyphVariationIndex(t *testing.T) {
	base := makeCMapFormat4Range('A', 'C', -int16('A')+1) // A->1, B->2, C->3

	variation := make([]byte, 49)
	binary.BigEndian.PutUint16(variation[0:2], 14)
	binary.BigEndian.PutUint32(variation[2:6], uint32(len(variation)))
	binary.BigEndian.PutUint32(variation[6:10], 1)
	putCMapUint24(variation[10:13], 0xfe0e)
	binary.BigEndian.PutUint32(variation[13:17], 21) // default UVS offset
	binary.BigEndian.PutUint32(variation[17:21], 40) // non-default UVS offset
	// Default UVS at 21: 1 range starting at 'A' (count 0 -> just 'A')
	binary.BigEndian.PutUint32(variation[21:25], 1)
	putCMapUint24(variation[25:28], 'A')
	variation[28] = 0
	// Non-default UVS at 40: 1 mapping ('B', 0xFE0E) -> GID 7
	binary.BigEndian.PutUint32(variation[40:44], 1)
	putCMapUint24(variation[44:47], 'B')
	binary.BigEndian.PutUint16(variation[47:49], 7)

	cmapData := make([]byte, 20+len(base)+len(variation))
	binary.BigEndian.PutUint16(cmapData[2:4], 2)
	binary.BigEndian.PutUint16(cmapData[4:6], 3)
	binary.BigEndian.PutUint16(cmapData[6:8], 1)
	binary.BigEndian.PutUint32(cmapData[8:12], 20)
	binary.BigEndian.PutUint16(cmapData[12:14], 0)
	binary.BigEndian.PutUint16(cmapData[14:16], 5)
	binary.BigEndian.PutUint32(cmapData[16:20], uint32(20+len(base)))
	copy(cmapData[20:], base)
	copy(cmapData[20+len(base):], variation)

	font := buildMinimalSFNT(t, []sfntTestTable{
		{tag: "head", data: buildTestHead(1000, 1)},
		{tag: "maxp", data: buildTestMaxp(10)},
		{tag: "cmap", data: cmapData},
	})
	loader := NewLoader(core.NewSystem())
	loaded, err := loader.LoadFace(&mockStream{data: font})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face := loaded.(*Face)

	if gid, ok := face.GetGlyphVariationIndex('A', 0xfe0e); !ok || gid != 1 {
		t.Fatalf("GetGlyphVariationIndex('A', FE0E) = (%d, %v), want (1, true)", gid, ok)
	}
	if gid, ok := face.GetGlyphVariationIndex('B', 0xfe0e); !ok || gid != 7 {
		t.Fatalf("GetGlyphVariationIndex('B', FE0E) = (%d, %v), want (7, true)", gid, ok)
	}
	if gid, ok := face.GetGlyphVariationIndex('C', 0xfe0e); ok || gid != 0 {
		t.Fatalf("GetGlyphVariationIndex('C', FE0E) = (%d, %v), want (0, false)", gid, ok)
	}
	if gid, ok := face.GetGlyphVariationIndex('A', 0xfe0f); ok || gid != 0 {
		t.Fatalf("GetGlyphVariationIndex('A', FE0F) = (%d, %v), want (0, false)", gid, ok)
	}
}

func TestVorgOriginYFUnitsBinarySearch(t *testing.T) {
	// Include intentionally unsorted metrics to ensure parseVORG sorts them for binary search.
	vorgData := buildMetricsTestVORGTable(880, []VertOriginYMetric{
		{GlyphIndex: 50, VertOriginY: 950},
		{GlyphIndex: 5, VertOriginY: 905},
		{GlyphIndex: 20, VertOriginY: 920},
		{GlyphIndex: 100, VertOriginY: 1000},
	})
	vorg, err := parseVORG(&mockStream{data: vorgData})
	if err != nil {
		t.Fatalf("parseVORG failed: %v", err)
	}
	face := &Face{vorg: vorg, hasVORG: true}

	for _, tc := range []struct {
		gid  int
		want int32
	}{
		{0, 880},
		{5, 905},
		{19, 880},
		{20, 920},
		{50, 950},
		{100, 1000},
		{101, 880},
	} {
		if got := face.vorgOriginYFUnits(tc.gid); got != tc.want {
			t.Errorf("vorgOriginYFUnits(%d) = %d, want %d", tc.gid, got, tc.want)
		}
	}
}

func TestLoadedMetricsBounded(t *testing.T) {
	face := &Face{}
	for i := 0; i < maxLoadedMetricsEntries*3; i++ {
		face.rememberLoadedMetrics(i, glyphMetrics26Dot6{advance: int32(i), lsb: 0})
		if len(face.loadedMetrics) > maxLoadedMetricsEntries {
			t.Fatalf("loadedMetrics grew to %d, exceeding cap %d", len(face.loadedMetrics), maxLoadedMetricsEntries)
		}
	}
}

type mapCMap map[rune]uint16

func (m mapCMap) Lookup(r rune) uint16 { return m[r] }

func TestAFStyleCoverageFallbackAndEmptyBluesDisableHinting(t *testing.T) {
	// Synthetic face with 10 glyphs:
	//   gid 1 = 'A' (Latin cmap)
	//   gid 2 = '_' (Latin non-base cmap per afranges.c 0x005E..0x0060)
	//   gid 3 = U+0410 Cyrillic 'А' (Cyrillic cmap, but no Cyrillic blue chars -> DisableHinting)
	//   gid 4 = U+F008 PUA icon (unassigned -> afStyleFallbackCJK -> nil metrics)
	cm := mapCMap{
		'A':    1,
		'_':    2,
		0x0410: 3,
		0xF008: 4,
	}
	face := &Face{
		head:            HeadTable{UnitsPerEm: 2048},
		maxp:            MaxpTable{NumGlyphs: 10},
		cmap:            cm,
		latinBluesReady: true,
		latinBlues: []latinBlueZoneFU{
			{ref: 1400, shoot: 1420, isTop: true, isCap: true},
			{ref: 1000, shoot: 1020, isTop: true, isXHeight: true},
		},
		cyrillicBluesDone: true,
		cyrillicBlues:     nil, // subsetted font with no Cyrillic blue-zone glyphs
	}
	if err := face.SetPixelSizes(24, 24); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}

	if got := face.afStyleForGlyphLocked(1); got != afStyleLatin {
		t.Fatalf("style('A') = %d, want afStyleLatin (%d)", got, afStyleLatin)
	}
	if got := face.afStyleForGlyphLocked(2); got != afStyleLatinNonBase {
		t.Fatalf("style('_') = %d, want afStyleLatinNonBase (%d)", got, afStyleLatinNonBase)
	}
	if got := face.afStyleForGlyphLocked(3); got != afStyleCyrillic {
		t.Fatalf("style(U+0410) = %d, want afStyleCyrillic (%d)", got, afStyleCyrillic)
	}
	if got := face.afStyleForGlyphLocked(4); got != afStyleFallbackCJK {
		t.Fatalf("style(U+F008) = %d, want afStyleFallbackCJK (%d)", got, afStyleFallbackCJK)
	}

	mLatin, _ := face.lightFontMetricsLocked(1)
	if mLatin == nil || mLatin.DisableHinting || len(mLatin.BlueZones) == 0 {
		t.Fatalf("expected active Latin metrics for 'A', got %+v", mLatin)
	}
	mNonBase, _ := face.lightFontMetricsLocked(2)
	if mNonBase == nil || mNonBase.DisableHinting || !mNonBase.UseLatinStyle || len(mNonBase.BlueZones) != 0 {
		t.Fatalf("expected Latin non-base metrics (empty BlueZones, UseLatinStyle=true) for '_', got %+v", mNonBase)
	}
	mCyrl, _ := face.lightFontMetricsLocked(3)
	if mCyrl == nil || !mCyrl.DisableHinting {
		t.Fatalf("expected DisableHinting=true for Cyrillic with 0 blue zones, got %+v", mCyrl)
	}
	mPUA, _ := face.lightFontMetricsLocked(4)
	if mPUA != nil {
		t.Fatalf("expected nil metrics (af_cjk fallback) for PUA icon, got %+v", mPUA)
	}
}
