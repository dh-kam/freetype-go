package sfnt

import (
	"errors"
	"fmt"

	"github.com/dh-kam/freetype-go/api"
)

// CMap represents a character map.
type CMap interface {
	Lookup(char rune) uint16
}

// CMapVariation represents a cmap that can resolve Unicode variation sequences.
type CMapVariation interface {
	LookupVariation(char rune, selector rune) (glyphID uint16, useDefault bool, ok bool)
}

// CMapTable combines a base cmap with a format 14 Unicode variation sequence map.
type CMapTable struct {
	Base      CMap
	Variation *CMapFormat14
}

func (m *CMapTable) Lookup(char rune) uint16 {
	if m == nil || m.Base == nil {
		return 0
	}
	return m.Base.Lookup(char)
}

func (m *CMapTable) LookupVariation(char rune, selector rune) (uint16, bool, bool) {
	if m == nil || m.Variation == nil {
		return 0, false, false
	}
	gid, useDefault, ok := m.Variation.LookupVariation(char, selector)
	if !ok {
		return 0, false, false
	}
	if useDefault && m.Base != nil {
		gid = m.Base.Lookup(char)
	}
	return gid, useDefault, true
}

type CMapFormat0 struct {
	GlyphIdArray [256]byte
}

func (m *CMapFormat0) Lookup(char rune) uint16 {
	if char >= 0 && char < 256 {
		return uint16(m.GlyphIdArray[char])
	}
	return 0
}

type CMapFormat2SubHeader struct {
	FirstCode     uint16
	EntryCount    uint16
	IDDelta       int16
	IDRangeOffset uint16

	glyphIdArrayIndex int
}

type CMapFormat2 struct {
	SubHeaderKeys [256]uint16
	SubHeaders    []CMapFormat2SubHeader
	GlyphIdArray  []uint16
}

func (m *CMapFormat2) Lookup(char rune) uint16 {
	if char < 0 || char > 0xffff {
		return 0
	}

	c := uint16(char)
	var subHeaderIndex int
	var codeByte uint16
	if c <= 0xff {
		key := m.SubHeaderKeys[byte(c)]
		if key != 0 {
			return 0
		}
		codeByte = uint16(byte(c))
	} else {
		key := m.SubHeaderKeys[byte(c>>8)]
		if key == 0 {
			return 0
		}
		subHeaderIndex = int(key / 8)
		codeByte = uint16(byte(c))
	}

	if subHeaderIndex >= len(m.SubHeaders) {
		return 0
	}
	subHeader := m.SubHeaders[subHeaderIndex]
	if codeByte < subHeader.FirstCode || codeByte-subHeader.FirstCode >= subHeader.EntryCount {
		return 0
	}

	glyphIndex := subHeader.glyphIdArrayIndex + int(codeByte-subHeader.FirstCode)
	if glyphIndex < 0 || glyphIndex >= len(m.GlyphIdArray) {
		return 0
	}
	gid := m.GlyphIdArray[glyphIndex]
	if gid != 0 {
		gid += uint16(subHeader.IDDelta)
	}
	return gid
}

type CMapFormat6 struct {
	FirstCode    uint16
	GlyphIdArray []uint16
}

func (m *CMapFormat6) Lookup(char rune) uint16 {
	if char < 0 {
		return 0
	}
	c := uint32(char)
	first := uint32(m.FirstCode)
	if c < first || c-first >= uint32(len(m.GlyphIdArray)) {
		return 0
	}
	return m.GlyphIdArray[int(c-first)]
}

type CMapFormat8 struct {
	Is32   [cmapFormat8Is32Size]byte
	Groups []CMapFormat12Group
}

func (m *CMapFormat8) Lookup(char rune) uint16 {
	if char < 0 || uint32(char) > maxUnicodeScalar {
		return 0
	}
	c := uint32(char)
	if c <= 0xffff {
		if cmapFormat8Is32(&m.Is32, uint16(c)) {
			return 0
		}
	} else if !cmapFormat8Is32(&m.Is32, uint16(c>>16)) {
		return 0
	}

	i, j := 0, len(m.Groups)
	for i < j {
		h := i + (j-i)/2
		if m.Groups[h].EndCharCode < c {
			i = h + 1
		} else {
			j = h
		}
	}

	if i < len(m.Groups) && m.Groups[i].StartCharCode <= c {
		gid := uint64(m.Groups[i].StartGlyphID) + uint64(c-m.Groups[i].StartCharCode)
		if gid > uint64(maxCMapGlyphID) {
			return 0
		}
		return uint16(gid)
	}
	return 0
}

type CMapFormat4 struct {
	segCount      int
	endCount      []uint16
	startCount    []uint16
	idDelta       []int16
	idRangeOffset []uint16
	glyphIdArray  []uint16
}

