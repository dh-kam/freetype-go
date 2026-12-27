//go:build js && wasm

package main

import (
	"container/list"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
	"syscall/js"
	"time"
	"unicode"
	"unicode/utf16"

	freetype "github.com/dh-kam/freetype-go"
	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
	"github.com/dh-kam/freetype-go/helper"
	"github.com/dh-kam/freetype-go/layout"
	ftmath "github.com/dh-kam/freetype-go/math"
	"github.com/dh-kam/freetype-go/raster"
	"github.com/dh-kam/freetype-go/sfnt"
)

const (
	maxWASMFontBytes             = 128 << 20
	maxTotalLoadedFontBytes      = 256 << 20
	maxLoadedFonts               = 64
	maxFallbackFonts             = 32
	maxFontIDLen                 = 256
	maxShortOptionLen            = 64
	maxRenderTextGlyphCacheBytes = 32 << 20
	maxPlacedGlyphs              = 65536
	maxRenderTextPixelBlits      = 64_000_000
	maxRenderTextRasterOps       = 32768
	maxRenderTextRasterPixels    = 128_000_000
	maxWASMPixelSize             = 4096
	maxTextRunes                 = 12000
	maxRawTextUTF16Units         = maxTextRunes * 2
	maxCanvasWidth               = 4096
	maxCanvasHeight              = 8192
	maxCanvasPixels              = 16_000_000
	defaultCanvasPadX            = 24
	defaultCanvasPadY            = 24
)

func normalizeRenderText(rawText string, maxRunes int) (string, int, bool) {
	var b strings.Builder
	growHint := len(rawText)
	if growHint > maxRunes*4 {
		growHint = maxRunes * 4
	}
	b.Grow(growHint)
	runeCount := 0
	prevCR := false
	for _, r := range rawText {
		if prevCR {
			prevCR = false
			if r == '\n' {
				continue
			}
		}
		switch r {
		case '\r':
			runeCount++
			if runeCount > maxRunes {
				return "", 0, false
			}
			b.WriteByte('\n')
			prevCR = true
		case '\t':
			runeCount += 4
			if runeCount > maxRunes {
				return "", 0, false
			}
			b.WriteString("    ")
		default:
			runeCount++
			if runeCount > maxRunes {
				return "", 0, false
			}
			b.WriteRune(r)
		}
	}
	return b.String(), runeCount, true
}

func jsStringLength(v js.Value) int {
	if v.Type() != js.TypeString {
		return -1
	}
	objCtor := js.Global().Get("Object")
	if !objCtor.Truthy() {
		return len(v.String())
	}
	boxed := objCtor.Invoke(v)
	if boxed.Type() != js.TypeObject {
		return -1
	}
	return boxed.Length()
}

func isUint8Array(v js.Value) bool {
	if v.Type() != js.TypeObject {
		return false
	}
	ctor := js.Global().Get("Uint8Array")
	return ctor.Truthy() && v.InstanceOf(ctor)
}

func validCanvasDims(w, h int) bool {
	if w <= 0 || h <= 0 || w > maxCanvasWidth || h > maxCanvasHeight {
		return false
	}
	return int64(w)*int64(h) <= maxCanvasPixels
}

func clampInt64ToInt32(v int64) int32 {
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	if v < math.MinInt32 {
		return math.MinInt32
	}
	return int32(v)
}

type canvas2DCalibration struct {
	gammaEnabled  bool
	gammaExponent float64
	gammaContrast float64
	stemDarkenX   float64
	stemDarkenY   float64
}

func defaultCanvas2DCalibration() canvas2DCalibration {
	return canvas2DCalibration{
		gammaEnabled:  true,
		gammaExponent: raster.SkiaLinuxGammaExponent,
		gammaContrast: raster.SkiaLinuxGammaContrast,
		stemDarkenX:   0,
		stemDarkenY:   0,
	}
}

func parseCanvas2DCalibration(v js.Value) canvas2DCalibration {
	cal := defaultCanvas2DCalibration()
	if v.Type() != js.TypeObject || v.IsNull() || v.IsUndefined() {
		return cal
	}
	if ge := v.Get("gammaEnabled"); ge.Type() == js.TypeBoolean {
		cal.gammaEnabled = ge.Bool()
	}
	if gx := v.Get("gammaExponent"); gx.Type() == js.TypeNumber {
		f := gx.Float()
		if !math.IsNaN(f) && !math.IsInf(f, 0) {
			if f < 0.25 {
				f = 0.25
			} else if f > 3.984375 {
				f = 3.984375
			}
			cal.gammaExponent = f
		}
	}
	if gc := v.Get("gammaContrast"); gc.Type() == js.TypeNumber {
		f := gc.Float()
		if !math.IsNaN(f) && !math.IsInf(f, 0) {
			if f < 0 {
				f = 0
			} else if f > 1 {
				f = 1
			}
			cal.gammaContrast = f
		}
	}
	if sx := v.Get("stemDarkenX"); sx.Type() == js.TypeNumber {
		f := sx.Float()
		if !math.IsNaN(f) && !math.IsInf(f, 0) {
			if f < 0 {
				f = 0
			} else if f > 1.0 {
				f = 1.0
			}
			cal.stemDarkenX = f
		}
	}
	if sy := v.Get("stemDarkenY"); sy.Type() == js.TypeNumber {
		f := sy.Float()
		if !math.IsNaN(f) && !math.IsInf(f, 0) {
			if f < 0 {
				f = 0
			} else if f > 1.0 {
				f = 1.0
			}
			cal.stemDarkenY = f
		}
	}
	return cal
}

type loadedFontEntry struct {
	face           *sfnt.Face
	meta           fontMetadata
	decodedBytes   int64
	pixelSize      int
	renderProfile  api.RenderProfile
	subpixelLayout bool
	hintingEnabled bool
	calibration    canvas2DCalibration
	ascender       int16
	descender      int16
	lineGap        int16
	unitsPerEm     uint16
}

type fontMetadata struct {
	id            string
	family        string
	subfamily     string
	fullName      string
	version       string
	format        string
	container     string
	numFaces      int
	faceIndex     int
	numGlyphs     int
	unitsPerEm    int
	ascender      int
	descender     int
	lineGap       int
	hasGSUB       bool
	hasGPOS       bool
	hasCOLR       bool
	hasVariations bool
	hasBasicLatin bool
	isIconFont    bool
	sampleGlyphs  string
	byteLength    int
}

var loadedFonts = make(map[string]*loadedFontEntry)
var fallbackFontIDs []string

func main() {
	fmt.Println("FreeType-Go WASM Loaded")

	// Legacy single-glyph API (backward compatible)
	js.Global().Set("renderGlyph", js.FuncOf(renderGlyph))

	// Multi-font registry & multi-line/paragraph rendering APIs
	js.Global().Set("loadFont", js.FuncOf(loadFont))
	js.Global().Set("unloadFont", js.FuncOf(unloadFont))
	js.Global().Set("setFallbackFonts", js.FuncOf(setFallbackFonts))
	js.Global().Set("renderText", js.FuncOf(renderText))

	// Keep the Go program running
	select {}
}

func setFallbackFonts(this js.Value, args []js.Value) (ret interface{}) {
	defer func() {
		if r := recover(); r != nil {
			ret = fmt.Sprintf("Error: internal failure: %v", r)
		}
	}()
	if len(args) < 1 || args[0].IsNull() || args[0].IsUndefined() {
		fallbackFontIDs = nil
		return true
	}
	arr := args[0]
	arrayCtor := js.Global().Get("Array")
	if !arrayCtor.Truthy() || !arrayCtor.Call("isArray", arr).Bool() {
		return "Error: fallback fonts must be an Array"
	}
	n := arr.Length()
	if n < 0 {
		n = 0
	}
	if n > maxFallbackFonts {
		n = maxFallbackFonts
	}
	next := make([]string, 0, n)
	seen := make(map[string]bool, n)
	for i := 0; i < n; i++ {
		v := arr.Index(i)
		if v.Type() != js.TypeString {
			continue
		}
		vLen := jsStringLength(v)
		if vLen <= 0 || vLen > maxFontIDLen {
			continue
		}
		id := v.String()
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		next = append(next, id)
	}
	fallbackFontIDs = next
	return true
}

