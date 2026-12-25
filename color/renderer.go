package color

import (
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/dh-kam/freetype-go/api"
)

const (
	// Extend modes for COLR v1 ColorLine gradients.
	ExtendPad     uint8 = 0
	ExtendRepeat  uint8 = 1
	ExtendReflect uint8 = 2

	// ForegroundPaletteIndex references the caller-supplied foreground color.
	ForegroundPaletteIndex uint16 = 0xFFFF

	// OpenType COLR v1 PaintComposite modes (0..27).
	CompositeClear         uint8 = 0
	CompositeSrc           uint8 = 1
	CompositeDest          uint8 = 2
	CompositeSrcOver       uint8 = 3
	CompositeDestOver      uint8 = 4
	CompositeSrcIn         uint8 = 5
	CompositeDestIn        uint8 = 6
	CompositeSrcOut        uint8 = 7
	CompositeDestOut       uint8 = 8
	CompositeSrcAtop       uint8 = 9
	CompositeDestAtop      uint8 = 10
	CompositeXor           uint8 = 11
	CompositePlus          uint8 = 12
	CompositeScreen        uint8 = 13
	CompositeOverlay       uint8 = 14
	CompositeDarken        uint8 = 15
	CompositeLighten       uint8 = 16
	CompositeColorDodge    uint8 = 17
	CompositeColorBurn     uint8 = 18
	CompositeHardLight     uint8 = 19
	CompositeSoftLight     uint8 = 20
	CompositeDifference    uint8 = 21
	CompositeExclusion     uint8 = 22
	CompositeMultiply      uint8 = 23
	CompositeHSLHue        uint8 = 24
	CompositeHSLSaturation uint8 = 25
	CompositeHSLColor      uint8 = 26
	CompositeHSLLuminosity uint8 = 27

	defaultMaxCanvasDimension    = 4096
	defaultMaxActiveSurfaceBytes = int64(64 << 20) // 64 MiB cumulative surface, mask & output budget
	defaultMaxGlyphPixelOps      = int64(64_000_000)
	defaultMaxGlyphVertexOps     = int64(2_000_000)
	defaultMaxGlyphColorStopOps  = int64(262_144)
	maxCOLRV0Layers              = maxGlyphPaintNodes
	bytesPerPremulPixel          = 16 // 4 * float32
	bytesPerOutputPixel          = 4  // 4 * uint8 RGBA
	maxSafeRasterCoordPx         = 16384.0
)

var (
	// ErrNilCOLR is returned when rendering is invoked with a nil COLR table.
	ErrNilCOLR = errors.New("COLR table is nil")
	// ErrNilRasterizer is returned when an outline must be rasterized but no Rasterizer was supplied.
	ErrNilRasterizer = errors.New("COLR renderer requires an api.Rasterizer")
	// ErrCanvasTooLarge is returned when the requested or auto-computed canvas exceeds safety limits.
	ErrCanvasTooLarge = errors.New("COLR render canvas exceeds maximum allowed dimensions")
	// ErrPaintCycle is returned when a COLR v1 paint graph or PaintColrGlyph forms a cycle.
	ErrPaintCycle = errors.New("COLR paint graph cycle detected")
	// ErrPaintDepthExceeded is returned when COLR v1 paint recursion exceeds maxPaintDepth.
	ErrPaintDepthExceeded = errors.New("COLR paint graph depth limit exceeded")
	// ErrPaintNodeLimitExceeded is returned when COLR v1 rendering visits too many paint nodes.
	ErrPaintNodeLimitExceeded = errors.New("COLR paint graph node limit exceeded")
	// ErrSurfaceMemoryBudgetExceeded is returned when active surfaces/masks/output exceed the memory budget.
	ErrSurfaceMemoryBudgetExceeded = errors.New("COLR surface memory budget exceeded")
	// ErrPixelBudgetExceeded is returned when per-glyph cumulative pixel operations exceed the budget.
	ErrPixelBudgetExceeded = errors.New("COLR render pixel operation budget exceeded")
)

// Rect describes an integer pixel bounding box in Y-up glyph pixel space.
// X covers [MinX, MaxX) and Y covers [MinY, MaxY), so Width = MaxX - MinX,
// Height = MaxY - MinY, Left = MinX, and Top = MaxY.
type Rect struct {
	MinX int
	MinY int
	MaxX int
	MaxY int
}

// Width returns the horizontal pixel span of r, or 0 if empty.
func (r Rect) Width() int {
	if r.MaxX <= r.MinX {
		return 0
	}
	diff := uint64(r.MaxX) - uint64(r.MinX)
	if diff > uint64(math.MaxInt) {
		return math.MaxInt
	}
	return int(diff)
}

// Height returns the vertical pixel span of r, or 0 if empty.
func (r Rect) Height() int {
	if r.MaxY <= r.MinY {
		return 0
	}
	diff := uint64(r.MaxY) - uint64(r.MinY)
	if diff > uint64(math.MaxInt) {
		return math.MaxInt
	}
	return int(diff)
}

// Empty reports whether r has zero or negative area.
func (r Rect) Empty() bool {
	return r.MaxX <= r.MinX || r.MaxY <= r.MinY
}

// OutlineLoader loads an unscaled glyph outline in font design units (Y-up),
// typically with any active font variations already applied.
// Returning (nil, nil) represents an empty glyph with no contours.
type OutlineLoader interface {
	LoadGlyphOutline(glyphID uint16) (api.Outline, error)
}

// Outline26Dot6Loader is an optional extension interface that an OutlineLoader
// may implement to return unscaled glyph outlines in 26.6 fixed-point font
// design units (1 FUnit = 64 units). When implemented, the renderer preserves
// sub-FUnit fractional precision (for example from gvar/CFF2 variations or
// fractional CFF charstring operands) without integer FUnit rounding.
type Outline26Dot6Loader interface {
	LoadGlyphOutline26Dot6(glyphID uint16) (api.Outline, error)
}

// OutlineLoaderFunc adapts a function to OutlineLoader.
type OutlineLoaderFunc func(glyphID uint16) (api.Outline, error)

// LoadGlyphOutline implements OutlineLoader.
func (f OutlineLoaderFunc) LoadGlyphOutline(glyphID uint16) (api.Outline, error) {
	if f == nil {
		return nil, nil
	}
	return f(glyphID)
}

// RenderOptions configures COLR v0 and COLR v1 pixel rendering.
type RenderOptions struct {
	// PaletteIndex selects which CPAL palette to use (defaults to 0).
	// If out of range for CPAL, falls back to palette 0.
	PaletteIndex int

	// ForegroundColor supplies the color for palette entry 0xFFFF.
	// When zero and HasForegroundColor is false, defaults to opaque black RGBA{0, 0, 0, 255}.
	ForegroundColor RGBA

	// HasForegroundColor allows explicitly specifying a fully transparent
	// ForegroundColor{0, 0, 0, 0} instead of falling back to opaque black.
	HasForegroundColor bool

	// VarCoords holds normalized OpenType variation coordinates in [-1, 1].
	VarCoords []float32

	// UnitsPerEm specifies font design units per EM, used with PixelWidth/PixelHeight.
	UnitsPerEm uint16

	// PixelWidth and PixelHeight specify target PPEM sizes when ScaleX/ScaleY are unset.
	// If only one of PixelWidth or PixelHeight is > 0, it is used for both axes.
	PixelWidth  int
	PixelHeight int

	// ScaleX and ScaleY directly specify pixels-per-design-unit scaling when > 0.
	// If both ScaleX/ScaleY and PixelWidth/PixelHeight are unset, scale defaults to 1.0.
	ScaleX float64
	ScaleY float64

	// Canvas optionally fixes the output pixel bounding box in Y-up pixel coordinates.
	// When nil, bounds are computed from the glyph's COLR v1 ClipBox (when present)
	// or from the union of transformed glyph outline bounds.
	Canvas *Rect

	// Premultiplied selects premultiplied RGBA output when true, or straight
	// (unpremultiplied) RGBA output when false (default).
	Premultiplied bool

	// ForceV0 forces COLR v0 rendering even when the glyph also has a COLR v1 record.
	ForceV0 bool

	// OutlineLoader provides unscaled glyph outlines in font design units.
	OutlineLoader OutlineLoader

	// Rasterizer rasterizes transformed 26.6 outlines into grayscale coverage bitmaps.
	Rasterizer api.Rasterizer

	// MaxCanvasDimension caps both canvas width and height to guard against
	// adversarial clip boxes or extreme transforms. Defaults to 4096 when <= 0.
	MaxCanvasDimension int

	// MaxSurfaceMemoryBytes caps cumulative live bytes allocated for rendering
	// surfaces, masks, and the output RGBA buffer. Defaults to 64 MiB when <= 0.
	MaxSurfaceMemoryBytes int64
}

// RenderedGlyph holds the RGBA pixel buffer and FreeType-compatible placement
// metadata for a rendered color glyph.
type RenderedGlyph struct {
	Image         *api.Image
	Left          int
	Top           int
	Premultiplied bool
}

// At returns the RGBA pixel at top-down image coordinate (x, y), or zero RGBA if out of bounds.
func (g *RenderedGlyph) At(x, y int) RGBA {
	if g == nil || g.Image == nil || x < 0 || y < 0 || x >= g.Image.Width || y >= g.Image.Height {
		return RGBA{}
	}
	off := (y*g.Image.Width + x) * 4
	if off+4 > len(g.Image.Pixels) {
		return RGBA{}
	}
	return RGBA{
		R: g.Image.Pixels[off],
		G: g.Image.Pixels[off+1],
		B: g.Image.Pixels[off+2],
		A: g.Image.Pixels[off+3],
	}
}

// Renderer renders OpenType COLR v0 and COLR v1 color glyphs into RGBA images.
type Renderer struct {
	colr *COLR
	cpal *CPAL
}

// NewRenderer creates a COLR/CPAL pixel renderer.
func NewRenderer(colr *COLR, cpal *CPAL) *Renderer {
	return &Renderer{colr: colr, cpal: cpal}
}

// HasV0Glyph reports whether glyphID has a COLR v0 base glyph record.
func (r *Renderer) HasV0Glyph(glyphID uint16) bool {
	if r == nil || r.colr == nil {
		return false
	}
	_, ok := r.colr.BaseGlyphRecords[glyphID]
	return ok
}

// HasV1Glyph reports whether glyphID has a COLR v1 base glyph paint record.
func (r *Renderer) HasV1Glyph(glyphID uint16) bool {
	if r == nil || r.colr == nil {
		return false
	}
	rec, ok := r.colr.BaseGlyphV1Records[glyphID]
	return ok && rec.Paint != nil
}

// HasColorGlyph reports whether glyphID is present in COLR v1 or COLR v0.
func (r *Renderer) HasColorGlyph(glyphID uint16) bool {
	return r.HasV1Glyph(glyphID) || r.HasV0Glyph(glyphID)
}

// RenderGlyph renders glyphID using this COLR table and the supplied CPAL table.
func (c *COLR) RenderGlyph(cpal *CPAL, glyphID uint16, opts RenderOptions) (*RenderedGlyph, error) {
	return NewRenderer(c, cpal).RenderGlyph(glyphID, opts)
}

// RenderGlyph renders glyphID (preferring COLR v1 unless opts.ForceV0 is true,
// falling back to COLR v0). Returns (nil, nil) if glyphID has no COLR entry.
func (r *Renderer) RenderGlyph(glyphID uint16, opts RenderOptions) (*RenderedGlyph, error) {
	if r == nil || r.colr == nil {
		return nil, ErrNilCOLR
	}

	if !opts.ForceV0 {
		if rec, ok := r.colr.BaseGlyphV1Records[glyphID]; ok && rec.Paint != nil {
			return r.renderV1(glyphID, rec.Paint, opts)
		}
	}
	if rec, ok := r.colr.BaseGlyphRecords[glyphID]; ok {
		return r.renderV0(rec, opts)
	}
	return nil, nil
}

// --- Internal math & surface helpers ---

type premulRGBA struct {
	r, g, b, a float32
}

type rgbaSurface struct {
	originX int // top-down canvas X coordinate of pixels[0]
	originY int // top-down canvas Y coordinate of pixels[0]
	width   int
	height  int
	pixels  []premulRGBA
}

func newRGBASurface(width, height int) *rgbaSurface {
	return &rgbaSurface{
		width:  width,
		height: height,
		pixels: make([]premulRGBA, width*height),
	}
}

func newRGBASurfaceForBox(box pixelBox) *rgbaSurface {
	w, h := box.width(), box.height()
	if w <= 0 || h <= 0 {
		return &rgbaSurface{originX: box.x0, originY: box.y0}
	}
	return &rgbaSurface{
		originX: box.x0,
		originY: box.y0,
		width:   w,
		height:  h,
		pixels:  make([]premulRGBA, w*h),
	}
}

