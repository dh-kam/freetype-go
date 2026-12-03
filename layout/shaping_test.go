package layout

import (
	"encoding/binary"
	"io"
	"os"
	"reflect"
	"sort"
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
	"github.com/dh-kam/freetype-go/helper"
)

func TestGSUB_Substitute_Single(t *testing.T) {
	// GSUB header (10 bytes)
	// ScriptList (10 bytes)
	// FeatureList (10 bytes)
	// LookupList (4 bytes)
	// LookupTable (8 bytes)
	// SingleSubst (10 bytes)
	// Coverage (6 bytes)
	data := make([]byte, 100)

	// GSUB Header
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 0)
	binary.BigEndian.PutUint16(data[4:6], 10)
	binary.BigEndian.PutUint16(data[6:8], 20)
	binary.BigEndian.PutUint16(data[8:10], 30)

	// ScriptList (emptyish)
	binary.BigEndian.PutUint16(data[10:12], 0)

	// FeatureList (emptyish)
	binary.BigEndian.PutUint16(data[20:22], 0)

	// LookupList
	binary.BigEndian.PutUint16(data[30:32], 1)
	binary.BigEndian.PutUint16(data[32:34], 4) // Offset to LookupTable from LookupList start (30+4=34)

	// LookupTable at 34
	binary.BigEndian.PutUint16(data[34:36], 1) // Type 1
	binary.BigEndian.PutUint16(data[36:38], 0) // Flag
	binary.BigEndian.PutUint16(data[38:40], 1) // Subtable count
	binary.BigEndian.PutUint16(data[40:42], 8) // Subtable offset from LookupTable start (34+8=42)

	// SingleSubst at 42 (Format 1)
	binary.BigEndian.PutUint16(data[42:44], 1)  // Format 1
	binary.BigEndian.PutUint16(data[44:46], 6)  // Coverage offset from SingleSubst start (42+6=48)
	binary.BigEndian.PutUint16(data[46:48], 10) // DeltaGlyphID

	// Coverage at 48
	binary.BigEndian.PutUint16(data[48:50], 1) // Format 1
	binary.BigEndian.PutUint16(data[50:52], 1) // Count
	binary.BigEndian.PutUint16(data[52:54], 1) // GlyphID 1

	gsub, err := ParseGSUB(data)
	if err != nil {
		t.Fatalf("ParseGSUB failed: %v", err)
	}

	glyphs := []int{1, 2, 3}
	result := gsub.Substitute(glyphs)

	if result[0] != 11 {
		t.Errorf("expected glyph 11, got %d", result[0])
	}
	if result[1] != 2 {
		t.Errorf("expected glyph 2, got %d", result[1])
	}
}

func TestGSUB_Substitute_Ligature(t *testing.T) {
	data := make([]byte, 200)

	// GSUB Header
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 0)
	binary.BigEndian.PutUint16(data[4:6], 10)
	binary.BigEndian.PutUint16(data[6:8], 20)
	binary.BigEndian.PutUint16(data[8:10], 30)

	// ScriptList (emptyish) at 10
	binary.BigEndian.PutUint16(data[10:12], 0)

	// FeatureList (emptyish) at 20
	binary.BigEndian.PutUint16(data[20:22], 0)

	// LookupList at 30
	binary.BigEndian.PutUint16(data[30:32], 1)
	binary.BigEndian.PutUint16(data[32:34], 4) // Offset to LookupTable from LookupList start (30+4=34)

	// LookupTable at 34
	binary.BigEndian.PutUint16(data[34:36], 4) // Type 4 (Ligature Substitution)
	binary.BigEndian.PutUint16(data[36:38], 0) // Flag
	binary.BigEndian.PutUint16(data[38:40], 1) // Subtable count
	binary.BigEndian.PutUint16(data[40:42], 8) // Subtable offset from LookupTable start (34+8=42)

	// LigatureSubst at 42 (Format 1)
	binary.BigEndian.PutUint16(data[42:44], 1)
	binary.BigEndian.PutUint16(data[44:46], 22) // Coverage offset from LigatureSubst start (42+22=64)
	binary.BigEndian.PutUint16(data[46:48], 1)  // LigSet count
	binary.BigEndian.PutUint16(data[48:50], 8)  // LigSet offset from LigatureSubst start (42+8=50)

	// LigSet at 50
	binary.BigEndian.PutUint16(data[50:52], 1) // LigCount
	binary.BigEndian.PutUint16(data[52:54], 4) // Lig offset from LigSet start (50+4=54)

	// Ligature at 54
	binary.BigEndian.PutUint16(data[54:56], 100) // LigGlyph (fi)
	binary.BigEndian.PutUint16(data[56:58], 2)   // CompCount
	binary.BigEndian.PutUint16(data[58:60], 11)  // Comp 2 (i)

	// Coverage at 64
	binary.BigEndian.PutUint16(data[64:66], 1)  // Format 1
	binary.BigEndian.PutUint16(data[66:68], 1)  // Count
	binary.BigEndian.PutUint16(data[68:70], 10) // GlyphID 10 (f)

	gsub, err := ParseGSUB(data)
	if err != nil {
		t.Fatalf("ParseGSUB failed: %v", err)
	}

	glyphs := []int{10, 11, 12}
	result := gsub.Substitute(glyphs)

	if len(result) != 2 {
		t.Errorf("expected 2 glyphs, got %d", len(result))
	}
	if result[0] != 100 {
		t.Errorf("expected glyph 100, got %d", result[0])
	}
	if result[1] != 12 {
		t.Errorf("expected glyph 12, got %d", result[1])
	}
}

func TestGSUB_Substitute_Multiple(t *testing.T) {
	data := make([]byte, 32)

	// MultipleSubst format 1 at 0: glyph 20 -> [21 22].
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 10)
	binary.BigEndian.PutUint16(data[4:6], 1)
	binary.BigEndian.PutUint16(data[6:8], 16)
	putCoverageFormat1(data, 10, 20)
	binary.BigEndian.PutUint16(data[16:18], 2)
	binary.BigEndian.PutUint16(data[18:20], 21)
	binary.BigEndian.PutUint16(data[20:22], 22)

	gsub := &GSUB{Data: data}
	lookup := &LookupTable{Type: 2, SubtableOffsets: []uint16{0}}
	got := gsub.applyLookup(lookup, []int{10, 20, 30})
	assertGlyphs(t, got, []int{10, 21, 22, 30})
}

func TestGSUB_Substitute_AlternateUsesFirstAlternate(t *testing.T) {
	data := make([]byte, 32)

	// AlternateSubst format 1 at 0: glyph 20 -> first alternate 120.
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 10)
	binary.BigEndian.PutUint16(data[4:6], 1)
	binary.BigEndian.PutUint16(data[6:8], 16)
	putCoverageFormat1(data, 10, 20)
	binary.BigEndian.PutUint16(data[16:18], 2)
	binary.BigEndian.PutUint16(data[18:20], 120)
	binary.BigEndian.PutUint16(data[20:22], 121)

	gsub := &GSUB{Data: data}
	lookup := &LookupTable{Type: 3, SubtableOffsets: []uint16{0}}
	got := gsub.applyLookup(lookup, []int{10, 20, 30})
	assertGlyphs(t, got, []int{10, 120, 30})
}

func TestGSUB_LookupFlagIgnoreMarksSkipsSingleSubstTargets(t *testing.T) {
	data := make([]byte, 18)

	// SingleSubst format 1 at 0 covers a base and a mark.
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 6)
	binary.BigEndian.PutUint16(data[4:6], 100)
	putCoverageFormat1(data, 6, 20, 500)

	gsub := &GSUB{Data: data, GDEF: makeTestGDEFWithMarks(500)}
	lookup := &LookupTable{
		Type:            1,
		Flag:            lookupFlagIgnoreMarks,
		SubtableOffsets: []uint16{0},
	}

	got := gsub.applyLookup(lookup, []int{20, 500})
	assertGlyphs(t, got, []int{120, 500})
}

func TestGSUB_MarkAttachmentTypeFiltersMarks(t *testing.T) {
	data := make([]byte, 18)

	// SingleSubst format 1 at 0 covers both marks.
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 6)
	binary.BigEndian.PutUint16(data[4:6], 100)
	putCoverageFormat1(data, 6, 500, 501)

	gsub := &GSUB{Data: data, GDEF: makeTestGDEFWithMarkAttachment(map[uint16]uint16{
		500: 1,
		501: 2,
	})}
	lookup := &LookupTable{
		Type:            1,
		Flag:            1 << 8,
		SubtableOffsets: []uint16{0},
	}

	got := gsub.applyLookup(lookup, []int{500, 501})
	assertGlyphs(t, got, []int{600, 501})
}

func TestGSUB_MarkFilteringSetFiltersMarks(t *testing.T) {
	data := make([]byte, 18)

	// SingleSubst format 1 at 0 covers both marks.
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 6)
	binary.BigEndian.PutUint16(data[4:6], 100)
	putCoverageFormat1(data, 6, 500, 501)

	gdef := makeTestGDEFWithMarks(500, 501)
	gdef.MarkGlyphSets = []CoverageTable{&CoverageFormat1{Glyphs: []uint16{501}}}
	gsub := &GSUB{Data: data, GDEF: gdef}
	lookup := &LookupTable{
		Type:             1,
		Flag:             lookupFlagUseMarkFilteringSet,
		SubtableOffsets:  []uint16{0},
		MarkFilteringSet: 0,
	}

	got := gsub.applyLookup(lookup, []int{500, 501})
	assertGlyphs(t, got, []int{500, 601})
}

func TestGSUB_LigatureSubstSkipsIgnoredMarksAndPreservesThem(t *testing.T) {
	data := make([]byte, 32)

	// LigatureSubst format 1 at 0: glyphs 10,11 -> 100.
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 22)
	binary.BigEndian.PutUint16(data[4:6], 1)
	binary.BigEndian.PutUint16(data[6:8], 8)
	binary.BigEndian.PutUint16(data[8:10], 1)
	binary.BigEndian.PutUint16(data[10:12], 4)
	binary.BigEndian.PutUint16(data[12:14], 100)
	binary.BigEndian.PutUint16(data[14:16], 2)
	binary.BigEndian.PutUint16(data[16:18], 11)
	putCoverageFormat1(data, 22, 10)

	gsub := &GSUB{Data: data, GDEF: makeTestGDEFWithMarks(500)}
	lookup := &LookupTable{
		Type:            4,
		Flag:            lookupFlagIgnoreMarks,
		SubtableOffsets: []uint16{0},
	}

	got := gsub.applyLookup(lookup, []int{10, 500, 11, 12})
	assertGlyphs(t, got, []int{100, 500, 12})
}

func TestGSUB_ContextMatchingSkipsIgnoredMarks(t *testing.T) {
	data := make([]byte, 48)

	// ContextSubst format 3 at 0: match 10,11 and apply lookup 1 to sequence index 1.
	binary.BigEndian.PutUint16(data[0:2], 3)
	binary.BigEndian.PutUint16(data[2:4], 2)
	binary.BigEndian.PutUint16(data[4:6], 1)
	binary.BigEndian.PutUint16(data[6:8], 18)
	binary.BigEndian.PutUint16(data[8:10], 24)
	binary.BigEndian.PutUint16(data[10:12], 1)
	binary.BigEndian.PutUint16(data[12:14], 1)
	putCoverageFormat1(data, 18, 10)
	putCoverageFormat1(data, 24, 11)

	// Nested SingleSubst format 1 at 30: glyph 11 -> 111.
	binary.BigEndian.PutUint16(data[30:32], 1)
	binary.BigEndian.PutUint16(data[32:34], 6)
	binary.BigEndian.PutUint16(data[34:36], 100)
	putCoverageFormat1(data, 36, 11)

	contextLookup := &LookupTable{
		Type:            5,
		Flag:            lookupFlagIgnoreMarks,
		SubtableOffsets: []uint16{0},
	}
	gsub := &GSUB{
		Data: data,
		GDEF: makeTestGDEFWithMarks(500),
		LookupList: &LookupList{Lookups: []*LookupTable{
			contextLookup,
			{Type: 1, Flag: lookupFlagIgnoreMarks, SubtableOffsets: []uint16{30}},
		}},
	}

	got := gsub.applyLookup(contextLookup, []int{10, 500, 11})
	assertGlyphs(t, got, []int{10, 500, 111})
}

