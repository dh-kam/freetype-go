package sfnt

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"sort"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/autofit"
	"github.com/dh-kam/freetype-go/cff"
	"github.com/dh-kam/freetype-go/core"
	ftmath "github.com/dh-kam/freetype-go/math"
	"github.com/dh-kam/freetype-go/raster"
)

type activeGlyphSet struct {
	small    [8]int
	count    int
	overflow map[int]bool
}

func (a *activeGlyphSet) enter(glyphIndex int) bool {
	for i := 0; i < a.count; i++ {
		if a.small[i] == glyphIndex {
			return false
		}
	}
	if a.overflow != nil && a.overflow[glyphIndex] {
		return false
	}
	if a.count < len(a.small) {
		a.small[a.count] = glyphIndex
		a.count++
		return true
	}
	if a.overflow == nil {
		a.overflow = make(map[int]bool)
	}
	a.overflow[glyphIndex] = true
	return true
}

func (a *activeGlyphSet) leave(glyphIndex int) {
	if a.overflow != nil {
		if a.overflow[glyphIndex] {
			delete(a.overflow, glyphIndex)
			return
		}
	}
	for i := a.count - 1; i >= 0; i-- {
		if a.small[i] == glyphIndex {
			a.small[i] = a.small[a.count-1]
			a.count--
			return
		}
	}
}

func (f *Face) readLocaRange(glyphIndex int) (absOffset int64, length int64, err error) {
	if glyphIndex < 0 || glyphIndex >= f.GetNumGlyphs() {
		return 0, 0, fmt.Errorf("glyph index %d out of range", glyphIndex)
	}
	locaBase, locaLen, err := f.tableRange(tagLoca)
	if err != nil {
		return 0, 0, err
	}

	var offset, glyphLen uint32
	if f.head.IndexToLocFormat == 0 {
		relOff := int64(glyphIndex * 2)
		if relOff < 0 || relOff+4 > locaLen {
			return 0, 0, io.EOF
		}
		var b []byte
		if bs, ok := f.stream.(bytesStream); ok {
			if raw := bs.Bytes(); raw != nil {
				b = raw[locaBase+relOff : locaBase+relOff+4]
			}
		}
		if b == nil {
			if err := readExactAt(f.stream, f.locaBuf[:4], locaBase+relOff); err != nil {
				return 0, 0, err
			}
			b = f.locaBuf[:4]
		}
		o1 := binary.BigEndian.Uint16(b[0:2])
		o2 := binary.BigEndian.Uint16(b[2:4])
		if o2 < o1 {
			return 0, 0, fmt.Errorf("loca offsets are not monotonic for glyph %d", glyphIndex)
		}
		offset = uint32(o1) * 2
		glyphLen = uint32(o2)*2 - offset
	} else if f.head.IndexToLocFormat == 1 {
		relOff := int64(glyphIndex * 4)
		if relOff < 0 || relOff+8 > locaLen {
			return 0, 0, io.EOF
		}
		var b []byte
		if bs, ok := f.stream.(bytesStream); ok {
			if raw := bs.Bytes(); raw != nil {
				b = raw[locaBase+relOff : locaBase+relOff+8]
			}
		}
		if b == nil {
			if err := readExactAt(f.stream, f.locaBuf[:8], locaBase+relOff); err != nil {
				return 0, 0, err
			}
			b = f.locaBuf[:8]
		}
		o1 := binary.BigEndian.Uint32(b[0:4])
		o2 := binary.BigEndian.Uint32(b[4:8])
		if o2 < o1 {
			return 0, 0, fmt.Errorf("loca offsets are not monotonic for glyph %d", glyphIndex)
		}
		offset = o1
		glyphLen = o2 - offset
	} else {
		return 0, 0, fmt.Errorf("unsupported indexToLocFormat %d", f.head.IndexToLocFormat)
	}

	glyfBase, glyfLen, err := f.tableRange(tagGlyf)
	if err != nil {
		return 0, 0, err
	}
	if int64(offset) > glyfLen || int64(glyphLen) > glyfLen-int64(offset) {
		return 0, 0, fmt.Errorf("glyph %d range [%d,%d) exceeds glyf table length %d", glyphIndex, offset, offset+glyphLen, glyfLen)
	}
	if int64(glyphLen) > maxSingleGlyphBytes {
		return 0, 0, fmt.Errorf("glyph %d size %d exceeds maximum allowed glyph size %d", glyphIndex, glyphLen, maxSingleGlyphBytes)
	}
	return glyfBase + int64(offset), int64(glyphLen), nil
}

func (f *Face) compositeMetricsGlyphIndex(glyphIndex int, active *activeGlyphSet, depth int) (int, bool) {
	if glyphIndex < 0 || glyphIndex >= f.GetNumGlyphs() {
		return 0, false
	}
	if depth > maxCompositeGlyphDepth {
		return 0, false
	}
	if !active.enter(glyphIndex) {
		return 0, false
	}
	defer active.leave(glyphIndex)

	absOffset, length, err := f.readLocaRange(glyphIndex)
	if err != nil || length < glyphHeaderSize {
		return 0, false
	}

	var data []byte
	if bs, ok := f.stream.(bytesStream); ok {
		if raw := bs.Bytes(); raw != nil && absOffset >= 0 && absOffset+length <= int64(len(raw)) {
			data = raw[absOffset : absOffset+length]
		}
	}
	var compBuf [20]byte
	if data == nil {
		if err := readExactAt(f.stream, compBuf[:2], absOffset); err != nil {
			return 0, false
		}
		if int16(binary.BigEndian.Uint16(compBuf[:2])) >= 0 {
			return 0, false
		}
	} else if int16(binary.BigEndian.Uint16(data[0:2])) >= 0 {
		return 0, false
	}

	currOffset := int64(10)
	selectedGlyph := -1
	componentCount := 0
	for {
		componentCount++
		if componentCount > maxCompositeGlyphComponents {
			return 0, false
		}
		if currOffset+4 > length {
			return 0, false
		}
		var flags, subGlyphIndex uint16
		if data != nil {
			flags = binary.BigEndian.Uint16(data[currOffset : currOffset+2])
			subGlyphIndex = binary.BigEndian.Uint16(data[currOffset+2 : currOffset+4])
		} else {
			if err := readExactAt(f.stream, compBuf[:4], absOffset+currOffset); err != nil {
				return 0, false
			}
			flags = binary.BigEndian.Uint16(compBuf[0:2])
			subGlyphIndex = binary.BigEndian.Uint16(compBuf[2:4])
		}
		currOffset += 4

		if flags&ARG_1_AND_2_ARE_WORDS != 0 {
			currOffset += 4
		} else {
			currOffset += 2
		}

		switch {
		case flags&WE_HAVE_A_SCALE != 0:
			currOffset += 2
		case flags&WE_HAVE_AN_X_AND_Y_SCALE != 0:
			currOffset += 4
		case flags&WE_HAVE_A_TWO_BY_TWO != 0:
			currOffset += 8
		}
		if currOffset > length {
			return 0, false
		}

		if flags&USE_MY_METRICS != 0 {
			selectedGlyph = int(subGlyphIndex)
		}
		if flags&MORE_COMPONENTS == 0 {
			break
		}
	}

	if selectedGlyph < 0 || selectedGlyph >= f.GetNumGlyphs() {
		return 0, false
	}
	if nestedGlyph, ok := f.compositeMetricsGlyphIndex(selectedGlyph, active, depth+1); ok {
		return nestedGlyph, true
	}
	return selectedGlyph, true
}

const (
	ARG_1_AND_2_ARE_WORDS     = 0x0001
	ARGS_ARE_XY_VALUES        = 0x0002
	ROUND_XY_TO_GRID          = 0x0004
	WE_HAVE_A_SCALE           = 0x0008
	MORE_COMPONENTS           = 0x0020
	WE_HAVE_AN_X_AND_Y_SCALE  = 0x0040
	WE_HAVE_A_TWO_BY_TWO      = 0x0080
	WE_HAVE_INSTRUCTIONS      = 0x0100
	USE_MY_METRICS            = 0x0200
	OVERLAP_COMPOUND          = 0x0400
	SCALED_COMPONENT_OFFSET   = 0x0800
	UNSCALED_COMPONENT_OFFSET = 0x1000

	OVERLAP_SIMPLE = 0x40
)

const (
	glyphHeaderSize             int64 = 10
	maxCompositeGlyphDepth            = 64
	maxCompositeGlyphComponents       = 1024
	maxGlyphPoints                    = 65535
	maxSingleGlyphBytes         int64 = 8 << 20
	maxCompositeScratchBytes          = 16 << 20
	maxDecodedImageDim                = 8192
	maxDecodedImageBytes              = 64 << 20
)

type glyphLoadContext struct {
	active         activeGlyphSet
	depth          int
	componentCount int
	readBytes      int64
	compScratch    []byte
}

type glyphBBox struct {
	xMin int32
	yMin int32
	xMax int32
	yMax int32
}

type glyphMetrics26Dot6 struct {
	advance int32
	lsb     int32
}

type glyphLoadResult struct {
	outline          *core.Outline
	realPointCount   int
	metricPointStart int
	metricPointEnd   int
	metrics          glyphMetrics26Dot6
	hasMetrics       bool
	hasBytecodeHints bool
}

func (f *Face) LoadGlyph(glyphIndex int, loadFlags int) (api.GlyphSlot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.loadGlyphLocked(glyphIndex, loadFlags, 0, 0)
}

// LoadGlyphWithSubpixel loads and optionally rasterizes a glyph with explicit
// 26.6 subpixel phase offsets when a subpixel-capable GlyphRenderer (such as
// Canvas2DRenderer) is active.
func (f *Face) LoadGlyphWithSubpixel(glyphIndex int, loadFlags int, subpixelX26, subpixelY26 int32) (api.GlyphSlot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.loadGlyphLocked(glyphIndex, loadFlags, subpixelX26, subpixelY26)
}

func roundFloatToInt32(v float64) int32 {
	if v >= 0 {
		return int32(v + 0.5)
	}
	return int32(v - 0.5)
}

