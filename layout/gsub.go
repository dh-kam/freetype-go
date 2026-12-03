package layout

import (
	"encoding/binary"
	"fmt"
)

const (
	maxGSUBNestingDepth = 32
	minGSUBGlyphCap     = 4096
	maxGSUBGlyphCap     = 1 << 20
)

// GSUB represents the Glyph Substitution table.
type GSUB struct {
	VersionMajor uint16
	VersionMinor uint16
	ScriptList   *ScriptList
	FeatureList  *FeatureList
	LookupList   *LookupList
	GDEF         *GDEF
	Data         []byte
}

// ParseGSUB parses the GSUB table.
func ParseGSUB(data []byte) (*GSUB, error) {
	if len(data) < 10 {
		return nil, fmt.Errorf("GSUB table too short")
	}

	major := binary.BigEndian.Uint16(data[0:2])
	minor := binary.BigEndian.Uint16(data[2:4])
	scriptListOff := binary.BigEndian.Uint16(data[4:6])
	featureListOff := binary.BigEndian.Uint16(data[6:8])
	lookupListOff := binary.BigEndian.Uint16(data[8:10])

	gsub := &GSUB{
		VersionMajor: major,
		VersionMinor: minor,
		Data:         data,
	}

	var err error
	gsub.ScriptList, err = ParseScriptList(data, scriptListOff)
	if err != nil {
		return nil, fmt.Errorf("failed to parse GSUB ScriptList: %v", err)
	}
	gsub.FeatureList, err = ParseFeatureList(data, featureListOff)
	if err != nil {
		return nil, fmt.Errorf("failed to parse GSUB FeatureList: %v", err)
	}
	gsub.LookupList, err = ParseLookupList(data, lookupListOff)
	if err != nil {
		return nil, fmt.Errorf("failed to parse GSUB LookupList: %v", err)
	}

	return gsub, nil
}

func (g *GSUB) Substitute(glyphs []int) []int {
	if g.LookupList == nil {
		return glyphs
	}
	// If we have features, apply them. Otherwise apply all lookups for simple cases.
	if g.FeatureList != nil && len(g.FeatureList.Features) > 0 {
		return g.SubstituteFeatures(glyphs, defaultFeatureIndices(g.ScriptList, g.FeatureList, g.Data))
	}

	out := make([]int, len(glyphs))
	copy(out, glyphs)
	for _, lookup := range g.LookupList.Lookups {
		out = g.applyLookup(lookup, out)
	}
	return out
}

// SubstituteDefault applies only the standard OpenType default-on horizontal GSUB features
// (plus any LangSys RequiredFeatureIndex) so vertical or optional stylistic features are not
// activated during default horizontal text shaping.
func (g *GSUB) SubstituteDefault(glyphs []int) []int {
	return g.SubstituteDefaultForScript(glyphs, 0)
}

// SubstituteDefaultForScript applies default-on horizontal GSUB features selected
// for scriptTag (falling back to DFLT/dflt when scriptTag is absent or 0).
func (g *GSUB) SubstituteDefaultForScript(glyphs []int, scriptTag uint32) []int {
	if g.LookupList == nil {
		return glyphs
	}
	if g.FeatureList != nil && len(g.FeatureList.Features) > 0 {
		return g.SubstituteFeatures(glyphs, defaultShapingFeatureIndicesForScript(g.ScriptList, g.FeatureList, g.Data, scriptTag, isDefaultGSUBFeatureTag))
	}
	out := make([]int, len(glyphs))
	copy(out, glyphs)
	return out
}

func (g *GSUB) SubstituteFeatures(glyphs []int, featureIndices []int) []int {
	if g.LookupList == nil || g.FeatureList == nil {
		return glyphs
	}

	out := make([]int, len(glyphs))
	copy(out, glyphs)

	// OpenType / HarfBuzz: collect all lookup indices referenced by active features
	// and execute them deduplicated in ascending LookupList index order.
	activeLookups := make([]bool, len(g.LookupList.Lookups))
	for _, fIdx := range featureIndices {
		lIndices := g.FeatureList.GetFeatureLookups(g.Data, fIdx)
		for _, lIdx := range lIndices {
			if int(lIdx) < len(activeLookups) {
				activeLookups[int(lIdx)] = true
			}
		}
	}

	for i, lookup := range g.LookupList.Lookups {
		if activeLookups[i] {
			out = g.applyLookup(lookup, out)
		}
	}

	return out
}

func gsubGlyphLimit(inputLen int) int {
	limit := inputLen * 64
	if limit < minGSUBGlyphCap {
		limit = minGSUBGlyphCap
	}
	if limit > maxGSUBGlyphCap {
		limit = maxGSUBGlyphCap
	}
	return limit
}

func (g *GSUB) applyLookup(lookup *LookupTable, glyphs []int) []int {
	if lookup == nil || len(glyphs) == 0 {
		out := make([]int, len(glyphs))
		copy(out, glyphs)
		return out
	}

	if lookup.Type == 7 {
		resolved, ok := resolveExtensionLookup(g.Data, lookup, 7)
		if !ok {
			out := make([]int, len(glyphs))
			copy(out, glyphs)
			return out
		}
		lookup = resolved
	}

	maxGlyphs := gsubGlyphLimit(len(glyphs))
	switch lookup.Type {
	case 1: // Single Substitution
		return g.applySingleSubst(lookup, glyphs)
	case 2: // Multiple Substitution
		return g.applyMultipleSubst(lookup, glyphs, maxGlyphs)
	case 3: // Alternate Substitution
		return g.applyAlternateSubst(lookup, glyphs)
	case 4: // Ligature Substitution
		return g.applyLigatureSubst(lookup, glyphs)
	case 5: // Contextual Substitution
		return g.applyContextSubst(lookup, glyphs, maxGlyphs)
	case 6: // Chaining Contextual Substitution
		return g.applyChainingContextSubst(lookup, glyphs, maxGlyphs)
	case 8: // Reverse Chaining Contextual Single Substitution
		return g.applyReverseChainingContextSingleSubst(lookup, glyphs)
	default:
		out := make([]int, len(glyphs))
		copy(out, glyphs)
		return out
	}
}

type chainSubstRecord struct {
	index       uint16
	lookupIndex uint16
}

type glyphMatcher interface {
	matchesGlyph(glyphID int) bool
}

type exactGlyphMatcher uint16

func (m exactGlyphMatcher) matchesGlyph(glyphID int) bool {
	return glyphID == int(m)
}

type coverageGlyphMatcher struct {
	coverage CoverageTable
}

func (m coverageGlyphMatcher) matchesGlyph(glyphID int) bool {
	return m.coverage != nil && m.coverage.GetIndex(glyphID) >= 0
}

type coverageIndexGlyphMatcher struct {
	coverage CoverageTable
	index    int
}

func (m coverageIndexGlyphMatcher) matchesGlyph(glyphID int) bool {
	return m.coverage != nil && m.coverage.GetIndex(glyphID) == m.index
}

type classGlyphMatcher struct {
	classDef ClassDefTable
	class    uint16
}

func (m classGlyphMatcher) matchesGlyph(glyphID int) bool {
	return m.classDef != nil && m.classDef.GetClass(glyphID) == int(m.class)
}

type coverageClassGlyphMatcher struct {
	coverage CoverageTable
	classDef ClassDefTable
	class    uint16
}

func (m coverageClassGlyphMatcher) matchesGlyph(glyphID int) bool {
	return m.coverage != nil && m.coverage.GetIndex(glyphID) >= 0 && m.classDef != nil && m.classDef.GetClass(glyphID) == int(m.class)
}

