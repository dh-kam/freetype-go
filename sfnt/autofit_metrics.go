package sfnt

import (
	"encoding/binary"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/autofit"
	ftmath "github.com/dh-kam/freetype-go/math"
)

type latinBlueZoneFU struct {
	ref       int32
	shoot     int32
	ascender  int32
	descender int32
	isTop     bool
	isNeutral bool
	isXHeight bool
	isCap     bool
	isAsc     bool
	isBase    bool
}

func (f *Face) glyphBBoxFUnits(ch rune) (glyphBBox, bool) {
	if f.cmap == nil {
		return glyphBBox{}, false
	}
	gid := int(f.cmap.Lookup(ch))
	if gid <= 0 || gid >= f.GetNumGlyphs() {
		return glyphBBox{}, false
	}
	absOffset, length, err := f.readLocaRange(gid)
	if err != nil || length < glyphHeaderSize {
		return glyphBBox{}, false
	}
	var hdr [10]byte
	if err := readExactAt(f.stream, hdr[:], absOffset); err != nil {
		return glyphBBox{}, false
	}
	return glyphBBox{
		xMin: int32(int16(binary.BigEndian.Uint16(hdr[2:4]))),
		yMin: int32(int16(binary.BigEndian.Uint16(hdr[4:6]))),
		xMax: int32(int16(binary.BigEndian.Uint16(hdr[6:8]))),
		yMax: int32(int16(binary.BigEndian.Uint16(hdr[8:10]))),
	}, true
}

func medianInt32(vals []int32) (int32, bool) {
	if len(vals) == 0 {
		return 0, false
	}
	for i := 1; i < len(vals); i++ {
		v := vals[i]
		j := i - 1
		for j >= 0 && vals[j] > v {
			vals[j+1] = vals[j]
			j--
		}
		vals[j+1] = v
	}
	return vals[len(vals)/2], true
}

type afCachedGlyphOutline struct {
	pts      []api.Vector
	tags     []byte
	contours []int
	valid    bool
}

type afExtremumKey struct {
	gid       int
	isTop     bool
	isLong    bool
	isNeutral bool
}

type afExtremumResult struct {
	yFU     int32
	isRound bool
	ascFU   int32
	descFU  int32
	ok      bool
}

func (f *Face) loadAFGlyphOutlineCachedLocked(gid int, cache map[int]afCachedGlyphOutline) afCachedGlyphOutline {
	if gid <= 0 || gid >= f.GetNumGlyphs() {
		return afCachedGlyphOutline{}
	}
	if cache != nil {
		if entry, ok := cache[gid]; ok {
			return entry
		}
	}
	var entry afCachedGlyphOutline
	res, err := f.loadGlyphInternal(gid, api.LoadNoScale|api.LoadNoHinting)
	if err == nil && res.outline != nil && res.realPointCount > 0 && len(res.outline.Contours) > 0 {
		rawPts := res.outline.Points[:res.realPointCount]
		pts := make([]api.Vector, len(rawPts))
		for i, p := range rawPts {
			pts[i] = api.Vector{X: p.X >> 6, Y: p.Y >> 6}
		}
		entry = afCachedGlyphOutline{
			pts:      pts,
			tags:     res.outline.Tags[:res.realPointCount],
			contours: res.outline.Contours,
			valid:    true,
		}
	}
	if cache != nil {
		cache[gid] = entry
	}
	return entry
}

// glyphExtremumFUnits matches FreeType 2.13.2's aflatin.c
// af_latin_metrics_init_blues extremum & flat/round classification (including
// AF_LATIN_IS_LONG_BLUE and per-zone ascender/descender tracking).
func (f *Face) glyphExtremumFUnits(ch rune, isTop, isLong, isNeutral bool) (yFU int32, isRound bool, ascFU, descFU int32, ok bool) {
	if f.cmap == nil {
		return 0, false, 0, 0, false
	}
	gid := int(f.cmap.Lookup(ch))
	if gid <= 0 || gid >= f.GetNumGlyphs() {
		return 0, false, 0, 0, false
	}
	entry := f.loadAFGlyphOutlineCachedLocked(gid, nil)
	return f.glyphExtremumFromOutline(entry, isTop, isLong, isNeutral)
}

