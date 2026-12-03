package autofit

import (
	"sort"

	"github.com/dh-kam/freetype-go/api"
)

// LightHinter implements api.Hinter using vertical-only (Y-axis) light
// auto-hinting, matching FreeType's FT_LOAD_TARGET_LIGHT / Canvas2D Skia
// slight-hinting behavior. Horizontal (X-axis) coordinates are left completely
// untouched to preserve proportional glyph shapes and subpixel layout.
type LightHinter struct {
	stdHW26 int32
}

// NewLightHinter creates a vertical-only light auto-hinter.
func NewLightHinter() *LightHinter {
	return &LightHinter{}
}

// LightBlueZone describes a font-level horizontal alignment zone (e.g. baseline,
// x-height, cap-height, ascender, descender) in 26.6 fixed-point pixels after
// vertical scaling.
type LightBlueZone struct {
	Ref            int32 // flat reference Y in 26.6
	Shoot          int32 // overshoot Y in 26.6
	Fitted         int32 // grid-snapped target Y in 26.6 for flat edges (ref.fit)
	ShootFitted    int32 // grid-snapped target Y in 26.6 for round edges (shoot.fit)
	RefFU          int32 // optional unscaled flat reference Y in FUnits
	ShootFU        int32 // optional unscaled overshoot Y in FUnits
	HasShootFitted bool  // true when ShootFitted and active cutoff were precomputed directly from FUnits
	IsTop          bool  // true for top zones (x-height, cap, ascender), false for bottom
	IsXHeight      bool  // true for the Latin x-height adjustment zone
}

// LightFontMetrics provides optional font-level vertical metrics (blue zones and
// x-height Y-scale adjustment) for FreeType FT_LOAD_TARGET_LIGHT parity.
type LightFontMetrics struct {
	BlueZones  []LightBlueZone
	StdHW26    int32
	YScaleNum  int32
	YScaleDen  int32
	YScaleFix  int32 // optional 16.16 fixed-point adjusted y_scale (FUnits -> 26.6)
	PreScaledY bool  // true when outline Y and BlueZones are already scaled at FreeType's adjusted y_scale
}

// HintWithMetrics applies Y-axis-only light hinting using optional font-level
// blue zones and vertical scale adjustment, matching FreeType's aflatin.c /
// afhints.c FT_LOAD_TARGET_LIGHT pipeline. Horizontal (X-axis) coordinates are
// never modified.
func (h *LightHinter) HintWithMetrics(outline api.Outline, size int32, metrics *LightFontMetrics) error {
	if outline == nil || size < 6 {
		return nil
	}
	points := outline.GetPoints()
	tags := outline.GetTags()
	contours := outline.GetContours()
	if len(points) == 0 || len(contours) == 0 {
		return nil
	}

	var blueZones []LightBlueZone
	var stdHW26, yScaleFix int32
	if metrics != nil {
		if metrics.PreScaledY {
			blueZones = metrics.BlueZones
			stdHW26 = metrics.StdHW26
			yScaleFix = metrics.YScaleFix
		} else {
			var scaleNum, scaleDen int32
			blueZones, stdHW26, scaleNum, scaleDen = adjustLightMetricsForFreeType(metrics)
			if scaleNum > 0 && scaleDen > 0 && scaleNum != scaleDen {
				for i := range points {
					points[i].Y = mulDivRound26(points[i].Y, scaleNum, scaleDen)
				}
			}
		}
	}

	return hintLightOutlineFreeType(points, tags, contours, size, blueZones, stdHW26, yScaleFix)
}

// HintWithStdHW applies Y-axis-only light hinting using an optional font-level
// standard horizontal stem width (in 26.6 fixed-point pixels).
func (h *LightHinter) HintWithStdHW(outline api.Outline, size int32, stdHW26 int32) error {
	if outline == nil || size < 6 {
		return nil
	}
	points := outline.GetPoints()
	tags := outline.GetTags()
	contours := outline.GetContours()
	if len(points) == 0 || len(contours) == 0 {
		return nil
	}

	features := detectHorizontalFeatures(points, tags, contours)
	if len(features) == 0 {
		return nil
	}

	edges := clusterHorizontalEdges(features)
	if len(edges) == 0 {
		return nil
	}

	effectiveStdHW := stdHW26
	if effectiveStdHW <= 0 {
		effectiveStdHW = h.stdHW26
	}
	snapped := snapLightEdges(edges, effectiveStdHW)
	if len(snapped) == 0 {
		return nil
	}

	applyLightYInterpolation(points, snapped)
	return nil
}

// Hint implements api.Hinter.
func (h *LightHinter) Hint(outline api.Outline, size int32) error {
	return h.HintWithStdHW(outline, size, h.stdHW26)
}

type lightFeatureKind uint8

const (
	lightFeatureFlat lightFeatureKind = iota
	lightFeatureExtremum
)

type lightFeature struct {
	y      int32
	weight int32
	kind   lightFeatureKind
	isTop  bool
}

type lightEdge struct {
	origY       int32
	minY        int32
	maxY        int32
	snappedY    int32
	totalWeight int32
	flatWeight  int32
	count       int
	topVotes    int
	bottomVotes int
	isSnapped   bool
}

type snappedYEdge struct {
	origY    int32
	minY     int32
	maxY     int32
	snappedY int32
	hasBand  bool
}

// round26Dot6 matches FreeType's FT_PIX_ROUND(v) = (v + 32) & ~63,
// rounding half-pixel ties toward +infinity (e.g. -32 -> 0, -288 -> -256).
func round26Dot6(v int32) int32 {
	return (v + 32) &^ 63
}

func detectHorizontalFeatures(points []api.Vector, tags []byte, contours []int) []lightFeature {
	var features []lightFeature
	start := 0
	for _, end := range contours {
		if end < start || end >= len(points) {
			start = end + 1
			continue
		}
		n := end - start + 1
		if n < 3 {
			start = end + 1
			continue
		}

		// Compute signed area (shoelace) of contour to classify top vs bottom
		// horizontal edges consistently regardless of CW/CCW winding.
		var area2 int64
		for i := 0; i < n; i++ {
			p1 := points[start+i]
			p2 := points[start+(i+1)%n]
			area2 += int64(p1.X)*int64(p2.Y) - int64(p2.X)*int64(p1.Y)
		}

		for idx := 0; idx < n; idx++ {
			i := start + idx
			next := start + (idx+1)%n
			prev := start + (idx+n-1)%n
			p := points[i]
			pNext := points[next]
			pPrev := points[prev]

			// 1. Flat (or nearly horizontal) on-curve line segments.
			if isOnCurve(tags, i) && isOnCurve(tags, next) {
				dy := abs(pNext.Y - p.Y)
				dx := abs(pNext.X - p.X)
				if dy <= 8 && dx >= 24 {
					// Classify top vs bottom face via contour winding.
					// For CCW (area2 > 0), rightward edge is bottom, leftward is top.
					// For CW (area2 < 0), rightward edge is top, leftward is bottom.
					rightward := pNext.X > p.X
					isTop := (area2 < 0 && rightward) || (area2 > 0 && !rightward)
					features = append(features, lightFeature{
						y:      (p.Y + pNext.Y) / 2,
						weight: dx,
						kind:   lightFeatureFlat,
						isTop:  isTop,
					})
				}
			}

			// 2. Smooth / curved local Y extrema (peaks and valleys).
			if !isOnCurve(tags, i) {
				continue
			}

			// Skip points that are already endpoints of a flat horizontal segment
			// to avoid double-counting.
			if (isOnCurve(tags, next) && abs(pNext.Y-p.Y) <= 8 && abs(pNext.X-p.X) >= 24) ||
				(isOnCurve(tags, prev) && abs(pPrev.Y-p.Y) <= 8 && abs(pPrev.X-p.X) >= 24) {
				continue
			}

			prevY, prevOK := findDistinctNeighborY(points, start, n, idx, -1)
			nextY, nextOK := findDistinctNeighborY(points, start, n, idx, +1)
			if !prevOK || !nextOK {
				continue
			}

			isLocalMax := prevY < p.Y && nextY < p.Y
			isLocalMin := prevY > p.Y && nextY > p.Y
			if !isLocalMax && !isLocalMin {
				continue
			}

			// Measure horizontal tangent breadth using immediate neighbors (handles or vertices).
			dxPrev := abs(p.X - pPrev.X)
			dyPrev := abs(p.Y - pPrev.Y)
			dxNext := abs(pNext.X - p.X)
			dyNext := abs(pNext.Y - p.Y)

			hasCurvedNeighbor := !isOnCurve(tags, prev) || !isOnCurve(tags, next)
			tangentFlat := (dyPrev*2 <= dxPrev || dyPrev <= 8) && (dyNext*2 <= dxNext || dyNext <= 8)
			if !hasCurvedNeighbor && !tangentFlat {
				continue
			}

			span := dxPrev + dxNext
			if span < 16 {
				span = 16
			}
			features = append(features, lightFeature{
				y:      p.Y,
				weight: span,
				kind:   lightFeatureExtremum,
				isTop:  isLocalMax,
			})
		}

		start = end + 1
	}
	return features
}