type contextSubstRule struct {
	backtrack    []glyphMatcher
	input        []glyphMatcher
	lookahead    []glyphMatcher
	substRecords []chainSubstRecord
}

func (r *contextSubstRule) matches(glyphs []int, index int) bool {
	_, ok := r.matchIndexes(nil, nil, glyphs, index, len(glyphs))
	return ok
}

func (r *contextSubstRule) matchIndexes(gdef *GDEF, lookup *LookupTable, glyphs []int, index int, limit int) ([]int, bool) {
	if limit > len(glyphs) {
		limit = len(glyphs)
	}
	if r == nil || len(r.input) == 0 || index < 0 || index >= limit {
		return nil, false
	}
	if !lookupGlyphApplies(gdef, lookup, glyphs, index) {
		return nil, false
	}
	inputIndexes := make([]int, len(r.input))
	curr := index
	for i, matcher := range r.input {
		if i > 0 {
			curr = nextLookupGlyphIndex(gdef, lookup, glyphs, curr+1)
			if curr < 0 || curr >= limit {
				return nil, false
			}
		}
		if matcher == nil || !matcher.matchesGlyph(glyphs[curr]) {
			return nil, false
		}
		inputIndexes[i] = curr
	}
	// Backtrack sequence is stored in reverse order: backtrack[0] immediately precedes input[0].
	curr = index
	for _, matcher := range r.backtrack {
		curr = prevLookupGlyphIndex(gdef, lookup, glyphs, curr-1)
		if curr < 0 || matcher == nil || !matcher.matchesGlyph(glyphs[curr]) {
			return nil, false
		}
	}
	curr = inputIndexes[len(inputIndexes)-1]
	for _, matcher := range r.lookahead {
		curr = nextLookupGlyphIndex(gdef, lookup, glyphs, curr+1)
		if curr < 0 || matcher == nil || !matcher.matchesGlyph(glyphs[curr]) {
			return nil, false
		}
	}
	return inputIndexes, true
}

// parsedContextSubtable represents a single parsed Lookup 5 or Lookup 6 subtable
// (Format 1, 2, or 3) with fast first-glyph dispatch.
type parsedContextSubtable struct {
	format        uint16
	coverage      CoverageTable
	inputClassDef ClassDefTable
	ruleSets      [][]contextSubstRule // Format 1 (by coverage index) or Format 2 (by input class)
	format3Rule   contextSubstRule     // Format 3
}

func (s *parsedContextSubtable) matchAt(gdef *GDEF, lookup *LookupTable, glyphs []int, index int, limit int) (*contextSubstRule, []int, bool) {
	if index < 0 || index >= len(glyphs) {
		return nil, nil, false
	}
	gid := glyphs[index]
	switch s.format {
	case 1:
		if s.coverage == nil {
			return nil, nil, false
		}
		covIdx := s.coverage.GetIndex(gid)
		if covIdx < 0 || covIdx >= len(s.ruleSets) {
			return nil, nil, false
		}
		rules := s.ruleSets[covIdx]
		for ri := range rules {
			if inputIndexes, ok := rules[ri].matchIndexes(gdef, lookup, glyphs, index, limit); ok {
				return &rules[ri], inputIndexes, true
			}
		}
		return nil, nil, false
	case 2:
		if s.coverage == nil || s.coverage.GetIndex(gid) < 0 {
			return nil, nil, false
		}
		cls := 0
		if s.inputClassDef != nil {
			cls = s.inputClassDef.GetClass(gid)
		}
		if cls < 0 || cls >= len(s.ruleSets) {
			return nil, nil, false
		}
		rules := s.ruleSets[cls]
		for ri := range rules {
			if inputIndexes, ok := rules[ri].matchIndexes(gdef, lookup, glyphs, index, limit); ok {
				return &rules[ri], inputIndexes, true
			}
		}
		return nil, nil, false
	case 3:
		if inputIndexes, ok := s.format3Rule.matchIndexes(gdef, lookup, glyphs, index, limit); ok {
			return &s.format3Rule, inputIndexes, true
		}
		return nil, nil, false
	default:
		return nil, nil, false
	}
}

type lookupApplyResult struct {
	glyphs      []int
	consumedEnd int
	producedLen int
	nextPos     int
	matched     bool
}

func (g *GSUB) applyContextSubst(lookup *LookupTable, glyphs []int, maxGlyphs int) []int {
	return g.applyContextualSubst(lookup, glyphs, g.parseContextSubtable, maxGlyphs)
}

func (g *GSUB) applyChainingContextSubst(lookup *LookupTable, glyphs []int, maxGlyphs int) []int {
	return g.applyContextualSubst(lookup, glyphs, g.parseChainingContextSubtable, maxGlyphs)
}

func (g *GSUB) applyContextualSubst(lookup *LookupTable, glyphs []int, parseSubtable func(int) (parsedContextSubtable, bool), maxGlyphs int) []int {
	out := make([]int, len(glyphs))
	copy(out, glyphs)
	if g.LookupList == nil || len(out) == 0 {
		return out
	}

	subtables := g.parseContextualSubtables(lookup, parseSubtable)
	if len(subtables) == 0 {
		return out
	}

	// OpenType: iterate glyph positions on the outside, trying subtables 0..N-1
	// in order at each position and stopping at the first matching rule/subtable.
	for i := 0; i < len(out); {
		if lookupIgnoresGlyph(g.GDEF, lookup, out[i]) {
			i++
			continue
		}
		origLen := len(out)
		res := g.applyContextSubtablesAt(lookup, subtables, out, i, len(out), 0, maxGlyphs)
		if !res.matched {
			i++
			continue
		}
		out = res.glyphs
		if res.nextPos > i {
			i = res.nextPos
		} else if len(out) < origLen && res.nextPos >= 0 {
			// Deletion shrank buffer; stay at nextPos so the shifted glyph is not skipped.
			i = res.nextPos
		} else {
			i++
		}
	}
	return out
}

func (g *GSUB) parseContextualSubtables(lookup *LookupTable, parseSubtable func(int) (parsedContextSubtable, bool)) []parsedContextSubtable {
	offsets := lookup.getSubtableOffsets()
	subtables := make([]parsedContextSubtable, 0, len(offsets))
	for _, off := range offsets {
		if st, ok := parseSubtable(off); ok {
			subtables = append(subtables, st)
		}
	}
	return subtables
}

func (g *GSUB) applyContextSubtablesAt(
	lookup *LookupTable,
	subtables []parsedContextSubtable,
	glyphs []int,
	index int,
	limit int,
	depth int,
	maxGlyphs int,
) lookupApplyResult {
	if depth >= maxGSUBNestingDepth || g.LookupList == nil {
		return lookupApplyResult{glyphs: glyphs}
	}
	if index < 0 || index >= limit || limit > len(glyphs) {
		return lookupApplyResult{glyphs: glyphs}
	}
	if lookupIgnoresGlyph(g.GDEF, lookup, glyphs[index]) {
		return lookupApplyResult{glyphs: glyphs}
	}

	for si := range subtables {
		rule, inputIndexes, ok := subtables[si].matchAt(g.GDEF, lookup, glyphs, index, limit)
		if !ok {
			continue
		}
		return g.executeContextRule(rule, inputIndexes, glyphs, index, depth, maxGlyphs)
	}
	return lookupApplyResult{glyphs: glyphs}
}