func (f *Face) glyphExtremumFromOutline(entry afCachedGlyphOutline, isTop, isLong, isNeutral bool) (yFU int32, isRound bool, ascFU, descFU int32, ok bool) {
	if !entry.valid || len(entry.pts) <= 2 || len(entry.contours) == 0 {
		return 0, false, 0, 0, false
	}
	pts := entry.pts
	tags := entry.tags
	contours := entry.contours

	bestPoint := -1
	bestContourFirst := -1
	bestContourLast := -1
	var bestY int32

	last := -1
	for _, cEnd := range contours {
		first := last + 1
		last = cEnd
		if last <= first || last >= len(pts) {
			continue
		}
		if isTop {
			for pp := first; pp <= last; pp++ {
				if bestPoint < 0 || pts[pp].Y > bestY {
					bestPoint = pp
					bestY = pts[pp].Y
					if bestY > ascFU {
						ascFU = bestY
					}
				} else if pts[pp].Y < descFU {
					descFU = pts[pp].Y
				}
			}
		} else {
			for pp := first; pp <= last; pp++ {
				if bestPoint < 0 || pts[pp].Y < bestY {
					bestPoint = pp
					bestY = pts[pp].Y
					if bestY < descFU {
						descFU = bestY
					}
				} else if pts[pp].Y > ascFU {
					ascFU = pts[pp].Y
				}
			}
		}
		if bestPoint > bestContourLast {
			bestContourFirst = first
			bestContourLast = last
		}
	}
	if bestPoint < 0 {
		return 0, false, ascFU, descFU, false
	}

	upm := int32(f.GetUnitsPerEm())
	flatThreshold := upm / 14

	bestX := pts[bestPoint].X
	bestSegFirst := bestPoint
	bestSegLast := bestPoint
	bestOnFirst := -1
	bestOnLast := -1
	if tags[bestPoint]&1 != 0 {
		bestOnFirst = bestPoint
		bestOnLast = bestPoint
	}

	prev := bestPoint
	next := prev
	var dist int32
	for {
		if prev > bestContourFirst {
			prev--
		} else {
			prev = bestContourLast
		}
		dist = absInt32(pts[prev].Y - bestY)
		if dist > 5 && absInt32(pts[prev].X-bestX) <= 20*dist {
			break
		}
		bestSegFirst = prev
		if tags[prev]&1 != 0 {
			bestOnFirst = prev
			if bestOnLast < 0 {
				bestOnLast = prev
			}
		}
		if prev == bestPoint {
			break
		}
	}
	for {
		if next < bestContourLast {
			next++
		} else {
			next = bestContourFirst
		}
		dist = absInt32(pts[next].Y - bestY)
		if dist > 5 && absInt32(pts[next].X-bestX) <= 20*dist {
			break
		}
		bestSegLast = next
		if tags[next]&1 != 0 {
			bestOnLast = next
			if bestOnFirst < 0 {
				bestOnFirst = next
			}
		}
		if next == bestPoint {
			break
		}
	}

	// AF_LATIN_IS_LONG_BLUE (aflatin.c:639-816), e.g. Hebrew top blue zone.
	if isLong {
		lengthThreshold := upm / 25
		dist = absInt32(pts[bestSegLast].X - pts[bestSegFirst].X)
		if dist < lengthThreshold && bestSegLast-bestSegFirst+2 <= bestContourLast-bestContourFirst {
			heightThreshold := upm / 4
			prevDir := bestPoint
			for {
				if prevDir > bestContourFirst {
					prevDir--
				} else {
					prevDir = bestContourLast
				}
				if pts[prevDir].X != bestX {
					break
				}
				if prevDir == bestPoint {
					break
				}
			}
			if prevDir == bestPoint {
				return 0, false, ascFU, descFU, false
			}
			left2right := pts[prevDir].X < pts[bestPoint].X

			first := bestSegLast
			curLast := first
			hit := false
			pFirst := 0
			pLast := 0
			for {
				if !hit {
					first = curLast
					if tags[first]&1 != 0 {
						pFirst = first
						pLast = first
					} else {
						pFirst = -1
						pLast = -1
					}
					hit = true
				}
				if curLast < bestContourLast {
					curLast++
				} else {
					curLast = bestContourFirst
				}
				if absInt32(bestY-pts[first].Y) > heightThreshold {
					hit = false
					if curLast == bestSegFirst {
						break
					}
					continue
				}
				dist = absInt32(pts[curLast].Y - pts[first].Y)
				if dist > 5 && absInt32(pts[curLast].X-pts[first].X) <= 20*dist {
					hit = false
					if curLast == bestSegFirst {
						break
					}
					continue
				}
				if tags[curLast]&1 != 0 {
					pLast = curLast
					if pFirst < 0 {
						pFirst = curLast
					}
				}
				l2r := pts[first].X < pts[curLast].X
				d := absInt32(pts[curLast].X - pts[first].X)
				if l2r == left2right && d >= lengthThreshold {
					for {
						if curLast < bestContourLast {
							curLast++
						} else {
							curLast = bestContourFirst
						}
						d2 := absInt32(pts[curLast].Y - pts[first].Y)
						if d2 > 5 && absInt32(pts[curLast].X-pts[first].X) <= 20*d2 {
							if curLast > bestContourFirst {
								curLast--
							} else {
								curLast = bestContourLast
							}
							break
						}
						pLast = curLast
						if tags[curLast]&1 != 0 {
							pLast = curLast
							if pFirst < 0 {
								pFirst = curLast
							}
						}
						if curLast == bestSegFirst {
							break
						}
					}
					bestY = pts[first].Y
					bestSegFirst = first
					bestSegLast = curLast
					bestOnFirst = pFirst
					bestOnLast = pLast
					break
				}
				if curLast == bestSegFirst {
					break
				}
			}
		}
	}

	if bestOnFirst >= 0 && bestOnLast >= 0 && absInt32(pts[bestOnLast].X-pts[bestOnFirst].X) > flatThreshold {
		isRound = false
	} else {
		isRound = (tags[bestSegFirst]&1 == 0) || (tags[bestSegLast]&1 == 0)
	}
	if isRound && isNeutral {
		return 0, true, ascFU, descFU, false
	}
	return bestY, isRound, ascFU, descFU, true
}

