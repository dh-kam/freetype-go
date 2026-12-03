package ftvar

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"

	"github.com/dh-kam/freetype-go/api"
)

func TestParseGvar_MaxUint16GlyphCountDoesNotWrapOffsetCount(t *testing.T) {
	// glyphCount = 0xFFFF previously overflowed uint16(glyphCount+1) to 0,
	// bypassing offset array validation on a tiny 20-byte header.
	hdr := make([]byte, 24)
	binary.BigEndian.PutUint16(hdr[0:2], 1)       // major = 1
	binary.BigEndian.PutUint16(hdr[2:4], 0)       // minor = 0
	binary.BigEndian.PutUint16(hdr[4:6], 1)       // axisCount = 1
	binary.BigEndian.PutUint16(hdr[12:14], 65535) // glyphCount = 65535
	binary.BigEndian.PutUint32(hdr[16:20], 24)    // glyphDataArrayOffset

	if _, err := ParseGvar(&memStream{data: hdr}); err == nil {
		t.Fatal("expected ParseGvar to reject truncated offset table for glyphCount=65535")
	}
}

func TestReadHelpers_RejectTruncatedStream(t *testing.T) {
	short := &memStream{data: []byte{0x12}}
	if _, err := readUint16(short, 0); err == nil {
		t.Fatal("expected readUint16 error on 1-byte stream")
	}
	if _, err := readUint32(short, 0); err == nil {
		t.Fatal("expected readUint32 error on 1-byte stream")
	}
	if _, err := readByte(short, 1); err == nil {
		t.Fatal("expected readByte error at EOF")
	}
}

