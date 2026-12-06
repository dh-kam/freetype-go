package type1

import (
	"math"
	"sort"

	"github.com/dh-kam/freetype-go/core"
	ftmath "github.com/dh-kam/freetype-go/math"
)

const (
	defaultType1BlueScale = 0.039625
	defaultType1BlueShift = 7
	defaultType1BlueFuzz  = 1
)

// HintContext contains decoded Type 1 hint data scaled for the current face
// size. Scaled values are 26.6 pixel units.
type HintContext struct {
	Stems   []ScaledStem
	Private HintPrivateContext
	xScale  int32
	yScale  int32
}

// ScaledStem is a decoded charstring stem with design-space and scaled edges.
type ScaledStem struct {
	Kind              CharStringHintKind
	Operator          string
	Orientation       CharStringStemOrientation
	Position          float64
	Width             float64
	DesignMin         int32
	DesignMax         int32
	ScaledMin         int32
	ScaledMax         int32
	ScaledWidth       int32
	PrivateWidthMatch bool
}

// HintPrivateContext contains scaled Private dictionary hint metadata.
type HintPrivateContext struct {
	StdHW            []ScaledHintMetric
	StdVW            []ScaledHintMetric
	StemSnapH        []ScaledHintMetric
	StemSnapV        []ScaledHintMetric
	BlueValues       []ScaledHintZone
	OtherBlues       []ScaledHintZone
	FamilyBlues      []ScaledHintZone
	FamilyOtherBlues []ScaledHintZone
	BlueScale        float64
	HasBlueScale     bool
	BlueShift        int
	HasBlueShift     bool
	BlueFuzz         int
	HasBlueFuzz      bool
	ForceBold        bool
	HasForceBold     bool
	LanguageGroup    int
	HasLanguageGroup bool
}

// ScaledHintMetric is a Private dictionary width metric scaled to 26.6 pixels.
type ScaledHintMetric struct {
	Design float64
	Scaled int32
}

// ScaledHintZone is a Private dictionary blue zone scaled to 26.6 pixels.
type ScaledHintZone struct {
	DesignMin float64
	DesignMax float64
	ScaledMin int32
	ScaledMax int32
}

// BuildHintContext converts decoded charstring hints and Private dictionary
// metadata into size-specific data that can be inspected or applied.
func BuildHintContext(font *Font, result *CharStringResult, xScale, yScale int32) HintContext {
	context := HintContext{
		Private: buildType1PrivateHintContext(font, xScale, yScale),
		xScale:  xScale,
		yScale:  yScale,
	}
	if result == nil {
		return context
	}
	for _, hint := range result.Hints {
		for _, stem := range hint.Stems {
			scaled, ok := buildType1ScaledStem(hint, stem, context.Private, xScale, yScale)
			if ok {
				context.Stems = append(context.Stems, scaled)
			}
		}
	}
	return context
}

// ApplyHintContext applies blue-zone and horizontal stem hinting to a scaled
// outline using the scaled Private dictionary zones and stem hints in context.
func ApplyHintContext(outline *core.Outline, context HintContext) {
	if outline == nil || len(outline.Points) == 0 {
		return
	}
	yScale16 := type1Scale26Dot6To16Dot16(context.yScale)
	if yScale16 <= 0 {
		return
	}
	blues := buildType1BlueZonesFromPrivate(context.Private, yScale16)
	var stems []CharStringStemHint
	for _, s := range context.Stems {
		if s.Orientation == CharStringStemHorizontal {
			stems = append(stems, CharStringStemHint{
				Orientation: s.Orientation,
				Position:    s.Position,
				Width:       s.Width,
			})
		}
	}
	if len(stems) == 0 {
		return
	}
	hmap := buildType1HintMap(stems, blues, yScale16, nil)
	for i := range outline.Points {
		// Invert 26.6 scaled Y back to 16.16 design units for mapping.
		dsY := int64(outline.Points[i].Y) << 10
		csY := type1DivFix64(dsY, yScale16)
		mapped := hmap.mapY(csY, yScale16)
		outline.Points[i].Y = int32(mapped >> 10)
	}
}

