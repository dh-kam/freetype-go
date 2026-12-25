package sfnt

import (
	"errors"
	"fmt"

	"github.com/dh-kam/freetype-go/api"
)

type BASETable struct {
	MajorVersion       uint16
	MinorVersion       uint16
	HorizAxisOffset    uint16
	VertAxisOffset     uint16
	ItemVarStoreOffset uint32
	HorizAxis          *BASEAxis
	VertAxis           *BASEAxis
}

type BASEAxis struct {
	BaseTagListOffset    uint16
	BaseScriptListOffset uint16
	BaseTags             []uint32
	BaseScriptRecords    []BASEScriptRecord
}

type BASEScriptRecord struct {
	BaseScriptTag    uint32
	BaseScriptOffset uint16
	BaseScript       BASEScript
}

type BASEScript struct {
	BaseValuesOffset    uint16
	DefaultMinMaxOffset uint16
	BaseLangSysCount    uint16
	BaseLangSysRecords  []BASELangSysRecord
	BaseValues          *BASEValues
	DefaultMinMax       *BASEMinMax
}

type BASELangSysRecord struct {
	BaseLangSysTag uint32
	MinMaxOffset   uint16
	MinMax         *BASEMinMax
}

type BASEValues struct {
	DefaultBaselineIndex uint16
	BaseCoordCount       uint16
	BaseCoordOffsets     []uint16
	BaseCoords           []*BASECoord
}

type BASECoord struct {
	Format         uint16
	Coordinate     int16
	ReferenceGlyph uint16
	BaseCoordPoint uint16
	DeviceOffset   uint16
	Device         *BASEDevice
}

type BASEDevice struct {
	StartSize          uint16
	EndSize            uint16
	DeltaFormat        uint16
	DeltaValues        []int16
	DeltaSetOuterIndex uint16
	DeltaSetInnerIndex uint16
}

type BASEMinMax struct {
	MinCoordOffset    uint16
	MaxCoordOffset    uint16
	FeatMinMaxCount   uint16
	MinCoord          *BASECoord
	MaxCoord          *BASECoord
	FeatMinMaxRecords []BASEFeatMinMaxRecord
}

type BASEFeatMinMaxRecord struct {
	FeatureTag     uint32
	MinCoordOffset uint16
	MaxCoordOffset uint16
	MinCoord       *BASECoord
	MaxCoord       *BASECoord
}

type baseParseState struct {
	remainingEntries int
	axes             map[int64]*BASEAxis
	tagLists         map[int64][]uint32
	scripts          map[int64]BASEScript
	values           map[int64]*BASEValues
	minMax           map[int64]*BASEMinMax
	coords           map[int64]*BASECoord
	devices          map[int64]*BASEDevice
}

func newBASEParseState() *baseParseState {
	return &baseParseState{
		remainingEntries: maxBASETotalEntries,
		axes:             make(map[int64]*BASEAxis),
		tagLists:         make(map[int64][]uint32),
		scripts:          make(map[int64]BASEScript),
		values:           make(map[int64]*BASEValues),
		minMax:           make(map[int64]*BASEMinMax),
		coords:           make(map[int64]*BASECoord),
		devices:          make(map[int64]*BASEDevice),
	}
}

func (st *baseParseState) consume(n int) error {
	if st == nil || n <= 0 {
		return nil
	}
	if n > st.remainingEntries {
		return errors.New("BASE table exceeds maximum entry limit")
	}
	st.remainingEntries -= n
	return nil
}

func ParseBASE(s api.Stream) (BASETable, error) {
	var t BASETable
	var err error
	if s == nil {
		return t, errors.New("nil BASE stream")
	}
	if s.Size() < 8 {
		return t, errors.New("BASE table too short")
	}
	t.MajorVersion, err = readUint16(s, 0)
	if err != nil {
		return t, err
	}
	t.MinorVersion, err = readUint16(s, 2)
	if err != nil {
		return t, err
	}
	t.HorizAxisOffset, err = readUint16(s, 4)
	if err != nil {
		return t, err
	}
	t.VertAxisOffset, err = readUint16(s, 6)
	if err != nil {
		return t, err
	}
	if t.MinorVersion >= 1 {
		if s.Size() < 12 {
			return t, errors.New("BASE version 1.1 table too short")
		}
		t.ItemVarStoreOffset, err = readUint32(s, 8)
		if err != nil {
			return t, err
		}
	}
	state := newBASEParseState()
	if t.HorizAxisOffset != 0 {
		t.HorizAxis, err = parseBASEAxis(s, int64(t.HorizAxisOffset), state)
		if err != nil {
			return t, err
		}
	}
	if t.VertAxisOffset != 0 {
		t.VertAxis, err = parseBASEAxis(s, int64(t.VertAxisOffset), state)
		if err != nil {
			return t, err
		}
	}
	return t, nil
}