// computeScriptStdHWFUnitsLocked implements FreeType 2.13.2's aflatin.c
// af_latin_metrics_init_widths for AF_DIMENSION_VERT using the script's
// standard character list (e.g. "oO0" for Latin, "لحـ" for Arabic, "ם" for Hebrew).
func (f *Face) computeScriptStdHWFUnitsLocked(standardChars string) (stdHW int32, maxHW int32) {
	return f.computeScriptStdHWFUnitsWithCacheLocked(standardChars, nil)
}

func (f *Face) computeScriptStdHWFUnitsWithCacheLocked(standardChars string, glyphCache map[int]afCachedGlyphOutline) (stdHW int32, maxHW int32) {
	upm := int32(f.GetUnitsPerEm())
	fallback := (50 * upm) / 2048
	if f.cmap == nil || upm <= 0 {
		return fallback, 0
	}
	gid := 0
	for _, ch := range standardChars {
		g := int(f.cmap.Lookup(ch))
		if g > 0 && g < f.GetNumGlyphs() {
			gid = g
			break
		}
	}
	if gid <= 0 {
		return fallback, 0
	}
	entry := f.loadAFGlyphOutlineCachedLocked(gid, glyphCache)
	if !entry.valid {
		return fallback, 0
	}
	return autofit.ComputeStandardHorzWidthsFU(entry.pts, entry.tags, entry.contours, upm)
}

const (
	afStyleUnassigned      uint8 = 0
	afStyleArabic          uint8 = 1
	afStyleArabicNonBase   uint8 = 2
	afStyleCyrillic        uint8 = 3
	afStyleCyrillicNonBase uint8 = 4
	afStyleGreek           uint8 = 5
	afStyleGreekNonBase    uint8 = 6
	afStyleHebrew          uint8 = 7
	afStyleHebrewNonBase   uint8 = 8
	afStyleLatin           uint8 = 9
	afStyleLatinNonBase    uint8 = 10
	afStyleFallbackCJK     uint8 = 11 // FreeType AF_STYLE_FALLBACK = AF_STYLE_HANI_DFLT (af_cjk)
	afStyleDummy           uint8 = 12 // FreeType AF_STYLE_NONE_DFLT (af_dummy: no hinting)
)

type unicodeRange struct {
	first rune
	last  rune
}

func afTag(a, b, c, d byte) uint32 {
	return uint32(a)<<24 | uint32(b)<<16 | uint32(c)<<8 | uint32(d)
}

// FreeType 2.13.2 src/autofit/afranges.c af_arab_uniranges / nonbase.
var afArabicUniRanges = []unicodeRange{
	{0x0600, 0x06FF},
	{0x0750, 0x07FF},
	{0x08A0, 0x08FF},
	{0xFB50, 0xFDFF},
	{0xFE70, 0xFEFF},
	{0x1EE00, 0x1EEFF},
}

var afArabicNonBaseUniRanges = []unicodeRange{
	{0x0600, 0x0605},
	{0x0610, 0x061A},
	{0x064B, 0x065F},
	{0x0670, 0x0670},
	{0x06D6, 0x06DC},
	{0x06DF, 0x06E4},
	{0x06E7, 0x06E8},
	{0x06EA, 0x06ED},
	{0x08D3, 0x08FF},
	{0xFBB2, 0xFBC1},
	{0xFE70, 0xFE70},
	{0xFE72, 0xFE72},
	{0xFE74, 0xFE74},
	{0xFE76, 0xFE76},
	{0xFE78, 0xFE78},
	{0xFE7A, 0xFE7A},
	{0xFE7C, 0xFE7C},
	{0xFE7E, 0xFE7E},
}

// FreeType 2.13.2 src/autofit/afranges.c af_cyrl_uniranges / nonbase.
var afCyrillicUniRanges = []unicodeRange{
	{0x0400, 0x04FF},
	{0x0500, 0x052F},
	{0x2DE0, 0x2DFF},
	{0xA640, 0xA69F},
	{0x1C80, 0x1C8F},
}

