package layout

import (
	"encoding/binary"
	"fmt"
	"sort"
	"unicode"
)

const (
	maxLayoutNestingDepth       = 32
	maxContextRulesPerSubtable  = 65536
	maxContextSubtableElements  = 131072
	maxTableContextElements     = 524288
	maxTableMetaEntries         = 1 << 20
	maxLookupListTotalSubtables = 1 << 18
	maxCachedScriptPlans        = 256
	minLayoutOpBudget           = 65536
	maxLayoutOpBudget           = 4 << 20
	layoutOpBudgetPerGlyph      = 1024
)

func consumeOpPtr(opsLeft *int) bool {
	if opsLeft == nil {
		return true
	}
	if *opsLeft <= 0 {
		return false
	}
	*opsLeft--
	return true
}

func indexedOffsetInBounds(base int, delta uint64, size int, dataLen int) (int, bool) {
	if base < 0 || size < 0 || base > dataLen {
		return 0, false
	}
	avail := uint64(dataLen - base)
	if uint64(size) > avail || delta > avail-uint64(size) {
		return 0, false
	}
	return base + int(delta), true
}

type layoutMetaCache struct {
	coverages                map[int]CoverageTable
	classDefs                map[int]ClassDefTable
	remainingMetaEntries     int
	remainingContextElements int
}

func newLayoutMetaCache() layoutMetaCache {
	return layoutMetaCache{
		coverages:                make(map[int]CoverageTable),
		classDefs:                make(map[int]ClassDefTable),
		remainingMetaEntries:     maxTableMetaEntries,
		remainingContextElements: maxTableContextElements,
	}
}

func (m *layoutMetaCache) consumeMeta(n int) bool {
	if m == nil || n <= 0 {
		return true
	}
	if n > m.remainingMetaEntries {
		return false
	}
	m.remainingMetaEntries -= n
	return true
}

func (m *layoutMetaCache) getCoverage(data []byte, offset int) (CoverageTable, bool) {
	if m == nil {
		cov, err := parseCoverage(data, offset)
		return cov, err == nil
	}
	if cov, exists := m.coverages[offset]; exists {
		return cov, cov != nil
	}
	if m.remainingMetaEntries <= 0 {
		return nil, false
	}
	cov, err := parseCoverageWithBudget(data, offset, &m.remainingMetaEntries)
	if err != nil {
		if m.remainingMetaEntries > 0 {
			m.remainingMetaEntries--
			m.coverages[offset] = nil
		}
		return nil, false
	}
	m.coverages[offset] = cov
	return cov, true
}

func (m *layoutMetaCache) getClassDef(data []byte, offset int) (ClassDefTable, bool) {
	if m == nil {
		cd, err := parseClassDef(data, offset)
		return cd, err == nil
	}
	if cd, exists := m.classDefs[offset]; exists {
		return cd, cd != nil
	}
	if m.remainingMetaEntries <= 0 {
		return nil, false
	}
	cd, err := parseClassDefWithBudget(data, offset, &m.remainingMetaEntries)
	if err != nil {
		if m.remainingMetaEntries > 0 {
			m.remainingMetaEntries--
			m.classDefs[offset] = nil
		}
		return nil, false
	}
	m.classDefs[offset] = cd
	return cd, true
}

type contextElementBudget struct {
	subtableLeft int
	tableLeft    *int
}

func newContextElementBudget(meta *layoutMetaCache) *contextElementBudget {
	b := &contextElementBudget{
		subtableLeft: maxContextSubtableElements,
	}
	if meta != nil {
		b.tableLeft = &meta.remainingContextElements
	}
	return b
}

func (b *contextElementBudget) remaining() int {
	if b == nil {
		return maxContextSubtableElements
	}
	rem := b.subtableLeft
	if b.tableLeft != nil && *b.tableLeft < rem {
		rem = *b.tableLeft
	}
	if rem < 0 {
		return 0
	}
	return rem
}

func (b *contextElementBudget) consume(n int) bool {
	if b == nil || n <= 0 {
		return true
	}
	if n > b.subtableLeft {
		b.subtableLeft = 0
		return false
	}
	if b.tableLeft != nil && n > *b.tableLeft {
		*b.tableLeft = 0
		return false
	}
	b.subtableLeft -= n
	if b.tableLeft != nil {
		*b.tableLeft -= n
	}
	return true
}

func (b *contextElementBudget) exhausted() bool {
	return b != nil && b.remaining() <= 0
}

func layoutOpBudget(glyphCount int) int {
	if glyphCount <= 0 {
		return minLayoutOpBudget
	}
	if glyphCount > maxLayoutOpBudget/layoutOpBudgetPerGlyph {
		return maxLayoutOpBudget
	}
	budget := glyphCount * layoutOpBudgetPerGlyph
	if budget < minLayoutOpBudget {
		return minLayoutOpBudget
	}
	return budget
}

func hasBytesAt(data []byte, offset int, size int) bool {
	if offset < 0 || size < 0 || offset > len(data) {
		return false
	}
	return size <= len(data)-offset
}

func hasTableBytes(data []byte, offset uint16, size int) bool {
	return hasBytesAt(data, int(offset), size)
}

func resolveOffset(base int, rel uint16) (int, bool) {
	if base < 0 {
		return 0, false
	}
	maxInt := int(^uint(0) >> 1)
	if int(rel) > maxInt-base {
		return 0, false
	}
	return base + int(rel), true
}

func resolveOffset32(base int, rel uint32) (int, bool) {
	if base < 0 {
		return 0, false
	}
	offset := uint64(base) + uint64(rel)
	maxInt := uint64(^uint(0) >> 1)
	if offset > maxInt {
		return 0, false
	}
	return int(offset), true
}

const (
	tagDefaultScriptUpper uint32 = 0x44464c54 // "DFLT"
	tagDefaultScriptLower uint32 = 0x64666c74 // "dflt"
	noRequiredFeature     uint16 = 0xffff
)

// ScriptList represents the ScriptList table in GSUB/GPOS.
type ScriptList struct {
	Scripts []ScriptRecord
}

type ScriptRecord struct {
	Tag    uint32
	Offset int
}

func (sl *ScriptList) selectFeatureIndices(data []byte, scriptTag, languageTag uint32, featureCount int) ([]int, bool) {
	indices, ok, _ := sl.selectFeatureIndicesBudgeted(data, scriptTag, languageTag, featureCount, nil)
	return indices, ok
}

func (sl *ScriptList) selectFeatureIndicesBudgeted(data []byte, scriptTag, languageTag uint32, featureCount int, opsLeft *int) ([]int, bool, bool) {
	req, indices, ok, complete := sl.selectFeatureIndicesWithRequiredBudgeted(data, scriptTag, languageTag, featureCount, opsLeft)
	if !complete {
		return nil, false, false
	}
	if !ok {
		return nil, false, true
	}
	if req < 0 {
		return indices, true, true
	}
	combined := make([]int, 0, min(len(indices)+1, 64))
	combined = append(combined, req)
	for _, idx := range indices {
		if !consumeOpPtr(opsLeft) {
			return combined, true, false
		}
		if idx != req {
			combined = append(combined, idx)
		}
	}
	return combined, true, true
}

func (sl *ScriptList) selectFeatureIndicesWithRequired(data []byte, scriptTag, languageTag uint32, featureCount int) (int, []int, bool) {
	req, indices, ok, _ := sl.selectFeatureIndicesWithRequiredBudgeted(data, scriptTag, languageTag, featureCount, nil)
	return req, indices, ok
}

func (sl *ScriptList) selectFeatureIndicesWithRequiredBudgeted(data []byte, scriptTag, languageTag uint32, featureCount int, opsLeft *int) (int, []int, bool, bool) {
	if sl == nil || len(sl.Scripts) == 0 || featureCount <= 0 {
		return -1, nil, false, true
	}

	script, ok, complete := sl.selectScriptBudgeted(scriptTag, opsLeft)
	if !complete {
		return -1, nil, false, false
	}
	if !ok {
		return -1, nil, false, true
	}

	langSysOffset, ok, complete := selectLangSysOffsetBudgeted(data, script.Offset, languageTag, opsLeft)
	if !complete {
		return -1, nil, false, false
	}
	if !ok {
		return -1, nil, false, true
	}

	return parseLangSysFeatureIndicesWithRequiredBudgeted(data, langSysOffset, featureCount, opsLeft)
}

func (sl *ScriptList) selectScript(scriptTag uint32) (ScriptRecord, bool) {
	script, ok, _ := sl.selectScriptBudgeted(scriptTag, nil)
	return script, ok
}

func (sl *ScriptList) selectScriptBudgeted(scriptTag uint32, opsLeft *int) (ScriptRecord, bool, bool) {
	if sl == nil || len(sl.Scripts) == 0 {
		return ScriptRecord{}, false, true
	}
	var dfltUpper, dfltLower ScriptRecord
	hasUpper, hasLower := false, false
	for _, script := range sl.Scripts {
		if !consumeOpPtr(opsLeft) {
			return ScriptRecord{}, false, false
		}
		if scriptTag != 0 && script.Tag == scriptTag {
			return script, true, true
		}
		if !hasUpper && script.Tag == tagDefaultScriptUpper {
			dfltUpper = script
			hasUpper = true
			if scriptTag == 0 {
				return dfltUpper, true, true
			}
		} else if !hasLower && script.Tag == tagDefaultScriptLower {
			dfltLower = script
			hasLower = true
		}
	}
	if hasUpper {
		return dfltUpper, true, true
	}
	if hasLower {
		return dfltLower, true, true
	}
	if scriptTag == 0 {
		return sl.Scripts[0], true, true
	}
	return ScriptRecord{}, false, true
}

func selectLangSysOffset(data []byte, scriptOffset int, languageTag uint32) (int, bool) {
	off, ok, _ := selectLangSysOffsetBudgeted(data, scriptOffset, languageTag, nil)
	return off, ok
}

func selectLangSysOffsetBudgeted(data []byte, scriptOffset int, languageTag uint32, opsLeft *int) (int, bool, bool) {
	if !hasBytesAt(data, scriptOffset, 4) {
		return 0, false, true
	}
	d := data[scriptOffset:]
	defaultLangSysOffset := binary.BigEndian.Uint16(d[0:2])
	langSysCount := binary.BigEndian.Uint16(d[2:4])
	if !hasBytesAt(data, scriptOffset, 4+int(langSysCount)*6) {
		return 0, false, true
	}

	if languageTag != 0 {
		for i := 0; i < int(langSysCount); i++ {
			if !consumeOpPtr(opsLeft) {
				return 0, false, false
			}
			rec := 4 + i*6
			tag := binary.BigEndian.Uint32(d[rec : rec+4])
			if tag == languageTag {
				rel := binary.BigEndian.Uint16(d[rec+4 : rec+6])
				off, ok := resolveLangSysOffset(scriptOffset, rel)
				return off, ok, true
			}
		}
	}

	if defaultLangSysOffset != 0 {
		off, ok := resolveLangSysOffset(scriptOffset, defaultLangSysOffset)
		return off, ok, true
	}
	if languageTag == 0 && langSysCount > 0 {
		firstLangSysRel := binary.BigEndian.Uint16(d[8:10])
		off, ok := resolveLangSysOffset(scriptOffset, firstLangSysRel)
		return off, ok, true
	}
	return 0, false, true
}

