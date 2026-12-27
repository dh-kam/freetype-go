package raster

import (
	"errors"
	"math"
	"math/bits"
	"sync"
	"sync/atomic"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

// ErrCellOverflow is returned when a single scanline exceeds the smooth
// rasterizer's maximum cell capacity even after band splitting.
var ErrCellOverflow = errors.New("raster: smooth cell buffer overflow")

// ErrBitmapTooLarge is returned when bitmap dimensions or byte footprint exceed
// safe rasterization limits.
var ErrBitmapTooLarge = errors.New("raster: bitmap dimensions exceed safe limit")

const (
	maxPooledCells           = 65536
	maxPooledYCells          = 8192
	maxPooledRowWidth        = 8192
	smallRowCellLimit        = 32
	initialPooledCells       = 2048
	initialPooledRows        = 256
	maxSmoothCells           = 1 << 20  // 1,048,576 cells (~16 MiB)
	maxCumulativeSmoothCells = 16 << 20 // 16,777,216 cells across band splits
	maxBandIterations        = 4096
	maxRasterBitmapDim       = 32767
	maxRasterBitmapBytes     = 64 << 20 // 64 MiB (allows up to 8192x8192 grayscale)
	maxRasterBitmapPixels    = 64 << 20
)

type validatedBitmap struct {
	width      int
	rows       int
	pitch      int
	lineBytes  int
	pixelMode  uint8
	packedMono bool
	buffer     []byte
}

func bitmapBufferFits(bufLen, rows, pitch, lineBytes int) bool {
	if rows <= 0 || pitch <= 0 || lineBytes <= 0 || pitch < lineBytes {
		return false
	}
	if bufLen < lineBytes {
		return false
	}
	if rows == 1 {
		return true
	}
	return rows-1 <= (bufLen-lineBytes)/pitch
}

func validateRasterBitmap(bitmap api.Bitmap, hasGraySpans bool, maxDim int, errTooLarge error) (validatedBitmap, bool, error) {
	if bitmap == nil {
		return validatedBitmap{}, false, nil
	}
	rows := bitmap.GetRows()
	width := bitmap.GetWidth()
	if rows <= 0 || width <= 0 {
		return validatedBitmap{}, false, nil
	}
	if width > maxDim || rows > maxDim {
		return validatedBitmap{}, false, errTooLarge
	}

	pixelMode := bitmap.GetPixelMode()
	pitch := bitmap.GetPitch()
	buffer := bitmap.GetBuffer()
	packedMono := usePackedMonoBitmap(bitmap, width, pitch)

	lineBytes := width
	if packedMono {
		lineBytes = pitch
	}

	if hasGraySpans {
		estPitch := width
		if pixelMode == api.MODE_MONO {
			estPitch = core.BitmapPitch(width, api.MODE_MONO)
			if estPitch <= 0 {
				return validatedBitmap{}, false, errTooLarge
			}
		}
		if uint64(rows)*uint64(estPitch) > maxRasterBitmapBytes || uint64(width)*uint64(rows) > maxRasterBitmapPixels {
			return validatedBitmap{}, false, errTooLarge
		}
	} else {
		if pitch <= 0 || pitch < lineBytes || lineBytes <= 0 {
			return validatedBitmap{}, false, nil
		}
		if uint64(rows)*uint64(pitch) > maxRasterBitmapBytes || uint64(width)*uint64(rows) > maxRasterBitmapPixels {
			return validatedBitmap{}, false, errTooLarge
		}
		if !bitmapBufferFits(len(buffer), rows, pitch, lineBytes) {
			return validatedBitmap{}, false, nil
		}
	}

	return validatedBitmap{
		width:      width,
		rows:       rows,
		pitch:      pitch,
		lineBytes:  lineBytes,
		pixelMode:  pixelMode,
		packedMono: packedMono,
		buffer:     buffer,
	}, true, nil
}

type cellNode struct {
	X     int32
	Cover int32
	Area  int32
	Next  int32
}

type rowCell struct {
	X     int32
	Cover int32
	Area  int32
}

type workerBuffers struct {
	cells    []cellNode
	ycells   []int32
	rowCover []int32
	rowArea  []int32
	lcdLine  []byte
}

func newWorkerBuffers() *workerBuffers {
	ycells := make([]int32, initialPooledRows)
	for i := range ycells {
		ycells[i] = -1
	}
	return &workerBuffers{
		cells:  make([]cellNode, initialPooledCells),
		ycells: ycells,
	}
}

var workerBufPool = sync.Pool{
	New: func() interface{} {
		return newWorkerBuffers()
	},
}

func acquireWorkerBuffers(rows int) *workerBuffers {
	buf := workerBufPool.Get().(*workerBuffers)
	if len(buf.ycells) < rows {
		oldLen := len(buf.ycells)
		newLen := oldLen * 2
		if newLen < rows {
			newLen = rows
		}
		grown := make([]int32, newLen)
		copy(grown, buf.ycells)
		for i := oldLen; i < newLen; i++ {
			grown[i] = -1
		}
		buf.ycells = grown
	}
	if len(buf.cells) == 0 {
		buf.cells = make([]cellNode, initialPooledCells)
	}
	return buf
}

func releaseWorkerBuffers(buf *workerBuffers, minY, maxY int) {
	if buf == nil {
		return
	}
	if minY <= maxY {
		if minY < 0 {
			minY = 0
		}
		if maxY >= len(buf.ycells) {
			maxY = len(buf.ycells) - 1
		}
		for y := minY; y <= maxY; y++ {
			buf.ycells[y] = -1
		}
	}
	if cap(buf.cells) > maxPooledCells {
		buf.cells = make([]cellNode, initialPooledCells)
	}
	if cap(buf.ycells) > maxPooledYCells {
		ycells := make([]int32, initialPooledRows)
		for i := range ycells {
			ycells[i] = -1
		}
		buf.ycells = ycells
	}
	if cap(buf.rowCover) > maxPooledRowWidth {
		buf.rowCover = nil
		buf.rowArea = nil
	}
	if cap(buf.lcdLine) > maxPooledRowWidth {
		buf.lcdLine = nil
	}
	workerBufPool.Put(buf)
}

const (
	pixelBits    = 8
	onePixel     = 1 << pixelBits
	upscale      = onePixel >> 6
	overlapScale = 4

	maxOutlineCoord int32 = 1 << 24

	curveTagOn    = 1
	curveTagConic = 0
	curveTagCubic = 2
)

// TCell represents a single pixel cell in the smooth rasterizer.
// Based on FreeType's TCell in ftgrays.c.
type TCell struct {
	X, Y  int
	Cover int
	Area  int
}

// TWorker encapsulates the state of the rasterization process.
type TWorker struct {
	NumCells int
	Cells    []TCell

	cellNodes   []cellNode
	ycells      []int32
	rowCover    []int32
	rowArea     []int32
	touchedMinY int
	touchedMaxY int

	X, Y  int // current cell coordinates
	Area  int // current cell area (multiplied by 2)
	Cover int // current cell coverage

	x, y int32 // current point in 26.6 fixed-point

	MinEy, MaxEy       int
	MinEx, MaxEx       int
	totalRows          int
	maxCells           int
	maxCumulativeCells int64
	overflow           bool

	PixelMode uint8
	XScale    int
	YScale    int
	FlipY     bool
	LCDLine   []byte
	LCDFilter int

	FreeTypeFillRule bool
	GraySpans        func(y int, spans []Span)
}

// Span represents a horizontal span of pixels with the same coverage.
// Based on FreeType's FT_Span.
type Span struct {
	X        int16
	Len      uint16
	Coverage uint8
}

type graySpansBox struct {
	fn func(y int, spans []Span)
}

// SmoothRasterizer implements the api.Rasterizer interface.
type SmoothRasterizer struct {
	GraySpans func(y int, spans []Span)

	graySpansAtomic       atomic.Pointer[graySpansBox]
	lcdFilter             atomic.Int32
	freeTypeFillRule      atomic.Bool
	overlapRenderDisabled atomic.Bool
}

// NewSmoothRasterizer creates a new instance of the smooth rasterizer.
func NewSmoothRasterizer() *SmoothRasterizer {
	return &SmoothRasterizer{}
}

// SetGraySpans configures the direct-rendering span callback atomically so it
// can be updated safely across concurrent Render calls.
func (r *SmoothRasterizer) SetGraySpans(fn func(y int, spans []Span)) {
	if r == nil {
		return
	}
	if fn == nil {
		r.graySpansAtomic.Store(nil)
		return
	}
	r.graySpansAtomic.Store(&graySpansBox{fn: fn})
}

func (r *SmoothRasterizer) getGraySpans() func(y int, spans []Span) {
	if r == nil {
		return nil
	}
	if box := r.graySpansAtomic.Load(); box != nil {
		return box.fn
	}
	return r.GraySpans
}

// SetLCDFilter implements the api.Rasterizer interface.
func (r *SmoothRasterizer) SetLCDFilter(filterType int) {
	if r == nil {
		return
	}
	r.lcdFilter.Store(int32(filterType))
}

// SetFreeTypeFillRule enables FreeType's non-zero fill coverage rule.
func (r *SmoothRasterizer) SetFreeTypeFillRule(enabled bool) {
	if r == nil {
		return
	}
	r.freeTypeFillRule.Store(enabled)
}

// SetOverlapRender controls whether outlines flagged with core.OutlineOverlap
// use oversampled overlap rendering. Defaults to true.
func (r *SmoothRasterizer) SetOverlapRender(enabled bool) {
	if r == nil {
		return
	}
	r.overlapRenderDisabled.Store(!enabled)
}

// OverlapRender reports whether oversampled overlap rendering is enabled for
// outlines flagged with core.OutlineOverlap.
func (r *SmoothRasterizer) OverlapRender() bool {
	if r == nil {
		return false
	}
	return !r.overlapRenderDisabled.Load()
}

// Render implements the api.Rasterizer interface.
func (r *SmoothRasterizer) Render(outline api.Outline, bitmap api.Bitmap) error {
	if r == nil || outline == nil || bitmap == nil {
		return nil
	}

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
	pixelMode := vb.pixelMode

	if pixelMode == api.MODE_MONO {
		return r.renderMono(outline, bitmap)
	}

	if pixelMode == api.MODE_GRAY && graySpans == nil &&
		core.OutlineFlags(outline)&core.OutlineOverlap != 0 &&
		width <= 0x7fff/overlapScale &&
		rows <= maxRasterBitmapDim/overlapScale &&
		uint64(width)*uint64(rows) <= maxRasterBitmapPixels/(overlapScale*overlapScale) &&
		!r.overlapRenderDisabled.Load() {
		return r.renderOverlap(outline, bitmap)
	}

	buf := acquireWorkerBuffers(rows)
	worker := TWorker{
		cellNodes:        buf.cells,
		ycells:           buf.ycells,
		rowCover:         buf.rowCover,
		rowArea:          buf.rowArea,
		touchedMinY:      rows,
		touchedMaxY:      -1,
		PixelMode:        pixelMode,
		XScale:           1,
		YScale:           1,
		FreeTypeFillRule: r.freeTypeFillRule.Load(),
		LCDFilter:        int(r.lcdFilter.Load()),
		GraySpans:        graySpans,
		MinEx:            0,
		MinEy:            0,
		MaxEx:            width,
		MaxEy:            rows,
		totalRows:        rows,
		maxCells:         maxSmoothCells,
	}
	defer func() {
		buf.cells = worker.cellNodes
		buf.ycells = worker.ycells
		buf.rowCover = worker.rowCover
		buf.rowArea = worker.rowArea
		buf.lcdLine = worker.LCDLine
		releaseWorkerBuffers(buf, worker.touchedMinY, worker.touchedMaxY)
	}()

	if _, _, ok := api.GetBitmapPlacement(bitmap); ok {
		worker.FlipY = true
	}
	switch pixelMode {
	case api.MODE_LCD:
		worker.XScale = 3
		need := worker.MaxEx + 4
		if cap(buf.lcdLine) < need {
			worker.LCDLine = make([]byte, need)
		} else {
			worker.LCDLine = buf.lcdLine[:need]
		}
	case api.MODE_LCD_V:
		worker.YScale = 3
		if graySpans == nil && !bitmapBufferFits(len(vb.buffer), rows, vb.pitch, width) {
			return nil
		}
		var surface []byte
		anyCells := false
		if err := worker.renderBands(outline, func(w *TWorker) {
			if w.NumCells == 0 {
				return
			}
			if surface == nil {
				surface = make([]byte, width*rows)
			}
			anyCells = true
			w.renderGraySurfaceInto(surface, width, rows)
		}); err != nil {
			return err
		}
		if anyCells {
			worker.finishSweepLCDV(bitmap, surface)
		}
		return nil
	}

	// Decompose and sweep in horizontal bands (splitting only on cell overflow).
	if err := worker.renderBands(outline, func(w *TWorker) {
		w.sweep(bitmap)
	}); err != nil {
		return err
	}

	return nil
}

type yBand struct {
	min int
	max int
}

func (w *TWorker) cellLimit() int {
	if w.maxCells > 0 {
		return w.maxCells
	}
	return maxSmoothCells
}

func (w *TWorker) cumulativeCellLimit() int64 {
	if w.maxCumulativeCells > 0 {
		return w.maxCumulativeCells
	}
	return maxCumulativeSmoothCells
}

func (w *TWorker) resetCells() {
	if w.touchedMinY <= w.touchedMaxY {
		lo := w.touchedMinY
		hi := w.touchedMaxY
		if lo < 0 {
			lo = 0
		}
		if hi >= len(w.ycells) {
			hi = len(w.ycells) - 1
		}
		for y := lo; y <= hi; y++ {
			w.ycells[y] = -1
		}
	}
	w.NumCells = 0
	if w.totalRows > 0 {
		w.touchedMinY = w.totalRows
	} else {
		w.touchedMinY = len(w.ycells)
	}
	w.touchedMaxY = -1
	w.overflow = false
	w.Area = 0
	w.Cover = 0
}

func (w *TWorker) renderBands(outline api.Outline, sweepBand func(*TWorker)) error {
	rows := w.totalRows
	if rows <= 0 {
		rows = w.MaxEy
		w.totalRows = rows
	}
	if rows <= 0 {
		return nil
	}

	var bands [64]yBand
	top := 0
	bands[0] = yBand{min: 0, max: rows}
	splitOccurred := false
	iterations := 0
	var totalCells int64
	cumulativeLimit := w.cumulativeCellLimit()

	for top >= 0 {
		iterations++
		if iterations > maxBandIterations {
			return ErrCellOverflow
		}
		band := bands[top]
		top--

		w.MinEy = band.min
		w.MaxEy = band.max
		w.resetCells()

		if err := decomposeOutline(w, outline); err != nil {
			return err
		}
		totalCells += int64(w.NumCells)
		if totalCells > cumulativeLimit {
			return ErrCellOverflow
		}
		if !w.overflow {
			if w.NumCells > 0 || (w.PixelMode == api.MODE_LCD && splitOccurred) {
				sweepBand(w)
			}
			continue
		}

		if band.max-band.min <= 1 || top+2 >= len(bands) {
			return ErrCellOverflow
		}
		splitOccurred = true
		mid := band.min + (band.max-band.min)/2
		// Push upper half first so lower half [band.min, mid) is processed first.
		top++
		bands[top] = yBand{min: mid, max: band.max}
		top++
		bands[top] = yBand{min: band.min, max: mid}
	}
	return nil
}

type spanOnlyBitmap struct {
	width int
	rows  int
	mode  uint8
}

func (b spanOnlyBitmap) GetRows() int         { return b.rows }
func (b spanOnlyBitmap) GetWidth() int        { return b.width }
func (b spanOnlyBitmap) GetPitch() int        { return b.width }
func (b spanOnlyBitmap) GetBuffer() []byte    { return nil }
func (b spanOnlyBitmap) GetPixelMode() uint8  { return b.mode }
func (b spanOnlyBitmap) SetPixelMode(m uint8) {}

func (r *SmoothRasterizer) renderOverlap(outline api.Outline, bitmap api.Bitmap) error {
	vb, ok, err := validateRasterBitmap(bitmap, false, maxRasterBitmapDim, ErrBitmapTooLarge)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	rows := vb.rows
	width := vb.width
	buffer := vb.buffer
	pitch := vb.pitch
	if width > 0x7fff/overlapScale || rows > maxRasterBitmapDim/overlapScale {
		return ErrBitmapTooLarge
	}

	highWidth := width * overlapScale
	highRows := rows * overlapScale
	buf := acquireWorkerBuffers(highRows)
	worker := TWorker{
		cellNodes:        buf.cells,
		ycells:           buf.ycells,
		rowCover:         buf.rowCover,
		rowArea:          buf.rowArea,
		touchedMinY:      highRows,
		touchedMaxY:      -1,
		PixelMode:        api.MODE_GRAY,
		XScale:           overlapScale,
		YScale:           overlapScale,
		FreeTypeFillRule: r.freeTypeFillRule.Load(),
		LCDFilter:        int(r.lcdFilter.Load()),
		MinEx:            0,
		MinEy:            0,
		MaxEx:            highWidth,
		MaxEy:            highRows,
		totalRows:        highRows,
		maxCells:         maxSmoothCells,
	}
	defer func() {
		buf.cells = worker.cellNodes
		buf.ycells = worker.ycells
		buf.rowCover = worker.rowCover
		buf.rowArea = worker.rowArea
		releaseWorkerBuffers(buf, worker.touchedMinY, worker.touchedMaxY)
	}()

	if _, _, ok := api.GetBitmapPlacement(bitmap); ok {
		worker.FlipY = true
	}
	worker.GraySpans = func(y int, spans []Span) {
		dstY := y / overlapScale
		if dstY < 0 || dstY >= rows {
			return
		}
		line := buffer[dstY*pitch : dstY*pitch+width]
		for _, span := range spans {
			cover := int(span.Coverage) + overlapScale*overlapScale/2
			cover /= overlapScale * overlapScale
			if cover == 0 {
				continue
			}
			for i := 0; i < int(span.Len); i++ {
				dstX := (int(span.X) + i) / overlapScale
				if dstX < 0 || dstX >= width {
					continue
				}
				sum := int(line[dstX]) + cover
				line[dstX] = byte(sum - (sum >> 8))
			}
		}
	}

	return worker.renderBands(outline, func(w *TWorker) {
		w.sweep(spanOnlyBitmap{width: highWidth, rows: highRows, mode: api.MODE_GRAY})
	})
}

func decomposeOutline(w *TWorker, outline api.Outline) error {
	points := outline.GetPoints()
	tags := outline.GetTags()
	contours := outline.GetContours()
	xScale := int32(w.XScale)
	yScale := int32(w.YScale)

	first := 0
	for _, last := range contours {
		if last < first || last >= len(points) || last >= len(tags) {
			continue
		}

		vStart := w.outlinePoint26Dot6(points[first], xScale, yScale)
		vLast := w.outlinePoint26Dot6(points[last], xScale, yScale)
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
				vStart = midpoint(vStart, vLast)
				vLast = vStart
			}
			point--
		}

		start := upscalePoint(vStart)
		w.x = start.X
		w.y = start.Y
		w.X = int(w.x >> pixelBits)
		w.Y = int(w.y >> pixelBits)
		w.Area = 0
		w.Cover = 0

		for point < limit {
			if w.overflow {
				return nil
			}
			point++
			tag = curveTag(tags[point])
			switch tag {
			case curveTagOn:
				vec := w.outlinePoint26Dot6(points[point], xScale, yScale)
				w.renderLinePoint(vec)
			case curveTagConic:
				control := w.outlinePoint26Dot6(points[point], xScale, yScale)
				for {
					if point >= limit {
						w.renderQuadraticPoint(control, vStart)
						goto closeContour
					}
					point++
					vec := w.outlinePoint26Dot6(points[point], xScale, yScale)
					tag = curveTag(tags[point])
					if tag == curveTagOn {
						w.renderQuadraticPoint(control, vec)
						break
					}
					if tag != curveTagConic {
						goto closeContour
					}
					mid := midpoint(control, vec)
					w.renderQuadraticPoint(control, mid)
					control = vec
				}
			case curveTagCubic:
				if point+1 > limit || curveTag(tags[point+1]) != curveTagCubic {
					goto closeContour
				}
				control1 := w.outlinePoint26Dot6(points[point], xScale, yScale)
				point++
				control2 := w.outlinePoint26Dot6(points[point], xScale, yScale)
				point++
				if point <= limit {
					vec := w.outlinePoint26Dot6(points[point], xScale, yScale)
					w.renderCubicPoint(control1, control2, vec)
				} else {
					w.renderCubicPoint(control1, control2, vStart)
					goto closeContour
				}
			}
		}

		w.renderLinePoint(vStart)

	closeContour:
		if w.Area != 0 || w.Cover != 0 {
			w.recordCell()
		}

		first = last + 1
		if w.overflow {
			return nil
		}
	}
	return nil
}

