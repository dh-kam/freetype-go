package layout

import (
	"encoding/binary"
	"sync"
	"testing"
	"time"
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

func TestGSUB_AdversarialBillionLaughsMultipleSubstCapped(t *testing.T) {
	// 30 active MultipleSubst lookups in SubstituteFeatures, each expanding glyph 10 -> [10, 10].
	// Without a session-wide maxOutputGlyphs cap derived from the ORIGINAL input length,
	// 1 glyph expands to 2^30 (1 billion) glyphs across sequential lookups!
	data := make([]byte, 64)
	// Single MultipleSubst subtable at 0: 10 -> [10, 10]
	binary.BigEndian.PutUint16(data[0:2], 1)  // format 1
	binary.BigEndian.PutUint16(data[2:4], 8)  // cov at 8
	binary.BigEndian.PutUint16(data[4:6], 1)  // seqCount = 1
	binary.BigEndian.PutUint16(data[6:8], 14) // seq at 14
	putCoverageFormat1(data, 8, 10)
	binary.BigEndian.PutUint16(data[14:16], 2) // glyphCount = 2
	binary.BigEndian.PutUint16(data[16:18], 10)
	binary.BigEndian.PutUint16(data[18:20], 10)

	// Feature table at 24 referencing all 30 lookups (0..29)
	const featOff = 24
	const numLookups = 30
	data = append(data, make([]byte, 4+numLookups*2)...)
	binary.BigEndian.PutUint16(data[featOff:featOff+2], 0)
	binary.BigEndian.PutUint16(data[featOff+2:featOff+4], numLookups)
	lookups := make([]*LookupTable, numLookups)
	for i := 0; i < numLookups; i++ {
		binary.BigEndian.PutUint16(data[featOff+4+i*2:featOff+6+i*2], uint16(i))
		lookups[i] = &LookupTable{Type: 2, SubtableOffsets: []uint16{0}}
	}

	gsub := &GSUB{
		Data: data,
		FeatureList: &FeatureList{
			Features: []FeatureRecord{{Tag: 0x63636d70, Offset: featOff}},
		},
		LookupList: &LookupList{Lookups: lookups},
	}

	got := gsub.SubstituteFeatures([]int{10}, []int{0})
	if len(got) == 0 || len(got) > minGSUBGlyphCap {
		t.Fatalf("Billion-Laughs MultipleSubst len = %d, want in (0, %d]", len(got), minGSUBGlyphCap)
	}
}

func TestGSUB_AdversarialExponentialContextBranchingTerminates(t *testing.T) {
	// 25 ChainingContext Format 3 lookups where Lookup k invokes Lookup k+1 TWICE.
	// Nesting depth is 25 (< 32), so depth cap alone would execute 2^25 (~33M) calls;
	// maxLayoutOps must stop it quickly.
	const levels = 25
	const stride = 24
	data := make([]byte, levels*stride+16)
	covOff := levels * stride
	putCoverageFormat1(data, covOff, 10)

	lookups := make([]*LookupTable, levels)
	for k := 0; k < levels; k++ {
		off := k * stride
		binary.BigEndian.PutUint16(data[off:off+2], 3) // Format 3
		binary.BigEndian.PutUint16(data[off+2:off+4], 0)
		binary.BigEndian.PutUint16(data[off+4:off+6], 1)
		binary.BigEndian.PutUint16(data[off+6:off+8], uint16(covOff-off))
		binary.BigEndian.PutUint16(data[off+8:off+10], 0)
		if k+1 < levels {
			binary.BigEndian.PutUint16(data[off+10:off+12], 2) // 2 calls to k+1
			binary.BigEndian.PutUint16(data[off+12:off+14], 0)
			binary.BigEndian.PutUint16(data[off+14:off+16], uint16(k+1))
			binary.BigEndian.PutUint16(data[off+16:off+18], 0)
			binary.BigEndian.PutUint16(data[off+18:off+20], uint16(k+1))
		} else {
			binary.BigEndian.PutUint16(data[off+10:off+12], 0)
		}
		lookups[k] = &LookupTable{Type: 6, SubtableOffsets: []uint16{uint16(off)}}
	}

	gsub := &GSUB{
		Data:       data,
		LookupList: &LookupList{Lookups: lookups},
	}
	got := gsub.applyLookup(lookups[0], []int{10})
	if len(got) != 1 || got[0] != 10 {
		t.Fatalf("exponential context branching returned %v, want [10]", got)
	}
}

func TestLayout_AdversarialContextOffsetSharingOOMGuarded(t *testing.T) {
	// Craft tiny subtables where 512 RuleSet offsets all share the same RuleSet offset,
	// and that RuleSet has 512 Rule offsets all pointing to the SAME Rule (262,144x amplification).
	// Memoization + rule deduplication must parse each unique RuleSet/Rule once!
	const setCount = 512
	const ruleCount = 512

	buildFormat1 := func(chained bool) []byte {
		headerSize := 6
		covOff := headerSize + setCount*2
		ruleSetOff := covOff + 6 // CoverageFormat1 for 1 glyph = 6 bytes
		ruleOff := ruleSetOff + 2 + ruleCount*2
		data := make([]byte, ruleOff+64)

		binary.BigEndian.PutUint16(data[0:2], 1)
		binary.BigEndian.PutUint16(data[2:4], uint16(covOff))
		binary.BigEndian.PutUint16(data[4:6], setCount)
		for i := 0; i < setCount; i++ {
			binary.BigEndian.PutUint16(data[6+i*2:8+i*2], uint16(ruleSetOff))
		}
		putCoverageFormat1(data, covOff, 10)

		binary.BigEndian.PutUint16(data[ruleSetOff:ruleSetOff+2], ruleCount)
		for i := 0; i < ruleCount; i++ {
			binary.BigEndian.PutUint16(data[ruleSetOff+2+i*2:ruleSetOff+4+i*2], uint16(ruleOff-ruleSetOff))
		}
		if !chained {
			// Context Format 1 SubRule: glyphCount=2, substCount=0, input[1]=20
			binary.BigEndian.PutUint16(data[ruleOff:ruleOff+2], 2)
			binary.BigEndian.PutUint16(data[ruleOff+2:ruleOff+4], 0)
			binary.BigEndian.PutUint16(data[ruleOff+4:ruleOff+6], 20)
		} else {
			// ChainSubRule: back=0, inputCount=2 (input[1]=20), look=0, subst=0
			binary.BigEndian.PutUint16(data[ruleOff:ruleOff+2], 0)
			binary.BigEndian.PutUint16(data[ruleOff+2:ruleOff+4], 2)
			binary.BigEndian.PutUint16(data[ruleOff+4:ruleOff+6], 20)
			binary.BigEndian.PutUint16(data[ruleOff+6:ruleOff+8], 0)
			binary.BigEndian.PutUint16(data[ruleOff+8:ruleOff+10], 0)
		}
		return data
	}

	buildFormat2 := func(chained bool) []byte {
		headerSize := 8
		if chained {
			headerSize = 12
		}
		covOff := headerSize + setCount*2
		ruleSetOff := covOff + 6
		ruleOff := ruleSetOff + 2 + ruleCount*2
		data := make([]byte, ruleOff+64)

		binary.BigEndian.PutUint16(data[0:2], 2)
		binary.BigEndian.PutUint16(data[2:4], uint16(covOff))
		if !chained {
			binary.BigEndian.PutUint16(data[4:6], 0) // NULL classDef
			binary.BigEndian.PutUint16(data[6:8], setCount)
		} else {
			binary.BigEndian.PutUint16(data[4:6], 0) // NULL back classDef
			binary.BigEndian.PutUint16(data[6:8], 0) // NULL input classDef
			binary.BigEndian.PutUint16(data[8:10], 0)
			binary.BigEndian.PutUint16(data[10:12], setCount)
		}
		for i := 0; i < setCount; i++ {
			binary.BigEndian.PutUint16(data[headerSize+i*2:headerSize+i*2+2], uint16(ruleSetOff))
		}
		putCoverageFormat1(data, covOff, 10)

		binary.BigEndian.PutUint16(data[ruleSetOff:ruleSetOff+2], ruleCount)
		for i := 0; i < ruleCount; i++ {
			binary.BigEndian.PutUint16(data[ruleSetOff+2+i*2:ruleSetOff+4+i*2], uint16(ruleOff-ruleSetOff))
		}
		if !chained {
			binary.BigEndian.PutUint16(data[ruleOff:ruleOff+2], 2)
			binary.BigEndian.PutUint16(data[ruleOff+2:ruleOff+4], 0)
			binary.BigEndian.PutUint16(data[ruleOff+4:ruleOff+6], 0)
		} else {
			binary.BigEndian.PutUint16(data[ruleOff:ruleOff+2], 0)
			binary.BigEndian.PutUint16(data[ruleOff+2:ruleOff+4], 2)
			binary.BigEndian.PutUint16(data[ruleOff+4:ruleOff+6], 0)
			binary.BigEndian.PutUint16(data[ruleOff+6:ruleOff+8], 0)
			binary.BigEndian.PutUint16(data[ruleOff+8:ruleOff+10], 0)
		}
		return data
	}

	cases := []struct {
		name    string
		data    []byte
		chained bool
	}{
		{"ContextFormat1", buildFormat1(false), false},
		{"ContextFormat2", buildFormat2(false), false},
		{"ChainContextFormat1", buildFormat1(true), true},
		{"ChainContextFormat2", buildFormat2(true), true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var st parsedContextSubtable
			var ok bool
			if tc.chained {
				st, ok = parseChainingContextSubtableData(tc.data, 0)
			} else {
				st, ok = parseContextSubtableData(tc.data, 0)
			}
			if !ok {
				t.Fatalf("expected valid parsed subtable")
			}
			if len(st.ruleSets) != setCount {
				t.Fatalf("len(ruleSets) = %d, want %d", len(st.ruleSets), setCount)
			}
			// All 512 duplicate rule offsets inside the shared RuleSet must deduplicate to 1 rule.
			if len(st.ruleSets[0]) != 1 {
				t.Fatalf("len(ruleSets[0]) = %d, want 1 (deduplicated)", len(st.ruleSets[0]))
			}
			// Shared RuleSet entries must share the exact same underlying rule pointer.
			if st.ruleSets[0][0] != st.ruleSets[setCount-1][0] {
				t.Fatalf("expected memoized shared rule pointer across repeated RuleSet offsets")
			}
		})
	}
}

func TestGPOS_AdversarialType7Type8CyclesAndMalformed(t *testing.T) {
	// Mutual recursion Type 7 <-> Type 8, self-recursion Type 8 -> Type 8,
	// exponential branching Type 8 (depth 20, branching 2), and malformed subtables.
	data := make([]byte, 128)
	// Subtable A at 0: ChainingContextPos Format 3 -> calls L1
	binary.BigEndian.PutUint16(data[0:2], 3)
	binary.BigEndian.PutUint16(data[2:4], 0)
	binary.BigEndian.PutUint16(data[4:6], 1)
	binary.BigEndian.PutUint16(data[6:8], 16)
	binary.BigEndian.PutUint16(data[8:10], 0)
	binary.BigEndian.PutUint16(data[10:12], 1)
	binary.BigEndian.PutUint16(data[12:14], 0)
	binary.BigEndian.PutUint16(data[14:16], 1)
	putCoverageFormat1(data, 16, 10)

	// Subtable B at 32: ContextPos Format 3 -> calls L0
	binary.BigEndian.PutUint16(data[32:34], 3)
	binary.BigEndian.PutUint16(data[34:36], 1)
	binary.BigEndian.PutUint16(data[36:38], 1)
	binary.BigEndian.PutUint16(data[38:40], 12)
	binary.BigEndian.PutUint16(data[40:42], 0)
	binary.BigEndian.PutUint16(data[42:44], 0)
	putCoverageFormat1(data, 44, 10)

	// Subtable C at 64: ChainingContextPos Format 3 calling L2 twice (exponential self-recursion)
	binary.BigEndian.PutUint16(data[64:66], 3)
	binary.BigEndian.PutUint16(data[66:68], 0)
	binary.BigEndian.PutUint16(data[68:70], 1)
	binary.BigEndian.PutUint16(data[70:72], 20)
	binary.BigEndian.PutUint16(data[72:74], 0)
	binary.BigEndian.PutUint16(data[74:76], 2)
	binary.BigEndian.PutUint16(data[76:78], 0)
	binary.BigEndian.PutUint16(data[78:80], 2)
	binary.BigEndian.PutUint16(data[80:82], 0)
	binary.BigEndian.PutUint16(data[82:84], 2)
	putCoverageFormat1(data, 84, 10)

	l0 := &LookupTable{Type: 8, SubtableOffsets: []uint16{0}}
	l1 := &LookupTable{Type: 7, SubtableOffsets: []uint16{32}}
	l2 := &LookupTable{Type: 8, SubtableOffsets: []uint16{64}}

	gpos := &GPOS{
		Data:       data,
		LookupList: &LookupList{Lookups: []*LookupTable{l0, l1, l2}},
	}
	pos := make([]GlyphPosition, 2)
	gpos.applyLookupDetailed(l0, []int{10, 20}, pos)
	gpos.applyLookupDetailed(l2, []int{10, 20}, pos)

	// Malformed GPOS Type 7/8/9 subtables must never panic.
	malformed := [][]byte{
		{},
		{0x00},
		{0x00, 0x01},
		{0x00, 0x02},
		{0x00, 0x03},
		{0x00, 0x01, 0x00, 0x00, 0xff, 0xff},
		{0x00, 0x02, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xff},
		{0x00, 0x03, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00},
	}
	for _, lt := range []uint16{1, 2, 3, 4, 5, 6, 7, 8, 9} {
		for idx, blob := range malformed {
			gp := &GPOS{
				Data:       blob,
				LookupList: &LookupList{Lookups: []*LookupTable{{Type: lt, SubtableOffsets: []uint16{0}}}},
			}
			func() {
				defer func() {
					if r := recover(); r != nil {
						t.Fatalf("GPOS lookupType=%d case=%d panicked: %v", lt, idx, r)
					}
				}()
				p := make([]GlyphPosition, 3)
				gp.applyLookupDetailed(gp.LookupList.Lookups[0], []int{10, 20, 30}, p)
			}()
		}
	}
}