func resolveLangSysOffset(scriptOffset int, rel uint16) (int, bool) {
	return resolveOffset(scriptOffset, rel)
}

func parseLangSysFeatureIndicesWithRequired(data []byte, langSysOffset int, featureCount int) (int, []int, bool) {
	req, indices, ok, _ := parseLangSysFeatureIndicesWithRequiredBudgeted(data, langSysOffset, featureCount, nil)
	return req, indices, ok
}

func parseLangSysFeatureIndicesWithRequiredBudgeted(data []byte, langSysOffset int, featureCount int, opsLeft *int) (int, []int, bool, bool) {
	if !hasBytesAt(data, langSysOffset, 6) {
		return -1, nil, false, true
	}
	d := data[langSysOffset:]
	requiredFeatureIndex := binary.BigEndian.Uint16(d[2:4])
	featureIndexCount := binary.BigEndian.Uint16(d[4:6])
	if !hasBytesAt(data, langSysOffset, 6+int(featureIndexCount)*2) {
		return -1, nil, false, true
	}

	req := -1
	if requiredFeatureIndex != noRequiredFeature {
		r := int(requiredFeatureIndex)
		if r >= 0 && r < featureCount {
			req = r
		}
	}

	seen := make(map[int]bool)
	var indices []int
	for i := 0; i < int(featureIndexCount); i++ {
		if !consumeOpPtr(opsLeft) {
			return req, indices, true, false
		}
		idx := int(binary.BigEndian.Uint16(d[6+i*2 : 8+i*2]))
		if idx >= 0 && idx < featureCount && !seen[idx] {
			indices = append(indices, idx)
			seen[idx] = true
		}
	}

	return req, indices, true, true
}

// FeatureList represents the FeatureList table in GSUB/GPOS.
type FeatureList struct {
	Features []FeatureRecord
}

type FeatureRecord struct {
	Tag    uint32
	Offset int
}

// LookupList represents the LookupList table in GSUB/GPOS.
type LookupList struct {
	Lookups []*LookupTable
}

type LookupTable struct {
	Type             uint16
	Flag             uint16
	SubtableOffsets  []uint16 // Absolute offsets from table start (when <= 0xffff)
	subtableOffsets  []int
	MarkFilteringSet uint16
}

func (lt *LookupTable) getSubtableOffsets() []int {
	if lt == nil {
		return nil
	}
	if len(lt.subtableOffsets) > 0 {
		return lt.subtableOffsets
	}
	if len(lt.SubtableOffsets) == 0 {
		return nil
	}
	offs := make([]int, len(lt.SubtableOffsets))
	for i, off := range lt.SubtableOffsets {
		offs[i] = int(off)
	}
	return offs
}

func resolveExtensionLookup(data []byte, lookup *LookupTable, disallowedType uint16) (*LookupTable, bool) {
	if lookup == nil {
		return nil, false
	}
	var resolvedType uint16
	var resolvedOffsets []int
	var resolvedOffsets16 []uint16
	allFit16 := true
	seenOffsets := make(map[int]struct{})

	for _, off := range lookup.getSubtableOffsets() {
		if !hasBytesAt(data, off, 8) {
			continue
		}
		d := data[off:]
		format := binary.BigEndian.Uint16(d[0:2])
		if format != 1 {
			continue
		}
		lookupType := binary.BigEndian.Uint16(d[2:4])
		if lookupType == 0 || lookupType == disallowedType {
			continue
		}
		if resolvedType == 0 {
			resolvedType = lookupType
		} else if lookupType != resolvedType {
			continue
		}
		extensionOffset := binary.BigEndian.Uint32(d[4:8])
		subtableOffset, ok := resolveOffset32(off, extensionOffset)
		if !ok || !hasBytesAt(data, subtableOffset, 2) {
			continue
		}
		if _, dup := seenOffsets[subtableOffset]; dup {
			continue
		}
		seenOffsets[subtableOffset] = struct{}{}
		resolvedOffsets = append(resolvedOffsets, subtableOffset)
		if subtableOffset <= 0xffff {
			resolvedOffsets16 = append(resolvedOffsets16, uint16(subtableOffset))
		} else {
			allFit16 = false
		}
	}

	if resolvedType == 0 || len(resolvedOffsets) == 0 {
		return nil, false
	}
	lt := &LookupTable{
		Type:             resolvedType,
		Flag:             lookup.Flag,
		subtableOffsets:  resolvedOffsets,
		MarkFilteringSet: lookup.MarkFilteringSet,
	}
	if allFit16 {
		lt.SubtableOffsets = resolvedOffsets16
	}
	return lt, true
}

func parseExtensionLookup(data []byte, offset int, parentFlag uint16, parentMarkFilteringSet uint16, disallowedType uint16) (*LookupTable, bool) {
	if !hasBytesAt(data, offset, 8) {
		return nil, false
	}
	d := data[offset:]
	format := binary.BigEndian.Uint16(d[0:2])
	if format != 1 {
		return nil, false
	}

	lookupType := binary.BigEndian.Uint16(d[2:4])
	if lookupType == 0 || lookupType == disallowedType {
		return nil, false
	}

	extensionOffset := binary.BigEndian.Uint32(d[4:8])
	subtableOffset, ok := resolveOffset32(offset, extensionOffset)
	if !ok || !hasBytesAt(data, subtableOffset, 2) {
		return nil, false
	}

	lt := &LookupTable{
		Type:             lookupType,
		Flag:             parentFlag,
		subtableOffsets:  []int{subtableOffset},
		MarkFilteringSet: parentMarkFilteringSet,
	}
	if subtableOffset <= 0xffff {
		lt.SubtableOffsets = []uint16{uint16(subtableOffset)}
	}
	return lt, true
}

type CoverageTable interface {
	GetIndex(glyphID int) int
}

type coverageFormat1Entry struct {
	glyph uint16
	index uint16
}

type CoverageFormat1 struct {
	Glyphs         []uint16
	useSortedIndex bool
	sortedIndex    []coverageFormat1Entry
}

func (c *CoverageFormat1) GetIndex(glyphID int) int {
	if glyphID < 0 || glyphID > 0xffff {
		return -1
	}
	target := uint16(glyphID)
	if c.useSortedIndex {
		i := sort.Search(len(c.sortedIndex), func(i int) bool {
			return c.sortedIndex[i].glyph >= target
		})
		if i < len(c.sortedIndex) && c.sortedIndex[i].glyph == target {
			return int(c.sortedIndex[i].index)
		}
		return -1
	}
	i := sort.Search(len(c.Glyphs), func(i int) bool {
		return c.Glyphs[i] >= target
	})
	if i < len(c.Glyphs) && c.Glyphs[i] == target {
		return i
	}
	return -1
}

type coverageFormat2Entry struct {
	start    uint16
	end      uint16
	startCov int
}

type CoverageFormat2 struct {
	Ranges         []RangeRecord
	useSortedIndex bool
	sortedIndex    []coverageFormat2Entry
}

type RangeRecord struct {
	Start              uint16
	End                uint16
	StartCoverageIndex uint16
}

func (c *CoverageFormat2) GetIndex(glyphID int) int {
	if glyphID < 0 || glyphID > 0xffff {
		return -1
	}
	target := uint16(glyphID)
	if c.useSortedIndex {
		i := sort.Search(len(c.sortedIndex), func(i int) bool {
			return c.sortedIndex[i].end >= target
		})
		if i < len(c.sortedIndex) && target >= c.sortedIndex[i].start && target <= c.sortedIndex[i].end {
			return c.sortedIndex[i].startCov + int(target-c.sortedIndex[i].start)
		}
		return -1
	}
	i := sort.Search(len(c.Ranges), func(i int) bool {
		return c.Ranges[i].End >= target
	})
	if i < len(c.Ranges) && target >= c.Ranges[i].Start && target <= c.Ranges[i].End {
		return int(c.Ranges[i].StartCoverageIndex) + int(target-c.Ranges[i].Start)
	}
	return -1
}

type ClassDefTable interface {
	GetClass(glyphID int) int
}

// zeroClassDef represents a NULL (offset 0) ClassDef table where every glyph has class 0.
type zeroClassDef struct{}

func (zeroClassDef) GetClass(int) int {
	return 0
}

type ClassDefFormat1 struct {
	StartGlyph uint16
	Classes    []uint16
}

func (c *ClassDefFormat1) GetClass(glyphID int) int {
	index := glyphID - int(c.StartGlyph)
	if index < 0 || index >= len(c.Classes) {
		return 0
	}
	return int(c.Classes[index])
}

type ClassDefFormat2 struct {
	Ranges         []ClassRangeRecord
	useSortedIndex bool
	sortedIndex    []ClassRangeRecord
}

type ClassRangeRecord struct {
	Start uint16
	End   uint16
	Class uint16
}

func (c *ClassDefFormat2) GetClass(glyphID int) int {
	if glyphID < 0 || glyphID > 0xffff {
		return 0
	}
	target := uint16(glyphID)
	ranges := c.Ranges
	if c.useSortedIndex {
		ranges = c.sortedIndex
	}
	i := sort.Search(len(ranges), func(i int) bool {
		return ranges[i].End >= target
	})
	if i < len(ranges) && target >= ranges[i].Start && target <= ranges[i].End {
		return int(ranges[i].Class)
	}
	return 0
}

type intMinHeap []int

func (h *intMinHeap) push(x int) {
	*h = append(*h, x)
	i := len(*h) - 1
	for i > 0 {
		p := (i - 1) / 2
		if (*h)[p] <= (*h)[i] {
			break
		}
		(*h)[p], (*h)[i] = (*h)[i], (*h)[p]
		i = p
	}
}

func (h *intMinHeap) pop() int {
	s := *h
	n := len(s) - 1
	top := s[0]
	s[0] = s[n]
	s = s[:n]
	i := 0
	for {
		l := 2*i + 1
		if l >= n {
			break
		}
		smallest := l
		if r := l + 1; r < n && s[r] < s[l] {
			smallest = r
		}
		if s[i] <= s[smallest] {
			break
		}
		s[i], s[smallest] = s[smallest], s[i]
		i = smallest
	}
	*h = s
	return top
}

type rangeSweepEvent struct {
	pos   int32
	idx   int32
	isEnd bool
}