func TestParseItemVariationStoreSharedOffsetsAndCap(t *testing.T) {
	// 1. 5000 ItemVariationData offsets all pointing to the same ItemVariationData table
	//    with 200 items x 2 regions. With offset memoization this parses quickly and reuses
	//    slices without allocating 5000*200 = 1,000,000 delta rows.
	dataCount := 5000
	headerSize := 8 + dataCount*4
	regionListOff := headerSize
	// RegionList: axisCount=1, regionCount=2 -> 4 + 2*6 = 16 bytes
	regionListSize := 4 + 2*6
	varDataOff := regionListOff + regionListSize
	itemCount := 200
	regionIndexCount := 2
	// ItemVariationData: 6 + 2*2 + 200*2 (byte deltas, wordDeltaCount=0)
	varDataSize := 6 + regionIndexCount*2 + itemCount*regionIndexCount
	buf := make([]byte, varDataOff+varDataSize)

	binary.BigEndian.PutUint16(buf[0:2], 1) // format 1
	binary.BigEndian.PutUint32(buf[2:6], uint32(regionListOff))
	binary.BigEndian.PutUint16(buf[6:8], uint16(dataCount))
	for i := 0; i < dataCount; i++ {
		binary.BigEndian.PutUint32(buf[8+i*4:12+i*4], uint32(varDataOff))
	}

	// RegionList
	binary.BigEndian.PutUint16(buf[regionListOff:regionListOff+2], 1)
	binary.BigEndian.PutUint16(buf[regionListOff+2:regionListOff+4], 2)
	// Region 0: [0, 1, 1]
	binary.BigEndian.PutUint16(buf[regionListOff+4:regionListOff+6], 0)
	binary.BigEndian.PutUint16(buf[regionListOff+6:regionListOff+8], 16384)
	binary.BigEndian.PutUint16(buf[regionListOff+8:regionListOff+10], 16384)
	// Region 1: [-1, -1, 0]
	binary.BigEndian.PutUint16(buf[regionListOff+10:regionListOff+12], 0xC000)
	binary.BigEndian.PutUint16(buf[regionListOff+12:regionListOff+14], 0xC000)
	binary.BigEndian.PutUint16(buf[regionListOff+14:regionListOff+16], 0)

	// Shared ItemVariationData
	binary.BigEndian.PutUint16(buf[varDataOff:varDataOff+2], uint16(itemCount))
	binary.BigEndian.PutUint16(buf[varDataOff+2:varDataOff+4], 0) // wordDeltaCount=0
	binary.BigEndian.PutUint16(buf[varDataOff+4:varDataOff+6], uint16(regionIndexCount))
	binary.BigEndian.PutUint16(buf[varDataOff+6:varDataOff+8], 0)
	binary.BigEndian.PutUint16(buf[varDataOff+8:varDataOff+10], 1)
	buf[varDataOff+10] = 17 // item 0, region 0 = +17

	ivs, err := ParseItemVariationStore(&memStream{data: buf}, 0)
	if err != nil {
		t.Fatalf("ParseItemVariationStore shared offsets failed: %v", err)
	}
	if len(ivs.Data) != dataCount {
		t.Fatalf("Data count = %d, want %d", len(ivs.Data), dataCount)
	}
	if &ivs.Data[0].Deltas[0] != &ivs.Data[dataCount-1].Deltas[0] {
		t.Fatal("expected shared ItemVariationData offsets to be memoized")
	}
	if got := ivs.GetDelta(dataCount-1, 0, []float32{1.0}); got != 17 {
		t.Fatalf("shared IVS GetDelta = %v, want 17", got)
	}

	// 2. Distinct overlapping offsets exceeding maxIVSTotalDeltaEntries must be rejected.
	// Create 300 distinct ItemVariationData headers packed sequentially, each pointing to
	// 16000 items x 1 region = 32,000 entries each -> 300*32,000 = 9.6M > maxIVSTotalDeltaEntries (4M),
	// backed by a small ~20KB stream where all headers overlap the trailing bytes.
	distinctCount := 300
	overlapHeaderSize := 8 + distinctCount*4
	overlapRLOff := overlapHeaderSize
	overlapRLSize := 4 + 1*6
	overlapDataStart := overlapRLOff + overlapRLSize
	// Each header is 8 bytes (itemCount=16000, wordDeltaCount=0, regionIndexCount=1, regionIdx=0)
	// followed by >= 16000 bytes of delta payload.
	payloadSize := 16000
	overlapBuf := make([]byte, overlapDataStart+distinctCount*8+payloadSize)
	binary.BigEndian.PutUint16(overlapBuf[0:2], 1)
	binary.BigEndian.PutUint32(overlapBuf[2:6], uint32(overlapRLOff))
	binary.BigEndian.PutUint16(overlapBuf[6:8], uint16(distinctCount))
	binary.BigEndian.PutUint16(overlapBuf[overlapRLOff:overlapRLOff+2], 1)
	binary.BigEndian.PutUint16(overlapBuf[overlapRLOff+2:overlapRLOff+4], 1)
	binary.BigEndian.PutUint16(overlapBuf[overlapRLOff+4:overlapRLOff+6], 0)
	binary.BigEndian.PutUint16(overlapBuf[overlapRLOff+6:overlapRLOff+8], 16384)
	binary.BigEndian.PutUint16(overlapBuf[overlapRLOff+8:overlapRLOff+10], 16384)
	for i := 0; i < distinctCount; i++ {
		dOff := overlapDataStart + i*8
		binary.BigEndian.PutUint32(overlapBuf[8+i*4:12+i*4], uint32(dOff))
		binary.BigEndian.PutUint16(overlapBuf[dOff:dOff+2], uint16(payloadSize))
		binary.BigEndian.PutUint16(overlapBuf[dOff+2:dOff+4], 0)
		binary.BigEndian.PutUint16(overlapBuf[dOff+4:dOff+6], 1)
		binary.BigEndian.PutUint16(overlapBuf[dOff+6:dOff+8], 0)
	}
	if _, err := ParseItemVariationStore(&memStream{data: overlapBuf}, 0); err == nil {
		t.Fatal("expected ParseItemVariationStore to reject distinct overlapping tables exceeding maxIVSTotalDeltaEntries")
	}
}

func TestAvarMapCoordClampsOutOfRange(t *testing.T) {
	avar := &AvarTable{
		MajorVersion: 1,
		MinorVersion: 0,
		AxisSegmentMaps: [][]AxisValueMap{
			{
				{FromCoord: -0.5, ToCoord: -0.2},
				{FromCoord: 0.0, ToCoord: 0.0},
				{FromCoord: 0.5, ToCoord: 0.8},
			},
		},
	}

	if got := avar.MapCoord(0, -0.9); math.Abs(float64(got)-(-0.2)) > 1e-6 {
		t.Fatalf("MapCoord(0, -0.9) = %v, want clamped -0.2", got)
	}
	if got := avar.MapCoord(0, 0.9); math.Abs(float64(got)-0.8) > 1e-6 {
		t.Fatalf("MapCoord(0, 0.9) = %v, want clamped 0.8", got)
	}
	if got := avar.MapCoord(0, float32(math.NaN())); got != 0 {
		t.Fatalf("MapCoord(0, NaN) = %v, want 0", got)
	}
}