// hintType1DesignOutline scales and hints a design-space (26.6) outline into
// scaled 26.6 pixel coordinates using Adobe/FreeType cf2-compatible blue-zone
// alignment, horizontal stem placement, hint substitution groups, and
// piecewise-linear Y interpolation.
func hintType1DesignOutline(outline *core.Outline, font *Font, result *CharStringResult, xScale, yScale int32) {
	if outline == nil || len(outline.Points) == 0 {
		return
	}
	xScale16 := type1Scale26Dot6To16Dot16(xScale)
	yScale16 := type1Scale26Dot6To16Dot16(yScale)
	if xScale16 <= 0 || yScale16 <= 0 {
		scaleType1DesignOutline(outline, xScale, yScale)
		return
	}

	blues := buildType1BlueZones(font, yScale16)
	groups := type1HintGroupsForResult(result)
	if len(groups) > maxType1HintGroups {
		groups = groups[:maxType1HintGroups]
	}
	hmaps := make([]type1HintMap, len(groups))
	for i, group := range groups {
		var initial *type1HintMap
		if i > 0 {
			initial = &hmaps[0]
		}
		hmaps[i] = buildType1HintMap(group.Stems, blues, yScale16, initial)
	}

	var pointGroups []int
	if result != nil {
		pointGroups = result.PointHintGroups
	}

	for i, p := range outline.Points {
		csX := int64(p.X) << 10
		csY := int64(p.Y) << 10

		dsX := type1MulFix64(csX, xScale16)
		var dsY int64
		if len(hmaps) == 0 {
			dsY = type1MulFix64(csY, yScale16)
		} else {
			gi := 0
			if i < len(pointGroups) && pointGroups[i] >= 0 && pointGroups[i] < len(hmaps) {
				gi = pointGroups[i]
			}
			dsY = hmaps[gi].mapY(csY, yScale16)
		}
		outline.Points[i].X = int32(dsX >> 10)
		outline.Points[i].Y = int32(dsY >> 10)
	}
}

func type1HintGroupsForResult(result *CharStringResult) []CharStringHintGroup {
	if result == nil {
		return nil
	}
	if len(result.HintGroups) > 0 {
		return result.HintGroups
	}
	var stems []CharStringStemHint
	for _, h := range result.Hints {
		for _, s := range h.Stems {
			if s.Orientation == CharStringStemHorizontal {
				stems = append(stems, s)
			}
		}
	}
	if len(stems) == 0 {
		return nil
	}
	return []CharStringHintGroup{{Stems: stems}}
}

type type1BlueZone struct {
	csBottom   int64 // 16.16 design units
	csTop      int64 // 16.16 design units
	csFlat     int64 // 16.16 design units (top for bottom zones, bottom for top zones)
	dsFlat     int64 // 16.16 device pixels (grid-fitted)
	bottomZone bool
}

type type1BlueZones struct {
	zones             []type1BlueZone
	suppressOvershoot bool
	blueShift16       int64 // 16.16 design units
	blueFuzz16        int64 // 16.16 design units
}

func buildType1BlueZones(font *Font, yScale16 int64) type1BlueZones {
	if font == nil {
		return type1BlueZones{
			suppressOvershoot: yScale16 < type1FloatTo16Dot16(defaultType1BlueScale),
			blueShift16:       defaultType1BlueShift << 16,
			blueFuzz16:        defaultType1BlueFuzz << 16,
		}
	}
	blueScale := defaultType1BlueScale
	if font.HasBlueScale && type1HintFinite(font.BlueScale) && font.BlueScale > 0 {
		blueScale = font.BlueScale
	}
	blueShift := defaultType1BlueShift
	if font.HasBlueShift {
		blueShift = font.BlueShift
	}
	blueFuzz := defaultType1BlueFuzz
	if font.HasBlueFuzz {
		blueFuzz = font.BlueFuzz
	}
	return newType1BlueZones(
		font.BlueValues,
		font.OtherBlues,
		font.FamilyBlues,
		font.FamilyOtherBlues,
		blueScale,
		blueShift,
		blueFuzz,
		yScale16,
	)
}