func buildCoverageFormat1Index(glyphs []uint16) []coverageFormat1Entry {
	entries := make([]coverageFormat1Entry, len(glyphs))
	for i, g := range glyphs {
		entries[i] = coverageFormat1Entry{glyph: g, index: uint16(i)}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].glyph != entries[j].glyph {
			return entries[i].glyph < entries[j].glyph
		}
		return entries[i].index < entries[j].index
	})
	w := 0
	for _, e := range entries {
		if w == 0 || entries[w-1].glyph != e.glyph {
			entries[w] = e
			w++
		}
	}
	return entries[:w]
}

func buildCoverageFormat2Index(ranges []RangeRecord) []coverageFormat2Entry {
	events := make([]rangeSweepEvent, 0, len(ranges)*2)
	for i, r := range ranges {
		if r.Start > r.End {
			continue
		}
		events = append(events,
			rangeSweepEvent{pos: int32(r.Start), idx: int32(i), isEnd: false},
			rangeSweepEvent{pos: int32(r.End) + 1, idx: int32(i), isEnd: true},
		)
	}
	if len(events) == 0 {
		return nil
	}
	sort.Slice(events, func(i, j int) bool {
		return events[i].pos < events[j].pos
	})

	active := make([]bool, len(ranges))
	var h intMinHeap
	out := make([]coverageFormat2Entry, 0, len(ranges))
	var prevPos int32
	for i := 0; i < len(events); {
		pos := events[i].pos
		for len(h) > 0 && !active[h[0]] {
			h.pop()
		}
		if len(h) > 0 && prevPos < pos {
			bestIdx := h[0]
			r := ranges[bestIdx]
			start := uint16(prevPos)
			end := uint16(pos - 1)
			startCov := int(r.StartCoverageIndex) + (int(start) - int(r.Start))
			if n := len(out); n > 0 && int(out[n-1].end)+1 == int(start) &&
				out[n-1].startCov+(int(start)-int(out[n-1].start)) == startCov {
				out[n-1].end = end
			} else {
				out = append(out, coverageFormat2Entry{
					start:    start,
					end:      end,
					startCov: startCov,
				})
			}
		}
		for i < len(events) && events[i].pos == pos {
			idx := int(events[i].idx)
			if events[i].isEnd {
				active[idx] = false
			} else {
				active[idx] = true
				h.push(idx)
			}
			i++
		}
		prevPos = pos
	}
	return out
}

func buildClassDefFormat2Index(ranges []ClassRangeRecord) []ClassRangeRecord {
	events := make([]rangeSweepEvent, 0, len(ranges)*2)
	for i, r := range ranges {
		if r.Start > r.End {
			continue
		}
		events = append(events,
			rangeSweepEvent{pos: int32(r.Start), idx: int32(i), isEnd: false},
			rangeSweepEvent{pos: int32(r.End) + 1, idx: int32(i), isEnd: true},
		)
	}
	if len(events) == 0 {
		return nil
	}
	sort.Slice(events, func(i, j int) bool {
		return events[i].pos < events[j].pos
	})

	active := make([]bool, len(ranges))
	var h intMinHeap
	out := make([]ClassRangeRecord, 0, len(ranges))
	var prevPos int32
	for i := 0; i < len(events); {
		pos := events[i].pos
		for len(h) > 0 && !active[h[0]] {
			h.pop()
		}
		if len(h) > 0 && prevPos < pos {
			bestIdx := h[0]
			cls := ranges[bestIdx].Class
			if cls != 0 {
				start := uint16(prevPos)
				end := uint16(pos - 1)
				if n := len(out); n > 0 && int(out[n-1].End)+1 == int(start) && out[n-1].Class == cls {
					out[n-1].End = end
				} else {
					out = append(out, ClassRangeRecord{
						Start: start,
						End:   end,
						Class: cls,
					})
				}
			}
		}
		for i < len(events) && events[i].pos == pos {
			idx := int(events[i].idx)
			if events[i].isEnd {
				active[idx] = false
			} else {
				active[idx] = true
				h.push(idx)
			}
			i++
		}
		prevPos = pos
	}
	return out
}

func ParseScriptList(data []byte, offset uint16) (*ScriptList, error) {
	if !hasTableBytes(data, offset, 2) {
		return nil, fmt.Errorf("script list offset out of bounds")
	}
	d := data[offset:]
	count := binary.BigEndian.Uint16(d[0:2])
	if !hasTableBytes(data, offset, 2+int(count)*6) {
		return nil, fmt.Errorf("script list too short")
	}
	scripts := make([]ScriptRecord, int(count))
	for i := 0; i < int(count); i++ {
		scripts[i].Tag = binary.BigEndian.Uint32(d[2+i*6 : 6+i*6])
		scripts[i].Offset = int(offset) + int(binary.BigEndian.Uint16(d[6+i*6:8+i*6]))
	}
	return &ScriptList{Scripts: scripts}, nil
}

func ParseFeatureList(data []byte, offset uint16) (*FeatureList, error) {
	if !hasTableBytes(data, offset, 2) {
		return nil, fmt.Errorf("feature list offset out of bounds")
	}
	d := data[offset:]
	count := binary.BigEndian.Uint16(d[0:2])
	if !hasTableBytes(data, offset, 2+int(count)*6) {
		return nil, fmt.Errorf("feature list too short")
	}
	features := make([]FeatureRecord, int(count))
	for i := 0; i < int(count); i++ {
		features[i].Tag = binary.BigEndian.Uint32(d[2+i*6 : 6+i*6])
		features[i].Offset = int(offset) + int(binary.BigEndian.Uint16(d[6+i*6:8+i*6]))
	}
	return &FeatureList{Features: features}, nil
}

func defaultFeatureIndices(scriptList *ScriptList, featureList *FeatureList, data []byte) []int {
	indices, _ := defaultFeatureIndicesBudgeted(scriptList, featureList, data, nil)
	return indices
}

func defaultFeatureIndicesBudgeted(scriptList *ScriptList, featureList *FeatureList, data []byte, opsLeft *int) ([]int, bool) {
	if featureList == nil || len(featureList.Features) == 0 {
		return nil, true
	}
	indices, ok, complete := scriptList.selectFeatureIndicesBudgeted(data, 0, 0, len(featureList.Features), opsLeft)
	if !complete {
		return nil, false
	}
	if ok {
		return indices, true
	}

	indices = make([]int, 0, min(len(featureList.Features), 64))
	for i := range featureList.Features {
		if !consumeOpPtr(opsLeft) {
			return indices, false
		}
		indices = append(indices, i)
	}
	return indices, true
}

// OpenType standard default-on horizontal GSUB feature tags.
// Excludes vertical ('vert', 'vrt2'), optional alternates ('aalt', 'dlig', 'hist', 'ruby'),
// and width transforms ('fwid', 'hwid', 'pwid') unless explicitly requested.
func isDefaultGSUBFeatureTag(tag uint32) bool {
	switch tag {
	case 0x63636d70, // "ccmp"
		0x6c6f636c, // "locl"
		0x726c6967, // "rlig"
		0x6c696761, // "liga"
		0x636c6967, // "clig"
		0x63616c74, // "calt"
		0x72636c74: // "rclt"
		return true
	default:
		return false
	}
}

// OpenType standard default-on horizontal GPOS feature tags.
// Excludes vertical positioning ('vert', 'vhal', 'vkrn', 'vpal') and
// optional CJK proportional/half-width spacing ('halt', 'palt') unless explicitly requested.
func isDefaultGPOSFeatureTag(tag uint32) bool {
	switch tag {
	case 0x6b65726e, // "kern"
		0x6d61726b, // "mark"
		0x6d6b6d6b, // "mkmk"
		0x63757273, // "curs"
		0x64697374, // "dist"
		0x6162766d, // "abvm"
		0x626c776d: // "blwm"
		return true
	default:
		return false
	}
}

// DetectOpenTypeScriptTag inspects text and returns the 4-byte OpenType script
// tag corresponding to the first non-common, non-inherited Unicode script rune.
// Returns 0 when no explicit script is detected (callers then fall back to DFLT).
func DetectOpenTypeScriptTag(text string) uint32 {
	for _, r := range text {
		switch {
		case unicode.Is(unicode.Latin, r):
			return 0x6c61746e // "latn"
		case unicode.Is(unicode.Cyrillic, r):
			return 0x6379726c // "cyrl"
		case unicode.Is(unicode.Greek, r):
			return 0x6772656b // "grek"
		case unicode.Is(unicode.Arabic, r):
			return 0x61726162 // "arab"
		case unicode.Is(unicode.Hebrew, r):
			return 0x68656272 // "hebr"
		case unicode.Is(unicode.Hangul, r):
			return 0x68616e67 // "hang"
		case unicode.Is(unicode.Hiragana, r), unicode.Is(unicode.Katakana, r):
			return 0x6b616e61 // "kana"
		case unicode.Is(unicode.Han, r):
			return 0x68616e69 // "hani"
		case unicode.Is(unicode.Devanagari, r):
			return 0x64657661 // "deva"
		case unicode.Is(unicode.Bengali, r):
			return 0x62656e67 // "beng"
		case unicode.Is(unicode.Gurmukhi, r):
			return 0x67757275 // "guru"
		case unicode.Is(unicode.Gujarati, r):
			return 0x67756a72 // "gujr"
		case unicode.Is(unicode.Oriya, r):
			return 0x6f727961 // "orya"
		case unicode.Is(unicode.Tamil, r):
			return 0x74616d6c // "taml"
		case unicode.Is(unicode.Telugu, r):
			return 0x74656c75 // "telu"
		case unicode.Is(unicode.Kannada, r):
			return 0x6b6e6461 // "knda"
		case unicode.Is(unicode.Malayalam, r):
			return 0x6d6c796d // "mlym"
		case unicode.Is(unicode.Sinhala, r):
			return 0x73696e68 // "sinh"
		case unicode.Is(unicode.Thai, r):
			return 0x74686169 // "thai"
		case unicode.Is(unicode.Lao, r):
			return 0x6c616f6f // "laoo"
		case unicode.Is(unicode.Tibetan, r):
			return 0x74696274 // "tibt"
		case unicode.Is(unicode.Myanmar, r):
			return 0x6d796d72 // "mymr"
		case unicode.Is(unicode.Georgian, r):
			return 0x67656f72 // "geor"
		case unicode.Is(unicode.Armenian, r):
			return 0x61726d6e // "armn"
		case unicode.Is(unicode.Ethiopic, r):
			return 0x65746869 // "ethi"
		case unicode.Is(unicode.Khmer, r):
			return 0x6b686d72 // "khmr"
		case unicode.Is(unicode.Mongolian, r):
			return 0x6d6f6e67 // "mong"
		}
	}
	return 0
}

func defaultShapingFeatureIndices(scriptList *ScriptList, featureList *FeatureList, data []byte, allowTag func(uint32) bool) []int {
	return defaultShapingFeatureIndicesForScript(scriptList, featureList, data, 0, allowTag)
}

