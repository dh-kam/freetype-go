package raster

import (
	"math"
)

// ============================================================================
// SkScan_AAAPath blitter & edge walker (exact port of SkScan_AAAPath.cpp)
// ============================================================================

type skAAABlitter struct {
	buf         []byte
	w, h, pitch int
	isUsingMask bool

	// SafeRLEAdditiveBlitter single-row accumulator (used when !isUsingMask).
	rleLeft  int
	rleWidth int
	rleTop   int
	rleCurrY int
	rleDirty bool
	rleMinX  int
	rleMaxX  int
	rleAlpha []uint8

	// Reusable scratch buffers for skBlitAAATrapezoidRow when length > 32.
	blitAlphas     []uint8
	blitTempAlphas []uint8
}

func skChargeWorkOps(workOps *int, length int) bool {
	if workOps == nil {
		return true
	}
	cost := (length + 7) >> 3
	if cost < 1 {
		cost = 1
	}
	*workOps += cost
	return *workOps <= maxSkiaWalkOps
}

func skSnapAlpha(a uint8) uint8 {
	if a > 247 {
		return 0xFF
	}
	if a < 8 {
		return 0x00
	}
	return a
}

func skSafelyAddAlpha(dst *uint8, delta uint8) {
	sum := int(*dst) + int(delta)
	if sum > 0xFF {
		*dst = 0xFF
	} else {
		*dst = uint8(sum)
	}
}

func (b *skAAABlitter) maskRow(y int) []byte {
	if !b.isUsingMask || y < 0 || y >= b.h {
		return nil
	}
	return b.buf[y*b.pitch : y*b.pitch+b.w]
}

func (b *skAAABlitter) flush() {
	if b.isUsingMask || b.rleCurrY < b.rleTop {
		return
	}
	if b.rleDirty {
		y := b.rleCurrY
		if y >= 0 && y < b.h {
			dstRow := b.buf[y*b.pitch : y*b.pitch+b.w]
			for rx := b.rleMinX; rx <= b.rleMaxX; rx++ {
				a := b.rleAlpha[rx]
				if a != 0 {
					b.rleAlpha[rx] = 0
					sa := skSnapAlpha(a)
					if sa != 0 {
						gx := b.rleLeft + rx
						if gx >= 0 && gx < b.w {
							dstRow[gx] = sa
						}
					}
				}
			}
		} else {
			clear(b.rleAlpha[b.rleMinX : b.rleMaxX+1])
		}
		b.rleDirty = false
	}
	b.rleCurrY = b.rleTop - 1
}

func (b *skAAABlitter) checkY(y int) {
	if y != b.rleCurrY {
		b.flush()
		b.rleCurrY = y
	}
}

func (b *skAAABlitter) rleAddSingle(x, y int, alpha uint8) {
	b.checkY(y)
	rx := x - b.rleLeft
	if rx < 0 || rx >= b.rleWidth {
		return
	}
	if alpha == 0 {
		return
	}
	skSafelyAddAlpha(&b.rleAlpha[rx], alpha)
	if !b.rleDirty {
		b.rleDirty = true
		b.rleMinX = rx
		b.rleMaxX = rx
	} else {
		if rx < b.rleMinX {
			b.rleMinX = rx
		}
		if rx > b.rleMaxX {
			b.rleMaxX = rx
		}
	}
}

func (b *skAAABlitter) rleAddSpan(x, y, width int, alpha uint8) {
	b.checkY(y)
	rx := x - b.rleLeft
	if rx < 0 {
		width += rx
		rx = 0
	}
	if rx+width > b.rleWidth {
		width = b.rleWidth - rx
	}
	if width <= 0 || alpha == 0 {
		return
	}
	end := rx + width - 1
	for i := rx; i <= end; i++ {
		skSafelyAddAlpha(&b.rleAlpha[i], alpha)
	}
	if !b.rleDirty {
		b.rleDirty = true
		b.rleMinX = rx
		b.rleMaxX = end
	} else {
		if rx < b.rleMinX {
			b.rleMinX = rx
		}
		if end > b.rleMaxX {
			b.rleMaxX = end
		}
	}
}

func (b *skAAABlitter) rleAddSlice(x, y int, alphas []uint8) {
	b.checkY(y)
	rx := x - b.rleLeft
	src := alphas
	if rx < 0 {
		if -rx >= len(src) {
			return
		}
		src = src[-rx:]
		rx = 0
	}
	n := len(src)
	if rx+n > b.rleWidth {
		n = b.rleWidth - rx
	}
	if n <= 0 {
		return
	}
	end := rx + n - 1
	for i := 0; i < n; i++ {
		if src[i] != 0 {
			skSafelyAddAlpha(&b.rleAlpha[rx+i], src[i])
		}
	}
	if !b.rleDirty {
		b.rleDirty = true
		b.rleMinX = rx
		b.rleMaxX = end
	} else {
		if rx < b.rleMinX {
			b.rleMinX = rx
		}
		if end > b.rleMaxX {
			b.rleMaxX = end
		}
	}
}

func (b *skAAABlitter) realBlitV1(x, y int, alpha uint8) {
	if alpha == 0 || y < 0 || y >= b.h || x < 0 || x >= b.w {
		return
	}
	b.buf[y*b.pitch+x] = alpha
}

func (b *skAAABlitter) realBlitH(x, y, width int) {
	if y < 0 || y >= b.h {
		return
	}
	if x < 0 {
		width += x
		x = 0
	}
	if x+width > b.w {
		width = b.w - x
	}
	if width <= 0 {
		return
	}
	row := b.buf[y*b.pitch : y*b.pitch+b.w]
	for i := 0; i < width; i++ {
		row[x+i] = 0xFF
	}
}

func (b *skAAABlitter) realBlitAntiH(x, y int, alphas []uint8) {
	if y < 0 || y >= b.h {
		return
	}
	row := b.buf[y*b.pitch : y*b.pitch+b.w]
	for i, a := range alphas {
		if a != 0 {
			gx := x + i
			if gx >= 0 && gx < b.w {
				row[gx] = a
			}
		}
	}
}

func skTrapezoidToAlpha(l1, l2 int32) uint8 {
	area := (l1 + l2) / 2
	return uint8(area >> 8)
}

func skPartialTriangleToAlpha(a, b int32) uint8 {
	area := (a >> 11) * (a >> 11) * (b >> 11)
	return uint8((area >> 8) & 0xFF)
}

func skGetPartialAlphaFixed(alpha uint8, partialHeight int32) uint8 {
	return uint8(skFixedRoundToInt(int32(alpha) * partialHeight))
}

func skGetPartialAlpha(alpha, fullAlpha uint8) uint8 {
	return uint8((uint32(alpha) * uint32(fullAlpha)) >> 8)
}