func (f *Face) cffHintDataLocked(glyphIndex int, glyphHints cff.GlyphHints) (stdHW26 int32, hasHints bool, hintData *api.CFFHintData) {
	if f.cff == nil || len(f.cff.FontDicts) == 0 {
		return 0, false, nil
	}
	fdIdx := 0
	if f.cff.FDSelect != nil {
		if idx, err := f.cff.FDSelect.FDIndex(glyphIndex); err == nil && idx >= 0 && idx < len(f.cff.FontDicts) {
			fdIdx = idx
		}
	}
	priv := f.cff.FontDicts[fdIdx].PrivateDict.Dict
	if priv == nil {
		return 0, false, nil
	}
	// Standard CFF Private DICT vertical hinting keys:
	//   6    = BlueValues (delta-encoded pairs; pair 0 is bottom/baseline, rest are top)
	//   7    = OtherBlues (delta-encoded bottom pairs)
	//   10   = StdHW
	//   3081 = 12<<8|9  BlueScale (default 0.039625)
	//   3082 = 12<<8|10 BlueShift (default 7)
	//   3083 = 12<<8|11 BlueFuzz  (default 1)
	//   3084 = 12<<8|12 StemSnapH
	if len(priv[6]) > 0 || len(priv[7]) > 0 || len(priv[3084]) > 0 {
		hasHints = true
	}
	if vals := priv[10]; len(vals) > 0 && vals[0] > 0 {
		stdHW26 = f.scaleFUnitsY(roundFloatToInt32(vals[0]))
		hasHints = true
	}
	if !hasHints && len(glyphHints.HStems) == 0 {
		return stdHW26, false, nil
	}

	blueScale := 0.039625
	if vals := priv[3081]; len(vals) > 0 && vals[0] > 0 {
		blueScale = vals[0]
	}
	blueShiftFU := 7.0
	if vals := priv[3082]; len(vals) > 0 && vals[0] >= 0 {
		blueShiftFU = vals[0]
	}
	blueFuzzFU := 1.0
	if vals := priv[3083]; len(vals) > 0 && vals[0] >= 0 {
		blueFuzzFU = vals[0]
	}

	upm := float64(f.head.UnitsPerEm)
	if upm <= 0 {
		upm = 1000
	}
	suppressOvershoot := (float64(f.yPPEM) / upm) < blueScale

	var zones []api.CFFBlueZone
	appendBlues := func(vals []float64, allBottom bool) {
		var cur float64
		for i := 0; i+1 < len(vals); i += 2 {
			cur += vals[i]
			lo := cur
			cur += vals[i+1]
			hi := cur
			isBottom := allBottom || i == 0
			var flatFU, overshootFU float64
			if isBottom {
				overshootFU = lo
				flatFU = hi
			} else {
				flatFU = lo
				overshootFU = hi
			}
			zones = append(zones, api.CFFBlueZone{
				Flat26:      f.scaleFUnitsY(roundFloatToInt32(flatFU)),
				Overshoot26: f.scaleFUnitsY(roundFloatToInt32(overshootFU)),
				IsBottom:    isBottom,
			})
		}
	}
	appendBlues(priv[6], false)
	appendBlues(priv[7], true)

	hStems := make([]api.CFFHStem, 0, len(glyphHints.HStems))
	for _, hs := range glyphHints.HStems {
		var ghostKind int8
		if hs.DY == -20 {
			ghostKind = -20
		} else if hs.DY == -21 {
			ghostKind = -21
		}
		hStems = append(hStems, api.CFFHStem{
			Bottom26:  f.scaleFUnitsY(roundFloatToInt32(hs.Y)),
			Top26:     f.scaleFUnitsY(roundFloatToInt32(hs.Y + hs.DY)),
			GhostKind: ghostKind,
		})
	}

	var masks []api.CFFHintMaskSpan
	if len(glyphHints.HintMasks) > 0 {
		masks = make([]api.CFFHintMaskSpan, len(glyphHints.HintMasks))
		for i, m := range glyphHints.HintMasks {
			masks[i] = api.CFFHintMaskSpan{
				PointStart: m.PointStart,
				Mask:       m.Mask,
			}
		}
	}

	hintData = &api.CFFHintData{
		BlueZones:         zones,
		HStems:            hStems,
		HintMasks:         masks,
		StdHW26:           stdHW26,
		BlueFuzz26:        f.scaleFUnitsY(roundFloatToInt32(blueFuzzFU)),
		BlueShift26:       f.scaleFUnitsY(roundFloatToInt32(blueShiftFU)),
		SuppressOvershoot: suppressOvershoot,
	}
	return stdHW26, hasHints, hintData
}

func (f *Face) cffHintParamsLocked(glyphIndex int, glyphHints cff.GlyphHints, applyHints bool) *autofit.CFFHintParams {
	upm := int32(f.head.UnitsPerEm)
	if upm <= 0 {
		upm = 1000
	}
	params := &autofit.CFFHintParams{
		UnitsPerEm: upm,
		XPPEM:      int32(f.xPPEM),
		YPPEM:      int32(f.yPPEM),
		XScale266:  f.computeCFFSizeScale(f.xPPEM),
		YScale266:  f.computeCFFSizeScale(f.yPPEM),
		BlueScale:  0.039625,
		BlueShift:  7,
		BlueFuzz:   1,
		ApplyHints: applyHints,
	}
	if f.hasBaseOS2 {
		params.HasEmBox = true
		params.EmBoxBottomFU = int32(f.os2.STypoDescender)
		params.EmBoxTopFU = int32(f.os2.STypoAscender)
	}
	if f.cff != nil && len(f.cff.FontDicts) > 0 {
		fdIdx := 0
		if f.cff.FDSelect != nil {
			if idx, err := f.cff.FDSelect.FDIndex(glyphIndex); err == nil && idx >= 0 && idx < len(f.cff.FontDicts) {
				fdIdx = idx
			}
		}
		if priv := f.cff.FontDicts[fdIdx].PrivateDict.Dict; priv != nil {
			params.BlueValues = priv[6]
			params.OtherBlues = priv[7]
			if vals := priv[3081]; len(vals) > 0 && vals[0] > 0 {
				params.BlueScale = vals[0]
			}
			if vals := priv[3082]; len(vals) > 0 && vals[0] >= 0 {
				params.BlueShift = vals[0]
			}
			if vals := priv[3083]; len(vals) > 0 && vals[0] >= 0 {
				params.BlueFuzz = vals[0]
			}
			if vals := priv[12<<8|17]; len(vals) > 0 {
				params.LanguageGroup = int(vals[0])
			}
		}
	}
	if len(glyphHints.HStems) > 0 {
		params.HStems = make([]autofit.CFFHStemFU, len(glyphHints.HStems))
		for i, hs := range glyphHints.HStems {
			params.HStems[i] = autofit.CFFHStemFU{Y: hs.Y, DY: hs.DY}
		}
	}
	if len(glyphHints.HintMasks) > 0 {
		params.HintMasks = make([]api.CFFHintMaskSpan, len(glyphHints.HintMasks))
		for i, m := range glyphHints.HintMasks {
			params.HintMasks[i] = api.CFFHintMaskSpan{
				PointStart: m.PointStart,
				Mask:       m.Mask,
			}
		}
	}
	return params
}

