package api_test

import (
	"math"
	"testing"

	"github.com/dh-kam/freetype-go/api"
)

func TestConfigPresetsAreValid(t *testing.T) {
	def := api.DefaultConfig()
	ft := api.FreeTypeConfig()
	c2d := api.Canvas2DConfig()

	if def != ft {
		t.Fatalf("DefaultConfig() = %+v, want FreeTypeConfig() = %+v", def, ft)
	}
	if err := ft.Validate(); err != nil {
		t.Fatalf("FreeTypeConfig().Validate() = %v, want nil", err)
	}
	if err := c2d.Validate(); err != nil {
		t.Fatalf("Canvas2DConfig().Validate() = %v, want nil", err)
	}

	if ft.Profile != api.RenderProfileFreeType {
		t.Fatalf("FreeTypeConfig().Profile = %q, want %q", ft.Profile, api.RenderProfileFreeType)
	}
	if !ft.Raster.FreeTypeFillRule || !ft.Raster.OverlapRender || ft.Raster.LCDFilter != api.LCD_FILTER_DEFAULT {
		t.Fatalf("unexpected FreeType raster defaults: %+v", ft.Raster)
	}
	if ft.Hinting.Mode != api.HintingNative || ft.Hinting.SubpixelPositioning {
		t.Fatalf("unexpected FreeType hinting defaults: %+v", ft.Hinting)
	}
	if !ft.Cache.Enabled || ft.Cache.GlyphCapacity != api.DefaultGlyphCacheCapacity {
		t.Fatalf("unexpected FreeType cache defaults: %+v", ft.Cache)
	}
	if !ft.Drivers.EnableSFNT || !ft.Drivers.EnableType1 || !ft.Drivers.EnableBitmap || !ft.Drivers.AutoDecodeWOFF {
		t.Fatalf("unexpected FreeType driver defaults: %+v", ft.Drivers)
	}

	if c2d.Profile != api.RenderProfileCanvas2D {
		t.Fatalf("Canvas2DConfig().Profile = %q, want %q", c2d.Profile, api.RenderProfileCanvas2D)
	}
	if c2d.Hinting.Mode != api.HintingLight {
		t.Fatalf("Canvas2DConfig().Hinting.Mode = %q, want %q", c2d.Hinting.Mode, api.HintingLight)
	}
	if !c2d.Raster.FreeTypeFillRule || !c2d.Raster.OverlapRender {
		t.Fatalf("unexpected Canvas2D raster defaults: %+v", c2d.Raster)
	}
}

func TestConfigNormalizedHandlesZeroAndPartialConfigs(t *testing.T) {
	if got, want := (api.Config{}).Normalized(), api.DefaultConfig(); got != want {
		t.Fatalf("Config{}.Normalized() = %+v, want %+v", got, want)
	}
	if err := (api.Config{}).Normalized().Validate(); err != nil {
		t.Fatalf("Config{}.Normalized().Validate() = %v, want nil", err)
	}

	if got, want := (api.Config{Profile: api.RenderProfileCanvas2D}).Normalized(), api.Canvas2DConfig(); got != want {
		t.Fatalf("Canvas2D profile-only Normalized() = %+v, want %+v", got, want)
	}
	if got, want := (api.Config{Profile: api.RenderProfileFreeType}).Normalized(), api.FreeTypeConfig(); got != want {
		t.Fatalf("FreeType profile-only Normalized() = %+v, want %+v", got, want)
	}

	customOnly := (api.Config{Profile: " custom-profile "}).Normalized()
	if customOnly.Profile != "custom-profile" {
		t.Fatalf("custom profile = %q, want %q", customOnly.Profile, "custom-profile")
	}
	if !customOnly.Drivers.EnableSFNT || !customOnly.Cache.Enabled || !customOnly.Raster.OverlapRender {
		t.Fatalf("custom profile-only did not expand defaults: %+v", customOnly)
	}
	if err := customOnly.Validate(); err != nil {
		t.Fatalf("custom profile-only Validate() = %v, want nil", err)
	}

	// Explicit false overrides on top of presets must be preserved.
	explicit := api.DefaultConfig()
	explicit.Raster.OverlapRender = false
	explicit.Raster.FreeTypeFillRule = false
	explicit.Cache.Enabled = false
	explicit.Drivers = api.DriversConfig{}
	norm := explicit.Normalized()
	if norm.Raster.OverlapRender || norm.Raster.FreeTypeFillRule || norm.Cache.Enabled || norm.Drivers.EnableSFNT {
		t.Fatalf("Normalized() clobbered explicit false fields: %+v", norm)
	}
	if err := norm.Validate(); err != nil {
		t.Fatalf("explicitly disabled config Validate() = %v, want nil", err)
	}

	// Defaulting missing gamma exponent, hinting mode, and cache capacity when enabled.
	partial := api.DefaultConfig()
	partial.Profile = api.RenderProfileCanvas2D
	partial.Hinting.Mode = ""
	partial.Hinting.SubpixelPhases = 0
	partial.Cache.Enabled = true
	partial.Cache.GlyphCapacity = 0
	partial.Raster.Gamma = api.GammaConfig{Enabled: true}
	normPartial := partial.Normalized()
	if normPartial.Hinting.Mode != api.HintingLight {
		t.Fatalf("Canvas2D unset hinting mode normalized to %q, want %q", normPartial.Hinting.Mode, api.HintingLight)
	}
	if normPartial.Hinting.SubpixelPhases != api.DefaultSubpixelPhases {
		t.Fatalf("subpixel phases normalized to %d, want %d", normPartial.Hinting.SubpixelPhases, api.DefaultSubpixelPhases)
	}
	if normPartial.Cache.GlyphCapacity != api.DefaultGlyphCacheCapacity {
		t.Fatalf("cache capacity normalized to %d, want %d", normPartial.Cache.GlyphCapacity, api.DefaultGlyphCacheCapacity)
	}
	if normPartial.Raster.Gamma.Exponent != api.DefaultGammaExponent {
		t.Fatalf("gamma exponent normalized to %v, want %v", normPartial.Raster.Gamma.Exponent, api.DefaultGammaExponent)
	}
	if err := normPartial.Validate(); err != nil {
		t.Fatalf("normPartial.Validate() = %v, want nil", err)
	}

	// Partial zero-Profile literal (e.g. setting only Hinting.Mode) must not
	// silently disable all font drivers or raster/cache defaults.
	hintingOnly := (api.Config{
		Hinting: api.HintingConfig{Mode: api.HintingNone},
	}).Normalized()
	if hintingOnly.Profile != api.RenderProfileFreeType {
		t.Fatalf("hintingOnly.Profile = %q, want %q", hintingOnly.Profile, api.RenderProfileFreeType)
	}
	if hintingOnly.Hinting.Mode != api.HintingNone {
		t.Fatalf("hintingOnly.Hinting.Mode = %q, want %q", hintingOnly.Hinting.Mode, api.HintingNone)
	}
	if !hintingOnly.Drivers.EnableSFNT || !hintingOnly.Drivers.EnableType1 || !hintingOnly.Drivers.AutoDecodeWOFF {
		t.Fatalf("hintingOnly did not inherit default drivers: %+v", hintingOnly.Drivers)
	}
	if !hintingOnly.Cache.Enabled || hintingOnly.Cache.GlyphCapacity != api.DefaultGlyphCacheCapacity {
		t.Fatalf("hintingOnly did not inherit default cache: %+v", hintingOnly.Cache)
	}
	if err := hintingOnly.Validate(); err != nil {
		t.Fatalf("hintingOnly.Validate() = %v, want nil", err)
	}
}

