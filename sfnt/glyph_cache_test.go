package sfnt

import (
	"bytes"
	"encoding/binary"
	"sync"
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
	"github.com/dh-kam/freetype-go/raster"
	ftvar "github.com/dh-kam/freetype-go/var"
)

type taggedImageDecoder struct {
	tag   byte
	calls int
}

func (d *taggedImageDecoder) Decode(data []byte) (*api.Image, error) {
	d.calls++
	pixels := make([]byte, len(data)+1)
	pixels[0] = d.tag
	copy(pixels[1:], data)
	return &api.Image{
		Width:  len(data),
		Height: 1,
		Pixels: pixels,
	}, nil
}

func TestGlyphCacheDeepCopyIsolation(t *testing.T) {
	sys := core.NewSystemWithServices(nil, raster.NewSmoothRasterizer(), nil)
	loaded, err := NewLoader(sys).LoadFace(core.NewMemoryStream(benchmarkSyntheticSFNT()))
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face := loaded.(*Face)
	if err := face.SetPixelSizes(20, 20); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}

	slot1, err := face.LoadGlyph(1, api.LoadNoHinting|api.LoadRender)
	if err != nil {
		t.Fatalf("first LoadGlyph failed: %v", err)
	}
	pts1 := slot1.GetOutline().GetPoints()
	tags1 := slot1.GetOutline().GetTags()
	contours1 := slot1.GetOutline().GetContours()
	bmp1 := slot1.GetBitmap()
	if len(pts1) == 0 || len(tags1) == 0 || len(contours1) == 0 || bmp1 == nil || len(bmp1.GetBuffer()) == 0 {
		t.Fatal("expected populated outline and rendered bitmap")
	}

	origPt0 := pts1[0]
	origTag0 := tags1[0]
	origContour0 := contours1[0]
	origBmp := append([]byte(nil), bmp1.GetBuffer()...)

	// Mutate every mutable slice exposed on slot1.
	pts1[0].X ^= 0x7fffffff
	pts1[0].Y ^= 0x7fffffff
	tags1[0] ^= 0xff
	contours1[0] = 999
	for i := range bmp1.GetBuffer() {
		bmp1.GetBuffer()[i] ^= 0xaa
	}

	slot2, err := face.LoadGlyph(1, api.LoadNoHinting|api.LoadRender)
	if err != nil {
		t.Fatalf("second LoadGlyph failed: %v", err)
	}
	stats := face.GlyphCache().Stats()
	if stats.Misses != 1 || stats.Hits != 1 {
		t.Fatalf("cache stats = %+v, want 1 miss and 1 hit", stats)
	}

	if got := slot2.GetOutline().GetPoints()[0]; got != origPt0 {
		t.Fatalf("cached outline point[0] corrupted: got %+v, want %+v", got, origPt0)
	}
	if got := slot2.GetOutline().GetTags()[0]; got != origTag0 {
		t.Fatalf("cached outline tag[0] corrupted: got %d, want %d", got, origTag0)
	}
	if got := slot2.GetOutline().GetContours()[0]; got != origContour0 {
		t.Fatalf("cached outline contour[0] corrupted: got %d, want %d", got, origContour0)
	}
	if !bytes.Equal(slot2.GetBitmap().GetBuffer(), origBmp) {
		t.Fatal("cached bitmap buffer was corrupted by caller mutation")
	}

	// Mutate slot2 as well and verify a third hit is still untouched.
	slot2.GetOutline().GetPoints()[0].X = -12345
	slot3, err := face.LoadGlyph(1, api.LoadNoHinting|api.LoadRender)
	if err != nil {
		t.Fatalf("third LoadGlyph failed: %v", err)
	}
	if got := slot3.GetOutline().GetPoints()[0]; got != origPt0 {
		t.Fatalf("third hit outline point[0] corrupted: got %+v, want %+v", got, origPt0)
	}
}

