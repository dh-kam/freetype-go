package raster

import (
	"math"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

const (
	emboldenMiterLimit = 2.0
	maxStemDarkenPx    = 2.0
)

func clampStemDarkenPx(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0
	}
	if v > maxStemDarkenPx {
		return maxStemDarkenPx
	}
	return v
}

// EmboldenOutlineXY returns a cloned outline whose contours are offset outward
// by half of (strengthX26, strengthY26) per side along miter-clamped outward
// normals (total stroke thickening ≈ strengthX26 horizontally and strengthY26
// vertically in 26.6 pixel units).
//
// Orientation is detected automatically via total signed area in Y-up space, so
// both TrueType (CW outer, CCW hole) and PostScript/CFF (CCW outer, CW hole)
// outlines thicken consistently on both outer edges and inner counters.
func EmboldenOutlineXY(outline api.Outline, reqPointCount int, strengthX26, strengthY26 int32) *core.Outline {
	if outline == nil {
		return nil
	}
	pts := outline.GetPoints()
	tags := outline.GetTags()
	contours := outline.GetContours()

	ptCount := len(pts)
	if reqPointCount >= 0 && reqPointCount < ptCount {
		ptCount = reqPointCount
	}
	if ptCount > len(tags) {
		ptCount = len(tags)
	}
	if ptCount <= 0 || len(contours) == 0 {
		return cloneOutlineSlice(pts, tags, contours, ptCount, core.OutlineFlags(outline))
	}
	if strengthX26 <= 0 && strengthY26 <= 0 {
		return cloneOutlineSlice(pts, tags, contours, ptCount, core.OutlineFlags(outline))
	}
	if strengthX26 < 0 {
		strengthX26 = 0
	}
	if strengthY26 < 0 {
		strengthY26 = 0
	}

	// Compute total signed area in Y-up coordinates to detect outer winding.
	var area2 float64
	start := 0
	for _, end := range contours {
		if end < start || end >= ptCount {
			continue
		}
		n := end - start + 1
		if n >= 3 {
			for k := 0; k < n; k++ {
				p0 := pts[start+k]
				p1 := pts[start+((k+1)%n)]
				area2 += float64(p0.X)*float64(p1.Y) - float64(p1.X)*float64(p0.Y)
			}
		}
		start = end + 1
	}

	out := cloneOutlineSlice(pts, tags, contours, ptCount, core.OutlineFlags(outline))
	if area2 == 0 {
		return out
	}

	// In Y-up coordinates:
	// - CW outer contour has area2 < 0 -> outward normal is left normal (-ty, +tx) -> orient = +1.
	// - CCW outer contour has area2 > 0 -> outward normal is right normal (+ty, -tx) -> orient = -1.
	orient := 1.0
	if area2 > 0 {
		orient = -1.0
	}
	halfX := float64(strengthX26) * 0.5
	halfY := float64(strengthY26) * 0.5

	start = 0
	for _, end := range contours {
		if end < start || end >= ptCount {
			continue
		}
		n := end - start + 1
		if n >= 3 {
			prevDist, nextDist := buildDistinctNeighbors26(pts, start, n)
			if prevDist != nil {
				for k := 0; k < n; k++ {
					cur := pts[start+k]
					prev := pts[prevDist[k]]
					next := pts[nextDist[k]]
					inDX := float64(cur.X) - float64(prev.X)
					inDY := float64(cur.Y) - float64(prev.Y)
					outDX := float64(next.X) - float64(cur.X)
					outDY := float64(next.Y) - float64(cur.Y)
					mx, my, ok := computeOutwardMiter(inDX, inDY, inDX != 0 || inDY != 0, outDX, outDY, outDX != 0 || outDY != 0, orient)
					if !ok {
						continue
					}
					nx := float64(cur.X) + halfX*mx
					ny := float64(cur.Y) + halfY*my
					out.Points[start+k] = api.Vector{
						X: clampFloatToInt32(math.Round(nx)),
						Y: clampFloatToInt32(math.Round(ny)),
					}
				}
			}
		}
		start = end + 1
	}
	return out
}

