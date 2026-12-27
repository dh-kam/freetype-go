// Package cache provides an optional, standalone FreeType-style cache manager
// (modeled after FTC_Manager) for callers that want to cache faces, sizes, and
// glyphs externally across multiple api.Face instances.
//
// Note: sfnt.Face also includes an integrated, generation-keyed per-face LRU
// glyph cache (sfnt.GlyphCache in sfnt/glyph_cache.go) enabled by default via
// api.CacheConfig. Use package cache when you need cross-face or multi-driver
// face/size lifecycle caching outside SFNT's built-in glyph slot cache.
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
	manager *Manager
}

// Activate applies this Size's pixel dimensions to its underlying Face.
func (s *Size) Activate() error {
	if s == nil || isNilFace(s.Face) {
		return ErrNilFace
	}
	if s.manager != nil {
		s.manager.opMu.Lock()
		defer s.manager.opMu.Unlock()
		if err := s.Face.SetPixelSizes(s.Request.Width, s.Request.Height); err != nil {
			return err
		}
		s.manager.recordActiveSize(s.Face, s.Request)
		return nil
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
	return reflect.ValueOf(k).Comparable()
}

func valuesEqual(a, b interface{}) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	if !isComparableKey(a) || !isComparableKey(b) {
		return false
	}
	return a == b
}

const (
	defaultMaxGlyphCacheBytes      int64 = 32 << 20 // 32 MiB
	defaultMaxGlyphCacheEntryBytes int64 = 8 << 20  // 8 MiB
)

// Cache is a generic LRU cache.
type Cache struct {
	capacity      int
	maxBytes      int64
	maxEntryBytes int64
	currentBytes  int64
	sizeFn        func(value interface{}) int64
	list          *list.List
	items         map[interface{}]*list.Element
	onEvict       func(key, value interface{})
	lock          sync.Mutex
}

type entry struct {
	key   interface{}
	value interface{}
	bytes int64
}

func NewCache(capacity int) *Cache {
	return &Cache{
		capacity: capacity,
		list:     list.New(),
		items:    make(map[interface{}]*list.Element),
	}
}

func (c *Cache) setByteBudget(maxBytes, maxEntryBytes int64, sizeFn func(value interface{}) int64) {
	if c == nil {
		return
	}
	evicted, cb := c.setByteBudgetLocked(maxBytes, maxEntryBytes, sizeFn)
	if cb != nil {
		for _, ent := range evicted {
			cb(ent.key, ent.value)
		}
	}
}

func (c *Cache) setByteBudgetLocked(maxBytes, maxEntryBytes int64, sizeFn func(value interface{}) int64) ([]entry, func(key, value interface{})) {
	c.lock.Lock()
	defer c.lock.Unlock()

	if maxBytes < 0 {
		maxBytes = 0
	}
	if maxEntryBytes < 0 {
		maxEntryBytes = 0
	}
	if maxBytes > 0 && (maxEntryBytes == 0 || maxEntryBytes > maxBytes) {
		maxEntryBytes = maxBytes
	}
	c.maxBytes = maxBytes
	c.maxEntryBytes = maxEntryBytes
	c.sizeFn = sizeFn

	var evicted []entry
	if c.list != nil && c.list.Len() > 0 {
		var total int64
		var next *list.Element
		for elem := c.list.Front(); elem != nil; elem = next {
			next = elem.Next()
			ent := elem.Value.(*entry)
			var b int64
			if sizeFn != nil {
				b = sizeFn(ent.value)
				if b < 0 {
					b = 0
				}
			}
			ent.bytes = b
			if (c.maxEntryBytes > 0 && b > c.maxEntryBytes) || (c.maxBytes > 0 && b > c.maxBytes) {
				c.list.Remove(elem)
				delete(c.items, ent.key)
				evicted = append(evicted, *ent)
				continue
			}
			total += b
		}
		c.currentBytes = total
		if c.maxBytes > 0 {
			for c.currentBytes > c.maxBytes && c.list.Len() > 0 {
				if old := c.removeOldest(); old != nil {
					evicted = append(evicted, *old)
				} else {
					break
				}
			}
		}
	} else {
		c.currentBytes = 0
	}
	return evicted, c.onEvict
}

