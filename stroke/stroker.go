package stroke

import (
	"math"
	"sort"

	"github.com/dh-kam/freetype-go/api"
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

func (o *Outline) GetPoints() []api.Vector { return o.Points }
func (o *Outline) GetTags() []byte         { return o.Tags }
func (o *Outline) GetContours() []int      { return o.Contours }
func (o *Outline) Scale(xScale, yScale int32) {
	for i := range o.Points {
		o.Points[i].X = int32((int64(o.Points[i].X) * int64(xScale)) >> 16)
		o.Points[i].Y = int32((int64(o.Points[i].Y) * int64(yScale)) >> 16)
	}
}

func (o *Outline) Translate(x, y int32) {
	for i := range o.Points {
		o.Points[i].X += x
		o.Points[i].Y += y
	}
}

func (o *Outline) Transform(m *api.Matrix) {
	if m == nil {
		return
	}
	for i := range o.Points {
		x := o.Points[i].X
		y := o.Points[i].Y
		o.Points[i].X = int32((int64(x)*int64(m.XX) + int64(y)*int64(m.XY)) >> 16)
		o.Points[i].Y = int32((int64(x)*int64(m.YX) + int64(y)*int64(m.YY)) >> 16)
	}
}

func NewStroker() *Stroker {
	return &Stroker{
		radius:     64,
		lineCap:    LineCapButt,
		lineJoin:   LineJoinMiter,
		miterLimit: 10.0,
	}
}

func (s *Stroker) SetRadius(radius int32) { s.radius = radius }
func (s *Stroker) SetCaps(cap LineCap)    { s.lineCap = cap }
func (s *Stroker) SetJoins(join LineJoin) { s.lineJoin = join }

func (s *Stroker) Stroke(outline api.Outline, radius int32) (*Outline, error) {
	if outline == nil {
		return &Outline{}, nil
	}

	if radius > 0 {
		s.radius = radius
	}
	points := outline.GetPoints()
	tags := outline.GetTags()
	contours := outline.GetContours()
	_, isStrokeOutline := outline.(*Outline)

	result := &Outline{}

	startIdx := 0
	for _, endIdx := range contours {
		if endIdx < startIdx || endIdx >= len(points) {
			startIdx = endIdx + 1
			continue
		}
		cPoints := points[startIdx : endIdx+1]
		var cTags []byte
		if endIdx < len(tags) {
			cTags = tags[startIdx : endIdx+1]
		}
		flatPoints := flattenContour(cPoints, cTags, !isStrokeOutline)
		s.strokeContour(flatPoints, result)
		startIdx = endIdx + 1
	}

	result = clipOutline(result, s.radius)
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

func appendUniquePoint(out *[]api.Vector, p api.Vector) {
	if len(*out) == 0 || (*out)[len(*out)-1] != p {
		*out = append(*out, p)
	}
}

func flattenConic(out *[]api.Vector, p0, p1, p2 api.Vector, depth int) {
	dx := abs64(int64(p0.X) + int64(p2.X) - 2*int64(p1.X))
	dy := abs64(int64(p0.Y) + int64(p2.Y) - 2*int64(p1.Y))
	if depth >= 6 || (dx <= 64 && dy <= 64) {
		appendUniquePoint(out, p2)
		return
	}
	p01 := midpoint(p0, p1)
	p12 := midpoint(p1, p2)
	p012 := midpoint(p01, p12)
	flattenConic(out, p0, p01, p012, depth+1)
	flattenConic(out, p012, p12, p2, depth+1)
}

func flattenCubic(out *[]api.Vector, p0, p1, p2, p3 api.Vector, depth int) {
	dx1 := abs64(2*int64(p0.X) + int64(p3.X) - 3*int64(p1.X))
	dy1 := abs64(2*int64(p0.Y) + int64(p3.Y) - 3*int64(p1.Y))
	dx2 := abs64(int64(p0.X) + 2*int64(p3.X) - 3*int64(p2.X))
	dy2 := abs64(int64(p0.Y) + 2*int64(p3.Y) - 3*int64(p2.Y))
	if depth >= 6 || (dx1 <= 96 && dy1 <= 96 && dx2 <= 96 && dy2 <= 96) {
		appendUniquePoint(out, p3)
		return
	}
	p01 := midpoint(p0, p1)
	p12 := midpoint(p1, p2)
	p23 := midpoint(p2, p3)
	p012 := midpoint(p01, p12)
	p123 := midpoint(p12, p23)
	p0123 := midpoint(p012, p123)
	flattenCubic(out, p0, p01, p012, p0123, depth+1)
	flattenCubic(out, p0123, p123, p23, p3, depth+1)
}

func flattenContour(points []api.Vector, tags []byte, defaultClosed bool) []api.Vector {
	n := len(points)
	if n < 2 || len(tags) < n {
		return points
	}
	hasCurve := false
	for i := 0; i < n; i++ {
		if tags[i]&3 != 1 {
			hasCurve = true
			break
		}
	}
	if !hasCurve {
		return points
	}

	tagOf := func(i int) byte {
		return tags[i] & 3
	}

	closed := defaultClosed || points[0] == points[n-1] || tagOf(0) != 1 || tagOf(n-1) != 1
	if !closed {
		out := make([]api.Vector, 0, n*4)
		out = append(out, points[0])
		curr := points[0]
		for i := 1; i < n; {
			switch tagOf(i) {
			case 1:
				appendUniquePoint(&out, points[i])
				curr = points[i]
				i++
			case 0:
				ctrl := points[i]
				i++
				for i < n {
					nextTag := tagOf(i)
					if nextTag == 1 {
						flattenConic(&out, curr, ctrl, points[i], 0)
						curr = points[i]
						i++
						break
					}
					if nextTag == 0 {
						mid := midpoint(ctrl, points[i])
						flattenConic(&out, curr, ctrl, mid, 0)
						curr = mid
						ctrl = points[i]
						i++
						continue
					}
					break
				}
			case 2:
				if i+2 < n && tagOf(i+1) == 2 {
					flattenCubic(&out, curr, points[i], points[i+1], points[i+2], 0)
					curr = points[i+2]
					i += 3
				} else {
					appendUniquePoint(&out, points[i])
					curr = points[i]
					i++
				}
			default:
				i++
			}
		}
		return out
	}

	limit := n
	if limit > 1 && points[0] == points[limit-1] && tagOf(0) == 1 && tagOf(limit-1) == 1 {
		limit--
	}
	if tagOf(0) == 2 {
		return points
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

	out := make([]api.Vector, 0, n*4+1)
	out = append(out, vStart)
	curr := vStart

	for idx < limit {
		switch tagOf(idx) {
		case 1:
			appendUniquePoint(&out, points[idx])
			curr = points[idx]
			idx++
		case 0:
			vControl := points[idx]
			for {
				if idx+1 < limit {
					idx++
					nextTag := tagOf(idx)
					if nextTag == 1 {
						flattenConic(&out, curr, vControl, points[idx], 0)
						curr = points[idx]
						idx++
						break
					}
					if nextTag == 0 {
						mid := midpoint(vControl, points[idx])
						flattenConic(&out, curr, vControl, mid, 0)
						curr = mid
						vControl = points[idx]
						continue
					}
					break
				}
				flattenConic(&out, curr, vControl, vStart, 0)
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
				flattenCubic(&out, curr, ctrl1, ctrl2, to, 0)
				curr = to
			} else {
				idx++
			}
		default:
			idx++
		}
	}

	if out[len(out)-1] != vStart {
		out = append(out, vStart)
	}
	return out
}

func clipOutline(outline *Outline, radius int32) *Outline {
	if len(outline.Points) < 3 {
		return outline
	}

	type Edge struct {
		p1, p2 api.Vector
	}
	var edges []Edge

	startIdx := 0
	for _, endIdx := range outline.Contours {
		if endIdx < startIdx {
			continue
		}
		for i := startIdx; i <= endIdx; i++ {
			p1 := outline.Points[i]
			p2 := outline.Points[startIdx]
			if i < endIdx {
				p2 = outline.Points[i+1]
			}
			if p1 != p2 {
				edges = append(edges, Edge{p1, p2})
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

	for i := 0; i < len(edges); i++ {
		for j := i + 1; j < len(edges); j++ {
			e1 := edges[i]
			e2 := edges[j]

			P := e1.p1
			E := api.Vector{X: e1.p2.X - e1.p1.X, Y: e1.p2.Y - e1.p1.Y}
			Q := e2.p1
			F := api.Vector{X: e2.p2.X - e2.p1.X, Y: e2.p2.Y - e2.p1.Y}

			denom := int64(E.Y)*int64(F.X) - int64(E.X)*int64(F.Y)
			if denom == 0 {
				continue
			}
			tNum := int64(Q.Y-P.Y)*int64(F.X) - int64(Q.X-P.X)*int64(F.Y)
			uNum := int64(Q.Y-P.Y)*int64(E.X) - int64(Q.X-P.X)*int64(E.Y)

			t := float64(tNum) / float64(denom)
			u := float64(uNum) / float64(denom)

			if t > 1e-5 && t < 1.0-1e-5 && u > 1e-5 && u < 1.0-1e-5 {
				ix := P.X + int32(math.Round(float64(E.X)*t))
				iy := P.Y + int32(math.Round(float64(E.Y)*t))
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
		}
	}

	isLeft := func(p1, p2 api.Vector, x, y int32) int64 {
		dx1 := int64(p2.X - p1.X)
		dy1 := int64(y - p1.Y)
		dx2 := int64(x - p1.X)
		dy2 := int64(p2.Y - p1.Y)
		return dx1*dy1 - dx2*dy2
	}

	calcWinding := func(x, y int32) int {
		winding := 0
		for _, e := range edges {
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
		return winding
	}

	eps := 4.0
	if radius > 0 {
		eps = math.Min(4.0, math.Max(1.0, float64(radius)*0.25))
	}

	var validSegments []SubSegment
	for _, seg := range subSegments {
		p1 := allPoints[seg.p1]
		p2 := allPoints[seg.p2]

		midX := (p1.X + p2.X) / 2
		midY := (p1.Y + p2.Y) / 2

		dx := p2.X - p1.X
		dy := p2.Y - p1.Y
		l := math.Hypot(float64(dx), float64(dy))
		if l == 0 {
			continue
		}
		nx := -float64(dy) / l
		ny := float64(dx) / l

		pLeftX := midX + int32(math.Round(nx*eps))
		pLeftY := midY + int32(math.Round(ny*eps))
		pRightX := midX - int32(math.Round(nx*eps))
		pRightY := midY - int32(math.Round(ny*eps))

		wLeft := calcWinding(pLeftX, pLeftY)
		wRight := calcWinding(pRightX, pRightY)

		if wLeft != 0 && wRight == 0 {
			validSegments = append(validSegments, seg)
		} else if wLeft == 0 && wRight != 0 {
			validSegments = append(validSegments, SubSegment{seg.p2, seg.p1})
		}
	}

	result := &Outline{}
	used := make([]bool, len(validSegments))

	for {
		startSeg := -1
		for i, u := range used {
			if !u {
				startSeg = i
				break
			}
		}
		if startSeg == -1 {
			break
		}

		currSeg := startSeg
		used[currSeg] = true
		startID := validSegments[currSeg].p1
		currID := validSegments[currSeg].p2

		contourPoints := []api.Vector{allPoints[startID]}

		for {
			nextSeg := -1
			for i, u := range used {
				if !u && validSegments[i].p1 == currID {
					nextSeg = i
					break
				}
			}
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

func (s *Stroker) strokeContour(points []api.Vector, result *Outline) {
	if len(points) < 2 {
		return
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
		dx, dy := float64(p2.X-p1.X), float64(p2.Y-p1.Y)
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
		return
	}

	r := float64(s.radius)

	for i := 0; i < len(segments); i++ {
		seg := segments[i]
		offX, offY := int32(math.Round(seg.nx*r)), int32(math.Round(seg.ny*r))

		p1, p2 := seg.p1, seg.p2
		if !isClosed && s.lineCap == LineCapSquare {
			tx, ty := seg.ny, -seg.nx
			if i == 0 {
				p1.X -= int32(math.Round(tx * r))
				p1.Y -= int32(math.Round(ty * r))
			}
			if i == len(segments)-1 {
				p2.X += int32(math.Round(tx * r))
				p2.Y += int32(math.Round(ty * r))
			}
		}

		lp1 := api.Vector{X: p1.X + offX, Y: p1.Y + offY}
		lp2 := api.Vector{X: p2.X + offX, Y: p2.Y + offY}
		rp1 := api.Vector{X: p1.X - offX, Y: p1.Y - offY}
		rp2 := api.Vector{X: p2.X - offX, Y: p2.Y - offY}

		if i > 0 {
			prev := segments[i-1]
			cross := prev.nx*seg.ny - prev.ny*seg.nx
			if cross < 0 {
				s.addJoin(&leftPoints, prev.p2, prev.nx, prev.ny, seg.nx, seg.ny, true)
				if trim, ok := innerTrimPoint(prev.p2, -prev.nx, -prev.ny, -seg.nx, -seg.ny, r, prev.length, seg.length); ok && len(rightPoints) > 0 {
					rightPoints[len(rightPoints)-1] = trim
					rp1 = trim
				}
			} else if cross > 0 {
				s.addJoin(&rightPoints, prev.p2, -prev.nx, -prev.ny, -seg.nx, -seg.ny, false)
				if trim, ok := innerTrimPoint(prev.p2, prev.nx, prev.ny, seg.nx, seg.ny, r, prev.length, seg.length); ok && len(leftPoints) > 0 {
					leftPoints[len(leftPoints)-1] = trim
					lp1 = trim
				}
			}
		} else if !isClosed {
			s.addCap(&leftPoints, &rightPoints, seg.p1, seg.nx, seg.ny, true)
		}

		if len(leftPoints) == 0 || leftPoints[len(leftPoints)-1] != lp1 {
			leftPoints = append(leftPoints, lp1)
		}
		leftPoints = append(leftPoints, lp2)

		if len(rightPoints) == 0 || rightPoints[len(rightPoints)-1] != rp1 {
			rightPoints = append(rightPoints, rp1)
		}
		rightPoints = append(rightPoints, rp2)
	}

	if !isClosed {
		last := segments[len(segments)-1]
		s.addCap(&leftPoints, &rightPoints, last.p2, last.nx, last.ny, false)

		newStartIdx := len(result.Points)
		result.Points = append(result.Points, leftPoints...)
		for i := len(rightPoints) - 1; i >= 0; i-- {
			result.Points = append(result.Points, rightPoints[i])
		}
		for i := newStartIdx; i < len(result.Points); i++ {
			result.Tags = append(result.Tags, 1)
		}
		result.Contours = append(result.Contours, len(result.Points)-1)
		return
	}

	first, last := segments[0], segments[len(segments)-1]
	cross := last.nx*first.ny - last.ny*first.nx
	if cross < 0 {
		s.addJoin(&leftPoints, first.p1, last.nx, last.ny, first.nx, first.ny, true)
		if trim, ok := innerTrimPoint(first.p1, -last.nx, -last.ny, -first.nx, -first.ny, r, last.length, first.length); ok && len(rightPoints) >= 2 {
			rightPoints[len(rightPoints)-1] = trim
			rightPoints[0] = trim
		}
	} else if cross > 0 {
		s.addJoin(&rightPoints, first.p1, -last.nx, -last.ny, -first.nx, -first.ny, false)
		if trim, ok := innerTrimPoint(first.p1, last.nx, last.ny, first.nx, first.ny, r, last.length, first.length); ok && len(leftPoints) >= 2 {
			leftPoints[len(leftPoints)-1] = trim
			leftPoints[0] = trim
		}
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

func (s *Stroker) addJoin(pts *[]api.Vector, p api.Vector, nx1, ny1, nx2, ny2 float64, left bool) {
	dot := nx1*nx2 + ny1*ny2
	if dot > 0.9999 {
		return
	}
	cross := nx1*ny2 - ny1*nx2
	if (left && cross >= 0) || (!left && cross <= 0) {
		return
	}

	r := float64(s.radius)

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
				X: p.X + int32(math.Cos(a)*r),
				Y: p.Y + int32(math.Sin(a)*r),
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
	if math.Hypot(mx-float64(p.X), my-float64(p.Y)) > radius*miterLimit {
		return api.Vector{}, false
	}
	return api.Vector{X: int32(math.Round(mx)), Y: int32(math.Round(my))}, true
}

func (s *Stroker) addCap(leftPts, rightPts *[]api.Vector, p api.Vector, nx, ny float64, start bool) {
	r := float64(s.radius)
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
				X: p.X + int32(math.Cos(a)*r),
				Y: p.Y + int32(math.Sin(a)*r),
			}
			if start {
				*leftPts = append(*leftPts, v)
			} else {
				*rightPts = append(*rightPts, v)
			}
		}
	}
}
