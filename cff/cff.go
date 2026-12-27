package cff

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"sync"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

const (
	maxCFFVariationStoreEntries  uint64 = 1 << 20
	maxCFFVariationAxes          uint64 = 256
	maxCFFVariationRegionIndexes uint64 = 512
	maxCFFFDArrayCount                  = 4096
	maxCFFPrivateTotalBytes      int64  = 16 << 20
)

// Index represents a CFF INDEX structure.
type Index struct {
	Count   uint16
	OffSize uint8
	Offsets []uint32
	Data    []byte
}

// Get returns the i-th object in the INDEX.
func (idx *Index) Get(i int) ([]byte, error) {
	if i < 0 || i >= int(idx.Count) || i+1 >= len(idx.Offsets) {
		return nil, errors.New("index out of range")
	}
	if idx.Offsets[i] == 0 || idx.Offsets[i+1] == 0 {
		return nil, errors.New("invalid offset in index")
	}
	start := idx.Offsets[i] - 1
	end := idx.Offsets[i+1] - 1
	if start > end || end > uint32(len(idx.Data)) {
		return nil, errors.New("invalid offset in index")
	}
	return idx.Data[start:end], nil
}

// CFF represents the Compact Font Format table.
type CFF struct {
	Major   uint8
	Minor   uint8
	HdrSize uint8
	OffSize uint8 // Absolute offset size

	TopDictSize uint16

	NameIndex        Index
	TopDictIndex     Index
	StringIndex      Index
	GlobalSubrIndex  Index
	CharStringsIndex Index
	LocalSubrIndex   Index
	FDArrayIndex     Index

	TopDict   map[int][]float64
	FontDicts []FontDict
	FDSelect  *FDSelect

	UnitsPerEm       uint16
	FontBBox         [4]float64
	HasFontBBox      bool
	Charset          []string
	Encoding         [256]string
	GlyphIndexByCode map[int]int
	GlyphNameByCode  map[int]string
	GlyphIndexByName map[string]int

	VariationStore *VariationStore
	Stream         api.Stream

	varMu              sync.RWMutex
	variationCoords    []float64
	variationCoordsSet bool
	stringPool         string
	stringPoolPtr      *byte
}

// FontDict represents a CFF/CFF2 Font DICT and its corresponding Private DICT.
type FontDict struct {
	Dict        map[int][]float64
	PrivateDict PrivateDict
}

// PrivateDict stores the subset of Private DICT data needed by the CFF loader.
type PrivateDict struct {
	Dict           map[int][]float64
	LocalSubrIndex Index
	VSIndex        int
	rawData        []byte
}

// VariationRegionAxis stores one axis coordinate triple for a variation region.
type VariationRegionAxis struct {
	Start float64
	Peak  float64
	End   float64
}

// VariationRegion stores the per-axis support for one variation region.
type VariationRegion struct {
	Axes []VariationRegionAxis
}

// ItemVariationData stores a parsed ItemVariationData subtable.
type ItemVariationData struct {
	ItemCount      uint16
	LongWords      bool
	WordDeltaCount uint16
	RegionIndexes  []uint16
	DeltaSets      [][]int32
}

// VariationStore stores the CFF2 VariationStore wrapper and parsed
// ItemVariationStore data needed for blend-vector calculation.
type VariationStore struct {
	Offset      int64
	Length      uint16
	Data        []byte
	AxisCount   uint16
	RegionCount uint16

	Regions                   []VariationRegion
	ItemVariationData         []ItemVariationData
	ItemVariationRegionCounts []uint16
}

// ActiveRegionCount returns the number of blend deltas selected by vsindex.
func (vs *VariationStore) ActiveRegionCount(index int) (int, bool) {
	if vs == nil || index < 0 {
		return 0, false
	}
	if index < len(vs.ItemVariationData) {
		return len(vs.ItemVariationData[index].RegionIndexes), true
	}
	if index >= len(vs.ItemVariationRegionCounts) {
		return 0, false
	}
	return int(vs.ItemVariationRegionCounts[index]), true
}

// RegionScalar returns the scalar for a global region at normalized coordinates.
func (vs *VariationStore) RegionScalar(regionIndex int, coords []float64) (float64, bool) {
	if vs == nil || regionIndex < 0 || regionIndex >= len(vs.Regions) {
		return 0, false
	}
	return variationRegionScalar(vs.Regions[regionIndex], coords), true
}

// BlendVector returns the vsindex-selected blend vector at normalized coordinates.
func (vs *VariationStore) BlendVector(index int, coords []float64) ([]float64, bool) {
	if vs == nil || index < 0 {
		return nil, false
	}
	if index >= len(vs.ItemVariationData) {
		k, ok := vs.ActiveRegionCount(index)
		if !ok {
			return nil, false
		}
		return make([]float64, k), true
	}

	data := vs.ItemVariationData[index]
	if len(data.RegionIndexes) > 0 && len(vs.Regions) == 0 {
		return nil, false
	}
	vector := make([]float64, len(data.RegionIndexes))
	var seen map[uint16]float64
	if len(data.RegionIndexes) > 1 {
		seen = make(map[uint16]float64, min(len(data.RegionIndexes), len(vs.Regions)))
	}
	for i, regionIndex := range data.RegionIndexes {
		if seen != nil {
			if scalar, ok := seen[regionIndex]; ok {
				vector[i] = scalar
				continue
			}
		}
		scalar, ok := vs.RegionScalar(int(regionIndex), coords)
		if !ok {
			return nil, false
		}
		if seen != nil {
			seen[regionIndex] = scalar
		}
		vector[i] = scalar
	}
	return vector, true
}

type regionIndexesKey struct {
	ptr    *uint16
	length int
}

type blendVectorCache struct {
	varStore       *VariationStore
	coords         []float64
	regionScalars  map[uint16]float64
	vectors        map[int][]float64
	vectorsBySlice map[regionIndexesKey][]float64
}

func newBlendVectorCache(vs *VariationStore, coords []float64) *blendVectorCache {
	return &blendVectorCache{
		varStore: vs,
		coords:   coords,
	}
}

