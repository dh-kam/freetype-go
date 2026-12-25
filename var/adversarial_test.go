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
	buf.Write([]byte{0, 1})    // X delta: +1
	buf.Write([]byte{0, 0xff}) // Y delta: -1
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

func TestParseItemVariationStore_ZeroItemCountCannotBypassBudget(t *testing.T) {
	// 200 unique ItemVariationData blocks each with itemCount=0, regionIndexCount=25000
	// -> 200 * 25001 = 5,000,200 > maxIVSTotalDeltaEntries (4,194,304).
	const distinctCount = 200
	const regionIndexCount = 25000
	const regionCount = 1
	headerSize := 8 + distinctCount*4
	rlOff := headerSize
	rlSize := 4 + 6 // 1 axis, 1 region
	dataStart := rlOff + rlSize
	// Pack headers every 6 bytes overlapping a single region-index array of zeros at the tail.
	buf := make([]byte, dataStart+distinctCount*6+regionIndexCount*2)
	binary.BigEndian.PutUint16(buf[0:2], 1)
	binary.BigEndian.PutUint32(buf[2:6], uint32(rlOff))
	binary.BigEndian.PutUint16(buf[6:8], distinctCount)
	binary.BigEndian.PutUint16(buf[rlOff:rlOff+2], 1)
	binary.BigEndian.PutUint16(buf[rlOff+2:rlOff+4], regionCount)
	binary.BigEndian.PutUint16(buf[rlOff+6:rlOff+8], 0x4000)
	binary.BigEndian.PutUint16(buf[rlOff+8:rlOff+10], 0x4000)
	for i := 0; i < distinctCount; i++ {
		dOff := dataStart + i*6
		binary.BigEndian.PutUint32(buf[8+i*4:12+i*4], uint32(dOff))
		binary.BigEndian.PutUint16(buf[dOff:dOff+2], 0) // itemCount = 0
		binary.BigEndian.PutUint16(buf[dOff+2:dOff+4], 0)
		binary.BigEndian.PutUint16(buf[dOff+4:dOff+6], regionIndexCount)
	}
	if _, err := ParseItemVariationStore(&memStream{data: buf}, 0); err == nil {
		t.Fatal("expected itemCount=0 with excessive regionIndexCount to exceed maxIVSTotalDeltaEntries")
	}
}

func TestCvar_TupleBoundsAndHeaderOffsetChecks(t *testing.T) {
	t.Run("header_exceeds_data_offset", func(t *testing.T) {
		buf := &bytes.Buffer{}
		writeUint16(buf, 1)  // major
		writeUint16(buf, 0)  // minor
		writeUint16(buf, 1)  // 1 tuple
		writeUint16(buf, 10) // dataOffset too small (header needs 8 + 4 + 2 = 14)
		writeUint16(buf, 2)
		writeUint16(buf, tupleEmbeddedPeak)
		writeF2Dot14(buf, 1.0)
		buf.Write([]byte{0, 10})
		if _, err := ParseCvar(&memStream{data: buf.Bytes()}, 1); err == nil {
			t.Fatal("expected ParseCvar to reject headers exceeding dataOffset")
		}
	})

	t.Run("deltas_exceed_variation_data_size", func(t *testing.T) {
		buf := &bytes.Buffer{}
		writeUint16(buf, 1) // major
		writeUint16(buf, 0) // minor
		writeUint16(buf, 1) // 1 tuple (all CVTs)
		writeUint16(buf, 14)
		writeUint16(buf, 2) // variationDataSize = 2 bytes, only enough for 1 byte delta
		writeUint16(buf, tupleEmbeddedPeak)
		writeF2Dot14(buf, 1.0)
		// Tuple payload (2 bytes) + trailing bytes belonging to another tuple/data
		buf.Write([]byte{1, 10})     // claims 2 byte deltas (needs 3 bytes!), crossing variationDataSize=2!
		buf.Write([]byte{20, 0, 30}) // trailing bytes outside tupleEnd

		cvar, err := ParseCvar(&memStream{data: buf.Bytes()}, 1)
		if err != nil {
			t.Fatalf("ParseCvar failed: %v", err)
		}
		if _, err := cvar.GetCVTDeltas(2, []float32{1.0}); err == nil {
			t.Fatal("expected GetCVTDeltas to reject tuple reading past VariationDataSize")
		}
	})

	t.Run("zero_or_empty_peak_scalar_is_zero", func(t *testing.T) {
		if s := calculateTupleScalar(nil, nil, nil, []float32{1.0}); s != 0 {
			t.Fatalf("calculateTupleScalar(nil) = %v, want 0", s)
		}
		if s := calculateTupleScalar([]float32{0, 0}, nil, nil, []float32{0.5, 0.5}); s != 0 {
			t.Fatalf("calculateTupleScalar([0,0]) = %v, want 0", s)
		}
	})
}

