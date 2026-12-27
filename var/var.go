package ftvar

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"sync"

	"github.com/dh-kam/freetype-go/api"
)

const (
	tupleSharedPointNumbers = 0x8000
	tupleEmbeddedPeak       = 0x8000
	tupleIntermediateRegion = 0x4000
	tuplePrivatePoints      = 0x2000
	tupleCountMask          = 0x0FFF

	maxVarTableStreamBytes  = 256 << 20
	maxGvarSharedTupleBytes = 32 << 20
	// MaxGvarTuplePointOps bounds cumulative gvar tuple/point operations across a glyph (or composite glyph tree).
	MaxGvarTuplePointOps = 16_000_000
	maxGvarTuplePointOps = MaxGvarTuplePointOps
	maxCvarTupleDeltaOps = 16_000_000
	maxVariationAxes     = 256
	maxIVSRegionIndices  = 4096
)

// Fixed is a 16.16 fixed-point number.
type Fixed int32

func (f Fixed) ToFloat() float32 {
	return float32(f) / 65536.0
}

func FloatToFixed(f float32) Fixed {
	return Fixed(f * 65536.0)
}

// AxisRecord represents a variation axis in 'fvar' table.
type AxisRecord struct {
	Tag          uint32
	MinValue     Fixed
	DefaultValue Fixed
	MaxValue     Fixed
	Flags        uint16
	AxisNameID   uint16
}

// FvarTable represents the 'fvar' font variations table.
type FvarTable struct {
	Axes      []AxisRecord
	Instances []InstanceRecord
}

// InstanceRecord represents a named instance in 'fvar' table.
type InstanceRecord struct {
	SubfamilyNameID  uint16
	Flags            uint16
	Coordinates      []Fixed
	PostScriptNameID uint16 // Optional
}

// AxisValueMap maps a default normalized coordinate to a modified
// normalized coordinate for one axis in the 'avar' table.
type AxisValueMap struct {
	FromCoord float32
	ToCoord   float32
}

// AvarTable represents the 'avar' axis variation table.
type AvarTable struct {
	MajorVersion    uint16
	MinorVersion    uint16
	AxisSegmentMaps [][]AxisValueMap
}

func ParseAvar(s api.Stream) (*AvarTable, error) {
	if s == nil || s.Size() < 8 {
		return nil, errors.New("avar table too short")
	}
	major, err := readUint16(s, 0)
	if err != nil {
		return nil, err
	}
	minor, err := readUint16(s, 2)
	if err != nil {
		return nil, err
	}
	if major != 1 || minor != 0 {
		return nil, fmt.Errorf("unsupported avar version: %d.%d", major, minor)
	}
	axisCount, err := readUint16(s, 6)
	if err != nil {
		return nil, err
	}
	if axisCount > maxVariationAxes {
		return nil, fmt.Errorf("avar axis count %d exceeds maximum %d", axisCount, maxVariationAxes)
	}
	if !hasRange(s, 8, int64(axisCount)*2) {
		return nil, errors.New("avar segment map truncated")
	}
	avar := &AvarTable{
		MajorVersion:    major,
		MinorVersion:    minor,
		AxisSegmentMaps: make([][]AxisValueMap, axisCount),
	}

	offset := int64(8)
	for axis := 0; axis < int(axisCount); axis++ {
		if !hasRange(s, offset, 2) {
			return nil, errors.New("avar segment map truncated")
		}
		positionMapCount, err := readUint16(s, offset)
		if err != nil {
			return nil, err
		}
		offset += 2
		if !hasRange(s, offset, int64(positionMapCount)*4) {
			return nil, errors.New("avar axis value map truncated")
		}
		segmentMap := make([]AxisValueMap, positionMapCount)
		for i := 0; i < int(positionMapCount); i++ {
			from, err := readInt16(s, offset)
			if err != nil {
				return nil, err
			}
			to, err := readInt16(s, offset+2)
			if err != nil {
				return nil, err
			}
			segmentMap[i] = AxisValueMap{
				FromCoord: f2Dot14ToFloat(from),
				ToCoord:   f2Dot14ToFloat(to),
			}
			offset += 4
		}
		avar.AxisSegmentMaps[axis] = segmentMap
	}
	return avar, nil
}

func (t *AvarTable) MapCoordinates(coords []float32) []float32 {
	mapped := make([]float32, len(coords))
	for i, coord := range coords {
		mapped[i] = t.MapCoord(i, coord)
	}
	return mapped
}

func (t *AvarTable) MapCoord(axisIndex int, coord float32) float32 {
	coord = clampNormalizedCoord(coord)
	if t == nil || axisIndex < 0 || axisIndex >= len(t.AxisSegmentMaps) {
		return coord
	}
	segmentMap := t.AxisSegmentMaps[axisIndex]
	if len(segmentMap) == 0 {
		return coord
	}

	start := segmentMap[0]
	if coord <= start.FromCoord {
		return clampNormalizedCoord(start.ToCoord)
	}

	for i := 1; i < len(segmentMap); i++ {
		end := segmentMap[i]
		if end.FromCoord <= start.FromCoord || end.ToCoord < start.ToCoord {
			continue
		}
		if coord == end.FromCoord {
			return clampNormalizedCoord(end.ToCoord)
		}
		if coord < end.FromCoord {
			return interpolateAvarCoord(start, end, coord)
		}
		start = end
	}
	return clampNormalizedCoord(start.ToCoord)
}

func interpolateAvarCoord(start, end AxisValueMap, coord float32) float32 {
	if end.FromCoord == start.FromCoord {
		return clampNormalizedCoord(end.ToCoord)
	}
	ratio := (coord - start.FromCoord) / (end.FromCoord - start.FromCoord)
	return clampNormalizedCoord(start.ToCoord + ratio*(end.ToCoord-start.ToCoord))
}

// GvarTable represents the 'gvar' glyph variations table.
type GvarTable struct {
	Stream           api.Stream
	SharedTuples     [][]float32
	GlyphDataOffsets []uint32
	Flags            uint16
	AxisCount        int
}

// VariationEngine handles calculation of glyph variations.
type VariationEngine struct {
	Axes         []AxisRecord
	Coords       []float32 // Normalized coordinates [-1, 1]
	SharedTuples [][]float32
	Avar         *AvarTable
	Gvar         *GvarTable
	Cvar         *CvarTable
	Hvar         *HVARTable
	Vvar         *VVARTable
	Mvar         *MVARTable
}

func NewVariationEngine(fvar *FvarTable, gvar *GvarTable, hvar *HVARTable, vvar *VVARTable) *VariationEngine {
	var axes []AxisRecord
	if fvar != nil {
		axes = fvar.Axes
	}
	ve := &VariationEngine{
		Axes:   axes,
		Coords: make([]float32, len(axes)),
		Gvar:   gvar,
		Hvar:   hvar,
		Vvar:   vvar,
	}
	if gvar != nil {
		ve.SharedTuples = gvar.SharedTuples
	}
	return ve
}

func (ve *VariationEngine) SetAvar(avar *AvarTable) {
	ve.Avar = avar
}

func (ve *VariationEngine) SetCvar(cvar *CvarTable) {
	ve.Cvar = cvar
}

func (ve *VariationEngine) SetMVAR(mvar *MVARTable) {
	ve.Mvar = mvar
}

func (ve *VariationEngine) SetNormalizedCoordinates(coords []float32) {
	for i := range ve.Coords {
		ve.Coords[i] = 0
	}
	for i, coord := range coords {
		if i >= len(ve.Coords) {
			break
		}
		ve.Coords[i] = clampNormalizedCoord(coord)
	}
}

func (ve *VariationEngine) SetDesignCoordinates(coords []Fixed) {
	normalized := ve.NormalizeDesignCoordinates(coords)
	for i := range ve.Coords {
		ve.Coords[i] = normalized[i]
	}
}

func (ve *VariationEngine) NormalizeDesignCoordinates(coords []Fixed) []float32 {
	normalized := make([]float32, len(ve.Axes))
	for i, axis := range ve.Axes {
		if i >= len(coords) {
			break
		}
		normalized[i] = clampNormalizedCoord(ve.normalize(coords[i], axis))
	}
	if ve.Avar != nil {
		return ve.Avar.MapCoordinates(normalized)
	}
	return normalized
}

func (ve *VariationEngine) normalize(val Fixed, axis AxisRecord) float32 {
	v := int64(val)
	def := int64(axis.DefaultValue)
	if v < def {
		minVal := int64(axis.MinValue)
		if def == minVal {
			return 0
		}
		return float32(-float64(def-v) / float64(def-minVal))
	} else if v > def {
		maxVal := int64(axis.MaxValue)
		if def == maxVal {
			return 0
		}
		return float32(float64(v-def) / float64(maxVal-def))
	}
	return 0
}

func clampNormalizedCoord(coord float32) float32 {
	if math.IsNaN(float64(coord)) {
		return 0
	}
	if coord < -1 {
		return -1
	}
	if coord > 1 {
		return 1
	}
	return coord
}

func (ve *VariationEngine) GetAdvanceDelta(glyphIndex int) int32 {
	if ve.Hvar == nil {
		return 0
	}
	return roundVariationDelta(ve.Hvar.GetAdvanceDelta(glyphIndex, ve.Coords))
}

func (ve *VariationEngine) GetLSBDelta(glyphIndex int) int32 {
	if ve.Hvar == nil {
		return 0
	}
	return roundVariationDelta(ve.Hvar.GetLSBDelta(glyphIndex, ve.Coords))
}

func (ve *VariationEngine) GetAdvanceHeightDelta(glyphIndex int) int32 {
	if ve.Vvar == nil {
		return 0
	}
	return roundVariationDelta(ve.Vvar.GetAdvanceHeightDelta(glyphIndex, ve.Coords))
}

func (ve *VariationEngine) GetTSBDelta(glyphIndex int) int32 {
	if ve.Vvar == nil {
		return 0
	}
	return roundVariationDelta(ve.Vvar.GetTSBDelta(glyphIndex, ve.Coords))
}

func (ve *VariationEngine) GetBSBDelta(glyphIndex int) int32 {
	if ve.Vvar == nil {
		return 0
	}
	return roundVariationDelta(ve.Vvar.GetBSBDelta(glyphIndex, ve.Coords))
}

func (ve *VariationEngine) GetVOrgDelta(glyphIndex int) int32 {
	if ve.Vvar == nil {
		return 0
	}
	return roundVariationDelta(ve.Vvar.GetVOrgDelta(glyphIndex, ve.Coords))
}

