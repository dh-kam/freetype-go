package cache

import (
	"bytes"
	"fmt"
	"sync"
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

func TestCacheEviction(t *testing.T) {
	c := NewCache(2)

	c.Add("a", 1)
	c.Add("b", 2)
	if c.Len() != 2 {
		t.Errorf("expected length 2, got %d", c.Len())
	}

	c.Add("c", 3)
	if c.Len() != 2 {
		t.Errorf("expected length 2 after eviction, got %d", c.Len())
	}

	if _, ok := c.Get("a"); ok {
		t.Error("expected 'a' to be evicted")
	}

	if v, ok := c.Get("b"); !ok || v.(int) != 2 {
		t.Error("expected 'b' to be present with value 2")
	}

	if v, ok := c.Get("c"); !ok || v.(int) != 3 {
		t.Error("expected 'c' to be present with value 3")
	}

	// Move 'b' to front
	c.Get("b")
	c.Add("d", 4)

	if _, ok := c.Get("c"); ok {
		t.Error("expected 'c' to be evicted after 'b' was accessed")
	}
}

func TestCacheZeroCapacityDoesNotStore(t *testing.T) {
	c := NewCache(0)
	c.Add("a", 1)
	if c.Len() != 0 {
		t.Fatalf("Len() = %d, want 0", c.Len())
	}
	if _, ok := c.Get("a"); ok {
		t.Fatal("zero-capacity cache stored a value")
	}
}

type managerTestFace struct {
	setSizes []SizeRequest
	loads    int
	slot     api.GlyphSlot
}

func (f *managerTestFace) GetNumGlyphs() int { return 1 }

func (f *managerTestFace) SetPixelSizes(width, height int) error {
	f.setSizes = append(f.setSizes, SizeRequest{Width: width, Height: height})
	return nil
}

func (f *managerTestFace) LoadGlyph(glyphIndex int, loadFlags int) (api.GlyphSlot, error) {
	f.loads++
	return f.slot, nil
}

func (f *managerTestFace) GetGlyphSlot() api.GlyphSlot { return f.slot }
func (f *managerTestFace) GetUnitsPerEm() uint16       { return 1000 }

func (f *managerTestFace) GetGlyphIndex(char rune) (int, error) {
	return int(char), nil
}

func (f *managerTestFace) GetGlyphMetrics(glyphIndex int) (advance int32, lsb int32, err error) {
	return 640, 0, nil
}

func (f *managerTestFace) Shape(text string) ([]int, []api.Vector) {
	return nil, nil
}

type managerTestSlot struct {
	metrics api.GlyphMetrics
}

func (managerTestSlot) GetOutline() api.Outline { return nil }
func (managerTestSlot) SetOutline(api.Outline)  {}
func (managerTestSlot) GetBitmap() api.Bitmap   { return nil }
func (managerTestSlot) GetImage() *api.Image    { return nil }

func (s managerTestSlot) GetMetrics() (api.GlyphMetrics, bool) {
	return s.metrics, true
}

func TestManagerLookupFaceOrLoadCachesRequesterResult(t *testing.T) {
	m := NewManager(2, 2, 2)
	face := &managerTestFace{}
	loads := 0
	requester := func(id FaceID) (api.Face, error) {
		loads++
		return face, nil
	}

	first, err := m.LookupFaceOrLoad("font.ttf", requester)
	if err != nil {
		t.Fatalf("first LookupFaceOrLoad failed: %v", err)
	}
	second, err := m.LookupFaceOrLoad("font.ttf", requester)
	if err != nil {
		t.Fatalf("second LookupFaceOrLoad failed: %v", err)
	}
	if first != second || first != face {
		t.Fatal("cached face mismatch")
	}
	if loads != 1 {
		t.Fatalf("requester calls = %d, want 1", loads)
	}
}

func TestManagerLookupSizeOrCreateSelectsAndCachesSize(t *testing.T) {
	m := NewManager(2, 2, 2)
	face := &managerTestFace{}
	req := SizeRequest{FaceID: "font.ttf", Width: 12, Height: 18, HRes: 72, VRes: 72}

	first, err := m.LookupSizeOrCreate(req, face)
	if err != nil {
		t.Fatalf("first LookupSizeOrCreate failed: %v", err)
	}
	second, err := m.LookupSizeOrCreate(req, face)
	if err != nil {
		t.Fatalf("second LookupSizeOrCreate failed: %v", err)
	}
	if first == second {
		t.Fatal("expected LookupSizeOrCreate to return isolated copies, got identical pointer")
	}
	if first.Face != second.Face || first.Request != second.Request || first.Face != face || first.Request != req {
		t.Fatal("cached size did not retain face and request")
	}
	if len(face.setSizes) != 1 || face.setSizes[0].Width != 12 || face.setSizes[0].Height != 18 {
		t.Fatalf("SetPixelSizes calls = %+v, want one 12x18 call", face.setSizes)
	}
}

func TestManagerLookupGlyphOrLoadCachesSlotMetrics(t *testing.T) {
	m := NewManager(2, 2, 2)
	face := &managerTestFace{
		slot: managerTestSlot{metrics: api.GlyphMetrics{HoriAdvance: 768}},
	}
	req := GlyphRequest{SizeID: "font.ttf@12", GlyphIndex: 7, LoadFlags: api.LoadNoHinting}

	first, err := m.LookupGlyphOrLoad(req, face)
	if err != nil {
		t.Fatalf("first LookupGlyphOrLoad failed: %v", err)
	}
	second, err := m.LookupGlyphOrLoad(req, face)
	if err != nil {
		t.Fatalf("second LookupGlyphOrLoad failed: %v", err)
	}
	if first == second {
		t.Fatal("expected LookupGlyphOrLoad to return isolated clones, got identical pointer")
	}
	if first.Metrics != second.Metrics || first.Advance != second.Advance || first.HasMetrics != second.HasMetrics {
		t.Fatalf("cached glyph clone mismatch: first=%+v second=%+v", first, second)
	}
	if face.loads != 1 {
		t.Fatalf("LoadGlyph calls = %d, want 1", face.loads)
	}
	if !first.HasMetrics || first.Metrics.HoriAdvance != 768 || first.Advance.X != 768 {
		t.Fatalf("cached glyph metrics = %+v advance=%+v has=%v, want HoriAdvance 768", first.Metrics, first.Advance, first.HasMetrics)
	}
}

func TestGlyphCloneDeepCopiesMutableFieldsAndCacheClear(t *testing.T) {
	bmp := core.NewBitmap(2, 2)
	copy(bmp.Buffer, []byte{1, 2, 3, 4})
	orig := &Glyph{
		Outline: &core.Outline{
			Points:   []api.Vector{{X: 64, Y: 128}},
			Tags:     []byte{1},
			Contours: []int{0},
		},
		Bitmap:     bmp,
		Image:      &api.Image{Width: 1, Height: 1, Pixels: []byte{9, 8, 7, 6}},
		Advance:    api.Vector{X: 640},
		Metrics:    api.GlyphMetrics{HoriAdvance: 640},
		HasMetrics: true,
	}

	cloned := orig.Clone()
	cloned.Outline.GetPoints()[0].X = 999
	cloned.Bitmap.GetBuffer()[0] = 99
	cloned.Image.Pixels[0] = 99

	if orig.Outline.GetPoints()[0].X != 64 {
		t.Fatalf("orig outline mutated: %+v", orig.Outline.GetPoints())
	}
	if !bytes.Equal(orig.Bitmap.GetBuffer(), []byte{1, 2, 3, 4}) {
		t.Fatalf("orig bitmap mutated: %v", orig.Bitmap.GetBuffer())
	}
	if orig.Image.Pixels[0] != 9 {
		t.Fatalf("orig image mutated: %v", orig.Image.Pixels)
	}

	c := NewCache(4)
	c.Add("k1", 1)
	c.Add("k2", 2)
	c.Clear()
	if c.Len() != 0 {
		t.Fatalf("Len() after Clear = %d, want 0", c.Len())
	}
}

func TestCacheSetOnEvictTriggersWithoutDeadlock(t *testing.T) {
	c := NewCache(2)
	var evictedKeys []interface{}
	c.SetOnEvict(func(key, value interface{}) {
		// Re-entrant Len() call proves callback runs outside cache lock.
		_ = c.Len()
		evictedKeys = append(evictedKeys, key)
	})

	c.Add("a", 1)
	c.Add("b", 2)
	c.Add("c", 3) // evicts "a"
	c.Remove("b") // removes "b"
	c.Clear()     // clears "c"

	if len(evictedKeys) != 3 || evictedKeys[0] != "a" || evictedKeys[1] != "b" || evictedKeys[2] != "c" {
		t.Fatalf("evictedKeys = %v, want [a b c]", evictedKeys)
	}
}

type richTestSlot struct {
	outline *core.Outline
	bitmap  *core.Bitmap
	image   *api.Image
	metrics api.GlyphMetrics
}

func (s richTestSlot) GetOutline() api.Outline              { return s.outline }
func (s richTestSlot) SetOutline(api.Outline)               {}
func (s richTestSlot) GetBitmap() api.Bitmap                { return s.bitmap }
func (s richTestSlot) GetImage() *api.Image                 { return s.image }
func (s richTestSlot) GetMetrics() (api.GlyphMetrics, bool) { return s.metrics, true }

func TestManagerGlyphMutationIsolationAndConcurrency(t *testing.T) {
	bmp := core.NewBitmap(2, 2)
	copy(bmp.Buffer, []byte{10, 20, 30, 40})
	face := &managerTestFace{
		slot: richTestSlot{
			outline: &core.Outline{
				Points:   []api.Vector{{X: 64, Y: 128}, {X: 192, Y: 256}},
				Tags:     []byte{1, 1},
				Contours: []int{1},
			},
			bitmap:  bmp,
			image:   &api.Image{Width: 1, Height: 1, Pixels: []byte{1, 2, 3, 4}},
			metrics: api.GlyphMetrics{HoriAdvance: 640},
		},
	}

	m := NewManager(4, 4, 8)
	req := GlyphRequest{SizeID: "font@16", GlyphIndex: 1, LoadFlags: api.LoadDefault}

	g1, err := m.LookupGlyphOrLoad(req, face)
	if err != nil {
		t.Fatalf("LookupGlyphOrLoad failed: %v", err)
	}
	// Mutate every mutable field on returned glyph.
	g1.Outline.Scale(2<<16, 2<<16)
	g1.Bitmap.GetBuffer()[0] = 255
	g1.Image.Pixels[0] = 255

	g2, ok := m.LookupGlyph(req)
	if !ok {
		t.Fatal("LookupGlyph missed cached entry")
	}
	if g2.Outline.GetPoints()[0].X != 64 || g2.Outline.GetPoints()[0].Y != 128 {
		t.Fatalf("cached outline was corrupted by caller mutation: %+v", g2.Outline.GetPoints())
	}
	if !bytes.Equal(g2.Bitmap.GetBuffer(), []byte{10, 20, 30, 40}) {
		t.Fatalf("cached bitmap was corrupted by caller mutation: %v", g2.Bitmap.GetBuffer())
	}
	if g2.Image.Pixels[0] != 1 {
		t.Fatalf("cached image was corrupted by caller mutation: %v", g2.Image.Pixels)
	}

	// Concurrent lookup + in-place mutation by callers must be 100% race-free.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				got, err := m.LookupGlyphOrLoad(req, face)
				if err != nil {
					t.Errorf("concurrent LookupGlyphOrLoad failed: %v", err)
					return
				}
				if got.Outline.GetPoints()[0].X != 64 {
					t.Errorf("concurrent outline corrupted: %+v", got.Outline.GetPoints())
					return
				}
				if got.Bitmap.GetBuffer()[0] != 10 {
					t.Errorf("concurrent bitmap corrupted: %v", got.Bitmap.GetBuffer())
					return
				}
				got.Outline.Scale(3<<16, 3<<16)
				got.Bitmap.GetBuffer()[0] = 99
				got.Image.Pixels[0] = 99
			}
		}()
	}
	wg.Wait()
}

