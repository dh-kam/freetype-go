package autofit

import (
	"math"
	"math/bits"
	"sort"

	"github.com/dh-kam/freetype-go/api"
)

const (
	maxAFSegments     = 1000
	maxLightBlueZones = 64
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
	if h == nil || outline == nil || size < 6 {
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
			if len(blueZones) > maxLightBlueZones {
				blueZones = blueZones[:maxLightBlueZones]
			}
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
	if h == nil || outline == nil || size < 6 {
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
	if h == nil {
		return nil
	}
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
	totalWeight int64
	flatWeight  int64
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
	return clampInt64ToInt32((int64(v) + 32) &^ 63)
}

// roundHalf26Dot6 rounds to the nearest half-pixel (32-unit) grid point.
func roundHalf26Dot6(v int32) int32 {
	return clampInt64ToInt32((int64(v) + 16) &^ 31)
}

func detectHorizontalFeatures(points []api.Vector, tags []byte, contours []int) []lightFeature {
	var features []lightFeature
	start := 0
	for _, end := range contours {
		if end < start || end >= len(points) {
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
				dy := absDiff32(pNext.Y, p.Y)
				dx := absDiff32(pNext.X, p.X)
				if dy <= 8 && dx >= 24 {
					// Classify top vs bottom face via contour winding.
					// For CCW (area2 > 0), rightward edge is bottom, leftward is top.
					// For CW (area2 < 0), rightward edge is top, leftward is bottom.
					rightward := pNext.X > p.X
					isTop := (area2 < 0 && rightward) || (area2 > 0 && !rightward)
					weight := dx
					if weight > math.MaxInt32 {
						weight = math.MaxInt32
					}
					features = append(features, lightFeature{
						y:      int32((int64(p.Y) + int64(pNext.Y)) / 2),
						weight: int32(weight),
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
			if (isOnCurve(tags, next) && absDiff32(pNext.Y, p.Y) <= 8 && absDiff32(pNext.X, p.X) >= 24) ||
				(isOnCurve(tags, prev) && absDiff32(pPrev.Y, p.Y) <= 8 && absDiff32(pPrev.X, p.X) >= 24) {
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
			dxPrev := absDiff32(p.X, pPrev.X)
			dyPrev := absDiff32(p.Y, pPrev.Y)
			dxNext := absDiff32(pNext.X, p.X)
			dyNext := absDiff32(pNext.Y, p.Y)

			hasCurvedNeighbor := !isOnCurve(tags, prev) || !isOnCurve(tags, next)
			tangentFlat := (dyPrev*2 <= dxPrev || dyPrev <= 8) && (dyNext*2 <= dxNext || dyNext <= 8)
			if !hasCurvedNeighbor && !tangentFlat {
				continue
			}

			span := dxPrev + dxNext
			if span < 16 {
				span = 16
			}
			if span > math.MaxInt32 {
				span = math.MaxInt32
			}
			features = append(features, lightFeature{
				y:      p.Y,
				weight: int32(span),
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

	const mergeTol int64 = 20 // ~0.31px
	edges := make([]lightEdge, 0, len(features))
	for _, f := range features {
		w2 := int64(f.weight)
		if w2 < 0 {
			w2 = 0
		}
		if len(edges) > 0 {
			last := &edges[len(edges)-1]
			if absDiff32(f.y, last.origY) <= mergeTol {
				delta := int64(f.y) - int64(last.origY)
				if last.totalWeight <= math.MaxInt64-w2 {
					totalW := last.totalWeight + w2
					if totalW > 0 {
						rem := delta * w2
						q := rem / totalW
						r := rem % totalW
						newY := int64(last.origY) + q
						if newY < 0 && r > 0 {
							newY++
						}
						last.origY = clampInt64ToInt32(newY)
					}
					last.totalWeight = totalW
				} else {
					last.totalWeight = math.MaxInt64
				}
				if f.y < last.minY {
					last.minY = f.y
				}
				if f.y > last.maxY {
					last.maxY = f.y
				}
				if f.kind == lightFeatureFlat {
					if last.flatWeight <= math.MaxInt64-w2 {
						last.flatWeight += w2
					} else {
						last.flatWeight = math.MaxInt64
					}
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
			totalWeight: w2,
			count:       1,
		}
		if f.kind == lightFeatureFlat {
			e.flatWeight = w2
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
	if len(blueZones) > maxLightBlueZones {
		blueZones = blueZones[:maxLightBlueZones]
	}
	// 1. Blue-zone snapping: when font-level blue zones are provided, snap edges
	//    falling within each zone's capture band to the zone's fitted pixel Y.
	//    Otherwise fall back to baseline-only snapping near Y=0.
	if len(blueZones) > 0 {
		const blueFuzz int64 = 16 // 0.25px capture fuzz around [min(Ref,Shoot), max(Ref,Shoot)]
		for i := range edges {
			bestIdx := -1
			bestDist := int64(1 << 30)
			for bIdx, bz := range blueZones {
				lo, hi := bz.Ref, bz.Shoot
				if lo > hi {
					lo, hi = hi, lo
				}
				if int64(edges[i].origY) < int64(lo)-blueFuzz || int64(edges[i].origY) > int64(hi)+blueFuzz {
					continue
				}
				if bz.IsTop && edges[i].topVotes == 0 && edges[i].flatWeight == 0 {
					continue
				}
				if !bz.IsTop && edges[i].bottomVotes == 0 && edges[i].flatWeight == 0 {
					continue
				}
				dist := absDiff32(edges[i].origY, bz.Ref)
				if dShoot := absDiff32(edges[i].origY, bz.Shoot); dShoot < dist {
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
				if int64(hi)-int64(lo) < 48 {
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
		score     int64
	}
	var stems []stemCandidate
	for i := 0; i < len(edges); i++ {
		if edges[i].bottomVotes == 0 && edges[i].flatWeight == 0 {
			continue
		}
		for j := i + 1; j < len(edges); j++ {
			w := int64(edges[j].origY) - int64(edges[i].origY)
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
			score := edges[i].flatWeight
			if score <= math.MaxInt64-edges[j].flatWeight {
				score += edges[j].flatWeight
			} else {
				score = math.MaxInt64
			}
			stems = append(stems, stemCandidate{
				bottomIdx: i,
				topIdx:    j,
				width:     int32(w),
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
		if stdHW26 >= 32 && absDiff32(stemW, stdHW26) <= 16 {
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
			t.snappedY = clampInt64ToInt32(int64(b.snappedY) + int64(stemW))
			t.isSnapped = true
		} else if t.isSnapped && !b.isSnapped {
			b.snappedY = clampInt64ToInt32(int64(t.snappedY) - int64(stemW))
			b.isSnapped = true
		} else if !b.isSnapped && !t.isSnapped {
			// Anchor on the edge closer to an integer pixel (tie-break to bottom edge).
			bErr := absDiff32(b.origY, round26Dot6(b.origY))
			tErr := absDiff32(t.origY, round26Dot6(t.origY))
			if bErr <= tErr {
				b.snappedY = round26Dot6(b.origY)
				t.snappedY = clampInt64ToInt32(int64(b.snappedY) + int64(stemW))
			} else {
				t.snappedY = round26Dot6(t.origY)
				b.snappedY = clampInt64ToInt32(int64(t.snappedY) - int64(stemW))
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

func mulDivRound64(a, b, c int64) int64 {
	if a == 0 || b == 0 || c == 0 {
		return 0
	}
	neg := (a < 0) != (b < 0)
	if c < 0 {
		neg = !neg
	}
	abs64 := func(v int64) uint64 {
		if v < 0 {
			return uint64(-v)
		}
		return uint64(v)
	}
	ua, ub, uc := abs64(a), abs64(b), abs64(c)
	hi, lo := bits.Mul64(ua, ub)
	lo, carry := bits.Add64(lo, uc/2, 0)
	hi += carry
	if hi >= uc {
		if neg {
			return math.MinInt64
		}
		return math.MaxInt64
	}
	q, _ := bits.Div64(hi, lo, uc)
	if neg {
		if q >= 1<<63 {
			return math.MinInt64
		}
		return -int64(q)
	}
	if q >= 1<<63 {
		return math.MaxInt64
	}
	return int64(q)
}

func applyLightYInterpolation(points []api.Vector, snapped []snappedYEdge) {
	first := snapped[0]
	last := snapped[len(snapped)-1]
	firstDelta := int64(first.snappedY) - int64(first.origY)
	lastDelta := int64(last.snappedY) - int64(last.origY)

	for i := range points {
		y := points[i].Y
		if first.hasBand && y >= first.minY && y <= first.maxY {
			points[i].Y = first.snappedY
			continue
		}
		if y <= first.origY {
			if first.hasBand && first.minY < first.origY {
				points[i].Y = clampInt64ToInt32(int64(y) + (int64(first.snappedY) - int64(first.minY)))
			} else {
				points[i].Y = clampInt64ToInt32(int64(y) + firstDelta)
			}
			continue
		}
		if last.hasBand && y >= last.minY && y <= last.maxY {
			points[i].Y = last.snappedY
			continue
		}
		if y >= last.origY {
			if last.hasBand && last.maxY > last.origY {
				points[i].Y = clampInt64ToInt32(int64(y) + (int64(last.snappedY) - int64(last.maxY)))
			} else {
				points[i].Y = clampInt64ToInt32(int64(y) + lastDelta)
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
		origSpan := int64(e2.origY) - int64(e1.origY)
		if origSpan <= 0 {
			points[i].Y = e1.snappedY
			continue
		}
		newSpan := int64(e2.snappedY) - int64(e1.snappedY)
		offset := int64(y) - int64(e1.origY)
		// Rounded integer interpolation in 26.6 fixed point (128-bit safe).
		scaled := mulDivRound64(offset, newSpan, origSpan)
		points[i].Y = clampInt64ToInt32(int64(e1.snappedY) + scaled)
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
	rawZones := metrics.BlueZones
	if len(rawZones) > maxLightBlueZones {
		rawZones = rawZones[:maxLightBlueZones]
	}
	zones := make([]LightBlueZone, len(rawZones))
	copy(zones, rawZones)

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