func (bc *blendVectorCache) blendVector(index int, charge func(int) error) ([]float64, error) {
	if bc == nil || bc.varStore == nil || index < 0 {
		return nil, fmt.Errorf("variation store index %d out of range in blend", index)
	}
	if bc.vectors != nil {
		if vector, ok := bc.vectors[index]; ok {
			return vector, nil
		}
	}

	vs := bc.varStore
	if index >= len(vs.ItemVariationData) {
		k, ok := vs.ActiveRegionCount(index)
		if !ok {
			return nil, fmt.Errorf("variation store index %d out of range in blend", index)
		}
		if charge != nil {
			if err := charge(k); err != nil {
				return nil, err
			}
		}
		vector := make([]float64, k)
		if bc.vectors == nil {
			bc.vectors = make(map[int][]float64)
		}
		bc.vectors[index] = vector
		return vector, nil
	}

	data := vs.ItemVariationData[index]
	k := len(data.RegionIndexes)
	var sliceKey regionIndexesKey
	if k > 0 {
		sliceKey = regionIndexesKey{ptr: &data.RegionIndexes[0], length: k}
		if bc.vectorsBySlice != nil {
			if vector, ok := bc.vectorsBySlice[sliceKey]; ok {
				if bc.vectors == nil {
					bc.vectors = make(map[int][]float64)
				}
				bc.vectors[index] = vector
				return vector, nil
			}
		}
	}

	if charge != nil {
		if err := charge(k); err != nil {
			return nil, err
		}
	}

	vector := make([]float64, k)
	for i, regionIndex := range data.RegionIndexes {
		if bc.regionScalars != nil {
			if scalar, ok := bc.regionScalars[regionIndex]; ok {
				vector[i] = scalar
				continue
			}
		}
		if int(regionIndex) >= len(vs.Regions) {
			clear(vector)
			break
		}
		if charge != nil {
			cost := len(vs.Regions[regionIndex].Axes)
			if cost < 1 {
				cost = 1
			}
			if err := charge(cost); err != nil {
				return nil, err
			}
		}
		scalar := variationRegionScalar(vs.Regions[regionIndex], bc.coords)
		if bc.regionScalars == nil {
			bc.regionScalars = make(map[uint16]float64, min(k, len(vs.Regions)))
		}
		bc.regionScalars[regionIndex] = scalar
		vector[i] = scalar
	}

	if bc.vectors == nil {
		bc.vectors = make(map[int][]float64)
	}
	bc.vectors[index] = vector
	if k > 0 {
		if bc.vectorsBySlice == nil {
			bc.vectorsBySlice = make(map[regionIndexesKey][]float64)
		}
		bc.vectorsBySlice[sliceKey] = vector
	}
	return vector, nil
}

// FDSelect maps glyph IDs to CFF/CFF2 Font DICT indices.
type FDSelect struct {
	Format  uint8
	GlyphFD []uint16
}

// FDIndex returns the Font DICT index for glyphIndex.
func (s *FDSelect) FDIndex(glyphIndex int) (int, error) {
	if s == nil {
		return 0, nil
	}
	if glyphIndex < 0 || glyphIndex >= len(s.GlyphFD) {
		return 0, errors.New("glyph index out of range in FDSelect")
	}
	return int(s.GlyphFD[glyphIndex]), nil
}

const (
	opFontBBox       = 5
	opCharset        = 15
	opEncoding       = 16
	opCharStrings    = 17
	opPrivate        = 18
	opLocalSubrs     = 19
	opVariationStore = 24
	opROS            = 12<<8 | 30
	opFDArray        = 12<<8 | 36
	opFDSelect       = 12<<8 | 37
	opPrivateVSIndex = 22
)

// ParseCFF parses the CFF table from the given stream and offset.
func ParseCFF(stream api.Stream, offset int64) (*CFF, error) {
	cff := &CFF{Stream: stream}

	// Read Header
	major, err := readByte(stream, offset)
	if err != nil {
		return nil, err
	}
	minor, err := readByte(stream, offset+1)
	if err != nil {
		return nil, err
	}
	hdrSize, err := readByte(stream, offset+2)
	if err != nil {
		return nil, err
	}

	cff.Major = major
	cff.Minor = minor
	cff.HdrSize = hdrSize

	if major == 2 {
		return parseCFF2(stream, offset, cff)
	}

	if hdrSize < 4 {
		return nil, fmt.Errorf("invalid CFF header size %d", hdrSize)
	}
	offSize, err := readByte(stream, offset+3)
	if err != nil {
		return nil, err
	}
	cff.OffSize = offSize

	curr, err := addOffset(offset, int64(hdrSize))
	if err != nil {
		return nil, err
	}

	// Name INDEX
	nameIndex, next, err := parseIndex(stream, curr)
	if err != nil {
		return nil, fmt.Errorf("failed to parse Name INDEX: %v", err)
	}
	cff.NameIndex = *nameIndex
	curr = next

	// Top DICT INDEX
	topDictIndex, next, err := parseIndex(stream, curr)
	if err != nil {
		return nil, fmt.Errorf("failed to parse Top DICT INDEX: %v", err)
	}
	cff.TopDictIndex = *topDictIndex
	curr = next

	// String INDEX
	stringIndex, next, err := parseIndex(stream, curr)
	if err != nil {
		return nil, fmt.Errorf("failed to parse String INDEX: %v", err)
	}
	cff.StringIndex = *stringIndex
	cff.initStringPool()
	curr = next

	// Global Subr INDEX
	globalSubrIndex, _, err := parseIndex(stream, curr)
	if err != nil {
		return nil, fmt.Errorf("failed to parse Global Subr INDEX: %v", err)
	}
	cff.GlobalSubrIndex = *globalSubrIndex

	// Parse the first Top DICT
	if cff.TopDictIndex.Count > 0 {
		data, err := cff.TopDictIndex.Get(0)
		if err != nil {
			return nil, fmt.Errorf("failed to get first Top DICT: %v", err)
		}
		topDict, err := ParseDict(data)
		if err != nil {
			return nil, fmt.Errorf("failed to parse Top DICT: %v", err)
		}
		cff.TopDict = topDict

		// Parse CharStrings INDEX
		if csOff, ok := topDict[opCharStrings]; ok && len(csOff) > 0 {
			charStringsOffset, err := dictUint(csOff, 0, "CharStrings")
			if err != nil {
				return nil, err
			}
			charStringsAbs, err := addOffset(offset, charStringsOffset)
			if err != nil {
				return nil, err
			}
			csIdx, _, err := parseIndex(stream, charStringsAbs)
			if err != nil {
				return nil, fmt.Errorf("failed to parse CharStrings INDEX: %v", err)
			}
			cff.CharStringsIndex = *csIdx
		}

		// Parse Private DICT and Local Subrs (Simplified)
		if fdArrayOps, ok := topDict[opFDArray]; ok && len(fdArrayOps) > 0 {
			if err := cff.parseCFF1FDArrayAndSelect(stream, offset, topDict); err != nil {
				return nil, err
			}
		} else if priv, ok := topDict[opPrivate]; ok && len(priv) >= 2 {
			cache := newPrivateDictCache()
			privateDict, err := parsePrivateDictCached(stream, offset, priv, 2, nil, cache)
			if err != nil {
				return nil, err
			}
			cff.LocalSubrIndex = privateDict.LocalSubrIndex
			cff.FontDicts = []FontDict{{PrivateDict: privateDict}}
		}

		if err := cff.parseCFF1Metadata(stream, offset, topDict); err != nil {
			return nil, err
		}
	}

	return cff, nil
}

