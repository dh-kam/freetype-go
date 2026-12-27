package bitmap

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"
	"sync"
	"testing"
	"unicode"

	"github.com/dh-kam/freetype-go/api"
)

func TestParsePCF_RejectsForgedMetricCountWithoutOOM(t *testing.T) {
	buf := new(bytes.Buffer)
	buf.Write([]byte{0x01, 'p', 'c', 'f'})
	binary.Write(buf, binary.LittleEndian, uint32(1)) // 1 table

	// PCF_METRICS entry at offset 24
	binary.Write(buf, binary.LittleEndian, uint32(PCF_METRICS))
	binary.Write(buf, binary.LittleEndian, uint32(PCF_DEFAULT_FORMAT))
	binary.Write(buf, binary.LittleEndian, uint32(8))
	binary.Write(buf, binary.LittleEndian, uint32(24))

	// Metrics header claiming 0x7FFFFFFF uncompressed metrics in an tiny file
	binary.Write(buf, binary.LittleEndian, uint32(PCF_DEFAULT_FORMAT))
	binary.Write(buf, binary.LittleEndian, uint32(0x7FFFFFFF))

	if _, err := ParsePCF(bytes.NewReader(buf.Bytes())); err == nil {
		t.Fatal("expected ParsePCF to reject forged metric count")
	}
}

func TestParseBDF_RejectsOrphanTokensAndOversizedBBX(t *testing.T) {
	orphanCases := []string{
		"STARTFONT 2.1\nENCODING 65\nENDFONT\n",
		"STARTFONT 2.1\nBBX 8 8 0 0\nENDFONT\n",
		"STARTFONT 2.1\nBITMAP\nFF\nENDCHAR\nENDFONT\n",
	}
	for _, src := range orphanCases {
		if _, err := ParseBDF(strings.NewReader(src)); err == nil {
			t.Fatalf("expected ParseBDF error for orphan glyph token:\n%s", src)
		}
	}

	oversized := strings.Join([]string{
		"STARTFONT 2.1",
		"CHARS 1",
		"STARTCHAR big",
		"ENCODING 65",
		"BBX 65535 65535 0 0",
		"BITMAP",
		"ENDCHAR",
		"ENDFONT",
	}, "\n")
	if _, err := ParseBDF(strings.NewReader(oversized)); err == nil {
		t.Fatal("expected ParseBDF to reject oversized BBX dimensions")
	}
}

func TestFNTGetBitmap_RejectsOversizedGlyphWithoutOOM(t *testing.T) {
	// 124-byte FNT header claiming Width=65535 and PixHeight=65535 (4.29GB) must be rejected.
	header := FNTHeader{
		Version:   0x300,
		FirstChar: 65,
		LastChar:  65,
		PixHeight: 65535,
	}
	buf := new(bytes.Buffer)
	binary.Write(buf, binary.LittleEndian, header)
	binary.Write(buf, binary.LittleEndian, uint16(65535)) // Width
	binary.Write(buf, binary.LittleEndian, uint32(0))     // Offset

	fnt, err := ParseFNT(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatalf("ParseFNT failed: %v", err)
	}
	if _, err := fnt.GetBitmap(65); err == nil {
		t.Fatal("expected FNT.GetBitmap to reject 65535x65535 glyph without OOM")
	}
}

func TestParseBDF_RejectsCumulativeBitmapOOM(t *testing.T) {
	// 12 glyphs each 2000x2000 (~4MB per glyph, ~48MB cumulative > 32MB total cap)
	// in a tiny <1KB BDF stream.
	var sb strings.Builder
	sb.WriteString("STARTFONT 2.1\nCHARS 12\n")
	for i := 0; i < 12; i++ {
		sb.WriteString("STARTCHAR g\n")
		sb.WriteString("ENCODING ")
		sb.WriteString(strings.Repeat("1", 1))
		sb.WriteString("\n")
		sb.WriteString("BBX 2000 2000 0 0\nBITMAP\nENDCHAR\n")
	}
	sb.WriteString("ENDFONT\n")

	if _, err := ParseBDF(strings.NewReader(sb.String())); err == nil {
		t.Fatal("expected ParseBDF to reject cumulative bitmap allocation exceeding 32MB")
	}
}

