package layout

import (
	"encoding/binary"
	"github.com/dh-kam/freetype-go/api"
	"testing"
)

func TestGPOS_MarkToBase(t *testing.T) {
	data := make([]byte, 500)

	// GPOS Header
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 0)
	binary.BigEndian.PutUint16(data[4:6], 10)  // ScriptList
	binary.BigEndian.PutUint16(data[6:8], 10)  // FeatureList
	binary.BigEndian.PutUint16(data[8:10], 10) // LookupList

	// LookupList at 10
	binary.BigEndian.PutUint16(data[10:12], 1) // LookupCount
	binary.BigEndian.PutUint16(data[12:14], 4) // Offset to LookupTable (10+4=14)

	// LookupTable at 14
	binary.BigEndian.PutUint16(data[14:16], 4) // Type 4
	binary.BigEndian.PutUint16(data[16:18], 0) // Flag
	binary.BigEndian.PutUint16(data[18:20], 1) // SubtableCount
	binary.BigEndian.PutUint16(data[20:22], 8) // SubtableOffset (14+8=22)

	// MarkToBaseSubst at 22
	off := uint16(22)
	binary.BigEndian.PutUint16(data[off:off+2], 1)      // Format 1
	binary.BigEndian.PutUint16(data[off+2:off+4], 12)   // MarkCoverage (22+12=34)
	binary.BigEndian.PutUint16(data[off+4:off+6], 20)   // BaseCoverage (22+20=42)
	binary.BigEndian.PutUint16(data[off+6:off+8], 1)    // MarkClassCount
	binary.BigEndian.PutUint16(data[off+8:off+10], 28)  // MarkArray (22+28=50)
	binary.BigEndian.PutUint16(data[off+10:off+12], 40) // BaseArray (22+40=62)

	// MarkCoverage at 34
	binary.BigEndian.PutUint16(data[34:36], 1)
	binary.BigEndian.PutUint16(data[36:38], 1)
	binary.BigEndian.PutUint16(data[38:40], 500) // Mark Glyph ID 500

	// BaseCoverage at 42
	binary.BigEndian.PutUint16(data[42:44], 1)
	binary.BigEndian.PutUint16(data[44:46], 1)
	binary.BigEndian.PutUint16(data[46:48], 100) // Base Glyph ID 100

	// MarkArray at 50
	binary.BigEndian.PutUint16(data[50:52], 1) // MarkCount
	binary.BigEndian.PutUint16(data[52:54], 0) // Class 0
	binary.BigEndian.PutUint16(data[54:56], 6) // Anchor offset (50+6=56)
	// MarkAnchor at 56
	binary.BigEndian.PutUint16(data[56:58], 1)  // Format 1
	binary.BigEndian.PutUint16(data[58:60], 10) // X
	binary.BigEndian.PutUint16(data[60:62], 20) // Y

	// BaseArray at 62
	binary.BigEndian.PutUint16(data[62:64], 1) // BaseCount
	binary.BigEndian.PutUint16(data[64:66], 6) // BaseAnchor offset (62+6=68)
	// BaseAnchor at 68
	binary.BigEndian.PutUint16(data[68:70], 1)   // Format 1
	binary.BigEndian.PutUint16(data[70:72], 100) // X
	binary.BigEndian.PutUint16(data[72:74], 150) // Y

	gpos, err := ParseGPOS(data)
	if err != nil {
		t.Fatalf("ParseGPOS failed: %v", err)
	}

	glyphs := []int{100, 500}
	adjustments := make([]api.Vector, 2)
	gpos.applyLookup(gpos.LookupList.Lookups[0], glyphs, adjustments)

	// Mark (glyph index 1) should be adjusted
	// MarkAnchor (10, 20), BaseAnchor (100, 150)
	// Adjustment = BaseAnchor - MarkAnchor = (90, 130)
	if adjustments[1].X != 90 {
		t.Errorf("expected X adjustment 90, got %d", adjustments[1].X)
	}
	if adjustments[1].Y != 130 {
		t.Errorf("expected Y adjustment 130, got %d", adjustments[1].Y)
	}
}

func TestGPOS_MarkToBaseMalformedCoverageDoesNotPanic(t *testing.T) {
	data := make([]byte, 12)

	binary.BigEndian.PutUint16(data[0:2], 1)   // format
	binary.BigEndian.PutUint16(data[2:4], 10)  // truncated mark coverage
	binary.BigEndian.PutUint16(data[4:6], 10)  // truncated base coverage
	binary.BigEndian.PutUint16(data[6:8], 1)   // mark class count
	binary.BigEndian.PutUint16(data[8:10], 0)  // mark array
	binary.BigEndian.PutUint16(data[10:12], 0) // base array

	gpos := &GPOS{Data: data}
	lookup := &LookupTable{Type: 4, SubtableOffsets: []uint16{0}}
	adjustments := make([]api.Vector, 2)

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("mark-to-base panicked on malformed coverage: %v", r)
		}
	}()

	gpos.applyMarkToBasePos(lookup, []int{100, 500}, adjustments)
	if adjustments[1] != (api.Vector{}) {
		t.Fatalf("expected no adjustment for malformed table, got %+v", adjustments[1])
	}
}