func detectContainer(data []byte) string {
	if len(data) < 4 {
		return "Unknown"
	}
	sig := binary.BigEndian.Uint32(data[0:4])
	switch sig {
	case 0x774f4646: // "wOFF"
		return "WOFF"
	case 0x774f4632: // "wOF2"
		return "WOFF2"
	case 0x74746366: // "ttcf"
		return "TTC"
	case 0x4f54544f: // "OTTO"
		return "OTF"
	case 0x00010000, 0x74727565: // TrueType / 'true'
		return "TTF"
	default:
		return "SFNT"
	}
}

func readTableBytes(face *sfnt.Face, tag string, maxBytes int) ([]byte, bool) {
	s, err := face.GetTable(tag)
	if err != nil || s == nil {
		return nil, false
	}
	size := s.Size()
	if size <= 0 || size > int64(maxBytes) {
		return nil, false
	}
	buf := make([]byte, int(size))
	n, err := s.ReadAt(buf, 0)
	if err != nil && n != len(buf) {
		return nil, false
	}
	return buf[:n], true
}

func parseHheaMetrics(face *sfnt.Face) (ascender, descender, lineGap int16) {
	data, ok := readTableBytes(face, "hhea", 64)
	if !ok || len(data) < 10 {
		return 0, 0, 0
	}
	ascender = int16(binary.BigEndian.Uint16(data[4:6]))
	descender = int16(binary.BigEndian.Uint16(data[6:8]))
	lineGap = int16(binary.BigEndian.Uint16(data[8:10]))
	return ascender, descender, lineGap
}

func parseNameTable(face *sfnt.Face) (family, subfamily, fullName, version string) {
	const (
		maxNameRecordBytes = 4096
		maxNameDecodeBytes = 64 << 10
	)
	data, ok := readTableBytes(face, "name", 2<<20)
	if !ok || len(data) < 6 {
		return "", "", "", ""
	}
	count := int(binary.BigEndian.Uint16(data[2:4]))
	stringOffset := int(binary.BigEndian.Uint16(data[4:6]))
	if stringOffset > len(data) || 6+count*12 > len(data) {
		return "", "", "", ""
	}

	best := make(map[uint16]struct {
		score int
		value string
	})
	decodedBytes := 0

	for i := 0; i < count; i++ {
		recOff := 6 + i*12
		platformID := binary.BigEndian.Uint16(data[recOff : recOff+2])
		encodingID := binary.BigEndian.Uint16(data[recOff+2 : recOff+4])
		languageID := binary.BigEndian.Uint16(data[recOff+4 : recOff+6])
		nameID := binary.BigEndian.Uint16(data[recOff+6 : recOff+8])
		length := int(binary.BigEndian.Uint16(data[recOff+8 : recOff+10]))
		offset := int(binary.BigEndian.Uint16(data[recOff+10 : recOff+12]))

		switch nameID {
		case 1, 2, 4, 5, 16, 17:
		default:
			continue
		}

		var score int
		var isUTF16 bool
		switch {
		case platformID == 3 && (encodingID == 1 || encodingID == 10):
			isUTF16 = true
			score = 30
			if languageID == 0x0409 {
				score = 40
			}
		case platformID == 0:
			isUTF16 = true
			score = 25
		case platformID == 1 && encodingID == 0:
			isUTF16 = false
			score = 15
			if languageID == 0 {
				score = 20
			}
		default:
			continue
		}

		if prev, exists := best[nameID]; exists && score <= prev.score {
			continue
		}

		start := stringOffset + offset
		end := start + length
		if start < 0 || end > len(data) || start >= end {
			continue
		}
		if length > maxNameRecordBytes {
			length = maxNameRecordBytes
			if isUTF16 {
				length &^= 1
			}
			end = start + length
			if start >= end {
				continue
			}
		}
		if decodedBytes+length > maxNameDecodeBytes {
			continue
		}
		decodedBytes += length
		raw := data[start:end]

		var decoded string
		if isUTF16 {
			decoded = decodeUTF16BE(raw)
		} else {
			decoded = decodeMacASCII(raw)
		}
		decoded = strings.TrimSpace(strings.ReplaceAll(decoded, "\x00", ""))
		if decoded == "" {
			continue
		}
		best[nameID] = struct {
			score int
			value string
		}{score: score, value: decoded}
	}

	family = best[16].value
	if family == "" {
		family = best[1].value
	}
	subfamily = best[17].value
	if subfamily == "" {
		subfamily = best[2].value
	}
	fullName = best[4].value
	version = best[5].value
	return family, subfamily, fullName, version
}

func decodeUTF16BE(raw []byte) string {
	n := len(raw) / 2
	if n == 0 {
		return ""
	}
	u16 := make([]uint16, n)
	for i := 0; i < n; i++ {
		u16[i] = binary.BigEndian.Uint16(raw[i*2 : i*2+2])
	}
	return string(utf16.Decode(u16))
}

