package layout

import (
	"encoding/binary"
	"fmt"
	"sort"
	"unicode"
)

const (
	maxLayoutNestingDepth      = 32
	maxContextRulesPerSubtable = 65536
	minLayoutOpBudget          = 65536
	maxLayoutOpBudget          = 4 << 20
	layoutOpBudgetPerGlyph     = 1024
)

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
	req, indices, ok := sl.selectFeatureIndicesWithRequired(data, scriptTag, languageTag, featureCount)
	if !ok {
		return nil, false
	}
	if req < 0 {
		return indices, true
	}
	combined := make([]int, 0, len(indices)+1)
	combined = append(combined, req)
	for _, idx := range indices {
		if idx != req {
			combined = append(combined, idx)
		}
	}
	return combined, true
}

func (sl *ScriptList) selectFeatureIndicesWithRequired(data []byte, scriptTag, languageTag uint32, featureCount int) (int, []int, bool) {
	if sl == nil || len(sl.Scripts) == 0 || featureCount <= 0 {
		return -1, nil, false
	}

	script, ok := sl.selectScript(scriptTag)
	if !ok {
		return -1, nil, false
	}

	langSysOffset, ok := selectLangSysOffset(data, script.Offset, languageTag)
	if !ok {
		return -1, nil, false
	}

	return parseLangSysFeatureIndicesWithRequired(data, langSysOffset, featureCount)
}

func (sl *ScriptList) selectScript(scriptTag uint32) (ScriptRecord, bool) {
	if scriptTag != 0 {
		for _, script := range sl.Scripts {
			if script.Tag == scriptTag {
				return script, true
			}
		}
	}

	for _, fallbackTag := range []uint32{tagDefaultScriptUpper, tagDefaultScriptLower} {
		for _, script := range sl.Scripts {
			if script.Tag == fallbackTag {
				return script, true
			}
		}
	}

	if scriptTag == 0 {
		return sl.Scripts[0], true
	}
	return ScriptRecord{}, false
}

func selectLangSysOffset(data []byte, scriptOffset int, languageTag uint32) (int, bool) {
	if !hasBytesAt(data, scriptOffset, 4) {
		return 0, false
	}
	d := data[scriptOffset:]
	defaultLangSysOffset := binary.BigEndian.Uint16(d[0:2])
	langSysCount := binary.BigEndian.Uint16(d[2:4])
	if !hasBytesAt(data, scriptOffset, 4+int(langSysCount)*6) {
		return 0, false
	}

	var firstLangSysRel uint16
	for i := 0; i < int(langSysCount); i++ {
		rec := 4 + i*6
		tag := binary.BigEndian.Uint32(d[rec : rec+4])
		rel := binary.BigEndian.Uint16(d[rec+4 : rec+6])
		if i == 0 {
			firstLangSysRel = rel
		}
		if languageTag != 0 && tag == languageTag {
			return resolveLangSysOffset(scriptOffset, rel)
		}
	}

	if defaultLangSysOffset != 0 {
		return resolveLangSysOffset(scriptOffset, defaultLangSysOffset)
	}
	if languageTag == 0 && langSysCount > 0 {
		return resolveLangSysOffset(scriptOffset, firstLangSysRel)
	}
	return 0, false
}

func resolveLangSysOffset(scriptOffset int, rel uint16) (int, bool) {
	return resolveOffset(scriptOffset, rel)
}