func parseBASEAxis(s api.Stream, offset int64, state *baseParseState) (*BASEAxis, error) {
	if state != nil {
		if cached, ok := state.axes[offset]; ok {
			return cached, nil
		}
	}
	if err := checkTableRange(s, offset, 4, "BASE Axis table"); err != nil {
		return nil, err
	}
	axis := &BASEAxis{}
	var err error
	axis.BaseTagListOffset, err = readUint16(s, offset)
	if err != nil {
		return nil, err
	}
	axis.BaseScriptListOffset, err = readUint16(s, offset+2)
	if err != nil {
		return nil, err
	}
	if axis.BaseTagListOffset != 0 {
		axis.BaseTags, err = parseBASETagList(s, offset+int64(axis.BaseTagListOffset), state)
		if err != nil {
			return nil, err
		}
	}
	if axis.BaseScriptListOffset == 0 {
		return nil, errors.New("BASE Axis missing BaseScriptList")
	}
	axis.BaseScriptRecords, err = parseBASEScriptList(s, offset+int64(axis.BaseScriptListOffset), state)
	if err != nil {
		return nil, err
	}
	if state != nil {
		state.axes[offset] = axis
	}
	return axis, nil
}

func parseBASETagList(s api.Stream, offset int64, state *baseParseState) ([]uint32, error) {
	if state != nil {
		if cached, ok := state.tagLists[offset]; ok {
			return cached, nil
		}
	}
	if err := checkTableRange(s, offset, 2, "BASE BaseTagList table"); err != nil {
		return nil, err
	}
	count, err := readUint16(s, offset)
	if err != nil {
		return nil, err
	}
	if err := checkTableRange(s, offset, 2+int64(count)*4, "BASE BaseTagList table"); err != nil {
		return nil, err
	}
	if err := state.consume(int(count)); err != nil {
		return nil, err
	}
	tags := make([]uint32, int(count))
	for i := 0; i < int(count); i++ {
		tags[i], err = readUint32(s, offset+2+int64(i*4))
		if err != nil {
			return nil, err
		}
	}
	if state != nil {
		state.tagLists[offset] = tags
	}
	return tags, nil
}

func parseBASEScriptList(s api.Stream, offset int64, state *baseParseState) ([]BASEScriptRecord, error) {
	if err := checkTableRange(s, offset, 2, "BASE BaseScriptList table"); err != nil {
		return nil, err
	}
	count, err := readUint16(s, offset)
	if err != nil {
		return nil, err
	}
	if err := checkTableRange(s, offset, 2+int64(count)*6, "BASE BaseScriptList table"); err != nil {
		return nil, err
	}
	if err := state.consume(int(count)); err != nil {
		return nil, err
	}
	records := make([]BASEScriptRecord, int(count))
	for i := 0; i < int(count); i++ {
		recordOffset := offset + 2 + int64(i*6)
		records[i].BaseScriptTag, err = readUint32(s, recordOffset)
		if err != nil {
			return nil, err
		}
		records[i].BaseScriptOffset, err = readUint16(s, recordOffset+4)
		if err != nil {
			return nil, err
		}
		if records[i].BaseScriptOffset == 0 {
			return nil, errors.New("BASE BaseScriptRecord has null BaseScript offset")
		}
		records[i].BaseScript, err = parseBASEScript(s, offset+int64(records[i].BaseScriptOffset), state)
		if err != nil {
			return nil, err
		}
	}
	return records, nil
}

