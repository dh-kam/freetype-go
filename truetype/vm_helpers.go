package truetype

import (
	"fmt"
	stdmath "math"

	"github.com/dh-kam/freetype-go/api"
	ftmath "github.com/dh-kam/freetype-go/math"
)

const (
	outlineTagTouchX = 0x08
	outlineTagTouchY = 0x10
)

// push adds a value to the stack.
func (e *ExecutionEnv) push(val int32) error {
	if e.StackTop >= len(e.Stack) {
		return e.recordError(fmt.Errorf("%w: max stack elements %d", ErrStackOverflow, len(e.Stack)))
	}
	// BCE hint
	_ = e.Stack[e.StackTop]
	e.Stack[e.StackTop] = val
	e.StackTop++
	return nil
}

func (e *ExecutionEnv) checkCallDepth() error {
	if len(e.CallStack) >= e.effectiveMaxCallDepth() {
		return fmt.Errorf("%w: limit %d", ErrCallDepthExceeded, e.effectiveMaxCallDepth())
	}
	return nil
}

func (e *ExecutionEnv) checkLoopCallRepeat(count int32) error {
	if count > e.effectiveMaxLoopCallRepeat() {
		return fmt.Errorf("%w: limit %d", ErrLoopCallRepeatExceeded, e.effectiveMaxLoopCallRepeat())
	}
	return nil
}

// pop removes and returns the top value from the stack.
func (e *ExecutionEnv) pop() (int32, error) {
	if e.StackTop <= 0 {
		return 0, fmt.Errorf("stack underflow")
	}
	e.StackTop--
	return e.Stack[e.StackTop], nil
}

// skip moves the IP to the matching ELSE or EIF.
func (e *ExecutionEnv) skip(allowElse bool) error {
	nesting := 1
	for nesting > 0 {
		if err := e.consumeStep(); err != nil {
			return err
		}
		e.IP++
		if e.IP >= len(e.Code) {
			return fmt.Errorf("unexpected end of code while skipping")
		}
		op := e.Code[e.IP]
		switch {
		case op == 0x58: // IF
			nesting++
		case op == 0x59: // EIF
			nesting--
		case op == 0x1B: // ELSE
			if nesting == 1 && allowElse {
				nesting--
			}
		case op >= 0xB0 && op <= 0xB7: // PUSHB[1..8]
			n := int(op - 0xB0 + 1)
			e.IP += n
		case op >= 0xB8 && op <= 0xBF: // PUSHW[1..8]
			n := int(op - 0xB8 + 1)
			e.IP += n * 2
		case op == 0x40: // NPUSHB
			if e.IP+1 >= len(e.Code) {
				return fmt.Errorf("truncated NPUSHB")
			}
			n := int(e.Code[e.IP+1])
			e.IP += n + 1
		case op == 0x41: // NPUSHW
			if e.IP+1 >= len(e.Code) {
				return fmt.Errorf("truncated NPUSHW")
			}
			n := int(e.Code[e.IP+1])
			e.IP += n*2 + 1
		}
	}
	e.IP++
	return nil
}

// project returns the projection of a point onto the ProjVector.
func (e *ExecutionEnv) project(p api.Vector) int32 {
	return projectWithVector(p, e.GS.ProjVector)
}

func (e *ExecutionEnv) dualProject(p api.Vector) int32 {
	return projectWithVector(p, e.GS.DualVector)
}

func projectWithVector(p api.Vector, v api.Vector) int32 {
	dot := int64(p.X)*int64(v.X) + int64(p.Y)*int64(v.Y)
	return int32(divRound(dot, 0x4000))
}

// move moves a point by a distance along the FreeVector.
func (e *ExecutionEnv) move(p *api.Vector, distance int32) {
	if e.GS.FreeVector.X != 0 && !e.backwardSuppressesXMove() {
		p.X += int32(divRound(int64(distance)*int64(e.GS.FreeVector.X), 0x4000))
	}
	if e.GS.FreeVector.Y != 0 && !e.backwardSuppressesYMove() {
		p.Y += int32(divRound(int64(distance)*int64(e.GS.FreeVector.Y), 0x4000))
	}
}