func buildType1BlueZonesFromPrivate(priv HintPrivateContext, yScale16 int64) type1BlueZones {
	blueScale := defaultType1BlueScale
	if priv.HasBlueScale && type1HintFinite(priv.BlueScale) && priv.BlueScale > 0 {
		blueScale = priv.BlueScale
	}
	blueShift := defaultType1BlueShift
	if priv.HasBlueShift {
		blueShift = priv.BlueShift
	}
	blueFuzz := defaultType1BlueFuzz
	if priv.HasBlueFuzz {
		blueFuzz = priv.BlueFuzz
	}
	flatten := func(zones []ScaledHintZone) []float64 {
		if len(zones) == 0 {
			return nil
		}
		out := make([]float64, 0, len(zones)*2)
		for _, z := range zones {
			out = append(out, z.DesignMin, z.DesignMax)
		}
		return out
	}
	return newType1BlueZones(
		flatten(priv.BlueValues),
		flatten(priv.OtherBlues),
		flatten(priv.FamilyBlues),
		flatten(priv.FamilyOtherBlues),
		blueScale,
		blueShift,
		blueFuzz,
		yScale16,
	)
}

func newType1BlueZones(
	blueValues, otherBlues, familyBlues, familyOtherBlues []float64,
	blueScale float64,
	blueShift, blueFuzz int,
	yScale16 int64,
) type1BlueZones {
	if len(blueValues) > maxType1BlueValues {
		blueValues = blueValues[:maxType1BlueValues]
	}
	if len(otherBlues) > maxType1OtherBlues {
		otherBlues = otherBlues[:maxType1OtherBlues]
	}
	if len(familyBlues) > maxType1BlueValues {
		familyBlues = familyBlues[:maxType1BlueValues]
	}
	if len(familyOtherBlues) > maxType1OtherBlues {
		familyOtherBlues = familyOtherBlues[:maxType1OtherBlues]
	}
	blueScale16 := type1FloatTo16Dot16(blueScale)
	suppress := yScale16 < blueScale16
	var boost int64
	if suppress && blueScale16 > 0 {
		// Adobe/FreeType psblues.c x-height / top-zone readability boost:
		// boost = 0.6 - 0.6 * (yScale / blueScale), clamped to [0, 0.5].
		const c06 = 39322 // round(0.6 * 65536)
		boost = c06 - (c06*yScale16+blueScale16/2)/blueScale16
		if boost > 0x8000 {
			boost = 0x8000
		}
		if boost < 0 {
			boost = 0
		}
	}

	type familyFlat struct {
		csFlat     int64
		bottomZone bool
	}
	var family []familyFlat
	for i := 0; i+1 < len(familyBlues); i += 2 {
		if !type1HintFinite(familyBlues[i]) || !type1HintFinite(familyBlues[i+1]) {
			continue
		}
		bot := type1FloatTo16Dot16(familyBlues[i])
		top := type1FloatTo16Dot16(familyBlues[i+1])
		if bot > top {
			bot, top = top, bot
		}
		isBottom := i == 0
		flat := bot
		if isBottom {
			flat = top
		}
		family = append(family, familyFlat{csFlat: flat, bottomZone: isBottom})
	}
	for i := 0; i+1 < len(familyOtherBlues); i += 2 {
		if !type1HintFinite(familyOtherBlues[i]) || !type1HintFinite(familyOtherBlues[i+1]) {
			continue
		}
		bot := type1FloatTo16Dot16(familyOtherBlues[i])
		top := type1FloatTo16Dot16(familyOtherBlues[i+1])
		if bot > top {
			bot, top = top, bot
		}
		family = append(family, familyFlat{csFlat: top, bottomZone: true})
	}

	makeZone := func(rawMin, rawMax float64, isBottom bool) (type1BlueZone, bool) {
		if !type1HintFinite(rawMin) || !type1HintFinite(rawMax) {
			return type1BlueZone{}, false
		}
		bot := type1FloatTo16Dot16(rawMin)
		top := type1FloatTo16Dot16(rawMax)
		if bot > top {
			bot, top = top, bot
		}
		csFlat := bot
		if isBottom {
			csFlat = top
		}
		// Match FreeType psblues.c: snap to nearest compatible FamilyBlues flat
		// edge when within 1.0 device pixel.
		effectiveFlat := csFlat
		bestDist := int64(math.MaxInt64)
		for _, fam := range family {
			if fam.bottomZone != isBottom {
				continue
			}
			diffCS := fam.csFlat - csFlat
			if diffCS < 0 {
				diffCS = -diffCS
			}
			if diffCS < bestDist {
				bestDist = diffCS
				diffDS := type1MulFix64(diffCS, yScale16)
				if diffDS < 0x10000 {
					effectiveFlat = fam.csFlat
				}
			}
		}
		dsFlat := type1MulFix64(effectiveFlat, yScale16)
		if isBottom {
			dsFlat = type1FixedRound64(dsFlat)
		} else {
			dsFlat = type1FixedRound64(dsFlat + boost)
		}
		return type1BlueZone{
			csBottom:   bot,
			csTop:      top,
			csFlat:     csFlat,
			dsFlat:     dsFlat,
			bottomZone: isBottom,
		}, true
	}

	bz := type1BlueZones{
		suppressOvershoot: suppress,
		blueShift16:       int64(blueShift) << 16,
		blueFuzz16:        int64(blueFuzz) << 16,
	}
	for i := 0; i+1 < len(blueValues); i += 2 {
		if z, ok := makeZone(blueValues[i], blueValues[i+1], i == 0); ok {
			bz.zones = append(bz.zones, z)
		}
	}
	for i := 0; i+1 < len(otherBlues); i += 2 {
		if z, ok := makeZone(otherBlues[i], otherBlues[i+1], true); ok {
			bz.zones = append(bz.zones, z)
		}
	}
	return bz
}

