package autofit

import (
	"math"
	"sort"

	"github.com/dh-kam/freetype-go/api"
)

const (
	cf2MaxHints         = 96   // OpenType CFF / FreeType CF2_MAX_HINTS
	cf2MaxHintMaskSpans = 1024 // defensive cap on hintmask span rebuilds
	cf2MaxBlueZones     = 64   // defensive cap on blue alignment zones
)

// HintCFFOutline applies Adobe CFF / Type 2 vertical-only hinting to outline
// in-place using font-level BlueValues/OtherBlues alignment zones and
// glyph-level hstem/hstemhm/hintmask hints in 26.6 fixed-point pixels.
// Horizontal (X-axis) coordinates are left completely untouched.
func HintCFFOutline(outline api.Outline, hints *api.CFFHintData) error {
	if outline == nil || hints == nil || len(hints.HStems) == 0 {
		return nil
	}
	points := outline.GetPoints()
	if len(points) == 0 {
		return nil
	}

	zones := prepareCFFBlueZones(hints)

	hStems := hints.HStems
	if len(hStems) > cf2MaxHints {
		hStems = hStems[:cf2MaxHints]
	}

	// If no hintmasks are present, all declared horizontal stems apply to the
	// entire glyph outline.
	if len(hints.HintMasks) == 0 {
		snapped := buildCFFHintMap(hStems, nil, zones, hints)
		if len(snapped) == 0 {
			return nil
		}
		applyLightYInterpolationRange(points, 0, len(points), snapped)
		return nil
	}

	// Apply per-span hintmaps for glyphs using Type 2 hint substitution.
	spans := hints.HintMasks
	firstStart := spans[0].PointStart
	if firstStart > len(points) {
		firstStart = len(points)
	}
	if firstStart > 0 {
		snapped := buildCFFHintMap(hStems, nil, zones, hints)
		if len(snapped) > 0 {
			applyLightYInterpolationRange(points, 0, firstStart, snapped)
		}
	}

	builtMaps := 0
	for i, span := range spans {
		start := span.PointStart
		if start < 0 {
			start = 0
		}
		if start >= len(points) {
			break
		}
		end := len(points)
		if builtMaps+1 < cf2MaxHintMaskSpans && i+1 < len(spans) && spans[i+1].PointStart < end {
			end = spans[i+1].PointStart
		}
		if end <= start {
			continue
		}
		snapped := buildCFFHintMap(hStems, span.Mask, zones, hints)
		builtMaps++
		if len(snapped) > 0 {
			applyLightYInterpolationRange(points, start, end, snapped)
		}
		if builtMaps >= cf2MaxHintMaskSpans {
			break
		}
	}
	return nil
}

type preparedBlueZone struct {
	flatCS      int32
	overshootCS int32
	flatDS      int32
	overshootDS int32
	minCapture  int32
	maxCapture  int32
	isBottom    bool
}

func prepareCFFBlueZones(hints *api.CFFHintData) []preparedBlueZone {
	if len(hints.BlueZones) == 0 {
		return nil
	}
	fuzz := hints.BlueFuzz26
	if fuzz < 0 {
		fuzz = 0
	}
	rawZones := hints.BlueZones
	if len(rawZones) > cf2MaxBlueZones {
		rawZones = rawZones[:cf2MaxBlueZones]
	}
	zones := make([]preparedBlueZone, 0, len(rawZones))
	for _, z := range rawZones {
		flatDS := round26Dot6(z.Flat26)
		overshootDS := flatDS
		if !hints.SuppressOvershoot {
			diff := z.Overshoot26 - z.Flat26
			rounded := round26Dot6(diff)
			if rounded == 0 && hints.BlueShift26 > 0 && abs(diff) >= hints.BlueShift26 {
				if diff > 0 {
					rounded = 64
				} else {
					rounded = -64
				}
			}
			overshootDS = flatDS + rounded
		}
		lo, hi := z.Flat26, z.Overshoot26
		if lo > hi {
			lo, hi = hi, lo
		}
		zones = append(zones, preparedBlueZone{
			flatCS:      z.Flat26,
			overshootCS: z.Overshoot26,
			flatDS:      flatDS,
			overshootDS: overshootDS,
			minCapture:  lo - fuzz,
			maxCapture:  hi + fuzz,
			isBottom:    z.IsBottom,
		})
	}
	return zones
}

func captureBlueZone(yCS int32, isBottom bool, zones []preparedBlueZone, suppressOvershoot bool) (int32, bool) {
	for _, z := range zones {
		if z.isBottom != isBottom {
			continue
		}
		if yCS >= z.minCapture && yCS <= z.maxCapture {
			if suppressOvershoot {
				return z.flatDS, true
			}
			if abs(yCS-z.flatCS) <= abs(yCS-z.overshootCS) {
				return z.flatDS, true
			}
			return z.overshootDS, true
		}
	}
	return 0, false
}