func (e *ExecutionEnv) getProjectedDistance(p1, p2 api.Vector) int32 {
	return e.project(p2) - e.project(p1)
}

func (e *ExecutionEnv) getDualProjectedDistance(p1, p2 api.Vector) int32 {
	return e.dualProject(p2) - e.dualProject(p1)
}

func (e *ExecutionEnv) pointAlongFreedom(base api.Vector, distance int32) api.Vector {
	p := base
	e.move(&p, distance)
	return p
}

func (e *ExecutionEnv) moveProjected(p *api.Vector, distance int32) error {
	if e.backwardSuppressesAllMove() {
		return nil
	}
	denom := int64(e.GS.FreeVector.X)*int64(e.GS.ProjVector.X) + int64(e.GS.FreeVector.Y)*int64(e.GS.ProjVector.Y)
	if denom == 0 {
		return fmt.Errorf("freedom vector is perpendicular to projection vector")
	}
	num := int64(distance) * 0x4000 * 0x4000
	freeDistance := divRound(num, denom)
	if freeDistance > int64(^uint32(0)>>1) || freeDistance < -int64(^uint32(0)>>1)-1 {
		return fmt.Errorf("projected move overflows int32: %d", freeDistance)
	}
	e.move(p, int32(freeDistance))
	return nil
}

func (e *ExecutionEnv) backwardSuppressesXMove() bool {
	return e.GS.BackwardCompatibility && e.GS.FreeVector.X != 0
}

func (e *ExecutionEnv) backwardSuppressesYMove() bool {
	return e.GS.BackwardCompatibility && e.GS.FreeVector.Y != 0 && e.iupXCalled && e.iupYCalled
}

func (e *ExecutionEnv) backwardSuppressesAllMove() bool {
	if !e.GS.BackwardCompatibility {
		return false
	}
	xSuppressed := e.GS.FreeVector.X == 0 || e.backwardSuppressesXMove()
	ySuppressed := e.GS.FreeVector.Y == 0 || e.backwardSuppressesYMove()
	return xSuppressed && ySuppressed
}

func divRound(num, den int64) int64 {
	if den < 0 {
		num = -num
		den = -den
	}
	if num >= 0 {
		return (num + den/2) / den
	}
	return -((-num + den/2) / den)
}

func normalizeLineVector(p1, p2 api.Vector, perpendicular bool) (api.Vector, error) {
	dx := int64(p2.X) - int64(p1.X)
	dy := int64(p2.Y) - int64(p1.Y)
	if dx == 0 && dy == 0 {
		return api.Vector{}, fmt.Errorf("cannot set vector from coincident points")
	}
	length := stdmath.Hypot(float64(dx), float64(dy))
	x := int32(stdmath.Round(float64(dx) * 0x4000 / length))
	y := int32(stdmath.Round(float64(dy) * 0x4000 / length))
	if perpendicular {
		x, y = -y, x
	}
	return api.Vector{X: x, Y: y}, nil
}

func normalizeStackVector(x, y int32) (api.Vector, error) {
	if x == 0 && y == 0 {
		return api.Vector{}, fmt.Errorf("cannot set vector from zero stack vector")
	}
	length := stdmath.Hypot(float64(x), float64(y))
	return api.Vector{
		X: int32(stdmath.Round(float64(x) * 0x4000 / length)),
		Y: int32(stdmath.Round(float64(y) * 0x4000 / length)),
	}, nil
}

func stackF2Dot14(v int32) int32 {
	return int32(int16(v))
}

func zonePointer(val int32) (int, error) {
	if val != 0 && val != 1 {
		return 0, fmt.Errorf("invalid zone pointer: %d", val)
	}
	return int(val), nil
}