func TestGPOS_Position_Pair(t *testing.T) {
	data := make([]byte, 200)

	// GPOS Header
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 0)
	binary.BigEndian.PutUint16(data[4:6], 10)
	binary.BigEndian.PutUint16(data[6:8], 20)
	binary.BigEndian.PutUint16(data[8:10], 30)

	// LookupList
	binary.BigEndian.PutUint16(data[30:32], 1)
	binary.BigEndian.PutUint16(data[32:34], 4)

	// LookupTable at 34
	binary.BigEndian.PutUint16(data[34:36], 2) // Type 2
	binary.BigEndian.PutUint16(data[36:38], 0)
	binary.BigEndian.PutUint16(data[38:40], 1)
	binary.BigEndian.PutUint16(data[40:42], 8)

	// PairAdj at 42
	binary.BigEndian.PutUint16(data[42:44], 1)      // Format 1
	binary.BigEndian.PutUint16(data[44:46], 10)     // Coverage offset (52)
	binary.BigEndian.PutUint16(data[46:48], 0x0004) // ValueFormat1 (XAdvance)
	binary.BigEndian.PutUint16(data[48:50], 0x0000) // ValueFormat2
	binary.BigEndian.PutUint16(data[50:52], 1)      // PairSet count
	binary.BigEndian.PutUint16(data[52:54], 14)     // PairSet offset (42+14=56)

	// Coverage at 52 (Re-fixed)
	binary.BigEndian.PutUint16(data[44:46], 20) // Coverage offset (42+20=62)
	binary.BigEndian.PutUint16(data[62:64], 1)
	binary.BigEndian.PutUint16(data[64:66], 1)  // Count
	binary.BigEndian.PutUint16(data[66:68], 20) // GlyphID 20

	// PairSet at 56
	binary.BigEndian.PutUint16(data[56:58], 1)      // PairValueCount
	binary.BigEndian.PutUint16(data[58:60], 21)     // SecondGlyph 21
	binary.BigEndian.PutUint16(data[60:62], 0xFFCE) // ValueRecord1 (XAdvance = -50)

	gpos, err := ParseGPOS(data)
	if err != nil {
		t.Fatalf("ParseGPOS failed: %v", err)
	}

	glyphs := []int{20, 21, 22}
	adj := gpos.Position(glyphs)

	if adj[0].X != -50 {
		t.Errorf("expected X adjustment -50, got %d", adj[0].X)
	}
}

func TestGPOS_Position_PairFormat2ClassPair(t *testing.T) {
	data := make([]byte, 180)

	// GPOS Header
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 0)
	binary.BigEndian.PutUint16(data[4:6], 10)
	binary.BigEndian.PutUint16(data[6:8], 20)
	binary.BigEndian.PutUint16(data[8:10], 30)

	// Empty ScriptList and FeatureList so Position applies all lookups.
	binary.BigEndian.PutUint16(data[10:12], 0)
	binary.BigEndian.PutUint16(data[20:22], 0)

	// LookupList at 30
	binary.BigEndian.PutUint16(data[30:32], 1)
	binary.BigEndian.PutUint16(data[32:34], 4)

	// LookupTable at 34
	binary.BigEndian.PutUint16(data[34:36], 2)
	binary.BigEndian.PutUint16(data[36:38], 0)
	binary.BigEndian.PutUint16(data[38:40], 1)
	binary.BigEndian.PutUint16(data[40:42], 8)

	// PairPos format 2 at 42.
	binary.BigEndian.PutUint16(data[42:44], 2)
	binary.BigEndian.PutUint16(data[44:46], 40)     // Coverage at 82
	binary.BigEndian.PutUint16(data[46:48], 0x0004) // ValueFormat1: XAdvance
	binary.BigEndian.PutUint16(data[48:50], 0x0001) // ValueFormat2: XPlacement
	binary.BigEndian.PutUint16(data[50:52], 46)     // ClassDef1 at 88
	binary.BigEndian.PutUint16(data[52:54], 54)     // ClassDef2 at 96
	binary.BigEndian.PutUint16(data[54:56], 2)      // Class1Count
	binary.BigEndian.PutUint16(data[56:58], 3)      // Class2Count

	// Class pair matrix at 58. Record size is 4 bytes.
	// Class1=1, Class2=1 adjusts first glyph advance by -80 and second placement by +15.
	binary.BigEndian.PutUint16(data[74:76], uint16(0xffb0))
	binary.BigEndian.PutUint16(data[76:78], 15)
	// Class1=1, Class2=2 adjusts first glyph advance by -30.
	binary.BigEndian.PutUint16(data[78:80], uint16(0xffe2))

	// Coverage at 82: only glyph 20 can start a pair adjustment.
	binary.BigEndian.PutUint16(data[82:84], 1)
	binary.BigEndian.PutUint16(data[84:86], 1)
	binary.BigEndian.PutUint16(data[86:88], 20)

	// ClassDef1 format 1 at 88: glyph 20 -> class 1.
	binary.BigEndian.PutUint16(data[88:90], 1)
	binary.BigEndian.PutUint16(data[90:92], 20)
	binary.BigEndian.PutUint16(data[92:94], 1)
	binary.BigEndian.PutUint16(data[94:96], 1)

	// ClassDef2 format 2 at 96: glyph 21 -> class 1, glyph 22 -> class 2.
	binary.BigEndian.PutUint16(data[96:98], 2)
	binary.BigEndian.PutUint16(data[98:100], 2)
	binary.BigEndian.PutUint16(data[100:102], 21)
	binary.BigEndian.PutUint16(data[102:104], 21)
	binary.BigEndian.PutUint16(data[104:106], 1)
	binary.BigEndian.PutUint16(data[106:108], 22)
	binary.BigEndian.PutUint16(data[108:110], 22)
	binary.BigEndian.PutUint16(data[110:112], 2)

	gpos, err := ParseGPOS(data)
	if err != nil {
		t.Fatalf("ParseGPOS failed: %v", err)
	}

	adj := gpos.Position([]int{20, 21, 20, 22, 99, 21})
	if adj[0].X != -80 {
		t.Fatalf("expected first pair X adjustment -80, got %d", adj[0].X)
	}
	if adj[1].X != 15 {
		t.Fatalf("expected second glyph X placement 15, got %d", adj[1].X)
	}
	if adj[2].X != -30 {
		t.Fatalf("expected class2 pair X adjustment -30, got %d", adj[2].X)
	}
	if adj[4] != (api.Vector{}) || adj[5] != (api.Vector{}) {
		t.Fatalf("expected uncovered first glyph pair to remain unchanged, got %+v %+v", adj[4], adj[5])
	}
}

func TestGPOS_PairPosSkipsIgnoredMarksBetweenPairGlyphs(t *testing.T) {
	data := make([]byte, 32)

	// PairPos format 1 at 0: glyph 20 followed by glyph 21 adjusts both glyphs.
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 24)
	binary.BigEndian.PutUint16(data[4:6], 0x0004)
	binary.BigEndian.PutUint16(data[6:8], 0x0001)
	binary.BigEndian.PutUint16(data[8:10], 1)
	binary.BigEndian.PutUint16(data[10:12], 12)
	binary.BigEndian.PutUint16(data[12:14], 1)
	binary.BigEndian.PutUint16(data[14:16], 21)
	binary.BigEndian.PutUint16(data[16:18], uint16(0xffce))
	binary.BigEndian.PutUint16(data[18:20], 15)
	putCoverageFormat1(data, 24, 20)

	gpos := &GPOS{Data: data, GDEF: makeTestGDEFWithMarks(500)}
	lookup := &LookupTable{
		Type:            2,
		Flag:            lookupFlagIgnoreMarks,
		SubtableOffsets: []uint16{0},
	}
	adjustments := make([]api.Vector, 3)

	gpos.applyLookup(lookup, []int{20, 500, 21}, adjustments)

	if adjustments[0].X != -50 {
		t.Fatalf("expected first pair glyph X adjustment -50, got %d", adjustments[0].X)
	}
	if adjustments[1] != (api.Vector{}) {
		t.Fatalf("expected ignored mark adjustment to remain zero, got %+v", adjustments[1])
	}
	if adjustments[2].X != 15 {
		t.Fatalf("expected second pair glyph X adjustment 15, got %d", adjustments[2].X)
	}
}

func TestGSUB_SubstituteUsesDefaultLangSysFeatures(t *testing.T) {
	data := make([]byte, 180)

	// GSUB Header
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 0)
	binary.BigEndian.PutUint16(data[4:6], 10)
	binary.BigEndian.PutUint16(data[6:8], 50)
	binary.BigEndian.PutUint16(data[8:10], 90)

	// ScriptList at 10: DFLT script with a DefaultLangSys selecting feature 0 only.
	binary.BigEndian.PutUint16(data[10:12], 1)
	binary.BigEndian.PutUint32(data[12:16], 0x44464c54)
	binary.BigEndian.PutUint16(data[16:18], 8)
	binary.BigEndian.PutUint16(data[18:20], 4) // DefaultLangSys at 22
	binary.BigEndian.PutUint16(data[20:22], 0)
	binary.BigEndian.PutUint16(data[22:24], 0)
	binary.BigEndian.PutUint16(data[24:26], 0xffff)
	binary.BigEndian.PutUint16(data[26:28], 1)
	binary.BigEndian.PutUint16(data[28:30], 0)

	// FeatureList at 50: feature 0 activates lookup 0; feature 1 activates lookup 1.
	binary.BigEndian.PutUint16(data[50:52], 2)
	binary.BigEndian.PutUint32(data[52:56], 0x74657374)
	binary.BigEndian.PutUint16(data[56:58], 14)
	binary.BigEndian.PutUint32(data[58:62], 0x73616c74)
	binary.BigEndian.PutUint16(data[62:64], 20)
	binary.BigEndian.PutUint16(data[64:66], 0)
	binary.BigEndian.PutUint16(data[66:68], 1)
	binary.BigEndian.PutUint16(data[68:70], 0)
	binary.BigEndian.PutUint16(data[70:72], 0)
	binary.BigEndian.PutUint16(data[72:74], 1)
	binary.BigEndian.PutUint16(data[74:76], 1)

	// LookupList at 90.
	binary.BigEndian.PutUint16(data[90:92], 2)
	binary.BigEndian.PutUint16(data[92:94], 6)  // Lookup 0 at 96
	binary.BigEndian.PutUint16(data[94:96], 40) // Lookup 1 at 130

	// Lookup 0 substitutes glyph 10 -> 11.
	binary.BigEndian.PutUint16(data[96:98], 1)
	binary.BigEndian.PutUint16(data[98:100], 0)
	binary.BigEndian.PutUint16(data[100:102], 1)
	binary.BigEndian.PutUint16(data[102:104], 8)
	binary.BigEndian.PutUint16(data[104:106], 1)
	binary.BigEndian.PutUint16(data[106:108], 6)
	binary.BigEndian.PutUint16(data[108:110], 1)
	binary.BigEndian.PutUint16(data[110:112], 1)
	binary.BigEndian.PutUint16(data[112:114], 1)
	binary.BigEndian.PutUint16(data[114:116], 10)

	// Lookup 1 would substitute glyph 11 -> 111 if all features were applied.
	binary.BigEndian.PutUint16(data[130:132], 1)
	binary.BigEndian.PutUint16(data[132:134], 0)
	binary.BigEndian.PutUint16(data[134:136], 1)
	binary.BigEndian.PutUint16(data[136:138], 8)
	binary.BigEndian.PutUint16(data[138:140], 1)
	binary.BigEndian.PutUint16(data[140:142], 6)
	binary.BigEndian.PutUint16(data[142:144], 100)
	binary.BigEndian.PutUint16(data[144:146], 1)
	binary.BigEndian.PutUint16(data[146:148], 1)
	binary.BigEndian.PutUint16(data[148:150], 11)

	gsub, err := ParseGSUB(data)
	if err != nil {
		t.Fatalf("ParseGSUB failed: %v", err)
	}

	got := gsub.Substitute([]int{10})
	if len(got) != 1 || got[0] != 11 {
		t.Fatalf("expected default LangSys to apply only feature 0 and produce [11], got %v", got)
	}
	if gotAll := gsub.SubstituteFeatures([]int{10}, []int{0, 1}); len(gotAll) != 1 || gotAll[0] != 111 {
		t.Fatalf("expected explicit all-feature substitution to produce [111], got %v", gotAll)
	}
}

func TestGSUB_ExtensionSubstSingle(t *testing.T) {
	data := make([]byte, 100)

	// GSUB Header
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 0)
	binary.BigEndian.PutUint16(data[4:6], 10)
	binary.BigEndian.PutUint16(data[6:8], 20)
	binary.BigEndian.PutUint16(data[8:10], 30)

	binary.BigEndian.PutUint16(data[10:12], 0)
	binary.BigEndian.PutUint16(data[20:22], 0)

	// LookupList at 30.
	binary.BigEndian.PutUint16(data[30:32], 1)
	binary.BigEndian.PutUint16(data[32:34], 4)

	// LookupTable at 34: ExtensionSubst.
	binary.BigEndian.PutUint16(data[34:36], 7)
	binary.BigEndian.PutUint16(data[36:38], 0)
	binary.BigEndian.PutUint16(data[38:40], 1)
	binary.BigEndian.PutUint16(data[40:42], 8)

	// ExtensionSubst at 42 wraps a SingleSubst subtable at 50.
	binary.BigEndian.PutUint16(data[42:44], 1)
	binary.BigEndian.PutUint16(data[44:46], 1)
	binary.BigEndian.PutUint32(data[46:50], 8)

	// SingleSubst format 1 at 50.
	binary.BigEndian.PutUint16(data[50:52], 1)
	binary.BigEndian.PutUint16(data[52:54], 6)
	binary.BigEndian.PutUint16(data[54:56], 5)

	// Coverage at 56.
	binary.BigEndian.PutUint16(data[56:58], 1)
	binary.BigEndian.PutUint16(data[58:60], 1)
	binary.BigEndian.PutUint16(data[60:62], 10)

	gsub, err := ParseGSUB(data)
	if err != nil {
		t.Fatalf("ParseGSUB failed: %v", err)
	}

	got := gsub.Substitute([]int{10, 12})
	if len(got) != 2 || got[0] != 15 || got[1] != 12 {
		t.Fatalf("expected extension substitution [15 12], got %v", got)
	}
}