func (bz type1BlueZones) capture(csCoord, yScale16 int64, isBottom bool) (int64, bool) {
	for _, z := range bz.zones {
		if z.bottomZone != isBottom {
			continue
		}
		if csCoord < z.csBottom-bz.blueFuzz16 || csCoord > z.csTop+bz.blueFuzz16 {
			continue
		}
		if bz.suppressOvershoot {
			return z.dsFlat, true
		}
		overshoot := csCoord - z.csFlat
		dsOver := type1MulFix64(overshoot, yScale16)
		if isBottom {
			if -overshoot >= bz.blueShift16 && -dsOver < 0x10000 {
				return z.dsFlat - 0x10000, true
			}
		} else {
			if overshoot >= bz.blueShift16 && dsOver < 0x10000 {
				return z.dsFlat + 0x10000, true
			}
		}
		return z.dsFlat + type1FixedRound64(dsOver), true
	}
	return 0, false
}

type type1HintEdge struct {
	cs int64 // 16.16 design coordinate
	ds int64 // 16.16 device coordinate
}

type type1HintMap struct {
	edges []type1HintEdge
}

func buildType1HintMap(stems []CharStringStemHint, blues type1BlueZones, yScale16 int64, initialMap *type1HintMap) type1HintMap {
	type stemRec struct {
		botCS    int64
		topCS    int64
		lockedB  bool
		dsB      int64
		lockedT  bool
		dsT      int64
		isGhost  bool
		ghostBot bool
	}

	if len(stems) > maxType1StemsPerGroup {
		stems = stems[:maxType1StemsPerGroup]
	}
	recs := make([]stemRec, 0, len(stems))
	for _, s := range stems {
		if s.Orientation != CharStringStemHorizontal {
			continue
		}
		if !type1HintFinite(s.Position) || !type1HintFinite(s.Width) || !type1HintFinite(s.Position+s.Width) {
			continue
		}
		// Type 1 ghost stems: width -21 = bottom ghost, width -20 = top ghost.
		if s.Width == -21 {
			cs := type1FloatTo16Dot16(s.Position)
			ds, ok := blues.capture(cs, yScale16, true)
			recs = append(recs, stemRec{
				botCS: cs, topCS: cs, lockedB: ok, dsB: ds, isGhost: true, ghostBot: true,
			})
			continue
		}
		if s.Width == -20 {
			cs := type1FloatTo16Dot16(s.Position)
			ds, ok := blues.capture(cs, yScale16, false)
			recs = append(recs, stemRec{
				botCS: cs, topCS: cs, lockedT: ok, dsT: ds, isGhost: true, ghostBot: false,
			})
			continue
		}
		var botCS, topCS int64
		if s.Width < 0 {
			botCS = type1FloatTo16Dot16(s.Position + s.Width)
			topCS = type1FloatTo16Dot16(s.Position)
		} else {
			botCS = type1FloatTo16Dot16(s.Position)
			topCS = type1FloatTo16Dot16(s.Position + s.Width)
		}
		dsB, okB := blues.capture(botCS, yScale16, true)
		dsT, okT := blues.capture(topCS, yScale16, false)
		recs = append(recs, stemRec{
			botCS: botCS, topCS: topCS, lockedB: okB, dsB: dsB, lockedT: okT, dsT: dsT,
		})
	}

	var hm type1HintMap
	insertPair := func(botCS, topCS, dsB, dsT int64, isGhost bool) {
		idx := sort.Search(len(hm.edges), func(i int) bool {
			return hm.edges[i].cs >= botCS
		})
		if idx < len(hm.edges) && hm.edges[idx].cs <= topCS {
			return
		}
		if !isGhost && topCS > botCS {
			hm.edges = append(hm.edges, type1HintEdge{}, type1HintEdge{})
			copy(hm.edges[idx+2:], hm.edges[idx:])
			hm.edges[idx] = type1HintEdge{cs: botCS, ds: dsB}
			hm.edges[idx+1] = type1HintEdge{cs: topCS, ds: dsT}
		} else {
			hm.edges = append(hm.edges, type1HintEdge{})
			copy(hm.edges[idx+1:], hm.edges[idx:])
			hm.edges[idx] = type1HintEdge{cs: botCS, ds: dsB}
		}
	}

	// Pass 1: blue-zone-locked stems establish the primary alignment anchors.
	for _, r := range recs {
		if !r.lockedB && !r.lockedT {
			continue
		}
		if r.isGhost {
			ds := r.dsB
			if !r.ghostBot {
				ds = r.dsT
			}
			insertPair(r.botCS, r.topCS, ds, ds, true)
			continue
		}
		widthDS := type1MulFix64(r.topCS-r.botCS, yScale16)
		dsB, dsT := r.dsB, r.dsT
		if r.lockedB && !r.lockedT {
			dsT = dsB + widthDS
		} else if r.lockedT && !r.lockedB {
			dsB = dsT - widthDS
		}
		insertPair(r.botCS, r.topCS, dsB, dsT, false)
	}

	// Snapshot the Pass-1 anchor map (or use initialMap for substituted hint
	// groups, matching FreeType's cf2_hintmap_build) so unlocked stems are
	// positioned consistently without cascading drift from earlier unlocked stems.
	anchorMap := type1HintMap{edges: append([]type1HintEdge(nil), hm.edges...)}
	if initialMap != nil && len(initialMap.edges) > 0 {
		anchorMap = *initialMap
	}

	// Pass 2: unlocked stems are initially mapped relative to locked anchors
	// (or initialHintMap for substituted groups), then snapped to the pixel grid
	// by moving whichever edge requires the smaller adjustment (breaking ties
	// in favor of the bottom edge).
	for _, r := range recs {
		if r.lockedB || r.lockedT {
			continue
		}
		if r.isGhost {
			ds := type1FixedRound64(anchorMap.mapY(r.botCS, yScale16))
			insertPair(r.botCS, r.topCS, ds, ds, true)
			continue
		}
		widthDS := type1MulFix64(r.topCS-r.botCS, yScale16)
		dsBInit := anchorMap.mapY(r.botCS, yScale16)
		dsTInit := anchorMap.mapY(r.topCS, yScale16)
		roundB := type1FixedRound64(dsBInit)
		roundT := type1FixedRound64(dsTInit)
		moveB := roundB - dsBInit
		if moveB < 0 {
			moveB = -moveB
		}
		moveT := roundT - dsTInit
		if moveT < 0 {
			moveT = -moveT
		}
		var dsB, dsT int64
		if moveB <= moveT {
			dsB = roundB
			dsT = dsB + widthDS
		} else {
			dsT = roundT
			dsB = dsT - widthDS
		}
		insertPair(r.botCS, r.topCS, dsB, dsT, false)
	}

	return hm
}

