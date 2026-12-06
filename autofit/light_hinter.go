package autofit

import (
	"sort"

	"github.com/dh-kam/freetype-go/api"
)

const maxAFSegments = 1000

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
	IsNeutral      bool  // true for neutral blue zones (e.g. Arabic tatweel join)
	IsXHeight      bool  // true for the Latin x-height adjustment zone
}

// LightFontMetrics provides optional font-level vertical metrics (blue zones and
// x-height Y-scale adjustment) for FreeType FT_LOAD_TARGET_LIGHT parity.
type LightFontMetrics struct {
	BlueZones      []LightBlueZone
	StdHW26        int32
	StdHWFU        int32 // optional unscaled standard horizontal stem width in FUnits (axis->standard_width)
	MaxHWFU        int32 // optional largest quantized horizontal stem width in FUnits (widths[width_count-1].org); 0 if width_count==0
	HasMaxHWFU     bool  // true when MaxHWFU was computed by ComputeStandardHorzWidthsFU (distinguishes width_count==0 from unset)
	UnitsPerEm     int32 // optional font unitsPerEm (for AF_LATIN_CONSTANT)
	XScaleFix      int32 // optional 16.16 fixed-point x_scale (FUnits -> 26.6)
	YScaleNum      int32
	YScaleDen      int32
	YScaleFix      int32        // optional 16.16 fixed-point adjusted y_scale (FUnits -> 26.6)
	PreScaledY     bool         // true when outline Y and BlueZones are already scaled at FreeType's adjusted y_scale
	UseLatinStyle  bool         // true to run the Latin-style hinter even when BlueZones is empty (e.g. AF_NONBASE or all zones inactive at large ppem)
	DisableHinting bool         // true for AF_STYLE_NONE_DFLT (af_dummy: scale only, no hinting movement)
	OrigFU         []api.Vector // optional unscaled FUnit coordinates parallel to outline points
}