func TestPCFGetBitmaps_RejectsCumulativeBitmapOOM(t *testing.T) {
	// 40 glyphs sharing offset 0 into a single 125KB packed bitmap buffer,
	// each declaring 1000x1000 (1MB unpacked) -> 40MB > 32MB cumulative cap.
	const glyphCount = 40
	const w, h = 1000, 1000
	rowBytes := (w + 7) >> 3 // 125 bytes per row
	bitmapBufLen := rowBytes * h

	buf := new(bytes.Buffer)
	buf.Write([]byte{0x01, 'p', 'c', 'f'})
	binary.Write(buf, binary.LittleEndian, uint32(2)) // 2 tables

	metricsOffset := uint32(4 + 4 + 2*16)
	metricsSize := uint32(4 + 4 + glyphCount*12)
	bitmapsOffset := metricsOffset + metricsSize
	bitmapsSize := uint32(4 + 4 + glyphCount*4 + 16 + bitmapBufLen)

	// Table 1: PCF_METRICS
	binary.Write(buf, binary.LittleEndian, uint32(PCF_METRICS))
	binary.Write(buf, binary.LittleEndian, uint32(PCF_DEFAULT_FORMAT))
	binary.Write(buf, binary.LittleEndian, metricsSize)
	binary.Write(buf, binary.LittleEndian, metricsOffset)

	// Table 2: PCF_BITMAPS
	binary.Write(buf, binary.LittleEndian, uint32(PCF_BITMAPS))
	binary.Write(buf, binary.LittleEndian, uint32(PCF_DEFAULT_FORMAT))
	binary.Write(buf, binary.LittleEndian, bitmapsSize)
	binary.Write(buf, binary.LittleEndian, bitmapsOffset)

	// Metrics table (uncompressed)
	binary.Write(buf, binary.LittleEndian, uint32(PCF_DEFAULT_FORMAT))
	binary.Write(buf, binary.LittleEndian, uint32(glyphCount))
	for i := 0; i < glyphCount; i++ {
		binary.Write(buf, binary.LittleEndian, int16(0)) // Left
		binary.Write(buf, binary.LittleEndian, int16(w)) // Right
		binary.Write(buf, binary.LittleEndian, int16(w)) // Width
		binary.Write(buf, binary.LittleEndian, int16(h)) // Ascent
		binary.Write(buf, binary.LittleEndian, int16(0)) // Descent
		binary.Write(buf, binary.LittleEndian, int16(0)) // Attr
	}

	// Bitmaps table: all glyphs alias offset 0
	binary.Write(buf, binary.LittleEndian, uint32(PCF_DEFAULT_FORMAT))
	binary.Write(buf, binary.LittleEndian, uint32(glyphCount))
	for i := 0; i < glyphCount; i++ {
		binary.Write(buf, binary.LittleEndian, uint32(0))
	}
	for i := 0; i < 4; i++ {
		binary.Write(buf, binary.LittleEndian, uint32(bitmapBufLen))
	}
	buf.Write(make([]byte, bitmapBufLen))

	pcf, err := ParsePCF(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatalf("ParsePCF failed: %v", err)
	}
	if _, err := pcf.GetBitmaps(); err == nil {
		t.Fatal("expected PCF.GetBitmaps to reject cumulative bitmap allocation exceeding 32MB")
	}
}

func TestParseBDF_DuplicateBBXAndMetadataCaps(t *testing.T) {
	t.Run("duplicate_bbx_width_mismatch_rejected", func(t *testing.T) {
		// Previously panicked with index out of range when second BBX had h=0 and larger width.
		src := strings.Join([]string{
			"STARTFONT 2.1",
			"CHARS 1",
			"STARTCHAR a",
			"ENCODING 65",
			"BBX 1 1 0 0",
			"BBX 4096 0 0 0",
			"BITMAP",
			"FF",
			"ENDCHAR",
			"ENDFONT",
		}, "\n")
		if _, err := ParseBDF(strings.NewReader(src)); err == nil {
			t.Fatal("expected duplicate BBX to fail")
		}
	})

	t.Run("property_count_cap", func(t *testing.T) {
		var sb strings.Builder
		sb.WriteString("STARTFONT 2.1\n")
		for i := 0; i <= maxBDFProperties; i++ {
			fmt.Fprintf(&sb, "PROP_%d value\n", i)
		}
		sb.WriteString("ENDFONT\n")
		if _, err := ParseBDF(strings.NewReader(sb.String())); err == nil {
			t.Fatal("expected ParseBDF to reject excessive property count")
		}
	})

	t.Run("glyph_name_length_cap", func(t *testing.T) {
		src := "STARTFONT 2.1\nSTARTCHAR " + strings.Repeat("x", maxBDFNameBytes+1) + "\nENDCHAR\nENDFONT\n"
		if _, err := ParseBDF(strings.NewReader(src)); err == nil {
			t.Fatal("expected ParseBDF to reject oversized glyph name")
		}
	})

	t.Run("cumulative_string_bytes_cap", func(t *testing.T) {
		var sb strings.Builder
		sb.WriteString("STARTFONT 2.1\n")
		val := strings.Repeat("a", 4096)
		// ~1100 properties * 4096 bytes > 4 MiB
		for i := 0; i < 1100; i++ {
			fmt.Fprintf(&sb, "P%d %s\n", i, val)
		}
		sb.WriteString("ENDFONT\n")
		if _, err := ParseBDF(strings.NewReader(sb.String())); err == nil {
			t.Fatal("expected ParseBDF to reject cumulative string bytes exceeding limit")
		}
	})
}