type alphaMask struct {
	originX int
	originY int
	width   int
	height  int
	buf     []byte
}

type pixelBox struct {
	x0, y0 int // inclusive, top-down canvas indices
	x1, y1 int // exclusive, top-down canvas indices
}

func (b pixelBox) width() int {
	if b.x1 <= b.x0 {
		return 0
	}
	return b.x1 - b.x0
}

func (b pixelBox) height() int {
	if b.y1 <= b.y0 {
		return 0
	}
	return b.y1 - b.y0
}

func (b pixelBox) empty() bool {
	return b.x1 <= b.x0 || b.y1 <= b.y0
}

func (b pixelBox) intersect(other pixelBox) pixelBox {
	out := pixelBox{
		x0: maxInt(b.x0, other.x0),
		y0: maxInt(b.y0, other.y0),
		x1: minInt(b.x1, other.x1),
		y1: minInt(b.y1, other.y1),
	}
	if out.empty() {
		return pixelBox{}
	}
	return out
}

// mat2x3 represents the 2D affine matrix:
//
//	[ xx  xy  dx ]
//	[ yx  yy  dy ]
//	[  0   0   1 ]
type mat2x3 struct {
	xx, xy, dx float64
	yx, yy, dy float64
}

func identityMat() mat2x3 {
	return mat2x3{xx: 1, yy: 1}
}

func (m mat2x3) mul(o mat2x3) mat2x3 {
	return mat2x3{
		xx: m.xx*o.xx + m.xy*o.yx,
		xy: m.xx*o.xy + m.xy*o.yy,
		dx: m.xx*o.dx + m.xy*o.dy + m.dx,
		yx: m.yx*o.xx + m.yy*o.yx,
		yy: m.yx*o.xy + m.yy*o.yy,
		dy: m.yx*o.dx + m.yy*o.dy + m.dy,
	}
}

func (m mat2x3) apply(x, y float64) (float64, float64) {
	return m.xx*x + m.xy*y + m.dx, m.yx*x + m.yy*y + m.dy
}

func (m mat2x3) isFinite() bool {
	return isFinite(m.xx) && isFinite(m.xy) && isFinite(m.dx) &&
		isFinite(m.yx) && isFinite(m.yy) && isFinite(m.dy)
}

func (m mat2x3) det() float64 {
	return m.xx*m.yy - m.xy*m.yx
}

func (m mat2x3) invert() (mat2x3, bool) {
	if !m.isFinite() {
		return mat2x3{}, false
	}
	d := m.det()
	if !isFinite(d) || math.Abs(d) < 1e-12 {
		return mat2x3{}, false
	}
	invD := 1.0 / d
	inv := mat2x3{
		xx: m.yy * invD,
		xy: -m.xy * invD,
		yx: -m.yx * invD,
		yy: m.xx * invD,
	}
	inv.dx = -(inv.xx*m.dx + inv.xy*m.dy)
	inv.dy = -(inv.yx*m.dx + inv.yy*m.dy)
	if !inv.isFinite() {
		return mat2x3{}, false
	}
	return inv, true
}

func translateMat(dx, dy float64) mat2x3 {
	return mat2x3{xx: 1, yy: 1, dx: dx, dy: dy}
}

func scaleMat(sx, sy float64) mat2x3 {
	return mat2x3{xx: sx, yy: sy}
}

func scaleAroundMat(sx, sy, cx, cy float64) mat2x3 {
	return mat2x3{
		xx: sx,
		yy: sy,
		dx: cx * (1.0 - sx),
		dy: cy * (1.0 - sy),
	}
}

func rotateMat(angleHalfTurns float64) mat2x3 {
	rad := angleHalfTurns * math.Pi
	s, c := math.Sincos(rad)
	if math.Abs(c) < 1e-15 {
		c = 0
	}
	if math.Abs(s) < 1e-15 {
		s = 0
	}
	return mat2x3{
		xx: c, xy: -s,
		yx: s, yy: c,
	}
}

func rotateAroundMat(angleHalfTurns, cx, cy float64) mat2x3 {
	return translateMat(cx, cy).mul(rotateMat(angleHalfTurns)).mul(translateMat(-cx, -cy))
}

// skewMat constructs the OpenType COLR v1 PaintSkew matrix:
//
//	[ 1               tan(-xSkew)  0 ]
//	[ tan(ySkew)      1            0 ]
func skewMat(xSkewHalfTurns, ySkewHalfTurns float64) (mat2x3, bool) {
	ax := xSkewHalfTurns * math.Pi
	ay := ySkewHalfTurns * math.Pi
	if math.Abs(math.Cos(ax)) < 1e-12 || math.Abs(math.Cos(ay)) < 1e-12 {
		return mat2x3{}, false
	}
	tx := math.Tan(-ax)
	ty := math.Tan(ay)
	if !isFinite(tx) || !isFinite(ty) {
		return mat2x3{}, false
	}
	return mat2x3{
		xx: 1, xy: tx,
		yx: ty, yy: 1,
	}, true
}

func skewAroundMat(xSkewHalfTurns, ySkewHalfTurns, cx, cy float64) (mat2x3, bool) {
	sk, ok := skewMat(xSkewHalfTurns, ySkewHalfTurns)
	if !ok {
		return mat2x3{}, false
	}
	return translateMat(cx, cy).mul(sk).mul(translateMat(-cx, -cy)), true
}

func resolveScales(opts RenderOptions) (float64, float64) {
	sx, sy := opts.ScaleX, opts.ScaleY
	if sx > 0 || sy > 0 {
		if sx <= 0 {
			sx = sy
		}
		if sy <= 0 {
			sy = sx
		}
		return sx, sy
	}
	pw, ph := opts.PixelWidth, opts.PixelHeight
	if pw > 0 || ph > 0 {
		if pw <= 0 {
			pw = ph
		}
		if ph <= 0 {
			ph = pw
		}
		upm := float64(opts.UnitsPerEm)
		if upm <= 0 {
			return 1.0, 1.0
		}
		return float64(pw) / upm, float64(ph) / upm
	}
	return 1.0, 1.0
}

func resolveForeground(opts RenderOptions) RGBA {
	if opts.HasForegroundColor || opts.ForegroundColor != (RGBA{}) {
		return opts.ForegroundColor
	}
	return RGBA{R: 0, G: 0, B: 0, A: 255}
}

func maxCanvasDim(opts RenderOptions) int {
	if opts.MaxCanvasDimension > 0 {
		return opts.MaxCanvasDimension
	}
	return defaultMaxCanvasDimension
}

func maxSurfaceBytes(opts RenderOptions) int64 {
	if opts.MaxSurfaceMemoryBytes > 0 {
		return opts.MaxSurfaceMemoryBytes
	}
	return defaultMaxActiveSurfaceBytes
}

func validateCanvas(canvas Rect, maxDim int) error {
	if canvas.Empty() {
		return nil
	}
	if maxDim <= 0 {
		maxDim = defaultMaxCanvasDimension
	}
	uw := uint64(canvas.MaxX) - uint64(canvas.MinX)
	uh := uint64(canvas.MaxY) - uint64(canvas.MinY)
	if uw > uint64(maxDim) || uh > uint64(maxDim) {
		return fmt.Errorf("%w: %dx%d exceeds limit %d", ErrCanvasTooLarge, uw, uh, maxDim)
	}
	if uw > uint64(math.MaxInt) || uh > uint64(math.MaxInt) {
		return fmt.Errorf("%w: %dx%d overflows canvas dimensions", ErrCanvasTooLarge, uw, uh)
	}
	w, h := int(uw), int(uh)
	if int64(w) > math.MaxInt64/int64(h) {
		return fmt.Errorf("%w: %dx%d pixels overflow", ErrCanvasTooLarge, w, h)
	}
	if int64(maxDim) <= math.MaxInt64/int64(maxDim) && int64(w)*int64(h) > int64(maxDim)*int64(maxDim) {
		return fmt.Errorf("%w: %dx%d pixels exceed limit", ErrCanvasTooLarge, w, h)
	}
	return nil
}

func resolveColor(cpal *CPAL, paletteIndex int, entryIndex uint16, fg RGBA, alpha float64) premulRGBA {
	c := fg
	if entryIndex != ForegroundPaletteIndex && cpal != nil {
		if resolved, ok := cpal.Color(paletteIndex, entryIndex); ok {
			c = resolved
		} else if paletteIndex != 0 {
			if resolved, ok := cpal.Color(0, entryIndex); ok {
				c = resolved
			}
		}
	}
	a := (float64(c.A) / 255.0) * clamp01(alpha)
	if a <= 0 {
		return premulRGBA{}
	}
	return premulRGBA{
		r: float32((float64(c.R) / 255.0) * a),
		g: float32((float64(c.G) / 255.0) * a),
		b: float32((float64(c.B) / 255.0) * a),
		a: float32(a),
	}
}

func encodeSurface(s *rgbaSurface, canvas Rect, premultiplied bool) *RenderedGlyph {
	w, h := canvas.Width(), canvas.Height()
	if s == nil || w <= 0 || h <= 0 {
		return &RenderedGlyph{
			Image:         &api.Image{Width: 0, Height: 0},
			Left:          canvas.MinX,
			Top:           canvas.MaxY,
			Premultiplied: premultiplied,
		}
	}
	pixels := make([]byte, w*h*4)
	for dy := 0; dy < s.height; dy++ {
		canvasY := s.originY + dy
		if canvasY < 0 || canvasY >= h {
			continue
		}
		srcRow := dy * s.width
		dstRow := canvasY * w
		for dx := 0; dx < s.width; dx++ {
			canvasX := s.originX + dx
			if canvasX < 0 || canvasX >= w {
				continue
			}
			p := s.pixels[srcRow+dx]
			a := clamp01(float64(p.a))
			if a <= 0 {
				continue
			}
			off := (dstRow + canvasX) * 4
			if premultiplied {
				r := clamp01(float64(p.r))
				g := clamp01(float64(p.g))
				b := clamp01(float64(p.b))
				if r > a {
					r = a
				}
				if g > a {
					g = a
				}
				if b > a {
					b = a
				}
				pixels[off] = floatToUint8(r)
				pixels[off+1] = floatToUint8(g)
				pixels[off+2] = floatToUint8(b)
				pixels[off+3] = floatToUint8(a)
			} else {
				aByte := floatToUint8(a)
				if aByte == 0 {
					continue
				}
				invA := 1.0 / a
				pixels[off] = floatToUint8(clamp01(float64(p.r) * invA))
				pixels[off+1] = floatToUint8(clamp01(float64(p.g) * invA))
				pixels[off+2] = floatToUint8(clamp01(float64(p.b) * invA))
				pixels[off+3] = aByte
			}
		}
	}
	return &RenderedGlyph{
		Image: &api.Image{
			Width:  w,
			Height: h,
			Pixels: pixels,
		},
		Left:          canvas.MinX,
		Top:           canvas.MaxY,
		Premultiplied: premultiplied,
	}
}

// --- Outline & Bitmap adapters (no dependency on core or raster) ---

type transformedOutline struct {
	points   []api.Vector
	tags     []byte
	contours []int
}

func (o *transformedOutline) GetPoints() []api.Vector { return o.points }
func (o *transformedOutline) GetTags() []byte         { return o.tags }
func (o *transformedOutline) GetContours() []int      { return o.contours }
func (o *transformedOutline) Scale(xScale, yScale int32) {
	for i := range o.points {
		o.points[i].X = int32((int64(o.points[i].X) * int64(xScale)) >> 16)
		o.points[i].Y = int32((int64(o.points[i].Y) * int64(yScale)) >> 16)
	}
}
func (o *transformedOutline) Translate(x, y int32) {
	for i := range o.points {
		o.points[i].X += x
		o.points[i].Y += y
	}
}
func (o *transformedOutline) Transform(matrix *api.Matrix) {
	if matrix == nil {
		return
	}
	for i := range o.points {
		x, y := o.points[i].X, o.points[i].Y
		o.points[i].X = int32((int64(x)*int64(matrix.XX) + int64(y)*int64(matrix.XY)) >> 16)
		o.points[i].Y = int32((int64(x)*int64(matrix.YX) + int64(y)*int64(matrix.YY)) >> 16)
	}
}

// alphaMaskBitmap implements api.Bitmap without BitmapPlacementProvider so
// raster.SmoothRasterizer renders directly in Y-down bitmap coordinates.
type alphaMaskBitmap struct {
	width int
	rows  int
	buf   []byte
	mode  uint8
}

func (b *alphaMaskBitmap) GetRows() int         { return b.rows }
func (b *alphaMaskBitmap) GetWidth() int        { return b.width }
func (b *alphaMaskBitmap) GetPitch() int        { return b.width }
func (b *alphaMaskBitmap) GetBuffer() []byte    { return b.buf }
func (b *alphaMaskBitmap) GetPixelMode() uint8  { return b.mode }
func (b *alphaMaskBitmap) SetPixelMode(m uint8) { b.mode = m }

