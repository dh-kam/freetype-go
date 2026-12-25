package bitmap

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

func buildTestBDFBytes() []byte {
	return []byte(`STARTFONT 2.1
FONT -test-bitmap-medium-r-normal--10-100-75-75-c-60-iso8859-1
SIZE 10 75 75
FONTBOUNDINGBOX 8 10 0 -2
STARTPROPERTIES 2
PIXEL_SIZE 10
DEFAULT_CHAR 65
ENDPROPERTIES
CHARS 2
STARTCHAR charA
ENCODING 65
SWIDTH 1000 0
DWIDTH 9 0
BBX 8 8 1 0
BITMAP
FF
81
81
81
81
81
81
FF
ENDCHAR
STARTCHAR charB
ENCODING 66
SWIDTH 1000 0
DWIDTH 7 0
BBX 6 8 0 0
BITMAP
FC
82
FC
82
82
82
82
FC
ENDCHAR
ENDFONT
`)
}

func buildTestPCFWithEncodingsBytes() []byte {
	buf := new(bytes.Buffer)
	buf.Write([]byte{0x01, 'p', 'c', 'f'})
	binary.Write(buf, binary.LittleEndian, uint32(3))

	metricsOffset := uint32(4 + 4 + 3*16)
	metricsSize := uint32(4 + 2 + 5)
	bitmapOffset := metricsOffset + metricsSize
	bitmapSize := uint32(4 + 4 + 4 + 16 + 1)
	encOffset := bitmapOffset + bitmapSize
	encSize := uint32(4 + 10 + 4) // format + 5 uint16 + 2 entries ('A', 'B')

	// Table 1: Metrics
	binary.Write(buf, binary.LittleEndian, uint32(PCF_METRICS))
	binary.Write(buf, binary.LittleEndian, uint32(PCF_DEFAULT_FORMAT|PCF_COMPRESSED_METRICS))
	binary.Write(buf, binary.LittleEndian, metricsSize)
	binary.Write(buf, binary.LittleEndian, metricsOffset)

	// Table 2: Bitmaps
	binary.Write(buf, binary.LittleEndian, uint32(PCF_BITMAPS))
	binary.Write(buf, binary.LittleEndian, uint32(PCF_DEFAULT_FORMAT|PCF_BIT_MASK))
	binary.Write(buf, binary.LittleEndian, bitmapSize)
	binary.Write(buf, binary.LittleEndian, bitmapOffset)

	// Table 3: BDF Encodings
	binary.Write(buf, binary.LittleEndian, uint32(PCF_BDF_ENCODINGS))
	binary.Write(buf, binary.LittleEndian, uint32(PCF_DEFAULT_FORMAT))
	binary.Write(buf, binary.LittleEndian, encSize)
	binary.Write(buf, binary.LittleEndian, encOffset)

	// Metrics payload (1 glyph: Left=1, Right=9, Width=10, Ascent=1, Descent=0)
	binary.Write(buf, binary.LittleEndian, uint32(PCF_DEFAULT_FORMAT|PCF_COMPRESSED_METRICS))
	binary.Write(buf, binary.LittleEndian, uint16(1))
	buf.Write([]byte{0x80 + 1, 0x80 + 9, 0x80 + 10, 0x80 + 1, 0x80})

	// Bitmaps payload
	binary.Write(buf, binary.LittleEndian, uint32(PCF_DEFAULT_FORMAT|PCF_BIT_MASK))
	binary.Write(buf, binary.LittleEndian, uint32(1))
	binary.Write(buf, binary.LittleEndian, uint32(0))
	binary.Write(buf, binary.LittleEndian, uint32(1))
	binary.Write(buf, binary.LittleEndian, uint32(1))
	binary.Write(buf, binary.LittleEndian, uint32(1))
	binary.Write(buf, binary.LittleEndian, uint32(1))
	buf.WriteByte(0x81)

	// Encodings payload: 'A' (65) -> glyph 0, 'B' (66) -> 0xFFFF (unmapped)
	binary.Write(buf, binary.LittleEndian, uint32(PCF_DEFAULT_FORMAT))
	binary.Write(buf, binary.LittleEndian, uint16(65))     // minCharOrByte2
	binary.Write(buf, binary.LittleEndian, uint16(66))     // maxCharOrByte2
	binary.Write(buf, binary.LittleEndian, uint16(0))      // minByte1
	binary.Write(buf, binary.LittleEndian, uint16(0))      // maxByte1
	binary.Write(buf, binary.LittleEndian, uint16(65))     // defaultChar
	binary.Write(buf, binary.LittleEndian, uint16(0))      // 'A' -> gid 0
	binary.Write(buf, binary.LittleEndian, uint16(0xFFFF)) // 'B' -> unmapped

	return buf.Bytes()
}