var afCyrillicNonBaseUniRanges = []unicodeRange{
	{0x0483, 0x0489},
	{0x2DE0, 0x2DFF},
	{0xA66F, 0xA67F},
	{0xA69E, 0xA69F},
}

// FreeType 2.13.2 src/autofit/afranges.c af_grek_uniranges / nonbase.
var afGreekUniRanges = []unicodeRange{
	{0x0370, 0x03FF},
	{0x1F00, 0x1FFF},
}

var afGreekNonBaseUniRanges = []unicodeRange{
	{0x037A, 0x037A},
	{0x0384, 0x0385},
	{0x1FBD, 0x1FC1},
	{0x1FCD, 0x1FCF},
	{0x1FDD, 0x1FDF},
	{0x1FED, 0x1FEF},
	{0x1FFD, 0x1FFE},
}

// FreeType 2.13.2 src/autofit/afranges.c af_hebr_uniranges / nonbase.
var afHebrewUniRanges = []unicodeRange{
	{0x0590, 0x05FF},
	{0xFB1D, 0xFB4F},
}

var afHebrewNonBaseUniRanges = []unicodeRange{
	{0x0591, 0x05BF},
	{0x05C1, 0x05C2},
	{0x05C4, 0x05C5},
	{0x05C7, 0x05C7},
	{0xFB1E, 0xFB1E},
}

// FreeType 2.13.2 src/autofit/afranges.c af_latn_uniranges / nonbase.
var afLatinUniRanges = []unicodeRange{
	{0x0020, 0x007F},
	{0x00A0, 0x00A9},
	{0x00AB, 0x00B1},
	{0x00B4, 0x00B8},
	{0x00BB, 0x00FF},
	{0x0100, 0x017F},
	{0x0180, 0x024F},
	{0x0250, 0x02AF},
	{0x02B9, 0x02DF},
	{0x02E5, 0x02FF},
	{0x0300, 0x036F},
	{0x1AB0, 0x1ABE},
	{0x1D00, 0x1D2B},
	{0x1D6B, 0x1D77},
	{0x1D79, 0x1D7F},
	{0x1D80, 0x1D9A},
	{0x1DC0, 0x1DFF},
	{0x1E00, 0x1EFF},
	{0x2000, 0x206F},
	{0x20A0, 0x20B8},
	{0x20BA, 0x20CF},
	{0x2150, 0x218F},
	{0x2C60, 0x2C7B},
	{0x2C7E, 0x2C7F},
	{0x2E00, 0x2E7F},
	{0xA720, 0xA76F},
	{0xA771, 0xA7F7},
	{0xA7FA, 0xA7FF},
	{0xAB30, 0xAB5B},
	{0xAB60, 0xAB6F},
	{0xFB00, 0xFB06},
	{0x1D400, 0x1D7FF},
}

var afLatinNonBaseUniRanges = []unicodeRange{
	{0x005E, 0x0060},
	{0x007E, 0x007E},
	{0x00A8, 0x00A9},
	{0x00AE, 0x00B0},
	{0x00B4, 0x00B4},
	{0x00B8, 0x00B8},
	{0x00BC, 0x00BE},
	{0x02B9, 0x02DF},
	{0x02E5, 0x02FF},
	{0x0300, 0x036F},
	{0x1AB0, 0x1ABE},
	{0x1DC0, 0x1DFF},
	{0x2017, 0x2017},
	{0x203E, 0x203E},
	{0xA788, 0xA788},
	{0xA7F8, 0xA7FA},
}

