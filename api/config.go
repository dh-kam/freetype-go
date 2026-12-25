package api

import (
	"fmt"
	"math"
	"strings"
)

const (
	// DefaultGlyphCacheCapacity is the default bounded per-face LRU glyph cache size.
	DefaultGlyphCacheCapacity = 256
	// DefaultSubpixelPhases is the default number of horizontal subpixel phases (1/4 px).
	DefaultSubpixelPhases = 4
	// DefaultGammaExponent is the default gamma exponent used when gamma correction is enabled.
	DefaultGammaExponent = 1.8

	maxSubpixelPhases = 64
	minGammaExponent  = 1.0 / 64.0
	maxGammaExponent  = 10.0
	maxStemDarkenPx   = 2.0
)

// HintingMode selects how glyph outlines are grid-fitted.
type HintingMode string

const (
	// HintingAuto selects heuristic automatic hinting.
	HintingAuto HintingMode = "auto"
	// HintingNative selects native font hinting (such as TrueType bytecode).
	HintingNative HintingMode = "native"
	// HintingLight selects vertical-only light hinting.
	HintingLight HintingMode = "light"
	// HintingNone disables outline hinting.
	HintingNone HintingMode = "none"
)

// IsValid reports whether m is a recognized HintingMode value.
func (m HintingMode) IsValid() bool {
	switch m {
	case HintingAuto, HintingNative, HintingLight, HintingNone:
		return true
	default:
		return false
	}
}

// GammaConfig configures optional gamma / stem-darkening coverage adjustment.
// Note: when used with the Canvas2D/Skia LUT renderer (raster.BuildSkiaMaskGammaLUT),
// Exponent is quantized to Skia's 2.6 fixed-point grid (floor(gamma*64)/64) and
// clamped to <= 3.984375 (255/64), while Contrast is quantized to 8-bit [0, 1].
type GammaConfig struct {
	Enabled        bool
	Exponent       float64
	Contrast       float64
	ForegroundLuma uint8
}

// RasterConfig configures outline rasterization behavior.
type RasterConfig struct {
	FreeTypeFillRule bool
	OverlapRender    bool
	LCDFilter        int
	Gamma            GammaConfig
	// StemDarkenX and StemDarkenY specify optional subpixel outline stem
	// darkening (total horizontal/vertical stroke thickening in pixels, [0, 2.0])
	// to approximate CoreGraphics/macOS font smoothing when desired.
	StemDarkenX float64
	StemDarkenY float64
}

// HintingConfig configures outline hinting and subpixel placement behavior.
type HintingConfig struct {
	Mode                HintingMode
	SubpixelPositioning bool
	SubpixelPhases      int
}

// CacheConfig configures bounded per-face glyph caching.
type CacheConfig struct {
	Enabled       bool
	GlyphCapacity int
}

// DriversConfig configures which font format drivers and container decoders are active.
type DriversConfig struct {
	EnableSFNT     bool
	EnableType1    bool
	EnableBitmap   bool
	AutoDecodeWOFF bool
}

// Config is the strongly-typed configuration for constructing a font engine.
type Config struct {
	Profile RenderProfile
	Raster  RasterConfig
	Hinting HintingConfig
	Cache   CacheConfig
	Drivers DriversConfig
}

// ConfigOption mutates a Config when passed to NewConfig or Config.With.
type ConfigOption func(*Config)

// DefaultConfig returns the default FreeType-compatible engine configuration.
func DefaultConfig() Config {
	return FreeTypeConfig()
}

// FreeTypeConfig returns the standard FreeType-compatible preset configuration.
func FreeTypeConfig() Config {
	return Config{
		Profile: RenderProfileFreeType,
		Raster: RasterConfig{
			FreeTypeFillRule: true,
			OverlapRender:    true,
			LCDFilter:        LCD_FILTER_DEFAULT,
		},
		Hinting: HintingConfig{
			Mode:                HintingNative,
			SubpixelPositioning: false,
			SubpixelPhases:      DefaultSubpixelPhases,
		},
		Cache: CacheConfig{
			Enabled:       true,
			GlyphCapacity: DefaultGlyphCacheCapacity,
		},
		Drivers: DriversConfig{
			EnableSFNT:     true,
			EnableType1:    true,
			EnableBitmap:   true,
			AutoDecodeWOFF: true,
		},
	}
}

// Canvas2DConfig returns the Linux Chromium/Skia Canvas2D-compatible preset configuration.
func Canvas2DConfig() Config {
	cfg := FreeTypeConfig()
	cfg.Profile = RenderProfileCanvas2D
	cfg.Raster.Gamma = GammaConfig{
		Enabled:        true,
		Exponent:       1.2,
		Contrast:       0.2,
		ForegroundLuma: 0,
	}
	cfg.Hinting.Mode = HintingLight
	cfg.Hinting.SubpixelPositioning = false
	cfg.Hinting.SubpixelPhases = DefaultSubpixelPhases
	return cfg
}