type floatPoint struct {
	x, y float64
}

func fontToCanvasMat(canvas Rect, scaleX, scaleY float64) mat2x3 {
	return mat2x3{
		xx: scaleX,
		xy: 0,
		dx: -float64(canvas.MinX),
		yx: 0,
		yy: -scaleY,
		dy: float64(canvas.MaxY),
	}
}

type loadedOutline struct {
	outline    api.Outline
	coordScale float64 // 1.0 for integer FUnits, 1/64.0 for 26.6 FUnits
}

// outlineCanvasBounds computes the integer pixel bounding box of ol mapped
// through totalM (font units -> top-down canvas pixels), clamped to region.
func outlineCanvasBounds(ol loadedOutline, totalM mat2x3, region pixelBox) (pixelBox, bool) {
	if ol.outline == nil || region.empty() {
		return pixelBox{}, false
	}
	if !totalM.isFinite() || math.Abs(totalM.det()) < 1e-12 {
		return pixelBox{}, false
	}
	pts := ol.outline.GetPoints()
	contours := ol.outline.GetContours()
	if len(pts) == 0 || len(contours) == 0 {
		return pixelBox{}, false
	}

	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	for _, p := range pts {
		x, y := totalM.apply(float64(p.X)*ol.coordScale, float64(p.Y)*ol.coordScale)
		if !isFinite(x) || !isFinite(y) {
			return pixelBox{}, false
		}
		if x < minX {
			minX = x
		}
		if x > maxX {
			maxX = x
		}
		if y < minY {
			minY = y
		}
		if y > maxY {
			maxY = y
		}
	}
	if maxX <= float64(region.x0) || minX >= float64(region.x1) ||
		maxY <= float64(region.y0) || minY >= float64(region.y1) {
		return pixelBox{}, false
	}

	bx0 := region.x0
	if lo := math.Floor(minX) - 1; lo > float64(bx0) {
		if lo >= float64(region.x1) {
			return pixelBox{}, false
		}
		bx0 = int(lo)
	}
	bx1 := region.x1
	if hi := math.Ceil(maxX) + 1; hi < float64(bx1) {
		if hi <= float64(region.x0) {
			return pixelBox{}, false
		}
		bx1 = int(hi)
	}
	by0 := region.y0
	if lo := math.Floor(minY) - 1; lo > float64(by0) {
		if lo >= float64(region.y1) {
			return pixelBox{}, false
		}
		by0 = int(lo)
	}
	by1 := region.y1
	if hi := math.Ceil(maxY) + 1; hi < float64(by1) {
		if hi <= float64(region.y0) {
			return pixelBox{}, false
		}
		by1 = int(hi)
	}
	box := pixelBox{x0: bx0, y0: by0, x1: bx1, y1: by1}
	if box.empty() {
		return pixelBox{}, false
	}
	return box, true
}

// transformOutlineToCanvas maps an outline from font design units through totalM
// (which maps font units directly to top-down target bitmap pixels) into 26.6 fixed-point
// coordinates suitable for api.Rasterizer. Returns (nil, false) if the outline is
// empty, degenerate, or does not intersect [0, width) x [0, height).
func transformOutlineToCanvas(ol loadedOutline, totalM mat2x3, width, height int) (*transformedOutline, bool) {
	if ol.outline == nil || width <= 0 || height <= 0 {
		return nil, false
	}
	if !totalM.isFinite() || math.Abs(totalM.det()) < 1e-12 {
		return nil, false
	}
	srcPts := ol.outline.GetPoints()
	srcTags := ol.outline.GetTags()
	srcContours := ol.outline.GetContours()
	if len(srcPts) == 0 || len(srcContours) == 0 {
		return nil, false
	}

	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	allOnCurve := true
	ptsF := make([]floatPoint, len(srcPts))
	for i, p := range srcPts {
		x, y := totalM.apply(float64(p.X)*ol.coordScale, float64(p.Y)*ol.coordScale)
		if !isFinite(x) || !isFinite(y) {
			return nil, false
		}
		ptsF[i] = floatPoint{x: x, y: y}
		if x < minX {
			minX = x
		}
		if x > maxX {
			maxX = x
		}
		if y < minY {
			minY = y
		}
		if y > maxY {
			maxY = y
		}
		if i < len(srcTags) && srcTags[i]&1 == 0 {
			allOnCurve = false
		}
	}

	// Quick reject if completely outside canvas.
	if maxX <= 0 || minX >= float64(width) || maxY <= 0 || minY >= float64(height) {
		return nil, false
	}

	// Guard against extreme transforms that could overflow 26.6 fixed-point or
	// cause huge scanline loops in the rasterizer.
	needsClip := math.Abs(minX) > maxSafeRasterCoordPx ||
		math.Abs(maxX) > maxSafeRasterCoordPx ||
		math.Abs(minY) > maxSafeRasterCoordPx ||
		math.Abs(maxY) > maxSafeRasterCoordPx
	if needsClip && allOnCurve {
		return clipPolygonOutlineToCanvas(ptsF, srcContours, width, height)
	}

	outPts := make([]api.Vector, len(ptsF))
	for i, p := range ptsF {
		cx := clampFloat(p.x, -maxSafeRasterCoordPx, maxSafeRasterCoordPx)
		cy := clampFloat(p.y, -maxSafeRasterCoordPx, maxSafeRasterCoordPx)
		outPts[i] = api.Vector{
			X: int32(math.Round(cx * 64.0)),
			Y: int32(math.Round(cy * 64.0)),
		}
	}
	tags := make([]byte, len(srcPts))
	copy(tags, srcTags)
	for i := len(srcTags); i < len(tags); i++ {
		tags[i] = 1
	}
	contours := append([]int(nil), srcContours...)
	return &transformedOutline{
		points:   outPts,
		tags:     tags,
		contours: contours,
	}, true
}

// clipPolygonOutlineToCanvas clips on-curve polygon contours against a small margin
// around [0, width] x [0, height] using Sutherland-Hodgman clipping so extreme scales
// stay fast, exact, and overflow-free.
func clipPolygonOutlineToCanvas(pts []floatPoint, contours []int, width, height int) (*transformedOutline, bool) {
	clipMinX, clipMinY := -2.0, -2.0
	clipMaxX, clipMaxY := float64(width)+2.0, float64(height)+2.0

	var outPts []api.Vector
	var outTags []byte
	var outContours []int

	start := 0
	for _, end := range contours {
		if end < start || end >= len(pts) {
			break
		}
		poly := append([]floatPoint(nil), pts[start:end+1]...)
		start = end + 1

		poly = clipPolyEdge(poly, func(p floatPoint) bool { return p.x >= clipMinX }, func(a, b floatPoint) floatPoint {
			t := (clipMinX - a.x) / (b.x - a.x)
			return floatPoint{x: clipMinX, y: a.y + t*(b.y-a.y)}
		})
		poly = clipPolyEdge(poly, func(p floatPoint) bool { return p.x <= clipMaxX }, func(a, b floatPoint) floatPoint {
			t := (clipMaxX - a.x) / (b.x - a.x)
			return floatPoint{x: clipMaxX, y: a.y + t*(b.y-a.y)}
		})
		poly = clipPolyEdge(poly, func(p floatPoint) bool { return p.y >= clipMinY }, func(a, b floatPoint) floatPoint {
			t := (clipMinY - a.y) / (b.y - a.y)
			return floatPoint{x: a.x + t*(b.x-a.x), y: clipMinY}
		})
		poly = clipPolyEdge(poly, func(p floatPoint) bool { return p.y <= clipMaxY }, func(a, b floatPoint) floatPoint {
			t := (clipMaxY - a.y) / (b.y - a.y)
			return floatPoint{x: a.x + t*(b.x-a.x), y: clipMaxY}
		})
		if len(poly) < 3 {
			continue
		}
		for _, p := range poly {
			outPts = append(outPts, api.Vector{
				X: int32(math.Round(p.x * 64.0)),
				Y: int32(math.Round(p.y * 64.0)),
			})
			outTags = append(outTags, 1)
		}
		outContours = append(outContours, len(outPts)-1)
	}
	if len(outContours) == 0 {
		return nil, false
	}
	return &transformedOutline{
		points:   outPts,
		tags:     outTags,
		contours: outContours,
	}, true
}

func clipPolyEdge(poly []floatPoint, inside func(floatPoint) bool, intersect func(a, b floatPoint) floatPoint) []floatPoint {
	n := len(poly)
	if n == 0 {
		return nil
	}
	out := make([]floatPoint, 0, n)
	prev := poly[n-1]
	prevIn := inside(prev)
	for _, cur := range poly {
		curIn := inside(cur)
		if curIn {
			if !prevIn {
				out = append(out, intersect(prev, cur))
			}
			out = append(out, cur)
		} else if prevIn {
			out = append(out, intersect(prev, cur))
		}
		prev = cur
		prevIn = curIn
	}
	return out
}

func outlinePointCount(ol loadedOutline) int {
	if ol.outline == nil {
		return 0
	}
	return len(ol.outline.GetPoints())
}

// --- COLR v0 Rendering ---

func (r *Renderer) renderV0(record BaseGlyphRecord, opts RenderOptions) (*RenderedGlyph, error) {
	end := int(record.FirstLayerIndex) + int(record.NumLayers)
	if end > len(r.colr.LayerRecords) {
		return nil, errors.New("invalid layer index in COLR table")
	}
	if int(record.NumLayers) > maxCOLRV0Layers {
		return nil, fmt.Errorf("%w: COLR v0 glyph has %d layers (limit %d)", ErrPaintNodeLimitExceeded, record.NumLayers, maxCOLRV0Layers)
	}

	scaleX, scaleY := resolveScales(opts)
	fg := resolveForeground(opts)
	maxDim := maxCanvasDim(opts)

	outlineCache := make(map[uint16]loadedOutline)
	getOutline := func(glyphID uint16) (loadedOutline, bool, error) {
		if ol, ok := outlineCache[glyphID]; ok {
			return ol, true, nil
		}
		ol, err := loadOutline(opts.OutlineLoader, glyphID)
		if err != nil {
			return loadedOutline{}, false, err
		}
		outlineCache[glyphID] = ol
		return ol, false, nil
	}

	remainingPixelOps := defaultMaxGlyphPixelOps
	remainingVertexOps := defaultMaxGlyphVertexOps
	consumeVertexOps := func(points int) error {
		if points <= 0 {
			return nil
		}
		ops := int64(points)
		if ops > remainingVertexOps || ops > remainingPixelOps {
			return fmt.Errorf("%w: COLR v0 glyph exceeded outline vertex budget (%d)", ErrPixelBudgetExceeded, defaultMaxGlyphVertexOps)
		}
		remainingVertexOps -= ops
		remainingPixelOps -= ops
		return nil
	}

	var canvas Rect
	if opts.Canvas != nil {
		canvas = *opts.Canvas
	} else {
		var bb boundsBuilder
		for i := 0; i < int(record.NumLayers); i++ {
			lr := r.colr.LayerRecords[int(record.FirstLayerIndex)+i]
			ol, cached, err := getOutline(lr.GlyphID)
			if err != nil {
				return nil, err
			}
			if !cached {
				if err := consumeVertexOps(outlinePointCount(ol)); err != nil {
					return nil, err
				}
				bb.addOutline(ol, identityMat(), scaleX, scaleY)
			}
		}
		if !bb.valid {
			return encodeSurface(nil, Rect{}, opts.Premultiplied), nil
		}
		var err error
		canvas, err = bb.checkedRect(maxDim)
		if err != nil {
			return nil, err
		}
	}

	if err := validateCanvas(canvas, maxDim); err != nil {
		return nil, err
	}
	w, h := canvas.Width(), canvas.Height()
	if w == 0 || h == 0 {
		return encodeSurface(nil, canvas, opts.Premultiplied), nil
	}

	if int64(w) > math.MaxInt64/(bytesPerPremulPixel+bytesPerOutputPixel)/int64(h) {
		return nil, fmt.Errorf("%w: surface %dx%d overflows byte count", ErrSurfaceMemoryBudgetExceeded, w, h)
	}
	budget := maxSurfaceBytes(opts)
	dstBytes := int64(w) * int64(h) * bytesPerPremulPixel
	maskBytes := int64(w) * int64(h)
	outBytes := int64(w) * int64(h) * bytesPerOutputPixel
	if dstBytes+maskBytes > budget || dstBytes+outBytes > budget {
		return nil, fmt.Errorf("%w: COLR v0 canvas %dx%d requires %d bytes (budget %d)",
			ErrSurfaceMemoryBudgetExceeded, w, h, max(dstBytes+maskBytes, dstBytes+outBytes), budget)
	}

	dst := newRGBASurface(w, h)
	mask := make([]byte, w*h)
	f2c := fontToCanvasMat(canvas, scaleX, scaleY)
	layerOps := int64(w) * int64(h)

	for i := 0; i < int(record.NumLayers); i++ {
		lr := r.colr.LayerRecords[int(record.FirstLayerIndex)+i]
		ol, _, err := getOutline(lr.GlyphID)
		if err != nil {
			return nil, err
		}
		if err := consumeVertexOps(outlinePointCount(ol)); err != nil {
			return nil, err
		}
		tOutline, ok := transformOutlineToCanvas(ol, f2c, w, h)
		if !ok {
			continue
		}
		if opts.Rasterizer == nil {
			return nil, ErrNilRasterizer
		}
		if layerOps > remainingPixelOps {
			return nil, fmt.Errorf("%w: COLR v0 glyph exceeded pixel operation budget (%d)", ErrPixelBudgetExceeded, defaultMaxGlyphPixelOps)
		}
		remainingPixelOps -= layerOps
		clear(mask)
		bmp := &alphaMaskBitmap{width: w, rows: h, buf: mask, mode: api.MODE_GRAY}
		if err := opts.Rasterizer.Render(tOutline, bmp); err != nil {
			return nil, err
		}

		layerColor := resolveColor(r.cpal, opts.PaletteIndex, lr.PaletteIndex, fg, 1.0)
		if layerColor.a <= 0 {
			continue
		}
		for idx, cov := range mask {
			if cov == 0 {
				continue
			}
			cf := float32(cov) / 255.0
			src := premulRGBA{
				r: layerColor.r * cf,
				g: layerColor.g * cf,
				b: layerColor.b * cf,
				a: layerColor.a * cf,
			}
			dst.pixels[idx] = compositeSrcOver(src, dst.pixels[idx])
		}
	}
	mask = nil

	return encodeSurface(dst, canvas, opts.Premultiplied), nil
}