func hintBitActive(mask []byte, idx int) bool {
	if len(mask) == 0 {
		return true
	}
	byteIdx := idx >> 3
	if byteIdx >= len(mask) {
		return false
	}
	bit := byte(0x80 >> uint(idx&7))
	return mask[byteIdx]&bit != 0
}

type cffEdgePair struct {
	hasBottom bool
	hasTop    bool
	bottomCS  int32
	topCS     int32
	bottomDS  int32
	topDS     int32
}

func buildCFFHintMap(stems []api.CFFHStem, mask []byte, zones []preparedBlueZone, hints *api.CFFHintData) []snappedYEdge {
	if len(stems) > cf2MaxHints {
		stems = stems[:cf2MaxHints]
	}
	pairs := make([]cffEdgePair, 0, len(stems))
	for i, st := range stems {
		if !hintBitActive(mask, i) {
			continue
		}
		switch st.GhostKind {
		case -21:
			// Type 2 bottom ghost stem: effective bottom edge sits at Top26 (Y + (-21)).
			yCS := st.Top26
			yDS, locked := captureBlueZone(yCS, true, zones, hints.SuppressOvershoot)
			if !locked {
				yDS = round26Dot6(yCS)
			}
			pairs = append(pairs, cffEdgePair{
				hasBottom: true,
				bottomCS:  yCS,
				bottomDS:  yDS,
			})
		case -20:
			// Type 2 top ghost stem: effective top edge sits at Bottom26 (Y).
			yCS := st.Bottom26
			yDS, locked := captureBlueZone(yCS, false, zones, hints.SuppressOvershoot)
			if !locked {
				yDS = round26Dot6(yCS)
			}
			pairs = append(pairs, cffEdgePair{
				hasTop: true,
				topCS:  yCS,
				topDS:  yDS,
			})
		default:
			bCS := st.Bottom26
			tCS := st.Top26
			if tCS < bCS {
				bCS, tCS = tCS, bCS
			}
			width := tCS - bCS

			bDS, bLocked := captureBlueZone(bCS, true, zones, hints.SuppressOvershoot)
			tDS, tLocked := captureBlueZone(tCS, false, zones, hints.SuppressOvershoot)

			switch {
			case bLocked && tLocked:
				// Both edges locked to blue zones; keep both locked targets.
			case bLocked:
				tDS = bDS + width
			case tLocked:
				bDS = tDS - width
			default:
				// Adobe CFF minimal-movement stem alignment: snap the edge
				// closer to an integer pixel (tie-break to bottom edge) and
				// preserve the exact unrounded stem width.
				bRound := round26Dot6(bCS)
				tRound := round26Dot6(tCS)
				if abs(bRound-bCS) <= abs(tRound-tCS) {
					bDS = bRound
					tDS = bDS + width
				} else {
					tDS = tRound
					bDS = tDS - width
				}
			}

			pairs = append(pairs, cffEdgePair{
				hasBottom: true,
				hasTop:    true,
				bottomCS:  bCS,
				topCS:     tCS,
				bottomDS:  bDS,
				topDS:     tDS,
			})
		}
	}

	if len(pairs) == 0 {
		return nil
	}

	// Sort stems by their lower character-space coordinate and drop overlapping
	// stems in order (mirroring cf2_hintmap_insertHint non-overlap invariant).
	sort.SliceStable(pairs, func(i, j int) bool {
		yi := pairs[i].bottomCS
		if !pairs[i].hasBottom {
			yi = pairs[i].topCS
		}
		yj := pairs[j].bottomCS
		if !pairs[j].hasBottom {
			yj = pairs[j].topCS
		}
		return yi < yj
	})

	snapped := make([]snappedYEdge, 0, len(pairs)*2)
	for _, p := range pairs {
		minCS := p.bottomCS
		if !p.hasBottom {
			minCS = p.topCS
		}
		if len(snapped) > 0 && minCS <= snapped[len(snapped)-1].origY {
			// Skip overlapping stem rather than folding the hintmap.
			continue
		}
		if p.hasBottom {
			bDS := p.bottomDS
			if len(snapped) > 0 && bDS < snapped[len(snapped)-1].snappedY {
				bDS = snapped[len(snapped)-1].snappedY
			}
			snapped = append(snapped, snappedYEdge{
				origY:    p.bottomCS,
				snappedY: bDS,
			})
		}
		if p.hasTop && (!p.hasBottom || p.topCS > p.bottomCS) {
			tDS := p.topDS
			if len(snapped) > 0 && tDS < snapped[len(snapped)-1].snappedY {
				tDS = snapped[len(snapped)-1].snappedY
			}
			snapped = append(snapped, snappedYEdge{
				origY:    p.topCS,
				snappedY: tDS,
			})
		}
	}
	return snapped
}