func TestParseLookupList_MemoizesAliasedLookupsAndDeduplicatesSubtables(t *testing.T) {
	// LookupList with 500 lookups all pointing to a single LookupTable that has 100 duplicate subtable offsets.
	const numLookups = 500
	const numSubtables = 100
	listOff := 0
	ltOff := 2 + numLookups*2
	data := make([]byte, ltOff+6+numSubtables*2+8)
	binary.BigEndian.PutUint16(data[0:2], numLookups)
	for i := 0; i < numLookups; i++ {
		binary.BigEndian.PutUint16(data[2+i*2:4+i*2], uint16(ltOff))
	}
	binary.BigEndian.PutUint16(data[ltOff:ltOff+2], 1) // SingleSubst
	binary.BigEndian.PutUint16(data[ltOff+4:ltOff+6], numSubtables)
	subRel := uint16(6 + numSubtables*2)
	for i := 0; i < numSubtables; i++ {
		binary.BigEndian.PutUint16(data[ltOff+6+i*2:ltOff+8+i*2], subRel)
	}

	ll, err := ParseLookupList(data, uint16(listOff))
	if err != nil {
		t.Fatalf("ParseLookupList failed: %v", err)
	}
	if len(ll.Lookups) != numLookups {
		t.Fatalf("len(Lookups) = %d, want %d", len(ll.Lookups), numLookups)
	}
	if ll.Lookups[0] != ll.Lookups[numLookups-1] {
		t.Fatal("expected aliased LookupTable offsets to be memoized/shared")
	}
	if len(ll.Lookups[0].subtableOffsets) != 1 {
		t.Fatalf("expected duplicate subtable offsets deduplicated to 1, got %d", len(ll.Lookups[0].subtableOffsets))
	}
}

func TestParseGDEF_MarkGlyphSetsMemoizesAliasedCoverages(t *testing.T) {
	const count = 200
	mgsOff := 0
	covOff := 4 + count*4
	data := make([]byte, covOff+8)
	binary.BigEndian.PutUint16(data[0:2], 1) // format 1
	binary.BigEndian.PutUint16(data[2:4], count)
	for i := 0; i < count; i++ {
		binary.BigEndian.PutUint32(data[4+i*4:8+i*4], uint32(covOff))
	}
	putCoverageFormat1(data, covOff, 42)

	sets, err := parseMarkGlyphSets(data, mgsOff)
	if err != nil {
		t.Fatalf("parseMarkGlyphSets failed: %v", err)
	}
	if len(sets) != count || sets[0] != sets[count-1] {
		t.Fatal("expected aliased MarkGlyphSets coverages to be memoized")
	}
}

func TestGSUB_AdversarialLigaturePreCheckAndReverseChainAndCollectOutput(t *testing.T) {
	// 1. LigatureSubst with compCount=1000 against a 1-glyph input must skip before allocating.
	ligData := make([]byte, 2048)
	binary.BigEndian.PutUint16(ligData[0:2], 1)  // format 1
	binary.BigEndian.PutUint16(ligData[2:4], 8)  // coverage at 8
	binary.BigEndian.PutUint16(ligData[4:6], 1)  // ligSetCount = 1
	binary.BigEndian.PutUint16(ligData[6:8], 16) // ligSet at 16
	putCoverageFormat1(ligData, 8, 10)
	binary.BigEndian.PutUint16(ligData[16:18], 1) // ligCount = 1
	binary.BigEndian.PutUint16(ligData[18:20], 4) // lig at 20
	binary.BigEndian.PutUint16(ligData[20:22], 99)
	binary.BigEndian.PutUint16(ligData[22:24], 1000)
	gsub := &GSUB{
		Data:       ligData,
		LookupList: &LookupList{Lookups: []*LookupTable{{Type: 4, SubtableOffsets: []uint16{0}}}},
	}
	if out := gsub.applyLookup(gsub.LookupList.Lookups[0], []int{10}); len(out) != 1 || out[0] != 10 {
		t.Fatalf("unexpected ligature match on 1-glyph input: %v", out)
	}

	// 2. ReverseChain with aliased backtrack/lookahead coverages shares CoverageTable instances.
	const numMatch = 100
	rcOff := 0
	covOff := 4 + 2 + numMatch*2 + 2 + numMatch*2 + 4
	rcData := make([]byte, covOff+8)
	binary.BigEndian.PutUint16(rcData[0:2], 1)
	binary.BigEndian.PutUint16(rcData[2:4], uint16(covOff))
	cur := 4
	binary.BigEndian.PutUint16(rcData[cur:cur+2], numMatch)
	cur += 2
	for i := 0; i < numMatch; i++ {
		binary.BigEndian.PutUint16(rcData[cur+i*2:cur+i*2+2], uint16(covOff))
	}
	cur += numMatch * 2
	binary.BigEndian.PutUint16(rcData[cur:cur+2], numMatch)
	cur += 2
	for i := 0; i < numMatch; i++ {
		binary.BigEndian.PutUint16(rcData[cur+i*2:cur+i*2+2], uint16(covOff))
	}
	cur += numMatch * 2
	binary.BigEndian.PutUint16(rcData[cur:cur+2], 1)
	binary.BigEndian.PutUint16(rcData[cur+2:cur+4], 20)
	putCoverageFormat1(rcData, covOff, 10)
	rcGSUB := &GSUB{Data: rcData}
	parsed := rcGSUB.parseReverseChainSubtableAt(rcOff)
	if !parsed.valid || len(parsed.backtrack) != numMatch {
		t.Fatalf("parseReverseChainSubtableAt failed: valid=%v len=%d", parsed.valid, len(parsed.backtrack))
	}
	m0 := parsed.backtrack[0].(coverageGlyphMatcher).coverage
	mLast := parsed.lookahead[numMatch-1].(coverageGlyphMatcher).coverage
	if m0 != mLast {
		t.Fatal("expected ReverseChain aliased coverages to be memoized")
	}

	// 3. Nil receiver safety on exported Substitute/Position methods.
	var nilGSUB *GSUB
	if got := nilGSUB.Substitute([]int{1}); len(got) != 1 {
		t.Fatalf("nil GSUB Substitute = %v", got)
	}
	if got := nilGSUB.SubstituteDefaultForScript([]int{1}, 0); len(got) != 1 {
		t.Fatalf("nil GSUB SubstituteDefaultForScript = %v", got)
	}
	var nilGPOS *GPOS
	nilGPOS.PositionDetailedInto([]int{1}, make([]GlyphPosition, 1))
	nilGPOS.PositionDefaultDetailedForScriptInto([]int{1}, 0, make([]GlyphPosition, 1))
	nilGPOS.PositionFeaturesDetailedInto([]int{1}, []int{0}, make([]GlyphPosition, 1))
}

func TestGPOS_AdversarialDeepAttachmentChainAndAnchorOverflow(t *testing.T) {
	// 50,000-element linear attachment chain: iterative + prefix-sum resolution must finish fast without stack overflow.
	const n = 50000
	positions := make([]GlyphPosition, n)
	attachParent := make([]int, n)
	cursiveParent := make([]int, n)
	for i := 0; i < n; i++ {
		positions[i] = GlyphPosition{XAdvance: 10, YPlacement: 1}
		attachParent[i] = i - 1
		cursiveParent[i] = i - 1
	}
	finishCursiveAttachments(positions, cursiveParent)
	if positions[n-1].YPlacement != n {
		t.Fatalf("deep cursive chain YPlacement = %d, want %d", positions[n-1].YPlacement, n)
	}
	finishAttachments(positions, attachParent)
	// Each attachment i->i-1 subtracts positions[i-1].XAdvance (10), so cumulative XPlacement[n-1] == -(n-1)*10.
	if want := -int32(n-1) * 10; positions[n-1].XPlacement != want {
		t.Fatalf("deep attachment chain XPlacement = %d, want %d", positions[n-1].XPlacement, want)
	}
}

func TestBiDi_AdversarialUnmatchedFSIAndIsolateRunsLinearAndCorrect(t *testing.T) {
	// 1. 20,000 unmatched FSI runes must complete in O(N) time.
	fsiRunes := make([]rune, 20000)
	for i := range fsiRunes {
		fsiRunes[i] = '\u2068' // FSI
	}
	_ = ItemizeRuns(string(fsiRunes), DirAuto)

	// 2. Repeated isolate-initiated runs separated by newlines must complete in O(N) time.
	var chunk []rune
	for i := 0; i < 4000; i++ {
		chunk = append(chunk, '\u2067', 'a', '\n')
	}
	_ = ItemizeRuns(string(chunk), DirAuto)

	// 3. Large combining mark run in ReorderCombiningMarks must complete in O(N log N) time.
	marks := make([]rune, 20000)
	for i := range marks {
		if i%2 == 0 {
			marks[i] = 0x0650 // kasra (cc 32)
		} else {
			marks[i] = 0x0651 // shadda (cc 33)
		}
	}
	ReorderCombiningMarks(marks)
}

func TestParseGDEF_AdversarialOverlappingMarkGlyphSetsBudget(t *testing.T) {
	// C1.1: Many distinct Coverage offsets overlapping the SAME large glyph/range array.
	// Offset-keyed covCache[covOff] alone cannot catch overlapping headers; cumulative
	// entry budget must reject both Format 1 and Format 2 amplification cleanly.
	t.Run("Format1Overlapping", func(t *testing.T) {
		const numSets = 100
		const glyphsPerSet = 4000 // 100 * 4000 = 400,000 > maxGDEFMarkGlyphSetTotalEntries (262,144)
		headersStart := 4 + numSets*4
		// Place 100 distinct 4-byte headers (format=1, count=4000), each shifted by 4 bytes,
		// followed by enough payload bytes for all of them to overlap cleanly.
		data := make([]byte, headersStart+numSets*4+glyphsPerSet*2+16)
		binary.BigEndian.PutUint16(data[0:2], 1)
		binary.BigEndian.PutUint16(data[2:4], numSets)
		for i := 0; i < numSets; i++ {
			off := headersStart + i*4
			binary.BigEndian.PutUint32(data[4+i*4:8+i*4], uint32(off))
			binary.BigEndian.PutUint16(data[off:off+2], 1)
			binary.BigEndian.PutUint16(data[off+2:off+4], glyphsPerSet)
		}
		if _, err := parseMarkGlyphSets(data, 0); err == nil {
			t.Fatal("expected parseMarkGlyphSets to reject overlapping Format 1 coverages exceeding entry budget")
		}
	})

	t.Run("Format2Overlapping", func(t *testing.T) {
		const numSets = 100
		const rangesPerSet = 4000 // 100 * 4000 = 400,000 > maxGDEFMarkGlyphSetTotalEntries
		headersStart := 4 + numSets*4
		data := make([]byte, headersStart+numSets*4+rangesPerSet*6+16)
		binary.BigEndian.PutUint16(data[0:2], 1)
		binary.BigEndian.PutUint16(data[2:4], numSets)
		for i := 0; i < numSets; i++ {
			off := headersStart + i*4
			binary.BigEndian.PutUint32(data[4+i*4:8+i*4], uint32(off))
			binary.BigEndian.PutUint16(data[off:off+2], 2)
			binary.BigEndian.PutUint16(data[off+2:off+4], rangesPerSet)
		}
		if _, err := parseMarkGlyphSets(data, 0); err == nil {
			t.Fatal("expected parseMarkGlyphSets to reject overlapping Format 2 coverages exceeding range budget")
		}
	})
}