func (f *Face) ensureAFGlyphStylesLocked() []uint8 {
	if f.afStylesReady {
		return f.afGlyphStyles
	}
	f.afStylesReady = true
	if f.cmap == nil {
		return nil
	}
	numGlyphs := f.GetNumGlyphs()
	if numGlyphs <= 0 {
		return nil
	}
	styles := make([]uint8, numGlyphs)
	markRange := func(ranges []unicodeRange, style uint8) {
		for _, rng := range ranges {
			for r := rng.first; r <= rng.last; r++ {
				gid := int(f.cmap.Lookup(r))
				if gid > 0 && gid < numGlyphs && styles[gid] == afStyleUnassigned {
					styles[gid] = style
				}
			}
		}
	}
	overrideNonBase := func(ranges []unicodeRange, baseStyle, nonBaseStyle uint8) {
		for _, rng := range ranges {
			for r := rng.first; r <= rng.last; r++ {
				gid := int(f.cmap.Lookup(r))
				if gid > 0 && gid < numGlyphs && styles[gid] == baseStyle {
					styles[gid] = nonBaseStyle
				}
			}
		}
	}

	// Pass 1: Unicode cmap ranges in FreeType afstyles.h alphabetical script order.
	markRange(afArabicUniRanges, afStyleArabic)
	overrideNonBase(afArabicNonBaseUniRanges, afStyleArabic, afStyleArabicNonBase)
	markRange(afCyrillicUniRanges, afStyleCyrillic)
	overrideNonBase(afCyrillicNonBaseUniRanges, afStyleCyrillic, afStyleCyrillicNonBase)
	markRange(afGreekUniRanges, afStyleGreek)
	overrideNonBase(afGreekNonBaseUniRanges, afStyleGreek, afStyleGreekNonBase)
	markRange(afHebrewUniRanges, afStyleHebrew)
	overrideNonBase(afHebrewNonBaseUniRanges, afStyleHebrew, afStyleHebrewNonBase)
	markRange(afLatinUniRanges, afStyleLatin)
	overrideNonBase(afLatinNonBaseUniRanges, afStyleLatin, afStyleLatinNonBase)

	// Pass 2: OpenType GSUB default-feature coverage in FreeType afglobal.c:239-249
	// alphabetical script order, followed by DFLT for the default script (Latin).
	if f.gsub != nil {
		markGSUB := func(tags []uint32, style uint8) {
			for _, gid := range f.gsub.CollectOutputGlyphsForScripts(tags) {
				if gid > 0 && gid < numGlyphs && styles[gid] == afStyleUnassigned {
					styles[gid] = style
				}
			}
		}
		markGSUB([]uint32{afTag('a', 'r', 'a', 'b')}, afStyleArabic)
		markGSUB([]uint32{afTag('c', 'y', 'r', 'l')}, afStyleCyrillic)
		markGSUB([]uint32{afTag('g', 'r', 'e', 'k')}, afStyleGreek)
		markGSUB([]uint32{afTag('h', 'e', 'b', 'r')}, afStyleHebrew)
		markGSUB([]uint32{afTag('l', 'a', 't', 'n')}, afStyleLatin)
		markGSUB([]uint32{afTag('D', 'F', 'L', 'T'), afTag('d', 'f', 'l', 't')}, afStyleLatin)
	}

	// Pass 3: Unassigned glyphs fall back to AF_STYLE_FALLBACK (AF_STYLE_HANI_DFLT / af_cjk),
	// matching FreeType afglobal.c:266-279.
	for i := 0; i < numGlyphs; i++ {
		if styles[i] == afStyleUnassigned {
			styles[i] = afStyleFallbackCJK
		}
	}

	f.afGlyphStyles = styles
	return styles
}

func (f *Face) afStyleForGlyphLocked(glyphIndex int) uint8 {
	if f.cmap == nil {
		return afStyleLatin
	}
	styles := f.ensureAFGlyphStylesLocked()
	if glyphIndex <= 0 || glyphIndex >= len(styles) {
		return afStyleFallbackCJK
	}
	return styles[glyphIndex]
}

type afBlueSpec struct {
	chars     string
	isTop     bool
	isLong    bool
	isNeutral bool
	isCap     bool
	isAsc     bool
	isXHeight bool
	isBase    bool
}

func (f *Face) buildScriptBluesLocked(specs []afBlueSpec, fallbackOS2 bool) []latinBlueZoneFU {
	return f.buildScriptBluesWithCacheLocked(specs, fallbackOS2, make(map[int]afCachedGlyphOutline))
}

