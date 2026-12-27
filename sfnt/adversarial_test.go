package sfnt

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"runtime"
	"sync"
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
	"github.com/dh-kam/freetype-go/truetype"
)

func buildAdversarialTTF(glyphInstr []byte) []byte {
	data := make([]byte, 700)
	binary.BigEndian.PutUint32(data[0:4], 0x00010000)
	binary.BigEndian.PutUint16(data[4:6], 6) // glyf, head, hhea, hmtx, loca, maxp

	// glyf at 200..300
	copy(data[12:16], "glyf")
	binary.BigEndian.PutUint32(data[20:24], 200)
	binary.BigEndian.PutUint32(data[24:28], 100)
	// head at 300..354
	copy(data[28:32], "head")
	binary.BigEndian.PutUint32(data[36:40], 300)
	binary.BigEndian.PutUint32(data[40:44], 54)
	// hhea at 360..396
	copy(data[44:48], "hhea")
	binary.BigEndian.PutUint32(data[52:56], 360)
	binary.BigEndian.PutUint32(data[56:60], 36)
	// hmtx at 400..408
	copy(data[60:64], "hmtx")
	binary.BigEndian.PutUint32(data[68:72], 400)
	binary.BigEndian.PutUint32(data[72:76], 8)
	// loca at 420..440
	copy(data[76:80], "loca")
	binary.BigEndian.PutUint32(data[84:88], 420)
	binary.BigEndian.PutUint32(data[88:92], 20)
	// maxp at 500..506
	copy(data[92:96], "maxp")
	binary.BigEndian.PutUint32(data[100:104], 500)
	binary.BigEndian.PutUint32(data[104:108], 6)

	// head: unitsPerEm = 1000, indexToLocFormat = 0
	binary.BigEndian.PutUint16(data[300+18:300+20], 1000)
	binary.BigEndian.PutUint16(data[300+50:300+52], 0)

	// hhea: numberOfHMetrics = 2
	binary.BigEndian.PutUint16(data[360+34:360+36], 2)

	// hmtx: advance=500, lsb=0 for glyphs 0 & 1
	binary.BigEndian.PutUint16(data[400:402], 500)
	binary.BigEndian.PutUint16(data[404:406], 500)

	// maxp: numGlyphs = 2
	binary.BigEndian.PutUint16(data[500+4:500+6], 2)

	// loca: glyph 0 empty (0..0), glyph 1 at 10..80
	binary.BigEndian.PutUint16(data[420:422], 0)
	binary.BigEndian.PutUint16(data[422:424], 5)
	binary.BigEndian.PutUint16(data[424:426], 40)

	g := 200 + 10
	binary.BigEndian.PutUint16(data[g:g+2], 1)
	binary.BigEndian.PutUint16(data[g+6:g+8], 100)
	binary.BigEndian.PutUint16(data[g+8:g+10], 100)
	binary.BigEndian.PutUint16(data[g+10:g+12], 2)
	binary.BigEndian.PutUint16(data[g+12:g+14], uint16(len(glyphInstr)))
	pos := g + 14
	copy(data[pos:], glyphInstr)
	pos += len(glyphInstr)
	data[pos] = 0x37
	data[pos+1] = 0x25
	data[pos+2] = 0x17
	data[pos+3] = 10
	data[pos+4] = 5
	data[pos+5] = 20
	data[pos+6] = 30
	data[pos+7] = 10
	data[pos+8] = 15
	return data
}

func TestFaceGetTable_RejectsForgedHugeTableLength(t *testing.T) {
	data := buildAdversarialTTF(nil)
	loader := NewLoader(core.NewSystem())
	loaded, err := loader.LoadFace(&mockStream{data: data})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face := loaded.(*Face)
	fakeTag := binary.BigEndian.Uint32([]byte("FAKE"))
	face.tables[fakeTag] = Table{Tag: fakeTag, Offset: 100, Length: 0xFFFFFFFF}

	if _, err := face.GetTable("FAKE"); err == nil {
		t.Fatal("expected GetTable to reject forged 4GB table length")
	}
}

func TestFaceLoadGlyph_LoadPedanticPropagatesTrueTypeVMError(t *testing.T) {
	// POP (0x21) on empty VM stack causes stack underflow.
	data := buildAdversarialTTF([]byte{0x21})
	loader := NewLoader(core.NewSystem())
	face, err := loader.LoadFace(&mockStream{data: data})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	if err := face.SetPixelSizes(16, 16); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}

	// Non-pedantic mode falls back to unhinted outline without failing.
	if _, err := face.LoadGlyph(1, api.LoadDefault); err != nil {
		t.Fatalf("LoadDefault unexpectedly failed on bad hint: %v", err)
	}

	// LoadPedantic must propagate the VM error.
	if _, err := face.LoadGlyph(1, api.LoadPedantic); err == nil {
		t.Fatal("expected LoadPedantic to return error on malformed glyph instructions")
	}
}

func TestFace_ConcurrentOperationsSafe(t *testing.T) {
	data := buildAdversarialTTF(nil)
	loader := NewLoader(core.NewSystem())
	face, err := loader.LoadFace(&mockStream{data: data})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	if err := face.SetPixelSizes(24, 24); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for g := 0; g < 12; g++ {
		wg.Add(1)
		px := 12 + (g%4)*4
		go func(size int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				if err := face.SetPixelSizes(size, size); err != nil {
					errs <- err
					return
				}
				if _, err := face.LoadGlyph(1, api.LoadDefault); err != nil {
					errs <- err
					return
				}
				if _, _, err := face.GetGlyphMetrics(1); err != nil {
					errs <- err
					return
				}
				_, _ = face.Shape("AB")
			}
		}(px)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Face error: %v", err)
	}
}

type fakeLargeStream struct {
	size int64
}

func (s *fakeLargeStream) ReadAt(p []byte, off int64) (int, error) {
	return 0, io.EOF
}

func (s *fakeLargeStream) Size() int64 {
	return s.size
}

func buildMinimalSFNT(t *testing.T, tables []sfntTestTable) []byte {
	t.Helper()
	return buildSFNTTestData(t, tables)
}

func buildTestHead(unitsPerEm uint16, indexToLocFormat int16) []byte {
	head := make([]byte, 54)
	binary.BigEndian.PutUint32(head[0:4], 0x00010000)
	binary.BigEndian.PutUint32(head[12:16], 0x5F0F3CF5)
	binary.BigEndian.PutUint16(head[18:20], unitsPerEm)
	binary.BigEndian.PutUint16(head[50:52], uint16(indexToLocFormat))
	return head
}

func buildTestMaxp(numGlyphs uint16) []byte {
	maxp := make([]byte, 32)
	binary.BigEndian.PutUint32(maxp[0:4], 0x00010000)
	binary.BigEndian.PutUint16(maxp[4:6], numGlyphs)
	return maxp
}

func buildTestHhea(numHMetrics uint16) []byte {
	hhea := make([]byte, 36)
	binary.BigEndian.PutUint32(hhea[0:4], 0x00010000)
	binary.BigEndian.PutUint16(hhea[34:36], numHMetrics)
	return hhea
}

func buildTestHmtx(metrics []HMetric) []byte {
	hmtx := make([]byte, len(metrics)*4)
	for i, m := range metrics {
		binary.BigEndian.PutUint16(hmtx[i*4:i*4+2], m.AdvanceWidth)
		binary.BigEndian.PutUint16(hmtx[i*4+2:i*4+4], uint16(m.LeftSideBearing))
	}
	return hmtx
}

func buildGlyfAndLongLoca(glyphs ...[]byte) (glyf []byte, loca []byte) {
	loca = make([]byte, (len(glyphs)+1)*4)
	var offset uint32
	for i, g := range glyphs {
		binary.BigEndian.PutUint32(loca[i*4:i*4+4], offset)
		glyf = append(glyf, g...)
		for len(glyf)%4 != 0 {
			glyf = append(glyf, 0)
		}
		offset = uint32(len(glyf))
	}
	binary.BigEndian.PutUint32(loca[len(glyphs)*4:], offset)
	return glyf, loca
}

func TestParseHmtxAndVmtxRejectInvalidCounts(t *testing.T) {
	s := &mockStream{data: make([]byte, 64)}
	for _, tc := range []struct {
		name       string
		numGlyphs  int
		numMetrics int
	}{
		{"metrics_exceed_glyphs", 2, 10},
		{"negative_metrics", 4, -1},
		{"negative_glyphs", -1, 0},
	} {
		t.Run("hmtx_"+tc.name, func(t *testing.T) {
			if _, err := parseHmtx(s, tc.numGlyphs, tc.numMetrics); err == nil {
				t.Fatalf("expected parseHmtx(%d, %d) to fail", tc.numGlyphs, tc.numMetrics)
			}
		})
		t.Run("vmtx_"+tc.name, func(t *testing.T) {
			if _, err := parseVmtx(s, tc.numGlyphs, tc.numMetrics); err == nil {
				t.Fatalf("expected parseVmtx(%d, %d) to fail", tc.numGlyphs, tc.numMetrics)
			}
		})
	}
}

func TestParsePostUint16OverflowAndPascalCap(t *testing.T) {
	// 1. NumGlyphs = 40000 previously overflowed uint16(40000*2) = 14464.
	numGlyphs := 40000
	data := make([]byte, 34+numGlyphs*2+4)
	binary.BigEndian.PutUint32(data[0:4], 0x00020000)
	binary.BigEndian.PutUint16(data[32:34], uint16(numGlyphs))
	// Point glyph 39999 to custom name index 0 (nameID = 258).
	binary.BigEndian.PutUint16(data[34+(numGlyphs-1)*2:34+numGlyphs*2], 258)
	pascalOff := 34 + numGlyphs*2
	data[pascalOff] = 3
	copy(data[pascalOff+1:pascalOff+4], "xyz")

	post, err := parsePost(&mockStream{data: data})
	if err != nil {
		t.Fatalf("parsePost(40000 glyphs) failed: %v", err)
	}
	if name, ok := post.GlyphName(39999); !ok || name != "xyz" {
		t.Fatalf("post.GlyphName(39999) = (%q, %v), want (\"xyz\", true)", name, ok)
	}

	// 2. Truncated table with NumGlyphs = 40000 must fail cleanly without allocating blindly.
	short := make([]byte, 40)
	binary.BigEndian.PutUint32(short[0:4], 0x00020000)
	binary.BigEndian.PutUint16(short[32:34], uint16(numGlyphs))
	if _, err := parsePost(&mockStream{data: short}); err == nil {
		t.Fatal("expected truncated post v2.0 table to fail")
	}

	// 3. Trailing empty Pascal strings must be capped to referenced custom names.
	padded := make([]byte, 34+2*2+100000)
	binary.BigEndian.PutUint32(padded[0:4], 0x00020000)
	binary.BigEndian.PutUint16(padded[32:34], 2)
	binary.BigEndian.PutUint16(padded[34:36], 0)
	binary.BigEndian.PutUint16(padded[36:38], 258)
	padded[38] = 1
	padded[39] = 'A'
	postPadded, err := parsePost(&mockStream{data: padded})
	if err != nil {
		t.Fatalf("parsePost padded failed: %v", err)
	}
	if len(postPadded.Names) != 1 || postPadded.Names[0] != "A" {
		t.Fatalf("expected Pascal string count capped at 1, got %d (%v)", len(postPadded.Names), postPadded.Names)
	}
}

func TestParseCvtEnforcesMaxStreamBytes(t *testing.T) {
	if _, err := parseCvt(&fakeLargeStream{size: maxSFNTTableStreamBytes + 2}); err == nil {
		t.Fatal("expected parseCvt to reject stream exceeding maxSFNTTableStreamBytes")
	}
	if _, err := parseCvt(&fakeLargeStream{size: -4}); err == nil {
		t.Fatal("expected parseCvt to reject negative stream size")
	}
}

func TestParseCMapPriorityOrder(t *testing.T) {
	// Build Format 4 (BMP only: 'A' -> 1) under Windows (3, 1)
	// and Format 12 (full repertoire: 'A' -> 1, U+1F600 -> 42) under Unicode (0, 4).
	f4 := makeCMapFormat4Range('A', 'A', -int16('A')+1)

	f12 := make([]byte, 16+2*12)
	binary.BigEndian.PutUint16(f12[0:2], 12)
	binary.BigEndian.PutUint32(f12[4:8], uint32(len(f12)))
	binary.BigEndian.PutUint32(f12[12:16], 2)
	// Group 0: 'A'..'A' -> GID 1
	binary.BigEndian.PutUint32(f12[16:20], 'A')
	binary.BigEndian.PutUint32(f12[20:24], 'A')
	binary.BigEndian.PutUint32(f12[24:28], 1)
	// Group 1: U+1F600..U+1F600 -> GID 42
	binary.BigEndian.PutUint32(f12[28:32], 0x1F600)
	binary.BigEndian.PutUint32(f12[32:36], 0x1F600)
	binary.BigEndian.PutUint32(f12[36:40], 42)

	// Record 0: (3, 1) BMP Format 4; Record 1: (0, 4) Full Repertoire Format 12.
	data := make([]byte, 4+2*8+len(f4)+len(f12))
	binary.BigEndian.PutUint16(data[2:4], 2)
	binary.BigEndian.PutUint16(data[4:6], 3)
	binary.BigEndian.PutUint16(data[6:8], 1)
	binary.BigEndian.PutUint32(data[8:12], 20)
	binary.BigEndian.PutUint16(data[12:14], 0)
	binary.BigEndian.PutUint16(data[14:16], 4)
	binary.BigEndian.PutUint32(data[16:20], uint32(20+len(f4)))
	copy(data[20:], f4)
	copy(data[20+len(f4):], f12)

	cm, err := parseCMap(&mockStream{data: data})
	if err != nil {
		t.Fatalf("parseCMap failed: %v", err)
	}
	if gid := cm.Lookup(0x1F600); gid != 42 {
		t.Fatalf("expected Unicode (0,4) Format 12 to beat Windows BMP (3,1); Lookup(U+1F600) = %d, want 42", gid)
	}

	// Verify complete score ordering: (3,10) > (0,4) > (0,6) > (3,1) > (0,3) > (3,0) > (1,0).
	order := [][2]uint16{{3, 10}, {0, 4}, {0, 6}, {3, 1}, {0, 3}, {3, 0}, {1, 0}}
	for i := 0; i+1 < len(order); i++ {
		s1 := cmapSubtableScore(order[i][0], order[i][1])
		s2 := cmapSubtableScore(order[i+1][0], order[i+1][1])
		if s1 <= s2 {
			t.Fatalf("cmapSubtableScore(%v)=%d should be > cmapSubtableScore(%v)=%d", order[i], s1, order[i+1], s2)
		}
	}
}