// --- COLR v1 Rendering ---

type colorLineRenderKey struct {
	firstStop *ColorStop
	numStops  int
	extend    uint8
	variable  bool
}

type renderV1State struct {
	colr                  *COLR
	cpal                  *CPAL
	opts                  RenderOptions
	fg                    RGBA
	scaleX                float64
	scaleY                float64
	canvas                Rect
	f2c                   mat2x3
	varCache              *variationEvalCache
	activePaints          map[Paint]bool
	activeGlyphs          map[uint16]bool
	visitedNodes          int
	outlineCache          map[uint16]loadedOutline
	colorLineCache        map[colorLineRenderKey]*preparedColorLine
	activeSurfaceBytes    int64
	maxSurfaceBytes       int64
	remainingPixelOps     int64
	remainingVertexOps    int64
	remainingColorStopOps int64
}

func (st *renderV1State) consumePixelOps(box pixelBox) error {
	w, h := box.width(), box.height()
	if w <= 0 || h <= 0 {
		return nil
	}
	if int64(w) > math.MaxInt64/int64(h) {
		return fmt.Errorf("%w: region %dx%d overflows pixel budget", ErrPixelBudgetExceeded, w, h)
	}
	ops := int64(w) * int64(h)
	if ops > st.remainingPixelOps {
		return fmt.Errorf("%w: glyph exceeded pixel operation budget (%d)", ErrPixelBudgetExceeded, defaultMaxGlyphPixelOps)
	}
	st.remainingPixelOps -= ops
	return nil
}

func (st *renderV1State) consumeVertexOps(points int) error {
	if points <= 0 {
		return nil
	}
	ops := int64(points)
	if ops > st.remainingVertexOps || ops > st.remainingPixelOps {
		return fmt.Errorf("%w: glyph exceeded outline vertex budget (%d)", ErrPixelBudgetExceeded, defaultMaxGlyphVertexOps)
	}
	st.remainingVertexOps -= ops
	st.remainingPixelOps -= ops
	return nil
}

func (st *renderV1State) consumeColorStopOps(stops int) error {
	if stops <= 0 {
		return nil
	}
	ops := int64(stops)
	if ops > st.remainingColorStopOps || ops > st.remainingPixelOps {
		return fmt.Errorf("%w: glyph exceeded gradient color stop budget (%d)", ErrPixelBudgetExceeded, defaultMaxGlyphColorStopOps)
	}
	st.remainingColorStopOps -= ops
	st.remainingPixelOps -= ops
	return nil
}

func (st *renderV1State) getOutline(glyphID uint16) (loadedOutline, error) {
	if ol, ok := st.outlineCache[glyphID]; ok {
		return ol, nil
	}
	ol, err := loadOutline(st.opts.OutlineLoader, glyphID)
	if err != nil {
		return loadedOutline{}, err
	}
	st.outlineCache[glyphID] = ol
	return ol, nil
}

func (st *renderV1State) reserveSurfaceBytes(nBytes int64) (func(), error) {
	if nBytes <= 0 {
		return func() {}, nil
	}
	if nBytes > st.maxSurfaceBytes-st.activeSurfaceBytes {
		return nil, fmt.Errorf("%w: requesting %d bytes with %d/%d bytes active",
			ErrSurfaceMemoryBudgetExceeded, nBytes, st.activeSurfaceBytes, st.maxSurfaceBytes)
	}
	st.activeSurfaceBytes += nBytes
	released := false
	return func() {
		if !released {
			released = true
			st.activeSurfaceBytes -= nBytes
		}
	}, nil
}

func (st *renderV1State) allocSurface(box pixelBox) (*rgbaSurface, func(), error) {
	w, h := box.width(), box.height()
	if w <= 0 || h <= 0 {
		return &rgbaSurface{originX: box.x0, originY: box.y0}, func() {}, nil
	}
	if int64(w) > math.MaxInt64/bytesPerPremulPixel/int64(h) {
		return nil, nil, fmt.Errorf("%w: surface %dx%d overflows byte count", ErrSurfaceMemoryBudgetExceeded, w, h)
	}
	nBytes := int64(w) * int64(h) * bytesPerPremulPixel
	release, err := st.reserveSurfaceBytes(nBytes)
	if err != nil {
		return nil, nil, err
	}
	return &rgbaSurface{
		originX: box.x0,
		originY: box.y0,
		width:   w,
		height:  h,
		pixels:  make([]premulRGBA, w*h),
	}, release, nil
}

func (st *renderV1State) allocMask(box pixelBox) (*alphaMask, func(), error) {
	w, h := box.width(), box.height()
	if w <= 0 || h <= 0 {
		return &alphaMask{originX: box.x0, originY: box.y0}, func() {}, nil
	}
	if int64(w) > math.MaxInt64/int64(h) {
		return nil, nil, fmt.Errorf("%w: mask %dx%d overflows byte count", ErrSurfaceMemoryBudgetExceeded, w, h)
	}
	nBytes := int64(w) * int64(h)
	release, err := st.reserveSurfaceBytes(nBytes)
	if err != nil {
		return nil, nil, err
	}
	return &alphaMask{
		originX: box.x0,
		originY: box.y0,
		width:   w,
		height:  h,
		buf:     make([]byte, w*h),
	}, release, nil
}

func (r *Renderer) renderV1(glyphID uint16, rootPaint Paint, opts RenderOptions) (*RenderedGlyph, error) {
	scaleX, scaleY := resolveScales(opts)
	fg := resolveForeground(opts)
	maxDim := maxCanvasDim(opts)

	st := &renderV1State{
		colr:                  r.colr,
		cpal:                  r.cpal,
		opts:                  opts,
		fg:                    fg,
		scaleX:                scaleX,
		scaleY:                scaleY,
		varCache:              newVariationEvalCache(r.colr, opts.VarCoords),
		activePaints:          make(map[Paint]bool),
		activeGlyphs:          make(map[uint16]bool),
		outlineCache:          make(map[uint16]loadedOutline),
		colorLineCache:        make(map[colorLineRenderKey]*preparedColorLine),
		maxSurfaceBytes:       maxSurfaceBytes(opts),
		remainingPixelOps:     defaultMaxGlyphPixelOps,
		remainingVertexOps:    defaultMaxGlyphVertexOps,
		remainingColorStopOps: defaultMaxGlyphColorStopOps,
	}

	// Evaluate top-level ClipBox if present in ClipList.
	var hasClipBox bool
	var clipFXMin, clipFYMin, clipFXMax, clipFYMax float64
	var clipRect Rect
	if rawClip, ok := r.colr.ClipBoxForGlyph(glyphID); ok && rawClip != nil {
		evalClip := st.varCache.evaluateClipBox(rawClip)
		clipFXMin = float64(evalClip.XMin) * scaleX
		clipFYMin = float64(evalClip.YMin) * scaleY
		clipFXMax = float64(evalClip.XMax) * scaleX
		clipFYMax = float64(evalClip.YMax) * scaleY
		hasClipBox = true
		if !isFinite(clipFXMin) || !isFinite(clipFYMin) || !isFinite(clipFXMax) || !isFinite(clipFYMax) {
			return nil, ErrCanvasTooLarge
		}
		if clipFXMax <= clipFXMin || clipFYMax <= clipFYMin {
			// Empty clip box produces an empty image.
			return encodeSurface(nil, Rect{}, opts.Premultiplied), nil
		}
		if opts.Canvas == nil {
			var err error
			clipRect, err = checkedFloatRect(clipFXMin, clipFYMin, clipFXMax, clipFYMax, maxDim)
			if err != nil {
				return nil, err
			}
		}
	}

	var canvas Rect
	if opts.Canvas != nil {
		canvas = *opts.Canvas
	} else if hasClipBox {
		canvas = clipRect
	} else {
		var bb boundsBuilder
		st.activeGlyphs[glyphID] = true
		err := st.collectBounds(rootPaint, identityMat(), 0, &bb)
		delete(st.activeGlyphs, glyphID)
		if err != nil {
			return nil, err
		}
		if !bb.valid {
			return encodeSurface(nil, Rect{}, opts.Premultiplied), nil
		}
		canvas, err = bb.checkedRect(maxDim)
		if err != nil {
			return nil, err
		}
	}

	if err := validateCanvas(canvas, maxDim); err != nil {
		return nil, err
	}
	w, h := canvas.Width(), canvas.Height()
	if w == 0 || h == 0 {
		return encodeSurface(nil, canvas, opts.Premultiplied), nil
	}

	st.canvas = canvas
	st.f2c = fontToCanvasMat(canvas, scaleX, scaleY)
	st.visitedNodes = 0

	region := pixelBox{x0: 0, y0: 0, x1: w, y1: h}
	if hasClipBox {
		// Restrict active rendering region to the pixel intersection with ClipBox.
		cx0 := maxInt(0, int(clampFloat(math.Floor(clipFXMin)-float64(canvas.MinX), 0, float64(w))))
		cx1 := minInt(w, int(clampFloat(math.Ceil(clipFXMax)-float64(canvas.MinX), 0, float64(w))))
		cy0 := maxInt(0, int(clampFloat(float64(canvas.MaxY)-math.Ceil(clipFYMax), 0, float64(h))))
		cy1 := minInt(h, int(clampFloat(float64(canvas.MaxY)-math.Floor(clipFYMin), 0, float64(h))))
		region = region.intersect(pixelBox{x0: cx0, y0: cy0, x1: cx1, y1: cy1})
	}

	var dst *rgbaSurface
	if !region.empty() {
		var releaseDst func()
		var err error
		dst, releaseDst, err = st.allocSurface(region)
		if err != nil {
			return nil, err
		}
		defer releaseDst()
		st.activeGlyphs[glyphID] = true
		err = st.renderPaint(rootPaint, identityMat(), dst, region, nil, 0)
		delete(st.activeGlyphs, glyphID)
		if err != nil {
			return nil, err
		}

		// Apply exact subpixel clip box coverage along clip edges (and zero outside).
		if hasClipBox {
			if err := st.consumePixelOps(region); err != nil {
				return nil, err
			}
			applyClipBox(dst, canvas, clipFXMin, clipFYMin, clipFXMax, clipFYMax)
		}

		if int64(w) > math.MaxInt64/bytesPerOutputPixel/int64(h) {
			return nil, fmt.Errorf("%w: output %dx%d overflows byte count", ErrSurfaceMemoryBudgetExceeded, w, h)
		}
		releaseOut, err := st.reserveSurfaceBytes(int64(w) * int64(h) * bytesPerOutputPixel)
		if err != nil {
			return nil, err
		}
		defer releaseOut()
	}

	return encodeSurface(dst, canvas, opts.Premultiplied), nil
}

