package sfnt

import (
	"reflect"
	"sync"
	"sync/atomic"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

// DefaultGlyphCacheCapacity is the default bounded per-face LRU glyph cache
// size enabled for faces loaded via LoadFace / LoadFaceIndex.
const (
	DefaultGlyphCacheCapacity = 256
	defaultGlyphCacheMaxBytes = 32 << 20
	maxSingleCachedGlyphBytes = 8 << 20
)

var nextGlyphCacheFaceID atomic.Uint64

type systemStateGenerations interface {
	ImageDecoderGeneration() uint64
	RendererGeneration() uint64
}

type systemStateSnapshots interface {
	RendererState() (api.GlyphRenderer, api.Rasterizer, uint64)
	ImageDecoderState() (api.ImageDecoder, uint64)
}

type glyphCacheKey struct {
	faceID        uint64
	sizeGen       uint64
	decoderGen    uint64
	glyphIndex    int
	loadFlags     int
	renderProfile api.RenderProfile
	subpixelPos   bool
	subpixelX26   int32
	subpixelY26   int32
}

type cachedGlyphEntry struct {
	outline        *core.Outline
	bitmap         *core.Bitmap
	image          *api.Image
	metrics        glyphMetrics26Dot6
	hasMetrics     bool
	slotMetrics    api.GlyphMetrics
	hasSlotMetrics bool
}

type glyphCacheNode struct {
	key   glyphCacheKey
	entry *cachedGlyphEntry
	bytes int64
	prev  *glyphCacheNode
	next  *glyphCacheNode
}

// GlyphCacheStats summarizes glyph cache utilization.
type GlyphCacheStats struct {
	Entries  int
	Capacity int
	Hits     uint64
	Misses   uint64
}

// GlyphCache is a thread-safe bounded LRU cache for scaled SFNT glyph slots.
// Entries are stored immutably and deep-copied on every lookup so caller
// mutation of outline points, bitmap buffers, or image pixels never corrupts
// cached state. A single GlyphCache may be owned by one Face or shared safely
// across multiple Face instances via Face.SetGlyphCache.
type GlyphCache struct {
	mu           sync.Mutex
	capacity     int
	maxBytes     int64
	currentBytes int64
	items        map[glyphCacheKey]*glyphCacheNode
	head         *glyphCacheNode
	tail         *glyphCacheNode
	hits         uint64
	misses       uint64
}

// NewGlyphCache creates a bounded LRU glyph cache with the given capacity.
// A non-positive capacity disables storage while remaining safe to use.
func NewGlyphCache(capacity int) *GlyphCache {
	if capacity < 0 {
		capacity = 0
	}
	return &GlyphCache{
		capacity: capacity,
		maxBytes: defaultGlyphCacheMaxBytes,
		items:    make(map[glyphCacheKey]*glyphCacheNode),
	}
}

// Capacity returns the maximum number of entries retained by the cache.
func (c *GlyphCache) Capacity() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	capVal := c.capacity
	c.mu.Unlock()
	return capVal
}

// Len returns the current number of cached glyph entries.
func (c *GlyphCache) Len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	n := len(c.items)
	c.mu.Unlock()
	return n
}

// Stats returns a snapshot of cache entries, capacity, hits, and misses.
func (c *GlyphCache) Stats() GlyphCacheStats {
	if c == nil {
		return GlyphCacheStats{}
	}
	c.mu.Lock()
	stats := GlyphCacheStats{
		Entries:  len(c.items),
		Capacity: c.capacity,
		Hits:     c.hits,
		Misses:   c.misses,
	}
	c.mu.Unlock()
	return stats
}

// Clear removes all cached glyph entries and resets hit/miss counters.
func (c *GlyphCache) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	clear(c.items)
	c.head = nil
	c.tail = nil
	c.currentBytes = 0
	c.hits = 0
	c.misses = 0
	c.mu.Unlock()
}

func (c *GlyphCache) get(key glyphCacheKey) (*cachedGlyphEntry, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	if c.capacity <= 0 {
		c.mu.Unlock()
		return nil, false
	}
	node, ok := c.items[key]
	if !ok {
		c.misses++
		c.mu.Unlock()
		return nil, false
	}
	c.moveToFrontLocked(node)
	c.hits++
	entry := node.entry
	c.mu.Unlock()
	return entry, true
}