func TestGPOS_MarkToMark(t *testing.T) {
	data := make([]byte, 120)

	// GPOS Header
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 0)
	binary.BigEndian.PutUint16(data[4:6], 10)
	binary.BigEndian.PutUint16(data[6:8], 20)
	binary.BigEndian.PutUint16(data[8:10], 30)

	// Empty ScriptList and FeatureList.
	binary.BigEndian.PutUint16(data[10:12], 0)
	binary.BigEndian.PutUint16(data[20:22], 0)

	// LookupList at 30.
	binary.BigEndian.PutUint16(data[30:32], 1)
	binary.BigEndian.PutUint16(data[32:34], 4)

	// LookupTable at 34.
	binary.BigEndian.PutUint16(data[34:36], 6)
	binary.BigEndian.PutUint16(data[36:38], 0)
	binary.BigEndian.PutUint16(data[38:40], 1)
	binary.BigEndian.PutUint16(data[40:42], 8)

	// MarkToMarkPos format 1 at 42.
	binary.BigEndian.PutUint16(data[42:44], 1)
	binary.BigEndian.PutUint16(data[44:46], 12) // Mark1Coverage at 54
	binary.BigEndian.PutUint16(data[46:48], 18) // Mark2Coverage at 60
	binary.BigEndian.PutUint16(data[48:50], 1)
	binary.BigEndian.PutUint16(data[50:52], 24) // Mark1Array at 66
	binary.BigEndian.PutUint16(data[52:54], 36) // Mark2Array at 78

	// Mark1Coverage at 54: glyph 501.
	binary.BigEndian.PutUint16(data[54:56], 1)
	binary.BigEndian.PutUint16(data[56:58], 1)
	binary.BigEndian.PutUint16(data[58:60], 501)

	// Mark2Coverage at 60: glyph 500.
	binary.BigEndian.PutUint16(data[60:62], 1)
	binary.BigEndian.PutUint16(data[62:64], 1)
	binary.BigEndian.PutUint16(data[64:66], 500)

	// Mark1Array at 66.
	binary.BigEndian.PutUint16(data[66:68], 1)
	binary.BigEndian.PutUint16(data[68:70], 0)
	binary.BigEndian.PutUint16(data[70:72], 6)
	binary.BigEndian.PutUint16(data[72:74], 1)
	binary.BigEndian.PutUint16(data[74:76], 10)
	binary.BigEndian.PutUint16(data[76:78], 20)

	// Mark2Array at 78.
	binary.BigEndian.PutUint16(data[78:80], 1)
	binary.BigEndian.PutUint16(data[80:82], 4)
	binary.BigEndian.PutUint16(data[82:84], 1)
	binary.BigEndian.PutUint16(data[84:86], 100)
	binary.BigEndian.PutUint16(data[86:88], 150)

	gpos, err := ParseGPOS(data)
	if err != nil {
		t.Fatalf("ParseGPOS failed: %v", err)
	}

	adjustments := make([]api.Vector, 2)
	adjustments[0] = api.Vector{X: 5, Y: 7}
	gpos.applyLookup(gpos.LookupList.Lookups[0], []int{500, 501}, adjustments)

	if adjustments[1].X != 95 {
		t.Fatalf("expected mark-to-mark X adjustment 95, got %d", adjustments[1].X)
	}
	if adjustments[1].Y != 137 {
		t.Fatalf("expected mark-to-mark Y adjustment 137, got %d", adjustments[1].Y)
	}
}

func TestGPOS_MarkToLigature(t *testing.T) {
	data := make([]byte, 80)

	// MarkToLigaturePos format 1 at 0: mark 501 attaches to ligature 300.
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 12)
	binary.BigEndian.PutUint16(data[4:6], 18)
	binary.BigEndian.PutUint16(data[6:8], 1)
	binary.BigEndian.PutUint16(data[8:10], 24)
	binary.BigEndian.PutUint16(data[10:12], 36)
	putCoverageFormat1(data, 12, 501)
	putCoverageFormat1(data, 18, 300)

	// MarkArray at 24.
	binary.BigEndian.PutUint16(data[24:26], 1)
	binary.BigEndian.PutUint16(data[26:28], 0)
	binary.BigEndian.PutUint16(data[28:30], 6)
	binary.BigEndian.PutUint16(data[30:32], 1)
	binary.BigEndian.PutUint16(data[32:34], 10)
	binary.BigEndian.PutUint16(data[34:36], 20)

	// LigatureArray at 36. Component 0 anchor is (100, 150).
	binary.BigEndian.PutUint16(data[36:38], 1)
	binary.BigEndian.PutUint16(data[38:40], 4)
	binary.BigEndian.PutUint16(data[40:42], 2)
	binary.BigEndian.PutUint16(data[42:44], 6)
	binary.BigEndian.PutUint16(data[44:46], 12)
	binary.BigEndian.PutUint16(data[46:48], 1)
	binary.BigEndian.PutUint16(data[48:50], 100)
	binary.BigEndian.PutUint16(data[50:52], 150)
	binary.BigEndian.PutUint16(data[52:54], 1)
	binary.BigEndian.PutUint16(data[54:56], 200)
	binary.BigEndian.PutUint16(data[56:58], 250)

	gpos := &GPOS{Data: data}
	lookup := &LookupTable{Type: 5, SubtableOffsets: []uint16{0}}
	adjustments := make([]api.Vector, 2)
	gpos.applyLookup(lookup, []int{300, 501}, adjustments)

	if adjustments[1].X != 90 {
		t.Fatalf("expected mark-to-ligature X adjustment 90, got %d", adjustments[1].X)
	}
	if adjustments[1].Y != 130 {
		t.Fatalf("expected mark-to-ligature Y adjustment 130, got %d", adjustments[1].Y)
	}
}

func TestGPOS_MarkToLigatureUsesNonMarkComponentHeuristic(t *testing.T) {
	data := make([]byte, 90)

	// MarkToLigaturePos format 1 at 0: marks 501 and 502 attach to ligature 300.
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 12)
	binary.BigEndian.PutUint16(data[4:6], 20)
	binary.BigEndian.PutUint16(data[6:8], 1)
	binary.BigEndian.PutUint16(data[8:10], 26)
	binary.BigEndian.PutUint16(data[10:12], 50)
	putCoverageFormat1(data, 12, 501, 502)
	putCoverageFormat1(data, 20, 300)

	// MarkArray at 26. Both marks are class 0 with the same anchor.
	binary.BigEndian.PutUint16(data[26:28], 2)
	binary.BigEndian.PutUint16(data[28:30], 0)
	binary.BigEndian.PutUint16(data[30:32], 10)
	binary.BigEndian.PutUint16(data[32:34], 0)
	binary.BigEndian.PutUint16(data[34:36], 16)
	binary.BigEndian.PutUint16(data[36:38], 1)
	binary.BigEndian.PutUint16(data[38:40], 10)
	binary.BigEndian.PutUint16(data[40:42], 20)
	binary.BigEndian.PutUint16(data[42:44], 1)
	binary.BigEndian.PutUint16(data[44:46], 10)
	binary.BigEndian.PutUint16(data[46:48], 20)

	// LigatureArray at 50. Component 0 anchor is (100,150);
	// component 1 anchor is intentionally different.
	binary.BigEndian.PutUint16(data[50:52], 1)
	binary.BigEndian.PutUint16(data[52:54], 4)
	binary.BigEndian.PutUint16(data[54:56], 2)
	binary.BigEndian.PutUint16(data[56:58], 6)
	binary.BigEndian.PutUint16(data[58:60], 12)
	binary.BigEndian.PutUint16(data[60:62], 1)
	binary.BigEndian.PutUint16(data[62:64], 100)
	binary.BigEndian.PutUint16(data[64:66], 150)
	binary.BigEndian.PutUint16(data[66:68], 1)
	binary.BigEndian.PutUint16(data[68:70], 200)
	binary.BigEndian.PutUint16(data[70:72], 250)

	gpos := &GPOS{Data: data, GDEF: makeTestGDEFWithMarks(501, 502)}
	lookup := &LookupTable{Type: 5, SubtableOffsets: []uint16{0}}
	adjustments := make([]api.Vector, 3)
	gpos.applyLookup(lookup, []int{300, 501, 502}, adjustments)

	if adjustments[1].X != 90 || adjustments[1].Y != 130 {
		t.Fatalf("expected first mark to use component 0 anchor, got %+v", adjustments[1])
	}
	if adjustments[2].X != 90 || adjustments[2].Y != 130 {
		t.Fatalf("expected consecutive mark to reuse component 0 anchor, got %+v", adjustments[2])
	}
}

