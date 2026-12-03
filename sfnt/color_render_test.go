package sfnt

import (
	"bytes"
	"encoding/binary"
	"sync"
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/color"
	"github.com/dh-kam/freetype-go/core"
)

func buildRectSimpleGlyph(xMin, yMin, xMax, yMax int16) []byte {
	var b bytes.Buffer
	w16 := func(v int16) { _ = binary.Write(&b, binary.BigEndian, v) }
	wu16 := func(v uint16) { _ = binary.Write(&b, binary.BigEndian, v) }

	w16(1) // numberOfContours
	w16(xMin)
	w16(yMin)
	w16(xMax)
	w16(yMax)
	wu16(3) // endPtsOfContours[0]
	wu16(0) // instructionLength
	// Flags: on-curve (0x01), 16-bit deltas.
	b.Write([]byte{0x01, 0x01, 0x01, 0x01})
	// X deltas: xMin -> xMax -> xMax -> xMin
	w16(xMin)
	w16(xMax - xMin)
	w16(0)
	w16(xMin - xMax)
	// Y deltas: yMin -> yMin -> yMax -> yMax
	w16(yMin)
	w16(0)
	w16(yMax - yMin)
	w16(0)
	for b.Len()%4 != 0 {
		b.WriteByte(0)
	}
	return b.Bytes()
}

func buildTestCPALTable(colors []color.RGBA) []byte {
	var b bytes.Buffer
	wu16 := func(v uint16) { _ = binary.Write(&b, binary.BigEndian, v) }
	wu32 := func(v uint32) { _ = binary.Write(&b, binary.BigEndian, v) }

	wu16(0)                   // version
	wu16(uint16(len(colors))) // numPaletteEntries
	wu16(1)                   // numPalettes
	wu16(uint16(len(colors))) // numColorRecords
	wu32(14)                  // colorRecordsArrayOffset (12 header + 2 paletteOffset)
	wu16(0)                   // palette 0 starts at 0
	for _, c := range colors {
		b.Write([]byte{c.B, c.G, c.R, c.A}) // CPAL stores BGRA
	}
	return b.Bytes()
}

func buildTestCOLRv1AndV0Table() []byte {
	// Builds a COLR v1 table with:
	// - v0 BaseGlyphRecord for glyph 1: layer glyph 1 (palette 0 = red) + layer glyph 2 (palette 1 = 50% blue)
	// - v1 BaseGlyphV1Record for glyph 1: PaintGlyph(glyph 1, PaintLinearGradient(0,0 -> 1000,0, red -> green))
	var b bytes.Buffer
	wu16 := func(v uint16) { _ = binary.Write(&b, binary.BigEndian, v) }
	wi16 := func(v int16) { _ = binary.Write(&b, binary.BigEndian, v) }
	wu32 := func(v uint32) { _ = binary.Write(&b, binary.BigEndian, v) }
	putOff24 := func(v uint32) {
		b.Write([]byte{byte(v >> 16), byte(v >> 8), byte(v)})
	}

	// Layout:
	// [0..34)  header (34 bytes)
	// [34..40) v0 base glyph records (1 * 6 = 6 bytes)
	// [40..48) v0 layer records (2 * 4 = 8 bytes)
	// [48..)   v1 base glyph list:
	//   [48..52) numBaseGlyphPaintRecords = 1
	//   [52..58) glyphID=1, paintOffset=10 (abs 58)
	//   [58..64) PaintGlyph (format 10, 6 bytes): paintOffset=6 (abs 64), glyphID=1
	//   [64..80) PaintLinearGradient (format 4, 16 bytes): colorLineOffset=16 (abs 80), x0=0,y0=0,x1=1000,y1=0,x2=0,y2=1000
	//   [80..95) ColorLine (3 + 2*6 = 15 bytes): extend=0 (pad), numStops=2, stop0=(0, pal0, 1.0), stop1=(1.0, pal2, 1.0)
	wu16(1)  // version
	wu16(1)  // numBaseGlyphRecords (v0)
	wu32(34) // baseGlyphRecordsOffset
	wu32(40) // layerRecordsOffset
	wu16(2)  // numLayerRecords
	wu32(48) // baseGlyphListOffset (v1)
	wu32(0)  // layerListOffset
	wu32(0)  // clipListOffset
	wu32(0)  // varIndexMapOffset
	wu32(0)  // itemVariationStoreOffset

	// v0 BaseGlyphRecord (offset 34): glyph 1 -> layers [0..2)
	wu16(1)
	wu16(0)
	wu16(2)

	// v0 LayerRecords (offset 40)
	wu16(1)
	wu16(0) // red
	wu16(2)
	wu16(1) // 50% blue

	// v1 BaseGlyphList (offset 48)
	wu32(1)  // count
	wu16(1)  // glyphID = 1
	wu32(10) // paintOffset relative to 48 -> 58

	// PaintGlyph (offset 58, 6 bytes)
	b.WriteByte(10)
	putOff24(6) // relative to 58 -> 64
	wu16(1)     // glyphID = 1

	// PaintLinearGradient (offset 64, 16 bytes)
	b.WriteByte(4)
	putOff24(16) // relative to 64 -> 80
	wi16(0)      // x0
	wi16(0)      // y0
	wi16(1000)   // x1
	wi16(0)      // y1
	wi16(0)      // x2
	wi16(1000)   // y2

	// ColorLine (offset 80)
	b.WriteByte(color.ExtendPad)
	wu16(2)     // numStops
	wi16(0)     // stop0 offset = 0.0
	wu16(0)     // palette 0 (red)
	wi16(16384) // alpha = 1.0
	wi16(16384) // stop1 offset = 1.0
	wu16(2)     // palette 2 (green)
	wi16(16384) // alpha = 1.0

	return b.Bytes()
}