func (hm type1HintMap) mapY(cs, yScale16 int64) int64 {
	n := len(hm.edges)
	if n == 0 {
		return type1MulFix64(cs, yScale16)
	}
	if cs <= hm.edges[0].cs {
		return hm.edges[0].ds + type1MulFix64(cs-hm.edges[0].cs, yScale16)
	}
	if cs >= hm.edges[n-1].cs {
		return hm.edges[n-1].ds + type1MulFix64(cs-hm.edges[n-1].cs, yScale16)
	}
	idx := sort.Search(n, func(i int) bool {
		return hm.edges[i].cs > cs
	})
	if idx <= 0 {
		return hm.edges[0].ds
	}
	if idx >= n {
		return hm.edges[n-1].ds
	}
	e0 := hm.edges[idx-1]
	e1 := hm.edges[idx]
	if cs == e0.cs || e1.cs == e0.cs {
		return e0.ds
	}
	scale := type1DivFix64(e1.ds-e0.ds, e1.cs-e0.cs)
	return e0.ds + type1MulFix64(cs-e0.cs, scale)
}

func type1Scale26Dot6To16Dot16(scale int32) int64 {
	return (int64(scale) + 32) >> 6
}

func type1FloatTo16Dot16(v float64) int64 {
	return int64(math.Round(v * 65536.0))
}