func (m *CMapFormat4) Lookup(char rune) uint16 {
	c := uint16(char)
	if rune(c) != char {
		return 0
	}

	// Binary search for the first endCount >= c
	i, j := 0, m.segCount
	for i < j {
		h := i + (j-i)/2
		if m.endCount[h] < c {
			i = h + 1
		} else {
			j = h
		}
	}

	if i >= m.segCount || m.startCount[i] > c {
		return 0
	}

	if m.idRangeOffset[i] == 0 {
		return (c + uint16(m.idDelta[i])) & 0xFFFF
	}

	// idRangeOffset[i] is the offset in bytes from the current idRangeOffset[i]
	// to the glyphIndex.
	// In Format 4, the glyphIdArray follows the idRangeOffset array.
	// index = idRangeOffset[i]/2 + (c - startCount[i]) + (i - segCount)
	// Wait, the standard formula is a bit tricky due to pointer arithmetic in C.
	// glyphIndex = *(idRangeOffset[i]/2 + (c - startCount[i]) + &idRangeOffset[i])

	// Let's use a simpler way: the index into glyphIdArray is:
	// index = (c - m.startCount[i]) + (m.idRangeOffset[i] / 2) - (m.segCount - i)
	index := int(c-m.startCount[i]) + int(m.idRangeOffset[i]/2) - (m.segCount - i)
	if index < 0 || index >= len(m.glyphIdArray) {
		return 0
	}
	gid := m.glyphIdArray[index]
	if gid != 0 {
		gid = (gid + uint16(m.idDelta[i])) & 0xFFFF
	}
	return gid
}

type CMapFormat10 struct {
	StartCharCode uint32
	GlyphIdArray  []uint16
}

func (m *CMapFormat10) Lookup(char rune) uint16 {
	if char < 0 {
		return 0
	}
	c := uint32(char)
	if c < m.StartCharCode {
		return 0
	}
	index := c - m.StartCharCode
	if index >= uint32(len(m.GlyphIdArray)) {
		return 0
	}
	return m.GlyphIdArray[int(index)]
}

type CMapFormat12 struct {
	Groups []CMapFormat12Group
}

type CMapFormat12Group struct {
	StartCharCode uint32
	EndCharCode   uint32
	StartGlyphID  uint32
}

func (m *CMapFormat12) Lookup(char rune) uint16 {
	if char < 0 {
		return 0
	}
	c := uint32(char)
	i, j := 0, len(m.Groups)
	for i < j {
		h := i + (j-i)/2
		if m.Groups[h].EndCharCode < c {
			i = h + 1
		} else {
			j = h
		}
	}

	if i < len(m.Groups) && m.Groups[i].StartCharCode <= c {
		gid := uint64(m.Groups[i].StartGlyphID) + uint64(c-m.Groups[i].StartCharCode)
		if gid > uint64(maxCMapGlyphID) {
			return 0
		}
		return uint16(gid)
	}
	return 0
}

type CMapFormat13 struct {
	Groups []CMapFormat13Group
}

type CMapFormat13Group struct {
	StartCharCode uint32
	EndCharCode   uint32
	GlyphID       uint32
}

func (m *CMapFormat13) Lookup(char rune) uint16 {
	if char < 0 {
		return 0
	}
	c := uint32(char)
	i, j := 0, len(m.Groups)
	for i < j {
		h := i + (j-i)/2
		if m.Groups[h].EndCharCode < c {
			i = h + 1
		} else {
			j = h
		}
	}

	if i < len(m.Groups) && m.Groups[i].StartCharCode <= c {
		if m.Groups[i].GlyphID > maxCMapGlyphID {
			return 0
		}
		return uint16(m.Groups[i].GlyphID)
	}
	return 0
}

type CMapFormat14 struct {
	VariationSelectors []CMapVariationSelectorRecord
}

type CMapVariationSelectorRecord struct {
	VarSelector   uint32
	DefaultUVS    []CMapDefaultUVSRange
	NonDefaultUVS []CMapNonDefaultUVSMapping
}

type CMapDefaultUVSRange struct {
	StartUnicodeValue uint32
	AdditionalCount   byte
}

type CMapNonDefaultUVSMapping struct {
	UnicodeValue uint32
	GlyphID      uint16
}

func (m *CMapFormat14) Lookup(char rune) uint16 {
	return 0
}

func (m *CMapFormat14) LookupVariation(char rune, selector rune) (uint16, bool, bool) {
	if char < 0 || selector < 0 || uint32(char) > maxUnicodeScalar || uint32(selector) > maxUnicodeScalar {
		return 0, false, false
	}
	c := uint32(char)
	sel := uint32(selector)

	i, j := 0, len(m.VariationSelectors)
	for i < j {
		h := i + (j-i)/2
		if m.VariationSelectors[h].VarSelector < sel {
			i = h + 1
		} else {
			j = h
		}
	}
	if i >= len(m.VariationSelectors) || m.VariationSelectors[i].VarSelector != sel {
		return 0, false, false
	}

	record := &m.VariationSelectors[i]
	if gid, ok := record.lookupNonDefault(c); ok {
		return gid, false, true
	}
	if record.hasDefault(c) {
		return 0, true, true
	}
	return 0, false, false
}

func (r *CMapVariationSelectorRecord) hasDefault(char uint32) bool {
	i, j := 0, len(r.DefaultUVS)
	for i < j {
		h := i + (j-i)/2
		if r.DefaultUVS[h].StartUnicodeValue+uint32(r.DefaultUVS[h].AdditionalCount) < char {
			i = h + 1
		} else {
			j = h
		}
	}
	if i >= len(r.DefaultUVS) {
		return false
	}
	uvsRange := r.DefaultUVS[i]
	return uvsRange.StartUnicodeValue <= char &&
		char <= uvsRange.StartUnicodeValue+uint32(uvsRange.AdditionalCount)
}

func (r *CMapVariationSelectorRecord) lookupNonDefault(char uint32) (uint16, bool) {
	i, j := 0, len(r.NonDefaultUVS)
	for i < j {
		h := i + (j-i)/2
		if r.NonDefaultUVS[h].UnicodeValue < char {
			i = h + 1
		} else {
			j = h
		}
	}
	if i >= len(r.NonDefaultUVS) || r.NonDefaultUVS[i].UnicodeValue != char {
		return 0, false
	}
	return r.NonDefaultUVS[i].GlyphID, true
}