func clampOutlineCoord(v int32) int32 {
	if v < -maxOutlineCoord {
		return -maxOutlineCoord
	}
	if v > maxOutlineCoord {
		return maxOutlineCoord
	}
	return v
}

func (w *TWorker) outlinePoint26Dot6(point api.Vector, xScale, yScale int32) api.Vector {
	x := clampOutlineCoord(point.X)
	y := clampOutlineCoord(point.Y)
	if w.FlipY {
		rows := w.totalRows
		if rows <= 0 {
			rows = w.MaxEy
		}
		y = clampOutlineCoord(int32((rows/w.YScale)<<6) - y)
	}
	return api.Vector{
		X: x * xScale,
		Y: y * yScale,
	}
}

func upscalePoint(point api.Vector) api.Vector {
	return api.Vector{
		X: point.X * upscale,
		Y: point.Y * upscale,
	}
}

func (w *TWorker) renderLinePoint(to api.Vector) {
	vec := upscalePoint(to)
	w.renderLine(vec.X, vec.Y)
}

func (w *TWorker) renderQuadraticPoint(control, to api.Vector) {
	ctrl := upscalePoint(control)
	vec := upscalePoint(to)
	w.renderQuadratic(ctrl.X, ctrl.Y, vec.X, vec.Y)
}