func TestGPOS_MarkFilteringSetFiltersMarks(t *testing.T) {
	data := make([]byte, 80)

	// MarkToBasePos format 1 at 0. Both marks are covered by the lookup.
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 12)
	binary.BigEndian.PutUint16(data[4:6], 20)
	binary.BigEndian.PutUint16(data[6:8], 1)
	binary.BigEndian.PutUint16(data[8:10], 26)
	binary.BigEndian.PutUint16(data[10:12], 48)
	putCoverageFormat1(data, 12, 500, 501)
	putCoverageFormat1(data, 20, 100)

	// MarkArray at 26.
	binary.BigEndian.PutUint16(data[26:28], 2)
	binary.BigEndian.PutUint16(data[28:30], 0)
	binary.BigEndian.PutUint16(data[30:32], 10)
	binary.BigEndian.PutUint16(data[32:34], 0)
	binary.BigEndian.PutUint16(data[34:36], 16)
	binary.BigEndian.PutUint16(data[36:38], 1)
	binary.BigEndian.PutUint16(data[38:40], 10)
	binary.BigEndian.PutUint16(data[40:42], 20)
	binary.BigEndian.PutUint16(data[42:44], 1)
	binary.BigEndian.PutUint16(data[44:46], 30)
	binary.BigEndian.PutUint16(data[46:48], 40)

	// BaseArray at 48.
	binary.BigEndian.PutUint16(data[48:50], 1)
	binary.BigEndian.PutUint16(data[50:52], 4)
	binary.BigEndian.PutUint16(data[52:54], 1)
	binary.BigEndian.PutUint16(data[54:56], 100)
	binary.BigEndian.PutUint16(data[56:58], 100)

	gdefData := make([]byte, 64)
	binary.BigEndian.PutUint32(gdefData[0:4], 0x00010002)
	binary.BigEndian.PutUint16(gdefData[4:6], 20)
	binary.BigEndian.PutUint16(gdefData[12:14], 40)
	binary.BigEndian.PutUint16(gdefData[20:22], 2)
	binary.BigEndian.PutUint16(gdefData[22:24], 2)
	binary.BigEndian.PutUint16(gdefData[24:26], 100)
	binary.BigEndian.PutUint16(gdefData[26:28], 100)
	binary.BigEndian.PutUint16(gdefData[28:30], gdefGlyphClassBase)
	binary.BigEndian.PutUint16(gdefData[30:32], 500)
	binary.BigEndian.PutUint16(gdefData[32:34], 501)
	binary.BigEndian.PutUint16(gdefData[34:36], gdefGlyphClassMark)
	binary.BigEndian.PutUint16(gdefData[40:42], 1)
	binary.BigEndian.PutUint16(gdefData[42:44], 1)
	binary.BigEndian.PutUint32(gdefData[44:48], 8)
	putCoverageFormat1(gdefData, 48, 501)

	gdef, err := ParseGDEF(gdefData)
	if err != nil {
		t.Fatalf("ParseGDEF failed: %v", err)
	}

	gpos := &GPOS{Data: data, GDEF: gdef}
	lookup := &LookupTable{
		Type:             4,
		Flag:             lookupFlagUseMarkFilteringSet,
		SubtableOffsets:  []uint16{0},
		MarkFilteringSet: 0,
	}
	adjustments := make([]api.Vector, 3)
	gpos.applyLookup(lookup, []int{100, 500, 501}, adjustments)

	if adjustments[1] != (api.Vector{}) {
		t.Fatalf("expected filtered mark to remain unadjusted, got %+v", adjustments[1])
	}
	if adjustments[2].X != 70 {
		t.Fatalf("expected allowed mark X adjustment 70, got %d", adjustments[2].X)
	}
	if adjustments[2].Y != 60 {
		t.Fatalf("expected allowed mark Y adjustment 60, got %d", adjustments[2].Y)
	}
}

func TestGPOS_CursivePositioning(t *testing.T) {
	data := make([]byte, 100)

	// GPOS Header
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 0)
	binary.BigEndian.PutUint16(data[4:6], 10)
	binary.BigEndian.PutUint16(data[6:8], 20)
	binary.BigEndian.PutUint16(data[8:10], 30)

	binary.BigEndian.PutUint16(data[10:12], 0)
	binary.BigEndian.PutUint16(data[20:22], 0)

	putLookupList(data, 30, 34)
	putLookupTable(data, 34, 3, 42)

	// CursivePos format 1 at 42. Glyph 200 has an exit anchor; glyph 201 has
	// an entry anchor, so glyph 201 is moved by exit-entry.
	binary.BigEndian.PutUint16(data[42:44], 1)
	binary.BigEndian.PutUint16(data[44:46], 14) // Coverage at 56.
	binary.BigEndian.PutUint16(data[46:48], 2)
	binary.BigEndian.PutUint16(data[48:50], 0)
	binary.BigEndian.PutUint16(data[50:52], 22) // Exit anchor at 64.
	binary.BigEndian.PutUint16(data[52:54], 28) // Entry anchor at 70.
	binary.BigEndian.PutUint16(data[54:56], 0)
	putCoverageFormat1(data, 56, 200, 201)

	binary.BigEndian.PutUint16(data[64:66], 1)
	binary.BigEndian.PutUint16(data[66:68], 300)
	binary.BigEndian.PutUint16(data[68:70], 40)
	binary.BigEndian.PutUint16(data[70:72], 1)
	binary.BigEndian.PutUint16(data[72:74], 30)
	binary.BigEndian.PutUint16(data[74:76], 10)

	gpos, err := ParseGPOS(data)
	if err != nil {
		t.Fatalf("ParseGPOS failed: %v", err)
	}

	adjustments := gpos.Position([]int{200, 201, 202})
	if adjustments[1].X != 270 {
		t.Fatalf("expected cursive X adjustment 270, got %d", adjustments[1].X)
	}
	if adjustments[1].Y != 30 {
		t.Fatalf("expected cursive Y adjustment 30, got %d", adjustments[1].Y)
	}
	if adjustments[2] != (api.Vector{}) {
		t.Fatalf("expected uncovered glyph adjustment to remain zero, got %+v", adjustments[2])
	}
}

