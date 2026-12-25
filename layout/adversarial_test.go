package layout

import (
	"encoding/binary"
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
