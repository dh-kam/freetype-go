package helper

import (
	"bytes"
	"encoding/binary"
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
	binary.Write(&out, binary.BigEndian, uint16(0))            // reserved
	binary.Write(&out, binary.BigEndian, uint16(0))            // optionFlags
	binary.Write(&out, binary.BigEndian, uint16(numGlyphs))    // numGlyphs
	binary.Write(&out, binary.BigEndian, uint16(1))            // indexFormat=1 (long loca)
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
			binary.LittleEndian.PutUint16(buf[70:72], 1)                 // numSections
			binary.LittleEndian.PutUint16(buf[84:86], tc.optHeaderSize)  // optHeaderSize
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
