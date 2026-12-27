package autofit

import (
	"math"
	"sort"

	"github.com/dh-kam/freetype-go/api"
)

const (
	maxAutofitEdges      = 1000
	maxAutofitEdgePoints = 16384
	maxAutofitStems      = 4000
)

// Edge represents a collection of segments sharing a similar coordinate.
type Edge struct {
	Pos    int32
	Points []int // indices of points forming this edge
}

// Stem represents a pair of parallel edges.
type Stem struct {
	E1, E2 int // indices in the edges slice
	Width  int32
}

// HintingMetrics holds global font metrics calculated for auto-hinting.
type HintingMetrics struct {
	StandardWidth  int32
	StandardHeight int32
	BlueZones      []int32
}

// HintingData holds point-level hinting data for a specific glyph.
type HintingData struct {
	Edges []Edge
	Stems []Stem
}

// AutoHinter implements api.Hinter using a heuristic grid-fitting algorithm.
type AutoHinter struct {
	system  api.FreetypeSystem
	metrics HintingMetrics
}

// NewAutoHinter creates a new auto-hinter instance.
func NewAutoHinter(sys api.FreetypeSystem) api.Hinter {
	return &AutoHinter{
		system: sys,
		metrics: HintingMetrics{
			StandardWidth:  64, // 1 pixel default
			StandardHeight: 64, // 1 pixel default
		},
	}
}

func abs(x int32) int32 {
	if x == math.MinInt32 {
		return math.MaxInt32
	}
	if x < 0 {
		return -x
	}
	return x
}

func isOnCurve(tags []byte, index int) bool {
	if index < 0 || index >= len(tags) {
		return true
	}
	return tags[index]&3 == 1
}