// emboldenFloatPoints applies the same orientation-aware miter-clamped outward
// offset directly in Y-up float32 pixel space for Canvas2DRenderer.renderFloatOutline.
func emboldenFloatPoints(pts [][2]float32, contours []int, ptCount int, strengthX, strengthY float32) [][2]float32 {
	if ptCount > len(pts) {
		ptCount = len(pts)
	}
	out := make([][2]float32, len(pts))
	copy(out, pts)
	if ptCount <= 0 || len(contours) == 0 || (strengthX <= 0 && strengthY <= 0) {
		return out
	}
	if strengthX < 0 {
		strengthX = 0
	}
	if strengthY < 0 {
		strengthY = 0
	}

	var area2 float64
	start := 0
	for _, end := range contours {
		if end < start || end >= ptCount {
			continue
		}
		n := end - start + 1
		if n >= 3 {
			for k := 0; k < n; k++ {
				p0 := pts[start+k]
				p1 := pts[start+((k+1)%n)]
				area2 += float64(p0[0])*float64(p1[1]) - float64(p1[0])*float64(p0[1])
			}
		}
		start = end + 1
	}
	if area2 == 0 {
		return out
	}

	orient := 1.0
	if area2 > 0 {
		orient = -1.0
	}
	halfX := float64(strengthX) * 0.5
	halfY := float64(strengthY) * 0.5

	start = 0
	for _, end := range contours {
		if end < start || end >= ptCount {
			continue
		}
		n := end - start + 1
		if n >= 3 {
			prevDist, nextDist := buildDistinctNeighborsF32(pts, start, n)
			if prevDist != nil {
				for k := 0; k < n; k++ {
					cur := pts[start+k]
					prev := pts[prevDist[k]]
					next := pts[nextDist[k]]
					inDX := float64(cur[0]) - float64(prev[0])
					inDY := float64(cur[1]) - float64(prev[1])
					outDX := float64(next[0]) - float64(cur[0])
					outDY := float64(next[1]) - float64(cur[1])
					okIn := math.Abs(inDX) > 1e-6 || math.Abs(inDY) > 1e-6
					okOut := math.Abs(outDX) > 1e-6 || math.Abs(outDY) > 1e-6
					mx, my, ok := computeOutwardMiter(inDX, inDY, okIn, outDX, outDY, okOut, orient)
					if !ok {
						continue
					}
					out[start+k] = [2]float32{
						float32(float64(cur[0]) + halfX*mx),
						float32(float64(cur[1]) + halfY*my),
					}
				}
			}
		}
		start = end + 1
	}
	return out
}

func cloneOutlineSlice(pts []api.Vector, tags []byte, contours []int, ptCount int, flags int) *core.Outline {
	if ptCount < 0 {
		ptCount = 0
	}
	if ptCount > len(pts) {
		ptCount = len(pts)
	}
	tagCount := ptCount
	if tagCount > len(tags) {
		tagCount = len(tags)
	}
	pCopy := make([]api.Vector, ptCount)
	copy(pCopy, pts[:ptCount])
	tCopy := make([]byte, tagCount)
	copy(tCopy, tags[:tagCount])
	cCopy := make([]int, len(contours))
	copy(cCopy, contours)
	return &core.Outline{
		Points:   pCopy,
		Tags:     tCopy,
		Contours: cCopy,
		Flags:    flags,
	}
}

// buildDistinctNeighbors26 precomputes the previous and next distinct point
// indices for every vertex in a contour in O(n) time. Returns (nil, nil) if
// all points in the contour are identical.
func buildDistinctNeighbors26(pts []api.Vector, start, n int) (prevDistinct, nextDistinct []int) {
	firstDiff := -1
	p0 := pts[start]
	for idx := 1; idx < n; idx++ {
		if pts[start+idx] != p0 {
			firstDiff = idx
			break
		}
	}
	if firstDiff < 0 {
		return nil, nil
	}
	prevDistinct = make([]int, n)
	nextDistinct = make([]int, n)

	lastDiff := start + (firstDiff+n-1)%n
	for k := 0; k < n; k++ {
		idx := (firstDiff + k) % n
		cur := start + idx
		prevIdx := start + (idx+n-1)%n
		if pts[cur] != pts[prevIdx] {
			lastDiff = prevIdx
		}
		prevDistinct[idx] = lastDiff
	}

	nextDiff := start + firstDiff
	for k := 0; k < n; k++ {
		idx := (firstDiff + n - 1 - k) % n
		cur := start + idx
		succIdx := start + (idx+1)%n
		if pts[cur] != pts[succIdx] {
			nextDiff = succIdx
		}
		nextDistinct[idx] = nextDiff
	}
	return prevDistinct, nextDistinct
}