func (c *Cache) canFitBytes(n int64) bool {
	if c == nil {
		return false
	}
	if n < 0 {
		n = 0
	}
	c.lock.Lock()
	defer c.lock.Unlock()
	if c.capacity <= 0 {
		return false
	}
	if c.maxEntryBytes > 0 && n > c.maxEntryBytes {
		return false
	}
	if c.maxBytes > 0 && n > c.maxBytes {
		return false
	}
	return true
}

// Bytes returns the total estimated byte footprint currently retained in the cache.
func (c *Cache) Bytes() int64 {
	if c == nil {
		return 0
	}
	c.lock.Lock()
	defer c.lock.Unlock()
	return c.currentBytes
}

// SetOnEvict registers a callback invoked whenever an entry is evicted due to
// capacity, byte budget, overwritten with a different value, removed via Remove,
// or cleared via Clear. The callback is invoked without holding the cache's
// internal mutex.
func (c *Cache) SetOnEvict(fn func(key, value interface{})) {
	if c == nil {
		return
	}
	c.lock.Lock()
	defer c.lock.Unlock()
	c.onEvict = fn
}

func (c *Cache) Get(key interface{}) (interface{}, bool) {
	if c == nil || !isComparableKey(key) {
		return nil, false
	}
	c.lock.Lock()
	defer c.lock.Unlock()

	if c.items == nil || c.list == nil {
		return nil, false
	}
	if elem, ok := c.items[key]; ok {
		c.list.MoveToFront(elem)
		return elem.Value.(*entry).value, true
	}
	return nil, false
}

func (c *Cache) Add(key interface{}, value interface{}) {
	if c == nil || !isComparableKey(key) {
		return
	}
	evicted, cb := c.addLocked(key, value)
	if cb != nil {
		for _, ent := range evicted {
			cb(ent.key, ent.value)
		}
	}
}

func (c *Cache) addLocked(key, value interface{}) ([]entry, func(key, value interface{})) {
	c.lock.Lock()
	defer c.lock.Unlock()

	if c.capacity <= 0 {
		return nil, nil
	}
	if c.list == nil {
		c.list = list.New()
	}
	if c.items == nil {
		c.items = make(map[interface{}]*list.Element)
	}

	var entryBytes int64
	if c.sizeFn != nil {
		entryBytes = c.sizeFn(value)
		if entryBytes < 0 {
			entryBytes = 0
		}
	}

	var evicted []entry
	if (c.maxEntryBytes > 0 && entryBytes > c.maxEntryBytes) || (c.maxBytes > 0 && entryBytes > c.maxBytes) {
		if elem, ok := c.items[key]; ok {
			c.list.Remove(elem)
			old := elem.Value.(*entry)
			delete(c.items, key)
			c.currentBytes -= old.bytes
			if c.currentBytes < 0 {
				c.currentBytes = 0
			}
			evicted = append(evicted, *old)
		}
		return evicted, c.onEvict
	}

	if elem, ok := c.items[key]; ok {
		c.list.MoveToFront(elem)
		ent := elem.Value.(*entry)
		oldVal := ent.value
		oldBytes := ent.bytes
		ent.value = value
		ent.bytes = entryBytes
		c.currentBytes += entryBytes - oldBytes
		if c.currentBytes < 0 {
			c.currentBytes = 0
		}
		if !valuesEqual(oldVal, value) {
			evicted = append(evicted, entry{key: key, value: oldVal, bytes: oldBytes})
		}
		if c.maxBytes > 0 {
			for c.currentBytes > c.maxBytes && c.list.Len() > 1 {
				if old := c.removeOldest(); old != nil {
					evicted = append(evicted, *old)
				} else {
					break
				}
			}
		}
		return evicted, c.onEvict
	}

	for c.list.Len() >= c.capacity || (c.maxBytes > 0 && c.list.Len() > 0 && c.currentBytes+entryBytes > c.maxBytes) {
		if old := c.removeOldest(); old != nil {
			evicted = append(evicted, *old)
		} else {
			break
		}
	}

	ent := &entry{key: key, value: value, bytes: entryBytes}
	elem := c.list.PushFront(ent)
	c.items[key] = elem
	c.currentBytes += entryBytes
	return evicted, c.onEvict
}