func TestGPOS_MarkToBaseSubtractsCumulativeXAdvance(t *testing.T) {
	// MarkToBase: base 100 ('e') anchor (300, 500), mark 500 (acute) anchor (100, 500).
	data := make([]byte, 128)
	binary.BigEndian.PutUint16(data[0:2], 1)    // Format 1
	binary.BigEndian.PutUint16(data[2:4], 12)   // MarkCoverage at 12
	binary.BigEndian.PutUint16(data[4:6], 20)   // BaseCoverage at 20
	binary.BigEndian.PutUint16(data[6:8], 1)    // MarkClassCount
	binary.BigEndian.PutUint16(data[8:10], 28)  // MarkArray at 28
	binary.BigEndian.PutUint16(data[10:12], 44) // BaseArray at 44

	putCoverageFormat1(data, 12, 500)
	putCoverageFormat1(data, 20, 100)

	// MarkArray at 28
	binary.BigEndian.PutUint16(data[28:30], 1)
	binary.BigEndian.PutUint16(data[30:32], 0)
	binary.BigEndian.PutUint16(data[32:34], 6) // anchor at 34
	binary.BigEndian.PutUint16(data[34:36], 1)
	binary.BigEndian.PutUint16(data[36:38], 100)
	binary.BigEndian.PutUint16(data[38:40], 500)

	// BaseArray at 44
	binary.BigEndian.PutUint16(data[44:46], 1)
	binary.BigEndian.PutUint16(data[46:48], 4) // anchor at 48
	binary.BigEndian.PutUint16(data[48:50], 1)
	binary.BigEndian.PutUint16(data[50:52], 300)
	binary.BigEndian.PutUint16(data[52:54], 500)

	// SinglePos at 64: shifts base 100 by XPlacement=+20, XAdvance=-40
	binary.BigEndian.PutUint16(data[64:66], 1)      // Format 1
	binary.BigEndian.PutUint16(data[66:68], 10)     // Coverage at 74
	binary.BigEndian.PutUint16(data[68:70], 0x0005) // XPlacement | XAdvance
	xAdvDelta := int16(-40)
	binary.BigEndian.PutUint16(data[70:72], 20)
	binary.BigEndian.PutUint16(data[72:74], uint16(xAdvDelta))
	putCoverageFormat1(data, 74, 100)

	gpos := &GPOS{
		Data: data,
		GDEF: makeTestGDEFWithMarks(500),
		LookupList: &LookupList{
			Lookups: []*LookupTable{
				{Type: 4, SubtableOffsets: []uint16{0}},
				{Type: 1, SubtableOffsets: []uint16{64}},
			},
		},
	}

	// Case 1: 'e' (adv 600) + acute (adv 0) with MarkToBase only
	pos := []GlyphPosition{
		{XAdvance: 600},
		{XAdvance: 0},
	}
	gpos.applyLookupDetailed(gpos.LookupList.Lookups[0], []int{100, 500}, pos)
	// penX[1] = 600; mark drawn at 600 + XPlacement[1]; markAnchor at 600 + XPlacement[1] + 100 == 300 => XPlacement[1] = -400.
	if pos[1].XPlacement != -400 || pos[1].YPlacement != 0 {
		t.Fatalf("e+acute placement = (%d, %d), want (-400, 0)", pos[1].XPlacement, pos[1].YPlacement)
	}

	// Case 2: MarkToBase followed by SinglePos adjusting base's XPlacement (+20) and XAdvance (-40 -> 560)
	pos2 := []GlyphPosition{
		{XAdvance: 600},
		{XAdvance: 0},
	}
	gpos.PositionDetailedInto([]int{100, 500}, pos2)
	// base drawn at 0+20=20 -> baseAnchor at 320. penX[1] = 560.
	// markAnchor at 560 + XPlacement[1] + 100 == 320 => XPlacement[1] = -340.
	if pos2[0].XAdvance != 560 || pos2[0].XPlacement != 20 {
		t.Fatalf("base pos = %+v, want XPlacement=20 XAdvance=560", pos2[0])
	}
	if pos2[1].XPlacement != -340 || pos2[1].YPlacement != 0 {
		t.Fatalf("e+acute after base SinglePos = (%d, %d), want (-340, 0)", pos2[1].XPlacement, pos2[1].YPlacement)
	}
}

func TestGPOS_MarkToBaseStopsAtFirstUnmatchedBase(t *testing.T) {
	data := make([]byte, 80)
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 12)
	binary.BigEndian.PutUint16(data[4:6], 20)
	binary.BigEndian.PutUint16(data[6:8], 1)
	binary.BigEndian.PutUint16(data[8:10], 28)
	binary.BigEndian.PutUint16(data[10:12], 44)
	putCoverageFormat1(data, 12, 500)
	putCoverageFormat1(data, 20, 100) // Only glyph 100 is covered as a base; 200 is NOT.

	binary.BigEndian.PutUint16(data[28:30], 1)
	binary.BigEndian.PutUint16(data[30:32], 0)
	binary.BigEndian.PutUint16(data[32:34], 6)
	binary.BigEndian.PutUint16(data[34:36], 1)
	binary.BigEndian.PutUint16(data[36:38], 10)
	binary.BigEndian.PutUint16(data[38:40], 20)

	binary.BigEndian.PutUint16(data[44:46], 1)
	binary.BigEndian.PutUint16(data[46:48], 4)
	binary.BigEndian.PutUint16(data[48:50], 1)
	binary.BigEndian.PutUint16(data[50:52], 100)
	binary.BigEndian.PutUint16(data[52:54], 150)

	lookup := &LookupTable{Type: 4, SubtableOffsets: []uint16{0}}

	// Test both with GDEF and without GDEF: mark 500 follows unmatched base 200,
	// so it must NOT skip across 200 to attach to earlier base 100.
	gdefWithBases := &GDEF{
		GlyphClassDef: &ClassDefFormat2{
			Ranges: []ClassRangeRecord{
				{Start: 100, End: 100, Class: gdefGlyphClassBase},
				{Start: 200, End: 200, Class: gdefGlyphClassBase},
				{Start: 500, End: 500, Class: gdefGlyphClassMark},
			},
		},
	}
	for name, gdef := range map[string]*GDEF{"withGDEF": gdefWithBases, "withoutGDEF": nil} {
		t.Run(name, func(t *testing.T) {
			gpos := &GPOS{Data: data, GDEF: gdef}
			pos := []GlyphPosition{{XAdvance: 500}, {XAdvance: 400}, {XAdvance: 0}}
			gpos.applyLookupDetailed(lookup, []int{100, 200, 500}, pos)
			if pos[2].XPlacement != 0 || pos[2].YPlacement != 0 {
				t.Fatalf("mark skipped across unmatched base 200: got (%d, %d), want (0, 0)", pos[2].XPlacement, pos[2].YPlacement)
			}
		})
	}
}

