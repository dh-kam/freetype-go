package sfnt

import (
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
	"github.com/dh-kam/freetype-go/raster"
)

type recordingGlyphRenderer struct {
	profile   api.RenderProfile
	hintCalls int
	renderReq []api.RenderRequest
	inner     api.GlyphRenderer
}

func (r *recordingGlyphRenderer) Profile() api.RenderProfile {
	return r.profile
}

func (r *recordingGlyphRenderer) HintOutline(outline api.Outline, req api.RenderRequest) error {
	r.hintCalls++
	return r.inner.HintOutline(outline, req)
}

func (r *recordingGlyphRenderer) RenderOutline(outline api.Outline, req api.RenderRequest) (api.Bitmap, error) {
	r.renderReq = append(r.renderReq, req)
	return r.inner.RenderOutline(outline, req)
}

func (r *recordingGlyphRenderer) SupportsSubpixelPositioning() bool {
	return r.inner.SupportsSubpixelPositioning()
}

func (r *recordingGlyphRenderer) QuantizeSubpixelOffset(pos26Dot6 int32) (int, int32) {
	return r.inner.QuantizeSubpixelOffset(pos26Dot6)
}

func TestFacePolymorphicGlyphRendererDispatch(t *testing.T) {
	fontBytes := buildMinimalTTFWithSquareGlyph(t, 1000, 100, -50, 700, 650, 800)
	sys := core.NewSystemWithServices(nil, raster.NewSmoothRasterizer(), nil)

	rec := &recordingGlyphRenderer{
		profile: api.RenderProfileCanvas2D,
		inner:   raster.NewCanvas2DRenderer(),
	}
	sys.SetGlyphRenderer(rec)

	apiFace, err := LoadFaceIndex(sys, core.NewMemoryStream(fontBytes), 0)
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face := apiFace.(*Face)
	if err := face.SetPixelSizes(34, 34); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}

	if face.GlyphRenderer() != rec {
		t.Fatalf("face.GlyphRenderer() did not inherit system renderer")
	}

	slot, err := face.LoadGlyphWithSubpixel(1, api.LoadDefault|api.LoadRender, 32, 0)
	if err != nil {
		t.Fatalf("LoadGlyphWithSubpixel failed: %v", err)
	}
	if slot == nil || slot.GetBitmap() == nil {
		t.Fatalf("expected rendered bitmap from polymorphic renderer")
	}
	if rec.hintCalls != 1 {
		t.Fatalf("expected HintOutline to be called once, got %d", rec.hintCalls)
	}
	if len(rec.renderReq) != 1 || rec.renderReq[0].SubpixelX26 != 32 {
		t.Fatalf("expected RenderOutline called with SubpixelX26=32, got %+v", rec.renderReq)
	}

	// Switch polymorphically on the same loaded face to FreeTypeRenderer without reloading font bytes.
	ftRenderer := raster.NewFreeTypeRenderer()
	face.SetGlyphRenderer(ftRenderer)
	if face.GlyphRenderer().Profile() != api.RenderProfileFreeType {
		t.Fatalf("expected FreeType profile after switch, got %q", face.GlyphRenderer().Profile())
	}
	slotFT, err := face.LoadGlyph(1, api.LoadDefault|api.LoadRender)
	if err != nil {
		t.Fatalf("LoadGlyph in FreeType mode failed: %v", err)
	}
	if slotFT == nil || slotFT.GetBitmap() == nil || slotFT.GetBitmap().GetWidth() == 0 {
		t.Fatalf("expected non-empty bitmap in FreeType mode")
	}
}

func TestFaceCanvas2DVsFreeTypeProfileSwitchingOnSquareGlyph(t *testing.T) {
	// Fractional pixel height at 34px (upm=1000): yMin=-37 (-1.26px), yMax=720 (24.48px)
	fontBytes := buildMinimalTTFWithSquareGlyph(t, 1000, 0, -37, 600, 720, 700)
	sys := core.NewSystemWithServices(nil, raster.NewSmoothRasterizer(), nil)

	apiFace, err := LoadFaceIndex(sys, core.NewMemoryStream(fontBytes), 0)
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face := apiFace.(*Face)
	if err := face.SetPixelSizes(34, 34); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}

	face.SetGlyphRenderer(raster.NewFreeTypeRenderer())
	slotFT, err := face.LoadGlyph(1, api.LoadDefault|api.LoadRender)
	if err != nil {
		t.Fatalf("FreeType LoadGlyph failed: %v", err)
	}

	face.SetGlyphRenderer(raster.NewCanvas2DRenderer())
	slotC2D, err := face.LoadGlyph(1, api.LoadDefault|api.LoadRender)
	if err != nil {
		t.Fatalf("Canvas2D LoadGlyph failed: %v", err)
	}

	// In Canvas2D mode, horizontal edges of the square glyph snap vertically to integer pixels,
	// while X coordinates remain identical to unhinted FreeType coordinates.
	ftPts := slotFT.GetOutline().GetPoints()
	c2dPts := slotC2D.GetOutline().GetPoints()
	if len(ftPts) != len(c2dPts) || len(c2dPts) == 0 {
		t.Fatalf("outline point count mismatch: FT=%d C2D=%d", len(ftPts), len(c2dPts))
	}
	for i := range c2dPts {
		if c2dPts[i].X != ftPts[i].X {
			t.Fatalf("point %d X changed under Canvas2D light hinting: FT=%d C2D=%d", i, ftPts[i].X, c2dPts[i].X)
		}
		if c2dPts[i].Y&63 != 0 {
			t.Fatalf("point %d Y not snapped under Canvas2D light hinting: got %d", i, c2dPts[i].Y)
		}
	}
}

