package layout

import (
	"encoding/binary"
	"fmt"
	"github.com/dh-kam/freetype-go/api"
)

// GPOS represents the Glyph Positioning table.
type GPOS struct {
	VersionMajor uint16
	VersionMinor uint16
	ScriptList   *ScriptList
	FeatureList  *FeatureList
	LookupList   *LookupList
	GDEF         *GDEF
	Data         []byte
}

// ParseGPOS parses the GPOS table.
func ParseGPOS(data []byte) (*GPOS, error) {
	if len(data) < 10 {
		return nil, fmt.Errorf("GPOS table too short")
	}

	major := binary.BigEndian.Uint16(data[0:2])
	minor := binary.BigEndian.Uint16(data[2:4])
	scriptListOff := binary.BigEndian.Uint16(data[4:6])
	featureListOff := binary.BigEndian.Uint16(data[6:8])
	lookupListOff := binary.BigEndian.Uint16(data[8:10])

	gpos := &GPOS{
		VersionMajor: major,
		VersionMinor: minor,
		Data:         data,
	}

	var err error
	gpos.ScriptList, err = ParseScriptList(data, scriptListOff)
	if err != nil {
		return nil, fmt.Errorf("failed to parse GPOS ScriptList: %v", err)
	}
	gpos.FeatureList, err = ParseFeatureList(data, featureListOff)
	if err != nil {
		return nil, fmt.Errorf("failed to parse GPOS FeatureList: %v", err)
	}
	gpos.LookupList, err = ParseLookupList(data, lookupListOff)
	if err != nil {
		return nil, fmt.Errorf("failed to parse GPOS LookupList: %v", err)
	}

	return gpos, nil
}

// GlyphPosition holds separate placement offsets and advance deltas for a positioned glyph.
type GlyphPosition struct {
	XPlacement int32
	YPlacement int32
	XAdvance   int32
	YAdvance   int32
}

func glyphPositionsToVectors(positions []GlyphPosition) []api.Vector {
	adjustments := make([]api.Vector, len(positions))
	for i, p := range positions {
		adjustments[i] = api.Vector{
			X: p.XPlacement + p.XAdvance,
			Y: p.YPlacement + p.YAdvance,
		}
	}
	return adjustments
}

func syncPositionsToAdjustments(positions []GlyphPosition, adjustments []api.Vector) {
	for i := range adjustments {
		adjustments[i].X = positions[i].XPlacement + positions[i].XAdvance
		adjustments[i].Y = positions[i].YPlacement + positions[i].YAdvance
	}
}

func adjustmentsToGlyphPositions(adjustments []api.Vector) []GlyphPosition {
	positions := make([]GlyphPosition, len(adjustments))
	for i, adj := range adjustments {
		positions[i].XPlacement = adj.X
		positions[i].YPlacement = adj.Y
	}
	return positions
}

func (g *GPOS) Position(glyphs []int) []api.Vector {
	return glyphPositionsToVectors(g.PositionDetailed(glyphs))
}

func (g *GPOS) PositionDetailed(glyphs []int) []GlyphPosition {
	if g.LookupList == nil {
		return make([]GlyphPosition, len(glyphs))
	}
	// If we have features, apply them. Otherwise apply all lookups for simple cases.
	if g.FeatureList != nil && len(g.FeatureList.Features) > 0 {
		return g.PositionFeaturesDetailed(glyphs, defaultFeatureIndices(g.ScriptList, g.FeatureList, g.Data))
	}

	positions := make([]GlyphPosition, len(glyphs))
	for _, lookup := range g.LookupList.Lookups {
		g.applyLookupDetailed(lookup, glyphs, positions)
	}
	return positions
}

// PositionDefaultDetailed applies only the standard OpenType default-on horizontal GPOS features
// (plus any LangSys RequiredFeatureIndex), keeping placement offsets separate from advance deltas.
func (g *GPOS) PositionDefaultDetailed(glyphs []int) []GlyphPosition {
	return g.PositionDefaultDetailedForScript(glyphs, 0)
}

// PositionDefaultDetailedForScript applies default-on horizontal GPOS features selected
// for scriptTag (falling back to DFLT/dflt when scriptTag is absent or 0).
func (g *GPOS) PositionDefaultDetailedForScript(glyphs []int, scriptTag uint32) []GlyphPosition {
	if g.LookupList == nil {
		return make([]GlyphPosition, len(glyphs))
	}
	if g.FeatureList != nil && len(g.FeatureList.Features) > 0 {
		return g.PositionFeaturesDetailed(glyphs, defaultShapingFeatureIndicesForScript(g.ScriptList, g.FeatureList, g.Data, scriptTag, isDefaultGPOSFeatureTag))
	}
	return make([]GlyphPosition, len(glyphs))
}