func defaultShapingFeatureIndicesForScript(scriptList *ScriptList, featureList *FeatureList, data []byte, scriptTag uint32, allowTag func(uint32) bool) []int {
	filtered, _ := defaultShapingFeatureIndicesForScriptBudgeted(scriptList, featureList, data, scriptTag, allowTag, nil)
	return filtered
}

func defaultShapingFeatureIndicesForScriptBudgeted(scriptList *ScriptList, featureList *FeatureList, data []byte, scriptTag uint32, allowTag func(uint32) bool, opsLeft *int) ([]int, bool) {
	if featureList == nil || len(featureList.Features) == 0 {
		return nil, true
	}
	req, indices, ok, complete := scriptList.selectFeatureIndicesWithRequiredBudgeted(data, scriptTag, 0, len(featureList.Features), opsLeft)
	if !complete {
		return nil, false
	}
	if ok {
		capHint := min(len(indices)+1, 64)
		filtered := make([]int, 0, capHint)
		seen := make(map[int]bool, capHint)
		if req >= 0 && req < len(featureList.Features) {
			filtered = append(filtered, req)
			seen[req] = true
		}
		for _, idx := range indices {
			if !consumeOpPtr(opsLeft) {
				return filtered, false
			}
			if idx < 0 || idx >= len(featureList.Features) || seen[idx] {
				continue
			}
			if allowTag(featureList.Features[idx].Tag) {
				filtered = append(filtered, idx)
				seen[idx] = true
			}
		}
		return filtered, true
	}

	filtered := make([]int, 0, min(len(featureList.Features), 64))
	for i, feat := range featureList.Features {
		if !consumeOpPtr(opsLeft) {
			return filtered, false
		}
		if allowTag(feat.Tag) {
			filtered = append(filtered, i)
		}
	}
	return filtered, true
}

func (fl *FeatureList) GetFeatureLookups(data []byte, index int) []uint16 {
	if fl == nil || index < 0 || index >= len(fl.Features) {
		return nil
	}
	off := fl.Features[index].Offset
	if !hasBytesAt(data, off, 4) {
		return nil
	}
	d := data[off:]
	// uint16 featureParamsOffset (reserved)
	count := binary.BigEndian.Uint16(d[2:4])
	if !hasBytesAt(data, off, 4+int(count)*2) {
		return nil
	}
	indices := make([]uint16, int(count))
	for i := 0; i < int(count); i++ {
		indices[i] = binary.BigEndian.Uint16(d[4+i*2 : 6+i*2])
	}
	return indices
}

// visitFeatureLookups streams lookup list indices for feature `index` into fn
// without allocating a slice. Returns false if fn stops iteration early.
func (fl *FeatureList) visitFeatureLookups(data []byte, index int, fn func(lookupIdx int) bool) bool {
	if fl == nil || index < 0 || index >= len(fl.Features) {
		return true
	}
	off := fl.Features[index].Offset
	if !hasBytesAt(data, off, 4) {
		return true
	}
	d := data[off:]
	count := int(binary.BigEndian.Uint16(d[2:4]))
	if !hasBytesAt(data, off, 4+count*2) {
		return true
	}
	for i := 0; i < count; i++ {
		if !fn(int(binary.BigEndian.Uint16(d[4+i*2 : 6+i*2]))) {
			return false
		}
	}
	return true
}

func (fl *FeatureList) featureHasLookups(data []byte, index int) bool {
	if fl == nil || index < 0 || index >= len(fl.Features) {
		return false
	}
	off := fl.Features[index].Offset
	if !hasBytesAt(data, off, 4) {
		return false
	}
	count := int(binary.BigEndian.Uint16(data[off+2 : off+4]))
	return count > 0 && hasBytesAt(data, off, 4+count*2)
}

func collectActiveLookupIndices(fl *FeatureList, data []byte, featureIndices []int, numLookups int, opsLeft *int) ([]int, bool) {
	if fl == nil || numLookups <= 0 || len(featureIndices) == 0 {
		return nil, true
	}
	seenLookup := make(map[int]struct{})
	var active []int
	var seenFeatureOff map[int]struct{}
	if len(featureIndices) > 1 {
		seenFeatureOff = make(map[int]struct{})
	}
	complete := true
	for _, fIdx := range featureIndices {
		if len(active) >= numLookups {
			break
		}
		if !consumeOpPtr(opsLeft) {
			complete = false
			break
		}
		if fIdx < 0 || fIdx >= len(fl.Features) {
			continue
		}
		fOff := fl.Features[fIdx].Offset
		if seenFeatureOff != nil {
			if _, seen := seenFeatureOff[fOff]; seen {
				continue
			}
			seenFeatureOff[fOff] = struct{}{}
		}
		budgetOK := true
		fl.visitFeatureLookups(data, fIdx, func(lIdx int) bool {
			if !consumeOpPtr(opsLeft) {
				budgetOK = false
				return false
			}
			if lIdx >= 0 && lIdx < numLookups {
				if _, exists := seenLookup[lIdx]; !exists {
					seenLookup[lIdx] = struct{}{}
					active = append(active, lIdx)
					if len(active) >= numLookups {
						return false
					}
				}
			}
			return true
		})
		if !budgetOK {
			complete = false
			break
		}
	}
	sort.Ints(active)
	return active, complete
}

func ParseLookupList(data []byte, offset uint16) (*LookupList, error) {
	if !hasTableBytes(data, offset, 2) {
		return nil, fmt.Errorf("lookup list offset out of bounds")
	}
	d := data[offset:]
	count := binary.BigEndian.Uint16(d[0:2])
	if !hasTableBytes(data, offset, 2+int(count)*2) {
		return nil, fmt.Errorf("lookup list too short")
	}
	lookups := make([]*LookupTable, int(count))
	lookupCache := make(map[int]*LookupTable)
	remainingSubtables := maxLookupListTotalSubtables
	for i := 0; i < int(count); i++ {
		off := binary.BigEndian.Uint16(d[2+i*2 : 4+i*2])
		lookupOffset, ok := resolveOffset(int(offset), off)
		if !ok {
			return nil, fmt.Errorf("lookup table offset overflow")
		}
		if cached, ok := lookupCache[lookupOffset]; ok {
			lookups[i] = cached
			continue
		}
		lookup, err := parseLookupTableAt(data, lookupOffset, &remainingSubtables)
		if err != nil {
			return nil, err
		}
		lookupCache[lookupOffset] = lookup
		lookups[i] = lookup
	}
	return &LookupList{Lookups: lookups}, nil
}

func ParseLookupTable(data []byte, offset uint16) (*LookupTable, error) {
	return parseLookupTableAt(data, int(offset), nil)
}

func parseLookupTableAt(data []byte, offset int, remainingSubtables *int) (*LookupTable, error) {
	if !hasBytesAt(data, offset, 6) {
		return nil, fmt.Errorf("lookup table too short")
	}
	d := data[offset:]
	lt := &LookupTable{
		Type: binary.BigEndian.Uint16(d[0:2]),
		Flag: binary.BigEndian.Uint16(d[2:4]),
	}
	count := binary.BigEndian.Uint16(d[4:6])
	if !hasBytesAt(data, offset, 6+int(count)*2) {
		return nil, fmt.Errorf("lookup table too short for subtables")
	}
	if remainingSubtables != nil {
		if int(count) > *remainingSubtables {
			return nil, fmt.Errorf("lookup list total subtables exceed limit %d", maxLookupListTotalSubtables)
		}
		*remainingSubtables -= int(count)
	}
	if count > 0 {
		hint := min(int(count), 64)
		lt.SubtableOffsets = make([]uint16, 0, hint)
		lt.subtableOffsets = make([]int, 0, hint)
		var seen map[int]struct{}
		if count > 1 {
			seen = make(map[int]struct{}, hint)
		}
		for i := 0; i < int(count); i++ {
			subtableOffset := binary.BigEndian.Uint16(d[6+i*2 : 8+i*2])
			resolvedOffset, ok := resolveOffset(offset, subtableOffset)
			if !ok {
				return nil, fmt.Errorf("lookup subtable offset overflow")
			}
			if seen != nil {
				if _, dup := seen[resolvedOffset]; dup {
					continue
				}
				seen[resolvedOffset] = struct{}{}
			}
			lt.subtableOffsets = append(lt.subtableOffsets, resolvedOffset)
			if resolvedOffset <= 0xffff {
				lt.SubtableOffsets = append(lt.SubtableOffsets, uint16(resolvedOffset))
			} else {
				lt.SubtableOffsets = append(lt.SubtableOffsets, 0)
			}
		}
	}
	if lt.Flag&lookupFlagUseMarkFilteringSet != 0 {
		markFilteringSetOffset := 6 + int(count)*2
		if !hasBytesAt(data, offset, markFilteringSetOffset+2) {
			return nil, fmt.Errorf("lookup table too short for mark filtering set")
		}
		lt.MarkFilteringSet = binary.BigEndian.Uint16(d[markFilteringSetOffset : markFilteringSetOffset+2])
	}
	return lt, nil
}

func ParseCoverage(data []byte, offset uint16) (CoverageTable, error) {
	return parseCoverage(data, int(offset))
}

func parseCoverage(data []byte, offset int) (CoverageTable, error) {
	return parseCoverageWithBudget(data, offset, nil)
}

func parseCoverageWithBudget(data []byte, offset int, remaining *int) (CoverageTable, error) {
	if !hasBytesAt(data, offset, 2) {
		return nil, fmt.Errorf("coverage table too short")
	}
	d := data[offset:]
	format := binary.BigEndian.Uint16(d[0:2])
	if format == 1 {
		if !hasBytesAt(data, offset, 4) {
			return nil, fmt.Errorf("coverage table too short")
		}
		count := binary.BigEndian.Uint16(d[2:4])
		if !hasBytesAt(data, offset, 4+int(count)*2) {
			return nil, fmt.Errorf("coverage format 1 too short")
		}
		if remaining != nil {
			cost := int(count)
			if cost < 1 {
				cost = 1
			}
			if cost > *remaining {
				return nil, fmt.Errorf("coverage format 1 entries exceed budget")
			}
			*remaining -= cost
		}
		glyphs := make([]uint16, int(count))
		unsorted := false
		for i := 0; i < int(count); i++ {
			g := binary.BigEndian.Uint16(d[4+i*2 : 6+i*2])
			glyphs[i] = g
			if i > 0 && g < glyphs[i-1] {
				unsorted = true
			}
		}
		cov := &CoverageFormat1{Glyphs: glyphs}
		if unsorted {
			cov.useSortedIndex = true
			cov.sortedIndex = buildCoverageFormat1Index(glyphs)
		}
		return cov, nil
	} else if format == 2 {
		if !hasBytesAt(data, offset, 4) {
			return nil, fmt.Errorf("coverage table too short")
		}
		count := binary.BigEndian.Uint16(d[2:4])
		if !hasBytesAt(data, offset, 4+int(count)*6) {
			return nil, fmt.Errorf("coverage format 2 too short")
		}
		if remaining != nil {
			cost := int(count)
			if cost < 1 {
				cost = 1
			}
			if cost > *remaining {
				return nil, fmt.Errorf("coverage format 2 ranges exceed budget")
			}
			*remaining -= cost
		}
		ranges := make([]RangeRecord, int(count))
		unsorted := false
		for i := 0; i < int(count); i++ {
			ranges[i].Start = binary.BigEndian.Uint16(d[4+i*6 : 6+i*6])
			ranges[i].End = binary.BigEndian.Uint16(d[6+i*6 : 8+i*6])
			ranges[i].StartCoverageIndex = binary.BigEndian.Uint16(d[8+i*6 : 10+i*6])
			if ranges[i].Start > ranges[i].End || (i > 0 && ranges[i].Start <= ranges[i-1].End) {
				unsorted = true
			}
		}
		cov := &CoverageFormat2{Ranges: ranges}
		if unsorted {
			cov.useSortedIndex = true
			cov.sortedIndex = buildCoverageFormat2Index(ranges)
		}
		return cov, nil
	}
	return nil, fmt.Errorf("unsupported coverage format: %d", format)
}