func findDistinctNeighborY(points []api.Vector, start, n, idx, step int) (int32, bool) {
	baseY := points[start+idx].Y
	for k := 1; k < n; k++ {
		j := (idx + step*k) % n
		if j < 0 {
			j += n
		}
		y := points[start+j].Y
		if abs(y-baseY) > 2 {
			return y, true
		}
	}
	return 0, false
}

func clusterHorizontalEdges(features []lightFeature) []lightEdge {
	sort.Slice(features, func(i, j int) bool {
		return features[i].y < features[j].y
	})

	const mergeTol int32 = 20 // ~0.31px
	edges := make([]lightEdge, 0, len(features))
	for _, f := range features {
		if len(edges) > 0 {
			last := &edges[len(edges)-1]
			if abs(f.y-last.origY) <= mergeTol {
				totalW := int64(last.totalWeight) + int64(f.weight)
				if totalW > 0 {
					last.origY = int32((int64(last.origY)*int64(last.totalWeight) + int64(f.y)*int64(f.weight)) / totalW)
				}
				if f.y < last.minY {
					last.minY = f.y
				}
				if f.y > last.maxY {
					last.maxY = f.y
				}
				last.totalWeight += f.weight
				if f.kind == lightFeatureFlat {
					last.flatWeight += f.weight
				}
				last.count++
				if f.isTop {
					last.topVotes++
				} else {
					last.bottomVotes++
				}
				continue
			}
		}

		e := lightEdge{
			origY:       f.y,
			minY:        f.y,
			maxY:        f.y,
			totalWeight: f.weight,
			count:       1,
		}
		if f.kind == lightFeatureFlat {
			e.flatWeight = f.weight
		}
		if f.isTop {
			e.topVotes = 1
		} else {
			e.bottomVotes = 1
		}
		edges = append(edges, e)
	}
	return edges
}

func snapLightEdges(edges []lightEdge, stdHW26 int32) []snappedYEdge {
	return snapLightEdgesWithBlues(edges, stdHW26, nil)
}