func (ve *VariationEngine) ApplyCVTDeltas(cvt []int32) error {
	if ve.Cvar == nil {
		return nil
	}
	return ve.Cvar.ApplyCVTDeltas(cvt, ve.Coords)
}

func (ve *VariationEngine) GetMetricDelta(valueTag uint32) int32 {
	if ve.Mvar == nil {
		return 0
	}
	return ve.Mvar.GetMetricDelta(valueTag, ve.Coords)
}

func (ve *VariationEngine) ApplyMetricDelta(valueTag uint32, value int32) int32 {
	if ve.Mvar == nil {
		return value
	}
	return ve.Mvar.ApplyMetricDelta(valueTag, value, ve.Coords)
}

func (ve *VariationEngine) ApplyVariation(glyphIndex int, outline api.Outline) error {
	return ve.ApplyVariationWithBudget(glyphIndex, outline, nil)
}

func (ve *VariationEngine) ApplyVariationWithBudget(glyphIndex int, outline api.Outline, remainingOps *int64) error {
	if outline == nil {
		return nil
	}
	points := outline.GetPoints()
	deltas, err := ve.GetGlyphDeltasWithBudget(glyphIndex, points, outline.GetContours(), remainingOps)
	if err != nil {
		return err
	}
	for i := range points {
		points[i].X += deltas[i].X
		points[i].Y += deltas[i].Y
	}
	return nil
}

func (ve *VariationEngine) GetGlyphDeltas(glyphIndex int, points []api.Vector, contours []int) ([]api.Vector, error) {
	return ve.GetGlyphDeltasWithBudget(glyphIndex, points, contours, nil)
}

func (ve *VariationEngine) GetGlyphDeltasWithBudget(glyphIndex int, points []api.Vector, contours []int, remainingOps *int64) ([]api.Vector, error) {
	deltas := make([]api.Vector, len(points))
	if ve.Gvar == nil {
		return deltas, nil
	}
	if glyphIndex < 0 || glyphIndex >= len(ve.Gvar.GlyphDataOffsets)-1 {
		return nil, fmt.Errorf("glyph index %d out of range", glyphIndex)
	}
	if coordsAllZero(ve.Coords, ve.Gvar.AxisCount) {
		return deltas, nil
	}

	if remainingOps == nil {
		localBudget := int64(maxGvarTuplePointOps)
		remainingOps = &localBudget
	}
	if *remainingOps < 0 {
		return nil, errors.New("gvar glyph variation work budget exceeded")
	}

	startOffset := ve.Gvar.GlyphDataOffsets[glyphIndex]
	endOffset := ve.Gvar.GlyphDataOffsets[glyphIndex+1]
	if startOffset == endOffset {
		return deltas, nil // No variation for this glyph
	}
	if endOffset < startOffset {
		return nil, fmt.Errorf("gvar glyph %d offsets are not monotonic", glyphIndex)
	}

	s := ve.Gvar.Stream
	if int64(startOffset) < 0 || int64(startOffset) > s.Size() {
		return nil, errors.New("gvar glyph variation data out of bounds")
	}
	glyphEnd := int64(endOffset)
	if glyphEnd > s.Size() {
		glyphEnd = s.Size()
	}
	glyphDataLen := glyphEnd - int64(startOffset)
	if glyphDataLen < 4 || !hasRange(s, int64(startOffset), glyphDataLen) {
		return nil, errors.New("gvar glyph variation data out of bounds")
	}
	numPoints := len(points)

	tupleVariationCount, err := readUint16(s, int64(startOffset))
	if err != nil {
		return nil, err
	}
	dataOffset, err := readUint16(s, int64(startOffset)+2)
	if err != nil {
		return nil, err
	}

	count := tupleVariationCount & 0x0FFF
	sharedDataOffset := int64(startOffset) + int64(dataOffset)
	if sharedDataOffset < int64(startOffset)+4 || sharedDataOffset > glyphEnd {
		return nil, errors.New("gvar serialized data offset out of bounds")
	}

	currHeaderOffset := int64(startOffset) + 4
	currDataOffset := sharedDataOffset
	var sharedPointIndices []int
	if tupleVariationCount&0x8000 != 0 {
		unpackedPoints, next, err := unpackVariationPointIndicesLimit(s, currDataOffset, glyphEnd)
		if err != nil {
			return nil, err
		}
		if next > glyphEnd {
			return nil, errors.New("gvar shared point numbers exceed glyph variation data")
		}
		if unpackedPoints != nil {
			sharedCost := int64(len(unpackedPoints))
			if sharedCost > *remainingOps {
				*remainingOps = 0
				return nil, errors.New("gvar glyph variation work budget exceeded")
			}
			*remainingOps -= sharedCost
		}
		sharedPointIndices = unpackedPoints
		currDataOffset = next
	}

	deltasX := make([]float32, numPoints)
	deltasY := make([]float32, numPoints)

	// Reusable per-tuple scratch buffers allocated once outside the tuple loop.
	var tupleDeltasX []float32
	var tupleDeltasY []float32
	var touched []bool
	var deltaValsScratch []int16
	var interpRefs []int
	var peakScratch []float32
	var startScratch []float32
	var endScratch []float32

	for i := 0; i < int(count); i++ {
		if currHeaderOffset+4 > sharedDataOffset {
			return nil, errors.New("gvar tuple variation header out of bounds")
		}
		variationDataSize, err := readUint16(s, currHeaderOffset)
		if err != nil {
			return nil, err
		}
		tupleIndex, err := readUint16(s, currHeaderOffset+2)
		if err != nil {
			return nil, err
		}
		currHeaderOffset += 4

		// Charge axis-evaluation cost before evaluating the scalar so zero-scalar tuples
		// cannot bypass the work budget.
		axisCost := int64(ve.Gvar.AxisCount)
		if tupleIndex&0x4000 != 0 {
			axisCost *= 3
		}
		if axisCost < 1 {
			axisCost = 1
		}
		if axisCost > *remainingOps {
			*remainingOps = 0
			return nil, errors.New("gvar glyph variation work budget exceeded")
		}
		*remainingOps -= axisCost

		var peakTuple []float32
		var intermediateStart []float32
		var intermediateEnd []float32

		if tupleIndex&0x8000 != 0 { // EMBEDDED_PEAK_TUPLE
			tupleBytes := int64(ve.Gvar.AxisCount) * 2
			if currHeaderOffset+tupleBytes > sharedDataOffset {
				return nil, errors.New("gvar embedded peak tuple out of bounds")
			}
			if len(peakScratch) < ve.Gvar.AxisCount {
				peakScratch = make([]float32, ve.Gvar.AxisCount)
			}
			peakTuple = peakScratch[:ve.Gvar.AxisCount]
			for j := 0; j < ve.Gvar.AxisCount; j++ {
				v, err := readInt16(s, currHeaderOffset)
				if err != nil {
					return nil, err
				}
				peakTuple[j] = float32(v) / 16384.0
				currHeaderOffset += 2
			}
		} else {
			sharedIndex := tupleIndex & 0x0FFF
			if int(sharedIndex) >= len(ve.SharedTuples) {
				return nil, errors.New("gvar shared tuple index out of range")
			}
			peakTuple = ve.SharedTuples[sharedIndex]
			if extra := int64(len(peakTuple)) - int64(ve.Gvar.AxisCount); extra > 0 {
				if extra > *remainingOps {
					*remainingOps = 0
					return nil, errors.New("gvar glyph variation work budget exceeded")
				}
				*remainingOps -= extra
			}
		}

		if tupleIndex&0x4000 != 0 { // INTERMEDIATE_REGION
			regionBytes := int64(ve.Gvar.AxisCount) * 4
			if currHeaderOffset+regionBytes > sharedDataOffset {
				return nil, errors.New("gvar intermediate region out of bounds")
			}
			if len(startScratch) < ve.Gvar.AxisCount {
				startScratch = make([]float32, ve.Gvar.AxisCount)
				endScratch = make([]float32, ve.Gvar.AxisCount)
			}
			intermediateStart = startScratch[:ve.Gvar.AxisCount]
			for j := 0; j < ve.Gvar.AxisCount; j++ {
				v, err := readInt16(s, currHeaderOffset)
				if err != nil {
					return nil, err
				}
				intermediateStart[j] = float32(v) / 16384.0
				currHeaderOffset += 2
			}
			intermediateEnd = endScratch[:ve.Gvar.AxisCount]
			for j := 0; j < ve.Gvar.AxisCount; j++ {
				v, err := readInt16(s, currHeaderOffset)
				if err != nil {
					return nil, err
				}
				intermediateEnd[j] = float32(v) / 16384.0
				currHeaderOffset += 2
			}
		}

		if currDataOffset+int64(variationDataSize) > glyphEnd {
			return nil, errors.New("gvar tuple variation data exceeds glyph bounds")
		}

		scalar := ve.calculateScalar(peakTuple, intermediateStart, intermediateEnd)
		if scalar == 0 {
			currDataOffset += int64(variationDataSize)
			continue
		}

		if tupleDeltasX == nil && numPoints > 0 {
			tupleDeltasX = make([]float32, numPoints)
			tupleDeltasY = make([]float32, numPoints)
			touched = make([]bool, numPoints)
		} else {
			clear(tupleDeltasX)
			clear(tupleDeltasY)
			clear(touched)
		}

		tupleDataOffset := currDataOffset
		tupleEnd := tupleDataOffset + int64(variationDataSize)
		var nextDataOffset int64
		var tupleWork int64
		deltaValsScratch, nextDataOffset, tupleWork, err = ve.unpackDeltasInto(s, tupleDataOffset, tupleEnd, numPoints, tupleIndex, sharedPointIndices, tupleDeltasX, tupleDeltasY, touched, deltaValsScratch, *remainingOps)
		if err != nil {
			if tupleWork > *remainingOps {
				*remainingOps = 0
			}
			return nil, err
		}
		*remainingOps -= tupleWork
		if nextDataOffset > tupleEnd {
			return nil, errors.New("gvar unpacked tuple deltas exceed variationDataSize")
		}
		currDataOffset = tupleEnd

		if len(points) > 0 && len(contours) > 0 {
			contourCost := int64(len(contours))
			if contourCost > *remainingOps {
				*remainingOps = 0
				return nil, errors.New("gvar glyph variation work budget exceeded")
			}
			*remainingOps -= contourCost
			interpRefs = interpolateUntouchedDeltasInto(points, contours, tupleDeltasX, tupleDeltasY, touched, interpRefs)
		}
		for j := 0; j < numPoints; j++ {
			deltasX[j] += tupleDeltasX[j] * scalar
			deltasY[j] += tupleDeltasY[j] * scalar
		}
	}

	for i := range deltas {
		deltas[i].X = roundVariationDelta64(float64(deltasX[i]) * 64.0) // Convert back to 26.6
		deltas[i].Y = roundVariationDelta64(float64(deltasY[i]) * 64.0)
	}
	return deltas, nil
}