func TestParseCMapFormat14SharedOffsetsAndBudget(t *testing.T) {
	// 500 variation selectors all sharing the same DefaultUVS table (1000 ranges)
	// and NonDefaultUVS table (500 mappings). With memoization this parses in O(1)
	// space and does not amplify into 750,000 duplicate allocations.
	numSelectors := 500
	numDefault := 1000
	numNonDefault := 500

	headerSize := 10 + numSelectors*11
	defaultOff := headerSize
	defaultSize := 4 + numDefault*4
	nonDefaultOff := defaultOff + defaultSize
	nonDefaultSize := 4 + numNonDefault*5
	totalLen := nonDefaultOff + nonDefaultSize

	buf := make([]byte, totalLen)
	binary.BigEndian.PutUint16(buf[0:2], 14)
	binary.BigEndian.PutUint32(buf[2:6], uint32(totalLen))
	binary.BigEndian.PutUint32(buf[6:10], uint32(numSelectors))
	for i := 0; i < numSelectors; i++ {
		rec := 10 + i*11
		putCMapUint24(buf[rec:rec+3], uint32(0xE0100+i))
		binary.BigEndian.PutUint32(buf[rec+3:rec+7], uint32(defaultOff))
		binary.BigEndian.PutUint32(buf[rec+7:rec+11], uint32(nonDefaultOff))
	}
	binary.BigEndian.PutUint32(buf[defaultOff:defaultOff+4], uint32(numDefault))
	for i := 0; i < numDefault; i++ {
		off := defaultOff + 4 + i*4
		putCMapUint24(buf[off:off+3], uint32(0x4E00+i))
		buf[off+3] = 0
	}
	binary.BigEndian.PutUint32(buf[nonDefaultOff:nonDefaultOff+4], uint32(numNonDefault))
	for i := 0; i < numNonDefault; i++ {
		off := nonDefaultOff + 4 + i*5
		putCMapUint24(buf[off:off+3], uint32(0x6000+i))
		binary.BigEndian.PutUint16(buf[off+3:off+5], uint16(i+1))
	}

	cm, err := parseCMapSubtable(&mockStream{data: buf}, 0)
	if err != nil {
		t.Fatalf("parseCMapSubtable format 14 shared offsets failed: %v", err)
	}
	f14 := cm.(*CMapFormat14)
	if len(f14.VariationSelectors) != numSelectors {
		t.Fatalf("selector count = %d, want %d", len(f14.VariationSelectors), numSelectors)
	}
	if &f14.VariationSelectors[0].DefaultUVS[0] != &f14.VariationSelectors[numSelectors-1].DefaultUVS[0] {
		t.Fatal("expected shared DefaultUVS offsets to be memoized")
	}
	if &f14.VariationSelectors[0].NonDefaultUVS[0] != &f14.VariationSelectors[numSelectors-1].NonDefaultUVS[0] {
		t.Fatal("expected shared NonDefaultUVS offsets to be memoized")
	}

	// Verify budget rejection when distinct overlapping subtables exceed maxCMap14TotalEntries.
	remaining := 10
	if _, err := parseCMap14DefaultUVS(&mockStream{data: buf}, 0, uint32(totalLen), uint32(defaultOff), &remaining); err == nil {
		t.Fatal("expected parseCMap14DefaultUVS to reject when entry budget is exceeded")
	}
}

func TestParseBASEAndJstfOffsetSharingHardening(t *testing.T) {
	// 1. BASE table with 200 script records all sharing the same BaseScript offset
	//    and a shared Device table with 1000 delta values.
	numScripts := 200
	scriptListOff := 12 // from start of BASE (axis is at 8, scriptList rel=4 -> abs 12)
	scriptListSize := 2 + numScripts*6
	baseScriptOff := scriptListOff + scriptListSize
	baseValuesOff := baseScriptOff + 6
	coordOff := baseValuesOff + 4 + 2 // 1 coord offset
	deviceOff := coordOff + 6
	deltaCount := 1000
	deviceWords := (deltaCount*2 + 15) / 16
	totalBASE := deviceOff + 6 + deviceWords*2

	baseData := make([]byte, totalBASE)
	binary.BigEndian.PutUint16(baseData[0:2], 1)
	binary.BigEndian.PutUint16(baseData[4:6], 8) // HorizAxisOffset = 8
	binary.BigEndian.PutUint16(baseData[6:8], 8) // VertAxisOffset = 8 (shared!)
	binary.BigEndian.PutUint16(baseData[8:10], 0)
	binary.BigEndian.PutUint16(baseData[10:12], 4) // BaseScriptListOffset = 4 -> abs 12
	binary.BigEndian.PutUint16(baseData[scriptListOff:scriptListOff+2], uint16(numScripts))
	for i := 0; i < numScripts; i++ {
		rec := scriptListOff + 2 + i*6
		binary.BigEndian.PutUint32(baseData[rec:rec+4], stringToTag("latn"))
		binary.BigEndian.PutUint16(baseData[rec+4:rec+6], uint16(baseScriptOff-scriptListOff))
	}
	binary.BigEndian.PutUint16(baseData[baseScriptOff:baseScriptOff+2], uint16(baseValuesOff-baseScriptOff))
	binary.BigEndian.PutUint16(baseData[baseValuesOff:baseValuesOff+2], 0)
	binary.BigEndian.PutUint16(baseData[baseValuesOff+2:baseValuesOff+4], 1)
	binary.BigEndian.PutUint16(baseData[baseValuesOff+4:baseValuesOff+6], uint16(coordOff-baseValuesOff))
	binary.BigEndian.PutUint16(baseData[coordOff:coordOff+2], 3) // Format 3
	binary.BigEndian.PutUint16(baseData[coordOff+4:coordOff+6], uint16(deviceOff-coordOff))
	binary.BigEndian.PutUint16(baseData[deviceOff:deviceOff+2], 1)
	binary.BigEndian.PutUint16(baseData[deviceOff+2:deviceOff+4], uint16(deltaCount))
	binary.BigEndian.PutUint16(baseData[deviceOff+4:deviceOff+6], 1) // 2-bit deltas

	parsedBASE, err := ParseBASE(&mockStream{data: baseData})
	if err != nil {
		t.Fatalf("ParseBASE with shared offsets failed: %v", err)
	}
	if parsedBASE.HorizAxis != parsedBASE.VertAxis {
		t.Fatal("expected shared BASE axis offset to be memoized")
	}

	// Verify BASE budget exhaustion returns error.
	tinyState := &baseParseState{remainingEntries: 5}
	if _, err := parseBASEDevice(&mockStream{data: baseData}, int64(deviceOff), tinyState); err == nil {
		t.Fatal("expected BASE device parse to fail when budget is exceeded")
	}

	// 2. Jstf table with 100 scripts -> 100 langSys -> 100 priorities -> 8 shared modLists (each 500 lookups).
	//    Without memoization this would amplify to 100*100*100*8*500 = 4 billion entries!
	n := 100
	scriptOff := 6 + n*6
	langSysOff := scriptOff + 6 + n*6
	priorityOff := langSysOff + 2 + n*2
	modListOff := priorityOff + 20
	lookupCount := 500
	totalJstf := modListOff + 2 + lookupCount*2

	jstfData := make([]byte, totalJstf)
	binary.BigEndian.PutUint16(jstfData[0:2], 1)
	binary.BigEndian.PutUint16(jstfData[4:6], uint16(n))
	for i := 0; i < n; i++ {
		rec := 6 + i*6
		binary.BigEndian.PutUint32(jstfData[rec:rec+4], stringToTag("arab"))
		binary.BigEndian.PutUint16(jstfData[rec+4:rec+6], uint16(scriptOff))
	}
	binary.BigEndian.PutUint16(jstfData[scriptOff+4:scriptOff+6], uint16(n))
	for i := 0; i < n; i++ {
		rec := scriptOff + 6 + i*6
		binary.BigEndian.PutUint32(jstfData[rec:rec+4], stringToTag("DFLT"))
		binary.BigEndian.PutUint16(jstfData[rec+4:rec+6], uint16(langSysOff-scriptOff))
	}
	binary.BigEndian.PutUint16(jstfData[langSysOff:langSysOff+2], uint16(n))
	for i := 0; i < n; i++ {
		binary.BigEndian.PutUint16(jstfData[langSysOff+2+i*2:langSysOff+4+i*2], uint16(priorityOff-langSysOff))
	}
	relMod := uint16(modListOff - priorityOff)
	for _, slot := range []int{0, 1, 2, 3, 5, 6, 7, 8} {
		binary.BigEndian.PutUint16(jstfData[priorityOff+slot*2:priorityOff+slot*2+2], relMod)
	}
	binary.BigEndian.PutUint16(jstfData[modListOff:modListOff+2], uint16(lookupCount))

	parsedJstf, err := ParseJstf(&mockStream{data: jstfData})
	if err != nil {
		t.Fatalf("ParseJstf with shared offsets failed: %v", err)
	}
	if parsedJstf.JstfScripts[0].JstfScript != parsedJstf.JstfScripts[n-1].JstfScript {
		t.Fatal("expected shared JstfScript offsets to be memoized")
	}

	// Verify Jstf budget exhaustion returns error.
	tinyJstf := &jstfParseState{remainingEntries: 5}
	if _, err := parseJstfModList(&mockStream{data: jstfData}, int64(modListOff), tinyJstf); err == nil {
		t.Fatal("expected JstfModList parse to fail when budget is exceeded")
	}
}

func TestCompositePointMatchingUnsignedAndNegativeGuard(t *testing.T) {
	// Composite with 2 components:
	// - component 0: glyph 0 with XY offset (0, 0)
	// - component 1: glyph 0 with ARG_1_AND_2_ARE_WORDS and ARGS_ARE_XY_VALUES=0
	//   and arg1 = 0x8000 (32768 as uint16, previously -32768 as int16 -> slice panic!).
	g0 := simpleOnePointGlyphData(10, 20, nil)
	g1 := make([]byte, 10+8+8)
	binary.BigEndian.PutUint16(g1[0:2], 0xFFFF)
	// Comp 0
	binary.BigEndian.PutUint16(g1[10:12], MORE_COMPONENTS|ARG_1_AND_2_ARE_WORDS|ARGS_ARE_XY_VALUES)
	binary.BigEndian.PutUint16(g1[12:14], 0)
	// Comp 1: point matching with 0x8000, 0x8001
	binary.BigEndian.PutUint16(g1[18:20], ARG_1_AND_2_ARE_WORDS)
	binary.BigEndian.PutUint16(g1[20:22], 0)
	binary.BigEndian.PutUint16(g1[22:24], 0x8000)
	binary.BigEndian.PutUint16(g1[24:26], 0x8001)

	glyf, loca := buildGlyfAndLongLoca(g0, g1)
	font := buildMinimalSFNT(t, []sfntTestTable{
		{tag: "head", data: buildTestHead(1000, 1)},
		{tag: "maxp", data: buildTestMaxp(2)},
		{tag: "hhea", data: buildTestHhea(2)},
		{tag: "hmtx", data: buildTestHmtx([]HMetric{{AdvanceWidth: 500}, {AdvanceWidth: 500}})},
		{tag: "loca", data: loca},
		{tag: "glyf", data: glyf},
	})
	loader := NewLoader(core.NewSystem())
	face, err := loader.LoadFace(&mockStream{data: font})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	if _, err := face.LoadGlyph(1, api.LoadNoScale); err != nil {
		t.Fatalf("LoadGlyph on point-matching composite failed: %v", err)
	}
}

func TestSimpleGlyphRejectsNonMonotonicEndPts(t *testing.T) {
	// 2 contours with endPts = [5, 2] (non-monotonic).
	g0 := make([]byte, 32)
	binary.BigEndian.PutUint16(g0[0:2], 2)   // 2 contours
	binary.BigEndian.PutUint16(g0[10:12], 5) // endPts[0] = 5
	binary.BigEndian.PutUint16(g0[12:14], 2) // endPts[1] = 2 < 5!
	binary.BigEndian.PutUint16(g0[14:16], 0) // instrLen = 0

	glyf, loca := buildGlyfAndLongLoca(g0)
	font := buildMinimalSFNT(t, []sfntTestTable{
		{tag: "head", data: buildTestHead(1000, 1)},
		{tag: "maxp", data: buildTestMaxp(1)},
		{tag: "hhea", data: buildTestHhea(1)},
		{tag: "hmtx", data: buildTestHmtx([]HMetric{{AdvanceWidth: 500}})},
		{tag: "loca", data: loca},
		{tag: "glyf", data: glyf},
	})
	loader := NewLoader(core.NewSystem())
	face, err := loader.LoadFace(&mockStream{data: font})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	if _, err := face.LoadGlyph(0, api.LoadNoScale); err == nil {
		t.Fatal("expected simple glyph with non-monotonic endPtsOfContours to fail")
	}
}

func TestCompositeGlyphPointExplosionCap(t *testing.T) {
	// Simple glyph 0 with 1000 points (compact via repeat flags + same-X/same-Y bits).
	numPts := 1000
	g0 := make([]byte, 10+2+2+8)
	binary.BigEndian.PutUint16(g0[0:2], 1)                  // 1 contour
	binary.BigEndian.PutUint16(g0[10:12], uint16(numPts-1)) // endPts[0] = 999
	binary.BigEndian.PutUint16(g0[12:14], 0)                // instrLen = 0
	// Flags: 0x39 = on-curve | repeat | X-same | Y-same (zero coordinate bytes!)
	// 4 repeats of 250 = 4 * (1 + 249) = 1000 points!
	for i := 0; i < 4; i++ {
		g0[14+i*2] = 0x39
		g0[14+i*2+1] = 249
	}

	// Composite glyph 1 merges glyph 0 70 times -> 70,000 points > maxGlyphPoints (65535).
	compCount := 70
	g1 := make([]byte, 10+compCount*6)
	binary.BigEndian.PutUint16(g1[0:2], 0xFFFF)
	for i := 0; i < compCount; i++ {
		off := 10 + i*6
		flags := uint16(ARGS_ARE_XY_VALUES)
		if i+1 < compCount {
			flags |= MORE_COMPONENTS
		}
		binary.BigEndian.PutUint16(g1[off:off+2], flags)
		binary.BigEndian.PutUint16(g1[off+2:off+4], 0)
	}

	glyf, loca := buildGlyfAndLongLoca(g0, g1)
	font := buildMinimalSFNT(t, []sfntTestTable{
		{tag: "head", data: buildTestHead(1000, 1)},
		{tag: "maxp", data: buildTestMaxp(2)},
		{tag: "hhea", data: buildTestHhea(2)},
		{tag: "hmtx", data: buildTestHmtx([]HMetric{{AdvanceWidth: 500}, {AdvanceWidth: 500}})},
		{tag: "loca", data: loca},
		{tag: "glyf", data: glyf},
	})
	loader := NewLoader(core.NewSystem())
	face, err := loader.LoadFace(&mockStream{data: font})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	if _, err := face.LoadGlyph(1, api.LoadNoScale); err == nil {
		t.Fatal("expected composite glyph exceeding maxGlyphPoints (65535) to fail")
	}
}

func TestCompositeMetricsGlyphIndexDepthCap(t *testing.T) {
	// Chain of 80 composite glyphs (80 > maxCompositeGlyphDepth=64) each referencing the next with USE_MY_METRICS.
	n := maxCompositeGlyphDepth + 16
	glyphs := make([][]byte, n+1)
	hmetrics := make([]HMetric, n+1)
	for i := 0; i < n; i++ {
		g := make([]byte, 16)
		binary.BigEndian.PutUint16(g[0:2], 0xFFFF)
		binary.BigEndian.PutUint16(g[10:12], ARGS_ARE_XY_VALUES|USE_MY_METRICS)
		binary.BigEndian.PutUint16(g[12:14], uint16(i+1))
		glyphs[i] = g
		hmetrics[i] = HMetric{AdvanceWidth: uint16(100 + i)}
	}
	glyphs[n] = simpleOnePointGlyphData(10, 10, nil)
	hmetrics[n] = HMetric{AdvanceWidth: 999}

	glyf, loca := buildGlyfAndLongLoca(glyphs...)
	font := buildMinimalSFNT(t, []sfntTestTable{
		{tag: "head", data: buildTestHead(1000, 1)},
		{tag: "maxp", data: buildTestMaxp(uint16(n + 1))},
		{tag: "hhea", data: buildTestHhea(uint16(n + 1))},
		{tag: "hmtx", data: buildTestHmtx(hmetrics)},
		{tag: "loca", data: loca},
		{tag: "glyf", data: glyf},
	})
	loader := NewLoader(core.NewSystem())
	loaded, err := loader.LoadFace(&mockStream{data: font})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face := loaded.(*Face)
	var active activeGlyphSet
	var compCount int
	got, ok := face.compositeMetricsGlyphIndex(0, &active, 0, &compCount)
	if !ok {
		t.Fatal("expected chain to resolve at depth boundary")
	}
	if got == n {
		t.Fatalf("compositeMetricsGlyphIndex traversed full depth %d past maxCompositeGlyphDepth %d", n, maxCompositeGlyphDepth)
	}
}

