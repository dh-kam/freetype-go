package sfnt

import (
	"encoding/binary"
	"os"
	"testing"

	"github.com/dh-kam/freetype-go/core"
)

func TestParseKernFormat0MicrosoftAndApple(t *testing.T) {
	// Microsoft version 0 kern table with 1 horizontal Format 0 subtable (2 pairs).
	ms := make([]byte, 4+6+8+2*6)
	binary.BigEndian.PutUint16(ms[0:2], 0) // version 0
	binary.BigEndian.PutUint16(ms[2:4], 1) // nTables = 1
	// Subtable header at 4
	binary.BigEndian.PutUint16(ms[4:6], 0)
	binary.BigEndian.PutUint16(ms[6:8], uint16(len(ms)-4))
	binary.BigEndian.PutUint16(ms[8:10], 0x0001) // format=0, horizontal=1
	// Format 0 header at 10
	binary.BigEndian.PutUint16(ms[10:12], 2) // nPairs
	// Pair 0: (10, 20) -> -45
	binary.BigEndian.PutUint16(ms[18:20], 10)
	binary.BigEndian.PutUint16(ms[20:22], 20)
	binary.BigEndian.PutUint16(ms[22:24], uint16(0x10000-45))
	// Pair 1: (20, 30) -> +15
	binary.BigEndian.PutUint16(ms[24:26], 20)
	binary.BigEndian.PutUint16(ms[26:28], 30)
	binary.BigEndian.PutUint16(ms[28:30], 15)

	kt, err := parseKern(ms)
	if err != nil {
		t.Fatalf("parseKern(ms) failed: %v", err)
	}
	if got := kt.Pair(10, 20); got != -45 {
		t.Fatalf("Pair(10, 20) = %d, want -45", got)
	}
	if got := kt.Pair(20, 30); got != 15 {
		t.Fatalf("Pair(20, 30) = %d, want 15", got)
	}
	if got := kt.Pair(10, 30); got != 0 {
		t.Fatalf("Pair(10, 30) = %d, want 0", got)
	}

	// Apple AAT version 1.0 kern table with 1 horizontal Format 0 subtable (1 pair).
	aat := make([]byte, 8+8+8+6)
	binary.BigEndian.PutUint32(aat[0:4], 0x00010000)
	binary.BigEndian.PutUint32(aat[4:8], 1)
	binary.BigEndian.PutUint32(aat[8:12], uint32(len(aat)-8))
	binary.BigEndian.PutUint16(aat[12:14], 0x0000) // horizontal, format 0
	binary.BigEndian.PutUint16(aat[16:18], 1)      // nPairs
	binary.BigEndian.PutUint16(aat[24:26], 5)
	binary.BigEndian.PutUint16(aat[26:28], 9)
	binary.BigEndian.PutUint16(aat[28:30], uint16(0x10000-63))

	ktAAT, err := parseKern(aat)
	if err != nil {
		t.Fatalf("parseKern(aat) failed: %v", err)
	}
	if got := ktAAT.Pair(5, 9); got != -63 {
		t.Fatalf("AAT Pair(5, 9) = %d, want -63", got)
	}
}

func TestFaceShapeDetailedAppliesLatnGPOSKerningOnDejaVuSans(t *testing.T) {
	const fontPath = "/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf"
	data, err := os.ReadFile(fontPath)
	if err != nil {
		t.Skipf("system DejaVuSans not present: %v", err)
	}

	sys := core.NewSystem()
	apiFace, err := LoadFaceIndex(sys, core.NewMemoryStream(data), 0)
	if err != nil {
		t.Fatalf("LoadFaceIndex failed: %v", err)
	}
	face := apiFace.(*Face)
	if err := face.SetPixelSizes(34, 34); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}

	const text = "The quick brown fox"
	gids, pos := face.ShapeDetailed(text)
	if len(gids) != len(text) || len(pos) != len(text) {
		t.Fatalf("unexpected shaped length: gids=%d pos=%d", len(gids), len(pos))
	}
	// 'r' (index 11 in "The quick brown fox") before 'o' has -45 FUnits (-0.75px -> -48 in 26.6)
	// 'o' (index 17 in "fox") before 'x' has -63 FUnits (-1.05px -> -67 in 26.6)
	if pos[11].GPOSXAdvance >= 0 {
		t.Fatalf("expected negative Latin GPOS kerning on 'r'-'o', got %d", pos[11].GPOSXAdvance)
	}
	if pos[17].GPOSXAdvance >= 0 {
		t.Fatalf("expected negative Latin GPOS kerning on 'o'-'x', got %d", pos[17].GPOSXAdvance)
	}
}