func TestGPOS_ExtensionPosSingle(t *testing.T) {
	data := make([]byte, 100)

	// GPOS Header
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 0)
	binary.BigEndian.PutUint16(data[4:6], 10)
	binary.BigEndian.PutUint16(data[6:8], 20)
	binary.BigEndian.PutUint16(data[8:10], 30)

	binary.BigEndian.PutUint16(data[10:12], 0)
	binary.BigEndian.PutUint16(data[20:22], 0)

	// LookupList at 30.
	binary.BigEndian.PutUint16(data[30:32], 1)
	binary.BigEndian.PutUint16(data[32:34], 4)

	// LookupTable at 34: ExtensionPos.
	binary.BigEndian.PutUint16(data[34:36], 9)
	binary.BigEndian.PutUint16(data[36:38], 0)
	binary.BigEndian.PutUint16(data[38:40], 1)
	binary.BigEndian.PutUint16(data[40:42], 8)

	// ExtensionPos at 42 wraps a SinglePos subtable at 50.
	binary.BigEndian.PutUint16(data[42:44], 1)
	binary.BigEndian.PutUint16(data[44:46], 1)
	binary.BigEndian.PutUint32(data[46:50], 8)

	// SinglePos format 1 at 50.
	binary.BigEndian.PutUint16(data[50:52], 1)
	binary.BigEndian.PutUint16(data[52:54], 8)
	binary.BigEndian.PutUint16(data[54:56], 0x0001)
	binary.BigEndian.PutUint16(data[56:58], 25)

	// Coverage at 58.
	binary.BigEndian.PutUint16(data[58:60], 1)
	binary.BigEndian.PutUint16(data[60:62], 1)
	binary.BigEndian.PutUint16(data[62:64], 30)

	gpos, err := ParseGPOS(data)
	if err != nil {
		t.Fatalf("ParseGPOS failed: %v", err)
	}

	adjustments := gpos.Position([]int{30, 31})
	if adjustments[0].X != 25 || adjustments[1] != (api.Vector{}) {
		t.Fatalf("expected extension positioning [{25 0} {0 0}], got %+v", adjustments)
	}
}

func TestGSUB_ChainedContextFormat3AppliesLigatureAtSequenceIndex(t *testing.T) {
	data := make([]byte, 150)

	// GSUB Header
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 0)
	binary.BigEndian.PutUint16(data[4:6], 10)
	binary.BigEndian.PutUint16(data[6:8], 20)
	binary.BigEndian.PutUint16(data[8:10], 30)

	binary.BigEndian.PutUint16(data[10:12], 0)
	binary.BigEndian.PutUint16(data[20:22], 0)

	// LookupList at 30: chained context lookup plus ligature lookup.
	binary.BigEndian.PutUint16(data[30:32], 2)
	binary.BigEndian.PutUint16(data[32:34], 6)  // Lookup 0 at 36
	binary.BigEndian.PutUint16(data[34:36], 60) // Lookup 1 at 90

	// Lookup 0 at 36: ChainedContextSubst.
	binary.BigEndian.PutUint16(data[36:38], 6)
	binary.BigEndian.PutUint16(data[38:40], 0)
	binary.BigEndian.PutUint16(data[40:42], 1)
	binary.BigEndian.PutUint16(data[42:44], 8)

	// ChainedContextSubst format 3 at 44.
	binary.BigEndian.PutUint16(data[44:46], 3)
	binary.BigEndian.PutUint16(data[46:48], 0)  // BacktrackGlyphCount
	binary.BigEndian.PutUint16(data[48:50], 2)  // InputGlyphCount
	binary.BigEndian.PutUint16(data[50:52], 26) // InputCoverage[0] at 70
	binary.BigEndian.PutUint16(data[52:54], 32) // InputCoverage[1] at 76
	binary.BigEndian.PutUint16(data[54:56], 0)  // LookaheadGlyphCount
	binary.BigEndian.PutUint16(data[56:58], 1)  // SubstCount
	binary.BigEndian.PutUint16(data[58:60], 0)  // SequenceIndex
	binary.BigEndian.PutUint16(data[60:62], 1)  // LookupListIndex

	// Input coverages at 70 and 76.
	binary.BigEndian.PutUint16(data[70:72], 1)
	binary.BigEndian.PutUint16(data[72:74], 1)
	binary.BigEndian.PutUint16(data[74:76], 10)
	binary.BigEndian.PutUint16(data[76:78], 1)
	binary.BigEndian.PutUint16(data[78:80], 1)
	binary.BigEndian.PutUint16(data[80:82], 11)

	// Lookup 1 at 90: LigatureSubst.
	binary.BigEndian.PutUint16(data[90:92], 4)
	binary.BigEndian.PutUint16(data[92:94], 0)
	binary.BigEndian.PutUint16(data[94:96], 1)
	binary.BigEndian.PutUint16(data[96:98], 8)

	// LigatureSubst at 98.
	binary.BigEndian.PutUint16(data[98:100], 1)
	binary.BigEndian.PutUint16(data[100:102], 30) // Coverage at 128
	binary.BigEndian.PutUint16(data[102:104], 1)
	binary.BigEndian.PutUint16(data[104:106], 8) // LigSet at 106

	// LigSet and Ligature.
	binary.BigEndian.PutUint16(data[106:108], 1)
	binary.BigEndian.PutUint16(data[108:110], 4)
	binary.BigEndian.PutUint16(data[110:112], 100)
	binary.BigEndian.PutUint16(data[112:114], 2)
	binary.BigEndian.PutUint16(data[114:116], 11)

	// Coverage at 128.
	binary.BigEndian.PutUint16(data[128:130], 1)
	binary.BigEndian.PutUint16(data[130:132], 1)
	binary.BigEndian.PutUint16(data[132:134], 10)

	gsub, err := ParseGSUB(data)
	if err != nil {
		t.Fatalf("ParseGSUB failed: %v", err)
	}

	got := gsub.Substitute([]int{10, 11, 12})
	if len(got) != 2 || got[0] != 100 || got[1] != 12 {
		t.Fatalf("expected chained context ligature [100 12], got %v", got)
	}
}

func TestGSUB_ContextFormat1SubRuleAppliesAtSequenceIndex(t *testing.T) {
	data := makeGSUBContextTestData(180)

	putLookupList(data, 40, 46, 120)
	putLookupTable(data, 46, 5, 54)

	// ContextSubst format 1 at 54: match 10,11,12 and substitute sequence index 2.
	binary.BigEndian.PutUint16(data[54:56], 1)
	binary.BigEndian.PutUint16(data[56:58], 36) // Coverage at 90.
	binary.BigEndian.PutUint16(data[58:60], 1)
	binary.BigEndian.PutUint16(data[60:62], 8) // SubRuleSet at 62.
	binary.BigEndian.PutUint16(data[62:64], 1)
	binary.BigEndian.PutUint16(data[64:66], 4) // SubRule at 66.
	binary.BigEndian.PutUint16(data[66:68], 3)
	binary.BigEndian.PutUint16(data[68:70], 1)
	binary.BigEndian.PutUint16(data[70:72], 11)
	binary.BigEndian.PutUint16(data[72:74], 12)
	binary.BigEndian.PutUint16(data[74:76], 2)
	binary.BigEndian.PutUint16(data[76:78], 1)
	putCoverageFormat1(data, 90, 10)

	putSingleSubstDeltaLookup(data, 120, 128, 12, 100)

	gsub, err := ParseGSUB(data)
	if err != nil {
		t.Fatalf("ParseGSUB failed: %v", err)
	}

	got := gsub.Substitute([]int{10, 11, 12, 10, 11, 13, 12})
	assertGlyphs(t, got, []int{10, 11, 112, 10, 11, 13, 12})
}

func TestGSUB_ContextFormat2ClassRuleAppliesAtSequenceIndex(t *testing.T) {
	data := makeGSUBContextTestData(220)

	putLookupList(data, 40, 46, 150)
	putLookupTable(data, 46, 5, 54)

	// ContextSubst format 2 at 54: first glyph class 1, then classes 2 and 3.
	binary.BigEndian.PutUint16(data[54:56], 2)
	binary.BigEndian.PutUint16(data[56:58], 36) // Coverage at 90.
	binary.BigEndian.PutUint16(data[58:60], 44) // ClassDef at 98.
	binary.BigEndian.PutUint16(data[60:62], 2)
	binary.BigEndian.PutUint16(data[62:64], 0)
	binary.BigEndian.PutUint16(data[64:66], 12) // SubClassSet for class 1 at 66.
	binary.BigEndian.PutUint16(data[66:68], 1)
	binary.BigEndian.PutUint16(data[68:70], 4) // SubClassRule at 70.
	binary.BigEndian.PutUint16(data[70:72], 3)
	binary.BigEndian.PutUint16(data[72:74], 1)
	binary.BigEndian.PutUint16(data[74:76], 2)
	binary.BigEndian.PutUint16(data[76:78], 3)
	binary.BigEndian.PutUint16(data[78:80], 2)
	binary.BigEndian.PutUint16(data[80:82], 1)
	putCoverageFormat1(data, 90, 20)
	putClassDefFormat1(data, 98, 20, []uint16{1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 2, 3})

	putSingleSubstDeltaLookup(data, 150, 158, 31, 100)

	gsub, err := ParseGSUB(data)
	if err != nil {
		t.Fatalf("ParseGSUB failed: %v", err)
	}

	got := gsub.Substitute([]int{20, 30, 31, 20, 30, 32, 31})
	assertGlyphs(t, got, []int{20, 30, 131, 20, 30, 32, 31})
}

func TestGSUB_ChainedContextFormat2ClassRuleUsesBacktrackAndLookahead(t *testing.T) {
	data := makeGSUBContextTestData(320)

	putLookupList(data, 40, 46, 260)
	putLookupTable(data, 46, 6, 54)

	// ChainedContextSubst format 2 at 54: backtrack class 1, input class 2,
	// lookahead class 3, then substitute the input glyph.
	binary.BigEndian.PutUint16(data[54:56], 2)
	binary.BigEndian.PutUint16(data[56:58], 106) // Coverage at 160.
	binary.BigEndian.PutUint16(data[58:60], 116) // Backtrack ClassDef at 170.
	binary.BigEndian.PutUint16(data[60:62], 130) // Input ClassDef at 184.
	binary.BigEndian.PutUint16(data[62:64], 144) // Lookahead ClassDef at 198.
	binary.BigEndian.PutUint16(data[64:66], 3)
	binary.BigEndian.PutUint16(data[66:68], 0)
	binary.BigEndian.PutUint16(data[68:70], 0)
	binary.BigEndian.PutUint16(data[70:72], 26) // ClassSet for input class 2 at 80.

	binary.BigEndian.PutUint16(data[80:82], 1)
	binary.BigEndian.PutUint16(data[82:84], 4) // ChainSubClassRule at 84.
	binary.BigEndian.PutUint16(data[84:86], 1)
	binary.BigEndian.PutUint16(data[86:88], 1)
	binary.BigEndian.PutUint16(data[88:90], 1)
	binary.BigEndian.PutUint16(data[90:92], 1)
	binary.BigEndian.PutUint16(data[92:94], 3)
	binary.BigEndian.PutUint16(data[94:96], 1)
	binary.BigEndian.PutUint16(data[96:98], 0)
	binary.BigEndian.PutUint16(data[98:100], 1)

	putCoverageFormat1(data, 160, 40)
	putClassDefFormat1(data, 170, 10, []uint16{1})
	putClassDefFormat1(data, 184, 40, []uint16{2})
	putClassDefFormat1(data, 198, 60, []uint16{3, 0})
	putSingleSubstDeltaLookup(data, 260, 268, 40, 100)

	gsub, err := ParseGSUB(data)
	if err != nil {
		t.Fatalf("ParseGSUB failed: %v", err)
	}

	got := gsub.Substitute([]int{10, 40, 60, 40, 60, 10, 40, 61})
	assertGlyphs(t, got, []int{10, 140, 60, 40, 60, 10, 40, 61})
}

func TestGSUB_ReverseChainingContextSingleSubst(t *testing.T) {
	data := make([]byte, 48)

	// ReverseChainSingleSubst format 1 at 0:
	// replace glyph 50 with 200 only between backtrack 40 and lookahead 60.
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 20)
	binary.BigEndian.PutUint16(data[4:6], 1)
	binary.BigEndian.PutUint16(data[6:8], 26)
	binary.BigEndian.PutUint16(data[8:10], 1)
	binary.BigEndian.PutUint16(data[10:12], 32)
	binary.BigEndian.PutUint16(data[12:14], 1)
	binary.BigEndian.PutUint16(data[14:16], 200)
	putCoverageFormat1(data, 20, 50)
	putCoverageFormat1(data, 26, 40)
	putCoverageFormat1(data, 32, 60)

	gsub := &GSUB{Data: data}
	lookup := &LookupTable{Type: 8, SubtableOffsets: []uint16{0}}
	got := gsub.applyLookup(lookup, []int{40, 50, 60, 41, 50, 60})
	assertGlyphs(t, got, []int{40, 200, 60, 41, 50, 60})
}