func snapLightEdgesWithBlues(edges []lightEdge, stdHW26 int32, blueZones []LightBlueZone) []snappedYEdge {
	// 1. Blue-zone snapping: when font-level blue zones are provided, snap edges
	//    falling within each zone's capture band to the zone's fitted pixel Y.
	//    Otherwise fall back to baseline-only snapping near Y=0.
	if len(blueZones) > 0 {
		const blueFuzz int32 = 16 // 0.25px capture fuzz around [min(Ref,Shoot), max(Ref,Shoot)]
		for i := range edges {
			bestIdx := -1
			bestDist := int32(1 << 30)
			for bIdx, bz := range blueZones {
				lo, hi := bz.Ref, bz.Shoot
				if lo > hi {
					lo, hi = hi, lo
				}
				if edges[i].origY < lo-blueFuzz || edges[i].origY > hi+blueFuzz {
					continue
				}
				if bz.IsTop && edges[i].topVotes == 0 && edges[i].flatWeight == 0 {
					continue
				}
				if !bz.IsTop && edges[i].bottomVotes == 0 && edges[i].flatWeight == 0 {
					continue
				}
				dist := abs(edges[i].origY - bz.Ref)
				if dShoot := abs(edges[i].origY - bz.Shoot); dShoot < dist {
					dist = dShoot
				}
				if dist < bestDist {
					bestDist = dist
					bestIdx = bIdx
				}
			}
			if bestIdx >= 0 {
				bz := blueZones[bestIdx]
				edges[i].snappedY = bz.Fitted
				edges[i].isSnapped = true
				lo, hi := bz.Ref, bz.Shoot
				if lo > hi {
					lo, hi = hi, lo
				}
				// Suppress blue-zone overshoot when |Shoot - Ref| < 0.75px (48),
				// clamping the entire zone band [lo, hi] onto Fitted so rounded arches
				// do not protrude a few subpixels above the pixel grid.
				if hi-lo < 48 {
					if lo < edges[i].minY {
						edges[i].minY = lo
					}
					if hi > edges[i].maxY {
						edges[i].maxY = hi
					}
				}
			}
		}
	} else {
		for i := range edges {
			if edges[i].origY >= -28 && edges[i].origY <= 16 && (edges[i].flatWeight > 0 || edges[i].totalWeight >= 64) {
				edges[i].snappedY = 0
				edges[i].isSnapped = true
			}
		}
	}

	// 2. Pair opposing horizontal stem edges (bottom -> top) with flat segments
	//    and widths in [0.5px, 4.0px].
	type stemCandidate struct {
		bottomIdx int
		topIdx    int
		width     int32
		score     int32
	}
	var stems []stemCandidate
	for i := 0; i < len(edges); i++ {
		if edges[i].bottomVotes == 0 && edges[i].flatWeight == 0 {
			continue
		}
		for j := i + 1; j < len(edges); j++ {
			w := edges[j].origY - edges[i].origY
			if w < 32 {
				continue
			}
			if w > 256 {
				break
			}
			if edges[j].topVotes == 0 && edges[j].flatWeight == 0 {
				continue
			}
			if edges[i].flatWeight == 0 && edges[j].flatWeight == 0 {
				continue
			}
			score := edges[i].flatWeight + edges[j].flatWeight
			stems = append(stems, stemCandidate{
				bottomIdx: i,
				topIdx:    j,
				width:     w,
				score:     score,
			})
		}
	}

	sort.Slice(stems, func(i, j int) bool {
		if stems[i].score != stems[j].score {
			return stems[i].score > stems[j].score
		}
		return stems[i].width < stems[j].width
	})

	usedInStem := make([]bool, len(edges))
	pairedStems := 0
	for _, st := range stems {
		if usedInStem[st.bottomIdx] || usedInStem[st.topIdx] {
			continue
		}
		usedInStem[st.bottomIdx] = true
		usedInStem[st.topIdx] = true
		pairedStems++

		b := &edges[st.bottomIdx]
		t := &edges[st.topIdx]

		// FT_LOAD_TARGET_LIGHT preserves the true unrounded stem weight rather
		// than quantizing stem thickness to integer pixels (which would thin
		// 2.42px bars down to 2.00px). Anchor the better-aligned edge to the
		// integer pixel grid and place the opposing edge at anchor ± stemWidth.
		stemW := st.width
		if stdHW26 >= 32 && abs(stemW-stdHW26) <= 16 {
			stemW = stdHW26
		}
		if len(blueZones) == 0 && stemW < 64 {
			stemW = 64
		}
		if len(blueZones) > 0 && !b.isSnapped && !t.isSnapped {
			// In FreeType FT_LOAD_TARGET_LIGHT, non-blue horizontal stems are not
			// forced onto integer pixel boundaries; leave them to interpolate
			// smoothly between blue zones (or shift cleanly preserving stem width).
			continue
		}

		if b.isSnapped && !t.isSnapped {
			t.snappedY = b.snappedY + stemW
			t.isSnapped = true
		} else if t.isSnapped && !b.isSnapped {
			b.snappedY = t.snappedY - stemW
			b.isSnapped = true
		} else if !b.isSnapped && !t.isSnapped {
			// Anchor on the edge closer to an integer pixel (tie-break to bottom edge).
			bErr := abs(b.origY - round26Dot6(b.origY))
			tErr := abs(t.origY - round26Dot6(t.origY))
			if bErr <= tErr {
				b.snappedY = round26Dot6(b.origY)
				t.snappedY = b.snappedY + stemW
			} else {
				t.snappedY = round26Dot6(t.origY)
				b.snappedY = t.snappedY - stemW
			}
			b.isSnapped = true
			t.isSnapped = true
		}
	}

	// 3. When the glyph has no paired horizontal stems (e.g. purely curved or
	//    icon outlines like heart/star/circles), snap strong aligned extrema
	//    (symmetric multi-point extrema or broad smooth arcs). When paired stems
	//    already exist, leave unpaired isolated edges to piecewise Y IUP so the
	//    glyph maintains cohesive vertical proportions.
	strongCount := 0
	for i := range edges {
		if edges[i].isSnapped {
			strongCount++
		}
	}
	if pairedStems == 0 {
		for i := range edges {
			if edges[i].isSnapped {
				continue
			}
			isStrong := edges[i].flatWeight >= 48 ||
				edges[i].count >= 2 ||
				edges[i].totalWeight >= 140
			if isStrong {
				edges[i].snappedY = round26Dot6(edges[i].origY)
				edges[i].isSnapped = true
				strongCount++
			}
		}
	}

	// Fallback: if no edge qualified as strong (e.g. a small simple curved glyph),
	// snap the highest-weight edge so baseline/extrema still align cleanly.
	if strongCount == 0 {
		bestIdx := 0
		for i := 1; i < len(edges); i++ {
			if edges[i].totalWeight > edges[bestIdx].totalWeight {
				bestIdx = i
			}
		}
		edges[bestIdx].snappedY = round26Dot6(edges[bestIdx].origY)
		edges[bestIdx].isSnapped = true
	}

	// 4. Collect snapped edges in strictly ascending origY order and enforce
	//    monotonicity on snappedY so contours never fold vertically.
	snapped := make([]snappedYEdge, 0, len(edges))
	for _, e := range edges {
		if !e.isSnapped {
			continue
		}
		if len(snapped) > 0 {
			prev := snapped[len(snapped)-1]
			if e.origY <= prev.origY {
				continue
			}
			if e.snappedY < prev.snappedY {
				e.snappedY = prev.snappedY
			}
		}
		snapped = append(snapped, snappedYEdge{
			origY:    e.origY,
			minY:     e.minY,
			maxY:     e.maxY,
			snappedY: e.snappedY,
			hasBand:  e.minY < e.maxY,
		})
	}
	return snapped
}

func applyLightYInterpolation(points []api.Vector, snapped []snappedYEdge) {
	first := snapped[0]
	last := snapped[len(snapped)-1]
	firstDelta := first.snappedY - first.origY
	lastDelta := last.snappedY - last.origY

	for i := range points {
		y := points[i].Y
		if first.hasBand && y >= first.minY && y <= first.maxY {
			points[i].Y = first.snappedY
			continue
		}
		if y <= first.origY {
			if first.hasBand && first.minY < first.origY {
				points[i].Y = y + (first.snappedY - first.minY)
			} else {
				points[i].Y = y + firstDelta
			}
			continue
		}
		if last.hasBand && y >= last.minY && y <= last.maxY {
			points[i].Y = last.snappedY
			continue
		}
		if y >= last.origY {
			if last.hasBand && last.maxY > last.origY {
				points[i].Y = y + (last.snappedY - last.maxY)
			} else {
				points[i].Y = y + lastDelta
			}
			continue
		}

		// Binary search for bracketing snapped edges: snapped[lo].origY <= y <= snapped[lo+1].origY
		lo, hi := 0, len(snapped)-1
		for lo+1 < hi {
			mid := (lo + hi) >> 1
			if snapped[mid].origY <= y {
				lo = mid
			} else {
				hi = mid
			}
		}
		e1 := snapped[lo]
		e2 := snapped[lo+1]
		if e1.hasBand && y >= e1.minY && y <= e1.maxY {
			points[i].Y = e1.snappedY
			continue
		}
		if e2.hasBand && y >= e2.minY && y <= e2.maxY {
			points[i].Y = e2.snappedY
			continue
		}
		origSpan := int64(e2.origY - e1.origY)
		if origSpan <= 0 {
			points[i].Y = e1.snappedY
			continue
		}
		newSpan := int64(e2.snappedY - e1.snappedY)
		offset := int64(y - e1.origY)
		// Rounded integer interpolation in 26.6 fixed point.
		num := offset * newSpan
		var scaled int64
		if num >= 0 {
			scaled = (num + origSpan/2) / origSpan
		} else {
			scaled = -((-num + origSpan/2) / origSpan)
		}
		points[i].Y = e1.snappedY + int32(scaled)
	}
}