func (f *Face) buildScriptBluesWithCacheLocked(specs []afBlueSpec, fallbackOS2 bool, glyphCache map[int]afCachedGlyphOutline) []latinBlueZoneFU {
	if glyphCache == nil {
		glyphCache = make(map[int]afCachedGlyphOutline)
	}
	extremumCache := make(map[afExtremumKey]afExtremumResult)
	numGlyphs := f.GetNumGlyphs()

	var blues []latinBlueZoneFU
	for _, spec := range specs {
		var flats, rounds []int32
		var ascender, descender int32
		for _, ch := range spec.chars {
			if f.cmap == nil {
				continue
			}
			gid := int(f.cmap.Lookup(ch))
			if gid <= 0 || gid >= numGlyphs {
				continue
			}
			key := afExtremumKey{
				gid:       gid,
				isTop:     spec.isTop,
				isLong:    spec.isLong,
				isNeutral: spec.isNeutral,
			}
			ext, cached := extremumCache[key]
			if !cached {
				entry := f.loadAFGlyphOutlineCachedLocked(gid, glyphCache)
				ext.yFU, ext.isRound, ext.ascFU, ext.descFU, ext.ok = f.glyphExtremumFromOutline(entry, spec.isTop, spec.isLong, spec.isNeutral)
				extremumCache[key] = ext
			}
			if ext.ok {
				if ext.ascFU > ascender {
					ascender = ext.ascFU
				}
				if ext.descFU < descender {
					descender = ext.descFU
				}
				if ext.isRound {
					rounds = append(rounds, ext.yFU)
				} else {
					flats = append(flats, ext.yFU)
				}
			}
		}
		if len(flats) == 0 && len(rounds) == 0 {
			if fallbackOS2 && spec.isXHeight && f.hasBaseOS2 && f.os2.SxHeight > 0 {
				flats = append(flats, int32(f.os2.SxHeight))
			} else if fallbackOS2 && spec.isCap && f.hasBaseOS2 && f.os2.SCapHeight > 0 {
				flats = append(flats, int32(f.os2.SCapHeight))
			} else {
				continue
			}
		}
		var ref, shoot int32
		if len(flats) == 0 {
			ref, _ = medianInt32(rounds)
			shoot = ref
		} else if len(rounds) == 0 {
			ref, _ = medianInt32(flats)
			shoot = ref
		} else {
			ref, _ = medianInt32(flats)
			shoot, _ = medianInt32(rounds)
		}
		if shoot != ref {
			overRef := shoot > ref
			if spec.isTop != overRef {
				ref = (shoot + ref) / 2
				shoot = ref
			}
		}
		blues = append(blues, latinBlueZoneFU{
			ref:       ref,
			shoot:     shoot,
			ascender:  ascender,
			descender: descender,
			isTop:     spec.isTop,
			isNeutral: spec.isNeutral,
			isXHeight: spec.isXHeight,
			isCap:     spec.isCap,
			isAsc:     spec.isAsc,
			isBase:    spec.isBase,
		})
	}

	// Ensure blue zones do not overlap (aflatin.c:978-1031).
	if len(blues) > 1 {
		sorted := make([]*latinBlueZoneFU, len(blues))
		for i := range blues {
			sorted[i] = &blues[i]
		}
		for i := 1; i < len(sorted); i++ {
			for j := i; j > 0; j-- {
				var a, b int32
				if sorted[j-1].isTop {
					a = sorted[j-1].ref
				} else {
					a = sorted[j-1].shoot
				}
				if sorted[j].isTop {
					b = sorted[j].ref
				} else {
					b = sorted[j].shoot
				}
				if b >= a {
					break
				}
				sorted[j], sorted[j-1] = sorted[j-1], sorted[j]
			}
		}
		for i := 0; i < len(sorted)-1; i++ {
			var a, b *int32
			if sorted[i].isTop {
				a = &sorted[i].shoot
			} else {
				a = &sorted[i].ref
			}
			if sorted[i+1].isTop {
				b = &sorted[i+1].shoot
			} else {
				b = &sorted[i+1].ref
			}
			if *a > *b {
				*a = *b
			}
		}
	}

	return blues
}

func (f *Face) ensureArabicBluesLocked() []latinBlueZoneFU {
	if f.arabicBluesDone {
		return f.arabicBlues
	}
	f.arabicBluesDone = true
	glyphCache := make(map[int]afCachedGlyphOutline)
	f.arabicBlues = f.buildScriptBluesWithCacheLocked([]afBlueSpec{
		{chars: "اإلكطظ", isTop: true},
		{chars: "تثطظك", isTop: false, isBase: true},
		{chars: "ـ", isTop: false, isNeutral: true},
	}, false, glyphCache)
	f.arabicStdHWFU, f.arabicMaxHWFU = f.computeScriptStdHWFUnitsWithCacheLocked("لحـ", glyphCache)
	return f.arabicBlues
}

func (f *Face) ensureCyrillicBluesLocked() []latinBlueZoneFU {
	if f.cyrillicBluesDone {
		return f.cyrillicBlues
	}
	f.cyrillicBluesDone = true
	glyphCache := make(map[int]afCachedGlyphOutline)
	f.cyrillicBlues = f.buildScriptBluesWithCacheLocked([]afBlueSpec{
		{chars: "БВЕПЗОСЭ", isTop: true, isCap: true},
		{chars: "БВЕШЗОСЭ", isTop: false, isBase: true},
		{chars: "хпншезос", isTop: true, isXHeight: true},
		{chars: "хпншезос", isTop: false, isBase: true},
		{chars: "руф", isTop: false},
	}, false, glyphCache)
	f.cyrillicStdHWFU, f.cyrillicMaxHWFU = f.computeScriptStdHWFUnitsWithCacheLocked("оО", glyphCache)
	return f.cyrillicBlues
}

func (f *Face) ensureGreekBluesLocked() []latinBlueZoneFU {
	if f.greekBluesDone {
		return f.greekBlues
	}
	f.greekBluesDone = true
	glyphCache := make(map[int]afCachedGlyphOutline)
	f.greekBlues = f.buildScriptBluesWithCacheLocked([]afBlueSpec{
		{chars: "ΓΒΕΖΘΟΩ", isTop: true, isCap: true},
		{chars: "ΒΔΖΞΘΟ", isTop: false, isBase: true},
		{chars: "βθδζλξ", isTop: true},
		{chars: "αειοπστω", isTop: true, isXHeight: true},
		{chars: "αειοπστω", isTop: false, isBase: true},
		{chars: "βγημρφχψ", isTop: false},
	}, false, glyphCache)
	f.greekStdHWFU, f.greekMaxHWFU = f.computeScriptStdHWFUnitsWithCacheLocked("οΟ", glyphCache)
	return f.greekBlues
}