func (e *ExecutionEnv) hasNonSquareRatios() bool {
	return e.XRatio != 0 && e.YRatio != 0 && e.XRatio != e.YRatio
}

func (e *ExecutionEnv) currentRatio() int32 {
	if !e.hasNonSquareRatios() {
		return 1 << 16
	}
	xr := e.XRatio
	yr := e.YRatio
	if e.GS.ProjVector.Y == 0 {
		return xr
	}
	if e.GS.ProjVector.X == 0 {
		return yr
	}
	x := float64(e.GS.ProjVector.X) * float64(xr) / 0x4000
	y := float64(e.GS.ProjVector.Y) * float64(yr) / 0x4000
	return int32(stdmath.Round(stdmath.Hypot(x, y)))
}

func (e *ExecutionEnv) currentPpem() int32 {
	if !e.hasNonSquareRatios() {
		return int32(e.PPEM)
	}
	return ftmath.MulFix(int32(e.PPEM), e.currentRatio())
}

func (e *ExecutionEnv) readCVT(idx int) int32 {
	v := e.CVT[idx]
	if !e.hasNonSquareRatios() {
		return v
	}
	r := e.currentRatio()
	if r == 1<<16 {
		return v
	}
	return ftmath.MulFix(v, r)
}

func (e *ExecutionEnv) writeCVT(idx int, val int32) {
	if !e.hasNonSquareRatios() {
		e.CVT[idx] = val
		return
	}
	r := e.currentRatio()
	if r == 1<<16 || r == 0 {
		e.CVT[idx] = val
		return
	}
	e.CVT[idx] = ftmath.DivFix(val, r)
}

func (e *ExecutionEnv) scaleFUnits(value int32) int32 {
	if e.TTMetricsScale != 0 {
		return ftmath.MulFix(value, e.TTMetricsScale)
	}
	if e.UnitsPerEm == 0 || e.PPEM <= 0 {
		return value
	}
	num := int64(value) * int64(e.PPEM) * 64
	return int32(divRound(num, int64(e.UnitsPerEm)))
}

func applyMinimumDistance(distance int32, minimum F26Dot6) int32 {
	minDist := int32(minimum)
	if minDist < 0 {
		minDist = -minDist
	}
	if distance >= 0 {
		if distance < minDist {
			return minDist
		}
		return distance
	}
	if distance > -minDist {
		return -minDist
	}
	return distance
}

func applyMinimumDistanceForSign(distance, original int32, minimum F26Dot6) int32 {
	minDist := int32(minimum)
	if minDist < 0 {
		minDist = -minDist
	}
	if original >= 0 {
		if distance < minDist {
			return minDist
		}
		return distance
	}
	if distance > -minDist {
		return -minDist
	}
	return distance
}

func abs32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

func (z *Zone) hasUnscaledOriginalPoint(idx int) bool {
	return z != nil && idx >= 0 && idx < len(z.UnscaledOriginalPoints)
}

func (z *Zone) originalInterpolationPoints() []api.Vector {
	if z != nil && len(z.UnscaledOriginalPoints) >= len(z.OriginalPoints) {
		return z.UnscaledOriginalPoints
	}
	if z == nil {
		return nil
	}
	return z.OriginalPoints
}

func axisCoord(points []api.Vector, idx, axis int) int32 {
	if axis == 0 {
		return points[idx].Y
	}
	return points[idx].X
}

func setAxisCoord(points []api.Vector, idx, axis int, value int32) {
	if axis == 0 {
		points[idx].Y = value
		return
	}
	points[idx].X = value
}