const (
	maxCMapGlyphID        = uint32(0xffff)
	maxUnicodeScalar      = uint32(0x10ffff)
	cmapFormat2HeaderSize = 6 + 256*2
	cmapFormat2MinSize    = cmapFormat2HeaderSize + 8
	cmapFormat8Is32Size   = 8192
	cmapFormat8HeaderSize = 12 + cmapFormat8Is32Size + 4
	maxCMapTotalEntries   = 2 << 20
	maxCMapTotalBytes     = 32 << 20
)

var errCMapParseBudgetExceeded = errors.New("cmap table exceeds maximum parse budget")

type cmapParseBudget struct {
	remainingEntries int
	remainingBytes   int64
}

func newCMapParseBudget() cmapParseBudget {
	return cmapParseBudget{
		remainingEntries: maxCMapTotalEntries,
		remainingBytes:   maxCMapTotalBytes,
	}
}

func (b *cmapParseBudget) consume(entries int, allocBytes int64) error {
	if b == nil {
		return nil
	}
	if entries < 0 || allocBytes < 0 || entries > b.remainingEntries || allocBytes > b.remainingBytes {
		return errCMapParseBudgetExceeded
	}
	b.remainingEntries -= entries
	b.remainingBytes -= allocBytes
	return nil
}

func parseCMap(s api.Stream) (CMap, error) {
	if s == nil {
		return nil, errors.New("cmap table stream is nil")
	}
	size := s.Size()
	if size < 4 {
		return nil, errors.New("cmap table too short")
	}
	if size > maxSFNTTableStreamBytes {
		return nil, fmt.Errorf("cmap table size %d exceeds maximum allowed table size", size)
	}

	numTables, err := readUint16(s, 2)
	if err != nil {
		return nil, err
	}

	if size < 4+int64(numTables)*8 {
		return nil, errors.New("cmap table too short for encoding records")
	}

	// parsedOffsets tracks lightweight status (true = failed, false = parsed)
	// without retaining superseded CMap allocations live on the heap.
	parsedOffsets := make(map[uint32]bool)
	const maxUniqueParsedCMapSubtables = 64
	budget := newCMapParseBudget()

	var bestCMap CMap
	var bestCMapOffset uint32
	bestScore := -1
	var bestVariation *CMapFormat14
	var bestVariationOffset uint32
	bestVariationScore := -1

	for i := 0; i < int(numTables); i++ {
		off := int64(4 + i*8)
		platformID, err := readUint16(s, off)
		if err != nil {
			return nil, err
		}
		encodingID, err := readUint16(s, off+2)
		if err != nil {
			return nil, err
		}
		offset, err := readUint32(s, off+4)
		if err != nil {
			return nil, err
		}

		score := cmapSubtableScore(platformID, encodingID)
		isFormat14Candidate := platformID == 0 && encodingID == 5
		isFormat2Candidate := score < 0 && isCMapFormat2Encoding(platformID, encodingID)
		if !isFormat14Candidate && !isFormat2Candidate && score <= bestScore {
			continue
		}

		onlyFormat2 := isFormat2Candidate
		onlyFormat14 := isFormat14Candidate && score <= bestScore
		if onlyFormat2 && bestScore >= 0 {
			continue
		}
		if onlyFormat14 && score <= bestVariationScore {
			continue
		}

		if failed, seen := parsedOffsets[offset]; seen && failed {
			continue
		}

		format, err := readUint16(s, int64(offset))
		if err != nil {
			parsedOffsets[offset] = true
			continue
		}
		if onlyFormat2 && format != 2 {
			continue
		}
		if onlyFormat14 && format != 14 {
			continue
		}
		if format == 14 && score <= bestVariationScore {
			continue
		}

		var cmap CMap
		if bestCMap != nil && offset == bestCMapOffset {
			cmap = bestCMap
		} else if bestVariation != nil && offset == bestVariationOffset {
			cmap = bestVariation
		} else {
			_, seen := parsedOffsets[offset]
			if !seen && len(parsedOffsets) >= maxUniqueParsedCMapSubtables {
				continue
			}
			cmap, err = parseCMapSubtableWithBudget(s, int64(offset), &budget)
			if err != nil {
				if errors.Is(err, errCMapParseBudgetExceeded) {
					return nil, err
				}
				parsedOffsets[offset] = true
				continue
			}
			parsedOffsets[offset] = false
		}

		if score < 0 {
			if _, ok := cmap.(*CMapFormat2); ok && isCMapFormat2Encoding(platformID, encodingID) {
				score = 0
			}
		}
		if variation, ok := cmap.(*CMapFormat14); ok {
			if score > bestVariationScore {
				bestVariation = variation
				bestVariationOffset = offset
				bestVariationScore = score
			}
			continue
		}
		if score > bestScore {
			bestCMap = cmap
			bestCMapOffset = offset
			bestScore = score
		}
	}

	if bestCMap == nil {
		if bestVariation != nil {
			return bestVariation, nil
		}
		return nil, errors.New("no supported cmap subtable found")
	}
	if bestVariation != nil {
		return &CMapTable{Base: bestCMap, Variation: bestVariation}, nil
	}

	return bestCMap, nil
}