func TestConfigOptions(t *testing.T) {
	gamma := api.GammaConfig{
		Enabled:        true,
		Exponent:       2.0,
		Contrast:       0.5,
		ForegroundLuma: 32,
	}
	drivers := api.DriversConfig{
		EnableSFNT:     true,
		EnableType1:    false,
		EnableBitmap:   false,
		AutoDecodeWOFF: false,
	}

	cfg := api.NewConfig(
		api.WithProfile(api.RenderProfileCanvas2D),
		api.WithHintingMode(api.HintingLight),
		api.WithSubpixelPositioning(true, 4),
		api.WithFreeTypeFillRule(false),
		api.WithOverlapRender(false),
		api.WithLCDFilter(api.LCD_FILTER_LIGHT),
		api.WithGamma(gamma),
		api.WithGlyphCache(true, 64),
		api.WithDrivers(drivers),
		api.WithAutoDecodeWOFF(true),
		nil,
	)

	if err := cfg.Validate(); err != nil {
		t.Fatalf("NewConfig(...).Validate() = %v, want nil", err)
	}
	if cfg.Profile != api.RenderProfileCanvas2D ||
		cfg.Hinting.Mode != api.HintingLight ||
		!cfg.Hinting.SubpixelPositioning ||
		cfg.Hinting.SubpixelPhases != 4 ||
		cfg.Raster.FreeTypeFillRule ||
		cfg.Raster.OverlapRender ||
		cfg.Raster.LCDFilter != api.LCD_FILTER_LIGHT ||
		cfg.Raster.Gamma != gamma ||
		!cfg.Cache.Enabled ||
		cfg.Cache.GlyphCapacity != 64 ||
		!cfg.Drivers.EnableSFNT ||
		cfg.Drivers.EnableType1 ||
		!cfg.Drivers.AutoDecodeWOFF {
		t.Fatalf("unexpected configured options: %+v", cfg)
	}
}