func ParseClassDef(data []byte, offset uint16) (ClassDefTable, error) {
	return parseClassDef(data, int(offset))
}

func parseClassDef(data []byte, offset int) (ClassDefTable, error) {
	return parseClassDefWithBudget(data, offset, nil)
}

func parseClassDefWithBudget(data []byte, offset int, remaining *int) (ClassDefTable, error) {
	if !hasBytesAt(data, offset, 2) {
		return nil, fmt.Errorf("class definition table too short")
	}
	d := data[offset:]
	format := binary.BigEndian.Uint16(d[0:2])

	switch format {
	case 1:
		if !hasBytesAt(data, offset, 6) {
			return nil, fmt.Errorf("class definition format 1 too short")
		}
		startGlyph := binary.BigEndian.Uint16(d[2:4])
		glyphCount := binary.BigEndian.Uint16(d[4:6])
		if !hasBytesAt(data, offset, 6+int(glyphCount)*2) {
			return nil, fmt.Errorf("class definition format 1 class array too short")
		}
		if remaining != nil {
			cost := int(glyphCount)
			if cost < 1 {
				cost = 1
			}
			if cost > *remaining {
				return nil, fmt.Errorf("class definition format 1 entries exceed budget")
			}
			*remaining -= cost
		}
		classes := make([]uint16, int(glyphCount))
		for i := 0; i < int(glyphCount); i++ {
			classes[i] = binary.BigEndian.Uint16(d[6+i*2 : 8+i*2])
		}
		return &ClassDefFormat1{StartGlyph: startGlyph, Classes: classes}, nil

	case 2:
		if !hasBytesAt(data, offset, 4) {
			return nil, fmt.Errorf("class definition format 2 too short")
		}
		classRangeCount := binary.BigEndian.Uint16(d[2:4])
		if !hasBytesAt(data, offset, 4+int(classRangeCount)*6) {
			return nil, fmt.Errorf("class definition format 2 ranges too short")
		}
		if remaining != nil {
			cost := int(classRangeCount)
			if cost < 1 {
				cost = 1
			}
			if cost > *remaining {
				return nil, fmt.Errorf("class definition format 2 ranges exceed budget")
			}
			*remaining -= cost
		}
		ranges := make([]ClassRangeRecord, int(classRangeCount))
		unsorted := false
		for i := 0; i < int(classRangeCount); i++ {
			ranges[i].Start = binary.BigEndian.Uint16(d[4+i*6 : 6+i*6])
			ranges[i].End = binary.BigEndian.Uint16(d[6+i*6 : 8+i*6])
			ranges[i].Class = binary.BigEndian.Uint16(d[8+i*6 : 10+i*6])
			if ranges[i].Start > ranges[i].End || (i > 0 && ranges[i].Start <= ranges[i-1].End) {
				unsorted = true
			}
		}
		cd := &ClassDefFormat2{Ranges: ranges}
		if unsorted {
			cd.useSortedIndex = true
			cd.sortedIndex = buildClassDefFormat2Index(ranges)
		}
		return cd, nil
	}

	return nil, fmt.Errorf("unsupported class definition format: %d", format)
}

// GPOS ValueRecord
type ValueRecord struct {
	XPlacement int16
	YPlacement int16
	XAdvance   int16
	YAdvance   int16
	// Ignoring device tables for now
}

func ParseValueRecord(data []byte, format uint16) (ValueRecord, int) {
	var vr ValueRecord
	offset := 0
	if format&0x0001 != 0 {
		if offset+2 > len(data) {
			return vr, ValueRecordSize(format)
		}
		vr.XPlacement = int16(binary.BigEndian.Uint16(data[offset : offset+2]))
		offset += 2
	}
	if format&0x0002 != 0 {
		if offset+2 > len(data) {
			return vr, ValueRecordSize(format)
		}
		vr.YPlacement = int16(binary.BigEndian.Uint16(data[offset : offset+2]))
		offset += 2
	}
	if format&0x0004 != 0 {
		if offset+2 > len(data) {
			return vr, ValueRecordSize(format)
		}
		vr.XAdvance = int16(binary.BigEndian.Uint16(data[offset : offset+2]))
		offset += 2
	}
	if format&0x0008 != 0 {
		if offset+2 > len(data) {
			return vr, ValueRecordSize(format)
		}
		vr.YAdvance = int16(binary.BigEndian.Uint16(data[offset : offset+2]))
		offset += 2
	}
	// Skip device tables bits (0x0010, 0x0020, 0x0040, 0x0080)
	if format&0x0010 != 0 {
		offset += 2
	}
	if format&0x0020 != 0 {
		offset += 2
	}
	if format&0x0040 != 0 {
		offset += 2
	}
	if format&0x0080 != 0 {
		offset += 2
	}
	return vr, offset
}

func ValueRecordSize(format uint16) int {
	size := 0
	for bit := uint16(0x0001); bit <= 0x0080; bit <<= 1 {
		if format&bit != 0 {
			size += 2
		}
	}
	return size
}

// --- Shared OpenType Contextual / Chaining Contextual Subtable Support (GSUB 5/6 & GPOS 7/8) ---

type chainSubstRecord struct {
	index       uint16
	lookupIndex uint16
}

type glyphMatcher interface {
	matchesGlyph(glyphID int) bool
}

type anyGlyphMatcher struct{}

func (anyGlyphMatcher) matchesGlyph(int) bool {
	return true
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
	_, ok := r.matchIndexesBudgeted(nil, nil, glyphs, index, len(glyphs), nil)
	return ok
}

func (r *contextSubstRule) matchIndexes(gdef *GDEF, lookup *LookupTable, glyphs []int, index int, limit int) ([]int, bool) {
	return r.matchIndexesBudgeted(gdef, lookup, glyphs, index, limit, nil)
}

func (r *contextSubstRule) matchIndexesBudgeted(gdef *GDEF, lookup *LookupTable, glyphs []int, index int, limit int, opsLeft *int) ([]int, bool) {
	if limit > len(glyphs) {
		limit = len(glyphs)
	}
	if r == nil || len(r.input) == 0 || index < 0 || index >= limit || len(r.input) > limit-index {
		return nil, false
	}
	// Fast reject on first input glyph before any slice allocation or GDEF lookup.
	first := r.input[0]
	if first == nil || !first.matchesGlyph(glyphs[index]) {
		return nil, false
	}
	if !lookupGlyphApplies(gdef, lookup, glyphs, index) {
		return nil, false
	}
	var stackBuf [8]int
	stackBuf[0] = index
	inputIndexes := stackBuf[:1]
	curr := index
	for i := 1; i < len(r.input); i++ {
		if !consumeOpPtr(opsLeft) {
			return nil, false
		}
		curr = nextLookupGlyphIndexBudgeted(gdef, lookup, glyphs, curr+1, opsLeft)
		if curr < 0 || curr >= limit {
			return nil, false
		}
		matcher := r.input[i]
		if matcher == nil || !matcher.matchesGlyph(glyphs[curr]) {
			return nil, false
		}
		inputIndexes = append(inputIndexes, curr)
	}
	// Backtrack sequence is stored in reverse order: backtrack[0] immediately precedes input[0].
	curr = index
	for _, matcher := range r.backtrack {
		if !consumeOpPtr(opsLeft) {
			return nil, false
		}
		curr = prevLookupGlyphIndexBudgeted(gdef, lookup, glyphs, curr-1, opsLeft)
		if curr < 0 || matcher == nil || !matcher.matchesGlyph(glyphs[curr]) {
			return nil, false
		}
	}
	curr = inputIndexes[len(inputIndexes)-1]
	for _, matcher := range r.lookahead {
		if !consumeOpPtr(opsLeft) {
			return nil, false
		}
		curr = nextLookupGlyphIndexBudgeted(gdef, lookup, glyphs, curr+1, opsLeft)
		if curr < 0 || matcher == nil || !matcher.matchesGlyph(glyphs[curr]) {
			return nil, false
		}
	}
	out := make([]int, len(inputIndexes))
	copy(out, inputIndexes)
	return out, true
}

// parsedContextSubtable represents a single parsed GSUB 5/6 or GPOS 7/8 subtable
// (Format 1, 2, or 3) with fast first-glyph dispatch and shared/memoized rule sets.
type parsedContextSubtable struct {
	valid         bool
	format        uint16
	coverage      CoverageTable
	inputClassDef ClassDefTable
	ruleSets      [][]*contextSubstRule // Format 1 (by coverage index) or Format 2 (by input class)
	format3Rule   contextSubstRule      // Format 3
}

func (s *parsedContextSubtable) matchAt(gdef *GDEF, lookup *LookupTable, glyphs []int, index int, limit int) (*contextSubstRule, []int, bool) {
	return s.matchAtOps(gdef, lookup, glyphs, index, limit, nil)
}