func parseBASEScript(s api.Stream, offset int64, state *baseParseState) (BASEScript, error) {
	if state != nil {
		if cached, ok := state.scripts[offset]; ok {
			return cached, nil
		}
	}
	var script BASEScript
	if err := checkTableRange(s, offset, 6, "BASE BaseScript table"); err != nil {
		return script, err
	}
	var err error
	script.BaseValuesOffset, err = readUint16(s, offset)
	if err != nil {
		return script, err
	}
	script.DefaultMinMaxOffset, err = readUint16(s, offset+2)
	if err != nil {
		return script, err
	}
	script.BaseLangSysCount, err = readUint16(s, offset+4)
	if err != nil {
		return script, err
	}
	if err := checkTableRange(s, offset, 6+int64(script.BaseLangSysCount)*6, "BASE BaseScript table"); err != nil {
		return script, err
	}
	if err := state.consume(int(script.BaseLangSysCount)); err != nil {
		return script, err
	}
	if script.BaseValuesOffset != 0 {
		values, err := parseBASEValues(s, offset+int64(script.BaseValuesOffset), state)
		if err != nil {
			return script, err
		}
		script.BaseValues = values
	}
	if script.DefaultMinMaxOffset != 0 {
		minMax, err := parseBASEMinMax(s, offset+int64(script.DefaultMinMaxOffset), state)
		if err != nil {
			return script, err
		}
		script.DefaultMinMax = minMax
	}
	script.BaseLangSysRecords = make([]BASELangSysRecord, int(script.BaseLangSysCount))
	for i := 0; i < int(script.BaseLangSysCount); i++ {
		recordOffset := offset + 6 + int64(i*6)
		script.BaseLangSysRecords[i].BaseLangSysTag, err = readUint32(s, recordOffset)
		if err != nil {
			return script, err
		}
		script.BaseLangSysRecords[i].MinMaxOffset, err = readUint16(s, recordOffset+4)
		if err != nil {
			return script, err
		}
		if script.BaseLangSysRecords[i].MinMaxOffset == 0 {
			return script, errors.New("BASE BaseLangSysRecord has null MinMax offset")
		}
		minMax, err := parseBASEMinMax(s, offset+int64(script.BaseLangSysRecords[i].MinMaxOffset), state)
		if err != nil {
			return script, err
		}
		script.BaseLangSysRecords[i].MinMax = minMax
	}
	if state != nil {
		state.scripts[offset] = script
	}
	return script, nil
}

func parseBASEValues(s api.Stream, offset int64, state *baseParseState) (*BASEValues, error) {
	if state != nil {
		if cached, ok := state.values[offset]; ok {
			return cached, nil
		}
	}
	if err := checkTableRange(s, offset, 4, "BASE BaseValues table"); err != nil {
		return nil, err
	}
	values := &BASEValues{}
	var err error
	values.DefaultBaselineIndex, err = readUint16(s, offset)
	if err != nil {
		return nil, err
	}
	values.BaseCoordCount, err = readUint16(s, offset+2)
	if err != nil {
		return nil, err
	}
	if values.BaseCoordCount > 0 && values.DefaultBaselineIndex >= values.BaseCoordCount {
		return nil, errors.New("BASE BaseValues default baseline index out of range")
	}
	if err := checkTableRange(s, offset, 4+int64(values.BaseCoordCount)*2, "BASE BaseValues table"); err != nil {
		return nil, err
	}
	if err := state.consume(int(values.BaseCoordCount)); err != nil {
		return nil, err
	}
	values.BaseCoordOffsets = make([]uint16, int(values.BaseCoordCount))
	values.BaseCoords = make([]*BASECoord, int(values.BaseCoordCount))
	for i := 0; i < int(values.BaseCoordCount); i++ {
		values.BaseCoordOffsets[i], err = readUint16(s, offset+4+int64(i*2))
		if err != nil {
			return nil, err
		}
		if values.BaseCoordOffsets[i] == 0 {
			continue
		}
		coord, err := parseBASECoordWithState(s, offset+int64(values.BaseCoordOffsets[i]), state)
		if err != nil {
			return nil, err
		}
		values.BaseCoords[i] = coord
	}
	if state != nil {
		state.values[offset] = values
	}
	return values, nil
}

func parseBASECoord(s api.Stream, offset int64) (*BASECoord, error) {
	return parseBASECoordWithState(s, offset, nil)
}