func cmapSubtableScore(platformID, encodingID uint16) int {
	switch platformID {
	case 3: // Windows
		switch encodingID {
		case 10: // Windows Unicode full repertoire
			return 100
		case 1: // Windows Unicode BMP
			return 50
		case 0: // Windows Symbol
			return 20
		}
	case 0: // Unicode
		switch encodingID {
		case 4: // Unicode 2.0+ full repertoire
			return 95
		case 6: // Unicode full repertoire (format 13)
			return 90
		case 3: // Unicode 2.0+ BMP
			return 45
		default: // Other Unicode (e.g. 0, 1, 2, 5 for UVS)
			return 40
		}
	case 1: // Macintosh
		if encodingID == 0 { // MacRoman
			return 10
		}
	}
	return -1
}

func isCMapFormat2Encoding(platformID uint16, encodingID uint16) bool {
	return platformID == 1 || (platformID == 3 && encodingID >= 2 && encodingID <= 6)
}

func parseCMapSubtable(s api.Stream, offset int64) (CMap, error) {
	budget := newCMapParseBudget()
	return parseCMapSubtableWithBudget(s, offset, &budget)
}

func parseCMapSubtableWithBudget(s api.Stream, offset int64, budget *cmapParseBudget) (CMap, error) {
	if s == nil {
		return nil, errors.New("cmap table stream is nil")
	}
	if s.Size() > maxSFNTTableStreamBytes {
		return nil, fmt.Errorf("cmap table size %d exceeds maximum allowed table size", s.Size())
	}
	format, err := readUint16(s, offset)
	if err != nil {
		return nil, err
	}

	switch format {
	case 0:
		length, err := readUint16(s, offset+2)
		if err != nil {
			return nil, err
		}
		if err := checkCMapSubtableLength(s, offset, uint32(length), 262, "cmap format 0"); err != nil {
			return nil, err
		}
		if err := budget.consume(256, 256); err != nil {
			return nil, err
		}
		var m CMapFormat0
		for i := 0; i < 256; i++ {
			b, err := readByte(s, offset+6+int64(i))
			if err != nil {
				return nil, err
			}
			m.GlyphIdArray[i] = b
		}
		return &m, nil

	case 2:
		length, err := readUint16(s, offset+2)
		if err != nil {
			return nil, err
		}
		if err := checkCMapSubtableLength(s, offset, uint32(length), cmapFormat2MinSize, "cmap format 2"); err != nil {
			return nil, err
		}

		var subHeaderKeys [256]uint16
		var maxSubHeaderKey uint16
		for i := 0; i < 256; i++ {
			key, err := readUint16(s, offset+6+int64(i*2))
			if err != nil {
				return nil, err
			}
			if key%8 != 0 {
				return nil, errors.New("cmap format 2 subHeaderKey is not a subHeader offset")
			}
			subHeaderKeys[i] = key
			if key > maxSubHeaderKey {
				maxSubHeaderKey = key
			}
		}

		subHeaderCount := uint32(maxSubHeaderKey/8) + 1
		if !cmapItemsFit(uint32(length), cmapFormat2HeaderSize, 8, subHeaderCount) {
			return nil, errors.New("cmap format 2 too short for subHeaders")
		}
		subHeaderCountInt, err := cmapCountToInt(subHeaderCount)
		if err != nil {
			return nil, err
		}
		glyphArrayOffset := uint32(cmapFormat2HeaderSize) + subHeaderCount*8
		if (uint32(length)-glyphArrayOffset)%2 != 0 {
			return nil, errors.New("cmap format 2 glyph array has odd byte length")
		}
		glyphCount := int((uint32(length) - glyphArrayOffset) / 2)
		if err := budget.consume(subHeaderCountInt+glyphCount, 512+int64(subHeaderCountInt)*16+int64(glyphCount)*2); err != nil {
			return nil, err
		}

		m := &CMapFormat2{
			SubHeaderKeys: subHeaderKeys,
			SubHeaders:    make([]CMapFormat2SubHeader, subHeaderCountInt),
			GlyphIdArray:  make([]uint16, glyphCount),
		}
		for i := 0; i < subHeaderCountInt; i++ {
			subHeaderOffset := offset + cmapFormat2HeaderSize + int64(i*8)
			subHeader := &m.SubHeaders[i]
			subHeader.FirstCode, err = readUint16(s, subHeaderOffset)
			if err != nil {
				return nil, err
			}
			subHeader.EntryCount, err = readUint16(s, subHeaderOffset+2)
			if err != nil {
				return nil, err
			}
			subHeader.IDDelta, err = readInt16(s, subHeaderOffset+4)
			if err != nil {
				return nil, err
			}
			subHeader.IDRangeOffset, err = readUint16(s, subHeaderOffset+6)
			if err != nil {
				return nil, err
			}
			if subHeader.EntryCount == 0 {
				continue
			}
			if uint32(subHeader.FirstCode)+uint32(subHeader.EntryCount) > 0x100 {
				return nil, errors.New("cmap format 2 subHeader byte range overflows")
			}
			if subHeader.IDRangeOffset%2 != 0 {
				return nil, errors.New("cmap format 2 idRangeOffset is not word aligned")
			}

			idRangeOffsetWordOffset := uint32(cmapFormat2HeaderSize + i*8 + 6)
			glyphStartOffset := idRangeOffsetWordOffset + uint32(subHeader.IDRangeOffset)
			if glyphStartOffset < glyphArrayOffset ||
				glyphStartOffset > uint32(length) ||
				uint32(length)-glyphStartOffset < uint32(subHeader.EntryCount)*2 {
				return nil, errors.New("cmap format 2 subHeader glyph range exceeds glyph array")
			}
			subHeader.glyphIdArrayIndex = int((glyphStartOffset - glyphArrayOffset) / 2)
		}
		for i := range m.GlyphIdArray {
			m.GlyphIdArray[i], err = readUint16(s, offset+int64(glyphArrayOffset)+int64(i*2))
			if err != nil {
				return nil, err
			}
		}
		return m, nil

	case 6:
		length, err := readUint16(s, offset+2)
		if err != nil {
			return nil, err
		}
		if err := checkCMapSubtableLength(s, offset, uint32(length), 10, "cmap format 6"); err != nil {
			return nil, err
		}
		firstCode, err := readUint16(s, offset+6)
		if err != nil {
			return nil, err
		}
		entryCount, err := readUint16(s, offset+8)
		if err != nil {
			return nil, err
		}
		if uint32(firstCode)+uint32(entryCount) > 0x10000 {
			return nil, errors.New("cmap format 6 code range overflows BMP")
		}
		if !cmapItemsFit(uint32(length), 10, 2, uint32(entryCount)) {
			return nil, errors.New("cmap format 6 too short for glyph array")
		}
		if err := budget.consume(int(entryCount), int64(entryCount)*2); err != nil {
			return nil, err
		}

		m := &CMapFormat6{
			FirstCode:    firstCode,
			GlyphIdArray: make([]uint16, int(entryCount)),
		}
		for i := 0; i < int(entryCount); i++ {
			m.GlyphIdArray[i], err = readUint16(s, offset+10+int64(i*2))
			if err != nil {
				return nil, err
			}
		}
		return m, nil

	case 4:
		length, err := readUint16(s, offset+2)
		if err != nil {
			return nil, err
		}
		if err := checkCMapSubtableLength(s, offset, uint32(length), 16, "cmap format 4"); err != nil {
			return nil, err
		}
		segCountX2, err := readUint16(s, offset+6)
		if err != nil {
			return nil, err
		}
		if segCountX2 == 0 || segCountX2%2 != 0 {
			return nil, fmt.Errorf("invalid cmap format 4 segment count: %d", segCountX2)
		}
		segCount := int(segCountX2 / 2)
		if !cmapItemsFit(uint32(length), 16, 8, uint32(segCount)) {
			return nil, errors.New("cmap format 4 too short for segment arrays")
		}
		glyphIdArraySize := (int(length) - (16 + segCount*8)) / 2
		if err := budget.consume(segCount*4+glyphIdArraySize, int64(segCount)*8+int64(glyphIdArraySize)*2); err != nil {
			return nil, err
		}

		m := &CMapFormat4{
			segCount:      segCount,
			endCount:      make([]uint16, segCount),
			startCount:    make([]uint16, segCount),
			idDelta:       make([]int16, segCount),
			idRangeOffset: make([]uint16, segCount),
		}

		for i := 0; i < segCount; i++ {
			m.endCount[i], err = readUint16(s, offset+14+int64(i*2))
			if err != nil {
				return nil, err
			}
		}
		// skip reservedPad
		for i := 0; i < segCount; i++ {
			m.startCount[i], err = readUint16(s, offset+16+int64(segCount*2)+int64(i*2))
			if err != nil {
				return nil, err
			}
		}
		for i := 0; i < segCount; i++ {
			m.idDelta[i], err = readInt16(s, offset+16+int64(segCount*4)+int64(i*2))
			if err != nil {
				return nil, err
			}
		}
		for i := 0; i < segCount; i++ {
			m.idRangeOffset[i], err = readUint16(s, offset+16+int64(segCount*6)+int64(i*2))
			if err != nil {
				return nil, err
			}
		}

		if glyphIdArraySize > 0 {
			m.glyphIdArray = make([]uint16, glyphIdArraySize)
			for i := 0; i < glyphIdArraySize; i++ {
				m.glyphIdArray[i], err = readUint16(s, offset+16+int64(segCount*8)+int64(i*2))
				if err != nil {
					return nil, err
				}
			}
		}
		return m, nil

	case 8:
		length, err := readUint32(s, offset+4)
		if err != nil {
			return nil, err
		}
		if err := checkCMapSubtableLength(s, offset, length, cmapFormat8HeaderSize, "cmap format 8"); err != nil {
			return nil, err
		}
		var is32 [cmapFormat8Is32Size]byte
		if err := readExactAt(s, is32[:], offset+12); err != nil {
			return nil, err
		}
		numGroups, err := readUint32(s, offset+12+cmapFormat8Is32Size)
		if err != nil {
			return nil, err
		}
		if !cmapItemsFit(length, cmapFormat8HeaderSize, 12, numGroups) {
			return nil, errors.New("cmap format 8 too short for groups")
		}
		groupCount, err := cmapCountToInt(numGroups)
		if err != nil {
			return nil, err
		}
		if err := budget.consume(groupCount+256, cmapFormat8Is32Size+int64(groupCount)*12); err != nil {
			return nil, err
		}

		m := &CMapFormat8{
			Is32:   is32,
			Groups: make([]CMapFormat12Group, groupCount),
		}
		for i := 0; i < groupCount; i++ {
			groupOffset := offset + cmapFormat8HeaderSize + int64(i*12)
			m.Groups[i].StartCharCode, err = readUint32(s, groupOffset)
			if err != nil {
				return nil, err
			}
			m.Groups[i].EndCharCode, err = readUint32(s, groupOffset+4)
			if err != nil {
				return nil, err
			}
			m.Groups[i].StartGlyphID, err = readUint32(s, groupOffset+8)
			if err != nil {
				return nil, err
			}
			if m.Groups[i].StartCharCode > m.Groups[i].EndCharCode {
				return nil, errors.New("cmap format 8 group has descending character range")
			}
			if i > 0 && m.Groups[i].StartCharCode <= m.Groups[i-1].EndCharCode {
				return nil, errors.New("cmap format 8 groups overlap or are unsorted")
			}
			if m.Groups[i].EndCharCode > maxUnicodeScalar {
				return nil, errors.New("cmap format 8 group exceeds Unicode range")
			}
			if err := validateCMapFormat8Group(&is32, m.Groups[i].StartCharCode, m.Groups[i].EndCharCode); err != nil {
				return nil, err
			}
			glyphIDMax := uint64(m.Groups[i].StartGlyphID) + uint64(m.Groups[i].EndCharCode-m.Groups[i].StartCharCode)
			if glyphIDMax > uint64(maxCMapGlyphID) {
				return nil, errors.New("cmap format 8 glyph range exceeds uint16 glyph IDs")
			}
		}
		return m, nil

	case 10:
		length, err := readUint32(s, offset+4)
		if err != nil {
			return nil, err
		}
		if err := checkCMapSubtableLength(s, offset, length, 20, "cmap format 10"); err != nil {
			return nil, err
		}
		startCharCode, err := readUint32(s, offset+12)
		if err != nil {
			return nil, err
		}
		numChars, err := readUint32(s, offset+16)
		if err != nil {
			return nil, err
		}
		if numChars > 0 && startCharCode > ^uint32(0)-numChars+1 {
			return nil, errors.New("cmap format 10 code range overflows uint32")
		}
		if !cmapItemsFit(length, 20, 2, numChars) {
			return nil, errors.New("cmap format 10 too short for glyph array")
		}
		count, err := cmapCountToInt(numChars)
		if err != nil {
			return nil, err
		}
		if err := budget.consume(count, int64(count)*2); err != nil {
			return nil, err
		}

		m := &CMapFormat10{
			StartCharCode: startCharCode,
			GlyphIdArray:  make([]uint16, count),
		}
		for i := 0; i < count; i++ {
			m.GlyphIdArray[i], err = readUint16(s, offset+20+int64(i*2))
			if err != nil {
				return nil, err
			}
		}
		return m, nil

	case 12:
		length, err := readUint32(s, offset+4)
		if err != nil {
			return nil, err
		}
		if err := checkCMapSubtableLength(s, offset, length, 16, "cmap format 12"); err != nil {
			return nil, err
		}
		numGroups, err := readUint32(s, offset+12)
		if err != nil {
			return nil, err
		}
		if !cmapItemsFit(length, 16, 12, numGroups) {
			return nil, errors.New("cmap format 12 too short for groups")
		}
		groupCount, err := cmapCountToInt(numGroups)
		if err != nil {
			return nil, err
		}
		if err := budget.consume(groupCount, int64(groupCount)*12); err != nil {
			return nil, err
		}

		m := &CMapFormat12{
			Groups: make([]CMapFormat12Group, groupCount),
		}
		for i := 0; i < groupCount; i++ {
			groupOffset := offset + 16 + int64(i*12)
			m.Groups[i].StartCharCode, err = readUint32(s, groupOffset)
			if err != nil {
				return nil, err
			}
			m.Groups[i].EndCharCode, err = readUint32(s, groupOffset+4)
			if err != nil {
				return nil, err
			}
			m.Groups[i].StartGlyphID, err = readUint32(s, groupOffset+8)
			if err != nil {
				return nil, err
			}
			if m.Groups[i].StartCharCode > m.Groups[i].EndCharCode {
				return nil, errors.New("cmap format 12 group has descending character range")
			}
			if i > 0 && m.Groups[i].StartCharCode <= m.Groups[i-1].EndCharCode {
				return nil, errors.New("cmap format 12 groups overlap or are unsorted")
			}
			glyphIDMax := uint64(m.Groups[i].StartGlyphID) + uint64(m.Groups[i].EndCharCode-m.Groups[i].StartCharCode)
			if glyphIDMax > uint64(maxCMapGlyphID) {
				return nil, errors.New("cmap format 12 glyph range exceeds uint16 glyph IDs")
			}
		}
		return m, nil

	case 13:
		length, err := readUint32(s, offset+4)
		if err != nil {
			return nil, err
		}
		if err := checkCMapSubtableLength(s, offset, length, 16, "cmap format 13"); err != nil {
			return nil, err
		}
		numGroups, err := readUint32(s, offset+12)
		if err != nil {
			return nil, err
		}
		if !cmapItemsFit(length, 16, 12, numGroups) {
			return nil, errors.New("cmap format 13 too short for groups")
		}
		groupCount, err := cmapCountToInt(numGroups)
		if err != nil {
			return nil, err
		}
		if err := budget.consume(groupCount, int64(groupCount)*12); err != nil {
			return nil, err
		}

		m := &CMapFormat13{
			Groups: make([]CMapFormat13Group, groupCount),
		}
		for i := 0; i < groupCount; i++ {
			groupOffset := offset + 16 + int64(i*12)
			m.Groups[i].StartCharCode, err = readUint32(s, groupOffset)
			if err != nil {
				return nil, err
			}
			m.Groups[i].EndCharCode, err = readUint32(s, groupOffset+4)
			if err != nil {
				return nil, err
			}
			m.Groups[i].GlyphID, err = readUint32(s, groupOffset+8)
			if err != nil {
				return nil, err
			}
			if m.Groups[i].StartCharCode > m.Groups[i].EndCharCode {
				return nil, errors.New("cmap format 13 group has descending character range")
			}
			if i > 0 && m.Groups[i].StartCharCode <= m.Groups[i-1].EndCharCode {
				return nil, errors.New("cmap format 13 groups overlap or are unsorted")
			}
			if m.Groups[i].GlyphID > maxCMapGlyphID {
				return nil, errors.New("cmap format 13 glyph ID exceeds uint16")
			}
		}
		return m, nil

	case 14:
		length, err := readUint32(s, offset+2)
		if err != nil {
			return nil, err
		}
		if err := checkCMapSubtableLength(s, offset, length, 10, "cmap format 14"); err != nil {
			return nil, err
		}
		numRecords, err := readUint32(s, offset+6)
		if err != nil {
			return nil, err
		}
		if !cmapItemsFit(length, 10, 11, numRecords) {
			return nil, errors.New("cmap format 14 too short for variation selector records")
		}
		recordCount, err := cmapCountToInt(numRecords)
		if err != nil {
			return nil, err
		}
		if recordCount > maxCMap14TotalEntries {
			return nil, errors.New("cmap format 14 exceeds maximum entry limit")
		}
		if err := budget.consume(recordCount, int64(recordCount)*56); err != nil {
			return nil, err
		}

		m := &CMapFormat14{
			VariationSelectors: make([]CMapVariationSelectorRecord, recordCount),
		}
		defaultCache := make(map[uint32][]CMapDefaultUVSRange)
		nonDefaultCache := make(map[uint32][]CMapNonDefaultUVSMapping)
		remainingEntries := maxCMap14TotalEntries - recordCount
		var previousSelector uint32
		for i := 0; i < recordCount; i++ {
			recordOffset := offset + 10 + int64(i*11)
			selector, err := readUint24(s, recordOffset)
			if err != nil {
				return nil, err
			}
			if selector > maxUnicodeScalar {
				return nil, errors.New("cmap format 14 variation selector exceeds Unicode range")
			}
			if i > 0 && selector <= previousSelector {
				return nil, errors.New("cmap format 14 variation selectors overlap or are unsorted")
			}
			previousSelector = selector

			defaultOffset, err := readUint32(s, recordOffset+3)
			if err != nil {
				return nil, err
			}
			nonDefaultOffset, err := readUint32(s, recordOffset+7)
			if err != nil {
				return nil, err
			}

			record := &m.VariationSelectors[i]
			record.VarSelector = selector
			if defaultOffset != 0 {
				if cached, ok := defaultCache[defaultOffset]; ok {
					record.DefaultUVS = cached
				} else {
					ranges, err := parseCMap14DefaultUVSWithBudget(s, offset, length, defaultOffset, &remainingEntries, budget)
					if err != nil {
						return nil, err
					}
					defaultCache[defaultOffset] = ranges
					record.DefaultUVS = ranges
				}
			}
			if nonDefaultOffset != 0 {
				if cached, ok := nonDefaultCache[nonDefaultOffset]; ok {
					record.NonDefaultUVS = cached
				} else {
					mappings, err := parseCMap14NonDefaultUVSWithBudget(s, offset, length, nonDefaultOffset, &remainingEntries, budget)
					if err != nil {
						return nil, err
					}
					nonDefaultCache[nonDefaultOffset] = mappings
					record.NonDefaultUVS = mappings
				}
			}
		}
		return m, nil
	}

	return nil, fmt.Errorf("unsupported cmap format: %d", format)
}