func TestLayout_AdversarialContextOverlappingRulesElementBudget(t *testing.T) {
	// C1.2: Craft Context/ChainingContext Format 1 & 2 subtables with 100 distinct
	// overlapping rule offsets, each declaring 4000 elements (> 131072 total).
	// Parsing must cap total allocated elements both per subtable and across table cache.
	const numRules = 100
	const elemsPerRule = 4000

	buildContextOverlapping := func(format uint16, chained bool) []byte {
		headerSize := 6
		if format == 2 && !chained {
			headerSize = 8
		} else if format == 2 && chained {
			headerSize = 12
		}
		covOff := headerSize + 2
		ruleSetOff := covOff + 6
		rulesStart := ruleSetOff + 2 + numRules*2
		stride := 4
		if chained {
			stride = 8
		}
		data := make([]byte, rulesStart+numRules*stride+elemsPerRule*4+64)
		binary.BigEndian.PutUint16(data[0:2], format)
		binary.BigEndian.PutUint16(data[2:4], uint16(covOff))
		if format == 1 {
			binary.BigEndian.PutUint16(data[4:6], 1) // 1 RuleSet
			binary.BigEndian.PutUint16(data[6:8], uint16(ruleSetOff))
		} else if !chained {
			binary.BigEndian.PutUint16(data[4:6], 0)
			binary.BigEndian.PutUint16(data[6:8], 1)
			binary.BigEndian.PutUint16(data[8:10], uint16(ruleSetOff))
		} else {
			binary.BigEndian.PutUint16(data[4:6], 0)
			binary.BigEndian.PutUint16(data[6:8], 0)
			binary.BigEndian.PutUint16(data[8:10], 0)
			binary.BigEndian.PutUint16(data[10:12], 1)
			binary.BigEndian.PutUint16(data[12:14], uint16(ruleSetOff))
		}
		putCoverageFormat1(data, covOff, 10)
		binary.BigEndian.PutUint16(data[ruleSetOff:ruleSetOff+2], numRules)
		for i := 0; i < numRules; i++ {
			rOff := rulesStart + i*stride
			binary.BigEndian.PutUint16(data[ruleSetOff+2+i*2:ruleSetOff+4+i*2], uint16(rOff-ruleSetOff))
			if !chained {
				// glyphCount = elemsPerRule, substCount = 0
				binary.BigEndian.PutUint16(data[rOff:rOff+2], elemsPerRule)
				binary.BigEndian.PutUint16(data[rOff+2:rOff+4], 0)
			} else {
				// backCount=0, inputCount=elemsPerRule, lookCount=0, substCount=0
				// Note: for chaining rules, put distinct offsets inside a shared large zero array
				// by setting backCount=elemsPerRule, inputCount=1 (at offset +2+elemsPerRule*2), etc.
				// Here lay out non-overlapping headers with overlapping zero tails via backCount=0:
				// actually backCount = elemsPerRule - i*4 so each header sits cleanly at rOff and
				// lands on inputCount=1 at a shared marker!
				targetInputPos := rulesStart + numRules*stride + elemsPerRule*2
				backWords := (targetInputPos - (rOff + 2)) / 2
				binary.BigEndian.PutUint16(data[rOff:rOff+2], uint16(backWords))
				binary.BigEndian.PutUint16(data[targetInputPos:targetInputPos+2], 1) // inputCount=1
			}
		}
		return data
	}

	cases := []struct {
		name    string
		format  uint16
		chained bool
	}{
		{"ContextF1", 1, false},
		{"ContextF2", 2, false},
		{"ChainContextF1", 1, true},
		{"ChainContextF2", 2, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := buildContextOverlapping(tc.format, tc.chained)
			meta := newLayoutMetaCache()
			var st parsedContextSubtable
			var ok bool
			if tc.chained {
				st, ok = parseChainingContextSubtableDataCached(data, 0, &meta)
			} else {
				st, ok = parseContextSubtableDataCached(data, 0, &meta)
			}
			if !ok {
				t.Fatalf("expected partial bounded parse to succeed before hitting budget")
			}
			totalElems := 0
			for _, r := range st.ruleSets[0] {
				totalElems += len(r.backtrack) + len(r.input) + len(r.lookahead) + len(r.substRecords)
			}
			if totalElems > maxContextSubtableElements {
				t.Fatalf("parsed %d elements, exceeds maxContextSubtableElements (%d)", totalElems, maxContextSubtableElements)
			}
			if len(st.ruleSets[0]) >= numRules {
				t.Fatalf("expected budget cap to stop parsing before all %d overlapping rules, got %d", numRules, len(st.ruleSets[0]))
			}
		})
	}

	// Table-wide element budget across multiple subtables sharing meta cache.
	data := buildContextOverlapping(1, false)
	meta := newLayoutMetaCache()
	parsedCount := 0
	for i := 0; i < 10; i++ {
		if _, ok := parseContextSubtableDataCached(data, 0, &meta); ok {
			parsedCount++
		}
	}
	if meta.remainingContextElements < 0 {
		t.Fatalf("negative remainingContextElements: %d", meta.remainingContextElements)
	}
	if parsedCount >= 10 {
		t.Fatalf("expected table-wide context element budget to cap repeated subtable parses, parsed %d/10", parsedCount)
	}
}

func TestLayout_AdversarialCrossSubtableCoverageClassDefCachingAndBudget(t *testing.T) {
	// C1.3: Multiple subtables in GSUB & GPOS referencing the SAME Coverage/ClassDef
	// must share the cached table-level instances; overlapping distinct offsets exceeding
	// maxTableMetaEntries must be bounded without OOM.
	data := make([]byte, 256)
	covOff := 120
	cdOff := 160
	putCoverageFormat1(data, covOff, 10, 20, 30)
	putClassDefFormat1(data, cdOff, 10, []uint16{1, 2})

	// Two GSUB SingleSubst Format 1 subtables at 0 and 8 both pointing to covOff.
	for i, off := range []int{0, 8} {
		binary.BigEndian.PutUint16(data[off:off+2], 1)
		binary.BigEndian.PutUint16(data[off+2:off+4], uint16(covOff-off))
		binary.BigEndian.PutUint16(data[off+4:off+6], uint16(i+1))
	}
	gsub := &GSUB{
		Data:       data,
		LookupList: &LookupList{Lookups: []*LookupTable{{Type: 1, SubtableOffsets: []uint16{0, 8}}}},
	}
	stGSUB := gsub.getSingleSubstSubtables(gsub.LookupList.Lookups[0])
	if len(stGSUB) != 2 || stGSUB[0].coverage != stGSUB[1].coverage {
		t.Fatal("expected GSUB subtables sharing a Coverage offset to share the same cached CoverageTable")
	}

	// Two GPOS PairPos Format 2 subtables at 20 and 40 sharing covOff and cdOff.
	for _, off := range []int{20, 40} {
		binary.BigEndian.PutUint16(data[off:off+2], 2)
		binary.BigEndian.PutUint16(data[off+2:off+4], uint16(covOff-off))
		binary.BigEndian.PutUint16(data[off+4:off+6], 0) // valFormat1
		binary.BigEndian.PutUint16(data[off+6:off+8], 0) // valFormat2
		binary.BigEndian.PutUint16(data[off+8:off+10], uint16(cdOff-off))
		binary.BigEndian.PutUint16(data[off+10:off+12], uint16(cdOff-off))
		binary.BigEndian.PutUint16(data[off+12:off+14], 2)
		binary.BigEndian.PutUint16(data[off+14:off+16], 2)
	}
	gpos := &GPOS{
		Data:       data,
		LookupList: &LookupList{Lookups: []*LookupTable{{Type: 2, SubtableOffsets: []uint16{20, 40}}}},
	}
	stGPOS := gpos.getPairPosSubtables(gpos.LookupList.Lookups[0])
	if len(stGPOS) != 2 || stGPOS[0].coverage != stGPOS[1].coverage || stGPOS[0].classDef1 != stGPOS[1].classDef2 {
		t.Fatal("expected GPOS subtables sharing Coverage/ClassDef offsets to share cached instances")
	}

	// Overlapping distinct Coverage offsets exceeding maxTableMetaEntries must fail once budget runs out.
	const numCovs = 300
	const glyphsPerCov = 5000 // 300 * 5000 = 1.5M > maxTableMetaEntries (1M)
	bigData := make([]byte, numCovs*6+numCovs*4+glyphsPerCov*2+32)
	covBase := numCovs * 6
	subOffs := make([]int, numCovs)
	for i := 0; i < numCovs; i++ {
		stOff := i * 6
		cOff := covBase + i*4
		subOffs[i] = stOff
		binary.BigEndian.PutUint16(bigData[stOff:stOff+2], 1)
		binary.BigEndian.PutUint16(bigData[stOff+2:stOff+4], uint16(cOff-stOff))
		binary.BigEndian.PutUint16(bigData[stOff+4:stOff+6], 1)
		binary.BigEndian.PutUint16(bigData[cOff:cOff+2], 1)
		binary.BigEndian.PutUint16(bigData[cOff+2:cOff+4], glyphsPerCov)
	}
	bigGSUB := &GSUB{
		Data:       bigData,
		LookupList: &LookupList{Lookups: []*LookupTable{{Type: 1, subtableOffsets: subOffs}}},
	}
	parsedSubs := bigGSUB.getSingleSubstSubtables(bigGSUB.LookupList.Lookups[0])
	if len(parsedSubs) >= numCovs {
		t.Fatalf("expected table-level coverage entry budget to reject amplification, parsed %d/%d", len(parsedSubs), numCovs)
	}
}

func TestLayout_AdversarialFeatureAndScriptAliasingBounded(t *testing.T) {
	// C1.4: 4000 FeatureRecords all aliasing a single FeatureTable with 1000 lookup refs,
	// plus aliased ScriptList / LangSys / RuleSet in CollectOutputGlyphsForScripts.
	const numFeats = 4000
	const lookupsPerFeat = 1000

	featOff := 64
	data := make([]byte, featOff+4+lookupsPerFeat*2+64)
	binary.BigEndian.PutUint16(data[featOff:featOff+2], 0)
	binary.BigEndian.PutUint16(data[featOff+2:featOff+4], lookupsPerFeat)
	for i := 0; i < lookupsPerFeat; i++ {
		binary.BigEndian.PutUint16(data[featOff+4+i*2:featOff+6+i*2], 0)
	}

	// SingleSubst at 0: 10 -> 11
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 6)
	binary.BigEndian.PutUint16(data[4:6], 1)
	putCoverageFormat1(data, 6, 10)

	// ScriptTable at 20 with 1 default LangSys at 32 referencing features 0..99
	scriptOff := 20
	langSysOff := 32
	binary.BigEndian.PutUint16(data[scriptOff:scriptOff+2], uint16(langSysOff-scriptOff))
	binary.BigEndian.PutUint16(data[scriptOff+2:scriptOff+4], 0)
	binary.BigEndian.PutUint16(data[langSysOff:langSysOff+2], 0)
	binary.BigEndian.PutUint16(data[langSysOff+2:langSysOff+4], noRequiredFeature)
	binary.BigEndian.PutUint16(data[langSysOff+4:langSysOff+6], 1)
	binary.BigEndian.PutUint16(data[langSysOff+6:langSysOff+8], 0)

	features := make([]FeatureRecord, numFeats)
	featIndices := make([]int, numFeats)
	for i := 0; i < numFeats; i++ {
		features[i] = FeatureRecord{Tag: 0x6c696761, Offset: featOff}
		featIndices[i] = i
	}
	scripts := make([]ScriptRecord, 2000)
	for i := range scripts {
		scripts[i] = ScriptRecord{Tag: TagScriptArab, Offset: scriptOff}
	}

	gsub := &GSUB{
		Data:        data,
		ScriptList:  &ScriptList{Scripts: scripts},
		FeatureList: &FeatureList{Features: features},
		LookupList:  &LookupList{Lookups: []*LookupTable{{Type: 1, SubtableOffsets: []uint16{0}}}},
	}

	start := time.Now()
	got := gsub.SubstituteFeatures([]int{10}, featIndices)
	if len(got) != 1 || got[0] != 11 {
		t.Fatalf("SubstituteFeatures = %v, want [11]", got)
	}
	budget := 100
	gotRun, _ := gsub.SubstituteRunDetailedWithBudget([]int{10}, TagScriptArab, DirRTL, nil, 0, &budget)
	if len(gotRun) != 1 {
		t.Fatalf("SubstituteRunDetailedWithBudget len = %d, want 1", len(gotRun))
	}
	collected := gsub.CollectOutputGlyphsForScripts([]uint32{TagScriptArab})
	if len(collected) != 1 || collected[0] != 11 {
		t.Fatalf("CollectOutputGlyphsForScripts = %v, want [11]", collected)
	}

	// Same aliased features on GPOS.
	gpos := &GPOS{
		Data:        data,
		ScriptList:  &ScriptList{Scripts: scripts},
		FeatureList: &FeatureList{Features: features},
		LookupList:  &LookupList{Lookups: []*LookupTable{{Type: 1, SubtableOffsets: []uint16{0}}}},
	}
	pos := make([]GlyphPosition, 1)
	gposBudget := 100
	gpos.PositionDefaultDetailedForRunWithLigCompsBudgetInto([]int{10}, nil, TagScriptArab, DirLTR, pos, &gposBudget)
	gpos.PositionFeaturesDetailedInto([]int{10}, featIndices, pos)

	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("aliased feature/script traversal took too long: %v", elapsed)
	}
}