func TestFaceCanvas2DSubpixelPositioningPreservesFractionalAdvance(t *testing.T) {
	// At upm=1000, size=34, advance=600 -> 20.40px = 1306 in 26.6 (fractional, not a multiple of 64).
	fontBytes := buildMinimalTTFWithSquareGlyph(t, 1000, 0, 0, 500, 700, 600)
	sys := core.NewSystemWithServices(nil, raster.NewSmoothRasterizer(), nil)

	apiFace, err := LoadFaceIndex(sys, core.NewMemoryStream(fontBytes), 0)
	if err != nil {
		t.Fatalf("LoadFaceIndex failed: %v", err)
	}
	face := apiFace.(*Face)
	if err := face.SetPixelSizes(34, 34); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}

	// Integer Canvas2D mode rounds advance to 20px (1280 in 26.6).
	c2dInt := raster.NewCanvas2DRenderer()
	c2dInt.SetSubpixelPositioning(false)
	face.SetGlyphRenderer(c2dInt)
	slotInt, err := face.LoadGlyph(1, api.LoadDefault|api.LoadRender)
	if err != nil {
		t.Fatalf("integer Canvas2D LoadGlyph failed: %v", err)
	}
	mInt, ok := api.GetGlyphSlotMetrics(slotInt)
	if !ok {
		t.Fatalf("missing integer slot metrics")
	}
	if mInt.HoriAdvance&63 != 0 {
		t.Fatalf("expected integer-rounded HoriAdvance when subpixel positioning disabled, got %d", mInt.HoriAdvance)
	}

	// Subpixel Canvas2D mode preserves exact unrounded fractional linear advance (20.40px != 20.00px).
	c2dSub := raster.NewCanvas2DRenderer()
	c2dSub.SetSubpixelPositioning(true)
	face.SetGlyphRenderer(c2dSub)
	slotSub, err := face.LoadGlyph(1, api.LoadDefault|api.LoadRender)
	if err != nil {
		t.Fatalf("subpixel Canvas2D LoadGlyph failed: %v", err)
	}
	mSub, ok := api.GetGlyphSlotMetrics(slotSub)
	if !ok {
		t.Fatalf("missing subpixel slot metrics")
	}
	if mSub.HoriAdvance&63 == 0 {
		t.Fatalf("expected fractional HoriAdvance when subpixel positioning enabled, got integer %d", mSub.HoriAdvance)
	}
	if mSub.HoriAdvance < 1304 || mSub.HoriAdvance > 1308 {
		t.Fatalf("expected ~1306 (20.40px in 26.6), got %d", mSub.HoriAdvance)
	}
}