// HasKernFeatureForScript reports whether the GPOS table activates a non-empty
// horizontal 'kern' feature for scriptTag (or its DFLT fallback).
func (g *GPOS) HasKernFeatureForScript(scriptTag uint32) bool {
	if g == nil || g.LookupList == nil || g.FeatureList == nil || len(g.FeatureList.Features) == 0 {
		return false
	}
	const tagKern uint32 = 0x6b65726e
	indices := defaultShapingFeatureIndicesForScript(g.ScriptList, g.FeatureList, g.Data, scriptTag, isDefaultGPOSFeatureTag)
	for _, fIdx := range indices {
		if fIdx < 0 || fIdx >= len(g.FeatureList.Features) {
			continue
		}
		if g.FeatureList.Features[fIdx].Tag != tagKern {
			continue
		}
		if len(g.FeatureList.GetFeatureLookups(g.Data, fIdx)) > 0 {
			return true
		}
	}
	return false
}

func (g *GPOS) PositionFeatures(glyphs []int, featureIndices []int) []api.Vector {
	return glyphPositionsToVectors(g.PositionFeaturesDetailed(glyphs, featureIndices))
}

func (g *GPOS) PositionFeaturesDetailed(glyphs []int, featureIndices []int) []GlyphPosition {
	positions := make([]GlyphPosition, len(glyphs))
	if g.LookupList == nil || g.FeatureList == nil {
		return positions
	}

	activeLookups := make(map[int]bool)
	for _, fIdx := range featureIndices {
		lIndices := g.FeatureList.GetFeatureLookups(g.Data, fIdx)
		for _, lIdx := range lIndices {
			activeLookups[int(lIdx)] = true
		}
	}

	for i, lookup := range g.LookupList.Lookups {
		if activeLookups[i] {
			g.applyLookupDetailed(lookup, glyphs, positions)
		}
	}

	return positions
}

func (g *GPOS) applyLookup(lookup *LookupTable, glyphs []int, adjustments []api.Vector) {
	positions := adjustmentsToGlyphPositions(adjustments)
	g.applyLookupDetailed(lookup, glyphs, positions)
	syncPositionsToAdjustments(positions, adjustments)
}

func (g *GPOS) applyLookupDetailed(lookup *LookupTable, glyphs []int, positions []GlyphPosition) {
	if lookup == nil {
		return
	}
	switch lookup.Type {
	case 1: // Single Adjustment
		g.applySinglePosDetailed(lookup, glyphs, positions)
	case 2: // Pair Adjustment
		g.applyPairAdjDetailed(lookup, glyphs, positions)
	case 3: // Cursive Attachment
		g.applyCursivePosDetailed(lookup, glyphs, positions)
	case 4: // Mark-to-Base
		g.applyMarkToBasePosDetailed(lookup, glyphs, positions)
	case 5: // Mark-to-Ligature
		g.applyMarkToLigaturePosDetailed(lookup, glyphs, positions)
	case 6: // Mark-to-Mark
		g.applyMarkToMarkPosDetailed(lookup, glyphs, positions)
	case 9: // Extension Positioning
		g.applyExtensionPosDetailed(lookup, glyphs, positions)
	default:
		// Unsupported
	}
}

func (g *GPOS) applyCursivePos(lookup *LookupTable, glyphs []int, adjustments []api.Vector) {
	positions := adjustmentsToGlyphPositions(adjustments)
	g.applyCursivePosDetailed(lookup, glyphs, positions)
	syncPositionsToAdjustments(positions, adjustments)
}

func (g *GPOS) applyCursivePosDetailed(lookup *LookupTable, glyphs []int, positions []GlyphPosition) {
	for _, off := range lookup.getSubtableOffsets() {
		if !hasBytesAt(g.Data, off, 6) {
			continue
		}
		d := g.Data[off:]
		format := binary.BigEndian.Uint16(d[0:2])
		if format != 1 {
			continue
		}

		coverageOffset, ok := resolveOffset(off, binary.BigEndian.Uint16(d[2:4]))
		if !ok {
			continue
		}
		coverage, err := parseCoverage(g.Data, coverageOffset)
		if err != nil {
			continue
		}

		entryExitCount := binary.BigEndian.Uint16(d[4:6])
		if !hasBytesAt(g.Data, off, 6+int(entryExitCount)*4) {
			continue
		}

		for i := 0; i < len(glyphs); i++ {
			if lookupIgnoresGlyph(g.GDEF, lookup, glyphs[i]) {
				continue
			}
			prevGlyphIndex := prevLookupGlyphIndex(g.GDEF, lookup, glyphs, i-1)
			if prevGlyphIndex < 0 {
				continue
			}
			prevIndex := coverage.GetIndex(glyphs[prevGlyphIndex])
			currIndex := coverage.GetIndex(glyphs[i])
			if prevIndex < 0 || prevIndex >= int(entryExitCount) || currIndex < 0 || currIndex >= int(entryExitCount) {
				continue
			}

			_, exitAnchor, ok := g.readEntryExitRecord(off, prevIndex)
			if !ok || exitAnchor == nil {
				continue
			}
			entryAnchor, _, ok := g.readEntryExitRecord(off, currIndex)
			if !ok || entryAnchor == nil {
				continue
			}

			positions[i].XPlacement += positions[prevGlyphIndex].XPlacement + int32(exitAnchor.X-entryAnchor.X)
			positions[i].YPlacement += positions[prevGlyphIndex].YPlacement + int32(exitAnchor.Y-entryAnchor.Y)
		}
	}
}