func TestGPOS_SinglePosFormat2MalformedValueRecordsDoesNotPanic(t *testing.T) {
	data := make([]byte, 14)

	// SinglePos format 2 at offset 0.
	binary.BigEndian.PutUint16(data[0:2], 2)
	binary.BigEndian.PutUint16(data[2:4], 8)      // Coverage offset.
	binary.BigEndian.PutUint16(data[4:6], 0x0001) // ValueFormat: XPlacement.
	binary.BigEndian.PutUint16(data[6:8], 100)    // ValueCount larger than available data.

	// Coverage at offset 8 covers glyph 5.
	binary.BigEndian.PutUint16(data[8:10], 1)
	binary.BigEndian.PutUint16(data[10:12], 1)
	binary.BigEndian.PutUint16(data[12:14], 5)

	gpos := &GPOS{Data: data}
	lookup := &LookupTable{Type: 1, SubtableOffsets: []uint16{0}}
	adjustments := make([]api.Vector, 1)

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("applySinglePos panicked on malformed format 2 table: %v", r)
		}
	}()

	gpos.applySinglePos(lookup, []int{5}, adjustments)
	if adjustments[0] != (api.Vector{}) {
		t.Fatalf("expected no adjustment for malformed table, got %+v", adjustments[0])
	}
}

func makeGSUBContextTestData(size int) []byte {
	data := make([]byte, size)
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 0)
	binary.BigEndian.PutUint16(data[4:6], 10)
	binary.BigEndian.PutUint16(data[6:8], 20)
	binary.BigEndian.PutUint16(data[8:10], 40)
	binary.BigEndian.PutUint16(data[10:12], 0)
	putFeatureListWithLookup0(data, 20)
	return data
}

func putFeatureListWithLookup0(data []byte, offset int) {
	binary.BigEndian.PutUint16(data[offset:offset+2], 1)
	binary.BigEndian.PutUint32(data[offset+2:offset+6], 0x74657374)
	binary.BigEndian.PutUint16(data[offset+6:offset+8], 8)
	featureOffset := offset + 8
	binary.BigEndian.PutUint16(data[featureOffset:featureOffset+2], 0)
	binary.BigEndian.PutUint16(data[featureOffset+2:featureOffset+4], 1)
	binary.BigEndian.PutUint16(data[featureOffset+4:featureOffset+6], 0)
}

func putLookupList(data []byte, offset int, lookupOffsets ...int) {
	binary.BigEndian.PutUint16(data[offset:offset+2], uint16(len(lookupOffsets)))
	for i, lookupOffset := range lookupOffsets {
		binary.BigEndian.PutUint16(data[offset+2+i*2:offset+4+i*2], uint16(lookupOffset-offset))
	}
}

func putLookupTable(data []byte, offset int, lookupType uint16, subtableOffset int) {
	binary.BigEndian.PutUint16(data[offset:offset+2], lookupType)
	binary.BigEndian.PutUint16(data[offset+2:offset+4], 0)
	binary.BigEndian.PutUint16(data[offset+4:offset+6], 1)
	binary.BigEndian.PutUint16(data[offset+6:offset+8], uint16(subtableOffset-offset))
}

func putSingleSubstDeltaLookup(data []byte, lookupOffset int, subtableOffset int, glyph uint16, delta uint16) {
	putLookupTable(data, lookupOffset, 1, subtableOffset)
	binary.BigEndian.PutUint16(data[subtableOffset:subtableOffset+2], 1)
	binary.BigEndian.PutUint16(data[subtableOffset+2:subtableOffset+4], 6)
	binary.BigEndian.PutUint16(data[subtableOffset+4:subtableOffset+6], delta)
	putCoverageFormat1(data, subtableOffset+6, glyph)
}

func putCoverageFormat1(data []byte, offset int, glyphs ...uint16) {
	binary.BigEndian.PutUint16(data[offset:offset+2], 1)
	binary.BigEndian.PutUint16(data[offset+2:offset+4], uint16(len(glyphs)))
	for i, glyph := range glyphs {
		binary.BigEndian.PutUint16(data[offset+4+i*2:offset+6+i*2], glyph)
	}
}

func putClassDefFormat1(data []byte, offset int, startGlyph uint16, classes []uint16) {
	binary.BigEndian.PutUint16(data[offset:offset+2], 1)
	binary.BigEndian.PutUint16(data[offset+2:offset+4], startGlyph)
	binary.BigEndian.PutUint16(data[offset+4:offset+6], uint16(len(classes)))
	for i, class := range classes {
		binary.BigEndian.PutUint16(data[offset+6+i*2:offset+8+i*2], class)
	}
}

func assertGlyphs(t *testing.T, got []int, want []int) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("expected glyphs %v, got %v", want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("expected glyphs %v, got %v", want, got)
		}
	}
}

func makeTestGDEFWithMarks(glyphs ...uint16) *GDEF {
	ranges := make([]ClassRangeRecord, len(glyphs))
	for i, glyph := range glyphs {
		ranges[i] = ClassRangeRecord{
			Start: glyph,
			End:   glyph,
			Class: gdefGlyphClassMark,
		}
	}
	sort.Slice(ranges, func(i, j int) bool {
		return ranges[i].Start < ranges[j].Start
	})
	return &GDEF{
		GlyphClassDef: &ClassDefFormat2{Ranges: ranges},
	}
}

func makeTestGDEFWithMarkAttachment(classes map[uint16]uint16) *GDEF {
	glyphRanges := make([]ClassRangeRecord, 0, len(classes))
	attachRanges := make([]ClassRangeRecord, 0, len(classes))
	for glyph, class := range classes {
		glyphRanges = append(glyphRanges, ClassRangeRecord{
			Start: glyph,
			End:   glyph,
			Class: gdefGlyphClassMark,
		})
		attachRanges = append(attachRanges, ClassRangeRecord{
			Start: glyph,
			End:   glyph,
			Class: class,
		})
	}
	sort.Slice(glyphRanges, func(i, j int) bool {
		return glyphRanges[i].Start < glyphRanges[j].Start
	})
	sort.Slice(attachRanges, func(i, j int) bool {
		return attachRanges[i].Start < attachRanges[j].Start
	})
	return &GDEF{
		GlyphClassDef:      &ClassDefFormat2{Ranges: glyphRanges},
		MarkAttachClassDef: &ClassDefFormat2{Ranges: attachRanges},
	}
}

func TestGSUB_SubstituteDefaultFiltersVerticalAndOptionalFeatures(t *testing.T) {
	// Build a GSUB table whose DFLT DefaultLangSys lists:
	//   feature 0: 'liga' (default-on) -> lookup 0: glyph 10 -> 11
	//   feature 1: 'vert' (vertical, must be skipped) -> lookup 1: glyph 11 -> 111
	//   feature 2: 'aalt' (optional, must be skipped) -> lookup 2: glyph 20 -> 220
	//   RequiredFeatureIndex: 3 ('reqd', non-standard tag but required -> must apply) -> lookup 3: glyph 30 -> 33
	data := make([]byte, 320)

	// GSUB Header
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 0)
	binary.BigEndian.PutUint16(data[4:6], 10)   // ScriptList
	binary.BigEndian.PutUint16(data[6:8], 50)   // FeatureList
	binary.BigEndian.PutUint16(data[8:10], 130) // LookupList

	// ScriptList at 10
	binary.BigEndian.PutUint16(data[10:12], 1)
	binary.BigEndian.PutUint32(data[12:16], 0x44464c54) // DFLT
	binary.BigEndian.PutUint16(data[16:18], 8)          // Script at 18
	binary.BigEndian.PutUint16(data[18:20], 4)          // DefaultLangSys at 22
	binary.BigEndian.PutUint16(data[20:22], 0)          // langSysCount
	binary.BigEndian.PutUint16(data[22:24], 0)          // lookupOrder
	binary.BigEndian.PutUint16(data[24:26], 3)          // requiredFeatureIndex = 3
	binary.BigEndian.PutUint16(data[26:28], 3)          // featureIndexCount = 3
	binary.BigEndian.PutUint16(data[28:30], 0)          // liga
	binary.BigEndian.PutUint16(data[30:32], 1)          // vert
	binary.BigEndian.PutUint16(data[32:34], 2)          // aalt

	// FeatureList at 50 (4 features -> header 2 + 4*6 = 26 bytes -> tables start at 76)
	binary.BigEndian.PutUint16(data[50:52], 4)
	featureTags := []uint32{0x6c696761, 0x76657274, 0x61616c74, 0x72657164} // liga, vert, aalt, reqd
	for i, tag := range featureTags {
		rec := 52 + i*6
		tblRel := uint16(26 + i*6)
		binary.BigEndian.PutUint32(data[rec:rec+4], tag)
		binary.BigEndian.PutUint16(data[rec+4:rec+6], tblRel)
		tbl := 50 + int(tblRel)
		binary.BigEndian.PutUint16(data[tbl:tbl+2], 0)   // featureParams
		binary.BigEndian.PutUint16(data[tbl+2:tbl+4], 1) // lookupCount
		binary.BigEndian.PutUint16(data[tbl+4:tbl+6], uint16(i))
	}

	// LookupList at 130 (4 lookups)
	binary.BigEndian.PutUint16(data[130:132], 4)
	writeSingleSubst := func(idx int, from, delta uint16) {
		rel := uint16(10 + idx*32)
		binary.BigEndian.PutUint16(data[132+idx*2:134+idx*2], rel)
		off := 130 + int(rel)
		binary.BigEndian.PutUint16(data[off:off+2], 1)   // LookupType SingleSubst
		binary.BigEndian.PutUint16(data[off+2:off+4], 0) // Flag
		binary.BigEndian.PutUint16(data[off+4:off+6], 1) // SubTableCount
		binary.BigEndian.PutUint16(data[off+6:off+8], 8) // SubTable offset
		sub := off + 8
		binary.BigEndian.PutUint16(data[sub:sub+2], 1)   // Format 1
		binary.BigEndian.PutUint16(data[sub+2:sub+4], 6) // Coverage offset
		binary.BigEndian.PutUint16(data[sub+4:sub+6], delta)
		cov := sub + 6
		binary.BigEndian.PutUint16(data[cov:cov+2], 1)
		binary.BigEndian.PutUint16(data[cov+2:cov+4], 1)
		binary.BigEndian.PutUint16(data[cov+4:cov+6], from)
	}
	writeSingleSubst(0, 10, 1)   // 10 -> 11 (liga)
	writeSingleSubst(1, 11, 100) // 11 -> 111 (vert)
	writeSingleSubst(2, 20, 200) // 20 -> 220 (aalt)
	writeSingleSubst(3, 30, 3)   // 30 -> 33 (required)

	gsub, err := ParseGSUB(data)
	if err != nil {
		t.Fatalf("ParseGSUB failed: %v", err)
	}

	got := gsub.SubstituteDefault([]int{10, 20, 30})
	assertGlyphs(t, got, []int{11, 20, 33})
}

func TestGPOS_PositionDefaultDetailedFiltersHaltAndSeparatesPlacement(t *testing.T) {
	// Build a GPOS table whose DFLT DefaultLangSys lists:
	//   feature 0: 'kern' (default-on) -> lookup 0: glyph 10 gets XPlacement=15, XAdvance=-40
	//   feature 1: 'halt' (CJK half-width, must be skipped) -> lookup 1: glyph 10 gets XAdvance=-500
	data := make([]byte, 240)

	// GPOS Header
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 0)
	binary.BigEndian.PutUint16(data[4:6], 10)   // ScriptList
	binary.BigEndian.PutUint16(data[6:8], 50)   // FeatureList
	binary.BigEndian.PutUint16(data[8:10], 110) // LookupList

	// ScriptList at 10
	binary.BigEndian.PutUint16(data[10:12], 1)
	binary.BigEndian.PutUint32(data[12:16], 0x44464c54) // DFLT
	binary.BigEndian.PutUint16(data[16:18], 8)
	binary.BigEndian.PutUint16(data[18:20], 4)
	binary.BigEndian.PutUint16(data[20:22], 0)
	binary.BigEndian.PutUint16(data[22:24], 0)
	binary.BigEndian.PutUint16(data[24:26], 0xffff)
	binary.BigEndian.PutUint16(data[26:28], 2)
	binary.BigEndian.PutUint16(data[28:30], 0) // kern
	binary.BigEndian.PutUint16(data[30:32], 1) // halt

	// FeatureList at 50
	binary.BigEndian.PutUint16(data[50:52], 2)
	binary.BigEndian.PutUint32(data[52:56], 0x6b65726e) // kern
	binary.BigEndian.PutUint16(data[56:58], 14)
	binary.BigEndian.PutUint32(data[58:62], 0x68616c74) // halt
	binary.BigEndian.PutUint16(data[62:64], 20)
	binary.BigEndian.PutUint16(data[64:66], 0)
	binary.BigEndian.PutUint16(data[66:68], 1)
	binary.BigEndian.PutUint16(data[68:70], 0)
	binary.BigEndian.PutUint16(data[70:72], 0)
	binary.BigEndian.PutUint16(data[72:74], 1)
	binary.BigEndian.PutUint16(data[74:76], 1)

	// LookupList at 110
	binary.BigEndian.PutUint16(data[110:112], 2)
	binary.BigEndian.PutUint16(data[112:114], 6)  // Lookup 0 at 116
	binary.BigEndian.PutUint16(data[114:116], 46) // Lookup 1 at 156

	// Lookup 0: SinglePos Format 1 on glyph 10, ValueFormat = 0x0005 (XPlacement | XAdvance)
	binary.BigEndian.PutUint16(data[116:118], 1)
	binary.BigEndian.PutUint16(data[118:120], 0)
	binary.BigEndian.PutUint16(data[120:122], 1)
	binary.BigEndian.PutUint16(data[122:124], 8)  // Subtable at 124
	binary.BigEndian.PutUint16(data[124:126], 1)  // Format 1
	binary.BigEndian.PutUint16(data[126:128], 10) // Coverage at 134
	binary.BigEndian.PutUint16(data[128:130], 0x0005)
	binary.BigEndian.PutUint16(data[130:132], 15)                 // XPlacement = +15
	binary.BigEndian.PutUint16(data[132:134], uint16(0x10000-40)) // XAdvance = -40
	binary.BigEndian.PutUint16(data[134:136], 1)
	binary.BigEndian.PutUint16(data[136:138], 1)
	binary.BigEndian.PutUint16(data[138:140], 10)

	// Lookup 1: SinglePos Format 1 on glyph 10, ValueFormat = 0x0004 (XAdvance = -500)
	binary.BigEndian.PutUint16(data[156:158], 1)
	binary.BigEndian.PutUint16(data[158:160], 0)
	binary.BigEndian.PutUint16(data[160:162], 1)
	binary.BigEndian.PutUint16(data[162:164], 8) // Subtable at 164
	binary.BigEndian.PutUint16(data[164:166], 1) // Format 1
	binary.BigEndian.PutUint16(data[166:168], 8) // Coverage at 172
	binary.BigEndian.PutUint16(data[168:170], 0x0004)
	binary.BigEndian.PutUint16(data[170:172], uint16(0x10000-500))
	binary.BigEndian.PutUint16(data[172:174], 1)
	binary.BigEndian.PutUint16(data[174:176], 1)
	binary.BigEndian.PutUint16(data[176:178], 10)

	gpos, err := ParseGPOS(data)
	if err != nil {
		t.Fatalf("ParseGPOS failed: %v", err)
	}

	got := gpos.PositionDefaultDetailed([]int{10})
	if len(got) != 1 {
		t.Fatalf("expected 1 position, got %d", len(got))
	}
	if got[0].XPlacement != 15 || got[0].XAdvance != -40 {
		t.Fatalf("expected XPlacement=15 XAdvance=-40 (halt skipped), got %+v", got[0])
	}
}