func TestParseVDMX_RejectsOverlappingGroups(t *testing.T) {
	// 2 ratio entries pointing to staggered overlapping offsets (20 and 22) where the first group claims 10 records (64 bytes).
	buf := make([]byte, 128)
	binary.BigEndian.PutUint16(buf[0:2], 0) // version
	binary.BigEndian.PutUint16(buf[2:4], 2) // numRecs (NumVDMXGroups)
	binary.BigEndian.PutUint16(buf[4:6], 2) // numRatios
	// Ratio entries at 6..14 (2 * 4 = 8 bytes), offsets at 14..18 (2 * 2 = 4 bytes) -> groupDataMinOffset = 18.
	binary.BigEndian.PutUint16(buf[14:16], 20)
	binary.BigEndian.PutUint16(buf[16:18], 22)
	binary.BigEndian.PutUint16(buf[20:22], 10) // 10 records -> ends at 20+4+60 = 84 > 22
	binary.BigEndian.PutUint16(buf[22:24], 10)

	if _, err := parseVDMX(&mockStream{data: buf}); err == nil {
		t.Fatal("expected parseVDMX to reject overlapping VDMX groups")
	}
}

func TestParseCMap_MemoizesAliasedSubtables(t *testing.T) {
	f4 := makeCMapFormat4Range('A', 'Z', -int16('A')+1)
	const numRecords = 2000
	subOff := uint32(4 + numRecords*8)
	buf := make([]byte, int(subOff)+len(f4))
	binary.BigEndian.PutUint16(buf[2:4], numRecords)
	for i := 0; i < numRecords; i++ {
		off := 4 + i*8
		binary.BigEndian.PutUint16(buf[off:off+2], 3)
		binary.BigEndian.PutUint16(buf[off+2:off+4], 1)
		binary.BigEndian.PutUint32(buf[off+4:off+8], subOff)
	}
	copy(buf[subOff:], f4)

	cm, err := parseCMap(&mockStream{data: buf})
	if err != nil {
		t.Fatalf("parseCMap with aliased offsets failed: %v", err)
	}
	if gid := cm.Lookup('A'); gid != 1 {
		t.Fatalf("Lookup('A') = %d, want 1", gid)
	}
}

func TestGlyphCache_ByteBudgetEvictionAndNonComparableIdentity(t *testing.T) {
	c := NewGlyphCache(256)
	c.maxBytes = 4096
	for i := 0; i < 10; i++ {
		entry := &cachedGlyphEntry{
			bitmap: &core.Bitmap{Width: 32, Rows: 32, Pitch: 32, Buffer: make([]byte, 1024)},
		}
		c.put(glyphCacheKey{glyphIndex: i}, entry)
	}
	if c.currentBytes > c.maxBytes {
		t.Fatalf("GlyphCache currentBytes = %d exceeds maxBytes = %d", c.currentBytes, c.maxBytes)
	}

	// Struct holding non-comparable dynamic value in an interface field must not panic sameCacheIdentity.
	type holder struct{ v any }
	if sameCacheIdentity(holder{v: []int{1}}, holder{v: []int{1}}) {
		t.Fatal("expected non-comparable dynamic interface holder to return false")
	}
}

func TestSetPixelSizes_RejectsOneShift25Overflow(t *testing.T) {
	data := buildAdversarialTTF(nil)
	loader := NewLoader(core.NewSystem())
	face, err := loader.LoadFace(&mockStream{data: data})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	if err := face.SetPixelSizes(1<<25, 1<<25); err == nil {
		t.Fatal("expected SetPixelSizes(1<<25, 1<<25) to fail")
	}
}

func TestFace_GlyphProgramCannotMutateFpgmFunctions(t *testing.T) {
	// Glyph program attempting PUSHB 99, FDEF, ENDF must fail in pedantic mode and never mutate face.funcs.
	data := buildAdversarialTTF([]byte{0xB0, 99, 0x2C, 0x2D})
	loader := NewLoader(core.NewSystem())
	loaded, err := loader.LoadFace(&mockStream{data: data})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face := loaded.(*Face)
	if err := face.SetPixelSizes(16, 16); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}
	if _, err := face.LoadGlyph(1, api.LoadPedantic); err == nil {
		t.Fatal("expected LoadPedantic to reject FDEF inside glyph program")
	}
	if _, exists := face.funcs[99]; exists {
		t.Fatal("glyph program mutated persistent face.funcs table")
	}
}

func TestCountCompositeGlyphComponentsBytes_EnforcesLimit(t *testing.T) {
	// 5 chained composite component records (each 6 bytes with MORE_COMPONENTS except last).
	var buf []byte
	for i := 0; i < 5; i++ {
		flags := uint16(0)
		if i < 4 {
			flags = MORE_COMPONENTS
		}
		buf = binary.BigEndian.AppendUint16(buf, flags)
		buf = binary.BigEndian.AppendUint16(buf, uint16(i+1))
		buf = append(buf, 0, 0) // byte args
	}
	if n, err := countCompositeGlyphComponentsBytes(buf, 0, 5); err != nil || n != 5 {
		t.Fatalf("countCompositeGlyphComponentsBytes(max=5) = (%d, %v), want (5, nil)", n, err)
	}
	if _, err := countCompositeGlyphComponentsBytes(buf, 0, 3); err == nil {
		t.Fatal("expected countCompositeGlyphComponentsBytes(max=3) to reject 5 components")
	}
}

type countingNonBytesStream struct {
	data      []byte
	readCalls int
	readBytes int64
}

func (s *countingNonBytesStream) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off >= int64(len(s.data)) {
		return 0, io.EOF
	}
	n := copy(p, s.data[off:])
	s.readCalls++
	s.readBytes += int64(n)
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (s *countingNonBytesStream) Size() int64 {
	return int64(len(s.data))
}

func TestParseCMap_H6BudgetFormatPeekAndStreamCap(t *testing.T) {
	t.Run("rejects_oversized_and_nil_stream", func(t *testing.T) {
		if _, err := parseCMap(nil); err == nil {
			t.Fatal("expected parseCMap(nil) to fail")
		}
		if _, err := parseCMap(&fakeLargeStream{size: maxSFNTTableStreamBytes + 4}); err == nil {
			t.Fatal("expected parseCMap to reject stream exceeding maxSFNTTableStreamBytes")
		}
	})

	t.Run("format14_and_format2_candidates_peek_before_parsing", func(t *testing.T) {
		// Record 0: Windows Unicode Full (3, 10) -> valid small Format 12 (score 100)
		// Record 1: Unicode UVS (0, 5) -> points to a huge/malformed Format 12 subtable (NOT format 14)
		// Record 2: Windows ShiftJIS (3, 2) -> format 2 candidate pointing to a Format 12 subtable (NOT format 2)
		f12Valid := make([]byte, 16+12)
		binary.BigEndian.PutUint16(f12Valid[0:2], 12)
		binary.BigEndian.PutUint32(f12Valid[4:8], uint32(len(f12Valid)))
		binary.BigEndian.PutUint32(f12Valid[12:16], 1)
		binary.BigEndian.PutUint32(f12Valid[16:20], 'A')
		binary.BigEndian.PutUint32(f12Valid[20:24], 'A')
		binary.BigEndian.PutUint32(f12Valid[24:28], 1)

		// Decoy Format 12 claiming 1M groups (would exceed parse budget if parsed!)
		decoyF12 := make([]byte, 16)
		binary.BigEndian.PutUint16(decoyF12[0:2], 12)
		binary.BigEndian.PutUint32(decoyF12[4:8], 16+1_000_000*12)
		binary.BigEndian.PutUint32(decoyF12[12:16], 1_000_000)

		headerLen := 4 + 3*8
		off0 := headerLen
		off1 := off0 + len(f12Valid)
		buf := make([]byte, off1+len(decoyF12))
		binary.BigEndian.PutUint16(buf[2:4], 3)
		// Record 0: (3, 10)
		binary.BigEndian.PutUint16(buf[4:6], 3)
		binary.BigEndian.PutUint16(buf[6:8], 10)
		binary.BigEndian.PutUint32(buf[8:12], uint32(off0))
		// Record 1: (0, 5) -> points to decoyF12 (not format 14)
		binary.BigEndian.PutUint16(buf[12:14], 0)
		binary.BigEndian.PutUint16(buf[14:16], 5)
		binary.BigEndian.PutUint32(buf[16:20], uint32(off1))
		// Record 2: (3, 2) -> points to decoyF12 (not format 2)
		binary.BigEndian.PutUint16(buf[20:22], 3)
		binary.BigEndian.PutUint16(buf[22:24], 2)
		binary.BigEndian.PutUint32(buf[24:28], uint32(off1))
		copy(buf[off0:], f12Valid)
		copy(buf[off1:], decoyF12)

		cm, err := parseCMap(&mockStream{data: buf})
		if err != nil {
			t.Fatalf("parseCMap failed: %v", err)
		}
		if got := cm.Lookup('A'); got != 1 {
			t.Fatalf("Lookup('A') = %d, want 1", got)
		}
	})

	t.Run("cumulative_parse_budget_shared_across_subtables", func(t *testing.T) {
		// Create 4 distinct overlapping Format 10 subtables with increasing scores
		// (MacRoman -> WinSym -> WinBMP -> WinFull), each claiming 600,000 entries -> 2.4M > maxCMapTotalEntries (2M).
		const (
			numSubtables = 4
			entriesEach  = 600_000
		)
		subLen := 20 + entriesEach*2
		// Overlap the 4 subtable headers sequentially at 20-byte spacing sharing one trailing glyphIdArray.
		headerLen := 4 + numSubtables*8
		firstSubOff := headerLen
		buf := make([]byte, firstSubOff+numSubtables*20+entriesEach*2)
		binary.BigEndian.PutUint16(buf[2:4], numSubtables)
		platEnc := [][2]uint16{{1, 0}, {3, 0}, {3, 1}, {3, 10}}
		for i := 0; i < numSubtables; i++ {
			recOff := 4 + i*8
			subOff := firstSubOff + i*20
			binary.BigEndian.PutUint16(buf[recOff:recOff+2], platEnc[i][0])
			binary.BigEndian.PutUint16(buf[recOff+2:recOff+4], platEnc[i][1])
			binary.BigEndian.PutUint32(buf[recOff+4:recOff+8], uint32(subOff))

			binary.BigEndian.PutUint16(buf[subOff:subOff+2], 10)
			binary.BigEndian.PutUint32(buf[subOff+4:subOff+8], uint32(subLen))
			binary.BigEndian.PutUint32(buf[subOff+12:subOff+16], 0)
			binary.BigEndian.PutUint32(buf[subOff+16:subOff+20], entriesEach)
		}
		if _, err := parseCMap(&mockStream{data: buf}); err == nil {
			t.Fatal("expected parseCMap to reject cumulative entries exceeding maxCMapTotalEntries")
		}
	})
}

func TestAutofit_H7DeduplicatesGlyphLoadsByGID(t *testing.T) {
	// Map all ASCII Latin blue-zone characters ('A'..'z', '0') to the SAME glyph ID (GID 1)
	// on a non-bytesStream so we can count exact stream reads during ensureLatinBluesLocked.
	g0 := simpleOnePointGlyphData(0, 0, nil)
	g1 := make([]byte, 10+2+2+3+6) // simple triangle glyph
	binary.BigEndian.PutUint16(g1[0:2], 1)
	binary.BigEndian.PutUint16(g1[6:8], 500)
	binary.BigEndian.PutUint16(g1[8:10], 700)
	binary.BigEndian.PutUint16(g1[10:12], 2)
	binary.BigEndian.PutUint16(g1[12:14], 0)
	g1[14], g1[15], g1[16] = 0x37, 0x25, 0x17
	g1[17], g1[18], g1[19] = 50, 0, 200
	g1[20], g1[21], g1[22] = 0, 200, 200

	glyf, loca := buildGlyfAndLongLoca(g0, g1)
	// Format 4 mapping all of 0x0020..0x007E to GID 1 via idRangeOffset=0 isn't constant,
	// so use Format 13 (many-to-one range) mapping '0'..'z' -> GID 1.
	f13 := make([]byte, 16+12)
	binary.BigEndian.PutUint16(f13[0:2], 13)
	binary.BigEndian.PutUint32(f13[4:8], uint32(len(f13)))
	binary.BigEndian.PutUint32(f13[12:16], 1)
	binary.BigEndian.PutUint32(f13[16:20], '0')
	binary.BigEndian.PutUint32(f13[20:24], 'z')
	binary.BigEndian.PutUint32(f13[24:28], 1)
	cmapData := make([]byte, 12+len(f13))
	binary.BigEndian.PutUint16(cmapData[2:4], 1)
	binary.BigEndian.PutUint16(cmapData[4:6], 0)
	binary.BigEndian.PutUint16(cmapData[6:8], 6)
	binary.BigEndian.PutUint32(cmapData[8:12], 12)
	copy(cmapData[12:], f13)

	font := buildMinimalSFNT(t, []sfntTestTable{
		{tag: "head", data: buildTestHead(1000, 1)},
		{tag: "maxp", data: buildTestMaxp(2)},
		{tag: "hhea", data: buildTestHhea(2)},
		{tag: "hmtx", data: buildTestHmtx([]HMetric{{AdvanceWidth: 500}, {AdvanceWidth: 500}})},
		{tag: "cmap", data: cmapData},
		{tag: "loca", data: loca},
		{tag: "glyf", data: glyf},
	})

	stream := &countingNonBytesStream{data: font}
	loaded, err := NewLoader(core.NewSystem()).LoadFace(stream)
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face := loaded.(*Face)

	stream.readCalls = 0
	stream.readBytes = 0
	blues := face.ensureLatinBluesLocked()
	if len(blues) == 0 {
		t.Fatal("expected non-empty Latin blues")
	}
	// Without caching, 46 characters across 6 blue specs + stdHW would call loadGlyphInternal 47 times (~140+ stream reads).
	// With gid deduplication, GID 1 is loaded ONCE (~3 reads: loca + header + glyph body).
	if stream.readCalls > 10 {
		t.Fatalf("expected deduplicated single glyph load (<=10 stream reads), got %d reads", stream.readCalls)
	}
}