func TestPCF_HighBitGlyphCountAndFNTBoundsCheck(t *testing.T) {
	t.Run("pcf_high_bit_metrics_count", func(t *testing.T) {
		buf := new(bytes.Buffer)
		buf.Write([]byte{0x01, 'p', 'c', 'f'})
		binary.Write(buf, binary.LittleEndian, uint32(1))
		binary.Write(buf, binary.LittleEndian, uint32(PCF_METRICS))
		binary.Write(buf, binary.LittleEndian, uint32(PCF_DEFAULT_FORMAT))
		binary.Write(buf, binary.LittleEndian, uint32(8))
		binary.Write(buf, binary.LittleEndian, uint32(24))
		binary.Write(buf, binary.LittleEndian, uint32(PCF_DEFAULT_FORMAT))
		binary.Write(buf, binary.LittleEndian, uint32(0x80000001))
		if _, err := ParsePCF(bytes.NewReader(buf.Bytes())); err == nil {
			t.Fatal("expected ParsePCF to reject high-bit metrics count")
		}
	})

	t.Run("pcf_getbitmaps_glyph_count_cap", func(t *testing.T) {
		buf := new(bytes.Buffer)
		binary.Write(buf, binary.LittleEndian, uint32(PCF_DEFAULT_FORMAT))
		binary.Write(buf, binary.LittleEndian, uint32(maxPCFGlyphs+1))
		pcf := &PCF{
			Tables: map[uint32]PCFTable{
				PCF_BITMAPS: {Type: PCF_BITMAPS, Size: uint32(buf.Len()), Offset: 0},
			},
			Metrics: []PCFMetrics{{Right: 8, Ascent: 8}},
			reader:  bytes.NewReader(buf.Bytes()),
		}
		if _, err := pcf.GetBitmaps(); err == nil {
			t.Fatal("expected GetBitmaps to reject glyphCount > maxPCFGlyphs")
		}
	})

	t.Run("fnt_getbitmap_short_chars_slice", func(t *testing.T) {
		fnt := &FNT{
			Header: FNTHeader{
				FirstChar: 32,
				LastChar:  100,
				PixHeight: 8,
			},
			Chars: []FNTCharEntry{{Width: 8, Offset: 0}}, // shorter than LastChar-FirstChar+1
		}
		if _, err := fnt.GetBitmap(65); err == nil {
			t.Fatal("expected GetBitmap to return error when Chars slice is shorter than header range")
		}
	})
}