func TestGPOS_VietnameseStackedMarksMarkToBaseAndMarkToMark(t *testing.T) {
	// Vietnamese 'a' (100, adv 550) + circumflex (500, adv 0) + acute (501, adv 0):
	// Lookup 0 (Type 4 MarkToBase):
	//   'a' anchor = (275, 520), circumflex anchor = (150, 520), acute anchor = (80, 520)
	// Lookup 1 (Type 6 MarkToMark):
	//   circumflex mark2Anchor = (150, 720), acute mark1Anchor = (80, 520)
	data := make([]byte, 200)

	// MarkToBase at 0
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 12)   // MarkCoverage at 12
	binary.BigEndian.PutUint16(data[4:6], 20)   // BaseCoverage at 20
	binary.BigEndian.PutUint16(data[6:8], 1)    // MarkClassCount
	binary.BigEndian.PutUint16(data[8:10], 28)  // MarkArray at 28
	binary.BigEndian.PutUint16(data[10:12], 54) // BaseArray at 54
	putCoverageFormat1(data, 12, 500, 501)
	putCoverageFormat1(data, 20, 100)

	// MarkArray at 28: 2 marks
	binary.BigEndian.PutUint16(data[28:30], 2)
	binary.BigEndian.PutUint16(data[30:32], 0)
	binary.BigEndian.PutUint16(data[32:34], 10) // 500 anchor at 38
	binary.BigEndian.PutUint16(data[34:36], 0)
	binary.BigEndian.PutUint16(data[36:38], 16) // 501 anchor at 44
	binary.BigEndian.PutUint16(data[38:40], 1)
	binary.BigEndian.PutUint16(data[40:42], 150)
	binary.BigEndian.PutUint16(data[42:44], 520)
	binary.BigEndian.PutUint16(data[44:46], 1)
	binary.BigEndian.PutUint16(data[46:48], 80)
	binary.BigEndian.PutUint16(data[48:50], 520)

	// BaseArray at 54: 1 base
	binary.BigEndian.PutUint16(data[54:56], 1)
	binary.BigEndian.PutUint16(data[56:58], 4) // anchor at 58
	binary.BigEndian.PutUint16(data[58:60], 1)
	binary.BigEndian.PutUint16(data[60:62], 275)
	binary.BigEndian.PutUint16(data[62:64], 520)

	// MarkToMark at 80
	const mkmk = 80
	binary.BigEndian.PutUint16(data[mkmk:mkmk+2], 1)
	binary.BigEndian.PutUint16(data[mkmk+2:mkmk+4], 12)   // Mark1Coverage at 92
	binary.BigEndian.PutUint16(data[mkmk+4:mkmk+6], 20)   // Mark2Coverage at 100
	binary.BigEndian.PutUint16(data[mkmk+6:mkmk+8], 1)    // MarkClassCount
	binary.BigEndian.PutUint16(data[mkmk+8:mkmk+10], 28)  // Mark1Array at 108
	binary.BigEndian.PutUint16(data[mkmk+10:mkmk+12], 44) // Mark2Array at 124
	putCoverageFormat1(data, 92, 501)
	putCoverageFormat1(data, 100, 500)

	// Mark1Array at 108: acute (80, 520)
	binary.BigEndian.PutUint16(data[108:110], 1)
	binary.BigEndian.PutUint16(data[110:112], 0)
	binary.BigEndian.PutUint16(data[112:114], 6) // anchor at 114
	binary.BigEndian.PutUint16(data[114:116], 1)
	binary.BigEndian.PutUint16(data[116:118], 80)
	binary.BigEndian.PutUint16(data[118:120], 520)

	// Mark2Array at 124: circumflex top (150, 720)
	binary.BigEndian.PutUint16(data[124:126], 1)
	binary.BigEndian.PutUint16(data[126:128], 4) // anchor at 128
	binary.BigEndian.PutUint16(data[128:130], 1)
	binary.BigEndian.PutUint16(data[130:132], 150)
	binary.BigEndian.PutUint16(data[132:134], 720)

	gpos := &GPOS{
		Data: data,
		GDEF: &GDEF{
			GlyphClassDef: &ClassDefFormat2{
				Ranges: []ClassRangeRecord{
					{Start: 100, End: 100, Class: gdefGlyphClassBase},
					{Start: 500, End: 501, Class: gdefGlyphClassMark},
				},
			},
		},
		LookupList: &LookupList{
			Lookups: []*LookupTable{
				{Type: 4, SubtableOffsets: []uint16{0}},
				{Type: 6, SubtableOffsets: []uint16{mkmk}},
			},
		},
	}

	// Zero-advance marks
	pos := []GlyphPosition{
		{XAdvance: 550},
		{XAdvance: 0},
		{XAdvance: 0},
	}
	gpos.PositionDetailedInto([]int{100, 500, 501}, pos)
	if pos[1].XPlacement != -425 || pos[1].YPlacement != 0 {
		t.Fatalf("circumflex placement = (%d, %d), want (-425, 0)", pos[1].XPlacement, pos[1].YPlacement)
	}
	if pos[2].XPlacement != -355 || pos[2].YPlacement != 200 {
		t.Fatalf("acute stacked placement = (%d, %d), want (-355, 200)", pos[2].XPlacement, pos[2].YPlacement)
	}

	// Non-zero intermediate mark advance (100): acute must subtract both 550 and 100.
	posNonZero := []GlyphPosition{
		{XAdvance: 550},
		{XAdvance: 100},
		{XAdvance: 0},
	}
	gpos.PositionDetailedInto([]int{100, 500, 501}, posNonZero)
	if posNonZero[1].XPlacement != -425 || posNonZero[1].YPlacement != 0 {
		t.Fatalf("non-zero-adv circumflex placement = (%d, %d), want (-425, 0)", posNonZero[1].XPlacement, posNonZero[1].YPlacement)
	}
	if posNonZero[2].XPlacement != -455 || posNonZero[2].YPlacement != 200 {
		t.Fatalf("non-zero-adv acute placement = (%d, %d), want (-455, 200)", posNonZero[2].XPlacement, posNonZero[2].YPlacement)
	}

	// MarkToMark barrier check: [a(100), circumflex(500), b(101), acute(501)]
	// acute follows base 101 (unmatched), must NOT cross base 101 to attach to circumflex 500.
	posBarrier := []GlyphPosition{
		{XAdvance: 550},
		{XAdvance: 0},
		{XAdvance: 500},
		{XAdvance: 0},
	}
	gpos.PositionDetailedInto([]int{100, 500, 101, 501}, posBarrier)
	if posBarrier[3].XPlacement != 0 || posBarrier[3].YPlacement != 0 {
		t.Fatalf("mark2 crossed base barrier: got (%d, %d), want (0, 0)", posBarrier[3].XPlacement, posBarrier[3].YPlacement)
	}
}