func TestGlyphCacheImageIsolationAndDecoderInvalidation(t *testing.T) {
	sbixData := sbixWithStrikes([]sbixStrikeFixture{
		{ppem: 24, payload: []byte("emoji-data")},
	})
	fontBytes := buildMinimalTTFWithSquareGlyph(t, 1000, 50, 0, 500, 600, 600)
	sys := core.NewSystemWithServices(nil, raster.NewSmoothRasterizer(), nil)
	decA := &taggedImageDecoder{tag: 'A'}
	decB := &taggedImageDecoder{tag: 'B'}
	sys.SetImageDecoder(decA)

	loaded, err := NewLoader(sys).LoadFace(core.NewMemoryStream(fontBytes))
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face := loaded.(*Face)
	sbix, err := parseSbix(&MockStream{data: sbixData})
	if err != nil {
		t.Fatalf("parseSbix failed: %v", err)
	}
	face.sbix = &sbix
	if err := face.SetPixelSizes(24, 24); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}

	// Prime outline-only entry (LoadNoBitmap).
	if _, err := face.LoadGlyph(1, api.LoadNoHinting|api.LoadNoBitmap); err != nil {
		t.Fatalf("outline LoadGlyph failed: %v", err)
	}
	if _, err := face.LoadGlyph(1, api.LoadNoHinting|api.LoadNoBitmap); err != nil {
		t.Fatalf("second outline LoadGlyph failed: %v", err)
	}

	// Load embedded bitmap glyph with decoder A and mutate returned image pixels.
	imgSlot1, err := face.LoadGlyph(0, api.LoadDefault)
	if err != nil {
		t.Fatalf("first image LoadGlyph failed: %v", err)
	}
	if imgSlot1.GetImage() == nil || imgSlot1.GetImage().Pixels[0] != 'A' {
		t.Fatalf("expected decoder A image, got %+v", imgSlot1.GetImage())
	}
	imgSlot1.GetImage().Pixels[0] = 'X'

	// Second load hits cache and returns uncorrupted copy from decoder A.
	imgSlot2, err := face.LoadGlyph(0, api.LoadDefault)
	if err != nil {
		t.Fatalf("second image LoadGlyph failed: %v", err)
	}
	if imgSlot2.GetImage() == nil || imgSlot2.GetImage().Pixels[0] != 'A' {
		t.Fatalf("cached image pixels corrupted: got %+v", imgSlot2.GetImage())
	}
	if decA.calls != 1 {
		t.Fatalf("decoder A calls = %d, want 1", decA.calls)
	}

	hitsBeforeSwap := face.GlyphCache().Stats().Hits
	sys.SetImageDecoder(decB)

	// Outline-only entry must still hit after SetImageDecoder changes.
	if _, err := face.LoadGlyph(1, api.LoadNoHinting|api.LoadNoBitmap); err != nil {
		t.Fatalf("outline LoadGlyph after decoder swap failed: %v", err)
	}
	if got := face.GlyphCache().Stats().Hits; got != hitsBeforeSwap+1 {
		t.Fatalf("expected outline-only entry to remain cached after SetImageDecoder, hits=%d want %d", got, hitsBeforeSwap+1)
	}

	// Embedded bitmap entry must miss and re-decode with decoder B.
	imgSlot3, err := face.LoadGlyph(0, api.LoadDefault)
	if err != nil {
		t.Fatalf("image LoadGlyph after decoder swap failed: %v", err)
	}
	if imgSlot3.GetImage() == nil || imgSlot3.GetImage().Pixels[0] != 'B' {
		t.Fatalf("expected decoder B image after SetImageDecoder, got %+v", imgSlot3.GetImage())
	}
	if decB.calls != 1 {
		t.Fatalf("decoder B calls = %d, want 1", decB.calls)
	}
}