func type1MulFix64(a, b int64) int64 {
	sign := int64(1)
	if a < 0 {
		a = -a
		sign = -sign
	}
	if b < 0 {
		b = -b
		sign = -sign
	}
	const maxSafe = 1 << 30
	if a > maxSafe && b > maxSafe {
		r := int64(math.Round((float64(a) * float64(b)) / 65536.0))
		if sign < 0 {
			return -r
		}
		return r
	}
	r := (a*b + 0x8000) >> 16
	if sign < 0 {
		return -r
	}
	return r
}

func type1DivFix64(a, b int64) int64 {
	if b == 0 {
		return 0
	}
	sign := int64(1)
	if a < 0 {
		a = -a
		sign = -sign
	}
	if b < 0 {
		b = -b
		sign = -sign
	}
	if a > (1 << 46) {
		r := int64(math.Round((float64(a) * 65536.0) / float64(b)))
		if sign < 0 {
			return -r
		}
		return r
	}
	r := ((a << 16) + (b >> 1)) / b
	if sign < 0 {
		return -r
	}
	return r
}

func type1FixedRound64(x int64) int64 {
	return (x + 0x8000) &^ 0xFFFF
}

func buildType1PrivateHintContext(font *Font, xScale, yScale int32) HintPrivateContext {
	if font == nil {
		return HintPrivateContext{}
	}
	return HintPrivateContext{
		StdHW:            scaleType1HintMetrics(font.StdHW, yScale),
		StdVW:            scaleType1HintMetrics(font.StdVW, xScale),
		StemSnapH:        scaleType1HintMetrics(font.StemSnapH, yScale),
		StemSnapV:        scaleType1HintMetrics(font.StemSnapV, xScale),
		BlueValues:       scaleType1HintZones(font.BlueValues, yScale),
		OtherBlues:       scaleType1HintZones(font.OtherBlues, yScale),
		FamilyBlues:      scaleType1HintZones(font.FamilyBlues, yScale),
		FamilyOtherBlues: scaleType1HintZones(font.FamilyOtherBlues, yScale),
		BlueScale:        font.BlueScale,
		HasBlueScale:     font.HasBlueScale,
		BlueShift:        font.BlueShift,
		HasBlueShift:     font.HasBlueShift,
		BlueFuzz:         font.BlueFuzz,
		HasBlueFuzz:      font.HasBlueFuzz,
		ForceBold:        font.ForceBold,
		HasForceBold:     font.HasForceBold,
		LanguageGroup:    font.LanguageGroup,
		HasLanguageGroup: font.HasLanguageGroup,
	}
}

func scaleType1HintMetrics(values []float64, scale int32) []ScaledHintMetric {
	if len(values) == 0 {
		return nil
	}
	metrics := make([]ScaledHintMetric, 0, len(values))
	for _, value := range values {
		design, ok := type1HintDesignTo26Dot6(value)
		if !ok {
			continue
		}
		metrics = append(metrics, ScaledHintMetric{
			Design: value,
			Scaled: type1HintScale26Dot6(design, scale),
		})
	}
	return metrics
}