func (ve *VariationEngine) calculateScalar(peak, start, end []float32) float32 {
	return calculateTupleScalar(peak, start, end, ve.Coords)
}

func (ve *VariationEngine) unpackDeltas(s api.Stream, offset, limit int64, numPoints int, tupleIndex uint16, sharedPointIndices []int) ([]float32, []float32, []bool, int64, error) {
	dx := make([]float32, numPoints)
	dy := make([]float32, numPoints)
	touched := make([]bool, numPoints)
	_, next, _, err := ve.unpackDeltasInto(s, offset, limit, numPoints, tupleIndex, sharedPointIndices, dx, dy, touched, nil, maxGvarTuplePointOps)
	if err != nil {
		return nil, nil, nil, 0, err
	}
	return dx, dy, touched, next, nil
}

func (ve *VariationEngine) unpackDeltasInto(s api.Stream, offset, limit int64, numPoints int, tupleIndex uint16, sharedPointIndices []int, dx, dy []float32, touched []bool, deltaScratch []int16, remainingOps int64) ([]int16, int64, int64, error) {
	curr := offset
	pointIndices := sharedPointIndices

	if tupleIndex&0x2000 != 0 { // PRIVATE_POINT_NUMBERS
		count, next, err := unpackVariationPointIndicesLimit(s, curr, limit)
		if err != nil {
			return deltaScratch, 0, 0, err
		}
		pointIndices = count
		curr = next
	}

	work := int64(numPoints)
	if pointIndices != nil && int64(len(pointIndices)) > work {
		work = int64(len(pointIndices))
	}
	if work == 0 {
		work = 1
	}
	if work > remainingOps {
		return deltaScratch, 0, work, errors.New("gvar glyph variation work budget exceeded")
	}

	// Unpack X deltas
	dxValues, next, err := unpackVariationDeltaValuesLimitInto(s, curr, limit, len(pointIndices), numPoints, deltaScratch)
	if err != nil {
		return deltaScratch, 0, work, err
	}
	if cap(dxValues) > cap(deltaScratch) {
		deltaScratch = dxValues
	}
	curr = next

	if pointIndices == nil {
		for i := 0; i < numPoints; i++ {
			dx[i] = float32(dxValues[i])
			touched[i] = true
		}
	} else {
		for i, idx := range pointIndices {
			if idx >= 0 && idx < numPoints {
				dx[idx] = float32(dxValues[i])
				touched[idx] = true
			}
		}
	}

	// Unpack Y deltas (safely reuses deltaScratch after X deltas are copied)
	dyValues, next, err := unpackVariationDeltaValuesLimitInto(s, curr, limit, len(pointIndices), numPoints, deltaScratch)
	if err != nil {
		return deltaScratch, 0, work, err
	}
	if cap(dyValues) > cap(deltaScratch) {
		deltaScratch = dyValues
	}
	curr = next

	if pointIndices == nil {
		for i := 0; i < numPoints; i++ {
			dy[i] = float32(dyValues[i])
		}
	} else {
		for i, idx := range pointIndices {
			if idx >= 0 && idx < numPoints {
				dy[idx] = float32(dyValues[i])
			}
		}
	}

	return deltaScratch, curr, work, nil
}

func interpolateUntouchedDeltas(points []api.Vector, contours []int, dx, dy []float32, touched []bool) {
	_ = interpolateUntouchedDeltasInto(points, contours, dx, dy, touched, nil)
}

func interpolateUntouchedDeltasInto(points []api.Vector, contours []int, dx, dy []float32, touched []bool, refs []int) []int {
	if len(points) == 0 || len(contours) == 0 {
		return refs
	}
	refs = interpolateUntouchedDeltaAxis(points, contours, dx, touched, true, refs)
	refs = interpolateUntouchedDeltaAxis(points, contours, dy, touched, false, refs)
	return refs
}

func interpolateUntouchedDeltaAxis(points []api.Vector, contours []int, deltas []float32, touched []bool, useX bool, refs []int) []int {
	start := 0
	for _, end := range contours {
		if start < 0 || start >= len(points) {
			break
		}
		if end >= len(points) {
			end = len(points) - 1
		}
		if end < start {
			continue
		}

		refs = refs[:0]
		for i := start; i <= end; i++ {
			if touched[i] {
				refs = append(refs, i)
			}
		}
		switch len(refs) {
		case 0:
		case 1:
			refDelta := deltas[refs[0]]
			for i := start; i <= end; i++ {
				if !touched[i] {
					deltas[i] = refDelta
				}
			}
		default:
			for i, ref1 := range refs {
				ref2 := refs[(i+1)%len(refs)]
				for p := nextContourPoint(ref1, start, end); p != ref2; p = nextContourPoint(p, start, end) {
					if !touched[p] {
						deltas[p] = interpolateDelta(pointCoord(points[p], useX), pointCoord(points[ref1], useX), deltas[ref1], pointCoord(points[ref2], useX), deltas[ref2])
					}
				}
			}
		}
		start = end + 1
	}
	return refs
}

func nextContourPoint(point, start, end int) int {
	if point >= end {
		return start
	}
	return point + 1
}

func pointCoord(point api.Vector, useX bool) float32 {
	if useX {
		return float32(point.X)
	}
	return float32(point.Y)
}

func interpolateDelta(coord, coord1 float32, delta1 float32, coord2 float32, delta2 float32) float32 {
	if coord1 == coord2 {
		return delta1
	}
	if coord1 < coord2 {
		if coord <= coord1 {
			return delta1
		}
		if coord >= coord2 {
			return delta2
		}
	} else {
		if coord <= coord2 {
			return delta2
		}
		if coord >= coord1 {
			return delta1
		}
	}
	return delta1 + (delta2-delta1)*(coord-coord1)/(coord2-coord1)
}

func (ve *VariationEngine) unpackPointIndices(s api.Stream, offset int64, totalPoints int) ([]int, int64, error) {
	return unpackVariationPointIndices(s, offset)
}

func (ve *VariationEngine) unpackDeltaValues(s api.Stream, offset int64, count int, numPoints int) ([]int16, int64, error) {
	return unpackVariationDeltaValues(s, offset, count, numPoints)
}

func ParseFvar(s api.Stream) (*FvarTable, error) {
	if s == nil || s.Size() < 16 {
		return nil, errors.New("fvar table too short")
	}
	major, err := readUint16(s, 0)
	if err != nil {
		return nil, err
	}
	minor, err := readUint16(s, 2)
	if err != nil {
		return nil, err
	}
	if major != 1 || minor != 0 {
		return nil, fmt.Errorf("unsupported fvar version: %d.%d", major, minor)
	}
	axesOffset, err := readUint16(s, 4)
	if err != nil {
		return nil, err
	}
	axisCount, err := readUint16(s, 8)
	if err != nil {
		return nil, err
	}
	if axisCount > maxVariationAxes {
		return nil, fmt.Errorf("fvar axis count %d exceeds maximum %d", axisCount, maxVariationAxes)
	}
	axisSize, err := readUint16(s, 10)
	if err != nil {
		return nil, err
	}
	instanceCount, err := readUint16(s, 12)
	if err != nil {
		return nil, err
	}
	instanceSize, err := readUint16(s, 14)
	if err != nil {
		return nil, err
	}
	if axisSize < 20 {
		return nil, errors.New("fvar axis record size too small")
	}
	axisRecordsSize := int64(axisCount) * int64(axisSize)
	if !hasRange(s, int64(axesOffset), axisRecordsSize) {
		return nil, errors.New("fvar axis records truncated")
	}
	baseInstanceSize := int64(axisCount)*4 + 4
	instanceSize64 := int64(instanceSize)
	if instanceCount > 0 && instanceSize64 != baseInstanceSize && instanceSize64 != baseInstanceSize+2 {
		return nil, errors.New("fvar invalid instance record size")
	}
	instancesOffset := int64(axesOffset) + axisRecordsSize
	if instanceCount > 0 && !hasRange(s, instancesOffset, int64(instanceCount)*instanceSize64) {
		return nil, errors.New("fvar instance records truncated")
	}

	fvar := &FvarTable{
		Axes:      make([]AxisRecord, axisCount),
		Instances: make([]InstanceRecord, instanceCount),
	}
	for i := 0; i < int(axisCount); i++ {
		off := int64(axesOffset) + int64(i)*int64(axisSize)
		if fvar.Axes[i].Tag, err = readUint32(s, off); err != nil {
			return nil, err
		}
		minV, err := readInt32(s, off+4)
		if err != nil {
			return nil, err
		}
		defV, err := readInt32(s, off+8)
		if err != nil {
			return nil, err
		}
		maxV, err := readInt32(s, off+12)
		if err != nil {
			return nil, err
		}
		fvar.Axes[i].MinValue = Fixed(minV)
		fvar.Axes[i].DefaultValue = Fixed(defV)
		fvar.Axes[i].MaxValue = Fixed(maxV)
		if fvar.Axes[i].Flags, err = readUint16(s, off+16); err != nil {
			return nil, err
		}
		if fvar.Axes[i].AxisNameID, err = readUint16(s, off+18); err != nil {
			return nil, err
		}
		if fvar.Axes[i].MinValue > fvar.Axes[i].DefaultValue || fvar.Axes[i].DefaultValue > fvar.Axes[i].MaxValue {
			return nil, fmt.Errorf("fvar axis %d has invalid min/default/max values", i)
		}
	}
	for i := 0; i < int(instanceCount); i++ {
		off := instancesOffset + int64(i)*instanceSize64
		instance := &fvar.Instances[i]
		if instance.SubfamilyNameID, err = readUint16(s, off); err != nil {
			return nil, err
		}
		if instance.Flags, err = readUint16(s, off+2); err != nil {
			return nil, err
		}
		instance.Coordinates = make([]Fixed, axisCount)
		coordOff := off + 4
		for j := 0; j < int(axisCount); j++ {
			v, err := readInt32(s, coordOff+int64(j)*4)
			if err != nil {
				return nil, err
			}
			instance.Coordinates[j] = Fixed(v)
		}
		if instanceSize64 >= baseInstanceSize+2 {
			if instance.PostScriptNameID, err = readUint16(s, off+baseInstanceSize); err != nil {
				return nil, err
			}
		}
	}
	return fvar, nil
}