func (f *Face) loadGlyphLocked(glyphIndex int, loadFlags int, subpixelX26, subpixelY26 int32) (api.GlyphSlot, error) {
	renderer, rasterizer, decoder := f.snapshotSystemServicesLocked()
	cacheKey, useCache := f.glyphCacheKeySyncedLocked(glyphIndex, loadFlags, subpixelX26, subpixelY26, renderer, true)
	if useCache {
		if slot, ok := f.lookupCachedGlyphLocked(cacheKey, glyphIndex, loadFlags); ok {
			return slot, nil
		}
	}

	var imagePayload []byte

	if loadFlags&(api.LoadNoBitmap|api.LoadNoScale) == 0 {
		if f.sbix != nil {
			payload, err := f.sbix.GetImage(glyphIndex, embeddedBitmapRequestPPEM(f.yPPEM))
			if err == nil && payload != nil {
				imagePayload = payload
			}
		}
		if imagePayload == nil && f.cblc != nil && f.cbdt != nil {
			payload, err := GetCBLCImageAtPPEM(*f.cblc, *f.cbdt, glyphIndex, embeddedBitmapRequestPPEM(f.yPPEM))
			if err == nil && payload != nil {
				imagePayload = payload
			}
		}
	}

	var decodedImage *api.Image
	if imagePayload != nil && decoder != nil && isSafeEncodedImagePayload(imagePayload) {
		img, err := decoder.Decode(imagePayload)
		if err == nil && isSafeDecodedImage(img) {
			decodedImage = img
		}
	}

	if f.cff != nil {
		f.syncCFFVariationCoordinates()
		outline, glyphHints, err := f.cff.LoadGlyphOutlineWithHintsAt(glyphIndex, f.normalizedVariationCoordinates64())
		if err != nil {
			if decodedImage != nil {
				slot := &GlyphSlot{image: decodedImage}
				return f.finishLoadGlyphLocked(cacheKey, useCache, glyphIndex, loadFlags, slot), nil
			}
			return nil, err
		}
		unscaledMaxY := int32(0)
		if _, _, _, maxY, ok := outlineBounds(outline, realPointCount(outline)); ok {
			unscaledMaxY = cffDesignUnit(maxY)
		}
		isCanvas2D := renderer != nil && renderer.Profile() == api.RenderProfileCanvas2D
		stdHW26, hasCFFHints, cffHintData := f.cffHintDataLocked(glyphIndex, glyphHints)
		useCF2Hinting := !isCanvas2D && shouldHintGlyph(loadFlags) && loadFlags&api.LoadForceAutohint == 0 && f.xPPEM > 0 && f.yPPEM > 0
		if loadFlags&api.LoadNoScale == 0 {
			if useCF2Hinting {
				params := f.cffHintParamsLocked(glyphIndex, glyphHints, hasCFFHints || len(glyphHints.HStems) > 0)
				if err := autofit.ScaleAndHintCFFOutline(outline, params); err != nil {
					return nil, err
				}
			} else {
				f.scaleCFFOutline(outline)
			}
		}
		req := api.RenderRequest{
			PointCount:   realPointCount(outline),
			Mode:         renderModeForLoadFlags(loadFlags),
			LoadFlags:    loadFlags,
			SubpixelX26:  subpixelX26,
			SubpixelY26:  subpixelY26,
			PPEM:         int32(f.yPPEM),
			StdHW26:      stdHW26,
			IsCFF:        true,
			HasFontHints: hasCFFHints,
			CFFHints:     cffHintData,
		}
		if renderer != nil && loadFlags&api.LoadNoScale == 0 {
			if err := renderer.HintOutline(outline, req); err != nil {
				return nil, err
			}
		}
		bitmap, err := f.renderGlyphBitmapWithRequest(outline, req, renderer, rasterizer)
		if err != nil {
			return nil, err
		}
		metrics, hasMetrics := f.glyphMetricsForLoadFlags(glyphIndex, loadFlags)
		syntheticVertAdvance := int32(0)
		if !f.hasExplicitVerticalMetrics() {
			syntheticVertAdvance = f.syntheticVerticalAdvance(loadFlags)
		}
		slotMetrics, hasSlotMetrics := glyphSlotMetricsFromOutline(outline, realPointCount(outline), metrics, hasMetrics, syntheticVertAdvance)
		if minX, _, _, _, ok := outlineBounds(outline, realPointCount(outline)); ok {
			slotMetrics.HoriBearingX = minX
		} else {
			slotMetrics.HoriBearingX = 0
		}
		if hasMetrics {
			metrics.lsb = slotMetrics.HoriBearingX
		}
		if syntheticVertAdvance == 0 {
			f.applyCFFVerticalSlotMetrics(glyphIndex, loadFlags, unscaledMaxY, &slotMetrics)
		}
		if shouldGridFitSlotMetrics(loadFlags) {
			if !isCanvas2D {
				gridFitSlotMetricsFromOutline(outline, realPointCount(outline), &slotMetrics)
			}
			if renderer == nil || !renderer.SupportsSubpixelPositioning() {
				slotMetrics.HoriAdvance = roundToPixel26Dot6(slotMetrics.HoriAdvance)
			} else if hasMetrics {
				slotMetrics.HoriAdvance = metrics.advance
			}
			slotMetrics.VertAdvance = roundToPixel26Dot6(slotMetrics.VertAdvance)
			if hasMetrics {
				metrics.advance = slotMetrics.HoriAdvance
				metrics.lsb = slotMetrics.HoriBearingX
			}
		}
		slot := &GlyphSlot{
			outline:        outline,
			bitmap:         bitmap,
			image:          decodedImage,
			metrics:        metrics,
			hasMetrics:     hasMetrics,
			slotMetrics:    slotMetrics,
			hasSlotMetrics: hasSlotMetrics,
		}
		return f.finishLoadGlyphLocked(cacheKey, useCache, glyphIndex, loadFlags, slot), nil
	}

	isLightTarget := shouldHintGlyph(loadFlags) && isLoadTargetLight(loadFlags)
	forceCanvas2DLight := renderer != nil && renderer.Profile() == api.RenderProfileCanvas2D &&
		shouldHintGlyph(loadFlags) && (loadFlags&api.LoadForceAutohint != 0 || isLightTarget)
	forceDefaultLight := renderer == nil && isLightTarget
	bypassNativeTTHints := forceCanvas2DLight || forceDefaultLight

	if !bypassNativeTTHints && shouldHintGlyph(loadFlags) {
		_ = f.ensurePrepForLoadFlags(loadFlags)
	}
	if !bypassNativeTTHints && loadFlags&api.LoadPedantic != 0 && shouldHintGlyph(loadFlags) {
		if f.fpgmErr != nil {
			return nil, fmt.Errorf("pedantic fpgm execution failed: %w", f.fpgmErr)
		}
		if f.prepErr != nil {
			return nil, fmt.Errorf("pedantic prep execution failed: %w", f.prepErr)
		}
	}

	internalLoadFlags := loadFlags
	if bypassNativeTTHints {
		// Bypass native TrueType bytecode when light/auto hinting is requested.
		internalLoadFlags |= api.LoadNoHinting
	}

	var precomputedLightMetrics *autofit.LightFontMetrics
	var precomputedAdjYScale int32
	origYScale266 := f.yScale266
	useUnscaledLightLoad := bypassNativeTTHints && loadFlags&api.LoadNoScale == 0
	if useUnscaledLightLoad {
		precomputedLightMetrics, precomputedAdjYScale = f.lightFontMetricsLocked(glyphIndex)
		if precomputedLightMetrics != nil {
			precomputedLightMetrics.PreScaledY = true
		}
		// Match FreeType afloader.c af_loader_load_g: load the glyph unscaled
		// (FT_LOAD_NO_SCALE) so composite offsets are combined in FUnits before
		// a single final scaling pass, and unscaled FUnits are preserved for
		// autohinter segment/edge/strong-point geometry.
		internalLoadFlags |= api.LoadNoScale
	}

	result, err := f.loadGlyphInternal(glyphIndex, internalLoadFlags)
	if err != nil {
		f.yScale266 = origYScale266
		if decodedImage != nil {
			slot := &GlyphSlot{image: decodedImage}
			return f.finishLoadGlyphLocked(cacheKey, useCache, glyphIndex, loadFlags, slot), nil
		}
		return nil, err
	}

	// Capture unscaled FUnits and FreeType afloader.c vvector before scaling.
	var lightOrigFU []api.Vector
	var hasLightVVector bool
	var lightVVectorX, lightVVectorY, lightVertAdv26 int32
	if useUnscaledLightLoad {
		unscaledMetrics := result.metrics
		hasUnscaledMetrics := result.hasMetrics
		if !hasUnscaledMetrics {
			if m, ok := f.glyphMetricsForLoadFlags(glyphIndex, internalLoadFlags); ok {
				unscaledMetrics = m
				hasUnscaledMetrics = true
			}
		}
		unscaledSlotMetrics, hasUnscaledSlot := glyphSlotMetricsFromOutline(result.outline, result.realPointCount, unscaledMetrics, hasUnscaledMetrics, 0)
		if hasUnscaledSlot {
			unscaledHBX := unscaledSlotMetrics.HoriBearingX >> 6
			unscaledHBY := unscaledSlotMetrics.HoriBearingY >> 6
			unscaledVBX := unscaledSlotMetrics.VertBearingX >> 6
			unscaledVBY := unscaledSlotMetrics.VertBearingY >> 6
			unscaledVAdv := unscaledSlotMetrics.VertAdvance >> 6
			if !f.hasExplicitVerticalMetrics() {
				unscaledVAdv = f.syntheticVerticalAdvanceFUnits()
				unscaledHeight := unscaledSlotMetrics.Height >> 6
				unscaledHAdv := unscaledSlotMetrics.HoriAdvance >> 6
				unscaledVBX = unscaledHBX - unscaledHAdv/2
				unscaledVBY = (unscaledVAdv - unscaledHeight) / 2
			}
			yScaleForVert := precomputedAdjYScale
			if yScaleForVert == 0 {
				yScaleForVert = origYScale266
			}
			lightVVectorX = ftmath.MulFix(unscaledVBX-unscaledHBX, f.xScale266)
			lightVVectorY = ftmath.MulFix(unscaledVBY-unscaledHBY, yScaleForVert)
			lightVertAdv26 = ftmath.MulFix(unscaledVAdv, yScaleForVert)
			hasLightVVector = true
		}

		// Strip phantoms and apply -pp1.x origin shift in unscaled FUnits,
		// record integer FUnit coordinates, then scale once with (xScale266, adjYScale).
		unscaledOutline := stripGlyphPhantomsAndApplyOrigin(result.outline, result.realPointCount)
		if unscaledOutline != nil && len(unscaledOutline.Points) > 0 {
			lightOrigFU = make([]api.Vector, len(unscaledOutline.Points))
			for i, p := range unscaledOutline.Points {
				lightOrigFU[i] = api.Vector{
					X: p.X >> 6,
					Y: p.Y >> 6,
				}
			}
			if precomputedAdjYScale != 0 {
				f.yScale266 = precomputedAdjYScale
			}
			f.scaleOutline(unscaledOutline)
			f.yScale266 = origYScale266
		}
		result.outline = unscaledOutline
		result.realPointCount = realPointCount(unscaledOutline)
		if metrics, ok := f.glyphMetricsForLoadFlags(glyphIndex, loadFlags); ok {
			result.metrics = metrics
			result.hasMetrics = true
		} else {
			result.hasMetrics = false
		}
	}
	f.yScale266 = origYScale266

	if !result.hasMetrics {
		if metrics, ok := f.glyphMetricsForLoadFlags(glyphIndex, loadFlags); ok {
			result.metrics = metrics
			result.hasMetrics = true
		}
	}
	hasNativeTTHints := !bypassNativeTTHints && (result.hasBytecodeHints || len(f.fpgm) > 0)
	useCanvas2DLight := renderer != nil && renderer.Profile() == api.RenderProfileCanvas2D && shouldHintGlyph(loadFlags) && !hasNativeTTHints

	slotMetrics, hasSlotMetrics := glyphSlotMetricsFromOutline(result.outline, result.realPointCount, result.metrics, result.hasMetrics, 0)
	if !f.hasExplicitVerticalMetrics() {
		f.applySyntheticVerticalSlotMetrics(loadFlags, &slotMetrics)
	}
	if !useCanvas2DLight && !forceDefaultLight && shouldGridFitSlotMetrics(loadFlags) {
		gridFitSlotMetricsFromOutline(result.outline, result.realPointCount, &slotMetrics)
		if renderer != nil && renderer.SupportsSubpixelPositioning() {
			if linearMetrics, ok := f.glyphMetricsForLoadFlags(glyphIndex, loadFlags); ok {
				slotMetrics.HoriAdvance = linearMetrics.advance
			}
		} else {
			slotMetrics.HoriAdvance = roundToPixel26Dot6(slotMetrics.HoriAdvance)
		}
		if result.hasMetrics {
			result.metrics.advance = slotMetrics.HoriAdvance
			result.metrics.lsb = slotMetrics.HoriBearingX
		}
	}
	outline := result.outline
	if !useUnscaledLightLoad {
		outline = stripGlyphPhantomsAndApplyOrigin(result.outline, result.realPointCount)
	}
	attachLightFUnits := func(m *autofit.LightFontMetrics, adjYScale int32) *autofit.LightFontMetrics {
		if len(lightOrigFU) == 0 {
			return m
		}
		if m == nil {
			m = &autofit.LightFontMetrics{
				PreScaledY: true,
			}
		}
		m.OrigFU = lightOrigFU
		m.UnitsPerEm = int32(f.GetUnitsPerEm())
		m.XScaleFix = f.xScale266
		if m.YScaleFix == 0 {
			if adjYScale != 0 {
				m.YScaleFix = adjYScale
			} else {
				m.YScaleFix = origYScale266
			}
		}
		return m
	}
	if forceDefaultLight {
		lightMetrics, adjYScale := precomputedLightMetrics, precomputedAdjYScale
		if lightMetrics == nil && adjYScale == 0 {
			lightMetrics, adjYScale = f.lightFontMetricsLocked(glyphIndex)
		}
		lightMetrics = attachLightFUnits(lightMetrics, adjYScale)
		if err := autofit.NewLightHinter().HintWithMetrics(outline, int32(f.yPPEM), lightMetrics); err != nil {
			return nil, err
		}
		slotMetrics, hasSlotMetrics = glyphSlotMetricsFromOutline(outline, realPointCount(outline), result.metrics, result.hasMetrics, 0)
		if !hasLightVVector && !f.hasExplicitVerticalMetrics() {
			f.applySyntheticVerticalSlotMetricsWithYScale(loadFlags, &slotMetrics, adjYScale)
		}
		gridFitSlotMetricsFromOutline(outline, realPointCount(outline), &slotMetrics)
		if hasLightVVector {
			// Match FreeType afloader.c af_loader_load_glyph:
			// vertBearingX = FT_PIX_FLOOR( bbox.xMin + vvector.x )
			// vertBearingY = FT_PIX_FLOOR( bbox.yMax + vvector.y )
			slotMetrics.VertBearingX = floorToPixel26Dot6(slotMetrics.HoriBearingX + lightVVectorX)
			slotMetrics.VertBearingY = floorToPixel26Dot6(slotMetrics.HoriBearingY + lightVVectorY)
			slotMetrics.VertAdvance = roundToPixel26Dot6(lightVertAdv26)
		}
		slotMetrics.HoriAdvance = roundToPixel26Dot6(slotMetrics.HoriAdvance)
		if result.hasMetrics {
			result.metrics.advance = slotMetrics.HoriAdvance
			result.metrics.lsb = slotMetrics.HoriBearingX
		}
	}
	req := api.RenderRequest{
		PointCount:   realPointCount(outline),
		Mode:         renderModeForLoadFlags(loadFlags),
		LoadFlags:    loadFlags,
		SubpixelX26:  subpixelX26,
		SubpixelY26:  subpixelY26,
		PPEM:         int32(f.yPPEM),
		IsCFF:        false,
		HasFontHints: hasNativeTTHints,
	}
	var canvas2DAdjYScale int32
	if renderer != nil && loadFlags&api.LoadNoScale == 0 {
		if useCanvas2DLight {
			lightMetrics, adjYScale := precomputedLightMetrics, precomputedAdjYScale
			if lightMetrics == nil && adjYScale == 0 {
				lightMetrics, adjYScale = f.lightFontMetricsLocked(glyphIndex)
			}
			canvas2DAdjYScale = adjYScale
			if lightMetrics != nil || f.GetNumGlyphs() > 4 {
				// Non-Latin / icon font: pass an explicit LightFontMetrics
				// (with empty BlueZones + OrigFU) so HintOutlineWithMetrics runs
				// FreeType's AF_STYLE_NONE_DFLT stem-only light hinting.
				lightMetrics = attachLightFUnits(lightMetrics, adjYScale)
				if lightMetrics == nil {
					lightMetrics = &autofit.LightFontMetrics{}
				}
			}
			if c2d, ok := renderer.(*raster.Canvas2DRenderer); ok {
				if err := c2d.HintOutlineWithMetrics(outline, req, lightMetrics); err != nil {
					return nil, err
				}
			} else if err := renderer.HintOutline(outline, req); err != nil {
				return nil, err
			}
		} else if err := renderer.HintOutline(outline, req); err != nil {
			return nil, err
		}
	}
	if useCanvas2DLight {
		if !f.hasExplicitVerticalMetrics() && canvas2DAdjYScale != 0 {
			f.applySyntheticVerticalSlotMetricsWithYScale(loadFlags, &slotMetrics, canvas2DAdjYScale)
		}
		if minX, minY, maxX, maxY, ok := outlineBounds(outline, realPointCount(outline)); ok {
			slotMetrics.Width = maxX - minX
			slotMetrics.Height = maxY - minY
			slotMetrics.HoriBearingY = maxY
		}
		if shouldGridFitSlotMetrics(loadFlags) {
			if !renderer.SupportsSubpixelPositioning() {
				slotMetrics.HoriAdvance = roundToPixel26Dot6(slotMetrics.HoriAdvance)
			}
			slotMetrics.VertAdvance = roundToPixel26Dot6(slotMetrics.VertAdvance)
			if result.hasMetrics {
				result.metrics.advance = slotMetrics.HoriAdvance
			}
		}
	}
	bitmap, err := f.renderGlyphBitmapWithRequest(outline, req, renderer, rasterizer)
	if err != nil {
		return nil, err
	}
	slot := &GlyphSlot{
		outline:        outline,
		bitmap:         bitmap,
		image:          decodedImage,
		metrics:        result.metrics,
		hasMetrics:     result.hasMetrics,
		slotMetrics:    slotMetrics,
		hasSlotMetrics: hasSlotMetrics,
	}
	return f.finishLoadGlyphLocked(cacheKey, useCache, glyphIndex, loadFlags, slot), nil
}