func (e *ExecutionEnv) dualProjectUnscaledDistance(baseZone *Zone, baseIdx int, pointZone *Zone, pointIdx int, scale bool) int32 {
	if baseZone == nil || pointZone == nil {
		return 0
	}
	if !baseZone.hasUnscaledOriginalPoint(baseIdx) || !pointZone.hasUnscaledOriginalPoint(pointIdx) {
		return e.getDualProjectedDistance(baseZone.OriginalPoints[baseIdx], pointZone.OriginalPoints[pointIdx])
	}
	delta := api.Vector{
		X: pointZone.UnscaledOriginalPoints[pointIdx].X - baseZone.UnscaledOriginalPoints[baseIdx].X,
		Y: pointZone.UnscaledOriginalPoints[pointIdx].Y - baseZone.UnscaledOriginalPoints[baseIdx].Y,
	}
	if !scale {
		return projectWithVector(delta, e.GS.DualVector)
	}
	if e.XScale == e.YScale {
		return scaleUnscaledFUnit(projectWithVector(delta, e.GS.DualVector), e.XScale)
	}
	delta.X = scaleUnscaledFUnit(delta.X, e.XScale)
	delta.Y = scaleUnscaledFUnit(delta.Y, e.YScale)
	return projectWithVector(delta, e.GS.DualVector)
}

func scaleUnscaledFUnit(value, scale int32) int32 {
	return ftmath.MulFix(value<<6, scale)
}

func (e *ExecutionEnv) dualProjectHintDistance(baseZone *Zone, baseIdx int, pointZone *Zone, pointIdx int) int32 {
	return e.dualProjectUnscaledDistance(baseZone, baseIdx, pointZone, pointIdx, true)
}

func (e *ExecutionEnv) dualProjectIPDistance(baseZone *Zone, baseIdx int, pointZone *Zone, pointIdx int, twilight bool) int32 {
	if twilight {
		return e.getDualProjectedDistance(baseZone.OriginalPoints[baseIdx], pointZone.OriginalPoints[pointIdx])
	}
	return e.dualProjectUnscaledDistance(baseZone, baseIdx, pointZone, pointIdx, e.XScale != e.YScale)
}

func (e *ExecutionEnv) shiftReference(opcode byte) (int, int, int32, error) {
	refZoneIdx := e.ZP1
	refIdx := e.RP2
	if opcode&0x01 != 0 {
		refZoneIdx = e.ZP0
		refIdx = e.RP1
	}
	refZone := &e.Zones[refZoneIdx]
	if refIdx < 0 || refIdx >= len(refZone.Points) || refIdx >= len(refZone.OriginalPoints) {
		return 0, 0, 0, fmt.Errorf("reference point out of bounds: %d", refIdx)
	}
	shift := e.referencePointShift(refZone, refIdx)
	return refZoneIdx, refIdx, shift, nil
}

func (e *ExecutionEnv) referencePointShift(refZone *Zone, refIdx int) int32 {
	return e.project(refZone.Points[refIdx]) - e.dualProject(refZone.OriginalPoints[refIdx])
}

func contourBounds(zone *Zone, contour int32) (int, int, error) {
	if contour < 0 {
		return 0, 0, fmt.Errorf("contour index out of bounds: %d", contour)
	}
	if len(zone.Contours) == 0 {
		if contour != 0 {
			return 0, 0, fmt.Errorf("contour index out of bounds: %d", contour)
		}
		return 0, len(zone.Points), nil
	}
	if int(contour) >= len(zone.Contours) {
		return 0, 0, fmt.Errorf("contour index out of bounds: %d", contour)
	}
	start := 0
	if contour > 0 {
		start = zone.Contours[contour-1] + 1
	}
	limit := zone.Contours[contour] + 1
	if start < 0 || start > len(zone.Points) || limit < start || limit > len(zone.Points) {
		return 0, 0, fmt.Errorf("invalid contour bounds: contour=%d start=%d limit=%d", contour, start, limit)
	}
	return start, limit, nil
}

func realPointLimit(zone *Zone, zoneIdx int) int {
	if zoneIdx == 1 && len(zone.Contours) > 0 {
		limit := zone.Contours[len(zone.Contours)-1] + 1
		if limit >= 0 && limit < len(zone.Points) {
			return limit
		}
	}
	return len(zone.Points)
}

