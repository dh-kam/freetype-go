package freetype

import (
	"fmt"
	"io"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/autofit"
	"github.com/dh-kam/freetype-go/bitmap"
	"github.com/dh-kam/freetype-go/core"
	"github.com/dh-kam/freetype-go/helper"
	"github.com/dh-kam/freetype-go/raster"
	"github.com/dh-kam/freetype-go/sfnt"
	"github.com/dh-kam/freetype-go/type1"
)

// Engine is a configured font engine instance bound to a specific render profile.
type Engine interface {
	Config() api.Config
	System() api.FreetypeSystem
	Library() *core.Library
	Renderer() api.GlyphRenderer
	LoadFace(stream api.Stream) (api.Face, error)
	LoadFaceIndex(stream api.Stream, faceIndex int) (api.Face, error)
	LoadFaceFromBytes(data []byte) (api.Face, error)
	LoadFaceFromFile(path string) (api.Face, error)
}

// New constructs an Engine for cfg using DefaultFactory().
func New(cfg api.Config) (Engine, error) {
	return DefaultFactory().Create(cfg)
}

// NewFreeType constructs an Engine configured with api.FreeTypeConfig().
func NewFreeType() (Engine, error) {
	return New(api.FreeTypeConfig())
}

// NewCanvas2D constructs an Engine configured with api.Canvas2DConfig().
func NewCanvas2D() (Engine, error) {
	return New(api.Canvas2DConfig())
}

// Register binds a custom RenderProfile to an EngineBuilder in DefaultFactory().
func Register(profile api.RenderProfile, builder EngineBuilder) error {
	return DefaultFactory().Register(profile, builder)
}

type defaultEngine struct {
	cfg        api.Config
	system     *core.System
	library    *core.Library
	renderer   api.GlyphRenderer
	sfntDriver api.Driver
}

var _ Engine = (*defaultEngine)(nil)

func newDefaultEngine(cfg api.Config) (Engine, error) {
	norm := cfg.Normalized()
	if err := norm.Validate(); err != nil {
		return nil, err
	}

	rast := raster.NewSmoothRasterizer()
	rast.SetFreeTypeFillRule(norm.Raster.FreeTypeFillRule)
	rast.SetOverlapRender(norm.Raster.OverlapRender)
	rast.SetLCDFilter(norm.Raster.LCDFilter)

	sys := core.NewSystemWithServices(nil, rast, nil)

	var (
		hinter   api.Hinter
		renderer api.GlyphRenderer
	)
	switch norm.Profile {
	case api.RenderProfileCanvas2D:
		if norm.Hinting.Mode == api.HintingAuto {
			hinter = autofit.NewAutoHinter(sys)
		}
		c2d := raster.NewCanvas2DRendererWithServices(nil, hinter)
		c2d.SetSubpixelPositioning(norm.Hinting.SubpixelPositioning)
		c2d.SetSubpixelPhases(norm.Hinting.SubpixelPhases)
		c2d.SetHintingEnabled(norm.Hinting.Mode != api.HintingNone)
		c2d.SetStemDarkening(norm.Raster.StemDarkenX, norm.Raster.StemDarkenY)
		if norm.Raster.Gamma.Enabled {
			lut := raster.BuildSkiaMaskGammaLUT(
				norm.Raster.Gamma.ForegroundLuma,
				norm.Raster.Gamma.Exponent,
				norm.Raster.Gamma.Contrast,
			)
			c2d.SetGammaLUT(&lut)
		} else {
			c2d.SetGammaLUT(nil)
		}
		renderer = c2d
	default:
		switch norm.Hinting.Mode {
		case api.HintingLight:
			hinter = autofit.NewLightHinter()
		case api.HintingAuto:
			hinter = autofit.NewAutoHinter(sys)
		}
		ft := raster.NewFreeTypeRendererWithServices(rast, hinter)
		ft.SetHintingEnabled(norm.Hinting.Mode != api.HintingNone)
		renderer = ft
	}

	if hinter != nil {
		sys.SetHinter(hinter)
	}
	sys.SetGlyphRenderer(renderer)

	lib := core.NewLibrary()
	var sfntDriver api.Driver
	if norm.Drivers.EnableSFNT {
		sfntDriver = sfnt.NewLoader(sys)
		lib.AddDriver(sfntDriver)
	}
	if norm.Drivers.EnableType1 {
		lib.AddDriver(type1.NewLoader(sys))
	}
	if norm.Drivers.EnableBitmap {
		lib.AddDriver(bitmap.NewLoader(sys))
	}

	return &defaultEngine{
		cfg:        norm,
		system:     sys,
		library:    lib,
		renderer:   renderer,
		sfntDriver: sfntDriver,
	}, nil
}

func (e *defaultEngine) Config() api.Config {
	return e.cfg
}