func TestGlyphCacheInvalidationOnPixelSizeChange(t *testing.T) {
	face := benchmarkSyntheticFace(t).(*Face)
	if err := face.SetPixelSizes(16, 16); err != nil {
		t.Fatalf("SetPixelSizes(16) failed: %v", err)
	}
	gen16 := face.SizeGeneration()

	slot16, err := face.LoadGlyph(1, api.LoadNoHinting)
	if err != nil {
		t.Fatalf("LoadGlyph at 16px failed: %v", err)
	}
	pt16 := slot16.GetOutline().GetPoints()[0]

	if _, err := face.LoadGlyph(1, api.LoadNoHinting); err != nil {
		t.Fatalf("repeat LoadGlyph at 16px failed: %v", err)
	}
	if stats := face.GlyphCache().Stats(); stats.Hits != 1 || stats.Misses != 1 {
		t.Fatalf("unexpected stats at 16px: %+v", stats)
	}

	if err := face.SetPixelSizes(32, 32); err != nil {
		t.Fatalf("SetPixelSizes(32) failed: %v", err)
	}
	if face.SizeGeneration() <= gen16 {
		t.Fatalf("SizeGeneration did not increment on SetPixelSizes: before=%d after=%d", gen16, face.SizeGeneration())
	}

	slot32, err := face.LoadGlyph(1, api.LoadNoHinting)
	if err != nil {
		t.Fatalf("LoadGlyph at 32px failed: %v", err)
	}
	pt32 := slot32.GetOutline().GetPoints()[0]
	if pt32 == pt16 {
		t.Fatalf("expected different scaled point after SetPixelSizes(32), still got %+v", pt32)
	}
	if stats := face.GlyphCache().Stats(); stats.Misses != 2 {
		t.Fatalf("expected cache miss after SetPixelSizes, stats=%+v", stats)
	}
}

func TestGlyphCacheInvalidationOnVariationChange(t *testing.T) {
	head := make([]byte, 54)
	binary.BigEndian.PutUint16(head[18:20], 1000)

	maxp := make([]byte, 6)
	binary.BigEndian.PutUint32(maxp[0:4], 0x00005000)
	binary.BigEndian.PutUint16(maxp[4:6], 2)

	loaded, err := NewLoader(core.NewSystem()).LoadFace(&mockStream{data: buildSFNTTestData(t, []sfntTestTable{
		{tag: "head", data: head},
		{tag: "maxp", data: maxp},
		{tag: "fvar", data: buildFvarOneAxisTable()},
		{tag: "CFF2", data: buildCFF2VariationTestTable()},
	})})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face := loaded.(*Face)

	slot0, err := face.LoadGlyph(1, api.LoadNoScale)
	if err != nil {
		t.Fatalf("default LoadGlyph failed: %v", err)
	}
	assertSlotPoint(t, slot0, 0, 10<<6, 20<<6)
	if _, err := face.LoadGlyph(1, api.LoadNoScale); err != nil {
		t.Fatalf("repeat default LoadGlyph failed: %v", err)
	}
	if stats := face.GlyphCache().Stats(); stats.Hits != 1 {
		t.Fatalf("expected 1 hit before variation change, stats=%+v", stats)
	}

	genBefore := face.SizeGeneration()
	if err := face.SetVariationNormalizedCoordinates([]float32{1}); err != nil {
		t.Fatalf("SetVariationNormalizedCoordinates failed: %v", err)
	}
	if face.SizeGeneration() <= genBefore {
		t.Fatal("SizeGeneration did not increment on SetVariationNormalizedCoordinates")
	}
	slot1, err := face.LoadGlyph(1, api.LoadNoScale)
	if err != nil {
		t.Fatalf("varied LoadGlyph failed: %v", err)
	}
	assertSlotPoint(t, slot1, 0, 15<<6, 17<<6)

	genMid := face.SizeGeneration()
	if err := face.SetVariationDesignCoordinates([]ftvar.Fixed{ftvar.FloatToFixed(0)}); err != nil {
		t.Fatalf("SetVariationDesignCoordinates failed: %v", err)
	}
	if face.SizeGeneration() <= genMid {
		t.Fatal("SizeGeneration did not increment on SetVariationDesignCoordinates")
	}
	slot2, err := face.LoadGlyph(1, api.LoadNoScale)
	if err != nil {
		t.Fatalf("reset LoadGlyph failed: %v", err)
	}
	assertSlotPoint(t, slot2, 0, 10<<6, 20<<6)
}