func (f *Face) glyphMetricsForLoadFlags(glyphIndex int, loadFlags int) (glyphMetrics26Dot6, bool) {
	advance, lsb, err := f.getGlyphMetricsFUnits(glyphIndex)
	if err != nil {
		return glyphMetrics26Dot6{}, false
	}
	if loadFlags&api.LoadNoScale != 0 {
		return glyphMetrics26Dot6{advance: advance << 6, lsb: lsb << 6}, true
	}
	return glyphMetrics26Dot6{advance: f.scaleFUnitsX(advance), lsb: f.scaleFUnitsX(lsb)}, true
}

func embeddedBitmapRequestPPEM(ppem int) uint16 {
	if ppem <= 0 {
		return 0
	}
	if ppem > 0xffff {
		return 0xffff
	}
	return uint16(ppem)
}

func (f *Face) renderGlyphBitmap(outline *core.Outline, loadFlags int) (api.Bitmap, error) {
	req := api.RenderRequest{
		PointCount: realPointCount(outline),
		Mode:       renderModeForLoadFlags(loadFlags),
		LoadFlags:  loadFlags,
		PPEM:       int32(f.yPPEM),
		IsCFF:      f.cff != nil,
	}
	var rast api.Rasterizer
	if f.sys != nil {
		rast = f.sys.Rasterizer()
	}
	return f.renderGlyphBitmapWithRequest(outline, req, f.activeGlyphRendererLocked(), rast)
}

func (f *Face) renderGlyphBitmapWithRequest(outline *core.Outline, req api.RenderRequest, renderer api.GlyphRenderer, rast api.Rasterizer) (api.Bitmap, error) {
	if outline == nil || req.LoadFlags&api.LoadRender == 0 {
		return nil, nil
	}

	if renderer != nil {
		return renderer.RenderOutline(outline, req)
	}

	renderOutline, bitmap, _, ok := core.PrepareBitmapForOutline(outline, req.PointCount, req.Mode)
	if !ok {
		return nil, nil
	}
	if renderOutline == nil {
		return bitmap, nil
	}
	ppem := req.PPEM
	if ppem <= 0 {
		ppem = int32(f.yPPEM)
	}
	if ppem > 0 && ppem < 24 {
		renderOutline.Flags |= outlineHighPrecision
	}

	if rast == nil {
		rast = raster.NewSmoothRasterizer()
	}
	if err := rast.Render(renderOutline, bitmap); err != nil {
		return nil, err
	}
	return bitmap, nil
}

func isLoadTargetLight(loadFlags int) bool {
	return loadFlags&api.LoadTargetMask == api.LoadTargetLight
}

func renderModeForLoadFlags(loadFlags int) api.RenderMode {
	if loadFlags&api.LoadMonochrome != 0 {
		return api.RenderModeMono
	}
	switch loadFlags & api.LoadTargetMask {
	case api.LoadTargetLight:
		return api.RenderModeLight
	case api.LoadTargetMono:
		return api.RenderModeMono
	case api.LoadTargetLCD:
		return api.RenderModeLCD
	case api.LoadTargetLCDV:
		return api.RenderModeLCDV
	}
	if loadFlags&api.LoadRender != 0 {
		return api.RenderModeNormal
	}
	return api.RenderModeNormal
}

func (f *Face) hasExplicitVerticalMetrics() bool {
	return f.vhea.NumOfLongVerMetrics > 0 && len(f.vmtx.VMetrics) > 0
}

func (f *Face) syntheticVerticalAdvance(loadFlags int) int32 {
	advance := f.syntheticVerticalAdvanceFUnits()
	if advance == 0 {
		return 0
	}
	if loadFlags&api.LoadNoScale != 0 {
		return advance << 6
	}
	return f.scaleFUnitsY(advance)
}