func applyClipBox(dst *rgbaSurface, canvas Rect, fxMin, fyMin, fxMax, fyMax float64) {
	for dy := 0; dy < dst.height; dy++ {
		row := dst.originY + dy
		yHi := float64(canvas.MaxY - row)
		yLo := yHi - 1.0
		yCov := math.Min(yHi, fyMax) - math.Max(yLo, fyMin)
		rowOff := dy * dst.width
		if yCov <= 0 {
			clear(dst.pixels[rowOff : rowOff+dst.width])
			continue
		}
		if yCov > 1 {
			yCov = 1
		}
		for dx := 0; dx < dst.width; dx++ {
			col := dst.originX + dx
			xLo := float64(canvas.MinX + col)
			xHi := xLo + 1.0
			xCov := math.Min(xHi, fxMax) - math.Max(xLo, fxMin)
			if xCov <= 0 {
				dst.pixels[rowOff+dx] = premulRGBA{}
				continue
			}
			if xCov > 1 {
				xCov = 1
			}
			cov := float32(xCov * yCov)
			if cov < 1 {
				p := dst.pixels[rowOff+dx]
				dst.pixels[rowOff+dx] = premulRGBA{
					r: p.r * cov,
					g: p.g * cov,
					b: p.b * cov,
					a: p.a * cov,
				}
			}
		}
	}
}

// collectBounds walks the paint graph to auto-compute Y-up pixel bounds when
// neither opts.Canvas nor a ClipBox is provided.
func (st *renderV1State) collectBounds(p Paint, ctm mat2x3, depth int, bb *boundsBuilder) error {
	if p == nil {
		return nil
	}
	if depth > maxPaintDepth {
		return ErrPaintDepthExceeded
	}
	st.visitedNodes++
	if st.visitedNodes > maxGlyphPaintNodes {
		return ErrPaintNodeLimitExceeded
	}
	comp := isComparablePaint(p)
	if comp {
		if st.activePaints[p] {
			return ErrPaintCycle
		}
		st.activePaints[p] = true
		defer delete(st.activePaints, p)
	}

	switch paint := p.(type) {
	case *PaintColrLayers:
		layers, ok := st.colr.LayerPaints(paint.FirstLayerIndex, paint.NumLayers)
		if !ok {
			return errors.New("COLR paint layer range out of bounds")
		}
		for _, layer := range layers {
			if err := st.collectBounds(layer, ctm, depth+1, bb); err != nil {
				return err
			}
		}
	case *PaintGlyph:
		ol, err := st.getOutline(paint.GlyphID)
		if err != nil {
			return err
		}
		if err := st.consumeVertexOps(outlinePointCount(ol)); err != nil {
			return err
		}
		bb.addOutline(ol, ctm, st.scaleX, st.scaleY)
		// Still walk child to catch cycles/errors.
		return st.collectBounds(paint.Paint, ctm, depth+1, bb)
	case *PaintColrGlyph:
		if st.activeGlyphs[paint.GlyphID] {
			return ErrPaintCycle
		}
		rec, ok := st.colr.BaseGlyphV1Records[paint.GlyphID]
		if !ok || rec.Paint == nil {
			return nil
		}
		st.activeGlyphs[paint.GlyphID] = true
		defer delete(st.activeGlyphs, paint.GlyphID)
		return st.collectBounds(rec.Paint, ctm, depth+1, bb)
	case *PaintComposite:
		if err := validateCompositeMode(paint.CompositeMode); err != nil {
			return err
		}
		if err := st.collectBounds(paint.BackdropPaint, ctm, depth+1, bb); err != nil {
			return err
		}
		return st.collectBounds(paint.SourcePaint, ctm, depth+1, bb)
	case *PaintSolid, *PaintVarSolid,
		*PaintLinearGradient, *PaintVarLinearGradient,
		*PaintRadialGradient, *PaintVarRadialGradient,
		*PaintSweepGradient, *PaintVarSweepGradient:
		return nil
	default:
		child, m, ok, err := st.evalTransformPaint(p)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		return st.collectBounds(child, ctm.mul(m), depth+1, bb)
	}
	return nil
}

// renderPaint renders p into dst (compositing SrcOver onto dst within region).
// If mask != nil, it covers at least region and modulates source alpha
// by mask.buf[(y-mask.originY)*mask.width + (x-mask.originX)] / 255.0.
func (st *renderV1State) renderPaint(p Paint, ctm mat2x3, dst *rgbaSurface, region pixelBox, mask *alphaMask, depth int) error {
	if p == nil || region.empty() {
		return nil
	}
	if depth > maxPaintDepth {
		return ErrPaintDepthExceeded
	}
	st.visitedNodes++
	if st.visitedNodes > maxGlyphPaintNodes {
		return ErrPaintNodeLimitExceeded
	}
	comp := isComparablePaint(p)
	if comp {
		if st.activePaints[p] {
			return ErrPaintCycle
		}
		st.activePaints[p] = true
		defer delete(st.activePaints, p)
	}

	switch paint := p.(type) {
	case *PaintColrLayers:
		layers, ok := st.colr.LayerPaints(paint.FirstLayerIndex, paint.NumLayers)
		if !ok {
			return errors.New("COLR paint layer range out of bounds")
		}
		if mask == nil {
			for _, layer := range layers {
				if err := st.renderPaint(layer, ctm, dst, region, nil, depth+1); err != nil {
					return err
				}
			}
			return nil
		}
		// Masked PaintColrLayers: render layers unmasked into temp tightly sized to region, then apply mask.
		tmp, releaseTmp, err := st.allocSurface(region)
		if err != nil {
			return err
		}
		defer releaseTmp()
		for _, layer := range layers {
			if err := st.renderPaint(layer, ctm, tmp, region, nil, depth+1); err != nil {
				return err
			}
		}
		if err := st.consumePixelOps(region); err != nil {
			return err
		}
		compositeSurfaceMasked(dst, tmp, mask, region)
		return nil

	case *PaintSolid:
		if err := st.consumePixelOps(region); err != nil {
			return err
		}
		col := resolveColor(st.cpal, st.opts.PaletteIndex, paint.PaletteIndex, st.fg, float64(clampF2Dot1401(paint.Alpha)))
		fillSolid(dst, col, mask, region)
		return nil

	case *PaintVarSolid:
		if err := st.consumePixelOps(region); err != nil {
			return err
		}
		alpha := clampF2Dot1401(st.varCache.addDeltaF2Dot14(paint.Alpha, paint.VarIndexBase, 0))
		col := resolveColor(st.cpal, st.opts.PaletteIndex, paint.PaletteIndex, st.fg, float64(alpha))
		fillSolid(dst, col, mask, region)
		return nil

	case *PaintLinearGradient:
		if err := st.consumePixelOps(region); err != nil {
			return err
		}
		cl, err := st.getPreparedColorLine(paint.ColorLine, false)
		if err != nil {
			return err
		}
		st.renderLinearGradient(dst, ctm, region, mask, cl,
			float64(paint.X0), float64(paint.Y0),
			float64(paint.X1), float64(paint.Y1),
			float64(paint.X2), float64(paint.Y2))
		return nil

	case *PaintVarLinearGradient:
		if err := st.consumePixelOps(region); err != nil {
			return err
		}
		cl, err := st.getPreparedColorLine(paint.ColorLine, true)
		if err != nil {
			return err
		}
		x0 := float64(st.varCache.addDeltaInt16(paint.X0, paint.VarIndexBase, 0))
		y0 := float64(st.varCache.addDeltaInt16(paint.Y0, paint.VarIndexBase, 1))
		x1 := float64(st.varCache.addDeltaInt16(paint.X1, paint.VarIndexBase, 2))
		y1 := float64(st.varCache.addDeltaInt16(paint.Y1, paint.VarIndexBase, 3))
		x2 := float64(st.varCache.addDeltaInt16(paint.X2, paint.VarIndexBase, 4))
		y2 := float64(st.varCache.addDeltaInt16(paint.Y2, paint.VarIndexBase, 5))
		st.renderLinearGradient(dst, ctm, region, mask, cl, x0, y0, x1, y1, x2, y2)
		return nil

	case *PaintRadialGradient:
		if err := st.consumePixelOps(region); err != nil {
			return err
		}
		cl, err := st.getPreparedColorLine(paint.ColorLine, false)
		if err != nil {
			return err
		}
		st.renderRadialGradient(dst, ctm, region, mask, cl,
			float64(paint.X0), float64(paint.Y0), float64(paint.R0),
			float64(paint.X1), float64(paint.Y1), float64(paint.R1))
		return nil

	case *PaintVarRadialGradient:
		if err := st.consumePixelOps(region); err != nil {
			return err
		}
		cl, err := st.getPreparedColorLine(paint.ColorLine, true)
		if err != nil {
			return err
		}
		x0 := float64(st.varCache.addDeltaInt16(paint.X0, paint.VarIndexBase, 0))
		y0 := float64(st.varCache.addDeltaInt16(paint.Y0, paint.VarIndexBase, 1))
		r0 := float64(st.varCache.addDeltaUint16(paint.R0, paint.VarIndexBase, 2))
		x1 := float64(st.varCache.addDeltaInt16(paint.X1, paint.VarIndexBase, 3))
		y1 := float64(st.varCache.addDeltaInt16(paint.Y1, paint.VarIndexBase, 4))
		r1 := float64(st.varCache.addDeltaUint16(paint.R1, paint.VarIndexBase, 5))
		st.renderRadialGradient(dst, ctm, region, mask, cl, x0, y0, r0, x1, y1, r1)
		return nil

	case *PaintSweepGradient:
		if err := st.consumePixelOps(region); err != nil {
			return err
		}
		cl, err := st.getPreparedColorLine(paint.ColorLine, false)
		if err != nil {
			return err
		}
		return st.renderSweepGradient(dst, ctm, region, mask, cl,
			float64(paint.CenterX), float64(paint.CenterY),
			float64(paint.StartAngle), float64(paint.EndAngle))

	case *PaintVarSweepGradient:
		if err := st.consumePixelOps(region); err != nil {
			return err
		}
		cl, err := st.getPreparedColorLine(paint.ColorLine, true)
		if err != nil {
			return err
		}
		cx := float64(st.varCache.addDeltaInt16(paint.CenterX, paint.VarIndexBase, 0))
		cy := float64(st.varCache.addDeltaInt16(paint.CenterY, paint.VarIndexBase, 1))
		sa := float64(st.varCache.addDeltaF2Dot14(paint.StartAngle, paint.VarIndexBase, 2))
		ea := float64(st.varCache.addDeltaF2Dot14(paint.EndAngle, paint.VarIndexBase, 3))
		return st.renderSweepGradient(dst, ctm, region, mask, cl, cx, cy, sa, ea)

	case *PaintGlyph:
		return st.renderPaintGlyph(paint, ctm, dst, region, mask, depth)

	case *PaintColrGlyph:
		if st.activeGlyphs[paint.GlyphID] {
			return ErrPaintCycle
		}
		rec, ok := st.colr.BaseGlyphV1Records[paint.GlyphID]
		if !ok || rec.Paint == nil {
			return nil
		}
		st.activeGlyphs[paint.GlyphID] = true
		defer delete(st.activeGlyphs, paint.GlyphID)
		return st.renderPaint(rec.Paint, ctm, dst, region, mask, depth+1)

	case *PaintComposite:
		if err := validateCompositeMode(paint.CompositeMode); err != nil {
			return err
		}
		backdrop, releaseBackdrop, err := st.allocSurface(region)
		if err != nil {
			return err
		}
		defer releaseBackdrop()
		if err := st.renderPaint(paint.BackdropPaint, ctm, backdrop, region, nil, depth+1); err != nil {
			return err
		}
		source, releaseSource, err := st.allocSurface(region)
		if err != nil {
			return err
		}
		defer releaseSource()
		if err := st.renderPaint(paint.SourcePaint, ctm, source, region, nil, depth+1); err != nil {
			return err
		}
		if err := st.consumePixelOps(region); err != nil {
			return err
		}
		mode := paint.CompositeMode
		for y := region.y0; y < region.y1; y++ {
			dstRow := (y - dst.originY) * dst.width
			srcRow := (y - source.originY) * source.width
			bgRow := (y - backdrop.originY) * backdrop.width
			var maskRow int
			if mask != nil {
				maskRow = (y - mask.originY) * mask.width
			}
			for x := region.x0; x < region.x1; x++ {
				blended := compositePixel(
					source.pixels[srcRow+(x-source.originX)],
					backdrop.pixels[bgRow+(x-backdrop.originX)],
					mode,
				)
				if mask != nil {
					cov := mask.buf[maskRow+(x-mask.originX)]
					if cov == 0 {
						continue
					}
					if cov < 255 {
						cf := float32(cov) / 255.0
						blended.r *= cf
						blended.g *= cf
						blended.b *= cf
						blended.a *= cf
					}
				}
				if blended.a > 0 {
					dstIdx := dstRow + (x - dst.originX)
					dst.pixels[dstIdx] = compositeSrcOver(blended, dst.pixels[dstIdx])
				}
			}
		}
		return nil

	default:
		child, m, ok, err := st.evalTransformPaint(p)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		return st.renderPaint(child, ctm.mul(m), dst, region, mask, depth+1)
	}
}