func decodeMacASCII(raw []byte) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, c := range raw {
		if c >= 0x20 && c < 0x7f {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func hasTable(face *sfnt.Face, tag string) bool {
	_, err := face.GetTable(tag)
	return err == nil
}

func configForProfile(profile api.RenderProfile, subpixelLayout, hintingEnabled bool, cal canvas2DCalibration) api.Config {
	var cfg api.Config
	if profile == api.RenderProfileCanvas2D {
		cfg = api.Canvas2DConfig().With(
			api.WithSubpixelPositioning(subpixelLayout, api.DefaultSubpixelPhases),
			api.WithGamma(api.GammaConfig{
				Enabled:        cal.gammaEnabled,
				Exponent:       cal.gammaExponent,
				Contrast:       cal.gammaContrast,
				ForegroundLuma: 0,
			}),
			api.WithStemDarkening(cal.stemDarkenX, cal.stemDarkenY),
		)
	} else {
		cfg = api.FreeTypeConfig()
	}
	if !hintingEnabled {
		cfg = cfg.With(api.WithHintingMode(api.HintingNone))
	}
	return cfg
}

func newConfiguredSystem(profile api.RenderProfile) api.FreetypeSystem {
	sys, err := freetype.DefaultFactory().NewSystem(configForProfile(profile, false, true, defaultCanvas2DCalibration()))
	if err == nil && sys != nil {
		return sys
	}
	r := raster.NewSmoothRasterizer()
	r.SetFreeTypeFillRule(true)
	fallback := core.NewSystemWithServices(nil, r, nil)
	fallback.SetGlyphRenderer(raster.NewGlyphRenderer(profile))
	return fallback
}

func newConfiguredRenderer(profile api.RenderProfile, subpixelLayout, hintingEnabled bool, cal canvas2DCalibration) api.GlyphRenderer {
	renderer, err := freetype.DefaultFactory().NewRenderer(configForProfile(profile, subpixelLayout, hintingEnabled, cal))
	if err == nil && renderer != nil {
		return renderer
	}
	r := raster.NewGlyphRenderer(profile)
	switch typed := r.(type) {
	case *raster.Canvas2DRenderer:
		typed.SetSubpixelPositioning(subpixelLayout)
		typed.SetHintingEnabled(hintingEnabled)
		typed.SetStemDarkening(cal.stemDarkenX, cal.stemDarkenY)
		if cal.gammaEnabled {
			lut := raster.BuildSkiaMaskGammaLUT(0, cal.gammaExponent, cal.gammaContrast)
			typed.SetGammaLUT(&lut)
		} else {
			typed.SetGammaLUT(nil)
		}
	case *raster.FreeTypeRenderer:
		typed.SetHintingEnabled(hintingEnabled)
	}
	return r
}

func parseRenderProfile(raw string) api.RenderProfile {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(api.RenderProfileCanvas2D), "canvas", "browser":
		return api.RenderProfileCanvas2D
	default:
		return api.RenderProfileFreeType
	}
}

func probeFontSpecimen(face *sfnt.Face) (hasBasicLatin bool, isIconFont bool, sampleGlyphs string) {
	latinMapped := 0
	for r := 'A'; r <= 'Z'; r++ {
		if gid, err := face.GetGlyphIndex(r); err == nil && gid != 0 {
			latinMapped++
		}
	}
	for r := 'a'; r <= 'z'; r++ {
		if gid, err := face.GetGlyphIndex(r); err == nil && gid != 0 {
			latinMapped++
		}
	}
	hasBasicLatin = latinMapped >= 10

	spaceGID, spaceErr := face.GetGlyphIndex(' ')
	spaceMapped := spaceErr == nil && spaceGID != 0

	// Probe Private Use Area icon ranges (e.g. FontAwesome U+F000..U+F8FF, Nerd Fonts U+E000..U+EFFF).
	const maxSample = 20
	seenGID := make(map[int]bool, maxSample*2)
	puaRunes := make([]rune, 0, maxSample)
	collectRange := func(dst *[]rune, start, end rune, limit int) {
		for r := start; r <= end && len(*dst) < limit; r++ {
			gid, err := face.GetGlyphIndex(r)
			if err != nil || gid == 0 || seenGID[gid] {
				continue
			}
			seenGID[gid] = true
			*dst = append(*dst, r)
		}
	}
	collectRange(&puaRunes, 0xF000, 0xF8FF, maxSample)
	if len(puaRunes) < maxSample {
		collectRange(&puaRunes, 0xE000, 0xEFFF, maxSample)
	}

	// Icon fonts either lack basic Latin coverage (e.g. FontAwesome 4, FA Regular/Brands)
	// or leave ASCII space unmapped while populating PUA icon ranges (e.g. FA6 Solid).
	isIconFont = !hasBasicLatin || (!spaceMapped && len(puaRunes) >= 8)

	var chosen []rune
	if len(puaRunes) >= 8 {
		chosen = puaRunes
	} else {
		seenGID = make(map[int]bool, maxSample*2)
		candidates := []rune("AaBbCcGg0123456789가나다라마바사永漢")
		for _, r := range candidates {
			if len(chosen) >= maxSample {
				break
			}
			gid, err := face.GetGlyphIndex(r)
			if err != nil || gid == 0 || seenGID[gid] {
				continue
			}
			seenGID[gid] = true
			chosen = append(chosen, r)
		}
		if len(chosen) < maxSample {
			collectRange(&chosen, 0x2190, 0x27BF, maxSample)
		}
		if len(chosen) < maxSample {
			collectRange(&chosen, 0x0021, 0x007E, maxSample)
		}
		if len(chosen) < maxSample {
			chosen = append(chosen, puaRunes...)
			if len(chosen) > maxSample {
				chosen = chosen[:maxSample]
			}
		}
	}

	if len(chosen) == 0 {
		return hasBasicLatin, isIconFont, ""
	}

	var b strings.Builder
	for i, r := range chosen {
		if i > 0 {
			if i%10 == 0 {
				b.WriteByte('\n')
			} else {
				b.WriteByte(' ')
			}
		}
		b.WriteRune(r)
	}
	return hasBasicLatin, isIconFont, b.String()
}

func loadFont(this js.Value, args []js.Value) (ret interface{}) {
	defer func() {
		if r := recover(); r != nil {
			ret = fmt.Sprintf("Error: internal failure: %v", r)
		}
	}()

	if len(args) < 2 {
		return "Error: loadFont requires (fontId, fontData[, faceIndex])"
	}
	if args[0].Type() != js.TypeString {
		return "Error: fontId must be a string"
	}
	fontIDLen := jsStringLength(args[0])
	if fontIDLen <= 0 {
		return "Error: fontId cannot be empty"
	}
	if fontIDLen > maxFontIDLen {
		return fmt.Sprintf("Error: fontId exceeds maximum length of %d characters", maxFontIDLen)
	}
	fontID := args[0].String()
	if fontID == "" {
		return "Error: fontId cannot be empty"
	}

	jsData := args[1]
	if !isUint8Array(jsData) {
		return "Error: fontData must be a Uint8Array"
	}
	dataLen := jsData.Length()
	if dataLen <= 0 || dataLen > maxWASMFontBytes {
		return fmt.Sprintf("Error: invalid fontData length %d", dataLen)
	}

	if _, replacing := loadedFonts[fontID]; !replacing && len(loadedFonts) >= maxLoadedFonts {
		return fmt.Sprintf("Error: maximum loaded font limit (%d) reached; unload a font first", maxLoadedFonts)
	}
	var retainedBytes int64
	var retainedDecodedBytes int64
	for id, existing := range loadedFonts {
		if id == fontID || existing == nil {
			continue
		}
		retainedBytes += int64(existing.meta.byteLength)
		dec := existing.decodedBytes
		if dec <= 0 {
			dec = int64(existing.meta.byteLength)
		}
		retainedDecodedBytes += dec
	}
	if retainedBytes+int64(dataLen) > maxTotalLoadedFontBytes {
		return fmt.Sprintf("Error: total loaded font memory exceeds limit (%d bytes); unload a font first", maxTotalLoadedFontBytes)
	}

	faceIndex := 0
	if len(args) >= 3 && !args[2].IsUndefined() && !args[2].IsNull() {
		if args[2].Type() != js.TypeNumber {
			return "Error: faceIndex must be a number"
		}
		faceIndex = args[2].Int()
		if faceIndex < 0 {
			return fmt.Sprintf("Error: invalid faceIndex %d", faceIndex)
		}
	}

	fontData := make([]byte, dataLen)
	js.CopyBytesToGo(fontData, jsData)
	container := detectContainer(fontData)

	var stream api.Stream = core.NewMemoryStream(fontData)
	stream, err := helper.DecodeWOFFIfNeeded(stream)
	if err != nil {
		return fmt.Sprintf("Error: decode WOFF container failed: %v", err)
	}
	decodedBytes := stream.Size()
	if decodedBytes <= 0 || decodedBytes > maxWASMFontBytes {
		return fmt.Sprintf("Error: decoded font size %d exceeds limit (%d bytes)", decodedBytes, maxWASMFontBytes)
	}
	if retainedDecodedBytes+decodedBytes > maxTotalLoadedFontBytes {
		return fmt.Sprintf("Error: total decoded font memory exceeds limit (%d bytes); unload a font first", maxTotalLoadedFontBytes)
	}

	numFaces, err := sfnt.NumFaces(stream)
	if err != nil {
		numFaces = 1
	}

	sys := newConfiguredSystem(api.RenderProfileFreeType)
	apiFace, err := sfnt.LoadFaceIndex(sys, stream, faceIndex)
	if err != nil {
		return fmt.Sprintf("Error: %v", err)
	}
	sfntFace, ok := apiFace.(*sfnt.Face)
	if !ok {
		return "Error: unexpected face implementation"
	}

	family, subfamily, fullName, version := parseNameTable(sfntFace)
	ascender, descender, lineGap := parseHheaMetrics(sfntFace)
	hasBasicLatin, isIconFont, sampleGlyphs := probeFontSpecimen(sfntFace)
	outlineFormat := "TrueType"
	if sfntFace.UsesCFFOutlines() {
		outlineFormat = "OpenType CFF"
	}

	meta := fontMetadata{
		id:            fontID,
		family:        family,
		subfamily:     subfamily,
		fullName:      fullName,
		version:       version,
		format:        outlineFormat,
		container:     container,
		numFaces:      numFaces,
		faceIndex:     faceIndex,
		numGlyphs:     sfntFace.GetNumGlyphs(),
		unitsPerEm:    int(sfntFace.GetUnitsPerEm()),
		ascender:      int(ascender),
		descender:     int(descender),
		lineGap:       int(lineGap),
		hasGSUB:       hasTable(sfntFace, "GSUB"),
		hasGPOS:       hasTable(sfntFace, "GPOS"),
		hasCOLR:       hasTable(sfntFace, "COLR"),
		hasVariations: hasTable(sfntFace, "fvar"),
		hasBasicLatin: hasBasicLatin,
		isIconFont:    isIconFont,
		sampleGlyphs:  sampleGlyphs,
		byteLength:    dataLen,
	}

	loadedFonts[fontID] = &loadedFontEntry{
		face:           sfntFace,
		meta:           meta,
		decodedBytes:   decodedBytes,
		pixelSize:      0,
		renderProfile:  api.RenderProfileFreeType,
		hintingEnabled: true,
		ascender:       ascender,
		descender:      descender,
		lineGap:        lineGap,
		unitsPerEm:     sfntFace.GetUnitsPerEm(),
	}

	return map[string]interface{}{
		"id":            meta.id,
		"family":        meta.family,
		"subfamily":     meta.subfamily,
		"fullName":      meta.fullName,
		"version":       meta.version,
		"format":        meta.format,
		"container":     meta.container,
		"numFaces":      meta.numFaces,
		"faceIndex":     meta.faceIndex,
		"numGlyphs":     meta.numGlyphs,
		"unitsPerEm":    meta.unitsPerEm,
		"ascender":      meta.ascender,
		"descender":     meta.descender,
		"lineGap":       meta.lineGap,
		"hasGSUB":       meta.hasGSUB,
		"hasGPOS":       meta.hasGPOS,
		"hasCOLR":       meta.hasCOLR,
		"hasVariations": meta.hasVariations,
		"hasBasicLatin": meta.hasBasicLatin,
		"isIconFont":    meta.isIconFont,
		"sampleGlyphs":  meta.sampleGlyphs,
		"byteLength":    meta.byteLength,
	}
}

func unloadFont(this js.Value, args []js.Value) (ret interface{}) {
	defer func() {
		if r := recover(); r != nil {
			ret = false
		}
	}()
	if len(args) < 1 || args[0].Type() != js.TypeString {
		return false
	}
	idLen := jsStringLength(args[0])
	if idLen <= 0 || idLen > maxFontIDLen {
		return false
	}
	id := args[0].String()
	_, existed := loadedFonts[id]
	delete(loadedFonts, id)
	return existed
}

type cachedGlyphBitmap struct {
	width   int
	height  int
	left    int
	top     int
	advance int32 // 26.6
	pixels  []byte
}

type glyphCacheKey struct {
	faceIdx int
	gid     int
	subX26  int32
}

type glyphLRUEntry struct {
	key   glyphCacheKey
	bmp   *cachedGlyphBitmap
	bytes int64
}

type glyphLRUCache struct {
	maxBytes int64
	curBytes int64
	items    map[glyphCacheKey]*list.Element
	order    *list.List
}

func newGlyphLRUCache(maxBytes int64) *glyphLRUCache {
	return &glyphLRUCache{
		maxBytes: maxBytes,
		items:    make(map[glyphCacheKey]*list.Element, 96),
		order:    list.New(),
	}
}

func (c *glyphLRUCache) Get(key glyphCacheKey) (*cachedGlyphBitmap, bool) {
	elem, ok := c.items[key]
	if !ok {
		return nil, false
	}
	c.order.MoveToFront(elem)
	return elem.Value.(*glyphLRUEntry).bmp, true
}

func (c *glyphLRUCache) Put(key glyphCacheKey, bmp *cachedGlyphBitmap) {
	entryBytes := int64(len(bmp.pixels)) + 64
	if elem, ok := c.items[key]; ok {
		old := elem.Value.(*glyphLRUEntry)
		c.curBytes -= old.bytes
		old.bmp = bmp
		old.bytes = entryBytes
		c.curBytes += entryBytes
		c.order.MoveToFront(elem)
	} else {
		if entryBytes > c.maxBytes {
			return
		}
		for c.curBytes+entryBytes > c.maxBytes && c.order.Len() > 0 {
			oldest := c.order.Back()
			ent := oldest.Value.(*glyphLRUEntry)
			delete(c.items, ent.key)
			c.order.Remove(oldest)
			c.curBytes -= ent.bytes
		}
		elem := c.order.PushFront(&glyphLRUEntry{
			key:   key,
			bmp:   bmp,
			bytes: entryBytes,
		})
		c.items[key] = elem
		c.curBytes += entryBytes
	}
	for c.curBytes > c.maxBytes && c.order.Len() > 0 {
		oldest := c.order.Back()
		ent := oldest.Value.(*glyphLRUEntry)
		delete(c.items, ent.key)
		c.order.Remove(oldest)
		c.curBytes -= ent.bytes
	}
}

type placedGlyph struct {
	faceIdx int
	gid     int
	subX26  int32
	x       int
	y       int
	width   int
	height  int
}

func isBreakableCJK(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hangul, unicode.Hiragana, unicode.Katakana)
}