func approxCachedGlyphBytes(entry *cachedGlyphEntry) int64 {
	if entry == nil {
		return 0
	}
	size := int64(256)
	if entry.outline != nil {
		size += int64(len(entry.outline.Points))*8 + int64(len(entry.outline.Tags)) + int64(len(entry.outline.Contours))*8
	}
	if entry.bitmap != nil {
		size += int64(len(entry.bitmap.Buffer))
	}
	if entry.image != nil {
		size += int64(len(entry.image.Pixels))
	}
	return size
}

func (c *GlyphCache) put(key glyphCacheKey, entry *cachedGlyphEntry) {
	if c == nil || entry == nil {
		return
	}
	entryBytes := approxCachedGlyphBytes(entry)
	c.mu.Lock()
	if c.capacity <= 0 {
		c.mu.Unlock()
		return
	}
	if entryBytes > maxSingleCachedGlyphBytes || (c.maxBytes > 0 && entryBytes > c.maxBytes) {
		c.mu.Unlock()
		return
	}
	if node, ok := c.items[key]; ok {
		c.currentBytes += entryBytes - node.bytes
		node.entry = entry
		node.bytes = entryBytes
		c.moveToFrontLocked(node)
		for c.maxBytes > 0 && c.currentBytes > c.maxBytes && c.tail != nil && c.tail != node {
			c.evictTailLocked()
		}
		c.mu.Unlock()
		return
	}
	for len(c.items) >= c.capacity || (c.maxBytes > 0 && c.currentBytes+entryBytes > c.maxBytes && c.tail != nil) {
		c.evictTailLocked()
	}
	node := &glyphCacheNode{key: key, entry: entry, bytes: entryBytes}
	c.pushFrontLocked(node)
	c.items[key] = node
	c.currentBytes += entryBytes
	c.mu.Unlock()
}

func (c *GlyphCache) pushFrontLocked(node *glyphCacheNode) {
	node.prev = nil
	node.next = c.head
	if c.head != nil {
		c.head.prev = node
	} else {
		c.tail = node
	}
	c.head = node
}

func (c *GlyphCache) moveToFrontLocked(node *glyphCacheNode) {
	if c.head == node {
		return
	}
	if node.prev != nil {
		node.prev.next = node.next
	}
	if node.next != nil {
		node.next.prev = node.prev
	} else {
		c.tail = node.prev
	}
	c.pushFrontLocked(node)
}

func (c *GlyphCache) evictTailLocked() {
	if c.tail == nil {
		return
	}
	old := c.tail
	if old.prev != nil {
		old.prev.next = nil
	} else {
		c.head = nil
	}
	c.tail = old.prev
	old.prev = nil
	old.next = nil
	c.currentBytes -= old.bytes
	if c.currentBytes < 0 {
		c.currentBytes = 0
	}
	delete(c.items, old.key)
}

type glyphCacheState struct {
	faceID             uint64
	sizeGen            uint64
	decoderGen         uint64
	sysGensInitialized bool
	lastSysRendererGen uint64
	lastSysDecoderGen  uint64
	lastSysRenderer    api.GlyphRenderer
	lastSysRasterizer  api.Rasterizer
	lastSysDecoder     api.ImageDecoder
	glyphCache         *GlyphCache
}

func (f *Face) initGlyphCache() {
	f.faceID = nextGlyphCacheFaceID.Add(1)
	f.sizeGen = 1
	f.decoderGen = 1
	f.glyphCache = NewGlyphCache(DefaultGlyphCacheCapacity)
	f.syncSystemGenerationsLocked()
}

func (f *Face) ensureFaceIDLocked() {
	if f.faceID == 0 {
		f.faceID = nextGlyphCacheFaceID.Add(1)
	}
	if f.sizeGen == 0 {
		f.sizeGen = 1
	}
	if f.decoderGen == 0 {
		f.decoderGen = 1
	}
}

func (f *Face) bumpSizeGenLocked() {
	f.sizeGen++
}