func TestGPOS_MarkToLigatureSubtractsXAdvanceAndStopsAtBarrier(t *testing.T) {
	data := make([]byte, 80)
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 12)
	binary.BigEndian.PutUint16(data[4:6], 18)
	binary.BigEndian.PutUint16(data[6:8], 1)
	binary.BigEndian.PutUint16(data[8:10], 24)
	binary.BigEndian.PutUint16(data[10:12], 36)
	putCoverageFormat1(data, 12, 501)
	putCoverageFormat1(data, 18, 300)

	// MarkArray at 24: anchor (10, 20)
	binary.BigEndian.PutUint16(data[24:26], 1)
	binary.BigEndian.PutUint16(data[26:28], 0)
	binary.BigEndian.PutUint16(data[28:30], 6)
	binary.BigEndian.PutUint16(data[30:32], 1)
	binary.BigEndian.PutUint16(data[32:34], 10)
	binary.BigEndian.PutUint16(data[34:36], 20)

	// LigatureArray at 36: component 0 anchor (100, 150)
	binary.BigEndian.PutUint16(data[36:38], 1)
	binary.BigEndian.PutUint16(data[38:40], 4)
	binary.BigEndian.PutUint16(data[40:42], 1)
	binary.BigEndian.PutUint16(data[42:44], 4)
	binary.BigEndian.PutUint16(data[44:46], 1)
	binary.BigEndian.PutUint16(data[46:48], 100)
	binary.BigEndian.PutUint16(data[48:50], 150)

	gpos := &GPOS{Data: data, GDEF: makeTestGDEFWithMarks(501)}
	lookup := &LookupTable{Type: 5, SubtableOffsets: []uint16{0}}

	pos := []GlyphPosition{{XAdvance: 900}, {XAdvance: 0}}
	gpos.applyLookupDetailed(lookup, []int{300, 501}, pos)
	// (100 - 10) - 900 = -810, (150 - 20) = 130
	if pos[1].XPlacement != -810 || pos[1].YPlacement != 130 {
		t.Fatalf("mark-to-ligature placement = (%d, %d), want (-810, 130)", pos[1].XPlacement, pos[1].YPlacement)
	}

	// Intervening non-mark 200 blocks attachment to ligature 300.
	posBlocked := []GlyphPosition{{XAdvance: 900}, {XAdvance: 400}, {XAdvance: 0}}
	gpos.applyLookupDetailed(lookup, []int{300, 200, 501}, posBlocked)
	if posBlocked[2].XPlacement != 0 || posBlocked[2].YPlacement != 0 {
		t.Fatalf("mark-to-ligature crossed unmatched base 200: got (%d, %d), want (0, 0)", posBlocked[2].XPlacement, posBlocked[2].YPlacement)
	}
}

