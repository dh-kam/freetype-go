package helper

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/dh-kam/freetype-go/core"
)

func TestDecodeWOFF_HighNumTablesNoUint16OverflowPanic(t *testing.T) {
	// numTables = 3277 previously overflowed uint16(i*20) at i=3276 (offset+16 wrapped to 0),
	// causing an immediate slice bounds panic.
	const numTables = 3277
	totalLen := 44 + numTables*20
	buf := make([]byte, totalLen)
	binary.BigEndian.PutUint32(buf[0:4], 0x774F4646) // "wOFF"
	binary.BigEndian.PutUint32(buf[4:8], 0x00010000)
	binary.BigEndian.PutUint32(buf[8:12], uint32(totalLen))
	binary.BigEndian.PutUint16(buf[12:14], numTables)
	binary.BigEndian.PutUint16(buf[14:16], 0)
	binary.BigEndian.PutUint32(buf[16:20], 12+numTables*16)

	_, err := DecodeWOFF(core.NewMemoryStream(buf))
	if err == nil {
		t.Fatal("expected DecodeWOFF to reject WOFF with 3277 tables")
	}
}

func TestDecodeWOFF2_TTCCumulativeDecodedBudgetEnforced(t *testing.T) {
	// Verify cumulative budget tracking directly across multiple glyf/loca reconstructions.
	transformed := testWOFF2TransformedSimpleGlyf()
	var cumulative uint64 = uint64(maxDecodedFontSize) - 8
	if _, _, err := reconstructWOFF2GlyfLocaWithBudget(transformed, 4, &cumulative); err == nil {
		t.Fatal("expected reconstructWOFF2GlyfLocaWithBudget to reject table pushing cumulative size over maxDecodedFontSize")
	}

	// Build a real Brotli-compressed WOFF2 TTC with 3 transformed glyf/loca pairs,
	// each expanding to ~24MB (individually < 64MB, cumulatively ~72MB > 64MB).
	bigGlyf, locaLen := buildLargeTestWOFF2TransformedGlyf(t, 800, 10000) // ~24MB reconstructed glyf
	var directory bytes.Buffer
	// 3 pairs of (glyf, loca) = 6 tables
	for i := 0; i < 3; i++ {
		directory.WriteByte(10) // tagGlyf, transformVersion=0
		directory.Write(testBase128(24 << 20))
		directory.Write(testBase128(uint32(len(bigGlyf))))
		directory.WriteByte(11) // tagLoca, transformVersion=0
		directory.Write(testBase128(locaLen))
		directory.Write(testBase128(0))
	}
	// Collection directory: version 1.0, 3 fonts each referencing its own glyf+loca pair
	binary.Write(&directory, binary.BigEndian, uint32(0x00010000))
	directory.Write(testUInt255(3)) // numFonts
	for i := 0; i < 3; i++ {
		directory.Write(testUInt255(2)) // 2 tables per font
		binary.Write(&directory, binary.BigEndian, uint32(0x00010000))
		directory.Write(testUInt255(uint16(i * 2)))
		directory.Write(testUInt255(uint16(i*2 + 1)))
	}

	var payload bytes.Buffer
	for i := 0; i < 3; i++ {
		payload.Write(bigGlyf)
	}

	woff2 := testWOFF2CollectionWithDirectoryAndPayload(t, 6, directory.Bytes(), payload.Bytes())
	// Ensure header totalSfntSize fits under maxDecodedFontSize so DecodeWOFF2 reaches reconstruction.
	binary.BigEndian.PutUint32(woff2[16:20], 1024)

	_, err := DecodeWOFF2(core.NewMemoryStream(woff2))
	if err == nil {
		t.Fatal("expected DecodeWOFF2 to reject TTC whose cumulative reconstructed glyf tables exceed 64MB")
	}
	if !strings.Contains(err.Error(), "too large") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func buildLargeTestWOFF2TransformedGlyf(t *testing.T, numGlyphs, pointsPerGlyph int) ([]byte, uint32) {
	t.Helper()
	var nContour, nPoints, flags, glyph, bbox bytes.Buffer
	bboxBitmapLen := ((numGlyphs + 31) >> 5) << 2
	bbox.Write(make([]byte, bboxBitmapLen))

	flagChunk := bytes.Repeat([]byte{20}, pointsPerGlyph)
	glyphChunk := bytes.Repeat([]byte{0x00}, pointsPerGlyph)

	for g := 0; g < numGlyphs; g++ {
		binary.Write(&nContour, binary.BigEndian, uint16(1))
		nPoints.Write(testUInt255(uint16(pointsPerGlyph)))
		flags.Write(flagChunk)
		glyph.Write(glyphChunk)
		glyph.WriteByte(0) // 0 instruction bytes
	}

	var out bytes.Buffer
	binary.Write(&out, binary.BigEndian, uint16(0))         // reserved
	binary.Write(&out, binary.BigEndian, uint16(0))         // optionFlags
	binary.Write(&out, binary.BigEndian, uint16(numGlyphs)) // numGlyphs
	binary.Write(&out, binary.BigEndian, uint16(1))         // indexFormat=1 (long loca)
	binary.Write(&out, binary.BigEndian, uint32(nContour.Len()))
	binary.Write(&out, binary.BigEndian, uint32(nPoints.Len()))
	binary.Write(&out, binary.BigEndian, uint32(flags.Len()))
	binary.Write(&out, binary.BigEndian, uint32(glyph.Len()))
	binary.Write(&out, binary.BigEndian, uint32(0)) // compositeStream
	binary.Write(&out, binary.BigEndian, uint32(bbox.Len()))
	binary.Write(&out, binary.BigEndian, uint32(0)) // instructionStream
	out.Write(nContour.Bytes())
	out.Write(nPoints.Bytes())
	out.Write(flags.Bytes())
	out.Write(glyph.Bytes())
	out.Write(bbox.Bytes())

	return out.Bytes(), uint32((numGlyphs + 1) * 4)
}

func TestExtractWindowsFNT_PETruncatedOptionalHeaderNoPanic(t *testing.T) {
	cases := []struct {
		name          string
		optHeaderSize uint16
		magic         uint16
		numRVA        uint32
	}{
		{name: "zero_opt_header", optHeaderSize: 0},
		{name: "1_byte_opt_header", optHeaderSize: 1},
		{name: "pe32_truncated_before_numRva", optHeaderSize: 50, magic: 0x10B},
		{name: "pe32_truncated_before_resDir", optHeaderSize: 115, magic: 0x10B, numRVA: 16},
		{name: "pe32plus_truncated_before_numRva", optHeaderSize: 100, magic: 0x20B},
		{name: "pe32plus_truncated_before_resDir", optHeaderSize: 131, magic: 0x20B, numRVA: 16},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			buf := make([]byte, 256)
			buf[0], buf[1] = 'M', 'Z'
			binary.LittleEndian.PutUint32(buf[0x3C:0x40], 64)
			copy(buf[64:68], []byte{'P', 'E', 0, 0})
			binary.LittleEndian.PutUint16(buf[70:72], 1)                // numSections
			binary.LittleEndian.PutUint16(buf[84:86], tc.optHeaderSize) // optHeaderSize
			if tc.optHeaderSize >= 2 {
				binary.LittleEndian.PutUint16(buf[88:90], tc.magic)
			}
			if tc.magic == 0x10B && tc.optHeaderSize >= 96 {
				binary.LittleEndian.PutUint32(buf[88+92:88+96], tc.numRVA)
			}
			if tc.magic == 0x20B && tc.optHeaderSize >= 112 {
				binary.LittleEndian.PutUint32(buf[88+108:88+112], tc.numRVA)
			}

			if _, err := ExtractWindowsFNT(core.NewMemoryStream(buf)); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestExtractMacDFONT_Rejects4GBResourceAllocation(t *testing.T) {
	data := buildMockDFONT()
	// Forge resDataLen at dataOffset (16) to 0xFFFFFFFF (4GB) in a tiny 100-byte stream.
	binary.BigEndian.PutUint32(data[16:20], 0xFFFFFFFF)

	if _, err := ExtractMacDFONT(core.NewMemoryStream(data)); err == nil {
		t.Fatal("expected ExtractMacDFONT to reject 4GB resource length")
	}
}

func TestExtractWindowsFNT_NERejects4GBAndHugeShift(t *testing.T) {
	t.Run("data_exceeds_stream", func(t *testing.T) {
		data := buildMockNE()
		// Set alignShift = 16 and dataLen = 0xFFFF -> 0xFFFF << 16 ≈ 4GB
		binary.LittleEndian.PutUint16(data[80:82], 16)
		binary.LittleEndian.PutUint16(data[90:92], 0)
		binary.LittleEndian.PutUint16(data[92:94], 0xFFFF)

		if _, err := ExtractWindowsFNT(core.NewMemoryStream(data)); err == nil {
			t.Fatal("expected extractNE to reject 4GB resource allocation")
		}
	})

	t.Run("huge_shift_overflow", func(t *testing.T) {
		data := buildMockNE()
		binary.LittleEndian.PutUint16(data[80:82], 40)

		if _, err := ExtractWindowsFNT(core.NewMemoryStream(data)); err == nil {
			t.Fatal("expected extractNE to reject invalid alignment shift")
		}
	})
}

func TestExtractWindowsFNT_PERejects4GBAndCyclicAmplification(t *testing.T) {
	t.Run("4gb_resource_size", func(t *testing.T) {
		data := buildMockPE()
		resOffset := 512
		dataEntryOffset := resOffset + 72
		binary.LittleEndian.PutUint32(data[dataEntryOffset+4:dataEntryOffset+8], 0xFFFFFFFF)

		if _, err := ExtractWindowsFNT(core.NewMemoryStream(data)); err == nil {
			t.Fatal("expected extractPE to reject 4GB resource size")
		}
	})

	t.Run("cyclic_directory_offsets", func(t *testing.T) {
		data := buildMockPE()
		resOffset := 512
		// Point root entry back to root directory itself (offset 0 with subdir bit set)
		binary.LittleEndian.PutUint32(data[resOffset+20:resOffset+24], 0x80000000)

		if _, err := ExtractWindowsFNT(core.NewMemoryStream(data)); err == nil {
			t.Fatal("expected extractPE to reject cyclic resource directory without extracting")
		}
	})

	t.Run("self_referencing_type_to_lang_dir", func(t *testing.T) {
		data := buildMockPE()
		resOffset := 512
		typeOffset := resOffset + 24
		// Point type entry back to typeOffset itself (0x80000018)
		binary.LittleEndian.PutUint32(data[typeOffset+20:typeOffset+24], 0x80000018)

		if _, err := ExtractWindowsFNT(core.NewMemoryStream(data)); err == nil {
			t.Fatal("expected extractPE to reject self-referencing type->lang directory")
		}
	})
}

func TestDecodeWOFF2_C10TableCapDuplicateTagsCollectionCapAndRepeatO1(t *testing.T) {
	t.Run("numTables_cap", func(t *testing.T) {
		buf := make([]byte, 48)
		binary.BigEndian.PutUint32(buf[0:4], 0x774F4632) // "wOF2"
		binary.BigEndian.PutUint32(buf[4:8], 0x00010000)
		binary.BigEndian.PutUint32(buf[8:12], uint32(len(buf)))
		binary.BigEndian.PutUint16(buf[12:14], maxWOFFTables+1)
		if _, err := DecodeWOFF2(core.NewMemoryStream(buf)); err == nil || !strings.Contains(err.Error(), "too many tables") {
			t.Fatalf("expected too many tables error, got: %v", err)
		}
	})

	t.Run("duplicate_tags_rejected_during_directory_parse", func(t *testing.T) {
		// Two identical 'head' table directory entries in non-collection WOFF2
		// with bogus compressed payload (must reject duplicate before decompression).
		var dir bytes.Buffer
		dir.WriteByte(1) // tagHead
		dir.Write(testBase128(54))
		dir.WriteByte(1) // duplicate tagHead
		dir.Write(testBase128(54))

		buf := make([]byte, 48+dir.Len())
		binary.BigEndian.PutUint32(buf[0:4], 0x774F4632)
		binary.BigEndian.PutUint32(buf[4:8], 0x00010000)
		binary.BigEndian.PutUint32(buf[8:12], uint32(len(buf)))
		binary.BigEndian.PutUint16(buf[12:14], 2)
		copy(buf[48:], dir.Bytes())

		if _, err := DecodeWOFF2(core.NewMemoryStream(buf)); err == nil || !strings.Contains(err.Error(), "duplicate WOFF2 table") {
			t.Fatalf("expected duplicate WOFF2 table error, got: %v", err)
		}
	})

	t.Run("collection_numFonts_cap", func(t *testing.T) {
		var dir bytes.Buffer
		binary.Write(&dir, binary.BigEndian, uint32(0x00010000))
		dir.Write(testUInt255(maxWOFF2CollectionFonts + 1))
		if _, err := readWOFF2CollectionDirectory(&dir, make([]woff2TableEntry, 4)); err == nil || !strings.Contains(err.Error(), "too many fonts") {
			t.Fatalf("expected too many fonts error, got: %v", err)
		}
	})

	t.Run("simple_glyph_flagRepeat_O1_validation", func(t *testing.T) {
		// 1 contour, endPt=65534 (65535 points), 0 instructions.
		// Repeat flag 0x38 (flagRepeat | flagThisXIsSame | flagThisYIsSame -> 0 coord bytes per point).
		// 65535 = 256*255 + 255 -> 255 chunks of (0x38, 255) + 1 chunk of (0x38, 254) = 512 bytes.
		var g bytes.Buffer
		appendInt16(&g, 1)      // nContours
		appendInt16(&g, 0)      // xMin
		appendInt16(&g, 0)      // yMin
		appendInt16(&g, 0)      // xMax
		appendInt16(&g, 0)      // yMax
		appendUint16(&g, 65534) // endPtsOfContours[0]
		appendUint16(&g, 0)     // instructionLength
		for i := 0; i < 255; i++ {
			g.Write([]byte{0x38, 255}) // 256 points each
		}
		g.Write([]byte{0x38, 254}) // 255 points -> total 65535
		if err := validateWOFF2SimpleGlyph(g.Bytes(), 1); err != nil {
			t.Fatalf("valid repeated simple glyph failed: %v", err)
		}

		// Now claim 2 bytes per point via 0x08 (flagRepeat, 2-byte X + 2-byte Y = 4 bytes/pt) with no coords -> must fail fast.
		var bad bytes.Buffer
		appendInt16(&bad, 1)
		appendInt16(&bad, 0)
		appendInt16(&bad, 0)
		appendInt16(&bad, 0)
		appendInt16(&bad, 0)
		appendUint16(&bad, 65534)
		appendUint16(&bad, 0)
		bad.Write([]byte{0x08, 255})
		if err := validateWOFF2SimpleGlyph(bad.Bytes(), 1); err == nil {
			t.Fatal("expected truncated repeat coordinates to fail")
		}
	})
}

func TestContainers_H14DirectoryEntryLimitsAndDedup(t *testing.T) {
	t.Run("dfont_type_count_exceeds_limit", func(t *testing.T) {
		const numTypes = maxContainerDirEntries + 2
		typeListOff := 46 // mapOffset(16) + 30
		buf := make([]byte, typeListOff+2+numTypes*8)
		binary.BigEndian.PutUint32(buf[0:4], 16) // dataOffset
		binary.BigEndian.PutUint32(buf[4:8], 16) // mapOffset
		binary.BigEndian.PutUint16(buf[16+24:16+26], 30)
		binary.BigEndian.PutUint16(buf[typeListOff:typeListOff+2], uint16(numTypes-1))
		if _, err := ExtractMacDFONT(core.NewMemoryStream(buf)); err == nil || !strings.Contains(err.Error(), "entry limit") {
			t.Fatalf("expected DFONT directory entry limit error, got: %v", err)
		}
	})

	t.Run("ne_outer_type_loop_exceeds_limit", func(t *testing.T) {
		const numTypes = maxContainerDirEntries + 2
		// DOS(64) + NE(64) + alignShift(2) + numTypes*8 + terminator(2)
		rsBase := 128
		buf := make([]byte, rsBase+2+numTypes*8+2)
		buf[0], buf[1] = 'M', 'Z'
		binary.LittleEndian.PutUint32(buf[0x3C:0x40], 64)
		buf[64], buf[65] = 'N', 'E'
		binary.LittleEndian.PutUint16(buf[64+0x24:64+0x26], 64) // rsOffset = 64 -> rsBase = 128
		// Write numTypes non-zero type records each with resCount=0
		for i := 0; i < numTypes; i++ {
			off := rsBase + 2 + i*8
			binary.LittleEndian.PutUint16(buf[off:off+2], 0x8001) // non-font type, resCount=0
		}
		if _, err := ExtractWindowsFNT(core.NewMemoryStream(buf)); err == nil || !strings.Contains(err.Error(), "entry limit") {
			t.Fatalf("expected NE outer loop directory entry limit error, got: %v", err)
		}
	})
}

type zeroProgressReader struct{}

func (zeroProgressReader) Read([]byte) (int, error) { return 0, nil }

func TestHelper_M06L06NilGuardsReadExactAndEmptyWOFF2Glyf(t *testing.T) {
	t.Run("nil_stream_guards", func(t *testing.T) {
		if _, err := NewGzipStream(nil); err == nil {
			t.Fatal("NewGzipStream(nil) should fail")
		}
		if _, err := NewBzip2Stream(nil); err == nil {
			t.Fatal("NewBzip2Stream(nil) should fail")
		}
		if _, err := NewZlibStream(nil); err == nil {
			t.Fatal("NewZlibStream(nil) should fail")
		}
		if _, err := ExtractMacDFONT(nil); err == nil {
			t.Fatal("ExtractMacDFONT(nil) should fail")
		}
		if _, err := ExtractWindowsFNT(nil); err == nil {
			t.Fatal("ExtractWindowsFNT(nil) should fail")
		}
		if _, err := DecodeWOFF(nil); err == nil {
			t.Fatal("DecodeWOFF(nil) should fail")
		}
		if _, err := DecodeWOFF2(nil); err == nil {
			t.Fatal("DecodeWOFF2(nil) should fail")
		}
		if _, err := DecodeWOFFIfNeeded(nil); err == nil {
			t.Fatal("DecodeWOFFIfNeeded(nil) should fail")
		}
	})

	t.Run("readExactLimited_bounds_and_zero_reads", func(t *testing.T) {
		if _, err := readExactLimited(bytes.NewReader(nil), maxDecodedFontSize+1); err == nil {
			t.Fatal("expected readExactLimited > maxDecodedFontSize to fail")
		}
		if _, err := readExactLimited(zeroProgressReader{}, 16); !errors.Is(err, io.ErrNoProgress) {
			t.Fatalf("expected io.ErrNoProgress for zero-progress reader, got: %v", err)
		}
		// Short reader claiming huge exactSize must not preallocate 64MB upfront.
		got, err := readExactLimited(bytes.NewReader([]byte("abc")), maxDecodedFontSize)
		if err != nil || string(got) != "abc" {
			t.Fatalf("readExactLimited short = (%q, %v), want (\"abc\", nil)", got, err)
		}
	})

	t.Run("empty_outline_woff2_reconstructs_non_nil_glyf", func(t *testing.T) {
		transformed := testWOFF2TransformedGlyfFromStreams(
			2,
			[]byte{0, 0, 0, 0}, // 2 empty glyphs
			nil, nil, nil, nil,
			[]byte{0, 0, 0, 0}, // bbox bitmap
			nil,
		)
		glyf, loca, err := reconstructWOFF2GlyfLocaWithBudget(transformed, 6, nil)
		if err != nil {
			t.Fatalf("reconstructWOFF2GlyfLocaWithBudget failed: %v", err)
		}
		if glyf == nil || len(glyf) != 0 {
			t.Fatalf("expected non-nil empty glyf slice, got %#v", glyf)
		}
		if len(loca) != 6 {
			t.Fatalf("loca len = %d, want 6", len(loca))
		}
	})
}

func TestDecodeWOFF2_C4DuplicateCollectionTagsAndEffectiveKeyCachingAndBudget(t *testing.T) {
	t.Run("duplicate_collection_font_tag_rejected_before_brotli", func(t *testing.T) {
		// Collection font references two distinct 'head' table entries (indices 0 and 1),
		// with bogus compressed payload so rejection must happen during collection directory parse.
		var dir bytes.Buffer
		dir.WriteByte(1) // head #0
		dir.Write(testBase128(54))
		dir.WriteByte(1) // head #1
		dir.Write(testBase128(54))

		binary.Write(&dir, binary.BigEndian, uint32(0x00010000)) // TTC v1
		dir.Write(testUInt255(1))                                // numFonts = 1
		dir.Write(testUInt255(2))                                // 2 tables in font 0
		binary.Write(&dir, binary.BigEndian, uint32(0x00010000)) // flavor
		dir.Write(testUInt255(0))                                // head #0
		dir.Write(testUInt255(1))                                // head #1 -> duplicate tag 'head'

		// Append deliberately invalid Brotli data.
		bogusComp := []byte{0xff, 0xff, 0xff, 0xff}
		buf := make([]byte, 48+dir.Len()+len(bogusComp))
		binary.BigEndian.PutUint32(buf[0:4], 0x774F4632) // wOF2
		binary.BigEndian.PutUint32(buf[4:8], tagTTCF)
		binary.BigEndian.PutUint32(buf[8:12], uint32(len(buf)))
		binary.BigEndian.PutUint16(buf[12:14], 2)
		binary.BigEndian.PutUint32(buf[16:20], 256)
		binary.BigEndian.PutUint32(buf[20:24], uint32(len(bogusComp)))
		copy(buf[48:], dir.Bytes())
		copy(buf[48+dir.Len():], bogusComp)

		_, err := DecodeWOFF2(core.NewMemoryStream(buf))
		if err == nil || !strings.Contains(err.Error(), "duplicate head table") {
			t.Fatalf("expected duplicate head table error before Brotli decompression, got: %v", err)
		}
	})

	t.Run("distinct_head_hhea_maxp_indices_with_identical_effective_params_reuse_cache", func(t *testing.T) {
		head0 := testHeadTable(0)
		head1 := testHeadTable(0)
		binary.BigEndian.PutUint16(head1[18:20], 2048) // different unitsPerEm, same indexToLocFormat=0
		hhea0 := testHheaTable(1)
		hhea1 := testHheaTable(1)
		hhea1[4] = 1 // different ascender, same numHMetrics=1
		maxp0 := testMaxpTable(1)
		maxp1 := testMaxpTable(1)
		transformedGlyf := testWOFF2TransformedSimpleGlyf()
		glyf, loca, err := reconstructWOFF2GlyfLoca(transformedGlyf, 4)
		if err != nil {
			t.Fatalf("reconstructWOFF2GlyfLoca failed: %v", err)
		}

		tables := []woff2TableEntry{
			{tag: tagHead, origLength: uint32(len(head0))},
			{tag: tagHead, origLength: uint32(len(head1))},
			{tag: tagHhea, origLength: uint32(len(hhea0))},
			{tag: tagHhea, origLength: uint32(len(hhea1))},
			{tag: tagMaxp, origLength: uint32(len(maxp0))},
			{tag: tagMaxp, origLength: uint32(len(maxp1))},
			{tag: tagGlyf, origLength: uint32(len(glyf))},
			{tag: tagLoca, origLength: uint32(len(loca))},
			{tag: tagHmtx, flags: woff2TransformHmtx << 6, origLength: 4},
		}
		reconstructed := [][]byte{head0, head1, hhea0, hhea1, maxp0, maxp1, glyf, loca, nil}
		collection := &woff2Collection{
			version: 0x00010000,
			fonts: []woff2CollectionFont{
				{flavor: 0x00010000, indices: []uint16{0, 2, 4, 6, 7, 8}},
				{flavor: 0x00010000, indices: []uint16{1, 3, 5, 6, 7, 8}},
			},
		}

		validated := make(map[woff2OutlineTupleKey]struct{})
		var workBytes uint64
		hmtxPayload := []byte{1, 0x01, 0xf4}
		hmtx, err := reconstructWOFF2HmtxForTableWithCache(8, hmtxPayload, 4, tables, reconstructed, collection, validated, &workBytes)
		if err != nil {
			t.Fatalf("reconstructWOFF2HmtxForTableWithCache failed: %v", err)
		}
		if len(hmtx) != 4 {
			t.Fatalf("hmtx len = %d, want 4", len(hmtx))
		}
		// Only one outline validation + one hmtx reconstruction should have been charged!
		wantWork := uint64(len(glyf)+len(loca)) + 4
		if workBytes != wantWork {
			t.Fatalf("workBytes = %d, want %d (second font should hit effective-param cache)", workBytes, wantWork)
		}
		if len(validated) != 1 {
			t.Fatalf("validated outlines cache entries = %d, want 1", len(validated))
		}
		reconstructed[8] = hmtx
		// Subsequent outline validation pass must reuse cache and charge 0 additional work.
		if err := validateWOFF2ReconstructedOutlinesWithCache(tables, reconstructed, collection, validated, &workBytes); err != nil {
			t.Fatalf("validateWOFF2ReconstructedOutlinesWithCache failed: %v", err)
		}
		if workBytes != wantWork {
			t.Fatalf("workBytes after outline pass = %d, want %d", workBytes, wantWork)
		}
	})

	t.Run("collection_work_budget_enforced", func(t *testing.T) {
		head := testHeadTable(0)
		hhea := testHheaTable(1)
		maxp := testMaxpTable(1)
		transformedGlyf := testWOFF2TransformedSimpleGlyf()
		glyf, loca, err := reconstructWOFF2GlyfLoca(transformedGlyf, 4)
		if err != nil {
			t.Fatalf("reconstructWOFF2GlyfLoca failed: %v", err)
		}
		tables := []woff2TableEntry{
			{tag: tagHead, origLength: uint32(len(head))},
			{tag: tagHhea, origLength: uint32(len(hhea))},
			{tag: tagMaxp, origLength: uint32(len(maxp))},
			{tag: tagGlyf, origLength: uint32(len(glyf))},
			{tag: tagLoca, origLength: uint32(len(loca))},
			{tag: tagHmtx, flags: woff2TransformHmtx << 6, origLength: 4},
		}
		reconstructed := [][]byte{head, hhea, maxp, glyf, loca, nil}
		collection := &woff2Collection{
			version: 0x00010000,
			fonts: []woff2CollectionFont{
				{flavor: 0x00010000, indices: []uint16{0, 1, 2, 3, 4, 5}},
			},
		}

		// Exhaust budget right below needed work for outline validation.
		workBytes := uint64(maxWOFF2CollectionWorkBytes) - 1
		if _, err := reconstructWOFF2HmtxForTableWithCache(5, []byte{1, 0x01, 0xf4}, 4, tables, reconstructed, collection, make(map[woff2OutlineTupleKey]struct{}), &workBytes); err == nil || !strings.Contains(err.Error(), "budget") {
			t.Fatalf("expected collection processing budget error on hmtx, got: %v", err)
		}

		reconstructed[5] = []byte{0x01, 0xf4, 0, 0}
		workBytes = uint64(maxWOFF2CollectionWorkBytes) - 1
		if err := validateWOFF2ReconstructedOutlinesWithCache(tables, reconstructed, collection, make(map[woff2OutlineTupleKey]struct{}), &workBytes); err == nil || !strings.Contains(err.Error(), "budget") {
			t.Fatalf("expected collection processing budget error on outlines, got: %v", err)
		}
	})
}

func TestDecodeWOFF_M1TruncatedZlibAdler32Rejected(t *testing.T) {
	// Build a valid WOFF1 font with one compressed table whose zlib Adler-32
	// trailer (last 4 bytes) is stripped. The deflated bytes still decode to
	// exactly origLength bytes, so zlib returns io.ErrUnexpectedEOF when checking
	// the checksum trailer. DecodeWOFF must reject it instead of setting out=nil.
	rawTable := bytes.Repeat([]byte("ABCD1234"), 16) // 128 bytes
	var zbuf bytes.Buffer
	zw := zlib.NewWriter(&zbuf)
	if _, err := zw.Write(rawTable); err != nil {
		t.Fatalf("zlib write failed: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zlib close failed: %v", err)
	}
	fullZlib := zbuf.Bytes()
	if len(fullZlib) <= 6 || len(fullZlib) >= len(rawTable) {
		t.Fatalf("unexpected compressed length %d for %d-byte table", len(fullZlib), len(rawTable))
	}
	truncatedZlib := fullZlib[:len(fullZlib)-4] // strip 4-byte Adler-32 trailer

	// Build a WOFF1 file with 2 tables: table 0 has truncated zlib stream, table 1 is uncompressed.
	// Before the M1 fix, table 0 returned (nil, 128, io.ErrUnexpectedEOF), which was ignored and
	// silently overwrote `out = nil`, corrupting the entire SFNT header and directory!
	t0Off := uint32(44 + 2*20) // 84 (4-byte aligned)
	t0Len := uint32(len(truncatedZlib))
	t1Off := align4(t0Off + t0Len)
	t1Data := []byte("HEAD")
	totalLen := t1Off + uint32(len(t1Data))

	woff := make([]byte, totalLen)
	binary.BigEndian.PutUint32(woff[0:4], 0x774F4646) // wOFF
	binary.BigEndian.PutUint32(woff[4:8], 0x00010000)
	binary.BigEndian.PutUint32(woff[8:12], totalLen)
	binary.BigEndian.PutUint16(woff[12:14], 2)                               // numTables
	binary.BigEndian.PutUint32(woff[16:20], 12+2*16+uint32(len(rawTable))+4) // totalSfntSize
	binary.BigEndian.PutUint32(woff[44:48], 0x74657374)                      // 'test'
	binary.BigEndian.PutUint32(woff[48:52], t0Off)
	binary.BigEndian.PutUint32(woff[52:56], t0Len)
	binary.BigEndian.PutUint32(woff[56:60], uint32(len(rawTable)))
	binary.BigEndian.PutUint32(woff[64:68], tagHead)
	binary.BigEndian.PutUint32(woff[68:72], t1Off)
	binary.BigEndian.PutUint32(woff[72:76], uint32(len(t1Data)))
	binary.BigEndian.PutUint32(woff[76:80], uint32(len(t1Data)))
	copy(woff[t0Off:], truncatedZlib)
	copy(woff[t1Off:], t1Data)

	if _, err := DecodeWOFF(core.NewMemoryStream(woff)); err == nil {
		t.Fatal("expected DecodeWOFF to reject compressed table with truncated zlib Adler-32 trailer")
	}
}