// Canvas2DMacOSConfig returns a Canvas2D preset tuned to approximate macOS
// Safari/CoreGraphics rendering: unhinted geometry, subpixel positioning,
// subtle horizontal-biased stem darkening, and a darkened coverage LUT.
func Canvas2DMacOSConfig() Config {
	cfg := Canvas2DConfig()
	cfg.Hinting.Mode = HintingNone
	cfg.Hinting.SubpixelPositioning = true
	cfg.Raster.Gamma = GammaConfig{
		Enabled:        true,
		Exponent:       0.85,
		Contrast:       0.25,
		ForegroundLuma: 0,
	}
	cfg.Raster.StemDarkenX = 0.14
	cfg.Raster.StemDarkenY = 0.07
	return cfg
}

// NewConfig constructs a Config starting from DefaultConfig and applying opts.
func NewConfig(opts ...ConfigOption) Config {
	return DefaultConfig().With(opts...)
}

// With returns a copy of c with opts applied in order.
func (c Config) With(opts ...ConfigOption) Config {
	for _, opt := range opts {
		if opt != nil {
			opt(&c)
		}
	}
	return c
}

// WithProfile sets the render profile.
func WithProfile(profile RenderProfile) ConfigOption {
	return func(c *Config) {
		c.Profile = profile
	}
}

// WithHintingMode sets the outline hinting mode.
func WithHintingMode(mode HintingMode) ConfigOption {
	return func(c *Config) {
		c.Hinting.Mode = mode
	}
}

// WithSubpixelPositioning configures horizontal subpixel positioning and phase count.
func WithSubpixelPositioning(enabled bool, phases int) ConfigOption {
	return func(c *Config) {
		c.Hinting.SubpixelPositioning = enabled
		c.Hinting.SubpixelPhases = phases
	}
}

// WithFreeTypeFillRule configures whether FreeType's non-zero fill coverage rule is used.
func WithFreeTypeFillRule(enabled bool) ConfigOption {
	return func(c *Config) {
		c.Raster.FreeTypeFillRule = enabled
	}
}

// WithOverlapRender configures whether oversampled overlap rendering is enabled.
func WithOverlapRender(enabled bool) ConfigOption {
	return func(c *Config) {
		c.Raster.OverlapRender = enabled
	}
}

// WithLCDFilter sets the LCD subpixel filter mode.
func WithLCDFilter(filter int) ConfigOption {
	return func(c *Config) {
		c.Raster.LCDFilter = filter
	}
}

// WithGamma sets the gamma correction configuration.
func WithGamma(gamma GammaConfig) ConfigOption {
	return func(c *Config) {
		c.Raster.Gamma = gamma
	}
}

// WithStemDarkening configures subpixel outline stem darkening in pixels.
func WithStemDarkening(xPx, yPx float64) ConfigOption {
	return func(c *Config) {
		c.Raster.StemDarkenX = xPx
		c.Raster.StemDarkenY = yPx
	}
}

// WithGlyphCache configures bounded per-face glyph caching.
func WithGlyphCache(enabled bool, capacity int) ConfigOption {
	return func(c *Config) {
		c.Cache.Enabled = enabled
		c.Cache.GlyphCapacity = capacity
	}
}

// WithDrivers replaces the font driver enablement configuration.
func WithDrivers(drivers DriversConfig) ConfigOption {
	return func(c *Config) {
		c.Drivers = drivers
	}
}

// WithAutoDecodeWOFF configures automatic WOFF/WOFF2 container decoding.
func WithAutoDecodeWOFF(enabled bool) ConfigOption {
	return func(c *Config) {
		c.Drivers.AutoDecodeWOFF = enabled
	}
}

// Normalized returns a copy of c with sensible defaults filled for unset fields.
// A zero-value Config{} normalizes to DefaultConfig(), a Config specifying only
// Profile expands from that profile's preset defaults, and a partial Config
// omitting Profile inherits default Raster/Cache/Drivers sections when those
// sub-structs are left at their zero value. Callers who want to explicitly
// disable drivers or raster features should start from DefaultConfig(),
// FreeTypeConfig(), Canvas2DConfig(), or NewConfig(...). Explicit invalid
// values (such as negative capacities, whitespace-only profiles, or unknown
// modes) are preserved so Validate reports them clearly.
func (c Config) Normalized() Config {
	if c == (Config{}) {
		return DefaultConfig()
	}

	rawProfile := string(c.Profile)
	trimmedProfile := RenderProfile(strings.TrimSpace(rawProfile))

	// When only Profile is provided, expand from the matching preset defaults.
	if c.Raster == (RasterConfig{}) &&
		c.Hinting == (HintingConfig{}) &&
		c.Cache == (CacheConfig{}) &&
		c.Drivers == (DriversConfig{}) {
		if rawProfile != "" && trimmedProfile == "" {
			// Explicitly supplied whitespace-only profile: keep empty so Validate rejects it.
			c.Profile = ""
			return c
		}
		switch trimmedProfile {
		case RenderProfileCanvas2D:
			return Canvas2DConfig()
		case RenderProfileFreeType:
			return FreeTypeConfig()
		default:
			cfg := DefaultConfig()
			cfg.Profile = trimmedProfile
			return cfg
		}
	}

	if rawProfile == "" {
		defaults := DefaultConfig()
		c.Profile = defaults.Profile
		if c.Drivers == (DriversConfig{}) {
			c.Drivers = defaults.Drivers
		}
		if c.Raster == (RasterConfig{}) {
			c.Raster = defaults.Raster
		}
		if c.Cache == (CacheConfig{}) {
			c.Cache = defaults.Cache
		}
	} else {
		c.Profile = trimmedProfile
	}

	if c.Hinting.Mode == "" {
		if c.Profile == RenderProfileCanvas2D {
			c.Hinting.Mode = HintingLight
		} else {
			c.Hinting.Mode = HintingNative
		}
	} else {
		c.Hinting.Mode = HintingMode(strings.TrimSpace(string(c.Hinting.Mode)))
	}

	if c.Hinting.SubpixelPhases == 0 {
		c.Hinting.SubpixelPhases = DefaultSubpixelPhases
	}

	if c.Cache.Enabled && c.Cache.GlyphCapacity == 0 {
		c.Cache.GlyphCapacity = DefaultGlyphCacheCapacity
	}

	if c.Raster.Gamma.Enabled && c.Raster.Gamma.Exponent == 0 {
		c.Raster.Gamma.Exponent = DefaultGammaExponent
	}

	return c
}