func (g *GPOS) readEntryExitRecord(cursiveOffset int, coverageIndex int) (*anchor, *anchor, bool) {
	recordOffset := cursiveOffset + 6 + coverageIndex*4
	if coverageIndex < 0 || !hasBytesAt(g.Data, recordOffset, 4) {
		return nil, nil, false
	}

	entryRel := binary.BigEndian.Uint16(g.Data[recordOffset : recordOffset+2])
	exitRel := binary.BigEndian.Uint16(g.Data[recordOffset+2 : recordOffset+4])
	var entryAnchor *anchor
	var exitAnchor *anchor

	if entryRel != 0 {
		entryOffset, ok := resolveOffset(cursiveOffset, entryRel)
		if !ok || !hasBytesAt(g.Data, entryOffset, 6) {
			return nil, nil, false
		}
		entry := parseAnchor(g.Data, entryOffset)
		entryAnchor = &entry
	}
	if exitRel != 0 {
		exitOffset, ok := resolveOffset(cursiveOffset, exitRel)
		if !ok || !hasBytesAt(g.Data, exitOffset, 6) {
			return nil, nil, false
		}
		exit := parseAnchor(g.Data, exitOffset)
		exitAnchor = &exit
	}

	return entryAnchor, exitAnchor, true
}

func (g *GPOS) applySinglePos(lookup *LookupTable, glyphs []int, adjustments []api.Vector) {
	positions := adjustmentsToGlyphPositions(adjustments)
	g.applySinglePosDetailed(lookup, glyphs, positions)
	syncPositionsToAdjustments(positions, adjustments)
}

func (g *GPOS) applySinglePosDetailed(lookup *LookupTable, glyphs []int, positions []GlyphPosition) {
	for _, off := range lookup.getSubtableOffsets() {
		if !hasBytesAt(g.Data, off, 6) {
			continue
		}
		d := g.Data[off:]
		format := binary.BigEndian.Uint16(d[0:2])
		coverageOff := binary.BigEndian.Uint16(d[2:4])
		coverageOffset, ok := resolveOffset(off, coverageOff)
		if !ok {
			continue
		}
		coverage, err := parseCoverage(g.Data, coverageOffset)
		if err != nil {
			continue
		}

		valueFormat := binary.BigEndian.Uint16(d[4:6])

		if format == 1 {
			valueSize := ValueRecordSize(valueFormat)
			if !hasBytesAt(g.Data, off, 6+valueSize) {
				continue
			}
			vr, _ := ParseValueRecord(d[6:6+valueSize], valueFormat)
			for i, gid := range glyphs {
				if lookupIgnoresGlyph(g.GDEF, lookup, gid) {
					continue
				}
				if coverage.GetIndex(gid) >= 0 {
					applyValueRecordDetailed(positions, i, vr)
				}
			}
		} else if format == 2 {
			if !hasBytesAt(g.Data, off, 8) {
				continue
			}
			count := binary.BigEndian.Uint16(d[6:8])
			valueSize := ValueRecordSize(valueFormat)
			valuesStart := off + 8
			if !hasBytesAt(g.Data, valuesStart, int(count)*valueSize) {
				continue
			}
			for i, gid := range glyphs {
				if lookupIgnoresGlyph(g.GDEF, lookup, gid) {
					continue
				}
				idx := coverage.GetIndex(gid)
				if idx >= 0 && idx < int(count) {
					valueOff := valuesStart + idx*valueSize
					vr, _ := ParseValueRecord(g.Data[valueOff:valueOff+valueSize], valueFormat)
					applyValueRecordDetailed(positions, i, vr)
				}
			}
		}
	}
}

func (g *GPOS) applyMarkToBasePos(lookup *LookupTable, glyphs []int, adjustments []api.Vector) {
	positions := adjustmentsToGlyphPositions(adjustments)
	g.applyMarkToBasePosDetailed(lookup, glyphs, positions)
	syncPositionsToAdjustments(positions, adjustments)
}

