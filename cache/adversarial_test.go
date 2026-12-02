package cache

import (
	"sync"
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

type sizeAwareTestSlot struct {
	outline api.Outline
	metrics api.GlyphMetrics
}

func (s *sizeAwareTestSlot) GetOutline() api.Outline              { return s.outline }
func (s *sizeAwareTestSlot) SetOutline(o api.Outline)             { s.outline = o }
func (s *sizeAwareTestSlot) GetBitmap() api.Bitmap                { return nil }
func (s *sizeAwareTestSlot) GetImage() *api.Image                 { return nil }
func (s *sizeAwareTestSlot) GetMetrics() (api.GlyphMetrics, bool) { return s.metrics, true }

type sizeAwareTestFace struct {
	width  int
	height int
	slot   *sizeAwareTestSlot
}

func (f *sizeAwareTestFace) GetNumGlyphs() int { return 4 }
func (f *sizeAwareTestFace) SetPixelSizes(width, height int) error {
	f.width = width
	f.height = height
	return nil
}
func (f *sizeAwareTestFace) LoadGlyph(glyphIndex int, loadFlags int) (api.GlyphSlot, error) {
	f.slot.outline = &core.Outline{
		Points:   []api.Vector{{X: int32(f.width * 64), Y: int32(f.height * 64)}},
		Tags:     []byte{1},
		Contours: []int{0},
	}
	f.slot.metrics = api.GlyphMetrics{
		Width:       int32(f.width * 64),
		Height:      int32(f.height * 64),
		HoriAdvance: int32(f.width * 64),
		VertAdvance: int32(f.height * 64),
	}
	return f.slot, nil
}
func (f *sizeAwareTestFace) GetGlyphSlot() api.GlyphSlot          { return f.slot }
func (f *sizeAwareTestFace) GetUnitsPerEm() uint16                { return 1000 }
func (f *sizeAwareTestFace) GetGlyphIndex(char rune) (int, error) { return int(char) % 4, nil }
func (f *sizeAwareTestFace) GetGlyphMetrics(glyphIndex int) (int32, int32, error) {
	return int32(f.width * 64), 0, nil
}
func (f *sizeAwareTestFace) Shape(text string) ([]int, []api.Vector) { return nil, nil }

func TestManager_SharedFaceMultipleSizesAndDeepCopy(t *testing.T) {
	sharedFace := &sizeAwareTestFace{slot: &sizeAwareTestSlot{}}
	mgr := NewManager(2, 4, 16)

	size12, err := mgr.LookupSizeOrCreate(SizeRequest{FaceID: "shared", Width: 12, Height: 12}, sharedFace)
	if err != nil {
		t.Fatalf("LookupSizeOrCreate(12) failed: %v", err)
	}
	size24, err := mgr.LookupSizeOrCreate(SizeRequest{FaceID: "shared", Width: 24, Height: 24}, sharedFace)
	if err != nil {
		t.Fatalf("LookupSizeOrCreate(24) failed: %v", err)
	}

	// Lookup size 12, then size 24, then another glyph at size 12.
	g12a, err := mgr.LookupGlyphForSize(size12, 1, api.LoadDefault)
	if err != nil {
		t.Fatalf("LookupGlyphForSize(12, g1) failed: %v", err)
	}
	g24, err := mgr.LookupGlyphForSize(size24, 1, api.LoadDefault)
	if err != nil {
		t.Fatalf("LookupGlyphForSize(24, g1) failed: %v", err)
	}
	g12b, err := mgr.LookupGlyphForSize(size12, 2, api.LoadDefault)
	if err != nil {
		t.Fatalf("LookupGlyphForSize(12, g2) failed: %v", err)
	}

	if g12a.Metrics.Width != 12*64 || g12b.Metrics.Width != 12*64 {
		t.Fatalf("size 12 glyph widths = %d, %d; want %d", g12a.Metrics.Width, g12b.Metrics.Width, 12*64)
	}
	if g24.Metrics.Width != 24*64 {
		t.Fatalf("size 24 glyph width = %d; want %d", g24.Metrics.Width, 24*64)
	}
	// Verify g12a outline was deep-copied and not overwritten by later LoadGlyph calls on sharedFace.slot.
	if pts := g12a.Outline.GetPoints(); len(pts) != 1 || pts[0].X != 12*64 {
		t.Fatalf("cached g12a outline points mutated to %+v, want X=%d", pts, 12*64)
	}
}

func TestCache_NonComparableKeyDoesNotPanic(t *testing.T) {
	c := NewCache(4)
	nonComparableKey := []string{"unhashable"}
	c.Add(nonComparableKey, 42)
	if _, ok := c.Get(nonComparableKey); ok {
		t.Fatal("expected non-comparable key to be safely ignored")
	}
}

func TestManager_ConcurrentLookupGlyphForSizeSafe(t *testing.T) {
	sharedFace := &sizeAwareTestFace{slot: &sizeAwareTestSlot{}}
	mgr := NewManager(2, 4, 32)
	size12, err := mgr.LookupSizeOrCreate(SizeRequest{FaceID: "shared", Width: 12, Height: 12}, sharedFace)
	if err != nil {
		t.Fatalf("LookupSizeOrCreate(12) failed: %v", err)
	}
	size24, err := mgr.LookupSizeOrCreate(SizeRequest{FaceID: "shared", Width: 24, Height: 24}, sharedFace)
	if err != nil {
		t.Fatalf("LookupSizeOrCreate(24) failed: %v", err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		sz := size12
		w := 12
		if g%2 == 1 {
			sz = size24
			w = 24
		}
		go func(target *Size, expectedW int) {
			defer wg.Done()
			for i := 0; i < 30; i++ {
				glyph, err := mgr.LookupGlyphForSize(target, i%4, api.LoadDefault)
				if err != nil {
					errs <- err
					return
				}
				if glyph.Metrics.Width != int32(expectedW*64) {
					t.Errorf("concurrent glyph width = %d, want %d", glyph.Metrics.Width, expectedW*64)
					return
				}
			}
		}(sz, w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent cache lookup error: %v", err)
	}
}