func (f *Face) syntheticVerticalAdvanceFUnits() int32 {
	if f.hasBaseOS2 {
		return absInt32(int32(f.os2.STypoAscender) - int32(f.os2.STypoDescender))
	}
	if f.hasBaseHhea && (f.hhea.Ascender != 0 || f.hhea.Descender != 0) {
		return absInt32(int32(f.hhea.Ascender) - int32(f.hhea.Descender))
	}
	return int32(f.GetUnitsPerEm())
}

func absInt32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

func glyphSlotMetricsFromOutline(outline *core.Outline, realPoints int, metrics glyphMetrics26Dot6, hasMetrics bool, syntheticVertAdvance int32) (api.GlyphMetrics, bool) {
	if outline == nil {
		return api.GlyphMetrics{}, false
	}

	minX, minY, maxX, maxY, hasBounds := outlineBounds(outline, realPoints)
	slotMetrics := api.GlyphMetrics{}
	if hasBounds {
		slotMetrics.Width = maxX - minX
		slotMetrics.Height = maxY - minY
		slotMetrics.HoriBearingX = minX
		slotMetrics.HoriBearingY = maxY
	}
	if hasMetrics {
		slotMetrics.HoriBearingX = metrics.lsb
		slotMetrics.HoriAdvance = metrics.advance
	}
	if syntheticVertAdvance != 0 {
		slotMetrics.VertAdvance = syntheticVertAdvance
		return slotMetrics, true
	}
	if phantoms, ok := copyGlyphPhantoms(outline, realPoints); ok {
		slotMetrics.VertBearingX = minX - phantoms[2].X
		slotMetrics.VertBearingY = phantoms[2].Y - maxY
		slotMetrics.VertAdvance = phantoms[2].Y - phantoms[3].Y
	}
	return slotMetrics, true
}

func gridFitSlotMetricsFromOutline(outline *core.Outline, realPoints int, slotMetrics *api.GlyphMetrics) {
	if outline == nil || slotMetrics == nil {
		return
	}
	minX, minY, maxX, maxY, ok := outlineBounds(outline, realPoints)
	if !ok {
		if slotMetrics.HoriAdvance != 0 {
			slotMetrics.HoriAdvance = roundToPixel26Dot6(slotMetrics.HoriAdvance)
		}
		slotMetrics.VertBearingX = floorToPixel26Dot6(slotMetrics.VertBearingX)
		slotMetrics.VertBearingY = floorToPixel26Dot6(slotMetrics.VertBearingY)
		slotMetrics.VertAdvance = roundToPixel26Dot6(slotMetrics.VertAdvance)
		return
	}
	slotMetrics.VertBearingX = floorToPixel26Dot6(slotMetrics.VertBearingX)
	slotMetrics.VertBearingY = floorToPixel26Dot6(slotMetrics.VertBearingY)
	slotMetrics.VertAdvance = roundToPixel26Dot6(slotMetrics.VertAdvance)
	fittedMinX := floorToPixel26Dot6(minX)
	fittedMinY := floorToPixel26Dot6(minY)
	fittedMaxX := ceilToPixel26Dot6(maxX)
	fittedMaxY := ceilToPixel26Dot6(maxY)
	slotMetrics.Width = fittedMaxX - fittedMinX
	slotMetrics.Height = fittedMaxY - fittedMinY
	slotMetrics.HoriBearingX = fittedMinX
	slotMetrics.HoriBearingY = fittedMaxY
	slotMetrics.HoriAdvance = roundToPixel26Dot6(slotMetrics.HoriAdvance)
}

func floorToPixel26Dot6(v int32) int32 {
	return v &^ 63
}

func ceilToPixel26Dot6(v int32) int32 {
	return (v + 63) &^ 63
}

func roundToPixel26Dot6(v int32) int32 {
	return floorToPixel26Dot6(v + 32)
}

func (f *Face) applyCFFVerticalSlotMetrics(glyphIndex int, loadFlags int, unscaledMaxY int32, slotMetrics *api.GlyphMetrics) {
	if slotMetrics == nil {
		return
	}
	advanceHeight, topSideBearing, ok := f.verticalMetricsFUnits(glyphIndex)
	if !ok {
		return
	}
	slotMetrics.VertBearingX = slotMetrics.HoriBearingX - slotMetrics.HoriAdvance/2
	slotMetrics.VertAdvance = f.scaleFUnitsYForLoadFlags(advanceHeight, loadFlags)
	if f.hasVORG {
		originY := f.vorgOriginYFUnits(glyphIndex)
		slotMetrics.VertBearingY = f.scaleFUnitsYForLoadFlags(originY-unscaledMaxY, loadFlags)
		return
	}
	slotMetrics.VertBearingY = f.scaleFUnitsYForLoadFlags(topSideBearing, loadFlags)
}

func (f *Face) applySyntheticVerticalSlotMetrics(loadFlags int, slotMetrics *api.GlyphMetrics) {
	f.applySyntheticVerticalSlotMetricsWithYScale(loadFlags, slotMetrics, f.yScale266)
}

func (f *Face) applySyntheticVerticalSlotMetricsWithYScale(loadFlags int, slotMetrics *api.GlyphMetrics, yScale266 int32) {
	if slotMetrics == nil {
		return
	}
	advance := f.syntheticVerticalAdvanceFUnits()
	if advance == 0 {
		return
	}
	height := ceil26Dot6(slotMetrics.Height)
	if loadFlags&api.LoadNoScale == 0 {
		// FreeType's TrueType loader reverses scaled 26.6 bbox height with
		// size->metrics.y_scale, which is 64 times the f.yScale used for
		// fUnit-to-26.6 scaling here.
		if yScale266 != 0 {
			height = ftmath.DivFix(slotMetrics.Height, yScale266)
		} else if yScale := f.yScale << 6; yScale != 0 {
			height = ftmath.DivFix(slotMetrics.Height, yScale)
		}
	}
	topSideBearing := (advance - height) / 2
	slotMetrics.VertBearingX = slotMetrics.HoriBearingX - slotMetrics.HoriAdvance/2
	if loadFlags&api.LoadNoScale == 0 && yScale266 != 0 {
		slotMetrics.VertBearingY = ftmath.MulFix(topSideBearing, yScale266)
		slotMetrics.VertAdvance = ftmath.MulFix(advance, yScale266)
	} else {
		slotMetrics.VertBearingY = f.scaleFUnitsYForLoadFlags(topSideBearing, loadFlags)
		slotMetrics.VertAdvance = f.scaleFUnitsYForLoadFlags(advance, loadFlags)
	}
}

func outlineBounds(outline *core.Outline, realPoints int) (minX, minY, maxX, maxY int32, ok bool) {
	realPoints = clampRealPointCount(realPoints, outline)
	if realPoints == 0 {
		return 0, 0, 0, 0, false
	}
	minX = outline.Points[0].X
	minY = outline.Points[0].Y
	maxX = minX
	maxY = minY
	for i := 1; i < realPoints; i++ {
		p := outline.Points[i]
		if p.X < minX {
			minX = p.X
		}
		if p.Y < minY {
			minY = p.Y
		}
		if p.X > maxX {
			maxX = p.X
		}
		if p.Y > maxY {
			maxY = p.Y
		}
	}
	return minX, minY, maxX, maxY, true
}

func floor26Dot6(v int32) int32 {
	if v >= 0 {
		return v >> 6
	}
	return -int32((int64(-v) + 63) >> 6)
}

func ceil26Dot6(v int32) int32 {
	return -floor26Dot6(-v)
}

func (f *Face) loadGlyphInternal(glyphIndex int, loadFlags int) (glyphLoadResult, error) {
	var ctx glyphLoadContext
	return f.loadGlyphInternalWithContext(glyphIndex, loadFlags, &ctx)
}