func (e *ExecutionEnv) deltaAmount(opcode byte, arg int32) (int32, bool) {
	ppemBase := e.GS.DeltaBase
	switch opcode {
	case 0x71, 0x74:
		ppemBase += 16
	case 0x72, 0x75:
		ppemBase += 32
	}
	targetPPEM := ppemBase + int32((uint32(arg)&0xF0)>>4)
	if e.currentPpem() != targetPPEM {
		return 0, false
	}

	steps := int32(uint32(arg)&0x0F) - 8
	if steps >= 0 {
		steps++
	}
	shift := e.GS.DeltaShift
	if shift < 0 {
		shift = 0
	}
	if shift > 6 {
		return 0, true
	}
	return steps << uint(6-shift), true
}

func intersectLines(a0, a1, b0, b1 api.Vector) (api.Vector, bool) {
	dax := float64(a1.X - a0.X)
	day := float64(a1.Y - a0.Y)
	dbx := float64(b1.X - b0.X)
	dby := float64(b1.Y - b0.Y)
	dx := float64(b0.X - a0.X)
	dy := float64(b0.Y - a0.Y)

	discriminant := dax*(-dby) + day*dbx
	dotproduct := dax*dbx + day*dby
	if 19*stdmath.Abs(discriminant) <= stdmath.Abs(dotproduct) {
		return api.Vector{
			X: int32((int64(a0.X) + int64(a1.X) + int64(b0.X) + int64(b1.X)) / 4),
			Y: int32((int64(a0.Y) + int64(a1.Y) + int64(b0.Y) + int64(b1.Y)) / 4),
		}, false
	}

	val := dx*(-dby) + dy*dbx
	return api.Vector{
		X: a0.X + int32(stdmath.Round(val*dax/discriminant)),
		Y: a0.Y + int32(stdmath.Round(val*day/discriminant)),
	}, true
}

func (e *ExecutionEnv) setSuperRound(gridPeriod, selector int32) {
	var period int32
	switch selector & 0xC0 {
	case 0:
		period = gridPeriod / 2
	case 0x40:
		period = gridPeriod
	case 0x80:
		period = gridPeriod * 2
	default:
		period = gridPeriod
	}

	var phase int32
	switch selector & 0x30 {
	case 0x10:
		phase = period / 4
	case 0x20:
		phase = period / 2
	case 0x30:
		phase = period * 3 / 4
	}

	var threshold int32
	if selector&0x0F == 0 {
		threshold = period - 1
	} else {
		threshold = ((selector & 0x0F) - 4) * period / 8
	}

	e.GS.SuperRoundPeriod = period >> 8
	e.GS.SuperRoundPhase = phase >> 8
	e.GS.SuperRoundThreshold = threshold >> 8
}

func (e *ExecutionEnv) roundSuper(value int32, useDivision bool) int32 {
	period := e.GS.SuperRoundPeriod
	if period <= 0 {
		return value
	}
	phase := e.GS.SuperRoundPhase
	threshold := e.GS.SuperRoundThreshold
	if value >= 0 {
		base := value + threshold - phase
		var rounded int32
		if useDivision {
			rounded = (base / period) * period
		} else {
			rounded = base & -period
		}
		rounded += phase
		if rounded < 0 {
			return phase
		}
		return rounded
	}

	base := threshold - phase - value
	var rounded int32
	if useDivision {
		rounded = -((base / period) * period)
	} else {
		rounded = -(base & -period)
	}
	rounded -= phase
	if rounded > 0 {
		return -phase
	}
	return rounded
}

func (e *ExecutionEnv) applySingleWidthDistance(distance int32, useOriginalBand bool) int32 {
	cutIn := int32(e.GS.SingleWidthCutIn)
	if cutIn <= 0 {
		return distance
	}
	width := int32(e.GS.SingleWidthValue)
	magnitude := distance
	if magnitude < 0 {
		magnitude = -magnitude
	}
	if useOriginalBand {
		if magnitude < width+cutIn && magnitude > width-cutIn {
			if distance >= 0 {
				return width
			}
			return -width
		}
		return distance
	}
	if abs32(magnitude-width) < cutIn {
		if distance >= 0 {
			return width
		}
		return -width
	}
	return distance
}

