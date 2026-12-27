package stroke

import (
	"errors"
	"math"
	"sort"

	"github.com/dh-kam/freetype-go/api"
)

var (
	// ErrInvalidRadius is returned when a negative stroke radius is supplied.
	ErrInvalidRadius = errors.New("stroke: negative stroke radius")
	// ErrStrokeOutputLimit is returned when stroking exceeds the maximum allowed
	// output vertex budget.
	ErrStrokeOutputLimit = errors.New("stroke: output point limit exceeded")
)

const (
	maxStrokeClipEdges               = 2048
	maxStrokeClipIntersections       = 16384
	maxStrokeClipSubSegments         = 32768
	maxStrokeClipWindingChecks       = 4_000_000
	maxStrokeOutputPoints            = 262144
	maxStrokeRadius            int32 = 1 << 24
)

type LineCap int

const (
	LineCapButt LineCap = iota
	LineCapRound
	LineCapSquare
)

type LineJoin int

const (
	LineJoinRound LineJoin = iota
	LineJoinBevel
	LineJoinMiter
)

type Stroker struct {
	radius     int32
	lineCap    LineCap
	lineJoin   LineJoin
	miterLimit float64
}

type Outline struct {
	Points   []api.Vector
	Tags     []byte
	Contours []int
}

func (o *Outline) GetPoints() []api.Vector {
	if o == nil {
		return nil
	}
	return o.Points
}

func (o *Outline) GetTags() []byte {
	if o == nil {
		return nil
	}
	return o.Tags
}

func (o *Outline) GetContours() []int {
	if o == nil {
		return nil
	}
	return o.Contours
}

func mulFix64(a, b int32) int64 {
	prod := int64(a) * int64(b)
	if prod >= 0 {
		return (prod + 0x8000) >> 16
	}
	return -((-prod + 0x8000) >> 16)
}

func (o *Outline) Scale(xScale, yScale int32) {
	if o == nil {
		return
	}
	for i := range o.Points {
		o.Points[i].X = clampInt32(mulFix64(o.Points[i].X, xScale))
		o.Points[i].Y = clampInt32(mulFix64(o.Points[i].Y, yScale))
	}
}

func (o *Outline) Translate(x, y int32) {
	if o == nil {
		return
	}
	for i := range o.Points {
		o.Points[i].X = clampInt32(int64(o.Points[i].X) + int64(x))
		o.Points[i].Y = clampInt32(int64(o.Points[i].Y) + int64(y))
	}
}

func (o *Outline) Transform(m *api.Matrix) {
	if o == nil || m == nil {
		return
	}
	for i := range o.Points {
		x := o.Points[i].X
		y := o.Points[i].Y
		nx := mulFix64(x, m.XX) + mulFix64(y, m.XY)
		ny := mulFix64(x, m.YX) + mulFix64(y, m.YY)
		o.Points[i].X = clampInt32(nx)
		o.Points[i].Y = clampInt32(ny)
	}
}

func clampStrokeRadius(radius int32) int32 {
	if radius <= 0 {
		return 0
	}
	if radius > maxStrokeRadius {
		return maxStrokeRadius
	}
	return radius
}

func NewStroker() *Stroker {
	return &Stroker{
		radius:     64,
		lineCap:    LineCapButt,
		lineJoin:   LineJoinMiter,
		miterLimit: 10.0,
	}
}

func (s *Stroker) SetRadius(radius int32) {
	if s == nil {
		return
	}
	s.radius = clampStrokeRadius(radius)
}

func (s *Stroker) SetCaps(cap LineCap) {
	if s == nil {
		return
	}
	s.lineCap = cap
}

func (s *Stroker) SetJoins(join LineJoin) {
	if s == nil {
		return
	}
	s.lineJoin = join
}