func TestLayout_AdversarialUnsortedCoverageAndClassDefBinarySearch(t *testing.T) {
	// H11: Unsorted/overlapping CoverageFormat1, CoverageFormat2, and ClassDefFormat2
	// must build a sorted index at parse time, preserve first-match semantics, and run in O(log N).
	t.Run("CoverageFormat1", func(t *testing.T) {
		const n = 4096
		data := make([]byte, 4+n*2)
		binary.BigEndian.PutUint16(data[0:2], 1)
		binary.BigEndian.PutUint16(data[2:4], n)
		// Reverse order with duplicate glyph 100 appearing at index 10 and index 500.
		for i := 0; i < n; i++ {
			g := uint16(n - i)
			if i == 10 || i == 500 {
				g = 100
			}
			binary.BigEndian.PutUint16(data[4+i*2:6+i*2], g)
		}
		cov, err := parseCoverage(data, 0)
		if err != nil {
			t.Fatalf("parseCoverage Format1 failed: %v", err)
		}
		// Duplicate glyph 100 must return its FIRST index (10).
		if got := cov.GetIndex(100); got != 10 {
			t.Fatalf("GetIndex(100) = %d, want 10 (first occurrence)", got)
		}
		if got := cov.GetIndex(n); got != 0 {
			t.Fatalf("GetIndex(%d) = %d, want 0", n, got)
		}
		if got := cov.GetIndex(9999); got != -1 {
			t.Fatalf("GetIndex(9999) = %d, want -1", got)
		}
	})

	t.Run("CoverageFormat2Overlapping", func(t *testing.T) {
		// Unsorted + overlapping ranges:
		// range 0: [50..60] startCov=100
		// range 1: [40..55] startCov=200 (overlaps 50..55, but range 0 has priority!)
		// range 2: [80..70] invalid inverted range (must be ignored)
		// range 3: [10..20] startCov=0
		ranges := []RangeRecord{
			{Start: 50, End: 60, StartCoverageIndex: 100},
			{Start: 40, End: 55, StartCoverageIndex: 200},
			{Start: 80, End: 70, StartCoverageIndex: 300},
			{Start: 10, End: 20, StartCoverageIndex: 0},
		}
		data := make([]byte, 4+len(ranges)*6)
		binary.BigEndian.PutUint16(data[0:2], 2)
		binary.BigEndian.PutUint16(data[2:4], uint16(len(ranges)))
		for i, r := range ranges {
			binary.BigEndian.PutUint16(data[4+i*6:6+i*6], r.Start)
			binary.BigEndian.PutUint16(data[6+i*6:8+i*6], r.End)
			binary.BigEndian.PutUint16(data[8+i*6:10+i*6], r.StartCoverageIndex)
		}
		cov, err := parseCoverage(data, 0)
		if err != nil {
			t.Fatalf("parseCoverage Format2 failed: %v", err)
		}
		// Compare against reference linear scan for every glyph 0..100.
		ref := func(g int) int {
			for _, r := range ranges {
				if g >= int(r.Start) && g <= int(r.End) {
					return int(r.StartCoverageIndex) + (g - int(r.Start))
				}
			}
			return -1
		}
		for g := 0; g <= 100; g++ {
			if got, want := cov.GetIndex(g), ref(g); got != want {
				t.Fatalf("CoverageFormat2 GetIndex(%d) = %d, want %d", g, got, want)
			}
		}
	})

	t.Run("ClassDefFormat2Overlapping", func(t *testing.T) {
		ranges := []ClassRangeRecord{
			{Start: 50, End: 60, Class: 3},
			{Start: 45, End: 55, Class: 0}, // class 0 earlier than range 2 must still override range 2 on [45..49]!
			{Start: 40, End: 65, Class: 7},
			{Start: 90, End: 80, Class: 9}, // inverted, ignored
			{Start: 5, End: 10, Class: 2},
		}
		data := make([]byte, 4+len(ranges)*6)
		binary.BigEndian.PutUint16(data[0:2], 2)
		binary.BigEndian.PutUint16(data[2:4], uint16(len(ranges)))
		for i, r := range ranges {
			binary.BigEndian.PutUint16(data[4+i*6:6+i*6], r.Start)
			binary.BigEndian.PutUint16(data[6+i*6:8+i*6], r.End)
			binary.BigEndian.PutUint16(data[8+i*6:10+i*6], r.Class)
		}
		cd, err := parseClassDef(data, 0)
		if err != nil {
			t.Fatalf("parseClassDef Format2 failed: %v", err)
		}
		ref := func(g int) int {
			for _, r := range ranges {
				if g >= int(r.Start) && g <= int(r.End) {
					return int(r.Class)
				}
			}
			return 0
		}
		for g := 0; g <= 100; g++ {
			if got, want := cd.GetClass(g), ref(g); got != want {
				t.Fatalf("ClassDefFormat2 GetClass(%d) = %d, want %d", g, got, want)
			}
		}
	})
}

func TestGSUB_AdversarialNestedSliceCopyAndPreCapAllocationAndBudget(t *testing.T) {
	// H11:
	// 1. Nested MultipleSubst with len(replacement)==1 updates in-place (no full buffer copy).
	// 2. MultipleSubst with huge glyphCount > maxReplacementLen is rejected BEFORE allocating.
	// 3. Nested MultipleSubst with length change charges tail-copy cost and terminates quickly on large buffer.
	// 4. Context matching with thousands of ignored glyphs charges budget in next/prevLookupGlyphIndex.
	data := make([]byte, 128)

	// Subtable 0 at 0: ChainingContext Format 3 matching [10] -> calls Lookup 1 (MultipleSubst 1->1)
	binary.BigEndian.PutUint16(data[0:2], 3)
	binary.BigEndian.PutUint16(data[2:4], 0)
	binary.BigEndian.PutUint16(data[4:6], 1)
	binary.BigEndian.PutUint16(data[6:8], 16) // cov at 16
	binary.BigEndian.PutUint16(data[8:10], 0)
	binary.BigEndian.PutUint16(data[10:12], 1)
	binary.BigEndian.PutUint16(data[12:14], 0)
	binary.BigEndian.PutUint16(data[14:16], 1) // Lookup 1
	putCoverageFormat1(data, 16, 10)

	// Subtable 1 at 32: MultipleSubst 10 -> [11] (len 1 in-place fast path)
	binary.BigEndian.PutUint16(data[32:34], 1)
	binary.BigEndian.PutUint16(data[34:36], 8)  // cov at 40
	binary.BigEndian.PutUint16(data[36:38], 1)  // seqCount
	binary.BigEndian.PutUint16(data[38:40], 14) // seq at 46
	putCoverageFormat1(data, 40, 10)
	binary.BigEndian.PutUint16(data[46:48], 1)
	binary.BigEndian.PutUint16(data[48:50], 11)

	// Subtable 2 at 64: MultipleSubst 10 -> [10, 10] (length-changing)
	binary.BigEndian.PutUint16(data[64:66], 1)
	binary.BigEndian.PutUint16(data[66:68], 8)  // cov at 72
	binary.BigEndian.PutUint16(data[68:70], 1)  // seqCount
	binary.BigEndian.PutUint16(data[70:72], 14) // seq at 78
	putCoverageFormat1(data, 72, 10)
	binary.BigEndian.PutUint16(data[78:80], 2)
	binary.BigEndian.PutUint16(data[80:82], 10)
	binary.BigEndian.PutUint16(data[82:84], 10)

	// Subtable 3 at 96: ChainingContext Format 3 matching [10] -> calls Lookup 2 (expanding)
	binary.BigEndian.PutUint16(data[96:98], 3)
	binary.BigEndian.PutUint16(data[98:100], 0)
	binary.BigEndian.PutUint16(data[100:102], 1)
	binary.BigEndian.PutUint16(data[102:104], 16) // cov at 112
	binary.BigEndian.PutUint16(data[104:106], 0)
	binary.BigEndian.PutUint16(data[106:108], 1)
	binary.BigEndian.PutUint16(data[108:110], 0)
	binary.BigEndian.PutUint16(data[110:112], 2) // Lookup 2
	putCoverageFormat1(data, 112, 10)

	lCtx1 := &LookupTable{Type: 6, SubtableOffsets: []uint16{0}}
	lMult1 := &LookupTable{Type: 2, SubtableOffsets: []uint16{32}}
	lMult2 := &LookupTable{Type: 2, SubtableOffsets: []uint16{64}}
	lCtx2 := &LookupTable{Type: 6, SubtableOffsets: []uint16{96}}
	lExt := &LookupTable{Type: 7, SubtableOffsets: []uint16{}} // test empty ext cache

	gsub := &GSUB{
		Data:       data,
		LookupList: &LookupList{Lookups: []*LookupTable{lCtx1, lMult1, lMult2, lCtx2, lExt}},
	}

	// Verify 1->1 nested MultipleSubst produces exact result.
	in := make([]int, 500)
	for i := range in {
		in[i] = 10
	}
	out := gsub.applyLookup(lCtx1, in)
	if len(out) != 500 || out[0] != 11 || out[499] != 11 {
		t.Fatalf("nested 1->1 MultipleSubst failed: len=%d first=%d last=%d", len(out), out[0], out[len(out)-1])
	}

	// Verify tail-copy cost charges session.opsLeft on length-changing nested MultipleSubst.
	session := newGSUBSession(4096)
	session.opsLeft = 100
	bigIn := make([]int, 4096)
	bigIn[0] = 10
	res := gsub.applyContextLookupAt(lMult2, bigIn, 0, len(bigIn), 0, session)
	if res.matched {
		t.Fatalf("expected length-changing nested MultipleSubst with huge tail and small budget (100) to be rejected by tail-copy budget")
	}

	// Verify MultipleSubst rejects glyphCount > maxReplacementLen BEFORE allocating.
	hugeMult := make([]byte, 14+2+60000*2)
	binary.BigEndian.PutUint16(hugeMult[0:2], 1)
	binary.BigEndian.PutUint16(hugeMult[2:4], 8)
	binary.BigEndian.PutUint16(hugeMult[4:6], 1)
	binary.BigEndian.PutUint16(hugeMult[6:8], 14)
	putCoverageFormat1(hugeMult, 8, 10)
	binary.BigEndian.PutUint16(hugeMult[14:16], 60000)
	hugeGSUB := &GSUB{
		Data:       hugeMult,
		LookupList: &LookupList{Lookups: []*LookupTable{{Type: 2, SubtableOffsets: []uint16{0}}}},
	}
	subs := hugeGSUB.getMultipleSubstSubtables(hugeGSUB.LookupList.Lookups[0])
	if repl, ok := hugeGSUB.firstMultipleSubstitutionFrom(subs, 10, 100, newGSUBSession(1)); ok || repl != nil {
		t.Fatalf("expected firstMultipleSubstitutionFrom to reject glyphCount 60000 > maxReplacementLen 100")
	}

	// Verify ignored-glyph scan in nextLookupGlyphIndexBudgeted / matchIndexesBudgeted consumes ops.
	gdef := &GDEF{
		GlyphClassDef: &ClassDefFormat1{StartGlyph: 50, Classes: []uint16{gdefGlyphClassMark}},
	}
	ignoreMarksLookup := &LookupTable{Flag: lookupFlagIgnoreMarks}
	glyphsWithMarks := make([]int, 5000)
	glyphsWithMarks[0] = 10
	for i := 1; i < len(glyphsWithMarks)-1; i++ {
		glyphsWithMarks[i] = 50 // mark (ignored)
	}
	glyphsWithMarks[len(glyphsWithMarks)-1] = 20
	ops := 50
	rule := &contextSubstRule{
		input: []glyphMatcher{exactGlyphMatcher(10), exactGlyphMatcher(20)},
	}
	if _, ok := rule.matchIndexesBudgeted(gdef, ignoreMarksLookup, glyphsWithMarks, 0, len(glyphsWithMarks), &ops); ok {
		t.Fatal("expected matchIndexesBudgeted to stop when ops budget is exhausted while skipping ignored glyphs")
	}
	if ops != 0 {
		t.Fatalf("expected ops to be drained to 0, got %d", ops)
	}
}

func TestGPOS_Adversarial32BitOverflowSafety(t *testing.T) {
	// L-GPOS32: Large index * count products (which could overflow signed 32-bit int)
	// must safely fail bounds checks using uint64 arithmetic without panicking.
	data := make([]byte, 32)
	// BaseArray / Mark2Array / LigatureArray at offset 0 with count = 65535
	binary.BigEndian.PutUint16(data[0:2], 65535)
	gpos := &GPOS{Data: data}

	if _, ok := gpos.readBaseArrayAnchor(0, 65534, 65534, 65535); ok {
		t.Fatal("expected readBaseArrayAnchor with huge index*markClassCount to fail bounds check")
	}
	if _, ok := gpos.readMark2ArrayAnchor(0, 65534, 65534, 65535); ok {
		t.Fatal("expected readMark2ArrayAnchor with huge index*markClassCount to fail bounds check")
	}
	// LigatureArray at 0 pointing to LigatureAttach at 4 with componentCount=65535
	binary.BigEndian.PutUint16(data[2:4], 4)
	binary.BigEndian.PutUint16(data[4:6], 65535)
	if _, ok := gpos.readLigatureArrayAnchor(0, 0, 65534, 65534, 65535); ok {
		t.Fatal("expected readLigatureArrayAnchor with huge component*markClassCount to fail bounds check")
	}

	// PairPos Format 2 with class1Count=65535, class2Count=65535, class2RecordSize=16.
	// 65534 * 65535 * 16 = ~68.7 billion (overflows 32-bit int!).
	st := parsedPairPosSubtable{
		valid:              true,
		format:             2,
		coverage:           &CoverageFormat1{Glyphs: []uint16{10}},
		valFormat1:         0x000F,
		valFormat2:         0x000F,
		valueSize1:         8,
		valueSize2:         8,
		class2RecordSize:   16,
		classDef1:          &ClassDefFormat1{StartGlyph: 10, Classes: []uint16{65534}},
		classDef2:          &ClassDefFormat1{StartGlyph: 20, Classes: []uint16{65534}},
		class1Count:        65535,
		class2Count:        65535,
		classRecordsOffset: 16,
	}
	positions := make([]GlyphPosition, 2)
	if matched, _ := gpos.applyPairPosSubtablesAt([]parsedPairPosSubtable{st}, []int{10, 20}, positions, 0, 1, newGPOSSession(2)); matched {
		t.Fatal("expected PairPos Format 2 with huge class product to fail bounds check cleanly")
	}
}

