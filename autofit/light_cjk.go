package autofit

import (
	"github.com/dh-kam/freetype-go/api"
	"sort"
)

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
