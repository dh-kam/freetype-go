package raster

import (
	"encoding/binary"
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

func fuzzOutlineSeed(w, h, flags byte, pts [][3]int16, contours []byte) []byte {
	out := make([]byte, 0, 4+len(pts)*5+1+len(contours))
	out = append(out, w, h, flags, byte(len(pts)))
	for _, p := range pts {
		var tmp [4]byte
		binary.LittleEndian.PutUint16(tmp[0:2], uint16(p[0]))
		binary.LittleEndian.PutUint16(tmp[2:4], uint16(p[1]))
		out = append(out, tmp[:]...)
		out = append(out, byte(p[2]))
	}
	out = append(out, byte(len(contours)))
	out = append(out, contours...)
	return out
}

func FuzzRasterizers(f *testing.F) {
	f.Add([]byte{})
	// Triangle (MODE_GRAY)
	f.Add(fuzzOutlineSeed(32, 32, 0, [][3]int16{
		{4 << 6, 4 << 6, 1},
		{28 << 6, 6 << 6, 1},
		{16 << 6, 28 << 6, 1},
	}, []byte{2}))
	// Quadratic + cubic curves (MODE_MONO)
	f.Add(fuzzOutlineSeed(48, 48, 1, [][3]int16{
		{6 << 6, 6 << 6, 1},
		{24 << 6, 2 << 6, 0},
		{42 << 6, 10 << 6, 1},
		{44 << 6, 28 << 6, 2},
		{28 << 6, 44 << 6, 2},
		{8 << 6, 38 << 6, 1},
	}, []byte{5}))
	// LCD mode with overlap render + flipY
	f.Add(fuzzOutlineSeed(24, 24, 2|(1<<3)|(1<<4)|(1<<5), [][3]int16{
		{2 << 6, 2 << 6, 1},
		{20 << 6, 20 << 6, 1},
		{20 << 6, 2 << 6, 1},
		{2 << 6, 20 << 6, 1},
	}, []byte{3}))

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) < 4 || len(data) > 4096 {
			return
		}

		w := int(data[0])%96 + 1
		h := int(data[1])%96 + 1
		flags := data[2]
		nPts := int(data[3]) % 64
		pos := 4

		points := make([]api.Vector, 0, nPts)
		floatPts := make([][2]float32, 0, nPts)
		tags := make([]byte, 0, nPts)
		for i := 0; i < nPts && pos+5 <= len(data); i++ {
			x := int32(int16(binary.LittleEndian.Uint16(data[pos : pos+2])))
			y := int32(int16(binary.LittleEndian.Uint16(data[pos+2 : pos+4])))
			tag := data[pos+4]
			pos += 5
			// Occasionally amplify coordinates to exercise clipping / overflow guards.
			if flags&0x80 != 0 {
				x <<= 6
				y <<= 6
			}
			points = append(points, api.Vector{X: x, Y: y})
			floatPts = append(floatPts, [2]float32{float32(x) / 64.0, float32(y) / 64.0})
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

		outline := &core.Outline{
			Points:   points,
			Tags:     tags,
			Contours: contours,
		}

		pixelModes := []uint8{api.MODE_GRAY, api.MODE_MONO, api.MODE_LCD, api.MODE_LCD_V}
		mode := pixelModes[flags&0x03]
		pitch := w
		rows := h
		switch mode {
		case api.MODE_MONO:
			pitch = (w + 7) / 8
		case api.MODE_LCD:
			pitch = w * 3
		case api.MODE_LCD_V:
			rows = h * 3
		}
		bmp := &core.Bitmap{
			Rows:      rows,
			Width:     w,
			Pitch:     pitch,
			PixelMode: mode,
			Buffer:    make([]byte, rows*pitch),
		}
		if flags&0x10 != 0 {
			bmp.Pitch = -pitch
		}

		smooth := NewSmoothRasterizer()
		smooth.SetFreeTypeFillRule(flags&0x04 != 0)
		smooth.SetOverlapRender(flags&0x08 != 0)
		_ = smooth.Render(outline, bmp)

		// Exercise Skia AAA rasterizer on grayscale buffers (positive pitch).
		skiaBmp := &core.Bitmap{
			Rows:      h,
			Width:     w,
			Pitch:     w,
			PixelMode: api.MODE_GRAY,
			Buffer:    make([]byte, w*h),
		}
		skia := NewSkiaSuperScanRasterizer()
		_ = skia.Render(outline, skiaBmp)
		_ = skia.RenderFloat(floatPts, tags, contours, skiaBmp)
		if flags&0x20 != 0 {
			_ = EmboldenOutlineXY(outline, len(points), 16, 8)
			_ = emboldenFloatPoints(floatPts, contours, len(floatPts), 0.2, 0.1)
		}
	})
}