func TestParseLookupList_C1_OverlappingRawSubtableBudgetAndCapHint(t *testing.T) {
	// C-1a: 64 distinct overlapping LookupTable offsets, each declaring 10,000 duplicate
	// subtable offsets (640,000 raw > maxLookupListTotalSubtables = 262,144, though only 64
	// after deduplication). ParseLookupList must enforce the raw budget BEFORE allocating/looping.
	t.Run("overlapping_raw_subtable_budget_rejected", func(t *testing.T) {
		const numLookups = 64
		const subCount = 10000
		const stride = 6 // distinct LookupTable headers spaced 6 bytes apart
		listSize := 2 + numLookups*2
		headersStart := listSize
		// Every LookupTable at headersStart + i*stride has count=subCount; ensure trailing buffer
		// covers 6 + subCount*2 bytes past the last header.
		data := make([]byte, headersStart+numLookups*stride+6+subCount*2+16)
		binary.BigEndian.PutUint16(data[0:2], numLookups)
		for i := 0; i < numLookups; i++ {
			ltOff := headersStart + i*stride
			binary.BigEndian.PutUint16(data[2+i*2:4+i*2], uint16(ltOff))
			binary.BigEndian.PutUint16(data[ltOff:ltOff+2], 1)   // Type 1
			binary.BigEndian.PutUint16(data[ltOff+2:ltOff+4], 0) // Flag 0
			binary.BigEndian.PutUint16(data[ltOff+4:ltOff+6], subCount)
		}
		if _, err := ParseLookupList(data, 0); err == nil {
			t.Fatal("expected ParseLookupList to reject raw subtable count exceeding maxLookupListTotalSubtables")
		}
	})

	// C-1b: Single LookupTable with 4,096 duplicate subtable offsets must cap initial slice capacity
	// so deduplicated lookups never retain huge unused backing arrays.
	t.Run("deduplicated_lookup_caps_backing_slice_capacity", func(t *testing.T) {
		const subCount = 4096
		ltOff := 4
		data := make([]byte, ltOff+6+subCount*2+8)
		binary.BigEndian.PutUint16(data[0:2], 1)
		binary.BigEndian.PutUint16(data[2:4], uint16(ltOff))
		binary.BigEndian.PutUint16(data[ltOff:ltOff+2], 1)
		binary.BigEndian.PutUint16(data[ltOff+4:ltOff+6], subCount)
		subRel := uint16(6 + subCount*2)
		for i := 0; i < subCount; i++ {
			binary.BigEndian.PutUint16(data[ltOff+6+i*2:ltOff+8+i*2], subRel)
		}

		ll, err := ParseLookupList(data, 0)
		if err != nil {
			t.Fatalf("ParseLookupList failed: %v", err)
		}
		lt := ll.Lookups[0]
		if len(lt.subtableOffsets) != 1 || len(lt.SubtableOffsets) != 1 {
			t.Fatalf("expected deduplicated len=1, got (%d, %d)", len(lt.subtableOffsets), len(lt.SubtableOffsets))
		}
		if cap(lt.subtableOffsets) > 64 || cap(lt.SubtableOffsets) > 64 {
			t.Fatalf("expected capped capacity <= 64, got (%d, %d)", cap(lt.subtableOffsets), cap(lt.SubtableOffsets))
		}
	})
}

func TestLayout_H4a_ContextNullAndDuplicateRuleLoopBudget(t *testing.T) {
	// H-4a: In all 4 context/chaining-context Format 1 & 2 parsers, inner rule loops
	// must consume budget unconditionally BEFORE ruleRel==0, seenRule, or ruleCache checks.
	const ruleCount = 20000
	buildSubtable := func(format uint16, chained bool, duplicateRel bool) []byte {
		headerSize := 6
		if format == 2 && !chained {
			headerSize = 8
		} else if format == 2 && chained {
			headerSize = 12
		}
		covOff := headerSize + 2
		ruleSetOff := covOff + 6
		ruleOff := ruleSetOff + 2 + ruleCount*2
		data := make([]byte, ruleOff+16)
		binary.BigEndian.PutUint16(data[0:2], format)
		binary.BigEndian.PutUint16(data[2:4], uint16(covOff))
		if format == 1 {
			binary.BigEndian.PutUint16(data[4:6], 1)
			binary.BigEndian.PutUint16(data[6:8], uint16(ruleSetOff))
		} else if !chained {
			binary.BigEndian.PutUint16(data[4:6], 0)
			binary.BigEndian.PutUint16(data[6:8], 1)
			binary.BigEndian.PutUint16(data[8:10], uint16(ruleSetOff))
		} else {
			binary.BigEndian.PutUint16(data[4:6], 0)
			binary.BigEndian.PutUint16(data[6:8], 0)
			binary.BigEndian.PutUint16(data[8:10], 0)
			binary.BigEndian.PutUint16(data[10:12], 1)
			binary.BigEndian.PutUint16(data[12:14], uint16(ruleSetOff))
		}
		putCoverageFormat1(data, covOff, 10)
		binary.BigEndian.PutUint16(data[ruleSetOff:ruleSetOff+2], ruleCount)
		if duplicateRel {
			rel := uint16(ruleOff - ruleSetOff)
			for i := 0; i < ruleCount; i++ {
				binary.BigEndian.PutUint16(data[ruleSetOff+2+i*2:ruleSetOff+4+i*2], rel)
			}
			// Invalid rule (glyphCount/inputCount=0) so ruleCache stores nil on first visit.
		}
		return data
	}

	cases := []struct {
		name    string
		format  uint16
		chained bool
	}{
		{"ContextF1", 1, false},
		{"ContextF2", 2, false},
		{"ChainContextF1", 1, true},
		{"ChainContextF2", 2, true},
	}
	for _, tc := range cases {
		for _, dup := range []bool{false, true} {
			mode := "null"
			if dup {
				mode = "dup"
			}
			t.Run(tc.name+"_"+mode, func(t *testing.T) {
				data := buildSubtable(tc.format, tc.chained, dup)
				meta := newLayoutMetaCache()
				meta.remainingContextElements = 500
				if tc.chained {
					_, _ = parseChainingContextSubtableDataCached(data, 0, &meta)
				} else {
					_, _ = parseContextSubtableDataCached(data, 0, &meta)
				}
				if meta.remainingContextElements != 0 {
					t.Fatalf("expected budget (500) to be drained to 0 by %d %s rules, got remaining=%d",
						ruleCount, mode, meta.remainingContextElements)
				}
			})
		}
	}
}

func TestLayout_H4b_LazyMatchAllocationContextAndLigature(t *testing.T) {
	// 1. contextSubstRule.matchIndexesBudgeted must reject immediately when len(input) > limit-index
	//    and grow lazily from stackBuf[:1] with zero heap allocations on mismatch.
	const ruleLen = 16384
	matchers := make([]glyphMatcher, ruleLen)
	matchers[0] = exactGlyphMatcher(10)
	for i := 1; i < ruleLen; i++ {
		matchers[i] = exactGlyphMatcher(99)
	}
	rule := &contextSubstRule{input: matchers}

	shortGlyphs := []int{10, 20}
	if _, ok := rule.matchIndexesBudgeted(nil, nil, shortGlyphs, 0, len(shortGlyphs), nil); ok {
		t.Fatal("expected short input mismatch")
	}
	if allocs := testing.AllocsPerRun(50, func() {
		_, _ = rule.matchIndexesBudgeted(nil, nil, shortGlyphs, 0, len(shortGlyphs), nil)
	}); allocs != 0 {
		t.Fatalf("short input fast-reject allocated %.1f times, want 0", allocs)
	}

	longGlyphs := make([]int, ruleLen+16)
	longGlyphs[0] = 10
	for i := 1; i < len(longGlyphs); i++ {
		longGlyphs[i] = 20 // mismatches at i=1
	}
	if allocs := testing.AllocsPerRun(50, func() {
		_, _ = rule.matchIndexesBudgeted(nil, nil, longGlyphs, 0, len(longGlyphs), nil)
	}); allocs != 0 {
		t.Fatalf("mismatched long context rule allocated %.1f times, want 0", allocs)
	}

	// 2. GSUB.firstLigatureSubstitutionFrom must grow compBuf lazily from stackIndexes[:1]
	//    with zero heap allocations on mismatch against a long ligature.
	const compCount = 8192
	ligData := make([]byte, 32+compCount*2)
	binary.BigEndian.PutUint16(ligData[0:2], 1)  // format 1
	binary.BigEndian.PutUint16(ligData[2:4], 8)  // cov at 8
	binary.BigEndian.PutUint16(ligData[4:6], 1)  // ligSetCount = 1
	binary.BigEndian.PutUint16(ligData[6:8], 16) // ligSet at 16
	putCoverageFormat1(ligData, 8, 10)
	binary.BigEndian.PutUint16(ligData[16:18], 1) // ligCount = 1
	binary.BigEndian.PutUint16(ligData[18:20], 4) // lig at 20
	binary.BigEndian.PutUint16(ligData[20:22], 77)
	binary.BigEndian.PutUint16(ligData[22:24], compCount)
	for j := 0; j < compCount-1; j++ {
		binary.BigEndian.PutUint16(ligData[24+j*2:26+j*2], 99)
	}
	lookup := &LookupTable{Type: 4, SubtableOffsets: []uint16{0}}
	gsub := &GSUB{
		Data:       ligData,
		LookupList: &LookupList{Lookups: []*LookupTable{lookup}},
	}
	subs := gsub.getLigatureSubstSubtables(lookup)
	session := newGSUBSession(len(longGlyphs))
	if allocs := testing.AllocsPerRun(50, func() {
		session.opsLeft = 10000
		if _, ok := gsub.firstLigatureSubstitutionFrom(lookup, subs, longGlyphs, 0, len(longGlyphs), session); ok {
			t.Fatal("unexpected ligature match")
		}
	}); allocs != 0 {
		t.Fatalf("mismatched long ligature allocated %.1f times, want 0", allocs)
	}
}

func TestGSUB_H4c_NoOpLookupsZeroCopyAndCallerIsolation(t *testing.T) {
	// Build a GSUB containing:
	// - single subst 10 -> 11 (to check caller slice isolation)
	// - multiple subst 99 -> [99, 99] (valid subtable, no match on glyph 5)
	// - ligature subst [99, 98] -> 97 (valid subtable, no match on glyph 5)
	// - zero-subtable lookups for types 1, 2, 3, 4, 5, 6, 8
	// - invalid type 7 extension & unsupported type 99
	data := make([]byte, 128)
	// 0: SingleSubst 10 -> 11
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 6)
	binary.BigEndian.PutUint16(data[4:6], 1)
	putCoverageFormat1(data, 6, 10)
	// 32: MultipleSubst 99 -> [99, 99]
	binary.BigEndian.PutUint16(data[32:34], 1)
	binary.BigEndian.PutUint16(data[34:36], 8)
	binary.BigEndian.PutUint16(data[36:38], 1)
	binary.BigEndian.PutUint16(data[38:40], 14)
	putCoverageFormat1(data, 40, 99)
	binary.BigEndian.PutUint16(data[46:48], 2)
	binary.BigEndian.PutUint16(data[48:50], 99)
	binary.BigEndian.PutUint16(data[50:52], 99)
	// 64: LigatureSubst [99, 98] -> 97
	binary.BigEndian.PutUint16(data[64:66], 1)
	binary.BigEndian.PutUint16(data[66:68], 8)
	binary.BigEndian.PutUint16(data[68:70], 1)
	binary.BigEndian.PutUint16(data[70:72], 14)
	putCoverageFormat1(data, 72, 99)
	binary.BigEndian.PutUint16(data[78:80], 1)
	binary.BigEndian.PutUint16(data[80:82], 4)
	binary.BigEndian.PutUint16(data[82:84], 97)
	binary.BigEndian.PutUint16(data[84:86], 2)
	binary.BigEndian.PutUint16(data[86:88], 98)

	lSingle := &LookupTable{Type: 1, SubtableOffsets: []uint16{0}}
	lMult := &LookupTable{Type: 2, SubtableOffsets: []uint16{32}}
	lLig := &LookupTable{Type: 4, SubtableOffsets: []uint16{64}}
	noOpLookups := []*LookupTable{
		nil,
		{Type: 7},
		{Type: 99},
		{Type: 1},
		{Type: 2},
		{Type: 3},
		{Type: 4},
		{Type: 5},
		{Type: 6},
		{Type: 8},
		lMult,
		lLig,
	}
	gsub := &GSUB{
		Data:       data,
		LookupList: &LookupList{Lookups: append([]*LookupTable{lSingle}, noOpLookups...)},
	}

	// Verify applyLookup does NOT mutate caller's input slice.
	callerIn := []int{10, 20}
	got := gsub.applyLookup(lSingle, callerIn)
	if callerIn[0] != 10 {
		t.Fatalf("applyLookup mutated caller input slice: %v", callerIn)
	}
	if len(got) != 2 || got[0] != 11 || got[1] != 20 {
		t.Fatalf("applyLookup = %v, want [11 20]", got)
	}

	// Warm caches, then verify zero allocations and zero slice copies on no-op lookups.
	buf := make([]int, 1024)
	for i := range buf {
		buf[i] = 5
	}
	session := newGSUBSession(len(buf))
	for _, lt := range noOpLookups {
		out := gsub.applyLookupSession(lt, buf, session)
		if &out[0] != &buf[0] {
			t.Fatalf("lookup %+v copied input buffer on no-op path", lt)
		}
	}
	if allocs := testing.AllocsPerRun(20, func() {
		session.opsLeft = 100000
		for _, lt := range noOpLookups {
			buf = gsub.applyLookupSession(lt, buf, session)
		}
	}); allocs != 0 {
		t.Fatalf("no-op lookups allocated %.1f times per pass, want 0", allocs)
	}

	// Verify full-buffer allocation in MultipleSubst / LigatureSubst is gated by ops budget.
	bigBuf := make([]int, 4096)
	bigBuf[0] = 99
	bigBuf[1] = 98
	tight := newGSUBSession(len(bigBuf))
	tight.opsLeft = 100 // < 4096/16 + 1 = 257
	if out := gsub.applyMultipleSubstSession(lMult, bigBuf, tight); &out[0] != &bigBuf[0] {
		t.Fatal("expected MultipleSubst full-buffer copy to be rejected when budget < len/16+1")
	}
	tight.opsLeft = 100
	if out := gsub.applyLigatureSubstSession(lLig, bigBuf, tight); &out[0] != &bigBuf[0] {
		t.Fatal("expected LigatureSubst full-buffer copy to be rejected when budget < len/16+1")
	}
}

