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

func TestCache_NestedNonComparableKeyDoesNotPanic(t *testing.T) {
	c := NewCache(4)
	nestedKeys := []interface{}{
		SizeRequest{FaceID: []int{1, 2}, Width: 12, Height: 12},
		GlyphRequest{SizeID: map[string]int{"a": 1}, GlyphIndex: 3},
		struct{ Inner interface{} }{Inner: func() {}},
	}
	for _, key := range nestedKeys {
		c.Add(key, "value")
		if _, ok := c.Get(key); ok {
			t.Fatalf("expected nested non-comparable key %T to be ignored", key)
		}
		c.Remove(key)
	}
	if c.Len() != 0 {
		t.Fatalf("Len() = %d, want 0", c.Len())
	}

	m := NewManager(4, 4, 4)
	face := &sizeAwareTestFace{slot: &sizeAwareTestSlot{}}
	req := SizeRequest{FaceID: []byte("unhashable"), Width: 16, Height: 16}
	if _, err := m.LookupSizeOrCreate(req, face); err != nil {
		t.Fatalf("LookupSizeOrCreate with nested uncomparable FaceID failed: %v", err)
	}
	if _, ok := m.LookupSize(req); ok {
		t.Fatal("expected nested uncomparable SizeRequest not to be cached")
	}
}

func TestCache_NilReceiverAndOverwriteEvictionAndPanicSafety(t *testing.T) {
	var nilCache *Cache
	nilCache.SetOnEvict(func(k, v interface{}) {})
	nilCache.Add("k", 1)
	if _, ok := nilCache.Get("k"); ok {
		t.Fatal("nil cache Get returned true")
	}
	nilCache.Remove("k")
	if nilCache.Len() != 0 {
		t.Fatal("nil cache Len != 0")
	}
	nilCache.Clear()

	// Overwrite with different value invokes onEvict; identical value does not.
	c := NewCache(2)
	var evicted []interface{}
	c.SetOnEvict(func(key, value interface{}) {
		evicted = append(evicted, value)
	})
	c.Add("a", 1)
	c.Add("a", 1) // same value -> no evict
	if len(evicted) != 0 {
		t.Fatalf("same-value overwrite evicted %v, want none", evicted)
	}
	c.Add("a", 2) // different value -> evicts 1
	if len(evicted) != 1 || evicted[0] != 1 {
		t.Fatalf("overwrite evicted = %v, want [1]", evicted)
	}

	// Panic inside onEvict must not deadlock the cache mutex.
	c.SetOnEvict(func(key, value interface{}) {
		panic("boom in callback")
	})
	func() {
		defer func() { _ = recover() }()
		c.Remove("a")
	}()
	c.SetOnEvict(nil)
	c.Add("b", 3)
	if v, ok := c.Get("b"); !ok || v != 3 {
		t.Fatalf("cache unusable after callback panic: got (%v, %v)", v, ok)
	}
}

func TestManager_NilSafetyAndTypeSafetyAndSizeIsolation(t *testing.T) {
	m := NewManager(2, 2, 2)
	m.AddFace("nil", nil)
	if _, ok := m.LookupFace("nil"); ok {
		t.Fatal("AddFace stored nil face")
	}
	if _, err := m.LookupFaceOrLoad("nil-req", func(FaceID) (api.Face, error) {
		return nil, nil
	}); err != ErrNilFace {
		t.Fatalf("LookupFaceOrLoad(nil, nil) err = %v, want ErrNilFace", err)
	}

	req := SizeRequest{FaceID: "f", Width: 12, Height: 12}
	m.AddSize(req, nil)
	m.AddSize(req, &Size{Request: req, Face: nil})
	if _, ok := m.LookupSize(req); ok {
		t.Fatal("AddSize stored nil or nil-face size")
	}

	// Inject unexpected types directly into underlying caches to verify comma-ok safety.
	m.faceCache.Add("bad-face", "not-a-face")
	if _, ok := m.LookupFace("bad-face"); ok {
		t.Fatal("LookupFace accepted non-Face value")
	}
	m.sizeCache.Add(req, "not-a-size")
	if _, ok := m.LookupSize(req); ok {
		t.Fatal("LookupSize accepted non-Size value")
	}
	gReq := GlyphRequest{SizeID: "s", GlyphIndex: 1}
	m.glyphCache.Add(gReq, "not-a-glyph")
	if _, ok := m.LookupGlyph(gReq); ok {
		t.Fatal("LookupGlyph accepted non-Glyph value")
	}

	// Size isolation & Activate() tracking.
	face := &sizeAwareTestFace{slot: &sizeAwareTestSlot{}}
	req12 := SizeRequest{FaceID: "iso", Width: 12, Height: 12}
	req24 := SizeRequest{FaceID: "iso", Width: 24, Height: 24}
	sz12, err := m.LookupSizeOrCreate(req12, face)
	if err != nil {
		t.Fatalf("LookupSizeOrCreate(12) failed: %v", err)
	}
	sz12.Request.Width = 999 // caller mutation must not corrupt cached Size
	sz12Again, ok := m.LookupSize(req12)
	if !ok || sz12Again.Request.Width != 12 {
		t.Fatalf("cached Size was mutated by caller: %+v", sz12Again)
	}

	sz24, err := m.LookupSizeOrCreate(req24, face)
	if err != nil {
		t.Fatalf("LookupSizeOrCreate(24) failed: %v", err)
	}
	if err := sz12Again.Activate(); err != nil {
		t.Fatalf("sz12.Activate() failed: %v", err)
	}
	if face.width != 12 {
		t.Fatalf("face.width after Activate = %d, want 12", face.width)
	}
	// Re-selecting req24 must detect Activate(12) and re-apply 24.
	if _, err := m.LookupSizeOrCreate(sz24.Request, face); err != nil {
		t.Fatalf("LookupSizeOrCreate(24) after Activate(12) failed: %v", err)
	}
	if face.width != 24 {
		t.Fatalf("face.width after re-selecting 24 = %d, want 24", face.width)
	}
}