func (w *TWorker) renderCubicPoint(control1, control2, to api.Vector) {
	ctrl1 := upscalePoint(control1)
	ctrl2 := upscalePoint(control2)
	vec := upscalePoint(to)
	w.renderCubic(ctrl1.X, ctrl1.Y, ctrl2.X, ctrl2.Y, vec.X, vec.Y)
}

func curveTag(tag byte) byte {
	return tag & 3
}

func midpoint(a, b api.Vector) api.Vector {
	return api.Vector{
		X: int32((int64(a.X) + int64(b.X)) / 2),
		Y: int32((int64(a.Y) + int64(b.Y)) / 2),
	}
}

func (w *TWorker) renderQuadratic(ctrlX, ctrlY, toX, toY int32) {
	// Match ftgrays' adaptive conic subdivision: each bisection reduces the
	// control-point deviation by 4, then forward-difference the segments.
	p0x, p0y := int64(w.x), int64(w.y)
	p1x, p1y := int64(ctrlX), int64(ctrlY)
	p2x, p2y := int64(toX), int64(toY)

	if (int(p0y>>pixelBits) >= w.MaxEy && int(p1y>>pixelBits) >= w.MaxEy && int(p2y>>pixelBits) >= w.MaxEy) ||
		(int(p0y>>pixelBits) < w.MinEy && int(p1y>>pixelBits) < w.MinEy && int(p2y>>pixelBits) < w.MinEy) {
		w.x = toX
		w.y = toY
		return
	}
	if int(p0x>>pixelBits) >= w.MaxEx && int(p1x>>pixelBits) >= w.MaxEx && int(p2x>>pixelBits) >= w.MaxEx {
		w.setCell(int(toX>>pixelBits), int(toY>>pixelBits))
		w.x = toX
		w.y = toY
		return
	}
	if int(p0x>>pixelBits) < w.MinEx && int(p1x>>pixelBits) < w.MinEx && int(p2x>>pixelBits) < w.MinEx {
		w.renderLeftClippedVertical(w.y, toY)
		w.setCell(int(toX>>pixelBits), int(toY>>pixelBits))
		w.x = toX
		w.y = toY
		return
	}

	bx := p1x - p0x
	by := p1y - p0y
	ax := p2x - p1x - bx
	ay := p2y - p1y - by

	dx := absInt64(ax)
	if dy := absInt64(ay); dx < dy {
		dx = dy
	}

	if dx <= onePixel/4 {
		w.renderLine(toX, toY)
		return
	}

	shift := 16
	for shift > 0 {
		dx >>= 2
		shift--
		if dx <= onePixel/4 {
			break
		}
	}
	count := 0x10000 >> shift

	rx := leftShiftInt64(ax, shift+shift)
	ry := leftShiftInt64(ay, shift+shift)
	qx := leftShiftInt64(bx, shift+17) + rx
	qy := leftShiftInt64(by, shift+17) + ry
	rx *= 2
	ry *= 2

	px := leftShiftInt64(p0x, 32)
	py := leftShiftInt64(p0y, 32)
	for ; count > 0; count-- {
		if w.overflow {
			return
		}
		px += qx
		py += qy
		qx += rx
		qy += ry
		w.renderLine(int32(px>>32), int32(py>>32))
	}
}

func leftShiftInt64(v int64, shift int) int64 {
	return int64(uint64(v) << uint(shift))
}

func absInt64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

type cubicPoint struct {
	X int64
	Y int64
}