// SizeGeneration returns the face's current size/state generation counter.
// It increments whenever pixel sizes, variation coordinates, or glyph renderer
// state changes.
func (f *Face) SizeGeneration() uint64 {
	if f == nil {
		return 0
	}
	f.mu.Lock()
	f.syncSystemGenerationsLocked()
	gen := f.sizeGen
	f.mu.Unlock()
	return gen
}

// EnableGlyphCache replaces the face's glyph cache with a new bounded LRU
// cache of the given capacity. A capacity <= 0 disables caching.
func (f *Face) EnableGlyphCache(capacity int) {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if capacity <= 0 {
		f.glyphCache = nil
		return
	}
	f.ensureFaceIDLocked()
	f.syncSystemGenerationsLocked()
	f.glyphCache = NewGlyphCache(capacity)
}

// DisableGlyphCache disables glyph caching on this face.
func (f *Face) DisableGlyphCache() {
	if f == nil {
		return
	}
	f.mu.Lock()
	f.glyphCache = nil
	f.mu.Unlock()
}

// SetGlyphCache installs a custom or shared GlyphCache on this face. Passing
// nil disables caching.
func (f *Face) SetGlyphCache(c *GlyphCache) {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if c != nil {
		f.ensureFaceIDLocked()
		f.syncSystemGenerationsLocked()
	}
	f.glyphCache = c
}

// GlyphCache returns the face's active GlyphCache, or nil when caching is
// disabled.
func (f *Face) GlyphCache() *GlyphCache {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	c := f.glyphCache
	f.mu.Unlock()
	return c
}

// ClearGlyphCache invalidates cached glyph entries for this face.
func (f *Face) ClearGlyphCache() {
	if f == nil {
		return
	}
	f.mu.Lock()
	f.bumpSizeGenLocked()
	f.decoderGen++
	if f.glyphCache != nil {
		f.glyphCache.Clear()
	}
	f.mu.Unlock()
}

func (f *Face) applySystemGenerationPairLocked(rGen, dGen uint64) {
	if !f.sysGensInitialized {
		f.lastSysRendererGen = rGen
		f.lastSysDecoderGen = dGen
		f.sysGensInitialized = true
		return
	}
	if rGen != f.lastSysRendererGen {
		f.sizeGen++
		f.loadedMetrics = nil
		f.lastSysRendererGen = rGen
	}
	if dGen != f.lastSysDecoderGen {
		f.decoderGen++
		f.lastSysDecoderGen = dGen
	}
}

func (f *Face) snapshotSystemServicesLocked() (api.GlyphRenderer, api.Rasterizer, api.ImageDecoder) {
	var sysRenderer api.GlyphRenderer
	var sysRasterizer api.Rasterizer
	var sysDecoder api.ImageDecoder
	if f.sys != nil {
		if snapSys, ok := f.sys.(systemStateSnapshots); ok {
			var rGen, dGen uint64
			sysRenderer, sysRasterizer, rGen = snapSys.RendererState()
			sysDecoder, dGen = snapSys.ImageDecoderState()
			f.applySystemGenerationPairLocked(rGen, dGen)
		} else if genSys, ok := f.sys.(systemStateGenerations); ok {
			f.applySystemGenerationPairLocked(genSys.RendererGeneration(), genSys.ImageDecoderGeneration())
			sysRenderer = api.GetGlyphRenderer(f.sys)
			sysRasterizer = f.sys.Rasterizer()
			sysDecoder = f.sys.GetImageDecoder()
		} else {
			sysRenderer = api.GetGlyphRenderer(f.sys)
			sysRasterizer = f.sys.Rasterizer()
			sysDecoder = f.sys.GetImageDecoder()
			if !f.sysGensInitialized {
				f.lastSysRenderer = sysRenderer
				f.lastSysRasterizer = sysRasterizer
				f.lastSysDecoder = sysDecoder
				f.sysGensInitialized = true
			} else {
				if !sameCacheIdentity(sysRenderer, f.lastSysRenderer) || !sameCacheIdentity(sysRasterizer, f.lastSysRasterizer) {
					f.sizeGen++
					f.loadedMetrics = nil
					f.lastSysRenderer = sysRenderer
					f.lastSysRasterizer = sysRasterizer
				}
				if !sameCacheIdentity(sysDecoder, f.lastSysDecoder) {
					f.decoderGen++
					f.lastSysDecoder = sysDecoder
				}
			}
		}
	}
	if f.glyphRenderer != nil {
		return f.glyphRenderer, sysRasterizer, sysDecoder
	}
	return sysRenderer, sysRasterizer, sysDecoder
}