func TestGlyphCacheKeyDimensionsFlagsProfileSubpixel(t *testing.T) {
	fontBytes := buildMinimalTTFWithSquareGlyph(t, 1000, 0, -37, 600, 720, 600)
	sys := core.NewSystemWithServices(nil, raster.NewSmoothRasterizer(), nil)

	loaded, err := LoadFaceIndex(sys, core.NewMemoryStream(fontBytes), 0)
	if err != nil {
		t.Fatalf("LoadFaceIndex failed: %v", err)
	}
	face := loaded.(*Face)
	if err := face.SetPixelSizes(34, 34); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}

	// Different load flags must remain distinct.
	noRender, err := face.LoadGlyph(1, api.LoadNoHinting)
	if err != nil {
		t.Fatalf("LoadNoHinting failed: %v", err)
	}
	if noRender.GetBitmap() != nil {
		t.Fatal("expected nil bitmap without LoadRender")
	}
	rendered, err := face.LoadGlyph(1, api.LoadNoHinting|api.LoadRender)
	if err != nil {
		t.Fatalf("LoadNoHinting|LoadRender failed: %v", err)
	}
	if rendered.GetBitmap() == nil {
		t.Fatal("expected bitmap with LoadRender")
	}

	// Switching render profile invalidates/separates entries.
	c2d := raster.NewCanvas2DRenderer()
	c2d.SetSubpixelPositioning(false)
	face.SetGlyphRenderer(c2d)

	slotInt, err := face.LoadGlyph(1, api.LoadDefault|api.LoadRender)
	if err != nil {
		t.Fatalf("Canvas2D integer LoadGlyph failed: %v", err)
	}
	mInt, _ := api.GetGlyphSlotMetrics(slotInt)
	if mInt.HoriAdvance&63 != 0 {
		t.Fatalf("expected integer advance when subpixel disabled, got %d", mInt.HoriAdvance)
	}

	// Toggling subpixel positioning in-place on the same renderer must not hit stale entry.
	c2d.SetSubpixelPositioning(true)
	slotSub, err := face.LoadGlyph(1, api.LoadDefault|api.LoadRender)
	if err != nil {
		t.Fatalf("Canvas2D subpixel LoadGlyph failed: %v", err)
	}
	mSub, _ := api.GetGlyphSlotMetrics(slotSub)
	if mSub.HoriAdvance&63 == 0 {
		t.Fatalf("expected fractional advance after toggling subpixel positioning, got %d", mSub.HoriAdvance)
	}

	// Distinct subpixelX26 phases must produce distinct cached entries.
	slotPhase0, err := face.LoadGlyphWithSubpixel(1, api.LoadDefault|api.LoadRender, 0, 0)
	if err != nil {
		t.Fatalf("subpixel phase 0 failed: %v", err)
	}
	slotPhaseHalf, err := face.LoadGlyphWithSubpixel(1, api.LoadDefault|api.LoadRender, 32, 0)
	if err != nil {
		t.Fatalf("subpixel phase 32 failed: %v", err)
	}
	if bytes.Equal(slotPhase0.GetBitmap().GetBuffer(), slotPhaseHalf.GetBitmap().GetBuffer()) {
		t.Fatal("expected different bitmaps for subpixelX=0 vs subpixelX=32")
	}
}