func TestDetectOpenTypeScriptTag(t *testing.T) {
	cases := []struct {
		text string
		want uint32
	}{
		{"The quick brown fox", 0x6c61746e}, // latn
		{"12345 Hello", 0x6c61746e},         // skips digits/space to latn
		{"Привет", 0x6379726c},              // cyrl
		{"Ελληνικά", 0x6772656b},            // grek
		{"안녕하세요", 0x68616e67},               // hang
		{"ひらがな", 0x6b616e61},                // kana
		{"漢字", 0x68616e69},                  // hani
		{"0123456789 !@#", 0},               // common only -> DFLT
	}
	for _, tc := range cases {
		if got := DetectOpenTypeScriptTag(tc.text); got != tc.want {
			t.Errorf("DetectOpenTypeScriptTag(%q) = %#x, want %#x", tc.text, got, tc.want)
		}
	}
}

func TestGPOS_PositionDefaultDetailedForScriptSelectsLatnKern(t *testing.T) {
	// GPOS table where DFLT has no kern lookups, while 'latn' has a 'kern' feature
	// pointing to PairPos Format 1 reducing XAdvance by -45 on glyph pair (10, 20).
	data := make([]byte, 240)
	// Header
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 0)
	binary.BigEndian.PutUint16(data[4:6], 10)  // ScriptList at 10
	binary.BigEndian.PutUint16(data[6:8], 60)  // FeatureList at 60
	binary.BigEndian.PutUint16(data[8:10], 90) // LookupList at 90

	// ScriptList at 10: 2 scripts: DFLT (rel 14 -> abs 24), latn (rel 28 -> abs 38)
	binary.BigEndian.PutUint16(data[10:12], 2)
	binary.BigEndian.PutUint32(data[12:16], 0x44464c54) // DFLT
	binary.BigEndian.PutUint16(data[16:18], 14)
	binary.BigEndian.PutUint32(data[18:22], 0x6c61746e) // latn
	binary.BigEndian.PutUint16(data[22:24], 28)

	// Script DFLT at 24: defaultLangSys rel 4 -> abs 28 (0 features)
	binary.BigEndian.PutUint16(data[24:26], 4)
	binary.BigEndian.PutUint16(data[26:28], 0)
	binary.BigEndian.PutUint16(data[28:30], 0)      // lookupOrder
	binary.BigEndian.PutUint16(data[30:32], 0xffff) // reqFeature = none
	binary.BigEndian.PutUint16(data[32:34], 0)      // featureCount = 0

	// Script latn at 38: defaultLangSys rel 4 -> abs 42 (1 feature: idx 0)
	binary.BigEndian.PutUint16(data[38:40], 4)
	binary.BigEndian.PutUint16(data[40:42], 0)
	binary.BigEndian.PutUint16(data[42:44], 0)      // lookupOrder
	binary.BigEndian.PutUint16(data[44:46], 0xffff) // reqFeature = none
	binary.BigEndian.PutUint16(data[46:48], 1)      // featureCount = 1
	binary.BigEndian.PutUint16(data[48:50], 0)      // featureIndex 0

	// FeatureList at 60: 1 feature ('kern' -> rel 8 -> abs 68 -> lookup 0)
	binary.BigEndian.PutUint16(data[60:62], 1)
	binary.BigEndian.PutUint32(data[62:66], 0x6b65726e) // kern
	binary.BigEndian.PutUint16(data[66:68], 8)
	binary.BigEndian.PutUint16(data[68:70], 0) // featureParams
	binary.BigEndian.PutUint16(data[70:72], 1) // lookupCount
	binary.BigEndian.PutUint16(data[72:74], 0) // lookupIndex 0

	// LookupList at 90: 1 lookup at rel 4 -> abs 94
	binary.BigEndian.PutUint16(data[90:92], 1)
	binary.BigEndian.PutUint16(data[92:94], 4)

	// Lookup 0 at 94: Type 2 (PairPos), 1 subtable at rel 8 -> abs 102
	binary.BigEndian.PutUint16(data[94:96], 2)
	binary.BigEndian.PutUint16(data[96:98], 0)
	binary.BigEndian.PutUint16(data[98:100], 1)
	binary.BigEndian.PutUint16(data[100:102], 8)

	// PairPos Format 1 at 102:
	// coverage rel 12 -> abs 114, valFormat1 = 0x0004 (XAdvance), valFormat2 = 0, pairSetCount = 1, pairSet0 rel 20 -> abs 122
	binary.BigEndian.PutUint16(data[102:104], 1)
	binary.BigEndian.PutUint16(data[104:106], 12)
	binary.BigEndian.PutUint16(data[106:108], 0x0004)
	binary.BigEndian.PutUint16(data[108:110], 0)
	binary.BigEndian.PutUint16(data[110:112], 1)
	binary.BigEndian.PutUint16(data[112:114], 20)

	// Coverage Format 1 at 114: glyph 10
	binary.BigEndian.PutUint16(data[114:116], 1)
	binary.BigEndian.PutUint16(data[116:118], 1)
	binary.BigEndian.PutUint16(data[118:120], 10)

	// PairSet 0 at 122: 1 pair (secondGlyph=20, XAdvance=-45)
	binary.BigEndian.PutUint16(data[122:124], 1)
	binary.BigEndian.PutUint16(data[124:126], 20)
	binary.BigEndian.PutUint16(data[126:128], uint16(0x10000-45))

	gpos, err := ParseGPOS(data)
	if err != nil {
		t.Fatalf("ParseGPOS failed: %v", err)
	}

	if gpos.HasKernFeatureForScript(0) {
		t.Fatalf("expected DFLT to have no kern feature")
	}
	if !gpos.HasKernFeatureForScript(0x6c61746e) {
		t.Fatalf("expected latn to have kern feature")
	}

	dfltPos := gpos.PositionDefaultDetailedForScript([]int{10, 20}, 0)
	if dfltPos[0].XAdvance != 0 {
		t.Fatalf("DFLT expected XAdvance=0, got %d", dfltPos[0].XAdvance)
	}

	latnPos := gpos.PositionDefaultDetailedForScript([]int{10, 20}, 0x6c61746e)
	if latnPos[0].XAdvance != -45 {
		t.Fatalf("latn expected XAdvance=-45, got %d", latnPos[0].XAdvance)
	}
}

// --- OpenType GSUB / GPOS HarfBuzz-Parity Tests (Types 1, 5, 6, 7, 8 & Coding Fonts) ---

func TestGSUB_SingleSubstMultiSubtableFirstMatchOnly(t *testing.T) {
	// Lookup 0 (Type 1) has two subtables:
	//   subtable 0: 10 -> 20
	//   subtable 1: 20 -> 30
	// OpenType requires trying subtables 0..N-1 per glyph position and stopping at
	// the first match, so input [10, 20] must become [20, 30] (NOT [30, 30]).
	data := make([]byte, 80)
	// Subtable 0 at 0: SingleSubst Format 2 (10 -> 20)
	binary.BigEndian.PutUint16(data[0:2], 2)
	binary.BigEndian.PutUint16(data[2:4], 8) // coverage at 8
	binary.BigEndian.PutUint16(data[4:6], 1)
	binary.BigEndian.PutUint16(data[6:8], 20)
	putCoverageFormat1(data, 8, 10)

	// Subtable 1 at 20: SingleSubst Format 2 (20 -> 30)
	binary.BigEndian.PutUint16(data[20:22], 2)
	binary.BigEndian.PutUint16(data[22:24], 8) // coverage at 28
	binary.BigEndian.PutUint16(data[24:26], 1)
	binary.BigEndian.PutUint16(data[26:28], 30)
	putCoverageFormat1(data, 28, 20)

	gsub := &GSUB{Data: data}
	lookup := &LookupTable{Type: 1, SubtableOffsets: []uint16{0, 20}}
	got := gsub.applyLookup(lookup, []int{10, 20})
	want := []int{20, 30}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("SingleSubst multi-subtable = %v, want %v", got, want)
	}
}

func TestGSUB_ChainingContextFormat3IgnoreAndSequentialSubtables(t *testing.T) {
	// Models FiraCode/JetBrainsMono calt triple-equal (===) chaining lookup:
	// Input glyphs: EQ=10, SPACER=20, EQ3=30.
	// Single lookup (Type 6) with 4 Format 3 subtables:
	//   Subtable 0 (ignore): back=[EQ] in=[EQ] look=[EQ, EQ] -> 0 substRecords (ignore ====)
	//   Subtable 1 (ignore): back=[]   in=[EQ] look=[EQ, EQ, EQ] -> 0 substRecords (ignore ====)
	//   Subtable 2 (3rd =):  back=[SPACER, SPACER] in=[EQ] look=[] -> L1 (EQ -> EQ3)
	//   Subtable 3 (2nd =):  back=[SPACER] in=[EQ] look=[EQ] -> L2 (EQ -> SPACER)
	//   Subtable 4 (1st =):  back=[] in=[EQ] look=[EQ, EQ] -> L2 (EQ -> SPACER)
	// With glyph-outer / subtable-inner matching:
	//   [10, 10, 10]       -> [20, 20, 30]
	//   [10, 10, 10, 10]   -> [10, 10, 10, 10] (ignored by subtables 0 & 1!)
	const (
		gidEQ     = 10
		gidSpacer = 20
		gidEQ3    = 30
	)
	data := make([]byte, 400)
	off := 0

	// Coverage helper returning relative offset from base.
	writeCov := func(pos int, glyphs ...uint16) int {
		putCoverageFormat1(data, pos, glyphs...)
		return pos + 4 + len(glyphs)*2
	}

	// SingleSubst L1 (EQ -> EQ3) at 0
	l1Off := off
	binary.BigEndian.PutUint16(data[off:off+2], 2)
	binary.BigEndian.PutUint16(data[off+2:off+4], 8)
	binary.BigEndian.PutUint16(data[off+4:off+6], 1)
	binary.BigEndian.PutUint16(data[off+6:off+8], gidEQ3)
	off = writeCov(off+8, gidEQ)

	// SingleSubst L2 (EQ -> SPACER)
	l2Off := off
	binary.BigEndian.PutUint16(data[off:off+2], 2)
	binary.BigEndian.PutUint16(data[off+2:off+4], 8)
	binary.BigEndian.PutUint16(data[off+4:off+6], 1)
	binary.BigEndian.PutUint16(data[off+6:off+8], gidSpacer)
	off = writeCov(off+8, gidEQ)

	writeChainFmt3 := func(back, in, look []uint16, recs [][2]uint16) uint16 {
		base := off
		binary.BigEndian.PutUint16(data[off:off+2], 3)
		off += 2
		headerEnd := base + 2 + (2 + len(back)*2) + (2 + len(in)*2) + (2 + len(look)*2) + (2 + len(recs)*4)
		covPos := headerEnd

		writeList := func(glyphs []uint16) {
			binary.BigEndian.PutUint16(data[off:off+2], uint16(len(glyphs)))
			off += 2
			for _, g := range glyphs {
				binary.BigEndian.PutUint16(data[off:off+2], uint16(covPos-base))
				off += 2
				covPos = writeCov(covPos, g)
			}
		}
		writeList(back)
		writeList(in)
		writeList(look)
		binary.BigEndian.PutUint16(data[off:off+2], uint16(len(recs)))
		off += 2
		for _, r := range recs {
			binary.BigEndian.PutUint16(data[off:off+2], r[0])
			binary.BigEndian.PutUint16(data[off+2:off+4], r[1])
			off += 4
		}
		off = covPos
		return uint16(base)
	}

	s0 := writeChainFmt3([]uint16{gidEQ}, []uint16{gidEQ}, []uint16{gidEQ, gidEQ}, nil)
	s1 := writeChainFmt3(nil, []uint16{gidEQ}, []uint16{gidEQ, gidEQ, gidEQ}, nil)
	s2 := writeChainFmt3([]uint16{gidSpacer, gidSpacer}, []uint16{gidEQ}, nil, [][2]uint16{{0, 1}})
	s3 := writeChainFmt3([]uint16{gidSpacer}, []uint16{gidEQ}, []uint16{gidEQ}, [][2]uint16{{0, 2}})
	s4 := writeChainFmt3(nil, []uint16{gidEQ}, []uint16{gidEQ, gidEQ}, [][2]uint16{{0, 2}})

	chainLookup := &LookupTable{Type: 6, SubtableOffsets: []uint16{s0, s1, s2, s3, s4}}
	gsub := &GSUB{
		Data: data,
		LookupList: &LookupList{
			Lookups: []*LookupTable{
				chainLookup,
				{Type: 1, SubtableOffsets: []uint16{uint16(l1Off)}},
				{Type: 1, SubtableOffsets: []uint16{uint16(l2Off)}},
			},
		},
	}

	if got := gsub.applyLookup(chainLookup, []int{gidEQ, gidEQ, gidEQ}); !reflect.DeepEqual(got, []int{gidSpacer, gidSpacer, gidEQ3}) {
		t.Fatalf("triple '=' = %v, want [%d %d %d]", got, gidSpacer, gidSpacer, gidEQ3)
	}
	if got := gsub.applyLookup(chainLookup, []int{gidEQ, gidEQ, gidEQ, gidEQ}); !reflect.DeepEqual(got, []int{gidEQ, gidEQ, gidEQ, gidEQ}) {
		t.Fatalf("quad '=' should be ignored, got %v", got)
	}
}

