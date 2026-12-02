package api

// --- Core Data Structures (Abstracted) ---

// Face represents a typeface object.
type Face interface {
	GetNumGlyphs() int
	SetPixelSizes(width, height int) error
	LoadGlyph(glyphIndex int, loadFlags int) (GlyphSlot, error)
	GetGlyphSlot() GlyphSlot
	GetUnitsPerEm() uint16
	GetGlyphIndex(char rune) (int, error)
	// GetGlyphMetrics returns horizontal metrics in 26.6 pixel units.
	GetGlyphMetrics(glyphIndex int) (advance int32, lsb int32, err error)
	Shape(text string) ([]int, []Vector)
}

// LoadFlag values are passed to Face.LoadGlyph. The first two values are the
// historical Go API flags; later values model FreeType load concepts for API
// and conformance plumbing even when a driver only implements a subset.
type LoadFlag = int

const (
	LoadDefault   = 0
	LoadNoHinting = 1 << 0

	LoadNoScale                  = 1 << 1
	LoadRender                   = 1 << 2
	LoadNoBitmap                 = 1 << 3
	LoadVerticalLayout           = 1 << 4
	LoadForceAutohint            = 1 << 5
	LoadCropBitmap               = 1 << 6
	LoadPedantic                 = 1 << 7
	LoadIgnoreGlobalAdvanceWidth = 1 << 8
	LoadNoRecurse                = 1 << 9
	LoadIgnoreTransform          = 1 << 10
	LoadMonochrome               = 1 << 11
	LoadLinearDesign             = 1 << 12
	LoadNoAutohint               = 1 << 13
	LoadColor                    = 1 << 14
	LoadComputeMetrics           = 1 << 15
	LoadBitmapMetricsOnly        = 1 << 20
	LoadNoSVG                    = 1 << 24

	LoadTargetNormal = 0
	LoadTargetLight  = 1 << 16
	LoadTargetMono   = 2 << 16
	LoadTargetLCD    = 3 << 16
	LoadTargetLCDV   = 4 << 16
	LoadTargetMask   = 15 << 16
)

// RenderMode mirrors FreeType's glyph render modes. RenderModeNone is a Go
// sentinel used by conformance tooling when only glyph loading is requested.
type RenderMode int

const (
	RenderModeNone RenderMode = -1
)

const (
	RenderModeNormal RenderMode = iota
	RenderModeLight
	RenderModeMono
	RenderModeLCD
	RenderModeLCDV
)

// GlyphMetrics mirrors the FreeType FT_Glyph_Metrics fields in 26.6 pixel
// units after glyph load and hinting.
type GlyphMetrics struct {
	Width        int32
	Height       int32
	HoriBearingX int32
	HoriBearingY int32
	HoriAdvance  int32
	VertBearingX int32
	VertBearingY int32
	VertAdvance  int32
}

// GlyphSlotMetricsProvider is optional. Implementations can expose loaded slot
// metrics without changing the stable GlyphSlot interface.
type GlyphSlotMetricsProvider interface {
	GetMetrics() (GlyphMetrics, bool)
}

// GetGlyphSlotMetrics returns loaded glyph metrics when a slot implementation
// exposes them through GlyphSlotMetricsProvider.
func GetGlyphSlotMetrics(slot GlyphSlot) (GlyphMetrics, bool) {
	if slot == nil {
		return GlyphMetrics{}, false
	}
	provider, ok := slot.(GlyphSlotMetricsProvider)
	if !ok {
		return GlyphMetrics{}, false
	}
	return provider.GetMetrics()
}

// GlyphNameProvider is optional. Implementations can expose PostScript glyph
// names, matching the role of FreeType's FT_Get_Glyph_Name, without changing
// the stable Face interface.
type GlyphNameProvider interface {
	GetGlyphName(glyphIndex int) (string, bool)
}

// GetGlyphName returns a glyph's PostScript name when a face implementation
// exposes it through GlyphNameProvider.
func GetGlyphName(face Face, glyphIndex int) (string, bool) {
	if face == nil {
		return "", false
	}
	provider, ok := face.(GlyphNameProvider)
	if !ok {
		return "", false
	}
	return provider.GetGlyphName(glyphIndex)
}