func (c *CFF) parseCFF1FDArrayAndSelect(stream api.Stream, offset int64, topDict map[int][]float64) error {
	fdArrayOffset, err := requiredDictUint(topDict, opFDArray, "CFF FDArray")
	if err != nil {
		return err
	}
	fdArrayAbs, err := addOffset(offset, fdArrayOffset)
	if err != nil {
		return err
	}
	fdArray, _, err := parseIndex(stream, fdArrayAbs)
	if err != nil {
		return fmt.Errorf("failed to parse CFF FDArray INDEX: %v", err)
	}
	if fdArray.Count == 0 {
		return errors.New("CFF FDArray INDEX is empty")
	}
	if int(fdArray.Count) > maxCFFFDArrayCount {
		return fmt.Errorf("CFF FDArray count %d exceeds maximum %d", fdArray.Count, maxCFFFDArrayCount)
	}
	c.FDArrayIndex = *fdArray
	c.FontDicts = make([]FontDict, fdArray.Count)
	cache := newPrivateDictCache()
	for i := 0; i < int(fdArray.Count); i++ {
		fdData, err := fdArray.Get(i)
		if err != nil {
			return fmt.Errorf("failed to get CFF Font DICT %d: %v", i, err)
		}
		fdDict, err := parseDictWithBudget(fdData, nil, nil, &cache.dictOps)
		if err != nil {
			return fmt.Errorf("failed to parse CFF Font DICT %d: %v", i, err)
		}
		fontDict := FontDict{Dict: fdDict}
		if priv, ok := fdDict[opPrivate]; ok && len(priv) >= 2 {
			privateDict, err := parsePrivateDictCached(stream, offset, priv, 2, nil, cache)
			if err != nil {
				return fmt.Errorf("failed to parse CFF Private DICT %d: %v", i, err)
			}
			fontDict.PrivateDict = privateDict
		}
		c.FontDicts[i] = fontDict
	}

	if fdSelectOps, ok := topDict[opFDSelect]; ok && len(fdSelectOps) > 0 {
		fdSelectOffset, err := dictUint(fdSelectOps, 0, "CFF FDSelect")
		if err != nil {
			return err
		}
		fdSelectAbs, err := addOffset(offset, fdSelectOffset)
		if err != nil {
			return err
		}
		fdSelect, err := parseFDSelect(stream, fdSelectAbs, int(c.CharStringsIndex.Count), int(c.FDArrayIndex.Count))
		if err != nil {
			return fmt.Errorf("failed to parse CFF FDSelect: %v", err)
		}
		c.FDSelect = fdSelect
	} else if c.FDArrayIndex.Count > 1 {
		return errors.New("CFF FDSelect missing for multiple Font DICTs")
	}

	return nil
}

func parseCFF2(stream api.Stream, offset int64, cff *CFF) (*CFF, error) {
	if cff.HdrSize < 5 {
		return nil, fmt.Errorf("invalid CFF2 header size %d", cff.HdrSize)
	}
	topDictSize, err := readUint16(stream, offset+3)
	if err != nil {
		return nil, err
	}
	cff.TopDictSize = topDictSize

	topDictOff, err := addOffset(offset, int64(cff.HdrSize))
	if err != nil {
		return nil, err
	}
	topDictData, err := readData(stream, topDictOff, int64(topDictSize))
	if err != nil {
		return nil, fmt.Errorf("failed to read CFF2 Top DICT: %v", err)
	}
	topDict, err := ParseDict(topDictData)
	if err != nil {
		return nil, fmt.Errorf("failed to parse CFF2 Top DICT: %v", err)
	}
	cff.TopDict = topDict

	globalSubrOffset, err := addOffset(topDictOff, int64(topDictSize))
	if err != nil {
		return nil, err
	}
	globalSubrs, _, err := parseIndex32(stream, globalSubrOffset)
	if err != nil {
		return nil, fmt.Errorf("failed to parse CFF2 Global Subr INDEX: %v", err)
	}
	cff.GlobalSubrIndex = *globalSubrs

	charStringsOffset, err := requiredDictUint(topDict, opCharStrings, "CFF2 CharStrings")
	if err != nil {
		return nil, err
	}
	charStringsAbs, err := addOffset(offset, charStringsOffset)
	if err != nil {
		return nil, err
	}
	charStrings, _, err := parseIndex32(stream, charStringsAbs)
	if err != nil {
		return nil, fmt.Errorf("failed to parse CFF2 CharStrings INDEX: %v", err)
	}
	cff.CharStringsIndex = *charStrings

	if vstore, ok := topDict[opVariationStore]; ok && len(vstore) > 0 {
		vstoreOffset, err := dictUint(vstore, 0, "CFF2 VariationStore")
		if err != nil {
			return nil, err
		}
		vstoreAbs, err := addOffset(offset, vstoreOffset)
		if err != nil {
			return nil, err
		}
		variationStore, err := parseVariationStore(stream, vstoreAbs)
		if err != nil {
			return nil, fmt.Errorf("failed to parse CFF2 VariationStore: %v", err)
		}
		cff.VariationStore = variationStore
	}

	fdArrayOffset, err := requiredDictUint(topDict, opFDArray, "CFF2 FDArray")
	if err != nil {
		return nil, err
	}
	fdArrayAbs, err := addOffset(offset, fdArrayOffset)
	if err != nil {
		return nil, err
	}
	fdArray, _, err := parseIndex32(stream, fdArrayAbs)
	if err != nil {
		return nil, fmt.Errorf("failed to parse CFF2 FDArray INDEX: %v", err)
	}
	cff.FDArrayIndex = *fdArray
	if fdArray.Count == 0 {
		return nil, errors.New("CFF2 FDArray INDEX is empty")
	}
	if int(fdArray.Count) > maxCFFFDArrayCount {
		return nil, fmt.Errorf("CFF2 FDArray count %d exceeds maximum %d", fdArray.Count, maxCFFFDArrayCount)
	}

	cff.FontDicts = make([]FontDict, fdArray.Count)
	cache := newPrivateDictCache()
	for i := 0; i < int(fdArray.Count); i++ {
		fdData, err := fdArray.Get(i)
		if err != nil {
			return nil, fmt.Errorf("failed to get CFF2 Font DICT %d: %v", i, err)
		}
		fdDict, err := parseDictWithBudget(fdData, nil, nil, &cache.dictOps)
		if err != nil {
			return nil, fmt.Errorf("failed to parse CFF2 Font DICT %d: %v", i, err)
		}
		priv, ok := fdDict[opPrivate]
		if !ok {
			return nil, fmt.Errorf("CFF2 Font DICT %d missing Private DICT", i)
		}
		privateDict, err := parsePrivateDictCached(stream, offset, priv, 4, cff.VariationStore, cache)
		if err != nil {
			return nil, fmt.Errorf("failed to parse CFF2 Private DICT %d: %v", i, err)
		}
		cff.FontDicts[i] = FontDict{
			Dict:        fdDict,
			PrivateDict: privateDict,
		}
	}

	if fdSelectOps, ok := topDict[opFDSelect]; ok && len(fdSelectOps) > 0 {
		fdSelectOffset, err := dictUint(fdSelectOps, 0, "CFF2 FDSelect")
		if err != nil {
			return nil, err
		}
		fdSelectAbs, err := addOffset(offset, fdSelectOffset)
		if err != nil {
			return nil, err
		}
		fdSelect, err := parseFDSelect(stream, fdSelectAbs, int(cff.CharStringsIndex.Count), int(cff.FDArrayIndex.Count))
		if err != nil {
			return nil, fmt.Errorf("failed to parse CFF2 FDSelect: %v", err)
		}
		cff.FDSelect = fdSelect
	} else if cff.FDArrayIndex.Count > 1 {
		return nil, errors.New("CFF2 FDSelect missing for multiple Font DICTs")
	}

	cff.variationCoordsSet = true
	return cff, nil
}

