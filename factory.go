package freetype

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/dh-kam/freetype-go/api"
)

var (
	// ErrNilFactory is returned when a method is invoked on a nil Factory.
	ErrNilFactory = errors.New("freetype: nil factory")
	// ErrInvalidProfile is returned when a render profile name is empty or whitespace.
	ErrInvalidProfile = errors.New("freetype: invalid render profile")
	// ErrNilBuilder is returned when a nil EngineBuilder is registered.
	ErrNilBuilder = errors.New("freetype: nil engine builder")
	// ErrProfileExists is returned by Register when a profile is already registered.
	ErrProfileExists = errors.New("freetype: render profile already registered")
	// ErrProfileNotFound is returned when Create cannot find a registered profile.
	ErrProfileNotFound = errors.New("freetype: render profile not found")
)

// EngineBuilder constructs an Engine for a validated, normalized api.Config.
type EngineBuilder func(cfg api.Config) (Engine, error)

// Factory maps RenderProfile names to EngineBuilder constructors in a
// concurrency-safe manner.
type Factory struct {
	mu       sync.RWMutex
	builders map[api.RenderProfile]EngineBuilder
}

var (
	defaultFactoryOnce sync.Once
	defaultFactory     *Factory
)

// DefaultFactory returns the process-wide singleton Factory pre-populated with
// the built-in FreeType and Canvas2D profiles.
func DefaultFactory() *Factory {
	defaultFactoryOnce.Do(func() {
		defaultFactory = NewFactory()
	})
	return defaultFactory
}

// NewEmptyFactory creates a blank Factory with no registered profiles.
// It is useful for isolated tests or custom engine wiring.
func NewEmptyFactory() *Factory {
	return &Factory{
		builders: make(map[api.RenderProfile]EngineBuilder),
	}
}

// NewFactory creates a Factory pre-populated with the built-in
// api.RenderProfileFreeType and api.RenderProfileCanvas2D engine builders.
func NewFactory() *Factory {
	f := NewEmptyFactory()
	_ = f.Register(api.RenderProfileFreeType, newDefaultEngine)
	_ = f.Register(api.RenderProfileCanvas2D, newDefaultEngine)
	return f
}

// Register binds profile to builder. It returns an error if profile is empty,
// builder is nil, or profile is already registered (use Replace to overwrite).
func (f *Factory) Register(profile api.RenderProfile, builder EngineBuilder) error {
	if f == nil {
		return api.NewError(api.FT_Err_Invalid_Handle, ErrNilFactory)
	}
	name := api.RenderProfile(strings.TrimSpace(string(profile)))
	if name == "" {
		return api.NewError(api.FT_Err_Invalid_Argument, ErrInvalidProfile)
	}
	if builder == nil {
		return api.NewError(api.FT_Err_Invalid_Argument, ErrNilBuilder)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.builders == nil {
		f.builders = make(map[api.RenderProfile]EngineBuilder)
	}
	if _, exists := f.builders[name]; exists {
		return api.NewError(api.FT_Err_Invalid_Argument, fmt.Errorf("%w: %q", ErrProfileExists, name))
	}
	f.builders[name] = builder
	return nil
}

// Replace registers or overwrites the EngineBuilder associated with profile.
func (f *Factory) Replace(profile api.RenderProfile, builder EngineBuilder) error {
	if f == nil {
		return api.NewError(api.FT_Err_Invalid_Handle, ErrNilFactory)
	}
	name := api.RenderProfile(strings.TrimSpace(string(profile)))
	if name == "" {
		return api.NewError(api.FT_Err_Invalid_Argument, ErrInvalidProfile)
	}
	if builder == nil {
		return api.NewError(api.FT_Err_Invalid_Argument, ErrNilBuilder)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.builders == nil {
		f.builders = make(map[api.RenderProfile]EngineBuilder)
	}
	f.builders[name] = builder
	return nil
}

// Has reports whether profile is registered in f.
func (f *Factory) Has(profile api.RenderProfile) bool {
	if f == nil {
		return false
	}
	name := api.RenderProfile(strings.TrimSpace(string(profile)))
	if name == "" {
		return false
	}
	f.mu.RLock()
	_, ok := f.builders[name]
	f.mu.RUnlock()
	return ok
}

// Profiles returns a sorted, deterministic snapshot of registered profiles.
func (f *Factory) Profiles() []api.RenderProfile {
	if f == nil {
		return nil
	}
	f.mu.RLock()
	profiles := make([]api.RenderProfile, 0, len(f.builders))
	for p := range f.builders {
		profiles = append(profiles, p)
	}
	f.mu.RUnlock()

	sort.Slice(profiles, func(i, j int) bool {
		return profiles[i] < profiles[j]
	})
	return profiles
}

// Create normalizes and validates cfg, looks up the matching EngineBuilder for
// cfg.Profile, and constructs an Engine.
func (f *Factory) Create(cfg api.Config) (Engine, error) {
	if f == nil {
		return nil, api.NewError(api.FT_Err_Invalid_Handle, ErrNilFactory)
	}
	norm := cfg.Normalized()
	if err := norm.Validate(); err != nil {
		return nil, err
	}

	f.mu.RLock()
	builder, ok := f.builders[norm.Profile]
	f.mu.RUnlock()
	if !ok {
		return nil, api.NewError(api.FT_Err_Missing_Module, fmt.Errorf("%w: %q", ErrProfileNotFound, norm.Profile))
	}

	eng, err := builder(norm)
	if err != nil {
		return nil, err
	}
	if eng == nil {
		return nil, api.NewError(api.FT_Err_Invalid_Handle, fmt.Errorf("freetype: engine builder for profile %q returned nil engine", norm.Profile))
	}
	return eng, nil
}

// NewSystem constructs an Engine for cfg and returns its configured FreetypeSystem.
func (f *Factory) NewSystem(cfg api.Config) (api.FreetypeSystem, error) {
	eng, err := f.Create(cfg)
	if err != nil {
		return nil, err
	}
	return eng.System(), nil
}

// NewRenderer constructs an Engine for cfg and returns its configured GlyphRenderer.
func (f *Factory) NewRenderer(cfg api.Config) (api.GlyphRenderer, error) {
	eng, err := f.Create(cfg)
	if err != nil {
		return nil, err
	}
	return eng.Renderer(), nil
}