func parseBASECoordWithState(s api.Stream, offset int64, state *baseParseState) (*BASECoord, error) {
	if state != nil {
		if cached, ok := state.coords[offset]; ok {
			return cached, nil
		}
	}
	if err := checkTableRange(s, offset, 4, "BASE BaseCoord table"); err != nil {
		return nil, err
	}
	if err := state.consume(1); err != nil {
		return nil, err
	}
	coord := &BASECoord{}
	var err error
	coord.Format, err = readUint16(s, offset)
	if err != nil {
		return nil, err
	}
	coord.Coordinate, err = readInt16(s, offset+2)
	if err != nil {
		return nil, err
	}
	switch coord.Format {
	case 1:
		if state != nil {
			state.coords[offset] = coord
		}
		return coord, nil
	case 2:
		if err := checkTableRange(s, offset, 8, "BASE BaseCoord format 2 table"); err != nil {
			return nil, err
		}
		coord.ReferenceGlyph, err = readUint16(s, offset+4)
		if err != nil {
			return nil, err
		}
		coord.BaseCoordPoint, err = readUint16(s, offset+6)
		if err != nil {
			return nil, err
		}
		if state != nil {
			state.coords[offset] = coord
		}
		return coord, nil
	case 3:
		if err := checkTableRange(s, offset, 6, "BASE BaseCoord format 3 table"); err != nil {
			return nil, err
		}
		coord.DeviceOffset, err = readUint16(s, offset+4)
		if err != nil {
			return nil, err
		}
		if coord.DeviceOffset != 0 {
			coord.Device, err = parseBASEDevice(s, offset+int64(coord.DeviceOffset), state)
			if err != nil {
				return nil, err
			}
		}
		if state != nil {
			state.coords[offset] = coord
		}
		return coord, nil
	default:
		return nil, fmt.Errorf("unsupported BASE BaseCoord format: %d", coord.Format)
	}
}

func parseBASEDevice(s api.Stream, offset int64, state *baseParseState) (*BASEDevice, error) {
	if state != nil {
		if cached, ok := state.devices[offset]; ok {
			return cached, nil
		}
	}
	if err := checkTableRange(s, offset, 6, "BASE Device table"); err != nil {
		return nil, err
	}
	device := &BASEDevice{}
	var err error
	device.StartSize, err = readUint16(s, offset)
	if err != nil {
		return nil, err
	}
	device.EndSize, err = readUint16(s, offset+2)
	if err != nil {
		return nil, err
	}
	device.DeltaFormat, err = readUint16(s, offset+4)
	if err != nil {
		return nil, err
	}

	if device.DeltaFormat == 0x8000 {
		device.DeltaSetOuterIndex = device.StartSize
		device.DeltaSetInnerIndex = device.EndSize
		if state != nil {
			state.devices[offset] = device
		}
		return device, nil
	}
	if device.EndSize < device.StartSize {
		return nil, errors.New("BASE Device table has descending size range")
	}

	bitsPerDelta := 0
	switch device.DeltaFormat {
	case 1:
		bitsPerDelta = 2
	case 2:
		bitsPerDelta = 4
	case 3:
		bitsPerDelta = 8
	default:
		return nil, fmt.Errorf("unsupported BASE Device delta format: %d", device.DeltaFormat)
	}

	count := int(device.EndSize-device.StartSize) + 1
	words := (count*bitsPerDelta + 15) / 16
	if err := checkTableRange(s, offset+6, int64(words*2), "BASE Device delta values"); err != nil {
		return nil, err
	}
	if err := state.consume(count); err != nil {
		return nil, err
	}
	device.DeltaValues = make([]int16, count)
	for i := 0; i < count; i++ {
		bitOffset := i * bitsPerDelta
		word, err := readUint16(s, offset+6+int64(bitOffset/16)*2)
		if err != nil {
			return nil, err
		}
		shift := 16 - bitsPerDelta - bitOffset%16
		raw := int16((word >> shift) & uint16((1<<bitsPerDelta)-1))
		signBit := int16(1 << (bitsPerDelta - 1))
		if raw&signBit != 0 {
			raw -= int16(1 << bitsPerDelta)
		}
		device.DeltaValues[i] = raw
	}
	if state != nil {
		state.devices[offset] = device
	}
	return device, nil
}

