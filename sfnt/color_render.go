package sfnt

import (
	"errors"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/color"
	"github.com/dh-kam/freetype-go/core"
	"github.com/dh-kam/freetype-go/raster"
)

// COLR returns the parsed COLR table for this face, or nil if absent.
func (f *Face) COLR() *color.COLR {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.colr
}

// CPAL returns the parsed CPAL table for this face, or nil if absent.
func (f *Face) CPAL() *color.CPAL {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cpal
}

// HasColorGlyph reports whether glyphIndex has a COLR v0 or COLR v1 definition.
func (f *Face) HasColorGlyph(glyphIndex int) bool {
	if f == nil || glyphIndex < 0 || glyphIndex > 0xffff {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.colr == nil {
		return false
	}
	return color.NewRenderer(f.colr, f.cpal).HasColorGlyph(uint16(glyphIndex))
}

// RenderColorGlyph renders a COLR v0 or COLR v1 color glyph into an RGBA image.
// Unset fields on opts (UnitsPerEm, PixelWidth/PixelHeight, VarCoords, OutlineLoader,
// Rasterizer) are populated automatically from the face's current configuration and
// raster.NewSmoothRasterizer(). Returns (nil, nil) if the glyph has no COLR entry.
func (f *Face) RenderColorGlyph(glyphIndex int, opts color.RenderOptions) (*color.RenderedGlyph, error) {
	if f == nil {
		return nil, errors.New("face is nil")
	}
	if glyphIndex < 0 || glyphIndex > 0xffff {
		return nil, errors.New("invalid glyph index")
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if f.colr == nil {
		return nil, nil
	}

	if opts.UnitsPerEm == 0 {
		opts.UnitsPerEm = f.head.UnitsPerEm
	}
	if opts.ScaleX <= 0 && opts.ScaleY <= 0 && opts.PixelWidth <= 0 && opts.PixelHeight <= 0 {
		opts.PixelWidth = f.xPPEM
		opts.PixelHeight = f.yPPEM
	}
	if opts.VarCoords == nil && f.varEngine != nil && len(f.varEngine.Coords) > 0 {
		coords := make([]float32, len(f.varEngine.Coords))
		for i, c := range f.varEngine.Coords {
			coords[i] = float32(c)
		}
		opts.VarCoords = coords
	}
	if opts.Rasterizer == nil {
		if f.sys != nil && f.sys.Rasterizer() != nil {
			opts.Rasterizer = f.sys.Rasterizer()
		} else {
			opts.Rasterizer = raster.NewSmoothRasterizer()
		}
	}
	if opts.OutlineLoader == nil {
		opts.OutlineLoader = faceOutlineLoader{face: f}
	}

	return color.NewRenderer(f.colr, f.cpal).RenderGlyph(uint16(glyphIndex), opts)
}

// faceOutlineLoader adapts a locked *Face to both color.OutlineLoader and
// color.Outline26Dot6Loader so COLR rendering preserves full 26.6 sub-FUnit
// precision from TrueType gvar/composite glyphs and CFF/CFF2 charstrings.
type faceOutlineLoader struct {
	face *Face
}

func (l faceOutlineLoader) LoadGlyphOutline(glyphID uint16) (api.Outline, error) {
	return l.face.loadUnscaledOutlineLocked(int(glyphID))
}

func (l faceOutlineLoader) LoadGlyphOutline26Dot6(glyphID uint16) (api.Outline, error) {
	return l.face.loadUnscaledOutline26Dot6Locked(int(glyphID))
}

func (f *Face) loadUnscaledOutline26Dot6Locked(glyphIndex int) (*core.Outline, error) {
	if f.cff != nil {
		f.syncCFFVariationCoordinates()
		outline, _, err := f.cff.LoadGlyphOutlineWithHintsAt(glyphIndex, f.normalizedVariationCoordinates64())
		if err != nil {
			return nil, err
		}
		if outline == nil || len(outline.Points) == 0 {
			return nil, nil
		}
		return clone26Dot6Outline(outline, len(outline.Points)), nil
	}

	const flags = api.LoadNoScale | api.LoadNoHinting | api.LoadNoBitmap
	res, err := f.loadGlyphInternal(glyphIndex, flags)
	if err != nil {
		return nil, err
	}
	if res.outline == nil || len(res.outline.Points) == 0 {
		return nil, nil
	}
	n := res.realPointCount
	if n <= 0 || n > len(res.outline.Points) {
		n = len(res.outline.Points)
	}
	return clone26Dot6Outline(res.outline, n), nil
}

func (f *Face) loadUnscaledOutlineLocked(glyphIndex int) (api.Outline, error) {
	ol, err := f.loadUnscaledOutline26Dot6Locked(glyphIndex)
	if err != nil || ol == nil {
		return nil, err
	}
	return unshift26Dot6Outline(ol, len(ol.Points)), nil
}

// clone26Dot6Outline copies the first pointCount points of src without losing
// sub-FUnit 26.6 fractional precision, stripping any trailing phantom points.
func clone26Dot6Outline(src *core.Outline, pointCount int) *core.Outline {
	if pointCount > len(src.Points) {
		pointCount = len(src.Points)
	}
	pts := make([]api.Vector, pointCount)
	copy(pts, src.Points[:pointCount])
	tagsN := pointCount
	if tagsN > len(src.Tags) {
		tagsN = len(src.Tags)
	}
	return &core.Outline{
		Points:   pts,
		Tags:     append([]byte(nil), src.Tags[:tagsN]...),
		Contours: append([]int(nil), src.Contours...),
		Flags:    src.Flags,
	}
}

// unshift26Dot6Outline converts an outline whose coordinates are in 26.6 font
// design units (as returned by LoadNoScale and CFF charstring loaders) into
// integer font design units for color.OutlineLoader callers that do not use
// color.Outline26Dot6Loader.
func unshift26Dot6Outline(src *core.Outline, pointCount int) *core.Outline {
	pts := make([]api.Vector, pointCount)
	for i := 0; i < pointCount; i++ {
		pts[i] = api.Vector{
			X: (src.Points[i].X + 32) >> 6,
			Y: (src.Points[i].Y + 32) >> 6,
		}
	}
	tagsN := pointCount
	if tagsN > len(src.Tags) {
		tagsN = len(src.Tags)
	}
	return &core.Outline{
		Points:   pts,
		Tags:     append([]byte(nil), src.Tags[:tagsN]...),
		Contours: append([]int(nil), src.Contours...),
		Flags:    src.Flags,
	}
}