func (g *GPOS) applyMarkToBasePosDetailed(lookup *LookupTable, glyphs []int, positions []GlyphPosition) {
	for _, off := range lookup.getSubtableOffsets() {
		if !hasBytesAt(g.Data, off, 12) {
			continue
		}
		d := g.Data[off:]
		format := binary.BigEndian.Uint16(d[0:2])
		if format != 1 {
			continue
		}
		markCoverageOff := binary.BigEndian.Uint16(d[2:4])
		baseCoverageOff := binary.BigEndian.Uint16(d[4:6])
		markClassCount := binary.BigEndian.Uint16(d[6:8])
		markArrayOff := binary.BigEndian.Uint16(d[8:10])
		baseArrayOff := binary.BigEndian.Uint16(d[10:12])
		if markClassCount == 0 {
			continue
		}

		markCoverageOffset, ok := resolveOffset(off, markCoverageOff)
		if !ok {
			continue
		}
		baseCoverageOffset, ok := resolveOffset(off, baseCoverageOff)
		if !ok {
			continue
		}
		markCoverage, err := parseCoverage(g.Data, markCoverageOffset)
		if err != nil {
			continue
		}
		baseCoverage, err := parseCoverage(g.Data, baseCoverageOffset)
		if err != nil {
			continue
		}
		markArrayOffset, ok := resolveOffset(off, markArrayOff)
		if !ok || !hasBytesAt(g.Data, markArrayOffset, 2) {
			continue
		}
		baseArrayOffset, ok := resolveOffset(off, baseArrayOff)
		if !ok || !hasBytesAt(g.Data, baseArrayOffset, 2) {
			continue
		}

		// Iterate through glyphs to find marks
		for i := 1; i < len(glyphs); i++ {
			markGid := glyphs[i]
			if lookupIgnoresGlyph(g.GDEF, lookup, markGid) {
				continue
			}
			markIdx := markCoverage.GetIndex(markGid)
			if markIdx < 0 {
				continue
			}

			// Found a mark, find its preceding base
			baseIdxInGlyphs := -1
			for j := i - 1; j >= 0; j-- {
				if lookupIgnoresGlyph(g.GDEF, lookup, glyphs[j]) {
					continue
				}
				if baseCoverage.GetIndex(glyphs[j]) >= 0 {
					baseIdxInGlyphs = j
					break
				}
			}

			if baseIdxInGlyphs == -1 {
				continue
			}

			baseGid := glyphs[baseIdxInGlyphs]
			baseIdx := baseCoverage.GetIndex(baseGid)

			// Get mark anchor
			mad := g.Data[markArrayOffset:]
			markCount := binary.BigEndian.Uint16(mad[0:2])
			if markIdx >= int(markCount) {
				continue
			}

			mRecOff := markArrayOffset + 2 + markIdx*4
			if !hasBytesAt(g.Data, mRecOff, 4) {
				continue
			}
			class := binary.BigEndian.Uint16(g.Data[mRecOff : mRecOff+2])
			if class >= markClassCount {
				continue
			}
			markAnchorOff := binary.BigEndian.Uint16(g.Data[mRecOff+2 : mRecOff+4])
			if markAnchorOff == 0 {
				continue
			}
			markAnchorOffset, ok := resolveOffset(markArrayOffset, markAnchorOff)
			if !ok || !hasBytesAt(g.Data, markAnchorOffset, 6) {
				continue
			}
			markAnchor := parseAnchor(g.Data, markAnchorOffset)

			// Get base anchor
			bad := g.Data[baseArrayOffset:]
			baseCount := binary.BigEndian.Uint16(bad[0:2])
			if baseIdx >= int(baseCount) {
				continue
			}

			bRecOff := baseArrayOffset + 2 + baseIdx*(int(markClassCount)*2)
			baseAnchorOffsetEntry := bRecOff + int(class)*2
			if !hasBytesAt(g.Data, baseAnchorOffsetEntry, 2) {
				continue
			}
			baseAnchorOff := binary.BigEndian.Uint16(g.Data[baseAnchorOffsetEntry : baseAnchorOffsetEntry+2])
			if baseAnchorOff == 0 {
				continue
			}
			baseAnchorOffset, ok := resolveOffset(baseArrayOffset, baseAnchorOff)
			if !ok || !hasBytesAt(g.Data, baseAnchorOffset, 6) {
				continue
			}
			baseAnchor := parseAnchor(g.Data, baseAnchorOffset)

			positions[i].XPlacement += int32(baseAnchor.X-markAnchor.X) + positions[baseIdxInGlyphs].XPlacement
			positions[i].YPlacement += int32(baseAnchor.Y-markAnchor.Y) + positions[baseIdxInGlyphs].YPlacement
		}
	}
}

func (g *GPOS) applyMarkToLigaturePos(lookup *LookupTable, glyphs []int, adjustments []api.Vector) {
	positions := adjustmentsToGlyphPositions(adjustments)
	g.applyMarkToLigaturePosDetailed(lookup, glyphs, positions)
	syncPositionsToAdjustments(positions, adjustments)
}

