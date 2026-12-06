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
	maxGlyphs  int
	opsLeft    int
	masks      []uint32
	activeMask uint32
	ligComp    []int
}

func newGSUBSession(inputLen int) *gsubSession {
	return &gsubSession{
		maxGlyphs: gsubGlyphLimit(inputLen),
		opsLeft:   layoutOpBudget(inputLen),
	}
}

func (s *gsubSession) initLigComp(n int) {
	s.ligComp = make([]int, n)
	for i := range s.ligComp {
		s.ligComp[i] = -1
	}
}

func (s *gsubSession) replaceLigCompRange(index int, consumedEnd int, replacementLen int, componentIndexes []int) {
	if s == nil || len(s.ligComp) == 0 {
		return
	}
	if index < 0 || consumedEnd < index || consumedEnd > len(s.ligComp) {
		return
	}
	baseComp := -1
	if index < len(s.ligComp) {
		baseComp = s.ligComp[index]
	}

	var skippedComps []int
	if len(componentIndexes) > 0 {
		compMap := make(map[int]bool, len(componentIndexes))
		for _, ci := range componentIndexes {
			compMap[ci] = true
		}
		compIdx := 0
		for k := componentIndexes[0] + 1; k < componentIndexes[len(componentIndexes)-1]; k++ {
			if compMap[k] {
				compIdx++
				continue
			}
			skippedComps = append(skippedComps, compIdx)
		}
	}

	next := make([]int, 0, len(s.ligComp)-(consumedEnd-index)+replacementLen+len(skippedComps))
	next = append(next, s.ligComp[:index]...)
	for i := 0; i < replacementLen; i++ {
		next = append(next, baseComp)
	}
	next = append(next, skippedComps...)
	next = append(next, s.ligComp[consumedEnd:]...)
	s.ligComp = next
}

func (s *gsubSession) glyphMatchesMask(index int) bool {
	if s == nil || s.activeMask == 0 || len(s.masks) == 0 {
		return true
	}
	if index < 0 || index >= len(s.masks) {
		return false
	}
	return (s.masks[index] & s.activeMask) != 0
}

