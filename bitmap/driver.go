package bitmap

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

const (
	maxBitmapStreamBytes = 32 << 20
	fntHeaderSize        = 118
)

type bitmapFormat uint8

const (
	bitmapFormatUnknown bitmapFormat = iota
	bitmapFormatBDF
	bitmapFormatPCF
	bitmapFormatFNT
)

// loader implements api.Driver for standalone bitmap font formats (BDF, PCF, FNT).
type loader struct {
	sys api.FreetypeSystem
}

// NewLoader returns a bitmap font driver supporting BDF, PCF, and Windows FNT
// streams via api.Driver and api.Face.
func NewLoader(sys api.FreetypeSystem) api.Driver {
	return &loader{sys: sys}
}

func (l *loader) Handles(stream api.Stream) bool {
	return detectBitmapFormat(stream) != bitmapFormatUnknown
}

func (l *loader) LoadFace(stream api.Stream) (api.Face, error) {
	if stream == nil {
		return nil, api.NewError(api.FT_Err_Invalid_Stream_Handle, errors.New("nil bitmap stream"))
	}
	format := detectBitmapFormat(stream)
	if format == bitmapFormatUnknown {
		return nil, core.ErrUnknownFontFormat
	}
	data, err := readBitmapStream(stream)
	if err != nil {
		return nil, err
	}

	switch format {
	case bitmapFormatBDF:
		bdf, err := ParseBDF(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		return NewFaceFromBDF(bdf)
	case bitmapFormatPCF:
		pcf, err := ParsePCF(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		return NewFaceFromPCF(pcf)
	case bitmapFormatFNT:
		fnt, err := ParseFNT(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		return NewFaceFromFNT(fnt)
	default:
		return nil, core.ErrUnknownFontFormat
	}
}

func detectBitmapFormat(stream api.Stream) bitmapFormat {
	if stream == nil {
		return bitmapFormatUnknown
	}
	size := stream.Size()
	if size < 8 {
		return bitmapFormatUnknown
	}

	var prefix [fntHeaderSize]byte
	want := len(prefix)
	if size < int64(want) {
		want = int(size)
	}
	n, err := stream.ReadAt(prefix[:want], 0)
	if n < 4 || (err != nil && err != io.EOF) {
		return bitmapFormatUnknown
	}
	buf := prefix[:n]

	if isPCFPrefix(buf, size) {
		return bitmapFormatPCF
	}
	if isBDFPrefix(buf) {
		return bitmapFormatBDF
	}
	if isFNTPrefix(buf, size) {
		return bitmapFormatFNT
	}
	return bitmapFormatUnknown
}

func isPCFPrefix(buf []byte, size int64) bool {
	return size >= 8 && len(buf) >= 4 &&
		buf[0] == 0x01 && buf[1] == 'p' && buf[2] == 'c' && buf[3] == 'f'
}

func isBDFPrefix(buf []byte) bool {
	// Skip optional UTF-8 BOM.
	if len(buf) >= 3 && buf[0] == 0xEF && buf[1] == 0xBB && buf[2] == 0xBF {
		buf = buf[3:]
	}
	// Skip leading ASCII whitespace.
	i := 0
	for i < len(buf) && (buf[i] == ' ' || buf[i] == '\t' || buf[i] == '\r' || buf[i] == '\n') {
		i++
	}
	buf = buf[i:]
	const magic = "STARTFONT"
	if len(buf) < len(magic) || string(buf[:len(magic)]) != magic {
		return false
	}
	if len(buf) == len(magic) {
		return true
	}
	c := buf[len(magic)]
	return c == ' ' || c == '\t' || c == '\r' || c == '\n'
}

func isFNTPrefix(buf []byte, size int64) bool {
	if len(buf) < fntHeaderSize || size < fntHeaderSize {
		return false
	}
	version := binary.LittleEndian.Uint16(buf[0:2])
	if version != 0x0200 && version != 0x0300 {
		return false
	}
	dfSize := binary.LittleEndian.Uint32(buf[2:6])
	if dfSize != 0 && (dfSize < fntHeaderSize || int64(dfSize) > maxBitmapStreamBytes) {
		return false
	}
	fontType := binary.LittleEndian.Uint16(buf[66:68])
	if fontType&1 != 0 {
		// Bit 0 set indicates a Windows vector font rather than a raster bitmap font.
		return false
	}
	pixHeight := binary.LittleEndian.Uint16(buf[88:90])
	if pixHeight == 0 || pixHeight > maxBitmapFontGlyphDim {
		return false
	}
	firstChar := buf[95]
	lastChar := buf[96]
	if lastChar < firstChar {
		return false
	}
	numChars := int(lastChar) - int(firstChar) + 1
	entrySize := 4
	if version == 0x0300 {
		entrySize = 6
	}
	minBytes := int64(fntHeaderSize) + int64(numChars*entrySize)
	return size >= minBytes
}

func readBitmapStream(stream api.Stream) ([]byte, error) {
	size := stream.Size()
	if size <= 0 {
		return nil, api.NewError(api.FT_Err_Invalid_File_Format, errors.New("empty bitmap font stream"))
	}
	if size > maxBitmapStreamBytes {
		return nil, api.NewError(api.FT_Err_Invalid_File_Format, fmt.Errorf("bitmap font stream size %d exceeds limit %d", size, maxBitmapStreamBytes))
	}
	data := make([]byte, int(size))
	n, err := stream.ReadAt(data, 0)
	if n == len(data) && (err == nil || err == io.EOF) {
		return data, nil
	}
	if err != nil {
		return nil, err
	}
	return nil, io.ErrUnexpectedEOF
}

type bitmapGlyphEntry struct {
	name      string
	bitmap    *core.Bitmap
	advancePx int32
	lsbPx     int32
	topPx     int32
	widthPx   int32
	heightPx  int32
}

// GlyphSlot holds a loaded bitmap glyph and its FreeType-style metrics.
type GlyphSlot struct {
	outline        api.Outline
	bitmap         api.Bitmap
	slotMetrics    api.GlyphMetrics
	hasSlotMetrics bool
}

func (gs *GlyphSlot) GetOutline() api.Outline {
	if gs == nil {
		return nil
	}
	return gs.outline
}

func (gs *GlyphSlot) SetOutline(outline api.Outline) {
	if gs == nil {
		return
	}
	gs.outline = outline
}

func (gs *GlyphSlot) GetBitmap() api.Bitmap {
	if gs == nil {
		return nil
	}
	return gs.bitmap
}

func (gs *GlyphSlot) GetImage() *api.Image {
	return nil
}

func (gs *GlyphSlot) GetMetrics() (api.GlyphMetrics, bool) {
	if gs == nil || !gs.hasSlotMetrics {
		return api.GlyphMetrics{}, false
	}
	return gs.slotMetrics, true
}

// Face adapts a parsed BDF, PCF, or FNT bitmap font to api.Face.
// All methods are safe for concurrent use.
type Face struct {
	mu          sync.Mutex
	glyphs      []bitmapGlyphEntry
	charToGlyph map[rune]int
	unitsPerEm  uint16
	pixelWidth  int
	pixelHeight int
	glyphSlot   *GlyphSlot
}

// NewFaceFromBDF constructs an api.Face from a parsed BDF font.
func NewFaceFromBDF(bdf *BDF) (*Face, error) {
	if bdf == nil {
		return nil, api.NewError(api.FT_Err_Invalid_Argument, errors.New("nil BDF font"))
	}

	pixelSize := bdf.PixelSize
	if pixelSize <= 0 || pixelSize > maxBDFBitmapDimension {
		pixelSize = 0
		if ps, ok := bdf.Properties["PIXEL_SIZE"]; ok {
			if v, err := strconv.Atoi(strings.TrimSpace(ps)); err == nil && v > 0 && v <= maxBDFBitmapDimension {
				pixelSize = v
			}
		}
	}
	if pixelSize <= 0 && bdf.FontBBX[1] > 0 && bdf.FontBBX[1] <= maxBDFBitmapDimension {
		pixelSize = bdf.FontBBX[1]
	}
	if pixelSize <= 0 {
		pixelSize = 16
	}

	encodings := make([]int, 0, len(bdf.Glyphs))
	for enc := range bdf.Glyphs {
		encodings = append(encodings, enc)
	}
	sort.Ints(encodings)

	// Index 0 is reserved for .notdef (sourced from DEFAULT_CHAR if available).
	notdef := bitmapGlyphEntry{name: ".notdef"}
	if defStr, ok := bdf.Properties["DEFAULT_CHAR"]; ok {
		if defEnc, err := strconv.Atoi(strings.TrimSpace(defStr)); err == nil {
			if dg, ok := bdf.Glyphs[defEnc]; ok && dg != nil {
				notdef = bdfGlyphToEntry(dg)
			}
		}
	}

	glyphs := make([]bitmapGlyphEntry, 0, len(encodings)+1)
	glyphs = append(glyphs, notdef)
	charMap := make(map[rune]int, len(encodings))

	for _, enc := range encodings {
		g := bdf.Glyphs[enc]
		if g == nil {
			continue
		}
		gid := len(glyphs)
		glyphs = append(glyphs, bdfGlyphToEntry(g))
		if enc >= 0 && enc <= int(unicode.MaxRune) {
			charMap[rune(enc)] = gid
		}
	}

	return &Face{
		glyphs:      glyphs,
		charToGlyph: charMap,
		unitsPerEm:  clampUnitsPerEm(pixelSize),
		pixelWidth:  pixelSize,
		pixelHeight: pixelSize,
		glyphSlot:   &GlyphSlot{},
	}, nil
}

func clampBDFDim(v int) int32 {
	if v < 0 {
		return 0
	}
	if v > maxBDFBitmapDimension {
		return maxBDFBitmapDimension
	}
	return int32(v)
}

func clampBDFMetric(v int) int32 {
	if v < minBDFMetricValue {
		return minBDFMetricValue
	}
	if v > maxBDFMetricValue {
		return maxBDFMetricValue
	}
	return int32(v)
}

func bdfGlyphToEntry(g *BDFGlyph) bitmapGlyphEntry {
	w := clampBDFDim(g.BBX[0])
	h := clampBDFDim(g.BBX[1])
	xOff := clampBDFMetric(g.BBX[2])
	yOff := clampBDFMetric(g.BBX[3])
	adv := w
	if g.HasDWidth {
		adv = clampBDFMetric(g.DWidth[0])
	}
	top := h + yOff

	bm := cloneAsCoreBitmap(g.Bitmap)
	if bm != nil {
		bm.SetPlacement(int(xOff), int(top))
	}

	return bitmapGlyphEntry{
		name:      g.Name,
		bitmap:    bm,
		advancePx: adv,
		lsbPx:     xOff,
		topPx:     top,
		widthPx:   w,
		heightPx:  h,
	}
}

// NewFaceFromPCF constructs an api.Face from a parsed PCF font.
func NewFaceFromPCF(pcf *PCF) (*Face, error) {
	if pcf == nil {
		return nil, api.NewError(api.FT_Err_Invalid_Argument, errors.New("nil PCF font"))
	}

	var bitmaps []api.Bitmap
	if _, hasBitmaps := pcf.Tables[PCF_BITMAPS]; hasBitmaps && len(pcf.Metrics) > 0 {
		var err error
		bitmaps, err = pcf.GetBitmaps()
		if err != nil {
			return nil, err
		}
	}

	glyphs := make([]bitmapGlyphEntry, len(pcf.Metrics))
	maxHeight := 0
	for i, m := range pcf.Metrics {
		w := int32(m.Right) - int32(m.Left)
		if w < 0 {
			w = 0
		}
		h := int32(m.Ascent) + int32(m.Desent)
		if h < 0 {
			h = 0
		}
		if int(h) > maxHeight {
			maxHeight = int(h)
		}
		var bm *core.Bitmap
		if i < len(bitmaps) {
			bm = cloneAsCoreBitmap(bitmaps[i])
			if bm != nil {
				bm.SetPlacement(int(m.Left), int(m.Ascent))
			}
		}
		glyphs[i] = bitmapGlyphEntry{
			bitmap:    bm,
			advancePx: int32(m.Width),
			lsbPx:     int32(m.Left),
			topPx:     int32(m.Ascent),
			widthPx:   w,
			heightPx:  h,
		}
	}

	if len(glyphs) == 0 {
		glyphs = append(glyphs, bitmapGlyphEntry{name: ".notdef"})
	}

	charMap := make(map[rune]int)
	if pcf.Encodings != nil {
		enc := pcf.Encodings
		if enc.MinByte1 <= enc.MaxByte1 && enc.MinCharOrByte2 <= enc.MaxCharOrByte2 && len(enc.GlyphIndices) > 0 {
			idx := 0
		pcfEncodingLoop:
			for b1 := int(enc.MinByte1); b1 <= int(enc.MaxByte1); b1++ {
				for b2 := int(enc.MinCharOrByte2); b2 <= int(enc.MaxCharOrByte2); b2++ {
					if idx >= len(enc.GlyphIndices) {
						break pcfEncodingLoop
					}
					gid := int(enc.GlyphIndices[idx])
					idx++
					if gid == 0xFFFF || gid >= len(glyphs) {
						continue
					}
					code := (b1 << 8) | b2
					if code >= 0 && code <= int(unicode.MaxRune) {
						charMap[rune(code)] = gid
					}
				}
			}
		}
	} else {
		for i := range glyphs {
			if i <= int(unicode.MaxRune) {
				charMap[rune(i)] = i
			}
		}
	}

	if maxHeight <= 0 {
		maxHeight = 16
	}
	return &Face{
		glyphs:      glyphs,
		charToGlyph: charMap,
		unitsPerEm:  clampUnitsPerEm(maxHeight),
		pixelWidth:  maxHeight,
		pixelHeight: maxHeight,
		glyphSlot:   &GlyphSlot{},
	}, nil
}

// NewFaceFromFNT constructs an api.Face from a parsed Windows FNT font.
func NewFaceFromFNT(fnt *FNT) (*Face, error) {
	if fnt == nil {
		return nil, api.NewError(api.FT_Err_Invalid_Argument, errors.New("nil FNT font"))
	}

	pixelHeight := int(fnt.Header.PixHeight)
	if pixelHeight <= 0 {
		pixelHeight = 16
	}
	ascent := int32(fnt.Header.Ascent)
	if ascent == 0 {
		ascent = int32(pixelHeight)
	}

	// Index 0 is reserved for .notdef.
	glyphs := make([]bitmapGlyphEntry, 0, len(fnt.Chars)+1)
	glyphs = append(glyphs, bitmapGlyphEntry{name: ".notdef"})
	charMap := make(map[rune]int, len(fnt.Chars))

	var totalBitmapBytes uint64
	first := int(fnt.Header.FirstChar)
	for i, ch := range fnt.Chars {
		code := first + i
		var bm *core.Bitmap
		if ch.Width > 0 && fnt.Header.PixHeight > 0 {
			w := uint64(ch.Width)
			h := uint64(fnt.Header.PixHeight)
			if w > maxBitmapFontGlyphDim || h > maxBitmapFontGlyphDim {
				return nil, fmt.Errorf("FNT glyph %d bitmap dimensions %dx%d exceed limits", code, w, h)
			}
			glyphBytes := w * h
			if glyphBytes > maxBitmapFontGlyphBytes {
				return nil, fmt.Errorf("FNT glyph %d bitmap size %d exceeds per-glyph limit %d", code, glyphBytes, maxBitmapFontGlyphBytes)
			}
			if glyphBytes > maxBitmapFontTotalBytes || totalBitmapBytes > maxBitmapFontTotalBytes-glyphBytes {
				return nil, fmt.Errorf("FNT cumulative bitmap allocation exceeds limit %d", maxBitmapFontTotalBytes)
			}
			raw, err := fnt.GetBitmap(code)
			if err != nil {
				return nil, err
			}
			totalBitmapBytes += glyphBytes
			bm = cloneAsCoreBitmap(raw)
			if bm != nil {
				bm.SetPlacement(0, int(ascent))
			}
		}
		w := int32(ch.Width)
		gid := len(glyphs)
		glyphs = append(glyphs, bitmapGlyphEntry{
			bitmap:    bm,
			advancePx: w,
			lsbPx:     0,
			topPx:     ascent,
			widthPx:   w,
			heightPx:  int32(pixelHeight),
		})
		charMap[rune(code)] = gid
	}

	// Populate .notdef from DefaultChar when present in the glyph range.
	defaultCode := first + int(fnt.Header.DefaultChar)
	if defGID, ok := charMap[rune(defaultCode)]; ok && defGID > 0 && defGID < len(glyphs) {
		def := glyphs[defGID]
		if def.bitmap != nil {
			def.bitmap = def.bitmap.Clone()
		}
		def.name = ".notdef"
		glyphs[0] = def
	}

	return &Face{
		glyphs:      glyphs,
		charToGlyph: charMap,
		unitsPerEm:  clampUnitsPerEm(pixelHeight),
		pixelWidth:  pixelHeight,
		pixelHeight: pixelHeight,
		glyphSlot:   &GlyphSlot{},
	}, nil
}

func cloneAsCoreBitmap(src api.Bitmap) *core.Bitmap {
	if src == nil {
		return nil
	}
	if cb, ok := src.(*core.Bitmap); ok {
		return cb.Clone()
	}
	return &core.Bitmap{
		Rows:      src.GetRows(),
		Width:     src.GetWidth(),
		Pitch:     src.GetPitch(),
		Buffer:    append([]byte(nil), src.GetBuffer()...),
		PixelMode: src.GetPixelMode(),
	}
}

func clampUnitsPerEm(size int) uint16 {
	if size <= 0 {
		return 16
	}
	if size > 0xFFFF {
		return 0xFFFF
	}
	return uint16(size)
}

func (f *Face) GetNumGlyphs() int {
	if f == nil {
		return 0
	}
	return len(f.glyphs)
}

func (f *Face) GetUnitsPerEm() uint16 {
	if f == nil {
		return 0
	}
	return f.unitsPerEm
}

func (f *Face) SetPixelSizes(width, height int) error {
	if f == nil {
		return api.NewError(api.FT_Err_Invalid_Face_Handle, errors.New("nil bitmap face"))
	}
	if width < 0 || height < 0 {
		return api.NewError(api.FT_Err_Invalid_Pixel_Size, errors.New("pixel size must be non-negative"))
	}
	if width == 0 {
		width = height
	}
	if height == 0 {
		height = width
	}
	if width <= 0 || height <= 0 {
		return api.NewError(api.FT_Err_Invalid_Pixel_Size, errors.New("pixel size must be positive"))
	}
	if width >= 1<<25 || height >= 1<<25 {
		return api.NewError(api.FT_Err_Invalid_Pixel_Size, errors.New("pixel size too large"))
	}

	f.mu.Lock()
	f.pixelWidth = width
	f.pixelHeight = height
	f.mu.Unlock()
	return nil
}

func (f *Face) GetGlyphIndex(char rune) (int, error) {
	if f == nil {
		return 0, api.NewError(api.FT_Err_Invalid_Face_Handle, errors.New("nil bitmap face"))
	}
	if gid, ok := f.charToGlyph[char]; ok {
		return gid, nil
	}
	return 0, nil
}

func (f *Face) GetGlyphName(glyphIndex int) (string, bool) {
	if f == nil || glyphIndex < 0 || glyphIndex >= len(f.glyphs) {
		return "", false
	}
	name := f.glyphs[glyphIndex].name
	if name == "" {
		return "", false
	}
	return name, true
}

func (f *Face) GetGlyphMetrics(glyphIndex int) (advance int32, lsb int32, err error) {
	if f == nil {
		return 0, 0, api.NewError(api.FT_Err_Invalid_Face_Handle, errors.New("nil bitmap face"))
	}
	if glyphIndex < 0 || glyphIndex >= len(f.glyphs) {
		return 0, 0, api.NewError(api.FT_Err_Invalid_Glyph_Index, fmt.Errorf("bitmap glyph index %d out of range", glyphIndex))
	}
	g := f.glyphs[glyphIndex]
	return g.advancePx << 6, g.lsbPx << 6, nil
}

func (f *Face) LoadGlyph(glyphIndex int, loadFlags int) (api.GlyphSlot, error) {
	if f == nil {
		return nil, api.NewError(api.FT_Err_Invalid_Face_Handle, errors.New("nil bitmap face"))
	}
	if glyphIndex < 0 || glyphIndex >= len(f.glyphs) {
		return nil, api.NewError(api.FT_Err_Invalid_Glyph_Index, fmt.Errorf("bitmap glyph index %d out of range", glyphIndex))
	}

	g := f.glyphs[glyphIndex]
	var bm api.Bitmap
	if loadFlags&api.LoadNoBitmap == 0 && g.bitmap != nil {
		bm = g.bitmap.Clone()
	}

	slot := &GlyphSlot{
		bitmap: bm,
		slotMetrics: api.GlyphMetrics{
			Width:        g.widthPx << 6,
			Height:       g.heightPx << 6,
			HoriBearingX: g.lsbPx << 6,
			HoriBearingY: g.topPx << 6,
			HoriAdvance:  g.advancePx << 6,
		},
		hasSlotMetrics: true,
	}

	f.mu.Lock()
	f.glyphSlot = slot
	f.mu.Unlock()
	return slot, nil
}

func (f *Face) GetGlyphSlot() api.GlyphSlot {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	slot := f.glyphSlot
	f.mu.Unlock()
	return slot
}

func (f *Face) Shape(text string) ([]int, []api.Vector) {
	if f == nil || text == "" {
		return nil, nil
	}
	runes := []rune(text)
	glyphs := make([]int, len(runes))
	positions := make([]api.Vector, len(runes))
	for i, r := range runes {
		gid, _ := f.GetGlyphIndex(r)
		glyphs[i] = gid
		if gid >= 0 && gid < len(f.glyphs) {
			positions[i] = api.Vector{X: f.glyphs[gid].advancePx << 6, Y: 0}
		}
	}
	return glyphs, positions
}

var (
	_ api.Driver                   = (*loader)(nil)
	_ api.Face                     = (*Face)(nil)
	_ api.GlyphNameProvider        = (*Face)(nil)
	_ api.GlyphSlot                = (*GlyphSlot)(nil)
	_ api.GlyphSlotMetricsProvider = (*GlyphSlot)(nil)
)