func parseBASEMinMax(s api.Stream, offset int64, state *baseParseState) (*BASEMinMax, error) {
	if state != nil {
		if cached, ok := state.minMax[offset]; ok {
			return cached, nil
		}
	}
	if err := checkTableRange(s, offset, 6, "BASE MinMax table"); err != nil {
		return nil, err
	}
	minMax := &BASEMinMax{}
	var err error
	minMax.MinCoordOffset, err = readUint16(s, offset)
	if err != nil {
		return nil, err
	}
	minMax.MaxCoordOffset, err = readUint16(s, offset+2)
	if err != nil {
		return nil, err
	}
	minMax.FeatMinMaxCount, err = readUint16(s, offset+4)
	if err != nil {
		return nil, err
	}
	if err := checkTableRange(s, offset, 6+int64(minMax.FeatMinMaxCount)*8, "BASE MinMax table"); err != nil {
		return nil, err
	}
	if err := state.consume(int(minMax.FeatMinMaxCount) + 1); err != nil {
		return nil, err
	}
	if minMax.MinCoordOffset != 0 {
		minMax.MinCoord, err = parseBASECoordWithState(s, offset+int64(minMax.MinCoordOffset), state)
		if err != nil {
			return nil, err
		}
	}
	if minMax.MaxCoordOffset != 0 {
		minMax.MaxCoord, err = parseBASECoordWithState(s, offset+int64(minMax.MaxCoordOffset), state)
		if err != nil {
			return nil, err
		}
	}
	minMax.FeatMinMaxRecords = make([]BASEFeatMinMaxRecord, int(minMax.FeatMinMaxCount))
	for i := 0; i < int(minMax.FeatMinMaxCount); i++ {
		recordOffset := offset + 6 + int64(i*8)
		minMax.FeatMinMaxRecords[i].FeatureTag, err = readUint32(s, recordOffset)
		if err != nil {
			return nil, err
		}
		minMax.FeatMinMaxRecords[i].MinCoordOffset, err = readUint16(s, recordOffset+4)
		if err != nil {
			return nil, err
		}
		minMax.FeatMinMaxRecords[i].MaxCoordOffset, err = readUint16(s, recordOffset+6)
		if err != nil {
			return nil, err
		}
		if minMax.FeatMinMaxRecords[i].MinCoordOffset != 0 {
			minMax.FeatMinMaxRecords[i].MinCoord, err = parseBASECoordWithState(s, offset+int64(minMax.FeatMinMaxRecords[i].MinCoordOffset), state)
			if err != nil {
				return nil, err
			}
		}
		if minMax.FeatMinMaxRecords[i].MaxCoordOffset != 0 {
			minMax.FeatMinMaxRecords[i].MaxCoord, err = parseBASECoordWithState(s, offset+int64(minMax.FeatMinMaxRecords[i].MaxCoordOffset), state)
			if err != nil {
				return nil, err
			}
		}
	}
	if state != nil {
		state.minMax[offset] = minMax
	}
	return minMax, nil
}

type JstfTable struct {
	MajorVersion    uint16
	MinorVersion    uint16
	JstfScriptCount uint16
	JstfScripts     []JstfScriptRecord
}

type JstfScriptRecord struct {
	JstfScriptTag    uint32
	JstfScriptOffset uint16
	JstfScript       *JstfScript
}

type JstfScript struct {
	ExtenderGlyphOffset  uint16
	DefJstfLangSysOffset uint16
	JstfLangSysCount     uint16
	ExtenderGlyphs       []uint16
	DefJstfLangSys       *JstfLangSys
	JstfLangSysRecords   []JstfLangSysRecord
}

type JstfLangSysRecord struct {
	JstfLangSysTag    uint32
	JstfLangSysOffset uint16
	JstfLangSys       *JstfLangSys
}

type JstfLangSys struct {
	JstfPriorityCount   uint16
	JstfPriorityOffsets []uint16
	JstfPriorities      []*JstfPriority
}

type JstfPriority struct {
	GsubShrinkageEnableOffset  uint16
	GsubShrinkageDisableOffset uint16
	GposShrinkageEnableOffset  uint16
	GposShrinkageDisableOffset uint16
	ShrinkageJstfMaxOffset     uint16
	GsubExtensionEnableOffset  uint16
	GsubExtensionDisableOffset uint16
	GposExtensionEnableOffset  uint16
	GposExtensionDisableOffset uint16
	ExtensionJstfMaxOffset     uint16
	GsubShrinkageEnable        *JstfModList
	GsubShrinkageDisable       *JstfModList
	GposShrinkageEnable        *JstfModList
	GposShrinkageDisable       *JstfModList
	ShrinkageJstfMax           *JstfMax
	GsubExtensionEnable        *JstfModList
	GsubExtensionDisable       *JstfModList
	GposExtensionEnable        *JstfModList
	GposExtensionDisable       *JstfModList
	ExtensionJstfMax           *JstfMax
}

type JstfModList struct {
	LookupCount   uint16
	LookupIndices []uint16
}

type JstfMax struct {
	LookupCount   uint16
	LookupOffsets []uint16
}

type jstfParseState struct {
	remainingEntries int
	scripts          map[int64]*JstfScript
	extenders        map[int64][]uint16
	langSys          map[int64]*JstfLangSys
	priorities       map[int64]*JstfPriority
	modLists         map[int64]*JstfModList
	maxTables        map[int64]*JstfMax
}