func (e *ExecutionEnv) effectiveInterpreterVersion() int32 {
	if e.InterpreterVersion > 0 {
		return e.InterpreterVersion
	}
	return 35
}

func (e *ExecutionEnv) isMonoRenderMode() bool {
	return e.RenderMode == api.RenderModeMono
}

func (e *ExecutionEnv) isGrayscaleRendering() bool {
	if e.Grayscale {
		return true
	}
	return e.RenderMode != api.RenderModeNone && e.RenderMode != api.RenderModeMono
}

func (e *ExecutionEnv) getInfo(selector int32) int32 {
	var res int32
	if selector&0x0001 != 0 {
		res = e.effectiveInterpreterVersion()
	}
	if selector&0x0002 != 0 && e.Rotated {
		res |= 1 << 8
	}
	if selector&0x0004 != 0 && e.Stretched {
		res |= 1 << 9
	}
	if selector&0x0008 != 0 && e.Variation {
		res |= 1 << 10
	}
	if selector&0x0020 != 0 && e.isGrayscaleRendering() {
		res |= 1 << 12
	}

	if e.effectiveInterpreterVersion() >= 40 && e.RenderMode != api.RenderModeNone && !e.isMonoRenderMode() {
		if selector&0x0040 != 0 {
			res |= 1 << 13
		}
		if selector&0x0100 != 0 && e.RenderMode == api.RenderModeLCDV {
			res |= 1 << 15
		}
		if selector&0x0400 != 0 {
			res |= 1 << 17
		}
		if selector&0x0800 != 0 {
			res |= 1 << 18
		}
		if selector&0x1000 != 0 &&
			e.RenderMode != api.RenderModeMono &&
			e.RenderMode != api.RenderModeLCD &&
			e.RenderMode != api.RenderModeLCDV {
			res |= 1 << 19
		}
	}

	return res
}

func (e *ExecutionEnv) touch(pIdx int, axis int, zoneIdx int) {
	zone := &e.Zones[zoneIdx]
	if axis == 0 { // y
		if pIdx >= 0 && pIdx < len(zone.TouchedY) {
			zone.TouchedY[pIdx] = true
		}
		if pIdx >= 0 && pIdx < len(zone.Tags) {
			zone.Tags[pIdx] |= outlineTagTouchY
		}
	} else { // x
		if pIdx >= 0 && pIdx < len(zone.TouchedX) {
			zone.TouchedX[pIdx] = true
		}
		if pIdx >= 0 && pIdx < len(zone.Tags) {
			zone.Tags[pIdx] |= outlineTagTouchX
		}
	}
}

func (e *ExecutionEnv) touchCurrent(pIdx int, zoneIdx int) {
	if e.GS.FreeVector.X != 0 {
		e.touch(pIdx, 1, zoneIdx)
	}
	if e.GS.FreeVector.Y != 0 {
		e.touch(pIdx, 0, zoneIdx)
	}
}

func (e *ExecutionEnv) untouch(pIdx int, axis int, zoneIdx int) {
	zone := &e.Zones[zoneIdx]
	if axis == 0 { // y
		if pIdx >= 0 && pIdx < len(zone.TouchedY) {
			zone.TouchedY[pIdx] = false
		}
		if pIdx >= 0 && pIdx < len(zone.Tags) {
			zone.Tags[pIdx] &^= outlineTagTouchY
		}
	} else { // x
		if pIdx >= 0 && pIdx < len(zone.TouchedX) {
			zone.TouchedX[pIdx] = false
		}
		if pIdx >= 0 && pIdx < len(zone.Tags) {
			zone.Tags[pIdx] &^= outlineTagTouchX
		}
	}
}