func mulDivRound26(a, b, c int32) int32 {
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

// adjustLightMetricsForFreeType aligns the incoming LightFontMetrics with
// FreeType's aflatin.c af_latin_metrics_scale_dim behavior: x-height scaling
// uses the x-height overshoot (shoot) with the +40 pixel-rounding bias rather
// than flat x-height with +48, and all blue zones are rescaled consistently.
func adjustLightMetricsForFreeType(metrics *LightFontMetrics) ([]LightBlueZone, int32, int32, int32) {
	if metrics == nil {
		return nil, 0, 0, 0
	}
	zones := make([]LightBlueZone, len(metrics.BlueZones))
	copy(zones, metrics.BlueZones)

	stdHW26 := metrics.StdHW26
	scaleNum := metrics.YScaleNum
	scaleDen := metrics.YScaleDen
	if scaleNum <= 0 || scaleDen <= 0 {
		return zones, stdHW26, scaleNum, scaleDen
	}

	// Locate the x-height blue zone (explicit IsXHeight flag first, then
	// fallback heuristic for callers without IsXHeight set).
	xIdx := -1
	for i, bz := range zones {
		if bz.IsXHeight && bz.Ref > 0 {
			xIdx = i
			break
		}
	}
	if xIdx < 0 {
		for i, bz := range zones {
			if bz.IsTop && bz.Fitted == scaleNum && bz.Shoot > bz.Ref && bz.Ref > 0 {
				xIdx = i
				break
			}
		}
	}
	if xIdx < 0 {
		return zones, stdHW26, scaleNum, scaleDen
	}

	bzX := zones[xIdx]
	// Recover the unadjusted flat x-height and overshoot before YScaleNum/YScaleDen.
	xRefOrig := mulDivRound26(bzX.Ref, scaleDen, scaleNum)
	xShootOrig := mulDivRound26(bzX.Shoot, scaleDen, scaleNum)
	if xShootOrig <= 0 {
		return zones, stdHW26, scaleNum, scaleDen
	}
	fittedFT := (xShootOrig + 40) &^ 63
	if fittedFT <= 0 {
		fittedFT = scaleNum
	}

	// Rescale all blue zones (and StdHW) from the caller's YScaleNum/YScaleDen
	// space into FreeType's fittedFT/xShootOrig space. When x-height overshoot
	// is >= 32 (0.5px, e.g. 48px), overshoot suppression is off, so the flat
	// x-height reference rounds independently while round edges get the +32 overshoot.
	if stdHW26 > 0 && bzX.Shoot > 0 {
		stdHW26 = mulDivRound26(stdHW26, fittedFT, bzX.Shoot)
	}
	allowXOvershoot := xShootOrig-xRefOrig >= 32
	for i := range zones {
		z := &zones[i]
		z.Ref = mulDivRound26(z.Ref, fittedFT, bzX.Shoot)
		z.Shoot = mulDivRound26(z.Shoot, fittedFT, bzX.Shoot)
		switch {
		case !z.IsTop && z.Ref == 0:
			z.Fitted = 0
		case i == xIdx && !allowXOvershoot:
			z.Fitted = fittedFT
		default:
			z.Fitted = round26Dot6(z.Ref)
		}
	}

	return zones, stdHW26, fittedFT, xShootOrig
}

type afDir int8

const (
	afDirNone  afDir = 0
	afDirRight afDir = 1
	afDirLeft  afDir = -1
	afDirUp    afDir = 2
	afDirDown  afDir = -2
)

func afComputeDir(dx, dy int32) afDir {
	if dx == 0 && dy == 0 {
		return afDirNone
	}
	adx := abs(dx)
	ady := abs(dy)
	if adx >= 12*ady {
		if dx > 0 {
			return afDirRight
		}
		return afDirLeft
	}
	if ady >= 12*adx {
		if dy > 0 {
			return afDirUp
		}
		return afDirDown
	}
	return afDirNone
}

type afLightSeg struct {
	points    []int
	dir       afDir
	isTop     bool
	isRound   bool
	pos       int32
	minX      int32
	maxX      int32
	link      int // index into segs, -1 if none
	serif     int // index into segs, -1 if none
	linkScore int64
	edgeIdx   int
}

type afLightEdge struct {
	fpos      int32 // original (pre-hinting) Y coordinate
	pos       int32 // hinted Y coordinate
	minX      int32
	maxX      int32
	dir       afDir
	isTop     bool
	isRound   bool
	isBlue    bool
	isDone    bool
	link      int // index into edges, -1 if none
	serif     int // index into edges, -1 if none
	segIdxs   []int
	flatCnt   int
	roundCnt  int
	flatSpan  int32
	roundSpan int32
}

func hintLightOutlineFreeType(points []api.Vector, tags []byte, contours []int, size int32, blueZones []LightBlueZone, stdHW26, yScaleFix int32) error {
	nPts := len(points)
	origY := make([]int32, nPts)
	for i, p := range points {
		origY[i] = p.Y
	}

	// Determine global outline winding (TrueType CW outer => totalArea2 < 0).
	var totalArea2 int64
	start := 0
	for _, end := range contours {
		if end < start || end >= nPts {
			start = end + 1
			continue
		}
		n := end - start + 1
		if n >= 3 {
			for i := 0; i < n; i++ {
				p1 := points[start+i]
				p2 := points[start+(i+1)%n]
				totalArea2 += int64(p1.X)*int64(p2.Y) - int64(p2.X)*int64(p1.Y)
			}
		}
		start = end + 1
	}
	cwOuter := totalArea2 <= 0

	// 1. Classify point directions and weak-interpolation flags.
	inDir := make([]afDir, nPts)
	outDir := make([]afDir, nPts)
	isWeak := make([]bool, nPts)

	start = 0
	for _, end := range contours {
		if end < start || end >= nPts {
			start = end + 1
			continue
		}
		n := end - start + 1
		if n < 2 {
			start = end + 1
			continue
		}
		for idx := 0; idx < n; idx++ {
			i := start + idx
			prev := start + (idx+n-1)%n
			next := start + (idx+1)%n
			dxIn := points[i].X - points[prev].X
			dyIn := points[i].Y - points[prev].Y
			dxOut := points[next].X - points[i].X
			dyOut := points[next].Y - points[i].Y
			inDir[i] = afComputeDir(dxIn, dyIn)
			outDir[i] = afComputeDir(dxOut, dyOut)

			if !isOnCurve(tags, i) {
				isWeak[i] = true
				continue
			}
			// An on-curve point is weak if its incoming and outgoing directions
			// match along a cardinal axis (not afDirNone — sharp diagonal corners
			// like the inner apex of 'A' or slash corners of '0' are strong points
			// in FreeType af_glyph_hints_reload), or if it is smooth/collinear
			// between its neighbors.
			if inDir[i] == outDir[i] && inDir[i] != afDirNone {
				isWeak[i] = true
			} else if isPointSmoothWeak(points[prev], points[i], points[next]) {
				isWeak[i] = true
			}
		}
		start = end + 1
	}

	// 2. Detect horizontal segments along each contour.
	segs := detectAFHorizontalSegments(points, tags, contours, inDir, outDir, cwOuter)
	if len(segs) == 0 {
		return nil
	}

	// 3. Link opposite-direction overlapping segments into stems and serifs.
	// Allow local horizontal stems up to maxSerifW with any positive X-overlap,
	// and allow tall vertical-span stems up to 1.0*EM (e.g. '+' and ';') only
	// when the overlapping faces have genuine width so tiny crotch notches in
	// 'g', 'b', 'p', 'm' do not form spurious long-range mutual stems.
	maxSerifW := int32(4 * 64)
	if s := size * 64 / 3; s > maxSerifW {
		maxSerifW = s
	}
	maxTallW := size * 64
	if maxTallW < maxSerifW {
		maxTallW = maxSerifW
	}
	minTallOverlap := (size * 64) / 80
	if minTallOverlap < 24 {
		minTallOverlap = 24
	}
	linkAFHorizontalSegments(segs, maxTallW, maxSerifW, minTallOverlap)

	// 4. Cluster same-direction segments into horizontal edges.
	// Estimate horizontal stem thickness from linked segments (matching
	// FreeType's stdw / 5 edge_distance_threshold so serif hairlines don't
	// collapse flat and round top zones while sans-serif arches do).
	edgeDistThresh := estimateAFEdgeDistThreshold(segs, size, maxSerifW)
	edges := computeAFHorizontalEdges(segs, edgeDistThresh)
	if len(edges) == 0 {
		return nil
	}

	// 5. Match edges to font-level blue zones.
	matchAFBlueZones(edges, blueZones, size, yScaleFix)

	// 6. Hint edges in FreeType light mode (4 passes).
	hintAFEdgesLight(edges, len(blueZones) > 0, stdHW26)

	// 7. Three-pass point alignment: edge points -> strong points -> weak points (IUP).
	touched := make([]bool, nPts)

	// Pass 7a: Edge points.
	for eIdx := range edges {
		e := &edges[eIdx]
		for _, sIdx := range e.segIdxs {
			for _, pIdx := range segs[sIdx].points {
				points[pIdx].Y = e.pos
				touched[pIdx] = true
			}
		}
	}

	// Clamp flat shoulder points lying directly inside a suppressed blue-zone
	// overshoot band when adjacent to a blue-aligned extremum on the same contour.
	if len(blueZones) > 0 {
		start = 0
		for _, end := range contours {
			if end < start || end >= nPts {
				start = end + 1
				continue
			}
			n := end - start + 1
			if n >= 3 {
				for idx := 0; idx < n; idx++ {
					i := start + idx
					if touched[i] || isWeak[i] {
						continue
					}
					prev := start + (idx+n-1)%n
					next := start + (idx+1)%n
					if !touched[prev] && !touched[next] {
						continue
					}
					for _, bz := range blueZones {
						lo, hi := bz.Ref, bz.Shoot
						if lo > hi {
							lo, hi = hi, lo
						}
						if hi-lo <= 0 || hi-lo >= 48 {
							continue
						}
						if origY[i] >= lo && origY[i] <= hi &&
							((touched[prev] && points[prev].Y == bz.Fitted) ||
								(touched[next] && points[next].Y == bz.Fitted)) {
							points[i].Y = bz.Fitted
							touched[i] = true
							break
						}
					}
				}
			}
			start = end + 1
		}
	}

	// Build sorted unique edge lookup for strong-point interpolation.
	sortedEdges := make([]afLightEdge, len(edges))
	copy(sortedEdges, edges)
	sort.SliceStable(sortedEdges, func(i, j int) bool {
		return sortedEdges[i].fpos < sortedEdges[j].fpos
	})

	// Pass 7b: Strong points (untouched non-weak points interpolated against edges).
	for i := 0; i < nPts; i++ {
		if touched[i] || isWeak[i] {
			continue
		}
		points[i].Y = interpAFEdges(origY[i], sortedEdges)
		touched[i] = true
	}

	// Pass 7c: Weak points via per-contour IUP (af_glyph_hints_align_weak_points).
	start = 0
	for _, end := range contours {
		if end < start || end >= nPts {
			start = end + 1
			continue
		}
		n := end - start + 1
		if n < 2 {
			start = end + 1
			continue
		}
		alignAFContourWeakPoints(points, origY, touched, start, n, sortedEdges)
		start = end + 1
	}

	return nil
}

func isPointSmoothWeak(prev, cur, next api.Vector) bool {
	// If cur is a strict local Y extremum (peak or valley), it is NOT weak.
	if (cur.Y > prev.Y && cur.Y > next.Y) || (cur.Y < prev.Y && cur.Y < next.Y) {
		return false
	}
	// If cur is monotonic in Y and the angle between incoming and outgoing
	// vectors is nearly straight (dot > 0 and small cross product), mark weak.
	dx1 := int64(cur.X - prev.X)
	dy1 := int64(cur.Y - prev.Y)
	dx2 := int64(next.X - cur.X)
	dy2 := int64(next.Y - cur.Y)
	if (dx1 == 0 && dy1 == 0) || (dx2 == 0 && dy2 == 0) {
		return true
	}
	dot := dx1*dx2 + dy1*dy2
	if dot <= 0 {
		return false
	}
	cross := dx1*dy2 - dy1*dx2
	if cross < 0 {
		cross = -cross
	}
	// sin(theta) < ~1/8 => smooth transition along curve/stroke.
	return cross*8 < dot
}

func detectAFHorizontalSegments(points []api.Vector, tags []byte, contours []int, inDir, outDir []afDir, cwOuter bool) []afLightSeg {
	var segs []afLightSeg
	usedInSeg := make([]bool, len(points))

	start := 0
	for _, end := range contours {
		if end < start || end >= len(points) {
			start = end + 1
			continue
		}
		n := end - start + 1
		if n < 3 {
			start = end + 1
			continue
		}

		// Find a starting index whose incoming direction differs from its outgoing
		// direction so horizontal segments wrapping across index 0 stay intact.
		firstOff := 0
		for off := 0; off < n; off++ {
			i := start + off
			if inDir[i] != outDir[i] {
				firstOff = off
				break
			}
		}

		// 1. Collect contiguous horizontal runs (dirRight or dirLeft).
		step := 0
		for step < n {
			off := (firstOff + step) % n
			i := start + off
			d := outDir[i]
			if d != afDirRight && d != afDirLeft {
				step++
				continue
			}

			// Collect all points in this horizontal run (including the terminal point).
			runPts := []int{i}
			runSteps := 0
			for runSteps < n {
				nextOff := (firstOff + step + runSteps + 1) % n
				nextIdx := start + nextOff
				runPts = append(runPts, nextIdx)
				runSteps++
				if outDir[nextIdx] != d {
					break
				}
			}

			// Compute X extent, Y position, and roundness.
			// Match FreeType af_latin_hints_compute_segments: segment pos is the
			// midpoint (minY + maxY) >> 1 across all points in the horizontal run.
			minX, maxX := points[runPts[0]].X, points[runPts[0]].X
			minY, maxY := points[runPts[0]].Y, points[runPts[0]].Y
			hasOff := false
			for _, pIdx := range runPts {
				if points[pIdx].X < minX {
					minX = points[pIdx].X
				}
				if points[pIdx].X > maxX {
					maxX = points[pIdx].X
				}
				if points[pIdx].Y < minY {
					minY = points[pIdx].Y
				}
				if points[pIdx].Y > maxY {
					maxY = points[pIdx].Y
				}
				if !isOnCurve(tags, pIdx) {
					hasOff = true
				}
			}
			// Ignore degenerate micro-segments (e.g. 2-unit flat notches in 'm')
			// unless they have off-curve handles.
			spanX := maxX - minX
			if spanX < 12 && !hasOff {
				step += runSteps
				continue
			}

			pos := (minY + maxY) >> 1

			// Determine roundness: a segment containing a genuine flat on-curve-to-
			// on-curve horizontal line is flat even if curved handles follow it
			// (matching FreeType af_latin_hints_compute_segments); otherwise it is
			// round if any point in the run or immediate outside neighbor is off-curve.
			hasFlatLine := false
			for k := 0; k+1 < len(runPts); k++ {
				if isOnCurve(tags, runPts[k]) && isOnCurve(tags, runPts[k+1]) &&
					abs(points[runPts[k+1]].X-points[runPts[k]].X) >= 12 {
					hasFlatLine = true
					break
				}
			}
			firstP := runPts[0]
			lastP := runPts[len(runPts)-1]
			prevOutIdx := start + ((firstP - start + n - 1) % n)
			nextOutIdx := start + ((lastP - start + 1) % n)
			isRound := !hasFlatLine && (hasOff || !isOnCurve(tags, prevOutIdx) || !isOnCurve(tags, nextOutIdx))

			isTop := (cwOuter && d == afDirRight) || (!cwOuter && d == afDirLeft)
			for _, pIdx := range runPts {
				usedInSeg[pIdx] = true
			}
			segs = append(segs, afLightSeg{
				points:  runPts,
				dir:     d,
				isTop:   isTop,
				isRound: isRound,
				pos:     pos,
				minX:    minX,
				maxX:    maxX,
				link:    -1,
				serif:   -1,
				edgeIdx: -1,
			})
			step += runSteps
		}

		// 2. Collect curved local Y extrema not already part of a horizontal run.
		for idx := 0; idx < n; idx++ {
			i := start + idx
			if usedInSeg[i] || !isOnCurve(tags, i) {
				continue
			}
			prev := start + (idx+n-1)%n
			next := start + (idx+1)%n
			prevY, prevOK := findDistinctNeighborY(points, start, n, idx, -1)
			nextY, nextOK := findDistinctNeighborY(points, start, n, idx, +1)
			if !prevOK || !nextOK {
				continue
			}
			isMax := prevY < points[i].Y && nextY < points[i].Y
			isMin := prevY > points[i].Y && nextY > points[i].Y
			if !isMax && !isMin {
				continue
			}
			dxPrev := abs(points[i].X - points[prev].X)
			dyPrev := abs(points[i].Y - points[prev].Y)
			dxNext := abs(points[next].X - points[i].X)
			dyNext := abs(points[next].Y - points[i].Y)
			// Only collect genuine curved extrema (at least one off-curve neighbor),
			// or broad symmetric on-curve arches; never 1-sided slanted serif peaks
			// (e.g. Merriweather b/d/h/k/l).
			if isOnCurve(tags, prev) && isOnCurve(tags, next) {
				if dxPrev < 16 || dxNext < 16 || dyPrev*3 > dxPrev || dyNext*3 > dxNext {
					continue
				}
			}
			tangentFlat := (dyPrev*2 <= dxPrev || dyPrev <= 8) && (dyNext*2 <= dxNext || dyNext <= 8)
			if !tangentFlat {
				continue
			}

			// Infer segment direction from horizontal travel across the extremum.
			dx := points[next].X - points[prev].X
			if dx == 0 {
				continue
			}
			d := afDirRight
			if dx < 0 {
				d = afDirLeft
			}
			isTop := (cwOuter && d == afDirRight) || (!cwOuter && d == afDirLeft)
			minX := points[prev].X
			maxX := points[next].X
			if minX > maxX {
				minX, maxX = maxX, minX
			}
			if points[i].X < minX {
				minX = points[i].X
			}
			if points[i].X > maxX {
				maxX = points[i].X
			}
			segs = append(segs, afLightSeg{
				points:  []int{i},
				dir:     d,
				isTop:   isTop,
				isRound: true,
				pos:     points[i].Y,
				minX:    minX,
				maxX:    maxX,
				link:    -1,
				serif:   -1,
				edgeIdx: -1,
			})
		}

		start = end + 1
	}
	return segs
}

func linkAFHorizontalSegments(segs []afLightSeg, maxStemW, maxSerifW, minTallOverlap int32) {
	n := len(segs)
	bestScore := make([]int64, n)
	for i := range bestScore {
		bestScore[i] = 1 << 60
	}

	for i := 0; i < n; i++ {
		if segs[i].isTop {
			continue
		}
		for j := 0; j < n; j++ {
			if !segs[j].isTop {
				continue
			}
			dist := segs[j].pos - segs[i].pos
			if dist <= 0 || dist > maxStemW {
				continue
			}
			// Require horizontal X-overlap between opposing faces of the stem.
			loX := segs[i].minX
			if segs[j].minX > loX {
				loX = segs[j].minX
			}
			hiX := segs[i].maxX
			if segs[j].maxX < hiX {
				hiX = segs[j].maxX
			}
			overlap := hiX - loX
			if overlap <= 0 {
				continue
			}
			if dist > maxSerifW && (overlap < minTallOverlap || dist > overlap*32) {
				continue
			}
			score := int64(dist) + (4096 / int64(overlap+1))
			if score < bestScore[i] {
				bestScore[i] = score
				segs[i].link = j
				segs[i].linkScore = score
			}
			if score < bestScore[j] {
				bestScore[j] = score
				segs[j].link = i
				segs[j].linkScore = score
			}
		}
	}

	// Distinguish mutual links (stems) from one-way links (serifs).
	// One-way links only qualify as serifs when they are within maxSerifW of
	// their base segment (a bottom notch on 'b' or 'g' 15px below the top bowl
	// is not a serif of the top bowl).
	for i := 0; i < n; i++ {
		j := segs[i].link
		if j >= 0 && segs[j].link != i {
			if abs(segs[j].pos-segs[i].pos) <= maxSerifW {
				segs[i].serif = j
			}
			segs[i].link = -1
		}
	}
}

func estimateAFEdgeDistThreshold(segs []afLightSeg, size, maxStemW int32) int32 {
	var widths []int32
	for i := range segs {
		if !segs[i].isTop && segs[i].link >= 0 {
			j := segs[i].link
			if j > i || segs[j].isTop {
				if w := segs[j].pos - segs[i].pos; w > 0 && w <= maxStemW {
					widths = append(widths, w)
				}
			}
		}
	}
	if len(widths) == 0 {
		thresh := size
		if thresh < 8 {
			thresh = 8
		}
		if thresh > 16 {
			thresh = 16
		}
		return thresh
	}
	sort.Slice(widths, func(i, j int) bool { return widths[i] < widths[j] })
	// Use median (biased toward thinner serif stems when present) / 5.
	estStdW := widths[len(widths)/2]
	if widths[0]*2 <= estStdW {
		// Thin serif hairlines present: pull threshold toward hairline scale.
		estStdW = (widths[0] + estStdW) / 2
	}
	// FreeType aflatin.c caps edge_distance_threshold at 64/4 = 16 (0.25px)
	// so flat leg tops and curved arch overshoots (e.g. 'm', 'n', 'h') remain
	// distinct edges rather than merging onto the flat segment's fpos.
	thresh := estStdW / 5
	if thresh < 5 {
		thresh = 5
	}
	if thresh > 16 {
		thresh = 16
	}
	return thresh
}

func computeAFHorizontalEdges(segs []afLightSeg, edgeDistThresh int32) []afLightEdge {
	// Sort segment indices by ascending pos while keeping track of original index.
	order := make([]int, len(segs))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		return segs[order[a]].pos < segs[order[b]].pos
	})

	var edges []afLightEdge
	for _, sIdx := range order {
		s := &segs[sIdx]
		found := -1
		bestDist := edgeDistThresh + 1
		for eIdx := range edges {
			if edges[eIdx].dir != s.dir {
				continue
			}
			d := abs(s.pos - edges[eIdx].fpos)
			if d <= edgeDistThresh && d < bestDist {
				bestDist = d
				found = eIdx
			}
		}
		span := s.maxX - s.minX
		if span < 1 {
			span = 1
		}
		if found < 0 {
			e := afLightEdge{
				fpos:    s.pos,
				pos:     s.pos,
				minX:    s.minX,
				maxX:    s.maxX,
				dir:     s.dir,
				isTop:   s.isTop,
				isRound: s.isRound,
				link:    -1,
				serif:   -1,
				segIdxs: []int{sIdx},
			}
			if s.isRound {
				e.roundCnt = 1
				e.roundSpan = span
			} else {
				e.flatCnt = 1
				e.flatSpan = span
			}
			edges = append(edges, e)
			s.edgeIdx = len(edges) - 1
		} else {
			e := &edges[found]
			e.segIdxs = append(e.segIdxs, sIdx)
			if s.minX < e.minX {
				e.minX = s.minX
			}
			if s.maxX > e.maxX {
				e.maxX = s.maxX
			}
			if !s.isRound {
				if e.flatCnt == 0 {
					e.fpos = s.pos
					e.pos = s.pos
				}
				e.flatCnt++
				e.flatSpan += span
			} else {
				e.roundCnt++
				e.roundSpan += span
			}
			e.isRound = e.roundSpan > e.flatSpan
			s.edgeIdx = found
		}
	}

	// Sort edges by ascending fpos and remap segs[i].edgeIdx.
	sort.SliceStable(edges, func(i, j int) bool {
		if edges[i].fpos != edges[j].fpos {
			return edges[i].fpos < edges[j].fpos
		}
		return !edges[i].isTop && edges[j].isTop
	})
	for eIdx := range edges {
		for _, sIdx := range edges[eIdx].segIdxs {
			segs[sIdx].edgeIdx = eIdx
		}
	}

	// Propagate segment stem/serif links to edges, preferring the lowest
	// link score (shortest stem with strong X overlap, matching FreeType
	// af_latin_hints_compute_edges) so tall vertical stems never steal an
	// edge's link from a thinner horizontal bowl/bar stem.
	for eIdx := range edges {
		e := &edges[eIdx]
		bestLink := -1
		bestLinkScore := int64(1 << 60)
		bestSerif := -1
		for _, sIdx := range e.segIdxs {
			s := &segs[sIdx]
			if s.link >= 0 {
				otherEdge := segs[s.link].edgeIdx
				if otherEdge >= 0 && otherEdge != eIdx && edges[otherEdge].isTop != e.isTop {
					if s.linkScore < bestLinkScore {
						bestLinkScore = s.linkScore
						bestLink = otherEdge
					}
				}
			}
			if s.serif >= 0 && bestSerif < 0 {
				otherEdge := segs[s.serif].edgeIdx
				if otherEdge >= 0 && otherEdge != eIdx {
					bestSerif = otherEdge
				}
			}
		}
		e.link = bestLink
		if e.link < 0 {
			e.serif = bestSerif
		}
	}

	// Ensure edge links are mutual; convert one-way links to serifs.
	for i := range edges {
		j := edges[i].link
		if j >= 0 && edges[j].link != i {
			edges[i].serif = j
			edges[i].link = -1
		}
	}

	return edges
}