func buildTestFNTBytes() []byte {
	// Standard Windows 3.0 FNT (148-byte header) with two real glyphs:
	//   'A' (65): 8x4 checkerboard-border pattern
	//   'B' (66): 6x4 stripe pattern
	const height = 4
	bitsOff := uint32(fntV3HeaderBytes + 2*6)
	glyphA := []byte{0xFF, 0x81, 0x81, 0xFF}
	glyphB := []byte{0xFC, 0x84, 0x84, 0xFC}

	header := FNTHeader{
		Version:     0x0300,
		Size:        bitsOff + uint32(len(glyphA)+len(glyphB)),
		FirstChar:   65,
		LastChar:    66,
		DefaultChar: 0, // relative to FirstChar -> 'A'
		PixHeight:   height,
		Ascent:      3,
		BitsOffset:  bitsOff,
	}
	var v3Ext FNTHeaderV3Ext

	buf := new(bytes.Buffer)
	binary.Write(buf, binary.LittleEndian, header)
	binary.Write(buf, binary.LittleEndian, v3Ext)
	binary.Write(buf, binary.LittleEndian, uint16(8))
	binary.Write(buf, binary.LittleEndian, bitsOff)
	binary.Write(buf, binary.LittleEndian, uint16(6))
	binary.Write(buf, binary.LittleEndian, bitsOff+uint32(len(glyphA)))
	buf.Write(glyphA)
	buf.Write(glyphB)
	return buf.Bytes()
}

