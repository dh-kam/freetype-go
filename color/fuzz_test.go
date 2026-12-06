package color_test

import (
	"encoding/binary"
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/color"
	"github.com/dh-kam/freetype-go/core"
	"github.com/dh-kam/freetype-go/raster"
)

func fuzzMinimalCPAL() []byte {
	// CPAL v0: 1 palette with 2 BGRA entries.
	buf := make([]byte, 14+8)
	binary.BigEndian.PutUint16(buf[0:2], 0)   // version
	binary.BigEndian.PutUint16(buf[2:4], 2)   // numPaletteEntries
	binary.BigEndian.PutUint16(buf[4:6], 1)   // numPalettes
	binary.BigEndian.PutUint16(buf[6:8], 2)   // numColorRecords
	binary.BigEndian.PutUint32(buf[8:12], 14) // offsetFirstColorRecord
	binary.BigEndian.PutUint16(buf[12:14], 0) // colorRecordIndices[0]
	// Entry 0: red (BGRA)
	buf[14], buf[15], buf[16], buf[17] = 0, 0, 255, 255
	// Entry 1: blue (BGRA)
	buf[18], buf[19], buf[20], buf[21] = 255, 0, 0, 200
	return buf
}

func fuzzMinimalCOLRv0() []byte {
	// COLR v0: 1 base glyph (gid 1 -> 2 layers).
	buf := make([]byte, 14+6+8)
	binary.BigEndian.PutUint16(buf[0:2], 0)   // version
	binary.BigEndian.PutUint16(buf[2:4], 1)   // numBaseGlyphRecords
	binary.BigEndian.PutUint32(buf[4:8], 14)  // baseGlyphRecordsOffset
	binary.BigEndian.PutUint32(buf[8:12], 20) // layerRecordsOffset
	binary.BigEndian.PutUint16(buf[12:14], 2) // numLayerRecords
	// BaseGlyphRecord[0]
	binary.BigEndian.PutUint16(buf[14:16], 1)
	binary.BigEndian.PutUint16(buf[16:18], 0)
	binary.BigEndian.PutUint16(buf[18:20], 2)
	// LayerRecords
	binary.BigEndian.PutUint16(buf[20:22], 2)
	binary.BigEndian.PutUint16(buf[22:24], 0)
	binary.BigEndian.PutUint16(buf[24:26], 3)
	binary.BigEndian.PutUint16(buf[26:28], 1)
	return buf
}

func fuzzMinimalCOLRv1() []byte {
	// COLR v1 header (34 bytes) + BaseGlyphList (10 bytes) + PaintGlyph (6 bytes) + PaintSolid (6 bytes).
	buf := make([]byte, 34+10+6+6)
	binary.BigEndian.PutUint16(buf[0:2], 1)    // version
	binary.BigEndian.PutUint32(buf[14:18], 34) // baseGlyphListOffset
	// BaseGlyphList at 34: numBaseGlyphPaintRecords = 1
	binary.BigEndian.PutUint32(buf[34:38], 1)
	binary.BigEndian.PutUint16(buf[38:40], 1)  // glyphID = 1
	binary.BigEndian.PutUint32(buf[40:44], 10) // paintOffset relative to BaseGlyphList -> 44
	// PaintGlyph (format 10) at 44: [10][paintOffset:3][glyphID:2]
	buf[44] = 10
	buf[45], buf[46], buf[47] = 0, 0, 6 // PaintSolid at 50
	binary.BigEndian.PutUint16(buf[48:50], 2)
	// PaintSolid (format 2) at 50: [2][paletteIndex:2][alpha:2]
	buf[50] = 2
	binary.BigEndian.PutUint16(buf[51:53], 0)
	binary.BigEndian.PutUint16(buf[53:55], 16384)
	return buf
}

func combineColorSeed(cpal, colr []byte) []byte {
	out := make([]byte, 2+len(cpal)+len(colr))
	binary.BigEndian.PutUint16(out[0:2], uint16(len(cpal)))
	copy(out[2:], cpal)
	copy(out[2+len(cpal):], colr)
	return out
}

func FuzzParseAndRenderCOLR(f *testing.F) {
	cpalSeed := fuzzMinimalCPAL()
	f.Add([]byte{})
	f.Add(combineColorSeed(cpalSeed, fuzzMinimalCOLRv0()))
	f.Add(combineColorSeed(cpalSeed, fuzzMinimalCOLRv1()))

	fallbackCPAL, err := color.ParseCPAL(core.NewMemoryStream(cpalSeed))
	if err != nil {
		f.Fatalf("fallback CPAL seed invalid: %v", err)
	}

	unitSquare := color.OutlineLoaderFunc(func(gid uint16) (api.Outline, error) {
		shift := int32(gid%8) * 10
		return &core.Outline{
			Points: []api.Vector{
				{X: shift, Y: shift},
				{X: shift + 400, Y: shift},
				{X: shift + 400, Y: shift + 400},
				{X: shift, Y: shift + 400},
			},
			Tags:     []byte{1, 1, 1, 1},
			Contours: []int{3},
		}, nil
	})
	rast := raster.NewSmoothRasterizer()

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 256<<10 {
			t.Skip("keeping COLR fuzz input bounded")
		}

		var cpalData, colrData []byte
		if len(data) >= 2 {
			split := int(binary.BigEndian.Uint16(data[0:2]))
			rest := data[2:]
			if split > len(rest) {
				split = len(rest) / 2
			}
			cpalData = rest[:split]
			colrData = rest[split:]
		} else {
			colrData = data
		}

		cpal, err := color.ParseCPAL(core.NewMemoryStream(cpalData))
		if err != nil || cpal == nil {
			cpal = fallbackCPAL
		}

		colr, err := color.ParseCOLR(core.NewMemoryStream(colrData))
		if err != nil || colr == nil {
			return
		}

		renderer := color.NewRenderer(colr, cpal)
		opts := color.RenderOptions{
			UnitsPerEm:            1000,
			PixelWidth:            32,
			PixelHeight:           32,
			OutlineLoader:         unitSquare,
			Rasterizer:            rast,
			MaxCanvasDimension:    256,
			MaxSurfaceMemoryBytes: 4 << 20,
		}

		// Render up to 2 discovered glyphs plus glyph 0/1.
		targets := []uint16{0, 1}
		for gid := range colr.BaseGlyphV1Records {
			targets = append(targets, gid)
			if len(targets) >= 4 {
				break
			}
		}
		for gid := range colr.BaseGlyphRecords {
			targets = append(targets, gid)
			if len(targets) >= 6 {
				break
			}
		}

		for i, gid := range targets {
			if i%2 == 1 {
				opts.VarCoords = []float32{0.5, -0.5}
			} else {
				opts.VarCoords = nil
			}
			_, _ = renderer.RenderGlyph(gid, opts)
		}
	})
}