func (g *GSUB) executeContextRule(
	rule *contextSubstRule,
	inputIndexes []int,
	glyphs []int,
	index int,
	depth int,
	maxGlyphs int,
) lookupApplyResult {
	origConsumedEnd := inputIndexes[len(inputIndexes)-1] + 1
	inputEnd := origConsumedEnd
	out := glyphs

	for _, rec := range rule.substRecords {
		if int(rec.lookupIndex) >= len(g.LookupList.Lookups) {
			continue
		}
		sequenceIndex := int(rec.index)
		if sequenceIndex < 0 || sequenceIndex >= len(inputIndexes) {
			continue
		}
		targetIndex := inputIndexes[sequenceIndex]
		if targetIndex < 0 || targetIndex >= len(out) {
			continue
		}
		beforeLen := len(out)
		res := g.applyContextLookupAt(g.LookupList.Lookups[rec.lookupIndex], out, targetIndex, inputEnd, depth+1, maxGlyphs)
		if !res.matched {
			continue
		}
		out = res.glyphs
		delta := len(out) - beforeLen
		inputEnd += delta
		if delta != 0 || res.producedLen == 0 {
			for k := range inputIndexes {
				pos := inputIndexes[k]
				if pos < 0 {
					continue
				}
				if pos >= res.consumedEnd {
					inputIndexes[k] = pos + delta
				} else if pos > targetIndex {
					if delta < 0 || pos >= targetIndex+res.producedLen {
						inputIndexes[k] = -1
					}
				} else if pos == targetIndex && res.producedLen == 0 {
					inputIndexes[k] = -1
				}
			}
		}
	}

	produced := inputEnd - index
	if produced < 0 {
		produced = 0
	}
	return lookupApplyResult{
		glyphs:      out,
		consumedEnd: origConsumedEnd,
		producedLen: produced,
		nextPos:     inputEnd,
		matched:     true,
	}
}

func (g *GSUB) parseContextSubtable(off int) (parsedContextSubtable, bool) {
	if !hasBytesAt(g.Data, off, 2) {
		return parsedContextSubtable{}, false
	}
	format := binary.BigEndian.Uint16(g.Data[off : off+2])
	switch format {
	case 1:
		return g.parseContextSubstFormat1(off)
	case 2:
		return g.parseContextSubstFormat2(off)
	case 3:
		return g.parseContextSubstFormat3(off)
	default:
		return parsedContextSubtable{}, false
	}
}

func (g *GSUB) parseChainingContextSubtable(off int) (parsedContextSubtable, bool) {
	if !hasBytesAt(g.Data, off, 2) {
		return parsedContextSubtable{}, false
	}
	format := binary.BigEndian.Uint16(g.Data[off : off+2])
	switch format {
	case 1:
		return g.parseChainingContextSubstFormat1(off)
	case 2:
		return g.parseChainingContextSubstFormat2(off)
	case 3:
		return g.parseChainingContextSubstFormat3(off)
	default:
		return parsedContextSubtable{}, false
	}
}

func (g *GSUB) parseContextSubstFormat1(off int) (parsedContextSubtable, bool) {
	if !hasBytesAt(g.Data, off, 6) {
		return parsedContextSubtable{}, false
	}
	d := g.Data[off:]
	coverage, ok := g.parseCoverageAt(off, binary.BigEndian.Uint16(d[2:4]))
	if !ok {
		return parsedContextSubtable{}, false
	}
	subRuleSetCount := binary.BigEndian.Uint16(d[4:6])
	if !hasBytesAt(g.Data, off, 6+int(subRuleSetCount)*2) {
		return parsedContextSubtable{}, false
	}

	ruleSets := make([][]contextSubstRule, int(subRuleSetCount))
	hasAny := false
	for setIndex := 0; setIndex < int(subRuleSetCount); setIndex++ {
		setRel := binary.BigEndian.Uint16(d[6+setIndex*2 : 8+setIndex*2])
		if setRel == 0 {
			continue
		}
		setOffset, ok := resolveOffset(off, setRel)
		if !ok || !hasBytesAt(g.Data, setOffset, 2) {
			continue
		}
		subRuleCount := binary.BigEndian.Uint16(g.Data[setOffset : setOffset+2])
		if !hasBytesAt(g.Data, setOffset, 2+int(subRuleCount)*2) {
			continue
		}
		firstMatcher := coverageIndexGlyphMatcher{coverage: coverage, index: setIndex}
		rules := make([]contextSubstRule, 0, int(subRuleCount))
		for i := 0; i < int(subRuleCount); i++ {
			ruleRel := binary.BigEndian.Uint16(g.Data[setOffset+2+i*2 : setOffset+4+i*2])
			if ruleRel == 0 {
				continue
			}
			ruleOffset, ok := resolveOffset(setOffset, ruleRel)
			if !ok {
				continue
			}
			rule, ok := g.parseContextSubRule(ruleOffset, firstMatcher)
			if !ok {
				continue
			}
			rules = append(rules, rule)
		}
		if len(rules) > 0 {
			ruleSets[setIndex] = rules
			hasAny = true
		}
	}
	if !hasAny {
		return parsedContextSubtable{}, false
	}
	return parsedContextSubtable{
		format:   1,
		coverage: coverage,
		ruleSets: ruleSets,
	}, true
}

func (g *GSUB) parseContextSubstFormat2(off int) (parsedContextSubtable, bool) {
	if !hasBytesAt(g.Data, off, 8) {
		return parsedContextSubtable{}, false
	}
	d := g.Data[off:]
	coverage, ok := g.parseCoverageAt(off, binary.BigEndian.Uint16(d[2:4]))
	if !ok {
		return parsedContextSubtable{}, false
	}
	classDef, ok := g.parseOptionalClassDefAt(off, binary.BigEndian.Uint16(d[4:6]))
	if !ok {
		return parsedContextSubtable{}, false
	}
	subClassSetCount := binary.BigEndian.Uint16(d[6:8])
	if !hasBytesAt(g.Data, off, 8+int(subClassSetCount)*2) {
		return parsedContextSubtable{}, false
	}

	ruleSets := make([][]contextSubstRule, int(subClassSetCount))
	hasAny := false
	for setIndex := 0; setIndex < int(subClassSetCount); setIndex++ {
		setRel := binary.BigEndian.Uint16(d[8+setIndex*2 : 10+setIndex*2])
		if setRel == 0 {
			continue
		}
		setOffset, ok := resolveOffset(off, setRel)
		if !ok || !hasBytesAt(g.Data, setOffset, 2) {
			continue
		}
		subClassRuleCount := binary.BigEndian.Uint16(g.Data[setOffset : setOffset+2])
		if !hasBytesAt(g.Data, setOffset, 2+int(subClassRuleCount)*2) {
			continue
		}
		firstMatcher := coverageClassGlyphMatcher{
			coverage: coverage,
			classDef: classDef,
			class:    uint16(setIndex),
		}
		rules := make([]contextSubstRule, 0, int(subClassRuleCount))
		for i := 0; i < int(subClassRuleCount); i++ {
			ruleRel := binary.BigEndian.Uint16(g.Data[setOffset+2+i*2 : setOffset+4+i*2])
			if ruleRel == 0 {
				continue
			}
			ruleOffset, ok := resolveOffset(setOffset, ruleRel)
			if !ok {
				continue
			}
			rule, ok := g.parseContextSubClassRule(ruleOffset, classDef, firstMatcher)
			if !ok {
				continue
			}
			rules = append(rules, rule)
		}
		if len(rules) > 0 {
			ruleSets[setIndex] = rules
			hasAny = true
		}
	}
	if !hasAny {
		return parsedContextSubtable{}, false
	}
	return parsedContextSubtable{
		format:        2,
		coverage:      coverage,
		inputClassDef: classDef,
		ruleSets:      ruleSets,
	}, true
}