func ParseGvar(s api.Stream) (*GvarTable, error) {
	if s == nil || !hasRange(s, 0, 20) {
		return nil, errors.New("gvar table too short")
	}
	if s.Size() > maxVarTableStreamBytes {
		return nil, fmt.Errorf("gvar table size %d exceeds maximum allowed table size", s.Size())
	}
	major, err := readUint16(s, 0)
	if err != nil {
		return nil, err
	}
	minor, err := readUint16(s, 2)
	if err != nil {
		return nil, err
	}
	if major != 1 || minor != 0 {
		return nil, fmt.Errorf("unsupported gvar version: %d.%d", major, minor)
	}
	axisCount, err := readUint16(s, 4)
	if err != nil {
		return nil, err
	}
	if axisCount > maxVariationAxes {
		return nil, fmt.Errorf("gvar axis count %d exceeds maximum %d", axisCount, maxVariationAxes)
	}
	sharedTupleCount, err := readUint16(s, 6)
	if err != nil {
		return nil, err
	}
	sharedTuplesOffset, err := readUint32(s, 8)
	if err != nil {
		return nil, err
	}
	glyphCount, err := readUint16(s, 12)
	if err != nil {
		return nil, err
	}
	flags, err := readUint16(s, 14)
	if err != nil {
		return nil, err
	}
	glyphDataArrayOffset, err := readUint32(s, 16)
	if err != nil {
		return nil, err
	}

	offsetSize := int64(2)
	if flags&0x0001 != 0 {
		offsetSize = 4
	}
	offsetCount := int(glyphCount) + 1
	if !hasRange(s, 20, int64(offsetCount)*offsetSize) {
		return nil, errors.New("gvar glyph offset array out of bounds")
	}
	if sharedTupleCount > 0 {
		sharedBytes := int64(sharedTupleCount) * int64(axisCount) * 2
		sharedAllocBytes := int64(sharedTupleCount)*24 + int64(sharedTupleCount)*int64(axisCount)*4
		if sharedBytes > maxGvarSharedTupleBytes || sharedAllocBytes > maxGvarSharedTupleBytes {
			return nil, errors.New("gvar shared tuples exceed maximum allowed size")
		}
		if !hasRange(s, int64(sharedTuplesOffset), sharedBytes) {
			return nil, errors.New("gvar shared tuples out of bounds")
		}
	}

	gvar := &GvarTable{
		Stream:           s,
		Flags:            flags,
		GlyphDataOffsets: make([]uint32, offsetCount),
		AxisCount:        int(axisCount),
	}
	if sharedTupleCount > 0 {
		ac := int(axisCount)
		gvar.SharedTuples = make([][]float32, int(sharedTupleCount))
		var flat []float32
		if ac > 0 {
			flat = make([]float32, int(sharedTupleCount)*ac)
		}
		for i := 0; i < int(sharedTupleCount); i++ {
			if ac > 0 {
				base := i * ac
				gvar.SharedTuples[i] = flat[base : base+ac : base+ac]
			} else {
				gvar.SharedTuples[i] = []float32{}
			}
			for j := 0; j < ac; j++ {
				v, err := readInt16(s, int64(sharedTuplesOffset)+int64(i)*int64(ac)*2+int64(j)*2)
				if err != nil {
					return nil, err
				}
				gvar.SharedTuples[i][j] = float32(v) / 16384.0
			}
		}
	}
	if int64(glyphDataArrayOffset) > s.Size() {
		return nil, errors.New("gvar glyph data array offset out of bounds")
	}
	streamSize := uint64(s.Size())
	for i := 0; i < offsetCount; i++ {
		off := int64(20) + int64(i)*offsetSize
		var absOff uint64
		if offsetSize == 2 {
			v, err := readUint16(s, off)
			if err != nil {
				return nil, err
			}
			absOff = uint64(glyphDataArrayOffset) + uint64(v)*2
		} else {
			v, err := readUint32(s, off)
			if err != nil {
				return nil, err
			}
			absOff = uint64(glyphDataArrayOffset) + uint64(v)
		}
		if absOff > 0xFFFFFFFF || (i < offsetCount-1 && absOff > streamSize) {
			return nil, errors.New("gvar glyph data offset out of bounds")
		}
		if i > 0 && uint32(absOff) < gvar.GlyphDataOffsets[i-1] {
			return nil, errors.New("gvar glyph data offsets are not monotonic")
		}
		gvar.GlyphDataOffsets[i] = uint32(absOff)
	}
	return gvar, nil
}

// CvarTable represents the 'cvar' control value variations table.
type CvarTable struct {
	MajorVersion     uint16
	MinorVersion     uint16
	AxisCount        int
	SharedCVTIndices []int
	Tuples           []CvarTupleVariation
	Stream           api.Stream
}

type CvarTupleVariation struct {
	VariationDataSize uint16
	TupleIndex        uint16
	PeakTuple         []float32
	IntermediateStart []float32
	IntermediateEnd   []float32
	dataOffset        int64
}

func ParseCvar(s api.Stream, axisCount int) (*CvarTable, error) {
	if axisCount < 0 {
		return nil, errors.New("cvar axis count cannot be negative")
	}
	if axisCount > maxVariationAxes {
		return nil, fmt.Errorf("cvar axis count %d exceeds maximum %d", axisCount, maxVariationAxes)
	}
	if s == nil || s.Size() < 8 {
		return nil, errors.New("cvar table too short")
	}
	major, err := readUint16(s, 0)
	if err != nil {
		return nil, err
	}
	minor, err := readUint16(s, 2)
	if err != nil {
		return nil, err
	}
	if major != 1 || minor != 0 {
		return nil, fmt.Errorf("unsupported cvar version: %d.%d", major, minor)
	}
	tupleVariationCount, err := readUint16(s, 4)
	if err != nil {
		return nil, err
	}
	dataOffset, err := readUint16(s, 6)
	if err != nil {
		return nil, err
	}
	count := int(tupleVariationCount & tupleCountMask)
	if int64(dataOffset) < 8 || int64(dataOffset) > s.Size() {
		return nil, errors.New("cvar data offset out of range")
	}

	t := &CvarTable{
		MajorVersion: major,
		MinorVersion: minor,
		AxisCount:    axisCount,
		Tuples:       make([]CvarTupleVariation, count),
		Stream:       s,
	}

	headerOffset := int64(8)
	for i := 0; i < count; i++ {
		if headerOffset+4 > int64(dataOffset) {
			return nil, errors.New("cvar tuple variation header truncated")
		}
		variationDataSize, err := readUint16(s, headerOffset)
		if err != nil {
			return nil, err
		}
		tupleIndex, err := readUint16(s, headerOffset+2)
		if err != nil {
			return nil, err
		}
		headerOffset += 4
		if tupleIndex&tupleEmbeddedPeak == 0 {
			return nil, fmt.Errorf("cvar tuple %d missing embedded peak tuple", i)
		}
		peak, next, err := readF2Dot14Tuple(s, headerOffset, axisCount)
		if err != nil {
			return nil, err
		}
		headerOffset = next
		if headerOffset > int64(dataOffset) {
			return nil, errors.New("cvar tuple variation header exceeds dataOffset")
		}

		var start, end []float32
		if tupleIndex&tupleIntermediateRegion != 0 {
			start, next, err = readF2Dot14Tuple(s, headerOffset, axisCount)
			if err != nil {
				return nil, err
			}
			headerOffset = next
			end, next, err = readF2Dot14Tuple(s, headerOffset, axisCount)
			if err != nil {
				return nil, err
			}
			headerOffset = next
			if headerOffset > int64(dataOffset) {
				return nil, errors.New("cvar tuple variation header exceeds dataOffset")
			}
		}

		t.Tuples[i] = CvarTupleVariation{
			VariationDataSize: variationDataSize,
			TupleIndex:        tupleIndex,
			PeakTuple:         peak,
			IntermediateStart: start,
			IntermediateEnd:   end,
		}
	}

	currDataOffset := int64(dataOffset)
	if tupleVariationCount&tupleSharedPointNumbers != 0 {
		sharedIndices, next, err := unpackVariationPointIndicesLimit(s, currDataOffset, s.Size())
		if err != nil {
			return nil, err
		}
		t.SharedCVTIndices = sharedIndices
		currDataOffset = next
	}
	for i := range t.Tuples {
		t.Tuples[i].dataOffset = currDataOffset
		currDataOffset += int64(t.Tuples[i].VariationDataSize)
		if currDataOffset > s.Size() {
			return nil, errors.New("cvar tuple variation data truncated")
		}
	}
	return t, nil
}

func (t *CvarTable) GetCVTDeltas(cvtCount int, coords []float32) ([]float32, error) {
	if cvtCount < 0 {
		return nil, errors.New("cvt count cannot be negative")
	}
	deltas := make([]float32, cvtCount)
	if t == nil {
		return deltas, nil
	}
	if t.Stream == nil {
		return nil, errors.New("cvar stream is nil")
	}

	var deltaScratch []int16
	var totalOps int64
	for i := range t.Tuples {
		tuple := &t.Tuples[i]
		axisCost := int64(len(tuple.PeakTuple))
		if tuple.IntermediateStart != nil {
			axisCost *= 3
		}
		if axisCost < 1 {
			axisCost = 1
		}
		totalOps += axisCost
		if totalOps > maxCvarTupleDeltaOps {
			return nil, errors.New("cvar variation work budget exceeded")
		}
		scalar := calculateTupleScalar(tuple.PeakTuple, tuple.IntermediateStart, tuple.IntermediateEnd, coords)
		if scalar == 0 {
			continue
		}

		curr := tuple.dataOffset
		tupleEnd := tuple.dataOffset + int64(tuple.VariationDataSize)
		if curr < 0 || tupleEnd < curr || tupleEnd > t.Stream.Size() {
			return nil, errors.New("cvar tuple variation data out of bounds")
		}

		pointIndices := t.SharedCVTIndices
		if tuple.TupleIndex&tuplePrivatePoints != 0 {
			privateIndices, next, err := unpackVariationPointIndicesLimit(t.Stream, curr, tupleEnd)
			if err != nil {
				return nil, err
			}
			if next > tupleEnd {
				return nil, errors.New("cvar private point numbers exceed variationDataSize")
			}
			pointIndices = privateIndices
			curr = next
		}

		deltaCount := len(pointIndices)
		if pointIndices == nil {
			deltaCount = cvtCount
		}
		work := int64(deltaCount)
		if work == 0 {
			work = 1
		}
		totalOps += work
		if totalOps > maxCvarTupleDeltaOps {
			return nil, errors.New("cvar variation work budget exceeded")
		}
		values, next, err := unpackVariationDeltaValuesLimitInto(t.Stream, curr, tupleEnd, deltaCount, cvtCount, deltaScratch)
		if err != nil {
			return nil, err
		}
		if cap(values) > cap(deltaScratch) {
			deltaScratch = values
		}
		if next > tupleEnd {
			return nil, errors.New("cvar unpacked tuple deltas exceed variationDataSize")
		}
		if pointIndices == nil {
			for i := 0; i < cvtCount; i++ {
				deltas[i] += float32(values[i]) * scalar
			}
			continue
		}
		for i, idx := range pointIndices {
			if idx >= 0 && idx < cvtCount {
				deltas[idx] += float32(values[i]) * scalar
			}
		}
	}
	return deltas, nil
}