func cmapFormat8Is32(is32 *[cmapFormat8Is32Size]byte, word uint16) bool {
	return is32[int(word)/8]&byte(1<<(7-(word%8))) != 0
}

func validateCMapFormat8Group(is32 *[cmapFormat8Is32Size]byte, start uint32, end uint32) error {
	if start <= 0xffff {
		if end > 0xffff {
			return errors.New("cmap format 8 group mixes 16-bit and 32-bit character codes")
		}
		for c := start; c <= end; c++ {
			if cmapFormat8Is32(is32, uint16(c)) {
				return errors.New("cmap format 8 maps 16-bit code marked as 32-bit lead")
			}
		}
		return nil
	}

	startHigh := start >> 16
	endHigh := end >> 16
	for high := startHigh; high <= endHigh; high++ {
		if !cmapFormat8Is32(is32, uint16(high)) {
			return errors.New("cmap format 8 missing 32-bit lead marker")
		}
	}
	return nil
}

const (
	maxCMap14TotalEntries = 1 << 20
	maxBASETotalEntries   = 262144
	maxJstfTotalEntries   = 262144
)

func parseCMap14DefaultUVS(s api.Stream, cmapOffset int64, cmapLength uint32, tableOffset uint32, remainingEntries *int) ([]CMapDefaultUVSRange, error) {
	return parseCMap14DefaultUVSWithBudget(s, cmapOffset, cmapLength, tableOffset, remainingEntries, nil)
}