func TestVar_M08HardeningChecks(t *testing.T) {
	t.Run("hvar_vvar_dedup_delta_set_index_map", func(t *testing.T) {
		ivs := buildSimpleItemVariationStore([]int16{10, 20})
		dsMap := buildDeltaSetIndexMap(0, 1)
		mapOff := uint32(20 + len(ivs))

		buf := &bytes.Buffer{}
		writeUint16(buf, 1)
		writeUint16(buf, 0)
		writeUint32(buf, 20)
		writeUint32(buf, mapOff) // adv
		writeUint32(buf, mapOff) // lsb (duplicate)
		writeUint32(buf, mapOff) // rsb (duplicate)
		buf.Write(ivs)
		buf.Write(dsMap)

		hvar, err := ParseHVAR(&memStream{data: buf.Bytes()})
		if err != nil {
			t.Fatalf("ParseHVAR failed: %v", err)
		}
		if hvar.AdvanceWidthMapping != hvar.LsbMapping || hvar.AdvanceWidthMapping != hvar.RsbMapping {
			t.Fatal("expected ParseHVAR to deduplicate identical DeltaSetIndexMap offsets")
		}
	})

	t.Run("delta_set_index_map_caps_and_outer_index_overflow", func(t *testing.T) {
		// Format 1 claiming mapCount > maxDeltaSetIndexMapCount
		tooMany := []byte{1, 0x00, 0x00, 0x20, 0x00, 0x00}
		if _, err := ParseDeltaSetIndexMap(&memStream{data: tooMany}, 0); err == nil {
			t.Fatal("expected oversized DeltaSetIndexMap mapCount to fail")
		}
		// entrySize=4 (0x30), innerIndexBitCount=1 (0x00) -> outerIndex can exceed 0xFFFF!
		outerOverflow := []byte{0, 0x30, 0, 1, 0x01, 0x00, 0x00, 0x00}
		if _, err := ParseDeltaSetIndexMap(&memStream{data: outerOverflow}, 0); err == nil {
			t.Fatal("expected DeltaSetIndexMap outerIndex > 0xFFFF to fail")
		}
	})

	t.Run("avar_truncated_axis_count_rejected", func(t *testing.T) {
		// 8-byte header claiming 65535 axes
		hdr := []byte{0, 1, 0, 0, 0, 0, 0xFF, 0xFF}
		if _, err := ParseAvar(&memStream{data: hdr}); err == nil {
			t.Fatal("expected ParseAvar to reject truncated axis segment maps")
		}
	})

	t.Run("nil_fvar_normalize_overflow_point_count_and_round_clamp", func(t *testing.T) {
		ve := NewVariationEngine(nil, nil, nil, nil)
		if len(ve.Axes) != 0 {
			t.Fatalf("expected 0 axes for nil fvar, got %d", len(ve.Axes))
		}
		axis := AxisRecord{
			MinValue:     Fixed(math.MinInt32),
			DefaultValue: Fixed(math.MaxInt32),
			MaxValue:     Fixed(math.MaxInt32),
		}
		gotNorm := ve.normalize(Fixed(math.MinInt32), axis)
		if math.Abs(float64(gotNorm)-(-1.0)) > 1e-5 {
			t.Fatalf("normalize(MinInt32) = %v, want -1.0 without int32 overflow", gotNorm)
		}

		// 2-byte zero point count 0x80 0x00 -> all points (nil slice)
		pts, next, err := unpackVariationPointIndices(&memStream{data: []byte{0x80, 0x00}}, 0)
		if err != nil || pts != nil || next != 2 {
			t.Fatalf("unpackVariationPointIndices(0x80,0x00) = (%v, %d, %v), want (nil, 2, nil)", pts, next, err)
		}

		if got := roundVariationDelta64(1e20); got != math.MaxInt32 {
			t.Fatalf("roundVariationDelta64(+1e20) = %d, want MaxInt32", got)
		}
		if got := roundVariationDelta64(-1e20); got != math.MinInt32 {
			t.Fatalf("roundVariationDelta64(-1e20) = %d, want MinInt32", got)
		}
	})
}