func TestFNT_RejectsTruncatedOffsetsUnsupportedVersionsAndCumulativeOOM(t *testing.T) {
	t.Run("truncated_glyph_offset", func(t *testing.T) {
		bitsOff := uint32(fntV3HeaderBytes + 6)
		header := FNTHeader{
			Version:    0x0300,
			Size:       bitsOff + 2, // too short for 8x8 (needs 8 bytes)
			FirstChar:  65,
			LastChar:   65,
			PixHeight:  8,
			BitsOffset: bitsOff,
		}
		buf := new(bytes.Buffer)
		binary.Write(buf, binary.LittleEndian, header)
		binary.Write(buf, binary.LittleEndian, FNTHeaderV3Ext{})
		binary.Write(buf, binary.LittleEndian, uint16(8))
		binary.Write(buf, binary.LittleEndian, bitsOff)
		buf.Write([]byte{0xFF, 0x81}) // only 2 of 8 bytes present

		fnt, err := ParseFNT(bytes.NewReader(buf.Bytes()))
		if err != nil {
			t.Fatalf("ParseFNT failed: %v", err)
		}
		if _, err := fnt.GetBitmap('A'); err == nil {
			t.Fatal("expected GetBitmap to reject truncated bitmap payload")
		}
		if _, err := NewFaceFromFNT(fnt); err == nil {
			t.Fatal("expected NewFaceFromFNT to reject truncated glyph bitmap")
		}
	})

	t.Run("unsupported_version_and_vector_flag", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			version uint16
			typ     uint16
		}{
			{"v1", 0x0100, 0},
			{"v4", 0x0400, 0},
			{"vector", 0x0300, 1},
		} {
			header := FNTHeader{
				Version:   tc.version,
				Type:      tc.typ,
				FirstChar: 65,
				LastChar:  65,
				PixHeight: 8,
			}
			buf := new(bytes.Buffer)
			binary.Write(buf, binary.LittleEndian, header)
			binary.Write(buf, binary.LittleEndian, uint16(8))
			binary.Write(buf, binary.LittleEndian, uint32(0))
			if _, err := ParseFNT(bytes.NewReader(buf.Bytes())); err == nil {
				t.Errorf("%s: expected ParseFNT to reject invalid header", tc.name)
			}
		}
	})

	t.Run("cumulative_bitmap_oom_via_aliased_offsets", func(t *testing.T) {
		// 40 glyphs all pointing to the same 125KB packed bitmap strip,
		// each 1000x1000 (1MB unpacked) -> 40MB > 32MB cumulative cap.
		const numChars = 40
		const w, h = 1000, 1000
		packedBytes := ((w + 7) >> 3) * h
		bitsOff := uint32(fntV3HeaderBytes + numChars*6)

		header := FNTHeader{
			Version:    0x0300,
			Size:       bitsOff + uint32(packedBytes),
			FirstChar:  32,
			LastChar:   32 + numChars - 1,
			PixHeight:  h,
			BitsOffset: bitsOff,
		}
		buf := new(bytes.Buffer)
		binary.Write(buf, binary.LittleEndian, header)
		binary.Write(buf, binary.LittleEndian, FNTHeaderV3Ext{})
		for i := 0; i < numChars; i++ {
			binary.Write(buf, binary.LittleEndian, uint16(w))
			binary.Write(buf, binary.LittleEndian, bitsOff)
		}
		buf.Write(make([]byte, packedBytes))

		fnt, err := ParseFNT(bytes.NewReader(buf.Bytes()))
		if err != nil {
			t.Fatalf("ParseFNT failed: %v", err)
		}
		if _, err := NewFaceFromFNT(fnt); err == nil {
			t.Fatal("expected NewFaceFromFNT to reject cumulative bitmap allocation exceeding 32MB")
		}
	})

	t.Run("concurrent_getbitmap", func(t *testing.T) {
		fnt, err := ParseFNT(bytes.NewReader(buildTestFNTBytes()))
		if err != nil {
			t.Fatalf("ParseFNT failed: %v", err)
		}
		var wg sync.WaitGroup
		for g := 0; g < 6; g++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for i := 0; i < 30; i++ {
					ch := 65 + (id+i)%2
					bm, err := fnt.GetBitmap(ch)
					if err != nil || bm == nil || bm.GetRows() != 4 {
						t.Errorf("concurrent GetBitmap(%d) failed: (%v, %v)", ch, bm, err)
						return
					}
				}
			}(g)
		}
		wg.Wait()
	})
}

type repeatingLineReader struct {
	line []byte
	off  int
}

func (r *repeatingLineReader) Read(p []byte) (int, error) {
	n := 0
	for n < len(p) {
		copied := copy(p[n:], r.line[r.off:])
		n += copied
		r.off += copied
		if r.off == len(r.line) {
			r.off = 0
		}
	}
	return n, nil
}

func TestParseBDF_RejectsOversizedStream(t *testing.T) {
	// Infinite stream of 4KB blank lines must stop and fail once maxBitmapStreamBytes is exceeded.
	line := append(bytes.Repeat([]byte{' '}, 4095), '\n')
	if _, err := ParseBDF(&repeatingLineReader{line: line}); err == nil {
		t.Fatal("expected ParseBDF to reject stream exceeding maxBitmapStreamBytes")
	}
}