func TestFaceRenderColorGlyph_EndToEndSFNT(t *testing.T) {
	// Glyph 0: empty .notdef
	// Glyph 1: [0, 0] - [1000, 1000] square
	// Glyph 2: [500, 0] - [1000, 1000] right half square
	g1 := buildRectSimpleGlyph(0, 0, 1000, 1000)
	g2 := buildRectSimpleGlyph(500, 0, 1000, 1000)

	glyf := append(append([]byte{}, g1...), g2...)
	loca := make([]byte, 16)
	binary.BigEndian.PutUint32(loca[0:4], 0)
	binary.BigEndian.PutUint32(loca[4:8], 0)
	binary.BigEndian.PutUint32(loca[8:12], uint32(len(g1)))
	binary.BigEndian.PutUint32(loca[12:16], uint32(len(g1)+len(g2)))

	head := make([]byte, 54)
	head[1] = 1
	head[12], head[13], head[14], head[15] = 0x5F, 0x0F, 0x3C, 0xF5
	binary.BigEndian.PutUint16(head[18:20], 1000) // unitsPerEm = 1000
	binary.BigEndian.PutUint16(head[50:52], 1)    // indexToLocFormat = 1 (long)

	maxp := make([]byte, 32)
	maxp[1] = 1
	binary.BigEndian.PutUint16(maxp[4:6], 3) // numGlyphs = 3

	hhea := make([]byte, 36)
	hhea[1] = 1
	binary.BigEndian.PutUint16(hhea[34:36], 3)

	hmtx := make([]byte, 12)
	binary.BigEndian.PutUint16(hmtx[0:2], 1000)
	binary.BigEndian.PutUint16(hmtx[4:6], 1000)
	binary.BigEndian.PutUint16(hmtx[8:10], 1000)

	cpal := buildTestCPALTable([]color.RGBA{
		{R: 255, G: 0, B: 0, A: 255}, // 0: red
		{R: 0, G: 0, B: 255, A: 128}, // 1: 50% blue
		{R: 0, G: 255, B: 0, A: 255}, // 2: green
	})
	colr := buildTestCOLRv1AndV0Table()

	fontBytes := buildSFNTTestData(t, []sfntTestTable{
		{tag: "COLR", data: colr},
		{tag: "CPAL", data: cpal},
		{tag: "glyf", data: glyf},
		{tag: "head", data: head},
		{tag: "hhea", data: hhea},
		{tag: "hmtx", data: hmtx},
		{tag: "loca", data: loca},
		{tag: "maxp", data: maxp},
	})

	loader := NewLoader(&mockSystem{})
	apiFace, err := loader.LoadFace(core.NewMemoryStream(fontBytes))
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face, ok := apiFace.(*Face)
	if !ok {
		t.Fatalf("expected *sfnt.Face, got %T", apiFace)
	}
	if err := face.SetPixelSizes(40, 40); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}

	if !face.HasColorGlyph(1) || face.HasColorGlyph(2) {
		t.Fatalf("unexpected HasColorGlyph results: gid1=%v gid2=%v", face.HasColorGlyph(1), face.HasColorGlyph(2))
	}
	if face.COLR() == nil || face.CPAL() == nil {
		t.Fatal("expected parsed COLR and CPAL on face")
	}

	// Render COLR v1 (linear gradient red -> green across 40x40 square).
	v1, err := face.RenderColorGlyph(1, color.RenderOptions{})
	if err != nil {
		t.Fatalf("RenderColorGlyph v1 failed: %v", err)
	}
	if v1 == nil || v1.Image == nil || v1.Image.Width != 40 || v1.Image.Height != 40 {
		t.Fatalf("unexpected v1 image: %+v", v1)
	}
	leftPx := v1.At(1, 20)
	midPx := v1.At(20, 20)
	rightPx := v1.At(38, 20)
	if leftPx.R < 235 || leftPx.G > 20 || leftPx.A != 255 {
		t.Fatalf("expected left pixel mostly red, got %+v", leftPx)
	}
	if midPx.R < 110 || midPx.R > 145 || midPx.G < 110 || midPx.G > 145 || midPx.A != 255 {
		t.Fatalf("expected mid pixel ~50/50 red/green, got %+v", midPx)
	}
	if rightPx.G < 235 || rightPx.R > 20 || rightPx.A != 255 {
		t.Fatalf("expected right pixel mostly green, got %+v", rightPx)
	}

	// Render COLR v0 (ForceV0: red left half, 50% blue over red on right half).
	v0, err := face.RenderColorGlyph(1, color.RenderOptions{ForceV0: true})
	if err != nil {
		t.Fatalf("RenderColorGlyph v0 failed: %v", err)
	}
	if v0 == nil || v0.Image.Width != 40 || v0.Image.Height != 40 {
		t.Fatalf("unexpected v0 image: %+v", v0)
	}
	if got := v0.At(10, 20); got != (color.RGBA{R: 255, G: 0, B: 0, A: 255}) {
		t.Fatalf("expected v0 left red, got %+v", got)
	}
	overlap := v0.At(30, 20)
	if overlap.R < 125 || overlap.R > 129 || overlap.B < 126 || overlap.B > 130 || overlap.A != 255 {
		t.Fatalf("expected v0 right overlap ~(127,0,128,255), got %+v", overlap)
	}

	// Concurrency test under -race.
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(forceV0 bool) {
			defer wg.Done()
			if _, err := face.RenderColorGlyph(1, color.RenderOptions{ForceV0: forceV0}); err != nil {
				t.Errorf("concurrent RenderColorGlyph failed: %v", err)
			}
		}(i%2 == 0)
	}
	wg.Wait()
}