func (f *Face) loadGlyphInternalWithContext(glyphIndex int, loadFlags int, ctx *glyphLoadContext) (glyphLoadResult, error) {
	if glyphIndex < 0 || glyphIndex >= f.GetNumGlyphs() {
		return glyphLoadResult{}, fmt.Errorf("glyph index %d out of range", glyphIndex)
	}
	if ctx == nil {
		ctx = &glyphLoadContext{}
	}
	if ctx.depth > maxCompositeGlyphDepth {
		return glyphLoadResult{}, fmt.Errorf("composite glyph depth exceeded at glyph %d", glyphIndex)
	}
	if !ctx.active.enter(glyphIndex) {
		return glyphLoadResult{}, fmt.Errorf("composite glyph cycle references glyph %d", glyphIndex)
	}
	defer ctx.active.leave(glyphIndex)

	absOffset, length, err := f.readLocaRange(glyphIndex)
	if err != nil {
		return glyphLoadResult{}, err
	}
	if length == 0 {
		// Empty glyph
		return glyphLoadResult{outline: &core.Outline{}}, nil
	}
	if length < glyphHeaderSize {
		return glyphLoadResult{}, fmt.Errorf("glyph %d is too short: %d bytes", glyphIndex, length)
	}

	var data []byte
	compScratchBase := -1
	if bs, ok := f.stream.(bytesStream); ok {
		if raw := bs.Bytes(); raw != nil && absOffset >= 0 && absOffset+length <= int64(len(raw)) {
			data = raw[absOffset : absOffset+length]
		}
	}
	if data == nil {
		if ctx.readBytes+length > maxCompositeScratchBytes {
			return glyphLoadResult{}, fmt.Errorf("glyph read budget exceeded at glyph %d", glyphIndex)
		}
		ctx.readBytes += length

		// Peek header to distinguish simple vs composite without retaining composite bytes in f.simpleBuf.
		if err := readExactAt(f.stream, f.hdrBuf[:], absOffset); err != nil {
			return glyphLoadResult{}, err
		}
		if int16(binary.BigEndian.Uint16(f.hdrBuf[0:2])) >= 0 {
			n := int(length)
			if cap(f.simpleBuf) < n {
				f.simpleBuf = make([]byte, n)
			} else {
				f.simpleBuf = f.simpleBuf[:n]
			}
			copy(f.simpleBuf[:10], f.hdrBuf[:])
			if n > 10 {
				if err := readExactAt(f.stream, f.simpleBuf[10:n], absOffset+10); err != nil {
					return glyphLoadResult{}, err
				}
			}
			data = f.simpleBuf
			defer func() {
				if cap(f.simpleBuf) > maxRetainedGlyphBuf {
					f.simpleBuf = nil
				}
			}()
		} else {
			n := int(length)
			compScratchBase = len(ctx.compScratch)
			if compScratchBase+n > maxCompositeScratchBytes {
				return glyphLoadResult{}, fmt.Errorf("composite glyph scratch buffer limit exceeded at glyph %d", glyphIndex)
			}
			if cap(ctx.compScratch)-compScratchBase < n {
				newCap := cap(ctx.compScratch) * 2
				if newCap < compScratchBase+n {
					newCap = compScratchBase + n
				}
				if newCap > maxCompositeScratchBytes {
					newCap = maxCompositeScratchBytes
				}
				grown := make([]byte, compScratchBase+n, newCap)
				copy(grown, ctx.compScratch)
				ctx.compScratch = grown
			} else {
				ctx.compScratch = ctx.compScratch[:compScratchBase+n]
			}
			buf := ctx.compScratch[compScratchBase : compScratchBase+n]
			copy(buf[:10], f.hdrBuf[:])
			if n > 10 {
				if err := readExactAt(f.stream, buf[10:n], absOffset+10); err != nil {
					ctx.compScratch = ctx.compScratch[:compScratchBase]
					return glyphLoadResult{}, err
				}
			}
			data = buf
			defer func() {
				ctx.compScratch = ctx.compScratch[:compScratchBase]
			}()
		}
	}

	numberOfContours := int16(binary.BigEndian.Uint16(data[0:2]))
	bbox := glyphBBox{
		xMin: int32(int16(binary.BigEndian.Uint16(data[2:4]))),
		yMin: int32(int16(binary.BigEndian.Uint16(data[4:6]))),
		xMax: int32(int16(binary.BigEndian.Uint16(data[6:8]))),
		yMax: int32(int16(binary.BigEndian.Uint16(data[8:10]))),
	}

	if numberOfContours >= 0 {
		return f.parseSimpleGlyphBytes(data, numberOfContours, glyphIndex, loadFlags, bbox)
	}
	return f.parseCompositeGlyphBytes(data, glyphIndex, loadFlags, ctx, bbox)
}

func (f *Face) getPhantomPoints(glyphIndex int, bbox glyphBBox, loadFlags int) [4]api.Vector {
	points := f.getPhantomPointsFUnits(glyphIndex, bbox, false)
	if loadFlags&api.LoadNoScale != 0 {
		return points
	}
	for i := range points {
		points[i].X = f.scale26Dot6X(points[i].X)
		points[i].Y = f.scale26Dot6Y(points[i].Y)
	}
	return points
}

func (f *Face) getPhantomPointsFUnits(glyphIndex int, bbox glyphBBox, knownSimple bool) [4]api.Vector {
	var advance, lsb int32
	var err error
	if knownSimple {
		advance, lsb, err = f.getGlyphMetricsFUnitsDirect(glyphIndex)
	} else {
		advance, lsb, err = f.getGlyphMetricsFUnits(glyphIndex)
	}
	if err != nil {
		advance = 0
		lsb = bbox.xMin
	}
	leftOrigin := bbox.xMin - lsb

	advanceHeight := int32(f.GetUnitsPerEm())
	topOrigin := bbox.yMax
	verticalOriginX := (leftOrigin << 6) + (advance<<6)/2

	if verticalAdvance, topSideBearing, ok := f.verticalMetricsFUnits(glyphIndex); ok {
		advanceHeight = verticalAdvance
		topOrigin = bbox.yMax + topSideBearing
	} else {
		advanceHeight = f.syntheticVerticalAdvanceFUnits()
		topSideBearing := (advanceHeight - (bbox.yMax - bbox.yMin)) / 2
		topOrigin = bbox.yMax + topSideBearing
	}

	return [4]api.Vector{
		{X: leftOrigin << 6, Y: 0},
		{X: (leftOrigin + advance) << 6, Y: 0},
		{X: verticalOriginX, Y: topOrigin << 6},
		{X: verticalOriginX, Y: (topOrigin - advanceHeight) << 6},
	}
}

func (f *Face) verticalMetricsFUnits(glyphIndex int) (advanceHeight int32, topSideBearing int32, ok bool) {
	if !f.hasExplicitVerticalMetrics() {
		return 0, 0, false
	}
	numVMetrics := int(f.vhea.NumOfLongVerMetrics)
	if numVMetrics <= 0 || numVMetrics > len(f.vmtx.VMetrics) {
		return 0, 0, false
	}
	if glyphIndex < numVMetrics {
		advanceHeight = int32(f.vmtx.VMetrics[glyphIndex].AdvanceHeight)
		topSideBearing = int32(f.vmtx.VMetrics[glyphIndex].TopSideBearing)
	} else {
		advanceHeight = int32(f.vmtx.VMetrics[numVMetrics-1].AdvanceHeight)
		tsbIndex := glyphIndex - numVMetrics
		if tsbIndex >= 0 && tsbIndex < len(f.vmtx.TopSideBearings) {
			topSideBearing = int32(f.vmtx.TopSideBearings[tsbIndex])
		}
	}
	if f.varEngine != nil {
		advanceHeight += f.varEngine.GetAdvanceHeightDelta(glyphIndex)
		topSideBearing += f.varEngine.GetTSBDelta(glyphIndex)
	}
	return advanceHeight, topSideBearing, true
}

func (f *Face) vorgOriginYFUnits(glyphIndex int) int32 {
	originY := int32(f.vorg.DefaultVertOriginY)
	metrics := f.vorg.VertOriginYMetrics
	if glyphIndex >= 0 && glyphIndex <= 0xffff && len(metrics) > 0 {
		idx := sort.Search(len(metrics), func(i int) bool {
			return int(metrics[i].GlyphIndex) >= glyphIndex
		})
		if idx < len(metrics) && int(metrics[idx].GlyphIndex) == glyphIndex {
			originY = int32(metrics[idx].VertOriginY)
		}
	}
	if f.varEngine != nil {
		originY += f.varEngine.GetVOrgDelta(glyphIndex)
	}
	return originY
}

func (f *Face) applyGlyphVariation(glyphIndex int, outline *core.Outline) error {
	if f.varEngine == nil || outline == nil {
		return nil
	}
	return f.varEngine.ApplyVariation(glyphIndex, outline)
}

func (f *Face) glyphVariationDeltas(glyphIndex int, points []api.Vector, contours []int) ([]api.Vector, error) {
	if f.varEngine == nil {
		return make([]api.Vector, len(points)), nil
	}
	return f.varEngine.GetGlyphDeltas(glyphIndex, points, contours)
}

func (f *Face) parseSimpleGlyphBytes(data []byte, numberOfContours int16, glyphIndex int, loadFlags int, bbox glyphBBox) (glyphLoadResult, error) {
	if numberOfContours <= 0 {
		return glyphLoadResult{outline: &core.Outline{}}, nil
	}
	nContours := int(numberOfContours)
	instrLenOff := 10 + nContours*2
	if instrLenOff+2 > len(data) {
		return glyphLoadResult{}, io.EOF
	}

	prevEnd := -1
	for i := 0; i < nContours; i++ {
		off := 10 + i*2
		endPt := int(binary.BigEndian.Uint16(data[off : off+2]))
		if i > 0 && endPt < prevEnd {
			return glyphLoadResult{}, fmt.Errorf("simple glyph %d contour end points are not monotonic", glyphIndex)
		}
		prevEnd = endPt
	}
	lastPointIndex := prevEnd
	numPoints := lastPointIndex + 1

	instructionLength := int(binary.BigEndian.Uint16(data[instrLenOff : instrLenOff+2]))
	flagsOffset := instrLenOff + 2 + instructionLength
	if flagsOffset > len(data) {
		return glyphLoadResult{}, io.EOF
	}

	if cap(f.flagBuf) < numPoints {
		f.flagBuf = make([]byte, numPoints)
	}
	flags := f.flagBuf[:numPoints]
	defer func() {
		if cap(f.flagBuf) > maxRetainedFlagBuf {
			f.flagBuf = nil
		}
	}()

	currOffset := flagsOffset
	for i := 0; i < numPoints; {
		if currOffset >= len(data) {
			return glyphLoadResult{}, io.EOF
		}
		flag := data[currOffset]
		currOffset++
		flags[i] = flag
		i++
		if flag&0x08 != 0 { // Repeat flag
			if currOffset >= len(data) {
				return glyphLoadResult{}, io.EOF
			}
			repeatCount := int(data[currOffset])
			currOffset++
			for j := 0; j < repeatCount && i < numPoints; j++ {
				flags[i] = flag
				i++
			}
		}
	}

	outline := &core.Outline{
		Points:   make([]api.Vector, numPoints+4),
		Tags:     make([]byte, numPoints+4),
		Contours: make([]int, nContours),
	}
	if numPoints > 0 && flags[0]&OVERLAP_SIMPLE != 0 {
		outline.Flags |= core.OutlineOverlap
	}
	for i := 0; i < nContours; i++ {
		off := 10 + i*2
		outline.Contours[i] = int(binary.BigEndian.Uint16(data[off : off+2]))
	}

	pts := outline.Points
	tags := outline.Tags
	var lastX int32
	for i := 0; i < numPoints; i++ {
		flag := flags[i]
		tags[i] = flag & 0x01 // Bit 0 is onCurve
		if flag&0x02 != 0 {   // X Short Vector
			if currOffset >= len(data) {
				return glyphLoadResult{}, io.EOF
			}
			val := int32(data[currOffset])
			currOffset++
			if flag&0x10 != 0 {
				lastX += val
			} else {
				lastX -= val
			}
		} else if flag&0x10 == 0 {
			if currOffset+2 > len(data) {
				return glyphLoadResult{}, io.EOF
			}
			val := int16(binary.BigEndian.Uint16(data[currOffset : currOffset+2]))
			currOffset += 2
			lastX += int32(val)
		}
		pts[i].X = lastX << 6
	}

	var lastY int32
	for i := 0; i < numPoints; i++ {
		flag := flags[i]
		if flag&0x04 != 0 { // Y Short Vector
			if currOffset >= len(data) {
				return glyphLoadResult{}, io.EOF
			}
			val := int32(data[currOffset])
			currOffset++
			if flag&0x20 != 0 {
				lastY += val
			} else {
				lastY -= val
			}
		} else if flag&0x20 == 0 {
			if currOffset+2 > len(data) {
				return glyphLoadResult{}, io.EOF
			}
			val := int16(binary.BigEndian.Uint16(data[currOffset : currOffset+2]))
			currOffset += 2
			lastY += int32(val)
		}
		pts[i].Y = lastY << 6
	}

	// Populate phantom points directly in the preallocated tail.
	phantomPoints := f.getPhantomPointsFUnits(glyphIndex, bbox, true)
	copy(pts[numPoints:numPoints+4], phantomPoints[:])

	if f.varEngine != nil {
		if err := f.applyGlyphVariation(glyphIndex, outline); err != nil {
			return glyphLoadResult{}, err
		}
	}

	runHinting := instructionLength > 0 && shouldHintGlyph(loadFlags)
	var unscaledOriginalPoints []api.Vector
	if runHinting {
		unscaledOriginalPoints = copyTTOrusPoints(outline)
	}
	if loadFlags&api.LoadNoScale == 0 {
		f.scaleOutline(outline)
	}

	if runHinting {
		instructions := data[instrLenOff+2 : flagsOffset]
		if err := f.runGlyphProgram(outline, instructions, loadFlags, unscaledOriginalPoints, false); err != nil && loadFlags&api.LoadPedantic != 0 {
			return glyphLoadResult{}, err
		}
	} else if shouldHintGlyph(loadFlags) && !useMinimalSubpixelHinting(loadFlags) && len(outline.Points) >= 4 {
		roundOutlinePhantomPoints(outline.Points)
	}

	result := glyphLoadResult{
		outline:          outline,
		realPointCount:   numPoints,
		metricPointStart: 0,
		metricPointEnd:   numPoints,
		hasBytecodeHints: instructionLength > 0,
	}
	updateGlyphMetricsFromPhantoms(&result)
	return result, nil
}