func parseCMap14DefaultUVSWithBudget(s api.Stream, cmapOffset int64, cmapLength uint32, tableOffset uint32, remainingEntries *int, budget *cmapParseBudget) ([]CMapDefaultUVSRange, error) {
	offset, available, err := checkedCMap14SubtableOffset(cmapOffset, cmapLength, tableOffset, 4, "cmap format 14 default UVS table")
	if err != nil {
		return nil, err
	}
	numRanges, err := readUint32(s, offset)
	if err != nil {
		return nil, err
	}
	if !cmapItemsFit(available, 4, 4, numRanges) {
		return nil, errors.New("cmap format 14 default UVS table too short for ranges")
	}
	rangeCount, err := cmapCountToInt(numRanges)
	if err != nil {
		return nil, err
	}
	if remainingEntries != nil {
		if rangeCount > *remainingEntries {
			return nil, errors.New("cmap format 14 exceeds maximum entry limit")
		}
		*remainingEntries -= rangeCount
	}
	if err := budget.consume(rangeCount, int64(rangeCount)*8); err != nil {
		return nil, err
	}

	ranges := make([]CMapDefaultUVSRange, rangeCount)
	var previousEnd uint32
	for i := 0; i < rangeCount; i++ {
		rangeOffset := offset + 4 + int64(i*4)
		start, err := readUint24(s, rangeOffset)
		if err != nil {
			return nil, err
		}
		additionalCount, err := readByte(s, rangeOffset+3)
		if err != nil {
			return nil, err
		}
		end := start + uint32(additionalCount)
		if start > maxUnicodeScalar || end > maxUnicodeScalar {
			return nil, errors.New("cmap format 14 default UVS range exceeds Unicode range")
		}
		if i > 0 && start <= previousEnd {
			return nil, errors.New("cmap format 14 default UVS ranges overlap or are unsorted")
		}
		previousEnd = end
		ranges[i] = CMapDefaultUVSRange{
			StartUnicodeValue: start,
			AdditionalCount:   additionalCount,
		}
	}
	return ranges, nil
}