func TestGSUB_H4d_ExecuteContextRuleInputIndexesRemapBudget(t *testing.T) {
	// Build a MultipleSubst lookup (10 -> [10, 10]) invoked 200 times at the LAST glyph
	// of a 4,000-glyph inputIndexes slice so tailCost is tiny (1 op), isolating the
	// O(len(inputIndexes)) remap cost in executeContextRule.
	data := make([]byte, 64)
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 8)
	binary.BigEndian.PutUint16(data[4:6], 1)
	binary.BigEndian.PutUint16(data[6:8], 14)
	putCoverageFormat1(data, 8, 10)
	binary.BigEndian.PutUint16(data[14:16], 2)
	binary.BigEndian.PutUint16(data[16:18], 10)
	binary.BigEndian.PutUint16(data[18:20], 10)

	gsub := &GSUB{
		Data:       data,
		LookupList: &LookupList{Lookups: []*LookupTable{{Type: 2, SubtableOffsets: []uint16{0}}}},
	}

	const n = 4000
	glyphs := make([]int, n)
	inputIndexes := make([]int, n)
	for i := 0; i < n; i++ {
		glyphs[i] = 1
		inputIndexes[i] = i
	}
	glyphs[n-1] = 10

	const numRecords = 200
	records := make([]chainSubstRecord, numRecords)
	for i := range records {
		records[i] = chainSubstRecord{index: n - 1, lookupIndex: 0}
	}
	rule := &contextSubstRule{substRecords: records}

	session := newGSUBSession(n)
	session.opsLeft = 500 // enough for at most ~1 remap (4000/16+1 = 251 ops each)
	res := gsub.executeContextRule(rule, inputIndexes, glyphs, 0, 0, session)
	if session.opsLeft != 0 {
		t.Fatalf("expected executeContextRule remap budget to drain opsLeft to 0, got %d", session.opsLeft)
	}
	// Each executed record adds 1 glyph; with opsLeft=500 and remap cost 251, at most 2 records can run.
	if added := len(res.glyphs) - n; added > 2 {
		t.Fatalf("expected remap budget to stop after <=2 expansions, got %d expansions", added)
	}
}