func (g *GSUB) parseContextSubstFormat3(off int) (parsedContextSubtable, bool) {
	if !hasBytesAt(g.Data, off, 6) {
		return parsedContextSubtable{}, false
	}
	d := g.Data[off:]
	glyphCount := binary.BigEndian.Uint16(d[2:4])
	substCount := binary.BigEndian.Uint16(d[4:6])
	if glyphCount == 0 || !hasBytesAt(g.Data, off, 6+int(glyphCount)*2+int(substCount)*4) {
		return parsedContextSubtable{}, false
	}

	input := make([]glyphMatcher, int(glyphCount))
	for i := 0; i < int(glyphCount); i++ {
		coverage, ok := g.parseCoverageAt(off, binary.BigEndian.Uint16(d[6+i*2:8+i*2]))
		if !ok {
			return parsedContextSubtable{}, false
		}
		input[i] = coverageGlyphMatcher{coverage: coverage}
	}
	records, ok := readSequenceLookupRecords(g.Data, off+6+int(glyphCount)*2, substCount)
	if !ok {
		return parsedContextSubtable{}, false
	}

	return parsedContextSubtable{
		format:      3,
		format3Rule: contextSubstRule{input: input, substRecords: records},
	}, true
}

func (g *GSUB) parseChainingContextSubstFormat1(off int) (parsedContextSubtable, bool) {
	if !hasBytesAt(g.Data, off, 6) {
		return parsedContextSubtable{}, false
	}
	d := g.Data[off:]
	coverage, ok := g.parseCoverageAt(off, binary.BigEndian.Uint16(d[2:4]))
	if !ok {
		return parsedContextSubtable{}, false
	}
	chainSubRuleSetCount := binary.BigEndian.Uint16(d[4:6])
	if !hasBytesAt(g.Data, off, 6+int(chainSubRuleSetCount)*2) {
		return parsedContextSubtable{}, false
	}

	ruleSets := make([][]contextSubstRule, int(chainSubRuleSetCount))
	hasAny := false
	for setIndex := 0; setIndex < int(chainSubRuleSetCount); setIndex++ {
		setRel := binary.BigEndian.Uint16(d[6+setIndex*2 : 8+setIndex*2])
		if setRel == 0 {
			continue
		}
		setOffset, ok := resolveOffset(off, setRel)
		if !ok || !hasBytesAt(g.Data, setOffset, 2) {
			continue
		}
		chainSubRuleCount := binary.BigEndian.Uint16(g.Data[setOffset : setOffset+2])
		if !hasBytesAt(g.Data, setOffset, 2+int(chainSubRuleCount)*2) {
			continue
		}
		firstMatcher := coverageIndexGlyphMatcher{coverage: coverage, index: setIndex}
		rules := make([]contextSubstRule, 0, int(chainSubRuleCount))
		for i := 0; i < int(chainSubRuleCount); i++ {
			ruleRel := binary.BigEndian.Uint16(g.Data[setOffset+2+i*2 : setOffset+4+i*2])
			if ruleRel == 0 {
				continue
			}
			ruleOffset, ok := resolveOffset(setOffset, ruleRel)
			if !ok {
				continue
			}
			rule, ok := g.parseChainSubRule(ruleOffset, firstMatcher)
			if !ok {
				continue
			}
			rules = append(rules, rule)
		}
		if len(rules) > 0 {
			ruleSets[setIndex] = rules
			hasAny = true
		}
	}
	if !hasAny {
		return parsedContextSubtable{}, false
	}
	return parsedContextSubtable{
		format:   1,
		coverage: coverage,
		ruleSets: ruleSets,
	}, true
}

func (g *GSUB) parseChainingContextSubstFormat2(off int) (parsedContextSubtable, bool) {
	if !hasBytesAt(g.Data, off, 12) {
		return parsedContextSubtable{}, false
	}
	d := g.Data[off:]
	coverage, ok := g.parseCoverageAt(off, binary.BigEndian.Uint16(d[2:4]))
	if !ok {
		return parsedContextSubtable{}, false
	}
	backtrackClassDef, ok := g.parseOptionalClassDefAt(off, binary.BigEndian.Uint16(d[4:6]))
	if !ok {
		return parsedContextSubtable{}, false
	}
	inputClassDef, ok := g.parseOptionalClassDefAt(off, binary.BigEndian.Uint16(d[6:8]))
	if !ok {
		return parsedContextSubtable{}, false
	}
	lookaheadClassDef, ok := g.parseOptionalClassDefAt(off, binary.BigEndian.Uint16(d[8:10]))
	if !ok {
		return parsedContextSubtable{}, false
	}
	chainSubClassSetCount := binary.BigEndian.Uint16(d[10:12])
	if !hasBytesAt(g.Data, off, 12+int(chainSubClassSetCount)*2) {
		return parsedContextSubtable{}, false
	}

	ruleSets := make([][]contextSubstRule, int(chainSubClassSetCount))
	hasAny := false
	for setIndex := 0; setIndex < int(chainSubClassSetCount); setIndex++ {
		setRel := binary.BigEndian.Uint16(d[12+setIndex*2 : 14+setIndex*2])
		if setRel == 0 {
			continue
		}
		setOffset, ok := resolveOffset(off, setRel)
		if !ok || !hasBytesAt(g.Data, setOffset, 2) {
			continue
		}
		chainSubClassRuleCount := binary.BigEndian.Uint16(g.Data[setOffset : setOffset+2])
		if !hasBytesAt(g.Data, setOffset, 2+int(chainSubClassRuleCount)*2) {
			continue
		}
		firstMatcher := coverageClassGlyphMatcher{
			coverage: coverage,
			classDef: inputClassDef,
			class:    uint16(setIndex),
		}
		rules := make([]contextSubstRule, 0, int(chainSubClassRuleCount))
		for i := 0; i < int(chainSubClassRuleCount); i++ {
			ruleRel := binary.BigEndian.Uint16(g.Data[setOffset+2+i*2 : setOffset+4+i*2])
			if ruleRel == 0 {
				continue
			}
			ruleOffset, ok := resolveOffset(setOffset, ruleRel)
			if !ok {
				continue
			}
			rule, ok := g.parseChainSubClassRule(ruleOffset, backtrackClassDef, inputClassDef, lookaheadClassDef, firstMatcher)
			if !ok {
				continue
			}
			rules = append(rules, rule)
		}
		if len(rules) > 0 {
			ruleSets[setIndex] = rules
			hasAny = true
		}
	}
	if !hasAny {
		return parsedContextSubtable{}, false
	}
	return parsedContextSubtable{
		format:        2,
		coverage:      coverage,
		inputClassDef: inputClassDef,
		ruleSets:      ruleSets,
	}, true
}