func skFixedToAlpha(f int32) uint8 {
	return skGetPartialAlphaFixed(0xFF, f)
}

func skApproxIntersection(l1, r1, l2, r2 int32) int32 {
	if l1 > r1 {
		l1, r1 = r1, l1
	}
	if l2 > r2 {
		l2, r2 = r2, l2
	}
	lo := l1
	if l2 > lo {
		lo = l2
	}
	hi := r1
	if r2 < hi {
		hi = r2
	}
	return int32((int64(lo) + int64(hi)) / 2)
}

func skComputeAlphaAboveLine(alphas []uint8, l, r, dY int32, fullAlpha uint8) {
	R := skFixedCeilToInt(r)
	if R <= 0 {
		return
	}
	if R == 1 {
		alphas[0] = skGetPartialAlpha(uint8(((int32(R)<<17)-l-r)>>9), fullAlpha)
		return
	}
	first := skFixed1 - l
	last := r - (int32(R-1) << 16)
	firstH := skFixedMul(first, dY)
	alphas[0] = uint8(skFixedMul(first, firstH) >> 9)
	alpha16 := sk32SatAdd(firstH, dY>>1)
	for i := 1; i < R-1; i++ {
		alphas[i] = uint8(alpha16 >> 8)
		alpha16 = sk32SatAdd(alpha16, dY)
	}
	alphas[R-1] = fullAlpha - skPartialTriangleToAlpha(last, dY)
}

func skComputeAlphaBelowLine(alphas []uint8, l, r, dY int32, fullAlpha uint8) {
	R := skFixedCeilToInt(r)
	if R <= 0 {
		return
	}
	if R == 1 {
		alphas[0] = skGetPartialAlpha(skTrapezoidToAlpha(l, r), fullAlpha)
		return
	}
	first := skFixed1 - l
	last := r - (int32(R-1) << 16)
	lastH := skFixedMul(last, dY)
	alphas[R-1] = uint8(skFixedMul(last, lastH) >> 9)
	alpha16 := sk32SatAdd(lastH, dY>>1)
	for i := R - 2; i > 0; i-- {
		alphas[i] = uint8((alpha16 >> 8) & 0xFF)
		alpha16 = sk32SatAdd(alpha16, dY)
	}
	alphas[0] = fullAlpha - skPartialTriangleToAlpha(first, dY)
}

func skBlitSingleAlpha(blitter *skAAABlitter, y, x int, alpha, fullAlpha uint8, maskRow []byte, noRealBlitter bool) {
	if blitter.isUsingMask {
		if maskRow != nil && x >= 0 && x < len(maskRow) {
			if fullAlpha == 0xFF && !noRealBlitter {
				maskRow[x] = alpha
			} else {
				skSafelyAddAlpha(&maskRow[x], skGetPartialAlpha(alpha, fullAlpha))
			}
		}
		return
	}
	if fullAlpha == 0xFF && !noRealBlitter {
		blitter.realBlitV1(x, y, alpha)
	} else {
		blitter.rleAddSingle(x, y, skGetPartialAlpha(alpha, fullAlpha))
	}
}

func skBlitTwoAlphas(blitter *skAAABlitter, y, x int, a1, a2, fullAlpha uint8, maskRow []byte, noRealBlitter bool) {
	if blitter.isUsingMask {
		if maskRow != nil {
			if x >= 0 && x < len(maskRow) {
				skSafelyAddAlpha(&maskRow[x], a1)
			}
			if x+1 >= 0 && x+1 < len(maskRow) {
				skSafelyAddAlpha(&maskRow[x+1], a2)
			}
		}
		return
	}
	if fullAlpha == 0xFF && !noRealBlitter {
		blitter.realBlitV1(x, y, a1)
		blitter.realBlitV1(x+1, y, a2)
	} else {
		blitter.rleAddSingle(x, y, a1)
		blitter.rleAddSingle(x+1, y, a2)
	}
}

func skBlitFullAlpha(blitter *skAAABlitter, y, x, length int, fullAlpha uint8, maskRow []byte, noRealBlitter bool, workOps *int) bool {
	if length <= 0 {
		return true
	}
	if !skChargeWorkOps(workOps, length) {
		return false
	}
	if blitter.isUsingMask {
		if maskRow != nil {
			start := x
			end := x + length
			if start < 0 {
				start = 0
			}
			if end > len(maskRow) {
				end = len(maskRow)
			}
			for i := start; i < end; i++ {
				skSafelyAddAlpha(&maskRow[i], fullAlpha)
			}
		}
		return true
	}
	if fullAlpha == 0xFF && !noRealBlitter {
		blitter.realBlitH(x, y, length)
	} else {
		blitter.rleAddSpan(x, y, length, fullAlpha)
	}
	return true
}

func skBlitAAATrapezoidRow(blitter *skAAABlitter, y int, ul, ur, ll, lr, lDY, rDY int32, fullAlpha uint8, maskRow []byte, noRealBlitter bool, workOps *int) bool {
	L := skFixedFloorToInt(ul)
	R := skFixedCeilToInt(lr)
	length := R - L
	if length <= 0 {
		return true
	}
	if !skChargeWorkOps(workOps, length) {
		return false
	}
	if length == 1 {
		alpha := skTrapezoidToAlpha(ur-ul, lr-ll)
		skBlitSingleAlpha(blitter, y, L, alpha, fullAlpha, maskRow, noRealBlitter)
		return true
	}

	var stackAlphas [32]uint8
	var stackTemp [32]uint8
	var alphas, tempAlphas []uint8
	if length <= len(stackAlphas) {
		alphas = stackAlphas[:length]
		tempAlphas = stackTemp[:length]
	} else {
		if cap(blitter.blitAlphas) < length {
			blitter.blitAlphas = make([]uint8, length)
			blitter.blitTempAlphas = make([]uint8, length)
		}
		alphas = blitter.blitAlphas[:length]
		tempAlphas = blitter.blitTempAlphas[:length]
	}
	for i := 0; i < length; i++ {
		alphas[i] = fullAlpha
	}

	uL := skFixedFloorToInt(ul)
	lL := skFixedCeilToInt(ll)
	if uL+2 == lL {
		first := skIntToFixed(uL) + skFixed1 - ul
		second := ll - ul - first
		a1 := fullAlpha - skPartialTriangleToAlpha(first, lDY)
		a2 := skPartialTriangleToAlpha(second, lDY)
		if alphas[0] > a1 {
			alphas[0] -= a1
		} else {
			alphas[0] = 0
		}
		if alphas[1] > a2 {
			alphas[1] -= a2
		} else {
			alphas[1] = 0
		}
	} else if lL > uL && uL-L >= 0 && lL-L <= length {
		skComputeAlphaBelowLine(tempAlphas[uL-L:], ul-skIntToFixed(uL), ll-skIntToFixed(uL), lDY, fullAlpha)
		for i := uL; i < lL; i++ {
			idx := i - L
			if alphas[idx] > tempAlphas[idx] {
				alphas[idx] -= tempAlphas[idx]
			} else {
				alphas[idx] = 0
			}
		}
	}

	uR := skFixedFloorToInt(ur)
	lR := skFixedCeilToInt(lr)
	if uR+2 == lR {
		first := skIntToFixed(uR) + skFixed1 - ur
		second := lr - ur - first
		a1 := skPartialTriangleToAlpha(first, rDY)
		a2 := fullAlpha - skPartialTriangleToAlpha(second, rDY)
		if alphas[length-2] > a1 {
			alphas[length-2] -= a1
		} else {
			alphas[length-2] = 0
		}
		if alphas[length-1] > a2 {
			alphas[length-1] -= a2
		} else {
			alphas[length-1] = 0
		}
	} else if lR > uR && uR-L >= 0 && lR-L <= length {
		skComputeAlphaAboveLine(tempAlphas[uR-L:], ur-skIntToFixed(uR), lr-skIntToFixed(uR), rDY, fullAlpha)
		for i := uR; i < lR; i++ {
			idx := i - L
			if alphas[idx] > tempAlphas[idx] {
				alphas[idx] -= tempAlphas[idx]
			} else {
				alphas[idx] = 0
			}
		}
	}

	if blitter.isUsingMask {
		if maskRow != nil {
			for i := 0; i < length; i++ {
				gx := L + i
				if gx >= 0 && gx < len(maskRow) {
					skSafelyAddAlpha(&maskRow[gx], alphas[i])
				}
			}
		}
		return true
	}
	if fullAlpha == 0xFF && !noRealBlitter {
		blitter.realBlitAntiH(L, y, alphas)
	} else {
		blitter.rleAddSlice(L, y, alphas)
	}
	return true
}