func TestCanvas2DRendererRunsNativeBytecodeHintsOnHintedTTF(t *testing.T) {
	// Build a minimal TTF whose glyph 1 has native TrueType bytecode that shifts point 2 & 3 Y by +64 (+1px).
	// Fractional geometry at 34px/1000upm: yMin=-37, yMax=720, advance=600 (20.40px = ~1306 in 26.6).
	instr := []byte{
		0x00,       // SVTCA[y]
		0xB0, 0x02, // point 2
		0xB0, 0x40, // +64 (+1px)
		0x38,       // SHPIX
		0xB0, 0x03, // point 3
		0xB0, 0x40, // +64 (+1px)
		0x38, // SHPIX
	}
	fontBytes := buildMinimalTTFWithSquareGlyphInstructions(t, 1000, 0, -37, 600, 720, 600, instr)
	sys := core.NewSystemWithServices(nil, raster.NewSmoothRasterizer(), nil)

	apiFace, err := LoadFaceIndex(sys, core.NewMemoryStream(fontBytes), 0)
	if err != nil {
		t.Fatalf("LoadFaceIndex failed: %v", err)
	}
	face := apiFace.(*Face)
	if err := face.SetPixelSizes(34, 34); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}

	// Reference outline under FreeTypeRenderer (native v40 bytecode).
	face.SetGlyphRenderer(raster.NewFreeTypeRenderer())
	slotFT, err := face.LoadGlyph(1, api.LoadDefault|api.LoadRender)
	if err != nil {
		t.Fatalf("FreeType LoadGlyph failed: %v", err)
	}
	ftPts := slotFT.GetOutline().GetPoints()

	// Under Canvas2DRenderer (integer mode), native TrueType bytecode must run and produce
	// the exact same bytecode-hinted outline as FreeTypeRenderer (NOT LightHinter).
	c2dInt := raster.NewCanvas2DRenderer()
	c2dInt.SetSubpixelPositioning(false)
	face.SetGlyphRenderer(c2dInt)
	slotC2D, err := face.LoadGlyph(1, api.LoadDefault|api.LoadRender)
	if err != nil {
		t.Fatalf("Canvas2D LoadGlyph failed: %v", err)
	}
	c2dPts := slotC2D.GetOutline().GetPoints()
	if len(c2dPts) != len(ftPts) {
		t.Fatalf("point count mismatch: FT=%d C2D=%d", len(ftPts), len(c2dPts))
	}
	for i := range ftPts {
		if c2dPts[i] != ftPts[i] {
			t.Fatalf("point %d mismatch on bytecode-hinted TTF: FT=%+v C2D=%+v", i, ftPts[i], c2dPts[i])
		}
	}
	mInt, ok := api.GetGlyphSlotMetrics(slotC2D)
	if !ok || mInt.HoriAdvance&63 != 0 {
		t.Fatalf("expected grid-fitted HoriAdvance in integer Canvas2D mode, got %+v", mInt)
	}

	// With SubpixelPositioning enabled on a bytecode-hinted TTF, fractional HoriAdvance is preserved
	// while native vertical bytecode hinting still applies to the outline.
	c2dSub := raster.NewCanvas2DRenderer()
	c2dSub.SetSubpixelPositioning(true)
	face.SetGlyphRenderer(c2dSub)
	slotSub, err := face.LoadGlyph(1, api.LoadDefault|api.LoadRender)
	if err != nil {
		t.Fatalf("Canvas2D subpixel LoadGlyph failed: %v", err)
	}
	mSub, ok := api.GetGlyphSlotMetrics(slotSub)
	if !ok || mSub.HoriAdvance&63 == 0 {
		t.Fatalf("expected fractional HoriAdvance in subpixel Canvas2D mode on hinted TTF, got %+v", mSub)
	}

	// Explicit LoadTargetLight overrides native bytecode and falls back to LightHinter (snapping Y to integer pixels).
	slotLight, err := face.LoadGlyph(1, api.LoadTargetLight|api.LoadRender)
	if err != nil {
		t.Fatalf("Canvas2D LoadTargetLight failed: %v", err)
	}
	for i, pt := range slotLight.GetOutline().GetPoints() {
		if pt.Y&63 != 0 {
			t.Fatalf("point %d Y not snapped under explicit LoadTargetLight: got %d", i, pt.Y)
		}
	}
}

func buildMinimalTTFWithSquareGlyph(t *testing.T, upm uint16, xMin, yMin, xMax, yMax int16, advance uint16) []byte {
	t.Helper()
	return buildMinimalTTFWithSquareGlyphInstructions(t, upm, xMin, yMin, xMax, yMax, advance, nil)
}