func TestGPOS_ContextPosFormats123(t *testing.T) {
	data := make([]byte, 320)

	// Nested Lookup 0: SinglePosFormat2 at 0: glyph 10 -> XPlacement=+15, glyph 20 -> XAdvance=-25
	binary.BigEndian.PutUint16(data[0:2], 2)
	binary.BigEndian.PutUint16(data[2:4], 16)
	binary.BigEndian.PutUint16(data[4:6], 0x0005)
	binary.BigEndian.PutUint16(data[6:8], 2)
	binary.BigEndian.PutUint16(data[8:10], 15)
	binary.BigEndian.PutUint16(data[10:12], 0)
	binary.BigEndian.PutUint16(data[12:14], 0)
	neg25 := int16(-25)
	binary.BigEndian.PutUint16(data[14:16], uint16(neg25))
	putCoverageFormat1(data, 16, 10, 20)

	// Nested Lookup 1: PairPos Format 1 at 32: (10, 20) -> XAdvance1=-40
	binary.BigEndian.PutUint16(data[32:34], 1)
	binary.BigEndian.PutUint16(data[34:36], 12) // cov at 44
	binary.BigEndian.PutUint16(data[36:38], 0x0004)
	binary.BigEndian.PutUint16(data[38:40], 0)
	binary.BigEndian.PutUint16(data[40:42], 1)
	binary.BigEndian.PutUint16(data[42:44], 18) // PairSet at 50
	putCoverageFormat1(data, 44, 10)
	binary.BigEndian.PutUint16(data[50:52], 1)
	binary.BigEndian.PutUint16(data[52:54], 20)
	neg40 := int16(-40)
	binary.BigEndian.PutUint16(data[54:56], uint16(neg40))

	// ContextPos Format 1 at 64: input [10, 20] -> apply Lookup 0 at seq=0 and seq=1
	const f1 = 64
	binary.BigEndian.PutUint16(data[f1:f1+2], 1)
	binary.BigEndian.PutUint16(data[f1+2:f1+4], 8)  // cov at 72
	binary.BigEndian.PutUint16(data[f1+4:f1+6], 1)  // posRuleSetCount=1
	binary.BigEndian.PutUint16(data[f1+6:f1+8], 14) // PosRuleSet at 78
	putCoverageFormat1(data, 72, 10)
	binary.BigEndian.PutUint16(data[78:80], 1)
	binary.BigEndian.PutUint16(data[80:82], 4) // PosRule at 82
	binary.BigEndian.PutUint16(data[82:84], 2) // glyphCount=2
	binary.BigEndian.PutUint16(data[84:86], 2) // posCount=2
	binary.BigEndian.PutUint16(data[86:88], 20)
	binary.BigEndian.PutUint16(data[88:90], 0)
	binary.BigEndian.PutUint16(data[90:92], 0)
	binary.BigEndian.PutUint16(data[92:94], 1)
	binary.BigEndian.PutUint16(data[94:96], 0)

	// ContextPos Format 2 at 112: NULL ClassDef (all class 0), cov [10], rule [0, 0] -> PairPos L1 at seq=0
	const f2 = 112
	binary.BigEndian.PutUint16(data[f2:f2+2], 2)
	binary.BigEndian.PutUint16(data[f2+2:f2+4], 10)  // cov at 122
	binary.BigEndian.PutUint16(data[f2+4:f2+6], 0)   // NULL ClassDef -> class 0
	binary.BigEndian.PutUint16(data[f2+6:f2+8], 1)   // posClassSetCount=1
	binary.BigEndian.PutUint16(data[f2+8:f2+10], 16) // PosClassSet at 128
	putCoverageFormat1(data, 122, 10)
	binary.BigEndian.PutUint16(data[128:130], 1)
	binary.BigEndian.PutUint16(data[130:132], 4) // PosClassRule at 132
	binary.BigEndian.PutUint16(data[132:134], 2)
	binary.BigEndian.PutUint16(data[134:136], 1)
	binary.BigEndian.PutUint16(data[136:138], 0)
	binary.BigEndian.PutUint16(data[138:140], 0)
	binary.BigEndian.PutUint16(data[140:142], 1)

	// ContextPos Format 3 multi-subtable:
	// Subtable 0 (at 160): IGNORE rule for [10, 20, 30] (posCount=0)
	// Subtable 1 (at 192): [10, 20] -> SinglePos L0 at seq=0
	const f3a = 160
	binary.BigEndian.PutUint16(data[f3a:f3a+2], 3)
	binary.BigEndian.PutUint16(data[f3a+2:f3a+4], 3)
	binary.BigEndian.PutUint16(data[f3a+4:f3a+6], 0)
	binary.BigEndian.PutUint16(data[f3a+6:f3a+8], 12)
	binary.BigEndian.PutUint16(data[f3a+8:f3a+10], 18)
	binary.BigEndian.PutUint16(data[f3a+10:f3a+12], 24)
	putCoverageFormat1(data, 172, 10)
	putCoverageFormat1(data, 178, 20)
	putCoverageFormat1(data, 184, 30)

	const f3b = 192
	binary.BigEndian.PutUint16(data[f3b:f3b+2], 3)
	binary.BigEndian.PutUint16(data[f3b+2:f3b+4], 2)
	binary.BigEndian.PutUint16(data[f3b+4:f3b+6], 1)
	binary.BigEndian.PutUint16(data[f3b+6:f3b+8], 14)
	binary.BigEndian.PutUint16(data[f3b+8:f3b+10], 20)
	binary.BigEndian.PutUint16(data[f3b+10:f3b+12], 0)
	binary.BigEndian.PutUint16(data[f3b+12:f3b+14], 0)
	putCoverageFormat1(data, 206, 10)
	putCoverageFormat1(data, 212, 20)

	l0 := &LookupTable{Type: 1, SubtableOffsets: []uint16{0}}
	l1 := &LookupTable{Type: 2, SubtableOffsets: []uint16{32}}
	lF1 := &LookupTable{Type: 7, SubtableOffsets: []uint16{f1}}
	lF2 := &LookupTable{Type: 7, SubtableOffsets: []uint16{f2}}
	lF3 := &LookupTable{Type: 7, SubtableOffsets: []uint16{f3a, f3b}}

	gpos := &GPOS{
		Data: data,
		LookupList: &LookupList{
			Lookups: []*LookupTable{l0, l1, lF1, lF2, lF3},
		},
	}

	pos1 := make([]GlyphPosition, 4)
	gpos.applyLookupDetailed(lF1, []int{10, 20, 10, 30}, pos1)
	if pos1[0].XPlacement != 15 || pos1[1].XAdvance != -25 || pos1[2] != (GlyphPosition{}) {
		t.Fatalf("ContextPos Format 1 got %+v", pos1)
	}

	pos2 := make([]GlyphPosition, 2)
	gpos.applyLookupDetailed(lF2, []int{10, 20}, pos2)
	if pos2[0].XAdvance != -40 {
		t.Fatalf("ContextPos Format 2 got %+v, want XAdvance=-40 on glyph 0", pos2)
	}

	pos3a := make([]GlyphPosition, 3)
	gpos.applyLookupDetailed(lF3, []int{10, 20, 30}, pos3a)
	if pos3a[0] != (GlyphPosition{}) {
		t.Fatalf("ContextPos Format 3 ignore rule failed: got %+v", pos3a)
	}
	pos3b := make([]GlyphPosition, 3)
	gpos.applyLookupDetailed(lF3, []int{10, 20, 40}, pos3b)
	if pos3b[0].XPlacement != 15 {
		t.Fatalf("ContextPos Format 3 second subtable failed: got %+v", pos3b)
	}
}

