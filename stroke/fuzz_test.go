package stroke

import (
	"encoding/binary"
	"testing"

	"github.com/dh-kam/freetype-go/api"
)

func FuzzStrokeOutline(f *testing.F) {
	f.Add([]byte{})
	// Simple square with radius=64
	f.Add([]byte{
		0x40, 0x00, 0x00, 0x04,
		0x00, 0x00, 0x00, 0x00, 0x01,
		0x00, 0x04, 0x00, 0x00, 0x01,
		0x00, 0x04, 0x00, 0x04, 0x01,
		0x00, 0x00, 0x00, 0x04, 0x01,
		0x01, 0x03,
	})
	// Conic + cubic curve
	f.Add([]byte{
		0x80, 0x01, 0x05, 0x05,
		0x00, 0x01, 0x00, 0x01, 0x01,
		0x00, 0x03, 0x00, 0x00, 0x00,
		0x00, 0x05, 0x00, 0x02, 0x01,
		0x00, 0x04, 0x00, 0x05, 0x02,
		0x00, 0x01, 0x00, 0x04, 0x02,
		0x01, 0x04,
	})

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) < 4 || len(data) > 4096 {
			return
		}

		radius := int32(int16(binary.LittleEndian.Uint16(data[0:2])))
		flags := data[2]
		nPts := int(data[3]) % 48
		pos := 4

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
			nContours := int(data[pos]) % 12
			pos++
			contours = make([]int, 0, nContours)
			for i := 0; i < nContours && pos < len(data); i++ {
				contours = append(contours, int(int8(data[pos])))
				pos++
			}
		} else if len(points) > 0 {
			contours = []int{len(points) - 1}
		}

		outline := &Outline{
			Points:   points,
			Tags:     tags,
			Contours: contours,
		}

		caps := []LineCap{LineCapButt, LineCapRound, LineCapSquare}
		joins := []LineJoin{LineJoinRound, LineJoinBevel, LineJoinMiter}
		s := NewStroker()
		s.SetCaps(caps[int(flags)%len(caps)])
		s.SetJoins(joins[int(flags>>2)%len(joins)])
		_, _ = s.Stroke(outline, radius)
	})
}
