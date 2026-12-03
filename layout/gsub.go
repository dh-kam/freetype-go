package layout

import (
	"encoding/binary"
	"fmt"
	"sync"
)

const (
	maxGSUBNestingDepth = maxLayoutNestingDepth
	minGSUBGlyphCap     = 4096
	maxGSUBGlyphCap     = 1 << 20
)

type gsubCache struct {
	single       map[int]parsedSingleSubstSubtable
	multiple     map[int]parsedMultipleSubstSubtable
	alternate    map[int]parsedAlternateSubstSubtable
	ligature     map[int]parsedLigatureSubstSubtable
	context      map[int]parsedContextSubtable
	chainContext map[int]parsedContextSubtable
	reverseChain map[int]parsedReverseChainSubtable
}

type gsubSession struct {
	maxGlyphs int
	opsLeft   int
}

func newGSUBSession(inputLen int) *gsubSession {
	return &gsubSession{
		maxGlyphs: gsubGlyphLimit(inputLen),
		opsLeft:   layoutOpBudget(inputLen),
	}
}

func (s *gsubSession) consumeOp() bool {
	if s == nil {
		return true
	}
	if s.opsLeft <= 0 {
		return false
	}
	s.opsLeft--
	return true
}

// GSUB represents the Glyph Substitution table.
type GSUB struct {
	VersionMajor uint16
	VersionMinor uint16
	ScriptList   *ScriptList
	FeatureList  *FeatureList
	LookupList   *LookupList
	GDEF         *GDEF
	Data         []byte

	cacheMu sync.RWMutex
	cache   *gsubCache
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

func (g *GSUB) ensureCacheLocked() *gsubCache {
	if g.cache == nil {
		g.cache = &gsubCache{
			single:       make(map[int]parsedSingleSubstSubtable),
			multiple:     make(map[int]parsedMultipleSubstSubtable),
			alternate:    make(map[int]parsedAlternateSubstSubtable),
			ligature:     make(map[int]parsedLigatureSubstSubtable),
			context:      make(map[int]parsedContextSubtable),
			chainContext: make(map[int]parsedContextSubtable),
			reverseChain: make(map[int]parsedReverseChainSubtable),
		}
	}
	return g.cache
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
	session := newGSUBSession(len(glyphs))
	for _, lookup := range g.LookupList.Lookups {
		if !session.consumeOp() {
			break
		}
		out = g.applyLookupSession(lookup, out, session)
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

	// Enforce a single maxOutputGlyphs cap and total op budget derived from the
	// ORIGINAL input glyph count across ALL lookups so sequential MultipleSubst
	// lookups cannot exponentially expand 1 glyph to 2^30 glyphs.
	session := newGSUBSession(len(glyphs))
	for i, lookup := range g.LookupList.Lookups {
		if activeLookups[i] {
			if !session.consumeOp() {
				break
			}
			out = g.applyLookupSession(lookup, out, session)
		}
	}

	return out
}

func gsubGlyphLimit(inputLen int) int {
	if inputLen < 0 {
		inputLen = 0
	}
	if inputLen > maxGSUBGlyphCap/64 {
		if inputLen > maxGSUBGlyphCap {
			return inputLen
		}
		return maxGSUBGlyphCap
	}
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
	session := newGSUBSession(len(glyphs))
	return g.applyLookupSession(lookup, glyphs, session)
}

func (g *GSUB) applyLookupSession(lookup *LookupTable, glyphs []int, session *gsubSession) []int {
	if lookup == nil || len(glyphs) == 0 || !session.consumeOp() {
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

	switch lookup.Type {
	case 1: // Single Substitution
		return g.applySingleSubstSession(lookup, glyphs, session)
	case 2: // Multiple Substitution
		return g.applyMultipleSubstSession(lookup, glyphs, session)
	case 3: // Alternate Substitution
		return g.applyAlternateSubstSession(lookup, glyphs, session)
	case 4: // Ligature Substitution
		return g.applyLigatureSubstSession(lookup, glyphs, session)
	case 5: // Contextual Substitution
		return g.applyContextSubstSession(lookup, glyphs, session)
	case 6: // Chaining Contextual Substitution
		return g.applyChainingContextSubstSession(lookup, glyphs, session)
	case 8: // Reverse Chaining Contextual Single Substitution
		return g.applyReverseChainingContextSingleSubstSession(lookup, glyphs, session)
	default:
		out := make([]int, len(glyphs))
		copy(out, glyphs)
		return out
	}
}

type lookupApplyResult struct {
	glyphs      []int
	consumedEnd int
	producedLen int
	nextPos     int
	matched     bool
}

func (g *GSUB) getContextSubtable(off int, chained bool) (parsedContextSubtable, bool) {
	g.cacheMu.RLock()
	if g.cache != nil {
		if chained {
			if st, ok := g.cache.chainContext[off]; ok {
				g.cacheMu.RUnlock()
				return st, st.valid
			}
		} else {
			if st, ok := g.cache.context[off]; ok {
				g.cacheMu.RUnlock()
				return st, st.valid
			}
		}
	}
	g.cacheMu.RUnlock()

	var parsed parsedContextSubtable
	var ok bool
	if chained {
		parsed, ok = parseChainingContextSubtableData(g.Data, off)
	} else {
		parsed, ok = parseContextSubtableData(g.Data, off)
	}
	parsed.valid = ok

	g.cacheMu.Lock()
	c := g.ensureCacheLocked()
	if chained {
		c.chainContext[off] = parsed
	} else {
		c.context[off] = parsed
	}
	g.cacheMu.Unlock()
	return parsed, ok
}

func (g *GSUB) getContextualSubtables(lookup *LookupTable, chained bool) []parsedContextSubtable {
	offsets := lookup.getSubtableOffsets()
	subtables := make([]parsedContextSubtable, 0, len(offsets))
	for _, off := range offsets {
		if st, ok := g.getContextSubtable(off, chained); ok {
			subtables = append(subtables, st)
		}
	}
	return subtables
}

func (g *GSUB) applyContextSubstSession(lookup *LookupTable, glyphs []int, session *gsubSession) []int {
	return g.applyContextualSubstSession(lookup, glyphs, false, session)
}

func (g *GSUB) applyChainingContextSubstSession(lookup *LookupTable, glyphs []int, session *gsubSession) []int {
	return g.applyContextualSubstSession(lookup, glyphs, true, session)
}

func (g *GSUB) applyContextualSubstSession(lookup *LookupTable, glyphs []int, chained bool, session *gsubSession) []int {
	out := make([]int, len(glyphs))
	copy(out, glyphs)
	if g.LookupList == nil || len(out) == 0 {
		return out
	}

	subtables := g.getContextualSubtables(lookup, chained)
	if len(subtables) == 0 {
		return out
	}

	// OpenType: iterate glyph positions on the outside, trying subtables 0..N-1
	// in order at each position and stopping at the first matching rule/subtable.
	for i := 0; i < len(out); {
		if !session.consumeOp() {
			break
		}
		if lookupIgnoresGlyph(g.GDEF, lookup, out[i]) {
			i++
			continue
		}
		origLen := len(out)
		res := g.applyContextSubtablesAt(lookup, subtables, out, i, len(out), 0, session)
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

func (g *GSUB) applyContextSubtablesAt(
	lookup *LookupTable,
	subtables []parsedContextSubtable,
	glyphs []int,
	index int,
	limit int,
	depth int,
	session *gsubSession,
) lookupApplyResult {
	if depth >= maxGSUBNestingDepth || g.LookupList == nil || !session.consumeOp() {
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
		return g.executeContextRule(rule, inputIndexes, glyphs, index, depth, session)
	}
	return lookupApplyResult{glyphs: glyphs}
}

func (g *GSUB) executeContextRule(
	rule *contextSubstRule,
	inputIndexes []int,
	glyphs []int,
	index int,
	depth int,
	session *gsubSession,
) lookupApplyResult {
	origConsumedEnd := inputIndexes[len(inputIndexes)-1] + 1
	inputEnd := origConsumedEnd
	out := glyphs

	for _, rec := range rule.substRecords {
		if !session.consumeOp() {
			break
		}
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
		res := g.applyContextLookupAt(g.LookupList.Lookups[rec.lookupIndex], out, targetIndex, inputEnd, depth+1, session)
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

func (g *GSUB) applyContextLookupAt(lookup *LookupTable, glyphs []int, index int, limit int, depth int, session *gsubSession) lookupApplyResult {
	if depth >= maxGSUBNestingDepth || lookup == nil || index < 0 || index >= len(glyphs) || !session.consumeOp() {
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
		subtables := g.getSingleSubstSubtables(lookup)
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
		subtables := g.getMultipleSubstSubtables(lookup)
		replacement, ok := g.firstMultipleSubstitutionFrom(subtables, glyphs[index])
		if !ok {
			return lookupApplyResult{glyphs: glyphs}
		}
		if len(glyphs)-1+len(replacement) > session.maxGlyphs {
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
		subtables := g.getAlternateSubstSubtables(lookup)
		replacement, ok := g.firstAlternateSubstitutionFrom(subtables, glyphs[index])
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
		subtables := g.getLigatureSubstSubtables(lookup)
		match, ok := g.firstLigatureSubstitutionFrom(lookup, subtables, glyphs, index, limit)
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
		subtables := g.getContextualSubtables(lookup, false)
		return g.applyContextSubtablesAt(lookup, subtables, glyphs, index, limit, depth, session)
	case 6:
		subtables := g.getContextualSubtables(lookup, true)
		return g.applyContextSubtablesAt(lookup, subtables, glyphs, index, limit, depth, session)
	case 8:
		subtables := g.getReverseChainSubtables(lookup)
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

type parsedMultipleSubstSubtable struct {
	valid         bool
	off           int
	coverage      CoverageTable
	sequenceCount uint16
}

func (g *GSUB) getMultipleSubstSubtables(lookup *LookupTable) []parsedMultipleSubstSubtable {
	offsets := lookup.getSubtableOffsets()
	subtables := make([]parsedMultipleSubstSubtable, 0, len(offsets))
	for _, off := range offsets {
		g.cacheMu.RLock()
		var cached parsedMultipleSubstSubtable
		var found bool
		if g.cache != nil {
			cached, found = g.cache.multiple[off]
		}
		g.cacheMu.RUnlock()

		if found {
			if cached.valid {
				subtables = append(subtables, cached)
			}
			continue
		}

		parsed := g.parseMultipleSubstSubtableAt(off)
		g.cacheMu.Lock()
		g.ensureCacheLocked().multiple[off] = parsed
		g.cacheMu.Unlock()
		if parsed.valid {
			subtables = append(subtables, parsed)
		}
	}
	return subtables
}

func (g *GSUB) parseMultipleSubstSubtableAt(off int) parsedMultipleSubstSubtable {
	if !hasBytesAt(g.Data, off, 6) {
		return parsedMultipleSubstSubtable{}
	}
	d := g.Data[off:]
	if binary.BigEndian.Uint16(d[0:2]) != 1 {
		return parsedMultipleSubstSubtable{}
	}
	coverage, ok := parseCoverageAtData(g.Data, off, binary.BigEndian.Uint16(d[2:4]))
	if !ok {
		return parsedMultipleSubstSubtable{}
	}
	sequenceCount := binary.BigEndian.Uint16(d[4:6])
	if !hasBytesAt(g.Data, off, 6+int(sequenceCount)*2) {
		return parsedMultipleSubstSubtable{}
	}
	return parsedMultipleSubstSubtable{
		valid:         true,
		off:           off,
		coverage:      coverage,
		sequenceCount: sequenceCount,
	}
}

func (g *GSUB) applyMultipleSubstSession(lookup *LookupTable, glyphs []int, session *gsubSession) []int {
	subtables := g.getMultipleSubstSubtables(lookup)
	if len(subtables) == 0 {
		out := make([]int, len(glyphs))
		copy(out, glyphs)
		return out
	}

	out := make([]int, 0, len(glyphs))
	for idx, gid := range glyphs {
		if !session.consumeOp() {
			out = append(out, glyphs[idx:]...)
			break
		}
		if lookupIgnoresGlyph(g.GDEF, lookup, gid) {
			out = append(out, gid)
			continue
		}
		replacement, ok := g.firstMultipleSubstitutionFrom(subtables, gid)
		remaining := len(glyphs) - 1 - idx
		if ok && len(out)+len(replacement)+remaining <= session.maxGlyphs {
			out = append(out, replacement...)
			continue
		}
		out = append(out, gid)
	}
	return out
}

func (g *GSUB) firstMultipleSubstitutionFrom(subtables []parsedMultipleSubstSubtable, glyphID int) ([]int, bool) {
	for si := range subtables {
		st := &subtables[si]
		coverageIndex := st.coverage.GetIndex(glyphID)
		if coverageIndex < 0 || coverageIndex >= int(st.sequenceCount) {
			continue
		}
		sequenceRel := binary.BigEndian.Uint16(g.Data[st.off+6+coverageIndex*2 : st.off+8+coverageIndex*2])
		sequenceOffset, ok := resolveOffset(st.off, sequenceRel)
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

type parsedAlternateSubstSubtable struct {
	valid             bool
	off               int
	coverage          CoverageTable
	alternateSetCount uint16
}

func (g *GSUB) getAlternateSubstSubtables(lookup *LookupTable) []parsedAlternateSubstSubtable {
	offsets := lookup.getSubtableOffsets()
	subtables := make([]parsedAlternateSubstSubtable, 0, len(offsets))
	for _, off := range offsets {
		g.cacheMu.RLock()
		var cached parsedAlternateSubstSubtable
		var found bool
		if g.cache != nil {
			cached, found = g.cache.alternate[off]
		}
		g.cacheMu.RUnlock()

		if found {
			if cached.valid {
				subtables = append(subtables, cached)
			}
			continue
		}

		parsed := g.parseAlternateSubstSubtableAt(off)
		g.cacheMu.Lock()
		g.ensureCacheLocked().alternate[off] = parsed
		g.cacheMu.Unlock()
		if parsed.valid {
			subtables = append(subtables, parsed)
		}
	}
	return subtables
}

func (g *GSUB) parseAlternateSubstSubtableAt(off int) parsedAlternateSubstSubtable {
	if !hasBytesAt(g.Data, off, 6) {
		return parsedAlternateSubstSubtable{}
	}
	d := g.Data[off:]
	if binary.BigEndian.Uint16(d[0:2]) != 1 {
		return parsedAlternateSubstSubtable{}
	}
	coverage, ok := parseCoverageAtData(g.Data, off, binary.BigEndian.Uint16(d[2:4]))
	if !ok {
		return parsedAlternateSubstSubtable{}
	}
	alternateSetCount := binary.BigEndian.Uint16(d[4:6])
	if !hasBytesAt(g.Data, off, 6+int(alternateSetCount)*2) {
		return parsedAlternateSubstSubtable{}
	}
	return parsedAlternateSubstSubtable{
		valid:             true,
		off:               off,
		coverage:          coverage,
		alternateSetCount: alternateSetCount,
	}
}

func (g *GSUB) applyAlternateSubstSession(lookup *LookupTable, glyphs []int, session *gsubSession) []int {
	out := make([]int, len(glyphs))
	copy(out, glyphs)
	subtables := g.getAlternateSubstSubtables(lookup)
	if len(subtables) == 0 {
		return out
	}
	for i, gid := range out {
		if !session.consumeOp() {
			break
		}
		if lookupIgnoresGlyph(g.GDEF, lookup, gid) {
			continue
		}
		if replacement, ok := g.firstAlternateSubstitutionFrom(subtables, gid); ok {
			out[i] = replacement
		}
	}
	return out
}

func (g *GSUB) firstAlternateSubstitutionFrom(subtables []parsedAlternateSubstSubtable, glyphID int) (int, bool) {
	for si := range subtables {
		st := &subtables[si]
		coverageIndex := st.coverage.GetIndex(glyphID)
		if coverageIndex < 0 || coverageIndex >= int(st.alternateSetCount) {
			continue
		}
		alternateSetRel := binary.BigEndian.Uint16(g.Data[st.off+6+coverageIndex*2 : st.off+8+coverageIndex*2])
		alternateSetOffset, ok := resolveOffset(st.off, alternateSetRel)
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
	valid       bool
	format      uint16
	coverage    CoverageTable
	delta       int16
	substitutes []uint16
}

func (g *GSUB) getSingleSubstSubtables(lookup *LookupTable) []parsedSingleSubstSubtable {
	offsets := lookup.getSubtableOffsets()
	subtables := make([]parsedSingleSubstSubtable, 0, len(offsets))
	for _, off := range offsets {
		g.cacheMu.RLock()
		var cached parsedSingleSubstSubtable
		var found bool
		if g.cache != nil {
			cached, found = g.cache.single[off]
		}
		g.cacheMu.RUnlock()

		if found {
			if cached.valid {
				subtables = append(subtables, cached)
			}
			continue
		}

		parsed := g.parseSingleSubstSubtableAt(off)
		g.cacheMu.Lock()
		g.ensureCacheLocked().single[off] = parsed
		g.cacheMu.Unlock()
		if parsed.valid {
			subtables = append(subtables, parsed)
		}
	}
	return subtables
}

func (g *GSUB) parseSingleSubstSubtableAt(off int) parsedSingleSubstSubtable {
	if !hasBytesAt(g.Data, off, 6) {
		return parsedSingleSubstSubtable{}
	}
	d := g.Data[off:]
	format := binary.BigEndian.Uint16(d[0:2])
	coverage, ok := parseCoverageAtData(g.Data, off, binary.BigEndian.Uint16(d[2:4]))
	if !ok {
		return parsedSingleSubstSubtable{}
	}
	switch format {
	case 1:
		return parsedSingleSubstSubtable{
			valid:    true,
			format:   1,
			coverage: coverage,
			delta:    int16(binary.BigEndian.Uint16(d[4:6])),
		}
	case 2:
		count := binary.BigEndian.Uint16(d[4:6])
		if !hasBytesAt(g.Data, off, 6+int(count)*2) {
			return parsedSingleSubstSubtable{}
		}
		substitutes := make([]uint16, int(count))
		for i := 0; i < int(count); i++ {
			substitutes[i] = binary.BigEndian.Uint16(d[6+i*2 : 8+i*2])
		}
		return parsedSingleSubstSubtable{
			valid:       true,
			format:      2,
			coverage:    coverage,
			substitutes: substitutes,
		}
	default:
		return parsedSingleSubstSubtable{}
	}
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

func (g *GSUB) applySingleSubstSession(lookup *LookupTable, glyphs []int, session *gsubSession) []int {
	newGlyphs := make([]int, len(glyphs))
	copy(newGlyphs, glyphs)

	subtables := g.getSingleSubstSubtables(lookup)
	if len(subtables) == 0 {
		return newGlyphs
	}

	for i, gid := range newGlyphs {
		if !session.consumeOp() {
			break
		}
		if lookupIgnoresGlyph(g.GDEF, lookup, gid) {
			continue
		}
		if subst, ok := applySingleSubtablesAt(subtables, gid); ok {
			newGlyphs[i] = subst
		}
	}
	return newGlyphs
}

type parsedLigatureSubstSubtable struct {
	valid       bool
	off         int
	coverage    CoverageTable
	ligSetCount uint16
}

func (g *GSUB) getLigatureSubstSubtables(lookup *LookupTable) []parsedLigatureSubstSubtable {
	offsets := lookup.getSubtableOffsets()
	subtables := make([]parsedLigatureSubstSubtable, 0, len(offsets))
	for _, off := range offsets {
		g.cacheMu.RLock()
		var cached parsedLigatureSubstSubtable
		var found bool
		if g.cache != nil {
			cached, found = g.cache.ligature[off]
		}
		g.cacheMu.RUnlock()

		if found {
			if cached.valid {
				subtables = append(subtables, cached)
			}
			continue
		}

		parsed := g.parseLigatureSubstSubtableAt(off)
		g.cacheMu.Lock()
		g.ensureCacheLocked().ligature[off] = parsed
		g.cacheMu.Unlock()
		if parsed.valid {
			subtables = append(subtables, parsed)
		}
	}
	return subtables
}

func (g *GSUB) parseLigatureSubstSubtableAt(off int) parsedLigatureSubstSubtable {
	if !hasBytesAt(g.Data, off, 6) {
		return parsedLigatureSubstSubtable{}
	}
	d := g.Data[off:]
	if binary.BigEndian.Uint16(d[0:2]) != 1 {
		return parsedLigatureSubstSubtable{}
	}
	coverage, ok := parseCoverageAtData(g.Data, off, binary.BigEndian.Uint16(d[2:4]))
	if !ok {
		return parsedLigatureSubstSubtable{}
	}
	ligSetCount := binary.BigEndian.Uint16(d[4:6])
	if !hasBytesAt(g.Data, off, 6+int(ligSetCount)*2) {
		return parsedLigatureSubstSubtable{}
	}
	return parsedLigatureSubstSubtable{
		valid:       true,
		off:         off,
		coverage:    coverage,
		ligSetCount: ligSetCount,
	}
}

func (g *GSUB) applyLigatureSubstSession(lookup *LookupTable, glyphs []int, session *gsubSession) []int {
	if len(glyphs) == 0 {
		return glyphs
	}

	subtables := g.getLigatureSubstSubtables(lookup)
	if len(subtables) == 0 {
		out := make([]int, len(glyphs))
		copy(out, glyphs)
		return out
	}

	newGlyphs := make([]int, 0, len(glyphs))
	for i := 0; i < len(glyphs); {
		if !session.consumeOp() {
			newGlyphs = append(newGlyphs, glyphs[i:]...)
			break
		}
		match, ok := g.firstLigatureSubstitutionFrom(lookup, subtables, glyphs, i, len(glyphs))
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

func (g *GSUB) firstLigatureSubstitutionFrom(lookup *LookupTable, subtables []parsedLigatureSubstSubtable, glyphs []int, start int, limit int) (ligatureSubstitutionMatch, bool) {
	if lookup == nil || start < 0 || start >= len(glyphs) || lookupIgnoresGlyph(g.GDEF, lookup, glyphs[start]) {
		return ligatureSubstitutionMatch{}, false
	}
	if limit > len(glyphs) {
		limit = len(glyphs)
	}
	for si := range subtables {
		st := &subtables[si]
		covIdx := st.coverage.GetIndex(glyphs[start])
		if covIdx < 0 || covIdx >= int(st.ligSetCount) {
			continue
		}

		ligSetRel := binary.BigEndian.Uint16(g.Data[st.off+6+covIdx*2 : st.off+8+covIdx*2])
		ligSetOffset, ok := resolveOffset(st.off, ligSetRel)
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
	valid       bool
	coverage    CoverageTable
	backtrack   []glyphMatcher
	lookahead   []glyphMatcher
	substitutes []uint16
}

func (g *GSUB) getReverseChainSubtables(lookup *LookupTable) []parsedReverseChainSubtable {
	offsets := lookup.getSubtableOffsets()
	subtables := make([]parsedReverseChainSubtable, 0, len(offsets))
	for _, off := range offsets {
		g.cacheMu.RLock()
		var cached parsedReverseChainSubtable
		var found bool
		if g.cache != nil {
			cached, found = g.cache.reverseChain[off]
		}
		g.cacheMu.RUnlock()

		if found {
			if cached.valid {
				subtables = append(subtables, cached)
			}
			continue
		}

		parsed := g.parseReverseChainSubtableAt(off)
		g.cacheMu.Lock()
		g.ensureCacheLocked().reverseChain[off] = parsed
		g.cacheMu.Unlock()
		if parsed.valid {
			subtables = append(subtables, parsed)
		}
	}
	return subtables
}

func (g *GSUB) parseReverseChainSubtableAt(off int) parsedReverseChainSubtable {
	if !hasBytesAt(g.Data, off, 6) {
		return parsedReverseChainSubtable{}
	}
	d := g.Data[off:]
	format := binary.BigEndian.Uint16(d[0:2])
	if format != 1 {
		return parsedReverseChainSubtable{}
	}
	coverage, ok := parseCoverageAtData(g.Data, off, binary.BigEndian.Uint16(d[2:4]))
	if !ok {
		return parsedReverseChainSubtable{}
	}

	curr := off + 4
	backtrack, ok := g.readCoverageMatchers(off, &curr)
	if !ok {
		return parsedReverseChainSubtable{}
	}
	lookahead, ok := g.readCoverageMatchers(off, &curr)
	if !ok || !hasBytesAt(g.Data, curr, 2) {
		return parsedReverseChainSubtable{}
	}
	substituteCount := binary.BigEndian.Uint16(g.Data[curr : curr+2])
	curr += 2
	if !hasBytesAt(g.Data, curr, int(substituteCount)*2) {
		return parsedReverseChainSubtable{}
	}

	substitutes := make([]uint16, int(substituteCount))
	for i := 0; i < int(substituteCount); i++ {
		substitutes[i] = binary.BigEndian.Uint16(g.Data[curr+i*2 : curr+i*2+2])
	}
	return parsedReverseChainSubtable{
		valid:       true,
		coverage:    coverage,
		backtrack:   backtrack,
		lookahead:   lookahead,
		substitutes: substitutes,
	}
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
			input:     []glyphMatcher{anyGlyphMatcher{}},
			lookahead: st.lookahead,
		}
		if _, ok := rule.matchIndexes(gdef, lookup, glyphs, index, len(glyphs)); ok {
			return int(st.substitutes[coverageIndex]), true
		}
	}
	return 0, false
}

func (g *GSUB) applyReverseChainingContextSingleSubstSession(lookup *LookupTable, glyphs []int, session *gsubSession) []int {
	out := make([]int, len(glyphs))
	copy(out, glyphs)

	subtables := g.getReverseChainSubtables(lookup)
	if len(subtables) == 0 {
		return out
	}

	// OpenType: ReverseChainingContextSingleSubst iterates right-to-left,
	// trying subtables 0..N-1 at each glyph position and stopping on first match.
	for i := len(out) - 1; i >= 0; i-- {
		if !session.consumeOp() {
			break
		}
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
		coverage, ok := parseCoverageAtData(g.Data, base, coverageRel)
		if !ok {
			return nil, false
		}
		matchers[i] = coverageGlyphMatcher{coverage: coverage}
	}
	*curr += int(count) * 2
	return matchers, true
}