func TestManager_ActiveSizesBoundedWithoutFaceOrSizeCache(t *testing.T) {
	m := NewManager(2, 3, 16)
	for i := 0; i < 40; i++ {
		f := &sizeAwareTestFace{slot: &sizeAwareTestSlot{}}
		req := GlyphRequest{
			SizeID:     SizeRequest{FaceID: i, Width: 14, Height: 14},
			GlyphIndex: 1,
		}
		if _, err := m.LookupGlyphOrLoad(req, f); err != nil {
			t.Fatalf("LookupGlyphOrLoad(%d) failed: %v", i, err)
		}
	}
	m.activeSizesMu.Lock()
	got := len(m.activeSizes)
	m.activeSizesMu.Unlock()
	if got > 3 {
		t.Fatalf("activeSizes len = %d, want <= 3", got)
	}
}

type customOutline struct {
	points   []api.Vector
	tags     []byte
	contours []int
}

func (o *customOutline) GetPoints() []api.Vector      { return o.points }
func (o *customOutline) GetTags() []byte              { return o.tags }
func (o *customOutline) GetContours() []int           { return o.contours }
func (o *customOutline) Scale(xScale, yScale int32)   {}
func (o *customOutline) Translate(x, y int32)         {}
func (o *customOutline) Transform(matrix *api.Matrix) {}

type customBitmap struct {
	rows, width, pitch int
	buf                []byte
	mode               uint8
	left, top          int
}

func (b *customBitmap) GetRows() int         { return b.rows }
func (b *customBitmap) GetWidth() int        { return b.width }
func (b *customBitmap) GetPitch() int        { return b.pitch }
func (b *customBitmap) GetBuffer() []byte    { return b.buf }
func (b *customBitmap) GetPixelMode() uint8  { return b.mode }
func (b *customBitmap) SetPixelMode(m uint8) { b.mode = m }
func (b *customBitmap) GetLeft() int         { return b.left }
func (b *customBitmap) GetTop() int          { return b.top }
func (b *customBitmap) HasPlacement() bool   { return true }

func TestGlyphCloneDeepCopiesNonCoreOutlineAndBitmap(t *testing.T) {
	origOutline := &customOutline{
		points:   []api.Vector{{X: 10, Y: 20}},
		tags:     []byte{1},
		contours: []int{0},
	}
	origBitmap := &customBitmap{
		rows: 1, width: 2, pitch: 2,
		buf:  []byte{42, 84},
		mode: api.MODE_GRAY,
		left: -3, top: 7,
	}
	g := &Glyph{Outline: origOutline, Bitmap: origBitmap}
	cloned := g.Clone()

	co, ok := cloned.Outline.(*core.Outline)
	if !ok {
		t.Fatalf("cloned Outline type = %T, want *core.Outline", cloned.Outline)
	}
	cb, ok := cloned.Bitmap.(*core.Bitmap)
	if !ok {
		t.Fatalf("cloned Bitmap type = %T, want *core.Bitmap", cloned.Bitmap)
	}
	co.Points[0].X = 999
	cb.Buffer[0] = 0
	if origOutline.points[0].X != 10 {
		t.Fatal("mutating cloned custom outline mutated original")
	}
	if origBitmap.buf[0] != 42 {
		t.Fatal("mutating cloned custom bitmap mutated original")
	}
	if left, top, placed := api.GetBitmapPlacement(cb); !placed || left != -3 || top != 7 {
		t.Fatalf("cloned bitmap placement = (%d,%d) placed=%v, want (-3,7) true", left, top, placed)
	}
}