func TestBitmapDriverHandlesAndLoadsBDF(t *testing.T) {
	drv := NewLoader(core.NewSystem())
	stream := core.NewMemoryStream(buildTestBDFBytes())
	if !drv.Handles(stream) {
		t.Fatal("expected bitmap driver to handle BDF stream")
	}

	face, err := drv.LoadFace(stream)
	if err != nil {
		t.Fatalf("LoadFace(BDF) failed: %v", err)
	}
	if face.GetNumGlyphs() != 3 { // .notdef + 'A' + 'B'
		t.Fatalf("GetNumGlyphs() = %d, want 3", face.GetNumGlyphs())
	}
	if face.GetUnitsPerEm() != 10 {
		t.Fatalf("GetUnitsPerEm() = %d, want 10", face.GetUnitsPerEm())
	}
	if err := face.SetPixelSizes(10, 10); err != nil {
		t.Fatalf("SetPixelSizes(10, 10) failed: %v", err)
	}
	if err := face.SetPixelSizes(-1, 10); err == nil {
		t.Fatal("expected negative SetPixelSizes to fail")
	}

	gidA, err := face.GetGlyphIndex('A')
	if err != nil || gidA != 1 {
		t.Fatalf("GetGlyphIndex('A') = (%d, %v), want (1, nil)", gidA, err)
	}
	gidMissing, err := face.GetGlyphIndex('Z')
	if err != nil || gidMissing != 0 {
		t.Fatalf("GetGlyphIndex('Z') = (%d, %v), want (0, nil)", gidMissing, err)
	}
	if name, ok := api.GetGlyphName(face, gidA); !ok || name != "charA" {
		t.Fatalf("GetGlyphName(%d) = (%q, %v), want (charA, true)", gidA, name, ok)
	}

	adv, lsb, err := face.GetGlyphMetrics(gidA)
	if err != nil || adv != 9<<6 || lsb != 1<<6 {
		t.Fatalf("GetGlyphMetrics('A') = (%d, %d, %v), want (%d, %d, nil)", adv, lsb, err, 9<<6, 1<<6)
	}

	slot, err := face.LoadGlyph(gidA, api.LoadDefault|api.LoadRender)
	if err != nil {
		t.Fatalf("LoadGlyph('A') failed: %v", err)
	}
	bm := slot.GetBitmap()
	if bm == nil || bm.GetWidth() != 8 || bm.GetRows() != 8 {
		t.Fatalf("bitmap = %v, want 8x8", bm)
	}
	left, top, ok := api.GetBitmapPlacement(bm)
	if !ok || left != 1 || top != 8 {
		t.Fatalf("bitmap placement = (%d, %d, %v), want (1, 8, true)", left, top, ok)
	}
	metrics, ok := api.GetGlyphSlotMetrics(slot)
	if !ok || metrics.HoriAdvance != 9<<6 || metrics.Width != 8<<6 || metrics.Height != 8<<6 {
		t.Fatalf("slot metrics = (%+v, %v), unexpected", metrics, ok)
	}

	// Mutating returned bitmap buffer must not corrupt subsequent loads.
	bm.GetBuffer()[0] = 0
	slot2, err := face.LoadGlyph(gidA, api.LoadDefault)
	if err != nil {
		t.Fatalf("second LoadGlyph failed: %v", err)
	}
	if slot2.GetBitmap().GetBuffer()[0] != 255 {
		t.Fatal("bitmap clone isolation broken: caller mutation leaked into face")
	}

	// LoadNoBitmap skips bitmap payload while still returning metrics.
	slotNoBmp, err := face.LoadGlyph(gidA, api.LoadNoBitmap)
	if err != nil {
		t.Fatalf("LoadGlyph(LoadNoBitmap) failed: %v", err)
	}
	if slotNoBmp.GetBitmap() != nil {
		t.Fatal("expected nil bitmap when LoadNoBitmap is set")
	}

	glyphs, positions := face.Shape("AB")
	if len(glyphs) != 2 || glyphs[0] != 1 || glyphs[1] != 2 {
		t.Fatalf("Shape(AB) glyphs = %v, want [1 2]", glyphs)
	}
	if len(positions) != 2 || positions[0].X != 9<<6 || positions[1].X != 7<<6 {
		t.Fatalf("Shape(AB) positions = %+v, want X=[%d %d]", positions, 9<<6, 7<<6)
	}
}

func TestBitmapDriverHandlesAndLoadsPCF(t *testing.T) {
	drv := NewLoader(core.NewSystem())
	stream := core.NewMemoryStream(buildTestPCFWithEncodingsBytes())
	if !drv.Handles(stream) {
		t.Fatal("expected bitmap driver to handle PCF stream")
	}

	face, err := drv.LoadFace(stream)
	if err != nil {
		t.Fatalf("LoadFace(PCF) failed: %v", err)
	}
	gidA, err := face.GetGlyphIndex('A')
	if err != nil || gidA != 0 {
		t.Fatalf("GetGlyphIndex('A') = (%d, %v), want (0, nil)", gidA, err)
	}
	adv, lsb, err := face.GetGlyphMetrics(gidA)
	if err != nil || adv != 10<<6 || lsb != 1<<6 {
		t.Fatalf("GetGlyphMetrics(0) = (%d, %d, %v), want (%d, %d, nil)", adv, lsb, err, 10<<6, 1<<6)
	}
	slot, err := face.LoadGlyph(gidA, api.LoadDefault)
	if err != nil {
		t.Fatalf("LoadGlyph(0) failed: %v", err)
	}
	bm := slot.GetBitmap()
	if bm == nil || bm.GetWidth() != 8 || bm.GetRows() != 1 {
		t.Fatalf("PCF bitmap = %v, want 8x1", bm)
	}
	want := []byte{255, 0, 0, 0, 0, 0, 0, 255}
	if !bytes.Equal(bm.GetBuffer(), want) {
		t.Fatalf("PCF bitmap buffer = %v, want %v", bm.GetBuffer(), want)
	}
}