func renderText(this js.Value, args []js.Value) (ret interface{}) {
	defer func() {
		if r := recover(); r != nil {
			ret = fmt.Sprintf("Error: internal failure: %v", r)
		}
	}()

	startTime := time.Now()

	if len(args) < 3 {
		return "Error: renderText requires (fontId, text, size[, maxWidth, lineHeightRatio])"
	}
	if args[0].Type() != js.TypeString {
		return "Error: fontId must be a string"
	}
	if args[1].Type() != js.TypeString {
		return "Error: text must be a string"
	}
	if args[2].Type() != js.TypeNumber {
		return "Error: size must be a number"
	}

	fontIDLen := jsStringLength(args[0])
	if fontIDLen <= 0 || fontIDLen > maxFontIDLen {
		return fmt.Sprintf("Error: fontId length %d must be in [1, %d]", fontIDLen, maxFontIDLen)
	}
	fontID := args[0].String()
	entry, ok := loadedFonts[fontID]
	if !ok || entry == nil || entry.face == nil {
		return fmt.Sprintf("Error: font %q is not loaded", fontID)
	}

	rawTextLen := jsStringLength(args[1])
	if rawTextLen < 0 || rawTextLen > maxRawTextUTF16Units {
		return fmt.Sprintf("Error: text exceeds maximum length of %d characters", maxTextRunes)
	}
	rawText := args[1].String()
	size := args[2].Int()
	if size <= 0 || size > maxWASMPixelSize {
		return fmt.Sprintf("Error: pixel size %d must be in [1, %d]", size, maxWASMPixelSize)
	}

	maxWidth := 900
	if len(args) >= 4 && args[3].Type() == js.TypeNumber {
		maxWidth = args[3].Int()
	}
	if maxWidth < 0 {
		maxWidth = 0
	}
	if maxWidth > maxCanvasWidth {
		maxWidth = maxCanvasWidth
	}

	lineHeightRatio := 1.4
	if len(args) >= 5 && args[4].Type() == js.TypeNumber {
		v := args[4].Float()
		if v >= 0.8 && v <= 3.0 {
			lineHeightRatio = v
		}
	}

	profile := api.RenderProfileFreeType
	if len(args) >= 6 && args[5].Type() == js.TypeString {
		if jsStringLength(args[5]) > maxShortOptionLen {
			return fmt.Sprintf("Error: render profile exceeds maximum length of %d characters", maxShortOptionLen)
		}
		profile = parseRenderProfile(args[5].String())
	}

	subpixelLayout := false
	if profile == api.RenderProfileCanvas2D && len(args) >= 7 && args[6].Type() == js.TypeBoolean {
		subpixelLayout = args[6].Bool()
	}
	hintingEnabled := true
	if len(args) >= 8 {
		switch args[7].Type() {
		case js.TypeBoolean:
			hintingEnabled = args[7].Bool()
		case js.TypeString:
			if jsStringLength(args[7]) > maxShortOptionLen {
				return fmt.Sprintf("Error: hinting mode exceeds maximum length of %d characters", maxShortOptionLen)
			}
			switch strings.ToLower(strings.TrimSpace(args[7].String())) {
			case "off", "none", "false", "0":
				hintingEnabled = false
			}
		}
	}
	calibration := defaultCanvas2DCalibration()
	if profile == api.RenderProfileCanvas2D && len(args) >= 9 {
		calibration = parseCanvas2DCalibration(args[8])
	}

	// Normalize line endings and tabs in a single bounded pass.
	normalized, runeCount, ok := normalizeRenderText(rawText, maxTextRunes)
	if !ok {
		return fmt.Sprintf("Error: text exceeds maximum length of %d characters", maxTextRunes)
	}
	if len(normalized) == 0 {
		return "Error: enter text to render"
	}

	// Build the active font fallback chain (primary first, followed by any loaded
	// fallback fonts) and ensure every face shares the same renderer profile,
	// hinting setting, and pixel size.
	chainEntries := make([]*loadedFontEntry, 0, 1+len(fallbackFontIDs))
	chainFaces := make([]*sfnt.Face, 0, 1+len(fallbackFontIDs))
	chainEntries = append(chainEntries, entry)
	chainFaces = append(chainFaces, entry.face)
	for _, fbID := range fallbackFontIDs {
		if fbID == fontID {
			continue
		}
		fbEntry, ok := loadedFonts[fbID]
		if !ok || fbEntry == nil || fbEntry.face == nil {
			continue
		}
		chainEntries = append(chainEntries, fbEntry)
		chainFaces = append(chainFaces, fbEntry.face)
	}

	configureEntry := func(e *loadedFontEntry) (api.GlyphRenderer, error) {
		f := e.face
		if e.renderProfile != profile || e.subpixelLayout != subpixelLayout || e.hintingEnabled != hintingEnabled || e.calibration != calibration || f.GlyphRenderer() == nil {
			f.SetGlyphRenderer(newConfiguredRenderer(profile, subpixelLayout, hintingEnabled, calibration))
			e.renderProfile = profile
			e.subpixelLayout = subpixelLayout
			e.hintingEnabled = hintingEnabled
			e.calibration = calibration
		}
		r := f.GlyphRenderer()
		if r == nil {
			r = newConfiguredRenderer(profile, subpixelLayout, hintingEnabled, calibration)
			f.SetGlyphRenderer(r)
			e.renderProfile = profile
			e.subpixelLayout = subpixelLayout
			e.hintingEnabled = hintingEnabled
			e.calibration = calibration
		}
		if e.pixelSize != size {
			if err := f.SetPixelSizes(size, size); err != nil {
				return nil, err
			}
			e.pixelSize = size
		}
		return r, nil
	}

	renderer, err := configureEntry(entry)
	if err != nil {
		return fmt.Sprintf("Error: invalid pixel size: %v", err)
	}
	for i := 1; i < len(chainEntries); i++ {
		if _, err := configureEntry(chainEntries[i]); err != nil {
			return fmt.Sprintf("Error: invalid pixel size: %v", err)
		}
	}

	// Precompute per-face advance scaling parameters matching Chromium/Skia.
	chainXScale266 := make([]int32, len(chainEntries))
	chainFuScale := make([]float64, len(chainEntries))
	for i, ce := range chainEntries {
		ceUPM := float64(ce.unitsPerEm)
		if ceUPM <= 0 {
			ceUPM = 1000
		}
		chainFuScale[i] = float64(size) / ceUPM
		if ce.unitsPerEm > 0 && profile == api.RenderProfileCanvas2D {
			// Match Chromium Blink/HarfBuzz + SkTypeface_Fontations (skrifa)
			// horizontal advance scaling: xScale = FT_MulDiv(ppem<<6, 0x10000, upm).
			xs := ftmath.DivFix(int32(size<<6), int32(ce.unitsPerEm))
			chainXScale266[i] = xs
			if xs != 0 {
				chainFuScale[i] = float64(xs) / (64.0 * 65536.0)
			}
		}
	}

	// Compute baseline metrics in pixels from the primary face.
	upm := float64(entry.unitsPerEm)
	if upm <= 0 {
		upm = 1000
	}
	ascenderPx := int(math.Ceil(float64(entry.ascender) * float64(size) / upm))
	descenderPx := int(math.Floor(float64(entry.descender) * float64(size) / upm))
	if ascenderPx <= 0 {
		ascenderPx = int(math.Ceil(float64(size) * 0.82))
	}
	if descenderPx >= 0 {
		descenderPx = -int(math.Ceil(float64(size) * 0.22))
	}
	lineStepPx := int(math.Round(float64(size) * lineHeightRatio))
	if lineStepPx < 1 {
		lineStepPx = 1
	}

	resolveFaceAndGID := func(r rune) (faceIdx int, gid int) {
		for i, cf := range chainFaces {
			if g, err := cf.GetGlyphIndex(r); err == nil && g != 0 {
				return i, g
			}
		}
		return 0, 0
	}
	_, spaceMappedGID := resolveFaceAndGID(' ')
	spaceUnmapped := spaceMappedGID == 0
	_, nbspMappedGID := resolveFaceAndGID('\u00a0')
	nbspUnmapped := nbspMappedGID == 0
	useSubpixelAdvances := renderer.SupportsSubpixelPositioning()
	fallbackSpaceAdv266 := fallbackSpaceAdvance266(size)
	if !useSubpixelAdvances {
		fallbackSpaceAdv266 = roundToPixel26Dot6(fallbackSpaceAdv266)
	}
	isUnmappedSpace := func(r rune) bool {
		return (r == ' ' && spaceUnmapped) || (r == '\u00a0' && nbspUnmapped)
	}

	// Per-call caches for glyph advances and rasterized bitmaps.
	runeAdvanceCache := make(map[rune]int32, 96)
	runeAdvance := func(r rune) int32 {
		if adv, ok := runeAdvanceCache[r]; ok {
			return adv
		}
		if isUnmappedSpace(r) {
			runeAdvanceCache[r] = fallbackSpaceAdv266
			return fallbackSpaceAdv266
		}
		fi, gid := resolveFaceAndGID(r)
		adv, _, err := chainFaces[fi].GetGlyphMetrics(gid)
		if err != nil {
			adv = int32(size<<6) / 2
		} else if !useSubpixelAdvances {
			adv = roundToPixel26Dot6(adv)
		}
		runeAdvanceCache[r] = adv
		return adv
	}

	// Wrap paragraphs into lines.
	usableWidthPx := maxWidth - defaultCanvasPadX*2
	if maxWidth > 0 && usableWidthPx < size {
		usableWidthPx = size
	}
	usableWidth266 := int64(usableWidthPx) << 6

	paragraphs := strings.Split(normalized, "\n")
	lines := make([]string, 0, len(paragraphs))
	lineDirs := make([]layout.Direction, 0, len(paragraphs))
	for _, para := range paragraphs {
		paraDir := layout.ResolveParagraphDirection(para)
		if para == "" {
			lines = append(lines, "")
			lineDirs = append(lineDirs, paraDir)
			continue
		}
		if maxWidth == 0 {
			lines = append(lines, para)
			lineDirs = append(lineDirs, paraDir)
			continue
		}
		wrapped := wrapParagraph(para, usableWidth266, runeAdvance)
		for _, wline := range wrapped {
			lines = append(lines, wline)
			lineDirs = append(lineDirs, paraDir)
		}
	}

	type uniqueGlyphKey struct {
		faceIdx int
		gid     int
	}
	glyphCache := newGlyphLRUCache(maxRenderTextGlyphCacheBytes)
	uniqueGlyphIDs := make(map[uniqueGlyphKey]struct{}, 96)
	rasterOps := 0
	var rasterPixels int64
	var renderErr string
	loadFlags := api.LoadDefault | api.LoadRender
	if !hintingEnabled {
		loadFlags = api.LoadNoHinting | api.LoadRender
	} else if profile == api.RenderProfileCanvas2D {
		// Linux Chromium Skia uses SkFontHinting::kSlight -> FT_LOAD_TARGET_LIGHT.
		loadFlags = api.LoadTargetLight | api.LoadRender
	}
	loadRasterGlyph := func(faceIdx int, gid int, subX26 int32) *cachedGlyphBitmap {
		key := glyphCacheKey{faceIdx: faceIdx, gid: gid, subX26: subX26}
		if cached, ok := glyphCache.Get(key); ok {
			return cached
		}
		if rasterOps >= maxRenderTextRasterOps || rasterPixels >= maxRenderTextRasterPixels {
			renderErr = "Error: render work budget exceeded"
			return nil
		}
		rasterOps++
		uniqueGlyphIDs[uniqueGlyphKey{faceIdx: faceIdx, gid: gid}] = struct{}{}
		res := &cachedGlyphBitmap{}
		slot, err := chainFaces[faceIdx].LoadGlyphWithSubpixel(gid, loadFlags, subX26, 0)
		if err != nil || slot == nil {
			glyphCache.Put(key, res)
			return res
		}
		if metrics, ok := api.GetGlyphSlotMetrics(slot); ok {
			res.advance = metrics.HoriAdvance
		}
		if img := slot.GetImage(); img != nil && validCanvasDims(img.Width, img.Height) && int64(len(img.Pixels)) >= int64(img.Width)*int64(img.Height)*4 {
			res.width = img.Width
			res.height = img.Height
			res.left = 0
			res.top = img.Height
			res.pixels = make([]byte, img.Width*img.Height)
			for y := 0; y < img.Height; y++ {
				for x := 0; x < img.Width; x++ {
					res.pixels[y*img.Width+x] = img.Pixels[(y*img.Width+x)*4+3]
				}
			}
			rasterPixels += int64(res.width) * int64(res.height)
		} else if bmp := slot.GetBitmap(); bmp != nil && validCanvasDims(bmp.GetWidth(), bmp.GetRows()) {
			w := bmp.GetWidth()
			h := bmp.GetRows()
			pitch := bmp.GetPitch()
			src := bmp.GetBuffer()
			left, top, hasPlacement := api.GetBitmapPlacement(bmp)
			if !hasPlacement {
				left = 0
				top = h
			}
			res.width = w
			res.height = h
			res.left = left
			res.top = top
			res.pixels = make([]byte, w*h)
			if cb, ok := bmp.(*core.Bitmap); ok && bmp.GetPixelMode() == api.MODE_MONO {
				for y := 0; y < h; y++ {
					for x := 0; x < w; x++ {
						if cb.MonoPixel(x, y) {
							res.pixels[y*w+x] = 255
						}
					}
				}
			} else if pitch >= w && int64(len(src)) >= int64(h-1)*int64(pitch)+int64(w) {
				for y := 0; y < h; y++ {
					copy(res.pixels[y*w:(y+1)*w], src[y*pitch:y*pitch+w])
				}
			}
			rasterPixels += int64(res.width) * int64(res.height)
		}
		glyphCache.Put(key, res)
		return res
	}

	// Shape and position all lines.
	placedCap := runeCount
	if placedCap > maxPlacedGlyphs {
		placedCap = maxPlacedGlyphs
	}
	placed := make([]placedGlyph, 0, placedCap)
	totalGlyphs := 0
	missingGlyphs := 0
	fallbackGlyphs := 0

	minX := 0
	minY := 0
	maxX := 0
	maxY := ascenderPx - descenderPx
	hasInk := false
	line0AdvancePx := 0.0
	haveLine0Advance := false

	scaleBase1616 := func(v int32, xScale266 int32) int64 {
		prod := int64(v) * int64(xScale266)
		if prod >= 0 {
			return (prod + 32) >> 6
		}
		return -((-prod + 32) >> 6)
	}
	scaleGPOS1616 := func(v int32, faceUPM uint16) int64 {
		if v == 0 || faceUPM == 0 {
			return 0
		}
		num := int64(v) * int64(size) * 65536
		den := int64(faceUPM)
		half := den / 2
		if num >= 0 {
			return (num + half) / den
		}
		return -((-num + half) / den)
	}

	processedLines := 0
	for lineIdx, line := range lines {
		baselineY := ascenderPx + lineIdx*lineStepPx
		if baselineY-ascenderPx > maxCanvasHeight {
			break
		}
		processedLines = lineIdx + 1
		lineBottom := baselineY - descenderPx
		if lineBottom > maxY {
			maxY = lineBottom
		}
		if line == "" {
			continue
		}

		// Track missing vs fallback visible glyphs before shaping.
		for _, r := range line {
			if r == ' ' || r == '\u00a0' || layout.IsDefaultIgnorableBidiControl(r) {
				continue
			}
			fi, gid := resolveFaceAndGID(r)
			if gid == 0 {
				missingGlyphs++
			} else if fi > 0 {
				fallbackGlyphs++
			}
		}

		var penX266, penY266 int64
		var penXPx float32
		lineDir := layout.DirLTR
		if lineIdx < len(lineDirs) {
			lineDir = lineDirs[lineIdx]
		}
		placeSegment := func(seg string) {
			if seg == "" || renderErr != "" {
				return
			}
			shaped := sfnt.ShapeWithFallback(chainFaces, seg, sfnt.ShapeOptions{Direction: lineDir})
			var segPenF32 float32
			for _, sg := range shaped {
				if renderErr != "" {
					return
				}
				fi := sg.FaceIndex
				if fi < 0 || fi >= len(chainEntries) {
					continue
				}
				gid := sg.GlyphID
				pos := sg.Position
				fe := chainEntries[fi]
				xScale266 := chainXScale266[fi]
				fuScale := chainFuScale[fi]

				var drawXPx int
				var subX26 int32
				if useSubpixelAdvances {
					// Match Blink ShapeResult: accumulate word-local advances in
					// 16.16 fixed-point converted to float32, added to line penXPx
					// in float32, then quantize to Skia's 1/4-pixel subpixel phases.
					var xPlacePx float32
					if pos.XPlacementFU != 0 {
						if xScale266 != 0 {
							xPlacePx = float32(scaleGPOS1616(pos.XPlacementFU, fe.unitsPerEm)) / 65536.0
						} else {
							xPlacePx = float32(float64(pos.XPlacementFU) * fuScale)
						}
					}
					xPx := float64(penXPx + segPenF32 + xPlacePx)
					if !math.IsNaN(xPx) && !math.IsInf(xPx, 0) {
						q4 := int64(math.Floor((xPx + 0.125) * 4.0))
						drawXPx = int(clampInt64ToInt32(q4 >> 2))
						subX26 = int32((q4 & 3) << 4)
					}
				} else {
					drawXPx, subX26 = renderer.QuantizeSubpixelOffset(clampInt64ToInt32(penX266 + int64(pos.XPlacement)))
				}
				drawYPx := baselineY - int(clampInt64ToInt32((penY266+int64(pos.YPlacement)+32)>>6))

				gb := loadRasterGlyph(fi, gid, subX26)
				if gb == nil {
					return
				}
				totalGlyphs++

				if useSubpixelAdvances {
					if pos.XAdvanceFU != 0 || pos.GPOSXAdvanceFU != 0 || pos.GPOSXAdvance != 0 {
						if xScale266 != 0 {
							baseFU := pos.XAdvanceFU - pos.GPOSXAdvanceFU
							adv1616 := scaleBase1616(baseFU, xScale266) + scaleGPOS1616(pos.GPOSXAdvanceFU, fe.unitsPerEm)
							segPenF32 += float32(adv1616) / 65536.0
						} else {
							segPenF32 += float32(float64(pos.XAdvanceFU) * fuScale)
						}
					} else if gb.advance != 0 {
						segPenF32 += float32(gb.advance+pos.GPOSXAdvance) / 64.0
					} else if pos.XAdvance != 0 {
						segPenF32 += float32(pos.XAdvance) / 64.0
					}
					penPx64 := float64(penXPx+segPenF32) * 64.0
					if !math.IsNaN(penPx64) && !math.IsInf(penPx64, 0) {
						penX266 = int64(math.Round(penPx64))
					}
				} else {
					advX266 := int64(gb.advance) + int64(roundToPixel26Dot6(pos.GPOSXAdvance))
					if gb.advance == 0 && pos.XAdvance != 0 {
						advX266 = int64(roundToPixel26Dot6(pos.XAdvance))
					}
					penX266 += advX266
				}

				if gb.width > 0 && gb.height > 0 {
					if len(placed) >= maxPlacedGlyphs {
						renderErr = fmt.Sprintf("Error: rendered glyph count exceeds limit (%d)", maxPlacedGlyphs)
						return
					}
					gx := drawXPx + gb.left
					gy := drawYPx - gb.top
					placed = append(placed, placedGlyph{
						faceIdx: fi,
						gid:     gid,
						subX26:  subX26,
						x:       gx,
						y:       gy,
						width:   gb.width,
						height:  gb.height,
					})
					if !hasInk {
						minX = gx
						minY = gy
						maxX = gx + gb.width
						if gy+gb.height > maxY {
							maxY = gy + gb.height
						}
						hasInk = true
					} else {
						if gx < minX {
							minX = gx
						}
						if gy < minY {
							minY = gy
						}
						if gx+gb.width > maxX {
							maxX = gx + gb.width
						}
						if gy+gb.height > maxY {
							maxY = gy + gb.height
						}
					}
				}

				penY266 += int64(pos.YAdvance)
			}
			if useSubpixelAdvances {
				penXPx += segPenF32
			}
		}

		// Blink's CachingWordShapeIterator splits pure-LTR Canvas2D lines at
		// ASCII space and NBSP word boundaries so GPOS kerning does not cross
		// spaces (matching Chrome Canvas2D for fonts like Playfair Display and
		// Libre Baskerville). For RTL/BiDi lines, shape the full line so UAX #9
		// visual reordering stays intact.
		splitWordsForCanvas2D := profile == api.RenderProfileCanvas2D &&
			lineDir == layout.DirLTR &&
			!lineHasRTLRunes(line)

		if spaceUnmapped || nbspUnmapped {
			segStart := 0
			for idx, r := range line {
				if isUnmappedSpace(r) {
					if idx > segStart {
						placeSegment(line[segStart:idx])
						if renderErr != "" {
							return renderErr
						}
					}
					penX266 += int64(fallbackSpaceAdv266)
					penXPx += float32(fallbackSpaceAdv266) / 64.0
					segStart = idx + len(string(r))
				}
			}
			if segStart < len(line) {
				placeSegment(line[segStart:])
			}
		} else if splitWordsForCanvas2D {
			segStart := 0
			for idx, r := range line {
				if r == ' ' || r == '\u00a0' {
					if idx > segStart {
						placeSegment(line[segStart:idx])
						if renderErr != "" {
							return renderErr
						}
					}
					rLen := len(string(r))
					placeSegment(line[idx : idx+rLen])
					if renderErr != "" {
						return renderErr
					}
					segStart = idx + rLen
				}
			}
			if segStart < len(line) {
				placeSegment(line[segStart:])
			}
		} else {
			placeSegment(line)
		}
		if renderErr != "" {
			return renderErr
		}

		penEndPx := int(clampInt64ToInt32((penX266 + 32) >> 6))
		if !haveLine0Advance && lineIdx == 0 {
			if useSubpixelAdvances {
				line0AdvancePx = float64(penXPx)
			} else {
				line0AdvancePx = float64(penX266) / 64.0
			}
			haveLine0Advance = true
		}
		if penEndPx > maxX {
			maxX = penEndPx
		}
	}
	if processedLines < len(lines) {
		lines = lines[:processedLines]
		if processedLines < len(lineDirs) {
			lineDirs = lineDirs[:processedLines]
		}
	}

	if minX > 0 {
		minX = 0
	}
	if minY > 0 {
		minY = 0
	}

	contentW64 := int64(maxX) - int64(minX)
	contentH64 := int64(maxY) - int64(minY)
	if contentW64 < int64(size/2) {
		contentW64 = int64(size / 2)
	}
	if contentH64 < int64(size) {
		contentH64 = int64(size)
	}

	outWidth64 := contentW64 + int64(defaultCanvasPadX*2)
	outHeight64 := contentH64 + int64(defaultCanvasPadY*2)
	if outWidth64 > maxCanvasWidth {
		outWidth64 = maxCanvasWidth
	}
	if outHeight64 > maxCanvasHeight {
		outHeight64 = maxCanvasHeight
	}
	outWidth := int(outWidth64)
	outHeight := int(outHeight64)
	if int64(outWidth)*int64(outHeight) > maxCanvasPixels {
		outHeight = maxCanvasPixels / outWidth
		if outHeight < 1 {
			outHeight = 1
		}
	}

	offsetX := defaultCanvasPadX - minX
	offsetY := defaultCanvasPadY - minY
	outPixels := make([]byte, outWidth*outHeight)

	var blitPixels int64
	for _, pg := range placed {
		dstX0 := pg.x + offsetX
		dstY0 := pg.y + offsetY
		if dstX0+pg.width <= 0 || dstX0 >= outWidth || dstY0+pg.height <= 0 || dstY0 >= outHeight {
			continue
		}
		gb := loadRasterGlyph(pg.faceIdx, pg.gid, pg.subX26)
		if gb == nil {
			return renderErr
		}
		if gb.width <= 0 || gb.height <= 0 || len(gb.pixels) < gb.width*gb.height {
			continue
		}
		rowStart := 0
		if dstY0 < 0 {
			rowStart = -dstY0
		}
		rowEnd := gb.height
		if dstY0+rowEnd > outHeight {
			rowEnd = outHeight - dstY0
		}
		colStart := 0
		if dstX0 < 0 {
			colStart = -dstX0
		}
		colEnd := gb.width
		if dstX0+colEnd > outWidth {
			colEnd = outWidth - dstX0
		}
		if rowStart >= rowEnd || colStart >= colEnd {
			continue
		}
		blitPixels += int64(rowEnd-rowStart) * int64(colEnd-colStart)
		if blitPixels > maxRenderTextPixelBlits {
			return "Error: render pixel blit budget exceeded"
		}
		for row := rowStart; row < rowEnd; row++ {
			dy := dstY0 + row
			srcRowOff := row * gb.width
			dstRowOff := dy * outWidth
			for col := colStart; col < colEnd; col++ {
				srcA := gb.pixels[srcRowOff+col]
				if srcA == 0 {
					continue
				}
				dx := dstX0 + col
				dstIdx := dstRowOff + dx
				dstA := outPixels[dstIdx]
				if dstA == 0 {
					outPixels[dstIdx] = srcA
				} else if srcA == 255 {
					outPixels[dstIdx] = 255
				} else if profile == api.RenderProfileCanvas2D {
					outPixels[dstIdx] = raster.SkiaSrcOverAlpha(srcA, dstA)
				} else {
					// Porter-Duff source-over alpha composition
					blended := int(srcA) + int(dstA) - (int(srcA)*int(dstA)+127)/255
					if blended > 255 {
						blended = 255
					}
					outPixels[dstIdx] = byte(blended)
				}
			}
		}
	}

	dst := js.Global().Get("Uint8Array").New(len(outPixels))
	js.CopyBytesToJS(dst, outPixels)

	jsLines := js.Global().Get("Array").New(len(lines))
	jsBaselines := js.Global().Get("Array").New(len(lines))
	jsLineDirs := js.Global().Get("Array").New(len(lines))
	for i, line := range lines {
		jsLines.SetIndex(i, line)
		jsBaselines.SetIndex(i, offsetY+ascenderPx+i*lineStepPx)
		if i < len(lineDirs) && lineDirs[i] == layout.DirRTL {
			jsLineDirs.SetIndex(i, "rtl")
		} else {
			jsLineDirs.SetIndex(i, "ltr")
		}
	}

	elapsedMs := float64(time.Since(startTime).Microseconds()) / 1000.0

	return map[string]interface{}{
		"width":          outWidth,
		"height":         outHeight,
		"pixels":         dst,
		"lineCount":      len(lines),
		"glyphCount":     totalGlyphs,
		"uniqueGlyphs":   len(uniqueGlyphIDs),
		"missingGlyphs":  missingGlyphs,
		"fallbackGlyphs": fallbackGlyphs,
		"renderMs":       math.Round(elapsedMs*100) / 100,
		"renderProfile":  string(renderer.Profile()),
		"hintingEnabled": hintingEnabled,
		"line0AdvancePx": math.Round(line0AdvancePx*100) / 100,
		"lines":          jsLines,
		"lineDirections": jsLineDirs,
		"originX":        offsetX,
		"baselines":      jsBaselines,
		"ascenderPx":     ascenderPx,
		"descenderPx":    descenderPx,
		"lineStepPx":     lineStepPx,
	}
}