func TestPCF_ConcurrentGetBitmapsRaceSafe(t *testing.T) {
	var nilPCF *PCF
	if _, err := nilPCF.GetBitmaps(); err == nil {
		t.Fatal("expected nil PCF GetBitmaps to return error")
	}

	// Build a minimal valid PCF with 2 glyphs and call GetBitmaps concurrently.
	const glyphCount = 2
	buf := new(bytes.Buffer)
	buf.Write([]byte{0x01, 'p', 'c', 'f'})
	binary.Write(buf, binary.LittleEndian, uint32(2))

	metricsOffset := uint32(4 + 4 + 2*16)
	metricsSize := uint32(4 + 4 + glyphCount*12)
	bitmapsOffset := metricsOffset + metricsSize
	bitmapsSize := uint32(4 + 4 + glyphCount*4 + 16 + 8)

	binary.Write(buf, binary.LittleEndian, uint32(PCF_METRICS))
	binary.Write(buf, binary.LittleEndian, uint32(PCF_DEFAULT_FORMAT))
	binary.Write(buf, binary.LittleEndian, metricsSize)
	binary.Write(buf, binary.LittleEndian, metricsOffset)

	binary.Write(buf, binary.LittleEndian, uint32(PCF_BITMAPS))
	binary.Write(buf, binary.LittleEndian, uint32(PCF_DEFAULT_FORMAT))
	binary.Write(buf, binary.LittleEndian, bitmapsSize)
	binary.Write(buf, binary.LittleEndian, bitmapsOffset)

	binary.Write(buf, binary.LittleEndian, uint32(PCF_DEFAULT_FORMAT))
	binary.Write(buf, binary.LittleEndian, uint32(glyphCount))
	for i := 0; i < glyphCount; i++ {
		binary.Write(buf, binary.LittleEndian, int16(0)) // Left
		binary.Write(buf, binary.LittleEndian, int16(4)) // Right
		binary.Write(buf, binary.LittleEndian, int16(4)) // Width
		binary.Write(buf, binary.LittleEndian, int16(4)) // Ascent
		binary.Write(buf, binary.LittleEndian, int16(0)) // Descent
		binary.Write(buf, binary.LittleEndian, int16(0)) // Attr
	}

	binary.Write(buf, binary.LittleEndian, uint32(PCF_DEFAULT_FORMAT))
	binary.Write(buf, binary.LittleEndian, uint32(glyphCount))
	binary.Write(buf, binary.LittleEndian, uint32(0))
	binary.Write(buf, binary.LittleEndian, uint32(4))
	for i := 0; i < 4; i++ {
		binary.Write(buf, binary.LittleEndian, uint32(8))
	}
	buf.Write([]byte{0xFF, 0x81, 0x81, 0xFF, 0x0F, 0x09, 0x09, 0x0F})

	pcf, err := ParsePCF(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatalf("ParsePCF failed: %v", err)
	}
	// Reset fileSize to also exercise lazy streamSizeLocked under concurrent load.
	pcf.fileSize = 0

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				bms, err := pcf.GetBitmaps()
				if err != nil || len(bms) != glyphCount {
					t.Errorf("concurrent GetBitmaps failed: (%d, %v)", len(bms), err)
					return
				}
			}
		}()
	}
	wg.Wait()
}