func skBlitTrapezoidRow(blitter *skAAABlitter, y int, ul, ur, ll, lr, lDY, rDY int32, fullAlpha uint8, maskRow []byte, noRealBlitter bool, workOps *int) bool {
	if ul > ur {
		return true
	}
	if ll > lr {
		mid := skApproxIntersection(ul, ll, ur, lr)
		ll = mid
		lr = mid
	}
	if ul == ur && ll == lr {
		return true
	}
	if ul > ll {
		ul, ll = ll, ul
	}
	if ur > lr {
		ur, lr = lr, ur
	}

	joinLeft := skFixedCeilToFixed(ll)
	joinRite := skFixedFloorToFixed(ur)
	if joinLeft <= joinRite {
		if ul < joinLeft {
			length := skFixedCeilToInt(joinLeft - ul)
			if length == 1 {
				alpha := skTrapezoidToAlpha(joinLeft-ul, joinLeft-ll)
				skBlitSingleAlpha(blitter, y, skFixedFloorToInt(ul), alpha, fullAlpha, maskRow, noRealBlitter)
			} else if length == 2 {
				first := joinLeft - skFixed1 - ul
				second := ll - ul - first
				a1 := skPartialTriangleToAlpha(first, lDY)
				a2 := fullAlpha - skPartialTriangleToAlpha(second, lDY)
				skBlitTwoAlphas(blitter, y, skFixedFloorToInt(ul), a1, a2, fullAlpha, maskRow, noRealBlitter)
			} else {
				if !skBlitAAATrapezoidRow(blitter, y, ul, joinLeft, ll, joinLeft, lDY, skMaxS32, fullAlpha, maskRow, noRealBlitter, workOps) {
					return false
				}
			}
		}
		if joinLeft < joinRite {
			if !skBlitFullAlpha(blitter, y, skFixedFloorToInt(joinLeft), skFixedFloorToInt(joinRite-joinLeft), fullAlpha, maskRow, noRealBlitter, workOps) {
				return false
			}
		}
		if lr > joinRite {
			length := skFixedCeilToInt(lr - joinRite)
			if length == 1 {
				alpha := skTrapezoidToAlpha(ur-joinRite, lr-joinRite)
				skBlitSingleAlpha(blitter, y, skFixedFloorToInt(joinRite), alpha, fullAlpha, maskRow, noRealBlitter)
			} else if length == 2 {
				first := joinRite + skFixed1 - ur
				second := lr - ur - first
				a1 := fullAlpha - skPartialTriangleToAlpha(first, rDY)
				a2 := skPartialTriangleToAlpha(second, rDY)
				skBlitTwoAlphas(blitter, y, skFixedFloorToInt(joinRite), a1, a2, fullAlpha, maskRow, noRealBlitter)
			} else {
				if !skBlitAAATrapezoidRow(blitter, y, joinRite, ur, joinRite, lr, skMaxS32, rDY, fullAlpha, maskRow, noRealBlitter, workOps) {
					return false
				}
			}
		}
	} else {
		if !skBlitAAATrapezoidRow(blitter, y, ul, ur, ll, lr, lDY, rDY, fullAlpha, maskRow, noRealBlitter, workOps) {
			return false
		}
	}
	return true
}

func skCompareAnalyticEdges(a, b *skAnalyticEdge) bool {
	if a.fUpperY != b.fUpperY {
		return a.fUpperY < b.fUpperY
	}
	if a.fX != b.fX {
		return a.fX < b.fX
	}
	return a.fDX < b.fDX
}

func skRemoveEdge(edge *skAnalyticEdge) {
	edge.fPrev.fNext = edge.fNext
	edge.fNext.fPrev = edge.fPrev
}

func skInsertEdgeAfter(edge, afterMe *skAnalyticEdge) {
	edge.fPrev = afterMe
	edge.fNext = afterMe.fNext
	afterMe.fNext.fPrev = edge
	afterMe.fNext = edge
}

func skBackwardInsertEdgeByX(edge *skAnalyticEdge, workOps *int) bool {
	x := edge.fX
	prev := edge.fPrev
	for prev.fPrev != nil && prev.fX > x {
		*workOps++
		if *workOps > maxSkiaWalkOps {
			return false
		}
		prev = prev.fPrev
	}
	if prev.fNext != edge {
		skRemoveEdge(edge)
		skInsertEdgeAfter(edge, prev)
	}
	return true
}

func skBackwardInsertStart(prev *skAnalyticEdge, x int32, workOps *int) (*skAnalyticEdge, bool) {
	for prev.fPrev != nil && prev.fX > x {
		*workOps++
		if *workOps > maxSkiaWalkOps {
			return nil, false
		}
		prev = prev.fPrev
	}
	return prev, true
}

func skUpdateNextNextY(y, nextY int32, nextNextY *int32) {
	if y > nextY && y < *nextNextY {
		*nextNextY = y
	}
}