func TestGPOS_ChainingContextPosFormats123AndExtension(t *testing.T) {
	data := make([]byte, 400)

	// Nested Lookup 0: SinglePos at 0: glyph 30 -> XPlacement=+50
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 8) // cov at 8
	binary.BigEndian.PutUint16(data[4:6], 0x0001)
	binary.BigEndian.PutUint16(data[6:8], 50)
	putCoverageFormat1(data, 8, 30)

	// Nested Lookup 1: MarkToBase at 16: base 10 anchor (300, 500), mark 500 anchor (100, 500)
	const m2b = 16
	binary.BigEndian.PutUint16(data[m2b:m2b+2], 1)
	binary.BigEndian.PutUint16(data[m2b+2:m2b+4], 12)
	binary.BigEndian.PutUint16(data[m2b+4:m2b+6], 18)
	binary.BigEndian.PutUint16(data[m2b+6:m2b+8], 1)
	binary.BigEndian.PutUint16(data[m2b+8:m2b+10], 24)
	binary.BigEndian.PutUint16(data[m2b+10:m2b+12], 36)
	putCoverageFormat1(data, 28, 500)
	putCoverageFormat1(data, 34, 10)
	binary.BigEndian.PutUint16(data[40:42], 1)
	binary.BigEndian.PutUint16(data[42:44], 0)
	binary.BigEndian.PutUint16(data[44:46], 6)
	binary.BigEndian.PutUint16(data[46:48], 1)
	binary.BigEndian.PutUint16(data[48:50], 100)
	binary.BigEndian.PutUint16(data[50:52], 500)
	binary.BigEndian.PutUint16(data[52:54], 1)
	binary.BigEndian.PutUint16(data[54:56], 4)
	binary.BigEndian.PutUint16(data[56:58], 1)
	binary.BigEndian.PutUint16(data[58:60], 300)
	binary.BigEndian.PutUint16(data[60:62], 500)

	// ChainingContextPos Format 1 at 80: reversed backtrack [20, 10] + input [30] + lookahead [40] -> L0
	const f1 = 80
	binary.BigEndian.PutUint16(data[f1:f1+2], 1)
	binary.BigEndian.PutUint16(data[f1+2:f1+4], 8)
	binary.BigEndian.PutUint16(data[f1+4:f1+6], 1)
	binary.BigEndian.PutUint16(data[f1+6:f1+8], 14)
	putCoverageFormat1(data, 88, 30)
	binary.BigEndian.PutUint16(data[94:96], 1)
	binary.BigEndian.PutUint16(data[96:98], 4)
	binary.BigEndian.PutUint16(data[98:100], 2)
	binary.BigEndian.PutUint16(data[100:102], 20)
	binary.BigEndian.PutUint16(data[102:104], 10)
	binary.BigEndian.PutUint16(data[104:106], 1)
	binary.BigEndian.PutUint16(data[106:108], 1)
	binary.BigEndian.PutUint16(data[108:110], 40)
	binary.BigEndian.PutUint16(data[110:112], 1)
	binary.BigEndian.PutUint16(data[112:114], 0)
	binary.BigEndian.PutUint16(data[114:116], 0)

	// ChainingContextPos Format 2 at 140: NULL ClassDefs -> class 0, with IgnoreMarks flag
	const f2 = 140
	binary.BigEndian.PutUint16(data[f2:f2+2], 2)
	binary.BigEndian.PutUint16(data[f2+2:f2+4], 14)
	binary.BigEndian.PutUint16(data[f2+4:f2+6], 0)
	binary.BigEndian.PutUint16(data[f2+6:f2+8], 0)
	binary.BigEndian.PutUint16(data[f2+8:f2+10], 0)
	binary.BigEndian.PutUint16(data[f2+10:f2+12], 1)
	binary.BigEndian.PutUint16(data[f2+12:f2+14], 20)
	putCoverageFormat1(data, 154, 30)
	binary.BigEndian.PutUint16(data[160:162], 1)
	binary.BigEndian.PutUint16(data[162:164], 4)
	binary.BigEndian.PutUint16(data[164:166], 1)
	binary.BigEndian.PutUint16(data[166:168], 0)
	binary.BigEndian.PutUint16(data[168:170], 1)
	binary.BigEndian.PutUint16(data[170:172], 1)
	binary.BigEndian.PutUint16(data[172:174], 0)
	binary.BigEndian.PutUint16(data[174:176], 1)
	binary.BigEndian.PutUint16(data[176:178], 0)
	binary.BigEndian.PutUint16(data[178:180], 0)

	// ChainingContextPos Format 3 at 200: backtrack [10], input [500] -> MarkToBase L1
	const f3 = 200
	binary.BigEndian.PutUint16(data[f3:f3+2], 3)
	binary.BigEndian.PutUint16(data[f3+2:f3+4], 1)
	binary.BigEndian.PutUint16(data[f3+4:f3+6], 18)
	binary.BigEndian.PutUint16(data[f3+6:f3+8], 1)
	binary.BigEndian.PutUint16(data[f3+8:f3+10], 24)
	binary.BigEndian.PutUint16(data[f3+10:f3+12], 0)
	binary.BigEndian.PutUint16(data[f3+12:f3+14], 1)
	binary.BigEndian.PutUint16(data[f3+14:f3+16], 0)
	binary.BigEndian.PutUint16(data[f3+16:f3+18], 1)
	putCoverageFormat1(data, 218, 10)
	putCoverageFormat1(data, 224, 500)

	// ExtensionPos (Type 9) at 260 wrapping ChainingContextPos Format 3 at 272
	const extOff = 260
	const f3Copy = 272
	copy(data[f3Copy:f3Copy+32], data[f3:f3+32])
	binary.BigEndian.PutUint16(data[extOff:extOff+2], 1)
	binary.BigEndian.PutUint16(data[extOff+2:extOff+4], 8)
	binary.BigEndian.PutUint32(data[extOff+4:extOff+8], uint32(f3Copy-extOff))

	l0 := &LookupTable{Type: 1, SubtableOffsets: []uint16{0}}
	l1 := &LookupTable{Type: 4, SubtableOffsets: []uint16{m2b}}
	lF1 := &LookupTable{Type: 8, SubtableOffsets: []uint16{f1}}
	lF2 := &LookupTable{Type: 8, Flag: lookupFlagIgnoreMarks, SubtableOffsets: []uint16{f2}}
	lF3 := &LookupTable{Type: 8, SubtableOffsets: []uint16{f3}}
	lExt := &LookupTable{Type: 9, SubtableOffsets: []uint16{extOff}}

	gpos := &GPOS{
		Data: data,
		GDEF: makeTestGDEFWithMarks(500),
		LookupList: &LookupList{
			Lookups: []*LookupTable{l0, l1, lF1, lF2, lF3, lExt},
		},
	}

	posMatch := make([]GlyphPosition, 4)
	gpos.applyLookupDetailed(lF1, []int{10, 20, 30, 40}, posMatch)
	if posMatch[2].XPlacement != 50 {
		t.Fatalf("ChainingContextPos Format 1 match got %+v, want XPlacement=50 on glyph 2", posMatch)
	}
	posNoMatch := make([]GlyphPosition, 4)
	gpos.applyLookupDetailed(lF1, []int{20, 10, 30, 40}, posNoMatch)
	if posNoMatch[2].XPlacement != 0 {
		t.Fatalf("ChainingContextPos Format 1 wrong backtrack order should not match: %+v", posNoMatch)
	}

	posF2 := make([]GlyphPosition, 5)
	gpos.applyLookupDetailed(lF2, []int{10, 500, 30, 500, 40}, posF2)
	if posF2[2].XPlacement != 50 {
		t.Fatalf("ChainingContextPos Format 2 with IgnoreMarks got %+v, want XPlacement=50 on glyph 2", posF2)
	}

	posExt := []GlyphPosition{{XAdvance: 600}, {XAdvance: 0}}
	gpos.applyLookupDetailed(lExt, []int{10, 500}, posExt)
	if posExt[1].XPlacement != -400 || posExt[1].YPlacement != 0 {
		t.Fatalf("Extension->ChainingContextPos->MarkToBase got (%d, %d), want (-400, 0)", posExt[1].XPlacement, posExt[1].YPlacement)
	}
}