func (f *Face) ensureHebrewBluesLocked() []latinBlueZoneFU {
	if f.hebrewBluesDone {
		return f.hebrewBlues
	}
	f.hebrewBluesDone = true
	glyphCache := make(map[int]afCachedGlyphOutline)
	f.hebrewBlues = f.buildScriptBluesWithCacheLocked([]afBlueSpec{
		{chars: "בדהחךכםס", isTop: true, isLong: true},
		{chars: "בטכםסצ", isTop: false, isBase: true},
		{chars: "קךןףץ", isTop: false},
	}, false, glyphCache)
	f.hebrewStdHWFU, f.hebrewMaxHWFU = f.computeScriptStdHWFUnitsWithCacheLocked("ם", glyphCache)
	return f.hebrewBlues
}

func (f *Face) ensureLatinBluesLocked() []latinBlueZoneFU {
	if f.latinBluesReady {
		return f.latinBlues
	}
	f.latinBluesReady = true

	// FreeType 2.13.2 afblue.dat AF_BLUE_STRINGSET_LATN defines 6 vertical
	// alignment zones in this exact order:
	//   0: CAPITAL_TOP    ("THEZOCQS")
	//   1: CAPITAL_BOTTOM ("HEZLOCUS")
	//   2: SMALL_F_TOP    ("fijkdbh")
	//   3: SMALL_TOP      ("uvxzoesc") [x-height adjustment zone]
	//   4: SMALL_BOTTOM   ("nrxzoesc")
	//   5: SMALL_MINOR    ("pqgjy")    [descender zone]
	glyphCache := make(map[int]afCachedGlyphOutline)
	f.latinBlues = f.buildScriptBluesWithCacheLocked([]afBlueSpec{
		{chars: "THEZOCQS", isTop: true, isCap: true},
		{chars: "HEZLOCUS", isTop: false, isBase: true},
		{chars: "fijkdbh", isTop: true, isAsc: true},
		{chars: "uvxzoesc", isTop: true, isXHeight: true},
		{chars: "nrxzoesc", isTop: false, isBase: true},
		{chars: "pqgjy", isTop: false},
	}, false, glyphCache)
	f.latinStdHWFU, f.latinMaxHWFU = f.computeScriptStdHWFUnitsWithCacheLocked("oO0", glyphCache)
	f.latinHasMaxHW = true
	return f.latinBlues
}

func mulDivRound(a, b, c int32) int32 {
	if c == 0 {
		return 0
	}
	num := int64(a) * int64(b)
	den := int64(c)
	if den < 0 {
		num = -num
		den = -den
	}
	if num >= 0 {
		return int32((num + den/2) / den)
	}
	return -int32((-num + den/2) / den)
}