func matchAFBlueZones(edges []afLightEdge, blueZones []LightBlueZone, size, yScaleFix int32) {
	if len(blueZones) == 0 {
		return
	}
	blueThresh := (size * 64) / 40
	if blueThresh < 10 {
		blueThresh = 10
	}
	if blueThresh > 32 {
		blueThresh = 32
	}

	// When yScaleFix >= 1.0 (1<<16), converting edge.fpos back to FUnits is
	// injective, so we can evaluate FreeType's exact FT_MulFix(|edgeFU-blueFU|, scale)
	// without double-rounding 26.6 subtraction error at the 32-unit boundary
	// (e.g. OpenSans 48px i/j vs JetBrainsMono 34px '+').
	mulFix16 := func(v, scale int32) int32 {
		p := int64(v) * int64(scale)
		if p >= 0 {
			return int32((p + 0x8000) >> 16)
		}
		return -int32((-p + 0x8000) >> 16)
	}

	for i := range edges {
		e := &edges[i]
		// Match FreeType af_latin_hints_compute_blue_edges strict `< blue_threshold`.
		bestDist := blueThresh
		bestFound := false
		var bestPos int32
		var edgeFU int32
		hasEdgeFU := yScaleFix >= 65536
		if hasEdgeFU {
			edgeFU = mulDivRound26(e.fpos, 65536, yScaleFix)
		}
		for _, bz := range blueZones {
			if bz.IsTop != e.isTop {
				continue
			}
			// Match FreeType af_latin_metrics_scale_dim AF_LATIN_BLUE_ACTIVE:
			// a blue zone is disabled once its scaled overshoot exceeds 3/4 px (48).
			// When HasShootFitted is set, sfnt already checked MulFix(|shoot-ref|, scale) <= 48.
			overshoot := bz.Shoot - bz.Ref
			if !bz.HasShootFitted && abs(overshoot) > 48 {
				continue
			}
			// Match FreeType af_latin_hints_compute_blue_edges:
			// Compare distance to blue.ref for all edges; for round edges also
			// compare distance to blue.shoot so a round edge below ref (like '0'
			// in SourceCodePro) snaps to ref.fit rather than shoot.fit, and
			// separate cap/small baselines resolve cleanly by proximity.
			var distRef int32
			if hasEdgeFU && bz.HasShootFitted {
				distRef = mulFix16(abs(edgeFU-bz.RefFU), yScaleFix)
			} else {
				distRef = abs(e.fpos - bz.Ref)
			}
			if distRef < bestDist {
				bestDist = distRef
				bestPos = bz.Fitted
				bestFound = true
			}
			if e.isRound && bz.Shoot != bz.Ref {
				var distShoot int32
				if hasEdgeFU && bz.HasShootFitted {
					distShoot = mulFix16(abs(edgeFU-bz.ShootFU), yScaleFix)
				} else {
					distShoot = abs(e.fpos - bz.Shoot)
				}
				if distShoot < bestDist {
					bestDist = distShoot
					if bz.HasShootFitted {
						bestPos = bz.ShootFitted
					} else if abs(overshoot) >= 32 {
						var halfDelta int32
						if overshoot >= 0 {
							halfDelta = (overshoot + 16) &^ 31
						} else {
							halfDelta = -((-overshoot + 16) &^ 31)
						}
						bestPos = bz.Fitted + halfDelta
					} else {
						bestPos = bz.Fitted
					}
					bestFound = true
				}
			}
		}
		if bestFound {
			e.pos = bestPos
			e.isBlue = true
			e.isDone = true
		}
	}
}