func TestFaceRenderColorGlyph_PaintTransformWireOrderAndSubFUnitPrecision(t *testing.T) {
	// Verify clone26Dot6Outline preserves sub-FUnit 1/64 fractional precision while
	// trimming trailing phantom points.
	raw := &core.Outline{
		Points: []api.Vector{
			{X: 16, Y: 32},   // (0.25, 0.5) FUnits
			{X: 6416, Y: 48}, // (100.25, 0.75) FUnits
			{X: 9999, Y: 9999},
		},
		Tags:     []byte{1, 1, 1},
		Contours: []int{1},
	}
	cloned := clone26Dot6Outline(raw, 2)
	if len(cloned.Points) != 2 || cloned.Points[0] != (api.Vector{X: 16, Y: 32}) || cloned.Points[1] != (api.Vector{X: 6416, Y: 48}) {
		t.Fatalf("clone26Dot6Outline lost fractional 26.6 coordinates: %+v", cloned.Points)
	}
	// Verify faceOutlineLoader satisfies color.Outline26Dot6Loader.
	var _ color.Outline26Dot6Loader = faceOutlineLoader{}

	// End-to-end SFNT test with binary COLR v1 PaintTransform:
	// Glyph 1: asymmetric rectangle [0, 0] - [1000, 400]
	// Affine2x3 wire order: xx=0, yx=1, xy=-1, yy=0, dx=500, dy=0 (all Fixed 16.16)
	// Maps (x, y) -> (-y + 500, x), so [0,1000]x[0,400] -> [100,500]x[0,1000]!
	g1 := buildRectSimpleGlyph(0, 0, 1000, 400)
	loca := make([]byte, 12)
	binary.BigEndian.PutUint32(loca[0:4], 0)
	binary.BigEndian.PutUint32(loca[4:8], 0)
	binary.BigEndian.PutUint32(loca[8:12], uint32(len(g1)))

	head := make([]byte, 54)
	head[1] = 1
	head[12], head[13], head[14], head[15] = 0x5F, 0x0F, 0x3C, 0xF5
	binary.BigEndian.PutUint16(head[18:20], 1000)
	binary.BigEndian.PutUint16(head[50:52], 1)

	maxp := make([]byte, 32)
	maxp[1] = 1
	binary.BigEndian.PutUint16(maxp[4:6], 2)

	hhea := make([]byte, 36)
	hhea[1] = 1
	binary.BigEndian.PutUint16(hhea[34:36], 2)

	hmtx := make([]byte, 8)
	binary.BigEndian.PutUint16(hmtx[0:2], 1000)
	binary.BigEndian.PutUint16(hmtx[4:6], 1000)

	cpal := buildTestCPALTable([]color.RGBA{{R: 255, G: 0, B: 0, A: 255}})

	var cb bytes.Buffer
	wu16 := func(v uint16) { _ = binary.Write(&cb, binary.BigEndian, v) }
	wu32 := func(v uint32) { _ = binary.Write(&cb, binary.BigEndian, v) }
	wFixed := func(v int32) { _ = binary.Write(&cb, binary.BigEndian, v*65536) }
	wOff24 := func(v uint32) { cb.Write([]byte{byte(v >> 16), byte(v >> 8), byte(v)}) }

	wu16(1)
	wu16(0)
	wu32(0)
	wu32(0)
	wu16(0)
	wu32(34)
	wu32(0)
	wu32(0)
	wu32(0)
	wu32(0)
	wu32(1)
	wu16(1)
	wu32(10)
	cb.WriteByte(12) // PaintTransform
	wOff24(7)
	wOff24(18)
	cb.WriteByte(10) // PaintGlyph
	wOff24(6)
	wu16(1)
	cb.WriteByte(2) // PaintSolid
	wu16(0)
	_ = binary.Write(&cb, binary.BigEndian, int16(16384))
	// Affine2x3 wire order: xx, yx, xy, yy, dx, dy
	wFixed(0)
	wFixed(1)
	wFixed(-1)
	wFixed(0)
	wFixed(500)
	wFixed(0)

	fontBytes := buildSFNTTestData(t, []sfntTestTable{
		{tag: "COLR", data: cb.Bytes()},
		{tag: "CPAL", data: cpal},
		{tag: "glyf", data: g1},
		{tag: "head", data: head},
		{tag: "hhea", data: hhea},
		{tag: "hmtx", data: hmtx},
		{tag: "loca", data: loca},
		{tag: "maxp", data: maxp},
	})

	loader := NewLoader(&mockSystem{})
	apiFace, err := loader.LoadFace(core.NewMemoryStream(fontBytes))
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face := apiFace.(*Face)
	if err := face.SetPixelSizes(100, 100); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}

	canvas := color.Rect{MinX: 0, MinY: 0, MaxX: 100, MaxY: 100}
	img, err := face.RenderColorGlyph(1, color.RenderOptions{Canvas: &canvas})
	if err != nil {
		t.Fatalf("RenderColorGlyph PaintTransform failed: %v", err)
	}
	// Transformed box in 100px EM is X=[10, 50], Y_up=[0, 100] -> top-down X=[10, 50], Y=[0, 100).
	if got := img.At(30, 50); got != (color.RGBA{R: 255, G: 0, B: 0, A: 255}) {
		t.Fatalf("expected rotated+translated pixel at (30,50) to be red, got %+v", got)
	}
	if got := img.At(70, 50); got != (color.RGBA{}) {
		t.Fatalf("expected pixel outside transformed box at (70,50) to be transparent, got %+v", got)
	}
}