func applyLightYInterpolationRange(points []api.Vector, start, end int, snapped []snappedYEdge) {
	if len(snapped) == 0 || start >= end {
		return
	}
	if start < 0 {
		start = 0
	}
	if end > len(points) {
		end = len(points)
	}
	applyLightYInterpolation(points[start:end], snapped)
}

// CFFHStemFU represents a decoded Type 2 horizontal stem hint in font units.
type CFFHStemFU struct {
	Y  float64
	DY float64
}

// CFFHintParams holds font-unit and 16.16 scale parameters for Adobe CFF (cf2)
// vertical hinting matching C FreeType's psblues.c / pshints.c / psft.c.
type CFFHintParams struct {
	UnitsPerEm    int32
	XPPEM         int32
	YPPEM         int32
	XScale266     int32 // FT_DivFix(xPPEM<<6, upm)
	YScale266     int32 // FT_DivFix(yPPEM<<6, upm)
	BlueValues    []float64
	OtherBlues    []float64
	BlueScale     float64
	BlueShift     float64
	BlueFuzz      float64
	LanguageGroup int
	HasEmBox      bool
	EmBoxBottomFU int32
	EmBoxTopFU    int32
	HStems        []CFFHStemFU
	HintMasks     []api.CFFHintMaskSpan
	ApplyHints    bool
}

const (
	cf2FixedOne     int32 = 1 << 16
	cf2FixedHalf    int32 = 1 << 15
	cf2BoostMax     int32 = 0x7FFF // just under 0.5px per FreeType psblues.c
	cf2EmBoxFracMax int32 = 0x7333 // 0.45px inner-edge snap threshold for CJK em-box stems
)

func cf2DivFix(a, b int32) int32 {
	if b == 0 {
		return 0
	}
	sign := int64(1)
	ua := int64(a)
	if ua < 0 {
		ua = -ua
		sign = -sign
	}
	ub := int64(b)
	if ub < 0 {
		ub = -ub
		sign = -sign
	}
	q := ((ua << 16) + (ub >> 1)) / ub
	if sign < 0 {
		return int32(-q)
	}
	return int32(q)
}

func cf2MulFix(a, b int32) int32 {
	if a == 0 || b == 0 {
		return 0
	}
	sign := int64(1)
	ua := int64(a)
	if ua < 0 {
		ua = -ua
		sign = -sign
	}
	ub := int64(b)
	if ub < 0 {
		ub = -ub
		sign = -sign
	}
	q := (ua*ub + 0x8000) >> 16
	if sign < 0 {
		return int32(-q)
	}
	return int32(q)
}

func cf2FixedRound(x int32) int32 {
	return (x + cf2FixedHalf) &^ 0xFFFF
}

func cf2FixedFloor(x int32) int32 {
	return x &^ 0xFFFF
}

func cf2FixedTo26Dot6(x int32) int32 {
	return x >> 10
}

func cf2ScalePoint16(pt26Dot6FU, scale16 int32) int32 {
	// Input point is in 26.6 font units (FUnits * 64).
	// Convert to 16.16 font units (pt26Dot6FU << 10) and multiply by 16.16 scale.
	return cf2MulFix(pt26Dot6FU<<10, scale16)
}