func parseCMap14NonDefaultUVS(s api.Stream, cmapOffset int64, cmapLength uint32, tableOffset uint32, remainingEntries *int) ([]CMapNonDefaultUVSMapping, error) {
	return parseCMap14NonDefaultUVSWithBudget(s, cmapOffset, cmapLength, tableOffset, remainingEntries, nil)
}

func parseCMap14NonDefaultUVSWithBudget(s api.Stream, cmapOffset int64, cmapLength uint32, tableOffset uint32, remainingEntries *int, budget *cmapParseBudget) ([]CMapNonDefaultUVSMapping, error) {
	offset, available, err := checkedCMap14SubtableOffset(cmapOffset, cmapLength, tableOffset, 4, "cmap format 14 non-default UVS table")
	if err != nil {
		return nil, err
	}
	numMappings, err := readUint32(s, offset)
	if err != nil {
		return nil, err
	}
	if !cmapItemsFit(available, 4, 5, numMappings) {
		return nil, errors.New("cmap format 14 non-default UVS table too short for mappings")
	}
	mappingCount, err := cmapCountToInt(numMappings)
	if err != nil {
		return nil, err
	}
	if remainingEntries != nil {
		if mappingCount > *remainingEntries {
			return nil, errors.New("cmap format 14 exceeds maximum entry limit")
		}
		*remainingEntries -= mappingCount
	}
	if err := budget.consume(mappingCount, int64(mappingCount)*8); err != nil {
		return nil, err
	}

	mappings := make([]CMapNonDefaultUVSMapping, mappingCount)
	var previousUnicode uint32
	for i := 0; i < mappingCount; i++ {
		mappingOffset := offset + 4 + int64(i*5)
		unicodeValue, err := readUint24(s, mappingOffset)
		if err != nil {
			return nil, err
		}
		if unicodeValue > maxUnicodeScalar {
			return nil, errors.New("cmap format 14 non-default UVS mapping exceeds Unicode range")
		}
		if i > 0 && unicodeValue <= previousUnicode {
			return nil, errors.New("cmap format 14 non-default UVS mappings overlap or are unsorted")
		}
		previousUnicode = unicodeValue

		glyphID, err := readUint16(s, mappingOffset+3)
		if err != nil {
			return nil, err
		}
		mappings[i] = CMapNonDefaultUVSMapping{
			UnicodeValue: unicodeValue,
			GlyphID:      glyphID,
		}
	}
	return mappings, nil
}