func TestLayout_M4_MultiRunBiDiCachingBudgetAndConcurrency(t *testing.T) {
	// Build a table with 4,000 lookups (only 2 active), 1,000 scripts, and 1,000 features
	// including Arabic 'init' (10 -> 110) and Latin 'liga' (10,20 -> 99) in GSUB,
	// plus Latin 'kern' (+50 XAdvance on 10) in GPOS.
	const numLookups = 4000
	const numScripts = 1000
	const numFeatures = 1000

	data := make([]byte, 512)
	// 0: SingleSubst 10 -> 110 (Arabic init)
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 6)
	binary.BigEndian.PutUint16(data[4:6], 100)
	putCoverageFormat1(data, 6, 10)

	// 32: SingleSubst 10 -> 210 (Latin liga/ccmp)
	binary.BigEndian.PutUint16(data[32:34], 1)
	binary.BigEndian.PutUint16(data[34:36], 6)
	binary.BigEndian.PutUint16(data[36:38], 200)
	putCoverageFormat1(data, 38, 10)

	// 64: GPOS SinglePosFormat1: glyph 10 -> XAdvance +50
	binary.BigEndian.PutUint16(data[64:66], 1)
	binary.BigEndian.PutUint16(data[66:68], 8) // cov at 72
	binary.BigEndian.PutUint16(data[68:70], 0x0004)
	binary.BigEndian.PutUint16(data[70:72], 50)
	putCoverageFormat1(data, 72, 10)

	// 96: FeatureTable A (1 lookup: index 0)
	featOffA := 96
	binary.BigEndian.PutUint16(data[featOffA:featOffA+2], 0)
	binary.BigEndian.PutUint16(data[featOffA+2:featOffA+4], 1)
	binary.BigEndian.PutUint16(data[featOffA+4:featOffA+6], 0)

	// 112: FeatureTable B (1 lookup: index 1)
	featOffB := 112
	binary.BigEndian.PutUint16(data[featOffB:featOffB+2], 0)
	binary.BigEndian.PutUint16(data[featOffB+2:featOffB+4], 1)
	binary.BigEndian.PutUint16(data[featOffB+4:featOffB+6], 1)

	// 128: ScriptTable Arab -> default LangSys at +4 (132): feature index 0 ('init')
	arabScriptOff := 128
	binary.BigEndian.PutUint16(data[arabScriptOff:arabScriptOff+2], 4)
	binary.BigEndian.PutUint16(data[arabScriptOff+2:arabScriptOff+4], 0)
	binary.BigEndian.PutUint16(data[arabScriptOff+4:arabScriptOff+6], 0)
	binary.BigEndian.PutUint16(data[arabScriptOff+6:arabScriptOff+8], noRequiredFeature)
	binary.BigEndian.PutUint16(data[arabScriptOff+8:arabScriptOff+10], 1)
	binary.BigEndian.PutUint16(data[arabScriptOff+10:arabScriptOff+12], 0)

	// 160: ScriptTable Latn -> default LangSys at +4 (164): feature index 1 ('ccmp'/'kern')
	latnScriptOff := 160
	binary.BigEndian.PutUint16(data[latnScriptOff:latnScriptOff+2], 4)
	binary.BigEndian.PutUint16(data[latnScriptOff+2:latnScriptOff+4], 0)
	binary.BigEndian.PutUint16(data[latnScriptOff+4:latnScriptOff+6], 0)
	binary.BigEndian.PutUint16(data[latnScriptOff+6:latnScriptOff+8], noRequiredFeature)
	binary.BigEndian.PutUint16(data[latnScriptOff+8:latnScriptOff+10], 1)
	binary.BigEndian.PutUint16(data[latnScriptOff+10:latnScriptOff+12], 1)

	scripts := make([]ScriptRecord, numScripts)
	for i := 0; i < numScripts-2; i++ {
		scripts[i] = ScriptRecord{Tag: 0x78787878, Offset: latnScriptOff} // dummy tags
	}
	scripts[numScripts-2] = ScriptRecord{Tag: TagScriptArab, Offset: arabScriptOff}
	scripts[numScripts-1] = ScriptRecord{Tag: TagScriptLatn, Offset: latnScriptOff}

	gsubFeatures := make([]FeatureRecord, numFeatures)
	gposFeatures := make([]FeatureRecord, numFeatures)
	for i := range gsubFeatures {
		gsubFeatures[i] = FeatureRecord{Tag: 0x73733031, Offset: featOffA}
		gposFeatures[i] = FeatureRecord{Tag: 0x73733031, Offset: featOffA}
	}
	gsubFeatures[0] = FeatureRecord{Tag: TagFeatInit, Offset: featOffA}
	gsubFeatures[1] = FeatureRecord{Tag: TagFeatCcmp, Offset: featOffB}
	gposFeatures[0] = FeatureRecord{Tag: 0x6d61726b, Offset: featOffA} // "mark" (inactive on empty)
	gposFeatures[1] = FeatureRecord{Tag: 0x6b65726e, Offset: featOffB} // "kern"

	gsubLookups := make([]*LookupTable, numLookups)
	gposLookups := make([]*LookupTable, numLookups)
	gsubLookups[0] = &LookupTable{Type: 1, SubtableOffsets: []uint16{0}}
	gsubLookups[1] = &LookupTable{Type: 1, SubtableOffsets: []uint16{32}}
	gposLookups[0] = &LookupTable{Type: 1}
	gposLookups[1] = &LookupTable{Type: 1, SubtableOffsets: []uint16{64}}
	for i := 2; i < numLookups; i++ {
		gsubLookups[i] = &LookupTable{Type: 1}
		gposLookups[i] = &LookupTable{Type: 1}
	}

	makeTables := func() (*GSUB, *GPOS) {
		return &GSUB{
				Data:        data,
				ScriptList:  &ScriptList{Scripts: scripts},
				FeatureList: &FeatureList{Features: gsubFeatures},
				LookupList:  &LookupList{Lookups: gsubLookups},
			}, &GPOS{
				Data:        data,
				ScriptList:  &ScriptList{Scripts: scripts},
				FeatureList: &FeatureList{Features: gposFeatures},
				LookupList:  &LookupList{Lookups: gposLookups},
			}
	}

	// 1. Cache-miss budget exhaustion must NOT poison the cache!
	gsub, gpos := makeTables()
	tinyBudget := 5
	outTiny, _ := gsub.SubstituteRunDetailedWithBudget([]int{10}, TagScriptLatn, DirLTR, nil, 0, &tinyBudget)
	if tinyBudget != 0 || outTiny[0] != 10 {
		t.Fatalf("expected tiny budget (5) to exhaust during script scan: budget=%d out=%v", tinyBudget, outTiny)
	}
	tinyPosBudget := 5
	posTiny := make([]GlyphPosition, 1)
	gpos.PositionDefaultDetailedForRunWithLigCompsBudgetInto([]int{10}, nil, TagScriptLatn, DirLTR, posTiny, &tinyPosBudget)
	if tinyPosBudget != 0 || posTiny[0].XAdvance != 0 {
		t.Fatalf("expected tiny GPOS budget (5) to exhaust during script scan: budget=%d pos=%+v", tinyPosBudget, posTiny[0])
	}

	// Now with normal budget, the unpoisoned cache must resolve and shape accurately!
	fullBudget := 50000
	outLatn, _ := gsub.SubstituteRunDetailedWithBudget([]int{10}, TagScriptLatn, DirLTR, nil, 0, &fullBudget)
	if len(outLatn) != 1 || outLatn[0] != 210 {
		t.Fatalf("Latn shaping after tiny-budget miss = %v, want [210]", outLatn)
	}
	outArab, _ := gsub.SubstituteRunDetailedWithBudget([]int{10}, TagScriptArab, DirRTL, []uint32{FeatureMaskInit}, 0, &fullBudget)
	if len(outArab) != 1 || outArab[0] != 110 {
		t.Fatalf("Arab shaping = %v, want [110]", outArab)
	}
	posLatn := make([]GlyphPosition, 1)
	gposBudget := 50000
	gpos.PositionDefaultDetailedForRunWithLigCompsBudgetInto([]int{10}, nil, TagScriptLatn, DirLTR, posLatn, &gposBudget)
	if posLatn[0].XAdvance != 50 {
		t.Fatalf("GPOS Latn XAdvance = %d, want 50", posLatn[0].XAdvance)
	}
	if !gpos.HasKernFeatureForScript(TagScriptLatn) {
		t.Fatal("expected HasKernFeatureForScript(latn) == true")
	}
	if gpos.HasKernFeatureForScript(TagScriptArab) {
		t.Fatal("expected HasKernFeatureForScript(arab) == false")
	}

	// 2. 2,000 alternating BiDi runs must hit the compact cache without scanning 4,000 inactive lookups.
	start := time.Now()
	const runs = 2000
	runBudget := 200000
	gposRunBudget := 200000
	for i := 0; i < runs; i++ {
		if i%2 == 0 {
			o, _ := gsub.SubstituteRunDetailedWithBudget([]int{10}, TagScriptLatn, DirLTR, nil, 0, &runBudget)
			if o[0] != 210 {
				t.Fatalf("run %d Latn = %v, want [210]", i, o)
			}
			p := make([]GlyphPosition, 1)
			gpos.PositionDefaultDetailedForRunWithLigCompsBudgetInto([]int{10}, nil, TagScriptLatn, DirLTR, p, &gposRunBudget)
			if p[0].XAdvance != 50 || !gpos.HasKernFeatureForScript(TagScriptLatn) {
				t.Fatalf("run %d GPOS Latn mismatch", i)
			}
		} else {
			o, _ := gsub.SubstituteRunDetailedWithBudget([]int{10}, TagScriptArab, DirRTL, []uint32{FeatureMaskInit}, 0, &runBudget)
			if o[0] != 110 {
				t.Fatalf("run %d Arab = %v, want [110]", i, o)
			}
			p := make([]GlyphPosition, 1)
			gpos.PositionDefaultDetailedForRunWithLigCompsBudgetInto([]int{10}, nil, TagScriptArab, DirRTL, p, &gposRunBudget)
			if gpos.HasKernFeatureForScript(TagScriptArab) {
				t.Fatalf("run %d GPOS Arab unexpected kern", i)
			}
		}
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("%d alternating BiDi runs took too long: %v", runs, elapsed)
	}
	// Each cached 1-glyph run with 1 active lookup should consume only a handful of ops (< 20),
	// nowhere near 4,000 lookups * 2,000 runs.
	if runBudget < 150000 || gposRunBudget < 150000 {
		t.Fatalf("cached multi-run BiDi drained unexpected ops: gsubLeft=%d gposLeft=%d", runBudget, gposRunBudget)
	}

	// 3. Concurrent access under -race.
	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				if (id+i)%2 == 0 {
					o, _ := gsub.SubstituteRunDetailed([]int{10}, TagScriptLatn, DirLTR, nil)
					if len(o) != 1 || o[0] != 210 {
						t.Errorf("concurrent Latn = %v", o)
						return
					}
					if !gpos.HasKernFeatureForScript(TagScriptLatn) {
						t.Errorf("concurrent HasKern(latn) = false")
						return
					}
				} else {
					o, _ := gsub.SubstituteRunDetailed([]int{10}, TagScriptArab, DirRTL, []uint32{FeatureMaskInit})
					if len(o) != 1 || o[0] != 110 {
						t.Errorf("concurrent Arab = %v", o)
						return
					}
					p := make([]GlyphPosition, 1)
					gpos.PositionDefaultDetailedForRunInto([]int{10}, TagScriptArab, DirRTL, p)
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestGSUB_2B1_CollectOutputGlyphsContextBudgetAndDedup(t *testing.T) {
	// Helper to build a GSUB with 1 script (latn) -> 1 LangSys -> 1 feature referencing all lookups 0..numLookups-1.
	buildGSUBWithLookups := func(data []byte, lookups []*LookupTable) *GSUB {
		scriptOff := len(data)
		langSysOff := scriptOff + 4
		featOff := langSysOff + 8
		featSize := 4 + len(lookups)*2
		buf := make([]byte, featOff+featSize)
		copy(buf, data)
		// Script table at scriptOff: defaultLangSysOffset = 4, langSysCount = 0
		binary.BigEndian.PutUint16(buf[scriptOff:scriptOff+2], 4)
		binary.BigEndian.PutUint16(buf[scriptOff+2:scriptOff+4], 0)
		// LangSys at langSysOff: lookupOrder=0, req=0xFFFF, featCount=1, featIdx[0]=0
		binary.BigEndian.PutUint16(buf[langSysOff+2:langSysOff+4], 0xFFFF)
		binary.BigEndian.PutUint16(buf[langSysOff+4:langSysOff+6], 1)
		binary.BigEndian.PutUint16(buf[langSysOff+6:langSysOff+8], 0)
		// Feature table at featOff: params=0, lookupCount=len(lookups), indices 0..len-1
		binary.BigEndian.PutUint16(buf[featOff+2:featOff+4], uint16(len(lookups)))
		for i := range lookups {
			binary.BigEndian.PutUint16(buf[featOff+4+i*2:featOff+6+i*2], uint16(i))
		}
		return &GSUB{
			Data:        buf,
			ScriptList:  &ScriptList{Scripts: []ScriptRecord{{Tag: TagScriptLatn, Offset: scriptOff}}},
			FeatureList: &FeatureList{Features: []FeatureRecord{{Tag: TagFeatLiga, Offset: featOff}}},
			LookupList:  &LookupList{Lookups: lookups},
		}
	}

	// Build a SingleSubst Format 1 subtable (12 bytes) at off in buf mapping glyph 10 -> outGlyph.
	putSingleSubst := func(buf []byte, off int, outGlyph uint16) {
		binary.BigEndian.PutUint16(buf[off:off+2], 1)             // format 1
		binary.BigEndian.PutUint16(buf[off+2:off+4], 6)           // cov at +6
		binary.BigEndian.PutUint16(buf[off+4:off+6], outGlyph-10) // delta
		binary.BigEndian.PutUint16(buf[off+6:off+8], 1)           // cov format 1
		binary.BigEndian.PutUint16(buf[off+8:off+10], 1)          // glyphCount = 1
		binary.BigEndian.PutUint16(buf[off+10:off+12], 10)        // glyph[0] = 10
	}

	// Build a valid ContextSubst Format 1 subtable at off with 1 minimal ruleSet at index 0
	// and ruleSetCount-1 empty ruleSets (offsets 0).
	// Size = 6 + ruleSetCount*2 + 6 (coverage) + 4 (SubRuleSet) + 4 (SubRule) = 20 + ruleSetCount*2.
	putSparseContextF1 := func(buf []byte, off int, ruleSetCount int) {
		covRel := 6 + ruleSetCount*2
		ruleSetRel := covRel + 6
		binary.BigEndian.PutUint16(buf[off:off+2], 1)
		binary.BigEndian.PutUint16(buf[off+2:off+4], uint16(covRel))
		binary.BigEndian.PutUint16(buf[off+4:off+6], uint16(ruleSetCount))
		binary.BigEndian.PutUint16(buf[off+6:off+8], uint16(ruleSetRel)) // ruleSets[0] valid
		covOff := off + covRel
		binary.BigEndian.PutUint16(buf[covOff:covOff+2], 1)
		binary.BigEndian.PutUint16(buf[covOff+2:covOff+4], 1)
		binary.BigEndian.PutUint16(buf[covOff+4:covOff+6], 10)
		rsOff := off + ruleSetRel
		binary.BigEndian.PutUint16(buf[rsOff:rsOff+2], 1)   // subRuleCount = 1
		binary.BigEndian.PutUint16(buf[rsOff+2:rsOff+4], 4) // subRule[0] at +4
		binary.BigEndian.PutUint16(buf[rsOff+4:rsOff+6], 1) // glyphCount = 1
		binary.BigEndian.PutUint16(buf[rsOff+6:rsOff+8], 0) // substCount = 0
	}

	hasGlyph := func(glyphs []int, want int) bool {
		for _, g := range glyphs {
			if g == want {
				return true
			}
		}
		return false
	}

	// 1. Shared contextual subtable referenced by 2,000 lookups is deduplicated via seenRuleSetTables
	//    so it traverses its 10,000 ruleSets once and still reaches the trailing SingleSubst lookup.
	t.Run("shared_context_subtable_deduped_across_lookups", func(t *testing.T) {
		const (
			sharedLookups = 2000
			ruleSetCount  = 10000
			sentinelGlyph = 777
		)
		ctxSize := 20 + ruleSetCount*2
		data := make([]byte, ctxSize+12)
		putSparseContextF1(data, 0, ruleSetCount)
		putSingleSubst(data, ctxSize, sentinelGlyph)

		lookups := make([]*LookupTable, sharedLookups+1)
		for i := 0; i < sharedLookups; i++ {
			lookups[i] = &LookupTable{Type: 5, subtableOffsets: []int{0}}
		}
		lookups[sharedLookups] = &LookupTable{Type: 1, subtableOffsets: []int{ctxSize}}

		gsub := buildGSUBWithLookups(data, lookups)
		if subs := gsub.getContextualSubtables(lookups[0], false); len(subs) != 1 || len(subs[0].ruleSets) != ruleSetCount {
			t.Fatalf("expected valid parsed context subtable with %d ruleSets, got len(subs)=%d", ruleSetCount, len(subs))
		}
		start := time.Now()
		got := gsub.CollectOutputGlyphsForScripts([]uint32{TagScriptLatn})
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("shared contextual CollectOutputGlyphsForScripts took too long: %v", elapsed)
		}
		if !hasGlyph(got, sentinelGlyph) {
			t.Fatalf("expected shared contextual subtable dedup to preserve budget and collect sentinel glyph %d, got %v", sentinelGlyph, got)
		}
	})

	// 2. Distinct contextual subtables with empty ruleSets exceeding maxCollectSteps (262,144)
	//    must consume steps at the top of `for _, rules := range st.ruleSets` and stop early.
	t.Run("distinct_empty_rule_sets_consume_step_budget", func(t *testing.T) {
		const (
			numCtxLookups = 30
			ruleSetCount  = 10000 // 30 * 10,000 = 300,000 > maxCollectSteps (262,144)
			sentinelGlyph = 888
		)
		ctxSize := 20 + ruleSetCount*2
		data := make([]byte, numCtxLookups*ctxSize+12)
		lookups := make([]*LookupTable, numCtxLookups+1)
		for i := 0; i < numCtxLookups; i++ {
			off := i * ctxSize
			putSparseContextF1(data, off, ruleSetCount)
			lookups[i] = &LookupTable{Type: 5, subtableOffsets: []int{off}}
		}
		singleOff := numCtxLookups * ctxSize
		putSingleSubst(data, singleOff, sentinelGlyph)
		lookups[numCtxLookups] = &LookupTable{Type: 1, subtableOffsets: []int{singleOff}}

		gsub := buildGSUBWithLookups(data, lookups)
		if subs := gsub.getContextualSubtables(lookups[0], false); len(subs) != 1 || len(subs[0].ruleSets) != ruleSetCount {
			t.Fatalf("expected valid parsed context subtable with %d ruleSets, got len(subs)=%d", ruleSetCount, len(subs))
		}
		got := gsub.CollectOutputGlyphsForScripts([]uint32{TagScriptLatn})
		if hasGlyph(got, sentinelGlyph) {
			t.Fatalf("expected 300,000 empty ruleSets to exhaust step budget before reaching sentinel glyph %d", sentinelGlyph)
		}
	})

	// 3. Duplicate ruleSets across distinct ruleSet tables, nil rules, and duplicate rules
	//    must each consume step budget unconditionally at the top of both loops.
	t.Run("dup_rule_sets_nil_rules_and_dup_rules_consume_step_budget", func(t *testing.T) {
		const (
			numCtxLookups = 30
			entriesEach   = 10000 // 30 * 10,000 = 300,000 > maxCollectSteps (262,144)
			sentinelGlyph = 999
		)
		sharedRule := &contextSubstRule{}
		sharedRuleSlice := []*contextSubstRule{sharedRule}

		modes := []string{"dup_rule_sets", "nil_rules", "dup_rules"}
		for _, mode := range modes {
			t.Run(mode, func(t *testing.T) {
				data := make([]byte, 12)
				putSingleSubst(data, 0, sentinelGlyph)

				lookups := make([]*LookupTable, numCtxLookups+1)
				for i := 0; i < numCtxLookups; i++ {
					lookups[i] = &LookupTable{Type: 5}
				}
				lookups[numCtxLookups] = &LookupTable{Type: 1, subtableOffsets: []int{0}}
				gsub := buildGSUBWithLookups(data, lookups)

				cache := gsub.ensureCacheLocked()
				for i := 0; i < numCtxLookups; i++ {
					var rs [][]*contextSubstRule
					switch mode {
					case "dup_rule_sets":
						rs = make([][]*contextSubstRule, entriesEach)
						for j := range rs {
							rs[j] = sharedRuleSlice
						}
					case "nil_rules":
						rules := make([]*contextSubstRule, entriesEach)
						rs = [][]*contextSubstRule{rules}
					case "dup_rules":
						rules := make([]*contextSubstRule, entriesEach)
						for j := range rules {
							rules[j] = sharedRule
						}
						rs = [][]*contextSubstRule{rules}
					}
					cache.lookupContext[lookups[i]] = []parsedContextSubtable{
						{valid: true, format: 1, ruleSets: rs},
					}
				}

				got := gsub.CollectOutputGlyphsForScripts([]uint32{TagScriptLatn})
				if hasGlyph(got, sentinelGlyph) {
					t.Fatalf("mode %s: expected 300,000 entries to exhaust step budget before reaching sentinel glyph %d", mode, sentinelGlyph)
				}
			})
		}
	})
}