// BitmapPlacementProvider is optional. Rendered outline bitmaps can expose
// FreeType-style bitmap_left and bitmap_top placement without changing the
// stable Bitmap interface.
type BitmapPlacementProvider interface {
	GetLeft() int
	GetTop() int
}

// BitmapPlacementStateProvider optionally marks whether placement values are
// meaningful. Implementations that only expose zero-value placement fields can
// return false until a renderer assigns FreeType bitmap placement.
type BitmapPlacementStateProvider interface {
	HasPlacement() bool
}

// GetBitmapPlacement returns FreeType-style bitmap placement when a bitmap
// implementation exposes it through BitmapPlacementProvider.
func GetBitmapPlacement(bitmap Bitmap) (left, top int, ok bool) {
	if bitmap == nil {
		return 0, 0, false
	}
	provider, ok := bitmap.(BitmapPlacementProvider)
	if !ok {
		return 0, 0, false
	}
	if state, ok := bitmap.(BitmapPlacementStateProvider); ok && !state.HasPlacement() {
		return 0, 0, false
	}
	return provider.GetLeft(), provider.GetTop(), true
}

// GlyphSlot holds the currently loaded glyph.
type GlyphSlot interface {
	GetOutline() Outline
	SetOutline(Outline)
	GetBitmap() Bitmap
	GetImage() *Image
}

// Outline represents the vector outline of a glyph.
type Outline interface {
	GetPoints() []Vector
	GetTags() []byte
	GetContours() []int
	Scale(xScale, yScale int32)
	Translate(x, y int32)
	Transform(matrix *Matrix)
}

// Matrix represents a 2x2 affine transform in 16.16 fixed point format.
type Matrix struct {
	XX, XY int32
	YX, YY int32
}

// Bitmap represents a rendered pixel grid.
type Bitmap interface {
	GetRows() int
	GetWidth() int
	GetPitch() int
	GetBuffer() []byte
	GetPixelMode() uint8
	SetPixelMode(mode uint8)
}

const (
	MODE_NONE  uint8 = iota
	MODE_MONO        // 1-bit per pixel
	MODE_GRAY        // 8-bit per pixel (standard smooth)
	MODE_LCD         // 3x horizontal resolution for LCD
	MODE_LCD_V       // 3x vertical resolution for LCD
)

const (
	LCD_FILTER_DEFAULT int = iota
	LCD_FILTER_LIGHT
	LCD_FILTER_LEGACY
	LCD_FILTER_NONE
)

// Vector represents a 2D point, usually in 26.6 fixed-point format.
type Vector struct {
	X int32
	Y int32
}

// --- Minimum Module Interfaces ---

// MathEngine provides high-precision fixed-point math operations.
type MathEngine interface {
	MulFix(a, b int32) int32
	DivFix(a, b int32) int32
	Cos(angle int32) int32
	Sin(angle int32) int32
}

// Rasterizer converts vector outlines to bitmaps.
type Rasterizer interface {
	Render(outline Outline, bitmap Bitmap) error
	SetLCDFilter(filterType int)
}

// Module represents a generic FreeType module.
type Module interface {
}

// Driver represents a font driver module capable of handling specific font formats.
type Driver interface {
	Module
	LoadFace(stream Stream) (Face, error)
	Handles(stream Stream) bool
}

// Hinter applies grid-fitting to outlines.
type Hinter interface {
	Hint(outline Outline, size int32) error
}

// Stream abstracts file or memory reading.
type Stream interface {
	ReadAt(p []byte, off int64) (n int, err error)
	Size() int64
}

// --- Image Interfaces ---

// Image represents a decoded image payload.
type Image struct {
	Width, Height int
	Pixels        []byte
}

// ImageDecoder decodes a raw byte slice into an Image.
type ImageDecoder interface {
	Decode(data []byte) (*Image, error)
}

// --- Aggregated System Interface ---

// FreetypeSystem aggregates the module interfaces to act as the main communication hub.
// Modules will receive this interface to access services they don't implement directly.
type FreetypeSystem interface {
	Math() MathEngine
	Rasterizer() Rasterizer
	Hinter() Hinter
	SetImageDecoder(dec ImageDecoder)
	GetImageDecoder() ImageDecoder
}

// --- Polymorphic Glyph Rendering Feature ---

// RenderProfile identifies a polymorphic glyph rendering backend profile.
type RenderProfile string