// HintWithMetrics applies Y-axis-only light hinting using optional font-level
// blue zones and vertical scale adjustment, matching FreeType's aflatin.c /
// afhints.c FT_LOAD_TARGET_LIGHT pipeline. Horizontal (X-axis) coordinates are
// never modified.
func (h *LightHinter) HintWithMetrics(outline api.Outline, size int32, metrics *LightFontMetrics) error {
	if outline == nil || size < 6 {
		return nil
	}
	if metrics != nil && metrics.DisableHinting {
		return nil
	}
	points := outline.GetPoints()
	tags := outline.GetTags()
	contours := outline.GetContours()
	if len(points) == 0 || len(contours) == 0 {
		return nil
	}

	var blueZones []LightBlueZone
	var stdHW26, stdHWFU, maxHWFU, upm, xScaleFix, yScaleFix int32
	var hasMaxHWFU bool
	var origFU []api.Vector
	if metrics != nil {
		origFU = metrics.OrigFU
		upm = metrics.UnitsPerEm
		stdHWFU = metrics.StdHWFU
		maxHWFU = metrics.MaxHWFU
		hasMaxHWFU = metrics.HasMaxHWFU
		xScaleFix = metrics.XScaleFix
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

	useLatinStyle := len(blueZones) > 0 || (metrics != nil && metrics.UseLatinStyle)
	if !useLatinStyle {
		return hintAFCJKOutlineLight(points, tags, contours, size, origFU, upm, xScaleFix, yScaleFix)
	}
	if !hasMaxHWFU {
		maxHWFU = stdHWFU
	}
	return hintLightOutlineFreeType(points, tags, contours, size, blueZones, stdHW26, stdHWFU, maxHWFU, upm, yScaleFix, origFU, true)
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

// roundHalf26Dot6 rounds to the nearest half-pixel (32-unit) grid point.
func roundHalf26Dot6(v int32) int32 {
	return (v + 16) &^ 31
}

func detectHorizontalFeatures(points []api.Vector, tags []byte, contours []int) []lightFeature {
	var features []lightFeature
	start := 0
	for _, end := range contours {
		if end < start || end >= len(points) {
			if end >= 0 && end < len(points) {
				start = end + 1
			}
			continue
		}
		n := end - start + 1
		if n < 3 {
			start = end + 1
			continue
		}

		// Compute signed area (shoelace) of contour to classify top vs bottom
		// horizontal edges consistently regardless of CW/CCW winding.
		yFinder := newContourYNeighborFinder(points, start, n)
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

			prevY, prevOK := yFinder.find(idx, -1)
			nextY, nextOK := yFinder.find(idx, +1)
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
	baseY := int64(points[start+idx].Y)
	for k := 1; k < n; k++ {
		j := (idx + step*k) % n
		if j < 0 {
			j += n
		}
		y := points[start+j].Y
		d := int64(y) - baseY
		if d < -2 || d > 2 {
			return y, true
		}
	}
	return 0, false
}

type contourYNeighborFinder struct {
	points      []api.Vector
	start       int
	n           int
	hasDistinct bool
	segMin      []int32
	segMax      []int32
}

func newContourYNeighborFinder(points []api.Vector, start, n int) contourYNeighborFinder {
	f := contourYNeighborFinder{
		points: points,
		start:  start,
		n:      n,
	}
	if n < 2 {
		return f
	}
	minY, maxY := points[start].Y, points[start].Y
	for i := 1; i < n; i++ {
		y := points[start+i].Y
		if y < minY {
			minY = y
		}
		if y > maxY {
			maxY = y
		}
	}
	if int64(maxY)-int64(minY) <= 2 {
		return f
	}
	f.hasDistinct = true
	if n > 64 {
		f.segMin = make([]int32, 4*n)
		f.segMax = make([]int32, 4*n)
		f.build(1, 0, n-1)
	}
	return f
}

func (f *contourYNeighborFinder) build(node, l, r int) {
	if l == r {
		y := f.points[f.start+l].Y
		f.segMin[node] = y
		f.segMax[node] = y
		return
	}
	mid := (l + r) >> 1
	left, right := node<<1, (node<<1)|1
	f.build(left, l, mid)
	f.build(right, mid+1, r)
	lo := f.segMin[left]
	if f.segMin[right] < lo {
		lo = f.segMin[right]
	}
	hi := f.segMax[left]
	if f.segMax[right] > hi {
		hi = f.segMax[right]
	}
	f.segMin[node] = lo
	f.segMax[node] = hi
}

func (f *contourYNeighborFinder) queryFirst(node, l, r, ql, qr int, loVal, hiVal int64) (int32, bool) {
	if ql > r || qr < l {
		return 0, false
	}
	if int64(f.segMin[node]) >= loVal && int64(f.segMax[node]) <= hiVal {
		return 0, false
	}
	if l == r {
		return f.points[f.start+l].Y, true
	}
	mid := (l + r) >> 1
	if y, ok := f.queryFirst(node<<1, l, mid, ql, qr, loVal, hiVal); ok {
		return y, true
	}
	return f.queryFirst((node<<1)|1, mid+1, r, ql, qr, loVal, hiVal)
}

func (f *contourYNeighborFinder) queryLast(node, l, r, ql, qr int, loVal, hiVal int64) (int32, bool) {
	if ql > r || qr < l {
		return 0, false
	}
	if int64(f.segMin[node]) >= loVal && int64(f.segMax[node]) <= hiVal {
		return 0, false
	}
	if l == r {
		return f.points[f.start+l].Y, true
	}
	mid := (l + r) >> 1
	if y, ok := f.queryLast((node<<1)|1, mid+1, r, ql, qr, loVal, hiVal); ok {
		return y, true
	}
	return f.queryLast(node<<1, l, mid, ql, qr, loVal, hiVal)
}

func (f *contourYNeighborFinder) find(idx, step int) (int32, bool) {
	if !f.hasDistinct {
		return 0, false
	}
	if f.segMin == nil {
		return findDistinctNeighborY(f.points, f.start, f.n, idx, step)
	}
	baseY := int64(f.points[f.start+idx].Y)
	loVal := baseY - 2
	hiVal := baseY + 2
	if step > 0 {
		if idx+1 < f.n {
			if y, ok := f.queryFirst(1, 0, f.n-1, idx+1, f.n-1, loVal, hiVal); ok {
				return y, true
			}
		}
		if idx > 0 {
			return f.queryFirst(1, 0, f.n-1, 0, idx-1, loVal, hiVal)
		}
		return 0, false
	}
	if idx > 0 {
		if y, ok := f.queryLast(1, 0, f.n-1, 0, idx-1, loVal, hiVal); ok {
			return y, true
		}
	}
	if idx+1 < f.n {
		return f.queryLast(1, 0, f.n-1, idx+1, f.n-1, loVal, hiVal)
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
	if len(edges) > maxAFSegments {
		return nil
	}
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
	// Match FreeType afhints.c af_direction_compute:
	// "value 14 is heuristic, corresponding to approx. 4.1 degrees".
	if adx > 14*ady {
		if dx > 0 {
			return afDirRight
		}
		return afDirLeft
	}
	if ady > 14*adx {
		if dy > 0 {
			return afDirUp
		}
		return afDirDown
	}
	return afDirNone
}

func afDivFix16(a, b int32) int32 {
	if a == 0 || b == 0 {
		return 0
	}
	neg := (a < 0) != (b < 0)
	ua := int64(a)
	if ua < 0 {
		ua = -ua
	}
	ub := int64(b)
	if ub < 0 {
		ub = -ub
	}
	q := ((ua << 16) + (ub >> 1)) / ub
	if neg {
		return -int32(q)
	}
	return int32(q)
}

func afMulFix16(v, scale int32) int32 {
	p := int64(v) * int64(scale)
	if p >= 0 {
		return int32((p + 0x8000) >> 16)
	}
	return -int32((-p + 0x8000) >> 16)
}

type afLightSeg struct {
	points    []int
	firstPt   int // start point index on contour (for FU mode)
	lastPt    int // end point index on contour (for FU mode)
	contStart int // contour start index (for FU mode)
	contN     int // contour length (for FU mode)
	dir       afDir
	isTop     bool
	isRound   bool
	pos       int32 // scaled 26.6 position (opos)
	posFU     int32 // unscaled FUnit position when useFU is true
	deltaFU   int32 // (maxPos - minPos) >> 1 in FUnits
	heightFU  int32 // segment height in FUnits (with neighbor extension)
	minX      int32 // orthogonal min (FUnits when useFU, else 26.6)
	maxX      int32 // orthogonal max (FUnits when useFU, else 26.6)
	link      int   // index into segs, -1 if none
	serif     int   // index into segs, -1 if none
	linkScore int64
	edgeIdx   int
}

type afLightEdge struct {
	fpos      int32 // original (pre-hinting) scaled 26.6 coordinate (opos)
	fposFU    int32 // original unscaled FUnit coordinate (fpos) when useFU
	pos       int32 // hinted 26.6 Y coordinate
	blueFit   int32 // fitted blue zone position when isBlue is true
	scale     int32 // cached 16.16 interpolation scale for alignStrongPointsFU
	minX      int32
	maxX      int32
	dir       afDir
	isTop     bool
	isRound   bool
	isBlue    bool
	isNeutral bool
	isDone    bool
	link      int // index into edges, -1 if none
	serif     int // index into edges, -1 if none
	segIdxs   []int
	flatCnt   int
	roundCnt  int
	flatSpan  int32
	roundSpan int32
}

// ComputeStandardHorzWidthsFU implements FreeType's aflatin.c
// af_latin_metrics_init_widths for AF_DIMENSION_VERT (horizontal stems) on a
// standard reference glyph outline (e.g. 'o'/'O'/'0' for Latin, 'ل'/'ح'/'ـ' for
// Arabic, 'ם' for Hebrew) in unscaled FUnits.
// Returns (standardWidthFU, maxWidthFU), where maxWidthFU is 0 if no stems were
// found (matching FreeType's width_count == 0 -> max_width = 0).
func ComputeStandardHorzWidthsFU(points []api.Vector, tags []byte, contours []int, upm int32) (stdHW int32, maxHW int32) {
	fallback := (50 * upm) / 2048
	nPts := len(points)
	if nPts == 0 || len(contours) == 0 || upm <= 0 {
		return fallback, 0
	}
	cwOuter := afOutlineIsCW(points, contours)
	majorDir := afDirLeft
	if !cwOuter {
		majorDir = afDirRight
	}
	inDir, outDir, _ := afReloadPointsFU(points, tags, contours, upm)
	segs := detectAFHorizontalSegmentsFU(points, tags, contours, inDir, outDir, majorDir, upm, 0x10000)
	if len(segs) == 0 {
		return fallback, 0
	}
	linkAFHorizontalSegmentsFU(segs, upm, 0, majorDir)

	const afLatinMaxWidths = 16
	var widths [afLatinMaxWidths]int32
	numWidths := 0
	for i := range segs {
		link := segs[i].link
		if link > i && segs[link].link == i {
			dist := abs(segs[i].posFU - segs[link].posFU)
			if numWidths < afLatinMaxWidths {
				widths[numWidths] = dist
				numWidths++
			}
		}
	}
	if numWidths == 0 {
		return fallback, 0
	}
	quantized := afSortAndQuantizeWidths(widths[:numWidths], upm/100)
	if len(quantized) == 0 {
		return fallback, 0
	}
	return quantized[0], quantized[len(quantized)-1]
}

// afSortAndQuantizeWidths matches FreeType's src/autofit/afhints.c
// af_sort_and_quantize_widths verbatim.
func afSortAndQuantizeWidths(table []int32, threshold int32) []int32 {
	count := len(table)
	if count <= 1 {
		return table
	}
	for i := 1; i < count; i++ {
		for j := i; j > 0; j-- {
			if table[j] >= table[j-1] {
				break
			}
			table[j], table[j-1] = table[j-1], table[j]
		}
	}
	curIdx := 0
	curVal := table[curIdx]
	for i := 1; i < count; i++ {
		if table[i]-curVal > threshold || i == count-1 {
			var sum int64
			if table[i]-curVal <= threshold && i == count-1 {
				i++
			}
			j := curIdx
			for ; j < i; j++ {
				sum += int64(table[j])
				table[j] = 0
			}
			// Intentional verbatim match of FreeType src/autofit/afhints.c
			// af_sort_and_quantize_widths (sum / j and cur_idx = i + 1) to
			// preserve bit-exact FreeType/Chrome Canvas2D stem width parity.
			table[curIdx] = int32(sum / int64(j))
			if i < count-1 {
				curIdx = i + 1
				curVal = table[curIdx]
			}
		}
	}
	outIdx := 1
	for i := 1; i < count; i++ {
		if table[i] != 0 {
			table[outIdx] = table[i]
			outIdx++
		}
	}
	return table[:outIdx]
}

func afOutlineIsCW(points []api.Vector, contours []int) bool {
	nPts := len(points)
	var totalArea2 int64
	start := 0
	for _, end := range contours {
		if end < start || end >= nPts {
			if end >= 0 && end < nPts {
				start = end + 1
			}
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
	return totalArea2 <= 0
}

// afReloadPointsFU implements FreeType's src/autofit/afhints.c
// af_glyph_hints_reload direction computation, near-point grouping,
// quadrant simplification, and weak-point classification in unscaled FUnits.
func afReloadPointsFU(points []api.Vector, tags []byte, contours []int, upm int32) (inDir, outDir []afDir, isWeak []bool) {
	nPts := len(points)
	inDir = make([]afDir, nPts)
	outDir = make([]afDir, nPts)
	isWeak = make([]bool, nPts)
	u := make([]int, nPts)
	v := make([]int, nPts)

	nearLimit := (20 * upm) / 2048
	nearLimit2 := 2*nearLimit - 1

	start := 0
	for _, end := range contours {
		if end < start || end >= nPts {
			if end >= 0 && end < nPts {
				start = end + 1
			}
			continue
		}
		n := end - start + 1
		if n < 1 {
			start = end + 1
			continue
		}
		if n == 1 {
			if nearLimit > 0 {
				isWeak[start] = true
			}
			start = end + 1
			continue
		}
		prevOf := func(idx int) int {
			if idx > start {
				return idx - 1
			}
			return end
		}
		nextOf := func(idx int) int {
			if idx < end {
				return idx + 1
			}
			return start
		}

		// Go backwards from contour[0] to find the first non-near point.
		first := start
		pt := first
		prev := prevOf(first)
		for prev != first {
			outX := points[pt].X - points[prev].X
			outY := points[pt].Y - points[prev].Y
			if abs(outX)+abs(outY) >= nearLimit2 {
				break
			}
			pt = prev
			prev = prevOf(prev)
		}
		first = pt

		curr := first
		u[curr] = first - curr
		v[first] = -u[curr]

		var outX, outY int32
		next := first
		for {
			pt = next
			next = nextOf(pt)
			outX += points[next].X - points[pt].X
			outY += points[next].Y - points[pt].Y

			if abs(outX)+abs(outY) < nearLimit {
				isWeak[next] = true
				if next == first {
					break
				}
				continue
			}

			u[curr] = next - curr
			v[next] = -u[curr]
			d := afComputeDir(outX, outY)

			outDir[curr] = d
			for curr = nextOf(curr); curr != next; curr = nextOf(curr) {
				inDir[curr] = d
				outDir[curr] = d
			}
			inDir[next] = d

			u[curr] = first - curr
			v[first] = -u[curr]
			outX = 0
			outY = 0

			if next == first {
				break
			}
		}

		start = end + 1
	}

	// Quadrant simplification pass (afhints.c:1189-1223).
	for i := 0; i < nPts; i++ {
		if isWeak[i] {
			continue
		}
		if inDir[i] == afDirNone && outDir[i] == afDirNone {
			nextU := i + u[i]
			prevV := i + v[i]
			inX := points[i].X - points[prevV].X
			inY := points[i].Y - points[prevV].Y
			outX := points[nextU].X - points[i].X
			outY := points[nextU].Y - points[i].Y
			if (inX^outX) >= 0 && (inY^outY) >= 0 {
				isWeak[i] = true
				u[prevV] = nextU - prevV
				v[nextU] = -u[prevV]
			}
		}
	}

	// Remaining weak points pass (afhints.c:1231-1277).
	for i := 0; i < nPts; i++ {
		if isWeak[i] {
			continue
		}
		if !isOnCurve(tags, i) {
			isWeak[i] = true
		} else if outDir[i] == inDir[i] {
			if outDir[i] != afDirNone {
				isWeak[i] = true
			} else {
				nextU := i + u[i]
				prevV := i + v[i]
				if ftCornerIsFlat(
					points[i].X-points[prevV].X,
					points[i].Y-points[prevV].Y,
					points[nextU].X-points[i].X,
					points[nextU].Y-points[i].Y,
				) {
					u[prevV] = nextU - prevV
					v[nextU] = -u[prevV]
					isWeak[i] = true
				}
			}
		} else if inDir[i] == -outDir[i] {
			isWeak[i] = true
		}
	}

	return inDir, outDir, isWeak
}

func hintLightOutlineFreeType(points []api.Vector, tags []byte, contours []int, size int32, blueZones []LightBlueZone, stdHW26, stdHWFU, maxHWFU, upm, yScaleFix int32, origFU []api.Vector, useLatinAnchor bool) error {
	nPts := len(points)
	origY := make([]int32, nPts)
	for i, p := range points {
		origY[i] = p.Y
	}
	useFU := len(origFU) == nPts && upm > 0 && yScaleFix > 0
	if useFU {
		return hintLightOutlineFreeTypeFU(points, origY, origFU, tags, contours, blueZones, stdHWFU, maxHWFU, upm, yScaleFix)
	}
	geomPts := points

	// Determine global outline winding (TrueType CW outer => totalArea2 < 0).
	cwOuter := afOutlineIsCW(geomPts, contours)
	start := 0

	// 1. Classify point directions (with FreeType afhints.c AF_FLAG_NEAR) and
	// weak-interpolation flags.
	inDir := make([]afDir, nPts)
	outDir := make([]afDir, nPts)
	isWeak := make([]bool, nPts)
	// FreeType afhints.c af_glyph_hints_reload: near_limit = 20 * upm / 2048,
	// tested with Manhattan distance |dx| + |dy| <= near_limit in FUnits.
	var nearLimit int32
	if useFU {
		nearLimit = (20 * upm) / 2048
	} else {
		nearLimit = (size * 5) / 8
	}
	isNearDist := func(a, b int) bool {
		return abs(geomPts[b].X-geomPts[a].X)+abs(geomPts[b].Y-geomPts[a].Y) < nearLimit
	}

	start = 0
	for _, end := range contours {
		if end < start || end >= nPts {
			if end >= 0 && end < nPts {
				start = end + 1
			}
			continue
		}
		n := end - start + 1
		if n < 2 {
			start = end + 1
			continue
		}

		// Find a starting point whose incoming edge is NOT near, so near chains
		// wrapping around contour index 0 are grouped identically to FreeType.
		firstOff := -1
		for off := 0; off < n; off++ {
			prev := start + (off+n-1)%n
			curr := start + off
			if !isNearDist(prev, curr) {
				firstOff = off
				break
			}
		}

		inVecX := make([]int32, n)
		inVecY := make([]int32, n)
		outVecX := make([]int32, n)
		outVecY := make([]int32, n)
		nearSkipped := make([]bool, n)

		if firstOff < 0 {
			// Entire contour is within nearLimit: fall back to direct neighbor vectors.
			for off := 0; off < n; off++ {
				i := start + off
				prev := start + (off+n-1)%n
				next := start + (off+1)%n
				dxIn := geomPts[i].X - geomPts[prev].X
				dyIn := geomPts[i].Y - geomPts[prev].Y
				dxOut := geomPts[next].X - geomPts[i].X
				dyOut := geomPts[next].Y - geomPts[i].Y
				inDir[i] = afComputeDir(dxIn, dyIn)
				outDir[i] = afComputeDir(dxOut, dyOut)
				inVecX[off], inVecY[off] = dxIn, dyIn
				outVecX[off], outVecY[off] = dxOut, dyOut
			}
		} else {
			// Walk non-near anchors around the contour: any run of points within
			// nearLimit of the anchor shares the direction from anchor to the first
			// non-near successor (matching FreeType afhints.c AF_FLAG_NEAR).
			step := 0
			for step < n {
				curOff := (firstOff + step) % n
				curIdx := start + curOff
				advance := 1
				for step+advance < n {
					candOff := (firstOff + step + advance) % n
					if !isNearDist(curIdx, start+candOff) {
						break
					}
					nearSkipped[candOff] = true
					advance++
				}
				nextOff := (firstOff + step + advance) % n
				nextIdx := start + nextOff
				dx := geomPts[nextIdx].X - geomPts[curIdx].X
				dy := geomPts[nextIdx].Y - geomPts[curIdx].Y
				d := afComputeDir(dx, dy)
				for k := 0; k < advance; k++ {
					pOff := (firstOff + step + k) % n
					outDir[start+pOff] = d
					outVecX[pOff], outVecY[pOff] = dx, dy
					if k > 0 {
						inDir[start+pOff] = d
						inVecX[pOff], inVecY[pOff] = dx, dy
					}
				}
				inDir[nextIdx] = d
				inVecX[nextOff], inVecY[nextOff] = dx, dy
				step += advance
			}
		}

		for idx := 0; idx < n; idx++ {
			i := start + idx
			if !isOnCurve(tags, i) {
				isWeak[i] = true
				continue
			}
			// Match FreeType afhints.c af_glyph_hints_reload:
			// An on-curve point is weak when its incoming and outgoing cardinal
			// directions match or oppose, or when the corner is flat
			// (ft_corner_is_flat).
			if (inDir[i] == outDir[i] || inDir[i] == -outDir[i]) && inDir[i] != afDirNone {
				isWeak[i] = true
			} else if inDir[i] == afDirNone && outDir[i] == afDirNone &&
				(idx == 0 || nearSkipped[idx] ||
					(int64(inVecX[idx])*int64(outVecX[idx]) >= 0 && int64(inVecY[idx])*int64(outVecY[idx]) >= 0) ||
					ftCornerIsFlat(inVecX[idx], inVecY[idx], outVecX[idx], outVecY[idx])) {
				isWeak[i] = true
			}
		}
		start = end + 1
	}

	// 2. Detect horizontal segments along each contour.
	segs := detectAFHorizontalSegments(geomPts, tags, contours, inDir, outDir, cwOuter, useFU, upm, yScaleFix)
	if len(segs) == 0 {
		return nil
	}

	// 3. Link opposite-direction overlapping segments into stems and serifs.
	maxSerifW := int32(4 * 64)
	if s := size * 64 / 3; s > maxSerifW {
		maxSerifW = s
	}
	maxStemW := (size * 64 * 4) / 5
	if maxStemW < maxSerifW {
		maxStemW = maxSerifW
	}
	lenThreshold := (size * 64) / 256
	if lenThreshold < 1 {
		lenThreshold = 1
	}
	linkAFHorizontalSegments(segs, maxStemW, maxSerifW, lenThreshold, size)

	// 4. Cluster same-direction segments into horizontal edges.
	// Match FreeType aflatin.c af_latin_hints_compute_edges: use font-level
	// stdHW / 5 (capped at 64/4 = 16) when available, falling back to a glyph
	// stem estimate when stdHW26 is absent.
	var edgeDistThresh int32
	if stdHW26 > 0 {
		edgeDistThresh = stdHW26 / 5
		if edgeDistThresh < 1 {
			edgeDistThresh = 1
		}
		if edgeDistThresh > 16 {
			edgeDistThresh = 16
		}
	} else {
		maxSerifW := int32(4 * 64)
		if s := size * 64 / 3; s > maxSerifW {
			maxSerifW = s
		}
		edgeDistThresh = estimateAFEdgeDistThreshold(segs, size, maxSerifW)
	}
	edges := computeAFHorizontalEdges(segs, edgeDistThresh, useFU, yScaleFix)
	if len(edges) == 0 {
		return nil
	}

	// 5. Match edges to font-level blue zones.
	matchAFBlueZones(edges, blueZones, size, yScaleFix, useFU)

	// 6. Hint edges in FreeType light mode (4 passes).
	hintAFEdgesLight(edges, useLatinAnchor || len(blueZones) > 0, stdHW26, useFU)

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

	// Legacy synthetic-outline shoulder clamp (only when caller passed simple
	// unscaled metrics without FreeType YScaleFix); real FreeType outlines
	// never clamp non-segment shoulder points (e.g. Lato 'f', Merriweather 'q').
	if yScaleFix == 0 && len(blueZones) > 0 {
		start = 0
		for _, end := range contours {
			if end < start || end >= nPts {
				if end >= 0 && end < nPts {
					start = end + 1
				}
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
		if useFU {
			return sortedEdges[i].fposFU < sortedEdges[j].fposFU
		}
		return sortedEdges[i].fpos < sortedEdges[j].fpos
	})

	// Pass 7b: Strong points (untouched non-weak points interpolated against edges).
	for i := 0; i < nPts; i++ {
		if touched[i] || isWeak[i] {
			continue
		}
		if useFU {
			points[i].Y = interpAFEdgesFU(origFU[i].Y, origY[i], sortedEdges)
		} else {
			points[i].Y = interpAFEdges(origY[i], sortedEdges)
		}
		touched[i] = true
	}

	// Pass 7c: Weak points via per-contour IUP (af_glyph_hints_align_weak_points).
	start = 0
	for _, end := range contours {
		if end < start || end >= nPts {
			if end >= 0 && end < nPts {
				start = end + 1
			}
			continue
		}
		n := end - start + 1
		if n < 2 {
			start = end + 1
			continue
		}
		alignAFContourWeakPoints(points, origY, origFU, touched, start, n, sortedEdges, useFU)
		start = end + 1
	}

	return nil
}

// ftCornerIsFlat matches FreeType's src/base/ftcalc.c ft_corner_is_flat:
// returns true when (d_in + d_out - d_hypot) < (d_hypot >> 4) using FT_HYPOT.
func ftCornerIsFlat(inX, inY, outX, outY int32) bool {
	ftHypot := func(x, y int32) int64 {
		ax := int64(abs(x))
		ay := int64(abs(y))
		if ax > ay {
			return ax + ((3 * ay) >> 3)
		}
		return ay + ((3 * ax) >> 3)
	}
	dIn := ftHypot(inX, inY)
	dOut := ftHypot(outX, outY)
	dHypot := ftHypot(inX+outX, inY+outY)
	return (dIn + dOut - dHypot) < (dHypot >> 4)
}

// hintLightOutlineFreeTypeFU implements FreeType 2.13.2's aflatin.c / afhints.c
// FT_LOAD_TARGET_LIGHT vertical auto-hinting pipeline directly in unscaled
// FUnits.
func hintLightOutlineFreeTypeFU(points []api.Vector, origY []int32, origFU []api.Vector, tags []byte, contours []int, blueZones []LightBlueZone, stdHWFU, maxHWFU, upm, yScaleFix int32) error {
	nPts := len(points)
	cwOuter := afOutlineIsCW(origFU, contours)
	majorDir := afDirLeft
	if !cwOuter {
		majorDir = afDirRight
	}

	// 1. Reload points: directions, near-point grouping, weak flags (afhints.c).
	inDir, outDir, isWeak := afReloadPointsFU(origFU, tags, contours, upm)

	// 2. Compute horizontal segments (aflatin.c af_latin_hints_compute_segments).
	segs := detectAFHorizontalSegmentsFU(origFU, tags, contours, inDir, outDir, majorDir, upm, yScaleFix)
	if len(segs) == 0 {
		return nil
	}

	// 3. Link horizontal segments into stems and serifs (aflatin.c).
	linkAFHorizontalSegmentsFU(segs, upm, maxHWFU, majorDir)

	// 4. Cluster segments into horizontal edges (aflatin.c).
	if stdHWFU <= 0 {
		stdHWFU = (50 * upm) / 2048
	}
	edges := computeAFHorizontalEdgesFU(segs, stdHWFU, yScaleFix, majorDir)
	if len(edges) == 0 {
		return nil
	}

	// 5. Match edges to active blue zones (aflatin.c).
	matchAFBlueZonesFU(edges, blueZones, upm, yScaleFix, majorDir)

	// 6. Hint edges in FreeType light mode (aflatin.c af_latin_hint_edges).
	hintAFEdgesLightFU(edges, len(blueZones) > 0)

	// 7a. Align edge points (afhints.c af_glyph_hints_align_edge_points).
	touched := make([]bool, nPts)
	for sIdx := range segs {
		eIdx := segs[sIdx].edgeIdx
		if eIdx < 0 {
			continue
		}
		pos := edges[eIdx].pos
		seg := &segs[sIdx]
		pt := seg.firstPt
		end := seg.contStart + seg.contN - 1
		for {
			points[pt].Y = pos
			touched[pt] = true
			if pt == seg.lastPt {
				break
			}
			if pt < end {
				pt++
			} else {
				pt = seg.contStart
			}
		}
	}

	// 7b. Align strong points (afhints.c af_glyph_hints_align_strong_points).
	alignStrongPointsFU(points, origY, origFU, touched, isWeak, edges)

	// 7c. Align weak points via per-contour IUP (afhints.c).
	start := 0
	for _, end := range contours {
		if end < start || end >= nPts {
			if end >= 0 && end < nPts {
				start = end + 1
			}
			continue
		}
		n := end - start + 1
		if n < 2 {
			start = end + 1
			continue
		}
		alignAFContourWeakPoints(points, origY, origFU, touched, start, n, edges, true)
		start = end + 1
	}

	return nil
}

// detectAFHorizontalSegmentsFU implements FreeType 2.13.2's aflatin.c
// af_latin_hints_compute_segments for AF_DIMENSION_VERT.
func detectAFHorizontalSegmentsFU(points []api.Vector, tags []byte, contours []int, inDir, outDir []afDir, majorDir afDir, upm, yScaleFix int32) []afLightSeg {
	var segs []afLightSeg
	flatThreshold := upm / 14
	absDir := func(d afDir) afDir {
		if d < 0 {
			return -d
		}
		return d
	}
	absMajor := absDir(majorDir)

	start := 0
	for _, end := range contours {
		if end < start || end >= len(points) {
			if end >= 0 && end < len(points) {
				start = end + 1
			}
			continue
		}
		n := end - start + 1
		if n < 1 {
			start = end + 1
			continue
		}
		prevOf := func(idx int) int {
			if idx > start {
				return idx - 1
			}
			return end
		}
		nextOf := func(idx int) int {
			if idx < end {
				return idx + 1
			}
			return start
		}

		pt := start
		last := prevOf(pt)
		onEdge := false

		var minPos, maxPos int32 = 32000, -32000
		var minCoord, maxCoord int32 = 32000, -32000
		var minCtrl, maxCtrl bool
		var minOnCoord, maxOnCoord int32 = 32000, -32000

		prevSegIdx := -1
		var prevMinPos, prevMaxPos int32 = 32000, -32000
		var prevMinCoord, prevMaxCoord int32 = 32000, -32000
		var prevMinCtrl, prevMaxCtrl bool
		var prevMinOnCoord, prevMaxOnCoord int32 = 32000, -32000

		if absDir(outDir[last]) == absMajor && absDir(outDir[pt]) == absMajor {
			last = pt
			for {
				pt = prevOf(pt)
				if absDir(outDir[pt]) != absMajor {
					pt = nextOf(pt)
					break
				}
				if pt == last {
					break
				}
			}
		}

		last = pt
		passed := false
		segDir := absMajor
		curSegIdx := -1

		for {
			if onEdge {
				u := points[pt].Y
				if u < minPos {
					minPos = u
				}
				if u > maxPos {
					maxPos = u
				}

				v := points[pt].X
				isCtrl := !isOnCurve(tags, pt)
				if v < minCoord {
					minCoord = v
					minCtrl = isCtrl
				}
				if v > maxCoord {
					maxCoord = v
					maxCtrl = isCtrl
				}
				if !isCtrl {
					if v < minOnCoord {
						minOnCoord = v
					}
					if v > maxOnCoord {
						maxOnCoord = v
					}
				}

				if outDir[pt] != segDir || pt == last {
					cur := &segs[curSegIdx]
					if prevSegIdx < 0 || cur.firstPt != segs[prevSegIdx].lastPt {
						cur.lastPt = pt
						cur.posFU = (minPos + maxPos) >> 1
						cur.pos = afMulFix16(cur.posFU, yScaleFix)
						cur.deltaFU = (maxPos - minPos) >> 1
						if (minCtrl || maxCtrl) && (maxOnCoord-minOnCoord) < flatThreshold {
							cur.isRound = true
						}
						cur.minX = minCoord
						cur.maxX = maxCoord
						cur.heightFU = maxCoord - minCoord

						prevSegIdx = curSegIdx
						prevMinPos = minPos
						prevMaxPos = maxPos
						prevMinCoord = minCoord
						prevMaxCoord = maxCoord
						prevMinCtrl = minCtrl
						prevMaxCtrl = maxCtrl
						prevMinOnCoord = minOnCoord
						prevMaxOnCoord = maxOnCoord
					} else {
						prevSeg := &segs[prevSegIdx]
						if inDir[prevSeg.lastPt] == inDir[pt] {
							if prevMinPos < minPos {
								minPos = prevMinPos
							}
							if prevMaxPos > maxPos {
								maxPos = prevMaxPos
							}
							if prevMinCoord < minCoord {
								minCoord = prevMinCoord
								minCtrl = prevMinCtrl
							}
							if prevMaxCoord > maxCoord {
								maxCoord = prevMaxCoord
								maxCtrl = prevMaxCtrl
							}
							if prevMinOnCoord < minOnCoord {
								minOnCoord = prevMinOnCoord
							}
							if prevMaxOnCoord > maxOnCoord {
								maxOnCoord = prevMaxOnCoord
							}
							prevSeg.lastPt = pt
							prevSeg.posFU = (minPos + maxPos) >> 1
							prevSeg.pos = afMulFix16(prevSeg.posFU, yScaleFix)
							prevSeg.deltaFU = (maxPos - minPos) >> 1
							prevSeg.isRound = (minCtrl || maxCtrl) && (maxOnCoord-minOnCoord) < flatThreshold
							prevSeg.minX = minCoord
							prevSeg.maxX = maxCoord
							prevSeg.heightFU = maxCoord - minCoord
						} else {
							if abs(prevMaxCoord-prevMinCoord) > abs(maxCoord-minCoord) {
								if minPos < prevMinPos {
									prevMinPos = minPos
								}
								if maxPos > prevMaxPos {
									prevMaxPos = maxPos
								}
								prevSeg.lastPt = pt
								prevSeg.posFU = (prevMinPos + prevMaxPos) >> 1
								prevSeg.pos = afMulFix16(prevSeg.posFU, yScaleFix)
								prevSeg.deltaFU = (prevMaxPos - prevMinPos) >> 1
							} else {
								if prevMinPos < minPos {
									minPos = prevMinPos
								}
								if prevMaxPos > maxPos {
									maxPos = prevMaxPos
								}
								cur.lastPt = pt
								cur.posFU = (minPos + maxPos) >> 1
								cur.pos = afMulFix16(cur.posFU, yScaleFix)
								cur.deltaFU = (maxPos - minPos) >> 1
								if (minCtrl || maxCtrl) && (maxOnCoord-minOnCoord) < flatThreshold {
									cur.isRound = true
								}
								cur.minX = minCoord
								cur.maxX = maxCoord
								cur.heightFU = maxCoord - minCoord
								*prevSeg = *cur

								prevMinPos = minPos
								prevMaxPos = maxPos
								prevMinCoord = minCoord
								prevMaxCoord = maxCoord
								prevMinCtrl = minCtrl
								prevMaxCtrl = maxCtrl
								prevMinOnCoord = minOnCoord
								prevMaxOnCoord = maxOnCoord
							}
						}
						segs = segs[:len(segs)-1]
					}
					onEdge = false
					curSegIdx = -1
				}
			}

			if pt == last {
				if passed {
					break
				}
				passed = true
			}

			if !onEdge && (absDir(outDir[pt]) == absMajor || pt == prevOf(pt)) {
				if len(segs) > 1000 {
					return nil
				}
				segDir = outDir[pt]
				isCtrl := !isOnCurve(tags, pt)
				seg := afLightSeg{
					firstPt:   pt,
					lastPt:    pt,
					contStart: start,
					contN:     n,
					dir:       segDir,
					isTop:     segDir != afDirNone && segDir != majorDir,
					link:      -1,
					serif:     -1,
					linkScore: 32000,
					edgeIdx:   -1,
				}
				minPos, maxPos = points[pt].Y, points[pt].Y
				minCoord, maxCoord = points[pt].X, points[pt].X
				minCtrl, maxCtrl = isCtrl, isCtrl
				if isCtrl {
					minOnCoord, maxOnCoord = 32000, -32000
				} else {
					minOnCoord, maxOnCoord = points[pt].X, points[pt].X
				}

				if pt == prevOf(pt) {
					seg.posFU = minPos
					seg.pos = afMulFix16(seg.posFU, yScaleFix)
					seg.isRound = isCtrl
					seg.minX = points[pt].X
					seg.maxX = points[pt].X
					seg.heightFU = 0
					segs = append(segs, seg)
					onEdge = false
					curSegIdx = -1
				} else {
					segs = append(segs, seg)
					curSegIdx = len(segs) - 1
					onEdge = true
				}
			}

			pt = nextOf(pt)
		}

		start = end + 1
	}

	// Slightly increase segment height using neighbor X extents (aflatin.c:1940-1979).
	for i := range segs {
		s := &segs[i]
		cStart := s.contStart
		cEnd := cStart + s.contN - 1
		prevOf := func(idx int) int {
			if idx > cStart {
				return idx - 1
			}
			return cEnd
		}
		nextOf := func(idx int) int {
			if idx < cEnd {
				return idx + 1
			}
			return cStart
		}
		firstV := points[s.firstPt].X
		lastV := points[s.lastPt].X
		if firstV < lastV {
			p := prevOf(s.firstPt)
			if points[p].X < firstV {
				s.heightFU += (firstV - points[p].X) >> 1
			}
			p = nextOf(s.lastPt)
			if points[p].X > lastV {
				s.heightFU += (points[p].X - lastV) >> 1
			}
		} else {
			p := prevOf(s.firstPt)
			if points[p].X > firstV {
				s.heightFU += (points[p].X - firstV) >> 1
			}
			p = nextOf(s.lastPt)
			if points[p].X < lastV {
				s.heightFU += (lastV - points[p].X) >> 1
			}
		}
	}

	return segs
}

func computeAFHorizontalEdgesFU(segs []afLightSeg, stdHWFU, yScaleFix int32, majorDir afDir) []afLightEdge {
	if len(segs) > maxAFSegments {
		return nil
	}
	segWidthThresh := afDivFix16(32, yScaleFix)
	edgeDistThreshScaled := afMulFix16(stdHWFU/5, yScaleFix)
	if edgeDistThreshScaled > 16 {
		edgeDistThreshScaled = 16
	}
	edgeDistThreshFU := afDivFix16(edgeDistThreshScaled, yScaleFix)

	var edges []afLightEdge
	for sIdx := range segs {
		s := &segs[sIdx]
		if s.heightFU < 0 || s.deltaFU > segWidthThresh || s.dir == afDirNone {
			continue
		}
		found := -1
		for eIdx := range edges {
			if abs(s.posFU-edges[eIdx].fposFU) < edgeDistThreshFU && edges[eIdx].dir == s.dir {
				found = eIdx
				break
			}
		}
		if found < 0 {
			e := afLightEdge{
				fpos:    afMulFix16(s.posFU, yScaleFix),
				fposFU:  s.posFU,
				dir:     s.dir,
				isTop:   s.dir != majorDir,
				link:    -1,
				serif:   -1,
				segIdxs: []int{sIdx},
			}
			e.pos = e.fpos
			// Insert sorted ascending by fposFU; on ties minor dir (dir != majorDir)
			// comes before major dir (afhints.c:253-266).
			insertAt := len(edges)
			for insertAt > 0 {
				prev := &edges[insertAt-1]
				if prev.fposFU < e.fposFU {
					break
				}
				if prev.fposFU == e.fposFU && e.dir == majorDir {
					break
				}
				insertAt--
			}
			edges = append(edges, afLightEdge{})
			copy(edges[insertAt+1:], edges[insertAt:])
			edges[insertAt] = e
		} else {
			edges[found].segIdxs = append(edges[found].segIdxs, sIdx)
		}
	}

	// Second pass: attach directionless one-point segments to existing edges.
	for sIdx := range segs {
		s := &segs[sIdx]
		if s.dir != afDirNone {
			continue
		}
		for eIdx := range edges {
			if abs(s.posFU-edges[eIdx].fposFU) < edgeDistThreshFU {
				edges[eIdx].segIdxs = append(edges[eIdx].segIdxs, sIdx)
				break
			}
		}
	}

	// Map each segment to its edge.
	for eIdx := range edges {
		for _, sIdx := range edges[eIdx].segIdxs {
			segs[sIdx].edgeIdx = eIdx
		}
	}

	// Compute edge properties (roundness, link, serif) matching aflatin.c:2358-2469.
	for eIdx := range edges {
		e := &edges[eIdx]
		roundCnt := 0
		straightCnt := 0
		for _, sIdx := range e.segIdxs {
			s := &segs[sIdx]
			if s.isRound {
				roundCnt++
			} else {
				straightCnt++
			}
			isSerif := s.serif >= 0 && segs[s.serif].edgeIdx >= 0 && segs[s.serif].edgeIdx != eIdx
			if (s.link >= 0 && segs[s.link].edgeIdx >= 0) || isSerif {
				edge2 := e.link
				seg2Idx := s.link
				if isSerif {
					seg2Idx = s.serif
					edge2 = e.serif
				}
				if edge2 >= 0 {
					edgeDelta := abs(e.fposFU - edges[edge2].fposFU)
					segDelta := abs(s.posFU - segs[seg2Idx].posFU)
					if segDelta < edgeDelta {
						edge2 = segs[seg2Idx].edgeIdx
					}
				} else {
					edge2 = segs[seg2Idx].edgeIdx
				}
				if isSerif {
					e.serif = edge2
				} else {
					e.link = edge2
				}
			}
		}
		e.isRound = roundCnt > 0 && roundCnt >= straightCnt
		if e.serif >= 0 && e.link >= 0 {
			e.serif = -1
		}
	}

	return edges
}

func matchAFBlueZonesFU(edges []afLightEdge, blueZones []LightBlueZone, upm, yScaleFix int32, majorDir afDir) {
	if len(blueZones) == 0 {
		return
	}
	initBestDist := afMulFix16(upm/40, yScaleFix)
	if initBestDist > 32 {
		initBestDist = 32
	}

	for i := range edges {
		e := &edges[i]
		bestDist := initBestDist
		bestFound := false
		bestNeutral := false
		var bestPos int32
		isMajorDir := e.dir == majorDir

		for _, bz := range blueZones {
			if !(bz.IsTop != isMajorDir || bz.IsNeutral) {
				continue
			}
			dist := afMulFix16(abs(e.fposFU-bz.RefFU), yScaleFix)
			if dist < bestDist {
				bestDist = dist
				bestPos = bz.Fitted
				bestFound = true
				bestNeutral = bz.IsNeutral
			}
			if e.isRound && dist != 0 && !bz.IsNeutral {
				isUnderRef := e.fposFU < bz.RefFU
				if bz.IsTop != isUnderRef {
					distShoot := afMulFix16(abs(e.fposFU-bz.ShootFU), yScaleFix)
					if distShoot < bestDist {
						bestDist = distShoot
						bestPos = bz.ShootFitted
						bestFound = true
						bestNeutral = false
					}
				}
			}
		}
		if bestFound {
			e.isBlue = true
			e.blueFit = bestPos
			e.isNeutral = bestNeutral
		}
	}
}

// hintAFEdgesLightFU implements FreeType 2.13.2's aflatin.c af_latin_hint_edges
// in FT_LOAD_TARGET_LIGHT mode (no stem-width adjustment).
func hintAFEdgesLightFU(edges []afLightEdge, doBlues bool) {
	n := len(edges)
	if n == 0 {
		return
	}
	anchorIdx := -1
	hasSerifs := 0

	// Pass 1: Align blue edges and their linked stem partners (aflatin.c:3030-3119).
	if doBlues {
		for i := 0; i < n; i++ {
			e := &edges[i]
			if e.isDone {
				continue
			}
			e1Idx := -1
			e2Idx := e.link

			if e.isBlue && e2Idx >= 0 && edges[e2Idx].isBlue {
				if edges[e2Idx].isNeutral {
					edges[e2Idx].isBlue = false
					edges[e2Idx].isNeutral = false
				} else if e.isNeutral {
					e.isBlue = false
					e.isNeutral = false
				}
			}

			if e.isBlue {
				e1Idx = i
			} else if e2Idx >= 0 && edges[e2Idx].isBlue {
				e1Idx = e2Idx
				e2Idx = i
			}
			if e1Idx < 0 {
				continue
			}

			e1 := &edges[e1Idx]
			e1.pos = e1.blueFit
			e1.isDone = true
			if e2Idx >= 0 && !edges[e2Idx].isBlue {
				e2 := &edges[e2Idx]
				e2.pos = e1.pos + (e2.fpos - e1.fpos)
				e2.isDone = true
			}
			if anchorIdx < 0 {
				anchorIdx = i
			}
		}
	}

	// Pass 2: Align all other stem edges (aflatin.c:3123-3348).
	for i := 0; i < n; i++ {
		e := &edges[i]
		if e.isDone {
			continue
		}
		e2Idx := e.link
		if e2Idx < 0 {
			hasSerifs++
			continue
		}
		e2 := &edges[e2Idx]
		if e2.isBlue {
			e.pos = e2.pos + (e.fpos - e2.fpos)
			e.isDone = true
			continue
		}

		if anchorIdx < 0 {
			orgLen := e2.fpos - e.fpos
			curLen := orgLen
			if curLen < 96 {
				var uOff, dOff int32
				if curLen <= 64 {
					uOff, dOff = 32, 32
				} else {
					uOff, dOff = 38, 26
				}
				orgCenter := e.fpos + (orgLen >> 1)
				curPos1 := round26Dot6(orgCenter)
				err1 := abs(orgCenter - (curPos1 - uOff))
				err2 := abs(orgCenter - (curPos1 + dOff))
				if err1 < err2 {
					curPos1 -= uOff
				} else {
					curPos1 += dOff
				}
				e.pos = curPos1 - curLen/2
				e2.pos = e.pos + curLen
			} else {
				e.pos = round26Dot6(e.fpos)
			}
			anchorIdx = i
			e.isDone = true
			e2.pos = e.pos + (e2.fpos - e.fpos)
			e2.isDone = true
		} else {
			anchor := &edges[anchorIdx]
			orgPos := anchor.pos + (e.fpos - anchor.fpos)
			orgLen := e2.fpos - e.fpos
			orgCenter := orgPos + (orgLen >> 1)
			curLen := orgLen

			if e2.isDone {
				e.pos = e2.pos - curLen
			} else if curLen < 96 {
				curPos1 := round26Dot6(orgCenter)
				var uOff, dOff int32
				if curLen <= 64 {
					uOff, dOff = 32, 32
				} else {
					uOff, dOff = 38, 26
				}
				delta1 := abs(orgCenter - (curPos1 - uOff))
				delta2 := abs(orgCenter - (curPos1 + dOff))
				if delta1 < delta2 {
					curPos1 -= uOff
				} else {
					curPos1 += dOff
				}
				e.pos = curPos1 - curLen/2
				e2.pos = curPos1 + curLen/2
			} else {
				curPos1 := round26Dot6(orgPos)
				delta1 := abs(curPos1 + (curLen >> 1) - orgCenter)
				curPos2 := round26Dot6(orgPos+orgLen) - curLen
				delta2 := abs(curPos2 + (curLen >> 1) - orgCenter)
				if delta1 < delta2 {
					e.pos = curPos1
				} else {
					e.pos = curPos2
				}
				e2.pos = e.pos + curLen
			}
			e.isDone = true
			e2.isDone = true

			if i > 0 && e.pos < edges[i-1].pos {
				if e.link >= 0 && abs(edges[e.link].pos-edges[i-1].pos) > 16 {
					e.pos = edges[i-1].pos
				}
			}
		}
	}

	// Pass 3: Hint remaining edges (serifs and single edges) (aflatin.c:3412-3541).
	if hasSerifs > 0 || anchorIdx < 0 {
		for i := 0; i < n; i++ {
			e := &edges[i]
			if e.isDone {
				continue
			}
			delta := int32(1000)
			if e.serif >= 0 {
				delta = abs(edges[e.serif].fpos - e.fpos)
			}
			if delta < 64+16 {
				base := &edges[e.serif]
				e.pos = base.pos + (e.fpos - base.fpos)
			} else if anchorIdx < 0 {
				e.pos = round26Dot6(e.fpos)
				anchorIdx = i
			} else {
				before := -1
				for k := i - 1; k >= 0; k-- {
					if edges[k].isDone {
						before = k
						break
					}
				}
				after := -1
				for k := i + 1; k < n; k++ {
					if edges[k].isDone {
						after = k
						break
					}
				}
				if before >= 0 && after >= 0 {
					e1, e2 := &edges[before], &edges[after]
					if e2.fpos == e1.fpos {
						e.pos = e1.pos
					} else {
						e.pos = e1.pos + mulDivRound26(e.fpos-e1.fpos, e2.pos-e1.pos, e2.fpos-e1.fpos)
					}
				} else {
					anchor := &edges[anchorIdx]
					e.pos = anchor.pos + ((e.fpos - anchor.fpos + 16) &^ 31)
				}
			}
			e.isDone = true
		}
	}
}

// alignStrongPointsFU implements FreeType 2.13.2's afhints.c
// af_glyph_hints_align_strong_points for AF_DIMENSION_VERT.
func alignStrongPointsFU(points []api.Vector, origY []int32, origFU []api.Vector, touched, isWeak []bool, edges []afLightEdge) {
	nEdges := len(edges)
	if nEdges == 0 {
		return
	}
	for i := range points {
		if touched[i] || isWeak[i] {
			continue
		}
		u := origFU[i].Y
		ou := origY[i]
		fu := u

		first := &edges[0]
		if u <= first.fposFU {
			points[i].Y = first.pos - (first.fpos - ou)
			touched[i] = true
			continue
		}
		last := &edges[nEdges-1]
		if u >= last.fposFU {
			points[i].Y = last.pos + (ou - last.fpos)
			touched[i] = true
			continue
		}

		minIdx := 0
		maxIdx := nEdges
		exact := false
		if maxIdx <= 8 {
			nn := 0
			for ; nn < maxIdx; nn++ {
				if edges[nn].fposFU >= u {
					break
				}
			}
			if nn < maxIdx && edges[nn].fposFU == u {
				points[i].Y = edges[nn].pos
				exact = true
			}
			minIdx = nn
		} else {
			for minIdx < maxIdx {
				mid := (maxIdx + minIdx) >> 1
				fpos := edges[mid].fposFU
				if u < fpos {
					maxIdx = mid
				} else if u > fpos {
					minIdx = mid + 1
				} else {
					points[i].Y = edges[mid].pos
					exact = true
					break
				}
			}
		}
		if !exact && minIdx > 0 && minIdx < nEdges {
			before := &edges[minIdx-1]
			after := &edges[minIdx]
			if before.scale == 0 {
				before.scale = afDivFix16(after.pos-before.pos, after.fposFU-before.fposFU)
			}
			points[i].Y = before.pos + afMulFix16(fu-before.fposFU, before.scale)
		}
		touched[i] = true
	}
}

func detectAFHorizontalSegments(points []api.Vector, tags []byte, contours []int, inDir, outDir []afDir, cwOuter bool, useFU bool, upm, yScaleFix int32) []afLightSeg {
	var segs []afLightSeg
	usedInSeg := make([]bool, len(points))

	flatLineMinSpan := int32(12)
	if useFU {
		flatLineMinSpan = (8 * upm) / 2048
		if flatLineMinSpan < 1 {
			flatLineMinSpan = 1
		}
	}

	start := 0
	for _, end := range contours {
		if end < start || end >= len(points) {
			if end >= 0 && end < len(points) {
				start = end + 1
			}
			continue
		}
		n := end - start + 1
		if n < 3 {
			start = end + 1
			continue
		}

		// Find the true start of the segment containing contour point 0 by
		// scanning backwards when inDir[0] == outDir[0], matching FreeType
		// aflatin.c af_latin_hints_compute_segments so a horizontal segment
		// wrapping across index 0 remains the FIRST segment in outline order.
		firstOff := 0
		if inDir[start] == outDir[start] {
			for step := 1; step < n; step++ {
				off := n - step
				i := start + off
				if inDir[i] != outDir[i] {
					firstOff = off
					break
				}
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
			// Ignore degenerate micro-segments unless they have off-curve handles.
			spanX := maxX - minX
			if !useFU && spanX < 12 && !hasOff {
				step += runSteps
				continue
			}

			posRaw := (minY + maxY) >> 1
			posScaled := posRaw
			var posFU int32
			if useFU {
				posFU = posRaw
				posScaled = afMulFix16(posFU, yScaleFix)
			}

			// Determine roundness: a segment containing a genuine flat on-curve-to-
			// on-curve horizontal line is flat even if curved handles follow it
			// (matching FreeType af_latin_hints_compute_segments); otherwise it is
			// round if any point in the run or immediate outside neighbor is off-curve.
			hasFlatLine := false
			for k := 0; k+1 < len(runPts); k++ {
				if isOnCurve(tags, runPts[k]) && isOnCurve(tags, runPts[k+1]) &&
					abs(points[runPts[k+1]].X-points[runPts[k]].X) >= flatLineMinSpan {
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
			if len(segs) >= maxAFSegments {
				return nil
			}
			segs = append(segs, afLightSeg{
				points:  runPts,
				dir:     d,
				isTop:   isTop,
				isRound: isRound,
				pos:     posScaled,
				posFU:   posFU,
				minX:    minX,
				maxX:    maxX,
				link:    -1,
				serif:   -1,
				edgeIdx: -1,
			})
			step += runSteps
		}

		// 2. Legacy curved local Y extrema fallback (only when unscaled FUnits
		// are unavailable; FreeType af_latin_hints_compute_segments detects
		// segments purely from FUnit cardinal direction runs).
		if !useFU {
			yFinder := newContourYNeighborFinder(points, start, n)
			for idx := 0; idx < n; idx++ {
				i := start + idx
				if usedInSeg[i] || !isOnCurve(tags, i) {
					continue
				}
				prev := start + (idx+n-1)%n
				next := start + (idx+1)%n
				prevY, prevOK := yFinder.find(idx, -1)
				nextY, nextOK := yFinder.find(idx, +1)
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
				if isOnCurve(tags, prev) && isOnCurve(tags, next) {
					if dxPrev < 16 || dxNext < 16 || dyPrev*3 > dxPrev || dyNext*3 > dxNext {
						continue
					}
				}
				tangentFlat := (dyPrev*2 <= dxPrev || dyPrev <= 8) && (dyNext*2 <= dxNext || dyNext <= 8)
				if !tangentFlat {
					continue
				}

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
				if len(segs) >= maxAFSegments {
					return nil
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
		}

		start = end + 1
	}
	return segs
}

// linkAFHorizontalSegmentsFU implements FreeType 2.13.2's aflatin.c
// af_latin_hints_link_segments directly in unscaled FUnits with AF_SCORE_MAX,
// len_threshold, len_score, dist_score=3000, and quadratic distance demerit.
func linkAFHorizontalSegmentsFU(segs []afLightSeg, upm, maxWidthFU int32, majorDir afDir) {
	n := len(segs)
	if n > maxAFSegments {
		return
	}
	const afScoreMax int64 = 32000
	for i := range segs {
		segs[i].linkScore = afScoreMax
		segs[i].link = -1
		segs[i].serif = -1
	}

	lenThreshold := (8 * upm) / 2048
	if lenThreshold < 1 {
		lenThreshold = 1
	}
	lenScore := (int64(6000) * int64(upm)) / 2048
	const distScore int64 = 3000
	maxWidth := int64(maxWidthFU)

	for i := 0; i < n; i++ {
		if segs[i].dir != majorDir {
			continue
		}
		for j := 0; j < n; j++ {
			if segs[i].dir+segs[j].dir != 0 {
				continue
			}
			dist := int64(segs[j].posFU - segs[i].posFU)
			if dist <= 0 {
				continue
			}
			loX := segs[i].minX
			if segs[j].minX > loX {
				loX = segs[j].minX
			}
			hiX := segs[i].maxX
			if segs[j].maxX < hiX {
				hiX = segs[j].maxX
			}
			overlap := hiX - loX
			if overlap < lenThreshold {
				continue
			}
			var distDemerit int64
			if maxWidth > 0 {
				delta := (dist<<10)/maxWidth - (1 << 10)
				if delta > 10000 {
					distDemerit = 32000
				} else if delta > 0 {
					distDemerit = (delta * delta) / distScore
				}
			} else {
				distDemerit = dist
			}
			score := distDemerit + lenScore/int64(overlap)
			if score < segs[i].linkScore {
				segs[i].linkScore = score
				segs[i].link = j
			}
			if score < segs[j].linkScore {
				segs[j].linkScore = score
				segs[j].link = i
			}
		}
	}

	// Serif assignment (aflatin.c:2109-2121).
	for i := 0; i < n; i++ {
		j := segs[i].link
		if j >= 0 && segs[j].link != i {
			segs[i].link = -1
			segs[i].serif = segs[j].link
		}
	}
}

func linkAFHorizontalSegments(segs []afLightSeg, maxStemW, maxSerifW, lenThreshold, size int32) {
	n := len(segs)
	if n > maxAFSegments {
		return
	}
	bestScore := make([]int64, n)
	for i := range bestScore {
		bestScore[i] = 1 << 60
	}
	// Scale-invariant inverse-overlap penalty matching FreeType aflatin.c
	// (~3000/2048^2 * em26^2 = em26^2 / 1400 so dist + lenScore/overlap is scale-invariant).
	em26 := int64(size) * 64
	lenScore := (em26 * em26) / 1400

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
			// Require horizontal X-overlap >= lenThreshold (AF_LATIN_CONSTANT(metrics, 8)).
			loX := segs[i].minX
			if segs[j].minX > loX {
				loX = segs[j].minX
			}
			hiX := segs[i].maxX
			if segs[j].maxX < hiX {
				hiX = segs[j].maxX
			}
			overlap := hiX - loX
			if overlap < lenThreshold {
				continue
			}
			score := int64(dist) + lenScore/int64(overlap)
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

func computeAFHorizontalEdges(segs []afLightSeg, edgeDistThresh int32, useFU bool, yScaleFix int32) []afLightEdge {
	if len(segs) > maxAFSegments {
		return nil
	}
	// Match FreeType aflatin.c af_latin_hints_compute_edges:
	// Process segments in outline order (NOT pre-sorted by pos), keep edges
	// sorted by fpos as they are inserted, preserve the creating segment's
	// fpos when subsequent segments merge into an edge, and classify an edge
	// as round iff roundCnt > 0 && roundCnt >= flatCnt.
	var edges []afLightEdge
	for sIdx := range segs {
		s := &segs[sIdx]
		found := -1
		for eIdx := range edges {
			if edges[eIdx].dir != s.dir {
				continue
			}
			var dist int32
			if useFU {
				dist = afMulFix16(abs(s.posFU-edges[eIdx].fposFU), yScaleFix)
			} else {
				dist = abs(s.pos - edges[eIdx].fpos)
			}
			if dist < edgeDistThresh {
				found = eIdx
				break
			}
		}
		span := s.maxX - s.minX
		if span < 1 {
			span = 1
		}
		if found < 0 {
			e := afLightEdge{
				fpos:    s.pos,
				fposFU:  s.posFU,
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
			// Insert in ascending fpos order (matching af_axis_hints_new_edge).
			insertAt := len(edges)
			for k := range edges {
				if useFU {
					if e.fposFU < edges[k].fposFU || (e.fposFU == edges[k].fposFU && !e.isTop && edges[k].isTop) {
						insertAt = k
						break
					}
				} else {
					if e.fpos < edges[k].fpos || (e.fpos == edges[k].fpos && !e.isTop && edges[k].isTop) {
						insertAt = k
						break
					}
				}
			}
			edges = append(edges, afLightEdge{})
			copy(edges[insertAt+1:], edges[insertAt:])
			edges[insertAt] = e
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
				e.flatCnt++
				e.flatSpan += span
			} else {
				e.roundCnt++
				e.roundSpan += span
			}
			e.isRound = e.roundCnt > 0 && e.roundCnt >= e.flatCnt
		}
	}

	// Remap segs[i].edgeIdx after all insertions.
	for eIdx := range edges {
		for _, sIdx := range edges[eIdx].segIdxs {
			segs[sIdx].edgeIdx = eIdx
		}
	}

	// Propagate segment stem/serif links to edges, matching FreeType
	// af_latin_hints_compute_edges: when an edge contains segments linking to
	// multiple opposite edges (e.g. FiraCode 'r', NotoSans/Roboto 'k'), prefer
	// the target edge with the greatest total linked segment span (breaking ties
	// by lowest segment link score). When useFU is true, mutual segment links
	// were already enforced in linkAFHorizontalSegmentsFU so one-way edge links
	// (such as 'k' ascender -> baseline) remain valid stem links for Pass 2.
	for eIdx := range edges {
		e := &edges[eIdx]
		bestLink := -1
		var bestLinkSpan int32
		bestLinkScore := int64(1 << 60)
		bestSerif := -1
		for _, sIdx := range e.segIdxs {
			s := &segs[sIdx]
			if s.link >= 0 {
				otherEdge := segs[s.link].edgeIdx
				if otherEdge >= 0 && otherEdge != eIdx && edges[otherEdge].isTop != e.isTop {
					if useFU {
						span := s.maxX - s.minX
						if span < 1 {
							span = 1
						}
						if span > bestLinkSpan || (span == bestLinkSpan && s.linkScore < bestLinkScore) {
							bestLinkSpan = span
							bestLinkScore = s.linkScore
							bestLink = otherEdge
						}
					} else if s.linkScore < bestLinkScore {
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

	// Ensure edge links are mutual in legacy (non-FU) mode; convert one-way
	// links to serifs. In FU mode, mutual segment links were already enforced.
	if !useFU {
		for i := range edges {
			j := edges[i].link
			if j >= 0 && edges[j].link != i {
				edges[i].serif = j
				edges[i].link = -1
			}
		}
	}

	return edges
}

func matchAFBlueZones(edges []afLightEdge, blueZones []LightBlueZone, size, yScaleFix int32, useFU bool) {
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

	for i := range edges {
		e := &edges[i]
		// Match FreeType af_latin_hints_compute_blue_edges strict `< blue_threshold`.
		bestDist := blueThresh
		bestFound := false
		var bestPos int32
		var edgeFU int32
		hasEdgeFU := useFU || yScaleFix >= 65536
		if useFU {
			edgeFU = e.fposFU
		} else if hasEdgeFU {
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
				distRef = afMulFix16(abs(edgeFU-bz.RefFU), yScaleFix)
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
					distShoot = afMulFix16(abs(edgeFU-bz.ShootFU), yScaleFix)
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

func hintAFEdgesLight(edges []afLightEdge, hasBlueZones bool, stdHW26 int32, useFU bool) {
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
	// initializes anchor to the first blue edge before Pass 2 runs. When Pass 2
	// aligns a lower stem edge `b` against that blue top edge `t`, anchor moves
	// down to `b` (matching FreeType's lower-edge anchor for glyphs like ';').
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
		if b.isTop {
			if useFU && !b.isDone && b.link >= 0 && b.link < i && edges[b.link].isDone {
				base := &edges[b.link]
				b.pos = base.pos + (b.fpos - base.fpos)
				b.isDone = true
			}
			if b.isDone && anchorIdx < 0 && hasBlueZones {
				anchorIdx = i
			}
			continue
		}
		if b.link < 0 {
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
			if anchorIdx == tIdx && hasBlueZones {
				anchorIdx = i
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
				t.pos = curPos1 + curLen/2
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
			// Prevent edge inversion against a previous done top edge without
			// forcing an artificial 1-pixel gap on non-blue stems (which would
			// over-push small diacritics like LiberationSerif 9px 'Å' ring).
			if hasPrevTop && b.pos < prevTopPos {
				shift := prevTopPos - b.pos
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

	// Pass 3 & 4: Hint remaining edges (serifs and standalone edges) in order,
	// matching FreeType aflatin.c af_latin_hint_edges.
	// Outermost edges (first and last) snap to the pixel grid relative to anchor
	// unless they are close serifs (< 64 + 16 = 80); interior edges align as
	// serifs when close or interpolate between bracketing done edges.
	for i := 0; i < n; i++ {
		e := &edges[i]
		if e.isDone {
			continue
		}
		serifDelta := int32(1000)
		hasSerifBase := e.serif >= 0 && e.serif < n && edges[e.serif].isDone
		if hasSerifBase {
			serifDelta = abs(edges[e.serif].fpos - e.fpos)
		}

		if i == 0 || i == n-1 {
			if hasSerifBase && serifDelta < 64+16 {
				base := &edges[e.serif]
				e.pos = base.pos + (e.fpos - base.fpos)
			} else if anchorIdx < 0 {
				e.pos = round26Dot6(e.fpos)
				if hasBlueZones {
					anchorIdx = i
				}
			} else {
				e.pos = edges[anchorIdx].pos + roundHalf26Dot6(e.fpos-edges[anchorIdx].fpos)
			}
			e.isDone = true
			continue
		}

		if hasSerifBase && serifDelta < 64+16 {
			base := &edges[e.serif]
			e.pos = base.pos + (e.fpos - base.fpos)
			e.isDone = true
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
				e.pos = e1.pos + mulDivRound26(e.fpos-e1.fpos, e2.pos-e1.pos, e2.fpos-e1.fpos)
			} else {
				e.pos = e1.pos
			}
		case before >= 0:
			e.pos = edges[before].pos + (e.fpos - edges[before].fpos)
		case after >= 0:
			e.pos = edges[after].pos + (e.fpos - edges[after].fpos)
		default:
			e.pos = round26Dot6(e.fpos)
		}
		e.isDone = true
	}
}

func interpAFEdgesFU(yFU, yScaled int32, edges []afLightEdge) int32 {
	if len(edges) == 0 {
		return yScaled
	}
	first := edges[0]
	if yFU <= first.fposFU {
		return first.pos + (yScaled - first.fpos)
	}
	last := edges[len(edges)-1]
	if yFU >= last.fposFU {
		return last.pos + (yScaled - last.fpos)
	}
	lo, hi := 0, len(edges)-1
	for lo+1 < hi {
		mid := (lo + hi) >> 1
		if edges[mid].fposFU <= yFU {
			lo = mid
		} else {
			hi = mid
		}
	}
	e1 := edges[lo]
	e2 := edges[lo+1]
	if e2.fposFU <= e1.fposFU {
		return e1.pos
	}
	return e1.pos + mulDivRound26(yFU-e1.fposFU, e2.pos-e1.pos, e2.fposFU-e1.fposFU)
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

func alignAFContourWeakPoints(points []api.Vector, origY []int32, origFU []api.Vector, touched []bool, start, n int, sortedEdges []afLightEdge, useFU bool) {
	firstTouched := -1
	for off := 0; off < n; off++ {
		if touched[start+off] {
			firstTouched = off
			break
		}
	}
	if firstTouched < 0 {
		// Match FreeType afhints.c af_glyph_hints_align_weak_points:
		// contours with no touched points are left untouched.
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
		var iupScale int32
		if org2 > org1 {
			iupScale = afDivFix16(cur2-cur1, org2-org1)
		}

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
					points[idx].Y = cur1 + afMulFix16(y-org1, iupScale)
				default:
					points[idx].Y = cur1
				}
			}
			curOff = (curOff + 1) % n
		}
	}
}

// hintAFCJKOutlineLight implements FreeType's afcjk.c FT_LOAD_TARGET_LIGHT
// autohinting pipeline used when no Latin blue zones apply (e.g. icon/symbol
// fonts like FontAwesome and .notdef gid=0 fallback). Unlike Latin light mode,
// FreeType's CJK light hinter aligns both X (vertical stems) and Y (horizontal
// stems) using bounded ±14-unit (AF_LIGHT_MODE_MAX_DELTA_ABS) shifts and
// gap thresholds (AF_LIGHT_MODE_MAX_HORZ_GAP=9, AF_LIGHT_MODE_MAX_VERT_GAP=15).
func hintAFCJKOutlineLight(points []api.Vector, tags []byte, contours []int, size int32, origFU []api.Vector, upm, xScaleFix, yScaleFix int32) error {
	nPts := len(points)
	if nPts == 0 || len(contours) == 0 {
		return nil
	}

	origX := make([]int32, nPts)
	origY := make([]int32, nPts)
	for i, p := range points {
		origX[i] = p.X
		origY[i] = p.Y
	}
	useFU := len(origFU) == nPts && upm > 0 && xScaleFix > 0 && yScaleFix > 0
	if useFU {
		return hintAFCJKOutlineLightFU(points, origX, origY, origFU, tags, contours, upm, xScaleFix, yScaleFix)
	}
	geomPts := points
	var origXFU, origYFU []int32
	if useFU {
		geomPts = origFU
		origXFU = make([]int32, nPts)
		origYFU = make([]int32, nPts)
		for i, p := range origFU {
			origXFU[i] = p.X
			origYFU[i] = p.Y
		}
	}

	// Determine global outline winding (TrueType CW outer => totalArea2 < 0).
	var totalArea2 int64
	start := 0
	for _, end := range contours {
		if end < start || end >= nPts {
			if end >= 0 && end < nPts {
				start = end + 1
			}
			continue
		}
		n := end - start + 1
		if n >= 3 {
			for i := 0; i < n; i++ {
				p1 := geomPts[start+i]
				p2 := geomPts[start+(i+1)%n]
				totalArea2 += int64(p1.X)*int64(p2.Y) - int64(p2.X)*int64(p1.Y)
			}
		}
		start = end + 1
	}
	cwOuter := totalArea2 <= 0

	// Compute per-point incoming/outgoing directions and weak flags, skipping
	// zero-length duplicate consecutive points (common in icon fonts).
	inDir := make([]afDir, nPts)
	outDir := make([]afDir, nPts)
	isWeak := make([]bool, nPts)

	start = 0
	for _, end := range contours {
		if end < start || end >= nPts {
			if end >= 0 && end < nPts {
				start = end + 1
			}
			continue
		}
		n := end - start + 1
		if n < 2 {
			start = end + 1
			continue
		}
		// Precompute previous and next distinct points on contour in O(n).
		firstDiff := -1
		p0 := geomPts[start]
		for idx := 1; idx < n; idx++ {
			if geomPts[start+idx] != p0 {
				firstDiff = idx
				break
			}
		}
		var prevDistinct, nextDistinct []int
		if firstDiff >= 0 {
			prevDistinct = make([]int, n)
			nextDistinct = make([]int, n)
			lastDiff := start + (firstDiff+n-1)%n
			for k := 0; k < n; k++ {
				idx := (firstDiff + k) % n
				cur := start + idx
				prevIdx := start + (idx+n-1)%n
				if geomPts[cur] != geomPts[prevIdx] {
					lastDiff = prevIdx
				}
				prevDistinct[idx] = lastDiff
			}
			nextDiff := start + firstDiff
			for k := 0; k < n; k++ {
				idx := (firstDiff + n - 1 - k) % n
				cur := start + idx
				succIdx := start + (idx+1)%n
				if geomPts[cur] != geomPts[succIdx] {
					nextDiff = succIdx
				}
				nextDistinct[idx] = nextDiff
			}
		}

		for idx := 0; idx < n; idx++ {
			i := start + idx
			var prev, next int
			if firstDiff < 0 {
				prev = start + (idx+n-1)%n
				next = start + (idx+1)%n
			} else {
				prev = prevDistinct[idx]
				next = nextDistinct[idx]
			}
			dxIn := geomPts[i].X - geomPts[prev].X
			dyIn := geomPts[i].Y - geomPts[prev].Y
			dxOut := geomPts[next].X - geomPts[i].X
			dyOut := geomPts[next].Y - geomPts[i].Y
			inDir[i] = afComputeDir(dxIn, dyIn)
			outDir[i] = afComputeDir(dxOut, dyOut)

			if !isOnCurve(tags, i) {
				isWeak[i] = true
				continue
			}
			// Zero-length outgoing step to a duplicate successor (e.g. FontAwesome
			// icons) is marked AF_FLAG_NEAR / weak in FreeType af_glyph_hints_reload,
			// leaving the final point of a duplicate run strong unless idx == 0.
			immNext := start + (idx+1)%n
			if geomPts[immNext].X == geomPts[i].X && geomPts[immNext].Y == geomPts[i].Y {
				isWeak[i] = true
				continue
			}
			if (inDir[i] == outDir[i] || inDir[i] == -outDir[i]) && inDir[i] != afDirNone {
				isWeak[i] = true
			} else if inDir[i] == afDirNone && outDir[i] == afDirNone && (idx == 0 || ftCornerIsFlat(dxIn, dyIn, dxOut, dyOut)) {
				isWeak[i] = true
			}
		}
		start = end + 1
	}

	// Hint X-axis (AF_DIMENSION_HORZ, vertical stems) then Y-axis (AF_DIMENSION_VERT, horizontal stems).
	hintAFCJKAxis(points, tags, contours, inDir, outDir, isWeak, origX, origY, origXFU, origYFU, size, upm, xScaleFix, yScaleFix, cwOuter, true, useFU)
	hintAFCJKAxis(points, tags, contours, inDir, outDir, isWeak, origX, origY, origXFU, origYFU, size, upm, xScaleFix, yScaleFix, cwOuter, false, useFU)
	return nil
}

// hintAFCJKOutlineLightFU implements FreeType 2.13.2's afcjk.c
// FT_LOAD_TARGET_LIGHT pipeline (AF_STYLE_HANI_DFLT fallback) directly in
// unscaled FUnits for both HORZ (vertical stems) and VERT (horizontal stems).
func hintAFCJKOutlineLightFU(points []api.Vector, origX, origY []int32, origFU []api.Vector, tags []byte, contours []int, upm, xScaleFix, yScaleFix int32) error {
	cwOuter := afOutlineIsCW(origFU, contours)
	inDir, outDir, isWeak := afReloadPointsFU(origFU, tags, contours, upm)

	hintAFCJKAxisFU(points, origX, origY, origFU, tags, contours, inDir, outDir, isWeak, upm, xScaleFix, cwOuter, true)
	hintAFCJKAxisFU(points, origX, origY, origFU, tags, contours, inDir, outDir, isWeak, upm, yScaleFix, cwOuter, false)
	return nil
}

func hintAFCJKAxisFU(
	points []api.Vector,
	origX, origY []int32,
	origFU []api.Vector,
	tags []byte,
	contours []int,
	inDir, outDir []afDir,
	isWeak []bool,
	upm, axisScale int32,
	cwOuter, isHorzDim bool,
) {
	nPts := len(points)
	majorDir := afDirLeft
	if isHorzDim {
		majorDir = afDirUp
		if !cwOuter {
			majorDir = afDirDown
		}
	} else if !cwOuter {
		majorDir = afDirRight
	}

	// 1. Compute segments using FreeType's af_latin_hints_compute_segments
	// followed by afcjk.c's roundness classification (afcjk.c:791-831).
	segs := detectAFCJKSegmentsAxisFU(origFU, tags, contours, inDir, outDir, majorDir, upm, axisScale, isHorzDim)
	if len(segs) == 0 {
		return
	}

	// 2. Link segments into stems and serifs (afcjk.c:835-989).
	linkAFCJKSegmentsFU(segs, upm, axisScale, majorDir)

	// 3. Cluster segments into edges (afcjk.c:993-1256).
	edges := computeAFCJKEdgesFU(segs, upm, axisScale, majorDir)
	if len(edges) == 0 {
		return
	}

	// 4. Hint edges in CJK light mode (afcjk.c:1665-2168).
	hintAFCJKEdgesLightFU(edges, isHorzDim)

	// 5. Align edge points by shifting delta = edge.pos - edge.opos (afcjk.c:2225-2257).
	origMain := origY
	if isHorzDim {
		origMain = origX
	}
	outCoord := make([]int32, nPts)
	copy(outCoord, origMain)
	touched := make([]bool, nPts)

	for eIdx := range edges {
		e := &edges[eIdx]
		delta := e.pos - e.fpos
		for _, sIdx := range e.segIdxs {
			seg := &segs[sIdx]
			pt := seg.firstPt
			end := seg.contStart + seg.contN - 1
			for {
				outCoord[pt] += delta
				touched[pt] = true
				if pt == seg.lastPt {
					break
				}
				if pt < end {
					pt++
				} else {
					pt = seg.contStart
				}
			}
		}
	}

	// 6. Align strong points (afhints.c:1399-1563).
	alignStrongPointsAxisFU(outCoord, origMain, origFU, touched, isWeak, edges, isHorzDim)

	// 7. Align weak points via per-contour IUP (afhints.c:1673-1793).
	start := 0
	for _, end := range contours {
		if end < start || end >= nPts {
			if end >= 0 && end < nPts {
				start = end + 1
			}
			continue
		}
		n := end - start + 1
		if n < 2 {
			start = end + 1
			continue
		}
		alignAFContourWeakCoord(outCoord, origMain, nil, touched, start, n, edges, true)
		start = end + 1
	}

	if isHorzDim {
		for i := 0; i < nPts; i++ {
			points[i].X = outCoord[i]
		}
	} else {
		for i := 0; i < nPts; i++ {
			points[i].Y = outCoord[i]
		}
	}
}

// detectAFCJKSegmentsAxisFU implements af_cjk_hints_compute_segments
// (afcjk.c:791-831) using af_latin_hints_compute_segments on either axis
// followed by CJK's "round iff no two consecutive on-curve points" rule.
func detectAFCJKSegmentsAxisFU(points []api.Vector, tags []byte, contours []int, inDir, outDir []afDir, majorDir afDir, upm, axisScale int32, isHorzDim bool) []afLightSeg {
	var segs []afLightSeg
	flatThreshold := upm / 14
	absDir := func(d afDir) afDir {
		if d < 0 {
			return -d
		}
		return d
	}
	absMajor := absDir(majorDir)

	mainOf := func(i int) int32 {
		if isHorzDim {
			return points[i].X
		}
		return points[i].Y
	}
	orthoOf := func(i int) int32 {
		if isHorzDim {
			return points[i].Y
		}
		return points[i].X
	}

	start := 0
	for _, end := range contours {
		if end < start || end >= len(points) {
			if end >= 0 && end < len(points) {
				start = end + 1
			}
			continue
		}
		n := end - start + 1
		if n < 1 {
			start = end + 1
			continue
		}
		prevOf := func(idx int) int {
			if idx > start {
				return idx - 1
			}
			return end
		}
		nextOf := func(idx int) int {
			if idx < end {
				return idx + 1
			}
			return start
		}

		pt := start
		last := prevOf(pt)
		onEdge := false

		var minPos, maxPos int32 = 32000, -32000
		var minCoord, maxCoord int32 = 32000, -32000
		var minCtrl, maxCtrl bool
		var minOnCoord, maxOnCoord int32 = 32000, -32000

		prevSegIdx := -1
		var prevMinPos, prevMaxPos int32 = 32000, -32000
		var prevMinCoord, prevMaxCoord int32 = 32000, -32000
		var prevMinCtrl, prevMaxCtrl bool
		var prevMinOnCoord, prevMaxOnCoord int32 = 32000, -32000

		if absDir(outDir[last]) == absMajor && absDir(outDir[pt]) == absMajor {
			last = pt
			for {
				pt = prevOf(pt)
				if absDir(outDir[pt]) != absMajor {
					pt = nextOf(pt)
					break
				}
				if pt == last {
					break
				}
			}
		}

		last = pt
		passed := false
		segDir := absMajor
		curSegIdx := -1

		for {
			if onEdge {
				u := mainOf(pt)
				if u < minPos {
					minPos = u
				}
				if u > maxPos {
					maxPos = u
				}

				v := orthoOf(pt)
				isCtrl := !isOnCurve(tags, pt)
				if v < minCoord {
					minCoord = v
					minCtrl = isCtrl
				}
				if v > maxCoord {
					maxCoord = v
					maxCtrl = isCtrl
				}
				if !isCtrl {
					if v < minOnCoord {
						minOnCoord = v
					}
					if v > maxOnCoord {
						maxOnCoord = v
					}
				}

				if outDir[pt] != segDir || pt == last {
					cur := &segs[curSegIdx]
					if prevSegIdx < 0 || cur.firstPt != segs[prevSegIdx].lastPt {
						cur.lastPt = pt
						cur.posFU = (minPos + maxPos) >> 1
						cur.pos = afMulFix16(cur.posFU, axisScale)
						cur.deltaFU = (maxPos - minPos) >> 1
						if (minCtrl || maxCtrl) && (maxOnCoord-minOnCoord) < flatThreshold {
							cur.isRound = true
						}
						cur.minX = minCoord
						cur.maxX = maxCoord
						cur.heightFU = maxCoord - minCoord

						prevSegIdx = curSegIdx
						prevMinPos = minPos
						prevMaxPos = maxPos
						prevMinCoord = minCoord
						prevMaxCoord = maxCoord
						prevMinCtrl = minCtrl
						prevMaxCtrl = maxCtrl
						prevMinOnCoord = minOnCoord
						prevMaxOnCoord = maxOnCoord
					} else {
						prevSeg := &segs[prevSegIdx]
						if inDir[prevSeg.lastPt] == inDir[pt] {
							if prevMinPos < minPos {
								minPos = prevMinPos
							}
							if prevMaxPos > maxPos {
								maxPos = prevMaxPos
							}
							if prevMinCoord < minCoord {
								minCoord = prevMinCoord
								minCtrl = prevMinCtrl
							}
							if prevMaxCoord > maxCoord {
								maxCoord = prevMaxCoord
								maxCtrl = prevMaxCtrl
							}
							if prevMinOnCoord < minOnCoord {
								minOnCoord = prevMinOnCoord
							}
							if prevMaxOnCoord > maxOnCoord {
								maxOnCoord = prevMaxOnCoord
							}
							prevSeg.lastPt = pt
							prevSeg.posFU = (minPos + maxPos) >> 1
							prevSeg.pos = afMulFix16(prevSeg.posFU, axisScale)
							prevSeg.deltaFU = (maxPos - minPos) >> 1
							prevSeg.isRound = (minCtrl || maxCtrl) && (maxOnCoord-minOnCoord) < flatThreshold
							prevSeg.minX = minCoord
							prevSeg.maxX = maxCoord
							prevSeg.heightFU = maxCoord - minCoord
						} else {
							if abs(prevMaxCoord-prevMinCoord) > abs(maxCoord-minCoord) {
								if minPos < prevMinPos {
									prevMinPos = minPos
								}
								if maxPos > prevMaxPos {
									prevMaxPos = maxPos
								}
								prevSeg.lastPt = pt
								prevSeg.posFU = (prevMinPos + prevMaxPos) >> 1
								prevSeg.pos = afMulFix16(prevSeg.posFU, axisScale)
								prevSeg.deltaFU = (prevMaxPos - prevMinPos) >> 1
							} else {
								if prevMinPos < minPos {
									minPos = prevMinPos
								}
								if prevMaxPos > maxPos {
									maxPos = prevMaxPos
								}
								cur.lastPt = pt
								cur.posFU = (minPos + maxPos) >> 1
								cur.pos = afMulFix16(cur.posFU, axisScale)
								cur.deltaFU = (maxPos - minPos) >> 1
								if (minCtrl || maxCtrl) && (maxOnCoord-minOnCoord) < flatThreshold {
									cur.isRound = true
								}
								cur.minX = minCoord
								cur.maxX = maxCoord
								cur.heightFU = maxCoord - minCoord
								*prevSeg = *cur

								prevMinPos = minPos
								prevMaxPos = maxPos
								prevMinCoord = minCoord
								prevMaxCoord = maxCoord
								prevMinCtrl = minCtrl
								prevMaxCtrl = maxCtrl
								prevMinOnCoord = minOnCoord
								prevMaxOnCoord = maxOnCoord
							}
						}
						segs = segs[:len(segs)-1]
					}
					onEdge = false
					curSegIdx = -1
				}
			}

			if pt == last {
				if passed {
					break
				}
				passed = true
			}

			if !onEdge && (absDir(outDir[pt]) == absMajor || pt == prevOf(pt)) {
				if len(segs) > 1000 {
					return nil
				}
				segDir = outDir[pt]
				isCtrl := !isOnCurve(tags, pt)
				seg := afLightSeg{
					firstPt:   pt,
					lastPt:    pt,
					contStart: start,
					contN:     n,
					dir:       segDir,
					isTop:     segDir != afDirNone && segDir != majorDir,
					link:      -1,
					serif:     -1,
					linkScore: 32000,
					edgeIdx:   -1,
				}
				minPos, maxPos = mainOf(pt), mainOf(pt)
				minCoord, maxCoord = orthoOf(pt), orthoOf(pt)
				minCtrl, maxCtrl = isCtrl, isCtrl
				if isCtrl {
					minOnCoord, maxOnCoord = 32000, -32000
				} else {
					minOnCoord, maxOnCoord = orthoOf(pt), orthoOf(pt)
				}

				if pt == prevOf(pt) {
					seg.posFU = minPos
					seg.pos = afMulFix16(seg.posFU, axisScale)
					seg.isRound = isCtrl
					seg.minX = orthoOf(pt)
					seg.maxX = orthoOf(pt)
					seg.heightFU = 0
					segs = append(segs, seg)
					onEdge = false
					curSegIdx = -1
				} else {
					segs = append(segs, seg)
					curSegIdx = len(segs) - 1
					onEdge = true
				}
			}

			pt = nextOf(pt)
		}

		start = end + 1
	}

	// Note: In upstream FreeType's src/autofit/afcjk.c:807-841, `segments` and
	// `segment_limit = FT_OFFSET(segments, axis->num_segments)` are initialized
	// BEFORE calling `af_latin_hints_compute_segments` (while `num_segments`
	// was reset to 0 in `af_glyph_hints_reload`, afhints.c:886-888), so its
	// trailing roundness override loop executes 0 iterations and the
	// `AF_EDGE_ROUND` flags computed by `af_latin_hints_compute_segments`
	// above (`(minCtrl || maxCtrl) && (maxOnCoord-minOnCoord) < upm/14`) are
	// preserved verbatim.
	return segs
}

// linkAFCJKSegmentsFU implements FreeType 2.13.2's afcjk.c
// af_cjk_hints_link_segments verbatim.
func linkAFCJKSegmentsFU(segs []afLightSeg, upm, axisScale int32, majorDir afDir) {
	n := len(segs)
	if n > maxAFSegments {
		return
	}
	segLen := make([]int32, n)
	for i := range segs {
		segs[i].linkScore = 32000
		segs[i].link = -1
		segs[i].serif = -1
	}

	lenThreshold := (8 * upm) / 2048
	distThreshold := int64(afDivFix16(64*3, axisScale))

	for i := 0; i < n; i++ {
		if segs[i].dir != majorDir {
			continue
		}
		for j := 0; j < n; j++ {
			if j == i || segs[i].dir+segs[j].dir != 0 {
				continue
			}
			dist := int64(segs[j].posFU - segs[i].posFU)
			if dist < 0 {
				continue
			}
			lo := segs[i].minX
			if segs[j].minX > lo {
				lo = segs[j].minX
			}
			hi := segs[i].maxX
			if segs[j].maxX < hi {
				hi = segs[j].maxX
			}
			overlap := hi - lo
			if overlap >= lenThreshold {
				if dist*8 < segs[i].linkScore*9 &&
					(dist*8 < segs[i].linkScore*7 || segLen[i] < overlap) {
					segs[i].linkScore = dist
					segLen[i] = overlap
					segs[i].link = j
				}
				if dist*8 < segs[j].linkScore*9 &&
					(dist*8 < segs[j].linkScore*7 || segLen[j] < overlap) {
					segs[j].linkScore = dist
					segLen[j] = overlap
					segs[j].link = i
				}
			}
		}
	}

	// Hanzi nested stem / serif filtering (afcjk.c:912-972).
	for i := 0; i < n; i++ {
		link1 := segs[i].link
		if link1 < 0 || segs[link1].link != i || segs[link1].posFU <= segs[i].posFU {
			continue
		}
		if segs[i].linkScore >= distThreshold {
			continue
		}
		for j := 0; j < n; j++ {
			if segs[j].posFU > segs[i].posFU || i == j {
				continue
			}
			link2 := segs[j].link
			if link2 < 0 || segs[link2].link != j || segs[link2].posFU < segs[link1].posFU {
				continue
			}
			if segs[i].posFU == segs[j].posFU && segs[link1].posFU == segs[link2].posFU {
				continue
			}
			if segs[j].linkScore <= segs[i].linkScore || segs[i].linkScore*4 <= segs[j].linkScore {
				continue
			}
			if segLen[i] >= segLen[j]*3 {
				for k := 0; k < n; k++ {
					lk := segs[k].link
					if lk == j {
						segs[k].link = -1
						segs[k].serif = link1
					} else if lk == link2 {
						segs[k].link = -1
						segs[k].serif = i
					}
				}
			} else {
				segs[i].link = -1
				segs[link1].link = -1
				break
			}
		}
	}

	// One-way link -> serif assignment (afcjk.c:974-988).
	for i := 0; i < n; i++ {
		j := segs[i].link
		if j >= 0 && segs[j].link != i {
			segs[i].link = -1
			if segs[j].linkScore < distThreshold || segs[i].linkScore < segs[j].linkScore*4 {
				segs[i].serif = segs[j].link
			}
		}
	}
}

// computeAFCJKEdgesFU implements FreeType 2.13.2's afcjk.c
// af_cjk_hints_compute_edges verbatim.
func computeAFCJKEdgesFU(segs []afLightSeg, upm, axisScale int32, majorDir afDir) []afLightEdge {
	if len(segs) > maxAFSegments {
		return nil
	}
	stdw := (50 * upm) / 2048
	laxisThresh := stdw / 5
	edgeDistThresh := afMulFix16(laxisThresh, axisScale)
	if edgeDistThresh > 16 {
		edgeDistThresh = afDivFix16(16, axisScale)
	} else {
		edgeDistThresh = laxisThresh
	}

	var edges []afLightEdge
	for sIdx := range segs {
		s := &segs[sIdx]
		found := -1
		best := int32(0xFFFF)
		for eIdx := range edges {
			e := &edges[eIdx]
			if e.dir != s.dir {
				continue
			}
			dist := abs(s.posFU - e.fposFU)
			if dist < edgeDistThresh && dist < best {
				if s.link >= 0 {
					var dist2 int32
					for _, s1Idx := range e.segIdxs {
						link1 := segs[s1Idx].link
						if link1 >= 0 {
							dist2 = abs(segs[s.link].posFU - segs[link1].posFU)
							if dist2 >= edgeDistThresh {
								break
							}
						}
					}
					if dist2 >= edgeDistThresh {
						continue
					}
				}
				best = dist
				found = eIdx
			}
		}
		if found < 0 {
			e := afLightEdge{
				fpos:    afMulFix16(s.posFU, axisScale),
				fposFU:  s.posFU,
				dir:     s.dir,
				isTop:   s.dir != majorDir,
				link:    -1,
				serif:   -1,
				segIdxs: []int{sIdx},
			}
			e.pos = e.fpos
			insertAt := len(edges)
			for insertAt > 0 {
				prev := &edges[insertAt-1]
				if prev.fposFU < e.fposFU {
					break
				}
				if prev.fposFU == e.fposFU && e.dir == majorDir {
					break
				}
				insertAt--
			}
			edges = append(edges, afLightEdge{})
			copy(edges[insertAt+1:], edges[insertAt:])
			edges[insertAt] = e
		} else {
			edges[found].segIdxs = append(edges[found].segIdxs, sIdx)
		}
	}

	for eIdx := range edges {
		for _, sIdx := range edges[eIdx].segIdxs {
			segs[sIdx].edgeIdx = eIdx
		}
	}

	for eIdx := range edges {
		e := &edges[eIdx]
		roundCnt := 0
		straightCnt := 0
		for _, sIdx := range e.segIdxs {
			s := &segs[sIdx]
			if s.isRound {
				roundCnt++
			} else {
				straightCnt++
			}
			isSerif := s.serif >= 0 && segs[s.serif].edgeIdx != eIdx
			if s.link >= 0 || isSerif {
				edge2 := e.link
				seg2Idx := s.link
				if isSerif {
					seg2Idx = s.serif
					edge2 = e.serif
				}
				if edge2 >= 0 {
					edgeDelta := abs(e.fposFU - edges[edge2].fposFU)
					segDelta := abs(s.posFU - segs[seg2Idx].posFU)
					if segDelta < edgeDelta {
						edge2 = segs[seg2Idx].edgeIdx
					}
				} else {
					edge2 = segs[seg2Idx].edgeIdx
				}
				if isSerif {
					e.serif = edge2
				} else {
					e.link = edge2
				}
			}
		}
		e.isRound = roundCnt > 0 && roundCnt >= straightCnt
		if e.serif >= 0 && e.link >= 0 {
			e.serif = -1
		}
	}

	return edges
}

// afCJKHintNormalStemFU implements FreeType 2.13.2's afcjk.c
// af_hint_normal_stem in FT_LOAD_TARGET_LIGHT mode (no stem-width adjustment).
func afCJKHintNormalStemFU(edge, edge2 *afLightEdge, anchor int32, isHorzDim bool) int32 {
	const (
		maxHorzGap  int32 = 9
		maxVertGap  int32 = 15
		maxDeltaAbs int32 = 14
	)
	var threshold int32
	if edge.isRound && edge2.isRound {
		if !isHorzDim {
			threshold = 64 - maxHorzGap
		} else {
			threshold = 64 - maxVertGap
		}
	} else {
		if !isHorzDim {
			threshold = 64 - maxHorzGap/3
		} else {
			threshold = 64 - maxVertGap/3
		}
	}

	orgLen := edge2.fpos - edge.fpos
	curLen := orgLen
	orgCenter := (edge.fpos+edge2.fpos)/2 + anchor
	curPos1 := orgCenter - curLen/2
	curPos2 := curPos1 + curLen
	dOff1 := curPos1 - (curPos1 &^ 63)
	dOff2 := curPos2 - (curPos2 &^ 63)
	uOff1 := 64 - dOff1
	uOff2 := 64 - dOff2
	var delta int32

	if dOff1 != 0 && dOff2 != 0 {
		if curLen <= threshold {
			if dOff2 < curLen {
				if uOff1 <= dOff2 {
					delta = uOff1
				} else {
					delta = -dOff2
				}
			}
		} else if !(threshold < 64 && (dOff1 >= threshold || uOff1 >= threshold || dOff2 >= threshold || uOff2 >= threshold)) {
			offset := curLen & 63
			skip := false
			if offset < 32 {
				if uOff1 <= offset || dOff2 <= offset {
					skip = true
				}
			} else {
				offset = 64 - threshold
			}
			if !skip {
				d1 := threshold - uOff1
				u1 := uOff1 - offset
				u2 := threshold - dOff2
				d2 := dOff2 - offset
				if d1 <= u1 {
					u1 = -d1
				}
				if d2 <= u2 {
					u2 = -d2
				}
				if abs(u1) <= abs(u2) {
					delta = u1
				} else {
					delta = u2
				}
			}
		}
	}

	if delta > maxDeltaAbs {
		delta = maxDeltaAbs
	} else if delta < -maxDeltaAbs {
		delta = -maxDeltaAbs
	}

	curPos1 += delta
	if edge.fpos < edge2.fpos {
		edge.pos = curPos1
		edge2.pos = curPos1 + curLen
	} else {
		edge.pos = curPos1 + curLen
		edge2.pos = curPos1
	}
	return delta
}

// hintAFCJKEdgesLightFU implements FreeType 2.13.2's afcjk.c af_cjk_hint_edges
// in FT_LOAD_TARGET_LIGHT mode (no blue zones).
func hintAFCJKEdgesLightFU(edges []afLightEdge, isHorzDim bool) {
	n := len(edges)
	if n == 0 {
		return
	}
	anchorIdx := -1
	var delta int32
	skipped := 0
	hasLastStem := false
	var lastStemPos int32

	for i := 0; i < n; i++ {
		e := &edges[i]
		if e.isDone {
			continue
		}
		e2Idx := e.link
		if e2Idx < 0 {
			skipped++
			continue
		}
		e2 := &edges[e2Idx]
		if hasLastStem && (e.pos < lastStemPos+64 || e2.pos < lastStemPos+64) {
			skipped++
			continue
		}
		if e2Idx < i {
			e.pos = e2.pos + (e.fpos - e2.fpos)
			e.isDone = true
			hasLastStem = true
			lastStemPos = e.pos
			continue
		}
		if isHorzDim && anchorIdx < 0 {
			delta = afCJKHintNormalStemFU(e, e2, 0, true)
		} else {
			afCJKHintNormalStemFU(e, e2, delta, isHorzDim)
		}
		anchorIdx = i
		e.isDone = true
		e2.isDone = true
		hasLastStem = true
		lastStemPos = e2.pos
	}

	// Lowercase 'm' symmetry adjustment for HORZ (afcjk.c:2051-2097).
	if isHorzDim && (n == 6 || n == 12) {
		var i1, i2, i3 int
		if n == 6 {
			i1, i2, i3 = 0, 2, 4
		} else {
			i1, i2, i3 = 1, 5, 9
		}
		dist1 := edges[i2].fpos - edges[i1].fpos
		dist2 := edges[i3].fpos - edges[i2].fpos
		span := abs(dist1 - dist2)
		if edges[i1].link == i1+1 && edges[i2].link == i2+1 && edges[i3].link == i3+1 && span < 8 {
			d := edges[i3].pos - (2*edges[i2].pos - edges[i1].pos)
			edges[i3].pos -= d
			if edges[i3].link >= 0 {
				edges[edges[i3].link].pos -= d
			}
			if n == 12 {
				edges[8].pos -= d
				edges[11].pos -= d
			}
			edges[i3].isDone = true
			if edges[i3].link >= 0 {
				edges[edges[i3].link].isDone = true
			}
		}
	}

	if skipped == 0 {
		return
	}

	// Pass 3a: Serif edges (afcjk.c:2106-2117).
	for i := 0; i < n; i++ {
		e := &edges[i]
		if e.isDone {
			continue
		}
		if e.serif >= 0 {
			base := &edges[e.serif]
			e.pos = base.pos + (e.fpos - base.fpos)
			e.isDone = true
			skipped--
		}
	}
	if skipped == 0 {
		return
	}

	// Pass 3b: Remaining unhinted edges interpolated in fposFU (afcjk.c:2122-2157).
	for i := 0; i < n; i++ {
		e := &edges[i]
		if e.isDone {
			continue
		}
		before := -1
		for k := i - 1; k >= 0; k-- {
			if edges[k].isDone {
				before = k
				break
			}
		}
		after := -1
		for k := i + 1; k < n; k++ {
			if edges[k].isDone {
				after = k
				break
			}
		}
		if before >= 0 || after >= 0 {
			if before < 0 {
				base := &edges[after]
				e.pos = base.pos + (e.fpos - base.fpos)
			} else if after < 0 {
				base := &edges[before]
				e.pos = base.pos + (e.fpos - base.fpos)
			} else {
				e1, e2 := &edges[before], &edges[after]
				if e2.fposFU == e1.fposFU {
					e.pos = e1.pos
				} else {
					e.pos = e1.pos + mulDivRound26(e.fposFU-e1.fposFU, e2.pos-e1.pos, e2.fposFU-e1.fposFU)
				}
			}
		}
	}
}

func alignStrongPointsAxisFU(outCoord, origMain []int32, origFU []api.Vector, touched, isWeak []bool, edges []afLightEdge, isHorzDim bool) {
	nEdges := len(edges)
	if nEdges == 0 {
		return
	}
	for i := range outCoord {
		if touched[i] || isWeak[i] {
			continue
		}
		u := origFU[i].Y
		if isHorzDim {
			u = origFU[i].X
		}
		ou := origMain[i]
		fu := u

		first := &edges[0]
		if u <= first.fposFU {
			outCoord[i] = first.pos - (first.fpos - ou)
			touched[i] = true
			continue
		}
		last := &edges[nEdges-1]
		if u >= last.fposFU {
			outCoord[i] = last.pos + (ou - last.fpos)
			touched[i] = true
			continue
		}

		minIdx := 0
		maxIdx := nEdges
		exact := false
		if maxIdx <= 8 {
			nn := 0
			for ; nn < maxIdx; nn++ {
				if edges[nn].fposFU >= u {
					break
				}
			}
			if nn < maxIdx && edges[nn].fposFU == u {
				outCoord[i] = edges[nn].pos
				exact = true
			}
			minIdx = nn
		} else {
			for minIdx < maxIdx {
				mid := (maxIdx + minIdx) >> 1
				fpos := edges[mid].fposFU
				if u < fpos {
					maxIdx = mid
				} else if u > fpos {
					minIdx = mid + 1
				} else {
					outCoord[i] = edges[mid].pos
					exact = true
					break
				}
			}
		}
		if !exact && minIdx > 0 && minIdx < nEdges {
			before := &edges[minIdx-1]
			after := &edges[minIdx]
			if before.scale == 0 {
				before.scale = afDivFix16(after.pos-before.pos, after.fposFU-before.fposFU)
			}
			outCoord[i] = before.pos + afMulFix16(fu-before.fposFU, before.scale)
		}
		touched[i] = true
	}
}

func hintAFCJKAxis(
	points []api.Vector,
	tags []byte,
	contours []int,
	inDir, outDir []afDir,
	isWeak []bool,
	origX, origY []int32,
	origXFU, origYFU []int32,
	size, upm, xScaleFix, yScaleFix int32,
	cwOuter bool,
	isHorzDim bool,
	useFU bool,
) {
	nPts := len(points)
	origMain := origY
	origOrtho := origX
	origMainFU := origYFU
	origOrthoFU := origXFU
	axisScale := yScaleFix
	if isHorzDim {
		origMain = origX
		origOrtho = origY
		origMainFU = origXFU
		origOrthoFU = origYFU
		axisScale = xScaleFix
	}

	geomMain := origMain
	geomOrtho := origOrtho
	if useFU {
		geomMain = origMainFU
		geomOrtho = origOrthoFU
	}

	segs := detectAFCJKSegmentsAxis(geomMain, geomOrtho, tags, contours, inDir, outDir, cwOuter, isHorzDim, useFU, upm, axisScale)
	if len(segs) == 0 {
		return
	}

	linkAFCJKSegmentsAxis(segs, size, useFU, upm)

	edgeDistThresh := estimateAFEdgeDistThreshold(segs, size, size*64)
	edges := computeAFHorizontalEdges(segs, edgeDistThresh, useFU, axisScale)
	if len(edges) == 0 {
		return
	}

	hintAFCJKEdgesLight(edges, isHorzDim)

	// Pass 1: Shift edge points by delta = e.pos - e.fpos (preserving curved
	// segment shapes rather than flattening points onto e.pos).
	touched := make([]bool, nPts)
	outCoord := make([]int32, nPts)
	copy(outCoord, origMain)

	for eIdx := range edges {
		e := &edges[eIdx]
		delta := e.pos - e.fpos
		for _, sIdx := range e.segIdxs {
			for _, pIdx := range segs[sIdx].points {
				outCoord[pIdx] = origMain[pIdx] + delta
				touched[pIdx] = true
			}
		}
	}

	sortedEdges := make([]afLightEdge, len(edges))
	copy(sortedEdges, edges)
	sort.SliceStable(sortedEdges, func(i, j int) bool {
		if useFU {
			return sortedEdges[i].fposFU < sortedEdges[j].fposFU
		}
		return sortedEdges[i].fpos < sortedEdges[j].fpos
	})

	// Pass 2: Strong points interpolated against sorted edges.
	for i := 0; i < nPts; i++ {
		if touched[i] || isWeak[i] {
			continue
		}
		if useFU {
			outCoord[i] = interpAFEdgesFU(origMainFU[i], origMain[i], sortedEdges)
		} else {
			outCoord[i] = interpAFEdges(origMain[i], sortedEdges)
		}
		touched[i] = true
	}

	// Pass 3: Weak points via per-contour IUP.
	start := 0
	for _, end := range contours {
		if end < start || end >= nPts {
			if end >= 0 && end < nPts {
				start = end + 1
			}
			continue
		}
		n := end - start + 1
		if n < 2 {
			start = end + 1
			continue
		}
		alignAFContourWeakCoord(outCoord, origMain, origMainFU, touched, start, n, sortedEdges, useFU)
		start = end + 1
	}

	if isHorzDim {
		for i := 0; i < nPts; i++ {
			points[i].X = outCoord[i]
		}
	} else {
		for i := 0; i < nPts; i++ {
			points[i].Y = outCoord[i]
		}
	}
}

func detectAFCJKSegmentsAxis(
	origMain, origOrtho []int32,
	tags []byte,
	contours []int,
	inDir, outDir []afDir,
	cwOuter bool,
	isHorzDim bool,
	useFU bool,
	upm, axisScale int32,
) []afLightSeg {
	var segs []afLightSeg
	dirA, dirB := afDirRight, afDirLeft
	if isHorzDim {
		dirA, dirB = afDirUp, afDirDown
	}
	flatLineMinSpan := int32(12)
	if useFU {
		flatLineMinSpan = (8 * upm) / 2048
		if flatLineMinSpan < 1 {
			flatLineMinSpan = 1
		}
	}

	start := 0
	for _, end := range contours {
		if end < start || end >= len(origMain) {
			if end >= 0 && end < len(origMain) {
				start = end + 1
			}
			continue
		}
		n := end - start + 1
		if n < 3 {
			start = end + 1
			continue
		}

		firstOff := 0
		for off := 0; off < n; off++ {
			i := start + off
			if inDir[i] != outDir[i] {
				firstOff = off
				break
			}
		}

		step := 0
		for step < n {
			off := (firstOff + step) % n
			i := start + off
			d := outDir[i]
			if d != dirA && d != dirB {
				step++
				continue
			}

			runPts := []int{i}
			runSteps := 0
			for runSteps < n {
				nextOff := (firstOff + step + runSteps + 1) % n
				nextIdx := start + nextOff
				runPts = append(runPts, nextIdx)
				runSteps++
				// Allow duplicate consecutive points inside the same run.
				if origMain[nextIdx] == origMain[runPts[len(runPts)-2]] &&
					origOrtho[nextIdx] == origOrtho[runPts[len(runPts)-2]] {
					if outDir[nextIdx] != d {
						break
					}
					continue
				}
				if outDir[nextIdx] != d {
					break
				}
			}

			minO, maxO := origOrtho[runPts[0]], origOrtho[runPts[0]]
			minM, maxM := origMain[runPts[0]], origMain[runPts[0]]
			hasOff := false
			for _, pIdx := range runPts {
				if origOrtho[pIdx] < minO {
					minO = origOrtho[pIdx]
				}
				if origOrtho[pIdx] > maxO {
					maxO = origOrtho[pIdx]
				}
				if origMain[pIdx] < minM {
					minM = origMain[pIdx]
				}
				if origMain[pIdx] > maxM {
					maxM = origMain[pIdx]
				}
				if !isOnCurve(tags, pIdx) {
					hasOff = true
				}
			}
			spanO := maxO - minO
			if !useFU && spanO < 12 && !hasOff {
				step += runSteps
				continue
			}

			posRaw := (minM + maxM) >> 1
			posScaled := posRaw
			var posFU int32
			if useFU {
				posFU = posRaw
				posScaled = afMulFix16(posFU, axisScale)
			}

			hasFlatLine := false
			for k := 0; k+1 < len(runPts); k++ {
				if isOnCurve(tags, runPts[k]) && isOnCurve(tags, runPts[k+1]) &&
					abs(origOrtho[runPts[k+1]]-origOrtho[runPts[k]]) >= flatLineMinSpan {
					hasFlatLine = true
					break
				}
			}
			firstP := runPts[0]
			lastP := runPts[len(runPts)-1]
			prevOutIdx := start + ((firstP - start + n - 1) % n)
			nextOutIdx := start + ((lastP - start + 1) % n)
			isRound := !hasFlatLine && (hasOff || !isOnCurve(tags, prevOutIdx) || !isOnCurve(tags, nextOutIdx))

			var isSecond bool
			if isHorzDim {
				// CW outer: Up=left(false), Down=right(true); CCW outer: Down=left(false), Up=right(true).
				isSecond = (cwOuter && d == afDirDown) || (!cwOuter && d == afDirUp)
			} else {
				// CW outer: Right=top(true), Left=bottom(false); CCW outer: Left=top(true), Right=bottom(false).
				isSecond = (cwOuter && d == afDirRight) || (!cwOuter && d == afDirLeft)
			}

			if len(segs) >= maxAFSegments {
				return nil
			}
			segs = append(segs, afLightSeg{
				points:  runPts,
				dir:     d,
				isTop:   isSecond,
				isRound: isRound,
				pos:     posScaled,
				posFU:   posFU,
				minX:    minO,
				maxX:    maxO,
				link:    -1,
				serif:   -1,
				edgeIdx: -1,
			})
			step += runSteps
		}
		start = end + 1
	}
	return segs
}

func linkAFCJKSegmentsAxis(segs []afLightSeg, size int32, useFU bool, upm int32) {
	n := len(segs)
	if n > maxAFSegments {
		return
	}
	bestScore := make([]int64, n)
	for i := range bestScore {
		bestScore[i] = 1 << 60
	}
	var maxStemW, maxSerifW int32
	if useFU {
		maxStemW = upm
		if maxStemW < 64 {
			maxStemW = 64
		}
		maxSerifW = upm / 3
		if maxSerifW < 32 {
			maxSerifW = 32
		}
	} else {
		maxStemW = size * 64
		if maxStemW < 8*64 {
			maxStemW = 8 * 64
		}
		maxSerifW = size * 64 / 3
		if maxSerifW < 4*64 {
			maxSerifW = 4 * 64
		}
	}

	for i := 0; i < n; i++ {
		if segs[i].isTop {
			continue
		}
		for j := 0; j < n; j++ {
			if !segs[j].isTop {
				continue
			}
			var dist int32
			if useFU {
				dist = segs[j].posFU - segs[i].posFU
			} else {
				dist = segs[j].pos - segs[i].pos
			}
			if dist <= 0 || dist > maxStemW {
				continue
			}
			loO := segs[i].minX
			if segs[j].minX > loO {
				loO = segs[j].minX
			}
			hiO := segs[i].maxX
			if segs[j].maxX < hiO {
				hiO = segs[j].maxX
			}
			overlap := hiO - loO
			if overlap <= 0 {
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

	for i := 0; i < n; i++ {
		j := segs[i].link
		if j >= 0 && segs[j].link != i {
			var d int32
			if useFU {
				d = abs(segs[j].posFU - segs[i].posFU)
			} else {
				d = abs(segs[j].pos - segs[i].pos)
			}
			if d <= maxSerifW {
				segs[i].serif = j
			}
			segs[i].link = -1
		}
	}
}

// afCJKLightStemDelta computes the FreeType afcjk.c af_hint_normal_stem
// light-mode shift (clamped to ±14 = AF_LIGHT_MODE_MAX_DELTA_ABS).
func afCJKLightStemDelta(pos1, pos2 int32, round1, round2 bool, maxGap int32) int32 {
	const maxDeltaAbs int32 = 14
	stemLen := pos2 - pos1
	if stemLen <= 0 {
		return 0
	}
	// Match FreeType afcjk.c: only relax gap tolerance from maxGap/3 to maxGap
	// when both opposing edges of the stem are round; any flat edge snaps tightly.
	thresh := maxGap / 3
	if round1 && round2 {
		thresh = maxGap
	}

	var delta int32
	if stemLen < 64-thresh {
		// Thin stem (< ~1px): leave untouched if it fits inside a single pixel;
		// otherwise push/pull across the straddled pixel boundary.
		p1Floor := pos1 &^ 63
		p2Ceil := p1Floor + 64
		if pos2 <= p2Ceil {
			return 0
		}
		d1 := p2Ceil - pos1
		d2 := p2Ceil - pos2
		if abs(d1) < abs(d2) {
			delta = d1
		} else {
			delta = d2
		}
	} else {
		// Stem >= ~1px: if fractional part < 0.5px and already spans floor(len/64)
		// full pixels, leave untouched.
		if (stemLen&63) < 32 && stemLen >= 64 {
			fullPx := ((pos2 &^ 63) - ((pos1 + 63) &^ 63)) >> 6
			if fullPx >= (stemLen >> 6) {
				return 0
			}
		}
		bandDelta := func(p int32) int32 {
			r := p & 63
			if r <= thresh || r >= 64-thresh {
				return 0
			}
			if r <= 32 {
				return thresh - r
			}
			return (64 - thresh) - r
		}
		d1 := bandDelta(pos1)
		d2 := bandDelta(pos2)
		if abs(d1) <= abs(d2) {
			delta = d1
		} else {
			delta = d2
		}
	}

	if delta > maxDeltaAbs {
		delta = maxDeltaAbs
	} else if delta < -maxDeltaAbs {
		delta = -maxDeltaAbs
	}
	return delta
}

func hintAFCJKEdgesLight(edges []afLightEdge, isHorzDim bool) {
	n := len(edges)
	if n == 0 {
		return
	}
	// FreeType afcjk.c constants:
	// AF_LIGHT_MODE_MAX_VERT_GAP = 15 (X-axis / vertical stems)
	// AF_LIGHT_MODE_MAX_HORZ_GAP =  9 (Y-axis / horizontal stems)
	maxGap := int32(9)
	if isHorzDim {
		maxGap = 15
	}

	anchorIdx := -1
	lastEdgeIdx := -1

	// Pass 1: Hint non-nested linked stem pairs in ascending order.
	for i := 0; i < n; i++ {
		if i < lastEdgeIdx {
			continue
		}
		e1 := &edges[i]
		if e1.isTop || e1.link < 0 {
			continue
		}
		j := e1.link
		if j <= i || j >= n {
			continue
		}
		e2 := &edges[j]
		if e2.fpos <= e1.fpos {
			continue
		}

		var baseDelta int32
		if isHorzDim && anchorIdx >= 0 {
			baseDelta = edges[anchorIdx].pos - edges[anchorIdx].fpos
		}
		d := afCJKLightStemDelta(e1.fpos+baseDelta, e2.fpos+baseDelta, e1.isRound, e2.isRound, maxGap)
		totalDelta := baseDelta + d
		e1.pos = e1.fpos + totalDelta
		e2.pos = e2.fpos + totalDelta
		e1.isDone = true
		e2.isDone = true
		lastEdgeIdx = j
		if anchorIdx < 0 {
			anchorIdx = i
		}
	}

	// Pass 2: Interpolate/extrapolate remaining unhinted (serif, nested, or
	// standalone) edges against done edges.
	for i := 0; i < n; i++ {
		e := &edges[i]
		if e.isDone {
			continue
		}
		if e.serif >= 0 && e.serif < n && edges[e.serif].isDone {
			base := &edges[e.serif]
			e.pos = base.pos + (e.fpos - base.fpos)
			e.isDone = true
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
				e.pos = e1.pos + mulDivRound26(e.fpos-e1.fpos, e2.pos-e1.pos, e2.fpos-e1.fpos)
			} else {
				e.pos = e1.pos
			}
		case before >= 0:
			e.pos = edges[before].pos + (e.fpos - edges[before].fpos)
		case after >= 0:
			e.pos = edges[after].pos + (e.fpos - edges[after].fpos)
		default:
			e.pos = e.fpos
		}
		e.isDone = true
	}
}

func alignAFContourWeakCoord(outCoord, origCoord, origCoordFU []int32, touched []bool, start, n int, sortedEdges []afLightEdge, useFU bool) {
	firstTouched := -1
	for off := 0; off < n; off++ {
		if touched[start+off] {
			firstTouched = off
			break
		}
	}
	if firstTouched < 0 {
		// Match FreeType afhints.c af_glyph_hints_align_weak_points:
		// contours with no touched points are left untouched.
		return
	}

	var touchedOffs []int
	for k := 0; k < n; k++ {
		off := (firstTouched + k) % n
		if touched[start+off] {
			touchedOffs = append(touchedOffs, off)
		}
	}

	if len(touchedOffs) == 1 {
		ref := start + touchedOffs[0]
		delta := outCoord[ref] - origCoord[ref]
		for off := 0; off < n; off++ {
			idx := start + off
			if !touched[idx] {
				outCoord[idx] = origCoord[idx] + delta
			}
		}
		return
	}

	for ti := 0; ti < len(touchedOffs); ti++ {
		off1 := touchedOffs[ti]
		off2 := touchedOffs[(ti+1)%len(touchedOffs)]
		p1 := start + off1
		p2 := start + off2

		org1, cur1 := origCoord[p1], outCoord[p1]
		org2, cur2 := origCoord[p2], outCoord[p2]
		if org1 > org2 {
			org1, org2 = org2, org1
			cur1, cur2 = cur2, cur1
		}
		delta1 := cur1 - org1
		delta2 := cur2 - org2
		var iupScale int32
		if org2 > org1 {
			iupScale = afDivFix16(cur2-cur1, org2-org1)
		}

		curOff := (off1 + 1) % n
		for curOff != off2 {
			idx := start + curOff
			if !touched[idx] {
				c := origCoord[idx]
				switch {
				case c <= org1:
					outCoord[idx] = c + delta1
				case c >= org2:
					outCoord[idx] = c + delta2
				case org2 > org1:
					outCoord[idx] = cur1 + afMulFix16(c-org1, iupScale)
				default:
					outCoord[idx] = cur1
				}
			}
			curOff = (curOff + 1) % n
		}
	}
}