func (c *Cache) removeOldest() *entry {
	elem := c.list.Back()
	if elem != nil {
		c.list.Remove(elem)
		ent := elem.Value.(*entry)
		delete(c.items, ent.key)
		c.currentBytes -= ent.bytes
		if c.currentBytes < 0 {
			c.currentBytes = 0
		}
		return ent
	}
	return nil
}

func (c *Cache) Remove(key interface{}) {
	if c == nil || !isComparableKey(key) {
		return
	}
	evicted, cb := c.removeLocked(key)
	if evicted != nil && cb != nil {
		cb(evicted.key, evicted.value)
	}
}

func (c *Cache) removeLocked(key interface{}) (*entry, func(key, value interface{})) {
	c.lock.Lock()
	defer c.lock.Unlock()

	if c.items == nil || c.list == nil {
		return nil, nil
	}
	if elem, ok := c.items[key]; ok {
		c.list.Remove(elem)
		evicted := elem.Value.(*entry)
		delete(c.items, key)
		c.currentBytes -= evicted.bytes
		if c.currentBytes < 0 {
			c.currentBytes = 0
		}
		return evicted, c.onEvict
	}
	return nil, nil
}

func (c *Cache) Len() int {
	if c == nil {
		return 0
	}
	c.lock.Lock()
	defer c.lock.Unlock()
	if c.list == nil {
		return 0
	}
	return c.list.Len()
}

// Clear removes all entries from the cache.
func (c *Cache) Clear() {
	if c == nil {
		return
	}
	evicted, cb := c.clearLocked()
	if cb != nil {
		for _, ent := range evicted {
			cb(ent.key, ent.value)
		}
	}
}

func (c *Cache) clearLocked() ([]entry, func(key, value interface{})) {
	c.lock.Lock()
	defer c.lock.Unlock()

	cb := c.onEvict
	var evicted []entry
	if cb != nil && c.list != nil && c.list.Len() > 0 {
		evicted = make([]entry, 0, c.list.Len())
		for elem := c.list.Front(); elem != nil; elem = elem.Next() {
			evicted = append(evicted, *elem.Value.(*entry))
		}
	}
	if c.list != nil {
		c.list.Init()
	}
	if c.items != nil {
		clear(c.items)
	}
	c.currentBytes = 0
	return evicted, cb
}

// Manager manages multiple caches for faces, sizes, and glyphs.
type Manager struct {
	faceCache        *Cache
	sizeCache        *Cache
	glyphCache       *Cache
	opMu             sync.Mutex
	activeSizesMu    sync.Mutex
	activeSizes      map[api.Face]SizeRequest
	activeSizesLRU   *list.List
	activeSizesIndex map[api.Face]*list.Element
}

func isNilInterface(v interface{}) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Ptr, reflect.Interface, reflect.Slice, reflect.Map, reflect.Func, reflect.Chan:
		return rv.IsNil()
	default:
		return false
	}
}

func isNilOutline(o api.Outline) bool {
	if o == nil {
		return true
	}
	if co, ok := o.(*core.Outline); ok {
		return co == nil
	}
	return isNilInterface(o)
}

func isNilBitmap(b api.Bitmap) bool {
	if b == nil {
		return true
	}
	if cb, ok := b.(*core.Bitmap); ok {
		return cb == nil
	}
	return isNilInterface(b)
}

func isNilFace(f api.Face) bool {
	return isNilInterface(f)
}

func isNilGlyphSlot(s api.GlyphSlot) bool {
	return isNilInterface(s)
}

func estimateGlyphBytes(v interface{}) int64 {
	g, ok := v.(*Glyph)
	if !ok || g == nil {
		return 0
	}
	var total int64 = 128
	if !isNilOutline(g.Outline) {
		total += int64(len(g.Outline.GetPoints())) * 8
		total += int64(len(g.Outline.GetTags()))
		total += int64(len(g.Outline.GetContours())) * 8
	}
	if !isNilBitmap(g.Bitmap) {
		total += int64(len(g.Bitmap.GetBuffer()))
	}
	if g.Image != nil {
		total += int64(len(g.Image.Pixels))
	}
	return total
}