func TestGvar_H7TuplePointBudgetAndScratchReuse(t *testing.T) {
	// Build a gvar glyph variation stream with 1000 active tuples over 20,000 points
	// (20,000,000 tuple*point ops > maxGvarTuplePointOps = 16,000,000), using compact
	// zero-delta runs (control byte 0xBF = 64 zeros per byte).
	const (
		numPoints = 20000
		numTuples = 1000
	)
	// Each axis delta stream for 20,000 zero deltas needs ceil(20000/64) = 313 bytes.
	// Total per tuple = 626 bytes (X + Y).
	zeroRunBytes := (numPoints + 63) / 64
	singleTupleData := bytes.Repeat([]byte{0xBF}, zeroRunBytes*2)
	headerSize := 4 + numTuples*(4+2) // tupleVariationHeader (4) + embedded peak (2)
	buf := &bytes.Buffer{}
	writeUint16(buf, uint16(numTuples))
	writeUint16(buf, uint16(headerSize))
	for i := 0; i < numTuples; i++ {
		writeUint16(buf, uint16(len(singleTupleData)))
		writeUint16(buf, tupleEmbeddedPeak)
		writeF2Dot14(buf, 1.0)
	}
	for i := 0; i < numTuples; i++ {
		buf.Write(singleTupleData)
	}
	gvarBytes := buf.Bytes()

	ve := &VariationEngine{
		Coords: []float32{1.0},
		Gvar: &GvarTable{
			Stream:           &memStream{data: gvarBytes},
			GlyphDataOffsets: []uint32{0, uint32(len(gvarBytes))},
			AxisCount:        1,
		},
	}
	pts := make([]api.Vector, numPoints)
	if _, err := ve.GetGlyphDeltas(0, pts, []int{numPoints - 1}); err == nil {
		t.Fatal("expected GetGlyphDeltas to reject glyph exceeding maxGvarTuplePointOps")
	}

	// Verify a moderate multi-tuple glyph succeeds accurately with reused scratch buffers.
	const okTuples = 4
	okBuf := &bytes.Buffer{}
	writeUint16(okBuf, okTuples)
	writeUint16(okBuf, uint16(4+okTuples*6))
	for i := 0; i < okTuples; i++ {
		writeUint16(okBuf, 4) // 2 bytes X + 2 bytes Y
		writeUint16(okBuf, tupleEmbeddedPeak)
		writeF2Dot14(okBuf, 1.0)
	}
	for i := 0; i < okTuples; i++ {
		okBuf.Write([]byte{0, 2}) // X += 2
		okBuf.Write([]byte{0, 3}) // Y += 3
	}
	okBytes := okBuf.Bytes()
	ve.Gvar = &GvarTable{
		Stream:           &memStream{data: okBytes},
		GlyphDataOffsets: []uint32{0, uint32(len(okBytes))},
		AxisCount:        1,
	}
	got, err := ve.GetGlyphDeltas(0, []api.Vector{{X: 0, Y: 0}}, []int{0})
	if err != nil {
		t.Fatalf("GetGlyphDeltas moderate multi-tuple failed: %v", err)
	}
	if got[0].X != 8*64 || got[0].Y != 12*64 {
		t.Fatalf("got delta (%d, %d), want (%d, %d)", got[0].X, got[0].Y, 8*64, 12*64)
	}
}