func (t *CvarTable) ApplyCVTDeltas(cvt []int32, coords []float32) error {
	deltas, err := t.GetCVTDeltas(len(cvt), coords)
	if err != nil {
		return err
	}
	for i := range cvt {
		cvt[i] += roundVariationDelta(deltas[i])
	}
	return nil
}

// Item Variation Store

type VariationRegion struct {
	StartCoord float32
	PeakCoord  float32
	EndCoord   float32
}

type VariationRegionList struct {
	AxisCount int
	Regions   [][]VariationRegion
}

type VariationData struct {
	ItemCount       uint16
	ShortDeltaCount uint16
	RegionIndices   []uint16
	LongWords       bool
	Deltas          [][]int32
}

type ivsScalarCache struct {
	coords   []float32
	scalars  []float32
	computed []bool
	ready    bool
}

func (c *ivsScalarCache) matches(coords []float32, nRegions int) bool {
	if !c.ready || len(c.scalars) != nRegions || len(c.coords) != len(coords) {
		return false
	}
	for i := range coords {
		if math.Float32bits(c.coords[i]) != math.Float32bits(coords[i]) {
			return false
		}
	}
	return true
}

func (c *ivsScalarCache) reset(coords []float32, nRegions int) {
	if cap(c.coords) >= len(coords) {
		c.coords = c.coords[:len(coords)]
	} else {
		c.coords = make([]float32, len(coords))
	}
	copy(c.coords, coords)
	if cap(c.scalars) >= nRegions {
		c.scalars = c.scalars[:nRegions]
	} else {
		c.scalars = make([]float32, nRegions)
	}
	if cap(c.computed) >= nRegions {
		c.computed = c.computed[:nRegions]
		clear(c.computed)
	} else {
		c.computed = make([]bool, nRegions)
	}
	c.ready = true
}

type ItemVariationStore struct {
	RegionList VariationRegionList
	Data       []VariationData

	parsed             bool
	hasNonZeroAtOrigin bool
	cacheMu            sync.RWMutex
	scalarCache        ivsScalarCache
}

func coordsAllZero(coords []float32, axisCount int) bool {
	limit := len(coords)
	if axisCount >= 0 && axisCount < limit {
		limit = axisCount
	}
	for i := 0; i < limit; i++ {
		if coords[i] != 0 {
			return false
		}
	}
	return true
}

func (ivs *ItemVariationStore) GetDelta(outerIndex, innerIndex int, coords []float32) float32 {
	if ivs == nil || outerIndex < 0 || innerIndex < 0 {
		return 0
	}
	if outerIndex == 0xFFFF && innerIndex == 0xFFFF {
		return 0
	}
	if outerIndex >= len(ivs.Data) {
		return 0
	}
	regions := ivs.RegionList.Regions
	nRegions := len(regions)
	if nRegions == 0 {
		return 0
	}
	data := &ivs.Data[outerIndex]
	if innerIndex >= int(data.ItemCount) || innerIndex >= len(data.Deltas) {
		return 0
	}
	row := data.Deltas[innerIndex]
	n := len(data.RegionIndices)
	if len(row) < n {
		n = len(row)
	}
	if n == 0 {
		return 0
	}

	effectiveCoords := coords
	if ivs.parsed && ivs.RegionList.AxisCount >= 0 && len(effectiveCoords) > ivs.RegionList.AxisCount {
		effectiveCoords = effectiveCoords[:ivs.RegionList.AxisCount]
	}
	if ivs.parsed && !ivs.hasNonZeroAtOrigin && coordsAllZero(effectiveCoords, ivs.RegionList.AxisCount) {
		return 0
	}

	// Fast path: use cached per-region scalars under read lock.
	ivs.cacheMu.RLock()
	if ivs.scalarCache.matches(effectiveCoords, nRegions) {
		var totalDelta float32
		allCached := true
		for i := 0; i < n; i++ {
			regionIndex := int(data.RegionIndices[i])
			if regionIndex >= nRegions {
				continue
			}
			if !ivs.scalarCache.computed[regionIndex] {
				allCached = false
				break
			}
			if scalar := ivs.scalarCache.scalars[regionIndex]; scalar != 0 {
				totalDelta += float32(row[i]) * scalar
			}
		}
		ivs.cacheMu.RUnlock()
		if allCached {
			return totalDelta
		}
	} else {
		ivs.cacheMu.RUnlock()
	}

	// Slow path: populate missing region scalars once per unique region under write lock.
	ivs.cacheMu.Lock()
	if !ivs.scalarCache.matches(effectiveCoords, nRegions) {
		ivs.scalarCache.reset(effectiveCoords, nRegions)
	}
	var totalDelta float32
	for i := 0; i < n; i++ {
		regionIndex := int(data.RegionIndices[i])
		if regionIndex >= nRegions {
			continue
		}
		if !ivs.scalarCache.computed[regionIndex] {
			ivs.scalarCache.scalars[regionIndex] = calculateScalar(regions[regionIndex], effectiveCoords)
			ivs.scalarCache.computed[regionIndex] = true
		}
		if scalar := ivs.scalarCache.scalars[regionIndex]; scalar != 0 {
			totalDelta += float32(row[i]) * scalar
		}
	}
	ivs.cacheMu.Unlock()
	return totalDelta
}

func calculateScalar(region []VariationRegion, coords []float32) float32 {
	var scalar float32 = 1.0
	for i := 0; i < len(region); i++ {
		r := region[i]
		var curr float32
		if i < len(coords) {
			curr = coords[i]
		}

		if r.PeakCoord == 0 || curr == r.PeakCoord {
			continue
		}
		if !(curr > r.StartCoord && curr < r.EndCoord) {
			return 0
		}
		if curr < r.PeakCoord {
			denom := r.PeakCoord - r.StartCoord
			if denom == 0 {
				return 0
			}
			scalar *= (curr - r.StartCoord) / denom
		} else {
			denom := r.EndCoord - r.PeakCoord
			if denom == 0 {
				return 0
			}
			scalar *= (r.EndCoord - curr) / denom
		}
	}
	return scalar
}

const (
	maxIVSTotalDeltaEntries         = 4 << 20 // 4,194,304 entries (~16 MiB)
	maxDeltaSetIndexMapCount uint32 = 1 << 20
)