func (w *TWorker) renderCubic(control1X, control1Y, control2X, control2Y, toX, toY int32) {
	var stack [16*3 + 7]cubicPoint
	arc := 0
	stack[0] = cubicPoint{X: int64(toX), Y: int64(toY)}
	stack[1] = cubicPoint{X: int64(control2X), Y: int64(control2Y)}
	stack[2] = cubicPoint{X: int64(control1X), Y: int64(control1Y)}
	stack[3] = cubicPoint{X: int64(w.x), Y: int64(w.y)}

	if (int(stack[0].Y>>pixelBits) >= w.MaxEy &&
		int(stack[1].Y>>pixelBits) >= w.MaxEy &&
		int(stack[2].Y>>pixelBits) >= w.MaxEy &&
		int(stack[3].Y>>pixelBits) >= w.MaxEy) ||
		(int(stack[0].Y>>pixelBits) < w.MinEy &&
			int(stack[1].Y>>pixelBits) < w.MinEy &&
			int(stack[2].Y>>pixelBits) < w.MinEy &&
			int(stack[3].Y>>pixelBits) < w.MinEy) {
		w.x = toX
		w.y = toY
		return
	}

	for {
		if w.overflow {
			return
		}
		if (int(stack[arc].Y>>pixelBits) >= w.MaxEy &&
			int(stack[arc+1].Y>>pixelBits) >= w.MaxEy &&
			int(stack[arc+2].Y>>pixelBits) >= w.MaxEy &&
			int(stack[arc+3].Y>>pixelBits) >= w.MaxEy) ||
			(int(stack[arc].Y>>pixelBits) < w.MinEy &&
				int(stack[arc+1].Y>>pixelBits) < w.MinEy &&
				int(stack[arc+2].Y>>pixelBits) < w.MinEy &&
				int(stack[arc+3].Y>>pixelBits) < w.MinEy) {
			w.x = int32(stack[arc].X)
			w.y = int32(stack[arc].Y)
			if arc == 0 {
				return
			}
			arc -= 3
			continue
		}
		if int(stack[arc].X>>pixelBits) >= w.MaxEx &&
			int(stack[arc+1].X>>pixelBits) >= w.MaxEx &&
			int(stack[arc+2].X>>pixelBits) >= w.MaxEx &&
			int(stack[arc+3].X>>pixelBits) >= w.MaxEx {
			tx := int32(stack[arc].X)
			ty := int32(stack[arc].Y)
			w.setCell(int(tx>>pixelBits), int(ty>>pixelBits))
			w.x = tx
			w.y = ty
			if arc == 0 {
				return
			}
			arc -= 3
			continue
		}
		if int(stack[arc].X>>pixelBits) < w.MinEx &&
			int(stack[arc+1].X>>pixelBits) < w.MinEx &&
			int(stack[arc+2].X>>pixelBits) < w.MinEx &&
			int(stack[arc+3].X>>pixelBits) < w.MinEx {
			tx := int32(stack[arc].X)
			ty := int32(stack[arc].Y)
			w.renderLeftClippedVertical(w.y, ty)
			w.setCell(int(tx>>pixelBits), int(ty>>pixelBits))
			w.x = tx
			w.y = ty
			if arc == 0 {
				return
			}
			arc -= 3
			continue
		}
		if absInt64(2*stack[arc].X-3*stack[arc+1].X+stack[arc+3].X) > onePixel/2 ||
			absInt64(2*stack[arc].Y-3*stack[arc+1].Y+stack[arc+3].Y) > onePixel/2 ||
			absInt64(stack[arc].X-3*stack[arc+2].X+2*stack[arc+3].X) > onePixel/2 ||
			absInt64(stack[arc].Y-3*stack[arc+2].Y+2*stack[arc+3].Y) > onePixel/2 {
			if arc+6 >= len(stack) {
				w.renderLine(int32(stack[arc].X), int32(stack[arc].Y))
				if arc == 0 {
					return
				}
				arc -= 3
				continue
			}
			splitCubic(stack[arc:])
			arc += 3
			continue
		}

		w.renderLine(int32(stack[arc].X), int32(stack[arc].Y))
		if arc == 0 {
			return
		}
		arc -= 3
	}
}

func splitCubic(base []cubicPoint) {
	base[6].X = base[3].X
	a := base[0].X + base[1].X
	b := base[1].X + base[2].X
	c := base[2].X + base[3].X
	base[5].X = c >> 1
	c += b
	base[4].X = c >> 2
	base[1].X = a >> 1
	a += b
	base[2].X = a >> 2
	base[3].X = (a + c) >> 3

	base[6].Y = base[3].Y
	a = base[0].Y + base[1].Y
	b = base[1].Y + base[2].Y
	c = base[2].Y + base[3].Y
	base[5].Y = c >> 1
	c += b
	base[4].Y = c >> 2
	base[1].Y = a >> 1
	a += b
	base[2].Y = a >> 2
	base[3].Y = (a + c) >> 3
}

func (w *TWorker) setCell(ex, ey int) {
	if ex != w.X || ey != w.Y {
		if w.Area != 0 || w.Cover != 0 {
			w.recordCell()
		}
		w.X = ex
		w.Y = ey
		w.Area = 0
		w.Cover = 0
	}
}

func (w *TWorker) recordCell() {
	if w.overflow {
		return
	}
	y := w.Y
	if y < w.MinEy || y >= w.MaxEy {
		return
	}

	x := w.X
	// Clamp X for coverage calculation outside the viewport
	if x < w.MinEx {
		x = w.MinEx - 1
	} else if x >= w.MaxEx {
		return
	}

	head := w.ycells[y]
	if head >= 0 && w.cellNodes[head].X == int32(x) {
		w.cellNodes[head].Cover += int32(w.Cover)
		w.cellNodes[head].Area += int32(w.Area)
		return
	}

	limit := w.cellLimit()
	if w.NumCells >= limit {
		w.overflow = true
		return
	}
	if w.NumCells >= len(w.cellNodes) {
		newLen := len(w.cellNodes) * 2
		if newLen < initialPooledCells {
			newLen = initialPooledCells
		}
		if newLen > limit {
			newLen = limit
		}
		newCells := make([]cellNode, newLen)
		copy(newCells, w.cellNodes)
		w.cellNodes = newCells
	}

	idx := int32(w.NumCells)
	w.cellNodes[idx] = cellNode{
		X:     int32(x),
		Cover: int32(w.Cover),
		Area:  int32(w.Area),
		Next:  head,
	}
	w.ycells[y] = idx
	w.NumCells++
	if head < 0 {
		if y < w.touchedMinY {
			w.touchedMinY = y
		}
		if y > w.touchedMaxY {
			w.touchedMaxY = y
		}
	}
}

func (w *TWorker) renderScanline(ey int, x1, y1, x2, y2 int32) {
	if w.overflow || ey < w.MinEy || ey >= w.MaxEy {
		return
	}
	ex1 := int(x1 >> pixelBits)
	ex2 := int(x2 >> pixelBits)

	if y1 == y2 {
		w.setCell(ex2, ey)
		return
	}
	if ex1 >= w.MaxEx && ex2 >= w.MaxEx {
		w.setCell(ex2, ey)
		return
	}
	if ex1 < w.MinEx && ex2 < w.MinEx {
		w.setCell(w.MinEx-1, ey)
		w.integrate(y2-y1, 0)
		w.setCell(ex2, ey)
		return
	}
	if ex1 < w.MinEx-1 || ex1 > w.MaxEx || ex2 < w.MinEx-1 || ex2 > w.MaxEx {
		xLo := int64(w.MinEx) << pixelBits
		xHi := int64(w.MaxEx) << pixelBits
		sx1, sy1 := int64(x1), int64(y1)
		sx2, sy2 := int64(x2), int64(y2)
		dx := sx2 - sx1
		dy := sy2 - sy1
		if sx1 < sx2 {
			if sx1 < xLo {
				yMid := sy1 + mulDivInt64(xLo-sx1, dy, dx)
				yMid = clampInt64Range(yMid, sy1, sy2)
				w.setCell(w.MinEx-1, ey)
				w.integrate(int32(yMid-sy1), 0)
				sx1, sy1 = xLo, yMid
			}
			if sx2 > xHi {
				yMid := sy1 + mulDivInt64(xHi-sx1, sy2-sy1, sx2-sx1)
				yMid = clampInt64Range(yMid, sy1, sy2)
				sx2, sy2 = xHi, yMid
			}
			w.renderScanline(ey, int32(sx1), int32(sy1), int32(sx2), int32(sy2))
		} else {
			if sx1 > xHi {
				yMid := sy1 + mulDivInt64(xHi-sx1, dy, dx)
				yMid = clampInt64Range(yMid, sy1, sy2)
				sx1, sy1 = xHi, yMid
			}
			if sx2 < xLo {
				yMid := sy1 + mulDivInt64(xLo-sx1, sy2-sy1, sx2-sx1)
				yMid = clampInt64Range(yMid, sy1, sy2)
				w.renderScanline(ey, int32(sx1), int32(sy1), int32(xLo), int32(yMid))
				w.setCell(w.MinEx-1, ey)
				w.integrate(int32(sy2-yMid), 0)
			} else {
				w.renderScanline(ey, int32(sx1), int32(sy1), int32(sx2), int32(sy2))
			}
		}
		w.setCell(ex2, ey)
		return
	}

	w.setCell(ex1, ey)
	fx1 := int32(int(x1) & (onePixel - 1))
	fx2 := int32(int(x2) & (onePixel - 1))

	if ex1 != ex2 {
		dx := int64(x2) - int64(x1)
		dy := int64(y2) - int64(y1)

		var p int64
		var first int32
		incr := 1
		if dx > 0 {
			p = int64(onePixel-fx1) * dy
			first = onePixel
		} else {
			p = int64(fx1) * dy
			first = 0
			incr = -1
			dx = -dx
		}

		delta, mod := divModFloor(p, dx)
		w.integrate(delta, fx1+first)
		y1 += delta
		ex1 += incr
		w.setCell(ex1, ey)

		if ex1 != ex2 {
			lift, rem := divModFloor(int64(onePixel)*dy, dx)
			for steps := absRasterInt(ex2 - ex1); ex1 != ex2 && steps > 0; steps-- {
				delta = lift
				mod += rem
				if mod >= dx {
					mod -= dx
					delta++
				}

				w.integrate(delta, onePixel)
				y1 += delta
				ex1 += incr
				w.setCell(ex1, ey)
			}
		}

		fx1 = onePixel - first
	}

	w.integrate(y2-y1, fx1+fx2)
}