func (g *GPOS) applyMarkToLigaturePosDetailed(lookup *LookupTable, glyphs []int, positions []GlyphPosition) {
	for _, off := range lookup.getSubtableOffsets() {
		if !hasBytesAt(g.Data, off, 12) {
			continue
		}
		d := g.Data[off:]
		format := binary.BigEndian.Uint16(d[0:2])
		if format != 1 {
			continue
		}

		markCoverageOff := binary.BigEndian.Uint16(d[2:4])
		ligatureCoverageOff := binary.BigEndian.Uint16(d[4:6])
		markClassCount := binary.BigEndian.Uint16(d[6:8])
		markArrayOff := binary.BigEndian.Uint16(d[8:10])
		ligatureArrayOff := binary.BigEndian.Uint16(d[10:12])
		if markClassCount == 0 {
			continue
		}

		markCoverageOffset, ok := resolveOffset(off, markCoverageOff)
		if !ok {
			continue
		}
		ligatureCoverageOffset, ok := resolveOffset(off, ligatureCoverageOff)
		if !ok {
			continue
		}
		markCoverage, err := parseCoverage(g.Data, markCoverageOffset)
		if err != nil {
			continue
		}
		ligatureCoverage, err := parseCoverage(g.Data, ligatureCoverageOffset)
		if err != nil {
			continue
		}
		markArrayOffset, ok := resolveOffset(off, markArrayOff)
		if !ok || !hasBytesAt(g.Data, markArrayOffset, 2) {
			continue
		}
		ligatureArrayOffset, ok := resolveOffset(off, ligatureArrayOff)
		if !ok || !hasBytesAt(g.Data, ligatureArrayOffset, 2) {
			continue
		}

		for i := 1; i < len(glyphs); i++ {
			if lookupIgnoresGlyph(g.GDEF, lookup, glyphs[i]) {
				continue
			}
			markIndex := markCoverage.GetIndex(glyphs[i])
			if markIndex < 0 {
				continue
			}

			ligatureGlyphIndex := -1
			ligatureCoverageIndex := -1
			for j := i - 1; j >= 0; j-- {
				if lookupIgnoresGlyph(g.GDEF, lookup, glyphs[j]) {
					continue
				}
				if coverageIndex := ligatureCoverage.GetIndex(glyphs[j]); coverageIndex >= 0 {
					ligatureGlyphIndex = j
					ligatureCoverageIndex = coverageIndex
					break
				}
			}
			if ligatureGlyphIndex < 0 {
				continue
			}

			class, markAnchor, ok := g.readMarkArrayRecord(markArrayOffset, markIndex, markClassCount)
			if !ok {
				continue
			}
			componentIndex := i - ligatureGlyphIndex - 1
			if g.GDEF != nil {
				componentIndex = countNonMarkGlyphs(g.GDEF, lookup, glyphs, ligatureGlyphIndex+1, i)
			}
			ligatureAnchor, ok := g.readLigatureArrayAnchor(ligatureArrayOffset, ligatureCoverageIndex, componentIndex, int(class), markClassCount)
			if !ok {
				continue
			}

			positions[i].XPlacement += int32(ligatureAnchor.X-markAnchor.X) + positions[ligatureGlyphIndex].XPlacement
			positions[i].YPlacement += int32(ligatureAnchor.Y-markAnchor.Y) + positions[ligatureGlyphIndex].YPlacement
		}
	}
}

func (g *GPOS) applyMarkToMarkPos(lookup *LookupTable, glyphs []int, adjustments []api.Vector) {
	positions := adjustmentsToGlyphPositions(adjustments)
	g.applyMarkToMarkPosDetailed(lookup, glyphs, positions)
	syncPositionsToAdjustments(positions, adjustments)
}