func (g *GSUB) parseChainingContextSubstFormat3(off int) (parsedContextSubtable, bool) {
	if !hasBytesAt(g.Data, off, 4) {
		return parsedContextSubtable{}, false
	}

	curr := 2
	readCoverages := func() ([]glyphMatcher, bool) {
		if !hasBytesAt(g.Data, off+curr, 2) {
			return nil, false
		}
		count := binary.BigEndian.Uint16(g.Data[off+curr : off+curr+2])
		curr += 2
		if !hasBytesAt(g.Data, off+curr, int(count)*2) {
			return nil, false
		}

		coverages := make([]glyphMatcher, int(count))
		for i := 0; i < int(count); i++ {
			coverageRel := binary.BigEndian.Uint16(g.Data[off+curr : off+curr+2])
			curr += 2
			coverage, ok := g.parseCoverageAt(off, coverageRel)
			if !ok {
				return nil, false
			}
			coverages[i] = coverageGlyphMatcher{coverage: coverage}
		}
		return coverages, true
	}

	backtrack, ok := readCoverages()
	if !ok {
		return parsedContextSubtable{}, false
	}
	input, ok := readCoverages()
	if !ok || len(input) == 0 {
		return parsedContextSubtable{}, false
	}
	lookahead, ok := readCoverages()
	if !ok {
		return parsedContextSubtable{}, false
	}

	if !hasBytesAt(g.Data, off+curr, 2) {
		return parsedContextSubtable{}, false
	}
	substCount := binary.BigEndian.Uint16(g.Data[off+curr : off+curr+2])
	curr += 2
	records, ok := readSequenceLookupRecords(g.Data, off+curr, substCount)
	if !ok {
		return parsedContextSubtable{}, false
	}

	return parsedContextSubtable{
		format: 3,
		format3Rule: contextSubstRule{
			backtrack:    backtrack,
			input:        input,
			lookahead:    lookahead,
			substRecords: records,
		},
	}, true
}

func (g *GSUB) parseContextSubRule(ruleOffset int, first glyphMatcher) (contextSubstRule, bool) {
	if !hasBytesAt(g.Data, ruleOffset, 4) {
		return contextSubstRule{}, false
	}
	glyphCount := binary.BigEndian.Uint16(g.Data[ruleOffset : ruleOffset+2])
	substCount := binary.BigEndian.Uint16(g.Data[ruleOffset+2 : ruleOffset+4])
	if glyphCount == 0 {
		return contextSubstRule{}, false
	}
	sequenceCount := int(glyphCount) - 1
	if !hasBytesAt(g.Data, ruleOffset, 4+sequenceCount*2+int(substCount)*4) {
		return contextSubstRule{}, false
	}

	input := make([]glyphMatcher, int(glyphCount))
	input[0] = first
	for i := 0; i < sequenceCount; i++ {
		input[i+1] = exactGlyphMatcher(binary.BigEndian.Uint16(g.Data[ruleOffset+4+i*2 : ruleOffset+6+i*2]))
	}
	records, ok := readSequenceLookupRecords(g.Data, ruleOffset+4+sequenceCount*2, substCount)
	if !ok {
		return contextSubstRule{}, false
	}
	return contextSubstRule{input: input, substRecords: records}, true
}

func (g *GSUB) parseContextSubClassRule(ruleOffset int, classDef ClassDefTable, first glyphMatcher) (contextSubstRule, bool) {
	if !hasBytesAt(g.Data, ruleOffset, 4) {
		return contextSubstRule{}, false
	}
	glyphCount := binary.BigEndian.Uint16(g.Data[ruleOffset : ruleOffset+2])
	substCount := binary.BigEndian.Uint16(g.Data[ruleOffset+2 : ruleOffset+4])
	if glyphCount == 0 {
		return contextSubstRule{}, false
	}
	sequenceCount := int(glyphCount) - 1
	if !hasBytesAt(g.Data, ruleOffset, 4+sequenceCount*2+int(substCount)*4) {
		return contextSubstRule{}, false
	}

	input := make([]glyphMatcher, int(glyphCount))
	input[0] = first
	for i := 0; i < sequenceCount; i++ {
		input[i+1] = classGlyphMatcher{
			classDef: classDef,
			class:    binary.BigEndian.Uint16(g.Data[ruleOffset+4+i*2 : ruleOffset+6+i*2]),
		}
	}
	records, ok := readSequenceLookupRecords(g.Data, ruleOffset+4+sequenceCount*2, substCount)
	if !ok {
		return contextSubstRule{}, false
	}
	return contextSubstRule{input: input, substRecords: records}, true
}

func (g *GSUB) parseChainSubRule(ruleOffset int, first glyphMatcher) (contextSubstRule, bool) {
	curr := ruleOffset
	backtrack, ok := g.readExactGlyphMatchers(&curr)
	if !ok {
		return contextSubstRule{}, false
	}
	input, ok := g.readChainInputExactGlyphMatchers(&curr, first)
	if !ok {
		return contextSubstRule{}, false
	}
	lookahead, ok := g.readExactGlyphMatchers(&curr)
	if !ok {
		return contextSubstRule{}, false
	}
	if !hasBytesAt(g.Data, curr, 2) {
		return contextSubstRule{}, false
	}
	substCount := binary.BigEndian.Uint16(g.Data[curr : curr+2])
	curr += 2
	records, ok := readSequenceLookupRecords(g.Data, curr, substCount)
	if !ok {
		return contextSubstRule{}, false
	}
	return contextSubstRule{backtrack: backtrack, input: input, lookahead: lookahead, substRecords: records}, true
}

func (g *GSUB) parseChainSubClassRule(ruleOffset int, backtrackClassDef, inputClassDef, lookaheadClassDef ClassDefTable, first glyphMatcher) (contextSubstRule, bool) {
	curr := ruleOffset
	backtrack, ok := g.readClassGlyphMatchers(&curr, backtrackClassDef)
	if !ok {
		return contextSubstRule{}, false
	}
	input, ok := g.readChainInputClassGlyphMatchers(&curr, inputClassDef, first)
	if !ok {
		return contextSubstRule{}, false
	}
	lookahead, ok := g.readClassGlyphMatchers(&curr, lookaheadClassDef)
	if !ok {
		return contextSubstRule{}, false
	}
	if !hasBytesAt(g.Data, curr, 2) {
		return contextSubstRule{}, false
	}
	substCount := binary.BigEndian.Uint16(g.Data[curr : curr+2])
	curr += 2
	records, ok := readSequenceLookupRecords(g.Data, curr, substCount)
	if !ok {
		return contextSubstRule{}, false
	}
	return contextSubstRule{backtrack: backtrack, input: input, lookahead: lookahead, substRecords: records}, true
}

func (g *GSUB) readExactGlyphMatchers(curr *int) ([]glyphMatcher, bool) {
	if !hasBytesAt(g.Data, *curr, 2) {
		return nil, false
	}
	count := binary.BigEndian.Uint16(g.Data[*curr : *curr+2])
	*curr += 2
	if !hasBytesAt(g.Data, *curr, int(count)*2) {
		return nil, false
	}
	matchers := make([]glyphMatcher, int(count))
	for i := 0; i < int(count); i++ {
		matchers[i] = exactGlyphMatcher(binary.BigEndian.Uint16(g.Data[*curr+i*2 : *curr+i*2+2]))
	}
	*curr += int(count) * 2
	return matchers, true
}

func (g *GSUB) readChainInputExactGlyphMatchers(curr *int, first glyphMatcher) ([]glyphMatcher, bool) {
	if !hasBytesAt(g.Data, *curr, 2) {
		return nil, false
	}
	count := binary.BigEndian.Uint16(g.Data[*curr : *curr+2])
	*curr += 2
	if count == 0 {
		return nil, false
	}
	suffixCount := int(count) - 1
	if !hasBytesAt(g.Data, *curr, suffixCount*2) {
		return nil, false
	}
	matchers := make([]glyphMatcher, int(count))
	matchers[0] = first
	for i := 0; i < suffixCount; i++ {
		matchers[i+1] = exactGlyphMatcher(binary.BigEndian.Uint16(g.Data[*curr+i*2 : *curr+i*2+2]))
	}
	*curr += suffixCount * 2
	return matchers, true
}

