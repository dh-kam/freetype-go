package layout

import (
	"encoding/binary"
	"sync"
	"testing"
)

func TestParseGSUB(t *testing.T) {
	data := make([]byte, 40)
	// Version 1.0
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 0)
	// Offsets
	binary.BigEndian.PutUint16(data[4:6], 10)  // ScriptList
	binary.BigEndian.PutUint16(data[6:8], 18)  // FeatureList
	binary.BigEndian.PutUint16(data[8:10], 26) // LookupList

	// ScriptList at 10: 1 script, tag 'dflt', offset 10 (from ScriptList start = 20)
	binary.BigEndian.PutUint16(data[10:12], 1)
	binary.BigEndian.PutUint32(data[12:16], 0x64666C74)
	binary.BigEndian.PutUint16(data[16:18], 10)

	// FeatureList at 18: 1 feature, tag 'test', offset 10 (from FeatureList start = 28)
	binary.BigEndian.PutUint16(data[18:20], 1)
	binary.BigEndian.PutUint32(data[20:24], 0x74657374)
	binary.BigEndian.PutUint16(data[24:26], 10)

	// LookupList at 26: 1 lookup, offset 4 (from LookupList start = 30)
	binary.BigEndian.PutUint16(data[26:28], 1)
	binary.BigEndian.PutUint16(data[28:30], 4)

	// LookupTable at 30
	binary.BigEndian.PutUint16(data[30:32], 1) // Type 1
	binary.BigEndian.PutUint16(data[32:34], 0) // Flag
	binary.BigEndian.PutUint16(data[34:36], 0) // SubtableCount

	gsub, err := ParseGSUB(data)
	if err != nil {
		t.Fatalf("ParseGSUB failed: %v", err)
	}

	if gsub.VersionMajor != 1 || gsub.VersionMinor != 0 {
		t.Errorf("expected version 1.0, got %d.%d", gsub.VersionMajor, gsub.VersionMinor)
	}

	if len(gsub.ScriptList.Scripts) != 1 {
		t.Errorf("expected 1 script, got %d", len(gsub.ScriptList.Scripts))
	}
	if gsub.ScriptList.Scripts[0].Tag != 0x64666C74 {
		t.Errorf("expected 'dflt' tag, got 0x%08X", gsub.ScriptList.Scripts[0].Tag)
	}

	if len(gsub.FeatureList.Features) != 1 {
		t.Errorf("expected 1 feature, got %d", len(gsub.FeatureList.Features))
	}
	if gsub.FeatureList.Features[0].Tag != 0x74657374 {
		t.Errorf("expected 'test' tag, got 0x%08X", gsub.FeatureList.Features[0].Tag)
	}

	if len(gsub.LookupList.Lookups) != 1 {
		t.Errorf("expected 1 lookup, got %d", len(gsub.LookupList.Lookups))
	}
}

func TestParseGPOS(t *testing.T) {
	data := make([]byte, 40)
	// Version 1.0
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 0)
	// Offsets
	binary.BigEndian.PutUint16(data[4:6], 10)
	binary.BigEndian.PutUint16(data[6:8], 18)
	binary.BigEndian.PutUint16(data[8:10], 26)

	// ScriptList at 10
	binary.BigEndian.PutUint16(data[10:12], 1)
	binary.BigEndian.PutUint32(data[12:16], 0x64666C74)
	binary.BigEndian.PutUint16(data[16:18], 10)

	// FeatureList at 18
	binary.BigEndian.PutUint16(data[18:20], 1)
	binary.BigEndian.PutUint32(data[20:24], 0x74657374)
	binary.BigEndian.PutUint16(data[24:26], 10)

	// LookupList at 26
	binary.BigEndian.PutUint16(data[26:28], 1)
	binary.BigEndian.PutUint16(data[28:30], 4)

	// LookupTable at 30
	binary.BigEndian.PutUint16(data[30:32], 2) // Type 2 (Pair Adjustment)
	binary.BigEndian.PutUint16(data[32:34], 0)
	binary.BigEndian.PutUint16(data[34:36], 0)

	gpos, err := ParseGPOS(data)
	if err != nil {
		t.Fatalf("ParseGPOS failed: %v", err)
	}

	if gpos.VersionMajor != 1 || gpos.VersionMinor != 0 {
		t.Errorf("expected version 1.0, got %d.%d", gpos.VersionMajor, gpos.VersionMinor)
	}
}

