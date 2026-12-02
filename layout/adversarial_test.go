package layout

import (
	"encoding/binary"
	"testing"
)

func TestGSUB_ExtensionLookupBeyond64KB(t *testing.T) {
	// Place SingleSubst subtable at offset 68000 (> 64KB) via LookupType 7 (Extension).
	const extTarget = 68000
	data := make([]byte, extTarget+32)

	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 0)
	binary.BigEndian.PutUint16(data[4:6], 10)  // ScriptList
	binary.BigEndian.PutUint16(data[6:8], 30)  // FeatureList
	binary.BigEndian.PutUint16(data[8:10], 50) // LookupList

	// Minimal ScriptList at 10 (0 scripts) and FeatureList at 30 (0 features)
	binary.BigEndian.PutUint16(data[10:12], 0)
	binary.BigEndian.PutUint16(data[30:32], 0)

	// LookupList at 50: 1 lookup at +4 = 54
	binary.BigEndian.PutUint16(data[50:52], 1)
	binary.BigEndian.PutUint16(data[52:54], 4)

	// LookupTable at 54: Type 7 (Extension), Flag 0, SubtableCount 1, subtable rel offset +8 = 62
	binary.BigEndian.PutUint16(data[54:56], 7)
	binary.BigEndian.PutUint16(data[56:58], 0)
	binary.BigEndian.PutUint16(data[58:60], 1)
	binary.BigEndian.PutUint16(data[60:62], 8)

	// ExtensionPosFormat1 at 62: format=1, extensionLookupType=1 (SingleSubst), extensionOffset = extTarget - 62
	binary.BigEndian.PutUint16(data[62:64], 1)
	binary.BigEndian.PutUint16(data[64:66], 1)
	binary.BigEndian.PutUint32(data[66:70], uint32(extTarget-62))

	// SingleSubstFormat1 at extTarget (68000): format=1, coverageOffset=6, deltaGlyphID=+5
	binary.BigEndian.PutUint16(data[extTarget:extTarget+2], 1)
	binary.BigEndian.PutUint16(data[extTarget+2:extTarget+4], 6)
	binary.BigEndian.PutUint16(data[extTarget+4:extTarget+6], 5)
	// CoverageFormat1 at extTarget+6: format=1, glyphCount=1, glyph[0]=10 -> becomes 15
	cov := extTarget + 6
	binary.BigEndian.PutUint16(data[cov:cov+2], 1)
	binary.BigEndian.PutUint16(data[cov+2:cov+4], 1)
	binary.BigEndian.PutUint16(data[cov+4:cov+6], 10)

	gsub, err := ParseGSUB(data)
	if err != nil {
		t.Fatalf("ParseGSUB with >64KB extension failed: %v", err)
	}
	out := gsub.Substitute([]int{10, 20})
	if len(out) != 2 || out[0] != 15 || out[1] != 20 {
		t.Fatalf("Substitute = %v, want [15 20]", out)
	}
}

func TestGPOS_PositionDetailedSeparatesPlacementAndAdvance(t *testing.T) {
	data := make([]byte, 128)
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 0)
	binary.BigEndian.PutUint16(data[4:6], 10)
	binary.BigEndian.PutUint16(data[6:8], 14)
	binary.BigEndian.PutUint16(data[8:10], 20)

	// LookupList at 20: 1 lookup at +4 = 24
	binary.BigEndian.PutUint16(data[20:22], 1)
	binary.BigEndian.PutUint16(data[22:24], 4)

	// LookupTable at 24: Type 1 (SinglePos), Flag 0, SubtableCount 1, subtable at +8 = 32
	binary.BigEndian.PutUint16(data[24:26], 1)
	binary.BigEndian.PutUint16(data[26:28], 0)
	binary.BigEndian.PutUint16(data[28:30], 1)
	binary.BigEndian.PutUint16(data[30:32], 8)

	// SinglePosFormat1 at 32:
	// format=1, coverageOffset=14 (at 46), valueFormat=0x000F (XPlacement|YPlacement|XAdvance|YAdvance)
	binary.BigEndian.PutUint16(data[32:34], 1)
	binary.BigEndian.PutUint16(data[34:36], 14)
	binary.BigEndian.PutUint16(data[36:38], 0x000F)
	yPlacement := int16(-7)
	xAdvance := int16(-30)
	binary.BigEndian.PutUint16(data[38:40], 12)                 // XPlacement = +12
	binary.BigEndian.PutUint16(data[40:42], uint16(yPlacement)) // YPlacement = -7
	binary.BigEndian.PutUint16(data[42:44], uint16(xAdvance))   // XAdvance = -30
	binary.BigEndian.PutUint16(data[44:46], 5)                  // YAdvance = +5

	// CoverageFormat1 at 46: glyph 7
	binary.BigEndian.PutUint16(data[46:48], 1)
	binary.BigEndian.PutUint16(data[48:50], 1)
	binary.BigEndian.PutUint16(data[50:52], 7)

	gpos, err := ParseGPOS(data)
	if err != nil {
		t.Fatalf("ParseGPOS failed: %v", err)
	}
	detailed := gpos.PositionDetailed([]int{7})
	if len(detailed) != 1 {
		t.Fatalf("len(detailed) = %d, want 1", len(detailed))
	}
	got := detailed[0]
	if got.XPlacement != 12 || got.YPlacement != -7 || got.XAdvance != -30 || got.YAdvance != 5 {
		t.Fatalf("PositionDetailed[0] = %+v, want {XPlacement:12 YPlacement:-7 XAdvance:-30 YAdvance:5}", got)
	}
}