func TestGlyphLoad_H8SingleGlyphCapScratchCapAndStreamingCompositeMetrics(t *testing.T) {
	t.Run("compositeMetricsGlyphIndex_does_not_read_entire_large_glyph_body", func(t *testing.T) {
		// Create a composite glyph (GID 0) with USE_MY_METRICS pointing to GID 1,
		// padded with 1 MiB of trailing data (e.g., instructions/junk) on a non-bytesStream.
		// compositeMetricsGlyphIndex must stream only the small component header, not allocate/read 1 MiB!
		const junkSize = 1 << 20
		g0 := make([]byte, 16+junkSize)
		binary.BigEndian.PutUint16(g0[0:2], 0xFFFF)
		binary.BigEndian.PutUint16(g0[10:12], ARGS_ARE_XY_VALUES|USE_MY_METRICS)
		binary.BigEndian.PutUint16(g0[12:14], 1)
		g1 := simpleOnePointGlyphData(10, 10, nil)

		glyf, loca := buildGlyfAndLongLoca(g0, g1)
		font := buildMinimalSFNT(t, []sfntTestTable{
			{tag: "head", data: buildTestHead(1000, 1)},
			{tag: "maxp", data: buildTestMaxp(2)},
			{tag: "hhea", data: buildTestHhea(2)},
			{tag: "hmtx", data: buildTestHmtx([]HMetric{{AdvanceWidth: 500}, {AdvanceWidth: 777}})},
			{tag: "loca", data: loca},
			{tag: "glyf", data: glyf},
		})
		stream := &countingNonBytesStream{data: font}
		loaded, err := NewLoader(core.NewSystem()).LoadFace(stream)
		if err != nil {
			t.Fatalf("LoadFace failed: %v", err)
		}
		face := loaded.(*Face)
		stream.readBytes = 0
		var active activeGlyphSet
		var compCount int
		got, ok := face.compositeMetricsGlyphIndex(0, &active, 0, &compCount)
		if !ok || got != 1 {
			t.Fatalf("compositeMetricsGlyphIndex(0) = (%d, %v), want (1, true)", got, ok)
		}
		if stream.readBytes > 1024 {
			t.Fatalf("compositeMetricsGlyphIndex read %d bytes, expected incremental header reads (<=1024)", stream.readBytes)
		}
	})

	t.Run("overlapping_large_composites_capped_by_scratch_budget", func(t *testing.T) {
		// 20 nested composites on a non-bytesStream sharing the same 1 MiB padded glyf region
		// (via overlapping non-monotonic loca entries). Total stacked bytes would be 20 MiB > 16 MiB cap.
		const (
			depth    = 20
			padBytes = 1 << 20
		)
		// Place each 16-byte composite header at offset i*16, and make each loca[i] span [i*16, depth*16+padBytes)
		// Note: readLocaRange enforces loca[i+1] >= loca[i], so test with disjoint 1 MiB glyphs
		// chained 20 deep: total glyf is ~20 MiB, each single glyph is ~1 MiB (< 8 MiB),
		// cumulative scratch across recursion depth 20 exceeds 16 MiB.
		glyphs := make([][]byte, depth+1)
		hmetrics := make([]HMetric, depth+1)
		for i := 0; i < depth; i++ {
			g := make([]byte, 16+padBytes)
			binary.BigEndian.PutUint16(g[0:2], 0xFFFF)
			binary.BigEndian.PutUint16(g[10:12], ARGS_ARE_XY_VALUES)
			binary.BigEndian.PutUint16(g[12:14], uint16(i+1))
			glyphs[i] = g
			hmetrics[i] = HMetric{AdvanceWidth: 500}
		}
		glyphs[depth] = simpleOnePointGlyphData(10, 10, nil)
		hmetrics[depth] = HMetric{AdvanceWidth: 500}

		glyf, loca := buildGlyfAndLongLoca(glyphs...)
		font := buildMinimalSFNT(t, []sfntTestTable{
			{tag: "head", data: buildTestHead(1000, 1)},
			{tag: "maxp", data: buildTestMaxp(uint16(depth + 1))},
			{tag: "hhea", data: buildTestHhea(uint16(depth + 1))},
			{tag: "hmtx", data: buildTestHmtx(hmetrics)},
			{tag: "loca", data: loca},
			{tag: "glyf", data: glyf},
		})
		stream := &countingNonBytesStream{data: font}
		loaded, err := NewLoader(core.NewSystem()).LoadFace(stream)
		if err != nil {
			t.Fatalf("LoadFace failed: %v", err)
		}
		if _, err := loaded.LoadGlyph(0, api.LoadNoScale); err == nil {
			t.Fatal("expected deeply chained large composite glyphs to exceed maxCompositeScratchBytes")
		}
	})

	t.Run("readLocaRange_enforces_maxSingleGlyphBytes", func(t *testing.T) {
		// Fake glyf table of 10 MiB with glyph 0 spanning 9 MiB (> maxSingleGlyphBytes = 8 MiB).
		loca := make([]byte, 8)
		binary.BigEndian.PutUint32(loca[0:4], 0)
		binary.BigEndian.PutUint32(loca[4:8], uint32(maxSingleGlyphBytes+4))
		face := &Face{
			stream: &fakeLargeStream{size: 16 << 20},
			head:   HeadTable{IndexToLocFormat: 1},
			maxp:   MaxpTable{NumGlyphs: 1},
			tables: map[uint32]Table{
				tagLoca: {Tag: tagLoca, Offset: 0, Length: 8},
				tagGlyf: {Tag: tagGlyf, Offset: 8, Length: uint32(maxSingleGlyphBytes + 16)},
			},
		}
		// Provide real loca bytes via a tiny stream wrapper
		locaStream := &prefixLargeStream{prefix: loca, size: 16 << 20}
		face.stream = locaStream
		if _, _, err := face.readLocaRange(0); err == nil {
			t.Fatal("expected readLocaRange to reject glyph exceeding maxSingleGlyphBytes")
		}
	})
}

type prefixLargeStream struct {
	prefix []byte
	size   int64
}

func (s *prefixLargeStream) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off >= s.size {
		return 0, io.EOF
	}
	n := len(p)
	if int64(n) > s.size-off {
		n = int(s.size - off)
	}
	for i := 0; i < n; i++ {
		idx := off + int64(i)
		if idx < int64(len(s.prefix)) {
			p[i] = s.prefix[idx]
		} else {
			p[i] = 0
		}
	}
	return n, nil
}

func (s *prefixLargeStream) Size() int64 {
	return s.size
}

func TestParseCvt_H9EntryCap(t *testing.T) {
	// maxCVTEntries + 1 entries must be rejected.
	if _, err := parseCvt(&fakeLargeStream{size: (maxCVTEntries + 1) * 2}); err == nil {
		t.Fatal("expected parseCvt to reject table exceeding maxCVTEntries")
	}
	if _, err := parseCvt(nil); err == nil {
		t.Fatal("expected parseCvt(nil) to fail")
	}
}

type failIfCalledDecoder struct {
	called bool
}

func (d *failIfCalledDecoder) Decode(data []byte) (*api.Image, error) {
	d.called = true
	return &api.Image{Width: 1, Height: 1, Pixels: []byte{1, 2, 3, 4}}, nil
}

func TestPNGPreDecodeBombValidation_M2(t *testing.T) {
	makePNGHeader := func(w, h uint32) []byte {
		b := make([]byte, 29)
		copy(b[0:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
		binary.BigEndian.PutUint32(b[8:12], 13)
		copy(b[12:16], "IHDR")
		binary.BigEndian.PutUint32(b[16:20], w)
		binary.BigEndian.PutUint32(b[20:24], h)
		return b
	}

	cases := []struct {
		name    string
		payload []byte
		wantOK  bool
	}{
		{"valid_small_png", makePNGHeader(128, 128), true},
		{"zero_width_png", makePNGHeader(0, 64), false},
		{"zero_height_png", makePNGHeader(64, 0), false},
		{"width_exceeds_dim_cap", makePNGHeader(maxDecodedImageDim+1, 1), false},
		{"height_exceeds_dim_cap", makePNGHeader(1, maxDecodedImageDim+1), false},
		{"pixel_bytes_exceed_cap", makePNGHeader(5000, 5000), false}, // 5000*5000*4 = 100MB > 64MB
		{"truncated_png_header", []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0}, false},
		{"non_ihdr_first_chunk", func() []byte {
			b := makePNGHeader(32, 32)
			copy(b[12:16], "XXXX")
			return b
		}(), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isSafeEncodedImagePayload(tc.payload); got != tc.wantOK {
				t.Fatalf("isSafeEncodedImagePayload(%s) = %v, want %v", tc.name, got, tc.wantOK)
			}
		})
	}

	// End-to-end sbix test: PNG bomb must be rejected BEFORE ImageDecoder.Decode is called.
	bombPNG := makePNGHeader(5000, 5000)
	sbixData := sbixWithStrikes([]sbixStrikeFixture{{ppem: 24, payload: bombPNG}})
	fontBytes := buildMinimalTTFWithSquareGlyph(t, 1000, 50, 0, 500, 600, 600)
	dec := &failIfCalledDecoder{}
	sys := core.NewSystemWithServices(nil, nil, nil)
	sys.SetImageDecoder(dec)
	loaded, err := NewLoader(sys).LoadFace(core.NewMemoryStream(fontBytes))
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face := loaded.(*Face)
	sbix, err := parseSbix(&mockStream{data: sbixData})
	if err != nil {
		t.Fatalf("parseSbix failed: %v", err)
	}
	face.sbix = &sbix
	_ = face.SetPixelSizes(24, 24)
	slot, err := face.LoadGlyph(0, api.LoadDefault)
	if err != nil {
		t.Fatalf("LoadGlyph failed: %v", err)
	}
	if dec.called {
		t.Fatal("ImageDecoder.Decode was called for an unsafe PNG bomb payload")
	}
	if slot.GetImage() != nil {
		t.Fatal("expected nil decoded image for rejected PNG bomb")
	}
}

type stubRasterizer struct {
	fill byte
}

func (r *stubRasterizer) Render(outline api.Outline, bitmap api.Bitmap) error {
	buf := bitmap.GetBuffer()
	for i := range buf {
		buf[i] = r.fill
	}
	return nil
}

func (r *stubRasterizer) SetLCDFilter(int) {}

type toctouTestSystem struct {
	api.FreetypeSystem
	snapRast api.Rasterizer
	liveRast api.Rasterizer
	rGen     uint64
}

func (s *toctouTestSystem) RendererState() (api.GlyphRenderer, api.Rasterizer, uint64) {
	return nil, s.snapRast, s.rGen
}

func (s *toctouTestSystem) ImageDecoderState() (api.ImageDecoder, uint64) {
	return nil, 1
}

func (s *toctouTestSystem) Rasterizer() api.Rasterizer {
	return s.liveRast
}

func TestGlyphCache_M3UsesSnapshottedRasterizerNotLiveRead(t *testing.T) {
	fontBytes := buildMinimalTTFWithSquareGlyph(t, 1000, 50, 0, 500, 600, 600)
	baseSys := core.NewSystem()
	sys := &toctouTestSystem{
		FreetypeSystem: baseSys,
		snapRast:       &stubRasterizer{fill: 0xAA},
		liveRast:       &stubRasterizer{fill: 0x55},
		rGen:           1,
	}
	loaded, err := NewLoader(sys).LoadFace(core.NewMemoryStream(fontBytes))
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face := loaded.(*Face)
	_ = face.SetPixelSizes(16, 16)

	slot, err := face.LoadGlyph(1, api.LoadNoHinting|api.LoadRender)
	if err != nil {
		t.Fatalf("LoadGlyph failed: %v", err)
	}
	bmp := slot.GetBitmap()
	if bmp == nil || len(bmp.GetBuffer()) == 0 {
		t.Fatal("expected rendered bitmap")
	}
	if bmp.GetBuffer()[0] != 0xAA {
		t.Fatalf("expected snapshotted rasterizer fill 0xAA, got 0x%02X (TOCTOU live Rasterizer() was used)", bmp.GetBuffer()[0])
	}
}

func TestLSFNT_GetGlyphSlotIsolationNilGuardsAndHdmxCaps(t *testing.T) {
	t.Run("GetGlyphSlot_does_not_alias_returned_LoadGlyph_slot", func(t *testing.T) {
		data := buildAdversarialTTF(nil)
		face, err := NewLoader(core.NewSystem()).LoadFace(&mockStream{data: data})
		if err != nil {
			t.Fatalf("LoadFace failed: %v", err)
		}
		slot, err := face.LoadGlyph(1, api.LoadNoHinting)
		if err != nil {
			t.Fatalf("LoadGlyph failed: %v", err)
		}
		origX := slot.GetOutline().GetPoints()[0].X
		// Mutate the slot returned by LoadGlyph.
		slot.GetOutline().GetPoints()[0].X = origX ^ 0x123456

		got := face.GetGlyphSlot()
		if got == nil || got.GetOutline() == nil {
			t.Fatal("GetGlyphSlot returned nil outline")
		}
		if got.GetOutline().GetPoints()[0].X != origX {
			t.Fatalf("GetGlyphSlot aliased mutated LoadGlyph slot: got %d, want %d", got.GetOutline().GetPoints()[0].X, origX)
		}
		// Mutate the slot returned by GetGlyphSlot and ensure a second GetGlyphSlot call is still unaffected.
		got.GetOutline().GetPoints()[0].X = -999999
		got2 := face.GetGlyphSlot()
		if got2.GetOutline().GetPoints()[0].X != origX {
			t.Fatalf("second GetGlyphSlot call was mutated by first caller: got %d, want %d", got2.GetOutline().GetPoints()[0].X, origX)
		}
	})

	t.Run("nil_stream_guards", func(t *testing.T) {
		ldr := NewLoader(core.NewSystem())
		if ldr.Handles(nil) {
			t.Fatal("Handles(nil) should return false")
		}
		if _, err := NumFaces(nil); err == nil {
			t.Fatal("NumFaces(nil) should return error")
		}
		if _, err := sfntDirectoryOffset(nil, 0); err == nil {
			t.Fatal("sfntDirectoryOffset(nil, 0) should return error")
		}
		if _, err := LoadFaceIndex(core.NewSystem(), nil, 0); err == nil {
			t.Fatal("LoadFaceIndex(nil) should return error")
		}
		if _, err := ParseBASE(nil); err == nil {
			t.Fatal("ParseBASE(nil) should return error")
		}
		if _, err := ParseJstf(nil); err == nil {
			t.Fatal("ParseJstf(nil) should return error")
		}
		if _, err := parseHdmx(nil, 1); err == nil {
			t.Fatal("parseHdmx(nil) should return error")
		}
	})

	t.Run("parseHdmx_caps", func(t *testing.T) {
		if _, err := parseHdmx(&fakeLargeStream{size: maxSFNTTableStreamBytes + 8}, 1); err == nil {
			t.Fatal("expected parseHdmx to reject stream exceeding maxSFNTTableStreamBytes")
		}
		// 1000 records * 40000 bytes each = 40 MiB > maxHdmxTotalBytes (32 MiB)
		hdr := make([]byte, 8)
		binary.BigEndian.PutUint16(hdr[0:2], 0)
		binary.BigEndian.PutUint16(hdr[2:4], 1000)
		binary.BigEndian.PutUint32(hdr[4:8], 40000)
		if _, err := parseHdmx(&prefixLargeStream{prefix: hdr, size: 64 << 20}, 39998); err == nil {
			t.Fatal("expected parseHdmx to reject records exceeding maxHdmxTotalBytes")
		}
	})
}

func buildSimpleGvarTable(axisCount int, glyphData [][]byte) []byte {
	hdrSize := 20 + (len(glyphData)+1)*4
	buf := new(bytes.Buffer)
	binary.Write(buf, binary.BigEndian, uint16(1))              // major
	binary.Write(buf, binary.BigEndian, uint16(0))              // minor
	binary.Write(buf, binary.BigEndian, uint16(axisCount))      // axisCount
	binary.Write(buf, binary.BigEndian, uint16(0))              // sharedTupleCount
	binary.Write(buf, binary.BigEndian, uint32(0))              // sharedTuplesOffset
	binary.Write(buf, binary.BigEndian, uint16(len(glyphData))) // glyphCount
	binary.Write(buf, binary.BigEndian, uint16(1))              // flags = uint32 offsets
	binary.Write(buf, binary.BigEndian, uint32(hdrSize))        // glyphDataArrayOffset

	var off uint32
	for _, gd := range glyphData {
		binary.Write(buf, binary.BigEndian, off)
		off += uint32(len(gd))
	}
	binary.Write(buf, binary.BigEndian, off)
	for _, gd := range glyphData {
		buf.Write(gd)
	}
	return buf.Bytes()
}