func lineHasRTLRunes(line string) bool {
	for _, r := range line {
		if (r >= 0x0590 && r <= 0x08FF) || (r >= 0xFB1D && r <= 0xFDFF) || (r >= 0xFE70 && r <= 0xFEFF) {
			return true
		}
	}
	return false
}

func fallbackSpaceAdvance266(size int) int32 {
	adv := int32(math.Round(float64(size) * 0.25 * 64.0))
	if adv < 64 {
		adv = 64
	}
	return adv
}

func roundToPixel26Dot6(v int32) int32 {
	if v >= 0 {
		return (v + 32) &^ 63
	}
	return -((-v + 32) &^ 63)
}

func wrapParagraph(para string, maxWidth266 int64, runeAdvance func(rune) int32) []string {
	runes := []rune(para)
	if len(runes) == 0 {
		return []string{""}
	}

	var lines []string
	var curLine []rune
	var curWidth int64

	flushLine := func() {
		// Trim trailing spaces on wrapped lines
		end := len(curLine)
		for end > 0 && curLine[end-1] == ' ' {
			end--
		}
		lines = append(lines, string(curLine[:end]))
		curLine = curLine[:0]
		curWidth = 0
	}

	i := 0
	for i < len(runes) {
		r := runes[i]
		if r == ' ' {
			adv := int64(runeAdvance(r))
			if len(curLine) == 0 {
				// Keep leading spaces only on the very first line of a paragraph (indentation)
				if len(lines) == 0 {
					curLine = append(curLine, r)
					curWidth += adv
				}
				i++
				continue
			}
			if curWidth+adv <= maxWidth266 {
				curLine = append(curLine, r)
				curWidth += adv
			} else {
				flushLine()
			}
			i++
			continue
		}

		if isBreakableCJK(r) {
			adv := int64(runeAdvance(r))
			if len(curLine) > 0 && curWidth+adv > maxWidth266 {
				flushLine()
			}
			curLine = append(curLine, r)
			curWidth += adv
			i++
			continue
		}

		// Collect a non-space, non-CJK word token.
		start := i
		var wordWidth int64
		for i < len(runes) && runes[i] != ' ' && !isBreakableCJK(runes[i]) {
			wordWidth += int64(runeAdvance(runes[i]))
			i++
		}
		word := runes[start:i]

		if len(curLine) > 0 && curWidth+wordWidth > maxWidth266 {
			flushLine()
		}

		if wordWidth <= maxWidth266 {
			curLine = append(curLine, word...)
			curWidth += wordWidth
		} else {
			// Single word exceeds maxWidth: break cleanly by character.
			for _, wr := range word {
				adv := int64(runeAdvance(wr))
				if len(curLine) > 0 && curWidth+adv > maxWidth266 {
					flushLine()
				}
				curLine = append(curLine, wr)
				curWidth += adv
			}
		}
	}

	if len(curLine) > 0 || len(lines) == 0 {
		flushLine()
	}
	return lines
}