func (g *GSUB) readClassGlyphMatchers(curr *int, classDef ClassDefTable) ([]glyphMatcher, bool) {
	if !hasBytesAt(g.Data, *curr, 2) {
		return nil, false
	}
	count := binary.BigEndian.Uint16(g.Data[*curr : *curr+2])
	*curr += 2
	if !hasBytesAt(g.Data, *curr, int(count)*2) {
		return nil, false
	}
	matchers := make([]glyphMatcher, int(count))
	for i := 0; i < int(count); i++ {
		matchers[i] = classGlyphMatcher{
			classDef: classDef,
			class:    binary.BigEndian.Uint16(g.Data[*curr+i*2 : *curr+i*2+2]),
		}
	}
	*curr += int(count) * 2
	return matchers, true
}

func (g *GSUB) readChainInputClassGlyphMatchers(curr *int, classDef ClassDefTable, first glyphMatcher) ([]glyphMatcher, bool) {
	if !hasBytesAt(g.Data, *curr, 2) {
		return nil, false
	}
	count := binary.BigEndian.Uint16(g.Data[*curr : *curr+2])
	*curr += 2
	if count == 0 {
		return nil, false
	}
	suffixCount := int(count) - 1
	if !hasBytesAt(g.Data, *curr, suffixCount*2) {
		return nil, false
	}
	matchers := make([]glyphMatcher, int(count))
	matchers[0] = first
	for i := 0; i < suffixCount; i++ {
		matchers[i+1] = classGlyphMatcher{
			classDef: classDef,
			class:    binary.BigEndian.Uint16(g.Data[*curr+i*2 : *curr+i*2+2]),
		}
	}
	*curr += suffixCount * 2
	return matchers, true
}

func (g *GSUB) parseCoverageAt(base int, rel uint16) (CoverageTable, bool) {
	if rel == 0 {
		return nil, false
	}
	offset, ok := resolveOffset(base, rel)
	if !ok {
		return nil, false
	}
	coverage, err := parseCoverage(g.Data, offset)
	return coverage, err == nil
}

func (g *GSUB) parseOptionalClassDefAt(base int, rel uint16) (ClassDefTable, bool) {
	if rel == 0 {
		return zeroClassDef{}, true
	}
	offset, ok := resolveOffset(base, rel)
	if !ok {
		return nil, false
	}
	classDef, err := parseClassDef(g.Data, offset)
	return classDef, err == nil
}

func readSequenceLookupRecords(data []byte, offset int, count uint16) ([]chainSubstRecord, bool) {
	if !hasBytesAt(data, offset, int(count)*4) {
		return nil, false
	}
	records := make([]chainSubstRecord, int(count))
	for i := 0; i < int(count); i++ {
		recordOffset := offset + i*4
		records[i] = chainSubstRecord{
			index:       binary.BigEndian.Uint16(data[recordOffset : recordOffset+2]),
			lookupIndex: binary.BigEndian.Uint16(data[recordOffset+2 : recordOffset+4]),
		}
	}
	return records, true
}

func (g *GSUB) applyContextLookupAt(lookup *LookupTable, glyphs []int, index int, limit int, depth int, maxGlyphs int) lookupApplyResult {
	if depth >= maxGSUBNestingDepth || lookup == nil || index < 0 || index >= len(glyphs) {
		return lookupApplyResult{glyphs: glyphs}
	}
	if lookup.Type == 7 {
		resolved, ok := resolveExtensionLookup(g.Data, lookup, 7)
		if !ok {
			return lookupApplyResult{glyphs: glyphs}
		}
		lookup = resolved
	}
	if lookupIgnoresGlyph(g.GDEF, lookup, glyphs[index]) {
		return lookupApplyResult{glyphs: glyphs}
	}
	if limit > len(glyphs) {
		limit = len(glyphs)
	}
	if limit <= index {
		return lookupApplyResult{glyphs: glyphs}
	}

	switch lookup.Type {
	case 1:
		subtables := g.parseSingleSubstSubtables(lookup)
		if subst, ok := applySingleSubtablesAt(subtables, glyphs[index]); ok {
			glyphs[index] = subst
			return lookupApplyResult{
				glyphs:      glyphs,
				consumedEnd: index + 1,
				producedLen: 1,
				nextPos:     index + 1,
				matched:     true,
			}
		}
		return lookupApplyResult{glyphs: glyphs}
	case 2:
		replacement, ok := g.firstMultipleSubstitution(lookup, glyphs[index])
		if !ok {
			return lookupApplyResult{glyphs: glyphs}
		}
		if len(glyphs)-1+len(replacement) > maxGlyphs {
			return lookupApplyResult{glyphs: glyphs}
		}
		next := make([]int, 0, len(glyphs)-1+len(replacement))
		next = append(next, glyphs[:index]...)
		next = append(next, replacement...)
		next = append(next, glyphs[index+1:]...)
		return lookupApplyResult{
			glyphs:      next,
			consumedEnd: index + 1,
			producedLen: len(replacement),
			nextPos:     index + len(replacement),
			matched:     true,
		}
	case 3:
		replacement, ok := g.firstAlternateSubstitution(lookup, glyphs[index])
		if !ok {
			return lookupApplyResult{glyphs: glyphs}
		}
		glyphs[index] = replacement
		return lookupApplyResult{
			glyphs:      glyphs,
			consumedEnd: index + 1,
			producedLen: 1,
			nextPos:     index + 1,
			matched:     true,
		}
	case 4:
		match, ok := g.firstLigatureSubstitution(lookup, glyphs, index, limit)
		if !ok {
			return lookupApplyResult{glyphs: glyphs}
		}
		consumedEnd := match.componentIndexes[len(match.componentIndexes)-1] + 1
		next := make([]int, 0, len(glyphs)-len(match.componentIndexes)+1)
		next = append(next, glyphs[:index]...)
		beforeProd := len(next)
		next = append(next, match.replacement...)
		next = appendSkippedLigatureGlyphs(next, glyphs, match.componentIndexes)
		producedLen := len(next) - beforeProd
		next = append(next, glyphs[consumedEnd:]...)
		return lookupApplyResult{
			glyphs:      next,
			consumedEnd: consumedEnd,
			producedLen: producedLen,
			nextPos:     index + producedLen,
			matched:     true,
		}
	case 5:
		subtables := g.parseContextualSubtables(lookup, g.parseContextSubtable)
		return g.applyContextSubtablesAt(lookup, subtables, glyphs, index, limit, depth, maxGlyphs)
	case 6:
		subtables := g.parseContextualSubtables(lookup, g.parseChainingContextSubtable)
		return g.applyContextSubtablesAt(lookup, subtables, glyphs, index, limit, depth, maxGlyphs)
	case 8:
		subtables := g.parseReverseChainSubtables(lookup)
		if subst, ok := applyReverseChainSubtablesAt(g.GDEF, lookup, subtables, glyphs, index); ok {
			glyphs[index] = subst
			return lookupApplyResult{
				glyphs:      glyphs,
				consumedEnd: index + 1,
				producedLen: 1,
				nextPos:     index + 1,
				matched:     true,
			}
		}
		return lookupApplyResult{glyphs: glyphs}
	default:
		return lookupApplyResult{glyphs: glyphs}
	}
}

func (g *GSUB) applyMultipleSubst(lookup *LookupTable, glyphs []int, maxGlyphs int) []int {
	out := make([]int, 0, len(glyphs))
	for _, gid := range glyphs {
		if lookupIgnoresGlyph(g.GDEF, lookup, gid) {
			out = append(out, gid)
			continue
		}
		replacement, ok := g.firstMultipleSubstitution(lookup, gid)
		if ok && len(out)+len(replacement) <= maxGlyphs {
			out = append(out, replacement...)
			continue
		}
		out = append(out, gid)
	}
	return out
}