func ParseItemVariationStore(s api.Stream, offset int64) (*ItemVariationStore, error) {
	if s == nil || !hasRange(s, offset, 8) {
		return nil, errors.New("ItemVariationStore header truncated")
	}
	format, err := readUint16(s, offset)
	if err != nil {
		return nil, err
	}
	if format != 1 {
		return nil, fmt.Errorf("unsupported ItemVariationStore format: %d", format)
	}
	regionListOffset, err := readUint32(s, offset+2)
	if err != nil {
		return nil, err
	}
	dataCount, err := readUint16(s, offset+6)
	if err != nil {
		return nil, err
	}
	if !hasRange(s, offset+8, int64(dataCount)*4) {
		return nil, errors.New("ItemVariationStore data offsets truncated")
	}
	dataOffsets := make([]uint32, dataCount)
	for i := 0; i < int(dataCount); i++ {
		if dataOffsets[i], err = readUint32(s, offset+8+int64(i*4)); err != nil {
			return nil, err
		}
	}

	ivs := &ItemVariationStore{
		Data: make([]VariationData, dataCount),
	}

	// Parse Region List
	rlOff := offset + int64(regionListOffset)
	if regionListOffset == 0 || !hasRange(s, rlOff, 4) {
		return nil, errors.New("ItemVariationStore region list offset out of range")
	}
	axisCount, err := readUint16(s, rlOff)
	if err != nil {
		return nil, err
	}
	if axisCount > maxVariationAxes {
		return nil, fmt.Errorf("ItemVariationStore axis count %d exceeds maximum %d", axisCount, maxVariationAxes)
	}
	regionCount, err := readUint16(s, rlOff+2)
	if err != nil {
		return nil, err
	}
	if regionCount&0x8000 != 0 {
		return nil, errors.New("ItemVariationStore region count reserved bit set")
	}
	regionEntries := 6*int64(regionCount) + 3*int64(regionCount)*int64(axisCount)
	if regionEntries > maxIVSTotalDeltaEntries {
		return nil, errors.New("ItemVariationStore region list exceeds maximum entry limit")
	}
	regionListSize := int64(4) + int64(regionCount)*int64(axisCount)*6
	if !hasRange(s, rlOff, regionListSize) {
		return nil, errors.New("ItemVariationStore region list truncated")
	}
	ivs.RegionList.AxisCount = int(axisCount)
	hasNonZeroAtOrigin := false
	if regionCount > 0 && axisCount > 0 {
		rc := int(regionCount)
		ac := int(axisCount)
		flatRegions := make([]VariationRegion, rc*ac)
		ivs.RegionList.Regions = make([][]VariationRegion, rc)
		for i := 0; i < rc; i++ {
			base := i * ac
			row := flatRegions[base : base+ac : base+ac]
			ivs.RegionList.Regions[i] = row
			regionHasActiveAxis := false
			for j := 0; j < ac; j++ {
				off := rlOff + 4 + int64(i)*int64(ac)*6 + int64(j)*6
				v1, err := readInt16(s, off)
				if err != nil {
					return nil, err
				}
				v2, err := readInt16(s, off+2)
				if err != nil {
					return nil, err
				}
				v3, err := readInt16(s, off+4)
				if err != nil {
					return nil, err
				}
				region := VariationRegion{
					StartCoord: float32(v1) / 16384.0,
					PeakCoord:  float32(v2) / 16384.0,
					EndCoord:   float32(v3) / 16384.0,
				}
				if err := validateVariationRegion(region); err != nil {
					return nil, fmt.Errorf("ItemVariationStore region %d axis %d: %w", i, j, err)
				}
				if region.PeakCoord != 0 {
					regionHasActiveAxis = true
				}
				row[j] = region
			}
			if !regionHasActiveAxis {
				hasNonZeroAtOrigin = true
			}
		}
	}
	ivs.parsed = true
	ivs.hasNonZeroAtOrigin = hasNonZeroAtOrigin

	// Collect unique non-zero ItemVariationData offsets sorted ascending so
	// exact offset aliasing is memoized while partial byte-range overlaps between
	// distinct subtables are rejected in O(N log N).
	var uniqueOffsets []uint32
	if dataCount > 0 {
		uniqueOffsets = make([]uint32, 0, dataCount)
		for _, relOff := range dataOffsets {
			if relOff != 0 {
				uniqueOffsets = append(uniqueOffsets, relOff)
			}
		}
		slices.Sort(uniqueOffsets)
		uniqueOffsets = slices.Compact(uniqueOffsets)
	}

	parsedData := make(map[uint32]VariationData, len(uniqueOffsets))
	totalDeltaEntries := regionEntries
	var prevSubEnd int64 = -1
	for _, relOff := range uniqueOffsets {
		dOff := offset + int64(relOff)
		if prevSubEnd >= 0 && dOff < prevSubEnd {
			return nil, errors.New("ItemVariationData subtables overlap")
		}
		if !hasRange(s, dOff, 6) {
			return nil, errors.New("ItemVariationData header truncated")
		}
		itemCount, err := readUint16(s, dOff)
		if err != nil {
			return nil, err
		}
		wordDeltaCountField, err := readUint16(s, dOff+2)
		if err != nil {
			return nil, err
		}
		regionIndexCount, err := readUint16(s, dOff+4)
		if err != nil {
			return nil, err
		}
		if regionIndexCount > maxIVSRegionIndices {
			return nil, fmt.Errorf("ItemVariationData region index count %d exceeds maximum %d", regionIndexCount, maxIVSRegionIndices)
		}
		longWords := wordDeltaCountField&0x8000 != 0
		wordDeltaCount := wordDeltaCountField & 0x7FFF
		if wordDeltaCount > regionIndexCount {
			return nil, errors.New("ItemVariationData word delta count exceeds region index count")
		}
		regionIndicesSize := int64(regionIndexCount) * 2
		if !hasRange(s, dOff+6, regionIndicesSize) {
			return nil, errors.New("ItemVariationData region indices truncated")
		}
		rowSize := itemVariationDeltaRowSize(regionIndexCount, wordDeltaCount, longWords)
		deltaBytes := int64(itemCount) * rowSize
		if !hasRange(s, dOff+6+regionIndicesSize, deltaBytes) {
			return nil, errors.New("ItemVariationData delta sets truncated")
		}
		subEnd := dOff + 6 + regionIndicesSize + deltaBytes

		// Account for VariationData struct, RegionIndices, [][]int32 slice headers
		// (24 bytes = 6 int32 units each), and flattened []int32 delta backing storage.
		entries := 6 + int64(regionIndexCount) + 6*int64(itemCount) + int64(itemCount)*int64(regionIndexCount)
		if entries < 0 || entries > maxIVSTotalDeltaEntries-totalDeltaEntries {
			return nil, errors.New("ItemVariationStore exceeds maximum delta entry limit")
		}
		totalDeltaEntries += entries

		data := VariationData{
			ItemCount:       itemCount,
			ShortDeltaCount: wordDeltaCount,
			LongWords:       longWords,
		}
		if regionIndexCount > 0 {
			data.RegionIndices = make([]uint16, regionIndexCount)
			for j := 0; j < int(regionIndexCount); j++ {
				idx, err := readUint16(s, dOff+6+int64(j*2))
				if err != nil {
					return nil, err
				}
				if idx >= regionCount {
					return nil, errors.New("ItemVariationData region index out of range")
				}
				data.RegionIndices[j] = idx
			}
		}

		if itemCount > 0 && regionIndexCount > 0 {
			deltasOff := dOff + 6 + regionIndicesSize
			ic := int(itemCount)
			rc := int(regionIndexCount)
			flat := make([]int32, ic*rc)
			data.Deltas = make([][]int32, ic)
			for j := 0; j < ic; j++ {
				base := j * rc
				row := flat[base : base+rc : base+rc]
				data.Deltas[j] = row
				for k := 0; k < rc; k++ {
					if longWords {
						if k < int(wordDeltaCount) {
							v, err := readInt32(s, deltasOff)
							if err != nil {
								return nil, err
							}
							row[k] = v
							deltasOff += 4
						} else {
							v, err := readInt16(s, deltasOff)
							if err != nil {
								return nil, err
							}
							row[k] = int32(v)
							deltasOff += 2
						}
					} else {
						if k < int(wordDeltaCount) {
							v, err := readInt16(s, deltasOff)
							if err != nil {
								return nil, err
							}
							row[k] = int32(v)
							deltasOff += 2
						} else {
							v, err := readByte(s, deltasOff)
							if err != nil {
								return nil, err
							}
							row[k] = int32(int8(v))
							deltasOff++
						}
					}
				}
			}
		}
		parsedData[relOff] = data
		prevSubEnd = subEnd
	}
	for i, relOff := range dataOffsets {
		if relOff == 0 {
			continue
		}
		ivs.Data[i] = parsedData[relOff]
	}

	return ivs, nil
}

type DeltaSetIndexMap struct {
	Indices []uint32 // (outerIndex << 16) | innerIndex
}

func ParseDeltaSetIndexMap(s api.Stream, offset int64) (*DeltaSetIndexMap, error) {
	if s == nil || !hasRange(s, offset, 2) {
		return nil, errors.New("DeltaSetIndexMap header truncated")
	}
	format, err := readByte(s, offset)
	if err != nil {
		return nil, err
	}
	entryFormatByte, err := readByte(s, offset+1)
	if err != nil {
		return nil, err
	}
	entryFormat := uint16(entryFormatByte)
	var mapCount uint32
	var dataOff int64
	switch format {
	case 0:
		if !hasRange(s, offset, 4) {
			return nil, errors.New("DeltaSetIndexMap format 0 header truncated")
		}
		v, err := readUint16(s, offset+2)
		if err != nil {
			return nil, err
		}
		mapCount = uint32(v)
		dataOff = offset + 4
	case 1:
		if !hasRange(s, offset, 6) {
			return nil, errors.New("DeltaSetIndexMap format 1 header truncated")
		}
		mapCount, err = readUint32(s, offset+2)
		if err != nil {
			return nil, err
		}
		dataOff = offset + 6
	default:
		return nil, fmt.Errorf("unsupported DeltaSetIndexMap format: %d", format)
	}
	if entryFormat&0x00C0 != 0 {
		return nil, errors.New("DeltaSetIndexMap entry format reserved bits set")
	}
	if mapCount > maxDeltaSetIndexMapCount || uint64(mapCount) > uint64(maxInt()) {
		return nil, errors.New("DeltaSetIndexMap map count too large")
	}

	innerIndexBitCnt := int((entryFormat & 0x000F) + 1)
	entrySize := int(((entryFormat & 0x0030) >> 4) + 1)
	if !hasRange(s, dataOff, int64(mapCount)*int64(entrySize)) {
		return nil, errors.New("DeltaSetIndexMap map data truncated")
	}

	m := &DeltaSetIndexMap{
		Indices: make([]uint32, mapCount),
	}
	for i := 0; i < int(mapCount); i++ {
		var entry uint32
		if entrySize == 1 {
			v, err := readByte(s, dataOff)
			if err != nil {
				return nil, err
			}
			entry = uint32(v)
		} else if entrySize == 2 {
			v, err := readUint16(s, dataOff)
			if err != nil {
				return nil, err
			}
			entry = uint32(v)
		} else if entrySize == 3 {
			v1, err := readByte(s, dataOff)
			if err != nil {
				return nil, err
			}
			v2, err := readByte(s, dataOff+1)
			if err != nil {
				return nil, err
			}
			v3, err := readByte(s, dataOff+2)
			if err != nil {
				return nil, err
			}
			entry = uint32(v1)<<16 | uint32(v2)<<8 | uint32(v3)
		} else if entrySize == 4 {
			v, err := readUint32(s, dataOff)
			if err != nil {
				return nil, err
			}
			entry = v
		}
		dataOff += int64(entrySize)

		outerIndex := entry >> innerIndexBitCnt
		if outerIndex > 0xFFFF {
			return nil, fmt.Errorf("DeltaSetIndexMap outer index %d out of range", outerIndex)
		}
		innerIndex := entry & ((uint32(1) << innerIndexBitCnt) - 1)
		m.Indices[i] = (outerIndex << 16) | innerIndex
	}
	return m, nil
}

// HVAR Table

type HVARTable struct {
	MajorVersion        uint16
	MinorVersion        uint16
	ItemVariationStore  *ItemVariationStore
	AdvanceWidthMapping *DeltaSetIndexMap
	LsbMapping          *DeltaSetIndexMap
	RsbMapping          *DeltaSetIndexMap
}

func (t *HVARTable) GetAdvanceDelta(glyphIndex int, coords []float32) float32 {
	if t == nil || t.ItemVariationStore == nil {
		return 0
	}
	outer, inner, ok := metricDeltaSetIndex(glyphIndex, t.AdvanceWidthMapping, true)
	if !ok {
		return 0
	}
	return t.ItemVariationStore.GetDelta(outer, inner, coords)
}

func (t *HVARTable) GetLSBDelta(glyphIndex int, coords []float32) float32 {
	if t == nil || t.ItemVariationStore == nil || t.LsbMapping == nil {
		return 0
	}
	outer, inner, ok := metricDeltaSetIndex(glyphIndex, t.LsbMapping, false)
	if !ok {
		return 0
	}
	return t.ItemVariationStore.GetDelta(outer, inner, coords)
}