func (st *renderV1State) evalTransformPaint(p Paint) (child Paint, m mat2x3, ok bool, err error) {
	vc := st.varCache
	switch paint := p.(type) {
	case *PaintTransform:
		t := paint.Transform
		m = mat2x3{
			xx: float64(t.XX), xy: float64(t.XY), dx: float64(t.DX),
			yx: float64(t.YX), yy: float64(t.YY), dy: float64(t.DY),
		}
		return paint.Paint, m, m.isFinite(), nil
	case *PaintVarTransform:
		t := paint.Transform
		m = mat2x3{
			xx: float64(vc.addDeltaFixed1616(t.XX, paint.VarIndexBase, 0)),
			yx: float64(vc.addDeltaFixed1616(t.YX, paint.VarIndexBase, 1)),
			xy: float64(vc.addDeltaFixed1616(t.XY, paint.VarIndexBase, 2)),
			yy: float64(vc.addDeltaFixed1616(t.YY, paint.VarIndexBase, 3)),
			dx: float64(vc.addDeltaFixed1616(t.DX, paint.VarIndexBase, 4)),
			dy: float64(vc.addDeltaFixed1616(t.DY, paint.VarIndexBase, 5)),
		}
		return paint.Paint, m, m.isFinite(), nil
	case *PaintTranslate:
		return paint.Paint, translateMat(float64(paint.DX), float64(paint.DY)), true, nil
	case *PaintVarTranslate:
		dx := float64(vc.addDeltaInt16(paint.DX, paint.VarIndexBase, 0))
		dy := float64(vc.addDeltaInt16(paint.DY, paint.VarIndexBase, 1))
		return paint.Paint, translateMat(dx, dy), true, nil
	case *PaintScale:
		return paint.Paint, scaleMat(float64(paint.ScaleX), float64(paint.ScaleY)), true, nil
	case *PaintVarScale:
		sx := float64(vc.addDeltaF2Dot14(paint.ScaleX, paint.VarIndexBase, 0))
		sy := float64(vc.addDeltaF2Dot14(paint.ScaleY, paint.VarIndexBase, 1))
		return paint.Paint, scaleMat(sx, sy), true, nil
	case *PaintScaleAroundCenter:
		return paint.Paint, scaleAroundMat(float64(paint.ScaleX), float64(paint.ScaleY), float64(paint.CenterX), float64(paint.CenterY)), true, nil
	case *PaintVarScaleAroundCenter:
		sx := float64(vc.addDeltaF2Dot14(paint.ScaleX, paint.VarIndexBase, 0))
		sy := float64(vc.addDeltaF2Dot14(paint.ScaleY, paint.VarIndexBase, 1))
		cx := float64(vc.addDeltaInt16(paint.CenterX, paint.VarIndexBase, 2))
		cy := float64(vc.addDeltaInt16(paint.CenterY, paint.VarIndexBase, 3))
		return paint.Paint, scaleAroundMat(sx, sy, cx, cy), true, nil
	case *PaintScaleUniform:
		s := float64(paint.Scale)
		return paint.Paint, scaleMat(s, s), true, nil
	case *PaintVarScaleUniform:
		s := float64(vc.addDeltaF2Dot14(paint.Scale, paint.VarIndexBase, 0))
		return paint.Paint, scaleMat(s, s), true, nil
	case *PaintScaleUniformAroundCenter:
		s := float64(paint.Scale)
		return paint.Paint, scaleAroundMat(s, s, float64(paint.CenterX), float64(paint.CenterY)), true, nil
	case *PaintVarScaleUniformAroundCenter:
		s := float64(vc.addDeltaF2Dot14(paint.Scale, paint.VarIndexBase, 0))
		cx := float64(vc.addDeltaInt16(paint.CenterX, paint.VarIndexBase, 1))
		cy := float64(vc.addDeltaInt16(paint.CenterY, paint.VarIndexBase, 2))
		return paint.Paint, scaleAroundMat(s, s, cx, cy), true, nil
	case *PaintRotate:
		return paint.Paint, rotateMat(float64(paint.Angle)), true, nil
	case *PaintVarRotate:
		a := float64(vc.addDeltaF2Dot14(paint.Angle, paint.VarIndexBase, 0))
		return paint.Paint, rotateMat(a), true, nil
	case *PaintRotateAroundCenter:
		return paint.Paint, rotateAroundMat(float64(paint.Angle), float64(paint.CenterX), float64(paint.CenterY)), true, nil
	case *PaintVarRotateAroundCenter:
		a := float64(vc.addDeltaF2Dot14(paint.Angle, paint.VarIndexBase, 0))
		cx := float64(vc.addDeltaInt16(paint.CenterX, paint.VarIndexBase, 1))
		cy := float64(vc.addDeltaInt16(paint.CenterY, paint.VarIndexBase, 2))
		return paint.Paint, rotateAroundMat(a, cx, cy), true, nil
	case *PaintSkew:
		m, ok = skewMat(float64(paint.XSkewAngle), float64(paint.YSkewAngle))
		return paint.Paint, m, ok, nil
	case *PaintVarSkew:
		ax := float64(vc.addDeltaF2Dot14(paint.XSkewAngle, paint.VarIndexBase, 0))
		ay := float64(vc.addDeltaF2Dot14(paint.YSkewAngle, paint.VarIndexBase, 1))
		m, ok = skewMat(ax, ay)
		return paint.Paint, m, ok, nil
	case *PaintSkewAroundCenter:
		m, ok = skewAroundMat(float64(paint.XSkewAngle), float64(paint.YSkewAngle), float64(paint.CenterX), float64(paint.CenterY))
		return paint.Paint, m, ok, nil
	case *PaintVarSkewAroundCenter:
		ax := float64(vc.addDeltaF2Dot14(paint.XSkewAngle, paint.VarIndexBase, 0))
		ay := float64(vc.addDeltaF2Dot14(paint.YSkewAngle, paint.VarIndexBase, 1))
		cx := float64(vc.addDeltaInt16(paint.CenterX, paint.VarIndexBase, 2))
		cy := float64(vc.addDeltaInt16(paint.CenterY, paint.VarIndexBase, 3))
		m, ok = skewAroundMat(ax, ay, cx, cy)
		return paint.Paint, m, ok, nil
	default:
		return nil, mat2x3{}, false, fmt.Errorf("unsupported paint type %T", p)
	}
}

func (st *renderV1State) renderPaintGlyph(paint *PaintGlyph, ctm mat2x3, dst *rgbaSurface, region pixelBox, parentMask *alphaMask, depth int) error {
	ol, err := st.getOutline(paint.GlyphID)
	if err != nil {
		return err
	}
	numPts := outlinePointCount(ol)
	if err := st.consumeVertexOps(numPts); err != nil {
		return err
	}
	totalM := st.f2c.mul(ctm)
	maskBox, ok := outlineCanvasBounds(ol, totalM, region)
	if !ok {
		return nil
	}
	if err := st.consumeVertexOps(numPts); err != nil {
		return err
	}
	maskW, maskH := maskBox.width(), maskBox.height()
	localM := translateMat(-float64(maskBox.x0), -float64(maskBox.y0)).mul(totalM)
	tOutline, ok := transformOutlineToCanvas(ol, localM, maskW, maskH)
	if !ok {
		return nil
	}
	if st.opts.Rasterizer == nil {
		return ErrNilRasterizer
	}

	if err := st.consumePixelOps(maskBox); err != nil {
		return err
	}
	glyphMask, releaseMask, err := st.allocMask(maskBox)
	if err != nil {
		return err
	}
	defer releaseMask()

	bmp := &alphaMaskBitmap{width: maskW, rows: maskH, buf: glyphMask.buf, mode: api.MODE_GRAY}
	if err := st.opts.Rasterizer.Render(tOutline, bmp); err != nil {
		return err
	}

	// Combine with parent mask (if nested PaintGlyph) and compute tight active box.
	tight := pixelBox{x0: maskBox.x1, y0: maskBox.y1, x1: maskBox.x0, y1: maskBox.y0}
	for y := maskBox.y0; y < maskBox.y1; y++ {
		mRow := (y - glyphMask.originY) * glyphMask.width
		var pRow int
		if parentMask != nil {
			pRow = (y - parentMask.originY) * parentMask.width
		}
		for x := maskBox.x0; x < maskBox.x1; x++ {
			mIdx := mRow + (x - glyphMask.originX)
			cov := glyphMask.buf[mIdx]
			if parentMask != nil {
				cov = byte((uint32(cov)*uint32(parentMask.buf[pRow+(x-parentMask.originX)]) + 127) / 255)
				glyphMask.buf[mIdx] = cov
			}
			if cov != 0 {
				if x < tight.x0 {
					tight.x0 = x
				}
				if x+1 > tight.x1 {
					tight.x1 = x + 1
				}
				if y < tight.y0 {
					tight.y0 = y
				}
				if y+1 > tight.y1 {
					tight.y1 = y + 1
				}
			}
		}
	}
	if tight.empty() {
		return nil
	}

	return st.renderPaint(paint.Paint, ctm, dst, tight, glyphMask, depth+1)
}

func fillSolid(dst *rgbaSurface, col premulRGBA, mask *alphaMask, region pixelBox) {
	if col.a <= 0 {
		return
	}
	for y := region.y0; y < region.y1; y++ {
		dstRow := (y - dst.originY) * dst.width
		var maskRow int
		if mask != nil {
			maskRow = (y - mask.originY) * mask.width
		}
		for x := region.x0; x < region.x1; x++ {
			src := col
			if mask != nil {
				cov := mask.buf[maskRow+(x-mask.originX)]
				if cov == 0 {
					continue
				}
				if cov < 255 {
					cf := float32(cov) / 255.0
					src.r *= cf
					src.g *= cf
					src.b *= cf
					src.a *= cf
				}
			}
			dstIdx := dstRow + (x - dst.originX)
			dst.pixels[dstIdx] = compositeSrcOver(src, dst.pixels[dstIdx])
		}
	}
}

func compositeSurfaceMasked(dst, src *rgbaSurface, mask *alphaMask, region pixelBox) {
	for y := region.y0; y < region.y1; y++ {
		dstRow := (y - dst.originY) * dst.width
		srcRow := (y - src.originY) * src.width
		maskRow := (y - mask.originY) * mask.width
		for x := region.x0; x < region.x1; x++ {
			cov := mask.buf[maskRow+(x-mask.originX)]
			if cov == 0 {
				continue
			}
			p := src.pixels[srcRow+(x-src.originX)]
			if p.a <= 0 {
				continue
			}
			if cov < 255 {
				cf := float32(cov) / 255.0
				p.r *= cf
				p.g *= cf
				p.b *= cf
				p.a *= cf
			}
			dstIdx := dstRow + (x - dst.originX)
			dst.pixels[dstIdx] = compositeSrcOver(p, dst.pixels[dstIdx])
		}
	}
}

// --- Gradient evaluation ---

type resolvedStop struct {
	offset float64
	color  premulRGBA
}

type preparedColorLine struct {
	extend   uint8
	stops    []resolvedStop
	tMin     float64
	tMax     float64
	span     float64
	reversed *preparedColorLine
}

func (st *renderV1State) getPreparedColorLine(line ColorLine, variable bool) (*preparedColorLine, error) {
	n := len(line.ColorStops)
	if n == 0 {
		return &preparedColorLine{extend: line.Extend}, nil
	}
	key := colorLineRenderKey{
		firstStop: &line.ColorStops[0],
		numStops:  n,
		extend:    line.Extend,
		variable:  variable,
	}
	if cl, ok := st.colorLineCache[key]; ok {
		return cl, nil
	}
	if err := st.consumeColorStopOps(n); err != nil {
		return nil, err
	}
	stops := make([]resolvedStop, n)
	sorted := true
	for i, s := range line.ColorStops {
		stopOffset := s.StopOffset
		alpha := clampF2Dot1401(s.Alpha)
		if variable {
			stopOffset = st.varCache.addDeltaF2Dot14(s.StopOffset, s.VarIndexBase, 0)
			alpha = clampF2Dot1401(st.varCache.addDeltaF2Dot14(s.Alpha, s.VarIndexBase, 1))
		}
		off := float64(stopOffset)
		stops[i] = resolvedStop{
			offset: off,
			color:  resolveColor(st.cpal, st.opts.PaletteIndex, s.PaletteIndex, st.fg, float64(alpha)),
		}
		if i > 0 && off < stops[i-1].offset {
			sorted = false
		}
	}
	if !sorted {
		sort.SliceStable(stops, func(i, j int) bool {
			return stops[i].offset < stops[j].offset
		})
	}
	tMin := stops[0].offset
	tMax := stops[n-1].offset
	cl := &preparedColorLine{
		extend: line.Extend,
		stops:  stops,
		tMin:   tMin,
		tMax:   tMax,
		span:   tMax - tMin,
	}
	st.colorLineCache[key] = cl
	return cl, nil
}