func hintAFEdgesLight(edges []afLightEdge, hasBlueZones bool, stdHW26 int32) {
	n := len(edges)
	if n == 0 {
		return
	}

	// Pass 1: Blue edges are already marked done. When no blue zones are
	// supplied (e.g. .notdef), anchor a bottom edge near Y=0 onto baseline 0.
	if !hasBlueZones {
		for i := range edges {
			if !edges[i].isTop && edges[i].fpos >= -20 && edges[i].fpos <= 16 {
				edges[i].pos = 0
				edges[i].isDone = true
			}
		}
	}

	// Pass 2: Hint linked stem pairs (bottom -> top) in ascending order.
	// In FreeType aflatin.c af_latin_hint_edges, Pass 1 aligns blue edges and
	// initializes anchor to the first blue edge before Pass 2 runs; anchor is
	// never overwritten by subsequent edges.
	anchorIdx := -1
	if hasBlueZones {
		for i := 0; i < n; i++ {
			if edges[i].isDone {
				anchorIdx = i
				break
			}
		}
	}

	for i := 0; i < n; i++ {
		b := &edges[i]
		if b.isTop || b.link < 0 {
			if b.isDone && anchorIdx < 0 && hasBlueZones {
				anchorIdx = i
			}
			continue
		}
		tIdx := b.link
		if tIdx <= i || tIdx >= n {
			continue
		}
		t := &edges[tIdx]
		orgLen := t.fpos - b.fpos
		if orgLen <= 0 {
			continue
		}
		curLen := orgLen

		// Check whether there is a previous done top edge overlapping in X
		// below this stem (for 1-pixel white-space separation, e.g. 'i' dot
		// above 'i' stem).
		hasPrevTop := false
		var prevTopPos, prevTopFpos int32
		for k := i - 1; k >= 0; k-- {
			if !edges[k].isDone || !edges[k].isTop {
				continue
			}
			// Check X overlap between previous top edge and this bottom edge.
			loX := edges[k].minX
			if b.minX > loX {
				loX = b.minX
			}
			hiX := edges[k].maxX
			if b.maxX < hiX {
				hiX = b.maxX
			}
			if hiX > loX {
				hasPrevTop = true
				prevTopPos = edges[k].pos
				prevTopFpos = edges[k].fpos
				break
			}
		}

		switch {
		case b.isDone && t.isDone:
			// Both edges blue-aligned; keep both.
		case b.isDone && !t.isDone:
			t.pos = b.pos + curLen
			t.isDone = true
		case !b.isDone && t.isDone:
			b.pos = t.pos - curLen
			b.isDone = true
			// Enforce 1-pixel gap above previous overlapping top edge (e.g. 'i' dot).
			if hasPrevTop && b.fpos-prevTopFpos >= 32 && b.pos < prevTopPos+64 {
				shift := (prevTopPos + 64) - b.pos
				b.pos += shift
				t.pos += shift
			}
		default:
			// Neither edge is aligned: position using FreeType's light-mode
			// stem alignment rules (aflatin.c af_latin_hint_edges).
			orgPos := b.fpos
			if anchorIdx >= 0 && hasBlueZones {
				orgPos = edges[anchorIdx].pos + (b.fpos - edges[anchorIdx].fpos)
			}
			if curLen < 96 {
				var uOff, dOff int32
				if curLen <= 64 {
					uOff, dOff = 32, 32
				} else {
					uOff, dOff = 38, 26
				}
				orgCenter := orgPos + (orgLen >> 1)
				curPos1 := round26Dot6(orgCenter)
				err1 := abs(orgCenter - (curPos1 - uOff))
				err2 := abs(orgCenter - (curPos1 + dOff))
				if err1 < err2 {
					curPos1 -= uOff
				} else {
					curPos1 += dOff
				}
				b.pos = curPos1 - curLen/2
				t.pos = b.pos + curLen
			} else {
				pos1 := round26Dot6(orgPos)
				delta1 := abs(pos1 - orgPos)
				pos2 := round26Dot6(orgPos+orgLen) - curLen
				delta2 := abs(pos2 - orgPos)
				if anchorIdx < 0 && hasBlueZones {
					b.pos = pos1
				} else if delta1 < delta2 {
					b.pos = pos1
				} else {
					b.pos = pos2
				}
				t.pos = b.pos + curLen
			}
			// Enforce 1-pixel white-space separation above a previous done top edge
			// (e.g. upper bowl of 'g' sitting above lower loop) just like FreeType's
			// aflatin.c af_latin_hint_edges.
			if hasPrevTop && b.fpos-prevTopFpos >= 32 && b.pos < prevTopPos+64 {
				shift := (prevTopPos + 64) - b.pos
				b.pos += shift
				t.pos += shift
			}
			b.isDone = true
			t.isDone = true
		}

		if anchorIdx < 0 && hasBlueZones {
			anchorIdx = i
		}
	}

	// Pass 3: Align serif edges relative to their base edge.
	for i := range edges {
		e := &edges[i]
		if e.isDone || e.serif < 0 || e.serif >= n {
			continue
		}
		base := &edges[e.serif]
		if !base.isDone {
			continue
		}
		e.pos = base.pos + (e.fpos - base.fpos)
		e.isDone = true
	}

	// Pass 4: Align any remaining standalone edges by interpolating between
	// bracketing done edges (or shifting from the nearest done edge).
	for i := range edges {
		if edges[i].isDone {
			continue
		}
		before := -1
		after := -1
		for k := i - 1; k >= 0; k-- {
			if edges[k].isDone {
				before = k
				break
			}
		}
		for k := i + 1; k < n; k++ {
			if edges[k].isDone {
				after = k
				break
			}
		}
		switch {
		case before >= 0 && after >= 0:
			e1, e2 := edges[before], edges[after]
			if e2.fpos > e1.fpos {
				edges[i].pos = e1.pos + mulDivRound26(edges[i].fpos-e1.fpos, e2.pos-e1.pos, e2.fpos-e1.fpos)
			} else {
				edges[i].pos = e1.pos
			}
		case before >= 0:
			edges[i].pos = edges[before].pos + (edges[i].fpos - edges[before].fpos)
		case after >= 0:
			edges[i].pos = edges[after].pos + (edges[i].fpos - edges[after].fpos)
		default:
			edges[i].pos = round26Dot6(edges[i].fpos)
		}
		edges[i].isDone = true
	}
}