func TestBitmapDriverHandlesAndLoadsFNT(t *testing.T) {
	drv := NewLoader(core.NewSystem())
	stream := core.NewMemoryStream(buildTestFNTBytes())
	if !drv.Handles(stream) {
		t.Fatal("expected bitmap driver to handle FNT stream")
	}

	face, err := drv.LoadFace(stream)
	if err != nil {
		t.Fatalf("LoadFace(FNT) failed: %v", err)
	}
	if face.GetNumGlyphs() != 3 { // .notdef + 'A' + 'B'
		t.Fatalf("GetNumGlyphs() = %d, want 3", face.GetNumGlyphs())
	}
	gidA, err := face.GetGlyphIndex('A')
	if err != nil || gidA != 1 {
		t.Fatalf("GetGlyphIndex('A') = (%d, %v), want (1, nil)", gidA, err)
	}
	slot, err := face.LoadGlyph(gidA, api.LoadDefault)
	if err != nil {
		t.Fatalf("LoadGlyph('A') failed: %v", err)
	}
	bm := slot.GetBitmap()
	if bm == nil || bm.GetWidth() != 8 || bm.GetRows() != 4 {
		t.Fatalf("FNT bitmap = %v, want 8x4", bm)
	}
	wantA := []byte{
		255, 255, 255, 255, 255, 255, 255, 255,
		255, 0, 0, 0, 0, 0, 0, 255,
		255, 0, 0, 0, 0, 0, 0, 255,
		255, 255, 255, 255, 255, 255, 255, 255,
	}
	if got := bm.GetBuffer(); !bytes.Equal(got, wantA) {
		t.Fatalf("FNT 'A' unpacked pixels = %v, want %v", got, wantA)
	}
	// .notdef (gid 0) inherits DefaultChar ('A') bitmap.
	slotNotdef, err := face.LoadGlyph(0, api.LoadDefault)
	if err != nil {
		t.Fatalf("LoadGlyph(0) failed: %v", err)
	}
	if slotNotdef.GetBitmap() == nil || !bytes.Equal(slotNotdef.GetBitmap().GetBuffer(), wantA) {
		t.Fatalf("FNT .notdef bitmap did not match DefaultChar 'A'")
	}
}

func TestBitmapDriverRejectsNonBitmapStreams(t *testing.T) {
	drv := NewLoader(core.NewSystem())
	nonBitmaps := [][]byte{
		{},
		{0x00, 0x01, 0x00, 0x00, 0x00, 0x08, 0x00, 0x80}, // SFNT TrueType
		[]byte("OTTO\x00\x08\x00\x80"),                   // SFNT OTF
		[]byte("wOFF\x00\x01\x00\x00"),                   // WOFF
		[]byte("wOF2\x00\x01\x00\x00"),                   // WOFF2
		[]byte("%!PS-AdobeFont-1.0: Test"),               // Type 1 PFA
		[]byte("not a font at all"),
	}
	for i, data := range nonBitmaps {
		s := core.NewMemoryStream(data)
		if drv.Handles(s) {
			t.Errorf("case %d: Handles() = true, want false", i)
		}
		if _, err := drv.LoadFace(s); !errors.Is(err, core.ErrUnknownFontFormat) {
			t.Errorf("case %d: LoadFace() err = %v, want ErrUnknownFontFormat", i, err)
		}
	}
	if drv.Handles(nil) {
		t.Error("Handles(nil) = true, want false")
	}
	if _, err := drv.LoadFace(nil); err == nil {
		t.Error("LoadFace(nil) = nil, want error")
	}
}