func TestManager_GlyphCacheByteBudgetEvictionAndOversizedSkip(t *testing.T) {
	m := NewManager(4, 4, 100)
	// Budget: 10 KiB total, 4 KiB max single entry.
	m.SetMaxGlyphBytes(10*1024, 4*1024)

	makeGlyph := func(bufBytes int) *Glyph {
		return &Glyph{
			Bitmap: &core.Bitmap{
				Rows:      1,
				Width:     bufBytes,
				Pitch:     bufBytes,
				Buffer:    make([]byte, bufBytes),
				PixelMode: api.MODE_GRAY,
			},
		}
	}

	// Single entry larger than maxEntryBytes (4 KiB) is skipped cleanly.
	bigReq := GlyphRequest{SizeID: "s", GlyphIndex: 999}
	m.AddGlyph(bigReq, makeGlyph(5*1024))
	if _, ok := m.LookupGlyph(bigReq); ok {
		t.Fatal("oversized glyph entry was stored despite exceeding maxEntryBytes")
	}
	if m.GlyphCacheBytes() != 0 {
		t.Fatalf("GlyphCacheBytes() = %d, want 0", m.GlyphCacheBytes())
	}

	// Adding five 3 KiB entries (15 KiB total) must evict LRU entries so retained bytes <= 10 KiB.
	for i := 0; i < 5; i++ {
		m.AddGlyph(GlyphRequest{SizeID: "s", GlyphIndex: i}, makeGlyph(3*1024))
	}
	if got := m.GlyphCacheBytes(); got > 10*1024 {
		t.Fatalf("GlyphCacheBytes() = %d, want <= %d", got, 10*1024)
	}
	if _, ok := m.LookupGlyph(GlyphRequest{SizeID: "s", GlyphIndex: 0}); ok {
		t.Fatal("oldest glyph 0 should have been evicted by byte budget")
	}
	if _, ok := m.LookupGlyph(GlyphRequest{SizeID: "s", GlyphIndex: 4}); !ok {
		t.Fatal("most recent glyph 4 should remain cached")
	}

	// Shrinking budget evicts existing entries immediately.
	m.SetMaxGlyphBytes(4*1024, 4*1024)
	if got := m.GlyphCacheBytes(); got > 4*1024 {
		t.Fatalf("GlyphCacheBytes() after shrink = %d, want <= %d", got, 4*1024)
	}
}

func TestCache_TypedNilOutlineAndBitmapDoNotPanic(t *testing.T) {
	var typedNilCoreOutline *core.Outline
	var typedNilCoreBitmap *core.Bitmap
	var typedNilCustomOutline *customOutline
	var typedNilCustomBitmap *customBitmap

	cases := []*Glyph{
		{Outline: typedNilCoreOutline, Bitmap: typedNilCoreBitmap},
		{Outline: typedNilCustomOutline, Bitmap: typedNilCustomBitmap},
	}

	m := NewManager(4, 4, 8)
	for i, g := range cases {
		if got := estimateGlyphBytes(g); got != 128 {
			t.Fatalf("case %d: estimateGlyphBytes(typed-nil) = %d, want 128", i, got)
		}
		cloned := g.Clone()
		if cloned == nil || cloned.Outline != nil || cloned.Bitmap != nil {
			t.Fatalf("case %d: Clone(typed-nil) = %+v, want nil Outline/Bitmap", i, cloned)
		}
		req := GlyphRequest{SizeID: "typed-nil", GlyphIndex: i}
		m.AddGlyph(req, g)
		if _, ok := m.LookupGlyph(req); !ok {
			t.Fatalf("case %d: LookupGlyph failed after AddGlyph with typed-nil fields", i)
		}
	}
}

type typedNilSlotFace struct {
	sizeAwareTestFace
}

func (f *typedNilSlotFace) LoadGlyph(glyphIndex int, loadFlags int) (api.GlyphSlot, error) {
	var nilSlot *sizeAwareTestSlot
	return nilSlot, nil
}