func (st *renderV1State) getReversedColorLine(cl *preparedColorLine) (*preparedColorLine, error) {
	if cl.reversed != nil {
		return cl.reversed, nil
	}
	n := len(cl.stops)
	if err := st.consumeColorStopOps(n); err != nil {
		return nil, err
	}
	rev := make([]resolvedStop, n)
	for i := 0; i < n; i++ {
		s := cl.stops[n-1-i]
		if cl.span > 0 {
			s.offset = cl.tMin + (cl.tMax - s.offset)
		}
		rev[i] = s
	}
	cl.reversed = &preparedColorLine{
		extend: cl.extend,
		stops:  rev,
		tMin:   cl.tMin,
		tMax:   cl.tMax,
		span:   cl.span,
	}
	return cl.reversed, nil
}

// sample evaluates the color line at parameter t (in original stop-offset space).
// Returns (color, true) or (zero, false) when nothing should be painted.
func (cl *preparedColorLine) sample(t float64) (premulRGBA, bool) {
	n := len(cl.stops)
	if n == 0 || !isFinite(t) {
		return premulRGBA{}, false
	}
	if n == 1 {
		return cl.stops[0].color, true
	}

	if cl.span <= 0 {
		switch cl.extend {
		case ExtendRepeat, ExtendReflect:
			return premulRGBA{}, false
		default: // ExtendPad (and unknown -> pad per OpenType spec)
			if t < cl.tMin {
				return cl.stops[0].color, true
			}
			return cl.stops[n-1].color, true
		}
	}

	switch cl.extend {
	case ExtendRepeat:
		u := (t - cl.tMin) / cl.span
		u -= math.Floor(u)
		t = cl.tMin + u*cl.span
	case ExtendReflect:
		u := (t - cl.tMin) / cl.span
		m := u - 2.0*math.Floor(u*0.5)
		if m > 1.0 {
			m = 2.0 - m
		}
		t = cl.tMin + m*cl.span
	default: // ExtendPad
		if t <= cl.tMin {
			return cl.stops[0].color, true
		}
		if t >= cl.tMax {
			return cl.stops[n-1].color, true
		}
	}

	return cl.interpolateClamped(t), true
}

// sampleUnit evaluates a normalized [0, 1] color line directly without re-applying extend.
func (cl *preparedColorLine) sampleUnit(u float64) premulRGBA {
	n := len(cl.stops)
	if n == 0 {
		return premulRGBA{}
	}
	if n == 1 || u <= 0 {
		return cl.stops[0].color
	}
	if u >= 1 {
		return cl.stops[n-1].color
	}
	return cl.interpolateClamped(cl.tMin + u*cl.span)
}

func (cl *preparedColorLine) interpolateClamped(t float64) premulRGBA {
	stops := cl.stops
	n := len(stops)
	if t <= stops[0].offset {
		return stops[0].color
	}
	if t >= stops[n-1].offset {
		return stops[n-1].color
	}
	// Find first stop with offset > t.
	hi := sort.Search(n, func(i int) bool {
		return stops[i].offset > t
	})
	if hi <= 0 {
		return stops[0].color
	}
	if hi >= n {
		return stops[n-1].color
	}
	lo := hi - 1
	d := stops[hi].offset - stops[lo].offset
	if d <= 0 {
		return stops[lo].color
	}
	f := float32((t - stops[lo].offset) / d)
	invF := 1.0 - f
	c0, c1 := stops[lo].color, stops[hi].color
	return premulRGBA{
		r: c0.r*invF + c1.r*f,
		g: c0.g*invF + c1.g*f,
		b: c0.b*invF + c1.b*f,
		a: c0.a*invF + c1.a*f,
	}
}

func (st *renderV1State) renderLinearGradient(dst *rgbaSurface, ctm mat2x3, region pixelBox, mask *alphaMask, cl *preparedColorLine, x0, y0, x1, y1, x2, y2 float64) {
	if cl == nil || len(cl.stops) == 0 {
		return
	}
	invTotal, ok := st.f2c.mul(ctm).invert()
	if !ok {
		return
	}
	// Vector from p0 to p1 and rotation/iso-line vector from p0 to p2.
	// Iso-lines are parallel to v2 = p2 - p0, so normal n = (-v2.y, v2.x).
	// Parameter t(p) = ((p - p0) · n) / ((p1 - p0) · n).
	v1x, v1y := x1-x0, y1-y0
	v2x, v2y := x2-x0, y2-y0
	nx, ny := -v2y, v2x
	denom := v1x*nx + v1y*ny
	if !isFinite(denom) || math.Abs(denom) < 1e-12 {
		return
	}
	invDenom := 1.0 / denom

	for y := region.y0; y < region.y1; y++ {
		py := float64(y) + 0.5
		dstRow := (y - dst.originY) * dst.width
		var maskRow int
		if mask != nil {
			maskRow = (y - mask.originY) * mask.width
		}
		for x := region.x0; x < region.x1; x++ {
			var cov byte = 255
			if mask != nil {
				cov = mask.buf[maskRow+(x-mask.originX)]
				if cov == 0 {
					continue
				}
			}
			gx, gy := invTotal.apply(float64(x)+0.5, py)
			t := ((gx-x0)*nx + (gy-y0)*ny) * invDenom
			col, ok := cl.sample(t)
			if !ok || col.a <= 0 {
				continue
			}
			if cov < 255 {
				cf := float32(cov) / 255.0
				col.r *= cf
				col.g *= cf
				col.b *= cf
				col.a *= cf
			}
			dstIdx := dstRow + (x - dst.originX)
			dst.pixels[dstIdx] = compositeSrcOver(col, dst.pixels[dstIdx])
		}
	}
}

func (st *renderV1State) renderRadialGradient(dst *rgbaSurface, ctm mat2x3, region pixelBox, mask *alphaMask, cl *preparedColorLine, x0, y0, r0, x1, y1, r1 float64) {
	if cl == nil || len(cl.stops) == 0 {
		return
	}
	invTotal, ok := st.f2c.mul(ctm).invert()
	if !ok {
		return
	}
	dx := x1 - x0
	dy := y1 - y0
	dr := r1 - r0
	// Coincident circles with identical radii define no gradient.
	if math.Abs(dx) < 1e-12 && math.Abs(dy) < 1e-12 && math.Abs(dr) < 1e-12 {
		return
	}

	A := dx*dx + dy*dy - dr*dr
	const eps = 1e-9

	for y := region.y0; y < region.y1; y++ {
		py := float64(y) + 0.5
		dstRow := (y - dst.originY) * dst.width
		var maskRow int
		if mask != nil {
			maskRow = (y - mask.originY) * mask.width
		}
		for x := region.x0; x < region.x1; x++ {
			var cov byte = 255
			if mask != nil {
				cov = mask.buf[maskRow+(x-mask.originX)]
				if cov == 0 {
					continue
				}
			}
			gx, gy := invTotal.apply(float64(x)+0.5, py)
			px := gx - x0
			pyLocal := gy - y0

			B := px*dx + pyLocal*dy + r0*dr
			C := px*px + pyLocal*pyLocal - r0*r0

			var t float64
			var valid bool
			if math.Abs(A) < 1e-12 {
				if math.Abs(B) >= 1e-12 {
					cand := C / (2.0 * B)
					if r0+cand*dr >= -eps {
						t = cand
						valid = true
					}
				}
			} else {
				D := B*B - A*C
				if D >= -eps {
					if D < 0 {
						D = 0
					}
					sqrtD := math.Sqrt(D)
					t1 := (B + sqrtD) / A
					t2 := (B - sqrtD) / A
					// Larger t paints on top per OpenType COLR v1 spec.
					if t1 < t2 {
						t1, t2 = t2, t1
					}
					if r0+t1*dr >= -eps {
						t = t1
						valid = true
					} else if r0+t2*dr >= -eps {
						t = t2
						valid = true
					}
				}
			}
			if !valid {
				continue
			}

			col, ok := cl.sample(t)
			if !ok || col.a <= 0 {
				continue
			}
			if cov < 255 {
				cf := float32(cov) / 255.0
				col.r *= cf
				col.g *= cf
				col.b *= cf
				col.a *= cf
			}
			dstIdx := dstRow + (x - dst.originX)
			dst.pixels[dstIdx] = compositeSrcOver(col, dst.pixels[dstIdx])
		}
	}
}

func (st *renderV1State) renderSweepGradient(dst *rgbaSurface, ctm mat2x3, region pixelBox, mask *alphaMask, cl *preparedColorLine, cx, cy, startAngleHalfTurns, endAngleHalfTurns float64) error {
	if cl == nil || len(cl.stops) == 0 {
		return nil
	}
	n := len(cl.stops)
	invTotal, ok := st.f2c.mul(ctm).invert()
	if !ok {
		return nil
	}

	// Single stop paints solid everywhere unless start == end with repeat/reflect.
	a0Deg := startAngleHalfTurns * 180.0
	a1Deg := endAngleHalfTurns * 180.0
	if a0Deg == a1Deg {
		if cl.extend == ExtendRepeat || cl.extend == ExtendReflect {
			return nil
		}
		if n == 1 {
			fillSolid(dst, cl.stops[0].color, mask, region)
			return nil
		}
	}
	if n == 1 {
		fillSolid(dst, cl.stops[0].color, mask, region)
		return nil
	}

	// Normalize stop range [tMin, tMax] onto effective angular interval [effStart, effEnd].
	delta := a1Deg - a0Deg
	effStart := a0Deg + cl.tMin*delta
	effEnd := a0Deg + cl.tMax*delta
	stops := cl.stops

	// Ensure counter-clockwise orientation (effEnd >= effStart); if reversed, flip stops.
	if effEnd < effStart {
		effStart, effEnd = effEnd, effStart
		var err error
		cl, err = st.getReversedColorLine(cl)
		if err != nil {
			return err
		}
		stops = cl.stops
	}
	angSpan := effEnd - effStart

	if angSpan <= 1e-12 {
		if cl.extend == ExtendRepeat || cl.extend == ExtendReflect {
			return nil
		}
	}

	const radToDeg = 180.0 / math.Pi
	for y := region.y0; y < region.y1; y++ {
		py := float64(y) + 0.5
		dstRow := (y - dst.originY) * dst.width
		var maskRow int
		if mask != nil {
			maskRow = (y - mask.originY) * mask.width
		}
		for x := region.x0; x < region.x1; x++ {
			var cov byte = 255
			if mask != nil {
				cov = mask.buf[maskRow+(x-mask.originX)]
				if cov == 0 {
					continue
				}
			}
			gx, gy := invTotal.apply(float64(x)+0.5, py)
			theta := math.Atan2(gy-cy, gx-cx) * radToDeg
			if theta < 0 {
				theta += 360.0
			}
			rel := math.Mod(theta-effStart, 360.0)
			if rel < 0 {
				rel += 360.0
			}

			var col premulRGBA
			if angSpan <= 1e-12 {
				// Hard step at effStart under ExtendPad.
				if rel < 180.0 {
					col = stops[n-1].color
				} else {
					col = stops[0].color
				}
			} else if rel <= angSpan {
				ang := rel
				if angSpan > 360.0 {
					// Later revolutions override earlier ones.
					k := math.Floor((angSpan - rel) / 360.0)
					ang = rel + k*360.0
				}
				col = cl.sampleUnit(ang / angSpan)
			} else {
				// Outside [effStart, effEnd] (only possible when angSpan < 360).
				switch cl.extend {
				case ExtendRepeat:
					q := rel / angSpan
					col = cl.sampleUnit(q - math.Floor(q))
				case ExtendReflect:
					q := rel / angSpan
					m := q - 2.0*math.Floor(q*0.5)
					if m > 1.0 {
						m = 2.0 - m
					}
					col = cl.sampleUnit(m)
				default: // ExtendPad: pad with nearest edge stop.
					if rel-angSpan <= 360.0-rel {
						col = stops[n-1].color
					} else {
						col = stops[0].color
					}
				}
			}

			if col.a <= 0 {
				continue
			}
			if cov < 255 {
				cf := float32(cov) / 255.0
				col.r *= cf
				col.g *= cf
				col.b *= cf
				col.a *= cf
			}
			dstIdx := dstRow + (x - dst.originX)
			dst.pixels[dstIdx] = compositeSrcOver(col, dst.pixels[dstIdx])
		}
	}
	return nil
}

// --- Porter-Duff and W3C Blend Mode Compositing (0..27) ---

func compositeSrcOver(src, dst premulRGBA) premulRGBA {
	if src.a <= 0 {
		return dst
	}
	if src.a >= 1 || dst.a <= 0 {
		return src
	}
	invSa := 1.0 - src.a
	return premulRGBA{
		r: src.r + dst.r*invSa,
		g: src.g + dst.g*invSa,
		b: src.b + dst.b*invSa,
		a: src.a + dst.a*invSa,
	}
}

