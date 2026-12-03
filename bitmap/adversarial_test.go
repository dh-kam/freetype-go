package bitmap

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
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