func renderGlyph(this js.Value, args []js.Value) (ret interface{}) {
	defer func() {
		if r := recover(); r != nil {
			ret = fmt.Sprintf("Error: internal failure: %v", r)
		}
	}()

	if len(args) < 3 {
		return "Error: missing arguments"
	}

	// 1. Validate and copy font data from JS Uint8Array
	jsData := args[0]
	if !isUint8Array(jsData) {
		return "Error: fontData must be a Uint8Array"
	}
	dataLen := jsData.Length()
	if dataLen <= 0 || dataLen > maxWASMFontBytes {
		return fmt.Sprintf("Error: invalid fontData length %d", dataLen)
	}
	if args[1].Type() != js.TypeNumber || args[2].Type() != js.TypeNumber {
		return "Error: charCode and size must be numbers"
	}

	charCode := args[1].Int()
	size := args[2].Int()
	if charCode < 0 || charCode > unicode.MaxRune {
		return fmt.Sprintf("Error: invalid character code %d", charCode)
	}
	if size <= 0 || size > maxWASMPixelSize {
		return fmt.Sprintf("Error: pixel size %d must be in [1, %d]", size, maxWASMPixelSize)
	}

	faceIndex := 0
	if len(args) >= 4 {
		if args[3].Type() != js.TypeNumber {
			return "Error: faceIndex must be a number"
		}
		faceIndex = args[3].Int()
		if faceIndex < 0 {
			return fmt.Sprintf("Error: invalid faceIndex %d", faceIndex)
		}
	}

	fontData := make([]byte, dataLen)
	js.CopyBytesToGo(fontData, jsData)

	// 2. Load Font
	var stream api.Stream = core.NewMemoryStream(fontData)
	stream, err := helper.DecodeWOFFIfNeeded(stream)
	if err != nil {
		return fmt.Sprintf("Error: decode WOFF container failed: %v", err)
	}
	if decodedBytes := stream.Size(); decodedBytes <= 0 || decodedBytes > maxWASMFontBytes {
		return fmt.Sprintf("Error: decoded font size %d exceeds limit (%d bytes)", decodedBytes, maxWASMFontBytes)
	}
	sys := newConfiguredSystem(api.RenderProfileFreeType)
	face, err := sfnt.LoadFaceIndex(sys, stream, faceIndex)
	if err != nil {
		return fmt.Sprintf("Error: %v", err)
	}
	if err := face.SetPixelSizes(size, size); err != nil {
		return fmt.Sprintf("Error: invalid pixel size: %v", err)
	}

	// 3. Get Glyph Index
	glyphIndex, err := face.GetGlyphIndex(rune(charCode))
	if err != nil {
		return fmt.Sprintf("Error: glyph not found for %c", charCode)
	}

	// 4. Load, Hint, and Rasterize with proper Y-up -> Y-down placement
	slot, err := face.LoadGlyph(glyphIndex, api.LoadDefault|api.LoadRender)
	if err != nil {
		return fmt.Sprintf("Error: load glyph failed: %v", err)
	}

	const pad = 8
	var outWidth, outHeight int
	var outPixels []byte

	if img := slot.GetImage(); img != nil && img.Width > 0 && img.Height > 0 {
		if img.Width > maxCanvasWidth-pad*2 || img.Height > maxCanvasHeight-pad*2 {
			return "Error: rendered glyph image exceeds maximum canvas dimensions"
		}
		outWidth = img.Width + pad*2
		outHeight = img.Height + pad*2
		if !validCanvasDims(outWidth, outHeight) {
			return "Error: rendered glyph image exceeds maximum canvas dimensions"
		}
		if int64(len(img.Pixels)) < int64(img.Width)*int64(img.Height)*4 {
			return "Error: rendered glyph image buffer truncated"
		}
		outPixels = make([]byte, outWidth*outHeight)
		for y := 0; y < img.Height; y++ {
			for x := 0; x < img.Width; x++ {
				srcIdx := (y*img.Width + x) * 4
				outPixels[(y+pad)*outWidth+(x+pad)] = img.Pixels[srcIdx+3]
			}
		}
	} else if bmp := slot.GetBitmap(); bmp != nil && bmp.GetWidth() > 0 && bmp.GetRows() > 0 {
		w := bmp.GetWidth()
		h := bmp.GetRows()
		if w > maxCanvasWidth-pad*2 || h > maxCanvasHeight-pad*2 {
			return "Error: rendered glyph bitmap exceeds maximum canvas dimensions"
		}
		outWidth = w + pad*2
		outHeight = h + pad*2
		if !validCanvasDims(outWidth, outHeight) {
			return "Error: rendered glyph bitmap exceeds maximum canvas dimensions"
		}
		pitch := bmp.GetPitch()
		src := bmp.GetBuffer()
		outPixels = make([]byte, outWidth*outHeight)

		if cb, ok := bmp.(*core.Bitmap); ok && bmp.GetPixelMode() == api.MODE_MONO {
			for y := 0; y < h; y++ {
				for x := 0; x < w; x++ {
					if cb.MonoPixel(x, y) {
						outPixels[(y+pad)*outWidth+(x+pad)] = 255
					}
				}
			}
		} else if pitch >= w && int64(len(src)) >= int64(h-1)*int64(pitch)+int64(w) {
			for y := 0; y < h; y++ {
				rowSrc := src[y*pitch : y*pitch+w]
				rowDst := outPixels[(y+pad)*outWidth+pad : (y+pad)*outWidth+pad+w]
				copy(rowDst, rowSrc)
			}
		}
	} else {
		outWidth = size/2 + pad*2
		if outWidth < 16 {
			outWidth = 16
		}
		outHeight = size + pad*2
		if !validCanvasDims(outWidth, outHeight) {
			return "Error: glyph canvas exceeds maximum dimensions"
		}
		outPixels = make([]byte, outWidth*outHeight)
	}

	// 5. Return as JS Uint8Array
	dst := js.Global().Get("Uint8Array").New(len(outPixels))
	js.CopyBytesToJS(dst, outPixels)

	return map[string]interface{}{
		"width":  outWidth,
		"height": outHeight,
		"pixels": dst,
	}
}