func checkedCMap14SubtableOffset(cmapOffset int64, cmapLength uint32, tableOffset uint32, minLength uint32, name string) (int64, uint32, error) {
	if tableOffset > cmapLength || cmapLength-tableOffset < minLength {
		return 0, 0, fmt.Errorf("%s too short", name)
	}
	return cmapOffset + int64(tableOffset), cmapLength - tableOffset, nil
}

func checkCMapSubtableLength(s api.Stream, offset int64, length uint32, minLength uint32, name string) error {
	if length < minLength {
		return fmt.Errorf("%s too short", name)
	}
	end := offset + int64(length)
	if offset < 0 || end < offset || s.Size() < end {
		return fmt.Errorf("%s too short", name)
	}
	return nil
}

func checkTableRange(s api.Stream, offset int64, length int64, name string) error {
	if offset < 0 || length < 0 || offset > s.Size() || s.Size()-offset < length {
		return fmt.Errorf("%s too short", name)
	}
	return nil
}

func cmapItemsFit(length uint32, headerSize uint32, itemSize uint32, count uint32) bool {
	if length < headerSize {
		return false
	}
	return uint64(count)*uint64(itemSize) <= uint64(length-headerSize)
}

func cmapCountToInt(count uint32) (int, error) {
	if uint64(count) > uint64(int(^uint(0)>>1)) {
		return 0, errors.New("cmap subtable item count too large")
	}
	return int(count), nil
}

func readUint24(s api.Stream, off int64) (uint32, error) {
	var buf [3]byte
	if err := readExactAt(s, buf[:], off); err != nil {
		return 0, err
	}
	return uint32(buf[0])<<16 | uint32(buf[1])<<8 | uint32(buf[2]), nil
}