func buildTestFvarAxes(axisCount int) []byte {
	buf := new(bytes.Buffer)
	binary.Write(buf, binary.BigEndian, uint16(1))         // major
	binary.Write(buf, binary.BigEndian, uint16(0))         // minor
	binary.Write(buf, binary.BigEndian, uint16(16))        // axesArrayOffset
	binary.Write(buf, binary.BigEndian, uint16(2))         // reserved
	binary.Write(buf, binary.BigEndian, uint16(axisCount)) // axisCount
	binary.Write(buf, binary.BigEndian, uint16(20))        // axisSize
	binary.Write(buf, binary.BigEndian, uint16(0))         // instanceCount
	binary.Write(buf, binary.BigEndian, uint16(4+axisCount*4))
	for i := 0; i < axisCount; i++ {
		binary.Write(buf, binary.BigEndian, uint32(0x77676874+i)) // 'wght'+i
		binary.Write(buf, binary.BigEndian, int32(100<<16))
		binary.Write(buf, binary.BigEndian, int32(400<<16))
		binary.Write(buf, binary.BigEndian, int32(900<<16))
		binary.Write(buf, binary.BigEndian, uint16(0))
		binary.Write(buf, binary.BigEndian, uint16(256+i))
	}
	return buf.Bytes()
}

func TestSFNT_C3_GvarAxisMismatchAndCompositeSharedBudget(t *testing.T) {
	t.Run("gvar_axis_count_mismatch_ignored", func(t *testing.T) {
		g0 := simpleOnePointGlyphData(10, 10, nil)
		glyf, loca := buildGlyfAndLongLoca(g0)
		font := buildMinimalSFNT(t, []sfntTestTable{
			{tag: "head", data: buildTestHead(1000, 1)},
			{tag: "maxp", data: buildTestMaxp(1)},
			{tag: "hhea", data: buildTestHhea(1)},
			{tag: "hmtx", data: buildTestHmtx([]HMetric{{AdvanceWidth: 500}})},
			{tag: "loca", data: loca},
			{tag: "glyf", data: glyf},
			{tag: "fvar", data: buildTestFvarAxes(1)},
			{tag: "gvar", data: buildSimpleGvarTable(2, [][]byte{{}})}, // 2 axes != 1 axis in fvar
		})
		loaded, err := NewLoader(core.NewSystem()).LoadFace(&mockStream{data: font})
		if err != nil {
			t.Fatalf("LoadFace failed: %v", err)
		}
		face := loaded.(*Face)
		if face.varEngine == nil {
			t.Fatal("expected varEngine from valid fvar")
		}
		if face.varEngine.Gvar != nil {
			t.Fatal("expected mismatched gvar.AxisCount != len(fvar.Axes) to be ignored")
		}
	})

	t.Run("composite_glyph_shares_gvar_budget_across_components", func(t *testing.T) {
		// Simple glyph 0: 500 points (compact repeat flags, 0 delta bytes in glyf).
		const numPts = 500
		g0 := make([]byte, 10+2+2+4)
		binary.BigEndian.PutUint16(g0[0:2], 1)
		binary.BigEndian.PutUint16(g0[10:12], uint16(numPts-1))
		binary.BigEndian.PutUint16(g0[12:14], 0)
		g0[14], g0[15] = 0x39, 249
		g0[16], g0[17] = 0x39, 249

		// Composite glyph 1: 100 components all referencing glyph 0 (50,000 pts <= 65535).
		const compCount = 100
		g1 := make([]byte, 10+compCount*6)
		binary.BigEndian.PutUint16(g1[0:2], 0xFFFF)
		for i := 0; i < compCount; i++ {
			off := 10 + i*6
			flags := uint16(ARGS_ARE_XY_VALUES)
			if i+1 < compCount {
				flags |= MORE_COMPONENTS
			}
			binary.BigEndian.PutUint16(g1[off:off+2], flags)
			binary.BigEndian.PutUint16(g1[off+2:off+4], 0)
		}

		// gvar glyph 0: 400 active tuples on 504 points (500 + 4 phantoms) -> ~201,600 ops per component.
		// Individually << 16,000,000, but 100 components -> ~20,160,000 > 16,000,000!
		const numTuples = 400
		zeroRunBytes := (numPts + 4 + 63) / 64 // 8 bytes per axis
		tuplePayload := bytes.Repeat([]byte{0xBF}, zeroRunBytes*2)
		gvar0 := new(bytes.Buffer)
		binary.Write(gvar0, binary.BigEndian, uint16(numTuples))
		binary.Write(gvar0, binary.BigEndian, uint16(4+numTuples*6))
		for i := 0; i < numTuples; i++ {
			binary.Write(gvar0, binary.BigEndian, uint16(len(tuplePayload)))
			binary.Write(gvar0, binary.BigEndian, uint16(0x8000)) // embedded peak
			binary.Write(gvar0, binary.BigEndian, int16(16384))   // peak = 1.0
		}
		for i := 0; i < numTuples; i++ {
			gvar0.Write(tuplePayload)
		}

		glyf, loca := buildGlyfAndLongLoca(g0, g1)
		font := buildMinimalSFNT(t, []sfntTestTable{
			{tag: "head", data: buildTestHead(1000, 1)},
			{tag: "maxp", data: buildTestMaxp(2)},
			{tag: "hhea", data: buildTestHhea(2)},
			{tag: "hmtx", data: buildTestHmtx([]HMetric{{AdvanceWidth: 500}, {AdvanceWidth: 500}})},
			{tag: "loca", data: loca},
			{tag: "glyf", data: glyf},
			{tag: "fvar", data: buildTestFvarAxes(1)},
			{tag: "gvar", data: buildSimpleGvarTable(1, [][]byte{gvar0.Bytes(), {}})},
		})
		loaded, err := NewLoader(core.NewSystem()).LoadFace(&mockStream{data: font})
		if err != nil {
			t.Fatalf("LoadFace failed: %v", err)
		}
		face := loaded.(*Face)

		// At default coords (0.0), composite loads cleanly via all-zero fast-path.
		if _, err := face.LoadGlyph(1, api.LoadNoScale); err != nil {
			t.Fatalf("LoadGlyph composite at origin failed: %v", err)
		}

		// At non-zero coords, simple glyph 0 alone succeeds, but 100-component composite exceeds shared budget!
		if err := face.SetVariationNormalizedCoordinates([]float32{1.0}); err != nil {
			t.Fatalf("SetVariationNormalizedCoordinates failed: %v", err)
		}
		if _, err := face.LoadGlyph(0, api.LoadNoScale); err != nil {
			t.Fatalf("LoadGlyph simple glyph 0 at coord=1.0 failed: %v", err)
		}
		if _, err := face.LoadGlyph(1, api.LoadNoScale); err == nil {
			t.Fatal("expected composite glyph to exceed shared gvar work budget across components")
		}
	})
}

func TestSFNT_H2_CompositeSharedTrueTypeVMBudget(t *testing.T) {
	// fpgm defines function 0: 20 x SVTCA[y] (0x00) + ENDF (0x2D).
	fpgm := append([]byte{0xB0, 0x00, 0x2C}, bytes.Repeat([]byte{0x00}, 20)...)
	fpgm = append(fpgm, 0x2D)

	// Glyph 0 program: PUSHW 2000 (count), PUSHB 0 (funcID), LOOPCALL (0x2A) -> ~42,000 steps.
	// Succeeds individually, but 30 components -> ~1,260,000 > defaultGlyphInstructionBudget (1,000,000).
	loopInstr := []byte{
		0xB8, 0x07, 0xD0, // PUSHW[0] = 2000
		0xB0, 0x00, // PUSHB[0] = 0
		0x2A, // LOOPCALL
	}
	// Glyph 2 program: infinite jump loop PUSHW[0] -3, JMPR (0x1C) jumping from IP=3 back to IP=0.
	infLoopInstr := []byte{0xB8, 0xFF, 0xFD, 0x1C}

	g0 := simpleOnePointGlyphData(10, 20, loopInstr)
	g2 := simpleOnePointGlyphData(10, 20, infLoopInstr)

	buildComp := func(target uint16, count int) []byte {
		g := make([]byte, 10+count*6)
		binary.BigEndian.PutUint16(g[0:2], 0xFFFF)
		for i := 0; i < count; i++ {
			off := 10 + i*6
			flags := uint16(ARGS_ARE_XY_VALUES)
			if i+1 < count {
				flags |= MORE_COMPONENTS
			}
			binary.BigEndian.PutUint16(g[off:off+2], flags)
			binary.BigEndian.PutUint16(g[off+2:off+4], target)
		}
		return g
	}
	g1 := buildComp(0, 30) // 30 * ~42k = 1.26M > 1M
	g3 := buildComp(2, 50) // 50 infinite-loop components

	glyf, loca := buildGlyfAndLongLoca(g0, g1, g2, g3)
	font := buildMinimalSFNT(t, []sfntTestTable{
		{tag: "head", data: buildTestHead(1000, 1)},
		{tag: "maxp", data: buildTestMaxp(4)},
		{tag: "hhea", data: buildTestHhea(4)},
		{tag: "hmtx", data: buildTestHmtx([]HMetric{{AdvanceWidth: 500}, {AdvanceWidth: 500}, {AdvanceWidth: 500}, {AdvanceWidth: 500}})},
		{tag: "fpgm", data: fpgm},
		{tag: "loca", data: loca},
		{tag: "glyf", data: glyf},
	})
	loaded, err := NewLoader(core.NewSystem()).LoadFace(&mockStream{data: font})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face := loaded.(*Face)
	if err := face.SetPixelSizes(16, 16); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}

	// Single component glyph 0 succeeds even in LoadPedantic.
	if _, err := face.LoadGlyph(0, api.LoadPedantic); err != nil {
		t.Fatalf("LoadGlyph(0, LoadPedantic) failed: %v", err)
	}

	// 30-component composite glyph 1 exceeds shared 1M VM budget in LoadPedantic.
	if _, err := face.LoadGlyph(1, api.LoadPedantic); !errors.Is(err, truetype.ErrInstructionBudgetExceeded) {
		t.Fatalf("LoadGlyph(1, LoadPedantic) err = %v, want ErrInstructionBudgetExceeded", err)
	}

	// Non-pedantic mode cleanly skips remaining component hinting once shared budget hits 0.
	if _, err := face.LoadGlyph(1, api.LoadDefault); err != nil {
		t.Fatalf("LoadGlyph(1, LoadDefault) unexpectedly failed: %v", err)
	}

	// 50-component infinite-loop composite fails in LoadPedantic and succeeds quickly in LoadDefault.
	if _, err := face.LoadGlyph(3, api.LoadPedantic); !errors.Is(err, truetype.ErrInstructionBudgetExceeded) {
		t.Fatalf("LoadGlyph(3, LoadPedantic) err = %v, want ErrInstructionBudgetExceeded", err)
	}
	if _, err := face.LoadGlyph(3, api.LoadDefault); err != nil {
		t.Fatalf("LoadGlyph(3, LoadDefault) unexpectedly failed: %v", err)
	}
}

type rangeWatchStream struct {
	data         []byte
	watchedStart int64
	watchedEnd   int64
	watchedReads int
}