func TestValueRecordSizeAndNilParse(t *testing.T) {
	format := uint16(0x0005) // XPlacement + XAdvance
	if got := ValueRecordSize(format); got != 4 {
		t.Fatalf("expected ValueRecord size 4, got %d", got)
	}

	vr, size := ParseValueRecord(nil, format)
	if size != 4 {
		t.Fatalf("expected nil ParseValueRecord size 4, got %d", size)
	}
	if vr != (ValueRecord{}) {
		t.Fatalf("expected empty ValueRecord for nil data, got %+v", vr)
	}

	data := []byte{0x00, 0x09}
	vr, size = ParseValueRecord(data, format)
	if size != 4 {
		t.Fatalf("expected short ParseValueRecord size 4, got %d", size)
	}
	if vr.XPlacement != 9 || vr.XAdvance != 0 {
		t.Fatalf("unexpected short ValueRecord parse: %+v", vr)
	}
}

func TestParseLookupTableWithMarkFilteringSet(t *testing.T) {
	data := make([]byte, 10)
	binary.BigEndian.PutUint16(data[0:2], 4)
	binary.BigEndian.PutUint16(data[2:4], lookupFlagUseMarkFilteringSet)
	binary.BigEndian.PutUint16(data[4:6], 1)
	binary.BigEndian.PutUint16(data[6:8], 10)
	binary.BigEndian.PutUint16(data[8:10], 3)

	lookup, err := ParseLookupTable(data, 0)
	if err != nil {
		t.Fatalf("ParseLookupTable failed: %v", err)
	}
	if lookup.MarkFilteringSet != 3 {
		t.Fatalf("expected mark filtering set 3, got %d", lookup.MarkFilteringSet)
	}
}

func TestLayoutParsersRejectTruncatedCountRecords(t *testing.T) {
	tests := map[string]func() error{
		"script list": func() error {
			_, err := ParseScriptList([]byte{
				0x00, 0x01,
				0x64, 0x66,
			}, 0)
			return err
		},
		"feature list": func() error {
			_, err := ParseFeatureList([]byte{
				0x00, 0x01,
				0x74, 0x65, 0x73,
			}, 0)
			return err
		},
		"lookup list": func() error {
			_, err := ParseLookupList([]byte{0x00, 0x02, 0x00, 0x04}, 0)
			return err
		},
		"lookup table": func() error {
			_, err := ParseLookupTable([]byte{
				0x00, 0x01,
				0x00, 0x00,
				0x00, 0x01,
			}, 0)
			return err
		},
		"coverage format 1": func() error {
			_, err := ParseCoverage([]byte{
				0x00, 0x01,
				0x00, 0x02,
				0x00, 0x05,
			}, 0)
			return err
		},
		"coverage format 2": func() error {
			_, err := ParseCoverage([]byte{
				0x00, 0x02,
				0x00, 0x01,
				0x00, 0x01,
				0x00, 0x02,
			}, 0)
			return err
		},
		"class definition format 1": func() error {
			_, err := ParseClassDef([]byte{
				0x00, 0x01,
				0x00, 0x14,
				0x00, 0x02,
				0x00, 0x01,
			}, 0)
			return err
		},
		"class definition format 2": func() error {
			_, err := ParseClassDef([]byte{
				0x00, 0x02,
				0x00, 0x01,
				0x00, 0x14,
				0x00, 0x15,
			}, 0)
			return err
		},
	}

	for name, fn := range tests {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("parser panicked: %v", r)
				}
			}()
			if err := fn(); err == nil {
				t.Fatalf("expected malformed table error")
			}
		})
	}
}