func NewManager(faceCap, sizeCap, glyphCap int) *Manager {
	m := &Manager{
		faceCache:        NewCache(faceCap),
		sizeCache:        NewCache(sizeCap),
		glyphCache:       NewCache(glyphCap),
		activeSizes:      make(map[api.Face]SizeRequest),
		activeSizesLRU:   list.New(),
		activeSizesIndex: make(map[api.Face]*list.Element),
	}
	m.glyphCache.setByteBudget(defaultMaxGlyphCacheBytes, defaultMaxGlyphCacheEntryBytes, estimateGlyphBytes)
	m.faceCache.SetOnEvict(func(_ interface{}, value interface{}) {
		face, ok := value.(api.Face)
		if !ok || isNilFace(face) || !isComparableKey(face) {
			return
		}
		m.deleteActiveSize(face, nil)
	})
	m.sizeCache.SetOnEvict(func(_ interface{}, value interface{}) {
		sz, ok := value.(*Size)
		if !ok || sz == nil || isNilFace(sz.Face) || !isComparableKey(sz.Face) {
			return
		}
		req := sz.Request
		m.deleteActiveSize(sz.Face, &req)
	})
	return m
}

// SetMaxGlyphBytes configures the total and per-entry byte budgets for the
// manager's glyph cache, evicting oldest entries immediately if needed.
// Non-positive maxBytes restores the default 32 MiB budget; non-positive
// maxEntryBytes defaults to maxBytes (capped at maxBytes).
func (m *Manager) SetMaxGlyphBytes(maxBytes, maxEntryBytes int64) {
	if m == nil || m.glyphCache == nil {
		return
	}
	if maxBytes <= 0 {
		maxBytes = defaultMaxGlyphCacheBytes
		if maxEntryBytes <= 0 {
			maxEntryBytes = defaultMaxGlyphCacheEntryBytes
		}
	}
	if maxEntryBytes <= 0 || maxEntryBytes > maxBytes {
		maxEntryBytes = maxBytes
	}
	m.glyphCache.setByteBudget(maxBytes, maxEntryBytes, estimateGlyphBytes)
}

// GlyphCacheBytes returns the estimated byte footprint currently held in the
// manager's glyph cache.
func (m *Manager) GlyphCacheBytes() int64 {
	if m == nil || m.glyphCache == nil {
		return 0
	}
	return m.glyphCache.Bytes()
}

func (m *Manager) maxActiveSizes() int {
	if m == nil {
		return 0
	}
	maxCap := 0
	if m.faceCache != nil && m.faceCache.capacity > maxCap {
		maxCap = m.faceCache.capacity
	}
	if m.sizeCache != nil && m.sizeCache.capacity > maxCap {
		maxCap = m.sizeCache.capacity
	}
	return maxCap
}

func (m *Manager) getActiveSize(face api.Face) (SizeRequest, bool) {
	if m == nil || isNilFace(face) || !isComparableKey(face) {
		return SizeRequest{}, false
	}
	m.activeSizesMu.Lock()
	defer m.activeSizesMu.Unlock()
	active, ok := m.activeSizes[face]
	return active, ok
}

func (m *Manager) recordActiveSize(face api.Face, req SizeRequest) {
	if m == nil || isNilFace(face) || !isComparableKey(face) {
		return
	}
	maxCap := m.maxActiveSizes()
	if maxCap <= 0 {
		return
	}
	m.activeSizesMu.Lock()
	defer m.activeSizesMu.Unlock()

	if m.activeSizes == nil {
		m.activeSizes = make(map[api.Face]SizeRequest)
	}
	if m.activeSizesLRU == nil {
		m.activeSizesLRU = list.New()
	}
	if m.activeSizesIndex == nil {
		m.activeSizesIndex = make(map[api.Face]*list.Element)
	}

	if elem, ok := m.activeSizesIndex[face]; ok {
		m.activeSizesLRU.MoveToFront(elem)
		m.activeSizes[face] = req
		return
	}
	for len(m.activeSizes) >= maxCap {
		back := m.activeSizesLRU.Back()
		if back == nil {
			for k := range m.activeSizes {
				delete(m.activeSizes, k)
				break
			}
			continue
		}
		oldFace := back.Value.(api.Face)
		m.activeSizesLRU.Remove(back)
		delete(m.activeSizesIndex, oldFace)
		delete(m.activeSizes, oldFace)
	}
	elem := m.activeSizesLRU.PushFront(face)
	m.activeSizesIndex[face] = elem
	m.activeSizes[face] = req
}