func (f *Face) lightFontMetricsLocked(glyphIndex int) (*autofit.LightFontMetrics, int32) {
	if glyphIndex <= 0 || f.yScale266 == 0 {
		return nil, f.yScale266
	}
	style := f.afStyleForGlyphLocked(glyphIndex)
	switch style {
	case afStyleFallbackCJK:
		return nil, f.yScale266
	case afStyleDummy:
		return &autofit.LightFontMetrics{DisableHinting: true}, f.yScale266
	}
	var bluesFU []latinBlueZoneFU
	var stdHWFU, maxHWFU int32
	hasMaxHW := false
	skipBlues := false
	switch style {
	case afStyleLatinNonBase:
		bluesFU = f.ensureLatinBluesLocked()
		stdHWFU, maxHWFU, hasMaxHW = f.latinStdHWFU, f.latinMaxHWFU, f.latinHasMaxHW
		skipBlues = true
	case afStyleArabic:
		bluesFU = f.ensureArabicBluesLocked()
		stdHWFU, maxHWFU, hasMaxHW = f.arabicStdHWFU, f.arabicMaxHWFU, true
	case afStyleArabicNonBase:
		bluesFU = f.ensureArabicBluesLocked()
		stdHWFU, maxHWFU, hasMaxHW = f.arabicStdHWFU, f.arabicMaxHWFU, true
		skipBlues = true
	case afStyleCyrillic:
		bluesFU = f.ensureCyrillicBluesLocked()
		stdHWFU, maxHWFU, hasMaxHW = f.cyrillicStdHWFU, f.cyrillicMaxHWFU, true
	case afStyleCyrillicNonBase:
		bluesFU = f.ensureCyrillicBluesLocked()
		stdHWFU, maxHWFU, hasMaxHW = f.cyrillicStdHWFU, f.cyrillicMaxHWFU, true
		skipBlues = true
	case afStyleGreek:
		bluesFU = f.ensureGreekBluesLocked()
		stdHWFU, maxHWFU, hasMaxHW = f.greekStdHWFU, f.greekMaxHWFU, true
	case afStyleGreekNonBase:
		bluesFU = f.ensureGreekBluesLocked()
		stdHWFU, maxHWFU, hasMaxHW = f.greekStdHWFU, f.greekMaxHWFU, true
		skipBlues = true
	case afStyleHebrew:
		bluesFU = f.ensureHebrewBluesLocked()
		stdHWFU, maxHWFU, hasMaxHW = f.hebrewStdHWFU, f.hebrewMaxHWFU, true
	case afStyleHebrewNonBase:
		bluesFU = f.ensureHebrewBluesLocked()
		stdHWFU, maxHWFU, hasMaxHW = f.hebrewStdHWFU, f.hebrewMaxHWFU, true
		skipBlues = true
	default:
		bluesFU = f.ensureLatinBluesLocked()
		stdHWFU, maxHWFU, hasMaxHW = f.latinStdHWFU, f.latinMaxHWFU, f.latinHasMaxHW
	}
	if len(bluesFU) == 0 {
		if f.cmap == nil || f.GetNumGlyphs() <= 4 {
			return nil, f.yScale266
		}
		// Match FreeType aflatin.c:1038-1057: when a Latin-class script has no
		// blue zones in the font (e.g. a subsetted WOFF2 whose GSUB retains a
		// `cyrl` or `arab` script record without those glyphs), hinting is
		// disabled (AF_STYLE_NONE_DFLT / af_dummy).
		return &autofit.LightFontMetrics{DisableHinting: true}, f.yScale266
	}

	// Match FreeType aflatin.c af_latin_metrics_scale_dim:
	// Adjust y_scale so the x-height overshoot (shoot) rounds with the +40 bias
	// to an integer pixel, abandoning excessive scaling (> 2px over max_height).
	adjYScale := f.yScale266
	var scaleNum, scaleDen int32
	upm := int32(f.GetUnitsPerEm())
	for _, b := range bluesFU {
		if !b.isXHeight || b.shoot <= 0 {
			continue
		}
		scaledX := ftmath.MulFix(b.shoot, f.yScale266)
		fittedX := (scaledX + 40) &^ 63
		if scaledX > 0 && fittedX > 0 {
			if fittedX != scaledX {
				newScale := mulDivRound(f.yScale266, fittedX, scaledX)
				maxHeight := upm
				for _, bz := range bluesFU {
					if bz.ascender > maxHeight {
						maxHeight = bz.ascender
					}
					if -bz.descender > maxHeight {
						maxHeight = -bz.descender
					}
				}
				dist := absInt32(ftmath.MulFix(maxHeight, newScale-f.yScale266))
				if dist&^127 == 0 {
					adjYScale = newScale
					scaleNum = fittedX
					scaleDen = scaledX
				}
			} else {
				scaleNum = fittedX
				scaleDen = scaledX
			}
		}
		break
	}

	zones := make([]autofit.LightBlueZone, 0, len(bluesFU))
	if !skipBlues {
		for _, b := range bluesFU {
			// Match FreeType af_latin_metrics_scale_dim (aflatin.c:1370-1427):
			// a blue zone is active iff |MulFix(ref - shoot, scale)| <= 48.
			dist := ftmath.MulFix(b.ref-b.shoot, adjYScale)
			if dist > 48 || dist < -48 {
				continue
			}
			delta2 := absInt32(dist)
			if delta2 < 32 {
				delta2 = 0
			} else if delta2 < 48 {
				delta2 = 32
			} else {
				delta2 = 64
			}
			if dist < 0 {
				delta2 = -delta2
			}

			ref26 := ftmath.MulFix(b.ref, adjYScale)
			shoot26 := ftmath.MulFix(b.shoot, adjYScale)
			fitted := roundToPixel26Dot6(ref26)
			zones = append(zones, autofit.LightBlueZone{
				Ref:            ref26,
				Shoot:          shoot26,
				Fitted:         fitted,
				ShootFitted:    fitted - delta2,
				RefFU:          b.ref,
				ShootFU:        b.shoot,
				HasShootFitted: true,
				IsTop:          b.isTop,
				IsNeutral:      b.isNeutral,
				IsXHeight:      b.isXHeight,
			})
		}
	}

	var stdHW26 int32
	if stdHWFU > 0 {
		stdHW26 = ftmath.MulFix(stdHWFU, adjYScale)
	}

	return &autofit.LightFontMetrics{
		BlueZones:     zones,
		StdHW26:       stdHW26,
		StdHWFU:       stdHWFU,
		MaxHWFU:       maxHWFU,
		HasMaxHWFU:    hasMaxHW,
		UnitsPerEm:    upm,
		XScaleFix:     f.xScale266,
		YScaleNum:     scaleNum,
		YScaleDen:     scaleDen,
		YScaleFix:     adjYScale,
		UseLatinStyle: true,
	}, adjYScale
}