func TestBDF_L2_MetricBoundsAndEncodingValidation(t *testing.T) {
	makeBDF := func(enc, dwidth, bbx string) string {
		return strings.Join([]string{
			"STARTFONT 2.1",
			"SIZE 10 75 75",
			"FONTBOUNDINGBOX 8 8 0 0",
			"CHARS 1",
			"STARTCHAR g",
			"ENCODING " + enc,
			"DWIDTH " + dwidth,
			"BBX " + bbx,
			"BITMAP",
			"FF",
			"ENDCHAR",
			"ENDFONT",
		}, "\n")
	}

	// 1. Out-of-bounds BBX xOff/yOff, DWIDTH dx/dy, and invalid ENCODING values are rejected.
	invalidCases := []struct {
		name   string
		enc    string
		dwidth string
		bbx    string
	}{
		{"bbx_xoff_too_large", "65", "8 0", "8 1 100000000 0"},
		{"bbx_xoff_too_small", "65", "8 0", "8 1 -100000000 0"},
		{"bbx_yoff_too_large", "65", "8 0", "8 1 0 100000000"},
		{"bbx_yoff_too_small", "65", "8 0", "8 1 0 -100000000"},
		{"dwidth_x_too_large", "65", "100000000 0", "8 1 0 0"},
		{"dwidth_x_too_small", "65", "-100000000 0", "8 1 0 0"},
		{"dwidth_y_too_large", "65", "8 100000000", "8 1 0 0"},
		{"dwidth_y_too_small", "65", "8 -100000000", "8 1 0 0"},
		{"encoding_negative_invalid", "-2", "8 0", "8 1 0 0"},
		{"encoding_above_max_rune", fmt.Sprintf("%d", int(unicode.MaxRune)+1), "8 0", "8 1 0 0"},
		{"encoding_64bit_truncation_to_A", "4294967361", "8 0", "8 1 0 0"},
	}
	for _, tc := range invalidCases {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			if _, err := ParseBDF(strings.NewReader(makeBDF(tc.enc, tc.dwidth, tc.bbx))); err == nil {
				t.Fatalf("expected ParseBDF to reject %s", tc.name)
			}
		})
	}

	// 2. Valid boundary values (ENCODING -1 unencoded, MaxRune, and [-32768, 32767] metrics) succeed without overflow.
	t.Run("valid_unencoded_and_boundary_metrics", func(t *testing.T) {
		src := strings.Join([]string{
			"STARTFONT 2.1",
			"SIZE 10 75 75",
			"CHARS 2",
			"STARTCHAR unencoded",
			"ENCODING -1",
			"DWIDTH -32768 32767",
			"BBX 8 1 -32768 32767",
			"BITMAP",
			"FF",
			"ENDCHAR",
			"STARTCHAR maxrune",
			fmt.Sprintf("ENCODING %d", int(unicode.MaxRune)),
			"DWIDTH 32767 -32768",
			"BBX 8 1 32767 -32768",
			"BITMAP",
			"FF",
			"ENDCHAR",
			"ENDFONT",
		}, "\n")
		bdf, err := ParseBDF(strings.NewReader(src))
		if err != nil {
			t.Fatalf("ParseBDF valid boundaries failed: %v", err)
		}
		face, err := NewFaceFromBDF(bdf)
		if err != nil {
			t.Fatalf("NewFaceFromBDF failed: %v", err)
		}
		if gid, err := face.GetGlyphIndex(unicode.MaxRune); err != nil || gid == 0 {
			t.Fatalf("GetGlyphIndex(MaxRune) = (%d, %v), want non-zero", gid, err)
		}
		// Check shift << 6 did not wrap signed int32 on boundary glyph 1 (unencoded) and 2 (maxrune).
		adv1, lsb1, err := face.GetGlyphMetrics(1)
		if err != nil || adv1 != int32(-32768)<<6 || lsb1 != int32(-32768)<<6 {
			t.Fatalf("glyph 1 metrics = (%d, %d, %v)", adv1, lsb1, err)
		}
		slot1, err := face.LoadGlyph(1, api.LoadDefault)
		if err != nil {
			t.Fatalf("LoadGlyph(1) failed: %v", err)
		}
		m1, ok := api.GetGlyphSlotMetrics(slot1)
		if !ok || m1.HoriBearingY != int32(1+32767)<<6 {
			t.Fatalf("glyph 1 slot metrics = (%+v, %v), want HoriBearingY=%d", m1, ok, int32(1+32767)<<6)
		}
	})

	// 3. Hand-constructed *BDF with extreme metrics/encoding must not overflow int32<<6 or hijack rune mappings.
	t.Run("hand_constructed_bdf_clamped_and_encoding_guarded", func(t *testing.T) {
		overRune := int(unicode.MaxRune) + 65
		bdf := &BDF{
			PixelSize: 16,
			Glyphs: map[int]*BDFGlyph{
				overRune: {
					Name:      "huge",
					Encoding:  overRune,
					HasDWidth: true,
					DWidth:    [2]int{1 << 28, 0},
					BBX:       [4]int{8, 8, 1 << 28, 1 << 28},
				},
			},
		}
		face, err := NewFaceFromBDF(bdf)
		if err != nil {
			t.Fatalf("NewFaceFromBDF failed: %v", err)
		}
		if gid, _ := face.GetGlyphIndex(rune(overRune)); gid != 0 {
			t.Fatalf("expected out-of-range encoding %d not to be mapped, got gid=%d", overRune, gid)
		}
		if gid, _ := face.GetGlyphIndex('A'); gid != 0 {
			t.Fatalf("expected 'A' not to be hijacked, got gid=%d", gid)
		}
		adv, lsb, err := face.GetGlyphMetrics(1)
		if err != nil || adv != int32(maxBDFMetricValue)<<6 || lsb != int32(maxBDFMetricValue)<<6 {
			t.Fatalf("clamped metrics = (%d, %d, %v), want (%d, %d, nil)",
				adv, lsb, err, int32(maxBDFMetricValue)<<6, int32(maxBDFMetricValue)<<6)
		}
		slot, err := face.LoadGlyph(1, api.LoadDefault)
		if err != nil {
			t.Fatalf("LoadGlyph(1) failed: %v", err)
		}
		m, ok := api.GetGlyphSlotMetrics(slot)
		if !ok || m.HoriBearingY <= 0 {
			t.Fatalf("expected clamped positive HoriBearingY without int32 shift wrap, got (%+v, %v)", m, ok)
		}
	})
}