func buildMinimalTTFWithSquareGlyphInstructions(t *testing.T, upm uint16, xMin, yMin, xMax, yMax int16, advance uint16, instructions []byte) []byte {
	t.Helper()
	// Build a minimal valid 2-glyph SFNT (gid 0 empty .notdef, gid 1 simple 4-point rectangle).
	// Simple glyph 1 encoding:
	//   numberOfContours=1, bbox, endPtsOfContours=[3], instrLen=len(instructions), instructions,
	//   flags=[0x01,0x01,0x01,0x01] (all on-curve, 16-bit deltas)
	glyph1 := make([]byte, 0, 48+len(instructions))
	appendU16 := func(b *[]byte, v uint16) { *b = append(*b, byte(v>>8), byte(v)) }
	appendI16 := func(b *[]byte, v int16) { appendU16(b, uint16(v)) }
	appendU32 := func(b *[]byte, v uint32) { *b = append(*b, byte(v>>24), byte(v>>16), byte(v>>8), byte(v)) }

	appendI16(&glyph1, 1) // numberOfContours
	appendI16(&glyph1, xMin)
	appendI16(&glyph1, yMin)
	appendI16(&glyph1, xMax)
	appendI16(&glyph1, yMax)
	appendU16(&glyph1, 3)                         // endPtsOfContours[0]
	appendU16(&glyph1, uint16(len(instructions))) // instructionLength
	glyph1 = append(glyph1, instructions...)
	// Flags: on-curve (0x01), 16-bit signed X and Y deltas (bits 1,2,4,5 all 0)
	glyph1 = append(glyph1, 0x01, 0x01, 0x01, 0x01)
	// X deltas: xMin -> xMax -> xMax -> xMin
	appendI16(&glyph1, xMin)
	appendI16(&glyph1, xMax-xMin)
	appendI16(&glyph1, 0)
	appendI16(&glyph1, xMin-xMax)
	// Y deltas: yMin -> yMin -> yMax -> yMax
	appendI16(&glyph1, yMin)
	appendI16(&glyph1, 0)
	appendI16(&glyph1, yMax-yMin)
	appendI16(&glyph1, 0)
	for len(glyph1)%4 != 0 {
		glyph1 = append(glyph1, 0)
	}

	head := make([]byte, 54)
	head[1] = 1 // major 1
	head[12], head[13], head[14], head[15] = 0x5F, 0x0F, 0x3C, 0xF5
	head[18], head[19] = byte(upm>>8), byte(upm)
	head[50], head[51] = 0, 1 // indexToLocFormat = 1 (long offsets)

	maxp := make([]byte, 32)
	maxp[1] = 1
	maxp[4], maxp[5] = 0, 2 // numGlyphs = 2

	hhea := make([]byte, 36)
	hhea[1] = 1
	asc := uint16(800)
	descI16 := int16(-200)
	desc := uint16(descI16)
	hhea[4], hhea[5] = byte(asc>>8), byte(asc)
	hhea[6], hhea[7] = byte(desc>>8), byte(desc)
	hhea[34], hhea[35] = 0, 2 // numberOfHMetrics = 2

	hmtx := make([]byte, 8)
	hmtx[0], hmtx[1] = byte(advance>>8), byte(advance)
	hmtx[4], hmtx[5] = byte(advance>>8), byte(advance)
	hmtx[6], hmtx[7] = byte(uint16(xMin)>>8), byte(uint16(xMin))

	loca := make([]byte, 0, 12)
	appendU32(&loca, 0)
	appendU32(&loca, 0)
	appendU32(&loca, uint32(len(glyph1)))

	// Minimal cmap format 4 mapping 'A' (65) -> gid 1
	cmap := make([]byte, 0, 64)
	appendU16(&cmap, 0)  // version
	appendU16(&cmap, 1)  // numTables
	appendU16(&cmap, 3)  // platformID
	appendU16(&cmap, 1)  // encodingID
	appendU32(&cmap, 12) // subtable offset
	sub := make([]byte, 0, 32)
	appendU16(&sub, 4)  // format 4
	appendU16(&sub, 32) // length
	appendU16(&sub, 0)  // language
	appendU16(&sub, 4)  // segCountX2 (2 segs)
	appendU16(&sub, 4)  // searchRange
	appendU16(&sub, 1)  // entrySelector
	appendU16(&sub, 0)  // rangeShift
	appendU16(&sub, 65) // endCode[0]
	appendU16(&sub, 0xFFFF)
	appendU16(&sub, 0) // reservedPad
	appendU16(&sub, 65)
	appendU16(&sub, 0xFFFF)
	appendI16(&sub, -64) // idDelta[0]: 65 + (-64) = 1
	appendI16(&sub, 1)
	appendU16(&sub, 0) // idRangeOffset[0]
	appendU16(&sub, 0)
	cmap = append(cmap, sub...)

	type tbl struct {
		tag  string
		data []byte
	}
	tables := []tbl{
		{"cmap", cmap},
		{"glyf", glyph1},
		{"head", head},
		{"hhea", hhea},
		{"hmtx", hmtx},
		{"loca", loca},
		{"maxp", maxp},
	}

	out := make([]byte, 0, 512)
	appendU32(&out, 0x00010000)
	appendU16(&out, uint16(len(tables)))
	appendU16(&out, 64)
	appendU16(&out, 2)
	appendU16(&out, 48)

	offset := uint32(12 + len(tables)*16)
	for _, tb := range tables {
		out = append(out, tb.tag...)
		appendU32(&out, 0) // checksum
		appendU32(&out, offset)
		appendU32(&out, uint32(len(tb.data)))
		padded := uint32((len(tb.data) + 3) &^ 3)
		offset += padded
	}
	for _, tb := range tables {
		out = append(out, tb.data...)
		for len(out)%4 != 0 {
			out = append(out, 0)
		}
	}
	return out
}