func newJstfParseState() *jstfParseState {
	return &jstfParseState{
		remainingEntries: maxJstfTotalEntries,
		scripts:          make(map[int64]*JstfScript),
		extenders:        make(map[int64][]uint16),
		langSys:          make(map[int64]*JstfLangSys),
		priorities:       make(map[int64]*JstfPriority),
		modLists:         make(map[int64]*JstfModList),
		maxTables:        make(map[int64]*JstfMax),
	}
}

func (st *jstfParseState) consume(n int) error {
	if st == nil || n <= 0 {
		return nil
	}
	if n > st.remainingEntries {
		return errors.New("Jstf table exceeds maximum entry limit")
	}
	st.remainingEntries -= n
	return nil
}

func ParseJstf(s api.Stream) (JstfTable, error) {
	var t JstfTable
	var err error
	if s == nil {
		return t, errors.New("nil Jstf stream")
	}
	if s.Size() < 6 {
		return t, errors.New("Jstf table too short")
	}
	t.MajorVersion, err = readUint16(s, 0)
	if err != nil {
		return t, err
	}
	t.MinorVersion, err = readUint16(s, 2)
	if err != nil {
		return t, err
	}
	t.JstfScriptCount, err = readUint16(s, 4)
	if err != nil {
		return t, err
	}
	if err := checkTableRange(s, 0, 6+int64(t.JstfScriptCount)*6, "Jstf table"); err != nil {
		return t, err
	}
	state := newJstfParseState()
	if err := state.consume(int(t.JstfScriptCount)); err != nil {
		return t, err
	}

	t.JstfScripts = make([]JstfScriptRecord, int(t.JstfScriptCount))
	for i := 0; i < int(t.JstfScriptCount); i++ {
		recordOffset := int64(6 + i*6)
		t.JstfScripts[i].JstfScriptTag, err = readUint32(s, recordOffset)
		if err != nil {
			return t, err
		}
		t.JstfScripts[i].JstfScriptOffset, err = readUint16(s, recordOffset+4)
		if err != nil {
			return t, err
		}
		if t.JstfScripts[i].JstfScriptOffset == 0 {
			return t, errors.New("JstfScriptRecord has null script offset")
		}
		script, err := parseJstfScript(s, int64(t.JstfScripts[i].JstfScriptOffset), state)
		if err != nil {
			return t, err
		}
		t.JstfScripts[i].JstfScript = script
	}
	return t, nil
}

func parseJstfScript(s api.Stream, offset int64, state *jstfParseState) (*JstfScript, error) {
	if state != nil {
		if cached, ok := state.scripts[offset]; ok {
			return cached, nil
		}
	}
	if err := checkTableRange(s, offset, 6, "JstfScript table"); err != nil {
		return nil, err
	}
	script := &JstfScript{}
	var err error
	script.ExtenderGlyphOffset, err = readUint16(s, offset)
	if err != nil {
		return nil, err
	}
	script.DefJstfLangSysOffset, err = readUint16(s, offset+2)
	if err != nil {
		return nil, err
	}
	script.JstfLangSysCount, err = readUint16(s, offset+4)
	if err != nil {
		return nil, err
	}
	if err := checkTableRange(s, offset, 6+int64(script.JstfLangSysCount)*6, "JstfScript table"); err != nil {
		return nil, err
	}
	if err := state.consume(int(script.JstfLangSysCount) + 1); err != nil {
		return nil, err
	}
	if script.ExtenderGlyphOffset != 0 {
		script.ExtenderGlyphs, err = parseJstfExtenderGlyphs(s, offset+int64(script.ExtenderGlyphOffset), state)
		if err != nil {
			return nil, err
		}
	}
	if script.DefJstfLangSysOffset != 0 {
		script.DefJstfLangSys, err = parseJstfLangSys(s, offset+int64(script.DefJstfLangSysOffset), state)
		if err != nil {
			return nil, err
		}
	}

	script.JstfLangSysRecords = make([]JstfLangSysRecord, int(script.JstfLangSysCount))
	for i := 0; i < int(script.JstfLangSysCount); i++ {
		recordOffset := offset + 6 + int64(i*6)
		record := &script.JstfLangSysRecords[i]
		record.JstfLangSysTag, err = readUint32(s, recordOffset)
		if err != nil {
			return nil, err
		}
		record.JstfLangSysOffset, err = readUint16(s, recordOffset+4)
		if err != nil {
			return nil, err
		}
		if record.JstfLangSysOffset == 0 {
			return nil, errors.New("JstfLangSysRecord has null language-system offset")
		}
		record.JstfLangSys, err = parseJstfLangSys(s, offset+int64(record.JstfLangSysOffset), state)
		if err != nil {
			return nil, err
		}
	}
	if state != nil {
		state.scripts[offset] = script
	}
	return script, nil
}