type privateDictKey struct {
	offset int64
	size   int64
}

type privateDictRange struct {
	start int64
	end   int64
}

type privateDictCache struct {
	privateDicts map[privateDictKey]PrivateDict
	ranges       []privateDictRange
	localSubrs   map[int64]Index
	blendCache   *blendVectorCache
	totalBytes   int64
	dictOps      int
}

func newPrivateDictCache() *privateDictCache {
	return &privateDictCache{
		privateDicts: make(map[privateDictKey]PrivateDict),
		localSubrs:   make(map[int64]Index),
		dictOps:      maxCFFDictOps,
	}
}

func (pc *privateDictCache) reserve(n int64) error {
	if n < 0 || n > maxCFFPrivateTotalBytes-pc.totalBytes {
		return fmt.Errorf("CFF Private DICT and Local Subr data exceeds maximum size %d", maxCFFPrivateTotalBytes)
	}
	pc.totalBytes += n
	return nil
}

func (pc *privateDictCache) checkAndAddRange(start, end int64) error {
	idx := sort.Search(len(pc.ranges), func(i int) bool {
		return pc.ranges[i].end > start
	})
	if idx < len(pc.ranges) && pc.ranges[idx].start < end {
		return fmt.Errorf("overlapping CFF Private DICT ranges [%d, %d) and [%d, %d)", start, end, pc.ranges[idx].start, pc.ranges[idx].end)
	}
	pc.ranges = append(pc.ranges, privateDictRange{})
	copy(pc.ranges[idx+1:], pc.ranges[idx:])
	pc.ranges[idx] = privateDictRange{start: start, end: end}
	return nil
}

func dictHeapBytes(dict map[int][]float64) int64 {
	var total int64
	for _, vals := range dict {
		total += 32 + int64(len(vals))*8
	}
	return total
}

func addOffset(base, delta int64) (int64, error) {
	if base < 0 || delta < 0 || delta > math.MaxInt64-base {
		return 0, errors.New("CFF offset overflow")
	}
	return base + delta, nil
}

func parsePrivateDict(stream api.Stream, tableOffset int64, operands []float64, indexCountSize int, varStore *VariationStore) (PrivateDict, error) {
	return parsePrivateDictCached(stream, tableOffset, operands, indexCountSize, varStore, newPrivateDictCache())
}

func parsePrivateDictCached(stream api.Stream, tableOffset int64, operands []float64, indexCountSize int, varStore *VariationStore, cache *privateDictCache) (PrivateDict, error) {
	privSize, err := dictUint(operands, 0, "Private DICT size")
	if err != nil {
		return PrivateDict{}, err
	}
	privOff, err := dictUint(operands, 1, "Private DICT offset")
	if err != nil {
		return PrivateDict{}, err
	}
	privateDict := PrivateDict{VSIndex: 0}
	if privSize == 0 {
		privateDict.Dict = map[int][]float64{}
		return privateDict, nil
	}
	absPrivOff, err := addOffset(tableOffset, privOff)
	if err != nil {
		return PrivateDict{}, err
	}
	absPrivEnd, err := addOffset(absPrivOff, privSize)
	if err != nil {
		return PrivateDict{}, err
	}
	key := privateDictKey{offset: absPrivOff, size: privSize}
	var opsBudget *int
	var blendCache *blendVectorCache
	if cache != nil {
		if cached, ok := cache.privateDicts[key]; ok {
			return cached, nil
		}
		if err := cache.checkAndAddRange(absPrivOff, absPrivEnd); err != nil {
			return PrivateDict{}, err
		}
		if err := cache.reserve(privSize); err != nil {
			return PrivateDict{}, err
		}
		opsBudget = &cache.dictOps
		if varStore != nil {
			if cache.blendCache == nil || cache.blendCache.varStore != varStore {
				cache.blendCache = newBlendVectorCache(varStore, nil)
			}
			blendCache = cache.blendCache
		}
	}

	privData, err := readData(stream, absPrivOff, privSize)
	if err != nil {
		return PrivateDict{}, fmt.Errorf("failed to read Private DICT: %v", err)
	}
	privDict, err := parseDictWithBudgetAndCache(privData, varStore, nil, opsBudget, blendCache)
	if err != nil {
		return PrivateDict{}, fmt.Errorf("failed to parse Private DICT: %v", err)
	}
	if cache != nil {
		if err := cache.reserve(dictHeapBytes(privDict)); err != nil {
			return PrivateDict{}, err
		}
	}
	privateDict.Dict = privDict
	if varStore != nil {
		privateDict.rawData = privData
	}

	if vsIndex, ok := privDict[opPrivateVSIndex]; ok && len(vsIndex) > 0 {
		v, err := dictUint(vsIndex, 0, "Private DICT vsindex")
		if err != nil {
			return PrivateDict{}, err
		}
		if v > math.MaxInt {
			return PrivateDict{}, fmt.Errorf("Private DICT vsindex out of range")
		}
		privateDict.VSIndex = int(v)
	}

	if subrsOff, ok := privDict[opLocalSubrs]; ok && len(subrsOff) > 0 {
		localSubrOffset, err := dictUint(subrsOff, 0, "Local Subr INDEX")
		if err != nil {
			return PrivateDict{}, err
		}
		subrAbsOff, err := addOffset(absPrivOff, localSubrOffset)
		if err != nil {
			return PrivateDict{}, err
		}
		if cache != nil {
			if cachedSubrs, ok := cache.localSubrs[subrAbsOff]; ok {
				privateDict.LocalSubrIndex = cachedSubrs
			} else {
				remainingBytes := maxCFFPrivateTotalBytes - cache.totalBytes
				lsIdx, _, err := parseIndexWithCountSizeMaxBytes(stream, subrAbsOff, indexCountSize, remainingBytes)
				if err != nil {
					return PrivateDict{}, fmt.Errorf("failed to parse Local Subr INDEX: %v", err)
				}
				subrBytes := int64(len(lsIdx.Data)) + int64(len(lsIdx.Offsets))*4
				if err := cache.reserve(subrBytes); err != nil {
					return PrivateDict{}, err
				}
				cache.localSubrs[subrAbsOff] = *lsIdx
				privateDict.LocalSubrIndex = *lsIdx
			}
		} else {
			lsIdx, _, err := parseIndexWithCountSizeMaxBytes(stream, subrAbsOff, indexCountSize, maxCFFPrivateTotalBytes)
			if err != nil {
				return PrivateDict{}, fmt.Errorf("failed to parse Local Subr INDEX: %v", err)
			}
			privateDict.LocalSubrIndex = *lsIdx
		}
	}

	if cache != nil {
		cache.privateDicts[key] = privateDict
	}
	return privateDict, nil
}