func TestGSUB_ChainingContextBacktrackReversedOrder(t *testing.T) {
	// OpenType backtrack[0] is immediately before input[0], backtrack[1] is 2 glyphs before.
	// Rule: backtrack=[20, 10] (meaning logical sequence 10, 20 before input 30) -> 30 becomes 99.
	// Logical [10, 20, 30] MUST match; logical [20, 10, 30] MUST NOT match.
	data := make([]byte, 128)
	// Lookup 1 (SingleSubst 30 -> 99) at 0
	binary.BigEndian.PutUint16(data[0:2], 2)
	binary.BigEndian.PutUint16(data[2:4], 8)
	binary.BigEndian.PutUint16(data[4:6], 1)
	binary.BigEndian.PutUint16(data[6:8], 99)
	putCoverageFormat1(data, 8, 30)

	// ChainingContext Format 1 at 20:
	// coverage at +6=26 (glyph 30), ruleSetCount=1, ruleSet0 at +12=32
	base := 20
	binary.BigEndian.PutUint16(data[base:base+2], 1)
	binary.BigEndian.PutUint16(data[base+2:base+4], 6)
	binary.BigEndian.PutUint16(data[base+4:base+6], 1)
	binary.BigEndian.PutUint16(data[base+6:base+8], 12)
	// Wait: coverage starts at base+8=28 so header doesn't overlap!
	binary.BigEndian.PutUint16(data[base+2:base+4], 8)  // coverage at 28
	binary.BigEndian.PutUint16(data[base+6:base+8], 14) // ruleSet0 at 34
	putCoverageFormat1(data, 28, 30)

	// RuleSet at 34: 1 rule at +4=38
	binary.BigEndian.PutUint16(data[34:36], 1)
	binary.BigEndian.PutUint16(data[36:38], 4)

	// ChainSubRule at 38:
	// backtrackCount=2: [20, 10] (20 immediately before 30, 10 before 20)
	// inputCount=1 (implicit 30)
	// lookaheadCount=0
	// substCount=1: (seq=0, lookup=1)
	r := 38
	binary.BigEndian.PutUint16(data[r:r+2], 2)
	binary.BigEndian.PutUint16(data[r+2:r+4], 20)
	binary.BigEndian.PutUint16(data[r+4:r+6], 10)
	binary.BigEndian.PutUint16(data[r+6:r+8], 1)
	binary.BigEndian.PutUint16(data[r+8:r+10], 0)
	binary.BigEndian.PutUint16(data[r+10:r+12], 1)
	binary.BigEndian.PutUint16(data[r+12:r+14], 0)
	binary.BigEndian.PutUint16(data[r+14:r+16], 1)

	chainLookup := &LookupTable{Type: 6, SubtableOffsets: []uint16{uint16(base)}}
	gsub := &GSUB{
		Data: data,
		LookupList: &LookupList{
			Lookups: []*LookupTable{
				chainLookup,
				{Type: 1, SubtableOffsets: []uint16{0}},
			},
		},
	}

	if got := gsub.applyLookup(chainLookup, []int{10, 20, 30}); !reflect.DeepEqual(got, []int{10, 20, 99}) {
		t.Fatalf("logical [10 20 30] = %v, want [10 20 99]", got)
	}
	if got := gsub.applyLookup(chainLookup, []int{20, 10, 30}); !reflect.DeepEqual(got, []int{20, 10, 30}) {
		t.Fatalf("logical [20 10 30] should not match, got %v", got)
	}
}

func TestGSUB_ChainingContextFormat2NullBacktrackAndLookaheadClassDef(t *testing.T) {
	// Format 2 with backtrackClassDefOffset=0 and lookaheadClassDefOffset=0 (NULL -> all class 0).
	data := make([]byte, 160)
	// Lookup 1 (SingleSubst 10 -> 77) at 0
	binary.BigEndian.PutUint16(data[0:2], 2)
	binary.BigEndian.PutUint16(data[2:4], 8)
	binary.BigEndian.PutUint16(data[4:6], 1)
	binary.BigEndian.PutUint16(data[6:8], 77)
	putCoverageFormat1(data, 8, 10)

	// ChainContextSubst Format 2 at 20
	base := 20
	binary.BigEndian.PutUint16(data[base:base+2], 2)    // format=2
	binary.BigEndian.PutUint16(data[base+2:base+4], 16) // coverage at 36
	binary.BigEndian.PutUint16(data[base+4:base+6], 0)  // backtrackClassDef = NULL (class 0)
	binary.BigEndian.PutUint16(data[base+6:base+8], 22) // inputClassDef at 42
	binary.BigEndian.PutUint16(data[base+8:base+10], 0) // lookaheadClassDef = NULL (class 0)
	binary.BigEndian.PutUint16(data[base+10:base+12], 2)
	binary.BigEndian.PutUint16(data[base+12:base+14], 0)  // class 0 set = NULL
	binary.BigEndian.PutUint16(data[base+14:base+16], 30) // class 1 set at 50

	putCoverageFormat1(data, 36, 10)
	// inputClassDef Format 1 at 42: glyph 10 -> class 1
	binary.BigEndian.PutUint16(data[42:44], 1)
	binary.BigEndian.PutUint16(data[44:46], 10)
	binary.BigEndian.PutUint16(data[46:48], 1)
	binary.BigEndian.PutUint16(data[48:50], 1)

	// ClassSet 1 at 50: 1 rule at +4 = 54
	binary.BigEndian.PutUint16(data[50:52], 1)
	binary.BigEndian.PutUint16(data[52:54], 4)

	// Rule at 54: back=[class 0], in=[class 1], look=[class 0], subst=(seq=0 -> L1)
	r := 54
	binary.BigEndian.PutUint16(data[r:r+2], 1)     // backCount=1
	binary.BigEndian.PutUint16(data[r+2:r+4], 0)   // back[0]=class 0
	binary.BigEndian.PutUint16(data[r+4:r+6], 1)   // inputCount=1
	binary.BigEndian.PutUint16(data[r+6:r+8], 1)   // lookCount=1
	binary.BigEndian.PutUint16(data[r+8:r+10], 0)  // look[0]=class 0
	binary.BigEndian.PutUint16(data[r+10:r+12], 1) // substCount=1
	binary.BigEndian.PutUint16(data[r+12:r+14], 0) // seq=0
	binary.BigEndian.PutUint16(data[r+14:r+16], 1) // lookup=1

	chainLookup := &LookupTable{Type: 6, SubtableOffsets: []uint16{uint16(base)}}
	gsub := &GSUB{
		Data: data,
		LookupList: &LookupList{
			Lookups: []*LookupTable{
				chainLookup,
				{Type: 1, SubtableOffsets: []uint16{0}},
			},
		},
	}

	got := gsub.applyLookup(chainLookup, []int{5, 10, 6})
	want := []int{5, 77, 6}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Format 2 with NULL ClassDefs = %v, want %v", got, want)
	}
}

func TestGSUB_NestedSequenceLookupRecordsAdjustLengthDelta(t *testing.T) {
	// Tests TWO length-changing nested SequenceLookupRecord chains:
	// Case 1 (Expansion): Context rule matches [10, 20].
	//   Record 0 (seq=0 -> L1 MultipleSubst): 10 -> [100, 101] (delta = +1)
	//   Record 1 (seq=1 -> L2 SingleSubst):   20 -> 200 (must still find 20 at shifted index 2!)
	//   Input [10, 20, 30] -> [100, 101, 200, 30].
	// Case 2 (Contraction): Context rule matches [10, 11, 20].
	//   Record 0 (seq=0 -> L3 LigatureSubst): 10 + 11 -> 110 (delta = -1)
	//   Record 1 (seq=2 -> L2 SingleSubst):   20 -> 200 (must find 20 at shifted index 1!)
	//   Input [10, 11, 20, 30] -> [110, 200, 30].
	data := make([]byte, 300)

	// L1 (MultipleSubst: 10 -> [100, 101]) at 0
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 8)  // coverage at 8
	binary.BigEndian.PutUint16(data[4:6], 1)  // seqCount=1
	binary.BigEndian.PutUint16(data[6:8], 14) // seq at 14
	putCoverageFormat1(data, 8, 10)
	binary.BigEndian.PutUint16(data[14:16], 2)
	binary.BigEndian.PutUint16(data[16:18], 100)
	binary.BigEndian.PutUint16(data[18:20], 101)

	// L2 (SingleSubst: 20 -> 200) at 24
	binary.BigEndian.PutUint16(data[24:26], 2)
	binary.BigEndian.PutUint16(data[26:28], 8) // coverage at 32
	binary.BigEndian.PutUint16(data[28:30], 1)
	binary.BigEndian.PutUint16(data[30:32], 200)
	putCoverageFormat1(data, 32, 20)

	// L3 (LigatureSubst: 10 + 11 -> 110) at 40
	binary.BigEndian.PutUint16(data[40:42], 1)
	binary.BigEndian.PutUint16(data[42:44], 8)  // coverage at 48
	binary.BigEndian.PutUint16(data[44:46], 1)  // ligSetCount=1
	binary.BigEndian.PutUint16(data[46:48], 14) // ligSet at 54
	putCoverageFormat1(data, 48, 10)
	binary.BigEndian.PutUint16(data[54:56], 1) // ligCount=1
	binary.BigEndian.PutUint16(data[56:58], 4) // lig at 58
	binary.BigEndian.PutUint16(data[58:60], 110)
	binary.BigEndian.PutUint16(data[60:62], 2)
	binary.BigEndian.PutUint16(data[62:64], 11)

	// Context Format 3 (Expansion) at 80: input=[10, 20], records=[(0->L1), (1->L2)]
	binary.BigEndian.PutUint16(data[80:82], 3)
	binary.BigEndian.PutUint16(data[82:84], 2)  // glyphCount=2
	binary.BigEndian.PutUint16(data[84:86], 2)  // substCount=2
	binary.BigEndian.PutUint16(data[86:88], 18) // cov0 at 98
	binary.BigEndian.PutUint16(data[88:90], 24) // cov1 at 104
	binary.BigEndian.PutUint16(data[90:92], 0)
	binary.BigEndian.PutUint16(data[92:94], 1)
	binary.BigEndian.PutUint16(data[94:96], 1)
	binary.BigEndian.PutUint16(data[96:98], 2)
	putCoverageFormat1(data, 98, 10)
	putCoverageFormat1(data, 104, 20)

	// Context Format 3 (Contraction) at 120: input=[10, 11, 20], records=[(0->L3), (2->L2)]
	binary.BigEndian.PutUint16(data[120:122], 3)
	binary.BigEndian.PutUint16(data[122:124], 3)  // glyphCount=3
	binary.BigEndian.PutUint16(data[124:126], 2)  // substCount=2
	binary.BigEndian.PutUint16(data[126:128], 20) // cov0 at 140
	binary.BigEndian.PutUint16(data[128:130], 26) // cov1 at 146
	binary.BigEndian.PutUint16(data[130:132], 32) // cov2 at 152
	binary.BigEndian.PutUint16(data[132:134], 0)
	binary.BigEndian.PutUint16(data[134:136], 3)
	binary.BigEndian.PutUint16(data[136:138], 2)
	binary.BigEndian.PutUint16(data[138:140], 2)
	putCoverageFormat1(data, 140, 10)
	putCoverageFormat1(data, 146, 11)
	putCoverageFormat1(data, 152, 20)

	expandLookup := &LookupTable{Type: 5, SubtableOffsets: []uint16{80}}
	contractLookup := &LookupTable{Type: 5, SubtableOffsets: []uint16{120}}
	gsub := &GSUB{
		Data: data,
		LookupList: &LookupList{
			Lookups: []*LookupTable{
				expandLookup,
				{Type: 2, SubtableOffsets: []uint16{0}},
				{Type: 1, SubtableOffsets: []uint16{24}},
				{Type: 4, SubtableOffsets: []uint16{40}},
				contractLookup,
			},
		},
	}

	if got := gsub.applyLookup(expandLookup, []int{10, 20, 30}); !reflect.DeepEqual(got, []int{100, 101, 200, 30}) {
		t.Fatalf("nested Multiple+Single = %v, want [100 101 200 30]", got)
	}
	if got := gsub.applyLookup(contractLookup, []int{10, 11, 20, 30}); !reflect.DeepEqual(got, []int{110, 200, 30}) {
		t.Fatalf("nested Ligature+Single = %v, want [110 200 30]", got)
	}
}