func TestConfigValidateRejectsInvalidValues(t *testing.T) {
	tests := []struct {
		name string
		cfg  api.Config
	}{
		{
			name: "zero unnormalized empty profile",
			cfg:  api.Config{},
		},
		{
			name: "whitespace profile after normalization",
			cfg:  (api.Config{Profile: "   "}).Normalized(),
		},
		{
			name: "whitespace profile on preset after normalization",
			cfg: func() api.Config {
				c := api.DefaultConfig()
				c.Profile = " \t "
				return c.Normalized()
			}(),
		},
		{
			name: "negative cache capacity",
			cfg:  api.NewConfig(api.WithGlyphCache(true, -1)).Normalized(),
		},
		{
			name: "negative cache capacity when disabled",
			cfg:  api.NewConfig(api.WithGlyphCache(false, -5)).Normalized(),
		},
		{
			name: "zero cache capacity when enabled without normalization",
			cfg:  api.NewConfig(api.WithGlyphCache(true, 0)),
		},
		{
			name: "invalid negative LCD filter",
			cfg:  api.NewConfig(api.WithLCDFilter(-1)).Normalized(),
		},
		{
			name: "invalid unknown LCD filter",
			cfg:  api.NewConfig(api.WithLCDFilter(99)).Normalized(),
		},
		{
			name: "invalid hinting mode",
			cfg:  api.NewConfig(api.WithHintingMode("bogus")).Normalized(),
		},
		{
			name: "whitespace hinting mode after normalization",
			cfg:  api.NewConfig(api.WithHintingMode("   ")).Normalized(),
		},
		{
			name: "negative subpixel phases",
			cfg:  api.NewConfig(api.WithSubpixelPositioning(true, -2)).Normalized(),
		},
		{
			name: "excessive subpixel phases",
			cfg:  api.NewConfig(api.WithSubpixelPositioning(true, 65)).Normalized(),
		},
		{
			name: "zero subpixel phases when enabled without normalization",
			cfg:  api.NewConfig(api.WithSubpixelPositioning(true, 0)),
		},
		{
			name: "negative gamma exponent",
			cfg:  api.NewConfig(api.WithGamma(api.GammaConfig{Enabled: true, Exponent: -1.0})).Normalized(),
		},
		{
			name: "zero gamma exponent when enabled without normalization",
			cfg:  api.NewConfig(api.WithGamma(api.GammaConfig{Enabled: true, Exponent: 0})),
		},
		{
			name: "tiny positive gamma exponent below 1/64 when enabled",
			cfg:  api.NewConfig(api.WithGamma(api.GammaConfig{Enabled: true, Exponent: 1e-6})).Normalized(),
		},
		{
			name: "NaN gamma exponent",
			cfg:  api.NewConfig(api.WithGamma(api.GammaConfig{Enabled: true, Exponent: math.NaN()})).Normalized(),
		},
		{
			name: "Inf gamma exponent",
			cfg:  api.NewConfig(api.WithGamma(api.GammaConfig{Enabled: true, Exponent: math.Inf(1)})).Normalized(),
		},
		{
			name: "excessive gamma exponent",
			cfg:  api.NewConfig(api.WithGamma(api.GammaConfig{Enabled: true, Exponent: 11.0})).Normalized(),
		},
		{
			name: "negative gamma contrast",
			cfg:  api.NewConfig(api.WithGamma(api.GammaConfig{Contrast: -0.1})).Normalized(),
		},
		{
			name: "contrast above 1",
			cfg:  api.NewConfig(api.WithGamma(api.GammaConfig{Contrast: 1.1})).Normalized(),
		},
		{
			name: "NaN gamma contrast",
			cfg:  api.NewConfig(api.WithGamma(api.GammaConfig{Contrast: math.NaN()})).Normalized(),
		},
		{
			name: "negative stem darken X",
			cfg:  api.Canvas2DConfig().With(api.WithStemDarkening(-0.1, 0)).Normalized(),
		},
		{
			name: "excessive stem darken Y",
			cfg:  api.Canvas2DConfig().With(api.WithStemDarkening(0, 2.5)).Normalized(),
		},
		{
			name: "NaN stem darken X",
			cfg:  api.Canvas2DConfig().With(api.WithStemDarkening(math.NaN(), 0)).Normalized(),
		},
		{
			name: "Inf stem darken Y",
			cfg:  api.Canvas2DConfig().With(api.WithStemDarkening(0, math.Inf(1))).Normalized(),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.cfg.Validate()
			if err == nil {
				t.Fatalf("Validate() = nil, want error for config %+v", tc.cfg)
			}
			if got := api.ErrorToCode(err); got != api.FT_Err_Invalid_Argument {
				t.Fatalf("ErrorToCode(%v) = %v, want FT_Err_Invalid_Argument", err, got)
			}
		})
	}
}

func TestCanvas2DMacOSConfigValidAndConfigured(t *testing.T) {
	cfg := api.Canvas2DMacOSConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Canvas2DMacOSConfig().Validate() = %v", err)
	}
	if cfg.Profile != api.RenderProfileCanvas2D {
		t.Fatalf("Profile = %q, want canvas2d", cfg.Profile)
	}
	if cfg.Hinting.Mode != api.HintingNone {
		t.Fatalf("Hinting.Mode = %q, want none", cfg.Hinting.Mode)
	}
	if !cfg.Hinting.SubpixelPositioning {
		t.Fatal("SubpixelPositioning = false, want true")
	}
	if cfg.Raster.StemDarkenX <= 0 || cfg.Raster.StemDarkenY <= 0 {
		t.Fatalf("expected positive stem darkening, got (%v, %v)", cfg.Raster.StemDarkenX, cfg.Raster.StemDarkenY)
	}
}