func TestBitmap_2B4_BDFPixelSizeCapAndPCFEncodingLoopGuards(t *testing.T) {
	// 1. NewFaceFromBDF ignores PIXEL_SIZE property exceeding maxBDFBitmapDimension.
	t.Run("bdf_pixel_size_property_cap", func(t *testing.T) {
		// Oversized PIXEL_SIZE falls back to FONTBOUNDINGBOX height (12).
		srcWithBBX := strings.Join([]string{
			"STARTFONT 2.1",
			"FONTBOUNDINGBOX 8 12 0 -2",
			"STARTPROPERTIES 1",
			fmt.Sprintf("PIXEL_SIZE %d", maxBDFBitmapDimension+100000),
			"ENDPROPERTIES",
			"CHARS 1",
			"STARTCHAR A",
			"ENCODING 65",
			"DWIDTH 8 0",
			"BBX 8 1 0 0",
			"BITMAP",
			"FF",
			"ENDCHAR",
			"ENDFONT",
		}, "\n")
		bdf, err := ParseBDF(strings.NewReader(srcWithBBX))
		if err != nil {
			t.Fatalf("ParseBDF failed: %v", err)
		}
		face, err := NewFaceFromBDF(bdf)
		if err != nil {
			t.Fatalf("NewFaceFromBDF failed: %v", err)
		}
		if face.pixelWidth != 12 || face.pixelHeight != 12 || face.GetUnitsPerEm() != 12 {
			t.Fatalf("oversized PIXEL_SIZE with FontBBX: got (%d, %d, upem=%d), want (12, 12, 12)",
				face.pixelWidth, face.pixelHeight, face.GetUnitsPerEm())
		}

		// Oversized PIXEL_SIZE without FONTBOUNDINGBOX falls back to default 16.
		srcNoBBX := strings.Join([]string{
			"STARTFONT 2.1",
			"STARTPROPERTIES 1",
			fmt.Sprintf("PIXEL_SIZE %d", maxBDFBitmapDimension+1),
			"ENDPROPERTIES",
			"CHARS 0",
			"ENDFONT",
		}, "\n")
		bdf2, err := ParseBDF(strings.NewReader(srcNoBBX))
		if err != nil {
			t.Fatalf("ParseBDF(no BBX) failed: %v", err)
		}
		face2, err := NewFaceFromBDF(bdf2)
		if err != nil {
			t.Fatalf("NewFaceFromBDF(no BBX) failed: %v", err)
		}
		if face2.pixelWidth != 16 || face2.pixelHeight != 16 || face2.GetUnitsPerEm() != 16 {
			t.Fatalf("oversized PIXEL_SIZE without FontBBX: got (%d, %d, upem=%d), want (16, 16, 16)",
				face2.pixelWidth, face2.pixelHeight, face2.GetUnitsPerEm())
		}

		// Exact boundary PIXEL_SIZE == maxBDFBitmapDimension is accepted.
		srcExact := strings.Join([]string{
			"STARTFONT 2.1",
			"STARTPROPERTIES 1",
			fmt.Sprintf("PIXEL_SIZE %d", maxBDFBitmapDimension),
			"ENDPROPERTIES",
			"CHARS 0",
			"ENDFONT",
		}, "\n")
		bdf3, err := ParseBDF(strings.NewReader(srcExact))
		if err != nil {
			t.Fatalf("ParseBDF(exact cap) failed: %v", err)
		}
		face3, err := NewFaceFromBDF(bdf3)
		if err != nil {
			t.Fatalf("NewFaceFromBDF(exact cap) failed: %v", err)
		}
		if face3.pixelWidth != maxBDFBitmapDimension || face3.pixelHeight != maxBDFBitmapDimension || face3.GetUnitsPerEm() != uint16(maxBDFBitmapDimension) {
			t.Fatalf("exact maxBDFBitmapDimension PIXEL_SIZE: got (%d, %d, upem=%d), want (%d, %d, %d)",
				face3.pixelWidth, face3.pixelHeight, face3.GetUnitsPerEm(),
				maxBDFBitmapDimension, maxBDFBitmapDimension, maxBDFBitmapDimension)
		}
	})

	// 2. NewFaceFromPCF breaks immediately out of nested encoding loop when GlyphIndices is exhausted
	//    (instead of spinning up to 65536*65536 = 4.29B iterations).
	t.Run("pcf_encoding_loop_breaks_early", func(t *testing.T) {
		pcf := &PCF{
			Metrics: []PCFMetrics{
				{Left: 0, Right: 8, Width: 8, Ascent: 8, Desent: 0},
				{Left: 0, Right: 8, Width: 8, Ascent: 8, Desent: 0},
			},
			Encodings: &PCFEncoding{
				MinByte1:       0,
				MaxByte1:       0xFFFF,
				MinCharOrByte2: 0,
				MaxCharOrByte2: 0xFFFF,
				GlyphIndices:   []uint16{0, 1},
			},
		}
		face, err := NewFaceFromPCF(pcf)
		if err != nil {
			t.Fatalf("NewFaceFromPCF failed: %v", err)
		}
		if gid, _ := face.GetGlyphIndex(0); gid != 0 {
			t.Fatalf("rune 0 gid = %d, want 0", gid)
		}
		if gid, _ := face.GetGlyphIndex(1); gid != 1 {
			t.Fatalf("rune 1 gid = %d, want 1", gid)
		}
		if len(face.charToGlyph) != 2 {
			t.Fatalf("len(charToGlyph) = %d, want 2", len(face.charToGlyph))
		}

		// Inverted byte2 range with huge byte1 range also terminates immediately.
		pcfInv := &PCF{
			Metrics: []PCFMetrics{{Left: 0, Right: 8, Width: 8, Ascent: 8, Desent: 0}},
			Encodings: &PCFEncoding{
				MinByte1:       0,
				MaxByte1:       0xFFFF,
				MinCharOrByte2: 10,
				MaxCharOrByte2: 5,
				GlyphIndices:   []uint16{0},
			},
		}
		faceInv, err := NewFaceFromPCF(pcfInv)
		if err != nil {
			t.Fatalf("NewFaceFromPCF(inverted) failed: %v", err)
		}
		if len(faceInv.charToGlyph) != 0 {
			t.Fatalf("expected empty charToGlyph for inverted range, got %d", len(faceInv.charToGlyph))
		}
	})

	// 3. NewFaceFromPCF guards code <= unicode.MaxRune before inserting into charMap.
	t.Run("pcf_encoding_guards_max_rune", func(t *testing.T) {
		pcf := &PCF{
			Metrics: []PCFMetrics{
				{Left: 0, Right: 8, Width: 8, Ascent: 8, Desent: 0},
				{Left: 0, Right: 8, Width: 8, Ascent: 8, Desent: 0},
				{Left: 0, Right: 8, Width: 8, Ascent: 8, Desent: 0},
			},
			Encodings: &PCFEncoding{
				MinByte1:       0x10FF,
				MaxByte1:       0x1100,
				MinCharOrByte2: 0xFF,
				MaxCharOrByte2: 0xFF,
				GlyphIndices:   []uint16{1, 2},
			},
		}
		face, err := NewFaceFromPCF(pcf)
		if err != nil {
			t.Fatalf("NewFaceFromPCF failed: %v", err)
		}
		if gid, _ := face.GetGlyphIndex(unicode.MaxRune); gid != 1 {
			t.Fatalf("GetGlyphIndex(MaxRune) = %d, want 1", gid)
		}
		if gid, _ := face.GetGlyphIndex(rune(0x1100FF)); gid != 0 {
			t.Fatalf("expected code 0x1100FF (> MaxRune) not to be mapped, got gid=%d", gid)
		}
		if len(face.charToGlyph) != 1 {
			t.Fatalf("len(charToGlyph) = %d, want 1", len(face.charToGlyph))
		}
	})
}