func (g *GPOS) applyMarkToMarkPosDetailed(lookup *LookupTable, glyphs []int, positions []GlyphPosition) {
	for _, off := range lookup.getSubtableOffsets() {
		if !hasBytesAt(g.Data, off, 12) {
			continue
		}
		d := g.Data[off:]
		format := binary.BigEndian.Uint16(d[0:2])
		if format != 1 {
			continue
		}

		mark1CoverageOff := binary.BigEndian.Uint16(d[2:4])
		mark2CoverageOff := binary.BigEndian.Uint16(d[4:6])
		markClassCount := binary.BigEndian.Uint16(d[6:8])
		mark1ArrayOff := binary.BigEndian.Uint16(d[8:10])
		mark2ArrayOff := binary.BigEndian.Uint16(d[10:12])
		if markClassCount == 0 {
			continue
		}

		mark1CoverageOffset, ok := resolveOffset(off, mark1CoverageOff)
		if !ok {
			continue
		}
		mark2CoverageOffset, ok := resolveOffset(off, mark2CoverageOff)
		if !ok {
			continue
		}
		mark1Coverage, err := parseCoverage(g.Data, mark1CoverageOffset)
		if err != nil {
			continue
		}
		mark2Coverage, err := parseCoverage(g.Data, mark2CoverageOffset)
		if err != nil {
			continue
		}
		mark1ArrayOffset, ok := resolveOffset(off, mark1ArrayOff)
		if !ok || !hasBytesAt(g.Data, mark1ArrayOffset, 2) {
			continue
		}
		mark2ArrayOffset, ok := resolveOffset(off, mark2ArrayOff)
		if !ok || !hasBytesAt(g.Data, mark2ArrayOffset, 2) {
			continue
		}

		for i := 1; i < len(glyphs); i++ {
			if lookupIgnoresGlyph(g.GDEF, lookup, glyphs[i]) {
				continue
			}
			mark1Index := mark1Coverage.GetIndex(glyphs[i])
			if mark1Index < 0 {
				continue
			}

			mark2GlyphIndex := -1
			mark2CoverageIndex := -1
			for j := i - 1; j >= 0; j-- {
				if lookupIgnoresGlyph(g.GDEF, lookup, glyphs[j]) {
					continue
				}
				if coverageIndex := mark2Coverage.GetIndex(glyphs[j]); coverageIndex >= 0 {
					mark2GlyphIndex = j
					mark2CoverageIndex = coverageIndex
					break
				}
			}
			if mark2GlyphIndex < 0 {
				continue
			}

			class, mark1Anchor, ok := g.readMarkArrayRecord(mark1ArrayOffset, mark1Index, markClassCount)
			if !ok {
				continue
			}
			mark2Anchor, ok := g.readMark2ArrayAnchor(mark2ArrayOffset, mark2CoverageIndex, int(class), markClassCount)
			if !ok {
				continue
			}

			positions[i].XPlacement += int32(mark2Anchor.X-mark1Anchor.X) + positions[mark2GlyphIndex].XPlacement
			positions[i].YPlacement += int32(mark2Anchor.Y-mark1Anchor.Y) + positions[mark2GlyphIndex].YPlacement
		}
	}
}

func (g *GPOS) readMarkArrayRecord(markArrayOffset int, markIndex int, markClassCount uint16) (uint16, anchor, bool) {
	if markIndex < 0 || !hasBytesAt(g.Data, markArrayOffset, 2) {
		return 0, anchor{}, false
	}
	markCount := binary.BigEndian.Uint16(g.Data[markArrayOffset : markArrayOffset+2])
	if markIndex >= int(markCount) {
		return 0, anchor{}, false
	}

	recordOffset := markArrayOffset + 2 + markIndex*4
	if !hasBytesAt(g.Data, recordOffset, 4) {
		return 0, anchor{}, false
	}
	class := binary.BigEndian.Uint16(g.Data[recordOffset : recordOffset+2])
	if class >= markClassCount {
		return 0, anchor{}, false
	}

	anchorOffset := binary.BigEndian.Uint16(g.Data[recordOffset+2 : recordOffset+4])
	if anchorOffset == 0 {
		return 0, anchor{}, false
	}
	anchorAbsoluteOffset := markArrayOffset + int(anchorOffset)
	if !hasBytesAt(g.Data, anchorAbsoluteOffset, 6) {
		return 0, anchor{}, false
	}
	return class, parseAnchor(g.Data, anchorAbsoluteOffset), true
}

func (g *GPOS) readMark2ArrayAnchor(mark2ArrayOffset int, mark2Index int, class int, markClassCount uint16) (anchor, bool) {
	if mark2Index < 0 || class < 0 || class >= int(markClassCount) || !hasBytesAt(g.Data, mark2ArrayOffset, 2) {
		return anchor{}, false
	}
	mark2Count := binary.BigEndian.Uint16(g.Data[mark2ArrayOffset : mark2ArrayOffset+2])
	if mark2Index >= int(mark2Count) {
		return anchor{}, false
	}

	recordOffset := mark2ArrayOffset + 2 + mark2Index*int(markClassCount)*2
	anchorOffsetEntry := recordOffset + class*2
	if !hasBytesAt(g.Data, anchorOffsetEntry, 2) {
		return anchor{}, false
	}
	anchorOffset := binary.BigEndian.Uint16(g.Data[anchorOffsetEntry : anchorOffsetEntry+2])
	if anchorOffset == 0 {
		return anchor{}, false
	}

	anchorAbsoluteOffset := mark2ArrayOffset + int(anchorOffset)
	if !hasBytesAt(g.Data, anchorAbsoluteOffset, 6) {
		return anchor{}, false
	}
	return parseAnchor(g.Data, anchorAbsoluteOffset), true
}

