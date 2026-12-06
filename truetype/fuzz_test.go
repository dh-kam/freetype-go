package truetype

import (
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

func FuzzTrueTypeVM(f *testing.F) {
	f.Add([]byte{})
	// Push + arithmetic + IUP
	f.Add([]byte{0xB0, 0x01, 0xB0, 0x02, 0x60, 0x30, 0x31})
	// FDEF + CALL + ENDF
	f.Add([]byte{0xB0, 0x00, 0x2C, 0xB0, 0x01, 0x2D, 0xB0, 0x00, 0x2B})
	// Infinite jump loop (must halt via InstructionBudget)
	f.Add([]byte{0xB0, 0xFD, 0x1C})
	// MIAP / MDRP / MIRP / SHP / MDAP / DELTAP1
	f.Add([]byte{0xB0, 0x00, 0xB0, 0x00, 0x3E, 0xB0, 0x01, 0xC0, 0x2E, 0x32, 0x5D})

	sys := core.NewSystem()

	f.Fuzz(func(t *testing.T, code []byte) {
		if len(code) > 4096 {
			t.Skip("keeping TrueType VM fuzz input bounded")
		}

		env := NewContext(sys)
		defer env.Free()

		env.Prepare(16, 32, 64, 16, 16<<6)
		env.InstructionBudget = 2000
		env.MaxCallDepth = 32
		env.MaxLoopCallRepeat = 64
		env.UnitsPerEm = 1000
		env.XScale = 0x10000
		env.YScale = 0x10000
		env.TTMetricsScale = 0x10000
		env.CVT = make([]int32, 16)
		for i := range env.CVT {
			env.CVT[i] = int32(i * 64)
		}

		pts := []api.Vector{
			{X: 0, Y: 0},
			{X: 400, Y: 0},
			{X: 400, Y: 600},
			{X: 0, Y: 600},
			{X: 0, Y: 0},    // phantom 0
			{X: 500, Y: 0},  // phantom 1
			{X: 0, Y: 700},  // phantom 2
			{X: 0, Y: -100}, // phantom 3
		}
		orig := make([]api.Vector, len(pts))
		copy(orig, pts)
		unscaled := make([]api.Vector, len(pts))
		copy(unscaled, pts)

		env.Zones[1] = Zone{
			Points:                 pts,
			OriginalPoints:         orig,
			UnscaledOriginalPoints: unscaled,
			TouchedX:               make([]bool, len(pts)),
			TouchedY:               make([]bool, len(pts)),
			Tags:                   []byte{1, 1, 1, 1, 0, 0, 0, 0},
			Contours:               []int{3},
		}
		env.Code = code
		env.IP = 0
		if len(code) > 0 && code[0]&0x01 == 0 {
			env.DisallowFunctionDefs = true
		}
		_ = env.Run()
	})
}