const (
	// RenderProfileFreeType selects the default FreeType-compatible rendering
	// pipeline (native TrueType hinting, integer pixel placement, classic coverage).
	RenderProfileFreeType RenderProfile = "freetype"
	// RenderProfileCanvas2D selects the Canvas2D/Skia-compatible rendering
	// pipeline (vertical-only light hinting and 1/4-pixel subpixel X positioning).
	RenderProfileCanvas2D RenderProfile = "canvas2d"
)

// CFFBlueZone represents a horizontal alignment zone from a CFF Private DICT
// (BlueValues / OtherBlues) scaled to 26.6 fixed-point pixels.
type CFFBlueZone struct {
	Flat26      int32 // Flat alignment coordinate in 26.6 pixels
	Overshoot26 int32 // Overshoot boundary coordinate in 26.6 pixels
	IsBottom    bool  // True for bottom/baseline zones, false for top/cap zones
}

// CFFHStem represents a Type 2 horizontal stem hint in scaled 26.6 pixels.
// GhostKind is 0 for normal stems, -20 for top ghost stems, and -21 for bottom ghost stems.
type CFFHStem struct {
	Bottom26  int32
	Top26     int32
	GhostKind int8
}

// CFFHintMaskSpan associates a CFF Type 2 hintmask bitmask with the starting
// outline point index where that mask becomes active.
type CFFHintMaskSpan struct {
	PointStart int
	Mask       []byte
}

// CFFHintData carries font-level and glyph-level CFF vertical hinting metadata
// in scaled 26.6 fixed-point pixels for polymorphic GlyphRenderer implementations.
type CFFHintData struct {
	BlueZones         []CFFBlueZone
	HStems            []CFFHStem
	HintMasks         []CFFHintMaskSpan
	StdHW26           int32
	BlueFuzz26        int32
	BlueShift26       int32
	SuppressOvershoot bool
}

// RenderRequest carries glyph-level rendering context passed to a polymorphic
// GlyphRenderer implementation.
type RenderRequest struct {
	PointCount   int
	Mode         RenderMode
	LoadFlags    int
	SubpixelX26  int32        // Subpixel X offset in 26.6 fixed-point
	SubpixelY26  int32        // Subpixel Y offset in 26.6 fixed-point
	PPEM         int32        // Vertical pixel size (PPEM)
	StdHW26      int32        // Optional standard horizontal stem width in 26.6 fixed-point
	IsCFF        bool         // True when the outline originates from CFF/CFF2 data
	HasFontHints bool         // True when the font defines hinting hints/zones
	CFFHints     *CFFHintData // Optional decoded CFF Private DICT + charstring vertical hints
}

// GlyphRenderer defines a polymorphic rendering strategy for hinting,
// subpixel positioning, and rasterizing glyph outlines into bitmaps.
type GlyphRenderer interface {
	// Profile returns the render profile implemented by this renderer.
	Profile() RenderProfile
	// HintOutline applies profile-specific hinting to outline in-place.
	HintOutline(outline Outline, req RenderRequest) error
	// RenderOutline prepares a bitmap surface and rasterizes outline according to req.
	RenderOutline(outline Outline, req RenderRequest) (Bitmap, error)
	// SupportsSubpixelPositioning reports whether layout should preserve fractional
	// subpixel glyph offsets instead of snapping glyph origins to whole pixels.
	SupportsSubpixelPositioning() bool
	// QuantizeSubpixelOffset decomposes a 26.6 pen coordinate into a whole-pixel
	// origin and a discrete 26.6 subpixel phase for outline rasterization.
	QuantizeSubpixelOffset(pos26Dot6 int32) (wholePx int, subpixel26Dot6 int32)
}

// GlyphRendererProvider is optional on FreetypeSystem implementations.
type GlyphRendererProvider interface {
	GlyphRenderer() GlyphRenderer
}

// GetGlyphRenderer returns the configured GlyphRenderer when sys implements
// GlyphRendererProvider, or nil otherwise.
func GetGlyphRenderer(sys FreetypeSystem) GlyphRenderer {
	if sys == nil {
		return nil
	}
	provider, ok := sys.(GlyphRendererProvider)
	if !ok {
		return nil
	}
	return provider.GlyphRenderer()
}