func ParseHVAR(s api.Stream) (*HVARTable, error) {
	if s == nil || s.Size() < 20 {
		return nil, errors.New("HVAR table too short")
	}
	major, err := readUint16(s, 0)
	if err != nil {
		return nil, err
	}
	minor, err := readUint16(s, 2)
	if err != nil {
		return nil, err
	}
	if major != 1 || minor != 0 {
		return nil, fmt.Errorf("unsupported HVAR version: %d.%d", major, minor)
	}
	ivsOff, err := readUint32(s, 4)
	if err != nil {
		return nil, err
	}
	advMapOff, err := readUint32(s, 8)
	if err != nil {
		return nil, err
	}
	lsbMapOff, err := readUint32(s, 12)
	if err != nil {
		return nil, err
	}
	rsbMapOff, err := readUint32(s, 16)
	if err != nil {
		return nil, err
	}
	if ivsOff == 0 || int64(ivsOff) >= s.Size() {
		return nil, errors.New("HVAR item variation store offset out of range")
	}

	t := &HVARTable{
		MajorVersion: major,
		MinorVersion: minor,
	}
	t.ItemVariationStore, err = ParseItemVariationStore(s, int64(ivsOff))
	if err != nil {
		return nil, err
	}
	parsedMaps := make(map[uint32]*DeltaSetIndexMap)
	parseMap := func(off uint32) (*DeltaSetIndexMap, error) {
		if off == 0 {
			return nil, nil
		}
		if cached, ok := parsedMaps[off]; ok {
			return cached, nil
		}
		m, err := ParseDeltaSetIndexMap(s, int64(off))
		if err != nil {
			return nil, err
		}
		parsedMaps[off] = m
		return m, nil
	}
	if t.AdvanceWidthMapping, err = parseMap(advMapOff); err != nil {
		return nil, err
	}
	if t.LsbMapping, err = parseMap(lsbMapOff); err != nil {
		return nil, err
	}
	if t.RsbMapping, err = parseMap(rsbMapOff); err != nil {
		return nil, err
	}
	return t, nil
}

// VVAR Table

type VVARTable struct {
	MajorVersion         uint16
	MinorVersion         uint16
	ItemVariationStore   *ItemVariationStore
	AdvanceHeightMapping *DeltaSetIndexMap
	TsbMapping           *DeltaSetIndexMap
	BsbMapping           *DeltaSetIndexMap
	VOrgMapping          *DeltaSetIndexMap
}

func (t *VVARTable) GetAdvanceHeightDelta(glyphIndex int, coords []float32) float32 {
	if t == nil || t.ItemVariationStore == nil {
		return 0
	}
	outer, inner, ok := metricDeltaSetIndex(glyphIndex, t.AdvanceHeightMapping, true)
	if !ok {
		return 0
	}
	return t.ItemVariationStore.GetDelta(outer, inner, coords)
}

func (t *VVARTable) GetTSBDelta(glyphIndex int, coords []float32) float32 {
	if t == nil || t.ItemVariationStore == nil || t.TsbMapping == nil {
		return 0
	}
	outer, inner, ok := metricDeltaSetIndex(glyphIndex, t.TsbMapping, false)
	if !ok {
		return 0
	}
	return t.ItemVariationStore.GetDelta(outer, inner, coords)
}

func (t *VVARTable) GetBSBDelta(glyphIndex int, coords []float32) float32 {
	if t == nil || t.ItemVariationStore == nil || t.BsbMapping == nil {
		return 0
	}
	outer, inner, ok := metricDeltaSetIndex(glyphIndex, t.BsbMapping, false)
	if !ok {
		return 0
	}
	return t.ItemVariationStore.GetDelta(outer, inner, coords)
}

func (t *VVARTable) GetVOrgDelta(glyphIndex int, coords []float32) float32 {
	if t == nil || t.ItemVariationStore == nil || t.VOrgMapping == nil {
		return 0
	}
	outer, inner, ok := metricDeltaSetIndex(glyphIndex, t.VOrgMapping, false)
	if !ok {
		return 0
	}
	return t.ItemVariationStore.GetDelta(outer, inner, coords)
}

func ParseVVAR(s api.Stream) (*VVARTable, error) {
	if s == nil || s.Size() < 24 {
		return nil, errors.New("VVAR table too short")
	}
	major, err := readUint16(s, 0)
	if err != nil {
		return nil, err
	}
	minor, err := readUint16(s, 2)
	if err != nil {
		return nil, err
	}
	if major != 1 || minor != 0 {
		return nil, fmt.Errorf("unsupported VVAR version: %d.%d", major, minor)
	}
	ivsOff, err := readUint32(s, 4)
	if err != nil {
		return nil, err
	}
	advMapOff, err := readUint32(s, 8)
	if err != nil {
		return nil, err
	}
	tsbMapOff, err := readUint32(s, 12)
	if err != nil {
		return nil, err
	}
	bsbMapOff, err := readUint32(s, 16)
	if err != nil {
		return nil, err
	}
	vorgMapOff, err := readUint32(s, 20)
	if err != nil {
		return nil, err
	}
	if ivsOff == 0 || int64(ivsOff) >= s.Size() {
		return nil, errors.New("VVAR item variation store offset out of range")
	}

	t := &VVARTable{
		MajorVersion: major,
		MinorVersion: minor,
	}
	t.ItemVariationStore, err = ParseItemVariationStore(s, int64(ivsOff))
	if err != nil {
		return nil, err
	}
	parsedMaps := make(map[uint32]*DeltaSetIndexMap)
	parseMap := func(off uint32) (*DeltaSetIndexMap, error) {
		if off == 0 {
			return nil, nil
		}
		if cached, ok := parsedMaps[off]; ok {
			return cached, nil
		}
		m, err := ParseDeltaSetIndexMap(s, int64(off))
		if err != nil {
			return nil, err
		}
		parsedMaps[off] = m
		return m, nil
	}
	if t.AdvanceHeightMapping, err = parseMap(advMapOff); err != nil {
		return nil, err
	}
	if t.TsbMapping, err = parseMap(tsbMapOff); err != nil {
		return nil, err
	}
	if t.BsbMapping, err = parseMap(bsbMapOff); err != nil {
		return nil, err
	}
	if t.VOrgMapping, err = parseMap(vorgMapOff); err != nil {
		return nil, err
	}
	return t, nil
}

// MVAR Table

type MVARValueRecord struct {
	ValueTag           uint32
	DeltaSetOuterIndex uint16
	DeltaSetInnerIndex uint16
}

type MVARTable struct {
	MajorVersion       uint16
	MinorVersion       uint16
	ValueRecords       []MVARValueRecord
	ItemVariationStore *ItemVariationStore
	sorted             bool
}

func ParseMVAR(s api.Stream) (*MVARTable, error) {
	if s == nil || s.Size() < 12 {
		return nil, errors.New("MVAR table too short")
	}
	major, err := readUint16(s, 0)
	if err != nil {
		return nil, err
	}
	minor, err := readUint16(s, 2)
	if err != nil {
		return nil, err
	}
	if major != 1 || minor != 0 {
		return nil, fmt.Errorf("unsupported MVAR version: %d.%d", major, minor)
	}
	valueRecordSize, err := readUint16(s, 6)
	if err != nil {
		return nil, err
	}
	valueRecordCount, err := readUint16(s, 8)
	if err != nil {
		return nil, err
	}
	ivsOff, err := readUint16(s, 10)
	if err != nil {
		return nil, err
	}
	if valueRecordSize == 0 {
		return nil, errors.New("MVAR value record size cannot be zero")
	}
	if valueRecordCount > 0 && valueRecordSize < 8 {
		return nil, errors.New("MVAR value record size too small")
	}
	if valueRecordCount > 0 && ivsOff == 0 {
		return nil, errors.New("MVAR item variation store offset missing")
	}
	recordsEnd := int64(12) + int64(valueRecordCount)*int64(valueRecordSize)
	if recordsEnd > s.Size() {
		return nil, errors.New("MVAR value records truncated")
	}

	t := &MVARTable{
		MajorVersion: major,
		MinorVersion: minor,
		ValueRecords: make([]MVARValueRecord, valueRecordCount),
		sorted:       true,
	}
	for i := 0; i < int(valueRecordCount); i++ {
		off := int64(12) + int64(i)*int64(valueRecordSize)
		if t.ValueRecords[i].ValueTag, err = readUint32(s, off); err != nil {
			return nil, err
		}
		if t.ValueRecords[i].DeltaSetOuterIndex, err = readUint16(s, off+4); err != nil {
			return nil, err
		}
		if t.ValueRecords[i].DeltaSetInnerIndex, err = readUint16(s, off+6); err != nil {
			return nil, err
		}
		if i > 0 && t.ValueRecords[i].ValueTag <= t.ValueRecords[i-1].ValueTag {
			return nil, errors.New("MVAR value records out of order")
		}
	}
	if ivsOff != 0 {
		if int64(ivsOff) >= s.Size() {
			return nil, errors.New("MVAR item variation store offset out of range")
		}
		t.ItemVariationStore, err = ParseItemVariationStore(s, int64(ivsOff))
		if err != nil {
			return nil, err
		}
	}
	return t, nil
}

func (t *MVARTable) FindValueRecord(valueTag uint32) *MVARValueRecord {
	if t == nil {
		return nil
	}
	if t.sorted {
		i, ok := slices.BinarySearchFunc(t.ValueRecords, valueTag, func(rec MVARValueRecord, tag uint32) int {
			if rec.ValueTag < tag {
				return -1
			}
			if rec.ValueTag > tag {
				return 1
			}
			return 0
		})
		if ok {
			return &t.ValueRecords[i]
		}
		return nil
	}
	for i := range t.ValueRecords {
		if t.ValueRecords[i].ValueTag == valueTag {
			return &t.ValueRecords[i]
		}
	}
	return nil
}

func (t *MVARTable) GetDelta(valueTag uint32, coords []float32) float32 {
	if t == nil || t.ItemVariationStore == nil {
		return 0
	}
	record := t.FindValueRecord(valueTag)
	if record == nil {
		return 0
	}
	return t.ItemVariationStore.GetDelta(int(record.DeltaSetOuterIndex), int(record.DeltaSetInnerIndex), coords)
}

func (t *MVARTable) GetMetricDelta(valueTag uint32, coords []float32) int32 {
	return roundVariationDelta(t.GetDelta(valueTag, coords))
}

func (t *MVARTable) ApplyMetricDelta(valueTag uint32, value int32, coords []float32) int32 {
	return value + t.GetMetricDelta(valueTag, coords)
}

// Helpers