func (s *rangeWatchStream) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off >= int64(len(s.data)) {
		return 0, io.EOF
	}
	n := copy(p, s.data[off:])
	if off < s.watchedEnd && off+int64(n) > s.watchedStart {
		s.watchedReads++
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (s *rangeWatchStream) Size() int64 {
	return int64(len(s.data))
}

func TestSFNT_H3_NonVariableFontDoesNotParseCompanionVarTables(t *testing.T) {
	g0 := simpleOnePointGlyphData(10, 10, nil)
	glyf, loca := buildGlyfAndLongLoca(g0)
	// Valid minimal HVAR/VVAR/gvar tables present WITHOUT an fvar table.
	hvar := make([]byte, 32)
	binary.BigEndian.PutUint16(hvar[0:2], 1)
	binary.BigEndian.PutUint32(hvar[4:8], 20)
	binary.BigEndian.PutUint16(hvar[20:22], 1)
	binary.BigEndian.PutUint32(hvar[22:26], 8)
	binary.BigEndian.PutUint16(hvar[28:30], 1)

	vvar := make([]byte, 36)
	binary.BigEndian.PutUint16(vvar[0:2], 1)
	binary.BigEndian.PutUint32(vvar[4:8], 24)
	binary.BigEndian.PutUint16(vvar[24:26], 1)
	binary.BigEndian.PutUint32(vvar[26:30], 8)
	binary.BigEndian.PutUint16(vvar[32:34], 1)

	font := buildMinimalSFNT(t, []sfntTestTable{
		{tag: "head", data: buildTestHead(1000, 1)},
		{tag: "maxp", data: buildTestMaxp(1)},
		{tag: "hhea", data: buildTestHhea(1)},
		{tag: "hmtx", data: buildTestHmtx([]HMetric{{AdvanceWidth: 500}})},
		{tag: "loca", data: loca},
		{tag: "glyf", data: glyf},
		{tag: "gvar", data: buildSimpleGvarTable(1, [][]byte{{}})},
		{tag: "HVAR", data: hvar},
		{tag: "VVAR", data: vvar},
	})

	// Locate HVAR offset from directory to watch reads on it.
	numTables := int(binary.BigEndian.Uint16(font[4:6]))
	var watchStart, watchEnd int64
	for i := 0; i < numTables; i++ {
		rec := 12 + i*16
		tag := string(font[rec : rec+4])
		if tag == "gvar" || tag == "HVAR" || tag == "VVAR" {
			off := int64(binary.BigEndian.Uint32(font[rec+8 : rec+12]))
			ln := int64(binary.BigEndian.Uint32(font[rec+12 : rec+16]))
			if watchStart == 0 || off < watchStart {
				watchStart = off
			}
			if off+ln > watchEnd {
				watchEnd = off + ln
			}
		}
	}
	stream := &rangeWatchStream{data: font, watchedStart: watchStart, watchedEnd: watchEnd}
	loaded, err := NewLoader(core.NewSystem()).LoadFace(stream)
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face := loaded.(*Face)
	if face.varEngine != nil {
		t.Fatal("expected nil varEngine when fvar is absent")
	}
	if stream.watchedReads != 0 {
		t.Fatalf("non-variable font read companion variation tables %d times, want 0", stream.watchedReads)
	}
}

func TestSFNT_H5_NilDecoderSkipsExtractionAndMultiFormatBombValidation(t *testing.T) {
	t.Run("nil_decoder_does_not_extract_sbix_or_cblc", func(t *testing.T) {
		bigPayload := make([]byte, 64<<10)
		sbixBytes := sbixWithStrikes([]sbixStrikeFixture{{ppem: 24, payload: bigPayload}})
		sbixStream := &countingNonBytesStream{data: sbixBytes}
		sbix, err := parseSbix(sbixStream)
		if err != nil {
			t.Fatalf("parseSbix failed: %v", err)
		}

		cblcBytes := cblcWithStrikes([]cblcStrikeFixture{{
			firstGlyph:      0,
			lastGlyph:       0,
			ppem:            24,
			imageDataOffset: 0,
			imageDataLength: uint32(len(bigPayload)),
		}})
		cblcStream := &countingNonBytesStream{data: cblcBytes}
		cbdtStream := &countingNonBytesStream{data: bigPayload}
		cblc, err := parseCBLC(cblcStream)
		if err != nil {
			t.Fatalf("parseCBLC failed: %v", err)
		}
		cbdt, err := parseCBDT(cbdtStream)
		if err != nil {
			t.Fatalf("parseCBDT failed: %v", err)
		}

		fontBytes := buildMinimalTTFWithSquareGlyph(t, 1000, 50, 0, 500, 600, 600)
		sys := core.NewSystemWithServices(nil, nil, nil) // decoder == nil
		loaded, err := NewLoader(sys).LoadFace(core.NewMemoryStream(fontBytes))
		if err != nil {
			t.Fatalf("LoadFace failed: %v", err)
		}
		face := loaded.(*Face)
		face.sbix = &sbix
		face.cblc = &cblc
		face.cbdt = &cbdt
		_ = face.SetPixelSizes(24, 24)

		sbixStream.readCalls, sbixStream.readBytes = 0, 0
		cblcStream.readCalls, cblcStream.readBytes = 0, 0
		cbdtStream.readCalls, cbdtStream.readBytes = 0, 0

		if _, err := face.LoadGlyph(0, api.LoadDefault); err != nil {
			t.Fatalf("LoadGlyph with nil decoder failed: %v", err)
		}
		if sbixStream.readCalls != 0 || cblcStream.readCalls != 0 || cbdtStream.readCalls != 0 {
			t.Fatalf("expected 0 embedded bitmap reads when decoder==nil, got sbix=%d cblc=%d cbdt=%d",
				sbixStream.readCalls, cblcStream.readCalls, cbdtStream.readCalls)
		}
	})

	t.Run("multi_format_pre_decode_bomb_validation", func(t *testing.T) {
		makePNG := func(w, h uint32, bitDepth, colorType byte) []byte {
			b := make([]byte, 29)
			copy(b[0:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
			binary.BigEndian.PutUint32(b[8:12], 13)
			copy(b[12:16], "IHDR")
			binary.BigEndian.PutUint32(b[16:20], w)
			binary.BigEndian.PutUint32(b[20:24], h)
			b[24] = bitDepth
			b[25] = colorType
			return b
		}
		makeJPEG := func(marker byte, precision byte, w, h uint16) []byte {
			b := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x04, 0x00, 0x00, 0xFF, marker, 0x00, 0x0B, precision}
			b = binary.BigEndian.AppendUint16(b, h)
			b = binary.BigEndian.AppendUint16(b, w)
			b = append(b, 3, 1, 0x11, 0)
			return b
		}
		makeGIF := func(w, h uint16) []byte {
			b := make([]byte, 13)
			copy(b[0:6], "GIF89a")
			binary.LittleEndian.PutUint16(b[6:8], w)
			binary.LittleEndian.PutUint16(b[8:10], h)
			return b
		}
		makeWebPVP8 := func(w, h uint16) []byte {
			b := make([]byte, 30)
			copy(b[0:4], "RIFF")
			copy(b[8:12], "WEBP")
			copy(b[12:16], "VP8 ")
			b[23], b[24], b[25] = 0x9D, 0x01, 0x2A
			binary.LittleEndian.PutUint16(b[26:28], w)
			binary.LittleEndian.PutUint16(b[28:30], h)
			return b
		}
		makeWebPVP8L := func(w, h uint32) []byte {
			b := make([]byte, 25)
			copy(b[0:4], "RIFF")
			copy(b[8:12], "WEBP")
			copy(b[12:16], "VP8L")
			b[20] = 0x2F
			bits := (w - 1) | ((h - 1) << 14)
			binary.LittleEndian.PutUint32(b[21:25], bits)
			return b
		}
		makeWebPVP8X := func(w, h uint32) []byte {
			b := make([]byte, 30)
			copy(b[0:4], "RIFF")
			copy(b[8:12], "WEBP")
			copy(b[12:16], "VP8X")
			w1, h1 := w-1, h-1
			b[24], b[25], b[26] = byte(w1), byte(w1>>8), byte(w1>>16)
			b[27], b[28], b[29] = byte(h1), byte(h1>>8), byte(h1>>16)
			return b
		}
		makeBMP := func(w, h int32) []byte {
			b := make([]byte, 54)
			b[0], b[1] = 'B', 'M'
			binary.LittleEndian.PutUint32(b[14:18], 40)
			binary.LittleEndian.PutUint32(b[18:22], uint32(w))
			binary.LittleEndian.PutUint32(b[22:26], uint32(h))
			binary.LittleEndian.PutUint16(b[28:30], 32)
			return b
		}
		makeTIFF := func(le bool, w, h uint32, bps uint16, indirectRGB bool) []byte {
			var bo binary.ByteOrder = binary.BigEndian
			b := make([]byte, 8+2+3*12+6)
			if le {
				bo = binary.LittleEndian
				copy(b[0:4], []byte{'I', 'I', 0x2a, 0x00})
			} else {
				copy(b[0:4], []byte{'M', 'M', 0x00, 0x2a})
			}
			bo.PutUint32(b[4:8], 8)
			bo.PutUint16(b[8:10], 3)
			putEntry := func(idx int, tag, ftype uint16, count, val uint32) {
				off := 10 + idx*12
				bo.PutUint16(b[off:off+2], tag)
				bo.PutUint16(b[off+2:off+4], ftype)
				bo.PutUint32(b[off+4:off+8], count)
				if ftype == 3 && count == 1 {
					bo.PutUint16(b[off+8:off+10], uint16(val))
				} else {
					bo.PutUint32(b[off+8:off+12], val)
				}
			}
			putEntry(0, 256, 4, 1, w)
			putEntry(1, 257, 4, 1, h)
			if indirectRGB {
				bpsOff := uint32(10 + 3*12)
				putEntry(2, 258, 3, 3, bpsOff)
				bo.PutUint16(b[bpsOff:bpsOff+2], bps)
				bo.PutUint16(b[bpsOff+2:bpsOff+4], bps)
				bo.PutUint16(b[bpsOff+4:bpsOff+6], bps)
			} else {
				putEntry(2, 258, 3, 1, uint32(bps))
			}
			return b
		}

		cases := []struct {
			name    string
			payload []byte
			wantOK  bool
		}{
			{"png_8bit_3000x3000_ok", makePNG(3000, 3000, 8, 6), true},      // 36 MiB <= 64 MiB
			{"png_16bit_3000x3000_bomb", makePNG(3000, 3000, 16, 6), false}, // 72 MiB > 64 MiB
			{"jpeg_sof0_ok", makeJPEG(0xC0, 8, 128, 128), true},
			{"jpeg_sof2_bomb", makeJPEG(0xC2, 8, 5000, 5000), false},
			{"jpeg_12bit_bomb", makeJPEG(0xC1, 12, 3000, 3000), false},
			{"jpeg_truncated", []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x02}, false},
			{"gif_ok", makeGIF(128, 128), true},
			{"gif_bomb", makeGIF(5000, 5000), false},
			{"gif_truncated", []byte("GIF89a\x10"), false},
			{"webp_vp8_ok", makeWebPVP8(128, 128), true},
			{"webp_vp8_bomb", makeWebPVP8(5000, 5000), false},
			{"webp_vp8l_ok", makeWebPVP8L(128, 128), true},
			{"webp_vp8l_bomb", makeWebPVP8L(5000, 5000), false},
			{"webp_vp8x_ok", makeWebPVP8X(128, 128), true},
			{"webp_vp8x_bomb", makeWebPVP8X(5000, 5000), false},
			{"bmp_ok", makeBMP(128, 128), true},
			{"bmp_topdown_ok", makeBMP(128, -128), true},
			{"bmp_bomb", makeBMP(5000, 5000), false},
			{"bmp_min_int32_height", makeBMP(128, math.MinInt32), false},
			{"tiff_le_8bit_rgb_ok", makeTIFF(true, 3000, 3000, 8, true), true},
			{"tiff_le_16bit_rgb_bomb", makeTIFF(true, 3000, 3000, 16, true), false},
			{"tiff_be_bomb", makeTIFF(false, 5000, 5000, 8, false), false},
			{"tiff_truncated", []byte{'I', 'I', 0x2a, 0x00, 0x00}, false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if got := isSafeEncodedImagePayload(tc.payload); got != tc.wantOK {
					t.Fatalf("isSafeEncodedImagePayload(%s) = %v, want %v", tc.name, got, tc.wantOK)
				}
			})
		}

		// End-to-end sbix check: JPEG bomb must be rejected before decoder.Decode runs.
		jpegBomb := makeJPEG(0xC0, 8, 5000, 5000)
		sbixData := sbixWithStrikes([]sbixStrikeFixture{{ppem: 24, payload: jpegBomb}})
		fontBytes := buildMinimalTTFWithSquareGlyph(t, 1000, 50, 0, 500, 600, 600)
		dec := &failIfCalledDecoder{}
		sys := core.NewSystemWithServices(nil, nil, nil)
		sys.SetImageDecoder(dec)
		loaded, err := NewLoader(sys).LoadFace(core.NewMemoryStream(fontBytes))
		if err != nil {
			t.Fatalf("LoadFace failed: %v", err)
		}
		face := loaded.(*Face)
		sbix, err := parseSbix(&mockStream{data: sbixData})
		if err != nil {
			t.Fatalf("parseSbix failed: %v", err)
		}
		face.sbix = &sbix
		_ = face.SetPixelSizes(24, 24)
		if _, err := face.LoadGlyph(0, api.LoadDefault); err != nil {
			t.Fatalf("LoadGlyph failed: %v", err)
		}
		if dec.called {
			t.Fatal("ImageDecoder.Decode was called for an unsafe JPEG bomb payload")
		}
	})
}

func TestSFNT_M2_CBLCIndexSubTableArrayBinarySearch(t *testing.T) {
	// Build CBLC with 4096 sorted single-glyph indexSubTableArray entries:
	// [0,0], [2,2], [4,4], ..., [8190,8190] (even glyph IDs only, leaving gaps for miss checks).
	const numSubTables = 4096
	cblcBuf := new(bytes.Buffer)
	binary.Write(cblcBuf, binary.BigEndian, uint16(2)) // major
	binary.Write(cblcBuf, binary.BigEndian, uint16(0)) // minor
	binary.Write(cblcBuf, binary.BigEndian, uint32(1)) // numSizes

	arrayOff := uint32(8 + 48)
	// Subtable shared by all entries (format 2 constant size = 4 bytes at imageDataOffset = 0)
	subTableRelOff := uint32(numSubTables * 8)
	subTable := new(bytes.Buffer)
	binary.Write(subTable, binary.BigEndian, uint16(2)) // indexFormat = 2
	binary.Write(subTable, binary.BigEndian, uint16(5)) // imageFormat = 5 (raw)
	binary.Write(subTable, binary.BigEndian, uint32(0)) // imageDataOffset = 0
	binary.Write(subTable, binary.BigEndian, uint32(4)) // imageSize = 4
	subTable.Write(make([]byte, 8))

	// Size record
	binary.Write(cblcBuf, binary.BigEndian, arrayOff)
	binary.Write(cblcBuf, binary.BigEndian, subTableRelOff+uint32(subTable.Len()))
	binary.Write(cblcBuf, binary.BigEndian, uint32(numSubTables))
	binary.Write(cblcBuf, binary.BigEndian, uint32(0))
	cblcBuf.Write(make([]byte, 24))
	binary.Write(cblcBuf, binary.BigEndian, uint16(0))
	binary.Write(cblcBuf, binary.BigEndian, uint16((numSubTables-1)*2))
	cblcBuf.Write([]byte{16, 16, 8, 1})

	for i := 0; i < numSubTables; i++ {
		gid := uint16(i * 2)
		binary.Write(cblcBuf, binary.BigEndian, gid)
		binary.Write(cblcBuf, binary.BigEndian, gid)
		binary.Write(cblcBuf, binary.BigEndian, subTableRelOff)
	}
	cblcBuf.Write(subTable.Bytes())

	cblcStream := &countingNonBytesStream{data: cblcBuf.Bytes()}
	cblc, err := parseCBLC(cblcStream)
	if err != nil {
		t.Fatalf("parseCBLC failed: %v", err)
	}
	cbdt, err := parseCBDT(&mockStream{data: []byte("OKAY")})
	if err != nil {
		t.Fatalf("parseCBDT failed: %v", err)
	}

	// Worst case for linear scan: very last entry (gid = 8190).
	cblcStream.readCalls = 0
	got, err := GetCBLCImageAtPPEM(cblc, cbdt, (numSubTables-1)*2, 16)
	if err != nil {
		t.Fatalf("GetCBLCImageAtPPEM(last) failed: %v", err)
	}
	if string(got) != "OKAY" {
		t.Fatalf("GetCBLCImageAtPPEM(last) = %q, want OKAY", got)
	}
	if cblcStream.readCalls > 64 {
		t.Fatalf("CBLC indexSubTableArray lookup took %d stream reads (expected O(log N) <= 64)", cblcStream.readCalls)
	}

	// First entry, middle entry, and gap miss checks.
	if got, err := GetCBLCImageAtPPEM(cblc, cbdt, 0, 16); err != nil || string(got) != "OKAY" {
		t.Fatalf("GetCBLCImageAtPPEM(0) = (%q, %v), want (OKAY, nil)", got, err)
	}
	if got, err := GetCBLCImageAtPPEM(cblc, cbdt, 2048, 16); err != nil || string(got) != "OKAY" {
		t.Fatalf("GetCBLCImageAtPPEM(2048) = (%q, %v), want (OKAY, nil)", got, err)
	}
	if got, err := GetCBLCImageAtPPEM(cblc, cbdt, 2049, 16); err != nil || got != nil {
		t.Fatalf("GetCBLCImageAtPPEM(gap 2049) = (%q, %v), want (nil, nil)", got, err)
	}
}

