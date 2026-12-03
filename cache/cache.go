package cache

import (
	"container/list"
	"errors"
	"reflect"
	"sync"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

var (
	ErrNilFace          = errors.New("nil face")
	ErrNilFaceRequester = errors.New("nil face requester")
	ErrNilSize          = errors.New("nil size")
)

// FaceID is a unique identifier for a font face.
type FaceID interface{}

// SizeRequest represents the parameters for a font size.
type SizeRequest struct {
	FaceID FaceID
	Width  int
	Height int
	HRes   int
	VRes   int
}

// GlyphRequest represents the parameters for a glyph.
type GlyphRequest struct {
	SizeID     interface{}
	GlyphIndex int
	LoadFlags  int
}

// Size represents a cached face size selection.
type Size struct {
	Request SizeRequest
	Face    api.Face
}

// Activate applies this Size's pixel dimensions to its underlying Face.
func (s *Size) Activate() error {
	if s == nil || s.Face == nil {
		return ErrNilFace
	}
	return s.Face.SetPixelSizes(s.Request.Width, s.Request.Height)
}

// Glyph represents a cached glyph object.
type Glyph struct {
	Outline    api.Outline
	Bitmap     api.Bitmap
	Image      *api.Image
	Advance    api.Vector
	Metrics    api.GlyphMetrics
	HasMetrics bool
}

// Clone returns a deep copy of the cached glyph so callers can mutate the
// returned outline, bitmap, or image slices without affecting cached entries.
func (g *Glyph) Clone() *Glyph {
	if g == nil {
		return nil
	}
	return &Glyph{
		Outline:    cloneOutline(g.Outline),
		Bitmap:     cloneBitmap(g.Bitmap),
		Image:      cloneImage(g.Image),
		Advance:    g.Advance,
		Metrics:    g.Metrics,
		HasMetrics: g.HasMetrics,
	}
}

// FaceRequester lazily resolves a face for a cache manager.
type FaceRequester func(id FaceID) (api.Face, error)

func isComparableKey(k interface{}) bool {
	if k == nil {
		return true
	}
	t := reflect.TypeOf(k)
	return t != nil && t.Comparable()
}

// Cache is a generic LRU cache.
type Cache struct {
	capacity int
	list     *list.List
	items    map[interface{}]*list.Element
	onEvict  func(key, value interface{})
	lock     sync.Mutex
}

type entry struct {
	key   interface{}
	value interface{}
}

func NewCache(capacity int) *Cache {
	return &Cache{
		capacity: capacity,
		list:     list.New(),
		items:    make(map[interface{}]*list.Element),
	}
}

// SetOnEvict registers a callback invoked whenever an entry is evicted due to
// capacity, removed via Remove, or cleared via Clear. The callback is invoked
// without holding the cache's internal mutex.
func (c *Cache) SetOnEvict(fn func(key, value interface{})) {
	if c == nil {
		return
	}
	c.lock.Lock()
	c.onEvict = fn
	c.lock.Unlock()
}

func (c *Cache) Get(key interface{}) (interface{}, bool) {
	if !isComparableKey(key) {
		return nil, false
	}
	c.lock.Lock()
	defer c.lock.Unlock()

	if elem, ok := c.items[key]; ok {
		c.list.MoveToFront(elem)
		return elem.Value.(*entry).value, true
	}
	return nil, false
}

func (c *Cache) Add(key interface{}, value interface{}) {
	if !isComparableKey(key) {
		return
	}
	var evicted *entry
	var cb func(key, value interface{})

	c.lock.Lock()
	if c.capacity <= 0 {
		c.lock.Unlock()
		return
	}

	if elem, ok := c.items[key]; ok {
		c.list.MoveToFront(elem)
		elem.Value.(*entry).value = value
		c.lock.Unlock()
		return
	}

	if c.list.Len() >= c.capacity {
		evicted = c.removeOldest()
		cb = c.onEvict
	}

	ent := &entry{key, value}
	elem := c.list.PushFront(ent)
	c.items[key] = elem
	c.lock.Unlock()

	if evicted != nil && cb != nil {
		cb(evicted.key, evicted.value)
	}
}

func (c *Cache) removeOldest() *entry {
	elem := c.list.Back()
	if elem != nil {
		c.list.Remove(elem)
		ent := elem.Value.(*entry)
		delete(c.items, ent.key)
		return ent
	}
	return nil
}

func (c *Cache) Remove(key interface{}) {
	if !isComparableKey(key) {
		return
	}
	var evicted *entry
	var cb func(key, value interface{})

	c.lock.Lock()
	if elem, ok := c.items[key]; ok {
		c.list.Remove(elem)
		evicted = elem.Value.(*entry)
		delete(c.items, key)
		cb = c.onEvict
	}
	c.lock.Unlock()

	if evicted != nil && cb != nil {
		cb(evicted.key, evicted.value)
	}
}

func (c *Cache) Len() int {
	c.lock.Lock()
	defer c.lock.Unlock()
	return c.list.Len()
}

// Clear removes all entries from the cache.
func (c *Cache) Clear() {
	var evicted []entry
	var cb func(key, value interface{})

	c.lock.Lock()
	cb = c.onEvict
	if cb != nil && c.list.Len() > 0 {
		evicted = make([]entry, 0, c.list.Len())
		for elem := c.list.Front(); elem != nil; elem = elem.Next() {
			evicted = append(evicted, *elem.Value.(*entry))
		}
	}
	c.list.Init()
	clear(c.items)
	c.lock.Unlock()

	if cb != nil {
		for _, ent := range evicted {
			cb(ent.key, ent.value)
		}
	}
}

// Manager manages multiple caches for faces, sizes, and glyphs.
type Manager struct {
	faceCache     *Cache
	sizeCache     *Cache
	glyphCache    *Cache
	opMu          sync.Mutex
	activeSizesMu sync.Mutex
	activeSizes   map[api.Face]SizeRequest
}

func NewManager(faceCap, sizeCap, glyphCap int) *Manager {
	m := &Manager{
		faceCache:   NewCache(faceCap),
		sizeCache:   NewCache(sizeCap),
		glyphCache:  NewCache(glyphCap),
		activeSizes: make(map[api.Face]SizeRequest),
	}
	m.faceCache.SetOnEvict(func(_ interface{}, value interface{}) {
		face, ok := value.(api.Face)
		if !ok || face == nil || !isComparableKey(face) {
			return
		}
		m.activeSizesMu.Lock()
		delete(m.activeSizes, face)
		m.activeSizesMu.Unlock()
	})
	m.sizeCache.SetOnEvict(func(_ interface{}, value interface{}) {
		sz, ok := value.(*Size)
		if !ok || sz == nil || sz.Face == nil || !isComparableKey(sz.Face) {
			return
		}
		m.activeSizesMu.Lock()
		if active, exists := m.activeSizes[sz.Face]; exists && active == sz.Request {
			delete(m.activeSizes, sz.Face)
		}
		m.activeSizesMu.Unlock()
	})
	return m
}

func (m *Manager) LookupFace(id FaceID) (api.Face, bool) {
	val, ok := m.faceCache.Get(id)
	if !ok {
		return nil, false
	}
	return val.(api.Face), true
}

func (m *Manager) AddFace(id FaceID, face api.Face) {
	m.faceCache.Add(id, face)
}

// LookupFaceOrLoad returns a cached face or loads and caches it through requester.
func (m *Manager) LookupFaceOrLoad(id FaceID, requester FaceRequester) (api.Face, error) {
	if face, ok := m.LookupFace(id); ok {
		return face, nil
	}
	if requester == nil {
		return nil, ErrNilFaceRequester
	}
	m.opMu.Lock()
	defer m.opMu.Unlock()
	if face, ok := m.LookupFace(id); ok {
		return face, nil
	}
	face, err := requester(id)
	if err != nil {
		return nil, err
	}
	m.AddFace(id, face)
	return face, nil
}

func (m *Manager) LookupSize(req SizeRequest) (*Size, bool) {
	val, ok := m.sizeCache.Get(req)
	if !ok {
		return nil, false
	}
	return val.(*Size), true
}

func (m *Manager) AddSize(req SizeRequest, size *Size) {
	m.sizeCache.Add(req, size)
}

func (m *Manager) ensureFaceSizeLocked(face api.Face, req SizeRequest) error {
	if face == nil {
		return ErrNilFace
	}
	comparableFace := isComparableKey(face)
	if comparableFace {
		m.activeSizesMu.Lock()
		active, ok := m.activeSizes[face]
		m.activeSizesMu.Unlock()
		if ok && active.Width == req.Width && active.Height == req.Height {
			return nil
		}
	}
	if err := face.SetPixelSizes(req.Width, req.Height); err != nil {
		return err
	}
	if comparableFace {
		m.activeSizesMu.Lock()
		if m.activeSizes == nil {
			m.activeSizes = make(map[api.Face]SizeRequest)
		}
		m.activeSizes[face] = req
		m.activeSizesMu.Unlock()
	}
	return nil
}

// LookupSizeOrCreate selects a face size and caches the resulting request.
// If another size was activated on the same face since the entry was cached,
// LookupSizeOrCreate re-applies req's pixel dimensions automatically.
func (m *Manager) LookupSizeOrCreate(req SizeRequest, face api.Face) (*Size, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	if size, ok := m.LookupSize(req); ok {
		targetFace := size.Face
		if targetFace == nil {
			targetFace = face
		}
		if targetFace != nil {
			if err := m.ensureFaceSizeLocked(targetFace, req); err != nil {
				return nil, err
			}
		}
		return size, nil
	}
	if err := m.ensureFaceSizeLocked(face, req); err != nil {
		return nil, err
	}
	size := &Size{
		Request: req,
		Face:    face,
	}
	m.AddSize(req, size)
	return size, nil
}

func (m *Manager) LookupGlyph(req GlyphRequest) (*Glyph, bool) {
	val, ok := m.glyphCache.Get(req)
	if !ok {
		return nil, false
	}
	return val.(*Glyph).Clone(), true
}

func (m *Manager) AddGlyph(req GlyphRequest, glyph *Glyph) {
	m.glyphCache.Add(req, glyph.Clone())
}

func (m *Manager) resolveSizeForGlyphLocked(sizeID interface{}, fallbackFace api.Face) (api.Face, SizeRequest, bool) {
	switch s := sizeID.(type) {
	case *Size:
		if s != nil {
			f := s.Face
			if f == nil {
				f = fallbackFace
			}
			return f, s.Request, true
		}
	case Size:
		f := s.Face
		if f == nil {
			f = fallbackFace
		}
		return f, s.Request, true
	case SizeRequest:
		f := fallbackFace
		if cached, ok := m.LookupSize(s); ok && f == nil {
			f = cached.Face
		}
		return f, s, true
	default:
		if val, ok := m.sizeCache.Get(sizeID); ok {
			if cached, ok := val.(*Size); ok && cached != nil {
				f := cached.Face
				if f == nil {
					f = fallbackFace
				}
				return f, cached.Request, true
			}
		}
	}
	return fallbackFace, SizeRequest{}, false
}

// LookupGlyphForSize loads or returns a cached glyph for a specific cached Size,
// guaranteeing that the Size's pixel dimensions are active on its Face before loading.
func (m *Manager) LookupGlyphForSize(size *Size, glyphIndex int, loadFlags int) (*Glyph, error) {
	if size == nil || size.Face == nil {
		return nil, ErrNilSize
	}
	return m.LookupGlyphOrLoad(GlyphRequest{
		SizeID:     size.Request,
		GlyphIndex: glyphIndex,
		LoadFlags:  loadFlags,
	}, size.Face)
}

// LookupGlyphOrLoad returns a cached glyph or loads it from face and caches the slot data.
func (m *Manager) LookupGlyphOrLoad(req GlyphRequest, face api.Face) (*Glyph, error) {
	if glyph, ok := m.LookupGlyph(req); ok {
		return glyph, nil
	}

	m.opMu.Lock()
	defer m.opMu.Unlock()

	if glyph, ok := m.LookupGlyph(req); ok {
		return glyph, nil
	}

	resolvedFace, sizeReq, hasSizeReq := m.resolveSizeForGlyphLocked(req.SizeID, face)
	if resolvedFace == nil {
		return nil, ErrNilFace
	}
	if hasSizeReq && (sizeReq.Width > 0 || sizeReq.Height > 0) {
		if err := m.ensureFaceSizeLocked(resolvedFace, sizeReq); err != nil {
			return nil, err
		}
	}

	slot, err := resolvedFace.LoadGlyph(req.GlyphIndex, req.LoadFlags)
	if err != nil {
		return nil, err
	}
	glyph := glyphFromSlot(resolvedFace, req.GlyphIndex, slot)
	m.glyphCache.Add(req, glyph)
	return glyph.Clone(), nil
}

func cloneOutline(outline api.Outline) api.Outline {
	if outline == nil {
		return nil
	}
	if co, ok := outline.(*core.Outline); ok {
		return co.Clone()
	}
	return outline
}

func cloneBitmap(bitmap api.Bitmap) api.Bitmap {
	if bitmap == nil {
		return nil
	}
	if cb, ok := bitmap.(*core.Bitmap); ok {
		return cb.Clone()
	}
	return bitmap
}

func cloneImage(img *api.Image) *api.Image {
	if img == nil {
		return nil
	}
	return &api.Image{
		Width:  img.Width,
		Height: img.Height,
		Pixels: append([]byte(nil), img.Pixels...),
	}
}

func glyphFromSlot(face api.Face, glyphIndex int, slot api.GlyphSlot) *Glyph {
	glyph := &Glyph{}
	if slot != nil {
		glyph.Outline = cloneOutline(slot.GetOutline())
		glyph.Bitmap = cloneBitmap(slot.GetBitmap())
		glyph.Image = cloneImage(slot.GetImage())
		if metrics, ok := api.GetGlyphSlotMetrics(slot); ok {
			glyph.Metrics = metrics
			glyph.HasMetrics = true
			glyph.Advance.X = metrics.HoriAdvance
		}
	}
	if !glyph.HasMetrics && face != nil {
		if advance, _, err := face.GetGlyphMetrics(glyphIndex); err == nil {
			glyph.Advance.X = advance
		}
	}
	return glyph
}