func parseLangSysFeatureIndicesWithRequired(data []byte, langSysOffset int, featureCount int) (int, []int, bool) {
	if !hasBytesAt(data, langSysOffset, 6) {
		return -1, nil, false
	}
	d := data[langSysOffset:]
	requiredFeatureIndex := binary.BigEndian.Uint16(d[2:4])
	featureIndexCount := binary.BigEndian.Uint16(d[4:6])
	if !hasBytesAt(data, langSysOffset, 6+int(featureIndexCount)*2) {
		return -1, nil, false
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
		idx := int(binary.BigEndian.Uint16(d[6+i*2 : 8+i*2]))
		if idx >= 0 && idx < featureCount && !seen[idx] {
			indices = append(indices, idx)
			seen[idx] = true
		}
	}

	return req, indices, true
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

type CoverageFormat1 struct {
	Glyphs   []uint16
	unsorted bool
}

func (c *CoverageFormat1) GetIndex(glyphID int) int {
	if glyphID < 0 || glyphID > 0xffff {
		return -1
	}
	if c.unsorted {
		for i, g := range c.Glyphs {
			if int(g) == glyphID {
				return i
			}
		}
		return -1
	}
	target := uint16(glyphID)
	i := sort.Search(len(c.Glyphs), func(i int) bool {
		return c.Glyphs[i] >= target
	})
	if i < len(c.Glyphs) && c.Glyphs[i] == target {
		return i
	}
	return -1
}

type CoverageFormat2 struct {
	Ranges   []RangeRecord
	unsorted bool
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
	if c.unsorted {
		for _, r := range c.Ranges {
			if glyphID >= int(r.Start) && glyphID <= int(r.End) {
				return int(r.StartCoverageIndex) + (glyphID - int(r.Start))
			}
		}
		return -1
	}
	target := uint16(glyphID)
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
	Ranges   []ClassRangeRecord
	unsorted bool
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
	if c.unsorted {
		for _, r := range c.Ranges {
			if glyphID >= int(r.Start) && glyphID <= int(r.End) {
				return int(r.Class)
			}
		}
		return 0
	}
	target := uint16(glyphID)
	i := sort.Search(len(c.Ranges), func(i int) bool {
		return c.Ranges[i].End >= target
	})
	if i < len(c.Ranges) && target >= c.Ranges[i].Start && target <= c.Ranges[i].End {
		return int(c.Ranges[i].Class)
	}
	return 0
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
	if featureList == nil || len(featureList.Features) == 0 {
		return nil
	}
	if indices, ok := scriptList.selectFeatureIndices(data, 0, 0, len(featureList.Features)); ok {
		return indices
	}

	indices := make([]int, len(featureList.Features))
	for i := range indices {
		indices[i] = i
	}
	return indices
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
	if featureList == nil || len(featureList.Features) == 0 {
		return nil
	}
	if req, indices, ok := scriptList.selectFeatureIndicesWithRequired(data, scriptTag, 0, len(featureList.Features)); ok {
		filtered := make([]int, 0, len(indices)+1)
		seen := make(map[int]bool, len(indices)+1)
		if req >= 0 && req < len(featureList.Features) {
			filtered = append(filtered, req)
			seen[req] = true
		}
		for _, idx := range indices {
			if idx < 0 || idx >= len(featureList.Features) || seen[idx] {
				continue
			}
			if allowTag(featureList.Features[idx].Tag) {
				filtered = append(filtered, idx)
				seen[idx] = true
			}
		}
		return filtered
	}

	filtered := make([]int, 0, len(featureList.Features))
	for i, feat := range featureList.Features {
		if allowTag(feat.Tag) {
			filtered = append(filtered, i)
		}
	}
	return filtered
}

func (fl *FeatureList) GetFeatureLookups(data []byte, index int) []uint16 {
	if index < 0 || index >= len(fl.Features) {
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

func ParseLookupList(data []byte, offset uint16) (*LookupList, error) {
	if !hasTableBytes(data, offset, 2) {
		return nil, fmt.Errorf("lookup list offset out of bounds")
	}
	d := data[offset:]
	count := binary.BigEndian.Uint16(d[0:2])
	if !hasTableBytes(data, offset, 2+int(count)*2) {
		return nil, fmt.Errorf("lookup list too short")
	}
	const maxLookupListTotalSubtables = 1 << 18
	lookups := make([]*LookupTable, int(count))
	lookupCache := make(map[int]*LookupTable)
	totalSubtables := 0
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
		lookup, err := parseLookupTableAt(data, lookupOffset)
		if err != nil {
			return nil, err
		}
		totalSubtables += len(lookup.subtableOffsets)
		if totalSubtables > maxLookupListTotalSubtables {
			return nil, fmt.Errorf("lookup list total subtables exceed limit %d", maxLookupListTotalSubtables)
		}
		lookupCache[lookupOffset] = lookup
		lookups[i] = lookup
	}
	return &LookupList{Lookups: lookups}, nil
}

func ParseLookupTable(data []byte, offset uint16) (*LookupTable, error) {
	return parseLookupTableAt(data, int(offset))
}

func parseLookupTableAt(data []byte, offset int) (*LookupTable, error) {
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
	if count > 0 {
		lt.SubtableOffsets = make([]uint16, 0, int(count))
		lt.subtableOffsets = make([]int, 0, int(count))
		var seen map[int]struct{}
		if count > 1 {
			seen = make(map[int]struct{}, int(count))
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
		glyphs := make([]uint16, int(count))
		unsorted := false
		for i := 0; i < int(count); i++ {
			g := binary.BigEndian.Uint16(d[4+i*2 : 6+i*2])
			glyphs[i] = g
			if i > 0 && g < glyphs[i-1] {
				unsorted = true
			}
		}
		return &CoverageFormat1{Glyphs: glyphs, unsorted: unsorted}, nil
	} else if format == 2 {
		if !hasBytesAt(data, offset, 4) {
			return nil, fmt.Errorf("coverage table too short")
		}
		count := binary.BigEndian.Uint16(d[2:4])
		if !hasBytesAt(data, offset, 4+int(count)*6) {
			return nil, fmt.Errorf("coverage format 2 too short")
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
		return &CoverageFormat2{Ranges: ranges, unsorted: unsorted}, nil
	}
	return nil, fmt.Errorf("unsupported coverage format: %d", format)
}

func ParseClassDef(data []byte, offset uint16) (ClassDefTable, error) {
	return parseClassDef(data, int(offset))
}

func parseClassDef(data []byte, offset int) (ClassDefTable, error) {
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
		return &ClassDefFormat2{Ranges: ranges, unsorted: unsorted}, nil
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
	// Fast reject on first input glyph before any slice allocation or GDEF lookup.
	first := r.input[0]
	if first == nil || !first.matchesGlyph(glyphs[index]) {
		return nil, false
	}
	if !lookupGlyphApplies(gdef, lookup, glyphs, index) {
		return nil, false
	}
	var stackBuf [8]int
	var inputIndexes []int
	if len(r.input) <= len(stackBuf) {
		inputIndexes = stackBuf[:len(r.input)]
	} else {
		inputIndexes = make([]int, len(r.input))
	}
	inputIndexes[0] = index
	curr := index
	for i := 1; i < len(r.input); i++ {
		curr = nextLookupGlyphIndex(gdef, lookup, glyphs, curr+1)
		if curr < 0 || curr >= limit {
			return nil, false
		}
		matcher := r.input[i]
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
	return s.matchAtBudgeted(gdef, lookup, glyphs, index, limit, nil)
}

func (s *parsedContextSubtable) matchAtBudgeted(gdef *GDEF, lookup *LookupTable, glyphs []int, index int, limit int, consumeOp func() bool) (*contextSubstRule, []int, bool) {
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
			if consumeOp != nil && !consumeOp() {
				return nil, nil, false
			}
			if inputIndexes, ok := rule.matchIndexes(gdef, lookup, glyphs, index, limit); ok {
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
			if consumeOp != nil && !consumeOp() {
				return nil, nil, false
			}
			if inputIndexes, ok := rule.matchIndexes(gdef, lookup, glyphs, index, limit); ok {
				return rule, inputIndexes, true
			}
		}
		return nil, nil, false
	case 3:
		if consumeOp != nil && !consumeOp() {
			return nil, nil, false
		}
		if inputIndexes, ok := s.format3Rule.matchIndexes(gdef, lookup, glyphs, index, limit); ok {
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
	if rel == 0 {
		return nil, false
	}
	offset, ok := resolveOffset(base, rel)
	if !ok {
		return nil, false
	}
	coverage, err := parseCoverage(data, offset)
	return coverage, err == nil
}

func parseOptionalClassDefAtData(data []byte, base int, rel uint16) (ClassDefTable, bool) {
	if rel == 0 {
		return zeroClassDef{}, true
	}
	offset, ok := resolveOffset(base, rel)
	if !ok {
		return nil, false
	}
	classDef, err := parseClassDef(data, offset)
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

func parseContextSubtableData(data []byte, off int) (parsedContextSubtable, bool) {
	if !hasBytesAt(data, off, 2) {
		return parsedContextSubtable{}, false
	}
	format := binary.BigEndian.Uint16(data[off : off+2])
	switch format {
	case 1:
		return parseContextFormat1Data(data, off)
	case 2:
		return parseContextFormat2Data(data, off)
	case 3:
		return parseContextFormat3Data(data, off)
	default:
		return parsedContextSubtable{}, false
	}
}

func parseChainingContextSubtableData(data []byte, off int) (parsedContextSubtable, bool) {
	if !hasBytesAt(data, off, 2) {
		return parsedContextSubtable{}, false
	}
	format := binary.BigEndian.Uint16(data[off : off+2])
	switch format {
	case 1:
		return parseChainingContextFormat1Data(data, off)
	case 2:
		return parseChainingContextFormat2Data(data, off)
	case 3:
		return parseChainingContextFormat3Data(data, off)
	default:
		return parsedContextSubtable{}, false
	}
}

func parseContextFormat1Data(data []byte, off int) (parsedContextSubtable, bool) {
	if !hasBytesAt(data, off, 6) {
		return parsedContextSubtable{}, false
	}
	d := data[off:]
	coverage, ok := parseCoverageAtData(data, off, binary.BigEndian.Uint16(d[2:4]))
	if !ok {
		return parsedContextSubtable{}, false
	}
	subRuleSetCount := binary.BigEndian.Uint16(d[4:6])
	if !hasBytesAt(data, off, 6+int(subRuleSetCount)*2) {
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
		if totalParsedRules >= maxContextRulesPerSubtable {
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
		rules := make([]*contextSubstRule, 0, capHint)
		seenRule := make(map[int]struct{})
		for i := 0; i < int(subRuleCount) && totalParsedRules < maxContextRulesPerSubtable; i++ {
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
				parsed, ok := parseContextSubRuleData(data, ruleOffset, anyGlyphMatcher{})
				if !ok {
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

func parseContextFormat2Data(data []byte, off int) (parsedContextSubtable, bool) {
	if !hasBytesAt(data, off, 8) {
		return parsedContextSubtable{}, false
	}
	d := data[off:]
	coverage, ok := parseCoverageAtData(data, off, binary.BigEndian.Uint16(d[2:4]))
	if !ok {
		return parsedContextSubtable{}, false
	}
	classDef, ok := parseOptionalClassDefAtData(data, off, binary.BigEndian.Uint16(d[4:6]))
	if !ok {
		return parsedContextSubtable{}, false
	}
	subClassSetCount := binary.BigEndian.Uint16(d[6:8])
	if !hasBytesAt(data, off, 8+int(subClassSetCount)*2) {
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
		if totalParsedRules >= maxContextRulesPerSubtable {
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
		rules := make([]*contextSubstRule, 0, capHint)
		seenRule := make(map[int]struct{})
		for i := 0; i < int(subClassRuleCount) && totalParsedRules < maxContextRulesPerSubtable; i++ {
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
				parsed, ok := parseContextSubClassRuleData(data, ruleOffset, classDef, anyGlyphMatcher{})
				if !ok {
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

func parseContextFormat3Data(data []byte, off int) (parsedContextSubtable, bool) {
	if !hasBytesAt(data, off, 6) {
		return parsedContextSubtable{}, false
	}
	d := data[off:]
	glyphCount := binary.BigEndian.Uint16(d[2:4])
	substCount := binary.BigEndian.Uint16(d[4:6])
	if glyphCount == 0 || !hasBytesAt(data, off, 6+int(glyphCount)*2+int(substCount)*4) {
		return parsedContextSubtable{}, false
	}

	covCache := make(map[uint16]CoverageTable)
	input := make([]glyphMatcher, int(glyphCount))
	for i := 0; i < int(glyphCount); i++ {
		rel := binary.BigEndian.Uint16(d[6+i*2 : 8+i*2])
		cov, cached := covCache[rel]
		if !cached {
			var ok bool
			cov, ok = parseCoverageAtData(data, off, rel)
			if !ok {
				return parsedContextSubtable{}, false
			}
			covCache[rel] = cov
		}
		input[i] = coverageGlyphMatcher{coverage: cov}
	}
	records, ok := readSequenceLookupRecords(data, off+6+int(glyphCount)*2, substCount)
	if !ok {
		return parsedContextSubtable{}, false
	}

	return parsedContextSubtable{
		valid:       true,
		format:      3,
		format3Rule: contextSubstRule{input: input, substRecords: records},
	}, true
}

func parseChainingContextFormat1Data(data []byte, off int) (parsedContextSubtable, bool) {
	if !hasBytesAt(data, off, 6) {
		return parsedContextSubtable{}, false
	}
	d := data[off:]
	coverage, ok := parseCoverageAtData(data, off, binary.BigEndian.Uint16(d[2:4]))
	if !ok {
		return parsedContextSubtable{}, false
	}
	chainSubRuleSetCount := binary.BigEndian.Uint16(d[4:6])
	if !hasBytesAt(data, off, 6+int(chainSubRuleSetCount)*2) {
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
		if totalParsedRules >= maxContextRulesPerSubtable {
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
		rules := make([]*contextSubstRule, 0, capHint)
		seenRule := make(map[int]struct{})
		for i := 0; i < int(chainSubRuleCount) && totalParsedRules < maxContextRulesPerSubtable; i++ {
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
				parsed, ok := parseChainSubRuleData(data, ruleOffset, anyGlyphMatcher{})
				if !ok {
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

func parseChainingContextFormat2Data(data []byte, off int) (parsedContextSubtable, bool) {
	if !hasBytesAt(data, off, 12) {
		return parsedContextSubtable{}, false
	}
	d := data[off:]
	coverage, ok := parseCoverageAtData(data, off, binary.BigEndian.Uint16(d[2:4]))
	if !ok {
		return parsedContextSubtable{}, false
	}
	backtrackClassDef, ok := parseOptionalClassDefAtData(data, off, binary.BigEndian.Uint16(d[4:6]))
	if !ok {
		return parsedContextSubtable{}, false
	}
	inputClassDef, ok := parseOptionalClassDefAtData(data, off, binary.BigEndian.Uint16(d[6:8]))
	if !ok {
		return parsedContextSubtable{}, false
	}
	lookaheadClassDef, ok := parseOptionalClassDefAtData(data, off, binary.BigEndian.Uint16(d[8:10]))
	if !ok {
		return parsedContextSubtable{}, false
	}
	chainSubClassSetCount := binary.BigEndian.Uint16(d[10:12])
	if !hasBytesAt(data, off, 12+int(chainSubClassSetCount)*2) {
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
		if totalParsedRules >= maxContextRulesPerSubtable {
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
		rules := make([]*contextSubstRule, 0, capHint)
		seenRule := make(map[int]struct{})
		for i := 0; i < int(chainSubClassRuleCount) && totalParsedRules < maxContextRulesPerSubtable; i++ {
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
				parsed, ok := parseChainSubClassRuleData(data, ruleOffset, backtrackClassDef, inputClassDef, lookaheadClassDef, anyGlyphMatcher{})
				if !ok {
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

func parseChainingContextFormat3Data(data []byte, off int) (parsedContextSubtable, bool) {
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

		coverages := make([]glyphMatcher, int(count))
		for i := 0; i < int(count); i++ {
			coverageRel := binary.BigEndian.Uint16(data[off+curr : off+curr+2])
			curr += 2
			cov, cached := covCache[coverageRel]
			if !cached {
				var ok bool
				cov, ok = parseCoverageAtData(data, off, coverageRel)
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
	records, ok := readSequenceLookupRecords(data, off+curr, substCount)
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

func parseContextSubRuleData(data []byte, ruleOffset int, first glyphMatcher) (contextSubstRule, bool) {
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

	input := make([]glyphMatcher, int(glyphCount))
	input[0] = first
	for i := 0; i < sequenceCount; i++ {
		input[i+1] = exactGlyphMatcher(binary.BigEndian.Uint16(data[ruleOffset+4+i*2 : ruleOffset+6+i*2]))
	}
	records, ok := readSequenceLookupRecords(data, ruleOffset+4+sequenceCount*2, substCount)
	if !ok {
		return contextSubstRule{}, false
	}
	return contextSubstRule{input: input, substRecords: records}, true
}

func parseContextSubClassRuleData(data []byte, ruleOffset int, classDef ClassDefTable, first glyphMatcher) (contextSubstRule, bool) {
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

	input := make([]glyphMatcher, int(glyphCount))
	input[0] = first
	for i := 0; i < sequenceCount; i++ {
		input[i+1] = classGlyphMatcher{
			classDef: classDef,
			class:    binary.BigEndian.Uint16(data[ruleOffset+4+i*2 : ruleOffset+6+i*2]),
		}
	}
	records, ok := readSequenceLookupRecords(data, ruleOffset+4+sequenceCount*2, substCount)
	if !ok {
		return contextSubstRule{}, false
	}
	return contextSubstRule{input: input, substRecords: records}, true
}

func parseChainSubRuleData(data []byte, ruleOffset int, first glyphMatcher) (contextSubstRule, bool) {
	curr := ruleOffset
	backtrack, ok := readExactGlyphMatchersData(data, &curr)
	if !ok {
		return contextSubstRule{}, false
	}
	input, ok := readChainInputExactGlyphMatchersData(data, &curr, first)
	if !ok {
		return contextSubstRule{}, false
	}
	lookahead, ok := readExactGlyphMatchersData(data, &curr)
	if !ok {
		return contextSubstRule{}, false
	}
	if !hasBytesAt(data, curr, 2) {
		return contextSubstRule{}, false
	}
	substCount := binary.BigEndian.Uint16(data[curr : curr+2])
	curr += 2
	records, ok := readSequenceLookupRecords(data, curr, substCount)
	if !ok {
		return contextSubstRule{}, false
	}
	return contextSubstRule{backtrack: backtrack, input: input, lookahead: lookahead, substRecords: records}, true
}

func parseChainSubClassRuleData(data []byte, ruleOffset int, backtrackClassDef, inputClassDef, lookaheadClassDef ClassDefTable, first glyphMatcher) (contextSubstRule, bool) {
	curr := ruleOffset
	backtrack, ok := readClassGlyphMatchersData(data, &curr, backtrackClassDef)
	if !ok {
		return contextSubstRule{}, false
	}
	input, ok := readChainInputClassGlyphMatchersData(data, &curr, inputClassDef, first)
	if !ok {
		return contextSubstRule{}, false
	}
	lookahead, ok := readClassGlyphMatchersData(data, &curr, lookaheadClassDef)
	if !ok {
		return contextSubstRule{}, false
	}
	if !hasBytesAt(data, curr, 2) {
		return contextSubstRule{}, false
	}
	substCount := binary.BigEndian.Uint16(data[curr : curr+2])
	curr += 2
	records, ok := readSequenceLookupRecords(data, curr, substCount)
	if !ok {
		return contextSubstRule{}, false
	}
	return contextSubstRule{backtrack: backtrack, input: input, lookahead: lookahead, substRecords: records}, true
}

func readExactGlyphMatchersData(data []byte, curr *int) ([]glyphMatcher, bool) {
	if !hasBytesAt(data, *curr, 2) {
		return nil, false
	}
	count := binary.BigEndian.Uint16(data[*curr : *curr+2])
	*curr += 2
	if !hasBytesAt(data, *curr, int(count)*2) {
		return nil, false
	}
	matchers := make([]glyphMatcher, int(count))
	for i := 0; i < int(count); i++ {
		matchers[i] = exactGlyphMatcher(binary.BigEndian.Uint16(data[*curr+i*2 : *curr+i*2+2]))
	}
	*curr += int(count) * 2
	return matchers, true
}

func readChainInputExactGlyphMatchersData(data []byte, curr *int, first glyphMatcher) ([]glyphMatcher, bool) {
	if !hasBytesAt(data, *curr, 2) {
		return nil, false
	}
	count := binary.BigEndian.Uint16(data[*curr : *curr+2])
	*curr += 2
	if count == 0 {
		return nil, false
	}
	suffixCount := int(count) - 1
	if !hasBytesAt(data, *curr, suffixCount*2) {
		return nil, false
	}
	matchers := make([]glyphMatcher, int(count))
	matchers[0] = first
	for i := 0; i < suffixCount; i++ {
		matchers[i+1] = exactGlyphMatcher(binary.BigEndian.Uint16(data[*curr+i*2 : *curr+i*2+2]))
	}
	*curr += suffixCount * 2
	return matchers, true
}

func readClassGlyphMatchersData(data []byte, curr *int, classDef ClassDefTable) ([]glyphMatcher, bool) {
	if !hasBytesAt(data, *curr, 2) {
		return nil, false
	}
	count := binary.BigEndian.Uint16(data[*curr : *curr+2])
	*curr += 2
	if !hasBytesAt(data, *curr, int(count)*2) {
		return nil, false
	}
	matchers := make([]glyphMatcher, int(count))
	for i := 0; i < int(count); i++ {
		matchers[i] = classGlyphMatcher{
			classDef: classDef,
			class:    binary.BigEndian.Uint16(data[*curr+i*2 : *curr+i*2+2]),
		}
	}
	*curr += int(count) * 2
	return matchers, true
}

func readChainInputClassGlyphMatchersData(data []byte, curr *int, classDef ClassDefTable, first glyphMatcher) ([]glyphMatcher, bool) {
	if !hasBytesAt(data, *curr, 2) {
		return nil, false
	}
	count := binary.BigEndian.Uint16(data[*curr : *curr+2])
	*curr += 2
	if count == 0 {
		return nil, false
	}
	suffixCount := int(count) - 1
	if !hasBytesAt(data, *curr, suffixCount*2) {
		return nil, false
	}
	matchers := make([]glyphMatcher, int(count))
	matchers[0] = first
	for i := 0; i < suffixCount; i++ {
		matchers[i+1] = classGlyphMatcher{
			classDef: classDef,
			class:    binary.BigEndian.Uint16(data[*curr+i*2 : *curr+i*2+2]),
		}
	}
	*curr += suffixCount * 2
	return matchers, true
}