func TestBinarySearchCoverageClassDefAndPairPos(t *testing.T) {
	// CoverageFormat1 with 4096 sorted glyphs (even glyph IDs 10, 12, ..., 8200)
	const n = 4096
	cov1Data := make([]byte, 4+n*2)
	binary.BigEndian.PutUint16(cov1Data[0:2], 1)
	binary.BigEndian.PutUint16(cov1Data[2:4], n)
	for i := 0; i < n; i++ {
		binary.BigEndian.PutUint16(cov1Data[4+i*2:6+i*2], uint16(10+i*2))
	}
	cov1, err := ParseCoverage(cov1Data, 0)
	if err != nil {
		t.Fatalf("ParseCoverage Format 1: %v", err)
	}
	if got := cov1.GetIndex(10); got != 0 {
		t.Fatalf("cov1.GetIndex(10) = %d, want 0", got)
	}
	if got := cov1.GetIndex(10 + 2048*2); got != 2048 {
		t.Fatalf("cov1.GetIndex(mid) = %d, want 2048", got)
	}
	if got := cov1.GetIndex(10 + (n-1)*2); got != n-1 {
		t.Fatalf("cov1.GetIndex(end) = %d, want %d", got, n-1)
	}
	for _, miss := range []int{-1, 0, 9, 11, 10 + 100*2 + 1, 10 + n*2, 70000} {
		if got := cov1.GetIndex(miss); got != -1 {
			t.Fatalf("cov1.GetIndex(%d) = %d, want -1", miss, got)
		}
	}

	// CoverageFormat2 with 1000 sorted ranges: [i*10, i*10+4] with startCovIdx = i*5
	const numRanges = 1000
	cov2Data := make([]byte, 4+numRanges*6)
	binary.BigEndian.PutUint16(cov2Data[0:2], 2)
	binary.BigEndian.PutUint16(cov2Data[2:4], numRanges)
	for i := 0; i < numRanges; i++ {
		off := 4 + i*6
		binary.BigEndian.PutUint16(cov2Data[off:off+2], uint16(i*10))
		binary.BigEndian.PutUint16(cov2Data[off+2:off+4], uint16(i*10+4))
		binary.BigEndian.PutUint16(cov2Data[off+4:off+6], uint16(i*5))
	}
	cov2, err := ParseCoverage(cov2Data, 0)
	if err != nil {
		t.Fatalf("ParseCoverage Format 2: %v", err)
	}
	if got := cov2.GetIndex(0); got != 0 {
		t.Fatalf("cov2.GetIndex(0) = %d, want 0", got)
	}
	if got := cov2.GetIndex(500*10 + 3); got != 500*5+3 {
		t.Fatalf("cov2.GetIndex(5003) = %d, want %d", got, 500*5+3)
	}
	if got := cov2.GetIndex(999*10 + 4); got != 999*5+4 {
		t.Fatalf("cov2.GetIndex(end) = %d, want %d", got, 999*5+4)
	}
	for _, miss := range []int{-1, 5, 500*10 + 7, 10000, 70000} {
		if got := cov2.GetIndex(miss); got != -1 {
			t.Fatalf("cov2.GetIndex(%d) = %d, want -1", miss, got)
		}
	}

	// ClassDefFormat2 with 1000 sorted ranges: [i*10, i*10+4] -> class (i%7)+1
	cd2Data := make([]byte, 4+numRanges*6)
	binary.BigEndian.PutUint16(cd2Data[0:2], 2)
	binary.BigEndian.PutUint16(cd2Data[2:4], numRanges)
	for i := 0; i < numRanges; i++ {
		off := 4 + i*6
		binary.BigEndian.PutUint16(cd2Data[off:off+2], uint16(i*10))
		binary.BigEndian.PutUint16(cd2Data[off+2:off+4], uint16(i*10+4))
		binary.BigEndian.PutUint16(cd2Data[off+4:off+6], uint16((i%7)+1))
	}
	cd2, err := ParseClassDef(cd2Data, 0)
	if err != nil {
		t.Fatalf("ParseClassDef Format 2: %v", err)
	}
	if got := cd2.GetClass(0); got != 1 {
		t.Fatalf("cd2.GetClass(0) = %d, want 1", got)
	}
	if got := cd2.GetClass(500*10 + 2); got != (500%7)+1 {
		t.Fatalf("cd2.GetClass(5002) = %d, want %d", got, (500%7)+1)
	}
	for _, miss := range []int{-1, 6, 500*10 + 9, 10000, 70000} {
		if got := cd2.GetClass(miss); got != 0 {
			t.Fatalf("cd2.GetClass(%d) = %d, want 0", miss, got)
		}
	}

	// Unsorted fallback test for CoverageFormat1
	unsortedCov1Data := []byte{0, 1, 0, 3, 0, 50, 0, 10, 0, 30}
	uc1, err := ParseCoverage(unsortedCov1Data, 0)
	if err != nil {
		t.Fatalf("ParseCoverage unsorted: %v", err)
	}
	if uc1.GetIndex(50) != 0 || uc1.GetIndex(10) != 1 || uc1.GetIndex(30) != 2 || uc1.GetIndex(20) != -1 {
		t.Fatalf("unsorted CoverageFormat1 fallback failed")
	}

	// PairPos Format 1 with 1000 sorted PairValueRecords
	const pairCount = 1000
	pairData := make([]byte, 32+2+pairCount*4)
	// PairPos Format 1 at 0: cov at 12, valFormat1=0x0004 (XAdvance), valFormat2=0, pairSetCount=1, pairSetOff=20
	binary.BigEndian.PutUint16(pairData[0:2], 1)
	binary.BigEndian.PutUint16(pairData[2:4], 12)
	binary.BigEndian.PutUint16(pairData[4:6], 0x0004)
	binary.BigEndian.PutUint16(pairData[6:8], 0)
	binary.BigEndian.PutUint16(pairData[8:10], 1)
	binary.BigEndian.PutUint16(pairData[10:12], 20)
	putCoverageFormat1(pairData, 12, 100)
	// PairSet at 20
	binary.BigEndian.PutUint16(pairData[20:22], pairCount)
	for i := 0; i < pairCount; i++ {
		rec := 22 + i*4
		binary.BigEndian.PutUint16(pairData[rec:rec+2], uint16(1000+i*2))
		delta := int16(-(i + 1))
		binary.BigEndian.PutUint16(pairData[rec+2:rec+4], uint16(delta))
	}
	gpos := &GPOS{Data: pairData}
	pairLookup := &LookupTable{Type: 2, SubtableOffsets: []uint16{0}}
	for _, idx := range []int{0, 1, 499, 999} {
		pos := make([]GlyphPosition, 2)
		gpos.applyLookupDetailed(pairLookup, []int{100, 1000 + idx*2}, pos)
		if pos[0].XAdvance != int32(-(idx + 1)) {
			t.Fatalf("PairPos binary search idx=%d: got %d, want %d", idx, pos[0].XAdvance, -(idx + 1))
		}
	}
	// Missing second glyph
	posMiss := make([]GlyphPosition, 2)
	gpos.applyLookupDetailed(pairLookup, []int{100, 1000 + 499*2 + 1}, posMiss)
	if posMiss[0].XAdvance != 0 {
		t.Fatalf("PairPos binary search missing glyph got %d, want 0", posMiss[0].XAdvance)
	}
}