func scaleType1HintZones(values []float64, scale int32) []ScaledHintZone {
	if len(values) < 2 {
		return nil
	}
	zones := make([]ScaledHintZone, 0, len(values)/2)
	for i := 0; i+1 < len(values); i += 2 {
		minDesign := values[i]
		maxDesign := values[i+1]
		min, okMin := type1HintDesignTo26Dot6(minDesign)
		max, okMax := type1HintDesignTo26Dot6(maxDesign)
		if !okMin || !okMax {
			continue
		}
		scaledMin := type1HintScale26Dot6(min, scale)
		scaledMax := type1HintScale26Dot6(max, scale)
		if minDesign > maxDesign {
			minDesign, maxDesign = maxDesign, minDesign
		}
		if scaledMin > scaledMax {
			scaledMin, scaledMax = scaledMax, scaledMin
		}
		zones = append(zones, ScaledHintZone{
			DesignMin: minDesign,
			DesignMax: maxDesign,
			ScaledMin: scaledMin,
			ScaledMax: scaledMax,
		})
	}
	return zones
}

func buildType1ScaledStem(hint CharStringHint, stem CharStringStemHint, private HintPrivateContext, xScale, yScale int32) (ScaledStem, bool) {
	if !type1HintFinite(stem.Position) || !type1HintFinite(stem.Width) || !type1HintFinite(stem.Position+stem.Width) {
		return ScaledStem{}, false
	}
	edge0, ok0 := type1HintDesignTo26Dot6(stem.Position)
	edge1, ok1 := type1HintDesignTo26Dot6(stem.Position + stem.Width)
	if !ok0 || !ok1 {
		return ScaledStem{}, false
	}
	designMin, designMax := edge0, edge1
	if designMin > designMax {
		designMin, designMax = designMax, designMin
	}
	scale := yScale
	if stem.Orientation == CharStringStemVertical {
		scale = xScale
	}
	scaledMin := type1HintScale26Dot6(designMin, scale)
	scaledMax := type1HintScale26Dot6(designMax, scale)
	if scaledMin > scaledMax {
		scaledMin, scaledMax = scaledMax, scaledMin
	}
	return ScaledStem{
		Kind:              hint.Kind,
		Operator:          hint.Operator,
		Orientation:       stem.Orientation,
		Position:          stem.Position,
		Width:             stem.Width,
		DesignMin:         designMin,
		DesignMax:         designMax,
		ScaledMin:         scaledMin,
		ScaledMax:         scaledMax,
		ScaledWidth:       scaledMax - scaledMin,
		PrivateWidthMatch: type1HintPrivateWidthMatch(private, stem.Orientation, stem.Width),
	}, true
}

func type1HintPrivateWidthMatch(private HintPrivateContext, orientation CharStringStemOrientation, width float64) bool {
	standard, snap := type1HintPrivateWidthSlices(private, orientation)
	return type1HintWidthMatchesMetric(standard, width) || type1HintWidthMatchesMetric(snap, width)
}

func type1HintPrivateWidthSlices(private HintPrivateContext, orientation CharStringStemOrientation) ([]ScaledHintMetric, []ScaledHintMetric) {
	if orientation == CharStringStemVertical {
		return private.StdVW, private.StemSnapV
	}
	return private.StdHW, private.StemSnapH
}

func type1HintWidthMatchesMetric(metrics []ScaledHintMetric, width float64) bool {
	for _, metric := range metrics {
		if math.Abs(math.Abs(width)-math.Abs(metric.Design)) <= 1e-6 {
			return true
		}
	}
	return false
}

func type1HintDesignTo26Dot6(value float64) (int32, bool) {
	if !type1HintFinite(value) {
		return 0, false
	}
	scaled := value * 64
	const (
		minInt32 = -1 << 31
		maxInt32 = 1<<31 - 1
	)
	if scaled < minInt32 || scaled > maxInt32 {
		return 0, false
	}
	return int32(scaled), true
}

func type1HintScale26Dot6(value, scale int32) int32 {
	return ftmath.MulFix(type1Design26Dot6ToUnits(value), scale)
}

func type1HintFinite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}