func (f *Face) syncSystemGenerationsLocked() {
	if f.sys == nil {
		return
	}
	if genSys, ok := f.sys.(systemStateGenerations); ok {
		f.applySystemGenerationPairLocked(genSys.RendererGeneration(), genSys.ImageDecoderGeneration())
		return
	}

	curRenderer := api.GetGlyphRenderer(f.sys)
	curRasterizer := f.sys.Rasterizer()
	curDecoder := f.sys.GetImageDecoder()
	if !f.sysGensInitialized {
		f.lastSysRenderer = curRenderer
		f.lastSysRasterizer = curRasterizer
		f.lastSysDecoder = curDecoder
		f.sysGensInitialized = true
		return
	}
	if !sameCacheIdentity(curRenderer, f.lastSysRenderer) || !sameCacheIdentity(curRasterizer, f.lastSysRasterizer) {
		f.sizeGen++
		f.loadedMetrics = nil
		f.lastSysRenderer = curRenderer
		f.lastSysRasterizer = curRasterizer
	}
	if !sameCacheIdentity(curDecoder, f.lastSysDecoder) {
		f.decoderGen++
		f.lastSysDecoder = curDecoder
	}
}

func sameCacheIdentity(a, b any) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	va := reflect.ValueOf(a)
	vb := reflect.ValueOf(b)
	if va.Type() != vb.Type() || !va.Comparable() || !vb.Comparable() {
		return false
	}
	return a == b
}

func (f *Face) glyphCacheKeyLocked(glyphIndex int, loadFlags int, subpixelX26, subpixelY26 int32, renderer api.GlyphRenderer) (glyphCacheKey, bool) {
	return f.glyphCacheKeySyncedLocked(glyphIndex, loadFlags, subpixelX26, subpixelY26, renderer, false)
}

func (f *Face) glyphCacheKeySyncedLocked(glyphIndex int, loadFlags int, subpixelX26, subpixelY26 int32, renderer api.GlyphRenderer, alreadySynced bool) (glyphCacheKey, bool) {
	if f.glyphCache == nil {
		return glyphCacheKey{}, false
	}
	f.ensureFaceIDLocked()
	if !alreadySynced {
		f.syncSystemGenerationsLocked()
	}

	var profile api.RenderProfile
	var subpixelPos bool
	if renderer != nil {
		profile = renderer.Profile()
		subpixelPos = renderer.SupportsSubpixelPositioning()
	}

	var decGen uint64
	if loadFlags&(api.LoadNoBitmap|api.LoadNoScale) == 0 && (f.sbix != nil || (f.cblc != nil && f.cbdt != nil)) {
		decGen = f.decoderGen
	}

	return glyphCacheKey{
		faceID:        f.faceID,
		sizeGen:       f.sizeGen,
		decoderGen:    decGen,
		glyphIndex:    glyphIndex,
		loadFlags:     loadFlags,
		renderProfile: profile,
		subpixelPos:   subpixelPos,
		subpixelX26:   subpixelX26,
		subpixelY26:   subpixelY26,
	}, true
}

func (f *Face) lookupCachedGlyphLocked(key glyphCacheKey, glyphIndex int, loadFlags int) (*GlyphSlot, bool) {
	entry, ok := f.glyphCache.get(key)
	if !ok {
		return nil, false
	}
	slot := cloneCachedEntryToSlot(entry)
	if slot.hasMetrics && loadFlags&api.LoadNoScale == 0 {
		f.rememberLoadedMetrics(glyphIndex, slot.metrics)
	}
	f.glyphSlotEntry = entry
	f.glyphSlot = nil
	return slot, true
}