func (w *TWorker) renderLeftClippedVertical(fromY, toY int32) {
	if w.overflow || fromY == toY {
		return
	}
	yLo := int64(w.MinEy) << pixelBits
	yHi := int64(w.MaxEy) << pixelBits
	y1 := int64(fromY)
	y2 := int64(toY)
	leftX := w.MinEx - 1

	if y2 > y1 {
		if y2 <= yLo || y1 >= yHi {
			return
		}
		if y1 < yLo {
			y1 = yLo
		}
		if y2 > yHi {
			y2 = yHi
		}
		ey := int(y1 >> pixelBits)
		fy1 := int32(y1 & (onePixel - 1))
		ey2 := int(y2 >> pixelBits)
		fy2 := int32(y2 & (onePixel - 1))
		w.setCell(leftX, ey)
		for ey < ey2 {
			w.integrate(onePixel-fy1, 0)
			fy1 = 0
			ey++
			w.setCell(leftX, ey)
			if w.overflow {
				return
			}
		}
		if fy2 > fy1 {
			w.integrate(fy2-fy1, 0)
		}
	} else {
		if y1 <= yLo || y2 >= yHi {
			return
		}
		if y1 > yHi {
			y1 = yHi
		}
		if y2 < yLo {
			y2 = yLo
		}
		ey := int(y1 >> pixelBits)
		fy1 := int32(y1 & (onePixel - 1))
		ey2 := int(y2 >> pixelBits)
		fy2 := int32(y2 & (onePixel - 1))
		if fy1 == 0 {
			ey--
			fy1 = onePixel
		}
		w.setCell(leftX, ey)
		for ey > ey2 {
			w.integrate(-fy1, 0)
			fy1 = onePixel
			ey--
			w.setCell(leftX, ey)
			if w.overflow {
				return
			}
		}
		if ey == ey2 && fy2 < fy1 {
			w.integrate(fy2-fy1, 0)
		}
	}
}

func (w *TWorker) renderLine(toX, toY int32) {
	if w.overflow {
		w.x = toX
		w.y = toY
		return
	}
	ey1 := int(w.y >> pixelBits)
	ey2 := int(toY >> pixelBits)

	if (ey1 >= w.MaxEy && ey2 >= w.MaxEy) || (ey1 < w.MinEy && ey2 < w.MinEy) {
		w.x = toX
		w.y = toY
		return
	}

	ex1 := int(w.x >> pixelBits)
	ex2 := int(toX >> pixelBits)

	if ex1 >= w.MaxEx && ex2 >= w.MaxEx {
		w.setCell(ex2, ey2)
		w.x = toX
		w.y = toY
		return
	}
	if ex1 < w.MinEx && ex2 < w.MinEx {
		w.renderLeftClippedVertical(w.y, toY)
		w.setCell(ex2, ey2)
		w.x = toX
		w.y = toY
		return
	}

	dx := int64(toX) - int64(w.x)
	dy := int64(toY) - int64(w.y)

	if ex1 == ex2 && ey1 == ey2 {
		// The final integration below handles a segment that stays in one cell.
	} else if dy == 0 {
		w.setCell(ex2, ey2)
		w.x = toX
		w.y = toY
		return
	} else if dx == 0 {
		// Clip vertical segments to [MinEy, MaxEy) so tall off-screen edges are O(height).
		yLo := int64(w.MinEy) << pixelBits
		yHi := int64(w.MaxEy) << pixelBits
		fx1 := int32(int(w.x) & (onePixel - 1))
		if dy > 0 {
			y1 := int64(w.y)
			y2 := int64(toY)
			if y1 < yLo {
				y1 = yLo
			}
			if y2 > yHi {
				y2 = yHi
			}
			ey := int(y1 >> pixelBits)
			fy1 := int32(y1 & (onePixel - 1))
			cy2 := int(y2 >> pixelBits)
			fy2 := int32(y2 & (onePixel - 1))
			w.setCell(ex1, ey)
			for ey < cy2 {
				w.integrate(onePixel-fy1, fx1*2)
				fy1 = 0
				ey++
				w.setCell(ex1, ey)
				if w.overflow {
					w.x = toX
					w.y = toY
					return
				}
			}
			if fy2 > fy1 {
				w.integrate(fy2-fy1, fx1*2)
			}
			if ey != ey2 {
				w.setCell(ex2, ey2)
			}
		} else {
			y1 := int64(w.y)
			y2 := int64(toY)
			if y1 > yHi {
				y1 = yHi
			}
			if y2 < yLo {
				y2 = yLo
			}
			ey := int(y1 >> pixelBits)
			fy1 := int32(y1 & (onePixel - 1))
			cy2 := int(y2 >> pixelBits)
			fy2 := int32(y2 & (onePixel - 1))
			if fy1 == 0 {
				ey--
				fy1 = onePixel
			}
			w.setCell(ex1, ey)
			for ey > cy2 {
				w.integrate(-fy1, fx1*2)
				fy1 = onePixel
				ey--
				w.setCell(ex1, ey)
				if w.overflow {
					w.x = toX
					w.y = toY
					return
				}
			}
			if ey == cy2 && fy2 < fy1 {
				w.integrate(fy2-fy1, fx1*2)
			}
			if ey != ey2 {
				w.setCell(ex2, ey2)
			}
		}
		w.x = toX
		w.y = toY
		return
	} else {
		fullMaxEy := w.totalRows
		if fullMaxEy <= 0 {
			fullMaxEy = w.MaxEy
		}
		if ex1 < w.MinEx-1 || ex1 > w.MaxEx || ex2 < w.MinEx-1 || ex2 > w.MaxEx ||
			ey1 < -1 || ey1 > fullMaxEy || ey2 < -1 || ey2 > fullMaxEy {
			w.renderLineClipped(w.x, w.y, toX, toY)
			return
		}
	}

	fy1 := int32(int(w.y) & (onePixel - 1))
	fx1 := int32(int(w.x) & (onePixel - 1))
	if !(ex1 == ex2 && ey1 == ey2) {
		dxPixel := dx * onePixel
		dyPixel := dy * onePixel
		dxReciprocal := int64(0)
		if dx != 0 {
			dxReciprocal = 0xFFFFFFFF / dx
		}
		dyReciprocal := int64(0)
		if dy != 0 {
			dyReciprocal = 0xFFFFFFFF / dy
		}

		var prod int64
		if dy > 0 && ey1 < w.MinEy {
			// Fast-forward ascending DDA directly to the active band's lower boundary yLo
			// using exact invariant prod(ex, ey) = dx*(y0 - 256*ey) - dy*(x0 - 256*ex).
			yLo := int64(w.MinEy) << pixelBits
			x0, y0 := int64(w.x), int64(w.y)
			xAtLo := x0 + mulDivFloorInt64(yLo-y0, dx, dy)
			ex1 = int(xAtLo >> pixelBits)
			ey1 = w.MinEy
			prod = dx*(y0-yLo) - dy*(x0-(int64(ex1)<<pixelBits))
			fx1 = udiv(-prod, dyReciprocal)
			fy1 = 0
			w.setCell(ex1, ey1)
		} else if dy < 0 && int64(w.y) > int64(w.MaxEy)<<pixelBits {
			// Fast-forward descending DDA directly to the active band's upper boundary yHi.
			yHi := int64(w.MaxEy) << pixelBits
			x0, y0 := int64(w.x), int64(w.y)
			xAtHi := x0 + mulDivFloorInt64(yHi-y0, dx, dy)
			ex1 = int(xAtHi >> pixelBits)
			prod = dx*(y0-yHi) - dy*(x0-(int64(ex1)<<pixelBits))
			if prod == 0 && dx < 0 {
				ex1--
				prod -= dyPixel
			}
			fx1 = udiv(prod, -dyReciprocal)
			fy1 = onePixel
			prod += dxPixel
			ey1 = w.MaxEy - 1
			w.setCell(ex1, ey1)
		} else {
			prod = dx*int64(fy1) - dy*int64(fx1)
		}

		for steps := absRasterInt(ex2-ex1) + absRasterInt(ey2-ey1); (ex1 != ex2 || ey1 != ey2) && steps > 0; steps-- {
			prodMinusDx := prod - dxPixel
			switch {
			case prodMinusDx > 0 && prod <= 0:
				fx2 := int32(0)
				fy2 := udiv(-prod, -dxReciprocal)
				prod -= dyPixel
				w.integrate(fy2-fy1, fx1+fx2)
				fx1 = onePixel
				fy1 = fy2
				ex1--
			case prodMinusDx+dyPixel > 0 && prodMinusDx <= 0:
				prod = prodMinusDx
				fx2 := udiv(-prod, dyReciprocal)
				fy2 := int32(onePixel)
				w.integrate(fy2-fy1, fx1+fx2)
				fx1 = fx2
				fy1 = 0
				ey1++
			case prod+dyPixel >= 0 && prodMinusDx+dyPixel <= 0:
				prod += dyPixel
				fx2 := int32(onePixel)
				fy2 := udiv(prod, dxReciprocal)
				w.integrate(fy2-fy1, fx1+fx2)
				fx1 = 0
				fy1 = fy2
				ex1++
			default:
				fx2 := udiv(prod, -dyReciprocal)
				fy2 := int32(0)
				prod += dxPixel
				w.integrate(fy2-fy1, fx1+fx2)
				fx1 = fx2
				fy1 = onePixel
				ey1--
			}
			w.setCell(ex1, ey1)
			if w.overflow {
				w.x = toX
				w.y = toY
				return
			}
			if (dy > 0 && ey1 >= w.MaxEy) || (dy < 0 && ey1 < w.MinEy) {
				w.setCell(ex2, ey2)
				w.x = toX
				w.y = toY
				return
			}
		}
	}

	fx2 := int32(int(toX) & (onePixel - 1))
	fy2 := int32(int(toY) & (onePixel - 1))
	w.integrate(fy2-fy1, fx1+fx2)
	w.x = toX
	w.y = toY
}