func skCheckIntersection(edge *skAnalyticEdge, nextY int32, nextNextY *int32) {
	if edge.fPrev.fPrev != nil && int64(edge.fPrev.fX)+int64(edge.fPrev.fDX) > int64(edge.fX)+int64(edge.fDX) {
		*nextNextY = nextY + (skFixed1 >> skDefaultAccuracy)
	}
}

func skCheckIntersectionFwd(edge *skAnalyticEdge, nextY int32, nextNextY *int32) {
	if edge.fNext.fNext != nil && int64(edge.fX)+int64(edge.fDX) > int64(edge.fNext.fX)+int64(edge.fNext.fDX) {
		*nextNextY = nextY + (skFixed1 >> skDefaultAccuracy)
	}
}

func skInsertNewEdges(newEdge *skAnalyticEdge, y int32, nextNextY *int32, workOps *int) bool {
	if newEdge.fUpperY > y {
		skUpdateNextNextY(newEdge.fUpperY, y, nextNextY)
		return true
	}
	prev := newEdge.fPrev
	if prev.fX <= newEdge.fX {
		for newEdge.fUpperY <= y {
			*workOps++
			if *workOps > maxSkiaWalkOps {
				return false
			}
			skCheckIntersection(newEdge, y, nextNextY)
			skUpdateNextNextY(newEdge.fLowerY, y, nextNextY)
			newEdge = newEdge.fNext
		}
		skUpdateNextNextY(newEdge.fUpperY, y, nextNextY)
		return true
	}
	start, ok := skBackwardInsertStart(prev, newEdge.fX, workOps)
	if !ok {
		return false
	}
	for {
		*workOps++
		if *workOps > maxSkiaWalkOps {
			return false
		}
		next := newEdge.fNext
		inserted := false
		for {
			if start.fNext == newEdge {
				inserted = true
				break
			}
			after := start.fNext
			if after.fX >= newEdge.fX {
				break
			}
			*workOps++
			if *workOps > maxSkiaWalkOps {
				return false
			}
			start = after
		}
		if !inserted {
			skRemoveEdge(newEdge)
			skInsertEdgeAfter(newEdge, start)
		}
		skCheckIntersection(newEdge, y, nextNextY)
		skCheckIntersectionFwd(newEdge, y, nextNextY)
		skUpdateNextNextY(newEdge.fLowerY, y, nextNextY)
		start = newEdge
		newEdge = next
		if newEdge.fUpperY > y {
			break
		}
	}
	skUpdateNextNextY(newEdge.fUpperY, y, nextNextY)
	return true
}

func skEdgesTooClose(prev, next *skAnalyticEdge, lowerY int32) bool {
	const slack = skFixed1
	return next != nil && prev != nil && next.fUpperY < lowerY &&
		int64(prev.fX)+int64(slack) >= int64(next.fX)-int64(skAbs32(next.fDX))
}

func skPrevRiteTooClose(prevRite int, ul, ll int32) bool {
	return prevRite > skFixedFloorToInt(ul) || prevRite > skFixedFloorToInt(ll)
}

func skAAAWalkEdges(
	prevHead, nextTail *skAnalyticEdge,
	blitter *skAAABlitter,
	startY, stopY int,
	leftClip, rightClip int32,
	isUsingMask, skipIntersect bool,
) error {
	prevHead.fX = leftClip
	prevHead.fUpperX = leftClip
	nextTail.fX = rightClip
	nextTail.fUpperX = rightClip

	y := skIntToFixed(startY)
	if prevHead.fNext.fUpperY > y {
		y = prevHead.fNext.fUpperY
	}
	stopYFixed := skIntToFixed(stopY)
	if y >= stopYFixed {
		return nil
	}

	workOps := 0
	nextNextY := skMaxS32
	{
		edge := prevHead.fNext
		for edge.fUpperY <= y {
			workOps++
			if workOps > maxSkiaWalkOps {
				return ErrSkiaWorkLimit
			}
			next := edge.fNext
			// Advance or remove any edges that end at or before y (can happen if
			// caller passes an outline extending above y=0).
			for edge.fLowerY <= y {
				if edge.fCurveCount < 0 {
					edge.goY(edge.fLowerY)
					edge.keepCubicContinuous()
					if !edge.updateCubic() {
						break
					}
				} else if edge.fCurveCount > 0 {
					edge.goY(edge.fLowerY)
					edge.keepQuadContinuous()
					if !edge.updateQuadratic() {
						break
					}
				} else {
					break
				}
			}
			if edge.fLowerY <= y {
				skRemoveEdge(edge)
			} else {
				edge.goY(y)
				if edge.fPrev != prevHead && edge.fX < edge.fPrev.fX {
					if !skBackwardInsertEdgeByX(edge, &workOps) {
						return ErrSkiaWorkLimit
					}
				}
				skUpdateNextNextY(edge.fLowerY, y, &nextNextY)
			}
			edge = next
		}
		skUpdateNextNextY(edge.fUpperY, y, &nextNextY)
	}

	for {
		workOps++
		if workOps > maxSkiaWalkOps {
			return ErrSkiaWorkLimit
		}
		w := 0
		inInterval := false
		prevX := prevHead.fX
		nextY := skFixedCeilToFixed(y + 1)
		if nextNextY < nextY {
			nextY = nextNextY
		}
		currE := prevHead.fNext
		leftE := prevHead
		left := leftClip
		leftDY := int32(0)
		prevRite := skFixedFloorToInt(leftClip)

		nextNextY = skMaxS32

		yShift := 0
		if (nextY-y)&(skFixed1>>2) != 0 {
			yShift = 2
			nextY = y + (skFixed1 >> 2)
		} else if (nextY-y)&(skFixed1>>1) != 0 {
			yShift = 1
		}

		fullAlpha := skFixedToAlpha(nextY - y)
		var maskRow []byte
		if isUsingMask {
			maskRow = blitter.maskRow(skFixedFloorToInt(y))
		}

		for currE.fUpperY <= y {
			workOps++
			if workOps > maxSkiaWalkOps {
				return ErrSkiaWorkLimit
			}
			w += int(currE.fWinding)
			prevInInterval := inInterval
			inInterval = w != 0

			isLeft := inInterval && !prevInInterval
			isRite := !inInterval && prevInInterval

			if isRite {
				rite := currE.fX
				currE.goYShift(nextY, yShift)
				nextLeft := leftE.fX
				if leftClip > nextLeft {
					nextLeft = leftClip
				}
				if rightClip < rite {
					rite = rightClip
				}
				nextRite := currE.fX
				if rightClip < nextRite {
					nextRite = rightClip
				}
				noReal := fullAlpha == 0xFF &&
					(skPrevRiteTooClose(prevRite, left, leftE.fX) ||
						skEdgesTooClose(currE, currE.fNext, nextY))
				if !skBlitTrapezoidRow(
					blitter,
					skFixedFloorToInt(y),
					left,
					rite,
					nextLeft,
					nextRite,
					leftDY,
					currE.fDY,
					fullAlpha,
					maskRow,
					noReal,
					&workOps,
				) {
					return ErrSkiaWorkLimit
				}
				maxRite := rite
				if nextRite > maxRite {
					maxRite = nextRite
				}
				if maxRite > rightClip {
					maxRite = rightClip
				}
				prevRite = skFixedCeilToInt(maxRite)
			} else {
				if isLeft {
					left = currE.fX
					if leftClip > left {
						left = leftClip
					}
					leftDY = currE.fDY
					leftE = currE
				}
				currE.goYShift(nextY, yShift)
			}

			next := currE.fNext
			for currE.fLowerY <= nextY {
				if currE.fCurveCount < 0 {
					currE.keepCubicContinuous()
					if !currE.updateCubic() {
						break
					}
				} else if currE.fCurveCount > 0 {
					currE.keepQuadContinuous()
					if !currE.updateQuadratic() {
						break
					}
				} else {
					break
				}
			}

			if currE.fLowerY <= nextY {
				skRemoveEdge(currE)
			} else {
				skUpdateNextNextY(currE.fLowerY, nextY, &nextNextY)
				newX := currE.fX
				if newX < prevX {
					if !skBackwardInsertEdgeByX(currE, &workOps) {
						return ErrSkiaWorkLimit
					}
				} else {
					prevX = newX
				}
				if !skipIntersect {
					skCheckIntersection(currE, nextY, &nextNextY)
				}
			}

			currE = next
		}

		if inInterval {
			nextLeft := leftE.fX
			if leftClip > nextLeft {
				nextLeft = leftClip
			}
			noReal := fullAlpha == 0xFF && skEdgesTooClose(leftE.fPrev, leftE, nextY)
			if !skBlitTrapezoidRow(
				blitter,
				skFixedFloorToInt(y),
				left,
				rightClip,
				nextLeft,
				rightClip,
				leftDY,
				0,
				fullAlpha,
				maskRow,
				noReal,
				&workOps,
			) {
				return ErrSkiaWorkLimit
			}
		}

		y = nextY
		if y >= stopYFixed {
			break
		}

		if !skInsertNewEdges(currE, y, &nextNextY, &workOps) {
			return ErrSkiaWorkLimit
		}
	}
	return nil
}

