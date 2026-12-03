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

func TestGSUB_AdversarialRecursiveContextCyclesTerminate(t *testing.T) {
	// Lookup 0 (ChainingContext Format 3) matches glyph 10 and invokes Lookup 1 (seq=0),
	// and Lookup 1 (Context Format 3) matches glyph 10 and invokes Lookup 0 (seq=0).
	// Also test self-recursion (Lookup 2 calls Lookup 2) and Extension-to-self cycle.
	data := make([]byte, 160)

	// Subtable A at 0: ChainingContext Format 3: back=0, in=[10], look=0, subst=[(0 -> L1)]
	binary.BigEndian.PutUint16(data[0:2], 3)
	binary.BigEndian.PutUint16(data[2:4], 0)   // backCount
	binary.BigEndian.PutUint16(data[4:6], 1)   // inputCount
	binary.BigEndian.PutUint16(data[6:8], 16)  // cov at 16
	binary.BigEndian.PutUint16(data[8:10], 0)  // lookCount
	binary.BigEndian.PutUint16(data[10:12], 1) // substCount
	binary.BigEndian.PutUint16(data[12:14], 0) // seq=0
	binary.BigEndian.PutUint16(data[14:16], 1) // lookup=1
	putCoverageFormat1(data, 16, 10)

	// Subtable B at 32: Context Format 3: in=[10], subst=[(0 -> L0)]
	binary.BigEndian.PutUint16(data[32:34], 3)
	binary.BigEndian.PutUint16(data[34:36], 1)  // glyphCount
	binary.BigEndian.PutUint16(data[36:38], 1)  // substCount
	binary.BigEndian.PutUint16(data[38:40], 12) // cov at 44
	binary.BigEndian.PutUint16(data[40:42], 0)  // seq=0
	binary.BigEndian.PutUint16(data[42:44], 0)  // lookup=0
	putCoverageFormat1(data, 44, 10)

	// Subtable C at 64: ChainingContext Format 3 self-calling L2 + expanding via MultipleSubst L3
	binary.BigEndian.PutUint16(data[64:66], 3)
	binary.BigEndian.PutUint16(data[66:68], 0)
	binary.BigEndian.PutUint16(data[68:70], 1)
	binary.BigEndian.PutUint16(data[70:72], 20) // cov at 84
	binary.BigEndian.PutUint16(data[72:74], 0)
	binary.BigEndian.PutUint16(data[74:76], 2) // 2 records: expand then recurse!
	binary.BigEndian.PutUint16(data[76:78], 0)
	binary.BigEndian.PutUint16(data[78:80], 3) // L3 MultipleSubst (10 -> [10, 10])
	binary.BigEndian.PutUint16(data[80:82], 0)
	binary.BigEndian.PutUint16(data[82:84], 2) // L2 self-recursion
	putCoverageFormat1(data, 84, 10)

	// Subtable D at 100: MultipleSubst 10 -> [10, 10]
	binary.BigEndian.PutUint16(data[100:102], 1)
	binary.BigEndian.PutUint16(data[102:104], 8)  // cov at 108
	binary.BigEndian.PutUint16(data[104:106], 1)  // seqCount
	binary.BigEndian.PutUint16(data[106:108], 14) // seq at 114
	putCoverageFormat1(data, 108, 10)
	binary.BigEndian.PutUint16(data[114:116], 2)
	binary.BigEndian.PutUint16(data[116:118], 10)
	binary.BigEndian.PutUint16(data[118:120], 10)

	// Subtable E at 128: malformed Extension pointing to Type 7 (disallowed self-extension)
	binary.BigEndian.PutUint16(data[128:130], 1)
	binary.BigEndian.PutUint16(data[130:132], 7)
	binary.BigEndian.PutUint32(data[132:136], 0)

	l0 := &LookupTable{Type: 6, SubtableOffsets: []uint16{0}}
	l1 := &LookupTable{Type: 5, SubtableOffsets: []uint16{32}}
	l2 := &LookupTable{Type: 6, SubtableOffsets: []uint16{64}}
	l3 := &LookupTable{Type: 2, SubtableOffsets: []uint16{100}}
	l4 := &LookupTable{Type: 7, SubtableOffsets: []uint16{128}}

	gsub := &GSUB{
		Data: data,
		LookupList: &LookupList{
			Lookups: []*LookupTable{l0, l1, l2, l3, l4},
		},
	}

	if got := gsub.applyLookup(l0, []int{10, 20}); len(got) != 2 {
		t.Fatalf("mutual recursion returned unexpected len %d: %v", len(got), got)
	}
	if got := gsub.applyLookup(l2, []int{10}); len(got) == 0 || len(got) > minGSUBGlyphCap {
		t.Fatalf("recursive expansion length out of expected bounds: %d", len(got))
	}
	if got := gsub.applyLookup(l4, []int{10}); len(got) != 1 || got[0] != 10 {
		t.Fatalf("disallowed Type 7->7 extension = %v, want [10]", got)
	}
}

func TestGSUB_AdversarialMalformedLookup5678SubtablesNeverPanic(t *testing.T) {
	malformedSubtables := [][]byte{
		{},
		{0x00},
		{0x00, 0x01},                         // Format 1 truncated
		{0x00, 0x02},                         // Format 2 truncated
		{0x00, 0x03},                         // Format 3 truncated
		{0x00, 0x01, 0x00, 0x00, 0xff, 0xff}, // Format 1 NULL coverage + huge count
		{0x00, 0x02, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xff}, // Format 2 NULL offsets + truncated
		{0x00, 0x03, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00},       // Format 3 NULL coverage offsets
		{0x00, 0x01, 0x00, 0x06, 0x00, 0x01, 0xff, 0xff, 0xff, 0xff},       // Overflowing offsets
		{0x00, 0x01, 0x00, 0x04, 0xff, 0xff, 0x00, 0x00},                   // ReverseChaining / Extension truncated
	}

	for _, lookupType := range []uint16{1, 2, 3, 4, 5, 6, 7, 8} {
		for idx, blob := range malformedSubtables {
			gsub := &GSUB{
				Data: blob,
				LookupList: &LookupList{
					Lookups: []*LookupTable{
						{Type: lookupType, SubtableOffsets: []uint16{0}},
					},
				},
			}
			func() {
				defer func() {
					if r := recover(); r != nil {
						t.Fatalf("lookupType=%d case=%d panicked: %v", lookupType, idx, r)
					}
				}()
				_ = gsub.applyLookup(gsub.LookupList.Lookups[0], []int{10, 20, 30})
			}()
		}
	}
}