func TestGSUB_ExtensionMultiSubtableAndReverseChainingMultiSubtable(t *testing.T) {
	// Part 1: Extension (Type 7) wrapping 2 Type 6 subtables:
	//   extSub 0: ignore 10 when followed by 20
	//   extSub 1: substitute 10 -> 99 unconditionally
	// On [10, 20, 10], first 10 must be ignored, second 10 must become 99 -> [10, 20, 99].
	data := make([]byte, 240)
	// SingleSubst (10 -> 99) at 0
	binary.BigEndian.PutUint16(data[0:2], 2)
	binary.BigEndian.PutUint16(data[2:4], 8)
	binary.BigEndian.PutUint16(data[4:6], 1)
	binary.BigEndian.PutUint16(data[6:8], 99)
	putCoverageFormat1(data, 8, 10)

	// Extension subtable 0 at 20 -> points to ChainFmt3 ignore at 40
	binary.BigEndian.PutUint16(data[20:22], 1)
	binary.BigEndian.PutUint16(data[22:24], 6)
	binary.BigEndian.PutUint32(data[24:28], 20) // 20 + 20 = 40

	// Extension subtable 1 at 28 -> points to ChainFmt3 subst at 80
	binary.BigEndian.PutUint16(data[28:30], 1)
	binary.BigEndian.PutUint16(data[30:32], 6)
	binary.BigEndian.PutUint32(data[32:36], 52) // 28 + 52 = 80

	// ChainFmt3 ignore at 40: back=0, in=[10], look=[20], subst=0
	binary.BigEndian.PutUint16(data[40:42], 3)
	binary.BigEndian.PutUint16(data[42:44], 0)
	binary.BigEndian.PutUint16(data[44:46], 1)
	binary.BigEndian.PutUint16(data[46:48], 14) // cov at 54
	binary.BigEndian.PutUint16(data[48:50], 1)
	binary.BigEndian.PutUint16(data[50:52], 20) // cov at 60
	binary.BigEndian.PutUint16(data[52:54], 0)
	putCoverageFormat1(data, 54, 10)
	putCoverageFormat1(data, 60, 20)

	// ChainFmt3 subst at 80: back=0, in=[10], look=0, subst=[(0->L1)]
	binary.BigEndian.PutUint16(data[80:82], 3)
	binary.BigEndian.PutUint16(data[82:84], 0)
	binary.BigEndian.PutUint16(data[84:86], 1)
	binary.BigEndian.PutUint16(data[86:88], 16) // cov at 96
	binary.BigEndian.PutUint16(data[88:90], 0)
	binary.BigEndian.PutUint16(data[90:92], 1)
	binary.BigEndian.PutUint16(data[92:94], 0)
	binary.BigEndian.PutUint16(data[94:96], 1)
	putCoverageFormat1(data, 96, 10)

	extLookup := &LookupTable{Type: 7, SubtableOffsets: []uint16{20, 28}}
	gsub := &GSUB{
		Data: data,
		LookupList: &LookupList{
			Lookups: []*LookupTable{
				extLookup,
				{Type: 1, SubtableOffsets: []uint16{0}},
			},
		},
	}
	if got := gsub.applyLookup(extLookup, []int{10, 20, 10}); !reflect.DeepEqual(got, []int{10, 20, 99}) {
		t.Fatalf("Extension multi-subtable = %v, want [10 20 99]", got)
	}

	// Part 2: ReverseChainingContextSingleSubst (Type 8) with 2 subtables:
	//   Subtable 0 at 120: 10 -> 20 when lookahead=[30]
	//   Subtable 1 at 160: 20 -> 40 unconditionally
	// On [10, 30], position 0 matches subtable 0 (10->20) and MUST NOT also run subtable 1 (20->40)!
	// On [20, 30], position 0 skips subtable 0 and matches subtable 1 (20->40).
	binary.BigEndian.PutUint16(data[120:122], 1)  // format=1
	binary.BigEndian.PutUint16(data[122:124], 14) // cov(10) at 134
	binary.BigEndian.PutUint16(data[124:126], 0)  // back=0
	binary.BigEndian.PutUint16(data[126:128], 1)  // look=1
	binary.BigEndian.PutUint16(data[128:130], 20) // cov(30) at 140
	binary.BigEndian.PutUint16(data[130:132], 1)  // substCount=1
	binary.BigEndian.PutUint16(data[132:134], 20)
	putCoverageFormat1(data, 134, 10)
	putCoverageFormat1(data, 140, 30)

	binary.BigEndian.PutUint16(data[160:162], 1)  // format=1
	binary.BigEndian.PutUint16(data[162:164], 12) // cov(20) at 172
	binary.BigEndian.PutUint16(data[164:166], 0)
	binary.BigEndian.PutUint16(data[166:168], 0)
	binary.BigEndian.PutUint16(data[168:170], 1)
	binary.BigEndian.PutUint16(data[170:172], 40)
	putCoverageFormat1(data, 172, 20)

	revLookup := &LookupTable{Type: 8, SubtableOffsets: []uint16{120, 160}}
	if got := gsub.applyLookup(revLookup, []int{10, 30}); !reflect.DeepEqual(got, []int{20, 30}) {
		t.Fatalf("ReverseChaining multi-subtable [10 30] = %v, want [20 30]", got)
	}
	if got := gsub.applyLookup(revLookup, []int{20, 30}); !reflect.DeepEqual(got, []int{40, 30}) {
		t.Fatalf("ReverseChaining multi-subtable [20 30] = %v, want [40 30]", got)
	}
}

func TestGSUB_LookupListIndexOrderingAcrossFeatures(t *testing.T) {
	// Feature 0 ('calt') references [Lookup 1], Feature 1 ('liga') references [Lookup 0, Lookup 1].
	// Lookup 0: 10 -> 20
	// Lookup 1: 20 -> 30 (and 30 -> 40 if mistakenly executed twice!)
	// OpenType/HarfBuzz must deduplicate and run in ascending LookupList order (0 then 1 ONCE),
	// turning [10] -> [20] -> [30]. Feature order would turn [10] -> [10] -> [20].
	data := make([]byte, 200)
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 0)
	binary.BigEndian.PutUint16(data[4:6], 10)  // ScriptList
	binary.BigEndian.PutUint16(data[6:8], 40)  // FeatureList
	binary.BigEndian.PutUint16(data[8:10], 80) // LookupList

	// ScriptList at 10: DFLT -> DefaultLangSys with features [0, 1]
	binary.BigEndian.PutUint16(data[10:12], 1)
	binary.BigEndian.PutUint32(data[12:16], 0x44464c54)
	binary.BigEndian.PutUint16(data[16:18], 8) // Script at 18
	binary.BigEndian.PutUint16(data[18:20], 4) // DefaultLangSys at 22
	binary.BigEndian.PutUint16(data[20:22], 0)
	binary.BigEndian.PutUint16(data[22:24], 0)
	binary.BigEndian.PutUint16(data[24:26], 0xffff)
	binary.BigEndian.PutUint16(data[26:28], 2)
	binary.BigEndian.PutUint16(data[28:30], 0)
	binary.BigEndian.PutUint16(data[30:32], 1)

	// FeatureList at 40: feat 0 ('calt' -> [1]), feat 1 ('liga' -> [0, 1])
	binary.BigEndian.PutUint16(data[40:42], 2)
	binary.BigEndian.PutUint32(data[42:46], 0x63616c74) // calt
	binary.BigEndian.PutUint16(data[46:48], 14)         // at 54
	binary.BigEndian.PutUint32(data[48:52], 0x6c696761) // liga
	binary.BigEndian.PutUint16(data[52:54], 20)         // at 60
	// Feature 0 at 54
	binary.BigEndian.PutUint16(data[54:56], 0)
	binary.BigEndian.PutUint16(data[56:58], 1)
	binary.BigEndian.PutUint16(data[58:60], 1)
	// Feature 1 at 60
	binary.BigEndian.PutUint16(data[60:62], 0)
	binary.BigEndian.PutUint16(data[62:64], 2)
	binary.BigEndian.PutUint16(data[64:66], 0)
	binary.BigEndian.PutUint16(data[66:68], 1)

	// LookupList at 80: 2 lookups (at +6=86 and +30=110)
	binary.BigEndian.PutUint16(data[80:82], 2)
	binary.BigEndian.PutUint16(data[82:84], 6)
	binary.BigEndian.PutUint16(data[84:86], 30)

	// Lookup 0 at 86: SingleSubst 10 -> 20
	binary.BigEndian.PutUint16(data[86:88], 1)
	binary.BigEndian.PutUint16(data[88:90], 0)
	binary.BigEndian.PutUint16(data[90:92], 1)
	binary.BigEndian.PutUint16(data[92:94], 8) // subtable at 94
	binary.BigEndian.PutUint16(data[94:96], 2)
	binary.BigEndian.PutUint16(data[96:98], 8) // cov at 102
	binary.BigEndian.PutUint16(data[98:100], 1)
	binary.BigEndian.PutUint16(data[100:102], 20)
	putCoverageFormat1(data, 102, 10)

	// Lookup 1 at 110: SingleSubst 20 -> 30, 30 -> 40
	binary.BigEndian.PutUint16(data[110:112], 1)
	binary.BigEndian.PutUint16(data[112:114], 0)
	binary.BigEndian.PutUint16(data[114:116], 1)
	binary.BigEndian.PutUint16(data[116:118], 8) // subtable at 118
	binary.BigEndian.PutUint16(data[118:120], 2)
	binary.BigEndian.PutUint16(data[120:122], 10) // cov at 128
	binary.BigEndian.PutUint16(data[122:124], 2)
	binary.BigEndian.PutUint16(data[124:126], 30)
	binary.BigEndian.PutUint16(data[126:128], 40)
	putCoverageFormat1(data, 128, 20, 30)

	gsub, err := ParseGSUB(data)
	if err != nil {
		t.Fatalf("ParseGSUB failed: %v", err)
	}
	got := gsub.SubstituteDefault([]int{10})
	if !reflect.DeepEqual(got, []int{30}) {
		t.Fatalf("SubstituteDefault([10]) = %v, want [30]", got)
	}
}

func TestGPOS_ExtensionPairPosMultiSubtableNoDoubleKern(t *testing.T) {
	// GPOS Extension (Type 9) wrapping two PairPos subtables:
	//   Subtable 0 (Format 1): exact pair (10, 20) -> XAdvance = -100
	//   Subtable 1 (Format 2): class pair (10, 20) -> XAdvance = -60
	// Only Subtable 0 should apply (-100, NOT -160).
	data := make([]byte, 200)
	// Extension subtable 0 at 0 -> PairPos Format 1 at 20
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 2) // PairPos
	binary.BigEndian.PutUint32(data[4:8], 20)
	// Extension subtable 1 at 8 -> PairPos Format 2 at 60
	binary.BigEndian.PutUint16(data[8:10], 1)
	binary.BigEndian.PutUint16(data[10:12], 2) // PairPos
	binary.BigEndian.PutUint32(data[12:16], 52)

	// PairPos Format 1 at 20: (10, 20) -> -100
	binary.BigEndian.PutUint16(data[20:22], 1)
	binary.BigEndian.PutUint16(data[22:24], 12) // cov at 32
	binary.BigEndian.PutUint16(data[24:26], 0x0004)
	binary.BigEndian.PutUint16(data[26:28], 0)
	binary.BigEndian.PutUint16(data[28:30], 1)
	binary.BigEndian.PutUint16(data[30:32], 18) // pairSet at 38
	putCoverageFormat1(data, 32, 10)
	binary.BigEndian.PutUint16(data[38:40], 1)
	binary.BigEndian.PutUint16(data[40:42], 20)
	binary.BigEndian.PutUint16(data[42:44], uint16(0x10000-100))

	// PairPos Format 2 at 60: coverage(10), NULL classDefs (all class 0), (0,0) -> -60
	binary.BigEndian.PutUint16(data[60:62], 2)
	binary.BigEndian.PutUint16(data[62:64], 18) // cov at 78
	binary.BigEndian.PutUint16(data[64:66], 0x0004)
	binary.BigEndian.PutUint16(data[66:68], 0)
	binary.BigEndian.PutUint16(data[68:70], 0) // classDef1 = NULL
	binary.BigEndian.PutUint16(data[70:72], 0) // classDef2 = NULL
	binary.BigEndian.PutUint16(data[72:74], 1)
	binary.BigEndian.PutUint16(data[74:76], 1)
	binary.BigEndian.PutUint16(data[76:78], uint16(0x10000-60))
	putCoverageFormat1(data, 78, 10)

	gpos := &GPOS{Data: data}
	lookup := &LookupTable{Type: 9, SubtableOffsets: []uint16{0, 8}}
	positions := make([]GlyphPosition, 2)
	gpos.applyLookupDetailed(lookup, []int{10, 20}, positions)
	if positions[0].XAdvance != -100 {
		t.Fatalf("PairPos extension multi-subtable XAdvance = %d, want -100", positions[0].XAdvance)
	}
}