func (g *GPOS) readLigatureArrayAnchor(ligatureArrayOffset int, ligatureIndex int, componentIndex int, class int, markClassCount uint16) (anchor, bool) {
	if ligatureIndex < 0 || class < 0 || class >= int(markClassCount) || !hasBytesAt(g.Data, ligatureArrayOffset, 2) {
		return anchor{}, false
	}
	ligatureCount := binary.BigEndian.Uint16(g.Data[ligatureArrayOffset : ligatureArrayOffset+2])
	if ligatureIndex >= int(ligatureCount) {
		return anchor{}, false
	}

	ligatureAttachOffsetEntry := ligatureArrayOffset + 2 + ligatureIndex*2
	if !hasBytesAt(g.Data, ligatureAttachOffsetEntry, 2) {
		return anchor{}, false
	}
	ligatureAttachRel := binary.BigEndian.Uint16(g.Data[ligatureAttachOffsetEntry : ligatureAttachOffsetEntry+2])
	if ligatureAttachRel == 0 {
		return anchor{}, false
	}
	ligatureAttachOffset := ligatureArrayOffset + int(ligatureAttachRel)
	if !hasBytesAt(g.Data, ligatureAttachOffset, 2) {
		return anchor{}, false
	}
	componentCount := binary.BigEndian.Uint16(g.Data[ligatureAttachOffset : ligatureAttachOffset+2])
	if componentCount == 0 {
		return anchor{}, false
	}
	if componentIndex < 0 {
		componentIndex = 0
	}
	if componentIndex >= int(componentCount) {
		componentIndex = int(componentCount) - 1
	}

	recordOffset := ligatureAttachOffset + 2 + componentIndex*int(markClassCount)*2
	anchorOffsetEntry := recordOffset + class*2
	if !hasBytesAt(g.Data, anchorOffsetEntry, 2) {
		return anchor{}, false
	}
	anchorOffset := binary.BigEndian.Uint16(g.Data[anchorOffsetEntry : anchorOffsetEntry+2])
	if anchorOffset == 0 {
		return anchor{}, false
	}

	anchorAbsoluteOffset := ligatureAttachOffset + int(anchorOffset)
	if !hasBytesAt(g.Data, anchorAbsoluteOffset, 6) {
		return anchor{}, false
	}
	return parseAnchor(g.Data, anchorAbsoluteOffset), true
}

type anchor struct {
	X, Y int16
}

func parseAnchor(data []byte, offset int) anchor {
	if !hasBytesAt(data, offset, 6) {
		return anchor{}
	}
	d := data[offset:]
	// format := binary.BigEndian.Uint16(d[0:2])
	x := int16(binary.BigEndian.Uint16(d[2:4]))
	y := int16(binary.BigEndian.Uint16(d[4:6]))
	return anchor{X: x, Y: y}
}

func (g *GPOS) applyPairAdj(lookup *LookupTable, glyphs []int, adjustments []api.Vector) {
	positions := adjustmentsToGlyphPositions(adjustments)
	g.applyPairAdjDetailed(lookup, glyphs, positions)
	syncPositionsToAdjustments(positions, adjustments)
}