func compositePixel(src, dst premulRGBA, mode uint8) premulRGBA {
	sr, sg, sb, sa := float64(src.r), float64(src.g), float64(src.b), float64(src.a)
	dr, dg, db, da := float64(dst.r), float64(dst.g), float64(dst.b), float64(dst.a)

	switch mode {
	case CompositeClear:
		return premulRGBA{}
	case CompositeSrc:
		return src
	case CompositeDest:
		return dst
	case CompositeSrcOver:
		invSa := 1.0 - sa
		return makePremul(sr+dr*invSa, sg+dg*invSa, sb+db*invSa, sa+da*invSa)
	case CompositeDestOver:
		invDa := 1.0 - da
		return makePremul(sr*invDa+dr, sg*invDa+dg, sb*invDa+db, sa*invDa+da)
	case CompositeSrcIn:
		return makePremul(sr*da, sg*da, sb*da, sa*da)
	case CompositeDestIn:
		return makePremul(dr*sa, dg*sa, db*sa, da*sa)
	case CompositeSrcOut:
		invDa := 1.0 - da
		return makePremul(sr*invDa, sg*invDa, sb*invDa, sa*invDa)
	case CompositeDestOut:
		invSa := 1.0 - sa
		return makePremul(dr*invSa, dg*invSa, db*invSa, da*invSa)
	case CompositeSrcAtop:
		invSa := 1.0 - sa
		return makePremul(sr*da+dr*invSa, sg*da+dg*invSa, sb*da+db*invSa, da)
	case CompositeDestAtop:
		invDa := 1.0 - da
		return makePremul(sr*invDa+dr*sa, sg*invDa+dg*sa, sb*invDa+db*sa, sa)
	case CompositeXor:
		invSa := 1.0 - sa
		invDa := 1.0 - da
		return makePremul(sr*invDa+dr*invSa, sg*invDa+dg*invSa, sb*invDa+db*invSa, sa*invDa+da*invSa)
	case CompositePlus:
		return makePremul(
			math.Min(1.0, sr+dr),
			math.Min(1.0, sg+dg),
			math.Min(1.0, sb+db),
			math.Min(1.0, sa+da),
		)
	}

	// Blend modes (13..27) follow W3C Compositing and Blending Level 1:
	//   ao = sa + da - sa*da
	//   Co_pre = (1 - da)*Cs_pre + (1 - sa)*Cb_pre + sa*da*B(Cb, Cs)
	if sa <= 0 {
		return dst
	}
	if da <= 0 {
		return src
	}

	csr, csg, csb := clamp01(sr/sa), clamp01(sg/sa), clamp01(sb/sa)
	cbr, cbg, cbb := clamp01(dr/da), clamp01(dg/da), clamp01(db/da)

	var br, bg, bb float64
	switch mode {
	case CompositeScreen:
		br = blendScreen(cbr, csr)
		bg = blendScreen(cbg, csg)
		bb = blendScreen(cbb, csb)
	case CompositeOverlay:
		br = blendOverlay(cbr, csr)
		bg = blendOverlay(cbg, csg)
		bb = blendOverlay(cbb, csb)
	case CompositeDarken:
		br = math.Min(cbr, csr)
		bg = math.Min(cbg, csg)
		bb = math.Min(cbb, csb)
	case CompositeLighten:
		br = math.Max(cbr, csr)
		bg = math.Max(cbg, csg)
		bb = math.Max(cbb, csb)
	case CompositeColorDodge:
		br = blendColorDodge(cbr, csr)
		bg = blendColorDodge(cbg, csg)
		bb = blendColorDodge(cbb, csb)
	case CompositeColorBurn:
		br = blendColorBurn(cbr, csr)
		bg = blendColorBurn(cbg, csg)
		bb = blendColorBurn(cbb, csb)
	case CompositeHardLight:
		br = blendHardLight(cbr, csr)
		bg = blendHardLight(cbg, csg)
		bb = blendHardLight(cbb, csb)
	case CompositeSoftLight:
		br = blendSoftLight(cbr, csr)
		bg = blendSoftLight(cbg, csg)
		bb = blendSoftLight(cbb, csb)
	case CompositeDifference:
		br = math.Abs(cbr - csr)
		bg = math.Abs(cbg - csg)
		bb = math.Abs(cbb - csb)
	case CompositeExclusion:
		br = cbr + csr - 2.0*cbr*csr
		bg = cbg + csg - 2.0*cbg*csg
		bb = cbb + csb - 2.0*cbb*csb
	case CompositeMultiply:
		br = cbr * csr
		bg = cbg * csg
		bb = cbb * csb
	case CompositeHSLHue:
		tr, tg, tb := setSat(csr, csg, csb, rgbSat(cbr, cbg, cbb))
		br, bg, bb = setLum(tr, tg, tb, rgbLum(cbr, cbg, cbb))
	case CompositeHSLSaturation:
		tr, tg, tb := setSat(cbr, cbg, cbb, rgbSat(csr, csg, csb))
		br, bg, bb = setLum(tr, tg, tb, rgbLum(cbr, cbg, cbb))
	case CompositeHSLColor:
		br, bg, bb = setLum(csr, csg, csb, rgbLum(cbr, cbg, cbb))
	case CompositeHSLLuminosity:
		br, bg, bb = setLum(cbr, cbg, cbb, rgbLum(csr, csg, csb))
	default:
		return dst
	}

	invDa := 1.0 - da
	invSa := 1.0 - sa
	sada := sa * da
	return makePremul(
		invDa*sr+invSa*dr+sada*br,
		invDa*sg+invSa*dg+sada*bg,
		invDa*sb+invSa*db+sada*bb,
		sa+da-sada,
	)
}

func makePremul(r, g, b, a float64) premulRGBA {
	a = clamp01(a)
	if a <= 0 {
		return premulRGBA{}
	}
	r = clampFloat(r, 0, a)
	g = clampFloat(g, 0, a)
	b = clampFloat(b, 0, a)
	return premulRGBA{r: float32(r), g: float32(g), b: float32(b), a: float32(a)}
}

func blendScreen(cb, cs float64) float64 {
	return cb + cs - cb*cs
}

func blendHardLight(cb, cs float64) float64 {
	if cs <= 0.5 {
		return cb * (2.0 * cs)
	}
	return blendScreen(cb, 2.0*cs-1.0)
}

func blendOverlay(cb, cs float64) float64 {
	return blendHardLight(cs, cb)
}

func blendColorDodge(cb, cs float64) float64 {
	if cb <= 0 {
		return 0
	}
	if cs >= 1 {
		return 1
	}
	return math.Min(1.0, cb/(1.0-cs))
}

func blendColorBurn(cb, cs float64) float64 {
	if cb >= 1 {
		return 1
	}
	if cs <= 0 {
		return 0
	}
	return 1.0 - math.Min(1.0, (1.0-cb)/cs)
}

func blendSoftLight(cb, cs float64) float64 {
	if cs <= 0.5 {
		return cb - (1.0-2.0*cs)*cb*(1.0-cb)
	}
	var d float64
	if cb <= 0.25 {
		d = ((16.0*cb-12.0)*cb + 4.0) * cb
	} else {
		d = math.Sqrt(cb)
	}
	return cb + (2.0*cs-1.0)*(d-cb)
}

func rgbLum(r, g, b float64) float64 {
	return 0.3*r + 0.59*g + 0.11*b
}

func rgbSat(r, g, b float64) float64 {
	return math.Max(r, math.Max(g, b)) - math.Min(r, math.Min(g, b))
}

func clipColor(r, g, b float64) (float64, float64, float64) {
	l := rgbLum(r, g, b)
	n := math.Min(r, math.Min(g, b))
	x := math.Max(r, math.Max(g, b))
	if n < 0 {
		d := l - n
		if d > 0 {
			r = l + ((r-l)*l)/d
			g = l + ((g-l)*l)/d
			b = l + ((b-l)*l)/d
		}
	}
	if x > 1 {
		d := x - l
		if d > 0 {
			r = l + ((r-l)*(1.0-l))/d
			g = l + ((g-l)*(1.0-l))/d
			b = l + ((b-l)*(1.0-l))/d
		}
	}
	return clamp01(r), clamp01(g), clamp01(b)
}

func setLum(r, g, b, l float64) (float64, float64, float64) {
	d := l - rgbLum(r, g, b)
	return clipColor(r+d, g+d, b+d)
}

func setSat(r, g, b, s float64) (float64, float64, float64) {
	c := [3]float64{r, g, b}
	idx := [3]int{0, 1, 2}
	if c[idx[0]] > c[idx[1]] {
		idx[0], idx[1] = idx[1], idx[0]
	}
	if c[idx[1]] > c[idx[2]] {
		idx[1], idx[2] = idx[2], idx[1]
	}
	if c[idx[0]] > c[idx[1]] {
		idx[0], idx[1] = idx[1], idx[0]
	}
	cMin, cMid, cMax := c[idx[0]], c[idx[1]], c[idx[2]]
	if cMax > cMin {
		c[idx[1]] = ((cMid - cMin) * s) / (cMax - cMin)
		c[idx[2]] = s
	} else {
		c[idx[1]] = 0
		c[idx[2]] = 0
	}
	c[idx[0]] = 0
	return c[0], c[1], c[2]
}

// --- Bounds accumulation & numeric utilities ---

type boundsBuilder struct {
	valid      bool
	minX, minY float64
	maxX, maxY float64
}

func (b *boundsBuilder) addPoint(x, y float64) {
	if !isFinite(x) || !isFinite(y) {
		return
	}
	if !b.valid {
		b.minX, b.maxX = x, x
		b.minY, b.maxY = y, y
		b.valid = true
		return
	}
	if x < b.minX {
		b.minX = x
	}
	if x > b.maxX {
		b.maxX = x
	}
	if y < b.minY {
		b.minY = y
	}
	if y > b.maxY {
		b.maxY = y
	}
}

func (b *boundsBuilder) addOutline(ol loadedOutline, ctm mat2x3, scaleX, scaleY float64) {
	if ol.outline == nil || !ctm.isFinite() || math.Abs(ctm.det()) < 1e-12 {
		return
	}
	for _, p := range ol.outline.GetPoints() {
		x, y := ctm.apply(float64(p.X)*ol.coordScale, float64(p.Y)*ol.coordScale)
		b.addPoint(x*scaleX, y*scaleY)
	}
}

func (b *boundsBuilder) checkedRect(maxDim int) (Rect, error) {
	if !b.valid {
		return Rect{}, nil
	}
	return checkedFloatRect(b.minX, b.minY, b.maxX, b.maxY, maxDim)
}

func checkedFloatRect(minX, minY, maxX, maxY float64, maxDim int) (Rect, error) {
	if !isFinite(minX) || !isFinite(minY) || !isFinite(maxX) || !isFinite(maxY) {
		return Rect{}, ErrCanvasTooLarge
	}
	loX := math.Floor(minX)
	loY := math.Floor(minY)
	hiX := math.Ceil(maxX)
	hiY := math.Ceil(maxY)
	const maxCoord = 1 << 28
	if hiX-loX > float64(maxDim) || hiY-loY > float64(maxDim) ||
		math.Abs(loX) > maxCoord || math.Abs(hiX) > maxCoord ||
		math.Abs(loY) > maxCoord || math.Abs(hiY) > maxCoord {
		return Rect{}, fmt.Errorf("%w: bounds [%.0f,%.0f]-[%.0f,%.0f] exceed limit %d", ErrCanvasTooLarge, loX, loY, hiX, hiY, maxDim)
	}
	return Rect{
		MinX: int(loX),
		MinY: int(loY),
		MaxX: int(hiX),
		MaxY: int(hiY),
	}, nil
}

func loadOutline(loader OutlineLoader, glyphID uint16) (loadedOutline, error) {
	if loader == nil {
		return loadedOutline{}, nil
	}
	if l266, ok := loader.(Outline26Dot6Loader); ok {
		ol, err := l266.LoadGlyphOutline26Dot6(glyphID)
		if err != nil {
			return loadedOutline{}, err
		}
		return loadedOutline{outline: ol, coordScale: 1.0 / 64.0}, nil
	}
	ol, err := loader.LoadGlyphOutline(glyphID)
	if err != nil {
		return loadedOutline{}, err
	}
	return loadedOutline{outline: ol, coordScale: 1.0}, nil
}

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func clamp01(v float64) float64 {
	if v <= 0 || math.IsNaN(v) {
		return 0
	}
	if v >= 1 {
		return 1
	}
	return v
}

func clampFloat(v, lo, hi float64) float64 {
	if math.IsNaN(v) {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func floatToUint8(v float64) uint8 {
	v = clamp01(v)
	return uint8(math.Round(v * 255.0))
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