// --- Real-Font HarfBuzz-Parity Integration Tests ---

type testSFNTFont struct {
	gsub        *GSUB
	gpos        *GPOS
	cmap        map[rune]int
	advances    []uint16
	numHMetrics int
}

func loadTestWOFF2Font(t *testing.T, relPath string) *testSFNTFont {
	t.Helper()
	raw, err := os.ReadFile(relPath)
	if err != nil {
		t.Skipf("font fixture %s unavailable: %v", relPath, err)
	}
	stream, err := helper.DecodeWOFFIfNeeded(core.NewMemoryStream(raw))
	if err != nil {
		t.Fatalf("DecodeWOFFIfNeeded(%s) failed: %v", relPath, err)
	}
	ttf, err := io.ReadAll(io.NewSectionReader(stream, 0, stream.Size()))
	if err != nil {
		t.Fatalf("read decoded font %s failed: %v", relPath, err)
	}

	tables := make(map[string][]byte)
	numTables := int(binary.BigEndian.Uint16(ttf[4:6]))
	for i := 0; i < numTables; i++ {
		rec := 12 + i*16
		tag := string(ttf[rec : rec+4])
		off := int(binary.BigEndian.Uint32(ttf[rec+8 : rec+12]))
		ln := int(binary.BigEndian.Uint32(ttf[rec+12 : rec+16]))
		if off >= 0 && ln >= 0 && off+ln <= len(ttf) {
			tables[tag] = ttf[off : off+ln]
		}
	}

	var gdef *GDEF
	if d, ok := tables["GDEF"]; ok {
		gdef, err = ParseGDEF(d)
		if err != nil {
			t.Fatalf("ParseGDEF(%s): %v", relPath, err)
		}
	}
	var gsub *GSUB
	if d, ok := tables["GSUB"]; ok {
		gsub, err = ParseGSUB(d)
		if err != nil {
			t.Fatalf("ParseGSUB(%s): %v", relPath, err)
		}
		gsub.GDEF = gdef
	}
	var gpos *GPOS
	if d, ok := tables["GPOS"]; ok {
		gpos, err = ParseGPOS(d)
		if err != nil {
			t.Fatalf("ParseGPOS(%s): %v", relPath, err)
		}
		gpos.GDEF = gdef
	}

	cmap := parseTestCmapFormat4(t, tables["cmap"])
	hhea := tables["hhea"]
	hmtx := tables["hmtx"]
	numHMetrics := int(binary.BigEndian.Uint16(hhea[34:36]))
	advances := make([]uint16, numHMetrics)
	for i := 0; i < numHMetrics; i++ {
		advances[i] = binary.BigEndian.Uint16(hmtx[i*4 : i*4+2])
	}

	return &testSFNTFont{
		gsub:        gsub,
		gpos:        gpos,
		cmap:        cmap,
		advances:    advances,
		numHMetrics: numHMetrics,
	}
}

func parseTestCmapFormat4(t *testing.T, data []byte) map[rune]int {
	t.Helper()
	numSubtables := int(binary.BigEndian.Uint16(data[2:4]))
	subOff := -1
	for i := 0; i < numSubtables; i++ {
		rec := 4 + i*8
		platform := binary.BigEndian.Uint16(data[rec : rec+2])
		encoding := binary.BigEndian.Uint16(data[rec+2 : rec+4])
		off := int(binary.BigEndian.Uint32(data[rec+4 : rec+8]))
		if (platform == 3 && encoding == 1) || platform == 0 {
			if binary.BigEndian.Uint16(data[off:off+2]) == 4 {
				subOff = off
				break
			}
		}
	}
	if subOff < 0 {
		t.Fatalf("no format 4 cmap subtable found")
	}
	d := data[subOff:]
	segCount := int(binary.BigEndian.Uint16(d[6:8])) / 2
	endCodes := 14
	startCodes := endCodes + segCount*2 + 2
	idDeltas := startCodes + segCount*2
	idRangeOffsets := idDeltas + segCount*2

	res := make(map[rune]int)
	for s := 0; s < segCount; s++ {
		endCode := int(binary.BigEndian.Uint16(d[endCodes+s*2 : endCodes+s*2+2]))
		startCode := int(binary.BigEndian.Uint16(d[startCodes+s*2 : startCodes+s*2+2]))
		idDelta := int(int16(binary.BigEndian.Uint16(d[idDeltas+s*2 : idDeltas+s*2+2])))
		idRangeOff := int(binary.BigEndian.Uint16(d[idRangeOffsets+s*2 : idRangeOffsets+s*2+2]))
		if startCode == 0xffff && endCode == 0xffff {
			break
		}
		for c := startCode; c <= endCode; c++ {
			var gid int
			if idRangeOff == 0 {
				gid = (c + idDelta) & 0xffff
			} else {
				addr := idRangeOffsets + s*2 + idRangeOff + (c-startCode)*2
				raw := int(binary.BigEndian.Uint16(d[addr : addr+2]))
				if raw != 0 {
					gid = (raw + idDelta) & 0xffff
				}
			}
			res[rune(c)] = gid
		}
	}
	return res
}

func (f *testSFNTFont) shape(text string) ([]int, []int32) {
	glyphs := make([]int, 0, len(text))
	for _, r := range text {
		glyphs = append(glyphs, f.cmap[r])
	}
	scriptTag := DetectOpenTypeScriptTag(text)
	if f.gsub != nil {
		glyphs = f.gsub.SubstituteDefaultForScript(glyphs, scriptTag)
	}
	advs := make([]int32, len(glyphs))
	for i, gid := range glyphs {
		if gid < f.numHMetrics {
			advs[i] = int32(f.advances[gid])
		} else if f.numHMetrics > 0 {
			advs[i] = int32(f.advances[f.numHMetrics-1])
		}
	}
	if f.gpos != nil {
		pos := f.gpos.PositionDefaultDetailedForScript(glyphs, scriptTag)
		for i := range advs {
			advs[i] += pos[i].XAdvance
		}
	}
	return glyphs, advs
}

func TestRealCodingFonts_CaltLigaHarfBuzzParity(t *testing.T) {
	t.Run("FiraCode", func(t *testing.T) {
		font := loadTestWOFF2Font(t, "../wasm/fonts/FiraCode-Regular.woff2")
		cases := []struct {
			text     string
			wantGIDs []int
			cellAdv  int32
		}{
			{
				// Verifies => ligates to [equal_start.seq(1457), greater_equal_end.seq(1461)]
				text:     "const fn = (a, b) => a + b;",
				wantGIDs: []int{151, 212, 205, 231, 238, 1103, 171, 205, 1103, 1578, 1103, 1240, 138, 1123, 1103, 150, 1241, 1103, 1457, 1461, 1103, 138, 1103, 1574, 1103, 150, 1129},
				cellAdv:  1200,
			},
			{
				// Verifies !=, &&, ===, ->, <=, >= exact HarfBuzz parity
				text:     "a != b && c === d -> e <= f >= g",
				wantGIDs: []int{138, 1103, 1204, 1135, 1103, 150, 1103, 1483, 1319, 1103, 151, 1103, 1649, 1649, 1388, 1103, 157, 1103, 1186, 1458, 1103, 161, 1103, 1651, 1403, 1103, 171, 1103, 1650, 1389, 1103, 172},
				cellAdv:  1200,
			},
			{
				// Verifies !==, ||, ==, <->, ==>, =>
				text:     "a !== b || c == d <-> e ==> f => g",
				wantGIDs: []int{138, 1103, 1204, 1649, 1136, 1103, 150, 1103, 1484, 1330, 1103, 151, 1103, 1649, 1387, 1103, 157, 1103, 1472, 1185, 1458, 1103, 161, 1103, 1457, 1456, 1461, 1103, 171, 1103, 1457, 1461, 1103, 172},
				cellAdv:  1200,
			},
			{text: "=>", wantGIDs: []int{1457, 1461}, cellAdv: 1200},
			{text: "===", wantGIDs: []int{1649, 1649, 1388}, cellAdv: 1200},
			{text: "!=", wantGIDs: []int{1204, 1135}, cellAdv: 1200},
			{text: "->", wantGIDs: []int{1186, 1458}, cellAdv: 1200},
			{text: "<=", wantGIDs: []int{1651, 1403}, cellAdv: 1200},
			{text: ">=", wantGIDs: []int{1650, 1389}, cellAdv: 1200},
		}
		for _, tc := range cases {
			gotGIDs, gotAdvs := font.shape(tc.text)
			if !reflect.DeepEqual(gotGIDs, tc.wantGIDs) {
				t.Errorf("FiraCode %q:\n  got  = %v\n  want = %v", tc.text, gotGIDs, tc.wantGIDs)
			}
			for i, adv := range gotAdvs {
				if adv != tc.cellAdv {
					t.Errorf("FiraCode %q adv[%d] = %d, want %d", tc.text, i, adv, tc.cellAdv)
				}
			}
		}
	})

	t.Run("JetBrainsMono", func(t *testing.T) {
		font := loadTestWOFF2Font(t, "../wasm/fonts/JetBrainsMono-Regular.woff2")
		cases := []struct {
			text     string
			wantGIDs []int
			cellAdv  int32
		}{
			{
				// Verifies => ligates to [SPC(393), equal_greater.liga(302)]
				text:     "const fn = (a, b) => a + b;",
				wantGIDs: []int{68, 94, 92, 106, 108, 239, 77, 92, 239, 254, 239, 157, 59, 141, 239, 67, 158, 239, 393, 302, 239, 59, 239, 250, 239, 67, 143},
				cellAdv:  600,
			},
			{
				// Verifies !=, &&, ===, ->, <=, >= exact HarfBuzz parity
				text:     "a != b && c === d -> e <= f >= g",
				wantGIDs: []int{59, 239, 393, 209, 239, 67, 239, 393, 278, 239, 68, 239, 393, 393, 300, 239, 70, 239, 393, 184, 239, 72, 239, 393, 334, 239, 77, 239, 393, 310, 239, 78},
				cellAdv:  600,
			},
			{
				// Verifies !==, ||, ==, <->, ==>, =>
				text:     "a !== b || c == d <-> e ==> f => g",
				wantGIDs: []int{59, 239, 393, 393, 210, 239, 67, 239, 393, 285, 239, 68, 239, 393, 299, 239, 70, 239, 393, 393, 319, 239, 72, 239, 393, 393, 301, 239, 77, 239, 393, 302, 239, 78},
				cellAdv:  600,
			},
			{text: "=>", wantGIDs: []int{393, 302}, cellAdv: 600},
			{text: "===", wantGIDs: []int{393, 393, 300}, cellAdv: 600},
			{text: "!=", wantGIDs: []int{393, 209}, cellAdv: 600},
			{text: "->", wantGIDs: []int{393, 184}, cellAdv: 600},
			{text: "<=", wantGIDs: []int{393, 334}, cellAdv: 600},
			{text: ">=", wantGIDs: []int{393, 310}, cellAdv: 600},
		}
		for _, tc := range cases {
			gotGIDs, gotAdvs := font.shape(tc.text)
			if !reflect.DeepEqual(gotGIDs, tc.wantGIDs) {
				t.Errorf("JetBrainsMono %q:\n  got  = %v\n  want = %v", tc.text, gotGIDs, tc.wantGIDs)
			}
			for i, adv := range gotAdvs {
				if adv != tc.cellAdv {
					t.Errorf("JetBrainsMono %q adv[%d] = %d, want %d", tc.text, i, adv, tc.cellAdv)
				}
			}
		}
	})

	t.Run("CascadiaCode", func(t *testing.T) {
		font := loadTestWOFF2Font(t, "../wasm/fonts/CascadiaCode-Regular.woff2")
		gotGIDs, _ := font.shape("const fn = (a, b) => a + b;")
		wantGIDs := []int{69, 94, 92, 106, 108, 279, 78, 92, 279, 293, 279, 186, 60, 171, 279, 68, 187, 279, 384, 390, 279, 60, 279, 289, 279, 68, 173}
		if !reflect.DeepEqual(gotGIDs, wantGIDs) {
			t.Errorf("CascadiaCode =>:\n  got  = %v\n  want = %v", gotGIDs, wantGIDs)
		}
	})

	t.Run("InterCaltIgnore", func(t *testing.T) {
		font := loadTestWOFF2Font(t, "../wasm/fonts/Inter-Regular.woff2")
		gotGIDs, _ := font.shape("a != b && c === d -> e <= f >= g")
		wantGIDs := []int{130, 462, 320, 375, 462, 143, 462, 319, 319, 462, 146, 462, 375, 375, 375, 462, 149, 462, 471, 462, 151, 462, 373, 375, 462, 160, 462, 374, 375, 462, 161}
		if !reflect.DeepEqual(gotGIDs, wantGIDs) {
			t.Errorf("Inter calt:\n  got  = %v\n  want = %v", gotGIDs, wantGIDs)
		}
	})
}
