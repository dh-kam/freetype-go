package core

import (
	"sync"
	"sync/atomic"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/math"
)

// System implements api.FreetypeSystem interface.
type System struct {
	mu              sync.RWMutex
	mathEngine      api.MathEngine
	rasterizer      api.Rasterizer
	hinter          api.Hinter
	glyphRenderer   api.GlyphRenderer
	imageDecoder    api.ImageDecoder
	imageDecoderGen atomic.Uint64
	rendererGen     atomic.Uint64
}

// NewSystem creates and returns a new instance of FreetypeSystem.
func NewSystem() api.FreetypeSystem {
	return NewSystemWithServices(nil, nil, nil)
}

// NewSystemWithServices creates a System with optional module services.
func NewSystemWithServices(mathEngine api.MathEngine, rasterizer api.Rasterizer, hinter api.Hinter) *System {
	if mathEngine == nil {
		mathEngine = math.NewMathEngine()
	}
	return &System{
		mathEngine: mathEngine,
		rasterizer: rasterizer,
		hinter:     hinter,
	}
}

func (s *System) SetImageDecoder(dec api.ImageDecoder) {
	s.mu.Lock()
	s.imageDecoder = dec
	s.mu.Unlock()
	s.imageDecoderGen.Add(1)
}

func (s *System) GetImageDecoder() api.ImageDecoder {
	s.mu.RLock()
	dec := s.imageDecoder
	s.mu.RUnlock()
	return dec
}

// ImageDecoderGeneration returns a monotonically increasing counter bumped
// whenever SetImageDecoder is called.
func (s *System) ImageDecoderGeneration() uint64 {
	return s.imageDecoderGen.Load()
}

// Math returns the math engine.
func (s *System) Math() api.MathEngine {
	s.mu.RLock()
	m := s.mathEngine
	s.mu.RUnlock()
	return m
}

// SetRasterizer installs the rasterizer service returned through FreetypeSystem.
func (s *System) SetRasterizer(r api.Rasterizer) {
	s.mu.Lock()
	s.rasterizer = r
	s.mu.Unlock()
	s.rendererGen.Add(1)
}

// Rasterizer returns the configured rasterizer service.
func (s *System) Rasterizer() api.Rasterizer {
	s.mu.RLock()
	r := s.rasterizer
	s.mu.RUnlock()
	return r
}

// SetHinter installs the hinter service returned through FreetypeSystem.
func (s *System) SetHinter(h api.Hinter) {
	s.mu.Lock()
	s.hinter = h
	s.mu.Unlock()
	s.rendererGen.Add(1)
}

// Hinter returns the configured hinter service.
func (s *System) Hinter() api.Hinter {
	s.mu.RLock()
	h := s.hinter
	s.mu.RUnlock()
	return h
}

// SetGlyphRenderer installs a polymorphic GlyphRenderer strategy on the system.
func (s *System) SetGlyphRenderer(r api.GlyphRenderer) {
	s.mu.Lock()
	s.glyphRenderer = r
	s.mu.Unlock()
	s.rendererGen.Add(1)
}

// GlyphRenderer returns the configured polymorphic GlyphRenderer strategy, if any.
func (s *System) GlyphRenderer() api.GlyphRenderer {
	s.mu.RLock()
	r := s.glyphRenderer
	s.mu.RUnlock()
	return r
}

// RendererGeneration returns a monotonically increasing counter bumped
// whenever SetGlyphRenderer, SetRasterizer, or SetHinter is called.
func (s *System) RendererGeneration() uint64 {
	return s.rendererGen.Load()
}
