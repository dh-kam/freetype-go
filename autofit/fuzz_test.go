package autofit

import (
	"encoding/binary"
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

func FuzzAutoFitAndLightHinter(f *testing.F) {
	f.Add([]byte{})
	// H-like glyph shape in 26.6 pixels
	f.Add([]byte{
		0x18, 0x00, 0x04,
		0x00, 0x01, 0x00, 0x00, 0x01,
		0x00, 0x04, 0x00, 0x00, 0x01,
		0x00, 0x04, 0x00, 0x08, 0x01,
		0x00, 0x01, 0x00, 0x08, 0x01,
		0x01, 0x03,
	})

	sys := core.NewSystem()

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) < 3 || len(data) > 4096 {
			return
		}

		sizePx := int32(data[0])%128 + 1
		flags := data[1]
		nPts := int(data[2]) % 64
		pos := 3

		points := make([]api.Vector, 0, nPts)
		tags := make([]byte, 0, nPts)
		for i := 0; i < nPts && pos+5 <= len(data); i++ {
			x := int32(int16(binary.LittleEndian.Uint16(data[pos : pos+2])))
			y := int32(int16(binary.LittleEndian.Uint16(data[pos+2 : pos+4])))
			tag := data[pos+4]
			pos += 5
			points = append(points, api.Vector{X: x, Y: y})
			tags = append(tags, tag)
		}

		var contours []int
		if pos < len(data) {
			nContours := int(data[pos]) % 16
			pos++
			contours = make([]int, 0, nContours)
			for i := 0; i < nContours && pos < len(data); i++ {
				contours = append(contours, int(int8(data[pos])))
				pos++
			}
		} else if len(points) > 0 {
			contours = []int{len(points) - 1}
		}

		cloneOutline := func() *core.Outline {
			p := make([]api.Vector, len(points))
			copy(p, points)
			tg := make([]byte, len(tags))
			copy(tg, tags)
			c := make([]int, len(contours))
			copy(c, contours)
			return &core.Outline{Points: p, Tags: tg, Contours: c}
		}

		_, _ = ComputeStandardHorzWidthsFU(points, tags, contours, 1000)

		lh := NewLightHinter()
		_ = lh.Hint(cloneOutline(), sizePx<<6)

		ah := NewAutoHinter(sys)
		_ = ah.Hint(cloneOutline(), sizePx<<6)

		if flags&0x01 != 0 {
			_ = HintCFFOutline(cloneOutline(), &api.CFFHintData{
				BlueZones: []api.CFFBlueZone{{Flat26: 0, Overshoot26: -16, IsBottom: true}},
				HStems:    []api.CFFHStem{{Bottom26: 0, Top26: 64}, {Bottom26: 512, Top26: 576}},
				StdHW26:   64,
			})
			_ = ScaleAndHintCFFOutline(cloneOutline(), &CFFHintParams{
				UnitsPerEm: 1000,
				XPPEM:      sizePx,
				YPPEM:      sizePx,
				XScale266:  (sizePx << 16) / 1000,
				YScale266:  (sizePx << 16) / 1000,
				BlueValues: []float64{-10, 0, 700, 715},
				BlueScale:  0.039625,
				BlueShift:  7,
				BlueFuzz:   1,
				HStems:     []CFFHStemFU{{Y: 0, DY: 80}, {Y: 620, DY: 80}},
				ApplyHints: true,
			})
		}
	})
}
