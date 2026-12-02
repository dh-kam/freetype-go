package autofit

import (
	"sort"

	"github.com/dh-kam/freetype-go/api"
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

	// If no hintmasks are present, all declared horizontal stems apply to the
	// entire glyph outline.
	if len(hints.HintMasks) == 0 {
		snapped := buildCFFHintMap(hints.HStems, nil, zones, hints)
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
		snapped := buildCFFHintMap(hints.HStems, nil, zones, hints)
		if len(snapped) > 0 {
			applyLightYInterpolationRange(points, 0, firstStart, snapped)
		}
	}

	for i, span := range spans {
		start := span.PointStart
		if start < 0 {
			start = 0
		}
		if start >= len(points) {
			break
		}
		end := len(points)
		if i+1 < len(spans) && spans[i+1].PointStart < end {
			end = spans[i+1].PointStart
		}
		if end <= start {
			continue
		}
		snapped := buildCFFHintMap(hints.HStems, span.Mask, zones, hints)
		if len(snapped) == 0 {
			continue
		}
		applyLightYInterpolationRange(points, start, end, snapped)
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
	zones := make([]preparedBlueZone, 0, len(hints.BlueZones))
	for _, z := range hints.BlueZones {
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