func metricDeltaSetIndex(glyphIndex int, m *DeltaSetIndexMap, implicit bool) (int, int, bool) {
	if glyphIndex < 0 {
		return 0, 0, false
	}
	var index uint32
	if m == nil {
		if !implicit {
			return 0, 0, false
		}
		index = uint32(glyphIndex)
	} else {
		if len(m.Indices) == 0 {
			return 0, 0, false
		}
		if glyphIndex >= len(m.Indices) {
			index = m.Indices[len(m.Indices)-1]
		} else {
			index = m.Indices[glyphIndex]
		}
	}
	return int(index >> 16), int(index & 0xFFFF), true
}

func calculateTupleScalar(peak, start, end []float32, coords []float32) float32 {
	if len(peak) == 0 {
		return 0
	}
	var scalar float32 = 1.0
	hasNonZeroPeak := false
	for i := 0; i < len(peak); i++ {
		p := peak[i]
		if p == 0 {
			continue
		}
		hasNonZeroPeak = true
		var curr float32
		if i < len(coords) {
			curr = coords[i]
		}
		var s, e float32
		if start != nil {
			if i >= len(start) || i >= len(end) {
				return 0
			}
			s = start[i]
			e = end[i]
			if s > p || p > e || (s < 0 && e > 0) {
				return 0
			}
		} else if p > 0 {
			s = 0
			e = p
		} else {
			s = p
			e = 0
		}

		if curr == p {
			continue
		}
		if !(curr > s && curr < e) {
			return 0
		}
		if curr < p {
			scalar *= (curr - s) / (p - s)
		} else {
			scalar *= (e - curr) / (e - p)
		}
	}
	if !hasNonZeroPeak {
		return 0
	}
	return scalar
}

func readF2Dot14Tuple(s api.Stream, offset int64, axisCount int) ([]float32, int64, error) {
	if axisCount < 0 {
		return nil, 0, errors.New("axis count cannot be negative")
	}
	if !hasRange(s, offset, int64(axisCount)*2) {
		return nil, 0, errors.New("F2DOT14 tuple truncated")
	}
	tuple := make([]float32, axisCount)
	for i := 0; i < axisCount; i++ {
		v, err := readInt16(s, offset)
		if err != nil {
			return nil, 0, err
		}
		tuple[i] = f2Dot14ToFloat(v)
		offset += 2
	}
	return tuple, offset, nil
}

func hasRange(s api.Stream, offset, length int64) bool {
	if offset < 0 || length < 0 {
		return false
	}
	size := s.Size()
	return offset <= size && length <= size-offset
}

func maxInt() int {
	return int(^uint(0) >> 1)
}

func validateVariationRegion(region VariationRegion) error {
	if region.StartCoord < -1 || region.StartCoord > 1 || region.PeakCoord < -1 || region.PeakCoord > 1 || region.EndCoord < -1 || region.EndCoord > 1 {
		return errors.New("coordinates out of normalized range")
	}
	if region.StartCoord > region.PeakCoord || region.PeakCoord > region.EndCoord {
		return errors.New("coordinates are not ordered")
	}
	if region.PeakCoord == 0 {
		if region.StartCoord > 0 || region.EndCoord < 0 {
			return errors.New("zero peak must span zero")
		}
		return nil
	}
	if (region.StartCoord < 0 || region.PeakCoord < 0 || region.EndCoord < 0) &&
		(region.StartCoord > 0 || region.PeakCoord > 0 || region.EndCoord > 0) {
		return errors.New("coordinates must be all non-positive or all non-negative")
	}
	return nil
}

func itemVariationDeltaRowSize(regionIndexCount, wordDeltaCount uint16, longWords bool) int64 {
	wordCount := int64(wordDeltaCount)
	shortCount := int64(regionIndexCount - wordDeltaCount)
	if longWords {
		return wordCount*4 + shortCount*2
	}
	return wordCount*2 + shortCount
}

func f2Dot14ToFloat(v int16) float32 {
	return float32(v) / 16384.0
}

func unpackVariationPointIndices(s api.Stream, offset int64) ([]int, int64, error) {
	if s == nil {
		return nil, offset, errors.New("nil stream")
	}
	return unpackVariationPointIndicesLimit(s, offset, s.Size())
}

func unpackVariationPointIndicesLimit(s api.Stream, offset, limit int64) ([]int, int64, error) {
	if s == nil {
		return nil, offset, errors.New("nil stream")
	}
	if limit > s.Size() {
		limit = s.Size()
	}
	if offset < 0 || offset >= limit {
		return nil, offset, errors.New("point number data truncated")
	}
	first, err := readByte(s, offset)
	if err != nil {
		return nil, offset, err
	}
	offset++
	var count int
	if first == 0 {
		return nil, offset, nil // All points or all CVTs.
	}
	if first < 128 {
		count = int(first)
	} else {
		if offset >= limit {
			return nil, offset, errors.New("point number count truncated")
		}
		second, err := readByte(s, offset)
		if err != nil {
			return nil, offset, err
		}
		offset++
		count = (int(first&0x7F) << 8) | int(second)
		if count == 0 {
			return nil, offset, nil // All points or all CVTs (2-byte 0x80 0x00 encoding).
		}
	}
	if int64(count) > limit-offset {
		return nil, offset, errors.New("point number data truncated")
	}

	indices := make([]int, count)
	var lastIndex int
	for i := 0; i < count; {
		if offset >= limit {
			return nil, offset, errors.New("point number run truncated")
		}
		control, err := readByte(s, offset)
		if err != nil {
			return nil, offset, err
		}
		offset++
		n := int(control&0x7F) + 1
		if control&0x80 != 0 {
			for j := 0; j < n && i < count; j++ {
				if offset+2 > limit {
					return nil, offset, errors.New("point number word run truncated")
				}
				v, err := readUint16(s, offset)
				if err != nil {
					return nil, offset, err
				}
				offset += 2
				lastIndex += int(v)
				indices[i] = lastIndex
				i++
			}
		} else {
			for j := 0; j < n && i < count; j++ {
				if offset >= limit {
					return nil, offset, errors.New("point number byte run truncated")
				}
				v, err := readByte(s, offset)
				if err != nil {
					return nil, offset, err
				}
				offset++
				lastIndex += int(v)
				indices[i] = lastIndex
				i++
			}
		}
	}
	return indices, offset, nil
}

func unpackVariationDeltaValues(s api.Stream, offset int64, count int, numPoints int) ([]int16, int64, error) {
	if s == nil {
		return nil, offset, errors.New("nil stream")
	}
	return unpackVariationDeltaValuesLimit(s, offset, s.Size(), count, numPoints)
}

func unpackVariationDeltaValuesLimit(s api.Stream, offset, limit int64, count int, numPoints int) ([]int16, int64, error) {
	return unpackVariationDeltaValuesLimitInto(s, offset, limit, count, numPoints, nil)
}

func unpackVariationDeltaValuesLimitInto(s api.Stream, offset, limit int64, count int, numPoints int, dst []int16) ([]int16, int64, error) {
	if s == nil {
		return nil, offset, errors.New("nil stream")
	}
	if limit > s.Size() {
		limit = s.Size()
	}
	if count == 0 {
		count = numPoints
	}
	if count < 0 {
		return nil, offset, errors.New("delta count cannot be negative")
	}
	if offset < 0 || offset > limit {
		return nil, offset, errors.New("delta run truncated")
	}
	if count > 0 {
		minBytes := (int64(count)-1)/64 + 1
		if minBytes > limit-offset {
			return nil, offset, errors.New("delta run truncated")
		}
	}
	var values []int16
	if cap(dst) >= count {
		values = dst[:count]
	} else {
		values = make([]int16, count)
	}
	for i := 0; i < count; {
		if offset >= limit {
			return nil, offset, errors.New("delta run truncated")
		}
		control, err := readByte(s, offset)
		if err != nil {
			return nil, offset, err
		}
		offset++
		n := int(control&0x3F) + 1
		if control&0x80 != 0 {
			for j := 0; j < n && i < count; j++ {
				values[i] = 0
				i++
			}
		} else if control&0x40 != 0 {
			for j := 0; j < n && i < count; j++ {
				if offset+2 > limit {
					return nil, offset, errors.New("delta word run truncated")
				}
				v, err := readInt16(s, offset)
				if err != nil {
					return nil, offset, err
				}
				offset += 2
				values[i] = v
				i++
			}
		} else {
			for j := 0; j < n && i < count; j++ {
				if offset >= limit {
					return nil, offset, errors.New("delta byte run truncated")
				}
				v, err := readByte(s, offset)
				if err != nil {
					return nil, offset, err
				}
				offset++
				values[i] = int16(int8(v))
				i++
			}
		}
	}
	return values, offset, nil
}

func roundVariationDelta(delta float32) int32 {
	return roundVariationDelta64(float64(delta))
}

func roundVariationDelta64(f float64) int32 {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	r := math.Round(f)
	if r >= math.MaxInt32 {
		return math.MaxInt32
	}
	if r <= math.MinInt32 {
		return math.MinInt32
	}
	return int32(r)
}

func readUint16(s api.Stream, off int64) (uint16, error) {
	if off < 0 {
		return 0, io.ErrUnexpectedEOF
	}
	var buf [2]byte
	n, err := s.ReadAt(buf[:], off)
	if n != len(buf) {
		if err != nil && err != io.EOF {
			return 0, err
		}
		return 0, io.ErrUnexpectedEOF
	}
	return binary.BigEndian.Uint16(buf[:]), nil
}

func readUint32(s api.Stream, off int64) (uint32, error) {
	if off < 0 {
		return 0, io.ErrUnexpectedEOF
	}
	var buf [4]byte
	n, err := s.ReadAt(buf[:], off)
	if n != len(buf) {
		if err != nil && err != io.EOF {
			return 0, err
		}
		return 0, io.ErrUnexpectedEOF
	}
	return binary.BigEndian.Uint32(buf[:]), nil
}

func readInt16(s api.Stream, off int64) (int16, error) {
	v, err := readUint16(s, off)
	return int16(v), err
}

func readInt32(s api.Stream, off int64) (int32, error) {
	v, err := readUint32(s, off)
	return int32(v), err
}

func readByte(s api.Stream, off int64) (byte, error) {
	if off < 0 {
		return 0, io.ErrUnexpectedEOF
	}
	var buf [1]byte
	n, err := s.ReadAt(buf[:], off)
	if n != 1 {
		if err != nil && err != io.EOF {
			return 0, err
		}
		return 0, io.ErrUnexpectedEOF
	}
	return buf[0], nil
}