// ============================================================================
// Skia convex path & fat anti-aliased rect fast paths (SkBlitter.cpp + SkScan_AAAPath.cpp)
// ============================================================================

func skScalarToAlpha(a float32) uint8 {
	if a <= 0 {
		return 0
	}
	if a >= 1 {
		return 0xFF
	}
	alpha := uint8(a * 255.0)
	if alpha > 247 {
		return 0xFF
	}
	if alpha < 8 {
		return 0
	}
	return alpha
}

// skBlitFatAntiRect matches SkBlitter::blitFatAntiRect (src/core/SkBlitter.cpp).
func skBlitFatAntiRect(buf []byte, w, h, pitch int, rx0, ry0, rx1, ry1 float32) {
	bLeft := int(math.Floor(float64(rx0)))
	bTop := int(math.Floor(float64(ry0)))
	bRight := int(math.Ceil(float64(rx1)))
	bBottom := int(math.Ceil(float64(ry1)))
	bw := bRight - bLeft
	bh := bBottom - bTop
	if bw < 3 || bh <= 0 {
		return
	}

	partialL := float32(bLeft+1) - rx0
	partialR := rx1 - float32(bRight-1)
	partialT := float32(bTop+1) - ry0
	partialB := ry1 - float32(bBottom-1)
	if bh == 1 {
		partialT = ry1 - ry0
	}

	blitRow := func(y int, aL, aMid, aR uint8) {
		if y < 0 || y >= h {
			return
		}
		row := buf[y*pitch : y*pitch+w]
		if aL != 0 && bLeft >= 0 && bLeft < w {
			row[bLeft] = aL
		}
		if aMid != 0 {
			x0 := bLeft + 1
			x1 := bRight - 1
			if x0 < 0 {
				x0 = 0
			}
			if x1 > w {
				x1 = w
			}
			for x := x0; x < x1; x++ {
				row[x] = aMid
			}
		}
		if aR != 0 && bRight-1 >= 0 && bRight-1 < w {
			row[bRight-1] = aR
		}
	}

	blitRow(bTop, skScalarToAlpha(partialL*partialT), skScalarToAlpha(partialT), skScalarToAlpha(partialR*partialT))

	if bh > 2 {
		aL := skScalarToAlpha(partialL)
		aR := skScalarToAlpha(partialR)
		for y := bTop + 1; y < bBottom-1; y++ {
			blitRow(y, aL, 0xFF, aR)
		}
	}

	if bh > 1 {
		blitRow(bBottom-1, skScalarToAlpha(partialL*partialB), skScalarToAlpha(partialB), skScalarToAlpha(partialR*partialB))
	}
}

// skPathIsAxisAlignedRect detects a single-contour axis-aligned rectangle
// (matching SkPathRaw::isRect used by try_blit_fat_anti_rect).
func skPathIsAxisAlignedRect(pts [][2]float32, tags []byte, contours []int) (x0, y0, x1, y1 float32, ok bool) {
	if len(contours) != 1 {
		return 0, 0, 0, 0, false
	}
	end := contours[0]
	if end < 3 || end >= len(pts) {
		return 0, 0, 0, 0, false
	}
	n := end + 1
	for i := 0; i < n; i++ {
		if i < len(tags) && tags[i]&0x01 == 0 {
			return 0, 0, 0, 0, false
		}
	}

	// Collect non-zero axis-aligned edge directions (1=H, 2=V) merging collinear steps.
	var dirs [8]uint8
	dirCount := 0
	minX, minY := pts[0][0], pts[0][1]
	maxX, maxY := minX, minY
	for i := 0; i < n; i++ {
		p0 := pts[i]
		p1 := pts[(i+1)%n]
		if p0[0] < minX {
			minX = p0[0]
		}
		if p0[0] > maxX {
			maxX = p0[0]
		}
		if p0[1] < minY {
			minY = p0[1]
		}
		if p0[1] > maxY {
			maxY = p0[1]
		}
		dx := p1[0] - p0[0]
		dy := p1[1] - p0[1]
		if dx == 0 && dy == 0 {
			continue
		}
		var d uint8
		if dy == 0 {
			d = 1
		} else if dx == 0 {
			d = 2
		} else {
			return 0, 0, 0, 0, false
		}
		if dirCount > 0 && dirs[dirCount-1] == d {
			continue
		}
		if dirCount >= len(dirs) {
			return 0, 0, 0, 0, false
		}
		dirs[dirCount] = d
		dirCount++
	}
	// Merge wrap-around collinear edge if first and last directions match.
	if dirCount > 1 && dirs[0] == dirs[dirCount-1] {
		dirCount--
	}
	if dirCount != 4 || minX >= maxX || minY >= maxY {
		return 0, 0, 0, 0, false
	}
	// Verify every point lies on the boundary of [minX,maxX] x [minY,maxY].
	for i := 0; i < n; i++ {
		p := pts[i]
		if p[0] != minX && p[0] != maxX && p[1] != minY && p[1] != maxY {
			return 0, 0, 0, 0, false
		}
	}
	return minX, minY, maxX, maxY, true
}