func (e *ExecutionEnv) untouchCurrent(pIdx int, zoneIdx int) {
	if e.GS.FreeVector.X != 0 {
		e.untouch(pIdx, 1, zoneIdx)
	}
	if e.GS.FreeVector.Y != 0 {
		e.untouch(pIdx, 0, zoneIdx)
	}
}

func (e *ExecutionEnv) interpolateUntouched(axis int) error {
	zone := &e.Zones[e.ZP2]
	if len(zone.Contours) == 0 {
		return nil
	}

	startPoint := 0
	for _, endPoint := range zone.Contours {
		if endPoint >= len(zone.Points) || endPoint < startPoint {
			if err := e.consumeStep(); err != nil {
				return err
			}
			continue
		}
		if err := e.consumeSteps(endPoint - startPoint + 1); err != nil {
			return err
		}
		e.interpolateContour(startPoint, endPoint, axis, zone)
		startPoint = endPoint + 1
	}
	return nil
}

func (e *ExecutionEnv) interpolateContour(first, last int, axis int, zone *Zone) {
	if first < 0 || last < first || last >= len(zone.Points) || last >= len(zone.OriginalPoints) {
		return
	}
	if axis == 0 {
		if last >= len(zone.TouchedY) {
			return
		}
	} else {
		if last >= len(zone.TouchedX) {
			return
		}
	}

	touched := make([]int, 0)
	if axis == 0 { // Y
		_ = zone.TouchedY[last]
		for i := first; i <= last; i++ {
			if zone.TouchedY[i] {
				touched = append(touched, i)
			}
		}
	} else { // X
		_ = zone.TouchedX[last]
		for i := first; i <= last; i++ {
			if zone.TouchedX[i] {
				touched = append(touched, i)
			}
		}
	}

	if len(touched) == 0 {
		return
	}

	if len(touched) == 1 {
		idx := touched[0]
		var shift int32
		if axis == 0 {
			_ = zone.Points[last]
			_ = zone.OriginalPoints[last]
			shift = zone.Points[idx].Y - zone.OriginalPoints[idx].Y
			for i := first; i <= last; i++ {
				if i != idx {
					zone.Points[i].Y = zone.OriginalPoints[i].Y + shift
				}
			}
		} else {
			_ = zone.Points[last]
			_ = zone.OriginalPoints[last]
			shift = zone.Points[idx].X - zone.OriginalPoints[idx].X
			for i := first; i <= last; i++ {
				if i != idx {
					zone.Points[i].X = zone.OriginalPoints[i].X + shift
				}
			}
		}
		return
	}

	for i := 0; i < len(touched)-1; i++ {
		e.interpolateUntouchedRange(touched[i]+1, touched[i+1]-1, touched[i], touched[i+1], axis, zone)
	}

	firstTouched := touched[0]
	lastTouched := touched[len(touched)-1]
	e.interpolateUntouchedRange(lastTouched+1, last, lastTouched, firstTouched, axis, zone)
	e.interpolateUntouchedRange(first, firstTouched-1, lastTouched, firstTouched, axis, zone)
}

func (e *ExecutionEnv) interpolateUntouchedRange(first, last, ref1, ref2, axis int, zone *Zone) {
	if first > last {
		return
	}

	orus := zone.originalInterpolationPoints()
	orus1 := axisCoord(orus, ref1, axis)
	orus2 := axisCoord(orus, ref2, axis)
	if orus1 > orus2 {
		orus1, orus2 = orus2, orus1
		ref1, ref2 = ref2, ref1
	}

	org1 := axisCoord(zone.OriginalPoints, ref1, axis)
	org2 := axisCoord(zone.OriginalPoints, ref2, axis)
	cur1 := axisCoord(zone.Points, ref1, axis)
	cur2 := axisCoord(zone.Points, ref2, axis)
	delta1 := cur1 - org1
	delta2 := cur2 - org2
	var scale int32
	scaleValid := false

	for i := first; i <= last; i++ {
		orig := axisCoord(zone.OriginalPoints, i, axis)

		var next int32
		switch {
		case orig <= org1:
			next = orig + delta1
		case orig >= org2:
			next = orig + delta2
		case cur1 == cur2 || orus1 == orus2:
			next = cur1
		default:
			if !scaleValid {
				scale = ftmath.DivFix(cur2-cur1, orus2-orus1)
				scaleValid = true
			}
			next = cur1 + ftmath.MulFix(axisCoord(orus, i, axis)-orus1, scale)
		}

		setAxisCoord(zone.Points, i, axis, next)
	}
}

