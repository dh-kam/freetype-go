package layout

import (
	"encoding/binary"
	"fmt"
	"unicode"
)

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
	Glyphs []uint16
}

func (c *CoverageFormat1) GetIndex(glyphID int) int {
	for i, g := range c.Glyphs {
		if int(g) == glyphID {
			return i
		}
	}
	return -1
}

type CoverageFormat2 struct {
	Ranges []RangeRecord
}

type RangeRecord struct {
	Start              uint16
	End                uint16
	StartCoverageIndex uint16
}

func (c *CoverageFormat2) GetIndex(glyphID int) int {
	for _, r := range c.Ranges {
		if glyphID >= int(r.Start) && glyphID <= int(r.End) {
			return int(r.StartCoverageIndex) + (glyphID - int(r.Start))
		}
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
	Ranges []ClassRangeRecord
}

type ClassRangeRecord struct {
	Start uint16
	End   uint16
	Class uint16
}

func (c *ClassDefFormat2) GetClass(glyphID int) int {
	for _, r := range c.Ranges {
		if glyphID >= int(r.Start) && glyphID <= int(r.End) {
			return int(r.Class)
		}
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
	lookups := make([]*LookupTable, int(count))
	for i := 0; i < int(count); i++ {
		off := binary.BigEndian.Uint16(d[2+i*2 : 4+i*2])
		lookupOffset, ok := resolveOffset(int(offset), off)
		if !ok {
			return nil, fmt.Errorf("lookup table offset overflow")
		}
		lookup, err := parseLookupTableAt(data, lookupOffset)
		if err != nil {
			return nil, err
		}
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
	lt.SubtableOffsets = make([]uint16, int(count))
	lt.subtableOffsets = make([]int, int(count))
	for i := 0; i < int(count); i++ {
		subtableOffset := binary.BigEndian.Uint16(d[6+i*2 : 8+i*2])
		resolvedOffset, ok := resolveOffset(offset, subtableOffset)
		if !ok {
			return nil, fmt.Errorf("lookup subtable offset overflow")
		}
		lt.subtableOffsets[i] = resolvedOffset
		if resolvedOffset <= 0xffff {
			lt.SubtableOffsets[i] = uint16(resolvedOffset)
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
		for i := 0; i < int(count); i++ {
			glyphs[i] = binary.BigEndian.Uint16(d[4+i*2 : 6+i*2])
		}
		return &CoverageFormat1{Glyphs: glyphs}, nil
	} else if format == 2 {
		if !hasBytesAt(data, offset, 4) {
			return nil, fmt.Errorf("coverage table too short")
		}
		count := binary.BigEndian.Uint16(d[2:4])
		if !hasBytesAt(data, offset, 4+int(count)*6) {
			return nil, fmt.Errorf("coverage format 2 too short")
		}
		ranges := make([]RangeRecord, int(count))
		for i := 0; i < int(count); i++ {
			ranges[i].Start = binary.BigEndian.Uint16(d[4+i*6 : 6+i*6])
			ranges[i].End = binary.BigEndian.Uint16(d[6+i*6 : 8+i*6])
			ranges[i].StartCoverageIndex = binary.BigEndian.Uint16(d[8+i*6 : 10+i*6])
		}
		return &CoverageFormat2{Ranges: ranges}, nil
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
		for i := 0; i < int(classRangeCount); i++ {
			ranges[i].Start = binary.BigEndian.Uint16(d[4+i*6 : 6+i*6])
			ranges[i].End = binary.BigEndian.Uint16(d[6+i*6 : 8+i*6])
			ranges[i].Class = binary.BigEndian.Uint16(d[8+i*6 : 10+i*6])
		}
		return &ClassDefFormat2{Ranges: ranges}, nil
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