func (s *parsedContextSubtable) matchAtOps(gdef *GDEF, lookup *LookupTable, glyphs []int, index int, limit int, opsLeft *int) (*contextSubstRule, []int, bool) {
	if !s.valid || index < 0 || index >= len(glyphs) {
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
		for _, rule := range rules {
			if !consumeOpPtr(opsLeft) {
				return nil, nil, false
			}
			if inputIndexes, ok := rule.matchIndexesBudgeted(gdef, lookup, glyphs, index, limit, opsLeft); ok {
				return rule, inputIndexes, true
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
		for _, rule := range rules {
			if !consumeOpPtr(opsLeft) {
				return nil, nil, false
			}
			if inputIndexes, ok := rule.matchIndexesBudgeted(gdef, lookup, glyphs, index, limit, opsLeft); ok {
				return rule, inputIndexes, true
			}
		}
		return nil, nil, false
	case 3:
		if !consumeOpPtr(opsLeft) {
			return nil, nil, false
		}
		if inputIndexes, ok := s.format3Rule.matchIndexesBudgeted(gdef, lookup, glyphs, index, limit, opsLeft); ok {
			return &s.format3Rule, inputIndexes, true
		}
		return nil, nil, false
	default:
		return nil, nil, false
	}
}

// LayoutOpBudget returns the operation budget allocated for shaping a text of
// totalLen glyphs across runs.
func LayoutOpBudget(totalLen int) int {
	return layoutOpBudget(totalLen)
}

func parseCoverageAtData(data []byte, base int, rel uint16) (CoverageTable, bool) {
	return parseCoverageAtDataCached(data, base, rel, nil)
}

func parseCoverageAtDataCached(data []byte, base int, rel uint16, meta *layoutMetaCache) (CoverageTable, bool) {
	if rel == 0 {
		return nil, false
	}
	offset, ok := resolveOffset(base, rel)
	if !ok {
		return nil, false
	}
	return meta.getCoverage(data, offset)
}

func parseOptionalClassDefAtData(data []byte, base int, rel uint16) (ClassDefTable, bool) {
	return parseOptionalClassDefAtDataCached(data, base, rel, nil)
}

func parseOptionalClassDefAtDataCached(data []byte, base int, rel uint16, meta *layoutMetaCache) (ClassDefTable, bool) {
	if rel == 0 {
		return zeroClassDef{}, true
	}
	offset, ok := resolveOffset(base, rel)
	if !ok {
		return nil, false
	}
	return meta.getClassDef(data, offset)
}

func readSequenceLookupRecords(data []byte, offset int, count uint16) ([]chainSubstRecord, bool) {
	return readSequenceLookupRecordsBudgeted(data, offset, count, nil)
}

func readSequenceLookupRecordsBudgeted(data []byte, offset int, count uint16, budget *contextElementBudget) ([]chainSubstRecord, bool) {
	if !hasBytesAt(data, offset, int(count)*4) {
		return nil, false
	}
	if !budget.consume(int(count)) {
		return nil, false
	}
	if count == 0 {
		return nil, true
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

func parseContextSubtableData(data []byte, off int) (parsedContextSubtable, bool) {
	return parseContextSubtableDataCached(data, off, nil)
}

func parseContextSubtableDataCached(data []byte, off int, meta *layoutMetaCache) (parsedContextSubtable, bool) {
	if !hasBytesAt(data, off, 2) {
		return parsedContextSubtable{}, false
	}
	budget := newContextElementBudget(meta)
	format := binary.BigEndian.Uint16(data[off : off+2])
	switch format {
	case 1:
		return parseContextFormat1Data(data, off, meta, budget)
	case 2:
		return parseContextFormat2Data(data, off, meta, budget)
	case 3:
		return parseContextFormat3Data(data, off, meta, budget)
	default:
		return parsedContextSubtable{}, false
	}
}

func parseChainingContextSubtableData(data []byte, off int) (parsedContextSubtable, bool) {
	return parseChainingContextSubtableDataCached(data, off, nil)
}

func parseChainingContextSubtableDataCached(data []byte, off int, meta *layoutMetaCache) (parsedContextSubtable, bool) {
	if !hasBytesAt(data, off, 2) {
		return parsedContextSubtable{}, false
	}
	budget := newContextElementBudget(meta)
	format := binary.BigEndian.Uint16(data[off : off+2])
	switch format {
	case 1:
		return parseChainingContextFormat1Data(data, off, meta, budget)
	case 2:
		return parseChainingContextFormat2Data(data, off, meta, budget)
	case 3:
		return parseChainingContextFormat3Data(data, off, meta, budget)
	default:
		return parsedContextSubtable{}, false
	}
}

func parseContextFormat1Data(data []byte, off int, meta *layoutMetaCache, budget *contextElementBudget) (parsedContextSubtable, bool) {
	if !hasBytesAt(data, off, 6) {
		return parsedContextSubtable{}, false
	}
	d := data[off:]
	coverage, ok := parseCoverageAtDataCached(data, off, binary.BigEndian.Uint16(d[2:4]), meta)
	if !ok {
		return parsedContextSubtable{}, false
	}
	subRuleSetCount := binary.BigEndian.Uint16(d[4:6])
	if !hasBytesAt(data, off, 6+int(subRuleSetCount)*2) {
		return parsedContextSubtable{}, false
	}
	if !budget.consume(int(subRuleSetCount)) {
		return parsedContextSubtable{}, false
	}

	ruleSets := make([][]*contextSubstRule, int(subRuleSetCount))
	ruleSetCache := make(map[int][]*contextSubstRule)
	ruleCache := make(map[int]*contextSubstRule)
	totalParsedRules := 0
	hasAny := false

	for setIndex := 0; setIndex < int(subRuleSetCount); setIndex++ {
		setRel := binary.BigEndian.Uint16(d[6+setIndex*2 : 8+setIndex*2])
		if setRel == 0 {
			continue
		}
		setOffset, ok := resolveOffset(off, setRel)
		if !ok || !hasBytesAt(data, setOffset, 2) {
			continue
		}
		if cachedSet, exists := ruleSetCache[setOffset]; exists {
			if len(cachedSet) > 0 {
				ruleSets[setIndex] = cachedSet
				hasAny = true
			}
			continue
		}
		if totalParsedRules >= maxContextRulesPerSubtable || budget.exhausted() {
			break
		}
		subRuleCount := binary.BigEndian.Uint16(data[setOffset : setOffset+2])
		if !hasBytesAt(data, setOffset, 2+int(subRuleCount)*2) {
			ruleSetCache[setOffset] = nil
			continue
		}
		capHint := int(subRuleCount)
		if rem := maxContextRulesPerSubtable - totalParsedRules; capHint > rem {
			capHint = rem
		}
		if rem := budget.remaining(); capHint > rem {
			capHint = rem
		}
		if !budget.consume(1) {
			break
		}
		if capHint > 64 {
			capHint = 64
		}
		rules := make([]*contextSubstRule, 0, capHint)
		seenRule := make(map[int]struct{})
		for i := 0; i < int(subRuleCount) && totalParsedRules < maxContextRulesPerSubtable && !budget.exhausted(); i++ {
			if !budget.consume(1) {
				break
			}
			ruleRel := binary.BigEndian.Uint16(data[setOffset+2+i*2 : setOffset+4+i*2])
			if ruleRel == 0 {
				continue
			}
			ruleOffset, ok := resolveOffset(setOffset, ruleRel)
			if !ok {
				continue
			}
			if _, dup := seenRule[ruleOffset]; dup {
				continue
			}
			seenRule[ruleOffset] = struct{}{}

			rule, cached := ruleCache[ruleOffset]
			if !cached {
				parsed, ok := parseContextSubRuleData(data, ruleOffset, anyGlyphMatcher{}, budget)
				if !ok {
					if budget.exhausted() {
						break
					}
					ruleCache[ruleOffset] = nil
					continue
				}
				rule = &parsed
				ruleCache[ruleOffset] = rule
			}
			if rule == nil {
				continue
			}
			rules = append(rules, rule)
			totalParsedRules++
		}
		ruleSetCache[setOffset] = rules
		if len(rules) > 0 {
			ruleSets[setIndex] = rules
			hasAny = true
		}
	}
	if !hasAny {
		return parsedContextSubtable{}, false
	}
	return parsedContextSubtable{
		valid:    true,
		format:   1,
		coverage: coverage,
		ruleSets: ruleSets,
	}, true
}

func parseContextFormat2Data(data []byte, off int, meta *layoutMetaCache, budget *contextElementBudget) (parsedContextSubtable, bool) {
	if !hasBytesAt(data, off, 8) {
		return parsedContextSubtable{}, false
	}
	d := data[off:]
	coverage, ok := parseCoverageAtDataCached(data, off, binary.BigEndian.Uint16(d[2:4]), meta)
	if !ok {
		return parsedContextSubtable{}, false
	}
	classDef, ok := parseOptionalClassDefAtDataCached(data, off, binary.BigEndian.Uint16(d[4:6]), meta)
	if !ok {
		return parsedContextSubtable{}, false
	}
	subClassSetCount := binary.BigEndian.Uint16(d[6:8])
	if !hasBytesAt(data, off, 8+int(subClassSetCount)*2) {
		return parsedContextSubtable{}, false
	}
	if !budget.consume(int(subClassSetCount)) {
		return parsedContextSubtable{}, false
	}

	ruleSets := make([][]*contextSubstRule, int(subClassSetCount))
	ruleSetCache := make(map[int][]*contextSubstRule)
	ruleCache := make(map[int]*contextSubstRule)
	totalParsedRules := 0
	hasAny := false

	for setIndex := 0; setIndex < int(subClassSetCount); setIndex++ {
		setRel := binary.BigEndian.Uint16(d[8+setIndex*2 : 10+setIndex*2])
		if setRel == 0 {
			continue
		}
		setOffset, ok := resolveOffset(off, setRel)
		if !ok || !hasBytesAt(data, setOffset, 2) {
			continue
		}
		if cachedSet, exists := ruleSetCache[setOffset]; exists {
			if len(cachedSet) > 0 {
				ruleSets[setIndex] = cachedSet
				hasAny = true
			}
			continue
		}
		if totalParsedRules >= maxContextRulesPerSubtable || budget.exhausted() {
			break
		}
		subClassRuleCount := binary.BigEndian.Uint16(data[setOffset : setOffset+2])
		if !hasBytesAt(data, setOffset, 2+int(subClassRuleCount)*2) {
			ruleSetCache[setOffset] = nil
			continue
		}
		capHint := int(subClassRuleCount)
		if rem := maxContextRulesPerSubtable - totalParsedRules; capHint > rem {
			capHint = rem
		}
		if rem := budget.remaining(); capHint > rem {
			capHint = rem
		}
		if !budget.consume(1) {
			break
		}
		if capHint > 64 {
			capHint = 64
		}
		rules := make([]*contextSubstRule, 0, capHint)
		seenRule := make(map[int]struct{})
		for i := 0; i < int(subClassRuleCount) && totalParsedRules < maxContextRulesPerSubtable && !budget.exhausted(); i++ {
			if !budget.consume(1) {
				break
			}
			ruleRel := binary.BigEndian.Uint16(data[setOffset+2+i*2 : setOffset+4+i*2])
			if ruleRel == 0 {
				continue
			}
			ruleOffset, ok := resolveOffset(setOffset, ruleRel)
			if !ok {
				continue
			}
			if _, dup := seenRule[ruleOffset]; dup {
				continue
			}
			seenRule[ruleOffset] = struct{}{}

			rule, cached := ruleCache[ruleOffset]
			if !cached {
				parsed, ok := parseContextSubClassRuleData(data, ruleOffset, classDef, anyGlyphMatcher{}, budget)
				if !ok {
					if budget.exhausted() {
						break
					}
					ruleCache[ruleOffset] = nil
					continue
				}
				rule = &parsed
				ruleCache[ruleOffset] = rule
			}
			if rule == nil {
				continue
			}
			rules = append(rules, rule)
			totalParsedRules++
		}
		ruleSetCache[setOffset] = rules
		if len(rules) > 0 {
			ruleSets[setIndex] = rules
			hasAny = true
		}
	}
	if !hasAny {
		return parsedContextSubtable{}, false
	}
	return parsedContextSubtable{
		valid:         true,
		format:        2,
		coverage:      coverage,
		inputClassDef: classDef,
		ruleSets:      ruleSets,
	}, true
}

func parseContextFormat3Data(data []byte, off int, meta *layoutMetaCache, budget *contextElementBudget) (parsedContextSubtable, bool) {
	if !hasBytesAt(data, off, 6) {
		return parsedContextSubtable{}, false
	}
	d := data[off:]
	glyphCount := binary.BigEndian.Uint16(d[2:4])
	substCount := binary.BigEndian.Uint16(d[4:6])
	if glyphCount == 0 || !hasBytesAt(data, off, 6+int(glyphCount)*2+int(substCount)*4) {
		return parsedContextSubtable{}, false
	}
	if !budget.consume(int(glyphCount)) {
		return parsedContextSubtable{}, false
	}

	covCache := make(map[uint16]CoverageTable)
	input := make([]glyphMatcher, int(glyphCount))
	for i := 0; i < int(glyphCount); i++ {
		rel := binary.BigEndian.Uint16(d[6+i*2 : 8+i*2])
		cov, cached := covCache[rel]
		if !cached {
			var ok bool
			cov, ok = parseCoverageAtDataCached(data, off, rel, meta)
			if !ok {
				return parsedContextSubtable{}, false
			}
			covCache[rel] = cov
		}
		input[i] = coverageGlyphMatcher{coverage: cov}
	}
	records, ok := readSequenceLookupRecordsBudgeted(data, off+6+int(glyphCount)*2, substCount, budget)
	if !ok {
		return parsedContextSubtable{}, false
	}

	return parsedContextSubtable{
		valid:       true,
		format:      3,
		format3Rule: contextSubstRule{input: input, substRecords: records},
	}, true
}

func parseChainingContextFormat1Data(data []byte, off int, meta *layoutMetaCache, budget *contextElementBudget) (parsedContextSubtable, bool) {
	if !hasBytesAt(data, off, 6) {
		return parsedContextSubtable{}, false
	}
	d := data[off:]
	coverage, ok := parseCoverageAtDataCached(data, off, binary.BigEndian.Uint16(d[2:4]), meta)
	if !ok {
		return parsedContextSubtable{}, false
	}
	chainSubRuleSetCount := binary.BigEndian.Uint16(d[4:6])
	if !hasBytesAt(data, off, 6+int(chainSubRuleSetCount)*2) {
		return parsedContextSubtable{}, false
	}
	if !budget.consume(int(chainSubRuleSetCount)) {
		return parsedContextSubtable{}, false
	}

	ruleSets := make([][]*contextSubstRule, int(chainSubRuleSetCount))
	ruleSetCache := make(map[int][]*contextSubstRule)
	ruleCache := make(map[int]*contextSubstRule)
	totalParsedRules := 0
	hasAny := false

	for setIndex := 0; setIndex < int(chainSubRuleSetCount); setIndex++ {
		setRel := binary.BigEndian.Uint16(d[6+setIndex*2 : 8+setIndex*2])
		if setRel == 0 {
			continue
		}
		setOffset, ok := resolveOffset(off, setRel)
		if !ok || !hasBytesAt(data, setOffset, 2) {
			continue
		}
		if cachedSet, exists := ruleSetCache[setOffset]; exists {
			if len(cachedSet) > 0 {
				ruleSets[setIndex] = cachedSet
				hasAny = true
			}
			continue
		}
		if totalParsedRules >= maxContextRulesPerSubtable || budget.exhausted() {
			break
		}
		chainSubRuleCount := binary.BigEndian.Uint16(data[setOffset : setOffset+2])
		if !hasBytesAt(data, setOffset, 2+int(chainSubRuleCount)*2) {
			ruleSetCache[setOffset] = nil
			continue
		}
		capHint := int(chainSubRuleCount)
		if rem := maxContextRulesPerSubtable - totalParsedRules; capHint > rem {
			capHint = rem
		}
		if rem := budget.remaining(); capHint > rem {
			capHint = rem
		}
		if !budget.consume(1) {
			break
		}
		if capHint > 64 {
			capHint = 64
		}
		rules := make([]*contextSubstRule, 0, capHint)
		seenRule := make(map[int]struct{})
		for i := 0; i < int(chainSubRuleCount) && totalParsedRules < maxContextRulesPerSubtable && !budget.exhausted(); i++ {
			if !budget.consume(1) {
				break
			}
			ruleRel := binary.BigEndian.Uint16(data[setOffset+2+i*2 : setOffset+4+i*2])
			if ruleRel == 0 {
				continue
			}
			ruleOffset, ok := resolveOffset(setOffset, ruleRel)
			if !ok {
				continue
			}
			if _, dup := seenRule[ruleOffset]; dup {
				continue
			}
			seenRule[ruleOffset] = struct{}{}

			rule, cached := ruleCache[ruleOffset]
			if !cached {
				parsed, ok := parseChainSubRuleData(data, ruleOffset, anyGlyphMatcher{}, budget)
				if !ok {
					if budget.exhausted() {
						break
					}
					ruleCache[ruleOffset] = nil
					continue
				}
				rule = &parsed
				ruleCache[ruleOffset] = rule
			}
			if rule == nil {
				continue
			}
			rules = append(rules, rule)
			totalParsedRules++
		}
		ruleSetCache[setOffset] = rules
		if len(rules) > 0 {
			ruleSets[setIndex] = rules
			hasAny = true
		}
	}
	if !hasAny {
		return parsedContextSubtable{}, false
	}
	return parsedContextSubtable{
		valid:    true,
		format:   1,
		coverage: coverage,
		ruleSets: ruleSets,
	}, true
}

func parseChainingContextFormat2Data(data []byte, off int, meta *layoutMetaCache, budget *contextElementBudget) (parsedContextSubtable, bool) {
	if !hasBytesAt(data, off, 12) {
		return parsedContextSubtable{}, false
	}
	d := data[off:]
	coverage, ok := parseCoverageAtDataCached(data, off, binary.BigEndian.Uint16(d[2:4]), meta)
	if !ok {
		return parsedContextSubtable{}, false
	}
	backtrackClassDef, ok := parseOptionalClassDefAtDataCached(data, off, binary.BigEndian.Uint16(d[4:6]), meta)
	if !ok {
		return parsedContextSubtable{}, false
	}
	inputClassDef, ok := parseOptionalClassDefAtDataCached(data, off, binary.BigEndian.Uint16(d[6:8]), meta)
	if !ok {
		return parsedContextSubtable{}, false
	}
	lookaheadClassDef, ok := parseOptionalClassDefAtDataCached(data, off, binary.BigEndian.Uint16(d[8:10]), meta)
	if !ok {
		return parsedContextSubtable{}, false
	}
	chainSubClassSetCount := binary.BigEndian.Uint16(d[10:12])
	if !hasBytesAt(data, off, 12+int(chainSubClassSetCount)*2) {
		return parsedContextSubtable{}, false
	}
	if !budget.consume(int(chainSubClassSetCount)) {
		return parsedContextSubtable{}, false
	}

	ruleSets := make([][]*contextSubstRule, int(chainSubClassSetCount))
	ruleSetCache := make(map[int][]*contextSubstRule)
	ruleCache := make(map[int]*contextSubstRule)
	totalParsedRules := 0
	hasAny := false

	for setIndex := 0; setIndex < int(chainSubClassSetCount); setIndex++ {
		setRel := binary.BigEndian.Uint16(d[12+setIndex*2 : 14+setIndex*2])
		if setRel == 0 {
			continue
		}
		setOffset, ok := resolveOffset(off, setRel)
		if !ok || !hasBytesAt(data, setOffset, 2) {
			continue
		}
		if cachedSet, exists := ruleSetCache[setOffset]; exists {
			if len(cachedSet) > 0 {
				ruleSets[setIndex] = cachedSet
				hasAny = true
			}
			continue
		}
		if totalParsedRules >= maxContextRulesPerSubtable || budget.exhausted() {
			break
		}
		chainSubClassRuleCount := binary.BigEndian.Uint16(data[setOffset : setOffset+2])
		if !hasBytesAt(data, setOffset, 2+int(chainSubClassRuleCount)*2) {
			ruleSetCache[setOffset] = nil
			continue
		}
		capHint := int(chainSubClassRuleCount)
		if rem := maxContextRulesPerSubtable - totalParsedRules; capHint > rem {
			capHint = rem
		}
		if rem := budget.remaining(); capHint > rem {
			capHint = rem
		}
		if !budget.consume(1) {
			break
		}
		if capHint > 64 {
			capHint = 64
		}
		rules := make([]*contextSubstRule, 0, capHint)
		seenRule := make(map[int]struct{})
		for i := 0; i < int(chainSubClassRuleCount) && totalParsedRules < maxContextRulesPerSubtable && !budget.exhausted(); i++ {
			if !budget.consume(1) {
				break
			}
			ruleRel := binary.BigEndian.Uint16(data[setOffset+2+i*2 : setOffset+4+i*2])
			if ruleRel == 0 {
				continue
			}
			ruleOffset, ok := resolveOffset(setOffset, ruleRel)
			if !ok {
				continue
			}
			if _, dup := seenRule[ruleOffset]; dup {
				continue
			}
			seenRule[ruleOffset] = struct{}{}

			rule, cached := ruleCache[ruleOffset]
			if !cached {
				parsed, ok := parseChainSubClassRuleData(data, ruleOffset, backtrackClassDef, inputClassDef, lookaheadClassDef, anyGlyphMatcher{}, budget)
				if !ok {
					if budget.exhausted() {
						break
					}
					ruleCache[ruleOffset] = nil
					continue
				}
				rule = &parsed
				ruleCache[ruleOffset] = rule
			}
			if rule == nil {
				continue
			}
			rules = append(rules, rule)
			totalParsedRules++
		}
		ruleSetCache[setOffset] = rules
		if len(rules) > 0 {
			ruleSets[setIndex] = rules
			hasAny = true
		}
	}
	if !hasAny {
		return parsedContextSubtable{}, false
	}
	return parsedContextSubtable{
		valid:         true,
		format:        2,
		coverage:      coverage,
		inputClassDef: inputClassDef,
		ruleSets:      ruleSets,
	}, true
}

func parseChainingContextFormat3Data(data []byte, off int, meta *layoutMetaCache, budget *contextElementBudget) (parsedContextSubtable, bool) {
	if !hasBytesAt(data, off, 4) {
		return parsedContextSubtable{}, false
	}

	covCache := make(map[uint16]CoverageTable)
	curr := 2
	readCoverages := func() ([]glyphMatcher, bool) {
		if !hasBytesAt(data, off+curr, 2) {
			return nil, false
		}
		count := binary.BigEndian.Uint16(data[off+curr : off+curr+2])
		curr += 2
		if !hasBytesAt(data, off+curr, int(count)*2) {
			return nil, false
		}
		if !budget.consume(int(count)) {
			return nil, false
		}

		coverages := make([]glyphMatcher, int(count))
		for i := 0; i < int(count); i++ {
			coverageRel := binary.BigEndian.Uint16(data[off+curr : off+curr+2])
			curr += 2
			cov, cached := covCache[coverageRel]
			if !cached {
				var ok bool
				cov, ok = parseCoverageAtDataCached(data, off, coverageRel, meta)
				if !ok {
					return nil, false
				}
				covCache[coverageRel] = cov
			}
			coverages[i] = coverageGlyphMatcher{coverage: cov}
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

	if !hasBytesAt(data, off+curr, 2) {
		return parsedContextSubtable{}, false
	}
	substCount := binary.BigEndian.Uint16(data[off+curr : off+curr+2])
	curr += 2
	records, ok := readSequenceLookupRecordsBudgeted(data, off+curr, substCount, budget)
	if !ok {
		return parsedContextSubtable{}, false
	}

	return parsedContextSubtable{
		valid:  true,
		format: 3,
		format3Rule: contextSubstRule{
			backtrack:    backtrack,
			input:        input,
			lookahead:    lookahead,
			substRecords: records,
		},
	}, true
}

func parseContextSubRuleData(data []byte, ruleOffset int, first glyphMatcher, budget *contextElementBudget) (contextSubstRule, bool) {
	if !hasBytesAt(data, ruleOffset, 4) {
		return contextSubstRule{}, false
	}
	glyphCount := binary.BigEndian.Uint16(data[ruleOffset : ruleOffset+2])
	substCount := binary.BigEndian.Uint16(data[ruleOffset+2 : ruleOffset+4])
	if glyphCount == 0 {
		return contextSubstRule{}, false
	}
	sequenceCount := int(glyphCount) - 1
	if !hasBytesAt(data, ruleOffset, 4+sequenceCount*2+int(substCount)*4) {
		return contextSubstRule{}, false
	}
	totalElements := int(glyphCount) + int(substCount)
	if !budget.consume(totalElements) {
		return contextSubstRule{}, false
	}

	input := make([]glyphMatcher, int(glyphCount))
	input[0] = first
	for i := 0; i < sequenceCount; i++ {
		input[i+1] = exactGlyphMatcher(binary.BigEndian.Uint16(data[ruleOffset+4+i*2 : ruleOffset+6+i*2]))
	}
	records, ok := readSequenceLookupRecordsBudgeted(data, ruleOffset+4+sequenceCount*2, substCount, nil)
	if !ok {
		return contextSubstRule{}, false
	}
	return contextSubstRule{input: input, substRecords: records}, true
}

func parseContextSubClassRuleData(data []byte, ruleOffset int, classDef ClassDefTable, first glyphMatcher, budget *contextElementBudget) (contextSubstRule, bool) {
	if !hasBytesAt(data, ruleOffset, 4) {
		return contextSubstRule{}, false
	}
	glyphCount := binary.BigEndian.Uint16(data[ruleOffset : ruleOffset+2])
	substCount := binary.BigEndian.Uint16(data[ruleOffset+2 : ruleOffset+4])
	if glyphCount == 0 {
		return contextSubstRule{}, false
	}
	sequenceCount := int(glyphCount) - 1
	if !hasBytesAt(data, ruleOffset, 4+sequenceCount*2+int(substCount)*4) {
		return contextSubstRule{}, false
	}
	totalElements := int(glyphCount) + int(substCount)
	if !budget.consume(totalElements) {
		return contextSubstRule{}, false
	}

	input := make([]glyphMatcher, int(glyphCount))
	input[0] = first
	for i := 0; i < sequenceCount; i++ {
		input[i+1] = classGlyphMatcher{
			classDef: classDef,
			class:    binary.BigEndian.Uint16(data[ruleOffset+4+i*2 : ruleOffset+6+i*2]),
		}
	}
	records, ok := readSequenceLookupRecordsBudgeted(data, ruleOffset+4+sequenceCount*2, substCount, nil)
	if !ok {
		return contextSubstRule{}, false
	}
	return contextSubstRule{input: input, substRecords: records}, true
}

func parseChainSubRuleData(data []byte, ruleOffset int, first glyphMatcher, budget *contextElementBudget) (contextSubstRule, bool) {
	// Pre-validate all counts and total element budget BEFORE allocating any slice.
	curr := ruleOffset
	if !hasBytesAt(data, curr, 2) {
		return contextSubstRule{}, false
	}
	backCount := int(binary.BigEndian.Uint16(data[curr : curr+2]))
	curr += 2
	backStart := curr
	if !hasBytesAt(data, curr, backCount*2) {
		return contextSubstRule{}, false
	}
	curr += backCount * 2

	if !hasBytesAt(data, curr, 2) {
		return contextSubstRule{}, false
	}
	inputCount := int(binary.BigEndian.Uint16(data[curr : curr+2]))
	curr += 2
	if inputCount == 0 {
		return contextSubstRule{}, false
	}
	inputStart := curr
	if !hasBytesAt(data, curr, (inputCount-1)*2) {
		return contextSubstRule{}, false
	}
	curr += (inputCount - 1) * 2

	if !hasBytesAt(data, curr, 2) {
		return contextSubstRule{}, false
	}
	lookCount := int(binary.BigEndian.Uint16(data[curr : curr+2]))
	curr += 2
	lookStart := curr
	if !hasBytesAt(data, curr, lookCount*2) {
		return contextSubstRule{}, false
	}
	curr += lookCount * 2

	if !hasBytesAt(data, curr, 2) {
		return contextSubstRule{}, false
	}
	substCount := binary.BigEndian.Uint16(data[curr : curr+2])
	curr += 2
	if !hasBytesAt(data, curr, int(substCount)*4) {
		return contextSubstRule{}, false
	}

	totalElements := backCount + inputCount + lookCount + int(substCount)
	if !budget.consume(totalElements) {
		return contextSubstRule{}, false
	}

	var backtrack []glyphMatcher
	if backCount > 0 {
		backtrack = make([]glyphMatcher, backCount)
		for i := 0; i < backCount; i++ {
			backtrack[i] = exactGlyphMatcher(binary.BigEndian.Uint16(data[backStart+i*2 : backStart+i*2+2]))
		}
	}
	input := make([]glyphMatcher, inputCount)
	input[0] = first
	for i := 0; i < inputCount-1; i++ {
		input[i+1] = exactGlyphMatcher(binary.BigEndian.Uint16(data[inputStart+i*2 : inputStart+i*2+2]))
	}
	var lookahead []glyphMatcher
	if lookCount > 0 {
		lookahead = make([]glyphMatcher, lookCount)
		for i := 0; i < lookCount; i++ {
			lookahead[i] = exactGlyphMatcher(binary.BigEndian.Uint16(data[lookStart+i*2 : lookStart+i*2+2]))
		}
	}
	records, ok := readSequenceLookupRecordsBudgeted(data, curr, substCount, nil)
	if !ok {
		return contextSubstRule{}, false
	}
	return contextSubstRule{backtrack: backtrack, input: input, lookahead: lookahead, substRecords: records}, true
}

func parseChainSubClassRuleData(data []byte, ruleOffset int, backtrackClassDef, inputClassDef, lookaheadClassDef ClassDefTable, first glyphMatcher, budget *contextElementBudget) (contextSubstRule, bool) {
	// Pre-validate all counts and total element budget BEFORE allocating any slice.
	curr := ruleOffset
	if !hasBytesAt(data, curr, 2) {
		return contextSubstRule{}, false
	}
	backCount := int(binary.BigEndian.Uint16(data[curr : curr+2]))
	curr += 2
	backStart := curr
	if !hasBytesAt(data, curr, backCount*2) {
		return contextSubstRule{}, false
	}
	curr += backCount * 2

	if !hasBytesAt(data, curr, 2) {
		return contextSubstRule{}, false
	}
	inputCount := int(binary.BigEndian.Uint16(data[curr : curr+2]))
	curr += 2
	if inputCount == 0 {
		return contextSubstRule{}, false
	}
	inputStart := curr
	if !hasBytesAt(data, curr, (inputCount-1)*2) {
		return contextSubstRule{}, false
	}
	curr += (inputCount - 1) * 2

	if !hasBytesAt(data, curr, 2) {
		return contextSubstRule{}, false
	}
	lookCount := int(binary.BigEndian.Uint16(data[curr : curr+2]))
	curr += 2
	lookStart := curr
	if !hasBytesAt(data, curr, lookCount*2) {
		return contextSubstRule{}, false
	}
	curr += lookCount * 2

	if !hasBytesAt(data, curr, 2) {
		return contextSubstRule{}, false
	}
	substCount := binary.BigEndian.Uint16(data[curr : curr+2])
	curr += 2
	if !hasBytesAt(data, curr, int(substCount)*4) {
		return contextSubstRule{}, false
	}

	totalElements := backCount + inputCount + lookCount + int(substCount)
	if !budget.consume(totalElements) {
		return contextSubstRule{}, false
	}

	var backtrack []glyphMatcher
	if backCount > 0 {
		backtrack = make([]glyphMatcher, backCount)
		for i := 0; i < backCount; i++ {
			backtrack[i] = classGlyphMatcher{
				classDef: backtrackClassDef,
				class:    binary.BigEndian.Uint16(data[backStart+i*2 : backStart+i*2+2]),
			}
		}
	}
	input := make([]glyphMatcher, inputCount)
	input[0] = first
	for i := 0; i < inputCount-1; i++ {
		input[i+1] = classGlyphMatcher{
			classDef: inputClassDef,
			class:    binary.BigEndian.Uint16(data[inputStart+i*2 : inputStart+i*2+2]),
		}
	}
	var lookahead []glyphMatcher
	if lookCount > 0 {
		lookahead = make([]glyphMatcher, lookCount)
		for i := 0; i < lookCount; i++ {
			lookahead[i] = classGlyphMatcher{
				classDef: lookaheadClassDef,
				class:    binary.BigEndian.Uint16(data[lookStart+i*2 : lookStart+i*2+2]),
			}
		}
	}
	records, ok := readSequenceLookupRecordsBudgeted(data, curr, substCount, nil)
	if !ok {
		return contextSubstRule{}, false
	}
	return contextSubstRule{backtrack: backtrack, input: input, lookahead: lookahead, substRecords: records}, true
}