func (f *Face) finishLoadGlyphLocked(key glyphCacheKey, useCache bool, glyphIndex int, loadFlags int, slot *GlyphSlot) *GlyphSlot {
	if slot.hasMetrics && loadFlags&api.LoadNoScale == 0 {
		f.rememberLoadedMetrics(glyphIndex, slot.metrics)
	}
	if entry, ok := newCachedGlyphEntry(slot); ok {
		if useCache && f.glyphCache != nil {
			f.glyphCache.put(key, entry)
		}
		f.glyphSlotEntry = entry
		f.glyphSlot = nil
	} else {
		f.glyphSlotEntry = nil
		f.glyphSlot = cloneGlyphSlot(slot)
	}
	return slot
}

func cloneGlyphSlot(src *GlyphSlot) *GlyphSlot {
	if src == nil {
		return nil
	}
	dst := &GlyphSlot{
		bitmap:         src.bitmap,
		metrics:        src.metrics,
		hasMetrics:     src.hasMetrics,
		slotMetrics:    src.slotMetrics,
		hasSlotMetrics: src.hasSlotMetrics,
	}
	if src.outline != nil {
		cloneOutlineInto(&dst.inlineOutline, src.outline)
		dst.outline = &dst.inlineOutline
	}
	if cb, ok := src.bitmap.(*core.Bitmap); ok {
		dst.bitmap = cloneBitmapExact(cb)
	}
	if src.image != nil {
		dst.image = cloneImageExact(src.image)
	}
	return dst
}

func newCachedGlyphEntry(slot *GlyphSlot) (*cachedGlyphEntry, bool) {
	if slot == nil {
		return nil, false
	}
	var bitmapCopy *core.Bitmap
	if slot.bitmap != nil {
		cb, ok := slot.bitmap.(*core.Bitmap)
		if !ok {
			// Avoid caching custom api.Bitmap implementations we cannot
			// deep-copy without changing their concrete type.
			return nil, false
		}
		bitmapCopy = cloneBitmapExact(cb)
	}
	return &cachedGlyphEntry{
		outline:        cloneOutlineExact(slot.outline),
		bitmap:         bitmapCopy,
		image:          cloneImageExact(slot.image),
		metrics:        slot.metrics,
		hasMetrics:     slot.hasMetrics,
		slotMetrics:    slot.slotMetrics,
		hasSlotMetrics: slot.hasSlotMetrics,
	}, true
}

func cloneCachedEntryToSlot(entry *cachedGlyphEntry) *GlyphSlot {
	slot := &GlyphSlot{
		metrics:        entry.metrics,
		hasMetrics:     entry.hasMetrics,
		slotMetrics:    entry.slotMetrics,
		hasSlotMetrics: entry.hasSlotMetrics,
	}
	if entry.outline != nil {
		cloneOutlineInto(&slot.inlineOutline, entry.outline)
		slot.outline = &slot.inlineOutline
	}
	if entry.bitmap != nil {
		slot.bitmap = cloneBitmapExact(entry.bitmap)
	}
	if entry.image != nil {
		slot.image = cloneImageExact(entry.image)
	}
	return slot
}

func cloneOutlineInto(dst, src *core.Outline) {
	dst.Flags = src.Flags
	if len(src.Points) > 0 {
		pts := make([]api.Vector, len(src.Points))
		copy(pts, src.Points)
		dst.Points = pts
	}
	if len(src.Tags) > 0 {
		tags := make([]byte, len(src.Tags))
		copy(tags, src.Tags)
		dst.Tags = tags
	}
	if len(src.Contours) > 0 {
		contours := make([]int, len(src.Contours))
		copy(contours, src.Contours)
		dst.Contours = contours
	}
}

func cloneOutlineExact(src *core.Outline) *core.Outline {
	if src == nil {
		return nil
	}
	dst := &core.Outline{}
	cloneOutlineInto(dst, src)
	return dst
}

func cloneBitmapExact(src *core.Bitmap) *core.Bitmap {
	if src == nil {
		return nil
	}
	return src.Clone()
}

func cloneImageExact(src *api.Image) *api.Image {
	if src == nil {
		return nil
	}
	var pixels []byte
	if len(src.Pixels) > 0 {
		pixels = make([]byte, len(src.Pixels))
		copy(pixels, src.Pixels)
	}
	return &api.Image{
		Width:  src.Width,
		Height: src.Height,
		Pixels: pixels,
	}
}