func TestGlyphCacheSharedAcrossFacesEvictionAndControls(t *testing.T) {
	shared := NewGlyphCache(2)
	sys := core.NewSystem()

	fontA := buildMinimalTTFWithSquareGlyph(t, 1000, 0, 0, 200, 200, 300)
	fontB := buildMinimalTTFWithSquareGlyph(t, 1000, 0, 0, 700, 700, 800)

	loadedA, err := LoadFaceIndex(sys, core.NewMemoryStream(fontA), 0)
	if err != nil {
		t.Fatalf("LoadFaceIndex A failed: %v", err)
	}
	loadedB, err := LoadFaceIndex(sys, core.NewMemoryStream(fontB), 0)
	if err != nil {
		t.Fatalf("LoadFaceIndex B failed: %v", err)
	}
	faceA := loadedA.(*Face)
	faceB := loadedB.(*Face)
	faceA.SetGlyphCache(shared)
	faceB.SetGlyphCache(shared)
	_ = faceA.SetPixelSizes(20, 20)
	_ = faceB.SetPixelSizes(20, 20)

	slotA, err := faceA.LoadGlyph(1, api.LoadNoHinting)
	if err != nil {
		t.Fatalf("faceA LoadGlyph failed: %v", err)
	}
	slotB, err := faceB.LoadGlyph(1, api.LoadNoHinting)
	if err != nil {
		t.Fatalf("faceB LoadGlyph failed: %v", err)
	}
	mA, _ := api.GetGlyphSlotMetrics(slotA)
	mB, _ := api.GetGlyphSlotMetrics(slotB)
	if mA.Width == mB.Width {
		t.Fatalf("shared cache collided between faceA and faceB: both width=%d", mA.Width)
	}

	// Third entry evicts LRU entry, keeping cache bounded at capacity 2.
	if _, err := faceA.LoadGlyph(0, api.LoadNoHinting); err != nil {
		t.Fatalf("faceA LoadGlyph(0) failed: %v", err)
	}
	if shared.Len() != 2 {
		t.Fatalf("shared cache len = %d, want 2", shared.Len())
	}

	faceA.ClearGlyphCache()
	if shared.Len() != 0 {
		t.Fatalf("shared cache len after ClearGlyphCache = %d, want 0", shared.Len())
	}

	faceA.DisableGlyphCache()
	if faceA.GlyphCache() != nil {
		t.Fatal("expected nil cache after DisableGlyphCache")
	}
	if _, err := faceA.LoadGlyph(1, api.LoadNoHinting); err != nil {
		t.Fatalf("LoadGlyph with cache disabled failed: %v", err)
	}

	faceA.EnableGlyphCache(4)
	if faceA.GlyphCache() == nil || faceA.GlyphCache().Capacity() != 4 {
		t.Fatalf("unexpected cache after EnableGlyphCache(4): %+v", faceA.GlyphCache())
	}
}

func TestGlyphCacheConcurrentRaceSafety(t *testing.T) {
	shared := NewGlyphCache(16)
	sys := core.NewSystemWithServices(nil, raster.NewSmoothRasterizer(), nil)
	data := benchmarkSyntheticSFNT()

	loaded1, err := LoadFaceIndex(sys, core.NewMemoryStream(data), 0)
	if err != nil {
		t.Fatalf("LoadFaceIndex 1 failed: %v", err)
	}
	loaded2, err := LoadFaceIndex(sys, core.NewMemoryStream(data), 0)
	if err != nil {
		t.Fatalf("LoadFaceIndex 2 failed: %v", err)
	}
	face1 := loaded1.(*Face)
	face2 := loaded2.(*Face)
	face1.SetGlyphCache(shared)
	face2.SetGlyphCache(shared)
	_ = face1.SetPixelSizes(18, 18)
	_ = face2.SetPixelSizes(24, 24)

	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		target := face1
		if g%2 == 1 {
			target = face2
		}
		go func(id int, f *Face) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				gid := 1 + (i % 2)
				flags := api.LoadNoHinting
				if i%3 == 0 {
					flags |= api.LoadRender
				}
				slot, err := f.LoadGlyphWithSubpixel(gid, flags, int32((i%4)*16), 0)
				if err != nil {
					errs <- err
					return
				}
				if out := slot.GetOutline(); out != nil && len(out.GetPoints()) > 0 {
					out.GetPoints()[0].X += int32(id + 1)
				}
				if bmp := slot.GetBitmap(); bmp != nil && len(bmp.GetBuffer()) > 0 {
					bmp.GetBuffer()[0] ^= 0x55
				}
				if i%15 == 0 {
					_ = f.SetPixelSizes(16+(i%3)*4, 16+(i%3)*4)
				}
				if i%20 == 0 {
					sys.SetImageDecoder(&taggedImageDecoder{tag: byte('A' + id)})
				}
			}
		}(g, target)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent LoadGlyph error: %v", err)
	}
}