func TestManagerActiveSizesDoesNotLeakOnEviction(t *testing.T) {
	const faceCap = 4
	m := NewManager(faceCap, 16, 16)

	for i := 0; i < 50; i++ {
		id := fmt.Sprintf("face-%d.ttf", i)
		f, err := m.LookupFaceOrLoad(id, func(FaceID) (api.Face, error) {
			return &managerTestFace{}, nil
		})
		if err != nil {
			t.Fatalf("LookupFaceOrLoad(%s) failed: %v", id, err)
		}
		if _, err := m.LookupSizeOrCreate(SizeRequest{FaceID: id, Width: 16, Height: 16}, f); err != nil {
			t.Fatalf("LookupSizeOrCreate(%s) failed: %v", id, err)
		}
	}

	m.activeSizesMu.Lock()
	activeCount := len(m.activeSizes)
	m.activeSizesMu.Unlock()
	if activeCount > faceCap {
		t.Fatalf("activeSizes leaked after face eviction: len=%d, want <= %d", activeCount, faceCap)
	}

	// Also verify size-cache-only usage without faceCache does not leak activeSizes.
	const sizeCap = 3
	mSizeOnly := NewManager(2, sizeCap, 8)
	for i := 0; i < 30; i++ {
		f := &managerTestFace{}
		req := SizeRequest{FaceID: fmt.Sprintf("direct-%d", i), Width: 20, Height: 20}
		if _, err := mSizeOnly.LookupSizeOrCreate(req, f); err != nil {
			t.Fatalf("size-only LookupSizeOrCreate(%d) failed: %v", i, err)
		}
	}
	mSizeOnly.activeSizesMu.Lock()
	sizeOnlyActive := len(mSizeOnly.activeSizes)
	mSizeOnly.activeSizesMu.Unlock()
	if sizeOnlyActive > sizeCap {
		t.Fatalf("activeSizes leaked after size-only eviction: len=%d, want <= %d", sizeOnlyActive, sizeCap)
	}

	// Concurrent face eviction + size activation must be race-free and deadlock-free.
	mConc := NewManager(4, 8, 8)
	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 30; i++ {
				id := fmt.Sprintf("w%d-f%d", worker, i)
				f, err := mConc.LookupFaceOrLoad(id, func(FaceID) (api.Face, error) {
					return &managerTestFace{}, nil
				})
				if err != nil {
					t.Errorf("concurrent LookupFaceOrLoad failed: %v", err)
					return
				}
				if _, err := mConc.LookupSizeOrCreate(SizeRequest{FaceID: id, Width: 12 + (i % 4), Height: 12}, f); err != nil {
					t.Errorf("concurrent LookupSizeOrCreate failed: %v", err)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}