func TestVar_H9UnpackPreallocAndCvarBudgetAndGvarSharedTupleCap(t *testing.T) {
	t.Run("unpack_delta_values_rejects_huge_count_before_alloc", func(t *testing.T) {
		// 1-byte stream can encode at most 64 zero deltas; asking for 100000000 must fail before make().
		if _, _, err := unpackVariationDeltaValuesLimit(&memStream{data: []byte{0xBF}}, 0, 1, 100_000_000, 100_000_000); err == nil {
			t.Fatal("expected unpackVariationDeltaValuesLimit to reject huge count on tiny stream")
		}
		// Exact boundary: 64 zero deltas in 1 byte must succeed, 65 must fail.
		vals, next, err := unpackVariationDeltaValuesLimit(&memStream{data: []byte{0xBF}}, 0, 1, 64, 64)
		if err != nil || len(vals) != 64 || next != 1 {
			t.Fatalf("64 zero deltas in 1 byte = (len=%d, next=%d, err=%v), want (64, 1, nil)", len(vals), next, err)
		}
		if _, _, err := unpackVariationDeltaValuesLimit(&memStream{data: []byte{0xBF}}, 0, 1, 65, 65); err == nil {
			t.Fatal("expected 65 deltas in 1 byte to fail")
		}
	})

	t.Run("cvar_work_budget_enforced", func(t *testing.T) {
		const (
			cvtCount  = 64000
			numTuples = 300 // 300 * 64000 = 19,200,000 > maxCvarTupleDeltaOps (16,000,000)
		)
		zeroRunBytes := (cvtCount + 63) / 64 // 1000 bytes
		tupleData := bytes.Repeat([]byte{0xBF}, zeroRunBytes)
		headerSize := 8 + numTuples*6
		buf := &bytes.Buffer{}
		writeUint16(buf, 1) // major
		writeUint16(buf, 0) // minor
		writeUint16(buf, numTuples)
		writeUint16(buf, uint16(headerSize))
		for i := 0; i < numTuples; i++ {
			writeUint16(buf, uint16(len(tupleData)))
			writeUint16(buf, tupleEmbeddedPeak)
			writeF2Dot14(buf, 1.0)
		}
		for i := 0; i < numTuples; i++ {
			buf.Write(tupleData)
		}
		cvar, err := ParseCvar(&memStream{data: buf.Bytes()}, 1)
		if err != nil {
			t.Fatalf("ParseCvar failed: %v", err)
		}
		if _, err := cvar.GetCVTDeltas(cvtCount, []float32{1.0}); err == nil {
			t.Fatal("expected CvarTable.GetCVTDeltas to reject workload exceeding maxCvarTupleDeltaOps")
		}
	})

	t.Run("gvar_shared_tuples_cap_and_stream_size_cap", func(t *testing.T) {
		// Fake huge stream > maxVarTableStreamBytes
		if _, err := ParseGvar(&oversizedFakeStream{size: maxVarTableStreamBytes + 4}); err == nil {
			t.Fatal("expected ParseGvar to reject stream exceeding maxVarTableStreamBytes")
		}

		// sharedTupleCount=60000, axisCount=1000 -> sharedAllocBytes ~ 240 MiB > maxGvarSharedTupleBytes (32 MiB)
		hdr := make([]byte, 24)
		binary.BigEndian.PutUint16(hdr[0:2], 1)
		binary.BigEndian.PutUint16(hdr[2:4], 0)
		binary.BigEndian.PutUint16(hdr[4:6], 1000)  // axisCount
		binary.BigEndian.PutUint16(hdr[6:8], 60000) // sharedTupleCount
		binary.BigEndian.PutUint32(hdr[8:12], 24)   // sharedTuplesOffset
		binary.BigEndian.PutUint16(hdr[12:14], 0)   // glyphCount
		binary.BigEndian.PutUint32(hdr[16:20], 24)  // glyphDataArrayOffset
		if _, err := ParseGvar(&oversizedFakeStream{size: 200 << 20, prefix: hdr}); err == nil {
			t.Fatal("expected ParseGvar to reject shared tuples exceeding maxGvarSharedTupleBytes")
		}
	})
}

type oversizedFakeStream struct {
	size   int64
	prefix []byte
}

func (s *oversizedFakeStream) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off >= s.size {
		return 0, nil
	}
	n := len(p)
	if int64(n) > s.size-off {
		n = int(s.size - off)
	}
	for i := 0; i < n; i++ {
		idx := off + int64(i)
		if idx < int64(len(s.prefix)) {
			p[i] = s.prefix[idx]
		} else {
			p[i] = 0
		}
	}
	return n, nil
}

func (s *oversizedFakeStream) Size() int64 {
	return s.size
}