// skPathIsConvex replicates SkPathPriv::ComputeConvexity (src/core/SkPathPriv.cpp)
// on a single-contour glyph path using exact float32 Convexicator +
// IsConcaveBySign over the SkPath verb point stream (including implied TrueType
// on-curve midpoints).
func skPathIsConvex(pts [][2]float32, tags []byte, contours []int) bool {
	if len(contours) != 1 {
		return false
	}
	end := contours[0]
	if end < 2 || end >= len(pts) {
		return false
	}
	n := end + 1

	const (
		tagOnCurve = 0x01
		tagCubic   = 0x02
	)
	isOn := func(idx int) bool {
		if idx >= len(tags) {
			return true
		}
		return tags[idx]&tagOnCurve != 0
	}
	isCubic := func(idx int) bool {
		if idx >= len(tags) {
			return false
		}
		return tags[idx]&tagCubic != 0
	}
	ptAt := func(idx int) skPoint {
		return skPoint{pts[idx][0], pts[idx][1]}
	}

	// Expand contour into the exact SkPath verb point sequence (moveTo + lineTo/quadTo/cubicTo).
	var stackPts [48]skPoint
	pathPts := stackPts[:0]
	var cur skPoint
	var iStart int
	if isOn(0) {
		cur = ptAt(0)
		iStart = 1
	} else if isOn(end) {
		cur = ptAt(end)
		iStart = 0
	} else {
		fp := ptAt(0)
		lp := ptAt(end)
		cur = skPoint{(fp.x + lp.x) * 0.5, (fp.y + lp.y) * 0.5}
		iStart = 0
	}
	pathPts = append(pathPts, cur)

	for k := iStart; k < n; k++ {
		p := ptAt(k)
		if isOn(k) {
			pathPts = append(pathPts, p)
			cur = p
			continue
		}
		if isCubic(k) {
			idx2 := (k + 1) % n
			idx3 := (k + 2) % n
			pathPts = append(pathPts, p, ptAt(idx2), ptAt(idx3))
			cur = ptAt(idx3)
			k += 2
			continue
		}
		nextIdx := (k + 1) % n
		np := ptAt(nextIdx)
		if isOn(nextIdx) {
			pathPts = append(pathPts, p, np)
			cur = np
			k++
		} else {
			mp := skPoint{(p.x + np.x) * 0.5, (p.y + np.y) * 0.5}
			pathPts = append(pathPts, p, mp)
			cur = mp
		}
	}
	_ = cur

	if len(pathPts) < 3 {
		return false
	}

	// Convexicator::IsConcaveBySign (SkPathPriv.cpp lines 464-503).
	if len(pathPts) > 3 {
		currPt := pathPts[0]
		firstPt := currPt
		dxes, dyes := 0, 0
		lastSx, lastSy := 2, 2
		checkPt := func(pt skPoint) bool {
			vx := pt.x - currPt.x
			vy := pt.y - currPt.y
			if vx != 0 || vy != 0 {
				sx := 0
				if vx < 0 {
					sx = 1
				}
				sy := 0
				if vy < 0 {
					sy = 1
				}
				if sx != lastSx {
					dxes++
				}
				if sy != lastSy {
					dyes++
				}
				if dxes > 3 || dyes > 3 {
					return false
				}
				lastSx = sx
				lastSy = sy
			}
			currPt = pt
			return true
		}
		for i := 1; i < len(pathPts); i++ {
			if !checkPt(pathPts[i]) {
				return false
			}
		}
		if !checkPt(firstPt) {
			return false
		}
	}

	// Convexicator (SkPathPriv.cpp lines 438-575) in float32.
	firstPt := pathPts[0]
	lastPt := firstPt
	var firstVec, lastVec skPoint
	expectedDir := 0 // 0=invalid, +1=right, -1=left
	reversals := 0

	addVec := func(curVec skPoint) bool {
		cross := lastVec.x*curVec.y - lastVec.y*curVec.x
		if math.IsNaN(float64(cross)) || math.IsInf(float64(cross), 0) {
			return false
		}
		if cross == 0 {
			dot := lastVec.x*curVec.x + lastVec.y*curVec.y
			if dot < 0 {
				lastVec = curVec
				reversals++
				return reversals < 3
			}
			return true
		}
		dir := 1
		if cross < 0 {
			dir = -1
		}
		if expectedDir == 0 {
			expectedDir = dir
		} else if dir != expectedDir {
			return false
		}
		lastVec = curVec
		return true
	}

	addPt := func(pt skPoint) bool {
		if lastPt == pt {
			return true
		}
		v := skPoint{pt.x - lastPt.x, pt.y - lastPt.y}
		if firstPt == lastPt && expectedDir == 0 && lastVec.x == 0 && lastVec.y == 0 {
			lastVec = v
			firstVec = v
		} else if !addVec(v) {
			return false
		}
		lastPt = pt
		return true
	}

	for i := 1; i < len(pathPts); i++ {
		if !addPt(pathPts[i]) {
			return false
		}
	}
	if !addPt(firstPt) || !addVec(firstVec) {
		return false
	}
	if expectedDir == 0 && reversals >= 3 {
		return false
	}
	return expectedDir != 0
}

func (e *skAnalyticEdge) update(lastY int32) bool {
	if e.fCurveCount < 0 {
		return e.updateCubic()
	}
	if e.fCurveCount > 0 {
		return e.updateQuadratic()
	}
	return false
}

func (b *skAAABlitter) flushIfYChanged(y, nextY int32) {
	if !b.isUsingMask && skFixedFloorToInt(y) != skFixedFloorToInt(nextY) {
		b.flush()
	}
}

func (b *skAAABlitter) convexBlitAntiHSingle(x, y int, alpha uint8) {
	if b.isUsingMask {
		row := b.maskRow(y)
		if row != nil && x >= 0 && x < len(row) {
			skSafelyAddAlpha(&row[x], alpha)
		}
		return
	}
	b.rleAddSingle(x, y, alpha)
}