func TestSFNT_M3_CompositeMetricsSharedBudgetAndShapeAvoidsRedundantRescan(t *testing.T) {
	t.Run("compositeMetricsGlyphIndex_shares_component_budget_across_depths", func(t *testing.T) {
		// 5-deep chain of composites each with 300 components (5 * 300 = 1500 > maxCompositeGlyphComponents = 1024),
		// with USE_MY_METRICS on the last component pointing to the next level.
		const (
			levels      = 5
			perLevel    = 300
			leafGlyphID = levels
		)
		glyphs := make([][]byte, levels+1)
		hmetrics := make([]HMetric, levels+1)
		for lvl := 0; lvl < levels; lvl++ {
			g := make([]byte, 10+perLevel*6)
			binary.BigEndian.PutUint16(g[0:2], 0xFFFF)
			for c := 0; c < perLevel; c++ {
				off := 10 + c*6
				flags := uint16(ARGS_ARE_XY_VALUES)
				target := uint16(leafGlyphID)
				if c+1 < perLevel {
					flags |= MORE_COMPONENTS
				} else {
					flags |= USE_MY_METRICS
					target = uint16(lvl + 1)
				}
				binary.BigEndian.PutUint16(g[off:off+2], flags)
				binary.BigEndian.PutUint16(g[off+2:off+4], target)
			}
			glyphs[lvl] = g
			hmetrics[lvl] = HMetric{AdvanceWidth: uint16(100 + lvl)}
		}
		glyphs[leafGlyphID] = simpleOnePointGlyphData(10, 10, nil)
		hmetrics[leafGlyphID] = HMetric{AdvanceWidth: 999}

		glyf, loca := buildGlyfAndLongLoca(glyphs...)
		font := buildMinimalSFNT(t, []sfntTestTable{
			{tag: "head", data: buildTestHead(1000, 1)},
			{tag: "maxp", data: buildTestMaxp(uint16(levels + 1))},
			{tag: "hhea", data: buildTestHhea(uint16(levels + 1))},
			{tag: "hmtx", data: buildTestHmtx(hmetrics)},
			{tag: "loca", data: loca},
			{tag: "glyf", data: glyf},
		})
		loaded, err := NewLoader(core.NewSystem()).LoadFace(&mockStream{data: font})
		if err != nil {
			t.Fatalf("LoadFace failed: %v", err)
		}
		face := loaded.(*Face)
		var active activeGlyphSet
		var compCount int
		got, ok := face.compositeMetricsGlyphIndex(0, &active, 0, &compCount)
		if !ok {
			t.Fatal("expected compositeMetricsGlyphIndex to resolve at budget boundary")
		}
		if got == leafGlyphID {
			t.Fatalf("compositeMetricsGlyphIndex traversed all %d*%d components past shared cap %d",
				levels, perLevel, maxCompositeGlyphComponents)
		}
		if compCount > maxCompositeGlyphComponents+1 {
			t.Fatalf("componentCount = %d, exceeded shared cap %d", compCount, maxCompositeGlyphComponents)
		}
	})

	t.Run("shape_avoids_redundant_composite_metrics_scan", func(t *testing.T) {
		g0 := simpleOnePointGlyphData(0, 0, nil)
		g2 := simpleOnePointGlyphData(10, 10, nil)
		// Composite glyph 1 with USE_MY_METRICS pointing to glyph 2 (hmtx[1]=500, hmtx[2]=900).
		g1 := make([]byte, 16)
		binary.BigEndian.PutUint16(g1[0:2], 0xFFFF)
		binary.BigEndian.PutUint16(g1[10:12], ARGS_ARE_XY_VALUES|USE_MY_METRICS)
		binary.BigEndian.PutUint16(g1[12:14], 2)

		glyf, loca := buildGlyfAndLongLoca(g0, g1, g2)
		f4 := makeCMapFormat4Range('A', 'A', -int16('A')+1)
		cmapData := make([]byte, 12+len(f4))
		binary.BigEndian.PutUint16(cmapData[2:4], 1)
		binary.BigEndian.PutUint16(cmapData[4:6], 3)
		binary.BigEndian.PutUint16(cmapData[6:8], 1)
		binary.BigEndian.PutUint32(cmapData[8:12], 12)
		copy(cmapData[12:], f4)

		font := buildMinimalSFNT(t, []sfntTestTable{
			{tag: "head", data: buildTestHead(1000, 1)},
			{tag: "maxp", data: buildTestMaxp(3)},
			{tag: "hhea", data: buildTestHhea(3)},
			{tag: "hmtx", data: buildTestHmtx([]HMetric{{AdvanceWidth: 400}, {AdvanceWidth: 500}, {AdvanceWidth: 900}})},
			{tag: "cmap", data: cmapData},
			{tag: "loca", data: loca},
			{tag: "glyf", data: glyf},
		})
		stream := &countingNonBytesStream{data: font}
		loaded, err := NewLoader(core.NewSystem()).LoadFace(stream)
		if err != nil {
			t.Fatalf("LoadFace failed: %v", err)
		}
		face := loaded.(*Face)
		if err := face.SetPixelSizes(20, 20); err != nil {
			t.Fatalf("SetPixelSizes failed: %v", err)
		}

		stream.readCalls = 0
		gids, pos := face.ShapeDetailed("AAAA")
		if len(gids) != 4 || len(pos) != 4 {
			t.Fatalf("ShapeDetailed(AAAA) got %d glyphs, want 4", len(gids))
		}
		if stream.readCalls != 0 {
			t.Fatalf("ShapeDetailed performed %d stream reads (expected 0; must not rescan glyf/loca)", stream.readCalls)
		}
		wantAdv26 := face.scaleFUnitsX(500)
		if pos[0].XAdvance != wantAdv26 {
			t.Fatalf("ShapeDetailed XAdvance = %d, want %d", pos[0].XAdvance, wantAdv26)
		}

		// When loadedMetrics has a hinted override, Shape honors it without touching stream.
		face.rememberLoadedMetrics(1, glyphMetrics26Dot6{advance: 1234, lsb: 0})
		stream.readCalls = 0
		_, pos2 := face.ShapeDetailed("A")
		if stream.readCalls != 0 {
			t.Fatalf("ShapeDetailed with loadedMetrics read stream %d times, want 0", stream.readCalls)
		}
		if pos2[0].XAdvance != 1234 {
			t.Fatalf("ShapeDetailed XAdvance with loadedMetrics override = %d, want 1234", pos2[0].XAdvance)
		}
	})
}

func TestSFNT_2A1_StrictSimpleContoursAndCompositeContourCap(t *testing.T) {
	t.Run("simple_glyph_rejects_duplicate_endPtsOfContours", func(t *testing.T) {
		// 2 contours with duplicate endPtsOfContours = [0, 0] (not strictly ascending).
		g0 := make([]byte, 10+4+2+1)
		binary.BigEndian.PutUint16(g0[0:2], 2)   // numberOfContours = 2
		binary.BigEndian.PutUint16(g0[10:12], 0) // endPts[0] = 0
		binary.BigEndian.PutUint16(g0[12:14], 0) // endPts[1] = 0 (duplicate!)
		binary.BigEndian.PutUint16(g0[14:16], 0) // instrLen = 0
		g0[16] = 0x31                            // 1 point: on-curve, X-same, Y-same

		glyf, loca := buildGlyfAndLongLoca(g0)
		font := buildMinimalSFNT(t, []sfntTestTable{
			{tag: "head", data: buildTestHead(1000, 1)},
			{tag: "maxp", data: buildTestMaxp(1)},
			{tag: "hhea", data: buildTestHhea(1)},
			{tag: "hmtx", data: buildTestHmtx([]HMetric{{AdvanceWidth: 500}})},
			{tag: "loca", data: loca},
			{tag: "glyf", data: glyf},
		})
		loaded, err := NewLoader(core.NewSystem()).LoadFace(&mockStream{data: font})
		if err != nil {
			t.Fatalf("LoadFace failed: %v", err)
		}
		if _, err := loaded.LoadGlyph(0, api.LoadNoScale); err == nil {
			t.Fatal("expected simple glyph with duplicate endPtsOfContours to be rejected")
		}
	})

	t.Run("composite_glyph_enforces_contour_limit", func(t *testing.T) {
		// Simple glyph 0 with 1000 single-point contours (1000 contours, 1000 points).
		const nContours = 1000
		g0 := make([]byte, 10+nContours*2+2+8)
		binary.BigEndian.PutUint16(g0[0:2], nContours)
		for i := 0; i < nContours; i++ {
			binary.BigEndian.PutUint16(g0[10+i*2:12+i*2], uint16(i))
		}
		off := 10 + nContours*2
		binary.BigEndian.PutUint16(g0[off:off+2], 0) // instrLen = 0
		off += 2
		for i := 0; i < 4; i++ {
			g0[off+i*2] = 0x39
			g0[off+i*2+1] = 249
		}

		// Composite glyph 1 merges glyph 0 66 times -> 66,000 contours > maxGlyphPoints (65535).
		const comps = 66
		g1 := make([]byte, 10+comps*6)
		binary.BigEndian.PutUint16(g1[0:2], 0xFFFF)
		for i := 0; i < comps; i++ {
			cOff := 10 + i*6
			flags := uint16(ARGS_ARE_XY_VALUES)
			if i+1 < comps {
				flags |= MORE_COMPONENTS
			}
			binary.BigEndian.PutUint16(g1[cOff:cOff+2], flags)
			binary.BigEndian.PutUint16(g1[cOff+2:cOff+4], 0)
		}

		glyf, loca := buildGlyfAndLongLoca(g0, g1)
		font := buildMinimalSFNT(t, []sfntTestTable{
			{tag: "head", data: buildTestHead(1000, 1)},
			{tag: "maxp", data: buildTestMaxp(2)},
			{tag: "hhea", data: buildTestHhea(2)},
			{tag: "hmtx", data: buildTestHmtx([]HMetric{{AdvanceWidth: 500}, {AdvanceWidth: 500}})},
			{tag: "loca", data: loca},
			{tag: "glyf", data: glyf},
		})
		loaded, err := NewLoader(core.NewSystem()).LoadFace(&mockStream{data: font})
		if err != nil {
			t.Fatalf("LoadFace failed: %v", err)
		}
		if _, err := loaded.LoadGlyph(1, api.LoadNoScale); err == nil {
			t.Fatal("expected composite glyph exceeding contour/point cap to fail")
		}
	})
}

func TestSFNT_2A2_CompositeVMReuseEliminatesAllocChurnAndPreservesIsolation(t *testing.T) {
	t.Run("large_maxp_and_cvt_composite_reuses_single_vm", func(t *testing.T) {
		// Simple glyph 0 with 1 point and 1-byte RTG instruction (0x18).
		g0 := simpleOnePointGlyphData(100, 100, []byte{0x18})

		// Composite glyph 1 references glyph 0 512 times (all with hinting).
		const comps = 512
		g1 := make([]byte, 10+comps*6)
		binary.BigEndian.PutUint16(g1[0:2], 0xFFFF)
		for i := 0; i < comps; i++ {
			off := 10 + i*6
			flags := uint16(ARGS_ARE_XY_VALUES)
			if i+1 < comps {
				flags |= MORE_COMPONENTS
			}
			binary.BigEndian.PutUint16(g1[off:off+2], flags)
			binary.BigEndian.PutUint16(g1[off+2:off+4], 0)
		}

		// maxp with huge MaxStackElements (65535) and cvt with 65536 entries (~512 KiB VM buffers).
		// Without per-LoadGlyph VM reuse, 512 components would allocate > 270 MiB per LoadGlyph!
		maxp := buildTestMaxp(2)
		binary.BigEndian.PutUint16(maxp[18:20], 64)    // maxTwilightPoints
		binary.BigEndian.PutUint16(maxp[20:22], 256)   // maxStorage
		binary.BigEndian.PutUint16(maxp[26:28], 65535) // maxStackElements
		cvt := make([]byte, maxCVTEntries*2)           // 65536 entries

		glyf, loca := buildGlyfAndLongLoca(g0, g1)
		font := buildMinimalSFNT(t, []sfntTestTable{
			{tag: "head", data: buildTestHead(1000, 1)},
			{tag: "maxp", data: maxp},
			{tag: "hhea", data: buildTestHhea(2)},
			{tag: "hmtx", data: buildTestHmtx([]HMetric{{AdvanceWidth: 500}, {AdvanceWidth: 500}})},
			{tag: "cvt ", data: cvt},
			{tag: "loca", data: loca},
			{tag: "glyf", data: glyf},
		})
		loaded, err := NewLoader(core.NewSystem()).LoadFace(&mockStream{data: font})
		if err != nil {
			t.Fatalf("LoadFace failed: %v", err)
		}
		if err := loaded.SetPixelSizes(20, 20); err != nil {
			t.Fatalf("SetPixelSizes failed: %v", err)
		}

		// Warm up once, then measure total heap bytes allocated for a single LoadGlyph.
		if _, err := loaded.LoadGlyph(1, api.LoadDefault); err != nil {
			t.Fatalf("warm LoadGlyph failed: %v", err)
		}
		face := loaded.(*Face)
		face.ClearGlyphCache()

		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		if _, err := loaded.LoadGlyph(1, api.LoadDefault); err != nil {
			t.Fatalf("measured LoadGlyph failed: %v", err)
		}
		runtime.ReadMemStats(&after)
		allocBytes := after.TotalAlloc - before.TotalAlloc
		const maxAllowedBytes = 16 << 20 // 16 MiB generous ceiling vs ~278 MiB pre-fix churn
		if allocBytes > maxAllowedBytes {
			t.Fatalf("composite LoadGlyph allocated %d bytes (%.1f MiB), want <= %d bytes (VM not reused across components)",
				allocBytes, float64(allocBytes)/(1<<20), maxAllowedBytes)
		}
	})

	t.Run("reused_vm_isolates_storage_cvt_twilight_and_gs_between_components", func(t *testing.T) {
		// prep sets Storage[0] = 64 (1 pixel) and CVT[0] = 128 (2 pixels).
		// PUSHB[3]: 0, 64, WS(0x42), 0, 128, WCVTP(0x44)
		prep := []byte{
			0xB1, 0, 64, 0x42, // Storage[0] = 64
			0xB1, 0, 128, 0x44, // CVT[0] = 128
		}
		// Component 1 (glyph 0): clobbers Storage[0]=5000, Storage[1]=777, CVT[0]=9000,
		// sets ZP0=0 & writes twilight point 0, sets SVTCA[y], SLOOP 5, leaves values on stack.
		comp1Instr := []byte{
			0xB2, 0, 100, 1, // PUSHB 0, 100, 1
			0xB1, 0, 200, 0x42, // Storage[0] = 200
			0xB1, 1, 200, 0x42, // Storage[1] = 200
			0xB1, 0, 250, 0x44, // CVT[0] = 250
			0xB0, 0, 0x10, // SZP0 0 (twilight)
			0xB1, 0, 100, 0x38, // SHPIX on twilight point 0
			0x00,          // SVTCA[y]
			0xB0, 5, 0x17, // SLOOP 5
		}
		// Component 2 (glyph 1): reads Storage[0], Storage[1], CVT[0] and shifts point 0
		// along X by (Storage[0] + Storage[1] + CVT[0]) using SHPIX (default X free vector!).
		// If isolated from comp1: Storage[0]=64, Storage[1]=0, CVT[0]=128 => dx = 192.
		// If leaked from comp1: Storage[0]=200, Storage[1]=200, CVT[0]=250 => dx = 650 (or shifted along Y!).
		comp2Instr := []byte{
			0xB0, 0, // point 0
			0xB0, 0, 0x43, // RS(0) -> 64
			0xB0, 1, 0x43, // RS(1) -> 0
			0x60,          // ADD
			0xB0, 0, 0x45, // RCVT(0) -> 128
			0x60, // ADD -> 192
			0x38, // SHPIX (uses ZP2=1, FreeVector=X, Loop=1)
		}

		g0 := simpleOnePointGlyphData(0, 0, comp1Instr)
		g1 := simpleOnePointGlyphData(0, 0, comp2Instr)
		// Composite glyph 2: component 0 (glyph 0) followed by component 1 (glyph 1).
		g2 := make([]byte, 10+12)
		binary.BigEndian.PutUint16(g2[0:2], 0xFFFF)
		binary.BigEndian.PutUint16(g2[10:12], ARGS_ARE_XY_VALUES|MORE_COMPONENTS)
		binary.BigEndian.PutUint16(g2[12:14], 0)
		binary.BigEndian.PutUint16(g2[16:18], ARGS_ARE_XY_VALUES)
		binary.BigEndian.PutUint16(g2[18:20], 1)

		maxp := buildTestMaxp(3)
		binary.BigEndian.PutUint16(maxp[18:20], 16) // maxTwilightPoints
		binary.BigEndian.PutUint16(maxp[20:22], 16) // maxStorage
		binary.BigEndian.PutUint16(maxp[26:28], 64) // maxStackElements
		cvt := make([]byte, 4)

		glyf, loca := buildGlyfAndLongLoca(g0, g1, g2)
		font := buildMinimalSFNT(t, []sfntTestTable{
			{tag: "head", data: buildTestHead(1000, 1)},
			{tag: "maxp", data: maxp},
			{tag: "hhea", data: buildTestHhea(3)},
			{tag: "hmtx", data: buildTestHmtx([]HMetric{{AdvanceWidth: 500}, {AdvanceWidth: 500}, {AdvanceWidth: 500}})},
			{tag: "cvt ", data: cvt},
			{tag: "prep", data: prep},
			{tag: "loca", data: loca},
			{tag: "glyf", data: glyf},
		})
		loaded, err := NewLoader(core.NewSystem()).LoadFace(&mockStream{data: font})
		if err != nil {
			t.Fatalf("LoadFace failed: %v", err)
		}
		if err := loaded.SetPixelSizes(20, 20); err != nil {
			t.Fatalf("SetPixelSizes failed: %v", err)
		}

		// Load glyph 1 standalone to get ground-truth hinted point.
		standalone, err := loaded.LoadGlyph(1, api.LoadTargetMono)
		if err != nil {
			t.Fatalf("standalone LoadGlyph(1) failed: %v", err)
		}
		wantPt := standalone.GetOutline().GetPoints()[0]
		if wantPt.X != 192 || wantPt.Y != 0 {
			t.Fatalf("standalone glyph 1 point = %+v, want {192, 0}", wantPt)
		}

		// Load composite glyph 2 (glyph 0 then glyph 1 reusing the VM).
		compSlot, err := loaded.LoadGlyph(2, api.LoadTargetMono)
		if err != nil {
			t.Fatalf("composite LoadGlyph(2) failed: %v", err)
		}
		pts := compSlot.GetOutline().GetPoints()
		if len(pts) != 2 {
			t.Fatalf("composite point count = %d, want 2", len(pts))
		}
		if pts[1] != wantPt {
			t.Fatalf("composite component 2 point = %+v, want %+v (VM state leaked across components!)", pts[1], wantPt)
		}
	})
}