func (g *GSUB) firstMultipleSubstitution(lookup *LookupTable, glyphID int) ([]int, bool) {
	for _, off := range lookup.getSubtableOffsets() {
		if !hasBytesAt(g.Data, off, 6) {
			continue
		}
		d := g.Data[off:]
		format := binary.BigEndian.Uint16(d[0:2])
		if format != 1 {
			continue
		}
		coverage, ok := g.parseCoverageAt(off, binary.BigEndian.Uint16(d[2:4]))
		if !ok {
			continue
		}
		sequenceCount := binary.BigEndian.Uint16(d[4:6])
		if !hasBytesAt(g.Data, off, 6+int(sequenceCount)*2) {
			continue
		}
		coverageIndex := coverage.GetIndex(glyphID)
		if coverageIndex < 0 || coverageIndex >= int(sequenceCount) {
			continue
		}
		sequenceRel := binary.BigEndian.Uint16(d[6+coverageIndex*2 : 8+coverageIndex*2])
		sequenceOffset, ok := resolveOffset(off, sequenceRel)
		if !ok || !hasBytesAt(g.Data, sequenceOffset, 2) {
			continue
		}
		glyphCount := binary.BigEndian.Uint16(g.Data[sequenceOffset : sequenceOffset+2])
		if !hasBytesAt(g.Data, sequenceOffset, 2+int(glyphCount)*2) {
			continue
		}
		replacement := make([]int, int(glyphCount))
		for i := 0; i < int(glyphCount); i++ {
			replacement[i] = int(binary.BigEndian.Uint16(g.Data[sequenceOffset+2+i*2 : sequenceOffset+4+i*2]))
		}
		return replacement, true
	}
	return nil, false
}

func (g *GSUB) applyAlternateSubst(lookup *LookupTable, glyphs []int) []int {
	out := make([]int, len(glyphs))
	copy(out, glyphs)
	for i, gid := range out {
		if lookupIgnoresGlyph(g.GDEF, lookup, gid) {
			continue
		}
		if replacement, ok := g.firstAlternateSubstitution(lookup, gid); ok {
			out[i] = replacement
		}
	}
	return out
}

func (g *GSUB) firstAlternateSubstitution(lookup *LookupTable, glyphID int) (int, bool) {
	for _, off := range lookup.getSubtableOffsets() {
		if !hasBytesAt(g.Data, off, 6) {
			continue
		}
		d := g.Data[off:]
		format := binary.BigEndian.Uint16(d[0:2])
		if format != 1 {
			continue
		}
		coverage, ok := g.parseCoverageAt(off, binary.BigEndian.Uint16(d[2:4]))
		if !ok {
			continue
		}
		alternateSetCount := binary.BigEndian.Uint16(d[4:6])
		if !hasBytesAt(g.Data, off, 6+int(alternateSetCount)*2) {
			continue
		}
		coverageIndex := coverage.GetIndex(glyphID)
		if coverageIndex < 0 || coverageIndex >= int(alternateSetCount) {
			continue
		}
		alternateSetRel := binary.BigEndian.Uint16(d[6+coverageIndex*2 : 8+coverageIndex*2])
		alternateSetOffset, ok := resolveOffset(off, alternateSetRel)
		if !ok || !hasBytesAt(g.Data, alternateSetOffset, 4) {
			continue
		}
		glyphCount := binary.BigEndian.Uint16(g.Data[alternateSetOffset : alternateSetOffset+2])
		if glyphCount == 0 || !hasBytesAt(g.Data, alternateSetOffset, 2+int(glyphCount)*2) {
			continue
		}
		return int(binary.BigEndian.Uint16(g.Data[alternateSetOffset+2 : alternateSetOffset+4])), true
	}
	return 0, false
}

type parsedSingleSubstSubtable struct {
	format      uint16
	coverage    CoverageTable
	delta       int16
	substitutes []uint16
}

func (g *GSUB) parseSingleSubstSubtables(lookup *LookupTable) []parsedSingleSubstSubtable {
	offsets := lookup.getSubtableOffsets()
	subtables := make([]parsedSingleSubstSubtable, 0, len(offsets))
	for _, off := range offsets {
		if !hasBytesAt(g.Data, off, 6) {
			continue
		}
		d := g.Data[off:]
		format := binary.BigEndian.Uint16(d[0:2])
		coverage, ok := g.parseCoverageAt(off, binary.BigEndian.Uint16(d[2:4]))
		if !ok {
			continue
		}
		switch format {
		case 1:
			subtables = append(subtables, parsedSingleSubstSubtable{
				format:   1,
				coverage: coverage,
				delta:    int16(binary.BigEndian.Uint16(d[4:6])),
			})
		case 2:
			count := binary.BigEndian.Uint16(d[4:6])
			if !hasBytesAt(g.Data, off, 6+int(count)*2) {
				continue
			}
			substitutes := make([]uint16, int(count))
			for i := 0; i < int(count); i++ {
				substitutes[i] = binary.BigEndian.Uint16(d[6+i*2 : 8+i*2])
			}
			subtables = append(subtables, parsedSingleSubstSubtable{
				format:      2,
				coverage:    coverage,
				substitutes: substitutes,
			})
		}
	}
	return subtables
}

func applySingleSubtablesAt(subtables []parsedSingleSubstSubtable, gid int) (int, bool) {
	for i := range subtables {
		st := &subtables[i]
		idx := st.coverage.GetIndex(gid)
		if idx < 0 {
			continue
		}
		if st.format == 1 {
			return int(uint16(int32(gid) + int32(st.delta))), true
		}
		if idx < len(st.substitutes) {
			return int(st.substitutes[idx]), true
		}
	}
	return gid, false
}

func (g *GSUB) applySingleSubst(lookup *LookupTable, glyphs []int) []int {
	newGlyphs := make([]int, len(glyphs))
	copy(newGlyphs, glyphs)

	subtables := g.parseSingleSubstSubtables(lookup)
	if len(subtables) == 0 {
		return newGlyphs
	}

	for i, gid := range newGlyphs {
		if lookupIgnoresGlyph(g.GDEF, lookup, gid) {
			continue
		}
		if subst, ok := applySingleSubtablesAt(subtables, gid); ok {
			newGlyphs[i] = subst
		}
	}
	return newGlyphs
}

func (g *GSUB) applyLigatureSubst(lookup *LookupTable, glyphs []int) []int {
	if len(glyphs) == 0 {
		return glyphs
	}

	newGlyphs := make([]int, 0, len(glyphs))
	for i := 0; i < len(glyphs); {
		match, ok := g.firstLigatureSubstitution(lookup, glyphs, i, len(glyphs))
		if ok {
			newGlyphs = append(newGlyphs, match.replacement...)
			newGlyphs = appendSkippedLigatureGlyphs(newGlyphs, glyphs, match.componentIndexes)
			i = match.componentIndexes[len(match.componentIndexes)-1] + 1
			continue
		}
		newGlyphs = append(newGlyphs, glyphs[i])
		i++
	}
	return newGlyphs
}

type ligatureSubstitutionMatch struct {
	replacement      []int
	componentIndexes []int
}

func appendSkippedLigatureGlyphs(out []int, glyphs []int, componentIndexes []int) []int {
	if len(componentIndexes) == 0 {
		return out
	}
	componentSet := make(map[int]bool, len(componentIndexes))
	for _, index := range componentIndexes {
		componentSet[index] = true
	}
	for i := componentIndexes[0] + 1; i < componentIndexes[len(componentIndexes)-1]; i++ {
		if !componentSet[i] {
			out = append(out, glyphs[i])
		}
	}
	return out
}

