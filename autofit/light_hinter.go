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
	snappedY int32
}

func round26Dot6(v int32) int32 {
	if v >= 0 {
		return (v + 32) &^ 63
	}
	return -((-v + 32) &^ 63)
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
	// 1. Baseline blue-zone snapping: edges very close to Y=0 snap to 0.
	for i := range edges {
		if edges[i].origY >= -28 && edges[i].origY <= 16 && (edges[i].flatWeight > 0 || edges[i].totalWeight >= 64) {
			edges[i].snappedY = 0
			edges[i].isSnapped = true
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
		if stemW < 64 {
			stemW = 64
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
			snappedY: e.snappedY,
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
		if y <= first.origY {
			points[i].Y = y + firstDelta
			continue
		}
		if y >= last.origY {
			points[i].Y = y + lastDelta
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