func TestVariationDeltasRoundInsteadOfTruncate(t *testing.T) {
	ivs := &ItemVariationStore{
		RegionList: VariationRegionList{
			AxisCount: 1,
			Regions: [][]VariationRegion{
				{{StartCoord: 0, PeakCoord: 1, EndCoord: 1}},
			},
		},
		Data: []VariationData{
			{
				ItemCount:     2,
				RegionIndices: []uint16{0},
				Deltas:        [][]int32{{3}, {-3}}, // At coord=0.6: +1.8 -> +2, -1.8 -> -2; at coord=0.5: +1.5 -> +2, -1.5 -> -2
			},
		},
	}
	fvar := &FvarTable{
		Axes: []AxisRecord{
			{Tag: 0x77676874, MinValue: 0, DefaultValue: 0, MaxValue: FloatToFixed(100)},
		},
	}
	hvar := &HVARTable{
		ItemVariationStore: ivs,
		LsbMapping:         &DeltaSetIndexMap{Indices: []uint32{0, 1}},
	}
	vvar := &VVARTable{
		ItemVariationStore: ivs,
		TsbMapping:         &DeltaSetIndexMap{Indices: []uint32{0, 1}},
		BsbMapping:         &DeltaSetIndexMap{Indices: []uint32{0, 1}},
		VOrgMapping:        &DeltaSetIndexMap{Indices: []uint32{0, 1}},
	}
	ve := NewVariationEngine(fvar, nil, hvar, vvar)
	ve.SetNormalizedCoordinates([]float32{0.6})

	if got := ve.GetAdvanceDelta(0); got != 2 {
		t.Fatalf("GetAdvanceDelta(+1.8) = %d, want 2", got)
	}
	if got := ve.GetAdvanceDelta(1); got != -2 {
		t.Fatalf("GetAdvanceDelta(-1.8) = %d, want -2", got)
	}
	if got := ve.GetLSBDelta(0); got != 2 {
		t.Fatalf("GetLSBDelta(+1.8) = %d, want 2", got)
	}
	if got := ve.GetAdvanceHeightDelta(1); got != -2 {
		t.Fatalf("GetAdvanceHeightDelta(-1.8) = %d, want -2", got)
	}
	if got := ve.GetTSBDelta(1); got != -2 {
		t.Fatalf("GetTSBDelta(-1.8) = %d, want -2", got)
	}
	if got := ve.GetBSBDelta(0); got != 2 {
		t.Fatalf("GetBSBDelta(+1.8) = %d, want 2", got)
	}
	if got := ve.GetVOrgDelta(1); got != -2 {
		t.Fatalf("GetVOrgDelta(-1.8) = %d, want -2", got)
	}

	// Verify gvar rounding: delta (+1, -1) FUnit at scalar = 0.01 -> (+0.64, -0.64) in 26.6 -> rounds to (+1, -1), not (0, 0).
	buf := &bytes.Buffer{}
	// Tuple header: 1 tuple, dataOffset = 10 (4 + 4 + 2)
	writeUint16(buf, 1)
	writeUint16(buf, 10)
	writeUint16(buf, 4) // variationDataSize: 2 bytes X + 2 bytes Y
	writeUint16(buf, tupleEmbeddedPeak)
	writeF2Dot14(buf, 1.0)
	buf.Write([]byte{0, 1})        // X delta: +1
	buf.Write([]byte{0, 0xff})     // Y delta: -1
	gvarBytes := buf.Bytes()

	ve.Gvar = &GvarTable{
		Stream:           &memStream{data: gvarBytes},
		GlyphDataOffsets: []uint32{0, uint32(len(gvarBytes))},
		AxisCount:        1,
	}
	ve.SetNormalizedCoordinates([]float32{0.01})
	deltas, err := ve.GetGlyphDeltas(0, []api.Vector{{X: 0, Y: 0}}, nil)
	if err != nil {
		t.Fatalf("GetGlyphDeltas failed: %v", err)
	}
	if deltas[0].X != 1 || deltas[0].Y != -1 {
		t.Fatalf("gvar rounded delta = (%d, %d), want (1, -1)", deltas[0].X, deltas[0].Y)
	}
}
