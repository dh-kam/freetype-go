package raster

import (
	"cmp"
	"errors"
	"slices"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

// ErrMonoProfileOverflow is returned when monochrome scan conversion exceeds
// the maximum allowed profile sample budget.
var ErrMonoProfileOverflow = errors.New("raster: mono profile sample limit exceeded")

const (
	maxMonoProfileSamples = 4 << 20 // 4,194,304 int64 samples (~32 MiB)
	monoProfileOverhead   = 12      // fixed per-profile budget overhead (~96 bytes)
)

// FreeType-compatible outline flags used by the monochrome B&W scan converter.
const (
	monoOutlineEvenOddFill    = 0x02
	monoOutlineIgnoreDropouts = 0x08
	monoOutlineSmartDropouts  = 0x10
	monoOutlineIncludeStubs   = 0x20
	monoOutlineHighPrecision  = 0x100
	monoOutlineSinglePass     = 0x200
)

type monoFlowState int

const (
	monoStateUnknown monoFlowState = iota
	monoStateAscending
	monoStateDescending
)

// monoProfile represents a Y-monotonic (or X-monotonic in pass 2) chain of
// scanline intersections, mirroring FreeType's TProfile in ftraster.c.
type monoProfile struct {
	flowUp          bool
	overshootTop    bool
	overshootBottom bool

	// start is the lowest scanline index (inclusive) after finalization.
	// During recording of a descending profile, start holds the highest scanline
	// index and samples are stored top-to-bottom in monoWorker.sampleSlab[offset:offset+count];
	// finishContour reverses them and renderPass binds xs so xs[y-start] always
	// gives the intersection X at scanline y.
	start  int
	offset int
	count  int
	xs     []int64

	// nextLink points to the next profile in contour order (at the top of a
	// Flow_Up profile, or at the bottom of a Flow_Down profile).
	nextLink *monoProfile
}

func (p *monoProfile) end() int {
	return p.start + len(p.xs) - 1
}

type monoPoint struct {
	x int64
	y int64
}

type monoWorker struct {
	width int
	rows  int
	pitch int

	buffer     []byte
	packedMono bool
	flipY      bool
	graySpans  func(y int, spans []Span)
	spanBuf    []byte // temporary packed mono buffer when graySpans != nil

	precisionBits   uint
	precisionShift  uint
	precision       int64
	precisionHalf   int64
	precisionStep   int64
	precisionJitter int64

	evenOdd        bool
	dropOutControl int

	// Current pass bounds (in scaled scanline units).
	minY int64
	maxY int64

	// Pass state during outline decomposition.
	state           monoFlowState
	lastX           int64
	lastY           int64
	fresh           bool
	joint           bool
	curProfile      *monoProfile
	contourProfiles []*monoProfile
	profiles        []*monoProfile
	sampleSlab      []int64
	profileChunk    []monoProfile
	profileChunkPos int
	totalSamples    int
	maxSamples      int
	overflow        bool
}

func (w *monoWorker) allocProfile() *monoProfile {
	const chunkSize = 256
	if w.profileChunkPos >= len(w.profileChunk) {
		w.profileChunk = make([]monoProfile, chunkSize)
		w.profileChunkPos = 0
	}
	p := &w.profileChunk[w.profileChunkPos]
	w.profileChunkPos++
	return p
}

func (w *monoWorker) sampleLimit() int {
	if w.maxSamples > 0 {
		return w.maxSamples
	}
	return maxMonoProfileSamples
}

func (r *SmoothRasterizer) renderMono(outline api.Outline, bitmap api.Bitmap) error {
	graySpans := r.getGraySpans()
	vb, ok, err := validateRasterBitmap(bitmap, graySpans != nil, maxRasterBitmapDim, ErrBitmapTooLarge)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	rows := vb.rows
	width := vb.width
	pitch := vb.pitch
	buffer := vb.buffer
	packedMono := vb.packedMono

	flags := core.OutlineFlags(outline)
	w := monoWorker{
		width:      width,
		rows:       rows,
		pitch:      pitch,
		buffer:     buffer,
		packedMono: packedMono,
		graySpans:  graySpans,
		evenOdd:    flags&monoOutlineEvenOddFill != 0,
		maxSamples: maxMonoProfileSamples,
	}
	if _, _, ok := api.GetBitmapPlacement(bitmap); ok {
		w.flipY = true
	}
	if graySpans != nil {
		w.pitch = core.BitmapPitch(width, api.MODE_MONO)
		if w.pitch <= 0 || uint64(w.pitch)*uint64(rows) > maxRasterBitmapBytes {
			return ErrBitmapTooLarge
		}
		w.spanBuf = make([]byte, w.pitch*rows)
		w.buffer = w.spanBuf
		w.packedMono = true
	}

	w.setHighPrecision(flags&monoOutlineHighPrecision != 0)
	w.dropOutControl = monoDropOutControl(flags)

	// Pass 1: Horizontal sweep (normal spans + horizontal dropouts).
	if err := w.renderPass(outline, false); err != nil {
		return err
	}

	// Pass 2: Vertical sweep (horizontal sweep in ftraster.c nomenclature),
	// skipped only when FT_OUTLINE_SINGLE_PASS is set.
	if flags&monoOutlineSinglePass == 0 {
		if err := w.renderPass(outline, true); err != nil {
			return err
		}
	}

	if graySpans != nil {
		w.emitGraySpans()
	}
	return nil
}

func monoDropOutControl(flags int) int {
	if flags&monoOutlineIgnoreDropouts != 0 {
		return 0
	}
	mode := 2 // default: exclude stubs, floor (non-smart)
	if flags&monoOutlineSmartDropouts != 0 {
		mode = 5
	}
	if flags&monoOutlineIncludeStubs != 0 {
		if mode == 5 {
			mode = 4
		} else {
			mode = 1
		}
	}
	return mode
}

func (w *monoWorker) setHighPrecision(high bool) {
	if high {
		w.precisionBits = 12
		w.precisionShift = 6
		w.precision = 1 << 12
		w.precisionHalf = 1 << 11
		w.precisionStep = w.precision >> 4
		w.precisionJitter = 24
	} else {
		w.precisionBits = 6
		w.precisionShift = 0
		w.precision = 1 << 6
		w.precisionHalf = 1 << 5
		w.precisionStep = w.precision >> 1
		w.precisionJitter = 2
	}
}

func (w *monoWorker) scaled(v int32) int64 {
	return (int64(v) << w.precisionShift) - w.precisionHalf
}

func (w *monoWorker) floorCoord(x int64) int64 {
	return x & -w.precision
}

func (w *monoWorker) ceilingCoord(x int64) int64 {
	return ((x - 1) & -w.precision) + w.precision
}

func (w *monoWorker) truncCoord(x int64) int {
	return int(x >> w.precisionBits)
}

func (w *monoWorker) isBottomOvershoot(x int64) bool {
	return w.ceilingCoord(x)-x >= w.precisionHalf
}

func (w *monoWorker) isTopOvershoot(x int64) bool {
	return x-w.floorCoord(x) >= w.precisionHalf
}

func (w *monoWorker) outlinePoint(pt api.Vector, flipped bool) monoPoint {
	x := clampOutlineCoord(pt.X)
	y := clampOutlineCoord(pt.Y)
	if w.flipY {
		fy := (int64(w.rows) << 6) - int64(y)
		if fy < -int64(maxOutlineCoord) {
			fy = -int64(maxOutlineCoord)
		} else if fy > int64(maxOutlineCoord) {
			fy = int64(maxOutlineCoord)
		}
		y = int32(fy)
	}
	sx := w.scaled(x)
	sy := w.scaled(y)
	if flipped {
		return monoPoint{x: sy, y: sx}
	}
	return monoPoint{x: sx, y: sy}
}

func (w *monoWorker) renderPass(outline api.Outline, flipped bool) error {
	w.profiles = w.profiles[:0]
	w.sampleSlab = w.sampleSlab[:0]
	w.profileChunk = nil
	w.profileChunkPos = 0
	w.totalSamples = 0
	w.overflow = false
	var maxScanline int
	if flipped {
		maxScanline = w.width
	} else {
		maxScanline = w.rows
	}
	if maxScanline <= 0 {
		return nil
	}
	w.minY = 0
	w.maxY = int64(maxScanline-1) << w.precisionBits

	w.decompose(outline, flipped)
	if w.overflow {
		return ErrMonoProfileOverflow
	}
	if len(w.profiles) == 0 {
		return nil
	}
	for _, p := range w.profiles {
		p.xs = w.sampleSlab[p.offset : p.offset+p.count]
	}
	w.sweep(maxScanline, flipped)
	return nil
}

func (w *monoWorker) decompose(outline api.Outline, flipped bool) {
	points := outline.GetPoints()
	tags := outline.GetTags()
	contours := outline.GetContours()

	first := 0
	for _, last := range contours {
		if last < first || last >= len(points) || last >= len(tags) {
			continue
		}

		vStart := w.outlinePoint(points[first], flipped)
		vLast := w.outlinePoint(points[last], flipped)
		point := first
		limit := last
		tag := curveTag(tags[first])
		if tag == curveTagCubic {
			first = last + 1
			continue
		}
		if tag == curveTagConic {
			if curveTag(tags[last]) == curveTagOn {
				vStart = vLast
				limit--
			} else {
				vStart = monoMidpoint(vStart, vLast)
				vLast = vStart
			}
			point--
		}

		w.state = monoStateUnknown
		w.curProfile = nil
		w.contourProfiles = w.contourProfiles[:0]
		w.fresh = false
		w.joint = false
		w.lastX = vStart.x
		w.lastY = vStart.y

		for point < limit {
			if w.overflow {
				return
			}
			point++
			tag = curveTag(tags[point])
			switch tag {
			case curveTagOn:
				vec := w.outlinePoint(points[point], flipped)
				w.lineTo(vec.x, vec.y, flipped)
			case curveTagConic:
				ctrl := w.outlinePoint(points[point], flipped)
				for {
					if point >= limit {
						w.conicTo(ctrl, vStart)
						goto closeContour
					}
					point++
					vec := w.outlinePoint(points[point], flipped)
					tag = curveTag(tags[point])
					if tag == curveTagOn {
						w.conicTo(ctrl, vec)
						break
					}
					if tag != curveTagConic {
						goto closeContour
					}
					mid := monoMidpoint(ctrl, vec)
					w.conicTo(ctrl, mid)
					ctrl = vec
				}
			case curveTagCubic:
				if point+1 > limit || curveTag(tags[point+1]) != curveTagCubic {
					goto closeContour
				}
				ctrl1 := w.outlinePoint(points[point], flipped)
				point++
				ctrl2 := w.outlinePoint(points[point], flipped)
				point++
				if point <= limit {
					vec := w.outlinePoint(points[point], flipped)
					w.cubicTo(ctrl1, ctrl2, vec)
				} else {
					w.cubicTo(ctrl1, ctrl2, vStart)
					goto closeContour
				}
			}
		}

		w.lineTo(vStart.x, vStart.y, flipped)

	closeContour:
		if w.overflow {
			return
		}
		w.finishContour()
		if w.overflow {
			return
		}
		first = last + 1
	}
}

func monoMidpoint(a, b monoPoint) monoPoint {
	return monoPoint{
		x: (a.x + b.x) / 2,
		y: (a.y + b.y) / 2,
	}
}

func (w *monoWorker) newProfile(state monoFlowState, overshoot bool) {
	if w.overflow {
		return
	}
	limit := w.sampleLimit()
	if monoProfileOverhead > limit-w.totalSamples {
		w.overflow = true
		w.curProfile = nil
		return
	}
	w.totalSamples += monoProfileOverhead

	p := w.allocProfile()
	*p = monoProfile{
		flowUp: state == monoStateAscending,
		offset: len(w.sampleSlab),
	}
	if p.flowUp {
		p.overshootBottom = overshoot
	} else {
		p.overshootTop = overshoot
	}
	w.state = state
	w.curProfile = p
	w.fresh = true
	w.joint = false
}

func (w *monoWorker) endProfile(overshoot bool) {
	p := w.curProfile
	if p == nil {
		return
	}
	if p.count > 0 {
		if p.flowUp {
			p.overshootTop = overshoot
		} else {
			p.overshootBottom = overshoot
		}
		w.contourProfiles = append(w.contourProfiles, p)
	}
	w.curProfile = nil
	w.fresh = false
	w.joint = false
}

func (w *monoWorker) finishContour() {
	if w.curProfile != nil {
		var overshoot bool
		if w.state == monoStateAscending {
			overshoot = w.isTopOvershoot(w.lastY)
		} else if w.state == monoStateDescending {
			overshoot = w.isBottomOvershoot(w.lastY)
		}
		w.endProfile(overshoot)
	}

	cp := w.contourProfiles
	if len(cp) == 0 {
		return
	}

	// If the contour started mid-way through a monotonic run, the last and first
	// profiles share the same flow direction and must be merged into one profile.
	// When the closing edge lands on the exact starting scanline of the first
	// profile, FreeType's Convert_Glyph drops the first entry of fProfile (keeping
	// the closing profile's X coordinate at the joint scanline).
	if len(cp) >= 2 && cp[len(cp)-1].flowUp == cp[0].flowUp {
		last := cp[len(cp)-1]
		first := cp[0]
		fStart := first.offset
		fCount := first.count
		if last.flowUp {
			// last runs from last.start up to last.start+count-1; first continues upward.
			if last.start+last.count-1 == first.start {
				fStart++
				fCount--
			}
			last.overshootTop = first.overshootTop
		} else {
			// Descending profiles are still top-to-bottom: last is above first.
			if last.start-(last.count-1) == first.start {
				fStart++
				fCount--
			}
			last.overshootBottom = first.overshootBottom
		}
		if fCount > 0 {
			limit := w.sampleLimit()
			if fCount > limit-w.totalSamples {
				w.overflow = true
				return
			}
			w.totalSamples += fCount
			// last is always at the tail of w.sampleSlab (last.offset+last.count == len(w.sampleSlab)).
			w.sampleSlab = append(w.sampleSlab, w.sampleSlab[fStart:fStart+fCount]...)
			last.count += fCount
		}
		cp[0] = last
		cp = cp[:len(cp)-1]
	}

	// Finalize descending profiles (convert top-to-bottom into bottom-to-top)
	// and link profiles in cyclic contour order.
	n := len(cp)
	for i := 0; i < n; i++ {
		p := cp[i]
		p.nextLink = cp[(i+1)%n]
		if !p.flowUp {
			p.start = p.start - p.count + 1
			xs := w.sampleSlab[p.offset : p.offset+p.count]
			for l, r := 0, len(xs)-1; l < r; l, r = l+1, r-1 {
				xs[l], xs[r] = xs[r], xs[l]
			}
		}
		w.profiles = append(w.profiles, p)
	}
}

func (w *monoWorker) lineTo(x, y int64, flipped bool) {
	if w.overflow {
		return
	}
	if y == w.lastY {
		if !flipped && y >= w.minY && y <= w.maxY && y == w.floorCoord(y) && x != w.lastX {
			x1, x2 := w.lastX, x
			if x1 > x2 {
				x1, x2 = x2, x1
			}
			e1 := w.ceilingCoord(x1)
			e2 := w.floorCoord(x2)
			if e1 <= e2 {
				p1 := w.truncCoord(e1)
				p2 := w.truncCoord(e2)
				if p1 < 0 {
					p1 = 0
				}
				if p2 >= w.width {
					p2 = w.width - 1
				}
				if p1 <= p2 {
					cost := (p2 - p1 + 1 + 15) >> 4
					if cost < 1 {
						cost = 1
					}
					if cost > w.sampleLimit()-w.totalSamples {
						w.overflow = true
						return
					}
					w.totalSamples += cost
					w.fillHorizSpan(w.truncCoord(y), p1, p2)
				}
			}
		}
		w.lastX = x
		return
	}

	switch w.state {
	case monoStateUnknown:
		if y > w.lastY {
			w.newProfile(monoStateAscending, w.isBottomOvershoot(w.lastY))
		} else if y < w.lastY {
			w.newProfile(monoStateDescending, w.isTopOvershoot(w.lastY))
		}
	case monoStateAscending:
		if y < w.lastY {
			overshoot := w.isTopOvershoot(w.lastY)
			w.endProfile(overshoot)
			w.newProfile(monoStateDescending, overshoot)
		}
	case monoStateDescending:
		if y > w.lastY {
			overshoot := w.isBottomOvershoot(w.lastY)
			w.endProfile(overshoot)
			w.newProfile(monoStateAscending, overshoot)
		}
	}

	if w.state == monoStateAscending {
		w.lineUp(w.lastX, w.lastY, x, y, w.minY, w.maxY)
	} else if w.state == monoStateDescending {
		w.lineDown(w.lastX, w.lastY, x, y, w.minY, w.maxY)
	}

	w.lastX = x
	w.lastY = y
}

func (w *monoWorker) lineDown(x1, y1, x2, y2, minY, maxY int64) {
	w.lineUp(x1, -y1, x2, -y2, -maxY, -minY)
}

func (w *monoWorker) lineUp(x1, y1, x2, y2, minY, maxY int64) {
	if w.overflow {
		return
	}
	dy := y2 - y1
	if dy <= 0 || y2 < minY || y1 > maxY {
		return
	}

	var e1, e2 int64
	if y1 < minY {
		e1 = minY
	} else {
		e1 = w.ceilingCoord(y1)
	}
	if y2 > maxY {
		e2 = maxY
	} else {
		e2 = w.floorCoord(y2)
	}
	if w.joint {
		e1 += w.precision
		w.joint = false
	}
	if e1 > e2 {
		if y2 == e2 {
			w.joint = true
		}
		return
	}

	count := int((e2-e1)/w.precision) + 1
	limit := w.sampleLimit()
	if count > limit-w.totalSamples {
		w.overflow = true
		return
	}
	w.totalSamples += count

	p := w.curProfile
	if w.fresh {
		if p.flowUp {
			p.start = w.truncCoord(e1)
		} else {
			p.start = w.truncCoord(-e1)
		}
		w.fresh = false
	}
	w.joint = (e2 == y2)

	dx := x2 - x1
	if dx == 0 {
		for y := e1; y <= e2; y += w.precision {
			w.sampleSlab = append(w.sampleSlab, x1)
			p.count++
		}
		return
	}

	// Exact integer DDA matching FreeType ftraster.c Line_Up (truncating toward x1).
	if dx > 0 {
		ix := (w.precision * dx) / dy
		rx := (w.precision * dx) % dy
		num := (e1 - y1) * dx
		x := x1 + num/dy
		rem := num % dy
		for y := e1; y <= e2; y += w.precision {
			w.sampleSlab = append(w.sampleSlab, x)
			p.count++
			x += ix
			rem += rx
			if rem >= dy {
				rem -= dy
				x++
			}
		}
	} else {
		adx := -dx
		ix := (w.precision * adx) / dy
		rx := (w.precision * adx) % dy
		num := (e1 - y1) * adx
		x := x1 - num/dy
		rem := num % dy
		for y := e1; y <= e2; y += w.precision {
			w.sampleSlab = append(w.sampleSlab, x)
			p.count++
			x -= ix
			rem += rx
			if rem >= dy {
				rem -= dy
				x--
			}
		}
	}
}

func (w *monoWorker) conicTo(ctrl, to monoPoint) {
	// Stack holds consecutive conic arcs (3 points each, sharing endpoints):
	// arc[top+2] = start, arc[top+1] = control, arc[top] = end.
	var stack [32*2 + 3]monoPoint
	arc := 0
	stack[0] = to
	stack[1] = ctrl
	stack[2] = monoPoint{x: w.lastX, y: w.lastY}

	for {
		if w.overflow {
			return
		}
		y1 := stack[arc+2].y
		y2 := stack[arc+1].y
		y3 := stack[arc].y

		// Check if arc is Y-monotonic (or flat).
		if y1 <= y3 {
			if y2 < y1 || y2 > y3 {
				if arc+4 >= len(stack) {
					w.lineTo(stack[arc].x, stack[arc].y, false)
					if arc == 0 {
						return
					}
					arc -= 2
					continue
				}
				splitMonoConic(stack[arc:])
				arc += 2
				continue
			}
			// Monotonic ascending (or horizontal).
			if y1 == y3 {
				w.lastX = stack[arc].x
				w.lastY = stack[arc].y
			} else {
				switch w.state {
				case monoStateUnknown:
					w.newProfile(monoStateAscending, w.isBottomOvershoot(y1))
				case monoStateDescending:
					overshoot := w.isBottomOvershoot(y1)
					w.endProfile(overshoot)
					w.newProfile(monoStateAscending, overshoot)
				}
				w.bezierUp(2, stack[arc:arc+3], w.minY, w.maxY)
				w.lastX = stack[arc].x
				w.lastY = stack[arc].y
			}
		} else {
			if y2 > y1 || y2 < y3 {
				if arc+4 >= len(stack) {
					w.lineTo(stack[arc].x, stack[arc].y, false)
					if arc == 0 {
						return
					}
					arc -= 2
					continue
				}
				splitMonoConic(stack[arc:])
				arc += 2
				continue
			}
			// Monotonic descending.
			switch w.state {
			case monoStateUnknown:
				w.newProfile(monoStateDescending, w.isTopOvershoot(y1))
			case monoStateAscending:
				overshoot := w.isTopOvershoot(y1)
				w.endProfile(overshoot)
				w.newProfile(monoStateDescending, overshoot)
			}
			var neg [3]monoPoint
			neg[0] = monoPoint{x: stack[arc].x, y: -stack[arc].y}
			neg[1] = monoPoint{x: stack[arc+1].x, y: -stack[arc+1].y}
			neg[2] = monoPoint{x: stack[arc+2].x, y: -stack[arc+2].y}
			w.bezierUp(2, neg[:], -w.maxY, -w.minY)
			w.lastX = stack[arc].x
			w.lastY = stack[arc].y
		}

		if arc == 0 {
			return
		}
		arc -= 2
	}
}

func (w *monoWorker) cubicTo(ctrl1, ctrl2, to monoPoint) {
	var stack [32*3 + 4]monoPoint
	arc := 0
	stack[0] = to
	stack[1] = ctrl2
	stack[2] = ctrl1
	stack[3] = monoPoint{x: w.lastX, y: w.lastY}

	for {
		if w.overflow {
			return
		}
		y0 := stack[arc+3].y
		y1 := stack[arc+2].y
		y2 := stack[arc+1].y
		y3 := stack[arc].y

		if y0 <= y3 {
			if y1 < y0 || y1 > y3 || y2 < y0 || y2 > y3 {
				if arc+6 >= len(stack) {
					w.lineTo(stack[arc].x, stack[arc].y, false)
					if arc == 0 {
						return
					}
					arc -= 3
					continue
				}
				splitMonoCubic(stack[arc:])
				arc += 3
				continue
			}
			if y0 == y3 {
				w.lastX = stack[arc].x
				w.lastY = stack[arc].y
			} else {
				switch w.state {
				case monoStateUnknown:
					w.newProfile(monoStateAscending, w.isBottomOvershoot(y0))
				case monoStateDescending:
					overshoot := w.isBottomOvershoot(y0)
					w.endProfile(overshoot)
					w.newProfile(monoStateAscending, overshoot)
				}
				w.bezierUp(3, stack[arc:arc+4], w.minY, w.maxY)
				w.lastX = stack[arc].x
				w.lastY = stack[arc].y
			}
		} else {
			if y1 > y0 || y1 < y3 || y2 > y0 || y2 < y3 {
				if arc+6 >= len(stack) {
					w.lineTo(stack[arc].x, stack[arc].y, false)
					if arc == 0 {
						return
					}
					arc -= 3
					continue
				}
				splitMonoCubic(stack[arc:])
				arc += 3
				continue
			}
			switch w.state {
			case monoStateUnknown:
				w.newProfile(monoStateDescending, w.isTopOvershoot(y0))
			case monoStateAscending:
				overshoot := w.isTopOvershoot(y0)
				w.endProfile(overshoot)
				w.newProfile(monoStateDescending, overshoot)
			}
			var neg [4]monoPoint
			for i := 0; i < 4; i++ {
				neg[i] = monoPoint{x: stack[arc+i].x, y: -stack[arc+i].y}
			}
			w.bezierUp(3, neg[:], -w.maxY, -w.minY)
			w.lastX = stack[arc].x
			w.lastY = stack[arc].y
		}

		if arc == 0 {
			return
		}
		arc -= 3
	}
}

func splitMonoConic(base []monoPoint) {
	base[4].x = base[2].x
	b := base[1].x
	a := base[2].x + b
	base[3].x = a >> 1
	b = base[0].x + b
	base[1].x = b >> 1
	base[2].x = (a + b) >> 2

	base[4].y = base[2].y
	b = base[1].y
	a = base[2].y + b
	base[3].y = a >> 1
	b = base[0].y + b
	base[1].y = b >> 1
	base[2].y = (a + b) >> 2
}

func splitMonoCubic(base []monoPoint) {
	base[6].x = base[3].x
	a := base[0].x + base[1].x
	b := base[1].x + base[2].x
	c := base[2].x + base[3].x
	base[5].x = c >> 1
	c += b
	base[4].x = c >> 2
	base[1].x = a >> 1
	a += b
	base[2].x = a >> 2
	base[3].x = (a + c) >> 3

	base[6].y = base[3].y
	a = base[0].y + base[1].y
	b = base[1].y + base[2].y
	c = base[2].y + base[3].y
	base[5].y = c >> 1
	c += b
	base[4].y = c >> 2
	base[1].y = a >> 1
	a += b
	base[2].y = a >> 2
	base[3].y = (a + c) >> 3
}

// bezierUp traces a Y-monotonic ascending Bezier curve (degree 2 or 3) across
// integer scanlines [e1, e2], matching FreeType's Bezier_Up in ftraster.c.
func (w *monoWorker) bezierUp(degree int, initial []monoPoint, minY, maxY int64) {
	if w.overflow {
		return
	}
	y1 := initial[degree].y
	y2 := initial[0].y
	if y2 < minY || y1 > maxY {
		return
	}

	var e1, e2 int64
	if y1 < minY {
		e1 = minY
	} else {
		e1 = w.ceilingCoord(y1)
	}
	if y2 > maxY {
		e2 = maxY
	} else {
		e2 = w.floorCoord(y2)
	}
	if w.joint {
		e1 += w.precision
		w.joint = false
	}
	if e1 > e2 {
		if y2 == e2 {
			w.joint = true
		}
		return
	}

	count := int((e2-e1)/w.precision) + 1
	limit := w.sampleLimit()
	if count > limit-w.totalSamples {
		w.overflow = true
		return
	}
	w.totalSamples += count

	p := w.curProfile
	if w.fresh {
		if p.flowUp {
			p.start = w.truncCoord(e1)
		} else {
			p.start = w.truncCoord(-e1)
		}
		w.fresh = false
	}
	w.joint = (e2 == y2)

	var stack [32*3 + 7]monoPoint
	for i := 0; i <= degree; i++ {
		stack[i] = initial[i]
	}
	arc := 0
	y := e1

	for y <= e2 {
		ys := stack[arc+degree].y
		ye := stack[arc].y
		if ye < y {
			if arc == 0 {
				break
			}
			arc -= degree
			continue
		}

		// Subdivide until both |dx| and dy are within precisionStep.
		xs := stack[arc+degree].x
		xe := stack[arc].x
		dx := xe - xs
		dy := ye - ys
		if (dy > w.precisionStep || absInt64(dx) > w.precisionStep) && arc+2*degree < len(stack) {
			if degree == 2 {
				splitMonoConic(stack[arc:])
			} else {
				splitMonoCubic(stack[arc:])
			}
			arc += degree
			// If the lower half already lies entirely below y, discard it immediately.
			if stack[arc].y < y {
				arc -= degree
			}
			continue
		}

		// Record all scanlines falling within [ys, ye], matching ftraster.c Bezier_Up.
		for y <= e2 && y <= ye {
			var x int64
			if dy <= 0 || y <= ys || dx == 0 {
				x = xs
			} else if dx > 0 {
				x = xs + ((y-ys)*dx+dy-1)/dy
			} else {
				x = xs - ((y-ys)*(-dx)+dy-1)/dy
			}
			w.sampleSlab = append(w.sampleSlab, x)
			p.count++
			y += w.precision
		}

		if arc == 0 {
			break
		}
		arc -= degree
	}
}

func (w *monoWorker) sweep(numScanlines int, flipped bool) {
	// Sort profiles once by starting scanline so sweep maintains an active
	// sweep-line set in O(P log P + totalSamples) instead of O(numScanlines * P).
	slices.SortStableFunc(w.profiles, func(a, b *monoProfile) int {
		return cmp.Compare(a.start, b.start)
	})

	left := make([]*monoProfile, 0, min(len(w.profiles), 64))
	right := make([]*monoProfile, 0, min(len(w.profiles), 64))
	type dropItem struct {
		x1, x2, e1, e2 int64
		left, right    *monoProfile
	}
	drops := make([]dropItem, 0, 8)
	cursor := 0

	for y := 0; y < numScanlines; y++ {
		// Expire profiles that ended before scanline y.
		dstL := 0
		for _, p := range left {
			if y < p.start+len(p.xs) {
				left[dstL] = p
				dstL++
			}
		}
		left = left[:dstL]

		if !w.evenOdd {
			dstR := 0
			for _, p := range right {
				if y < p.start+len(p.xs) {
					right[dstR] = p
					dstR++
				}
			}
			right = right[:dstR]
		}

		// Activate profiles starting at or before scanline y.
		for cursor < len(w.profiles) && w.profiles[cursor].start <= y {
			p := w.profiles[cursor]
			cursor++
			if y < p.start+len(p.xs) {
				if w.evenOdd || p.flowUp {
					left = append(left, p)
				} else {
					right = append(right, p)
				}
			}
		}

		if len(left) == 0 && len(right) == 0 {
			if cursor >= len(w.profiles) {
				break
			}
			nextY := w.profiles[cursor].start
			if nextY >= numScanlines {
				break
			}
			if nextY > y {
				y = nextY - 1
			}
			continue
		}

		drops = drops[:0]
		lastFilledX := -1

		if w.evenOdd {
			if len(left) < 2 {
				continue
			}
			sortMonoProfiles(left, y)
			for i := 0; i+1 < len(left); i += 2 {
				pL := left[i]
				pR := left[i+1]
				x1 := pL.xs[y-pL.start]
				x2 := pR.xs[y-pR.start]
				if e1, e2, isDrop := w.drawSpan(y, x1, x2, flipped, &lastFilledX); isDrop {
					drops = append(drops, dropItem{x1: x1, x2: x2, e1: e1, e2: e2, left: pL, right: pR})
				}
			}
			for _, d := range drops {
				w.drawDropOut(y, d.x1, d.x2, d.e1, d.e2, d.left, d.right, flipped)
			}
			continue
		}

		n := len(left)
		if len(right) < n {
			n = len(right)
		}
		if n == 0 {
			continue
		}

		sortMonoProfiles(left, y)
		sortMonoProfiles(right, y)

		// Because left and right are both sorted ascending, both min(left[i], right[i])
		// and max(left[i], right[i]) are monotonically non-decreasing in i, so
		// tracking lastFilledX coalesces overlapping spans in O(width) per scanline
		// while preserving exact pixel coverage and dropout detection.
		for i := 0; i < n; i++ {
			pL := left[i]
			pR := right[i]
			x1 := pL.xs[y-pL.start]
			x2 := pR.xs[y-pR.start]
			if x1 > x2 {
				x1, x2 = x2, x1
				pL, pR = pR, pL
			}
			if e1, e2, isDrop := w.drawSpan(y, x1, x2, flipped, &lastFilledX); isDrop {
				drops = append(drops, dropItem{x1: x1, x2: x2, e1: e1, e2: e2, left: pL, right: pR})
			}
		}
		for _, d := range drops {
			w.drawDropOut(y, d.x1, d.x2, d.e1, d.e2, d.left, d.right, flipped)
		}
	}
}

func sortMonoProfiles(list []*monoProfile, y int) {
	if len(list) <= 16 {
		for i := 1; i < len(list); i++ {
			cur := list[i]
			cx := cur.xs[y-cur.start]
			j := i - 1
			for j >= 0 && list[j].xs[y-list[j].start] > cx {
				list[j+1] = list[j]
				j--
			}
			list[j+1] = cur
		}
		return
	}
	slices.SortFunc(list, func(a, b *monoProfile) int {
		return cmp.Compare(a.xs[y-a.start], b.xs[y-b.start])
	})
}

func (w *monoWorker) drawSpan(scanY int, x1, x2 int64, flipped bool, lastFilledX *int) (int64, int64, bool) {
	e1 := w.ceilingCoord(x1)
	e2 := w.floorCoord(x2)
	if e1 <= e2 {
		if !flipped {
			// Pass 1 (horizontal): draw filled span [p1, p2] inclusive, coalescing
			// against pixels already filled on this scanline.
			p1 := w.truncCoord(e1)
			p2 := w.truncCoord(e2)
			if p1 <= *lastFilledX {
				p1 = *lastFilledX + 1
			}
			if p1 <= p2 {
				w.fillHorizSpan(scanY, p1, p2)
				if p2 < w.width {
					*lastFilledX = p2
				} else {
					*lastFilledX = w.width - 1
				}
			}
		} else {
			// Pass 2 (Horizontal_Sweep_Span in ftraster.c): set boundary pixels
			// when the vertical span endpoints land exactly on a pixel center.
			if x1 == e1 {
				w.setPixel(scanY, w.truncCoord(e1), true)
			}
			if x2 == e2 {
				w.setPixel(scanY, w.truncCoord(e2), true)
			}
		}
		return e1, e2, false
	}

	// Dropout: no pixel center lies in [x1, x2].
	return e1, e2, w.dropOutControl != 0
}

func (w *monoWorker) drawDropOut(scanY int, x1, x2, e1, e2 int64, left, right *monoProfile, flipped bool) {
	p1 := w.truncCoord(e1)
	p2 := w.truncCoord(e2)
	// e1 == e2 + precision so p1 == p2 + 1.

	limit := w.width
	if flipped {
		limit = w.rows
	}
	// If both candidate pixels are outside the bitmap, skip.
	if p1 < 0 || p2 >= limit {
		return
	}

	// If either adjacent pixel on this scanline is already lit, no dropout pixel is needed.
	if p2 >= 0 && w.getPixel(scanY, p2, flipped) {
		return
	}
	if p1 < limit && w.getPixel(scanY, p1, flipped) {
		return
	}

	// Exclude stubs for dropOutControl == 2 or 5.
	if w.dropOutControl == 2 || w.dropOutControl == 5 {
		if w.isMonoStub(scanY, x1, x2, left, right) {
			return
		}
	}

	var p int
	if w.dropOutControl == 4 || w.dropOutControl == 5 {
		// Smart dropout matching ftraster.c SMART(p, q):
		// FLOOR(((x1 + x2) + precision*63/64) >> 1).
		p = w.truncCoord(w.floorCoord((x1 + x2 + w.precision*63/64) >> 1))
	} else {
		// Non-smart dropout: choose left/bottom pixel e2.
		p = p2
	}

	// Clamp to the in-bounds candidate when the chosen side falls outside [0, limit).
	if p < 0 {
		p = 0
	} else if p >= limit {
		p = limit - 1
	}
	w.setPixel(scanY, p, flipped)
}

func (w *monoWorker) isMonoStub(scanY int, x1, x2 int64, left, right *monoProfile) bool {
	// Bottom stub: both profiles start at scanY and are directly linked at bottom.
	// In FreeType ftraster.c, a terminal dropout is suppressed as a stub unless
	// both profiles overshoot past the pixel boundary AND span width >= 0.5 px.
	if scanY == left.start && scanY == right.start {
		if (!left.flowUp && left.nextLink == right) || (!right.flowUp && right.nextLink == left) {
			if !(left.overshootBottom && right.overshootBottom && x2-x1 >= w.precisionHalf) {
				return true
			}
		}
	}
	// Top stub: both profiles end at scanY and are directly linked at top.
	if scanY == left.end() && scanY == right.end() {
		if (left.flowUp && left.nextLink == right) || (right.flowUp && right.nextLink == left) {
			if !(left.overshootTop && right.overshootTop && x2-x1 >= w.precisionHalf) {
				return true
			}
		}
	}
	return false
}

func (w *monoWorker) outputY(y int) int {
	if w.flipY {
		return w.rows - 1 - y
	}
	return y
}

func (w *monoWorker) fillHorizSpan(scanY, p1, p2 int) {
	if scanY < 0 || scanY >= w.rows {
		return
	}
	if p1 < 0 {
		p1 = 0
	}
	if p2 >= w.width {
		p2 = w.width - 1
	}
	if p1 > p2 {
		return
	}
	outY := w.outputY(scanY)
	if w.packedMono {
		core.FillMonoSpan(w.buffer, w.pitch, outY, p1, p2+1)
		return
	}
	row := w.buffer[outY*w.pitch : outY*w.pitch+w.width]
	for x := p1; x <= p2; x++ {
		row[x] = 255
	}
}

func (w *monoWorker) setPixel(scanCoord, pos int, flipped bool) {
	var x, y int
	if flipped {
		x, y = scanCoord, pos
	} else {
		x, y = pos, scanCoord
	}
	if x < 0 || x >= w.width || y < 0 || y >= w.rows {
		return
	}
	outY := w.outputY(y)
	if w.packedMono {
		core.SetMonoPixel(w.buffer, w.pitch, x, outY, true)
		return
	}
	w.buffer[outY*w.pitch+x] = 255
}

func (w *monoWorker) getPixel(scanCoord, pos int, flipped bool) bool {
	var x, y int
	if flipped {
		x, y = scanCoord, pos
	} else {
		x, y = pos, scanCoord
	}
	if x < 0 || x >= w.width || y < 0 || y >= w.rows {
		return false
	}
	outY := w.outputY(y)
	if w.packedMono {
		return core.MonoPixel(w.buffer, w.pitch, x, outY)
	}
	return w.buffer[outY*w.pitch+x] != 0
}

func (w *monoWorker) emitGraySpans() {
	spans := make([]Span, 0, 16)
	for outY := 0; outY < w.rows; outY++ {
		spans = spans[:0]
		x := 0
		for x < w.width {
			if !core.MonoPixel(w.buffer, w.pitch, x, outY) {
				x++
				continue
			}
			start := x
			for x < w.width && core.MonoPixel(w.buffer, w.pitch, x, outY) {
				x++
			}
			spans = append(spans, Span{
				X:        int16(start),
				Len:      uint16(x - start),
				Coverage: 255,
			})
		}
		if len(spans) > 0 {
			w.graySpans(outY, spans)
		}
	}
}