func (w *TWorker) renderLineClipped(fromX, fromY, toX, toY int32) {
	yLo := int64(w.MinEy) << pixelBits
	yHi := int64(w.MaxEy) << pixelBits
	xLo := int64(w.MinEx) << pixelBits
	xHi := int64(w.MaxEx) << pixelBits

	cx1, cy1 := int64(fromX), int64(fromY)
	cx2, cy2 := int64(toX), int64(toY)
	dx := cx2 - cx1
	dy := cy2 - cy1

	// Clip vertically to [yLo, yHi] using floor division to match renderLine's DDA.
	if cy1 < yLo {
		cx1 += mulDivFloorInt64(yLo-cy1, dx, dy)
		cy1 = yLo
	} else if cy1 > yHi {
		cx1 += mulDivFloorInt64(yHi-cy1, dx, dy)
		cy1 = yHi
	}
	if cy2 < yLo {
		cx2 = int64(fromX) + mulDivFloorInt64(yLo-int64(fromY), dx, dy)
		cy2 = yLo
	} else if cy2 > yHi {
		cx2 = int64(fromX) + mulDivFloorInt64(yHi-int64(fromY), dx, dy)
		cy2 = yHi
	}

	if cy1 == cy2 {
		w.setCell(int(toX>>pixelBits), int(toY>>pixelBits))
		w.x = toX
		w.y = toY
		return
	}

	// Split horizontally into left (x <= xLo), viewport (xLo..xHi), and right (x >= xHi).
	if cx1 <= xLo && cx2 <= xLo {
		w.renderLeftClippedVertical(int32(cy1), int32(cy2))
		w.setCell(int(toX>>pixelBits), int(toY>>pixelBits))
		w.x = toX
		w.y = toY
		return
	}
	if cx1 >= xHi && cx2 >= xHi {
		w.setCell(int(toX>>pixelBits), int(toY>>pixelBits))
		w.x = toX
		w.y = toY
		return
	}

	mx1, my1 := cx1, cy1
	mx2, my2 := cx2, cy2
	var postLeftFromY, postLeftToY int32
	hasPostLeft := false

	if cx1 < cx2 {
		if mx1 < xLo {
			yAtMinX := clampInt64Range(cy1+mulDivInt64(xLo-cx1, cy2-cy1, cx2-cx1), cy1, cy2)
			w.renderLeftClippedVertical(int32(cy1), int32(yAtMinX))
			mx1, my1 = xLo, yAtMinX
		}
		if mx2 > xHi {
			yAtMaxX := clampInt64Range(cy1+mulDivInt64(xHi-cx1, cy2-cy1, cx2-cx1), cy1, cy2)
			mx2, my2 = xHi, yAtMaxX
		}
	} else if cx1 > cx2 {
		if mx1 > xHi {
			yAtMaxX := clampInt64Range(cy1+mulDivInt64(xHi-cx1, cy2-cy1, cx2-cx1), cy1, cy2)
			mx1, my1 = xHi, yAtMaxX
		}
		if mx2 < xLo {
			yAtMinX := clampInt64Range(cy1+mulDivInt64(xLo-cx1, cy2-cy1, cx2-cx1), cy1, cy2)
			mx2, my2 = xLo, yAtMinX
			postLeftFromY = int32(yAtMinX)
			postLeftToY = int32(cy2)
			hasPostLeft = true
		}
	}

	if mx1 != mx2 || my1 != my2 {
		w.setCell(int(mx1>>pixelBits), int(my1>>pixelBits))
		w.x = int32(mx1)
		w.y = int32(my1)
		w.renderLine(int32(mx2), int32(my2))
	}
	if hasPostLeft && !w.overflow {
		w.renderLeftClippedVertical(postLeftFromY, postLeftToY)
	}

	endEx := int(toX >> pixelBits)
	endEy := int(toY >> pixelBits)
	if w.x != toX || w.y != toY {
		w.setCell(endEx, endEy)
		w.x = toX
		w.y = toY
	}
}