func f32PointsDistinct(a, b [2]float32) bool {
	return math.Abs(float64(a[0])-float64(b[0])) > 1e-6 || math.Abs(float64(a[1])-float64(b[1])) > 1e-6
}

// buildDistinctNeighborsF32 precomputes previous and next distinct point
// indices for float32 contours in O(n) time (with fallback to bounded direct
// check only if a tiny drift causes an adjacent pair to be within epsilon
// while the cached anchor is also within epsilon).
func buildDistinctNeighborsF32(pts [][2]float32, start, n int) (prevDistinct, nextDistinct []int) {
	firstDiff := -1
	p0 := pts[start]
	for idx := 1; idx < n; idx++ {
		if f32PointsDistinct(pts[start+idx], p0) {
			firstDiff = idx
			break
		}
	}
	if firstDiff < 0 {
		return nil, nil
	}
	prevDistinct = make([]int, n)
	nextDistinct = make([]int, n)

	lastDiff := start + (firstDiff+n-1)%n
	for k := 0; k < n; k++ {
		idx := (firstDiff + k) % n
		cur := start + idx
		prevIdx := start + (idx+n-1)%n
		if f32PointsDistinct(pts[cur], pts[prevIdx]) {
			lastDiff = prevIdx
		} else if !f32PointsDistinct(pts[cur], pts[lastDiff]) {
			// Rare chain drift where cur drifted back within 1e-6 of lastDiff:
			// keep scanning from cur's previous distinct anchor safely in O(1)
			// amortized or fall back to prevIdx.
			lastDiff = prevIdx
		}
		prevDistinct[idx] = lastDiff
	}

	nextDiff := start + firstDiff
	for k := 0; k < n; k++ {
		idx := (firstDiff + n - 1 - k) % n
		cur := start + idx
		succIdx := start + (idx+1)%n
		if f32PointsDistinct(pts[cur], pts[succIdx]) {
			nextDiff = succIdx
		} else if !f32PointsDistinct(pts[cur], pts[nextDiff]) {
			nextDiff = succIdx
		}
		nextDistinct[idx] = nextDiff
	}
	return prevDistinct, nextDistinct
}

func computeOutwardMiter(inDX, inDY float64, okIn bool, outDX, outDY float64, okOut bool, orient float64) (float64, float64, bool) {
	if !okIn && !okOut {
		return 0, 0, false
	}
	var nInX, nInY, nOutX, nOutY float64
	if okIn {
		lenIn := math.Hypot(inDX, inDY)
		if lenIn > 0 {
			tx, ty := inDX/lenIn, inDY/lenIn
			nInX, nInY = -orient*ty, orient*tx
		} else {
			okIn = false
		}
	}
	if okOut {
		lenOut := math.Hypot(outDX, outDY)
		if lenOut > 0 {
			tx, ty := outDX/lenOut, outDY/lenOut
			nOutX, nOutY = -orient*ty, orient*tx
		} else {
			okOut = false
		}
	}
	if !okIn && !okOut {
		return 0, 0, false
	}
	if !okIn {
		return nOutX, nOutY, true
	}
	if !okOut {
		return nInX, nInY, true
	}

	dot := nInX*nOutX + nInY*nOutY
	denom := 1.0 + dot
	sumX := nInX + nOutX
	sumY := nInY + nOutY

	var mx, my float64
	if denom > 0.25 {
		mx = sumX / denom
		my = sumY / denom
	} else {
		// Near-180° reversal: cap safely along average normal to avoid spikes.
		mx = sumX * 0.5
		my = sumY * 0.5
	}
	mag := math.Hypot(mx, my)
	if mag > emboldenMiterLimit && mag > 0 {
		scale := emboldenMiterLimit / mag
		mx *= scale
		my *= scale
	}
	if math.IsNaN(mx) || math.IsInf(mx, 0) || math.IsNaN(my) || math.IsInf(my, 0) {
		return 0, 0, false
	}
	return mx, my, true
}

func clampFloatToInt32(v float64) int32 {
	if math.IsNaN(v) {
		return 0
	}
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	if v < math.MinInt32 {
		return math.MinInt32
	}
	return int32(v)
}