func TestCache_TypedNilFaceAndGlyphSlotDoNotPanic(t *testing.T) {
	var typedNilFace *sizeAwareTestFace
	var typedNilSlot *sizeAwareTestSlot
	m := NewManager(2, 2, 4)

	// 1. AddFace / LookupFace / LookupFaceOrLoad reject typed-nil api.Face.
	m.AddFace("typed-nil", typedNilFace)
	if _, ok := m.LookupFace("typed-nil"); ok {
		t.Fatal("AddFace stored typed-nil api.Face")
	}
	m.faceCache.Add("injected-typed-nil", api.Face(typedNilFace))
	if _, ok := m.LookupFace("injected-typed-nil"); ok {
		t.Fatal("LookupFace returned typed-nil api.Face")
	}
	m.faceCache.Remove("injected-typed-nil") // eviction callback must ignore typed-nil safely

	if _, err := m.LookupFaceOrLoad("req-typed-nil", func(FaceID) (api.Face, error) {
		return typedNilFace, nil
	}); err != ErrNilFace {
		t.Fatalf("LookupFaceOrLoad(typed-nil) err = %v, want ErrNilFace", err)
	}

	// 2. AddSize / LookupSize / LookupSizeOrCreate / Size.Activate reject typed-nil api.Face.
	req := SizeRequest{FaceID: "f", Width: 16, Height: 16}
	m.AddSize(req, &Size{Request: req, Face: typedNilFace})
	if _, ok := m.LookupSize(req); ok {
		t.Fatal("AddSize stored Size with typed-nil Face")
	}
	m.sizeCache.Add(req, &Size{Request: req, Face: typedNilFace, manager: m})
	if _, ok := m.LookupSize(req); ok {
		t.Fatal("LookupSize returned Size with typed-nil Face")
	}
	m.sizeCache.Remove(req)

	if err := (&Size{Request: req, Face: typedNilFace, manager: m}).Activate(); err != ErrNilFace {
		t.Fatalf("Size.Activate(typed-nil, with manager) err = %v, want ErrNilFace", err)
	}
	if err := (&Size{Request: req, Face: typedNilFace}).Activate(); err != ErrNilFace {
		t.Fatalf("Size.Activate(typed-nil, nil manager) err = %v, want ErrNilFace", err)
	}
	if _, err := m.LookupSizeOrCreate(req, typedNilFace); err != ErrNilFace {
		t.Fatalf("LookupSizeOrCreate(typed-nil) err = %v, want ErrNilFace", err)
	}

	// 3. LookupGlyphForSize / LookupGlyphOrLoad reject typed-nil api.Face and fall back when Size has typed-nil Face.
	if _, err := m.LookupGlyphForSize(&Size{Request: req, Face: typedNilFace}, 1, api.LoadDefault); err != ErrNilSize {
		t.Fatalf("LookupGlyphForSize(typed-nil Face) err = %v, want ErrNilSize", err)
	}
	if _, err := m.LookupGlyphOrLoad(GlyphRequest{SizeID: req, GlyphIndex: 1}, typedNilFace); err != ErrNilFace {
		t.Fatalf("LookupGlyphOrLoad(typed-nil Face) err = %v, want ErrNilFace", err)
	}
	if _, err := m.LookupGlyphOrLoad(GlyphRequest{SizeID: &Size{Request: req, Face: typedNilFace}, GlyphIndex: 1}, typedNilFace); err != ErrNilFace {
		t.Fatalf("LookupGlyphOrLoad(*Size with typed-nil Face) err = %v, want ErrNilFace", err)
	}

	realFace := &sizeAwareTestFace{slot: &sizeAwareTestSlot{}}
	gFallback, err := m.LookupGlyphOrLoad(GlyphRequest{SizeID: Size{Request: req, Face: typedNilFace}, GlyphIndex: 1}, realFace)
	if err != nil || gFallback == nil || gFallback.Metrics.Width != 16*64 {
		t.Fatalf("LookupGlyphOrLoad fallback from typed-nil Size.Face failed: g=%+v err=%v", gFallback, err)
	}

	// 4. Typed-nil api.GlyphSlot from LoadGlyph or direct glyphFromSlot must not panic.
	slotFace := &typedNilSlotFace{sizeAwareTestFace: sizeAwareTestFace{width: 20, height: 20}}
	gNilSlot, err := m.LookupGlyphOrLoad(GlyphRequest{SizeID: "nil-slot-size", GlyphIndex: 2}, slotFace)
	if err != nil || gNilSlot == nil {
		t.Fatalf("LookupGlyphOrLoad with typed-nil GlyphSlot failed: g=%+v err=%v", gNilSlot, err)
	}
	if gNilSlot.Advance.X != 20*64 {
		t.Fatalf("expected fallback Advance.X = %d from GetGlyphMetrics, got %d", 20*64, gNilSlot.Advance.X)
	}

	gEmpty := glyphFromSlot(typedNilFace, 1, typedNilSlot)
	if gEmpty == nil || gEmpty.Outline != nil || gEmpty.Bitmap != nil || gEmpty.HasMetrics {
		t.Fatalf("glyphFromSlot(typedNilFace, typedNilSlot) = %+v, want empty Glyph", gEmpty)
	}
}