func TestSFNT_2A3_ImagePayloadBombHardening(t *testing.T) {
	appendRIFFChunk := func(dst []byte, tag string, body []byte) []byte {
		dst = append(dst, tag[:4]...)
		dst = binary.LittleEndian.AppendUint32(dst, uint32(len(body)))
		dst = append(dst, body...)
		if len(body)&1 == 1 {
			dst = append(dst, 0)
		}
		return dst
	}
	makeWebPVP8Body := func(w, h uint16) []byte {
		b := make([]byte, 10)
		b[3], b[4], b[5] = 0x9D, 0x01, 0x2A
		binary.LittleEndian.PutUint16(b[6:8], w)
		binary.LittleEndian.PutUint16(b[8:10], h)
		return b
	}
	makeWebPVP8LBody := func(w, h uint32) []byte {
		b := make([]byte, 5)
		b[0] = 0x2F
		bits := (w - 1) | ((h - 1) << 14)
		binary.LittleEndian.PutUint32(b[1:5], bits)
		return b
	}
	makeWebPANMFBody := func(w, h uint32, nested []byte) []byte {
		b := make([]byte, 16)
		w1, h1 := w-1, h-1
		b[6], b[7], b[8] = byte(w1), byte(w1>>8), byte(w1>>16)
		b[9], b[10], b[11] = byte(h1), byte(h1>>8), byte(h1>>16)
		return append(b, nested...)
	}
	makeWebPVP8XWithChunks := func(canvasW, canvasH uint32, chunks []byte) []byte {
		vp8x := make([]byte, 10)
		w1, h1 := canvasW-1, canvasH-1
		vp8x[4], vp8x[5], vp8x[6] = byte(w1), byte(w1>>8), byte(w1>>16)
		vp8x[7], vp8x[8], vp8x[9] = byte(h1), byte(h1>>8), byte(h1>>16)
		body := append([]byte("WEBP"), appendRIFFChunk(nil, "VP8X", vp8x)...)
		body = append(body, chunks...)
		out := append([]byte("RIFF"), binary.LittleEndian.AppendUint32(nil, uint32(len(body)))...)
		return append(out, body...)
	}
	makeJPEGCustom := func(marker byte, precision byte, w, h uint16, nComp byte) []byte {
		b := []byte{0xFF, 0xD8, 0xFF, marker, 0x00, 0x08, precision}
		b = binary.BigEndian.AppendUint16(b, h)
		b = binary.BigEndian.AppendUint16(b, w)
		b = append(b, nComp)
		return b
	}
	makeTIFFCustom := func(w, h uint32, samplesPerPixel uint16, bps uint16, extraEntries int) []byte {
		numEntries := 4 + extraEntries
		b := make([]byte, 8+2+numEntries*12)
		copy(b[0:4], []byte{'I', 'I', 0x2a, 0x00})
		binary.LittleEndian.PutUint32(b[4:8], 8)
		binary.LittleEndian.PutUint16(b[8:10], uint16(numEntries))
		put := func(idx int, tag, ftype uint16, count, val uint32) {
			off := 10 + idx*12
			binary.LittleEndian.PutUint16(b[off:off+2], tag)
			binary.LittleEndian.PutUint16(b[off+2:off+4], ftype)
			binary.LittleEndian.PutUint32(b[off+4:off+8], count)
			if ftype == 3 && count == 1 {
				binary.LittleEndian.PutUint16(b[off+8:off+10], uint16(val))
			} else {
				binary.LittleEndian.PutUint32(b[off+8:off+12], val)
			}
		}
		for i := 0; i < extraEntries; i++ {
			put(i, 65000, 4, 1, 0)
		}
		put(extraEntries+0, 256, 4, 1, w)
		put(extraEntries+1, 257, 4, 1, h)
		put(extraEntries+2, 277, 3, 1, uint32(samplesPerPixel))
		put(extraEntries+3, 258, 3, 1, uint32(bps))
		return b
	}

	cases := []struct {
		name    string
		payload []byte
		wantOK  bool
	}{
		// WebP VP8X chunk walking + odd padding + ANMF + chunk cap + overflow
		{
			name:    "webp_vp8x_small_canvas_valid_odd_iccp_and_vp8",
			payload: makeWebPVP8XWithChunks(128, 128, append(appendRIFFChunk(nil, "ICCP", []byte{1, 2, 3}), appendRIFFChunk(nil, "VP8 ", makeWebPVP8Body(128, 128))...)),
			wantOK:  true,
		},
		{
			name:    "webp_vp8x_small_canvas_hiding_vp8_bomb",
			payload: makeWebPVP8XWithChunks(1, 1, appendRIFFChunk(nil, "VP8 ", makeWebPVP8Body(5000, 5000))),
			wantOK:  false,
		},
		{
			name:    "webp_vp8x_odd_chunk_padding_before_vp8l_bomb",
			payload: makeWebPVP8XWithChunks(1, 1, append(appendRIFFChunk(nil, "EXIF", []byte("odd")), appendRIFFChunk(nil, "VP8L", makeWebPVP8LBody(5000, 5000))...)),
			wantOK:  false,
		},
		{
			name:    "webp_vp8x_anmf_oversized_frame",
			payload: makeWebPVP8XWithChunks(1, 1, appendRIFFChunk(nil, "ANMF", makeWebPANMFBody(5000, 5000, nil))),
			wantOK:  false,
		},
		{
			name:    "webp_vp8x_anmf_small_frame_hiding_nested_vp8_bomb",
			payload: makeWebPVP8XWithChunks(1, 1, appendRIFFChunk(nil, "ANMF", makeWebPANMFBody(16, 16, appendRIFFChunk(nil, "VP8 ", makeWebPVP8Body(5000, 5000))))),
			wantOK:  false,
		},
		{
			name:    "webp_vp8x_anmf_valid",
			payload: makeWebPVP8XWithChunks(64, 64, appendRIFFChunk(nil, "ANMF", makeWebPANMFBody(32, 32, appendRIFFChunk(nil, "VP8L", makeWebPVP8LBody(32, 32))))),
			wantOK:  true,
		},
		{
			name: "webp_vp8x_exceeds_chunk_limit",
			payload: func() []byte {
				var chunks []byte
				for i := 0; i < 257; i++ {
					chunks = appendRIFFChunk(chunks, "JUNK", nil)
				}
				return makeWebPVP8XWithChunks(16, 16, chunks)
			}(),
			wantOK: false,
		},
		{
			name: "webp_vp8x_overflowing_chunk_size",
			payload: func() []byte {
				bad := append([]byte("VP8 "), 0xFF, 0xFF, 0xFF, 0xFF)
				return makeWebPVP8XWithChunks(16, 16, bad)
			}(),
			wantOK: false,
		},

		// JPEG progressive SOF2 coefficient buffer accounting
		{name: "jpeg_sof0_3comp_2500x2500_ok", payload: makeJPEGCustom(0xC0, 8, 2500, 2500, 3), wantOK: true},
		{name: "jpeg_sof2_3comp_2500x2500_bomb", payload: makeJPEGCustom(0xC2, 8, 2500, 2500, 3), wantOK: false},
		{name: "jpeg_sof2_3comp_128x128_ok", payload: makeJPEGCustom(0xC2, 8, 128, 128, 3), wantOK: true},
		{name: "jpeg_sof0_zero_components_invalid", payload: makeJPEGCustom(0xC0, 8, 128, 128, 0), wantOK: false},

		// TIFF fail-closed IFD count + SamplesPerPixel + >16-bit BitsPerSample
		{name: "tiff_over_1024_ifd_entries_fail_closed", payload: makeTIFFCustom(64, 64, 3, 8, 1025), wantOK: false},
		{name: "tiff_32bit_2500x2500_bomb", payload: makeTIFFCustom(2500, 2500, 4, 32, 0), wantOK: false},
		{name: "tiff_8sample_16bit_2500x2500_bomb", payload: makeTIFFCustom(2500, 2500, 8, 16, 0), wantOK: false},
		{name: "tiff_excessive_samples_per_pixel", payload: makeTIFFCustom(64, 64, 32, 8, 0), wantOK: false},
		{name: "tiff_excessive_bits_per_sample", payload: makeTIFFCustom(64, 64, 3, 128, 0), wantOK: false},
		{name: "tiff_32bit_small_ok", payload: makeTIFFCustom(128, 128, 4, 32, 0), wantOK: true},

		// Known unparsed image/document containers rejected
		{name: "bigtiff_le", payload: []byte{'I', 'I', 0x2b, 0x00, 8, 0, 0, 0}, wantOK: false},
		{name: "bigtiff_be", payload: []byte{'M', 'M', 0x00, 0x2b, 0, 8, 0, 0}, wantOK: false},
		{name: "isobmff_avif", payload: []byte{0, 0, 0, 0x1c, 'f', 't', 'y', 'p', 'a', 'v', 'i', 'f'}, wantOK: false},
		{name: "jp2_box", payload: []byte{0, 0, 0, 0x0c, 'j', 'P', ' ', ' ', 0x0d, 0x0a, 0x87, 0x0a}, wantOK: false},
		{name: "j2k_codestream", payload: []byte{0xFF, 0x4F, 0xFF, 0x51, 0, 0}, wantOK: false},
		{name: "jxl_naked", payload: []byte{0xFF, 0x0A, 0x00, 0x00}, wantOK: false},
		{name: "jxl_box", payload: []byte{0, 0, 0, 0x0c, 'J', 'X', 'L', ' ', 0x0d, 0x0a, 0x87, 0x0a}, wantOK: false},
		{name: "qoi", payload: []byte("qoif\x00\x00\x00\x10\x00\x00\x00\x10"), wantOK: false},
		{name: "pdf", payload: []byte("%PDF-1.7\n"), wantOK: false},
		{name: "os2_bmp_BA", payload: []byte("BA\x00\x00\x00\x00"), wantOK: false},
		{name: "os2_bmp_IC", payload: []byte("IC\x00\x00\x00\x00"), wantOK: false},
		{name: "ico", payload: []byte{0, 0, 1, 0, 1, 0}, wantOK: false},
		{name: "svg_with_bom_and_ws", payload: []byte("\xEF\xBB\xBF  \n<SVG xmlns=\"http://www.w3.org/2000/svg\"/>"), wantOK: false},
		{name: "xml", payload: []byte("<?xml version=\"1.0\"?>"), wantOK: false},
		{name: "ppm_p6", payload: []byte("P6\n10000 10000\n255\n"), wantOK: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isSafeEncodedImagePayload(tc.payload); got != tc.wantOK {
				t.Fatalf("isSafeEncodedImagePayload(%s) = %v, want %v", tc.name, got, tc.wantOK)
			}
		})
	}
}

type testStubGlyphRenderer struct {
	subpixel bool
}

func (r *testStubGlyphRenderer) Profile() api.RenderProfile                          { return api.RenderProfileFreeType }
func (r *testStubGlyphRenderer) SupportsSubpixelPositioning() bool                   { return r.subpixel }
func (r *testStubGlyphRenderer) QuantizeSubpixelOffset(pos26Dot6 int32) (int, int32) { return 0, 0 }
func (r *testStubGlyphRenderer) HintOutline(api.Outline, api.RenderRequest) error    { return nil }
func (r *testStubGlyphRenderer) RenderOutline(api.Outline, api.RenderRequest) (api.Bitmap, error) {
	return nil, nil
}

func TestSFNT_2A5_SystemSetGlyphRendererClearsLoadedMetrics(t *testing.T) {
	fontBytes := buildMinimalTTFWithSquareGlyph(t, 1000, 50, 0, 500, 600, 600)
	sys := core.NewSystemWithServices(nil, nil, nil)
	sys.SetGlyphRenderer(&testStubGlyphRenderer{subpixel: false})

	loaded, err := NewLoader(sys).LoadFace(core.NewMemoryStream(fontBytes))
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face := loaded.(*Face)
	if err := face.SetPixelSizes(20, 20); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}

	// Prime sysGensInitialized via LoadGlyph, then inject a synthetic loadedMetrics override.
	if _, err := face.LoadGlyph(0, api.LoadDefault); err != nil {
		t.Fatalf("LoadGlyph failed: %v", err)
	}
	face.rememberLoadedMetrics(0, glyphMetrics26Dot6{advance: 9999, lsb: 111})
	if adv, _, err := face.GetGlyphMetrics(0); err != nil || adv != 9999 {
		t.Fatalf("GetGlyphMetrics before renderer swap = (%d, %v), want (9999, nil)", adv, err)
	}

	// Swapping renderer on System must invalidate f.loadedMetrics immediately!
	sys.SetGlyphRenderer(&testStubGlyphRenderer{subpixel: true})
	advAfter, _, err := face.GetGlyphMetrics(0)
	if err != nil {
		t.Fatalf("GetGlyphMetrics after renderer swap failed: %v", err)
	}
	if advAfter == 9999 {
		t.Fatal("GetGlyphMetrics returned stale loadedMetrics after System.SetGlyphRenderer")
	}
	if face.loadedMetrics != nil {
		t.Fatal("expected face.loadedMetrics to be cleared after System.SetGlyphRenderer")
	}

	// Also verify LoadGlyph path clears loadedMetrics when System.SetGlyphRenderer changes.
	face.rememberLoadedMetrics(0, glyphMetrics26Dot6{advance: 8888, lsb: 222})
	sys.SetGlyphRenderer(&testStubGlyphRenderer{subpixel: false})
	if _, err := face.LoadGlyph(1, api.LoadNoHinting); err != nil {
		t.Fatalf("LoadGlyph(1) after renderer swap failed: %v", err)
	}
	if _, stale := face.loadedMetrics[0]; stale {
		t.Fatal("expected LoadGlyph to clear stale loadedMetrics[0] after System.SetGlyphRenderer")
	}
}