func parseJstfExtenderGlyphs(s api.Stream, offset int64, state *jstfParseState) ([]uint16, error) {
	if state != nil {
		if cached, ok := state.extenders[offset]; ok {
			return cached, nil
		}
	}
	if err := checkTableRange(s, offset, 2, "Jstf ExtenderGlyph table"); err != nil {
		return nil, err
	}
	count, err := readUint16(s, offset)
	if err != nil {
		return nil, err
	}
	if err := checkTableRange(s, offset, 2+int64(count)*2, "Jstf ExtenderGlyph table"); err != nil {
		return nil, err
	}
	if err := state.consume(int(count)); err != nil {
		return nil, err
	}
	glyphs := make([]uint16, int(count))
	for i := range glyphs {
		glyphs[i], err = readUint16(s, offset+2+int64(i*2))
		if err != nil {
			return nil, err
		}
	}
	if state != nil {
		state.extenders[offset] = glyphs
	}
	return glyphs, nil
}

func parseJstfLangSys(s api.Stream, offset int64, state *jstfParseState) (*JstfLangSys, error) {
	if state != nil {
		if cached, ok := state.langSys[offset]; ok {
			return cached, nil
		}
	}
	if err := checkTableRange(s, offset, 2, "JstfLangSys table"); err != nil {
		return nil, err
	}
	langSys := &JstfLangSys{}
	var err error
	langSys.JstfPriorityCount, err = readUint16(s, offset)
	if err != nil {
		return nil, err
	}
	if err := checkTableRange(s, offset, 2+int64(langSys.JstfPriorityCount)*2, "JstfLangSys table"); err != nil {
		return nil, err
	}
	if err := state.consume(int(langSys.JstfPriorityCount) + 1); err != nil {
		return nil, err
	}
	langSys.JstfPriorityOffsets = make([]uint16, int(langSys.JstfPriorityCount))
	langSys.JstfPriorities = make([]*JstfPriority, int(langSys.JstfPriorityCount))
	for i := 0; i < int(langSys.JstfPriorityCount); i++ {
		langSys.JstfPriorityOffsets[i], err = readUint16(s, offset+2+int64(i*2))
		if err != nil {
			return nil, err
		}
		if langSys.JstfPriorityOffsets[i] == 0 {
			continue
		}
		priority, err := parseJstfPriority(s, offset+int64(langSys.JstfPriorityOffsets[i]), state)
		if err != nil {
			return nil, err
		}
		langSys.JstfPriorities[i] = priority
	}
	if state != nil {
		state.langSys[offset] = langSys
	}
	return langSys, nil
}