func absDiff32(a, b int32) int64 {
	d := int64(a) - int64(b)
	if d < 0 {
		return -d
	}
	return d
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

func clampFloat64ToInt32(v float64) int32 {
	if math.IsNaN(v) {
		return 0
	}
	if v >= float64(math.MaxInt32) {
		return math.MaxInt32
	}
	if v <= float64(math.MinInt32) {
		return math.MinInt32
	}
	return int32(v)
}

// Hint applies auto-hinting to the given outline.
// It detects horizontal and vertical edges, identifies stems, snaps them to the pixel grid,
// and interpolates untouched contour points to preserve curve continuity.
func (h *AutoHinter) Hint(outline api.Outline, size int32) error {
	if h == nil || outline == nil {
		return nil
	}
	points := outline.GetPoints()
	tags := outline.GetTags()
	contours := outline.GetContours()
	if len(points) == 0 {
		return nil
	}

	origPoints := make([]api.Vector, len(points))
	copy(origPoints, points)

	// 1. Process Y-axis (Horizontal edges/stems)
	hEdges := h.detectEdges(origPoints, tags, contours, false)
	hStems := h.detectStems(hEdges)
	h.applySnapping(points, origPoints, contours, hEdges, hStems, false)

	// 2. Process X-axis (Vertical edges/stems)
	vEdges := h.detectEdges(origPoints, tags, contours, true)
	vStems := h.detectStems(vEdges)
	h.applySnapping(points, origPoints, contours, vEdges, vStems, true)

	return nil
}

// detectEdges identifies nearly horizontal or vertical on-curve segments.
func (h *AutoHinter) detectEdges(points []api.Vector, tags []byte, contours []int, vertical bool) []Edge {
	var edges []Edge
	buckets := make(map[int32]int)
	totalPts := 0
	start := 0
	for _, end := range contours {
		if end < start || end >= len(points) {
			continue
		}
		for i := start; i <= end; i++ {
			next := i + 1
			if i == end {
				next = start
			}
			if next == i || !isOnCurve(tags, i) || !isOnCurve(tags, next) {
				continue
			}

			p1 := points[i]
			p2 := points[next]

			if vertical {
				if absDiff32(p1.X, p2.X) < 8 && absDiff32(p1.Y, p2.Y) >= 8 { // Nearly vertical (within 1/8th of a pixel)
					h.addEdge(&edges, buckets, &totalPts, int32((int64(p1.X)+int64(p2.X))/2), i, next)
				}
			} else {
				if absDiff32(p1.Y, p2.Y) < 8 && absDiff32(p1.X, p2.X) >= 8 { // Nearly horizontal
					h.addEdge(&edges, buckets, &totalPts, int32((int64(p1.Y)+int64(p2.Y))/2), i, next)
				}
			}
			if totalPts >= maxAutofitEdgePoints {
				return edges
			}
		}
		start = end + 1
	}
	return edges
}

func (h *AutoHinter) addEdge(edges *[]Edge, buckets map[int32]int, totalPts *int, pos int32, p1, p2 int) {
	if *totalPts >= maxAutofitEdgePoints {
		return
	}
	// Each bucket spans 32 units ([32*b, 32*b+31]), so at most one edge can live
	// in any bucket and any edge with |e.Pos - pos| < 32 lies in buckets b-1..b+1.
	// Pick the earliest matching edge index to match exact linear-scan precedence.
	b := pos >> 5
	bestIdx := -1
	for db := int32(-1); db <= 1; db++ {
		if idx, ok := buckets[b+db]; ok && absDiff32((*edges)[idx].Pos, pos) < 32 {
			if bestIdx < 0 || idx < bestIdx {
				bestIdx = idx
			}
		}
	}
	if bestIdx >= 0 {
		(*edges)[bestIdx].Points = append((*edges)[bestIdx].Points, p1, p2)
		*totalPts += 2
		return
	}
	if len(*edges) >= maxAutofitEdges {
		return
	}
	buckets[b] = len(*edges)
	*edges = append(*edges, Edge{Pos: pos, Points: []int{p1, p2}})
	*totalPts += 2
}

// detectStems identifies pairs of parallel edges that are likely to be stems.
func (h *AutoHinter) detectStems(edges []Edge) []Stem {
	if len(edges) > maxAutofitEdges {
		edges = edges[:maxAutofitEdges]
	}
	var stems []Stem
	for i := 0; i < len(edges); i++ {
		for j := i + 1; j < len(edges); j++ {
			width64 := absDiff32(edges[i].Pos, edges[j].Pos)
			// Heuristic: stems are usually between 0.5 and 4 pixels wide (32 to 256 units)
			if width64 >= 32 && width64 <= 256 {
				stems = append(stems, Stem{E1: i, E2: j, Width: int32(width64)})
				if len(stems) >= maxAutofitStems {
					return stems
				}
			}
		}
	}
	return stems
}

// applySnapping calculates and applies the snapped positions for edges and stems,
// then interpolates untouched points per contour (TrueType IUP semantics).
func (h *AutoHinter) applySnapping(points []api.Vector, origPoints []api.Vector, contours []int, edges []Edge, stems []Stem, vertical bool) {
	snappedEdges := make(map[int]int32)
	edgeUsedInStem := make(map[int]bool)

	// 1. Snap stems first to maintain consistent width
	for _, s := range stems {
		if edgeUsedInStem[s.E1] || edgeUsedInStem[s.E2] {
			continue
		}

		e1 := edges[s.E1]
		e2 := edges[s.E2]

		// Round first edge to grid
		newPos1 := clampInt64ToInt32((int64(e1.Pos) + 32) &^ 63)

		// Snap width to nearest standard width or pixel boundary
		stdWidth := h.metrics.StandardHeight
		if vertical {
			stdWidth = h.metrics.StandardWidth
		}

		snappedWidth := s.Width
		if absDiff32(s.Width, stdWidth) < 32 {
			snappedWidth = stdWidth
		} else {
			snappedWidth = clampInt64ToInt32((int64(s.Width) + 32) &^ 63)
		}

		if snappedWidth < 64 {
			snappedWidth = 64
		}

		var newPos2 int32
		if e2.Pos > e1.Pos {
			newPos2 = clampInt64ToInt32(int64(newPos1) + int64(snappedWidth))
		} else {
			newPos2 = clampInt64ToInt32(int64(newPos1) - int64(snappedWidth))
		}

		snappedEdges[s.E1] = newPos1
		snappedEdges[s.E2] = newPos2
		edgeUsedInStem[s.E1] = true
		edgeUsedInStem[s.E2] = true
	}

	// 2. Snap remaining edges
	for i, e := range edges {
		if !edgeUsedInStem[i] {
			snappedEdges[i] = clampInt64ToInt32((int64(e.Pos) + 32) &^ 63)
		}
	}

	// 3. Apply changes to touched points
	pointMoved := make([]bool, len(points))
	for i := 0; i < len(edges); i++ {
		newPos, ok := snappedEdges[i]
		if !ok {
			continue
		}
		for _, pIdx := range edges[i].Points {
			if pIdx < 0 || pIdx >= len(points) || pointMoved[pIdx] {
				continue
			}
			if vertical {
				points[pIdx].X = newPos
			} else {
				points[pIdx].Y = newPos
			}
			pointMoved[pIdx] = true
		}
	}

	// 4. Interpolate untouched points along each contour (IUP-style)
	getCoord := func(v api.Vector) int32 {
		if vertical {
			return v.X
		}
		return v.Y
	}
	setCoord := func(idx int, val int32) {
		if vertical {
			points[idx].X = val
		} else {
			points[idx].Y = val
		}
	}

	start := 0
	for _, end := range contours {
		if end < start || end >= len(points) {
			continue
		}
		var touched []int
		for idx := start; idx <= end; idx++ {
			if pointMoved[idx] {
				touched = append(touched, idx)
			}
		}
		if len(touched) == 0 || len(touched) == end-start+1 {
			start = end + 1
			continue
		}
		if len(touched) == 1 {
			tIdx := touched[0]
			delta := int64(getCoord(points[tIdx])) - int64(getCoord(origPoints[tIdx]))
			for idx := start; idx <= end; idx++ {
				if !pointMoved[idx] {
					setCoord(idx, clampInt64ToInt32(int64(getCoord(origPoints[idx]))+delta))
				}
			}
			start = end + 1
			continue
		}

		minTIdx := touched[0]
		maxTIdx := touched[0]
		for _, tIdx := range touched[1:] {
			if getCoord(origPoints[tIdx]) < getCoord(origPoints[minTIdx]) {
				minTIdx = tIdx
			}
			if getCoord(origPoints[tIdx]) > getCoord(origPoints[maxTIdx]) {
				maxTIdx = tIdx
			}
		}
		minOrig := getCoord(origPoints[minTIdx])
		maxOrig := getCoord(origPoints[maxTIdx])

		sort.SliceStable(touched, func(i, j int) bool {
			return getCoord(origPoints[touched[i]]) < getCoord(origPoints[touched[j]])
		})

		for idx := start; idx <= end; idx++ {
			if pointMoved[idx] {
				continue
			}
			u := getCoord(origPoints[idx])
			if u <= minOrig {
				delta := int64(getCoord(points[minTIdx])) - int64(minOrig)
				setCoord(idx, clampInt64ToInt32(int64(u)+delta))
				continue
			}
			if u >= maxOrig {
				delta := int64(getCoord(points[maxTIdx])) - int64(maxOrig)
				setCoord(idx, clampInt64ToInt32(int64(u)+delta))
				continue
			}

			// Binary search sorted touched points for bounding orig coordinates in O(log T).
			pos := sort.Search(len(touched), func(k int) bool {
				return getCoord(origPoints[touched[k]]) > u
			})
			loIdx := touched[pos-1]
			hiIdx := loIdx
			if getCoord(origPoints[loIdx]) < u {
				hiOrig := getCoord(origPoints[touched[pos]])
				hiPos := sort.Search(len(touched), func(k int) bool {
					return getCoord(origPoints[touched[k]]) > hiOrig
				}) - 1
				hiIdx = touched[hiPos]
			}
			origLo := getCoord(origPoints[loIdx])
			origHi := getCoord(origPoints[hiIdx])
			newLo := getCoord(points[loIdx])
			newHi := getCoord(points[hiIdx])
			if origHi == origLo {
				setCoord(idx, clampInt64ToInt32(int64(u)+(int64(newLo)-int64(origLo))))
			} else {
				ratio := float64(int64(u)-int64(origLo)) / float64(int64(origHi)-int64(origLo))
				interp := float64(newLo) + ratio*float64(int64(newHi)-int64(newLo))
				setCoord(idx, clampFloat64ToInt32(math.Round(interp)))
			}
		}

		start = end + 1
	}
}