func (e *defaultEngine) System() api.FreetypeSystem {
	return e.system
}

func (e *defaultEngine) Library() *core.Library {
	return e.library
}

func (e *defaultEngine) Renderer() api.GlyphRenderer {
	return e.renderer
}

func (e *defaultEngine) LoadFace(stream api.Stream) (api.Face, error) {
	return e.LoadFaceIndex(stream, 0)
}

func (e *defaultEngine) LoadFaceIndex(stream api.Stream, faceIndex int) (api.Face, error) {
	if stream == nil {
		return nil, core.ErrInvalidStream
	}
	if size := stream.Size(); size < 0 || size > maxSDKFontFileBytes {
		return nil, api.NewError(api.FT_Err_Invalid_Argument, fmt.Errorf("freetype: invalid stream size %d (limit %d)", size, maxSDKFontFileBytes))
	}
	if faceIndex < 0 {
		return nil, api.NewError(api.FT_Err_Invalid_Argument, fmt.Errorf("freetype: invalid face index %d", faceIndex))
	}

	activeStream := stream
	if e.cfg.Drivers.AutoDecodeWOFF {
		decoded, err := helper.DecodeWOFFIfNeeded(activeStream)
		if err != nil {
			return nil, err
		}
		if decoded != nil {
			if size := decoded.Size(); size < 0 || size > maxSDKFontFileBytes {
				return nil, api.NewError(api.FT_Err_Invalid_Argument, fmt.Errorf("freetype: invalid decoded stream size %d (limit %d)", size, maxSDKFontFileBytes))
			}
		}
		activeStream = decoded
	}

	var (
		face api.Face
		err  error
	)
	if faceIndex == 0 {
		face, err = e.library.LoadFace(activeStream)
	} else {
		if e.sfntDriver == nil || !e.sfntDriver.Handles(activeStream) {
			return nil, core.ErrUnknownFontFormat
		}
		face, err = sfnt.LoadFaceIndex(e.system, activeStream, faceIndex)
	}
	if err != nil {
		return nil, err
	}

	if sfntFace, ok := face.(*sfnt.Face); ok {
		if !e.cfg.Cache.Enabled {
			sfntFace.DisableGlyphCache()
		} else if c := sfntFace.GlyphCache(); c == nil || c.Capacity() != e.cfg.Cache.GlyphCapacity {
			sfntFace.EnableGlyphCache(e.cfg.Cache.GlyphCapacity)
		}
	}

	if e.cfg.Hinting.Mode == api.HintingNone {
		face = &unhintedFace{Face: face}
	}

	return face, nil
}

// unhintedFace wraps an api.Face when api.HintingNone is configured so every
// LoadGlyph call sets api.LoadNoHinting, bypassing native bytecode hinting as
// well as renderer-level auto-hinting.
type unhintedFace struct {
	api.Face
}

func (f *unhintedFace) LoadGlyph(glyphIndex int, loadFlags int) (api.GlyphSlot, error) {
	return f.Face.LoadGlyph(glyphIndex, loadFlags|api.LoadNoHinting)
}

func (f *unhintedFace) GetGlyphName(glyphIndex int) (string, bool) {
	return api.GetGlyphName(f.Face, glyphIndex)
}

func (f *unhintedFace) Unwrap() api.Face {
	return f.Face
}

func (e *defaultEngine) LoadFaceFromBytes(data []byte) (api.Face, error) {
	return e.LoadFace(core.NewMemoryStream(data))
}

const maxSDKFontFileBytes = 128 << 20

func (e *defaultEngine) LoadFaceFromFile(path string) (api.Face, error) {
	f, err := openRegularFontFile(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, api.NewError(api.FT_Err_Cannot_Open_Resource, fmt.Errorf("freetype: font path %q is not a regular file", path))
	}
	if info.Size() < 0 || info.Size() > maxSDKFontFileBytes {
		return nil, api.NewError(api.FT_Err_Cannot_Open_Resource, fmt.Errorf("freetype: font file %q size %d exceeds limit %d", path, info.Size(), maxSDKFontFileBytes))
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSDKFontFileBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxSDKFontFileBytes {
		return nil, api.NewError(api.FT_Err_Cannot_Open_Resource, fmt.Errorf("freetype: font file %q exceeds size limit %d", path, maxSDKFontFileBytes))
	}
	return e.LoadFace(&fileMemoryStream{
		MemoryStream: core.NewMemoryStream(data),
		path:         path,
	})
}

// fileMemoryStream wraps an in-memory copy of a file while preserving its
// filesystem path for Type 1 companion metric (.afm/.pfm) discovery.
type fileMemoryStream struct {
	*core.MemoryStream
	path string
}

func (s *fileMemoryStream) Type1FontPath() string {
	return s.path
}