func TestLayoutConcurrentShapingRaceFree(t *testing.T) {
	font := loadTestWOFF2Font(t, "../wasm/fonts/FiraCode-Regular.woff2")
	samples := []string{
		"const fn = (a, b) => a + b;",
		"a != b && c === d -> e <= f >= g",
		"a !== b || c == d <-> e ==> f => g",
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for iter := 0; iter < 50; iter++ {
				text := samples[(id+iter)%len(samples)]
				gids, advs := font.shape(text)
				if len(gids) == 0 || len(gids) != len(advs) {
					t.Errorf("unexpected shape result len: %d vs %d", len(gids), len(advs))
					return
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestGSUBCollectOutputGlyphsForScripts(t *testing.T) {
	tag := func(s string) uint32 {
		return uint32(s[0])<<24 | uint32(s[1])<<16 | uint32(s[2])<<8 | uint32(s[3])
	}

	// 1. Subsetted Noto Sans retains a `cyrl` GSUB script record pointing at shared
	// ligature lookups (e.g. "ff"), which FreeType classifies before `latn`.
	noto := loadTestWOFF2Font(t, "../wasm/fonts/NotoSans-Regular.woff2")
	cyrlOut := noto.gsub.CollectOutputGlyphsForScripts([]uint32{tag("cyrl")})
	if len(cyrlOut) == 0 {
		t.Fatal("expected NotoSans `cyrl` GSUB script to report output glyphs")
	}
	if arabOut := noto.gsub.CollectOutputGlyphsForScripts([]uint32{tag("arab")}); len(arabOut) != 0 {
		t.Fatalf("expected NotoSans `arab` output glyphs to be empty, got %d", len(arabOut))
	}

	// 2. CaskaydiaMono Nerd Font includes full Arabic shaping lookups under `arab`.
	nerd := loadTestWOFF2Font(t, "../wasm/fonts/CaskaydiaMonoNerdFont-Regular.woff2")
	nerdArab := nerd.gsub.CollectOutputGlyphsForScripts([]uint32{tag("arab")})
	if len(nerdArab) < 50 {
		t.Fatalf("expected CaskaydiaMono Nerd `arab` GSUB output glyphs >= 50, got %d", len(nerdArab))
	}
}

func TestGSUBDirectionalRtlaFeature(t *testing.T) {
	meslo := loadTestWOFF2Font(t, "../wasm/fonts/MesloLGSNerdFont-Regular.woff2")
	openGID := int(meslo.cmap['('])
	closeGID := int(meslo.cmap[')'])
	if openGID == 0 || closeGID == 0 {
		t.Fatal("expected MesloLGS to map '(' and ')'")
	}
	ltrOut, _ := meslo.gsub.SubstituteRunDetailed([]int{openGID}, 0, DirLTR, nil)
	if len(ltrOut) != 1 || ltrOut[0] != openGID {
		t.Fatalf("LTR rtla unexpectedly modified '(': got %v, want [%d]", ltrOut, openGID)
	}
	rtlOut, _ := meslo.gsub.SubstituteRunDetailed([]int{openGID}, 0, DirRTL, nil)
	if len(rtlOut) != 1 || rtlOut[0] != closeGID {
		t.Fatalf("RTL rtla did not substitute '(' -> ')': got %v, want [%d]", rtlOut, closeGID)
	}
}

func BenchmarkCoverageFormat1GetIndex(b *testing.B) {
	const n = 4096
	glyphs := make([]uint16, n)
	for i := 0; i < n; i++ {
		glyphs[i] = uint16(i * 2)
	}
	cov := &CoverageFormat1{Glyphs: glyphs}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = cov.GetIndex((i % n) * 2)
	}
}

func BenchmarkFiraCodeShapeCached(b *testing.B) {
	font := loadTestWOFF2Font(&testing.T{}, "../wasm/fonts/FiraCode-Regular.woff2")
	text := "a !== b || c == d <-> e ==> f => g && x <= y >= z"
	// Warm up
	_, _ = font.shape(text)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = font.shape(text)
	}
}