func (g *GSUB) firstLigatureSubstitution(lookup *LookupTable, glyphs []int, start int, limit int) (ligatureSubstitutionMatch, bool) {
	if lookup == nil || start < 0 || start >= len(glyphs) || lookupIgnoresGlyph(g.GDEF, lookup, glyphs[start]) {
		return ligatureSubstitutionMatch{}, false
	}
	if limit > len(glyphs) {
		limit = len(glyphs)
	}
	for _, off := range lookup.getSubtableOffsets() {
		if !hasBytesAt(g.Data, off, 6) {
			continue
		}
		d := g.Data[off:]
		format := binary.BigEndian.Uint16(d[0:2])
		if format != 1 {
			continue
		}
		coverage, ok := g.parseCoverageAt(off, binary.BigEndian.Uint16(d[2:4]))
		if !ok {
			continue
		}

		ligSetCount := binary.BigEndian.Uint16(d[4:6])
		if !hasBytesAt(g.Data, off, 6+int(ligSetCount)*2) {
			continue
		}
		covIdx := coverage.GetIndex(glyphs[start])
		if covIdx < 0 || covIdx >= int(ligSetCount) {
			continue
		}

		ligSetRel := binary.BigEndian.Uint16(d[6+covIdx*2 : 8+covIdx*2])
		ligSetOffset, ok := resolveOffset(off, ligSetRel)
		if !ok || !hasBytesAt(g.Data, ligSetOffset, 2) {
			continue
		}
		ligSetData := g.Data[ligSetOffset:]
		ligCount := binary.BigEndian.Uint16(ligSetData[0:2])
		if !hasBytesAt(g.Data, ligSetOffset, 2+int(ligCount)*2) {
			continue
		}

		for i := 0; i < int(ligCount); i++ {
			ligRel := binary.BigEndian.Uint16(ligSetData[2+i*2 : 4+i*2])
			ligOffset, ok := resolveOffset(ligSetOffset, ligRel)
			if !ok || !hasBytesAt(g.Data, ligOffset, 4) {
				continue
			}
			ligData := g.Data[ligOffset:]
			ligGlyph := binary.BigEndian.Uint16(ligData[0:2])
			compCount := binary.BigEndian.Uint16(ligData[2:4])
			if compCount == 0 {
				continue
			}
			if !hasBytesAt(g.Data, ligOffset, 4+(int(compCount)-1)*2) {
				continue
			}

			match := true
			componentIndexes := make([]int, int(compCount))
			componentIndexes[0] = start
			componentIndex := start
			for j := 1; j < int(compCount); j++ {
				componentGlyph := binary.BigEndian.Uint16(ligData[4+(j-1)*2 : 6+(j-1)*2])
				componentIndex = nextLookupGlyphIndex(g.GDEF, lookup, glyphs, componentIndex+1)
				if componentIndex < 0 || componentIndex >= limit || glyphs[componentIndex] != int(componentGlyph) {
					match = false
					break
				}
				componentIndexes[j] = componentIndex
			}
			if match {
				return ligatureSubstitutionMatch{
					replacement:      []int{int(ligGlyph)},
					componentIndexes: componentIndexes,
				}, true
			}
		}
	}
	return ligatureSubstitutionMatch{}, false
}

type parsedReverseChainSubtable struct {
	coverage    CoverageTable
	backtrack   []glyphMatcher
	lookahead   []glyphMatcher
	substitutes []uint16
}

func (g *GSUB) parseReverseChainSubtables(lookup *LookupTable) []parsedReverseChainSubtable {
	offsets := lookup.getSubtableOffsets()
	subtables := make([]parsedReverseChainSubtable, 0, len(offsets))
	for _, off := range offsets {
		if !hasBytesAt(g.Data, off, 6) {
			continue
		}
		d := g.Data[off:]
		format := binary.BigEndian.Uint16(d[0:2])
		if format != 1 {
			continue
		}
		coverage, ok := g.parseCoverageAt(off, binary.BigEndian.Uint16(d[2:4]))
		if !ok {
			continue
		}

		curr := off + 4
		backtrack, ok := g.readCoverageMatchers(off, &curr)
		if !ok {
			continue
		}
		lookahead, ok := g.readCoverageMatchers(off, &curr)
		if !ok || !hasBytesAt(g.Data, curr, 2) {
			continue
		}
		substituteCount := binary.BigEndian.Uint16(g.Data[curr : curr+2])
		curr += 2
		if !hasBytesAt(g.Data, curr, int(substituteCount)*2) {
			continue
		}

		substitutes := make([]uint16, int(substituteCount))
		for i := 0; i < int(substituteCount); i++ {
			substitutes[i] = binary.BigEndian.Uint16(g.Data[curr+i*2 : curr+i*2+2])
		}
		subtables = append(subtables, parsedReverseChainSubtable{
			coverage:    coverage,
			backtrack:   backtrack,
			lookahead:   lookahead,
			substitutes: substitutes,
		})
	}
	return subtables
}

func applyReverseChainSubtablesAt(gdef *GDEF, lookup *LookupTable, subtables []parsedReverseChainSubtable, glyphs []int, index int) (int, bool) {
	if index < 0 || index >= len(glyphs) || lookupIgnoresGlyph(gdef, lookup, glyphs[index]) {
		return 0, false
	}
	for si := range subtables {
		st := &subtables[si]
		coverageIndex := st.coverage.GetIndex(glyphs[index])
		if coverageIndex < 0 || coverageIndex >= len(st.substitutes) {
			continue
		}
		rule := contextSubstRule{
			backtrack: st.backtrack,
			input:     []glyphMatcher{coverageIndexGlyphMatcher{coverage: st.coverage, index: coverageIndex}},
			lookahead: st.lookahead,
		}
		if _, ok := rule.matchIndexes(gdef, lookup, glyphs, index, len(glyphs)); ok {
			return int(st.substitutes[coverageIndex]), true
		}
	}
	return 0, false
}

func (g *GSUB) applyReverseChainingContextSingleSubst(lookup *LookupTable, glyphs []int) []int {
	out := make([]int, len(glyphs))
	copy(out, glyphs)

	subtables := g.parseReverseChainSubtables(lookup)
	if len(subtables) == 0 {
		return out
	}

	// OpenType: ReverseChainingContextSingleSubst iterates right-to-left,
	// trying subtables 0..N-1 at each glyph position and stopping on first match.
	for i := len(out) - 1; i >= 0; i-- {
		if subst, ok := applyReverseChainSubtablesAt(g.GDEF, lookup, subtables, out, i); ok {
			out[i] = subst
		}
	}

	return out
}

func (g *GSUB) readCoverageMatchers(base int, curr *int) ([]glyphMatcher, bool) {
	if !hasBytesAt(g.Data, *curr, 2) {
		return nil, false
	}
	count := binary.BigEndian.Uint16(g.Data[*curr : *curr+2])
	*curr += 2
	if !hasBytesAt(g.Data, *curr, int(count)*2) {
		return nil, false
	}
	matchers := make([]glyphMatcher, int(count))
	for i := 0; i < int(count); i++ {
		coverageRel := binary.BigEndian.Uint16(g.Data[*curr+i*2 : *curr+i*2+2])
		coverage, ok := g.parseCoverageAt(base, coverageRel)
		if !ok {
			return nil, false
		}
		matchers[i] = coverageGlyphMatcher{coverage: coverage}
	}
	*curr += int(count) * 2
	return matchers, true
}