// round rounds a 26.6 value according to the current RoundState.
func (e *ExecutionEnv) round(value int32) int32 {
	return e.roundWithCompensation(value, 0)
}

func (e *ExecutionEnv) roundWithCompensation(value, compensation int32) int32 {
	switch e.GS.RoundState {
	case 0: // Round to Half Grid
		if value >= 0 {
			rounded := ((value + compensation) & ^63) + 32
			if rounded < 0 {
				return 32
			}
			return rounded
		}
		rounded := -(((compensation - value) & ^63) + 32)
		if rounded > 0 {
			return -32
		}
		return rounded
	case 1: // Round to Grid
		if value >= 0 {
			rounded := (value + compensation + 32) & ^63
			if rounded < 0 {
				return 0
			}
			return rounded
		}
		rounded := -((compensation - value + 32) & ^63)
		if rounded > 0 {
			return 0
		}
		return rounded
	case 2: // Round to Double Grid
		if value >= 0 {
			rounded := (value + compensation + 16) & ^31
			if rounded < 0 {
				return 0
			}
			return rounded
		}
		rounded := -((compensation - value + 16) & ^31)
		if rounded > 0 {
			return 0
		}
		return rounded
	case 3: // Round Up To Grid
		if value >= 0 {
			rounded := (value + compensation + 63) & ^63
			if rounded < 0 {
				return 0
			}
			return rounded
		}
		rounded := -((compensation - value + 63) & ^63)
		if rounded > 0 {
			return 0
		}
		return rounded
	case 4: // Round Down To Grid
		if value >= 0 {
			rounded := (value + compensation) & ^63
			if rounded < 0 {
				return 0
			}
			return rounded
		}
		rounded := -((compensation - value) & ^63)
		if rounded > 0 {
			return 0
		}
		return rounded
	case 5: // Round Off
		return compensateDistance(value, compensation)
	case 6: // Super Round
		return e.roundSuperWithCompensation(value, compensation, false)
	case 7: // Super Round 45 degrees
		return e.roundSuperWithCompensation(value, compensation, true)
	default:
		return value
	}
}

func compensateDistance(value, compensation int32) int32 {
	if value >= 0 {
		next := value + compensation
		if next < 0 {
			return 0
		}
		return next
	}
	next := value - compensation
	if next > 0 {
		return 0
	}
	return next
}

func (e *ExecutionEnv) roundSuperWithCompensation(value, compensation int32, useDivision bool) int32 {
	period := e.GS.SuperRoundPeriod
	if period <= 0 {
		return value
	}
	phase := e.GS.SuperRoundPhase
	threshold := e.GS.SuperRoundThreshold
	if value >= 0 {
		base := value + threshold - phase + compensation
		var rounded int32
		if useDivision {
			rounded = (base / period) * period
		} else {
			rounded = base & -period
		}
		rounded += phase
		if rounded < 0 {
			return phase
		}
		return rounded
	}

	base := threshold - phase + compensation - value
	var rounded int32
	if useDivision {
		rounded = -((base / period) * period)
	} else {
		rounded = -(base & -period)
	}
	rounded -= phase
	if rounded > 0 {
		return -phase
	}
	return rounded
}

func (e *ExecutionEnv) engineCompensation(opcode byte) int32 {
	return int32(e.GS.Compensations[opcode&0x03])
}