func (f *Face) parseCompositeGlyphBytes(data []byte, glyphIndex int, loadFlags int, ctx *glyphLoadContext, bbox glyphBBox) (glyphLoadResult, error) {
	currOffset := 10 // skip header (numberOfContours + bounding box)

	if ctx == nil {
		ctx = &glyphLoadContext{}
	}

	var componentTotal int
	var componentDeltas []api.Vector
	var componentHasHints bool
	if f.varEngine != nil {
		var err error
		maxRemaining := maxCompositeGlyphComponents - ctx.componentCount
		if maxRemaining < 0 {
			maxRemaining = 0
		}
		componentTotal, err = countCompositeGlyphComponentsBytes(data, currOffset, maxRemaining)
		if err != nil {
			return glyphLoadResult{}, err
		}
		variationPoints := make([]api.Vector, componentTotal+4)
		componentDeltas, err = f.glyphVariationDeltas(glyphIndex, variationPoints, nil)
		if err != nil {
			return glyphLoadResult{}, err
		}
	}

	var finalOutline *core.Outline
	var instructions []byte
	var metricPhantoms [4]api.Vector
	hasMetricPhantoms := false
	metricPointStart := -1
	metricPointEnd := -1
	componentIndex := 0

	for {
		ctx.componentCount++
		if ctx.componentCount > maxCompositeGlyphComponents {
			return glyphLoadResult{}, fmt.Errorf("composite glyph component limit exceeded at glyph %d", glyphIndex)
		}

		if currOffset+4 > len(data) {
			return glyphLoadResult{}, io.EOF
		}
		flags := binary.BigEndian.Uint16(data[currOffset : currOffset+2])
		subGlyphIndex := binary.BigEndian.Uint16(data[currOffset+2 : currOffset+4])
		currOffset += 4

		var arg1, arg2 int32
		if flags&ARG_1_AND_2_ARE_WORDS != 0 {
			if currOffset+4 > len(data) {
				return glyphLoadResult{}, io.EOF
			}
			w1 := binary.BigEndian.Uint16(data[currOffset : currOffset+2])
			w2 := binary.BigEndian.Uint16(data[currOffset+2 : currOffset+4])
			currOffset += 4
			if flags&ARGS_ARE_XY_VALUES != 0 {
				arg1 = int32(int16(w1))
				arg2 = int32(int16(w2))
			} else {
				arg1 = int32(w1)
				arg2 = int32(w2)
			}
		} else {
			if currOffset+2 > len(data) {
				return glyphLoadResult{}, io.EOF
			}
			v1 := data[currOffset]
			v2 := data[currOffset+1]
			currOffset += 2
			if flags&ARGS_ARE_XY_VALUES != 0 {
				arg1 = int32(int8(v1))
				arg2 = int32(int8(v2))
			} else {
				arg1 = int32(v1)
				arg2 = int32(v2)
			}
		}

		var xx, xy, yx, yy int32
		xx = 1 << 14 // 1.0 in 2.14
		yy = 1 << 14

		if flags&WE_HAVE_A_SCALE != 0 {
			if currOffset+2 > len(data) {
				return glyphLoadResult{}, io.EOF
			}
			scale := int32(int16(binary.BigEndian.Uint16(data[currOffset : currOffset+2])))
			currOffset += 2
			xx = scale
			yy = scale
		} else if flags&WE_HAVE_AN_X_AND_Y_SCALE != 0 {
			if currOffset+4 > len(data) {
				return glyphLoadResult{}, io.EOF
			}
			xx = int32(int16(binary.BigEndian.Uint16(data[currOffset : currOffset+2])))
			yy = int32(int16(binary.BigEndian.Uint16(data[currOffset+2 : currOffset+4])))
			currOffset += 4
		} else if flags&WE_HAVE_A_TWO_BY_TWO != 0 {
			if currOffset+8 > len(data) {
				return glyphLoadResult{}, io.EOF
			}
			xx = int32(int16(binary.BigEndian.Uint16(data[currOffset : currOffset+2])))   // xscale
			yx = int32(int16(binary.BigEndian.Uint16(data[currOffset+2 : currOffset+4]))) // scale01
			xy = int32(int16(binary.BigEndian.Uint16(data[currOffset+4 : currOffset+6]))) // scale10
			yy = int32(int16(binary.BigEndian.Uint16(data[currOffset+6 : currOffset+8]))) // yscale
			currOffset += 8
		}

		ctx.depth++
		subResult, err := f.loadGlyphInternalWithContext(int(subGlyphIndex), loadFlags, ctx)
		ctx.depth--
		if err != nil {
			return glyphLoadResult{}, err
		}
		if subResult.hasBytecodeHints {
			componentHasHints = true
		}
		subOutline := subResult.outline
		if subOutline == nil {
			subOutline = &core.Outline{}
		}
		componentMetricPhantoms, hasComponentMetricPhantoms := copyGlyphPhantoms(subOutline, subResult.realPointCount)

		// Apply transform and initial translation
		isIdentity := xx == 1<<14 && yy == 1<<14 && xy == 0 && yx == 0
		var dx, dy int32
		if flags&ARGS_ARE_XY_VALUES != 0 {
			if flags&SCALED_COMPONENT_OFFSET != 0 && !isIdentity {
				multX := compositeOffsetScale(xx, xy)
				multY := compositeOffsetScale(yx, yy)
				if loadFlags&api.LoadNoScale != 0 {
					dx = ftmath.MulFix(arg1, multX) << 6
					dy = ftmath.MulFix(arg2, multY) << 6
				} else {
					dx = ftmath.MulFix(f.scaleFUnitsX(arg1), multX)
					dy = ftmath.MulFix(f.scaleFUnitsY(arg2), multY)
				}
			} else {
				dx = f.scaleFUnitsXForLoadFlags(arg1, loadFlags)
				dy = f.scaleFUnitsYForLoadFlags(arg2, loadFlags)
			}
			if flags&ROUND_XY_TO_GRID != 0 && shouldHintGlyph(loadFlags) {
				if !useMinimalSubpixelHinting(loadFlags) {
					dx = roundToPixel26Dot6(dx)
				}
				dy = roundToPixel26Dot6(dy)
			}
		}

		subPts := subOutline.Points
		if isIdentity {
			if dx != 0 || dy != 0 {
				for i := range subPts {
					subPts[i].X += dx
					subPts[i].Y += dy
				}
			}
		} else {
			for i := range subPts {
				x := subPts[i].X
				y := subPts[i].Y
				nx := int32((int64(x)*int64(xx) + int64(y)*int64(xy)) >> 14)
				ny := int32((int64(x)*int64(yx) + int64(y)*int64(yy)) >> 14)
				subPts[i].X = nx + dx
				subPts[i].Y = ny + dy
			}
		}

		if flags&ARGS_ARE_XY_VALUES == 0 {
			if finalOutline != nil && arg1 >= 0 && arg2 >= 0 && int(arg1) < len(finalOutline.Points) && int(arg2) < len(subPts) {
				p1 := finalOutline.Points[arg1]
				p2 := subPts[arg2]
				matchDx := p1.X - p2.X
				matchDy := p1.Y - p2.Y
				for i := range subPts {
					subPts[i].X += matchDx
					subPts[i].Y += matchDy
				}
			}
		}
		if componentIndex < len(componentDeltas) {
			delta := componentDeltas[componentIndex]
			vdx := f.scale26Dot6XForLoadFlags(delta.X, loadFlags)
			vdy := f.scale26Dot6YForLoadFlags(delta.Y, loadFlags)
			if vdx != 0 || vdy != 0 {
				for i := range subPts {
					subPts[i].X += vdx
					subPts[i].Y += vdy
				}
			}
		}

		mergePointStart := 0
		if finalOutline != nil {
			mergePointStart = len(finalOutline.Points)
		}
		if flags&USE_MY_METRICS != 0 && subResult.hasMetrics {
			if hasComponentMetricPhantoms {
				metricPhantoms = componentMetricPhantoms
				hasMetricPhantoms = true
				metricPointStart = mergePointStart + subResult.metricPointStart
				metricPointEnd = mergePointStart + subResult.metricPointEnd
			}
		}

		// Strip phantom points from subOutline before merging
		realSubPoints := clampRealPointCount(subResult.realPointCount, subOutline)
		if mergePointStart+realSubPoints > maxGlyphPoints {
			return glyphLoadResult{}, fmt.Errorf("composite glyph point limit exceeded at glyph %d", glyphIndex)
		}
		subOutline.Points = subOutline.Points[:realSubPoints]
		subOutline.Tags = subOutline.Tags[:realSubPoints]

		// Merge into finalOutline
		if finalOutline == nil {
			finalOutline = subOutline
		} else {
			numPoints := len(finalOutline.Points)
			finalOutline.Points = append(finalOutline.Points, subOutline.Points...)
			finalOutline.Tags = append(finalOutline.Tags, subOutline.Tags...)
			for _, c := range subOutline.Contours {
				finalOutline.Contours = append(finalOutline.Contours, c+numPoints)
			}
			finalOutline.Flags |= subOutline.Flags
		}
		if componentIndex == 0 && flags&OVERLAP_COMPOUND != 0 {
			finalOutline.Flags |= core.OutlineOverlap
		}

		if flags&MORE_COMPONENTS == 0 {
			if flags&WE_HAVE_INSTRUCTIONS != 0 {
				if currOffset+2 > len(data) {
					return glyphLoadResult{}, io.EOF
				}
				numInstr := int(binary.BigEndian.Uint16(data[currOffset : currOffset+2]))
				currOffset += 2
				if currOffset+numInstr > len(data) {
					return glyphLoadResult{}, io.EOF
				}
				instructions = data[currOffset : currOffset+numInstr]
			}
			break
		}
		componentIndex++
	}

	if finalOutline == nil {
		finalOutline = &core.Outline{}
	}

	// Append phantom points for the composite glyph
	finalRealPointCount := realPointCount(finalOutline)
	var phantomPoints [4]api.Vector
	if hasMetricPhantoms {
		phantomPoints = metricPhantoms
	} else {
		phantomPoints = f.getPhantomPoints(glyphIndex, bbox, loadFlags)
		metricPointStart = 0
		metricPointEnd = finalRealPointCount
	}
	if len(componentDeltas) >= componentTotal+4 {
		for i := 0; i < 4; i++ {
			delta := componentDeltas[componentTotal+i]
			phantomPoints[i].X += f.scale26Dot6XForLoadFlags(delta.X, loadFlags)
			phantomPoints[i].Y += f.scale26Dot6YForLoadFlags(delta.Y, loadFlags)
		}
	}
	finalOutline.Points = append(finalOutline.Points, phantomPoints[:]...)
	finalOutline.Tags = append(finalOutline.Tags, 0, 0, 0, 0)

	if len(instructions) > 0 && shouldHintGlyph(loadFlags) {
		if err := f.runGlyphProgram(finalOutline, instructions, loadFlags, nil, true); err != nil && loadFlags&api.LoadPedantic != 0 {
			return glyphLoadResult{}, err
		}
	} else if shouldHintGlyph(loadFlags) && !useMinimalSubpixelHinting(loadFlags) && len(finalOutline.Points) >= 4 {
		roundOutlinePhantomPoints(finalOutline.Points)
	}

	result := glyphLoadResult{
		outline:          finalOutline,
		realPointCount:   finalRealPointCount,
		metricPointStart: metricPointStart,
		metricPointEnd:   metricPointEnd,
		hasBytecodeHints: componentHasHints || len(instructions) > 0,
	}
	updateGlyphMetricsFromPhantoms(&result)
	return result, nil
}

