package sfnt

import (
	"encoding/binary"
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
	"github.com/dh-kam/freetype-go/layout"
)

func FuzzParseSFNT(f *testing.F) {
	// Seed with dummy SFNT data from TestLoadGlyphSimple
	data := make([]byte, 1000)
	binary.BigEndian.PutUint32(data[0:4], 0x00010000)
	binary.BigEndian.PutUint16(data[4:6], 4)
	copy(data[12:16], "glyf")
	binary.BigEndian.PutUint32(data[20:24], 200)
	binary.BigEndian.PutUint32(data[24:28], 100)
	copy(data[28:32], "head")
	binary.BigEndian.PutUint32(data[36:40], 300)
	binary.BigEndian.PutUint32(data[40:44], 54)
	copy(data[44:48], "loca")
	binary.BigEndian.PutUint32(data[52:56], 400)
	binary.BigEndian.PutUint32(data[56:60], 20)
	copy(data[60:64], "maxp")
	binary.BigEndian.PutUint32(data[68:72], 500)
	binary.BigEndian.PutUint32(data[72:76], 6)
	binary.BigEndian.PutUint16(data[300+18:300+20], 1000) // unitsPerEm
	binary.BigEndian.PutUint16(data[300+50:300+52], 0)
	binary.BigEndian.PutUint16(data[500+4:500+6], 2)
	binary.BigEndian.PutUint16(data[400:402], 0)
	binary.BigEndian.PutUint16(data[402:404], 5)
	binary.BigEndian.PutUint16(data[404:406], 25)

	f.Add(data)
	f.Add([]byte{}) // Empty seed

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 512<<10 {
			t.Skip("keeping SFNT fuzz input bounded")
		}
		stream := core.NewMemoryStream(data)
		loader := NewLoader(core.NewSystem())
		face, err := loader.LoadFace(stream)
		if err != nil {
			return
		}

		_ = face.SetPixelSizes(16, 16)
		numGlyphs := face.GetNumGlyphs()
		if numGlyphs > 0 {
			_, _ = face.LoadGlyph(0, api.LoadDefault|api.LoadRender)
			_, _ = face.LoadGlyph(0, api.LoadMonochrome|api.LoadRender)
			_, _ = face.LoadGlyph(0, api.LoadTargetLight|api.LoadRender)
			if numGlyphs > 1 {
				_, _ = face.LoadGlyph(numGlyphs-1, api.LoadNoHinting|api.LoadRender)
			}
		}
		_, _ = face.GetGlyphIndex('A')
		_, _ = face.GetGlyphIndex(' ')
		_ = face.GetUnitsPerEm()

		if sf, ok := face.(*Face); ok {
			_, _ = sf.ShapeWithOptions("Ab 12", ShapeOptions{Direction: layout.DirLTR})
			_, _ = sf.ShapeWithOptions("مرحبا (123) שלום", ShapeOptions{Direction: layout.DirAuto})
		}
	})
}

func FuzzParseSFNTTables(f *testing.F) {
	f.Add([]byte{})
	// Minimal cmap v0 with 1 format-0 subtable
	cmapSeed := make([]byte, 12+262)
	binary.BigEndian.PutUint16(cmapSeed[2:4], 1)
	binary.BigEndian.PutUint16(cmapSeed[4:6], 1)
	binary.BigEndian.PutUint32(cmapSeed[8:12], 12)
	binary.BigEndian.PutUint16(cmapSeed[14:16], 262)
	f.Add(cmapSeed)
	// Minimal kern v0 header
	kernSeed := make([]byte, 18)
	binary.BigEndian.PutUint16(kernSeed[2:4], 1)
	binary.BigEndian.PutUint16(kernSeed[6:8], 14)
	f.Add(kernSeed)
	// Minimal VDMX header
	vdmxSeed := make([]byte, 16)
	binary.BigEndian.PutUint16(vdmxSeed[2:4], 1)
	binary.BigEndian.PutUint16(vdmxSeed[4:6], 1)
	f.Add(vdmxSeed)
	// Minimal sbix header
	sbixSeed := make([]byte, 12)
	binary.BigEndian.PutUint16(sbixSeed[0:2], 1)
	binary.BigEndian.PutUint32(sbixSeed[4:8], 1)
	binary.BigEndian.PutUint32(sbixSeed[8:12], 12)
	f.Add(sbixSeed)

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 256<<10 {
			t.Skip("keeping SFNT subtable fuzz input bounded")
		}

		if cm, err := parseCMap(core.NewMemoryStream(data)); err == nil && cm != nil {
			_ = cm.Lookup('A')
			_ = cm.Lookup(0x0627)
		}
		if kt, err := parseKern(data); err == nil && kt != nil {
			_ = kt.Pair(1, 2)
		}
		_, _ = parseVDMX(core.NewMemoryStream(data))
		_, _ = parseHdmx(core.NewMemoryStream(data), 16)
		_, _ = parseLTSH(core.NewMemoryStream(data))
		_, _ = parseSTAT(core.NewMemoryStream(data))
		_, _ = ParseBASE(core.NewMemoryStream(data))
		_, _ = ParseJstf(core.NewMemoryStream(data))
		if sbix, err := parseSbix(core.NewMemoryStream(data)); err == nil {
			_, _ = sbix.GetImage(0, 16)
		}
		if cblc, err := parseCBLC(core.NewMemoryStream(data)); err == nil {
			if cbdt, err2 := parseCBDT(core.NewMemoryStream(data)); err2 == nil {
				_, _ = GetCBLCImageAtPPEM(cblc, cbdt, 0, 16)
			}
		}
	})
}
