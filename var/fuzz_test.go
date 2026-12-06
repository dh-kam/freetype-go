package ftvar

import (
	"encoding/binary"
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

func fuzzMinimalFvar() []byte {
	// fvar v1.0 with 1 axis, 0 instances.
	buf := make([]byte, 16+20)
	binary.BigEndian.PutUint16(buf[0:2], 1)    // major
	binary.BigEndian.PutUint16(buf[2:4], 0)    // minor
	binary.BigEndian.PutUint16(buf[4:6], 16)   // axesArrayOffset
	binary.BigEndian.PutUint16(buf[6:8], 2)    // reserved
	binary.BigEndian.PutUint16(buf[8:10], 1)   // axisCount
	binary.BigEndian.PutUint16(buf[10:12], 20) // axisSize
	copy(buf[16:20], "wght")
	binary.BigEndian.PutUint32(buf[20:24], 100<<16) // min
	binary.BigEndian.PutUint32(buf[24:28], 400<<16) // default
	binary.BigEndian.PutUint32(buf[28:32], 900<<16) // max
	return buf
}

func fuzzMinimalAvar() []byte {
	// avar v1.0 with 1 axis, 3 segment maps.
	buf := make([]byte, 8+2+12)
	binary.BigEndian.PutUint16(buf[0:2], 1)
	binary.BigEndian.PutUint16(buf[6:8], 1)
	binary.BigEndian.PutUint16(buf[8:10], 3)
	// (-1, -1), (0, 0), (1, 1) in F2Dot14
	binary.BigEndian.PutUint16(buf[10:12], 0xC000)
	binary.BigEndian.PutUint16(buf[12:14], 0xC000)
	binary.BigEndian.PutUint16(buf[14:16], 0)
	binary.BigEndian.PutUint16(buf[16:18], 0)
	binary.BigEndian.PutUint16(buf[18:20], 0x4000)
	binary.BigEndian.PutUint16(buf[20:22], 0x4000)
	return buf
}

func fuzzMinimalHVAR() []byte {
	// HVAR v1.0 header (20 bytes) + minimal ItemVariationStore at offset 20.
	buf := make([]byte, 20+8+4)
	binary.BigEndian.PutUint16(buf[0:2], 1)   // major
	binary.BigEndian.PutUint32(buf[4:8], 20)  // itemVariationStoreOffset
	binary.BigEndian.PutUint16(buf[20:22], 1) // IVS format
	binary.BigEndian.PutUint32(buf[22:26], 8) // regionListOffset -> 28
	binary.BigEndian.PutUint16(buf[26:28], 0) // itemVariationDataCount
	binary.BigEndian.PutUint16(buf[28:30], 1) // axisCount
	binary.BigEndian.PutUint16(buf[30:32], 0) // regionCount
	return buf
}

func FuzzParseVariationTables(f *testing.F) {
	f.Add([]byte{})
	f.Add(fuzzMinimalFvar())
	f.Add(fuzzMinimalAvar())
	f.Add(fuzzMinimalHVAR())

	coords := []float32{0.5, -0.25}

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 256<<10 {
			t.Skip("keeping variation table fuzz input bounded")
		}

		fvar, _ := ParseFvar(core.NewMemoryStream(data))
		avar, _ := ParseAvar(core.NewMemoryStream(data))
		gvar, _ := ParseGvar(core.NewMemoryStream(data))
		cvar, _ := ParseCvar(core.NewMemoryStream(data), 2)
		hvar, _ := ParseHVAR(core.NewMemoryStream(data))
		vvar, _ := ParseVVAR(core.NewMemoryStream(data))
		mvar, _ := ParseMVAR(core.NewMemoryStream(data))
		ivs, _ := ParseItemVariationStore(core.NewMemoryStream(data), 0)
		_, _ = ParseDeltaSetIndexMap(core.NewMemoryStream(data), 0)

		if cvar != nil {
			_, _ = cvar.GetCVTDeltas(16, coords)
			cvt := make([]int32, 16)
			_ = cvar.ApplyCVTDeltas(cvt, coords)
		}
		if hvar != nil {
			_ = hvar.GetAdvanceDelta(0, coords)
			_ = hvar.GetLSBDelta(1, coords)
		}
		if vvar != nil {
			_ = vvar.GetAdvanceHeightDelta(0, coords)
			_ = vvar.GetTSBDelta(0, coords)
			_ = vvar.GetBSBDelta(0, coords)
			_ = vvar.GetVOrgDelta(1, coords)
		}
		if mvar != nil {
			_ = mvar.GetMetricDelta(0x68617363, coords)
		}
		if ivs != nil {
			_ = ivs.GetDelta(0, 0, coords)
		}
		if gvar != nil || fvar != nil || hvar != nil || vvar != nil {
			ve := NewVariationEngine(fvar, gvar, hvar, vvar)
			ve.SetAvar(avar)
			ve.SetCvar(cvar)
			ve.SetMVAR(mvar)
			ve.SetNormalizedCoordinates(coords)
			outline := &core.Outline{
				Points: []api.Vector{
					{X: 0, Y: 0},
					{X: 100, Y: 0},
					{X: 100, Y: 100},
					{X: 0, Y: 100},
				},
				Tags:     []byte{1, 1, 1, 1},
				Contours: []int{3},
			}
			_ = ve.ApplyVariation(0, outline)
		}
	})
}