func parseJstfPriority(s api.Stream, offset int64, state *jstfParseState) (*JstfPriority, error) {
	if state != nil {
		if cached, ok := state.priorities[offset]; ok {
			return cached, nil
		}
	}
	if err := checkTableRange(s, offset, 20, "JstfPriority table"); err != nil {
		return nil, err
	}
	if err := state.consume(1); err != nil {
		return nil, err
	}
	priority := &JstfPriority{}
	offsets := []*uint16{
		&priority.GsubShrinkageEnableOffset,
		&priority.GsubShrinkageDisableOffset,
		&priority.GposShrinkageEnableOffset,
		&priority.GposShrinkageDisableOffset,
		&priority.ShrinkageJstfMaxOffset,
		&priority.GsubExtensionEnableOffset,
		&priority.GsubExtensionDisableOffset,
		&priority.GposExtensionEnableOffset,
		&priority.GposExtensionDisableOffset,
		&priority.ExtensionJstfMaxOffset,
	}
	for i, out := range offsets {
		v, err := readUint16(s, offset+int64(i*2))
		if err != nil {
			return nil, err
		}
		*out = v
	}

	var err error
	if priority.GsubShrinkageEnable, err = parseOptionalJstfModList(s, offset, priority.GsubShrinkageEnableOffset, state); err != nil {
		return nil, err
	}
	if priority.GsubShrinkageDisable, err = parseOptionalJstfModList(s, offset, priority.GsubShrinkageDisableOffset, state); err != nil {
		return nil, err
	}
	if priority.GposShrinkageEnable, err = parseOptionalJstfModList(s, offset, priority.GposShrinkageEnableOffset, state); err != nil {
		return nil, err
	}
	if priority.GposShrinkageDisable, err = parseOptionalJstfModList(s, offset, priority.GposShrinkageDisableOffset, state); err != nil {
		return nil, err
	}
	if priority.ShrinkageJstfMax, err = parseOptionalJstfMax(s, offset, priority.ShrinkageJstfMaxOffset, state); err != nil {
		return nil, err
	}
	if priority.GsubExtensionEnable, err = parseOptionalJstfModList(s, offset, priority.GsubExtensionEnableOffset, state); err != nil {
		return nil, err
	}
	if priority.GsubExtensionDisable, err = parseOptionalJstfModList(s, offset, priority.GsubExtensionDisableOffset, state); err != nil {
		return nil, err
	}
	if priority.GposExtensionEnable, err = parseOptionalJstfModList(s, offset, priority.GposExtensionEnableOffset, state); err != nil {
		return nil, err
	}
	if priority.GposExtensionDisable, err = parseOptionalJstfModList(s, offset, priority.GposExtensionDisableOffset, state); err != nil {
		return nil, err
	}
	if priority.ExtensionJstfMax, err = parseOptionalJstfMax(s, offset, priority.ExtensionJstfMaxOffset, state); err != nil {
		return nil, err
	}
	if state != nil {
		state.priorities[offset] = priority
	}
	return priority, nil
}

func parseOptionalJstfModList(s api.Stream, parentOffset int64, relativeOffset uint16, state *jstfParseState) (*JstfModList, error) {
	if relativeOffset == 0 {
		return nil, nil
	}
	return parseJstfModList(s, parentOffset+int64(relativeOffset), state)
}

func parseJstfModList(s api.Stream, offset int64, state *jstfParseState) (*JstfModList, error) {
	if state != nil {
		if cached, ok := state.modLists[offset]; ok {
			return cached, nil
		}
	}
	if err := checkTableRange(s, offset, 2, "JstfModList table"); err != nil {
		return nil, err
	}
	modList := &JstfModList{}
	var err error
	modList.LookupCount, err = readUint16(s, offset)
	if err != nil {
		return nil, err
	}
	if err := checkTableRange(s, offset, 2+int64(modList.LookupCount)*2, "JstfModList table"); err != nil {
		return nil, err
	}
	if err := state.consume(int(modList.LookupCount) + 1); err != nil {
		return nil, err
	}
	modList.LookupIndices = make([]uint16, int(modList.LookupCount))
	for i := range modList.LookupIndices {
		modList.LookupIndices[i], err = readUint16(s, offset+2+int64(i*2))
		if err != nil {
			return nil, err
		}
	}
	if state != nil {
		state.modLists[offset] = modList
	}
	return modList, nil
}

func parseOptionalJstfMax(s api.Stream, parentOffset int64, relativeOffset uint16, state *jstfParseState) (*JstfMax, error) {
	if relativeOffset == 0 {
		return nil, nil
	}
	return parseJstfMax(s, parentOffset+int64(relativeOffset), state)
}

func parseJstfMax(s api.Stream, offset int64, state *jstfParseState) (*JstfMax, error) {
	if state != nil {
		if cached, ok := state.maxTables[offset]; ok {
			return cached, nil
		}
	}
	if err := checkTableRange(s, offset, 2, "JstfMax table"); err != nil {
		return nil, err
	}
	max := &JstfMax{}
	var err error
	max.LookupCount, err = readUint16(s, offset)
	if err != nil {
		return nil, err
	}
	if err := checkTableRange(s, offset, 2+int64(max.LookupCount)*2, "JstfMax table"); err != nil {
		return nil, err
	}
	if err := state.consume(int(max.LookupCount) + 1); err != nil {
		return nil, err
	}
	max.LookupOffsets = make([]uint16, int(max.LookupCount))
	for i := range max.LookupOffsets {
		max.LookupOffsets[i], err = readUint16(s, offset+2+int64(i*2))
		if err != nil {
			return nil, err
		}
		if max.LookupOffsets[i] != 0 {
			if err := checkTableRange(s, offset+int64(max.LookupOffsets[i]), 6, "JstfMax Lookup table"); err != nil {
				return nil, err
			}
		}
	}
	if state != nil {
		state.maxTables[offset] = max
	}
	return max, nil
}