type rawSliceKey struct {
	ptr    *byte
	length int
}

func sanitizeVariationCoord(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

func variationCoordsEqualSanitized(stored, incoming []float64) bool {
	if len(stored) != len(incoming) {
		return false
	}
	for i := range stored {
		if stored[i] != sanitizeVariationCoord(incoming[i]) {
			return false
		}
	}
	return true
}

func variationCoordsEquivalent(a, b []float64) bool {
	n := max(len(a), len(b))
	for i := 0; i < n; i++ {
		var va, vb float64
		if i < len(a) {
			va = sanitizeVariationCoord(a[i])
		}
		if i < len(b) {
			vb = sanitizeVariationCoord(b[i])
		}
		if va != vb {
			return false
		}
	}
	return true
}

// SetVariationCoordinates sets normalized variation coordinates for CFF2 glyph loading.
func (c *CFF) SetVariationCoordinates(coords []float64) {
	if c == nil {
		return
	}
	c.varMu.Lock()
	defer c.varMu.Unlock()
	if c.variationCoordsSet && variationCoordsEqualSanitized(c.variationCoords, coords) {
		return
	}
	skipReparse := c.variationCoordsSet && variationCoordsEquivalent(c.variationCoords, coords)
	var nextCoords []float64
	if len(coords) > 0 {
		nextCoords = make([]float64, len(coords))
		for i, v := range coords {
			nextCoords[i] = sanitizeVariationCoord(v)
		}
	}
	c.variationCoords = nextCoords
	c.variationCoordsSet = true
	if skipReparse {
		return
	}
	if c.Major == 2 && c.VariationStore != nil {
		var reparsed map[rawSliceKey]map[int][]float64
		if len(c.FontDicts) > 1 {
			reparsed = make(map[rawSliceKey]map[int][]float64)
		}
		blendCache := newBlendVectorCache(c.VariationStore, nextCoords)
		opsBudget := maxCFFDictOps
		for i := range c.FontDicts {
			raw := c.FontDicts[i].PrivateDict.rawData
			if len(raw) == 0 {
				continue
			}
			key := rawSliceKey{ptr: &raw[0], length: len(raw)}
			if reparsed != nil {
				if cached, ok := reparsed[key]; ok {
					c.FontDicts[i].PrivateDict.Dict = cached
					continue
				}
			}
			if updated, err := parseDictWithBudgetAndCache(raw, c.VariationStore, nextCoords, &opsBudget, blendCache); err == nil {
				c.FontDicts[i].PrivateDict.Dict = updated
				if reparsed != nil {
					reparsed[key] = updated
				}
			} else if opsBudget == 0 {
				break
			}
		}
	}
}

// VariationCoordinates returns the normalized variation coordinates used by LoadGlyphOutline.
func (c *CFF) VariationCoordinates() []float64 {
	if c == nil {
		return nil
	}
	c.varMu.RLock()
	coords := append([]float64(nil), c.variationCoords...)
	c.varMu.RUnlock()
	return coords
}

// LoadGlyphOutlineAt loads a glyph outline at normalized variation coordinates.
func (c *CFF) LoadGlyphOutlineAt(glyphIndex int, coords []float64) (*core.Outline, error) {
	outline, _, err := c.loadGlyphOutlineWithHints(glyphIndex, coords)
	return outline, err
}

// LoadGlyphOutlineWithHintsAt loads a glyph outline together with decoded
// Type 2 horizontal stem hints and hintmasks.
func (c *CFF) LoadGlyphOutlineWithHintsAt(glyphIndex int, coords []float64) (*core.Outline, GlyphHints, error) {
	return c.loadGlyphOutlineWithHints(glyphIndex, coords)
}

func (c *CFF) LoadGlyphOutline(glyphIndex int) (*core.Outline, error) {
	c.varMu.RLock()
	coords := c.variationCoords
	c.varMu.RUnlock()
	outline, _, err := c.loadGlyphOutlineWithHints(glyphIndex, coords)
	return outline, err
}

func (c *CFF) loadGlyphOutlineWithHints(glyphIndex int, variationCoords []float64) (*core.Outline, GlyphHints, error) {
	data, err := c.CharStringsIndex.Get(glyphIndex)
	if err != nil {
		return nil, GlyphHints{}, err
	}

	localSubrs := &c.LocalSubrIndex
	opts := charStringDecodeOptions{
		globalSubrs: &c.GlobalSubrIndex,
		localSubrs:  localSubrs,
	}
	if c.Major == 2 {
		opts.maxStack = maxCFF2ArgumentStack
		fdIndex := 0
		if c.FDSelect != nil {
			fdIndex, err = c.FDSelect.FDIndex(glyphIndex)
			if err != nil {
				return nil, GlyphHints{}, err
			}
		}
		c.varMu.RLock()
		if fdIndex < 0 || fdIndex >= len(c.FontDicts) {
			c.varMu.RUnlock()
			return nil, GlyphHints{}, fmt.Errorf("CFF2 FD index %d out of range", fdIndex)
		}
		privateDict := &c.FontDicts[fdIndex].PrivateDict
		subrsCopy := privateDict.LocalSubrIndex
		opts.localSubrs = &subrsCopy
		opts.defaultVSIndex = privateDict.VSIndex
		opts.variationStore = c.VariationStore
		opts.variationCoords = variationCoords
		c.varMu.RUnlock()
	} else if c.FDArrayIndex.Count > 0 {
		fdIndex := 0
		if c.FDSelect != nil {
			fdIndex, err = c.FDSelect.FDIndex(glyphIndex)
			if err != nil {
				return nil, GlyphHints{}, err
			}
		}
		if fdIndex < 0 || fdIndex >= len(c.FontDicts) {
			return nil, GlyphHints{}, fmt.Errorf("CFF FD index %d out of range", fdIndex)
		}
		opts.localSubrs = &c.FontDicts[fdIndex].PrivateDict.LocalSubrIndex
	}

	result, err := decodeCharString(data, opts)
	if err != nil {
		return nil, GlyphHints{}, err
	}
	return result.outline, result.hints, nil
}

func parseIndex(stream api.Stream, offset int64) (*Index, int64, error) {
	return parseIndexWithCountSize(stream, offset, 2)
}

func parseIndex32(stream api.Stream, offset int64) (*Index, int64, error) {
	return parseIndexWithCountSize(stream, offset, 4)
}

func parseIndexWithCountSize(stream api.Stream, offset int64, countSize int) (*Index, int64, error) {
	return parseIndexWithCountSizeMaxBytes(stream, offset, countSize, -1)
}

func parseIndexWithCountSizeMaxBytes(stream api.Stream, offset int64, countSize int, maxBytes int64) (*Index, int64, error) {
	var count uint32
	var err error
	switch countSize {
	case 2:
		var c uint16
		c, err = readUint16(stream, offset)
		count = uint32(c)
	case 4:
		count, err = readUint32(stream, offset)
	default:
		return nil, 0, fmt.Errorf("invalid INDEX count size %d", countSize)
	}
	if err != nil {
		return nil, 0, err
	}

	if count == 0 {
		next, err := addOffset(offset, int64(countSize))
		if err != nil {
			return nil, 0, err
		}
		return &Index{Count: 0}, next, nil
	}
	if count > uint32(^uint16(0)) {
		return nil, 0, fmt.Errorf("INDEX count %d exceeds supported maximum", count)
	}

	offSizeOff, err := addOffset(offset, int64(countSize))
	if err != nil {
		return nil, 0, err
	}
	offSize, err := readByte(stream, offSizeOff)
	if err != nil {
		return nil, 0, err
	}

	if offSize < 1 || offSize > 4 {
		return nil, 0, fmt.Errorf("invalid offSize %d in INDEX", offSize)
	}

	offsetsStart, err := addOffset(offSizeOff, 1)
	if err != nil {
		return nil, 0, err
	}
	offsetsTableBytes := int64(count+1) * int64(offSize)
	dataOffset, err := addOffset(offsetsStart, offsetsTableBytes)
	if err != nil {
		return nil, 0, err
	}
	if dataOffset > stream.Size() {
		return nil, 0, io.ErrUnexpectedEOF
	}
	offsetsMemBytes := int64(count+1) * 4
	if maxBytes >= 0 && offsetsMemBytes > maxBytes {
		return nil, 0, fmt.Errorf("CFF INDEX offsets size %d exceeds maximum size %d", offsetsMemBytes, maxBytes)
	}

	offsets := make([]uint32, int(count)+1)
	for i := 0; i <= int(count); i++ {
		off, err := readOffset(stream, offsetsStart+int64(i)*int64(offSize), offSize)
		if err != nil {
			return nil, 0, err
		}
		if off == 0 {
			return nil, 0, fmt.Errorf("invalid zero offset %d in INDEX", i)
		}
		if i > 0 && off < offsets[i-1] {
			return nil, 0, fmt.Errorf("non-monotonic offset %d in INDEX", i)
		}
		offsets[i] = off
	}

	dataSize := int64(offsets[count] - 1)
	if maxBytes >= 0 && (dataSize > maxBytes || offsetsMemBytes > maxBytes-dataSize) {
		return nil, 0, fmt.Errorf("CFF INDEX size exceeds maximum size %d", maxBytes)
	}
	nextOffset, err := addOffset(dataOffset, dataSize)
	if err != nil {
		return nil, 0, err
	}
	data, err := readData(stream, dataOffset, dataSize)
	if err != nil {
		return nil, 0, err
	}

	return &Index{
		Count:   uint16(count),
		OffSize: offSize,
		Offsets: offsets,
		Data:    data,
	}, nextOffset, nil
}

func requiredDictUint(dict map[int][]float64, op int, name string) (int64, error) {
	operands, ok := dict[op]
	if !ok || len(operands) == 0 {
		return 0, fmt.Errorf("%s offset missing", name)
	}
	return dictUint(operands, 0, name)
}

func dictUint(operands []float64, index int, name string) (int64, error) {
	if index < 0 || index >= len(operands) {
		return 0, fmt.Errorf("%s operand %d missing", name, index)
	}
	v := operands[index]
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v >= float64(math.MaxInt64) {
		return 0, fmt.Errorf("%s out of range", name)
	}
	iv := int64(v)
	if float64(iv) != v {
		return 0, fmt.Errorf("%s must be an integer", name)
	}
	return iv, nil
}

func parseVariationStore(stream api.Stream, offset int64) (*VariationStore, error) {
	length, err := readUint16(stream, offset)
	if err != nil {
		return nil, err
	}
	data, err := readData(stream, offset+2, int64(length))
	if err != nil {
		return nil, err
	}

	vs := &VariationStore{
		Offset: offset,
		Length: length,
		Data:   data,
	}
	if err := parseItemVariationStore(vs); err != nil {
		return nil, err
	}
	return vs, nil
}

func parseItemVariationStore(vs *VariationStore) error {
	data := vs.Data
	dataLen := uint64(len(data))
	if dataLen < 8 {
		return io.ErrUnexpectedEOF
	}
	format := binary.BigEndian.Uint16(data[0:2])
	if format != 1 {
		return fmt.Errorf("unsupported ItemVariationStore format %d", format)
	}
	regionListOffset := uint64(binary.BigEndian.Uint32(data[2:6]))
	itemVariationDataCount := uint64(binary.BigEndian.Uint16(data[6:8]))
	itemOffsetsEnd := uint64(8) + itemVariationDataCount*4
	if itemOffsetsEnd > dataLen {
		return io.ErrUnexpectedEOF
	}
	if regionListOffset > dataLen || dataLen-regionListOffset < 4 {
		return io.ErrUnexpectedEOF
	}

	regOff := int(regionListOffset)
	axisCount := uint64(binary.BigEndian.Uint16(data[regOff : regOff+2]))
	regionCount := uint64(binary.BigEndian.Uint16(data[regOff+2 : regOff+4]))
	if axisCount > maxCFFVariationAxes {
		return fmt.Errorf("VariationStore axis count %d exceeds maximum %d", axisCount, maxCFFVariationAxes)
	}
	regionBytes := axisCount * regionCount * 6
	if regionBytes > dataLen-regionListOffset-4 {
		return io.ErrUnexpectedEOF
	}

	regionEntries := uint64(1) + regionCount + axisCount*regionCount
	if regionEntries > maxCFFVariationStoreEntries {
		return fmt.Errorf("VariationStore region list exceeds maximum size")
	}
	totalEntries := regionEntries
	if itemVariationDataCount > maxCFFVariationStoreEntries-totalEntries {
		return fmt.Errorf("VariationStore item list exceeds maximum size")
	}
	totalEntries += itemVariationDataCount

	vs.AxisCount = uint16(axisCount)
	vs.RegionCount = uint16(regionCount)
	vs.Regions = nil
	if regionCount > 0 && axisCount > 0 {
		vs.Regions = make([]VariationRegion, int(regionCount))
		p := regOff + 4
		for i := 0; i < int(regionCount); i++ {
			region := VariationRegion{Axes: make([]VariationRegionAxis, int(axisCount))}
			for j := 0; j < int(axisCount); j++ {
				region.Axes[j] = VariationRegionAxis{
					Start: f2Dot14(data[p : p+2]),
					Peak:  f2Dot14(data[p+2 : p+4]),
					End:   f2Dot14(data[p+4 : p+6]),
				}
				p += 6
			}
			vs.Regions[i] = region
		}
	}

	vs.ItemVariationData = make([]ItemVariationData, int(itemVariationDataCount))
	vs.ItemVariationRegionCounts = make([]uint16, int(itemVariationDataCount))
	var parsedCache map[uint64]ItemVariationData
	if itemVariationDataCount > 1 {
		parsedCache = make(map[uint64]ItemVariationData)
	}
	for i := 0; i < int(itemVariationDataCount); i++ {
		itemOffset := uint64(binary.BigEndian.Uint32(data[8+i*4 : 12+i*4]))
		if itemOffset == 0 {
			continue
		}
		if parsedCache != nil {
			if cached, ok := parsedCache[itemOffset]; ok {
				vs.ItemVariationData[i] = cached
				vs.ItemVariationRegionCounts[i] = uint16(len(cached.RegionIndexes))
				continue
			}
		}
		if itemOffset > dataLen || dataLen-itemOffset < 6 {
			return io.ErrUnexpectedEOF
		}
		itemData, entries, err := parseItemVariationData(data[int(itemOffset):], regionCount, maxCFFVariationStoreEntries-totalEntries)
		if err != nil {
			return fmt.Errorf("failed to parse ItemVariationData %d: %v", i, err)
		}
		totalEntries += entries
		if parsedCache != nil {
			parsedCache[itemOffset] = itemData
		}
		vs.ItemVariationData[i] = itemData
		vs.ItemVariationRegionCounts[i] = uint16(len(itemData.RegionIndexes))
	}
	return nil
}

func parseItemVariationData(data []byte, regionCount uint64, remainingBudget uint64) (ItemVariationData, uint64, error) {
	dataLen := uint64(len(data))
	if dataLen < 6 {
		return ItemVariationData{}, 0, io.ErrUnexpectedEOF
	}
	itemCount := uint64(binary.BigEndian.Uint16(data[0:2]))
	wordDeltaPacked := binary.BigEndian.Uint16(data[2:4])
	regionIndexCount := uint64(binary.BigEndian.Uint16(data[4:6]))
	if regionIndexCount > maxCFFVariationRegionIndexes {
		return ItemVariationData{}, 0, fmt.Errorf("VariationStore region index count %d exceeds maximum %d", regionIndexCount, maxCFFVariationRegionIndexes)
	}
	longWords := wordDeltaPacked&0x8000 != 0
	wordDeltaCount := uint64(wordDeltaPacked & 0x7fff)
	if wordDeltaCount > regionIndexCount {
		return ItemVariationData{}, 0, fmt.Errorf("wordDeltaCount %d exceeds regionIndexCount %d", wordDeltaCount, regionIndexCount)
	}

	regionIndexesEnd := uint64(6) + regionIndexCount*2
	if regionIndexesEnd > dataLen {
		return ItemVariationData{}, 0, io.ErrUnexpectedEOF
	}

	entries := uint64(1) + regionIndexCount + itemCount + itemCount*regionIndexCount
	if entries > remainingBudget {
		return ItemVariationData{}, 0, fmt.Errorf("VariationStore item data exceeds maximum size")
	}

	wordBytes := uint64(2)
	shortBytes := uint64(1)
	if longWords {
		wordBytes = 4
		shortBytes = 2
	}
	rowSize := wordDeltaCount*wordBytes + (regionIndexCount-wordDeltaCount)*shortBytes
	deltaBytes := itemCount * rowSize
	if deltaBytes > dataLen-regionIndexesEnd {
		return ItemVariationData{}, 0, io.ErrUnexpectedEOF
	}

	itemData := ItemVariationData{
		ItemCount:      uint16(itemCount),
		LongWords:      longWords,
		WordDeltaCount: uint16(wordDeltaCount),
	}
	if regionIndexCount > 0 {
		itemData.RegionIndexes = make([]uint16, int(regionIndexCount))
		for j := 0; j < int(regionIndexCount); j++ {
			regionIndex := binary.BigEndian.Uint16(data[6+j*2 : 8+j*2])
			if uint64(regionIndex) >= regionCount {
				return ItemVariationData{}, 0, fmt.Errorf("VariationStore region index %d out of range", regionIndex)
			}
			itemData.RegionIndexes[j] = regionIndex
		}
	}

	if itemCount > 0 && regionIndexCount > 0 {
		p := int(regionIndexesEnd)
		flat := make([]int32, int(itemCount*regionIndexCount))
		itemData.DeltaSets = make([][]int32, int(itemCount))
		rCount := int(regionIndexCount)
		wCount := int(wordDeltaCount)
		for row := 0; row < int(itemCount); row++ {
			deltas := flat[row*rCount : (row+1)*rCount]
			for col := 0; col < rCount; col++ {
				if col < wCount {
					if longWords {
						deltas[col] = int32(binary.BigEndian.Uint32(data[p : p+4]))
						p += 4
					} else {
						deltas[col] = int32(int16(binary.BigEndian.Uint16(data[p : p+2])))
						p += 2
					}
				} else {
					if longWords {
						deltas[col] = int32(int16(binary.BigEndian.Uint16(data[p : p+2])))
						p += 2
					} else {
						deltas[col] = int32(int8(data[p]))
						p++
					}
				}
			}
			itemData.DeltaSets[row] = deltas
		}
	}

	return itemData, entries, nil
}

func variationRegionScalar(region VariationRegion, coords []float64) float64 {
	scalar := 1.0
	for i, axis := range region.Axes {
		if math.IsNaN(axis.Start) || math.IsNaN(axis.Peak) || math.IsNaN(axis.End) ||
			math.IsInf(axis.Start, 0) || math.IsInf(axis.Peak, 0) || math.IsInf(axis.End, 0) {
			return 0
		}
		axisScalar := 1.0
		coord := 0.0
		if i < len(coords) {
			coord = coords[i]
		}

		switch {
		case axis.Start > axis.Peak || axis.Peak > axis.End:
			axisScalar = 1
		case axis.Start < 0 && axis.End > 0 && axis.Peak != 0:
			axisScalar = 1
		case axis.Peak == 0:
			axisScalar = 1
		case !(coord >= axis.Start && coord <= axis.End):
			return 0
		case coord == axis.Peak:
			axisScalar = 1
		case coord < axis.Peak:
			if axis.Peak == axis.Start {
				return 0
			}
			axisScalar = (coord - axis.Start) / (axis.Peak - axis.Start)
		default:
			if axis.End == axis.Peak {
				return 0
			}
			axisScalar = (axis.End - coord) / (axis.End - axis.Peak)
		}
		scalar *= axisScalar
	}
	return scalar
}

func f2Dot14(data []byte) float64 {
	return float64(int16(binary.BigEndian.Uint16(data))) / 16384.0
}

func parseFDSelect(stream api.Stream, offset int64, glyphCount, fdCount int) (*FDSelect, error) {
	format, err := readByte(stream, offset)
	if err != nil {
		return nil, err
	}

	fdSelect := &FDSelect{Format: format, GlyphFD: make([]uint16, glyphCount)}
	switch format {
	case 0:
		data, err := readData(stream, offset+1, int64(glyphCount))
		if err != nil {
			return nil, err
		}
		for i, fd := range data {
			if int(fd) >= fdCount {
				return nil, fmt.Errorf("FDSelect FD index %d out of range", fd)
			}
			fdSelect.GlyphFD[i] = uint16(fd)
		}
	case 3:
		numRanges, err := readUint16(stream, offset+1)
		if err != nil {
			return nil, err
		}
		size := int64(1 + 2 + int(numRanges)*3 + 2)
		data, err := readData(stream, offset, size)
		if err != nil {
			return nil, err
		}
		ranges := make([]fdSelectRange, numRanges)
		p := 3
		for i := range ranges {
			ranges[i].first = int(binary.BigEndian.Uint16(data[p : p+2]))
			ranges[i].fdIndex = int(data[p+2])
			p += 3
		}
		sentinel := int(binary.BigEndian.Uint16(data[p : p+2]))
		if err := fillFDSelectRanges(fdSelect.GlyphFD, ranges, sentinel, glyphCount, fdCount); err != nil {
			return nil, err
		}
	case 4:
		numRanges, err := readUint32(stream, offset+1)
		if err != nil {
			return nil, err
		}
		if numRanges > uint32(^uint16(0)) {
			return nil, fmt.Errorf("FDSelect range count %d exceeds supported maximum", numRanges)
		}
		size := int64(1 + 4 + int(numRanges)*6 + 4)
		data, err := readData(stream, offset, size)
		if err != nil {
			return nil, err
		}
		ranges := make([]fdSelectRange, int(numRanges))
		p := 5
		for i := range ranges {
			ranges[i].first = int(binary.BigEndian.Uint32(data[p : p+4]))
			ranges[i].fdIndex = int(binary.BigEndian.Uint16(data[p+4 : p+6]))
			p += 6
		}
		sentinel := int(binary.BigEndian.Uint32(data[p : p+4]))
		if err := fillFDSelectRanges(fdSelect.GlyphFD, ranges, sentinel, glyphCount, fdCount); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unsupported FDSelect format %d", format)
	}

	return fdSelect, nil
}

type fdSelectRange struct {
	first   int
	fdIndex int
}

func fillFDSelectRanges(glyphFD []uint16, ranges []fdSelectRange, sentinel, glyphCount, fdCount int) error {
	if len(ranges) == 0 {
		return errors.New("FDSelect has no ranges")
	}
	if ranges[0].first != 0 {
		return errors.New("FDSelect first range must start at glyph 0")
	}
	if sentinel != glyphCount {
		return fmt.Errorf("FDSelect sentinel %d does not match glyph count %d", sentinel, glyphCount)
	}
	for i, r := range ranges {
		if r.fdIndex < 0 || r.fdIndex >= fdCount {
			return fmt.Errorf("FDSelect FD index %d out of range", r.fdIndex)
		}
		end := sentinel
		if i+1 < len(ranges) {
			end = ranges[i+1].first
			if end <= r.first {
				return errors.New("FDSelect ranges are not increasing")
			}
		}
		if r.first < 0 || r.first > end || end > glyphCount {
			return errors.New("FDSelect range outside glyph count")
		}
		for glyphID := r.first; glyphID < end; glyphID++ {
			glyphFD[glyphID] = uint16(r.fdIndex)
		}
	}
	return nil
}

// --- Helpers ---

func readData(s api.Stream, off, size int64) ([]byte, error) {
	if off < 0 || size < 0 {
		return nil, fmt.Errorf("invalid negative read bounds")
	}
	if off > s.Size() || size > s.Size()-off {
		return nil, io.ErrUnexpectedEOF
	}
	data := make([]byte, size)
	n, err := s.ReadAt(data, off)
	if err != nil && err != io.EOF {
		return nil, err
	}
	if n != len(data) {
		return nil, io.ErrUnexpectedEOF
	}
	return data, nil
}

func readByte(s api.Stream, off int64) (byte, error) {
	var buf [1]byte
	_, err := s.ReadAt(buf[:], off)
	if err != nil {
		return 0, err
	}
	return buf[0], nil
}

func readUint16(s api.Stream, off int64) (uint16, error) {
	var buf [2]byte
	_, err := s.ReadAt(buf[:], off)
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint16(buf[:]), nil
}

func readUint32(s api.Stream, off int64) (uint32, error) {
	var buf [4]byte
	_, err := s.ReadAt(buf[:], off)
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint32(buf[:]), nil
}

func readOffset(s api.Stream, off int64, offSize uint8) (uint32, error) {
	switch offSize {
	case 1:
		v, err := readByte(s, off)
		return uint32(v), err
	case 2:
		v, err := readUint16(s, off)
		return uint32(v), err
	case 3:
		var buf [3]byte
		_, err := s.ReadAt(buf[:], off)
		if err != nil {
			return 0, err
		}
		return uint32(buf[0])<<16 | uint32(buf[1])<<8 | uint32(buf[2]), nil
	case 4:
		return readUint32(s, off)
	default:
		return 0, fmt.Errorf("invalid offSize %d", offSize)
	}
}