func (m *Manager) deleteActiveSize(face api.Face, matchReq *SizeRequest) {
	if m == nil || isNilFace(face) || !isComparableKey(face) {
		return
	}
	m.activeSizesMu.Lock()
	defer m.activeSizesMu.Unlock()
	if matchReq != nil {
		active, exists := m.activeSizes[face]
		if !exists || !valuesEqual(active, *matchReq) {
			return
		}
	}
	delete(m.activeSizes, face)
	if elem, ok := m.activeSizesIndex[face]; ok {
		if m.activeSizesLRU != nil {
			m.activeSizesLRU.Remove(elem)
		}
		delete(m.activeSizesIndex, face)
	}
}

func (m *Manager) LookupFace(id FaceID) (api.Face, bool) {
	if m == nil {
		return nil, false
	}
	val, ok := m.faceCache.Get(id)
	if !ok {
		return nil, false
	}
	face, ok := val.(api.Face)
	if !ok || isNilFace(face) {
		return nil, false
	}
	return face, true
}

func (m *Manager) AddFace(id FaceID, face api.Face) {
	if m == nil || isNilFace(face) {
		return
	}
	m.faceCache.Add(id, face)
}

// LookupFaceOrLoad returns a cached face or loads and caches it through requester.
func (m *Manager) LookupFaceOrLoad(id FaceID, requester FaceRequester) (api.Face, error) {
	if m == nil {
		return nil, ErrNilFace
	}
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
	if isNilFace(face) {
		return nil, ErrNilFace
	}
	m.AddFace(id, face)
	return face, nil
}

func (m *Manager) LookupSize(req SizeRequest) (*Size, bool) {
	if m == nil {
		return nil, false
	}
	val, ok := m.sizeCache.Get(req)
	if !ok {
		return nil, false
	}
	sz, ok := val.(*Size)
	if !ok || sz == nil || isNilFace(sz.Face) {
		return nil, false
	}
	cp := *sz
	return &cp, true
}

func (m *Manager) AddSize(req SizeRequest, size *Size) {
	if m == nil || size == nil || isNilFace(size.Face) {
		return
	}
	cp := *size
	cp.manager = m
	m.sizeCache.Add(req, &cp)
}

func (m *Manager) ensureFaceSizeLocked(face api.Face, req SizeRequest) error {
	if isNilFace(face) {
		return ErrNilFace
	}
	comparableFace := isComparableKey(face)
	if comparableFace {
		if active, ok := m.getActiveSize(face); ok && active.Width == req.Width && active.Height == req.Height {
			return nil
		}
	}
	if err := face.SetPixelSizes(req.Width, req.Height); err != nil {
		return err
	}
	if comparableFace {
		m.recordActiveSize(face, req)
	}
	return nil
}

