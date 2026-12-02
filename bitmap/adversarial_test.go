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