func interpAFEdges(y int32, edges []afLightEdge) int32 {
	if len(edges) == 0 {
		return y
	}
	first := edges[0]
	if y <= first.fpos {
		return first.pos + (y - first.fpos)
	}
	last := edges[len(edges)-1]
	if y >= last.fpos {
		return last.pos + (y - last.fpos)
	}
	lo, hi := 0, len(edges)-1
	for lo+1 < hi {
		mid := (lo + hi) >> 1
		if edges[mid].fpos <= y {
			lo = mid
		} else {
			hi = mid
		}
	}
	e1 := edges[lo]
	e2 := edges[lo+1]
	if e2.fpos <= e1.fpos {
		return e1.pos
	}
	return e1.pos + mulDivRound26(y-e1.fpos, e2.pos-e1.pos, e2.fpos-e1.fpos)
}

func alignAFContourWeakPoints(points []api.Vector, origY []int32, touched []bool, start, n int, sortedEdges []afLightEdge) {
	firstTouched := -1
	for off := 0; off < n; off++ {
		if touched[start+off] {
			firstTouched = off
			break
		}
	}
	if firstTouched < 0 {
		// No touched points on this contour: fall back to global edge interpolation.
		for off := 0; off < n; off++ {
			idx := start + off
			points[idx].Y = interpAFEdges(origY[idx], sortedEdges)
		}
		return
	}

	// Collect all touched offsets on this contour starting from firstTouched.
	var touchedOffs []int
	for k := 0; k < n; k++ {
		off := (firstTouched + k) % n
		if touched[start+off] {
			touchedOffs = append(touchedOffs, off)
		}
	}

	if len(touchedOffs) == 1 {
		ref := start + touchedOffs[0]
		delta := points[ref].Y - origY[ref]
		for off := 0; off < n; off++ {
			idx := start + off
			if !touched[idx] {
				points[idx].Y = origY[idx] + delta
			}
		}
		return
	}

	for ti := 0; ti < len(touchedOffs); ti++ {
		off1 := touchedOffs[ti]
		off2 := touchedOffs[(ti+1)%len(touchedOffs)]
		p1 := start + off1
		p2 := start + off2

		org1, cur1 := origY[p1], points[p1].Y
		org2, cur2 := origY[p2], points[p2].Y
		if org1 > org2 {
			org1, org2 = org2, org1
			cur1, cur2 = cur2, cur1
		}
		delta1 := cur1 - org1
		delta2 := cur2 - org2

		curOff := (off1 + 1) % n
		for curOff != off2 {
			idx := start + curOff
			if !touched[idx] {
				y := origY[idx]
				switch {
				case y <= org1:
					points[idx].Y = y + delta1
				case y >= org2:
					points[idx].Y = y + delta2
				case org2 > org1:
					points[idx].Y = cur1 + mulDivRound26(y-org1, cur2-cur1, org2-org1)
				default:
					points[idx].Y = cur1
				}
			}
			curOff = (curOff + 1) % n
		}
	}
}