// LookupSizeOrCreate selects a face size and caches the resulting request.
// If another size was activated on the same face since the entry was cached,
// LookupSizeOrCreate re-applies req's pixel dimensions automatically.
func (m *Manager) LookupSizeOrCreate(req SizeRequest, face api.Face) (*Size, error) {
	if m == nil {
		return nil, ErrNilSize
	}
	m.opMu.Lock()
	defer m.opMu.Unlock()

	if size, ok := m.LookupSize(req); ok {
		targetFace := size.Face
		if isNilFace(targetFace) {
			targetFace = face
		}
		if !isNilFace(targetFace) {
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
		manager: m,
	}
	m.AddSize(req, size)
	cp := *size
	return &cp, nil
}

func (m *Manager) LookupGlyph(req GlyphRequest) (*Glyph, bool) {
	if m == nil {
		return nil, false
	}
	val, ok := m.glyphCache.Get(req)
	if !ok {
		return nil, false
	}
	glyph, ok := val.(*Glyph)
	if !ok || glyph == nil {
		return nil, false
	}
	return glyph.Clone(), true
}

func (m *Manager) AddGlyph(req GlyphRequest, glyph *Glyph) {
	if m == nil || glyph == nil {
		return
	}
	if !m.glyphCache.canFitBytes(estimateGlyphBytes(glyph)) {
		m.glyphCache.Remove(req)
		return
	}
	m.glyphCache.Add(req, glyph.Clone())
}

func (m *Manager) resolveSizeForGlyphLocked(sizeID interface{}, fallbackFace api.Face) (api.Face, SizeRequest, bool) {
	switch s := sizeID.(type) {
	case *Size:
		if s != nil {
			f := s.Face
			if isNilFace(f) {
				f = fallbackFace
			}
			return f, s.Request, true
		}
	case Size:
		f := s.Face
		if isNilFace(f) {
			f = fallbackFace
		}
		return f, s.Request, true
	case SizeRequest:
		f := fallbackFace
		if cached, ok := m.LookupSize(s); ok && isNilFace(f) {
			f = cached.Face
		}
		return f, s, true
	default:
		if val, ok := m.sizeCache.Get(sizeID); ok {
			if cached, ok := val.(*Size); ok && cached != nil {
				f := cached.Face
				if isNilFace(f) {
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
	if m == nil || size == nil || isNilFace(size.Face) {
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
	if m == nil {
		return nil, ErrNilFace
	}
	if glyph, ok := m.LookupGlyph(req); ok {
		return glyph, nil
	}

	m.opMu.Lock()
	defer m.opMu.Unlock()

	if glyph, ok := m.LookupGlyph(req); ok {
		return glyph, nil
	}

	resolvedFace, sizeReq, hasSizeReq := m.resolveSizeForGlyphLocked(req.SizeID, face)
	if isNilFace(resolvedFace) {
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
	if m.glyphCache.canFitBytes(estimateGlyphBytes(glyph)) {
		m.glyphCache.Add(req, glyph)
		return glyph.Clone(), nil
	}
	m.glyphCache.Remove(req)
	return glyph, nil
}

func cloneOutline(outline api.Outline) api.Outline {
	if isNilOutline(outline) {
		return nil
	}
	if co, ok := outline.(*core.Outline); ok {
		return co.Clone()
	}
	return &core.Outline{
		Points:   append([]api.Vector(nil), outline.GetPoints()...),
		Tags:     append([]byte(nil), outline.GetTags()...),
		Contours: append([]int(nil), outline.GetContours()...),
		Flags:    core.OutlineFlags(outline),
	}
}

func cloneBitmap(bitmap api.Bitmap) api.Bitmap {
	if isNilBitmap(bitmap) {
		return nil
	}
	if cb, ok := bitmap.(*core.Bitmap); ok {
		return cb.Clone()
	}
	cp := &core.Bitmap{
		Rows:      bitmap.GetRows(),
		Width:     bitmap.GetWidth(),
		Pitch:     bitmap.GetPitch(),
		Buffer:    append([]byte(nil), bitmap.GetBuffer()...),
		PixelMode: bitmap.GetPixelMode(),
	}
	if left, top, ok := api.GetBitmapPlacement(bitmap); ok {
		cp.SetPlacement(left, top)
	}
	return cp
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
	if !isNilGlyphSlot(slot) {
		glyph.Outline = cloneOutline(slot.GetOutline())
		glyph.Bitmap = cloneBitmap(slot.GetBitmap())
		glyph.Image = cloneImage(slot.GetImage())
		if metrics, ok := api.GetGlyphSlotMetrics(slot); ok {
			glyph.Metrics = metrics
			glyph.HasMetrics = true
			glyph.Advance.X = metrics.HoriAdvance
		}
	}
	if !glyph.HasMetrics && !isNilFace(face) {
		if advance, _, err := face.GetGlyphMetrics(glyphIndex); err == nil {
			glyph.Advance.X = advance
		}
	}
	return glyph
}