func (g *GPOS) applyPairAdjDetailed(lookup *LookupTable, glyphs []int, positions []GlyphPosition) {
	for _, off := range lookup.getSubtableOffsets() {
		if !hasBytesAt(g.Data, off, 8) {
			continue
		}
		d := g.Data[off:]
		format := binary.BigEndian.Uint16(d[0:2])
		coverageOff := binary.BigEndian.Uint16(d[2:4])
		coverageOffset, ok := resolveOffset(off, coverageOff)
		if !ok {
			continue
		}
		coverage, err := parseCoverage(g.Data, coverageOffset)
		if err != nil {
			continue
		}

		valFormat1 := binary.BigEndian.Uint16(d[4:6])
		valFormat2 := binary.BigEndian.Uint16(d[6:8])

		if format == 1 { // Adjustments for Glyph Pairs
			if !hasBytesAt(g.Data, off, 10) {
				continue
			}
			pairSetCount := binary.BigEndian.Uint16(d[8:10])
			if !hasBytesAt(g.Data, off, 10+int(pairSetCount)*2) {
				continue
			}

			for i := 0; i < len(glyphs); i++ {
				if lookupIgnoresGlyph(g.GDEF, lookup, glyphs[i]) {
					continue
				}
				secondIndex := nextLookupGlyphIndex(g.GDEF, lookup, glyphs, i+1)
				if secondIndex < 0 {
					continue
				}
				gid1 := glyphs[i]
				gid2 := glyphs[secondIndex]
				covIdx := coverage.GetIndex(gid1)
				if covIdx >= 0 && covIdx < int(pairSetCount) {
					pairSetRel := binary.BigEndian.Uint16(d[10+covIdx*2 : 12+covIdx*2])
					psOff, ok := resolveOffset(off, pairSetRel)
					if !ok || !hasBytesAt(g.Data, psOff, 2) {
						continue
					}
					psd := g.Data[psOff:]
					pairValueCount := binary.BigEndian.Uint16(psd[0:2])

					curr := psOff + 2
					for j := 0; j < int(pairValueCount); j++ {
						size1 := ValueRecordSize(valFormat1)
						size2 := ValueRecordSize(valFormat2)
						if !hasBytesAt(g.Data, curr, 2+size1+size2) {
							break
						}
						secondGlyph := binary.BigEndian.Uint16(g.Data[curr : curr+2])
						if int(secondGlyph) == gid2 {
							vr1, size1 := ParseValueRecord(g.Data[curr+2:], valFormat1)
							vr2, _ := ParseValueRecord(g.Data[curr+2+size1:], valFormat2)

							applyValueRecordDetailed(positions, i, vr1)
							applyValueRecordDetailed(positions, secondIndex, vr2)
							break
						}
						curr += 2 + size1 + size2
					}
				}
			}
		} else if format == 2 { // Class Pair Adjustment
			if !hasBytesAt(g.Data, off, 16) {
				continue
			}
			classDef1Off := binary.BigEndian.Uint16(d[8:10])
			classDef2Off := binary.BigEndian.Uint16(d[10:12])
			class1Count := binary.BigEndian.Uint16(d[12:14])
			class2Count := binary.BigEndian.Uint16(d[14:16])
			if class1Count == 0 || class2Count == 0 {
				continue
			}

			classDef1Offset, ok := resolveOffset(off, classDef1Off)
			if !ok {
				continue
			}
			classDef2Offset, ok := resolveOffset(off, classDef2Off)
			if !ok {
				continue
			}
			classDef1, err := parseClassDef(g.Data, classDef1Offset)
			if err != nil {
				continue
			}
			classDef2, err := parseClassDef(g.Data, classDef2Offset)
			if err != nil {
				continue
			}

			valueSize1 := ValueRecordSize(valFormat1)
			valueSize2 := ValueRecordSize(valFormat2)
			class2RecordSize := valueSize1 + valueSize2
			if class2RecordSize == 0 {
				continue
			}

			classRecordsOffset := off + 16
			for i := 0; i < len(glyphs); i++ {
				if lookupIgnoresGlyph(g.GDEF, lookup, glyphs[i]) {
					continue
				}
				secondIndex := nextLookupGlyphIndex(g.GDEF, lookup, glyphs, i+1)
				if secondIndex < 0 {
					continue
				}
				if coverage.GetIndex(glyphs[i]) < 0 {
					continue
				}

				class1 := classDef1.GetClass(glyphs[i])
				class2 := classDef2.GetClass(glyphs[secondIndex])
				if class1 < 0 || class1 >= int(class1Count) || class2 < 0 || class2 >= int(class2Count) {
					continue
				}

				pairIndex := class1*int(class2Count) + class2
				recordOffset := classRecordsOffset + pairIndex*class2RecordSize
				if recordOffset < classRecordsOffset || !hasBytesAt(g.Data, recordOffset, class2RecordSize) {
					continue
				}

				vr1, _ := ParseValueRecord(g.Data[recordOffset:recordOffset+valueSize1], valFormat1)
				vr2, _ := ParseValueRecord(g.Data[recordOffset+valueSize1:recordOffset+class2RecordSize], valFormat2)
				applyValueRecordDetailed(positions, i, vr1)
				applyValueRecordDetailed(positions, secondIndex, vr2)
			}
		}
	}
}

func applyValueRecordDetailed(positions []GlyphPosition, index int, vr ValueRecord) {
	if index < 0 || index >= len(positions) {
		return
	}
	positions[index].XPlacement += int32(vr.XPlacement)
	positions[index].YPlacement += int32(vr.YPlacement)
	positions[index].XAdvance += int32(vr.XAdvance)
	positions[index].YAdvance += int32(vr.YAdvance)
}

func (g *GPOS) applyExtensionPos(lookup *LookupTable, glyphs []int, adjustments []api.Vector) {
	positions := adjustmentsToGlyphPositions(adjustments)
	g.applyExtensionPosDetailed(lookup, glyphs, positions)
	syncPositionsToAdjustments(positions, adjustments)
}

func (g *GPOS) applyExtensionPosDetailed(lookup *LookupTable, glyphs []int, positions []GlyphPosition) {
	for _, off := range lookup.getSubtableOffsets() {
		extensionLookup, ok := parseExtensionLookup(g.Data, off, lookup.Flag, lookup.MarkFilteringSet, 9)
		if !ok {
			continue
		}
		g.applyLookupDetailed(extensionLookup, glyphs, positions)
	}
}
