package layout

import (
	"encoding/binary"
	"fmt"
	"sort"
	"sync"

	"github.com/dh-kam/freetype-go/api"
)

const maxGPOSNestingDepth = maxLayoutNestingDepth

type gposCache struct {
	meta layoutMetaCache

	single       map[int]parsedSinglePosSubtable
	pair         map[int]parsedPairPosSubtable
	cursive      map[int]parsedCursivePosSubtable
	markBase     map[int]parsedMarkBaseSubtable
	markLig      map[int]parsedMarkLigSubtable
	markMark     map[int]parsedMarkMarkSubtable
	context      map[int]parsedContextSubtable
	chainContext map[int]parsedContextSubtable

	resolvedExt        map[*LookupTable]*LookupTable
	lookupSingle       map[*LookupTable][]parsedSinglePosSubtable
	lookupPair         map[*LookupTable][]parsedPairPosSubtable
	lookupCursive      map[*LookupTable][]parsedCursivePosSubtable
	lookupMarkBase     map[*LookupTable][]parsedMarkBaseSubtable
	lookupMarkLig      map[*LookupTable][]parsedMarkLigSubtable
	lookupMarkMark     map[*LookupTable][]parsedMarkMarkSubtable
	lookupContext      map[*LookupTable][]parsedContextSubtable
	lookupChainContext map[*LookupTable][]parsedContextSubtable

	scriptLookups map[uint32][]int
	hasKern       map[uint32]bool
}

type gposSession struct {
	attachParent  []int
	cursiveParent []int
	ligComp       []int
	prevNonMark   []int
	dir           Direction
	opsLeft       int
}

func newGPOSSession(glyphCount int) *gposSession {
	return newGPOSSessionForDir(glyphCount, DirLTR)
}

func newGPOSSessionForDir(glyphCount int, dir Direction) *gposSession {
	parents := make([]int, glyphCount)
	cursive := make([]int, glyphCount)
	for i := range parents {
		parents[i] = -1
		cursive[i] = -1
	}
	return &gposSession{
		attachParent:  parents,
		cursiveParent: cursive,
		dir:           dir,
		opsLeft:       layoutOpBudget(glyphCount),
	}
}

func (s *gposSession) consumeOp() bool {
	if s == nil {
		return true
	}
	if s.opsLeft <= 0 {
		return false
	}
	s.opsLeft--
	return true
}

func (s *gposSession) opsPtr() *int {
	if s == nil {
		return nil
	}
	return &s.opsLeft
}

func (s *gposSession) ensurePrevNonMark(gdef *GDEF, glyphs []int) []int {
	if s == nil || gdef == nil || gdef.GlyphClassDef == nil {
		return nil
	}
	if len(s.prevNonMark) == len(glyphs) {
		return s.prevNonMark
	}
	prev := make([]int, len(glyphs))
	last := -1
	for i, gid := range glyphs {
		prev[i] = last
		if gdef.glyphClass(gid) != gdefGlyphClassMark {
			last = i
		}
	}
	s.prevNonMark = prev
	return prev
}

func finishCursiveAttachments(positions []GlyphPosition, cursiveParent []int) {
	n := len(positions)
	if n == 0 || len(cursiveParent) < n {
		return
	}
	hasAny := false
	for i := 0; i < n; i++ {
		if cursiveParent[i] >= 0 {
			hasAny = true
			break
		}
	}
	if !hasAny {
		return
	}
	// state: 0 = unvisited, 1 = visiting, 2 = resolved
	state := make([]uint8, n)
	chain := make([]int, 0, 16)
	for start := 0; start < n; start++ {
		if state[start] == 2 {
			continue
		}
		chain = chain[:0]
		cur := start
		for {
			if state[cur] != 0 {
				break
			}
			p := cursiveParent[cur]
			if p < 0 || p >= n || p == cur {
				state[cur] = 2
				break
			}
			state[cur] = 1
			chain = append(chain, cur)
			cur = p
		}
		for idx := len(chain) - 1; idx >= 0; idx-- {
			node := chain[idx]
			p := cursiveParent[node]
			positions[node].YPlacement += positions[p].YPlacement
			state[node] = 2
		}
	}
}

func finishAttachments(positions []GlyphPosition, attachParent []int) {
	n := len(positions)
	if n == 0 || len(attachParent) < n {
		return
	}
	hasAny := false
	for i := 0; i < n; i++ {
		if attachParent[i] >= 0 {
			hasAny = true
			break
		}
	}
	if !hasAny {
		return
	}
	prefixX := make([]int32, n+1)
	prefixY := make([]int32, n+1)
	for k := 0; k < n; k++ {
		prefixX[k+1] = prefixX[k] + positions[k].XAdvance
		prefixY[k+1] = prefixY[k] + positions[k].YAdvance
	}
	// state: 0 = unvisited, 1 = visiting, 2 = resolved
	state := make([]uint8, n)
	chain := make([]int, 0, 16)
	for start := 0; start < n; start++ {
		if state[start] == 2 {
			continue
		}
		chain = chain[:0]
		cur := start
		for {
			if state[cur] != 0 {
				break
			}
			p := attachParent[cur]
			if p < 0 || p >= n || p == cur {
				state[cur] = 2
				break
			}
			state[cur] = 1
			chain = append(chain, cur)
			cur = p
		}
		for idx := len(chain) - 1; idx >= 0; idx-- {
			node := chain[idx]
			p := attachParent[node]
			positions[node].XPlacement += positions[p].XPlacement + (prefixX[p] - prefixX[node])
			positions[node].YPlacement += positions[p].YPlacement + (prefixY[p] - prefixY[node])
			state[node] = 2
		}
	}
}