func (b *skAAABlitter) convexBlitAntiHSpan(x, y, width int, alpha uint8) {
	if width <= 0 {
		return
	}
	if b.isUsingMask {
		row := b.maskRow(y)
		if row != nil {
			x0 := x
			x1 := x + width
			if x0 < 0 {
				x0 = 0
			}
			if x1 > len(row) {
				x1 = len(row)
			}
			for i := x0; i < x1; i++ {
				skSafelyAddAlpha(&row[i], alpha)
			}
		}
		return
	}
	b.rleAddSpan(x, y, width, alpha)
}

func (b *skAAABlitter) realBlitV(x, y, height int, alpha uint8) {
	if alpha == 0 || height <= 0 || x < 0 || x >= b.w {
		return
	}
	for i := 0; i < height; i++ {
		gy := y + i
		if gy >= 0 && gy < b.h {
			b.buf[gy*b.pitch+x] = alpha
		}
	}
}

func (b *skAAABlitter) realBlitRect(x, y, width, height int) {
	if width <= 0 || height <= 0 {
		return
	}
	x0 := x
	x1 := x + width
	if x0 < 0 {
		x0 = 0
	}
	if x1 > b.w {
		x1 = b.w
	}
	if x0 >= x1 {
		return
	}
	for i := 0; i < height; i++ {
		gy := y + i
		if gy >= 0 && gy < b.h {
			row := b.buf[gy*b.pitch : gy*b.pitch+b.w]
			for gx := x0; gx < x1; gx++ {
				row[gx] = 0xFF
			}
		}
	}
}

func (b *skAAABlitter) realBlitAntiRect(x, y, width, height int, leftAlpha, rightAlpha uint8) {
	b.realBlitV(x, y, height, leftAlpha)
	b.realBlitV(x+1+width, y, height, rightAlpha)
	b.realBlitRect(x+1, y, width, height)
}

func skIsSmoothEnoughEdge(thisEdge, nextEdge *skAnalyticEdge) bool {
	if thisEdge.fCurveCount < 0 {
		ddshift := int(thisEdge.fCurveShift)
		return (skAbs32(thisEdge.fCDx)>>1) >= (skAbs32(thisEdge.fCDDx)>>ddshift) &&
			(skAbs32(thisEdge.fCDy)>>1) >= (skAbs32(thisEdge.fCDDy)>>ddshift) &&
			((thisEdge.fCDy-(thisEdge.fCDDy>>ddshift))>>thisEdge.fToFixedShift) >= skFixed1
	}
	if thisEdge.fCurveCount > 0 {
		return (skAbs32(thisEdge.fQDx)>>1) >= skAbs32(thisEdge.fQDDx) &&
			(skAbs32(thisEdge.fQDy)>>1) >= skAbs32(thisEdge.fQDDy) &&
			((thisEdge.fQDy-thisEdge.fQDDy)>>thisEdge.fCurveShift) >= skFixed1
	}
	diff := int64(nextEdge.fDX) - int64(thisEdge.fDX)
	if diff > int64(skMaxS32) {
		diff = int64(skMaxS32)
	} else if diff < int64(skMinS32) {
		diff = int64(skMinS32)
	}
	return skAbs32(int32(diff)) <= skFixed1 &&
		nextEdge.fLowerY-nextEdge.fUpperY >= skFixed1
}

func skIsSmoothEnoughPair(leftE, riteE, currE *skAnalyticEdge, stopY int) bool {
	stopYFixed := skIntToFixed(stopY)
	if currE == nil || currE.fUpperY == skMaxS32 || currE.fUpperY >= stopYFixed {
		return false
	}
	if leftE.fLowerY+skFixed1 < riteE.fLowerY {
		return skIsSmoothEnoughEdge(leftE, currE)
	}
	if leftE.fLowerY > riteE.fLowerY+skFixed1 {
		return skIsSmoothEnoughEdge(riteE, currE)
	}
	nextCurrE := currE.fNext
	if nextCurrE == nil || nextCurrE.fUpperY >= stopYFixed {
		return false
	}
	if nextCurrE.fUpperX < currE.fUpperX {
		currE, nextCurrE = nextCurrE, currE
	}
	return skIsSmoothEnoughEdge(leftE, currE) && skIsSmoothEnoughEdge(riteE, nextCurrE)
}