func clampInt64Range(v, a, b int64) int64 {
	lo, hi := a, b
	if lo > hi {
		lo, hi = hi, lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func absUint64(v int64) uint64 {
	if v < 0 {
		return uint64(-v)
	}
	return uint64(v)
}

func mulDivFloorInt64(a, b, c int64) int64 {
	if a == 0 || b == 0 || c == 0 {
		return 0
	}
	neg := (a < 0) != (b < 0)
	if c < 0 {
		neg = !neg
	}
	ua := absUint64(a)
	ub := absUint64(b)
	uc := absUint64(c)
	hi, lo := bits.Mul64(ua, ub)
	if hi >= uc {
		if neg {
			return math.MinInt64
		}
		return math.MaxInt64
	}
	q, r := bits.Div64(hi, lo, uc)
	if neg {
		if q >= 1<<63 || (r != 0 && q == 1<<63-1) {
			return math.MinInt64
		}
		if r != 0 {
			q++
		}
		return -int64(q)
	}
	if q >= 1<<63 {
		return math.MaxInt64
	}
	return int64(q)
}

func mulDivInt64(a, b, c int64) int64 {
	if a == 0 || b == 0 || c == 0 {
		return 0
	}
	neg := (a < 0) != (b < 0)
	if c < 0 {
		neg = !neg
	}
	ua := absUint64(a)
	ub := absUint64(b)
	uc := absUint64(c)
	hi, lo := bits.Mul64(ua, ub)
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

func (w *TWorker) integrate(delta, scale int32) {
	w.Cover += int(delta)
	w.Area += int(delta) * int(scale)
}

func divModFloor(dividend, divisor int64) (int32, int64) {
	quotient := dividend / divisor
	remainder := dividend % divisor
	if remainder < 0 {
		quotient--
		remainder += divisor
	}
	return int32(quotient), remainder
}

func absRasterInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func udiv(dividend, divisor int64) int32 {
	return int32((uint64(dividend) * uint64(divisor)) >> 32)
}

func (w *TWorker) collectRowCells(y int, dst *[smallRowCellLimit]rowCell) (int, bool) {
	n := 0
	for idx := w.ycells[y]; idx >= 0; idx = w.cellNodes[idx].Next {
		node := w.cellNodes[idx]
		i := n - 1
		for i >= 0 && dst[i].X > node.X {
			i--
		}
		if i >= 0 && dst[i].X == node.X {
			dst[i].Cover += node.Cover
			dst[i].Area += node.Area
			continue
		}
		if n >= smallRowCellLimit {
			return 0, true
		}
		pos := i + 1
		if pos < n {
			copy(dst[pos+1:n+1], dst[pos:n])
		}
		dst[pos] = rowCell{X: node.X, Cover: node.Cover, Area: node.Area}
		n++
	}
	return n, false
}

func (w *TWorker) accumulateDenseRow(y, width int) {
	if width <= 0 || width > maxRasterBitmapDim {
		return
	}
	need := width + 1
	if cap(w.rowCover) < need {
		w.rowCover = make([]int32, need)
		w.rowArea = make([]int32, need)
	} else {
		w.rowCover = w.rowCover[:need]
		w.rowArea = w.rowArea[:need]
		clear(w.rowCover)
		clear(w.rowArea)
	}
	for idx := w.ycells[y]; idx >= 0; idx = w.cellNodes[idx].Next {
		node := w.cellNodes[idx]
		slot := int(node.X) + 1
		if slot >= 0 && slot <= width {
			w.rowCover[slot] += node.Cover
			w.rowArea[slot] += node.Area
		}
	}
}

func (w *TWorker) sweep(bitmap api.Bitmap) {
	switch w.PixelMode {
	case api.MODE_LCD:
		w.sweepLCD(bitmap)
		return
	case api.MODE_LCD_V:
		w.sweepLCDV(bitmap)
		return
	}

	vb, ok, err := validateRasterBitmap(bitmap, w.GraySpans != nil, maxRasterBitmapDim, ErrBitmapTooLarge)
	if err != nil || !ok {
		return
	}
	width := vb.width
	rows := vb.rows
	buffer := vb.buffer
	pitch := vb.pitch
	packedMono := vb.packedMono
	lineBytes := vb.lineBytes

	startY := w.touchedMinY
	endY := w.touchedMaxY
	if startY < 0 {
		startY = 0
	}
	if endY >= rows {
		endY = rows - 1
	}
	if startY > endY {
		return
	}

	var spans []Span
	if w.GraySpans != nil {
		spans = make([]Span, 0, 16)
	}

	var rowBuf [smallRowCellLimit]rowCell
	isMono := w.PixelMode == api.MODE_MONO

	for y := startY; y <= endY; y++ {
		if w.ycells[y] < 0 {
			continue
		}
		outputY := w.outputY(y, rows)
		var line []byte
		if w.GraySpans == nil {
			line = buffer[outputY*pitch : (outputY*pitch)+lineBytes]
			_ = line[lineBytes-1]
		} else {
			spans = spans[:0]
		}

		n, overflow := w.collectRowCells(y, &rowBuf)
		if !overflow {
			cover := 0
			x := 0
			for i := 0; i < n; i++ {
				cell := rowBuf[i]
				cellX := int(cell.X)
				if cellX > x && cover != 0 {
					val := w.calculateGray(cover << (pixelBits + 1))
					if isMono {
						if val >= 128 {
							if w.GraySpans != nil {
								spans = append(spans, Span{X: int16(x), Len: uint16(cellX - x), Coverage: 255})
							} else if packedMono {
								core.FillMonoSpan(line, pitch, 0, x, cellX)
							} else {
								w.fillSpan(line, 0, x, cellX, 255)
							}
						}
					} else if val != 0 {
						if w.GraySpans != nil {
							spans = append(spans, Span{X: int16(x), Len: uint16(cellX - x), Coverage: val})
						} else {
							w.fillSpan(line, 0, x, cellX, val)
						}
					}
				}

				cover += int(cell.Cover)
				area := (cover << (pixelBits + 1)) - int(cell.Area)
				val := w.calculateGray(area)

				if isMono {
					if val >= 128 && cellX >= 0 && cellX < width {
						if w.GraySpans != nil {
							spans = append(spans, Span{X: int16(cellX), Len: 1, Coverage: 255})
						} else if packedMono {
							core.SetMonoPixel(line, pitch, cellX, 0, true)
						} else {
							line[cellX] = 255
						}
					}
				} else if val != 0 && cellX >= 0 && cellX < width {
					if w.GraySpans != nil {
						spans = append(spans, Span{X: int16(cellX), Len: 1, Coverage: val})
					} else {
						line[cellX] = val
					}
				}

				x = cellX + 1
			}

			if x < width && cover != 0 {
				val := w.calculateGray(cover << (pixelBits + 1))
				if isMono {
					if val >= 128 {
						if w.GraySpans != nil {
							spans = append(spans, Span{X: int16(x), Len: uint16(width - x), Coverage: 255})
						} else if packedMono {
							core.FillMonoSpan(line, pitch, 0, x, width)
						} else {
							w.fillSpan(line, 0, x, width, 255)
						}
					}
				} else if val != 0 {
					if w.GraySpans != nil {
						spans = append(spans, Span{X: int16(x), Len: uint16(width - x), Coverage: val})
					} else {
						w.fillSpan(line, 0, x, width, val)
					}
				}
			}
		} else {
			w.accumulateDenseRow(y, width)
			rowCover := w.rowCover
			rowArea := w.rowArea
			cover := int(rowCover[0])
			var currentSpan *Span
			for px := 0; px < width; px++ {
				c := int(rowCover[px+1])
				a := int(rowArea[px+1])
				var val byte
				if c != 0 || a != 0 {
					cover += c
					val = w.calculateGray((cover << (pixelBits + 1)) - a)
				} else if cover != 0 {
					val = w.calculateGray(cover << (pixelBits + 1))
				} else {
					currentSpan = nil
					continue
				}
				if isMono {
					if val >= 128 {
						val = 255
					} else {
						val = 0
					}
				}
				if val == 0 {
					currentSpan = nil
					continue
				}
				if w.GraySpans != nil {
					if currentSpan != nil && currentSpan.Coverage == val && int(currentSpan.X)+int(currentSpan.Len) == px {
						currentSpan.Len++
					} else {
						spans = append(spans, Span{X: int16(px), Len: 1, Coverage: val})
						currentSpan = &spans[len(spans)-1]
					}
				} else if isMono && packedMono {
					core.SetMonoPixel(line, pitch, px, 0, true)
				} else {
					line[px] = val
				}
			}
		}

		if w.GraySpans != nil && len(spans) > 0 {
			w.GraySpans(outputY, spans)
		}
	}
}

type packedMonoBitmap interface {
	IsPackedMono() bool
}

func usePackedMonoBitmap(bitmap api.Bitmap, width, pitch int) bool {
	if bitmap.GetPixelMode() != api.MODE_MONO || width <= 0 || pitch <= 0 {
		return false
	}
	if packed, ok := bitmap.(packedMonoBitmap); ok {
		return packed.IsPackedMono()
	}
	return pitch == core.BitmapPitch(width, api.MODE_MONO) && pitch < width
}

func (w *TWorker) sweepLCD(bitmap api.Bitmap) {
	vb, ok, err := validateRasterBitmap(bitmap, w.GraySpans != nil, maxRasterBitmapDim, ErrBitmapTooLarge)
	if err != nil || !ok {
		return
	}
	width := vb.width
	rows := vb.rows
	buffer := vb.buffer
	pitch := vb.pitch
	if len(w.LCDLine) < width+4 {
		return
	}

	var spans []Span
	if w.GraySpans != nil {
		spans = make([]Span, 0, 16)
	}

	var rowBuf [smallRowCellLimit]rowCell
	startY := w.MinEy
	if startY < 0 {
		startY = 0
	}
	endY := w.MaxEy
	if endY <= 0 || endY > rows {
		endY = rows
	}
	for y := startY; y < endY; y++ {
		outputY := w.outputY(y, rows)
		if w.ycells[y] < 0 {
			if w.GraySpans == nil {
				clear(buffer[outputY*pitch : outputY*pitch+width])
			}
			continue
		}

		// BCE hint for LCDLine
		_ = w.LCDLine[width+3]
		clear(w.LCDLine[:width+4])

		n, overflow := w.collectRowCells(y, &rowBuf)
		if !overflow {
			cover := 0
			x := 0
			for i := 0; i < n; i++ {
				cell := rowBuf[i]
				cellX := int(cell.X)
				if cellX > x && cover != 0 {
					val := w.calculateGray(cover << (pixelBits + 1))
					if val != 0 {
						w.fillSpan(w.LCDLine, 2, x, cellX, val)
					}
				}

				cover += int(cell.Cover)
				area := (cover << (pixelBits + 1)) - int(cell.Area)
				val := w.calculateGray(area)

				if val != 0 && cellX >= 0 && cellX < w.MaxEx {
					w.LCDLine[cellX+2] = val
				}

				x = cellX + 1
			}

			if x < w.MaxEx && cover != 0 {
				val := w.calculateGray(cover << (pixelBits + 1))
				if val != 0 {
					w.fillSpan(w.LCDLine, 2, x, w.MaxEx, val)
				}
			}
		} else {
			w.accumulateDenseRow(y, w.MaxEx)
			cover := int(w.rowCover[0])
			for px := 0; px < w.MaxEx; px++ {
				c := int(w.rowCover[px+1])
				a := int(w.rowArea[px+1])
				var val byte
				if c != 0 || a != 0 {
					cover += c
					val = w.calculateGray((cover << (pixelBits + 1)) - a)
				} else if cover != 0 {
					val = w.calculateGray(cover << (pixelBits + 1))
				}
				if val != 0 {
					w.LCDLine[px+2] = val
				}
			}
		}

		if w.GraySpans != nil {
			spans = spans[:0]
			var currentSpan *Span
			for i := 0; i < width; i++ {
				val := w.filterLCD(i)
				if val != 0 {
					if currentSpan != nil && currentSpan.Coverage == val && currentSpan.X+int16(currentSpan.Len) == int16(i) {
						currentSpan.Len++
					} else {
						spans = append(spans, Span{X: int16(i), Len: 1, Coverage: val})
						currentSpan = &spans[len(spans)-1]
					}
				} else {
					currentSpan = nil
				}
			}
			if len(spans) > 0 {
				w.GraySpans(outputY, spans)
			}
		} else {
			line := buffer[outputY*pitch : outputY*pitch+width]
			_ = line[width-1]
			for i := 0; i < width; i++ {
				line[i] = w.filterLCD(i)
			}
		}
	}
}

func (w *TWorker) sweepLCDV(bitmap api.Bitmap) {
	vb, ok, err := validateRasterBitmap(bitmap, w.GraySpans != nil, maxRasterBitmapDim, ErrBitmapTooLarge)
	if err != nil || !ok {
		return
	}

	surface := w.renderGraySurface(vb.width, vb.rows)
	w.finishSweepLCDV(bitmap, surface)
}

func (w *TWorker) finishSweepLCDV(bitmap api.Bitmap, surface []byte) {
	vb, ok, err := validateRasterBitmap(bitmap, w.GraySpans != nil, maxRasterBitmapDim, ErrBitmapTooLarge)
	if err != nil || !ok {
		return
	}
	width := vb.width
	rows := vb.rows
	buffer := vb.buffer
	pitch := vb.pitch
	if len(surface) < width*rows {
		return
	}

	var spans []Span
	if w.GraySpans != nil {
		spans = make([]Span, 0, 16)
	}

	for y := 0; y < rows; y++ {
		outputY := w.outputY(y, rows)
		if w.GraySpans != nil {
			spans = spans[:0]
			var currentSpan *Span
			for x := 0; x < width; x++ {
				val := w.filterLCDV(surface, width, rows, x, y)
				if val != 0 {
					if currentSpan != nil && currentSpan.Coverage == val && currentSpan.X+int16(currentSpan.Len) == int16(x) {
						currentSpan.Len++
					} else {
						spans = append(spans, Span{X: int16(x), Len: 1, Coverage: val})
						currentSpan = &spans[len(spans)-1]
					}
				} else {
					currentSpan = nil
				}
			}
			if len(spans) > 0 {
				w.GraySpans(outputY, spans)
			}
			continue
		}

		line := buffer[outputY*pitch : outputY*pitch+width]
		_ = line[width-1]
		for x := 0; x < width; x++ {
			line[x] = w.filterLCDV(surface, width, rows, x, y)
		}
	}
}

func (w *TWorker) renderGraySurface(width, rows int) []byte {
	surface := make([]byte, width*rows)
	w.renderGraySurfaceInto(surface, width, rows)
	return surface
}

func (w *TWorker) renderGraySurfaceInto(surface []byte, width, rows int) {
	startY := w.touchedMinY
	endY := w.touchedMaxY
	if startY < 0 {
		startY = 0
	}
	if endY >= rows {
		endY = rows - 1
	}
	var rowBuf [smallRowCellLimit]rowCell
	for y := startY; y <= endY; y++ {
		if w.ycells[y] < 0 {
			continue
		}
		line := surface[y*width : (y+1)*width]

		n, overflow := w.collectRowCells(y, &rowBuf)
		if !overflow {
			cover := 0
			x := 0
			for i := 0; i < n; i++ {
				cell := rowBuf[i]
				cellX := int(cell.X)
				if cellX > x && cover != 0 {
					val := w.calculateGray(cover << (pixelBits + 1))
					if val != 0 {
						w.fillSpan(line, 0, x, cellX, val)
					}
				}

				cover += int(cell.Cover)
				area := (cover << (pixelBits + 1)) - int(cell.Area)
				val := w.calculateGray(area)

				if val != 0 && cellX >= 0 && cellX < width {
					line[cellX] = val
				}

				x = cellX + 1
			}

			if x < width && cover != 0 {
				val := w.calculateGray(cover << (pixelBits + 1))
				if val != 0 {
					w.fillSpan(line, 0, x, width, val)
				}
			}
		} else {
			w.accumulateDenseRow(y, width)
			cover := int(w.rowCover[0])
			for px := 0; px < width; px++ {
				c := int(w.rowCover[px+1])
				a := int(w.rowArea[px+1])
				var val byte
				if c != 0 || a != 0 {
					cover += c
					val = w.calculateGray((cover << (pixelBits + 1)) - a)
				} else if cover != 0 {
					val = w.calculateGray(cover << (pixelBits + 1))
				}
				if val != 0 {
					line[px] = val
				}
			}
		}
	}
}

func (w *TWorker) outputY(y, rows int) int {
	if w.FlipY {
		return rows - 1 - y
	}
	return y
}

func (w *TWorker) filterLCDV(surface []byte, width, rows, x, y int) byte {
	var sum uint32
	switch w.LCDFilter {
	case api.LCD_FILTER_LIGHT:
		sum = (w.lcdvSample(surface, width, rows, x, y-1)*85+85)>>8 +
			(w.lcdvSample(surface, width, rows, x, y)*86+85)>>8 +
			(w.lcdvSample(surface, width, rows, x, y+1)*85+85)>>8
	case api.LCD_FILTER_LEGACY:
		return byte(w.lcdvSample(surface, width, rows, x, y))
	case api.LCD_FILTER_NONE:
		return byte(w.lcdvSample(surface, width, rows, x, y))
	default: // api.LCD_FILTER_DEFAULT
		sum = (w.lcdvSample(surface, width, rows, x, y-2)*8+85)>>8 +
			(w.lcdvSample(surface, width, rows, x, y-1)*77+85)>>8 +
			(w.lcdvSample(surface, width, rows, x, y)*86+85)>>8 +
			(w.lcdvSample(surface, width, rows, x, y+1)*77+85)>>8 +
			(w.lcdvSample(surface, width, rows, x, y+2)*8+85)>>8
	}
	if sum > 255 {
		return 255
	}
	return byte(sum)
}

func (w *TWorker) lcdvSample(surface []byte, width, rows, x, y int) uint32 {
	if y < 0 || y >= rows {
		return 0
	}
	return uint32(surface[y*width+x])
}

func (w *TWorker) filterLCD(i int) byte {
	var sum uint32
	switch w.LCDFilter {
	case api.LCD_FILTER_LIGHT:
		sum = (uint32(w.LCDLine[i+1])*85+85)>>8 +
			(uint32(w.LCDLine[i+2])*86+85)>>8 +
			(uint32(w.LCDLine[i+3])*85+85)>>8
	case api.LCD_FILTER_LEGACY:
		return w.LCDLine[i+2]
	case api.LCD_FILTER_NONE:
		return w.LCDLine[i+2]
	default: // api.LCD_FILTER_DEFAULT
		sum = (uint32(w.LCDLine[i])*8+85)>>8 +
			(uint32(w.LCDLine[i+1])*77+85)>>8 +
			(uint32(w.LCDLine[i+2])*86+85)>>8 +
			(uint32(w.LCDLine[i+3])*77+85)>>8 +
			(uint32(w.LCDLine[i+4])*8+85)>>8
	}
	if sum > 255 {
		return 255
	}
	return byte(sum)
}

func (w *TWorker) calculateGray(area int) byte {
	if !w.FreeTypeFillRule && area < 0 {
		area = -area
	}
	coverage := area >> (pixelBits*2 + 1 - 8)
	if w.FreeTypeFillRule && coverage < 0 {
		coverage = ^coverage
	}
	if coverage > 255 {
		coverage = 255
	}
	return byte(coverage)
}

func (w *TWorker) fillSpan(buffer []byte, offset int, x1, x2 int, val byte) {
	if x1 >= x2 {
		return
	}
	dst := buffer[offset+x1 : offset+x2]
	if val == 0 {
		clear(dst)
		return
	}
	for i := range dst {
		dst[i] = val
	}
}