// GPOS represents the Glyph Positioning table.
type GPOS struct {
	VersionMajor uint16
	VersionMinor uint16
	ScriptList   *ScriptList
	FeatureList  *FeatureList
	LookupList   *LookupList
	GDEF         *GDEF
	Data         []byte

	cacheMu sync.RWMutex
	cache   *gposCache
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

func (g *GPOS) ensureCacheLocked() *gposCache {
	if g.cache == nil {
		g.cache = &gposCache{
			meta:               newLayoutMetaCache(),
			single:             make(map[int]parsedSinglePosSubtable),
			pair:               make(map[int]parsedPairPosSubtable),
			cursive:            make(map[int]parsedCursivePosSubtable),
			markBase:           make(map[int]parsedMarkBaseSubtable),
			markLig:            make(map[int]parsedMarkLigSubtable),
			markMark:           make(map[int]parsedMarkMarkSubtable),
			context:            make(map[int]parsedContextSubtable),
			chainContext:       make(map[int]parsedContextSubtable),
			resolvedExt:        make(map[*LookupTable]*LookupTable),
			lookupSingle:       make(map[*LookupTable][]parsedSinglePosSubtable),
			lookupPair:         make(map[*LookupTable][]parsedPairPosSubtable),
			lookupCursive:      make(map[*LookupTable][]parsedCursivePosSubtable),
			lookupMarkBase:     make(map[*LookupTable][]parsedMarkBaseSubtable),
			lookupMarkLig:      make(map[*LookupTable][]parsedMarkLigSubtable),
			lookupMarkMark:     make(map[*LookupTable][]parsedMarkMarkSubtable),
			lookupContext:      make(map[*LookupTable][]parsedContextSubtable),
			lookupChainContext: make(map[*LookupTable][]parsedContextSubtable),
			scriptLookups:      make(map[uint32][]int),
			hasKern:            make(map[uint32]bool),
		}
	}
	return g.cache
}

func (g *GPOS) getDefaultScriptLookups(scriptTag uint32, opsLeft *int) ([]int, bool) {
	g.cacheMu.RLock()
	if g.cache != nil {
		if lookups, found := g.cache.scriptLookups[scriptTag]; found {
			g.cacheMu.RUnlock()
			return lookups, true
		}
	}
	g.cacheMu.RUnlock()

	featureIndices, complete := defaultShapingFeatureIndicesForScriptBudgeted(g.ScriptList, g.FeatureList, g.Data, scriptTag, isDefaultGPOSFeatureTag, opsLeft)
	if !complete {
		return nil, false
	}
	activeLookups, complete := collectActiveLookupIndices(g.FeatureList, g.Data, featureIndices, len(g.LookupList.Lookups), opsLeft)
	if complete {
		g.cacheMu.Lock()
		c := g.ensureCacheLocked()
		if len(c.scriptLookups) < maxCachedScriptPlans {
			c.scriptLookups[scriptTag] = activeLookups
		}
		g.cacheMu.Unlock()
	}
	return activeLookups, complete
}

func (g *GPOS) getResolvedExtensionLookup(lookup *LookupTable) (*LookupTable, bool) {
	if lookup == nil {
		return nil, false
	}
	g.cacheMu.RLock()
	if g.cache != nil {
		if resolved, found := g.cache.resolvedExt[lookup]; found {
			g.cacheMu.RUnlock()
			return resolved, resolved != nil
		}
	}
	g.cacheMu.RUnlock()

	resolved, ok := resolveExtensionLookup(g.Data, lookup, 9)
	if !ok {
		resolved = nil
	}
	g.cacheMu.Lock()
	g.ensureCacheLocked().resolvedExt[lookup] = resolved
	g.cacheMu.Unlock()
	return resolved, resolved != nil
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
	positions := make([]GlyphPosition, len(glyphs))
	g.PositionDetailedInto(glyphs, positions)
	return positions
}

// PositionDetailedInto applies GPOS positioning directly into pre-populated positions
// (for example, initialized with base glyph advances from hmtx so mark attachments
// subtract the cumulative advance between each mark and its base).
func (g *GPOS) PositionDetailedInto(glyphs []int, positions []GlyphPosition) {
	if g == nil || g.LookupList == nil || len(glyphs) == 0 {
		return
	}
	if len(positions) < len(glyphs) {
		glyphs = glyphs[:len(positions)]
	}
	if len(glyphs) == 0 {
		return
	}

	session := newGPOSSession(len(glyphs))
	// If we have features, apply them. Otherwise apply all lookups for simple cases.
	if g.FeatureList != nil && len(g.FeatureList.Features) > 0 {
		featureIndices, complete := defaultFeatureIndicesBudgeted(g.ScriptList, g.FeatureList, g.Data, session.opsPtr())
		if !complete {
			return
		}
		g.positionFeaturesDetailedSessionInto(glyphs, featureIndices, positions, session)
		return
	}

	for _, lookup := range g.LookupList.Lookups {
		if !session.consumeOp() {
			break
		}
		g.applyLookupSession(lookup, glyphs, positions, session)
	}
	finishCursiveAttachments(positions, session.cursiveParent)
	finishAttachments(positions, session.attachParent)
}

// PositionDefaultDetailed applies only the standard OpenType default-on horizontal GPOS features
// (plus any LangSys RequiredFeatureIndex), keeping placement offsets separate from advance deltas.
func (g *GPOS) PositionDefaultDetailed(glyphs []int) []GlyphPosition {
	return g.PositionDefaultDetailedForScript(glyphs, 0)
}

// PositionDefaultDetailedInto applies default-on horizontal GPOS features into pre-populated positions.
func (g *GPOS) PositionDefaultDetailedInto(glyphs []int, positions []GlyphPosition) {
	g.PositionDefaultDetailedForScriptInto(glyphs, 0, positions)
}

// PositionDefaultDetailedForScript applies default-on horizontal GPOS features selected
// for scriptTag (falling back to DFLT/dflt when scriptTag is absent or 0).
func (g *GPOS) PositionDefaultDetailedForScript(glyphs []int, scriptTag uint32) []GlyphPosition {
	positions := make([]GlyphPosition, len(glyphs))
	g.PositionDefaultDetailedForScriptInto(glyphs, scriptTag, positions)
	return positions
}

// PositionDefaultDetailedForScriptInto applies default-on horizontal GPOS features selected
// for scriptTag into pre-populated positions (e.g. initialized with hmtx advances).
func (g *GPOS) PositionDefaultDetailedForScriptInto(glyphs []int, scriptTag uint32, positions []GlyphPosition) {
	if g == nil || g.LookupList == nil || g.FeatureList == nil || len(g.FeatureList.Features) == 0 || len(glyphs) == 0 {
		return
	}
	if len(positions) < len(glyphs) {
		glyphs = glyphs[:len(positions)]
	}
	session := newGPOSSession(len(glyphs))
	activeLookups, _ := g.getDefaultScriptLookups(scriptTag, session.opsPtr())
	for _, lIdx := range activeLookups {
		if !session.consumeOp() {
			break
		}
		g.applyLookupSession(g.LookupList.Lookups[lIdx], glyphs, positions, session)
	}
	finishCursiveAttachments(positions, session.cursiveParent)
	finishAttachments(positions, session.attachParent)
}

// PositionDefaultDetailedForRunInto applies default-on horizontal GPOS features
// for a single directional/script run in logical order into pre-populated
// positions (initialized with hmtx advances). When dir == DirRTL, it reverses
// glyphs and positions into visual left-to-right drawing order before resolving
// mark attachment offsets, matching HarfBuzz hb_shape output.
func (g *GPOS) PositionDefaultDetailedForRunInto(glyphs []int, scriptTag uint32, dir Direction, positions []GlyphPosition) {
	g.PositionDefaultDetailedForRunWithLigCompsInto(glyphs, nil, scriptTag, dir, positions)
}

// PositionDefaultDetailedForRunWithLigCompsInto is like
// PositionDefaultDetailedForRunInto, accepting per-glyph ligature component
// indices from GSUB.SubstituteRunDetailed for exact Mark-to-Ligature attachment.
func (g *GPOS) PositionDefaultDetailedForRunWithLigCompsInto(glyphs []int, ligComps []int, scriptTag uint32, dir Direction, positions []GlyphPosition) {
	g.PositionDefaultDetailedForRunWithLigCompsBudgetInto(glyphs, ligComps, scriptTag, dir, positions, nil)
}

// PositionDefaultDetailedForRunWithLigCompsBudgetInto is like
// PositionDefaultDetailedForRunWithLigCompsInto with an optional shared op
// budget across multiple runs.
func (g *GPOS) PositionDefaultDetailedForRunWithLigCompsBudgetInto(glyphs []int, ligComps []int, scriptTag uint32, dir Direction, positions []GlyphPosition, opsBudget *int) {
	if len(glyphs) == 0 {
		return
	}
	if len(positions) < len(glyphs) {
		glyphs = glyphs[:len(positions)]
	}
	if g == nil || g.LookupList == nil {
		if dir == DirRTL {
			reverseRunInPlace(glyphs, positions, nil)
		}
		return
	}
	if g.FeatureList == nil || len(g.FeatureList.Features) == 0 {
		if dir == DirRTL {
			reverseRunInPlace(glyphs, positions, nil)
		}
		return
	}

	session := newGPOSSessionForDir(len(glyphs), dir)
	session.ligComp = ligComps
	if opsBudget != nil {
		if *opsBudget <= 0 {
			session.opsLeft = 0
		} else if *opsBudget < session.opsLeft {
			session.opsLeft = *opsBudget
		}
	}
	initialOps := session.opsLeft
	if session.opsLeft > 0 {
		activeLookups, _ := g.getDefaultScriptLookups(scriptTag, session.opsPtr())
		for _, lIdx := range activeLookups {
			if !session.consumeOp() {
				break
			}
			g.applyLookupSession(g.LookupList.Lookups[lIdx], glyphs, positions, session)
		}
	}
	if opsBudget != nil {
		consumed := initialOps - session.opsLeft
		if consumed >= *opsBudget {
			*opsBudget = 0
		} else if consumed > 0 {
			*opsBudget -= consumed
		}
	}
	finishCursiveAttachments(positions, session.cursiveParent)
	if dir == DirRTL {
		reverseRunInPlace(glyphs, positions, session.attachParent)
	}
	finishAttachments(positions, session.attachParent)
}

func reverseRunInPlace(glyphs []int, positions []GlyphPosition, attachParent []int) {
	n := len(glyphs)
	for i, j := 0, n-1; i < j; i, j = i+1, j-1 {
		glyphs[i], glyphs[j] = glyphs[j], glyphs[i]
		positions[i], positions[j] = positions[j], positions[i]
	}
	if len(attachParent) >= n {
		remapped := make([]int, n)
		for i := 0; i < n; i++ {
			p := attachParent[i]
			if p >= 0 && p < n {
				remapped[n-1-i] = n - 1 - p
			} else {
				remapped[n-1-i] = -1
			}
		}
		copy(attachParent[:n], remapped)
	}
}

// HasKernFeatureForScript reports whether the GPOS table activates a non-empty
// horizontal 'kern' feature for scriptTag (or its DFLT fallback).
func (g *GPOS) HasKernFeatureForScript(scriptTag uint32) bool {
	if g == nil || g.LookupList == nil || g.FeatureList == nil || len(g.FeatureList.Features) == 0 {
		return false
	}
	g.cacheMu.RLock()
	if g.cache != nil {
		if hasKern, found := g.cache.hasKern[scriptTag]; found {
			g.cacheMu.RUnlock()
			return hasKern
		}
	}
	g.cacheMu.RUnlock()

	const tagKern uint32 = 0x6b65726e
	budget := minLayoutOpBudget
	indices, complete := defaultShapingFeatureIndicesForScriptBudgeted(g.ScriptList, g.FeatureList, g.Data, scriptTag, isDefaultGPOSFeatureTag, &budget)
	hasKern := false
	if complete {
		var seenFeatOff map[int]struct{}
		if len(indices) > 1 {
			seenFeatOff = make(map[int]struct{})
		}
		for _, fIdx := range indices {
			if !consumeOpPtr(&budget) {
				complete = false
				break
			}
			if fIdx < 0 || fIdx >= len(g.FeatureList.Features) {
				continue
			}
			if g.FeatureList.Features[fIdx].Tag != tagKern {
				continue
			}
			fOff := g.FeatureList.Features[fIdx].Offset
			if seenFeatOff != nil {
				if _, dup := seenFeatOff[fOff]; dup {
					continue
				}
				seenFeatOff[fOff] = struct{}{}
			}
			if g.FeatureList.featureHasLookups(g.Data, fIdx) {
				hasKern = true
				break
			}
		}
	}

	if complete {
		g.cacheMu.Lock()
		c := g.ensureCacheLocked()
		if len(c.hasKern) < maxCachedScriptPlans {
			c.hasKern[scriptTag] = hasKern
		}
		g.cacheMu.Unlock()
	}
	return hasKern
}

func (g *GPOS) PositionFeatures(glyphs []int, featureIndices []int) []api.Vector {
	return glyphPositionsToVectors(g.PositionFeaturesDetailed(glyphs, featureIndices))
}

func (g *GPOS) PositionFeaturesDetailed(glyphs []int, featureIndices []int) []GlyphPosition {
	positions := make([]GlyphPosition, len(glyphs))
	g.PositionFeaturesDetailedInto(glyphs, featureIndices, positions)
	return positions
}

// PositionFeaturesDetailedInto applies the selected GPOS features in ascending LookupList
// order directly into positions, resolving all mark attachment chains against cumulative
// advances at the end of positioning.
func (g *GPOS) PositionFeaturesDetailedInto(glyphs []int, featureIndices []int, positions []GlyphPosition) {
	if g == nil || g.LookupList == nil || g.FeatureList == nil || len(glyphs) == 0 {
		return
	}
	if len(positions) < len(glyphs) {
		glyphs = glyphs[:len(positions)]
	}
	if len(glyphs) == 0 {
		return
	}

	session := newGPOSSession(len(glyphs))
	g.positionFeaturesDetailedSessionInto(glyphs, featureIndices, positions, session)
}

func (g *GPOS) positionFeaturesDetailedSessionInto(glyphs []int, featureIndices []int, positions []GlyphPosition, session *gposSession) {
	activeLookups, _ := collectActiveLookupIndices(g.FeatureList, g.Data, featureIndices, len(g.LookupList.Lookups), session.opsPtr())
	for _, lIdx := range activeLookups {
		if !session.consumeOp() {
			break
		}
		g.applyLookupSession(g.LookupList.Lookups[lIdx], glyphs, positions, session)
	}
	finishCursiveAttachments(positions, session.cursiveParent)
	finishAttachments(positions, session.attachParent)
}

func (g *GPOS) applyLookup(lookup *LookupTable, glyphs []int, adjustments []api.Vector) {
	positions := adjustmentsToGlyphPositions(adjustments)
	g.applyLookupDetailed(lookup, glyphs, positions)
	syncPositionsToAdjustments(positions, adjustments)
}

func (g *GPOS) applyLookupDetailed(lookup *LookupTable, glyphs []int, positions []GlyphPosition) {
	if lookup == nil || len(glyphs) == 0 {
		return
	}
	if len(positions) < len(glyphs) {
		glyphs = glyphs[:len(positions)]
	}
	session := newGPOSSession(len(glyphs))
	g.applyLookupSession(lookup, glyphs, positions, session)
	finishCursiveAttachments(positions, session.cursiveParent)
	finishAttachments(positions, session.attachParent)
}

func (g *GPOS) applyLookupSession(lookup *LookupTable, glyphs []int, positions []GlyphPosition, session *gposSession) {
	if lookup == nil || len(glyphs) == 0 || !session.consumeOp() {
		return
	}
	if lookup.Type == 9 {
		resolved, ok := g.getResolvedExtensionLookup(lookup)
		if !ok {
			return
		}
		lookup = resolved
	}

	switch lookup.Type {
	case 1: // Single Adjustment
		g.applySinglePosSession(lookup, glyphs, positions, session)
	case 2: // Pair Adjustment
		g.applyPairAdjSession(lookup, glyphs, positions, session)
	case 3: // Cursive Attachment
		g.applyCursivePosSession(lookup, glyphs, positions, session)
	case 4: // Mark-to-Base
		g.applyMarkToBasePosSession(lookup, glyphs, positions, session)
	case 5: // Mark-to-Ligature
		g.applyMarkToLigaturePosSession(lookup, glyphs, positions, session)
	case 6: // Mark-to-Mark
		g.applyMarkToMarkPosSession(lookup, glyphs, positions, session)
	case 7: // Context Positioning
		g.applyContextPosSession(lookup, glyphs, positions, session)
	case 8: // Chaining Context Positioning
		g.applyChainingContextPosSession(lookup, glyphs, positions, session)
	default:
		// Unsupported
	}
}

// --- Type 3: Cursive Attachment Positioning ---

type parsedCursivePosSubtable struct {
	valid          bool
	off            int
	coverage       CoverageTable
	entryExitCount uint16
}

func (g *GPOS) getCursivePosSubtables(lookup *LookupTable) []parsedCursivePosSubtable {
	if lookup == nil {
		return nil
	}
	g.cacheMu.RLock()
	if g.cache != nil {
		if subtables, found := g.cache.lookupCursive[lookup]; found {
			g.cacheMu.RUnlock()
			return subtables
		}
	}
	g.cacheMu.RUnlock()

	g.cacheMu.Lock()
	defer g.cacheMu.Unlock()
	c := g.ensureCacheLocked()
	if subtables, found := c.lookupCursive[lookup]; found {
		return subtables
	}
	offsets := lookup.getSubtableOffsets()
	subtables := make([]parsedCursivePosSubtable, 0, len(offsets))
	for _, off := range offsets {
		parsed, found := c.cursive[off]
		if !found {
			parsed = g.parseCursivePosSubtableAtLocked(off, &c.meta)
			c.cursive[off] = parsed
		}
		if parsed.valid {
			subtables = append(subtables, parsed)
		}
	}
	c.lookupCursive[lookup] = subtables
	return subtables
}

func (g *GPOS) parseCursivePosSubtableAtLocked(off int, meta *layoutMetaCache) parsedCursivePosSubtable {
	if !hasBytesAt(g.Data, off, 6) {
		return parsedCursivePosSubtable{}
	}
	d := g.Data[off:]
	if binary.BigEndian.Uint16(d[0:2]) != 1 {
		return parsedCursivePosSubtable{}
	}
	coverage, ok := parseCoverageAtDataCached(g.Data, off, binary.BigEndian.Uint16(d[2:4]), meta)
	if !ok {
		return parsedCursivePosSubtable{}
	}
	entryExitCount := binary.BigEndian.Uint16(d[4:6])
	if !hasBytesAt(g.Data, off, 6+int(entryExitCount)*4) {
		return parsedCursivePosSubtable{}
	}
	return parsedCursivePosSubtable{
		valid:          true,
		off:            off,
		coverage:       coverage,
		entryExitCount: entryExitCount,
	}
}

func (g *GPOS) applyCursivePos(lookup *LookupTable, glyphs []int, adjustments []api.Vector) {
	positions := adjustmentsToGlyphPositions(adjustments)
	g.applyCursivePosDetailed(lookup, glyphs, positions)
	syncPositionsToAdjustments(positions, adjustments)
}

func (g *GPOS) applyCursivePosDetailed(lookup *LookupTable, glyphs []int, positions []GlyphPosition) {
	session := newGPOSSession(len(glyphs))
	if lookup != nil && lookup.Flag&LookupFlagRightToLeft != 0 {
		session.dir = DirRTL
	}
	g.applyCursivePosSession(lookup, glyphs, positions, session)
	finishCursiveAttachments(positions, session.cursiveParent)
}

func (g *GPOS) applyCursivePosSession(lookup *LookupTable, glyphs []int, positions []GlyphPosition, session *gposSession) {
	subtables := g.getCursivePosSubtables(lookup)
	if len(subtables) == 0 {
		return
	}
	for i := 0; i < len(glyphs); i++ {
		if !session.consumeOp() {
			break
		}
		if lookupIgnoresGlyph(g.GDEF, lookup, glyphs[i]) {
			continue
		}
		g.applyCursivePosAt(lookup, subtables, glyphs, positions, i, session)
	}
}

func (g *GPOS) applyCursivePosAt(lookup *LookupTable, subtables []parsedCursivePosSubtable, glyphs []int, positions []GlyphPosition, i int, session *gposSession) bool {
	prevGlyphIndex := prevLookupGlyphIndexBudgeted(g.GDEF, lookup, glyphs, i-1, session.opsPtr())
	if prevGlyphIndex < 0 {
		return false
	}
	isRTLDir := session != nil && session.dir == DirRTL
	isRTLLookup := lookup != nil && lookup.Flag&LookupFlagRightToLeft != 0

	for si := range subtables {
		if si > 0 && !session.consumeOp() {
			return false
		}
		st := &subtables[si]
		prevIndex := st.coverage.GetIndex(glyphs[prevGlyphIndex])
		currIndex := st.coverage.GetIndex(glyphs[i])
		if prevIndex < 0 || prevIndex >= int(st.entryExitCount) || currIndex < 0 || currIndex >= int(st.entryExitCount) {
			continue
		}
		_, exitAnchor, ok := g.readEntryExitRecord(st.off, prevIndex)
		if !ok || exitAnchor == nil {
			continue
		}
		entryAnchor, _, ok := g.readEntryExitRecord(st.off, currIndex)
		if !ok || entryAnchor == nil {
			continue
		}

		if isRTLDir {
			// HarfBuzz HB_DIRECTION_RTL horizontal cursive advance/placement adjustment:
			//   d = exit.x + pos[prev].x_offset
			//   pos[prev].x_advance -= d; pos[prev].x_offset -= d
			//   pos[curr].x_advance  = entry.x + pos[curr].x_offset
			d := int32(exitAnchor.X) + positions[prevGlyphIndex].XPlacement
			positions[prevGlyphIndex].XAdvance -= d
			positions[prevGlyphIndex].XPlacement -= d
			positions[i].XAdvance = int32(entryAnchor.X) + positions[i].XPlacement

			if isRTLLookup {
				// Last glyph anchored to baseline; earlier glyph chains to next glyph.
				positions[prevGlyphIndex].YPlacement = int32(entryAnchor.Y) - int32(exitAnchor.Y)
				if session != nil && prevGlyphIndex < len(session.cursiveParent) {
					session.cursiveParent[prevGlyphIndex] = i
				}
			} else {
				positions[i].YPlacement = int32(exitAnchor.Y) - int32(entryAnchor.Y)
				if session != nil && i < len(session.cursiveParent) {
					session.cursiveParent[i] = prevGlyphIndex
				}
			}
			return true
		}

		if isRTLLookup {
			// LTR direction with LookupFlagRightToLeft set: chain prev vertically to curr.
			positions[prevGlyphIndex].XAdvance = int32(exitAnchor.X) + positions[prevGlyphIndex].XPlacement
			d := int32(entryAnchor.X) + positions[i].XPlacement
			positions[i].XAdvance -= d
			positions[i].XPlacement -= d
			positions[prevGlyphIndex].YPlacement = int32(entryAnchor.Y) - int32(exitAnchor.Y)
			if session != nil && prevGlyphIndex < len(session.cursiveParent) {
				session.cursiveParent[prevGlyphIndex] = i
			}
			return true
		}

		// Standard LTR cursive placement (preserves legacy LTR CursivePos behavior).
		positions[i].XPlacement += positions[prevGlyphIndex].XPlacement + (int32(exitAnchor.X) - int32(entryAnchor.X))
		positions[i].YPlacement += positions[prevGlyphIndex].YPlacement + (int32(exitAnchor.Y) - int32(entryAnchor.Y))
		return true
	}
	return false
}

func (g *GPOS) readEntryExitRecord(cursiveOffset int, coverageIndex int) (*anchor, *anchor, bool) {
	if coverageIndex < 0 {
		return nil, nil, false
	}
	recordOffset, ok := indexedOffsetInBounds(cursiveOffset, 6+uint64(coverageIndex)*4, 4, len(g.Data))
	if !ok {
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

// --- Type 1: Single Adjustment Positioning ---

func (g *GPOS) applySinglePos(lookup *LookupTable, glyphs []int, adjustments []api.Vector) {
	positions := adjustmentsToGlyphPositions(adjustments)
	g.applySinglePosDetailed(lookup, glyphs, positions)
	syncPositionsToAdjustments(positions, adjustments)
}

type parsedSinglePosSubtable struct {
	valid       bool
	format      uint16
	coverage    CoverageTable
	valueFormat uint16
	valueSize   int
	value1      ValueRecord
	valueCount  uint16
	valuesStart int
}

func (g *GPOS) getSinglePosSubtables(lookup *LookupTable) []parsedSinglePosSubtable {
	if lookup == nil {
		return nil
	}
	g.cacheMu.RLock()
	if g.cache != nil {
		if subtables, found := g.cache.lookupSingle[lookup]; found {
			g.cacheMu.RUnlock()
			return subtables
		}
	}
	g.cacheMu.RUnlock()

	g.cacheMu.Lock()
	defer g.cacheMu.Unlock()
	c := g.ensureCacheLocked()
	if subtables, found := c.lookupSingle[lookup]; found {
		return subtables
	}
	offsets := lookup.getSubtableOffsets()
	subtables := make([]parsedSinglePosSubtable, 0, len(offsets))
	for _, off := range offsets {
		parsed, found := c.single[off]
		if !found {
			parsed = g.parseSinglePosSubtableAtLocked(off, &c.meta)
			c.single[off] = parsed
		}
		if parsed.valid {
			subtables = append(subtables, parsed)
		}
	}
	c.lookupSingle[lookup] = subtables
	return subtables
}

func (g *GPOS) parseSinglePosSubtableAtLocked(off int, meta *layoutMetaCache) parsedSinglePosSubtable {
	if !hasBytesAt(g.Data, off, 6) {
		return parsedSinglePosSubtable{}
	}
	d := g.Data[off:]
	format := binary.BigEndian.Uint16(d[0:2])
	coverage, ok := parseCoverageAtDataCached(g.Data, off, binary.BigEndian.Uint16(d[2:4]), meta)
	if !ok {
		return parsedSinglePosSubtable{}
	}
	valueFormat := binary.BigEndian.Uint16(d[4:6])
	valueSize := ValueRecordSize(valueFormat)

	if format == 1 {
		if !hasBytesAt(g.Data, off, 6+valueSize) {
			return parsedSinglePosSubtable{}
		}
		vr, _ := ParseValueRecord(d[6:6+valueSize], valueFormat)
		return parsedSinglePosSubtable{
			valid:       true,
			format:      1,
			coverage:    coverage,
			valueFormat: valueFormat,
			valueSize:   valueSize,
			value1:      vr,
		}
	} else if format == 2 {
		if !hasBytesAt(g.Data, off, 8) {
			return parsedSinglePosSubtable{}
		}
		count := binary.BigEndian.Uint16(d[6:8])
		valuesStart := off + 8
		if !hasBytesAt(g.Data, valuesStart, int(count)*valueSize) {
			return parsedSinglePosSubtable{}
		}
		return parsedSinglePosSubtable{
			valid:       true,
			format:      2,
			coverage:    coverage,
			valueFormat: valueFormat,
			valueSize:   valueSize,
			valueCount:  count,
			valuesStart: valuesStart,
		}
	}
	return parsedSinglePosSubtable{}
}

func (g *GPOS) applySinglePosDetailed(lookup *LookupTable, glyphs []int, positions []GlyphPosition) {
	session := newGPOSSession(len(glyphs))
	g.applySinglePosSession(lookup, glyphs, positions, session)
}

func (g *GPOS) applySinglePosSession(lookup *LookupTable, glyphs []int, positions []GlyphPosition, session *gposSession) {
	subtables := g.getSinglePosSubtables(lookup)
	if len(subtables) == 0 {
		return
	}

	for i, gid := range glyphs {
		if !session.consumeOp() {
			break
		}
		if lookupIgnoresGlyph(g.GDEF, lookup, gid) {
			continue
		}
		g.applySinglePosSubtablesAt(subtables, gid, positions, i, session)
	}
}

func (g *GPOS) applySinglePosSubtablesAt(subtables []parsedSinglePosSubtable, gid int, positions []GlyphPosition, index int, session *gposSession) bool {
	for si := range subtables {
		if si > 0 && !session.consumeOp() {
			return false
		}
		st := &subtables[si]
		idx := st.coverage.GetIndex(gid)
		if idx < 0 {
			continue
		}
		if st.format == 1 {
			applyValueRecordDetailed(positions, index, st.value1)
			return true
		}
		if idx < int(st.valueCount) {
			valueOff, ok := indexedOffsetInBounds(st.valuesStart, uint64(idx)*uint64(st.valueSize), st.valueSize, len(g.Data))
			if !ok {
				continue
			}
			vr, _ := ParseValueRecord(g.Data[valueOff:valueOff+st.valueSize], st.valueFormat)
			applyValueRecordDetailed(positions, index, vr)
			return true
		}
	}
	return false
}

// --- Type 4: Mark-to-Base Attachment Positioning ---

type parsedMarkBaseSubtable struct {
	valid           bool
	markCoverage    CoverageTable
	baseCoverage    CoverageTable
	markClassCount  uint16
	markArrayOffset int
	baseArrayOffset int
}

func (g *GPOS) getMarkBaseSubtables(lookup *LookupTable) []parsedMarkBaseSubtable {
	if lookup == nil {
		return nil
	}
	g.cacheMu.RLock()
	if g.cache != nil {
		if subtables, found := g.cache.lookupMarkBase[lookup]; found {
			g.cacheMu.RUnlock()
			return subtables
		}
	}
	g.cacheMu.RUnlock()

	g.cacheMu.Lock()
	defer g.cacheMu.Unlock()
	c := g.ensureCacheLocked()
	if subtables, found := c.lookupMarkBase[lookup]; found {
		return subtables
	}
	offsets := lookup.getSubtableOffsets()
	subtables := make([]parsedMarkBaseSubtable, 0, len(offsets))
	for _, off := range offsets {
		parsed, found := c.markBase[off]
		if !found {
			parsed = g.parseMarkBaseSubtableAtLocked(off, &c.meta)
			c.markBase[off] = parsed
		}
		if parsed.valid {
			subtables = append(subtables, parsed)
		}
	}
	c.lookupMarkBase[lookup] = subtables
	return subtables
}

func (g *GPOS) parseMarkBaseSubtableAtLocked(off int, meta *layoutMetaCache) parsedMarkBaseSubtable {
	if !hasBytesAt(g.Data, off, 12) {
		return parsedMarkBaseSubtable{}
	}
	d := g.Data[off:]
	if binary.BigEndian.Uint16(d[0:2]) != 1 {
		return parsedMarkBaseSubtable{}
	}
	markCoverageOff := binary.BigEndian.Uint16(d[2:4])
	baseCoverageOff := binary.BigEndian.Uint16(d[4:6])
	markClassCount := binary.BigEndian.Uint16(d[6:8])
	markArrayOff := binary.BigEndian.Uint16(d[8:10])
	baseArrayOff := binary.BigEndian.Uint16(d[10:12])
	if markClassCount == 0 {
		return parsedMarkBaseSubtable{}
	}

	markCoverage, ok := parseCoverageAtDataCached(g.Data, off, markCoverageOff, meta)
	if !ok {
		return parsedMarkBaseSubtable{}
	}
	baseCoverage, ok := parseCoverageAtDataCached(g.Data, off, baseCoverageOff, meta)
	if !ok {
		return parsedMarkBaseSubtable{}
	}
	markArrayOffset, ok := resolveOffset(off, markArrayOff)
	if !ok || !hasBytesAt(g.Data, markArrayOffset, 2) {
		return parsedMarkBaseSubtable{}
	}
	baseArrayOffset, ok := resolveOffset(off, baseArrayOff)
	if !ok || !hasBytesAt(g.Data, baseArrayOffset, 2) {
		return parsedMarkBaseSubtable{}
	}

	return parsedMarkBaseSubtable{
		valid:           true,
		markCoverage:    markCoverage,
		baseCoverage:    baseCoverage,
		markClassCount:  markClassCount,
		markArrayOffset: markArrayOffset,
		baseArrayOffset: baseArrayOffset,
	}
}

func (g *GPOS) applyMarkToBasePos(lookup *LookupTable, glyphs []int, adjustments []api.Vector) {
	positions := adjustmentsToGlyphPositions(adjustments)
	g.applyMarkToBasePosDetailed(lookup, glyphs, positions)
	syncPositionsToAdjustments(positions, adjustments)
}

func (g *GPOS) applyMarkToBasePosDetailed(lookup *LookupTable, glyphs []int, positions []GlyphPosition) {
	session := newGPOSSession(len(glyphs))
	g.applyMarkToBasePosSession(lookup, glyphs, positions, session)
	finishAttachments(positions, session.attachParent)
}

func (g *GPOS) applyMarkToBasePosSession(lookup *LookupTable, glyphs []int, positions []GlyphPosition, session *gposSession) {
	subtables := g.getMarkBaseSubtables(lookup)
	if len(subtables) == 0 {
		return
	}
	for i := 1; i < len(glyphs); i++ {
		if !session.consumeOp() {
			break
		}
		if lookupIgnoresGlyph(g.GDEF, lookup, glyphs[i]) {
			continue
		}
		g.applyMarkToBaseAt(lookup, subtables, glyphs, positions, i, session)
	}
}

func (g *GPOS) findMarkBaseIndex(st *parsedMarkBaseSubtable, glyphs []int, markGlyphIndex int, session *gposSession) (int, int) {
	if g.GDEF != nil && g.GDEF.GlyphClassDef != nil {
		if prevNonMark := session.ensurePrevNonMark(g.GDEF, glyphs); prevNonMark != nil {
			j := prevNonMark[markGlyphIndex]
			if j < 0 {
				return -1, -1
			}
			baseCovIdx := st.baseCoverage.GetIndex(glyphs[j])
			if baseCovIdx < 0 {
				return -1, -1
			}
			return j, baseCovIdx
		}
	}
	for j := markGlyphIndex - 1; j >= 0; j-- {
		if j < markGlyphIndex-1 && !session.consumeOp() {
			return -1, -1
		}
		gid := glyphs[j]
		if g.GDEF != nil && g.GDEF.GlyphClassDef != nil {
			if g.GDEF.glyphClass(gid) == gdefGlyphClassMark {
				continue
			}
			// Stop at the first non-mark glyph; never skip across an unmatched base
			// to attach to an earlier unrelated base glyph.
			baseCovIdx := st.baseCoverage.GetIndex(gid)
			if baseCovIdx < 0 {
				return -1, -1
			}
			return j, baseCovIdx
		}
		// Without GDEF, skip intervening marks covered by this subtable's markCoverage,
		// and stop immediately at the first non-mark glyph.
		if st.markCoverage.GetIndex(gid) >= 0 {
			continue
		}
		baseCovIdx := st.baseCoverage.GetIndex(gid)
		if baseCovIdx < 0 {
			return -1, -1
		}
		return j, baseCovIdx
	}
	return -1, -1
}

func (g *GPOS) applyMarkToBaseAt(lookup *LookupTable, subtables []parsedMarkBaseSubtable, glyphs []int, positions []GlyphPosition, i int, session *gposSession) bool {
	markGid := glyphs[i]
	for si := range subtables {
		if si > 0 && !session.consumeOp() {
			return false
		}
		st := &subtables[si]
		markIdx := st.markCoverage.GetIndex(markGid)
		if markIdx < 0 {
			continue
		}

		baseIdxInGlyphs, baseIdx := g.findMarkBaseIndex(st, glyphs, i, session)
		if baseIdxInGlyphs < 0 {
			continue
		}

		class, markAnchor, ok := g.readMarkArrayRecord(st.markArrayOffset, markIdx, st.markClassCount)
		if !ok {
			continue
		}
		baseAnchor, ok := g.readBaseArrayAnchor(st.baseArrayOffset, baseIdx, int(class), st.markClassCount)
		if !ok {
			continue
		}

		positions[i].XPlacement = int32(baseAnchor.X) - int32(markAnchor.X)
		positions[i].YPlacement = int32(baseAnchor.Y) - int32(markAnchor.Y)
		if session != nil && i < len(session.attachParent) {
			session.attachParent[i] = baseIdxInGlyphs
		}
		return true
	}
	return false
}

// --- Type 5: Mark-to-Ligature Attachment Positioning ---

type parsedMarkLigSubtable struct {
	valid               bool
	markCoverage        CoverageTable
	ligatureCoverage    CoverageTable
	markClassCount      uint16
	markArrayOffset     int
	ligatureArrayOffset int
}

func (g *GPOS) getMarkLigSubtables(lookup *LookupTable) []parsedMarkLigSubtable {
	if lookup == nil {
		return nil
	}
	g.cacheMu.RLock()
	if g.cache != nil {
		if subtables, found := g.cache.lookupMarkLig[lookup]; found {
			g.cacheMu.RUnlock()
			return subtables
		}
	}
	g.cacheMu.RUnlock()

	g.cacheMu.Lock()
	defer g.cacheMu.Unlock()
	c := g.ensureCacheLocked()
	if subtables, found := c.lookupMarkLig[lookup]; found {
		return subtables
	}
	offsets := lookup.getSubtableOffsets()
	subtables := make([]parsedMarkLigSubtable, 0, len(offsets))
	for _, off := range offsets {
		parsed, found := c.markLig[off]
		if !found {
			parsed = g.parseMarkLigSubtableAtLocked(off, &c.meta)
			c.markLig[off] = parsed
		}
		if parsed.valid {
			subtables = append(subtables, parsed)
		}
	}
	c.lookupMarkLig[lookup] = subtables
	return subtables
}

func (g *GPOS) parseMarkLigSubtableAtLocked(off int, meta *layoutMetaCache) parsedMarkLigSubtable {
	if !hasBytesAt(g.Data, off, 12) {
		return parsedMarkLigSubtable{}
	}
	d := g.Data[off:]
	if binary.BigEndian.Uint16(d[0:2]) != 1 {
		return parsedMarkLigSubtable{}
	}
	markCoverageOff := binary.BigEndian.Uint16(d[2:4])
	ligatureCoverageOff := binary.BigEndian.Uint16(d[4:6])
	markClassCount := binary.BigEndian.Uint16(d[6:8])
	markArrayOff := binary.BigEndian.Uint16(d[8:10])
	ligatureArrayOff := binary.BigEndian.Uint16(d[10:12])
	if markClassCount == 0 {
		return parsedMarkLigSubtable{}
	}

	markCoverage, ok := parseCoverageAtDataCached(g.Data, off, markCoverageOff, meta)
	if !ok {
		return parsedMarkLigSubtable{}
	}
	ligatureCoverage, ok := parseCoverageAtDataCached(g.Data, off, ligatureCoverageOff, meta)
	if !ok {
		return parsedMarkLigSubtable{}
	}
	markArrayOffset, ok := resolveOffset(off, markArrayOff)
	if !ok || !hasBytesAt(g.Data, markArrayOffset, 2) {
		return parsedMarkLigSubtable{}
	}
	ligatureArrayOffset, ok := resolveOffset(off, ligatureArrayOff)
	if !ok || !hasBytesAt(g.Data, ligatureArrayOffset, 2) {
		return parsedMarkLigSubtable{}
	}

	return parsedMarkLigSubtable{
		valid:               true,
		markCoverage:        markCoverage,
		ligatureCoverage:    ligatureCoverage,
		markClassCount:      markClassCount,
		markArrayOffset:     markArrayOffset,
		ligatureArrayOffset: ligatureArrayOffset,
	}
}

func (g *GPOS) applyMarkToLigaturePos(lookup *LookupTable, glyphs []int, adjustments []api.Vector) {
	positions := adjustmentsToGlyphPositions(adjustments)
	g.applyMarkToLigaturePosDetailed(lookup, glyphs, positions)
	syncPositionsToAdjustments(positions, adjustments)
}

func (g *GPOS) applyMarkToLigaturePosDetailed(lookup *LookupTable, glyphs []int, positions []GlyphPosition) {
	session := newGPOSSession(len(glyphs))
	g.applyMarkToLigaturePosSession(lookup, glyphs, positions, session)
	finishAttachments(positions, session.attachParent)
}

func (g *GPOS) applyMarkToLigaturePosSession(lookup *LookupTable, glyphs []int, positions []GlyphPosition, session *gposSession) {
	subtables := g.getMarkLigSubtables(lookup)
	if len(subtables) == 0 {
		return
	}
	for i := 1; i < len(glyphs); i++ {
		if !session.consumeOp() {
			break
		}
		if lookupIgnoresGlyph(g.GDEF, lookup, glyphs[i]) {
			continue
		}
		g.applyMarkToLigatureAt(lookup, subtables, glyphs, positions, i, session)
	}
}

func (g *GPOS) findMarkLigatureIndex(st *parsedMarkLigSubtable, glyphs []int, markGlyphIndex int, session *gposSession) (int, int) {
	if g.GDEF != nil && g.GDEF.GlyphClassDef != nil {
		if prevNonMark := session.ensurePrevNonMark(g.GDEF, glyphs); prevNonMark != nil {
			j := prevNonMark[markGlyphIndex]
			if j < 0 {
				return -1, -1
			}
			ligCovIdx := st.ligatureCoverage.GetIndex(glyphs[j])
			if ligCovIdx < 0 {
				return -1, -1
			}
			return j, ligCovIdx
		}
	}
	for j := markGlyphIndex - 1; j >= 0; j-- {
		if j < markGlyphIndex-1 && !session.consumeOp() {
			return -1, -1
		}
		gid := glyphs[j]
		if g.GDEF != nil && g.GDEF.GlyphClassDef != nil {
			if g.GDEF.glyphClass(gid) == gdefGlyphClassMark {
				continue
			}
			ligCovIdx := st.ligatureCoverage.GetIndex(gid)
			if ligCovIdx < 0 {
				return -1, -1
			}
			return j, ligCovIdx
		}
		if st.markCoverage.GetIndex(gid) >= 0 {
			continue
		}
		ligCovIdx := st.ligatureCoverage.GetIndex(gid)
		if ligCovIdx < 0 {
			return -1, -1
		}
		return j, ligCovIdx
	}
	return -1, -1
}

func (g *GPOS) applyMarkToLigatureAt(lookup *LookupTable, subtables []parsedMarkLigSubtable, glyphs []int, positions []GlyphPosition, i int, session *gposSession) bool {
	for si := range subtables {
		if si > 0 && !session.consumeOp() {
			return false
		}
		st := &subtables[si]
		markIndex := st.markCoverage.GetIndex(glyphs[i])
		if markIndex < 0 {
			continue
		}

		ligatureGlyphIndex, ligatureCoverageIndex := g.findMarkLigatureIndex(st, glyphs, i, session)
		if ligatureGlyphIndex < 0 {
			continue
		}

		class, markAnchor, ok := g.readMarkArrayRecord(st.markArrayOffset, markIndex, st.markClassCount)
		if !ok {
			continue
		}
		componentIndex := i - ligatureGlyphIndex - 1
		if session != nil && len(session.ligComp) > 0 && i < len(session.ligComp) {
			if session.ligComp[i] >= 0 {
				componentIndex = session.ligComp[i]
			} else {
				// Per OpenType / HarfBuzz: marks that followed the entire ligature
				// (not skipped between internal components) attach to the last component.
				componentIndex = 0x7fffffff
			}
		} else if g.GDEF != nil {
			if g.GDEF.GlyphClassDef != nil {
				// All intervening glyphs between ligatureGlyphIndex and i are marks.
				componentIndex = 0
			} else {
				componentIndex = countNonMarkGlyphsBudgeted(g.GDEF, lookup, glyphs, ligatureGlyphIndex+1, i, session.opsPtr())
			}
		}
		ligatureAnchor, ok := g.readLigatureArrayAnchor(st.ligatureArrayOffset, ligatureCoverageIndex, componentIndex, int(class), st.markClassCount)
		if !ok {
			continue
		}

		positions[i].XPlacement = int32(ligatureAnchor.X) - int32(markAnchor.X)
		positions[i].YPlacement = int32(ligatureAnchor.Y) - int32(markAnchor.Y)
		if session != nil && i < len(session.attachParent) {
			session.attachParent[i] = ligatureGlyphIndex
		}
		return true
	}
	return false
}

// --- Type 6: Mark-to-Mark Attachment Positioning ---

type parsedMarkMarkSubtable struct {
	valid            bool
	mark1Coverage    CoverageTable
	mark2Coverage    CoverageTable
	markClassCount   uint16
	mark1ArrayOffset int
	mark2ArrayOffset int
}

func (g *GPOS) getMarkMarkSubtables(lookup *LookupTable) []parsedMarkMarkSubtable {
	if lookup == nil {
		return nil
	}
	g.cacheMu.RLock()
	if g.cache != nil {
		if subtables, found := g.cache.lookupMarkMark[lookup]; found {
			g.cacheMu.RUnlock()
			return subtables
		}
	}
	g.cacheMu.RUnlock()

	g.cacheMu.Lock()
	defer g.cacheMu.Unlock()
	c := g.ensureCacheLocked()
	if subtables, found := c.lookupMarkMark[lookup]; found {
		return subtables
	}
	offsets := lookup.getSubtableOffsets()
	subtables := make([]parsedMarkMarkSubtable, 0, len(offsets))
	for _, off := range offsets {
		parsed, found := c.markMark[off]
		if !found {
			parsed = g.parseMarkMarkSubtableAtLocked(off, &c.meta)
			c.markMark[off] = parsed
		}
		if parsed.valid {
			subtables = append(subtables, parsed)
		}
	}
	c.lookupMarkMark[lookup] = subtables
	return subtables
}

func (g *GPOS) parseMarkMarkSubtableAtLocked(off int, meta *layoutMetaCache) parsedMarkMarkSubtable {
	if !hasBytesAt(g.Data, off, 12) {
		return parsedMarkMarkSubtable{}
	}
	d := g.Data[off:]
	if binary.BigEndian.Uint16(d[0:2]) != 1 {
		return parsedMarkMarkSubtable{}
	}
	mark1CoverageOff := binary.BigEndian.Uint16(d[2:4])
	mark2CoverageOff := binary.BigEndian.Uint16(d[4:6])
	markClassCount := binary.BigEndian.Uint16(d[6:8])
	mark1ArrayOff := binary.BigEndian.Uint16(d[8:10])
	mark2ArrayOff := binary.BigEndian.Uint16(d[10:12])
	if markClassCount == 0 {
		return parsedMarkMarkSubtable{}
	}

	mark1Coverage, ok := parseCoverageAtDataCached(g.Data, off, mark1CoverageOff, meta)
	if !ok {
		return parsedMarkMarkSubtable{}
	}
	mark2Coverage, ok := parseCoverageAtDataCached(g.Data, off, mark2CoverageOff, meta)
	if !ok {
		return parsedMarkMarkSubtable{}
	}
	mark1ArrayOffset, ok := resolveOffset(off, mark1ArrayOff)
	if !ok || !hasBytesAt(g.Data, mark1ArrayOffset, 2) {
		return parsedMarkMarkSubtable{}
	}
	mark2ArrayOffset, ok := resolveOffset(off, mark2ArrayOff)
	if !ok || !hasBytesAt(g.Data, mark2ArrayOffset, 2) {
		return parsedMarkMarkSubtable{}
	}

	return parsedMarkMarkSubtable{
		valid:            true,
		mark1Coverage:    mark1Coverage,
		mark2Coverage:    mark2Coverage,
		markClassCount:   markClassCount,
		mark1ArrayOffset: mark1ArrayOffset,
		mark2ArrayOffset: mark2ArrayOffset,
	}
}

func (g *GPOS) applyMarkToMarkPos(lookup *LookupTable, glyphs []int, adjustments []api.Vector) {
	positions := adjustmentsToGlyphPositions(adjustments)
	g.applyMarkToMarkPosDetailed(lookup, glyphs, positions)
	syncPositionsToAdjustments(positions, adjustments)
}

func (g *GPOS) applyMarkToMarkPosDetailed(lookup *LookupTable, glyphs []int, positions []GlyphPosition) {
	session := newGPOSSession(len(glyphs))
	g.applyMarkToMarkPosSession(lookup, glyphs, positions, session)
	finishAttachments(positions, session.attachParent)
}

func (g *GPOS) applyMarkToMarkPosSession(lookup *LookupTable, glyphs []int, positions []GlyphPosition, session *gposSession) {
	subtables := g.getMarkMarkSubtables(lookup)
	if len(subtables) == 0 {
		return
	}
	lastMark := -1
	hasGDEFClass := g.GDEF != nil && g.GDEF.GlyphClassDef != nil
	if len(glyphs) > 0 {
		g0 := glyphs[0]
		if (!hasGDEFClass || g.GDEF.glyphClass(g0) == gdefGlyphClassMark) && !lookupIgnoresGlyph(g.GDEF, lookup, g0) {
			lastMark = 0
		}
	}
	for i := 1; i < len(glyphs); i++ {
		if !session.consumeOp() {
			break
		}
		gid := glyphs[i]
		if hasGDEFClass && g.GDEF.glyphClass(gid) != gdefGlyphClassMark {
			lastMark = -1
			continue
		}
		if lookupIgnoresGlyph(g.GDEF, lookup, gid) {
			continue
		}
		if lastMark >= 0 {
			g.applyMarkToMarkAtWithPrev(lookup, subtables, glyphs, positions, i, lastMark, session)
		}
		lastMark = i
	}
}

func (g *GPOS) findMark2Index(lookup *LookupTable, st *parsedMarkMarkSubtable, glyphs []int, mark1GlyphIndex int, session *gposSession) (int, int) {
	for j := mark1GlyphIndex - 1; j >= 0; j-- {
		if j < mark1GlyphIndex-1 && !session.consumeOp() {
			return -1, -1
		}
		gid := glyphs[j]
		if g.GDEF != nil && g.GDEF.GlyphClassDef != nil && g.GDEF.glyphClass(gid) != gdefGlyphClassMark {
			// Hit a base/ligature barrier: never attach across clusters.
			return -1, -1
		}
		if lookupIgnoresGlyph(g.GDEF, lookup, gid) {
			continue
		}
		mark2CovIdx := st.mark2Coverage.GetIndex(gid)
		if mark2CovIdx < 0 {
			return -1, -1
		}
		return j, mark2CovIdx
	}
	return -1, -1
}

func (g *GPOS) applyMarkToMarkAt(lookup *LookupTable, subtables []parsedMarkMarkSubtable, glyphs []int, positions []GlyphPosition, i int, session *gposSession) bool {
	return g.applyMarkToMarkAtWithPrev(lookup, subtables, glyphs, positions, i, -2, session)
}

func (g *GPOS) applyMarkToMarkAtWithPrev(lookup *LookupTable, subtables []parsedMarkMarkSubtable, glyphs []int, positions []GlyphPosition, i int, prevMarkIdx int, session *gposSession) bool {
	for si := range subtables {
		if si > 0 && !session.consumeOp() {
			return false
		}
		st := &subtables[si]
		mark1Index := st.mark1Coverage.GetIndex(glyphs[i])
		if mark1Index < 0 {
			continue
		}

		var mark2GlyphIndex, mark2CoverageIndex int
		if prevMarkIdx >= 0 {
			mark2GlyphIndex = prevMarkIdx
			mark2CoverageIndex = st.mark2Coverage.GetIndex(glyphs[prevMarkIdx])
			if mark2CoverageIndex < 0 {
				continue
			}
		} else if prevMarkIdx == -1 {
			continue
		} else {
			mark2GlyphIndex, mark2CoverageIndex = g.findMark2Index(lookup, st, glyphs, i, session)
			if mark2GlyphIndex < 0 {
				continue
			}
		}

		class, mark1Anchor, ok := g.readMarkArrayRecord(st.mark1ArrayOffset, mark1Index, st.markClassCount)
		if !ok {
			continue
		}
		mark2Anchor, ok := g.readMark2ArrayAnchor(st.mark2ArrayOffset, mark2CoverageIndex, int(class), st.markClassCount)
		if !ok {
			continue
		}

		positions[i].XPlacement = int32(mark2Anchor.X) - int32(mark1Anchor.X)
		positions[i].YPlacement = int32(mark2Anchor.Y) - int32(mark1Anchor.Y)
		if session != nil && i < len(session.attachParent) {
			session.attachParent[i] = mark2GlyphIndex
		}
		return true
	}
	return false
}

func (g *GPOS) readBaseArrayAnchor(baseArrayOffset int, baseIndex int, class int, markClassCount uint16) (anchor, bool) {
	if baseIndex < 0 || class < 0 || class >= int(markClassCount) || !hasBytesAt(g.Data, baseArrayOffset, 2) {
		return anchor{}, false
	}
	baseCount := binary.BigEndian.Uint16(g.Data[baseArrayOffset : baseArrayOffset+2])
	if baseIndex >= int(baseCount) {
		return anchor{}, false
	}
	delta := 2 + (uint64(baseIndex)*uint64(markClassCount)+uint64(class))*2
	anchorOffsetEntry, ok := indexedOffsetInBounds(baseArrayOffset, delta, 2, len(g.Data))
	if !ok {
		return anchor{}, false
	}
	anchorOffset := binary.BigEndian.Uint16(g.Data[anchorOffsetEntry : anchorOffsetEntry+2])
	if anchorOffset == 0 {
		return anchor{}, false
	}
	anchorAbsoluteOffset, ok := resolveOffset(baseArrayOffset, anchorOffset)
	if !ok || !hasBytesAt(g.Data, anchorAbsoluteOffset, 6) {
		return anchor{}, false
	}
	return parseAnchor(g.Data, anchorAbsoluteOffset), true
}

func (g *GPOS) readMarkArrayRecord(markArrayOffset int, markIndex int, markClassCount uint16) (uint16, anchor, bool) {
	if markIndex < 0 || !hasBytesAt(g.Data, markArrayOffset, 2) {
		return 0, anchor{}, false
	}
	markCount := binary.BigEndian.Uint16(g.Data[markArrayOffset : markArrayOffset+2])
	if markIndex >= int(markCount) {
		return 0, anchor{}, false
	}

	recordOffset, ok := indexedOffsetInBounds(markArrayOffset, 2+uint64(markIndex)*4, 4, len(g.Data))
	if !ok {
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
	anchorAbsoluteOffset, ok := resolveOffset(markArrayOffset, anchorOffset)
	if !ok || !hasBytesAt(g.Data, anchorAbsoluteOffset, 6) {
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

	delta := 2 + (uint64(mark2Index)*uint64(markClassCount)+uint64(class))*2
	anchorOffsetEntry, ok := indexedOffsetInBounds(mark2ArrayOffset, delta, 2, len(g.Data))
	if !ok {
		return anchor{}, false
	}
	anchorOffset := binary.BigEndian.Uint16(g.Data[anchorOffsetEntry : anchorOffsetEntry+2])
	if anchorOffset == 0 {
		return anchor{}, false
	}

	anchorAbsoluteOffset, ok := resolveOffset(mark2ArrayOffset, anchorOffset)
	if !ok || !hasBytesAt(g.Data, anchorAbsoluteOffset, 6) {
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

	ligatureAttachOffsetEntry, ok := indexedOffsetInBounds(ligatureArrayOffset, 2+uint64(ligatureIndex)*2, 2, len(g.Data))
	if !ok {
		return anchor{}, false
	}
	ligatureAttachRel := binary.BigEndian.Uint16(g.Data[ligatureAttachOffsetEntry : ligatureAttachOffsetEntry+2])
	if ligatureAttachRel == 0 {
		return anchor{}, false
	}
	ligatureAttachOffset, ok := resolveOffset(ligatureArrayOffset, ligatureAttachRel)
	if !ok || !hasBytesAt(g.Data, ligatureAttachOffset, 2) {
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

	delta := 2 + (uint64(componentIndex)*uint64(markClassCount)+uint64(class))*2
	anchorOffsetEntry, ok := indexedOffsetInBounds(ligatureAttachOffset, delta, 2, len(g.Data))
	if !ok {
		return anchor{}, false
	}
	anchorOffset := binary.BigEndian.Uint16(g.Data[anchorOffsetEntry : anchorOffsetEntry+2])
	if anchorOffset == 0 {
		return anchor{}, false
	}

	anchorAbsoluteOffset, ok := resolveOffset(ligatureAttachOffset, anchorOffset)
	if !ok || !hasBytesAt(g.Data, anchorAbsoluteOffset, 6) {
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

// --- Type 2: Pair Adjustment Positioning ---

func (g *GPOS) applyPairAdj(lookup *LookupTable, glyphs []int, adjustments []api.Vector) {
	positions := adjustmentsToGlyphPositions(adjustments)
	g.applyPairAdjDetailed(lookup, glyphs, positions)
	syncPositionsToAdjustments(positions, adjustments)
}

type parsedPairPosSubtable struct {
	valid              bool
	format             uint16
	off                int
	coverage           CoverageTable
	valFormat1         uint16
	valFormat2         uint16
	valueSize1         int
	valueSize2         int
	pairRecordSize     int
	class2RecordSize   int
	pairSetCount       uint16
	classDef1          ClassDefTable
	classDef2          ClassDefTable
	class1Count        uint16
	class2Count        uint16
	classRecordsOffset int
}

func (g *GPOS) getPairPosSubtables(lookup *LookupTable) []parsedPairPosSubtable {
	if lookup == nil {
		return nil
	}
	g.cacheMu.RLock()
	if g.cache != nil {
		if subtables, found := g.cache.lookupPair[lookup]; found {
			g.cacheMu.RUnlock()
			return subtables
		}
	}
	g.cacheMu.RUnlock()

	g.cacheMu.Lock()
	defer g.cacheMu.Unlock()
	c := g.ensureCacheLocked()
	if subtables, found := c.lookupPair[lookup]; found {
		return subtables
	}
	offsets := lookup.getSubtableOffsets()
	subtables := make([]parsedPairPosSubtable, 0, len(offsets))
	for _, off := range offsets {
		parsed, found := c.pair[off]
		if !found {
			parsed = g.parsePairPosSubtableAtLocked(off, &c.meta)
			c.pair[off] = parsed
		}
		if parsed.valid {
			subtables = append(subtables, parsed)
		}
	}
	c.lookupPair[lookup] = subtables
	return subtables
}

func (g *GPOS) parsePairPosSubtableAtLocked(off int, meta *layoutMetaCache) parsedPairPosSubtable {
	if !hasBytesAt(g.Data, off, 8) {
		return parsedPairPosSubtable{}
	}
	d := g.Data[off:]
	format := binary.BigEndian.Uint16(d[0:2])
	coverage, ok := parseCoverageAtDataCached(g.Data, off, binary.BigEndian.Uint16(d[2:4]), meta)
	if !ok {
		return parsedPairPosSubtable{}
	}

	valFormat1 := binary.BigEndian.Uint16(d[4:6])
	valFormat2 := binary.BigEndian.Uint16(d[6:8])
	valueSize1 := ValueRecordSize(valFormat1)
	valueSize2 := ValueRecordSize(valFormat2)

	if format == 1 {
		if !hasBytesAt(g.Data, off, 10) {
			return parsedPairPosSubtable{}
		}
		pairSetCount := binary.BigEndian.Uint16(d[8:10])
		if !hasBytesAt(g.Data, off, 10+int(pairSetCount)*2) {
			return parsedPairPosSubtable{}
		}
		return parsedPairPosSubtable{
			valid:          true,
			format:         1,
			off:            off,
			coverage:       coverage,
			valFormat1:     valFormat1,
			valFormat2:     valFormat2,
			valueSize1:     valueSize1,
			valueSize2:     valueSize2,
			pairRecordSize: 2 + valueSize1 + valueSize2,
			pairSetCount:   pairSetCount,
		}
	} else if format == 2 {
		if !hasBytesAt(g.Data, off, 16) {
			return parsedPairPosSubtable{}
		}
		classDef1Off := binary.BigEndian.Uint16(d[8:10])
		classDef2Off := binary.BigEndian.Uint16(d[10:12])
		class1Count := binary.BigEndian.Uint16(d[12:14])
		class2Count := binary.BigEndian.Uint16(d[14:16])
		if class1Count == 0 || class2Count == 0 {
			return parsedPairPosSubtable{}
		}

		classDef1, ok := parseOptionalClassDefAtDataCached(g.Data, off, classDef1Off, meta)
		if !ok {
			return parsedPairPosSubtable{}
		}
		classDef2, ok := parseOptionalClassDefAtDataCached(g.Data, off, classDef2Off, meta)
		if !ok {
			return parsedPairPosSubtable{}
		}

		return parsedPairPosSubtable{
			valid:              true,
			format:             2,
			off:                off,
			coverage:           coverage,
			valFormat1:         valFormat1,
			valFormat2:         valFormat2,
			valueSize1:         valueSize1,
			valueSize2:         valueSize2,
			class2RecordSize:   valueSize1 + valueSize2,
			classDef1:          classDef1,
			classDef2:          classDef2,
			class1Count:        class1Count,
			class2Count:        class2Count,
			classRecordsOffset: off + 16,
		}
	}
	return parsedPairPosSubtable{}
}

func (g *GPOS) applyPairAdjDetailed(lookup *LookupTable, glyphs []int, positions []GlyphPosition) {
	session := newGPOSSession(len(glyphs))
	g.applyPairAdjSession(lookup, glyphs, positions, session)
}

func (g *GPOS) applyPairAdjSession(lookup *LookupTable, glyphs []int, positions []GlyphPosition, session *gposSession) {
	subtables := g.getPairPosSubtables(lookup)
	if len(subtables) == 0 {
		return
	}

	opsPtr := session.opsPtr()
	for i := 0; i < len(glyphs); i++ {
		if !session.consumeOp() {
			break
		}
		if lookupIgnoresGlyph(g.GDEF, lookup, glyphs[i]) {
			continue
		}
		secondIndex := nextLookupGlyphIndexBudgeted(g.GDEF, lookup, glyphs, i+1, opsPtr)
		if secondIndex < 0 {
			continue
		}
		if matched, advanceSecond := g.applyPairPosSubtablesAt(subtables, glyphs, positions, i, secondIndex, session); matched && advanceSecond {
			i = secondIndex
		}
	}
}

func (g *GPOS) applyPairPosSubtablesAt(subtables []parsedPairPosSubtable, glyphs []int, positions []GlyphPosition, i int, secondIndex int, session *gposSession) (matched bool, advanceSecond bool) {
	gid1 := glyphs[i]
	gid2 := glyphs[secondIndex]

	for si := range subtables {
		if si > 0 && !session.consumeOp() {
			return false, false
		}
		st := &subtables[si]
		covIdx := st.coverage.GetIndex(gid1)
		if covIdx < 0 {
			continue
		}

		if st.format == 1 {
			if covIdx >= int(st.pairSetCount) || gid2 < 0 || gid2 > 0xffff {
				continue
			}
			pairSetRel := binary.BigEndian.Uint16(g.Data[st.off+10+covIdx*2 : st.off+12+covIdx*2])
			psOff, ok := resolveOffset(st.off, pairSetRel)
			if !ok || !hasBytesAt(g.Data, psOff, 2) {
				continue
			}
			pairValueCount := int(binary.BigEndian.Uint16(g.Data[psOff : psOff+2]))
			if pairValueCount == 0 {
				continue
			}
			recordsStart := psOff + 2
			recordSize := st.pairRecordSize
			maxAvail := (len(g.Data) - recordsStart) / recordSize
			if pairValueCount > maxAvail {
				pairValueCount = maxAvail
			}
			if pairValueCount <= 0 {
				continue
			}

			// OpenType PairSet PairValueRecords are sorted by secondGlyph: O(log N) binary search.
			target := uint16(gid2)
			j := sort.Search(pairValueCount, func(j int) bool {
				recOff := recordsStart + j*recordSize
				return binary.BigEndian.Uint16(g.Data[recOff:recOff+2]) >= target
			})
			if j < pairValueCount {
				recOff := recordsStart + j*recordSize
				if binary.BigEndian.Uint16(g.Data[recOff:recOff+2]) == target {
					vr1, _ := ParseValueRecord(g.Data[recOff+2:recOff+2+st.valueSize1], st.valFormat1)
					vr2, _ := ParseValueRecord(g.Data[recOff+2+st.valueSize1:recOff+recordSize], st.valFormat2)
					applyValueRecordDetailed(positions, i, vr1)
					applyValueRecordDetailed(positions, secondIndex, vr2)
					return true, st.valFormat2 != 0
				}
			}
		} else if st.format == 2 {
			class1 := st.classDef1.GetClass(gid1)
			class2 := st.classDef2.GetClass(gid2)
			if class1 < 0 || class1 >= int(st.class1Count) || class2 < 0 || class2 >= int(st.class2Count) {
				continue
			}
			class2RecordSize := st.class2RecordSize
			if class2RecordSize > 0 {
				pairIndex := uint64(class1)*uint64(st.class2Count) + uint64(class2)
				delta := pairIndex * uint64(class2RecordSize)
				recordOffset, ok := indexedOffsetInBounds(st.classRecordsOffset, delta, class2RecordSize, len(g.Data))
				if !ok {
					continue
				}
				vr1, _ := ParseValueRecord(g.Data[recordOffset:recordOffset+st.valueSize1], st.valFormat1)
				vr2, _ := ParseValueRecord(g.Data[recordOffset+st.valueSize1:recordOffset+class2RecordSize], st.valFormat2)
				applyValueRecordDetailed(positions, i, vr1)
				applyValueRecordDetailed(positions, secondIndex, vr2)
			}
			return true, st.valFormat2 != 0
		}
	}
	return false, false
}

// --- Type 7 (ContextPos) & Type 8 (ChainingContextPos) ---

func (g *GPOS) getContextPosSubtableLocked(c *gposCache, off int, chained bool) (parsedContextSubtable, bool) {
	if chained {
		if st, ok := c.chainContext[off]; ok {
			return st, st.valid
		}
		parsed, ok := parseChainingContextSubtableDataCached(g.Data, off, &c.meta)
		parsed.valid = ok
		c.chainContext[off] = parsed
		return parsed, ok
	}
	if st, ok := c.context[off]; ok {
		return st, st.valid
	}
	parsed, ok := parseContextSubtableDataCached(g.Data, off, &c.meta)
	parsed.valid = ok
	c.context[off] = parsed
	return parsed, ok
}

func (g *GPOS) getContextualPosSubtables(lookup *LookupTable, chained bool) []parsedContextSubtable {
	if lookup == nil {
		return nil
	}
	g.cacheMu.RLock()
	if g.cache != nil {
		if chained {
			if subtables, found := g.cache.lookupChainContext[lookup]; found {
				g.cacheMu.RUnlock()
				return subtables
			}
		} else {
			if subtables, found := g.cache.lookupContext[lookup]; found {
				g.cacheMu.RUnlock()
				return subtables
			}
		}
	}
	g.cacheMu.RUnlock()

	g.cacheMu.Lock()
	defer g.cacheMu.Unlock()
	c := g.ensureCacheLocked()
	if chained {
		if subtables, found := c.lookupChainContext[lookup]; found {
			return subtables
		}
	} else {
		if subtables, found := c.lookupContext[lookup]; found {
			return subtables
		}
	}
	offsets := lookup.getSubtableOffsets()
	subtables := make([]parsedContextSubtable, 0, len(offsets))
	for _, off := range offsets {
		if st, ok := g.getContextPosSubtableLocked(c, off, chained); ok {
			subtables = append(subtables, st)
		}
	}
	if chained {
		c.lookupChainContext[lookup] = subtables
	} else {
		c.lookupContext[lookup] = subtables
	}
	return subtables
}

func (g *GPOS) applyContextPosSession(lookup *LookupTable, glyphs []int, positions []GlyphPosition, session *gposSession) {
	g.applyContextualPosSession(lookup, glyphs, positions, false, session)
}

func (g *GPOS) applyChainingContextPosSession(lookup *LookupTable, glyphs []int, positions []GlyphPosition, session *gposSession) {
	g.applyContextualPosSession(lookup, glyphs, positions, true, session)
}

func (g *GPOS) applyContextualPosSession(lookup *LookupTable, glyphs []int, positions []GlyphPosition, chained bool, session *gposSession) {
	if g.LookupList == nil || len(glyphs) == 0 {
		return
	}
	subtables := g.getContextualPosSubtables(lookup, chained)
	if len(subtables) == 0 {
		return
	}

	// OpenType: iterate glyph positions on the outside, trying subtables 0..N-1
	// in order at each position and stopping at the first matching rule/subtable.
	for i := 0; i < len(glyphs); {
		if !session.consumeOp() {
			break
		}
		if lookupIgnoresGlyph(g.GDEF, lookup, glyphs[i]) {
			i++
			continue
		}
		nextPos, matched := g.applyContextPosSubtablesAt(lookup, subtables, glyphs, positions, i, len(glyphs), 0, session)
		if !matched {
			i++
			continue
		}
		if nextPos > i {
			i = nextPos
		} else {
			i++
		}
	}
}

func (g *GPOS) applyContextPosSubtablesAt(
	lookup *LookupTable,
	subtables []parsedContextSubtable,
	glyphs []int,
	positions []GlyphPosition,
	index int,
	limit int,
	depth int,
	session *gposSession,
) (int, bool) {
	if depth >= maxGPOSNestingDepth || g.LookupList == nil || !session.consumeOp() {
		return index, false
	}
	if index < 0 || index >= limit || limit > len(glyphs) {
		return index, false
	}
	if lookupIgnoresGlyph(g.GDEF, lookup, glyphs[index]) {
		return index, false
	}

	opsPtr := session.opsPtr()
	for si := range subtables {
		if si > 0 && !session.consumeOp() {
			break
		}
		rule, inputIndexes, ok := subtables[si].matchAtOps(g.GDEF, lookup, glyphs, index, limit, opsPtr)
		if !ok {
			continue
		}
		inputEnd := inputIndexes[len(inputIndexes)-1] + 1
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
			if targetIndex < 0 || targetIndex >= len(glyphs) {
				continue
			}
			g.applyContextPosLookupAt(g.LookupList.Lookups[rec.lookupIndex], glyphs, positions, targetIndex, inputEnd, depth+1, session)
		}
		return inputEnd, true
	}
	return index, false
}

func (g *GPOS) applyContextPosLookupAt(
	lookup *LookupTable,
	glyphs []int,
	positions []GlyphPosition,
	index int,
	limit int,
	depth int,
	session *gposSession,
) {
	if depth >= maxGPOSNestingDepth || lookup == nil || index < 0 || index >= len(glyphs) || !session.consumeOp() {
		return
	}
	if lookup.Type == 9 {
		resolved, ok := g.getResolvedExtensionLookup(lookup)
		if !ok {
			return
		}
		lookup = resolved
	}
	if lookupIgnoresGlyph(g.GDEF, lookup, glyphs[index]) {
		return
	}
	if limit > len(glyphs) {
		limit = len(glyphs)
	}
	if limit <= index {
		return
	}

	switch lookup.Type {
	case 1: // Single Adjustment
		subtables := g.getSinglePosSubtables(lookup)
		g.applySinglePosSubtablesAt(subtables, glyphs[index], positions, index, session)
	case 2: // Pair Adjustment
		secondIndex := nextLookupGlyphIndexBudgeted(g.GDEF, lookup, glyphs, index+1, session.opsPtr())
		if secondIndex < 0 || secondIndex >= limit {
			return
		}
		subtables := g.getPairPosSubtables(lookup)
		g.applyPairPosSubtablesAt(subtables, glyphs, positions, index, secondIndex, session)
	case 3: // Cursive Attachment
		subtables := g.getCursivePosSubtables(lookup)
		g.applyCursivePosAt(lookup, subtables, glyphs, positions, index, session)
	case 4: // Mark-to-Base
		if index > 0 {
			subtables := g.getMarkBaseSubtables(lookup)
			g.applyMarkToBaseAt(lookup, subtables, glyphs, positions, index, session)
		}
	case 5: // Mark-to-Ligature
		if index > 0 {
			subtables := g.getMarkLigSubtables(lookup)
			g.applyMarkToLigatureAt(lookup, subtables, glyphs, positions, index, session)
		}
	case 6: // Mark-to-Mark
		if index > 0 {
			subtables := g.getMarkMarkSubtables(lookup)
			g.applyMarkToMarkAt(lookup, subtables, glyphs, positions, index, session)
		}
	case 7: // Context Positioning
		subtables := g.getContextualPosSubtables(lookup, false)
		g.applyContextPosSubtablesAt(lookup, subtables, glyphs, positions, index, limit, depth, session)
	case 8: // Chaining Context Positioning
		subtables := g.getContextualPosSubtables(lookup, true)
		g.applyContextPosSubtablesAt(lookup, subtables, glyphs, positions, index, limit, depth, session)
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
	if resolved, ok := g.getResolvedExtensionLookup(lookup); ok {
		g.applyLookupDetailed(resolved, glyphs, positions)
	}
}