func cf2IsFinite64(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func cf2FloatToFixed16(fu float64) int32 {
	if !cf2IsFinite64(fu) {
		return 0
	}
	v := math.Round(fu * 65536.0)
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	if v < math.MinInt32 {
		return math.MinInt32
	}
	return int32(v)
}

func cf2ScaleFU16(fu float64, scale16 int32) int32 {
	fu16 := cf2FloatToFixed16(fu)
	return cf2MulFix(fu16, scale16)
}

type cf2BlueZone16 struct {
	flatCS      int32
	overshootCS int32
	flatDS      int32
	overshootDS int32
	minCapture  int32
	maxCapture  int32
	isBottom    bool
}

type cf2Blues16 struct {
	zones             []cf2BlueZone16
	suppressOvershoot bool
	doEmBoxHints      bool
	emBoxBottomFU16   int32
	emBoxBottomCS     int32
	emBoxBottomDS     int32
	emBoxTopFU16      int32
	emBoxTopCS        int32
	emBoxTopDS        int32
	blueFuzzCS        int32
	yScale266         int32
}

type cf2Stem16 struct {
	bottomCS16 int32 // unscaled character space (16.16 font units)
	topCS16    int32 // unscaled character space (16.16 font units)
	bottomDS0  int32 // unhinted device space (16.16 pixels)
	topDS0     int32 // unhinted device space (16.16 pixels)
	widthFU    float64
	ghostKind  int8
}

type cf2EdgePair16 struct {
	hasBottom bool
	hasTop    bool
	locked    bool
	bottomCS  int32 // unscaled character space (16.16 font units)
	topCS     int32 // unscaled character space (16.16 font units)
	bottomDS  int32 // hinted device space (16.16 pixels)
	topDS     int32 // hinted device space (16.16 pixels)
}

type cf2HintEdge16 struct {
	cs    int32 // unscaled character space (16.16 font units)
	ds    int32 // hinted device space (16.16 pixels)
	scale int32 // FT_DivFix(ds_next - ds, cs_next - cs)
	isTop bool
}

// ScaleAndHintCFFOutline scales an unscaled CFF outline (in 26.6 font units) to
// 26.6 device pixels using Adobe CFF (cf2) 16.16 fixed-point arithmetic and
// applies vertical-only Adobe CFF hinting (BlueValues/OtherBlues with small-size
// boost, CJK LanguageGroup=1 em-box hints, hstem/ghost stems, and hintmask spans).
func ScaleAndHintCFFOutline(outline api.Outline, params *CFFHintParams) error {
	if outline == nil || params == nil || params.UnitsPerEm <= 0 || params.XPPEM <= 0 || params.YPPEM <= 0 {
		return nil
	}
	points := outline.GetPoints()
	if len(points) == 0 {
		return nil
	}

	xScale16 := cf2DivFix(params.XPPEM, params.UnitsPerEm)
	yScale16 := cf2DivFix(params.YPPEM, params.UnitsPerEm)

	// Convert X to 26.6 via 16.16 device space and keep Y in 16.16 character
	// space (font units << 16) for exact FreeType cf2_hintmap_map precision.
	yCS := make([]int32, len(points))
	for i := range points {
		xDS := cf2ScalePoint16(points[i].X, xScale16)
		points[i].X = cf2FixedTo26Dot6(xDS)
		yCS[i] = points[i].Y << 10
	}

	if !params.ApplyHints {
		for i := range points {
			points[i].Y = cf2FixedTo26Dot6(cf2MulFix(yCS[i], yScale16))
		}
		return nil
	}

	blues := prepareCF2Blues16(params, yScale16)
	if len(params.HStems) == 0 {
		if blues.doEmBoxHints {
			hmap := buildCF2HintMap16(nil, nil, &blues, yScale16)
			applyCF2HintMapRange(points, yCS, 0, len(points), hmap, yScale16)
			return nil
		}
		for i := range points {
			points[i].Y = cf2FixedTo26Dot6(cf2MulFix(yCS[i], yScale16))
		}
		return nil
	}

	rawHStems := params.HStems
	if len(rawHStems) > cf2MaxHints {
		rawHStems = rawHStems[:cf2MaxHints]
	}
	stems := make([]cf2Stem16, 0, len(rawHStems))
	for _, hs := range rawHStems {
		if !cf2IsFinite64(hs.Y) || !cf2IsFinite64(hs.DY) {
			continue
		}
		var ghostKind int8
		if hs.DY == -20 {
			ghostKind = -20
		} else if hs.DY == -21 {
			ghostKind = -21
		}
		bCS16 := cf2FloatToFixed16(hs.Y)
		tCS16 := cf2FloatToFixed16(hs.Y + hs.DY)
		stems = append(stems, cf2Stem16{
			bottomCS16: bCS16,
			topCS16:    tCS16,
			bottomDS0:  cf2MulFix(bCS16, yScale16),
			topDS0:     cf2MulFix(tCS16, yScale16),
			widthFU:    math.Abs(hs.DY),
			ghostKind:  ghostKind,
		})
	}

	if len(params.HintMasks) == 0 {
		hmap := buildCF2HintMap16(stems, nil, &blues, yScale16)
		applyCF2HintMapRange(points, yCS, 0, len(points), hmap, yScale16)
		return nil
	}

	spans := params.HintMasks
	firstStart := spans[0].PointStart
	if firstStart > len(points) {
		firstStart = len(points)
	}
	if firstStart > 0 {
		hmap := buildCF2HintMap16(stems, nil, &blues, yScale16)
		applyCF2HintMapRange(points, yCS, 0, firstStart, hmap, yScale16)
	}

	builtMaps := 0
	for i, span := range spans {
		start := span.PointStart
		if start < 0 {
			start = 0
		}
		if start >= len(points) {
			break
		}
		end := len(points)
		if builtMaps+1 < cf2MaxHintMaskSpans && i+1 < len(spans) && spans[i+1].PointStart < end {
			end = spans[i+1].PointStart
		}
		if end <= start {
			continue
		}
		hmap := buildCF2HintMap16(stems, span.Mask, &blues, yScale16)
		applyCF2HintMapRange(points, yCS, start, end, hmap, yScale16)
		builtMaps++
		if builtMaps >= cf2MaxHintMaskSpans {
			break
		}
	}
	return nil
}

func prepareCF2Blues16(params *CFFHintParams, yScale16 int32) cf2Blues16 {
	blueScale := params.BlueScale
	if !cf2IsFinite64(blueScale) || blueScale <= 0 {
		blueScale = 0.039625
	}
	blueShiftFU := params.BlueShift
	if !cf2IsFinite64(blueShiftFU) || blueShiftFU < 0 {
		blueShiftFU = 0
	}
	blueFuzzFU := params.BlueFuzz
	if !cf2IsFinite64(blueFuzzFU) || blueFuzzFU < 0 {
		blueFuzzFU = 0
	}

	scaleFloat := float64(params.YPPEM) / float64(params.UnitsPerEm)
	suppressOvershoot := scaleFloat < blueScale

	doEmBox := params.LanguageGroup == 1 && params.HasEmBox &&
		params.EmBoxTopFU-params.EmBoxBottomFU == params.UnitsPerEm

	boost16 := int32(0)
	if suppressOvershoot && !doEmBox {
		b := 0.6 - 0.6*(scaleFloat/blueScale)
		if b > 0 {
			boost16 = int32(math.Round(b * 65536.0))
			if boost16 > cf2BoostMax {
				boost16 = cf2BoostMax
			}
		}
	}

	blueShiftDS := cf2ScaleFU16(blueShiftFU, yScale16)
	blueFuzzDS := cf2ScaleFU16(blueFuzzFU, yScale16)

	blues := cf2Blues16{
		suppressOvershoot: suppressOvershoot,
		doEmBoxHints:      doEmBox,
		blueFuzzCS:        blueFuzzDS,
		yScale266:         params.YScale266,
	}
	if doEmBox {
		blues.emBoxBottomFU16 = params.EmBoxBottomFU << 16
		blues.emBoxBottomCS = cf2ScaleFU16(float64(params.EmBoxBottomFU), yScale16)
		blues.emBoxBottomDS = cf2FixedRound(blues.emBoxBottomCS)
		blues.emBoxTopFU16 = params.EmBoxTopFU << 16
		blues.emBoxTopCS = cf2ScaleFU16(float64(params.EmBoxTopFU), yScale16)
		blues.emBoxTopDS = blues.emBoxBottomDS + (params.YPPEM << 16)
	}

	appendZones := func(vals []float64, allBottom bool) {
		var cur float64
		for i := 0; i+1 < len(vals) && len(blues.zones) < cf2MaxBlueZones; i += 2 {
			if !cf2IsFinite64(vals[i]) || !cf2IsFinite64(vals[i+1]) {
				break
			}
			cur += vals[i]
			loFU := cur
			cur += vals[i+1]
			hiFU := cur
			if !cf2IsFinite64(loFU) || !cf2IsFinite64(hiFU) {
				break
			}
			isBottom := allBottom || i == 0
			var flatFU, overFU float64
			if isBottom {
				overFU = loFU
				flatFU = hiFU
			} else {
				flatFU = loFU
				overFU = hiFU
			}
			flatCS := cf2ScaleFU16(flatFU, yScale16)
			overCS := cf2ScaleFU16(overFU, yScale16)
			var flatDS int32
			if flatCS > 0 {
				flatDS = cf2FixedRound(flatCS + boost16)
			} else if flatCS < 0 {
				flatDS = cf2FixedRound(flatCS - boost16)
			} else {
				flatDS = 0
			}
			overDS := flatDS
			if !suppressOvershoot {
				diff := overCS - flatCS
				rounded := cf2FixedRound(diff)
				if rounded == 0 && blueShiftDS > 0 && abs(diff) >= blueShiftDS {
					if diff > 0 {
						rounded = cf2FixedOne
					} else {
						rounded = -cf2FixedOne
					}
				}
				overDS = flatDS + rounded
			}
			loCS, hiCS := flatCS, overCS
			if loCS > hiCS {
				loCS, hiCS = hiCS, loCS
			}
			blues.zones = append(blues.zones, cf2BlueZone16{
				flatCS:      flatCS,
				overshootCS: overCS,
				flatDS:      flatDS,
				overshootDS: overDS,
				minCapture:  loCS - blueFuzzDS,
				maxCapture:  hiCS + blueFuzzDS,
				isBottom:    isBottom,
			})
		}
	}
	appendZones(params.BlueValues, false)
	appendZones(params.OtherBlues, true)
	return blues
}

func (b *cf2Blues16) capture(yCS int32, isBottom bool) (int32, bool) {
	for _, z := range b.zones {
		if z.isBottom != isBottom {
			continue
		}
		if yCS >= z.minCapture && yCS <= z.maxCapture {
			if b.suppressOvershoot {
				return z.flatDS, true
			}
			if abs(yCS-z.flatCS) <= abs(yCS-z.overshootCS) {
				return z.flatDS, true
			}
			return z.overshootDS, true
		}
	}
	return 0, false
}

func (b *cf2Blues16) captureEmBox(bCS, tCS int32, widthFU float64) (bDS, tDS int32, ok bool) {
	if !b.doEmBoxHints {
		return 0, 0, false
	}
	width := tCS - bCS
	// Compute width fraction using FreeType's 26.6 y_scale precision so exact
	// 0.45-pixel stems (e.g. 50 FUnits at 9/29 ppem) stay <= 0x7333.
	var widthFrac int32
	if b.yScale266 > 0 {
		w266 := cf2MulFix(int32(math.Round(widthFU*1024.0)), b.yScale266)
		widthFrac = w266 & 0xFFFF
	} else {
		widthFrac = width & 0xFFFF
	}

	if bCS >= b.emBoxBottomCS-b.blueFuzzCS && bCS <= b.emBoxBottomCS+b.blueFuzzCS {
		if widthFrac <= cf2EmBoxFracMax {
			tDS = b.emBoxBottomDS + cf2FixedFloor(width)
			bDS = tDS - width
		} else {
			bDS = b.emBoxBottomDS
			tDS = bDS + width
		}
		return bDS, tDS, true
	}
	if tCS >= b.emBoxTopCS-b.blueFuzzCS && tCS <= b.emBoxTopCS+b.blueFuzzCS {
		if widthFrac <= cf2EmBoxFracMax {
			bDS = b.emBoxTopDS - cf2FixedFloor(width)
			tDS = bDS + width
		} else {
			tDS = b.emBoxTopDS
			bDS = tDS - width
		}
		return bDS, tDS, true
	}
	return 0, 0, false
}

func buildCF2HintMap16(stems []cf2Stem16, mask []byte, blues *cf2Blues16, yScale16 int32) []cf2HintEdge16 {
	if len(stems) > cf2MaxHints {
		stems = stems[:cf2MaxHints]
	}
	type pendingStem struct {
		ghostKind int8
		bCS       int32
		tCS       int32
		width     int32
	}

	lockedPairs := make([]cf2EdgePair16, 0, len(stems)+2)
	unlocked := make([]pendingStem, 0, len(stems))
	emBoxBotCaptured := false
	emBoxTopCaptured := false

	for i, st := range stems {
		if !hintBitActive(mask, i) {
			continue
		}
		switch st.ghostKind {
		case -21:
			yCS := st.topCS16
			yDS0 := st.topDS0
			if yDS, locked := blues.capture(yDS0, true); locked {
				lockedPairs = append(lockedPairs, cf2EdgePair16{
					hasBottom: true,
					bottomCS:  yCS,
					bottomDS:  yDS,
				})
			} else {
				unlocked = append(unlocked, pendingStem{ghostKind: -21, bCS: yCS})
			}
		case -20:
			yCS := st.bottomCS16
			yDS0 := st.bottomDS0
			if yDS, locked := blues.capture(yDS0, false); locked {
				lockedPairs = append(lockedPairs, cf2EdgePair16{
					hasTop: true,
					topCS:  yCS,
					topDS:  yDS,
				})
			} else {
				unlocked = append(unlocked, pendingStem{ghostKind: -20, tCS: yCS})
			}
		default:
			bCS := st.bottomCS16
			tCS := st.topCS16
			bDS0 := st.bottomDS0
			tDS0 := st.topDS0
			if tCS < bCS {
				bCS, tCS = tCS, bCS
				bDS0, tDS0 = tDS0, bDS0
			}
			width := tDS0 - bDS0

			bDS, bLocked := blues.capture(bDS0, true)
			tDS, tLocked := blues.capture(tDS0, false)

			if !bLocked && !tLocked {
				if eb, et, ok := blues.captureEmBox(bDS0, tDS0, st.widthFU); ok {
					bDS, tDS = eb, et
					bLocked, tLocked = true, true
					if bDS0 >= blues.emBoxBottomCS-blues.blueFuzzCS && bDS0 <= blues.emBoxBottomCS+blues.blueFuzzCS {
						emBoxBotCaptured = true
					}
					if tDS0 >= blues.emBoxTopCS-blues.blueFuzzCS && tDS0 <= blues.emBoxTopCS+blues.blueFuzzCS {
						emBoxTopCaptured = true
					}
				}
			}

			if bLocked || tLocked {
				switch {
				case bLocked && tLocked:
				case bLocked:
					tDS = bDS + width
				case tLocked:
					bDS = tDS - width
				}
				lockedPairs = append(lockedPairs, cf2EdgePair16{
					hasBottom: true,
					hasTop:    true,
					bottomCS:  bCS,
					topCS:     tCS,
					bottomDS:  bDS,
					topDS:     tDS,
				})
			} else {
				unlocked = append(unlocked, pendingStem{
					bCS:   bCS,
					tCS:   tCS,
					width: width,
				})
			}
		}
	}

	// For CJK LanguageGroup=1 fonts with em-box hints (FreeType psblues.c /
	// pshints.c cf2_hintmap_build), insert virtual em-box boundary edges offset
	// outward by 0.5px so interior stems and overhang points scale cleanly across
	// the (ppem + 1)-pixel em-box envelope unless a real stem already locks that
	// em-box boundary.
	if blues.doEmBoxHints {
		if !emBoxBotCaptured {
			lockedPairs = append(lockedPairs, cf2EdgePair16{
				hasBottom: true,
				locked:    true,
				bottomCS:  blues.emBoxBottomFU16,
				bottomDS:  blues.emBoxBottomDS - cf2FixedHalf,
			})
		}
		if !emBoxTopCaptured {
			lockedPairs = append(lockedPairs, cf2EdgePair16{
				hasTop: true,
				locked: true,
				topCS:  blues.emBoxTopFU16,
				topDS:  blues.emBoxTopDS + cf2FixedHalf,
			})
		}
	}
	for i := range lockedPairs {
		lockedPairs[i].locked = true
	}

	// Pass 1: build the locked-only reference hintmap. For non-CJK fonts, if
	// every locked edge lies strictly above the baseline (cs > 0), anchor the
	// origin (0 -> 0) in the reference map so a top blue zone's boost never
	// drags unrelated descender stems (e.g. '[', ']', 'j', 'y', '@') upward.
	lockedEdges := assembleCF2HintEdges16(lockedPairs, yScale16)
	refEdges := lockedEdges
	if !blues.doEmBoxHints && len(lockedEdges) > 0 && lockedEdges[0].cs > 0 {
		withOrigin := make([]cf2EdgePair16, 0, len(lockedPairs)+1)
		withOrigin = append(withOrigin, cf2EdgePair16{
			hasBottom: true,
			bottomCS:  0,
			bottomDS:  0,
		})
		withOrigin = append(withOrigin, lockedPairs...)
		refEdges = assembleCF2HintEdges16(withOrigin, yScale16)
	}

	// Pass 2: map each remaining non-locked stem through the reference hintmap
	// (including extrapolation above/below locked edges, matching FreeType's
	// cf2_hintmap_insertHint), snap to the pixel grid with minimal movement,
	// and assemble the final hintmap.
	if len(unlocked) > 0 {
		allPairs := make([]cf2EdgePair16, len(lockedPairs), len(lockedPairs)+len(unlocked))
		copy(allPairs, lockedPairs)
		for _, u := range unlocked {
			switch u.ghostKind {
			case -21:
				mapped := mapCF2Coord16(u.bCS, refEdges, yScale16)
				allPairs = append(allPairs, cf2EdgePair16{
					hasBottom: true,
					bottomCS:  u.bCS,
					bottomDS:  cf2FixedRound(mapped),
				})
			case -20:
				mapped := mapCF2Coord16(u.tCS, refEdges, yScale16)
				allPairs = append(allPairs, cf2EdgePair16{
					hasTop: true,
					topCS:  u.tCS,
					topDS:  cf2FixedRound(mapped),
				})
			default:
				// Map the stem midpoint through the reference hintmap (matching
				// FreeType pshints.c cf2_hintmap_insertHint) so wide stems stay
				// centered inside stretched CJK/Latin blue-zone envelopes.
				csMid := u.bCS + ((u.tCS - u.bCS) >> 1)
				dsMid := mapCF2Coord16(csMid, refEdges, yScale16)
				bMapped := dsMid - (u.width >> 1)
				tMapped := bMapped + u.width
				bRound := cf2FixedRound(bMapped)
				tRound := cf2FixedRound(tMapped)
				var bDS, tDS int32
				if abs(bRound-bMapped) <= abs(tRound-tMapped) {
					bDS = bRound
					tDS = bDS + u.width
				} else {
					tDS = tRound
					bDS = tDS - u.width
				}
				allPairs = append(allPairs, cf2EdgePair16{
					hasBottom: true,
					hasTop:    true,
					bottomCS:  u.bCS,
					topCS:     u.tCS,
					bottomDS:  bDS,
					topDS:     tDS,
				})
			}
		}
		return assembleCF2HintEdges16(allPairs, yScale16)
	}

	return lockedEdges
}

func cf2EdgePairMinCS(p cf2EdgePair16) int32 {
	if p.hasBottom {
		return p.bottomCS
	}
	return p.topCS
}

func assembleCF2HintEdges16(pairs []cf2EdgePair16, yScale16 int32) []cf2HintEdge16 {
	if len(pairs) == 0 {
		return nil
	}
	sorted := make([]cf2EdgePair16, len(pairs))
	copy(sorted, pairs)
	sort.SliceStable(sorted, func(i, j int) bool {
		return cf2EdgePairMinCS(sorted[i]) < cf2EdgePairMinCS(sorted[j])
	})

	edges := make([]cf2HintEdge16, 0, len(sorted)*2)
	for idx, p := range sorted {
		minCS := cf2EdgePairMinCS(p)
		if len(edges) > 0 && minCS <= edges[len(edges)-1].cs {
			continue
		}
		if p.hasBottom && p.hasTop && p.topCS > p.bottomCS {
			bDS := p.bottomDS
			tDS := p.topDS
			// Enforce minimum 0.5-pixel counter separation above a preceding
			// stem's top edge (matching FreeType pshints.c cf2_hintmap_insertHint)
			// so adjacent stems don't collapse across the same pixel boundary.
			if len(edges) > 0 && edges[len(edges)-1].isTop && bDS < edges[len(edges)-1].ds+cf2FixedHalf && !p.locked {
				minB := cf2FixedFloor(edges[len(edges)-1].ds) + cf2FixedOne
				if minB < edges[len(edges)-1].ds+cf2FixedHalf {
					minB += cf2FixedOne
				}
				shift := minB - bDS
				canShift := true
				if idx+1 < len(sorted) && sorted[idx+1].locked {
					nextDS := sorted[idx+1].bottomDS
					if !sorted[idx+1].hasBottom {
						nextDS = sorted[idx+1].topDS
					}
					if tDS+shift > nextDS {
						canShift = false
					}
				}
				if canShift {
					bDS += shift
					tDS += shift
				}
			}
			if len(edges) > 0 && bDS < edges[len(edges)-1].ds {
				bDS = edges[len(edges)-1].ds
			}
			edges = append(edges, cf2HintEdge16{cs: p.bottomCS, ds: bDS, isTop: false})
			if tDS < bDS {
				tDS = bDS
			}
			edges = append(edges, cf2HintEdge16{cs: p.topCS, ds: tDS, isTop: true})
			continue
		}
		if p.hasBottom {
			bDS := p.bottomDS
			if len(edges) > 0 && bDS < edges[len(edges)-1].ds {
				bDS = edges[len(edges)-1].ds
			}
			edges = append(edges, cf2HintEdge16{cs: p.bottomCS, ds: bDS, isTop: false})
		}
		if p.hasTop && (!p.hasBottom || p.topCS > p.bottomCS) {
			tDS := p.topDS
			if len(edges) > 0 && tDS < edges[len(edges)-1].ds {
				tDS = edges[len(edges)-1].ds
			}
			edges = append(edges, cf2HintEdge16{cs: p.topCS, ds: tDS, isTop: true})
		}
	}

	for i := 0; i+1 < len(edges); i++ {
		dcs := edges[i+1].cs - edges[i].cs
		if dcs != 0 {
			edges[i].scale = cf2DivFix(edges[i+1].ds-edges[i].ds, dcs)
		} else {
			edges[i].scale = yScale16
		}
	}
	return edges
}

func mapCF2Coord16(y int32, edges []cf2HintEdge16, yScale16 int32) int32 {
	if len(edges) == 0 {
		return cf2MulFix(y, yScale16)
	}
	last := len(edges) - 1
	if y <= edges[0].cs {
		return edges[0].ds + cf2MulFix(y-edges[0].cs, yScale16)
	}
	if y >= edges[last].cs {
		return edges[last].ds + cf2MulFix(y-edges[last].cs, yScale16)
	}
	lo, hi := 0, last
	for lo+1 < hi {
		mid := (lo + hi) >> 1
		if edges[mid].cs <= y {
			lo = mid
		} else {
			hi = mid
		}
	}
	return edges[lo].ds + cf2MulFix(y-edges[lo].cs, edges[lo].scale)
}

func applyCF2HintMapRange(points []api.Vector, yCS []int32, start, end int, edges []cf2HintEdge16, yScale16 int32) {
	if start < 0 {
		start = 0
	}
	if end > len(points) {
		end = len(points)
	}
	if start >= end {
		return
	}
	for i := start; i < end; i++ {
		points[i].Y = cf2FixedTo26Dot6(mapCF2Coord16(yCS[i], edges, yScale16))
	}
}
