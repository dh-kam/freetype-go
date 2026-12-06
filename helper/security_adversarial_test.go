package helper

import (
	"bytes"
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
		if _, err := readWOFF2CollectionDirectory(&dir, 4); err == nil || !strings.Contains(err.Error(), "too many fonts") {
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