func TestLayout_2B3_BudgetedFeatureSelectionAndHasKern(t *testing.T) {
	// Helper: build minimal Script(defaultLangSys -> featureIdx) + Feature(lookupIdx) + SingleSubst(in->out) / SinglePos(xAdv).
	buildSingleSubstBytes := func(inGlyph, outGlyph uint16) []byte {
		b := make([]byte, 12)
		binary.BigEndian.PutUint16(b[0:2], 1)
		binary.BigEndian.PutUint16(b[2:4], 6)
		binary.BigEndian.PutUint16(b[4:6], outGlyph-inGlyph)
		binary.BigEndian.PutUint16(b[6:8], 1)
		binary.BigEndian.PutUint16(b[8:10], 1)
		binary.BigEndian.PutUint16(b[10:12], inGlyph)
		return b
	}
	buildSinglePosBytes := func(glyph uint16, xAdv int16) []byte {
		b := make([]byte, 14)
		binary.BigEndian.PutUint16(b[0:2], 1)            // Format 1
		binary.BigEndian.PutUint16(b[2:4], 8)            // Coverage at +8
		binary.BigEndian.PutUint16(b[4:6], 0x0004)       // ValueFormat: XAdvance
		binary.BigEndian.PutUint16(b[6:8], uint16(xAdv)) // XAdvance
		binary.BigEndian.PutUint16(b[8:10], 1)           // Cov format 1
		binary.BigEndian.PutUint16(b[10:12], 1)          // count 1
		binary.BigEndian.PutUint16(b[12:14], glyph)      // glyph
		return b
	}

	// 1. GPOS.HasKernFeatureForScript: bounded by minLayoutOpBudget and must NOT cache incomplete results.
	t.Run("has_kern_budget_and_no_cache_poisoning", func(t *testing.T) {
		const (
			scriptOff = 0
			langOff   = 4
			featOff   = 12
			posOff    = 18
		)
		data := make([]byte, posOff+14)
		binary.BigEndian.PutUint16(data[scriptOff:scriptOff+2], 4)
		binary.BigEndian.PutUint16(data[langOff+2:langOff+4], 0xFFFF)
		binary.BigEndian.PutUint16(data[langOff+4:langOff+6], 1)
		binary.BigEndian.PutUint16(data[langOff+6:langOff+8], 0)
		binary.BigEndian.PutUint16(data[featOff+2:featOff+4], 1)
		binary.BigEndian.PutUint16(data[featOff+4:featOff+6], 0)
		copy(data[posOff:], buildSinglePosBytes(10, 50))

		const dummyScripts = minLayoutOpBudget + 2000
		scripts := make([]ScriptRecord, dummyScripts+1)
		for i := 0; i < dummyScripts; i++ {
			scripts[i] = ScriptRecord{Tag: 0x61616161, Offset: scriptOff}
		}
		scripts[dummyScripts] = ScriptRecord{Tag: TagScriptLatn, Offset: scriptOff}

		gpos := &GPOS{
			Data:        data,
			ScriptList:  &ScriptList{Scripts: scripts},
			FeatureList: &FeatureList{Features: []FeatureRecord{{Tag: 0x6b65726e, Offset: featOff}}},
			LookupList:  &LookupList{Lookups: []*LookupTable{{Type: 1, subtableOffsets: []int{posOff}}}},
		}

		// Exhausts budget during script scan -> returns false and MUST NOT cache false.
		if gpos.HasKernFeatureForScript(TagScriptLatn) {
			t.Fatal("expected HasKernFeatureForScript to stop early when script scan exceeds minLayoutOpBudget")
		}
		if gpos.cache != nil {
			if _, cached := gpos.cache.hasKern[TagScriptLatn]; cached {
				t.Fatal("HasKernFeatureForScript cached incomplete result after budget exhaustion")
			}
		}

		// Trimming scripts on the SAME GPOS instance must now resolve true and populate cache.
		gpos.ScriptList.Scripts = scripts[dummyScripts:]
		if !gpos.HasKernFeatureForScript(TagScriptLatn) {
			t.Fatal("expected HasKernFeatureForScript to return true after unpoisoned retry")
		}
		if gpos.cache == nil || !gpos.cache.hasKern[TagScriptLatn] {
			t.Fatal("expected completed HasKernFeatureForScript result to be cached")
		}

		// Fallback path (nil ScriptList, > minLayoutOpBudget features with kern at the end) must also bound & not cache.
		const dummyFeats = minLayoutOpBudget + 500
		feats := make([]FeatureRecord, dummyFeats+1)
		for i := 0; i < dummyFeats; i++ {
			feats[i] = FeatureRecord{Tag: 0x76657274, Offset: featOff} // 'vert'
		}
		feats[dummyFeats] = FeatureRecord{Tag: 0x6b65726e, Offset: featOff} // 'kern'
		gposFallback := &GPOS{
			Data:        data,
			FeatureList: &FeatureList{Features: feats},
			LookupList:  &LookupList{Lookups: []*LookupTable{{Type: 1, subtableOffsets: []int{posOff}}}},
		}
		if gposFallback.HasKernFeatureForScript(TagScriptLatn) {
			t.Fatal("expected fallback HasKernFeatureForScript to stop when feature scan exceeds minLayoutOpBudget")
		}
		if gposFallback.cache != nil {
			if _, cached := gposFallback.cache.hasKern[TagScriptLatn]; cached {
				t.Fatal("fallback HasKernFeatureForScript cached incomplete result after budget exhaustion")
			}
		}
	})

	// 2. GSUB.SubstituteDefaultForScript preserves exact isDefaultGSUBFeatureTag semantics
	//    (does NOT activate ltra/ltrm/rtla/vert, DOES activate liga + RequiredFeatureIndex)
	//    and enforces session op budget during script/feature selection.
	t.Run("substitute_default_for_script_semantics_and_budget", func(t *testing.T) {
		var data []byte
		appendSub := func(in, out uint16) int {
			off := len(data)
			data = append(data, buildSingleSubstBytes(in, out)...)
			return off
		}
		offLiga := appendSub(10, 11)
		offLtra := appendSub(11, 12)
		offLtrm := appendSub(11, 13)
		offRtla := appendSub(11, 14)
		offVert := appendSub(11, 15)
		offReq := appendSub(20, 21)

		appendFeat := func(lookupIdx uint16) int {
			off := len(data)
			data = append(data, 0, 0, 0, 1, byte(lookupIdx>>8), byte(lookupIdx))
			return off
		}
		fLiga := appendFeat(0)
		fLtra := appendFeat(1)
		fLtrm := appendFeat(2)
		fRtla := appendFeat(3)
		fVert := appendFeat(4)
		fReq := appendFeat(5)

		// Script latn: DefaultLangSys with req=0xFFFF, features=[0,1,2,3,4]
		latnScriptOff := len(data)
		data = append(data, 0, 4, 0, 0) // defaultLangSysOffset=4, langSysCount=0
		data = append(data, 0, 0, 0xFF, 0xFF, 0, 5, 0, 0, 0, 1, 0, 2, 0, 3, 0, 4)

		// Script DFLT: DefaultLangSys with req=5 (non-default tag 'reqf'), features=[]
		dfltScriptOff := len(data)
		data = append(data, 0, 4, 0, 0)
		data = append(data, 0, 0, 0, 5, 0, 0)

		features := []FeatureRecord{
			{Tag: TagFeatLiga, Offset: fLiga},
			{Tag: TagFeatLtra, Offset: fLtra},
			{Tag: TagFeatLtrm, Offset: fLtrm},
			{Tag: TagFeatRtla, Offset: fRtla},
			{Tag: 0x76657274, Offset: fVert}, // 'vert'
			{Tag: 0x72657166, Offset: fReq},  // 'reqf'
		}
		lookups := []*LookupTable{
			{Type: 1, subtableOffsets: []int{offLiga}},
			{Type: 1, subtableOffsets: []int{offLtra}},
			{Type: 1, subtableOffsets: []int{offLtrm}},
			{Type: 1, subtableOffsets: []int{offRtla}},
			{Type: 1, subtableOffsets: []int{offVert}},
			{Type: 1, subtableOffsets: []int{offReq}},
		}

		gsub := &GSUB{
			Data: data,
			ScriptList: &ScriptList{Scripts: []ScriptRecord{
				{Tag: tagDefaultScriptUpper, Offset: dfltScriptOff},
				{Tag: TagScriptLatn, Offset: latnScriptOff},
			}},
			FeatureList: &FeatureList{Features: features},
			LookupList:  &LookupList{Lookups: lookups},
		}

		// Latn: only 'liga' applies (10 -> 11); ltra/ltrm/rtla/vert MUST NOT apply.
		if got := gsub.SubstituteDefaultForScript([]int{10}, TagScriptLatn); len(got) != 1 || got[0] != 11 {
			t.Fatalf("SubstituteDefaultForScript(latn) = %v, want [11] (exact isDefaultGSUBFeatureTag semantics)", got)
		}
		// DFLT: RequiredFeatureIndex (5 -> 20->21) applies even though tag 'reqf' is non-default.
		if got := gsub.SubstituteDefaultForScript([]int{20}, 0); len(got) != 1 || got[0] != 21 {
			t.Fatalf("SubstituteDefaultForScript(DFLT req) = %v, want [21]", got)
		}

		// Budget exhaustion: > minLayoutOpBudget scripts before latn must stop cleanly without applying liga.
		const dummyScripts = minLayoutOpBudget + 2000
		hugeScripts := make([]ScriptRecord, dummyScripts+1)
		for i := 0; i < dummyScripts; i++ {
			hugeScripts[i] = ScriptRecord{Tag: 0x61616161, Offset: latnScriptOff}
		}
		hugeScripts[dummyScripts] = ScriptRecord{Tag: TagScriptLatn, Offset: latnScriptOff}
		gsubHuge := &GSUB{
			Data:        data,
			ScriptList:  &ScriptList{Scripts: hugeScripts},
			FeatureList: &FeatureList{Features: features},
			LookupList:  &LookupList{Lookups: lookups},
		}
		if got := gsubHuge.SubstituteDefaultForScript([]int{10}, TagScriptLatn); len(got) != 1 || got[0] != 10 {
			t.Fatalf("SubstituteDefaultForScript with >minLayoutOpBudget scripts = %v, want [10]", got)
		}
	})

	// 3. GSUB.Substitute and GPOS.PositionDetailedInto enforce session op budget across
	//    both ScriptList selection and nil-ScriptList FeatureList fallback.
	t.Run("substitute_and_position_detailed_into_budgeted", func(t *testing.T) {
		const (
			scriptOff = 0
			langOff   = 4
			featOff   = 12
			subOff    = 18
			posOff    = 30
		)
		data := make([]byte, posOff+14)
		binary.BigEndian.PutUint16(data[scriptOff:scriptOff+2], 4)
		binary.BigEndian.PutUint16(data[langOff+2:langOff+4], 0xFFFF)
		binary.BigEndian.PutUint16(data[langOff+4:langOff+6], 1)
		binary.BigEndian.PutUint16(data[langOff+6:langOff+8], 0)
		binary.BigEndian.PutUint16(data[featOff+2:featOff+4], 1)
		binary.BigEndian.PutUint16(data[featOff+4:featOff+6], 0)
		copy(data[subOff:], buildSingleSubstBytes(10, 42))
		copy(data[posOff:], buildSinglePosBytes(10, 75))

		// Normal small table works for both.
		smallScripts := &ScriptList{Scripts: []ScriptRecord{{Tag: tagDefaultScriptUpper, Offset: scriptOff}}}
		gsubSmall := &GSUB{
			Data:        data,
			ScriptList:  smallScripts,
			FeatureList: &FeatureList{Features: []FeatureRecord{{Tag: TagFeatLiga, Offset: featOff}}},
			LookupList:  &LookupList{Lookups: []*LookupTable{{Type: 1, subtableOffsets: []int{subOff}}}},
		}
		if got := gsubSmall.Substitute([]int{10}); len(got) != 1 || got[0] != 42 {
			t.Fatalf("normal GSUB.Substitute = %v, want [42]", got)
		}
		gposSmall := &GPOS{
			Data:        data,
			ScriptList:  smallScripts,
			FeatureList: &FeatureList{Features: []FeatureRecord{{Tag: 0x6b65726e, Offset: featOff}}},
			LookupList:  &LookupList{Lookups: []*LookupTable{{Type: 1, subtableOffsets: []int{posOff}}}},
		}
		pos := make([]GlyphPosition, 1)
		gposSmall.PositionDetailedInto([]int{10}, pos)
		if pos[0].XAdvance != 75 {
			t.Fatalf("normal GPOS.PositionDetailedInto XAdvance = %d, want 75", pos[0].XAdvance)
		}

		// Oversized ScriptList (> minLayoutOpBudget scripts before DFLT) exhausts session budget.
		const over = minLayoutOpBudget + 2000
		hugeScripts := make([]ScriptRecord, over+1)
		for i := 0; i < over; i++ {
			hugeScripts[i] = ScriptRecord{Tag: 0x61616161, Offset: scriptOff}
		}
		hugeScripts[over] = ScriptRecord{Tag: tagDefaultScriptUpper, Offset: scriptOff}

		gsubHugeScripts := &GSUB{
			Data:        data,
			ScriptList:  &ScriptList{Scripts: hugeScripts},
			FeatureList: gsubSmall.FeatureList,
			LookupList:  gsubSmall.LookupList,
		}
		if got := gsubHugeScripts.Substitute([]int{10}); len(got) != 1 || got[0] != 10 {
			t.Fatalf("GSUB.Substitute with huge ScriptList = %v, want [10]", got)
		}
		gposHugeScripts := &GPOS{
			Data:        data,
			ScriptList:  &ScriptList{Scripts: hugeScripts},
			FeatureList: gposSmall.FeatureList,
			LookupList:  gposSmall.LookupList,
		}
		pos = make([]GlyphPosition, 1)
		gposHugeScripts.PositionDetailedInto([]int{10}, pos)
		if pos[0].XAdvance != 0 {
			t.Fatalf("GPOS.PositionDetailedInto with huge ScriptList XAdvance = %d, want 0", pos[0].XAdvance)
		}

		// Oversized nil-ScriptList fallback (> minLayoutOpBudget features with active lookup only on last feature).
		emptyFeatOff := len(data)
		dataFallback := append(append([]byte(nil), data...), 0, 0, 0, 0) // 0 lookups
		hugeFeats := make([]FeatureRecord, over+1)
		for i := 0; i < over; i++ {
			hugeFeats[i] = FeatureRecord{Tag: 0x61616161, Offset: emptyFeatOff}
		}
		hugeFeats[over] = FeatureRecord{Tag: TagFeatLiga, Offset: featOff}

		gsubHugeFeats := &GSUB{
			Data:        dataFallback,
			FeatureList: &FeatureList{Features: hugeFeats},
			LookupList:  gsubSmall.LookupList,
		}
		if got := gsubHugeFeats.Substitute([]int{10}); len(got) != 1 || got[0] != 10 {
			t.Fatalf("GSUB.Substitute nil-ScriptList huge FeatureList = %v, want [10]", got)
		}
		gposHugeFeats := &GPOS{
			Data:        dataFallback,
			FeatureList: &FeatureList{Features: hugeFeats},
			LookupList:  gposSmall.LookupList,
		}
		pos = make([]GlyphPosition, 1)
		gposHugeFeats.PositionDetailedInto([]int{10}, pos)
		if pos[0].XAdvance != 0 {
			t.Fatalf("GPOS.PositionDetailedInto nil-ScriptList huge FeatureList XAdvance = %d, want 0", pos[0].XAdvance)
		}
	})
}