func skClampFixed(v, lo, hi int32) int32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// skAAAWalkConvexEdges matches SkScan_AAAPath.cpp aaa_walk_convex_edges.
func skAAAWalkConvexEdges(
	prevHead *skAnalyticEdge,
	blitter *skAAABlitter,
	startY, stopY int,
	leftBound, riteBound int32,
	isUsingMask bool,
) error {
	leftE := prevHead.fNext
	if leftE == nil || leftE.fUpperY == skMaxS32 {
		return nil
	}
	riteE := leftE.fNext
	if riteE == nil || riteE.fUpperY == skMaxS32 {
		return nil
	}
	currE := riteE.fNext

	y := leftE.fUpperY
	if riteE.fUpperY > y {
		y = riteE.fUpperY
	}
	stopYFixed := skIntToFixed(stopY)
	workOps := 0

	for {
		workOps++
		if workOps > maxSkiaWalkOps {
			return ErrSkiaWorkLimit
		}
		for leftE.fLowerY <= y || riteE.fLowerY <= y {
			for leftE.fLowerY <= y {
				workOps++
				if workOps > maxSkiaWalkOps {
					return ErrSkiaWorkLimit
				}
				if !leftE.update(y) {
					if currE == nil || currE.fUpperY == skMaxS32 || skFixedFloorToInt(currE.fUpperY) >= stopY {
						return nil
					}
					leftE = currE
					currE = currE.fNext
				}
			}
			for riteE.fLowerY <= y {
				workOps++
				if workOps > maxSkiaWalkOps {
					return ErrSkiaWorkLimit
				}
				if !riteE.update(y) {
					if currE == nil || currE.fUpperY == skMaxS32 || skFixedFloorToInt(currE.fUpperY) >= stopY {
						return nil
					}
					riteE = currE
					currE = currE.fNext
				}
			}
			prevY := y
			if leftE.fUpperY > y {
				y = leftE.fUpperY
			}
			if riteE.fUpperY > y {
				y = riteE.fUpperY
			}
			blitter.flushIfYChanged(prevY, y)
		}

		if skFixedFloorToInt(y) >= stopY {
			break
		}

		leftE.goY(y)
		riteE.goY(y)

		if leftE.fX > riteE.fX || (leftE.fX == riteE.fX && leftE.fDX > riteE.fDX) {
			leftE, riteE = riteE, leftE
		}

		localBotFixed := leftE.fLowerY
		if riteE.fLowerY < localBotFixed {
			localBotFixed = riteE.fLowerY
		}
		if skIsSmoothEnoughPair(leftE, riteE, currE, stopY) {
			localBotFixed = skFixedCeilToFixed(localBotFixed)
		}
		if stopYFixed < localBotFixed {
			localBotFixed = stopYFixed
		}

		left := skClampFixed(leftE.fX, leftBound, riteBound)
		dLeft := leftE.fDX
		rite := skClampFixed(riteE.fX, leftBound, riteBound)
		dRite := riteE.fDX

		if (dLeft | dRite) == 0 {
			fullLeft := skFixedCeilToInt(left)
			fullRite := skFixedFloorToInt(rite)
			partialLeft := skIntToFixed(fullLeft) - left
			partialRite := rite - skIntToFixed(fullRite)
			fullTop := skFixedCeilToInt(y)
			fullBot := skFixedFloorToInt(localBotFixed)
			partialTop := skIntToFixed(fullTop) - y
			partialBot := localBotFixed - skIntToFixed(fullBot)
			if fullTop > fullBot {
				partialTop -= (skFixed1 - partialBot)
				partialBot = 0
			}

			if fullRite >= fullLeft {
				if partialTop > 0 {
					if !skChargeWorkOps(&workOps, fullRite-fullLeft) {
						return ErrSkiaWorkLimit
					}
					if partialLeft > 0 {
						blitter.convexBlitAntiHSingle(fullLeft-1, fullTop-1, skFixedToAlpha(skFixedMul(partialTop, partialLeft)))
					}
					blitter.convexBlitAntiHSpan(fullLeft, fullTop-1, fullRite-fullLeft, skFixedToAlpha(partialTop))
					if partialRite > 0 {
						blitter.convexBlitAntiHSingle(fullRite, fullTop-1, skFixedToAlpha(skFixedMul(partialTop, partialRite)))
					}
					blitter.flushIfYChanged(y, y+partialTop)
				}
				if fullBot > fullTop &&
					(fullRite > fullLeft || skFixedToAlpha(partialLeft) > 0 || skFixedToAlpha(partialRite) > 0) {
					blitter.realBlitAntiRect(fullLeft-1, fullTop, fullRite-fullLeft, fullBot-fullTop,
						skFixedToAlpha(partialLeft), skFixedToAlpha(partialRite))
				}
				if partialBot > 0 {
					if !skChargeWorkOps(&workOps, fullRite-fullLeft) {
						return ErrSkiaWorkLimit
					}
					if partialLeft > 0 {
						blitter.convexBlitAntiHSingle(fullLeft-1, fullBot, skFixedToAlpha(skFixedMul(partialBot, partialLeft)))
					}
					blitter.convexBlitAntiHSpan(fullLeft, fullBot, fullRite-fullLeft, skFixedToAlpha(partialBot))
					if partialRite > 0 {
						blitter.convexBlitAntiHSingle(fullRite, fullBot, skFixedToAlpha(skFixedMul(partialBot, partialRite)))
					}
				}
			} else {
				width := rite - left
				if width > 0 {
					if partialTop > 0 {
						blitter.convexBlitAntiHSpan(fullLeft-1, fullTop-1, 1, skFixedToAlpha(skFixedMul(partialTop, width)))
						blitter.flushIfYChanged(y, y+partialTop)
					}
					if fullBot > fullTop {
						blitter.realBlitV(fullLeft-1, fullTop, fullBot-fullTop, skFixedToAlpha(width))
					}
					if partialBot > 0 {
						blitter.convexBlitAntiHSpan(fullLeft-1, fullBot, 1, skFixedToAlpha(skFixedMul(partialBot, width)))
					}
				}
			}
			y = localBotFixed
		} else {
			const (
				kSnapDigit = skFixed1 >> 4
				kSnapHalf  = kSnapDigit >> 1
				kSnapMask  = ^int32(kSnapDigit - 1)
			)
			left += kSnapHalf
			rite += kSnapHalf
			minX := leftBound + kSnapHalf
			maxX := riteBound + kSnapHalf

			count := skFixedCeilToInt(localBotFixed) - skFixedFloorToInt(y)
			var maskRow []byte
			if isUsingMask {
				maskRow = blitter.maskRow(skFixedFloorToInt(y))
			}

			if count > 1 {
				if (y & 0xFFFF) != 0 {
					count--
					nextY := skFixedCeilToFixed(y + 1)
					dY := nextY - y
					nextLeft := skClampFixed(sk32SatAdd(left, skFixedMul(dLeft, dY)), minX, maxX)
					nextRite := skClampFixed(sk32SatAdd(rite, skFixedMul(dRite, dY)), minX, maxX)
					if !skBlitTrapezoidRow(blitter, skFixedFloorToInt(y),
						left&kSnapMask, rite&kSnapMask, nextLeft&kSnapMask, nextRite&kSnapMask,
						leftE.fDY, riteE.fDY, skGetPartialAlphaFixed(0xFF, dY), maskRow, false, &workOps) {
						return ErrSkiaWorkLimit
					}
					blitter.flushIfYChanged(y, nextY)
					left = nextLeft
					rite = nextRite
					y = nextY
				}
				for count > 1 {
					count--
					if isUsingMask {
						maskRow = blitter.maskRow(skFixedFloorToInt(y))
					}
					nextY := y + skFixed1
					nextLeft := skClampFixed(sk32SatAdd(left, dLeft), minX, maxX)
					nextRite := skClampFixed(sk32SatAdd(rite, dRite), minX, maxX)
					if !skBlitTrapezoidRow(blitter, skFixedFloorToInt(y),
						left&kSnapMask, rite&kSnapMask, nextLeft&kSnapMask, nextRite&kSnapMask,
						leftE.fDY, riteE.fDY, 0xFF, maskRow, false, &workOps) {
						return ErrSkiaWorkLimit
					}
					blitter.flushIfYChanged(y, nextY)
					left = nextLeft
					rite = nextRite
					y = nextY
				}
			}

			if isUsingMask {
				maskRow = blitter.maskRow(skFixedFloorToInt(y))
			}
			dY := localBotFixed - y
			nextLeft := skClampFixed(sk32SatAdd(left, skFixedMul(dLeft, dY)), minX, maxX)
			nextRite := skClampFixed(sk32SatAdd(rite, skFixedMul(dRite, dY)), minX, maxX)
			if !skBlitTrapezoidRow(blitter, skFixedFloorToInt(y),
				left&kSnapMask, rite&kSnapMask, nextLeft&kSnapMask, nextRite&kSnapMask,
				leftE.fDY, riteE.fDY, skGetPartialAlphaFixed(0xFF, dY), maskRow, false, &workOps) {
				return ErrSkiaWorkLimit
			}
			blitter.flushIfYChanged(y, localBotFixed)
			left = nextLeft - kSnapHalf
			rite = nextRite - kSnapHalf
			y = localBotFixed
		}

		leftE.fX = left
		riteE.fX = rite
		leftE.fY = y
		riteE.fY = y
	}
	return nil
}