func isSafeEncodedImagePayload(payload []byte) bool {
	if len(payload) >= 8 &&
		payload[0] == 0x89 && payload[1] == 'P' && payload[2] == 'N' && payload[3] == 'G' &&
		payload[4] == '\r' && payload[5] == '\n' && payload[6] == 0x1a && payload[7] == '\n' {
		if len(payload) < 24 {
			return false
		}
		if payload[12] != 'I' || payload[13] != 'H' || payload[14] != 'D' || payload[15] != 'R' {
			return false
		}
		width := binary.BigEndian.Uint32(payload[16:20])
		height := binary.BigEndian.Uint32(payload[20:24])
		if width == 0 || height == 0 || width > maxDecodedImageDim || height > maxDecodedImageDim {
			return false
		}
		if uint64(width)*uint64(height)*4 > maxDecodedImageBytes {
			return false
		}
	}
	return true
}

func isSafeDecodedImage(img *api.Image) bool {
	if img == nil {
		return false
	}
	if img.Width < 0 || img.Height < 0 || img.Width > maxDecodedImageDim || img.Height > maxDecodedImageDim {
		return false
	}
	if len(img.Pixels) > maxDecodedImageBytes {
		return false
	}
	return true
}

func countCompositeGlyphComponentsBytes(data []byte, offset int, maxCount int) (int, error) {
	count := 0
	currOffset := offset
	for {
		if currOffset+4 > len(data) {
			return 0, io.EOF
		}
		flags := binary.BigEndian.Uint16(data[currOffset : currOffset+2])
		currOffset += 4

		if flags&ARG_1_AND_2_ARE_WORDS != 0 {
			currOffset += 4
		} else {
			currOffset += 2
		}

		switch {
		case flags&WE_HAVE_A_SCALE != 0:
			currOffset += 2
		case flags&WE_HAVE_AN_X_AND_Y_SCALE != 0:
			currOffset += 4
		case flags&WE_HAVE_A_TWO_BY_TWO != 0:
			currOffset += 8
		}

		count++
		if maxCount >= 0 && count > maxCount {
			return 0, fmt.Errorf("composite glyph component limit exceeded")
		}
		if flags&MORE_COMPONENTS == 0 {
			return count, nil
		}
	}
}

func compositeOffsetScale(a, b int32) int32 {
	a16 := float64(a << 2)
	b16 := float64(b << 2)
	return int32(math.Round(math.Hypot(a16, b16)))
}

func (f *Face) rememberLoadedMetrics(glyphIndex int, metrics glyphMetrics26Dot6) {
	if f.loadedMetrics == nil {
		f.loadedMetrics = make(map[int]glyphMetrics26Dot6)
	} else if len(f.loadedMetrics) >= maxLoadedMetricsEntries {
		if _, exists := f.loadedMetrics[glyphIndex]; !exists {
			clear(f.loadedMetrics)
		}
	}
	f.loadedMetrics[glyphIndex] = metrics
}

func stripGlyphPhantoms(outline *core.Outline, realPointCount int) *core.Outline {
	if outline == nil {
		return nil
	}
	realPointCount = clampRealPointCount(realPointCount, outline)
	outline.Points = outline.Points[:realPointCount]
	outline.Tags = outline.Tags[:realPointCount]
	return outline
}

func stripGlyphPhantomsAndApplyOrigin(outline *core.Outline, realPointCount int) *core.Outline {
	if outline == nil {
		return nil
	}
	phantoms, ok := copyGlyphPhantoms(outline, realPointCount)
	outline = stripGlyphPhantoms(outline, realPointCount)
	if !ok {
		return outline
	}
	translateOutline(outline, -phantoms[0].X, 0)
	return outline
}

func translateOutline(outline *core.Outline, dx, dy int32) {
	if outline == nil || (dx == 0 && dy == 0) {
		return
	}
	for i := range outline.Points {
		outline.Points[i].X += dx
		outline.Points[i].Y += dy
	}
}

func realPointCount(outline *core.Outline) int {
	if outline == nil || len(outline.Contours) == 0 {
		return 0
	}
	n := outline.Contours[len(outline.Contours)-1] + 1
	return clampRealPointCount(n, outline)
}

func clampRealPointCount(n int, outline *core.Outline) int {
	if outline == nil || n < 0 {
		return 0
	}
	if n > len(outline.Points) {
		return len(outline.Points)
	}
	if n > len(outline.Tags) {
		return len(outline.Tags)
	}
	return n
}

func copyGlyphPhantoms(outline *core.Outline, realPointCount int) ([4]api.Vector, bool) {
	var phantoms [4]api.Vector
	if outline == nil {
		return phantoms, false
	}
	realPointCount = clampRealPointCount(realPointCount, outline)
	if len(outline.Points)-realPointCount < 4 {
		return phantoms, false
	}
	copy(phantoms[:], outline.Points[realPointCount:realPointCount+4])
	return phantoms, true
}

func updateGlyphMetricsFromPhantoms(result *glyphLoadResult) {
	if result == nil || result.outline == nil {
		return
	}
	phantoms, ok := copyGlyphPhantoms(result.outline, result.realPointCount)
	if !ok {
		return
	}
	minX, ok := outlineMinXRange(result.outline, 0, result.realPointCount)
	if !ok {
		return
	}
	result.metrics = glyphMetrics26Dot6{
		advance: phantoms[1].X - phantoms[0].X,
		lsb:     minX - phantoms[0].X,
	}
	result.hasMetrics = true
}

func outlineMinXRange(outline *core.Outline, start, end int) (int32, bool) {
	if outline == nil || start < 0 || end <= start || start >= len(outline.Points) {
		return 0, false
	}
	if end > len(outline.Points) {
		end = len(outline.Points)
	}
	minX := outline.Points[start].X
	for i := start + 1; i < end; i++ {
		if outline.Points[i].X < minX {
			minX = outline.Points[i].X
		}
	}
	return minX, true
}