func (s *gsubSession) replaceMaskRange(index int, consumedEnd int, replacementLen int, componentIndexes []int) {
	if s == nil || len(s.masks) == 0 {
		return
	}
	if index < 0 || consumedEnd < index || consumedEnd > len(s.masks) {
		return
	}
	var merged uint32 = FeatureMaskGlobal
	if len(componentIndexes) > 0 {
		for _, ci := range componentIndexes {
			if ci >= 0 && ci < len(s.masks) {
				merged |= s.masks[ci]
			}
		}
	} else if index < len(s.masks) {
		merged = s.masks[index]
	}

	var skippedMasks []uint32
	if len(componentIndexes) > 0 {
		compSet := make(map[int]bool, len(componentIndexes))
		for _, ci := range componentIndexes {
			compSet[ci] = true
		}
		for k := componentIndexes[0] + 1; k < componentIndexes[len(componentIndexes)-1]; k++ {
			if !compSet[k] && k >= 0 && k < len(s.masks) {
				skippedMasks = append(skippedMasks, s.masks[k])
			}
		}
	}

	next := make([]uint32, 0, len(s.masks)-(consumedEnd-index)+replacementLen+len(skippedMasks))
	next = append(next, s.masks[:index]...)
	for i := 0; i < replacementLen; i++ {
		next = append(next, merged)
	}
	next = append(next, skippedMasks...)
	next = append(next, s.masks[consumedEnd:]...)
	s.masks = next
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

// GSUBGlyphLimit returns the maximum output glyph count allowed when shaping
// totalLen input glyphs across runs.
func GSUBGlyphLimit(totalLen int) int {
	return gsubGlyphLimit(totalLen)
}

func (g *GSUB) Substitute(glyphs []int) []int {
	if g == nil || g.LookupList == nil {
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
	if g == nil || g.LookupList == nil {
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
	if g == nil || g.LookupList == nil || g.FeatureList == nil {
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

// SubstituteRun applies OpenType GSUB features for a single directional/script
// run. When scriptTag is "arab" or glyphFeatureMasks is non-empty, Arabic
// joining features (isol, fina, medi, init) are applied with per-glyph feature
// masking in HarfBuzz stage order (ccmp/locl -> isol/fina/medi/init -> rlig ->
// rclt/calt/liga/clig/mset).
func (g *GSUB) SubstituteRun(glyphs []uint16, scriptTag uint32, dir Direction, glyphFeatureMasks []uint32) []uint16 {
	if len(glyphs) == 0 {
		return nil
	}
	in := make([]int, len(glyphs))
	for i, gid := range glyphs {
		in[i] = int(gid)
	}
	out := g.SubstituteRunInts(in, scriptTag, dir, glyphFeatureMasks)
	res := make([]uint16, len(out))
	for i, gid := range out {
		res[i] = uint16(gid)
	}
	return res
}

// SubstituteRunInts is the []int counterpart of SubstituteRun.
func (g *GSUB) SubstituteRunInts(glyphs []int, scriptTag uint32, dir Direction, glyphFeatureMasks []uint32) []int {
	out, _ := g.SubstituteRunDetailed(glyphs, scriptTag, dir, glyphFeatureMasks)
	return out
}

// SubstituteRunDetailed applies OpenType GSUB features for a directional/script
// run and also returns per-glyph ligature component indices (-1 when unassigned)
// for accurate Mark-to-Ligature GPOS attachment.
func (g *GSUB) SubstituteRunDetailed(glyphs []int, scriptTag uint32, dir Direction, glyphFeatureMasks []uint32) ([]int, []int) {
	return g.SubstituteRunDetailedWithBudget(glyphs, scriptTag, dir, glyphFeatureMasks, 0, nil)
}

// SubstituteRunDetailedWithBudget is like SubstituteRunDetailed, allowing
// multi-run callers (such as BiDi/fallback shaping) to enforce a shared output
// glyph cap and operation budget across all runs of a single text string.
func (g *GSUB) SubstituteRunDetailedWithBudget(glyphs []int, scriptTag uint32, dir Direction, glyphFeatureMasks []uint32, maxOutputGlyphs int, opsBudget *int) ([]int, []int) {
	if g == nil || g.LookupList == nil || len(glyphs) == 0 {
		out := make([]int, len(glyphs))
		copy(out, glyphs)
		return out, nil
	}
	if g.FeatureList == nil || len(g.FeatureList.Features) == 0 {
		out := make([]int, len(glyphs))
		copy(out, glyphs)
		return out, nil
	}

	makeSession := func() *gsubSession {
		session := newGSUBSession(len(glyphs))
		if maxOutputGlyphs > 0 && maxOutputGlyphs < session.maxGlyphs {
			session.maxGlyphs = maxOutputGlyphs
		}
		if len(glyphs) > session.maxGlyphs {
			session.maxGlyphs = len(glyphs)
		}
		if opsBudget != nil {
			if *opsBudget <= 0 {
				session.opsLeft = 0
			} else if *opsBudget < session.opsLeft {
				session.opsLeft = *opsBudget
			}
		}
		return session
	}
	syncOps := func(session *gsubSession) {
		if opsBudget != nil {
			*opsBudget = session.opsLeft
		}
	}

	if scriptTag != TagScriptArab && len(glyphFeatureMasks) == 0 {
		out := make([]int, len(glyphs))
		copy(out, glyphs)
		tagFilter := func(tag uint32) bool {
			if isDefaultGSUBFeatureTag(tag) {
				return true
			}
			if dir == DirRTL {
				return tag == TagFeatRtla
			}
			return tag == TagFeatLtra || tag == TagFeatLtrm
		}
		featureIndices := defaultShapingFeatureIndicesForScript(g.ScriptList, g.FeatureList, g.Data, scriptTag, tagFilter)
		activeLookups := make([]bool, len(g.LookupList.Lookups))
		for _, fIdx := range featureIndices {
			for _, lIdx := range g.FeatureList.GetFeatureLookups(g.Data, fIdx) {
				if int(lIdx) < len(activeLookups) {
					activeLookups[int(lIdx)] = true
				}
			}
		}
		session := makeSession()
		session.initLigComp(len(glyphs))
		for i, lookup := range g.LookupList.Lookups {
			if activeLookups[i] {
				if !session.consumeOp() {
					break
				}
				out = g.applyLookupSession(lookup, out, session)
			}
		}
		syncOps(session)
		return out, session.ligComp
	}

	reqIdx, langSysFeatures, hasLangSys := g.ScriptList.selectFeatureIndicesWithRequired(g.Data, scriptTag, 0, len(g.FeatureList.Features))
	var candidateFeatures []int
	if hasLangSys {
		candidateFeatures = langSysFeatures
	} else {
		candidateFeatures = make([]int, len(g.FeatureList.Features))
		for i := range candidateFeatures {
			candidateFeatures[i] = i
		}
	}

	// Build per-glyph feature masks (every glyph carries FeatureMaskGlobal).
	masks := make([]uint32, len(glyphs))
	for i := range masks {
		if i < len(glyphFeatureMasks) && glyphFeatureMasks[i] != 0 {
			masks[i] = glyphFeatureMasks[i] | FeatureMaskGlobal
		} else {
			masks[i] = FeatureMaskGlobal
		}
	}

	out := make([]int, len(glyphs))
	copy(out, glyphs)
	session := makeSession()
	session.masks = masks
	session.initLigComp(len(glyphs))

	numLookups := len(g.LookupList.Lookups)
	runStage := func(includeReq bool, tagMasks map[uint32]uint32) {
		lookupMasks := make([]uint32, numLookups)
		anyActive := false
		if includeReq && reqIdx >= 0 && reqIdx < len(g.FeatureList.Features) {
			for _, lIdx := range g.FeatureList.GetFeatureLookups(g.Data, reqIdx) {
				if int(lIdx) < numLookups {
					lookupMasks[int(lIdx)] |= FeatureMaskGlobal
					anyActive = true
				}
			}
		}
		for _, fIdx := range candidateFeatures {
			if fIdx < 0 || fIdx >= len(g.FeatureList.Features) {
				continue
			}
			mask, ok := tagMasks[g.FeatureList.Features[fIdx].Tag]
			if !ok {
				continue
			}
			for _, lIdx := range g.FeatureList.GetFeatureLookups(g.Data, fIdx) {
				if int(lIdx) < numLookups {
					lookupMasks[int(lIdx)] |= mask
					anyActive = true
				}
			}
		}
		if !anyActive {
			return
		}
		for i, lookup := range g.LookupList.Lookups {
			if lookupMasks[i] == 0 {
				continue
			}
			if !session.consumeOp() {
				break
			}
			session.activeMask = lookupMasks[i]
			out = g.applyLookupSession(lookup, out, session)
		}
		session.activeMask = 0
	}

	// HarfBuzz Arabic GSUB stage pipeline:
	// Stage 1: ccmp, locl, and directional alternates (rtla / ltra,ltrm) (+ RequiredFeatureIndex)
	stage1 := map[uint32]uint32{
		TagFeatCcmp: FeatureMaskGlobal,
		TagFeatLocl: FeatureMaskGlobal,
	}
	if dir == DirRTL {
		stage1[TagFeatRtla] = FeatureMaskGlobal
	} else {
		stage1[TagFeatLtra] = FeatureMaskGlobal
		stage1[TagFeatLtrm] = FeatureMaskGlobal
	}
	runStage(true, stage1)
	// Stage 2: per-glyph positional joining forms (isol, fina, medi, init)
	runStage(false, map[uint32]uint32{
		TagFeatIsol: FeatureMaskIsol,
		TagFeatFina: FeatureMaskFina,
		TagFeatMedi: FeatureMaskMedi,
		TagFeatInit: FeatureMaskInit,
	})
	// Stage 3: required ligatures (rlig, e.g. Lam-Alef)
	runStage(false, map[uint32]uint32{
		TagFeatRlig: FeatureMaskGlobal,
	})
	// Stage 4: contextual alternates & standard ligatures (rclt, calt, liga, clig, mset)
	runStage(false, map[uint32]uint32{
		TagFeatRclt: FeatureMaskGlobal,
		TagFeatCalt: FeatureMaskGlobal,
		TagFeatLiga: FeatureMaskGlobal,
		TagFeatClig: FeatureMaskGlobal,
		TagFeatMset: FeatureMaskGlobal,
	})

	syncOps(session)
	return out, session.ligComp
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
		if lookupIgnoresGlyph(g.GDEF, lookup, out[i]) || !session.glyphMatchesMask(i) {
			i++
			continue
		}
		origLen := len(out)
		savedMask := session.activeMask
		session.activeMask = 0
		res := g.applyContextSubtablesAt(lookup, subtables, out, i, len(out), 0, session)
		session.activeMask = savedMask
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

	var consume func() bool
	if session != nil {
		consume = session.consumeOp
	}
	for si := range subtables {
		if si > 0 && !session.consumeOp() {
			break
		}
		rule, inputIndexes, ok := subtables[si].matchAtBudgeted(g.GDEF, lookup, glyphs, index, limit, consume)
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
		session.replaceMaskRange(index, index+1, len(replacement), nil)
		session.replaceLigCompRange(index, index+1, len(replacement), nil)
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
		match, ok := g.firstLigatureSubstitutionFrom(lookup, subtables, glyphs, index, limit, session)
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
		session.replaceMaskRange(index, consumedEnd, len(match.replacement), match.componentIndexes)
		session.replaceLigCompRange(index, consumedEnd, len(match.replacement), match.componentIndexes)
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
		if subst, ok := applyReverseChainSubtablesAt(g.GDEF, lookup, subtables, glyphs, index, session); ok {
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
	trackMasks := session != nil && len(session.masks) == len(glyphs)
	trackLigComp := session != nil && len(session.ligComp) == len(glyphs)
	var outMasks []uint32
	if trackMasks {
		outMasks = make([]uint32, 0, len(glyphs))
	}
	var outLigComp []int
	if trackLigComp {
		outLigComp = make([]int, 0, len(glyphs))
	}
	for idx, gid := range glyphs {
		if !session.consumeOp() {
			out = append(out, glyphs[idx:]...)
			if trackMasks {
				outMasks = append(outMasks, session.masks[idx:]...)
			}
			if trackLigComp {
				outLigComp = append(outLigComp, session.ligComp[idx:]...)
			}
			break
		}
		if lookupIgnoresGlyph(g.GDEF, lookup, gid) || !session.glyphMatchesMask(idx) {
			out = append(out, gid)
			if trackMasks {
				outMasks = append(outMasks, session.masks[idx])
			}
			if trackLigComp {
				outLigComp = append(outLigComp, session.ligComp[idx])
			}
			continue
		}
		replacement, ok := g.firstMultipleSubstitutionFrom(subtables, gid)
		remaining := len(glyphs) - 1 - idx
		if ok && len(out)+len(replacement)+remaining <= session.maxGlyphs {
			out = append(out, replacement...)
			if trackMasks {
				m := session.masks[idx]
				for range replacement {
					outMasks = append(outMasks, m)
				}
			}
			if trackLigComp {
				c := session.ligComp[idx]
				for range replacement {
					outLigComp = append(outLigComp, c)
				}
			}
			continue
		}
		out = append(out, gid)
		if trackMasks {
			outMasks = append(outMasks, session.masks[idx])
		}
		if trackLigComp {
			outLigComp = append(outLigComp, session.ligComp[idx])
		}
	}
	if trackMasks {
		session.masks = outMasks
	}
	if trackLigComp {
		session.ligComp = outLigComp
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
		if lookupIgnoresGlyph(g.GDEF, lookup, gid) || !session.glyphMatchesMask(i) {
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
		if lookupIgnoresGlyph(g.GDEF, lookup, gid) || !session.glyphMatchesMask(i) {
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
	trackMasks := session != nil && len(session.masks) == len(glyphs)
	trackLigComp := session != nil && len(session.ligComp) == len(glyphs)
	var newMasks []uint32
	if trackMasks {
		newMasks = make([]uint32, 0, len(glyphs))
	}
	var newLigComp []int
	if trackLigComp {
		newLigComp = make([]int, 0, len(glyphs))
	}
	for i := 0; i < len(glyphs); {
		if !session.consumeOp() {
			newGlyphs = append(newGlyphs, glyphs[i:]...)
			if trackMasks {
				newMasks = append(newMasks, session.masks[i:]...)
			}
			if trackLigComp {
				newLigComp = append(newLigComp, session.ligComp[i:]...)
			}
			break
		}
		if session.glyphMatchesMask(i) {
			match, ok := g.firstLigatureSubstitutionFrom(lookup, subtables, glyphs, i, len(glyphs), session)
			if ok {
				newGlyphs = append(newGlyphs, match.replacement...)
				newGlyphs = appendSkippedLigatureGlyphs(newGlyphs, glyphs, match.componentIndexes)
				if trackMasks || trackLigComp {
					var merged uint32 = FeatureMaskGlobal
					compSet := make(map[int]bool, len(match.componentIndexes))
					for _, ci := range match.componentIndexes {
						compSet[ci] = true
						if trackMasks {
							merged |= session.masks[ci]
						}
					}
					if trackMasks {
						for range match.replacement {
							newMasks = append(newMasks, merged)
						}
					}
					if trackLigComp {
						baseComp := session.ligComp[i]
						for range match.replacement {
							newLigComp = append(newLigComp, baseComp)
						}
					}
					compIdx := 0
					for k := match.componentIndexes[0] + 1; k < match.componentIndexes[len(match.componentIndexes)-1]; k++ {
						if compSet[k] {
							compIdx++
							continue
						}
						if trackMasks {
							newMasks = append(newMasks, session.masks[k])
						}
						if trackLigComp {
							newLigComp = append(newLigComp, compIdx)
						}
					}
				}
				i = match.componentIndexes[len(match.componentIndexes)-1] + 1
				continue
			}
		}
		newGlyphs = append(newGlyphs, glyphs[i])
		if trackMasks {
			newMasks = append(newMasks, session.masks[i])
		}
		if trackLigComp {
			newLigComp = append(newLigComp, session.ligComp[i])
		}
		i++
	}
	if trackMasks {
		session.masks = newMasks
	}
	if trackLigComp {
		session.ligComp = newLigComp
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

func (g *GSUB) firstLigatureSubstitutionFrom(lookup *LookupTable, subtables []parsedLigatureSubstSubtable, glyphs []int, start int, limit int, session *gsubSession) (ligatureSubstitutionMatch, bool) {
	if lookup == nil || start < 0 || start >= len(glyphs) || lookupIgnoresGlyph(g.GDEF, lookup, glyphs[start]) {
		return ligatureSubstitutionMatch{}, false
	}
	if limit > len(glyphs) {
		limit = len(glyphs)
	}
	avail := limit - start
	if avail <= 0 {
		return ligatureSubstitutionMatch{}, false
	}
	var stackIndexes [16]int
	for si := range subtables {
		if si > 0 && !session.consumeOp() {
			return ligatureSubstitutionMatch{}, false
		}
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
			if i > 0 && !session.consumeOp() {
				return ligatureSubstitutionMatch{}, false
			}
			ligRel := binary.BigEndian.Uint16(ligSetData[2+i*2 : 4+i*2])
			ligOffset, ok := resolveOffset(ligSetOffset, ligRel)
			if !ok || !hasBytesAt(g.Data, ligOffset, 4) {
				continue
			}
			ligData := g.Data[ligOffset:]
			ligGlyph := binary.BigEndian.Uint16(ligData[0:2])
			compCount := int(binary.BigEndian.Uint16(ligData[2:4]))
			if compCount == 0 || compCount > avail {
				continue
			}
			if !hasBytesAt(g.Data, ligOffset, 4+(compCount-1)*2) {
				continue
			}

			match := true
			var compBuf []int
			if compCount <= len(stackIndexes) {
				compBuf = stackIndexes[:compCount]
			} else {
				compBuf = make([]int, compCount)
			}
			compBuf[0] = start
			componentIndex := start
			for j := 1; j < compCount; j++ {
				componentGlyph := binary.BigEndian.Uint16(ligData[4+(j-1)*2 : 6+(j-1)*2])
				componentIndex = nextLookupGlyphIndex(g.GDEF, lookup, glyphs, componentIndex+1)
				if componentIndex < 0 || componentIndex >= limit || glyphs[componentIndex] != int(componentGlyph) {
					match = false
					break
				}
				compBuf[j] = componentIndex
			}
			if match {
				componentIndexes := make([]int, compCount)
				copy(componentIndexes, compBuf)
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
	covCache := make(map[uint16]CoverageTable)
	backtrack, ok := g.readCoverageMatchers(off, &curr, covCache)
	if !ok {
		return parsedReverseChainSubtable{}
	}
	lookahead, ok := g.readCoverageMatchers(off, &curr, covCache)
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

func applyReverseChainSubtablesAt(gdef *GDEF, lookup *LookupTable, subtables []parsedReverseChainSubtable, glyphs []int, index int, session *gsubSession) (int, bool) {
	if index < 0 || index >= len(glyphs) || lookupIgnoresGlyph(gdef, lookup, glyphs[index]) {
		return 0, false
	}
	for si := range subtables {
		if si > 0 && !session.consumeOp() {
			return 0, false
		}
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
		if !session.glyphMatchesMask(i) {
			continue
		}
		if subst, ok := applyReverseChainSubtablesAt(g.GDEF, lookup, subtables, out, i, session); ok {
			out[i] = subst
		}
	}

	return out
}

func (g *GSUB) readCoverageMatchers(base int, curr *int, covCache map[uint16]CoverageTable) ([]glyphMatcher, bool) {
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
		coverage, cached := covCache[coverageRel]
		if !cached {
			var ok bool
			coverage, ok = parseCoverageAtData(g.Data, base, coverageRel)
			if !ok {
				return nil, false
			}
			covCache[coverageRel] = coverage
		}
		matchers[i] = coverageGlyphMatcher{coverage: coverage}
	}
	*curr += int(count) * 2
	return matchers, true
}

// CollectOutputGlyphsForScripts collects all output glyph IDs produced by GSUB
// lookups referenced by any language system of the specified OpenType script
// tags (matching HarfBuzz's hb_ot_layout_collect_lookups +
// hb_ot_layout_lookup_collect_glyphs used by FreeType's af_shaper_get_coverage).
func (g *GSUB) CollectOutputGlyphsForScripts(scriptTags []uint32) []int {
	if g == nil || g.ScriptList == nil || g.FeatureList == nil || g.LookupList == nil || len(scriptTags) == 0 {
		return nil
	}
	featureCount := len(g.FeatureList.Features)
	lookupCount := len(g.LookupList.Lookups)
	if featureCount == 0 || lookupCount == 0 {
		return nil
	}

	tagMatch := func(t uint32) bool {
		for _, want := range scriptTags {
			if t == want {
				return true
			}
		}
		return false
	}

	activeFeatures := make([]bool, featureCount)
	addLangSys := func(langSysOff int) {
		req, idxs, ok := parseLangSysFeatureIndicesWithRequired(g.Data, langSysOff, featureCount)
		if !ok {
			return
		}
		if req >= 0 && req < featureCount {
			activeFeatures[req] = true
		}
		for _, fi := range idxs {
			if fi >= 0 && fi < featureCount {
				activeFeatures[fi] = true
			}
		}
	}

	for _, sc := range g.ScriptList.Scripts {
		if !tagMatch(sc.Tag) {
			continue
		}
		if !hasBytesAt(g.Data, sc.Offset, 4) {
			continue
		}
		d := g.Data[sc.Offset:]
		dfltRel := binary.BigEndian.Uint16(d[0:2])
		langCount := int(binary.BigEndian.Uint16(d[2:4]))
		if dfltRel != 0 {
			if off, ok := resolveOffset(sc.Offset, dfltRel); ok {
				addLangSys(off)
			}
		}
		if hasBytesAt(g.Data, sc.Offset, 4+langCount*6) {
			for i := 0; i < langCount; i++ {
				rel := binary.BigEndian.Uint16(d[4+i*6+4 : 4+i*6+6])
				if off, ok := resolveOffset(sc.Offset, rel); ok {
					addLangSys(off)
				}
			}
		}
	}

	activeLookups := make([]bool, lookupCount)
	for fi, on := range activeFeatures {
		if !on {
			continue
		}
		for _, li := range g.FeatureList.GetFeatureLookups(g.Data, fi) {
			if int(li) < lookupCount {
				activeLookups[int(li)] = true
			}
		}
	}

	// Expand contextual/chaining-contextual lookups (Types 5 & 6) to include
	// their nested lookup indices, matching HarfBuzz's closure.
	visited := make([]bool, lookupCount)
	var queue []int
	for li, on := range activeLookups {
		if on {
			visited[li] = true
			queue = append(queue, li)
		}
	}
	enqueueLookup := func(li int) {
		if li >= 0 && li < lookupCount && !visited[li] {
			visited[li] = true
			queue = append(queue, li)
		}
	}

	const maxCollectSteps = 262144
	var seenGlyphs [65536]bool
	seenCount := 0
	stepsLeft := maxCollectSteps
	addGlyph := func(gid int) {
		if gid >= 0 && gid < len(seenGlyphs) && !seenGlyphs[gid] {
			seenGlyphs[gid] = true
			seenCount++
		}
	}
	consumeStep := func() bool {
		if seenCount >= len(seenGlyphs) || stepsLeft <= 0 {
			return false
		}
		stepsLeft--
		return true
	}
	forEachCoverageGlyph := func(cov CoverageTable, fn func(gid int)) {
		switch c := cov.(type) {
		case *CoverageFormat1:
			for _, g16 := range c.Glyphs {
				if !consumeStep() {
					return
				}
				fn(int(g16))
			}
		case *CoverageFormat2:
			for _, rng := range c.Ranges {
				if !consumeStep() {
					return
				}
				for g32 := uint32(rng.Start); g32 <= uint32(rng.End); g32++ {
					if !consumeStep() {
						return
					}
					fn(int(g32))
				}
			}
		}
	}

	for head := 0; head < len(queue) && stepsLeft > 0 && seenCount < len(seenGlyphs); head++ {
		lookup := g.LookupList.Lookups[queue[head]]
		if lookup == nil {
			continue
		}
		if lookup.Type == 7 {
			resolved, ok := resolveExtensionLookup(g.Data, lookup, 7)
			if !ok {
				continue
			}
			lookup = resolved
		}
		switch lookup.Type {
		case 1: // SingleSubst
			for _, st := range g.getSingleSubstSubtables(lookup) {
				if !consumeStep() {
					break
				}
				if st.format == 1 {
					forEachCoverageGlyph(st.coverage, func(gid int) {
						addGlyph(int(uint16(int32(gid) + int32(st.delta))))
					})
				} else {
					for _, sub := range st.substitutes {
						if !consumeStep() {
							break
						}
						addGlyph(int(sub))
					}
				}
			}
		case 2: // MultipleSubst
			seenSeq := make(map[int]struct{})
			for _, st := range g.getMultipleSubstSubtables(lookup) {
				if !consumeStep() {
					break
				}
				for i := 0; i < int(st.sequenceCount); i++ {
					if !consumeStep() {
						break
					}
					if !hasBytesAt(g.Data, st.off+6+i*2, 2) {
						continue
					}
					seqRel := binary.BigEndian.Uint16(g.Data[st.off+6+i*2 : st.off+8+i*2])
					seqOff, ok := resolveOffset(st.off, seqRel)
					if !ok || !hasBytesAt(g.Data, seqOff, 2) {
						continue
					}
					if _, dup := seenSeq[seqOff]; dup {
						continue
					}
					seenSeq[seqOff] = struct{}{}
					cnt := int(binary.BigEndian.Uint16(g.Data[seqOff : seqOff+2]))
					if !hasBytesAt(g.Data, seqOff, 2+cnt*2) {
						continue
					}
					for k := 0; k < cnt; k++ {
						if !consumeStep() {
							break
						}
						addGlyph(int(binary.BigEndian.Uint16(g.Data[seqOff+2+k*2 : seqOff+4+k*2])))
					}
				}
			}
		case 3: // AlternateSubst
			seenAlt := make(map[int]struct{})
			for _, st := range g.getAlternateSubstSubtables(lookup) {
				if !consumeStep() {
					break
				}
				for i := 0; i < int(st.alternateSetCount); i++ {
					if !consumeStep() {
						break
					}
					if !hasBytesAt(g.Data, st.off+6+i*2, 2) {
						continue
					}
					altRel := binary.BigEndian.Uint16(g.Data[st.off+6+i*2 : st.off+8+i*2])
					altOff, ok := resolveOffset(st.off, altRel)
					if !ok || !hasBytesAt(g.Data, altOff, 2) {
						continue
					}
					if _, dup := seenAlt[altOff]; dup {
						continue
					}
					seenAlt[altOff] = struct{}{}
					cnt := int(binary.BigEndian.Uint16(g.Data[altOff : altOff+2]))
					if !hasBytesAt(g.Data, altOff, 2+cnt*2) {
						continue
					}
					for k := 0; k < cnt; k++ {
						if !consumeStep() {
							break
						}
						addGlyph(int(binary.BigEndian.Uint16(g.Data[altOff+2+k*2 : altOff+4+k*2])))
					}
				}
			}
		case 4: // LigatureSubst
			seenSet := make(map[int]struct{})
			seenLig := make(map[int]struct{})
			for _, st := range g.getLigatureSubstSubtables(lookup) {
				if !consumeStep() {
					break
				}
				for i := 0; i < int(st.ligSetCount); i++ {
					if !consumeStep() {
						break
					}
					if !hasBytesAt(g.Data, st.off+6+i*2, 2) {
						continue
					}
					setRel := binary.BigEndian.Uint16(g.Data[st.off+6+i*2 : st.off+8+i*2])
					setOff, ok := resolveOffset(st.off, setRel)
					if !ok || !hasBytesAt(g.Data, setOff, 2) {
						continue
					}
					if _, dup := seenSet[setOff]; dup {
						continue
					}
					seenSet[setOff] = struct{}{}
					ligCount := int(binary.BigEndian.Uint16(g.Data[setOff : setOff+2]))
					if !hasBytesAt(g.Data, setOff, 2+ligCount*2) {
						continue
					}
					for k := 0; k < ligCount; k++ {
						if !consumeStep() {
							break
						}
						ligRel := binary.BigEndian.Uint16(g.Data[setOff+2+k*2 : setOff+4+k*2])
						ligOff, ok := resolveOffset(setOff, ligRel)
						if !ok || !hasBytesAt(g.Data, ligOff, 2) {
							continue
						}
						if _, dup := seenLig[ligOff]; dup {
							continue
						}
						seenLig[ligOff] = struct{}{}
						addGlyph(int(binary.BigEndian.Uint16(g.Data[ligOff : ligOff+2])))
					}
				}
			}
		case 5, 6: // Contextual / Chaining Contextual Subst
			for _, st := range g.getContextualSubtables(lookup, lookup.Type == 6) {
				if !consumeStep() {
					break
				}
				if st.format == 3 {
					for _, rec := range st.format3Rule.substRecords {
						if !consumeStep() {
							break
						}
						enqueueLookup(int(rec.lookupIndex))
					}
				} else {
					for _, rules := range st.ruleSets {
						for _, rule := range rules {
							if !consumeStep() {
								break
							}
							if rule == nil {
								continue
							}
							for _, rec := range rule.substRecords {
								enqueueLookup(int(rec.lookupIndex))
							}
						}
					}
				}
			}
		case 8: // ReverseChainingContextSingleSubst
			for _, st := range g.getReverseChainSubtables(lookup) {
				if !consumeStep() {
					break
				}
				for _, sub := range st.substitutes {
					if !consumeStep() {
						break
					}
					addGlyph(int(sub))
				}
			}
		}
	}

	if seenCount == 0 {
		return nil
	}
	out := make([]int, 0, seenCount)
	for gid, ok := range seenGlyphs {
		if ok {
			out = append(out, gid)
		}
	}
	return out
}