func (s *Stroker) Stroke(outline api.Outline, radius int32) (*Outline, error) {
	if s == nil || outline == nil {
		return &Outline{}, nil
	}
	if radius < 0 {
		return nil, ErrInvalidRadius
	}

	effRadius := radius
	if effRadius == 0 {
		effRadius = s.radius
	}
	effRadius = clampStrokeRadius(effRadius)
	if effRadius <= 0 {
		return &Outline{}, nil
	}

	points := outline.GetPoints()
	tags := outline.GetTags()
	contours := outline.GetContours()
	_, isStrokeOutline := outline.(*Outline)

	result := &Outline{}
	totalFlattened := 0

	startIdx := 0
	for _, endIdx := range contours {
		if endIdx < startIdx || endIdx >= len(points) {
			continue
		}
		cPoints := points[startIdx : endIdx+1]
		var cTags []byte
		if endIdx < len(tags) {
			cTags = tags[startIdx : endIdx+1]
		}
		remFlatten := maxStrokeOutputPoints - totalFlattened
		if remFlatten <= 0 {
			return nil, ErrStrokeOutputLimit
		}
		flatPoints, ok := flattenContour(cPoints, cTags, !isStrokeOutline, remFlatten)
		if !ok {
			return nil, ErrStrokeOutputLimit
		}
		totalFlattened += len(flatPoints)
		if totalFlattened > maxStrokeOutputPoints {
			return nil, ErrStrokeOutputLimit
		}
		if !s.strokeContour(flatPoints, effRadius, result, maxStrokeOutputPoints) {
			return nil, ErrStrokeOutputLimit
		}
		startIdx = endIdx + 1
	}

	result = clipOutline(result, effRadius)
	return result, nil
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func midpoint(a, b api.Vector) api.Vector {
	return api.Vector{
		X: int32((int64(a.X) + int64(b.X)) >> 1),
		Y: int32((int64(a.Y) + int64(b.Y)) >> 1),
	}
}

func appendUniquePoint(out *[]api.Vector, p api.Vector, maxPts int) bool {
	if len(*out) == 0 || (*out)[len(*out)-1] != p {
		if len(*out) >= maxPts {
			return false
		}
		*out = append(*out, p)
	}
	return true
}

func flattenConic(out *[]api.Vector, p0, p1, p2 api.Vector, depth, maxPts int) bool {
	if len(*out) >= maxPts {
		return false
	}
	dx := abs64(int64(p0.X) + int64(p2.X) - 2*int64(p1.X))
	dy := abs64(int64(p0.Y) + int64(p2.Y) - 2*int64(p1.Y))
	if depth >= 6 || (dx <= 64 && dy <= 64) {
		return appendUniquePoint(out, p2, maxPts)
	}
	p01 := midpoint(p0, p1)
	p12 := midpoint(p1, p2)
	p012 := midpoint(p01, p12)
	if !flattenConic(out, p0, p01, p012, depth+1, maxPts) {
		return false
	}
	return flattenConic(out, p012, p12, p2, depth+1, maxPts)
}

func flattenCubic(out *[]api.Vector, p0, p1, p2, p3 api.Vector, depth, maxPts int) bool {
	if len(*out) >= maxPts {
		return false
	}
	dx1 := abs64(2*int64(p0.X) + int64(p3.X) - 3*int64(p1.X))
	dy1 := abs64(2*int64(p0.Y) + int64(p3.Y) - 3*int64(p1.Y))
	dx2 := abs64(int64(p0.X) + 2*int64(p3.X) - 3*int64(p2.X))
	dy2 := abs64(int64(p0.Y) + 2*int64(p3.Y) - 3*int64(p2.Y))
	if depth >= 6 || (dx1 <= 96 && dy1 <= 96 && dx2 <= 96 && dy2 <= 96) {
		return appendUniquePoint(out, p3, maxPts)
	}
	p01 := midpoint(p0, p1)
	p12 := midpoint(p1, p2)
	p23 := midpoint(p2, p3)
	p012 := midpoint(p01, p12)
	p123 := midpoint(p12, p23)
	p0123 := midpoint(p012, p123)
	if !flattenCubic(out, p0, p01, p012, p0123, depth+1, maxPts) {
		return false
	}
	return flattenCubic(out, p0123, p123, p23, p3, depth+1, maxPts)
}

func flattenContour(points []api.Vector, tags []byte, defaultClosed bool, maxPts int) ([]api.Vector, bool) {
	n := len(points)
	if n > maxPts {
		return nil, false
	}
	if n < 2 || len(tags) < n {
		return points, true
	}
	hasCurve := false
	for i := 0; i < n; i++ {
		if tags[i]&3 != 1 {
			hasCurve = true
			break
		}
	}
	if !hasCurve {
		return points, true
	}

	tagOf := func(i int) byte {
		return tags[i] & 3
	}

	initCap := n*4 + 1
	if initCap > maxPts {
		initCap = maxPts
	}
	if initCap > 4096 {
		initCap = 4096
	}

	closed := defaultClosed || points[0] == points[n-1] || tagOf(0) != 1 || tagOf(n-1) != 1
	if !closed {
		out := make([]api.Vector, 0, initCap)
		out = append(out, points[0])
		curr := points[0]
		for i := 1; i < n; {
			switch tagOf(i) {
			case 1:
				if !appendUniquePoint(&out, points[i], maxPts) {
					return nil, false
				}
				curr = points[i]
				i++
			case 0:
				ctrl := points[i]
				i++
				for i < n {
					nextTag := tagOf(i)
					if nextTag == 1 {
						if !flattenConic(&out, curr, ctrl, points[i], 0, maxPts) {
							return nil, false
						}
						curr = points[i]
						i++
						break
					}
					if nextTag == 0 {
						mid := midpoint(ctrl, points[i])
						if !flattenConic(&out, curr, ctrl, mid, 0, maxPts) {
							return nil, false
						}
						curr = mid
						ctrl = points[i]
						i++
						continue
					}
					break
				}
			case 2:
				if i+2 < n && tagOf(i+1) == 2 {
					if !flattenCubic(&out, curr, points[i], points[i+1], points[i+2], 0, maxPts) {
						return nil, false
					}
					curr = points[i+2]
					i += 3
				} else {
					if !appendUniquePoint(&out, points[i], maxPts) {
						return nil, false
					}
					curr = points[i]
					i++
				}
			default:
				i++
			}
		}
		return out, true
	}

	limit := n
	if limit > 1 && points[0] == points[limit-1] && tagOf(0) == 1 && tagOf(limit-1) == 1 {
		limit--
	}
	if tagOf(0) == 2 {
		return points, true
	}

	var vStart api.Vector
	idx := 0
	if tagOf(0) == 0 {
		if tagOf(limit-1) == 1 {
			vStart = points[limit-1]
			limit--
		} else {
			vStart = midpoint(points[0], points[limit-1])
		}
	} else {
		vStart = points[0]
		idx = 1
	}

	out := make([]api.Vector, 0, initCap)
	out = append(out, vStart)
	curr := vStart

	for idx < limit {
		switch tagOf(idx) {
		case 1:
			if !appendUniquePoint(&out, points[idx], maxPts) {
				return nil, false
			}
			curr = points[idx]
			idx++
		case 0:
			vControl := points[idx]
			for {
				if idx+1 < limit {
					idx++
					nextTag := tagOf(idx)
					if nextTag == 1 {
						if !flattenConic(&out, curr, vControl, points[idx], 0, maxPts) {
							return nil, false
						}
						curr = points[idx]
						idx++
						break
					}
					if nextTag == 0 {
						mid := midpoint(vControl, points[idx])
						if !flattenConic(&out, curr, vControl, mid, 0, maxPts) {
							return nil, false
						}
						curr = mid
						vControl = points[idx]
						continue
					}
					break
				}
				if !flattenConic(&out, curr, vControl, vStart, 0, maxPts) {
					return nil, false
				}
				curr = vStart
				idx = limit
				break
			}
		case 2:
			if idx+1 < limit && tagOf(idx+1) == 2 {
				ctrl1 := points[idx]
				ctrl2 := points[idx+1]
				var to api.Vector
				if idx+2 < limit {
					to = points[idx+2]
					idx += 3
				} else {
					to = vStart
					idx = limit
				}
				if !flattenCubic(&out, curr, ctrl1, ctrl2, to, 0, maxPts) {
					return nil, false
				}
				curr = to
			} else {
				idx++
			}
		default:
			idx++
		}
	}

	if out[len(out)-1] != vStart {
		if len(out) >= maxPts {
			return nil, false
		}
		out = append(out, vStart)
	}
	return out, true
}

func clampInt32(v int64) int32 {
	if v < math.MinInt32 {
		return math.MinInt32
	}
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(v)
}

func clampFloat64ToInt32(v float64) int32 {
	if math.IsNaN(v) {
		return 0
	}
	if v < math.MinInt32 {
		return math.MinInt32
	}
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(v)
}

func clipOutline(outline *Outline, radius int32) *Outline {
	if len(outline.Points) < 3 {
		return outline
	}

	type Edge struct {
		p1, p2                 api.Vector
		minX, maxX, minY, maxY int32
	}
	var edges []Edge

	startIdx := 0
	for _, endIdx := range outline.Contours {
		if endIdx < startIdx || endIdx >= len(outline.Points) {
			continue
		}
		for i := startIdx; i <= endIdx; i++ {
			p1 := outline.Points[i]
			p2 := outline.Points[startIdx]
			if i < endIdx {
				p2 = outline.Points[i+1]
			}
			if p1 != p2 {
				minX, maxX := p1.X, p2.X
				if minX > maxX {
					minX, maxX = maxX, minX
				}
				minY, maxY := p1.Y, p2.Y
				if minY > maxY {
					minY, maxY = maxY, minY
				}
				edges = append(edges, Edge{p1: p1, p2: p2, minX: minX, maxX: maxX, minY: minY, maxY: maxY})
				if len(edges) > maxStrokeClipEdges {
					return outline
				}
			}
		}
		startIdx = endIdx + 1
	}

	if len(edges) == 0 {
		return outline
	}

	type IntPoint struct {
		t float64
		p api.Vector
	}
	edgeInts := make([][]IntPoint, len(edges))
	for i := range edges {
		edgeInts[i] = append(edgeInts[i], IntPoint{0.0, edges[i].p1})
		edgeInts[i] = append(edgeInts[i], IntPoint{1.0, edges[i].p2})
	}

	intersections := 0
	for i := 0; i < len(edges); i++ {
		e1 := edges[i]
		eX := int64(e1.p2.X) - int64(e1.p1.X)
		eY := int64(e1.p2.Y) - int64(e1.p1.Y)
		for j := i + 1; j < len(edges); j++ {
			e2 := edges[j]
			if e1.maxX < e2.minX || e2.maxX < e1.minX || e1.maxY < e2.minY || e2.maxY < e1.minY {
				continue
			}

			fX := int64(e2.p2.X) - int64(e2.p1.X)
			fY := int64(e2.p2.Y) - int64(e2.p1.Y)
			qpX := int64(e2.p1.X) - int64(e1.p1.X)
			qpY := int64(e2.p1.Y) - int64(e1.p1.Y)

			denom := float64(eY)*float64(fX) - float64(eX)*float64(fY)
			if denom == 0 {
				continue
			}
			tNum := float64(qpY)*float64(fX) - float64(qpX)*float64(fY)
			uNum := float64(qpY)*float64(eX) - float64(qpX)*float64(eY)

			t := tNum / denom
			u := uNum / denom

			if t > 1e-5 && t < 1.0-1e-5 && u > 1e-5 && u < 1.0-1e-5 {
				intersections++
				if intersections > maxStrokeClipIntersections {
					return outline
				}
				ix := clampInt32(int64(e1.p1.X) + int64(math.Round(float64(eX)*t)))
				iy := clampInt32(int64(e1.p1.Y) + int64(math.Round(float64(eY)*t)))
				pt := api.Vector{X: ix, Y: iy}
				edgeInts[i] = append(edgeInts[i], IntPoint{t, pt})
				edgeInts[j] = append(edgeInts[j], IntPoint{u, pt})
			}
		}
	}

	var allPoints []api.Vector
	pointIDs := make(map[api.Vector]int, len(edges)*2)
	getPointID := func(p api.Vector) int {
		if id, ok := pointIDs[p]; ok {
			return id
		}
		id := len(allPoints)
		allPoints = append(allPoints, p)
		pointIDs[p] = id
		return id
	}

	type SubSegment struct {
		p1, p2 int
	}
	var subSegments []SubSegment

	for i := range edges {
		ints := edgeInts[i]
		sort.Slice(ints, func(a, b int) bool {
			return ints[a].t < ints[b].t
		})
		var pIDs []int
		for _, in := range ints {
			id := getPointID(in.p)
			if len(pIDs) == 0 || pIDs[len(pIDs)-1] != id {
				pIDs = append(pIDs, id)
			}
		}
		for k := 0; k < len(pIDs)-1; k++ {
			subSegments = append(subSegments, SubSegment{pIDs[k], pIDs[k+1]})
			if len(subSegments) > maxStrokeClipSubSegments {
				return outline
			}
		}
	}

	isLeft := func(p1, p2 api.Vector, x, y int32) float64 {
		dx1 := float64(int64(p2.X) - int64(p1.X))
		dy1 := float64(int64(y) - int64(p1.Y))
		dx2 := float64(int64(x) - int64(p1.X))
		dy2 := float64(int64(p2.Y) - int64(p1.Y))
		return dx1*dy1 - dx2*dy2
	}

	// Build a Y-interval index over edges (sorted by minY with prefixMaxY)
	// so each horizontal ray winding query prunes edges outside [minY, maxY).
	yEdges := make([]Edge, len(edges))
	copy(yEdges, edges)
	sort.Slice(yEdges, func(i, j int) bool {
		return yEdges[i].minY < yEdges[j].minY
	})
	prefixMaxY := make([]int32, len(yEdges))
	maxYSoFar := yEdges[0].maxY
	for i := range yEdges {
		if yEdges[i].maxY > maxYSoFar {
			maxYSoFar = yEdges[i].maxY
		}
		prefixMaxY[i] = maxYSoFar
	}

	windingChecks := 0
	calcWinding := func(x, y int32) (int, bool) {
		winding := 0
		upper := sort.Search(len(yEdges), func(i int) bool {
			return yEdges[i].minY > y
		})
		for k := upper - 1; k >= 0; k-- {
			if prefixMaxY[k] <= y {
				break
			}
			windingChecks++
			if windingChecks > maxStrokeClipWindingChecks {
				return 0, false
			}
			e := yEdges[k]
			if e.maxY <= y {
				continue
			}
			e1y := e.p1.Y
			e2y := e.p2.Y
			if e1y <= y {
				if e2y > y {
					if isLeft(e.p1, e.p2, x, y) > 0 {
						winding++
					}
				}
			} else {
				if e2y <= y {
					if isLeft(e.p1, e.p2, x, y) < 0 {
						winding--
					}
				}
			}
		}
		return winding, true
	}

	eps := 4.0
	if radius > 0 {
		eps = math.Min(4.0, math.Max(1.0, float64(radius)*0.25))
	}

	var validSegments []SubSegment
	for _, seg := range subSegments {
		p1 := allPoints[seg.p1]
		p2 := allPoints[seg.p2]

		midX := (int64(p1.X) + int64(p2.X)) / 2
		midY := (int64(p1.Y) + int64(p2.Y)) / 2

		dx := int64(p2.X) - int64(p1.X)
		dy := int64(p2.Y) - int64(p1.Y)
		l := math.Hypot(float64(dx), float64(dy))
		if l == 0 {
			continue
		}
		nx := -float64(dy) / l
		ny := float64(dx) / l

		pLeftX := clampInt32(midX + int64(math.Round(nx*eps)))
		pLeftY := clampInt32(midY + int64(math.Round(ny*eps)))
		pRightX := clampInt32(midX - int64(math.Round(nx*eps)))
		pRightY := clampInt32(midY - int64(math.Round(ny*eps)))

		wLeft, ok := calcWinding(pLeftX, pLeftY)
		if !ok {
			return outline
		}
		wRight, ok := calcWinding(pRightX, pRightY)
		if !ok {
			return outline
		}

		if wLeft != 0 && wRight == 0 {
			validSegments = append(validSegments, seg)
		} else if wLeft == 0 && wRight != 0 {
			validSegments = append(validSegments, SubSegment{seg.p2, seg.p1})
		}
	}

	result := &Outline{}
	used := make([]bool, len(validSegments))
	adj := make(map[int][]int, len(validSegments))
	for i, seg := range validSegments {
		adj[seg.p1] = append(adj[seg.p1], i)
	}
	adjCursor := make(map[int]int, len(adj))
	nextUnusedFrom := func(ptID int) int {
		list := adj[ptID]
		cur := adjCursor[ptID]
		for cur < len(list) && used[list[cur]] {
			cur++
		}
		if cur >= len(list) {
			adjCursor[ptID] = cur
			return -1
		}
		segIdx := list[cur]
		adjCursor[ptID] = cur + 1
		return segIdx
	}

	for startSeg := 0; startSeg < len(validSegments); startSeg++ {
		if used[startSeg] {
			continue
		}

		currSeg := startSeg
		used[currSeg] = true
		startID := validSegments[currSeg].p1
		currID := validSegments[currSeg].p2

		contourPoints := []api.Vector{allPoints[startID]}

		for {
			nextSeg := nextUnusedFrom(currID)
			if nextSeg == -1 {
				break
			}
			used[nextSeg] = true
			contourPoints = append(contourPoints, allPoints[validSegments[nextSeg].p1])
			currID = validSegments[nextSeg].p2
			if currID == startID {
				break
			}
		}

		if currID == startID && len(contourPoints) >= 3 {
			newStartIdx := len(result.Points)
			result.Points = append(result.Points, contourPoints...)
			for i := newStartIdx; i < len(result.Points); i++ {
				result.Tags = append(result.Tags, 1)
			}
			result.Contours = append(result.Contours, len(result.Points)-1)
		}
	}

	return result
}

func (s *Stroker) strokeContour(points []api.Vector, radius int32, result *Outline, maxPoints int) bool {
	if len(points) < 2 {
		return true
	}

	isClosed := points[0] == points[len(points)-1]

	var leftPoints []api.Vector
	var rightPoints []api.Vector

	type segment struct {
		p1, p2 api.Vector
		nx, ny float64 // Normal
		length float64
	}

	var segments []segment
	for i := 0; i < len(points)-1; i++ {
		p1, p2 := points[i], points[i+1]
		dx, dy := float64(int64(p2.X)-int64(p1.X)), float64(int64(p2.Y)-int64(p1.Y))
		l := math.Hypot(dx, dy)
		if l == 0 {
			continue
		}
		segments = append(segments, segment{
			p1: p1, p2: p2,
			nx: -dy / l, ny: dx / l,
			length: l,
		})
	}

	if len(segments) == 0 {
		return true
	}

	r := float64(radius)
	remaining := maxPoints - len(result.Points)
	if remaining <= 0 {
		return false
	}

	for i := 0; i < len(segments); i++ {
		seg := segments[i]
		offX, offY := int64(math.Round(seg.nx*r)), int64(math.Round(seg.ny*r))

		p1, p2 := seg.p1, seg.p2
		if !isClosed && s.lineCap == LineCapSquare {
			tx, ty := seg.ny, -seg.nx
			if i == 0 {
				p1.X = clampInt32(int64(p1.X) - int64(math.Round(tx*r)))
				p1.Y = clampInt32(int64(p1.Y) - int64(math.Round(ty*r)))
			}
			if i == len(segments)-1 {
				p2.X = clampInt32(int64(p2.X) + int64(math.Round(tx*r)))
				p2.Y = clampInt32(int64(p2.Y) + int64(math.Round(ty*r)))
			}
		}

		lp1 := api.Vector{X: clampInt32(int64(p1.X) + offX), Y: clampInt32(int64(p1.Y) + offY)}
		lp2 := api.Vector{X: clampInt32(int64(p2.X) + offX), Y: clampInt32(int64(p2.Y) + offY)}
		rp1 := api.Vector{X: clampInt32(int64(p1.X) - offX), Y: clampInt32(int64(p1.Y) - offY)}
		rp2 := api.Vector{X: clampInt32(int64(p2.X) - offX), Y: clampInt32(int64(p2.Y) - offY)}

		if i > 0 {
			prev := segments[i-1]
			cross := prev.nx*seg.ny - prev.ny*seg.nx
			if cross < 0 {
				s.addJoin(&leftPoints, prev.p2, prev.nx, prev.ny, seg.nx, seg.ny, r, true)
				if trim, ok := innerTrimPoint(prev.p2, -prev.nx, -prev.ny, -seg.nx, -seg.ny, r, prev.length, seg.length); ok && len(rightPoints) > 0 {
					rightPoints[len(rightPoints)-1] = trim
					rp1 = trim
				}
			} else if cross > 0 {
				s.addJoin(&rightPoints, prev.p2, -prev.nx, -prev.ny, -seg.nx, -seg.ny, r, false)
				if trim, ok := innerTrimPoint(prev.p2, prev.nx, prev.ny, seg.nx, seg.ny, r, prev.length, seg.length); ok && len(leftPoints) > 0 {
					leftPoints[len(leftPoints)-1] = trim
					lp1 = trim
				}
			}
		} else if !isClosed {
			s.addCap(&leftPoints, &rightPoints, seg.p1, seg.nx, seg.ny, r, true)
		}

		if len(leftPoints) == 0 || leftPoints[len(leftPoints)-1] != lp1 {
			leftPoints = append(leftPoints, lp1)
		}
		leftPoints = append(leftPoints, lp2)

		if len(rightPoints) == 0 || rightPoints[len(rightPoints)-1] != rp1 {
			rightPoints = append(rightPoints, rp1)
		}
		rightPoints = append(rightPoints, rp2)

		if len(leftPoints)+len(rightPoints) > remaining {
			return false
		}
	}

	if !isClosed {
		last := segments[len(segments)-1]
		s.addCap(&leftPoints, &rightPoints, last.p2, last.nx, last.ny, r, false)
		if len(leftPoints)+len(rightPoints) > remaining {
			return false
		}

		newStartIdx := len(result.Points)
		result.Points = append(result.Points, leftPoints...)
		for i := len(rightPoints) - 1; i >= 0; i-- {
			result.Points = append(result.Points, rightPoints[i])
		}
		for i := newStartIdx; i < len(result.Points); i++ {
			result.Tags = append(result.Tags, 1)
		}
		result.Contours = append(result.Contours, len(result.Points)-1)
		return true
	}

	first, last := segments[0], segments[len(segments)-1]
	cross := last.nx*first.ny - last.ny*first.nx
	if cross < 0 {
		s.addJoin(&leftPoints, first.p1, last.nx, last.ny, first.nx, first.ny, r, true)
		if trim, ok := innerTrimPoint(first.p1, -last.nx, -last.ny, -first.nx, -first.ny, r, last.length, first.length); ok && len(rightPoints) >= 2 {
			rightPoints[len(rightPoints)-1] = trim
			rightPoints[0] = trim
		}
	} else if cross > 0 {
		s.addJoin(&rightPoints, first.p1, -last.nx, -last.ny, -first.nx, -first.ny, r, false)
		if trim, ok := innerTrimPoint(first.p1, last.nx, last.ny, first.nx, first.ny, r, last.length, first.length); ok && len(leftPoints) >= 2 {
			leftPoints[len(leftPoints)-1] = trim
			leftPoints[0] = trim
		}
	}

	if len(leftPoints)+len(rightPoints) > remaining {
		return false
	}

	if len(leftPoints) >= 3 {
		newStartIdx := len(result.Points)
		result.Points = append(result.Points, leftPoints...)
		for i := newStartIdx; i < len(result.Points); i++ {
			result.Tags = append(result.Tags, 1)
		}
		result.Contours = append(result.Contours, len(result.Points)-1)
	}
	if len(rightPoints) >= 3 {
		newStartIdx := len(result.Points)
		for i := len(rightPoints) - 1; i >= 0; i-- {
			result.Points = append(result.Points, rightPoints[i])
		}
		for i := newStartIdx; i < len(result.Points); i++ {
			result.Tags = append(result.Tags, 1)
		}
		result.Contours = append(result.Contours, len(result.Points)-1)
	}
	return true
}

func innerTrimPoint(p api.Vector, nx1, ny1, nx2, ny2, radius, len1, len2 float64) (api.Vector, bool) {
	dot := nx1*nx2 + ny1*ny2
	if dot <= -0.95 {
		return api.Vector{}, false
	}
	// Half-angle tangent tan(theta/2) = sqrt((1 - dot) / (1 + dot))
	tanHalf := math.Sqrt(math.Max(0, (1.0-dot)/(1.0+dot)))
	trimDist := radius * tanHalf
	maxTrim := 0.45 * math.Min(len1, len2)
	if trimDist > maxTrim {
		return api.Vector{}, false
	}
	return miterPoint(p, nx1, ny1, nx2, ny2, radius, 4.0)
}

func (s *Stroker) addJoin(pts *[]api.Vector, p api.Vector, nx1, ny1, nx2, ny2, r float64, left bool) {
	dot := nx1*nx2 + ny1*ny2
	if dot > 0.9999 {
		return
	}
	cross := nx1*ny2 - ny1*nx2
	if (left && cross >= 0) || (!left && cross <= 0) {
		return
	}

	switch s.lineJoin {
	case LineJoinBevel:
	case LineJoinMiter:
		if mp, ok := miterPoint(p, nx1, ny1, nx2, ny2, r, s.miterLimit); ok {
			*pts = append(*pts, mp)
		}
	case LineJoinRound:
		numSteps := 3
		angle1 := math.Atan2(ny1, nx1)
		angle2 := math.Atan2(ny2, nx2)
		da := angle2 - angle1
		if da > math.Pi {
			da -= 2 * math.Pi
		}
		if da < -math.Pi {
			da += 2 * math.Pi
		}

		for i := 1; i < numSteps; i++ {
			a := angle1 + da*float64(i)/float64(numSteps)
			*pts = append(*pts, api.Vector{
				X: clampInt32(int64(p.X) + int64(math.Cos(a)*r)),
				Y: clampInt32(int64(p.Y) + int64(math.Sin(a)*r)),
			})
		}
	}
}

func miterPoint(p api.Vector, nx1, ny1, nx2, ny2, radius, miterLimit float64) (api.Vector, bool) {
	tx1, ty1 := ny1, -nx1
	tx2, ty2 := ny2, -nx2
	x1 := float64(p.X) + nx1*radius
	y1 := float64(p.Y) + ny1*radius
	x2 := float64(p.X) + nx2*radius
	y2 := float64(p.Y) + ny2*radius

	denom := tx1*ty2 - ty1*tx2
	if math.Abs(denom) < 1e-9 {
		return api.Vector{}, false
	}
	t := ((x2-x1)*ty2 - (y2-y1)*tx2) / denom
	mx := x1 + t*tx1
	my := y1 + t*ty1
	if math.IsNaN(mx) || math.IsInf(mx, 0) || math.IsNaN(my) || math.IsInf(my, 0) {
		return api.Vector{}, false
	}
	if math.Hypot(mx-float64(p.X), my-float64(p.Y)) > radius*miterLimit {
		return api.Vector{}, false
	}
	return api.Vector{X: clampFloat64ToInt32(math.Round(mx)), Y: clampFloat64ToInt32(math.Round(my))}, true
}

func (s *Stroker) addCap(leftPts, rightPts *[]api.Vector, p api.Vector, nx, ny, r float64, start bool) {
	if s.lineCap == LineCapRound {
		numSteps := 5
		baseAngle := math.Atan2(ny, nx)
		startAngle := baseAngle
		da := math.Pi
		if start {
			startAngle = baseAngle + math.Pi
		}

		for i := 1; i < numSteps; i++ {
			a := startAngle + da*float64(i)/float64(numSteps)
			v := api.Vector{
				X: clampInt32(int64(p.X) + int64(math.Cos(a)*r)),
				Y: clampInt32(int64(p.Y) + int64(math.Sin(a)*r)),
			}
			if start {
				*leftPts = append(*leftPts, v)
			} else {
				*rightPts = append(*rightPts, v)
			}
		}
	}
}