// Validate checks c for invalid configuration values.
func (c Config) Validate() error {
	if strings.TrimSpace(string(c.Profile)) == "" {
		return NewError(FT_Err_Invalid_Argument, fmt.Errorf("config: render profile must not be empty"))
	}

	switch c.Raster.LCDFilter {
	case LCD_FILTER_DEFAULT, LCD_FILTER_LIGHT, LCD_FILTER_LEGACY, LCD_FILTER_NONE:
	default:
		return NewError(FT_Err_Invalid_Argument, fmt.Errorf("config: invalid LCD filter %d", c.Raster.LCDFilter))
	}

	if err := validateGammaConfig(c.Raster.Gamma); err != nil {
		return err
	}
	if err := validateStemDarken("stem darken X", c.Raster.StemDarkenX); err != nil {
		return err
	}
	if err := validateStemDarken("stem darken Y", c.Raster.StemDarkenY); err != nil {
		return err
	}

	if !c.Hinting.Mode.IsValid() {
		return NewError(FT_Err_Invalid_Argument, fmt.Errorf("config: invalid hinting mode %q", c.Hinting.Mode))
	}

	if c.Hinting.SubpixelPhases < 0 || c.Hinting.SubpixelPhases > maxSubpixelPhases {
		return NewError(FT_Err_Invalid_Argument, fmt.Errorf("config: subpixel phases %d out of range [0, %d]", c.Hinting.SubpixelPhases, maxSubpixelPhases))
	}
	if c.Hinting.SubpixelPositioning && c.Hinting.SubpixelPhases == 0 {
		return NewError(FT_Err_Invalid_Argument, fmt.Errorf("config: subpixel phases must be positive when subpixel positioning is enabled"))
	}

	if c.Cache.GlyphCapacity < 0 {
		return NewError(FT_Err_Invalid_Argument, fmt.Errorf("config: glyph cache capacity %d must not be negative", c.Cache.GlyphCapacity))
	}
	if c.Cache.Enabled && c.Cache.GlyphCapacity == 0 {
		return NewError(FT_Err_Invalid_Argument, fmt.Errorf("config: glyph cache capacity must be positive when cache is enabled"))
	}

	return nil
}

func validateStemDarken(name string, v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return NewError(FT_Err_Invalid_Argument, fmt.Errorf("config: %s must be finite", name))
	}
	if v < 0 || v > maxStemDarkenPx {
		return NewError(FT_Err_Invalid_Argument, fmt.Errorf("config: %s %v out of range [0, %v]", name, v, maxStemDarkenPx))
	}
	return nil
}

func validateGammaConfig(g GammaConfig) error {
	if math.IsNaN(g.Exponent) || math.IsInf(g.Exponent, 0) {
		return NewError(FT_Err_Invalid_Argument, fmt.Errorf("config: gamma exponent must be finite"))
	}
	if g.Exponent < 0 || g.Exponent > maxGammaExponent {
		return NewError(FT_Err_Invalid_Argument, fmt.Errorf("config: gamma exponent %v out of range [0, %v]", g.Exponent, maxGammaExponent))
	}
	if g.Enabled && g.Exponent < minGammaExponent {
		return NewError(FT_Err_Invalid_Argument, fmt.Errorf("config: gamma exponent %v must be at least %v when gamma is enabled", g.Exponent, minGammaExponent))
	}

	if math.IsNaN(g.Contrast) || math.IsInf(g.Contrast, 0) {
		return NewError(FT_Err_Invalid_Argument, fmt.Errorf("config: gamma contrast must be finite"))
	}
	if g.Contrast < 0 || g.Contrast > 1.0 {
		return NewError(FT_Err_Invalid_Argument, fmt.Errorf("config: gamma contrast %v out of range [0, 1]", g.Contrast))
	}
	return nil
}
