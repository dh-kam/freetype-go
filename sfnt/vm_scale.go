package sfnt

import (
	"errors"
	"fmt"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
	ftmath "github.com/dh-kam/freetype-go/math"
	"github.com/dh-kam/freetype-go/truetype"
	"github.com/dh-kam/freetype-go/var"
)

func (f *Face) getVM() *truetype.ExecutionEnv {
	vm := truetype.NewContext(f.sys)

	maxT := int(f.maxp.MaxTwilightPoints)
	maxS := int(f.maxp.MaxStorage)
	maxStk := int(f.maxp.MaxStackElements)

	if maxT < 16 {
		maxT = 16
	}
	if maxS < 64 {
		maxS = 64
	}
	if maxStk < 64 {
		maxStk = 64
	}

	vm.Prepare(maxT, maxS, maxStk, f.ttMetricsPPEM(), f.pointSize)
	f.configureVM(vm, api.LoadDefault)
	return vm
}

func (f *Face) ttMetricsPPEM() int {
	if f.xPPEM > f.yPPEM {
		return f.xPPEM
	}
	return f.yPPEM
}

func (f *Face) ttMetricsScale266() int32 {
	if f.xPPEM > f.yPPEM {
		return f.xScale266
	}
	return f.yScale266
}

func (f *Face) ttMetricsRatios() (xRatio, yRatio int32) {
	if f.xPPEM <= 0 || f.yPPEM <= 0 || f.xPPEM == f.yPPEM {
		return 1 << 16, 1 << 16
	}
	if f.xPPEM > f.yPPEM {
		return 1 << 16, ftmath.DivFix(int32(f.yPPEM), int32(f.xPPEM))
	}
	return ftmath.DivFix(int32(f.xPPEM), int32(f.yPPEM)), 1 << 16
}

func (f *Face) configureVM(vm *truetype.ExecutionEnv, loadFlags int) {
	if vm == nil {
		return
	}
	vm.PPEM = f.ttMetricsPPEM()
	vm.XPPEM = f.xPPEM
	vm.YPPEM = f.yPPEM
	vm.UnitsPerEm = f.GetUnitsPerEm()
	vm.XScale = f.xScale
	vm.YScale = f.yScale
	vm.XRatio, vm.YRatio = f.ttMetricsRatios()
	vm.TTMetricsScale = f.ttMetricsScale266()
	vm.InterpreterVersion = 40
	vm.Variation = f.varEngine != nil
	vm.RenderMode = renderModeForLoadFlags(loadFlags)
	vm.Grayscale = vm.RenderMode != api.RenderModeNone && vm.RenderMode != api.RenderModeMono
}

func (f *Face) recomputeSizeMetrics() {
	f.pointSize = int32(f.yPPEM)
	f.xScale = f.computeScale(f.xPPEM)
	f.yScale = f.computeScale(f.yPPEM)
	f.xScale266 = f.computeScale266(f.xPPEM)
	f.yScale266 = f.computeScale266(f.yPPEM)
}

func (f *Face) computeScale(ppem int) int32 {
	unitsPerEm := f.GetUnitsPerEm()
	if unitsPerEm == 0 || ppem <= 0 {
		return 1 << 16
	}
	return ftmath.DivFix(int32(ppem), int32(unitsPerEm))
}

func (f *Face) computeScale266(ppem int) int32 {
	unitsPerEm := f.GetUnitsPerEm()
	if unitsPerEm == 0 || ppem <= 0 {
		return 0
	}
	return ftmath.DivFix(int32(ppem<<6), int32(unitsPerEm))
}

func (f *Face) scaleCVT() error {
	if len(f.cvt) == 0 {
		f.scaledCVT = nil
		return nil
	}
	cvt := f.cvt
	if f.varEngine != nil && f.varEngine.Cvar != nil {
		cvt = make([]int32, len(f.cvt))
		copy(cvt, f.cvt)
		if err := f.varEngine.ApplyCVTDeltas(cvt); err != nil {
			return err
		}
	}
	if cap(f.scaledCVT) < len(f.cvt) {
		f.scaledCVT = make([]int32, len(f.cvt))
	} else {
		f.scaledCVT = f.scaledCVT[:len(f.cvt)]
	}
	cvtScale266 := f.ttMetricsScale266()
	cvtScale := cvtScale266 >> 6
	for i, v := range cvt {
		if cvtScale266 != 0 {
			f.scaledCVT[i] = ftmath.MulFix(v<<6, cvtScale)
		} else {
			f.scaledCVT[i] = f.scaleFUnitsY(v)
		}
	}
	return nil
}

func copyIntoVMcvt(vm *truetype.ExecutionEnv, src []int32) {
	if cap(vm.CVT) < len(src) {
		vm.CVT = make([]int32, len(src))
	} else {
		vm.CVT = vm.CVT[:len(src)]
	}
	copy(vm.CVT, src)
}

func cloneTwilightZone(src truetype.Zone) truetype.Zone {
	var dst truetype.Zone
	if len(src.Points) > 0 {
		dst.Points = append([]api.Vector(nil), src.Points...)
	}
	if len(src.OriginalPoints) > 0 {
		dst.OriginalPoints = append([]api.Vector(nil), src.OriginalPoints...)
	}
	if len(src.TouchedX) > 0 {
		dst.TouchedX = append([]bool(nil), src.TouchedX...)
	}
	if len(src.TouchedY) > 0 {
		dst.TouchedY = append([]bool(nil), src.TouchedY...)
	}
	if len(src.Tags) > 0 {
		dst.Tags = append([]byte(nil), src.Tags...)
	}
	return dst
}

func clearTwilightZone(dst *truetype.Zone) {
	if dst == nil {
		return
	}
	clear(dst.Points)
	clear(dst.OriginalPoints)
	clear(dst.UnscaledOriginalPoints)
	clear(dst.TouchedX)
	clear(dst.TouchedY)
	clear(dst.Tags)
	dst.Contours = nil
}

func copyIntoTwilightZone(dst *truetype.Zone, src truetype.Zone) {
	if dst == nil {
		return
	}
	if len(src.Points) > 0 {
		copy(dst.Points, src.Points)
	}
	if len(src.OriginalPoints) > 0 {
		copy(dst.OriginalPoints, src.OriginalPoints)
	}
	if len(src.TouchedX) > 0 {
		copy(dst.TouchedX, src.TouchedX)
	}
	if len(src.TouchedY) > 0 {
		copy(dst.TouchedY, src.TouchedY)
	}
	if len(src.Tags) > 0 {
		copy(dst.Tags, src.Tags)
	}
}

func (f *Face) runPrep() error {
	return f.runPrepForLoadFlags(api.LoadDefault)
}

func (f *Face) runPrepForLoadFlags(loadFlags int) error {
	f.hasPrepGS = false
	f.prepStorage = nil
	f.prepTwilight = truetype.Zone{}
	f.prepErr = nil
	f.prepRenderMode = renderModeForLoadFlags(loadFlags)
	f.prepReady = true
	if len(f.prep) == 0 {
		return nil
	}
	if f.funcs == nil {
		f.funcs = make(map[int32][]byte)
	}
	if f.instrs == nil {
		f.instrs = make(map[int32][]byte)
	}

	vm := f.getVM()
	defer vm.Free()
	f.configureVM(vm, loadFlags)

	vm.Code = f.prep
	vm.IP = 0
	vm.Functions = f.funcs
	vm.Instructions = f.instrs
	vm.DisallowFunctionDefs = true
	copyIntoVMcvt(vm, f.scaledCVT)
	if err := vm.Run(); err != nil {
		f.prepErr = err
		return err
	}
	copy(f.scaledCVT, vm.CVT[:len(f.scaledCVT)])
	f.prepGS = *vm.GS
	// Vectors and loop count are never inherited from prep into glyph programs.
	f.prepGS.ProjVector = api.Vector{X: 0x4000, Y: 0}
	f.prepGS.FreeVector = f.prepGS.ProjVector
	f.prepGS.DualVector = f.prepGS.ProjVector
	f.prepGS.Loop = 1
	if len(vm.Storage) > 0 {
		f.prepStorage = append([]int32(nil), vm.Storage...)
	}
	f.prepTwilight = cloneTwilightZone(vm.Zones[0])
	f.hasPrepGS = true
	return nil
}

func (f *Face) ensurePrepForLoadFlags(loadFlags int) error {
	if len(f.prep) == 0 && len(f.cvt) == 0 {
		return nil
	}
	mode := renderModeForLoadFlags(loadFlags)
	if f.prepReady && f.prepRenderMode == mode {
		return f.prepErr
	}
	if err := f.scaleCVT(); err != nil {
		return err
	}
	return f.runPrepForLoadFlags(loadFlags)
}

func (f *Face) scaleFUnitsX(v int32) int32 {
	if f.xScale266 != 0 {
		return ftmath.MulFix(v, f.xScale266)
	}
	return scaleTTFUnits(v, f.xPPEM, f.GetUnitsPerEm())
}

func (f *Face) scaleFUnitsY(v int32) int32 {
	if f.yScale266 != 0 {
		return ftmath.MulFix(v, f.yScale266)
	}
	return scaleTTFUnits(v, f.yPPEM, f.GetUnitsPerEm())
}

func (f *Face) scaleFUnitsXForLoadFlags(v int32, loadFlags int) int32 {
	if loadFlags&api.LoadNoScale != 0 {
		return v << 6
	}
	return f.scaleFUnitsX(v)
}

func (f *Face) scaleFUnitsYForLoadFlags(v int32, loadFlags int) int32 {
	if loadFlags&api.LoadNoScale != 0 {
		return v << 6
	}
	return f.scaleFUnitsY(v)
}

func (f *Face) scale26Dot6X(v int32) int32 {
	return ftmath.MulFix(v, f.xScale)
}

func (f *Face) scale26Dot6Y(v int32) int32 {
	return ftmath.MulFix(v, f.yScale)
}

func (f *Face) scale26Dot6XForLoadFlags(v int32, loadFlags int) int32 {
	if loadFlags&api.LoadNoScale != 0 {
		return v
	}
	return f.scale26Dot6X(v)
}

func (f *Face) scale26Dot6YForLoadFlags(v int32, loadFlags int) int32 {
	if loadFlags&api.LoadNoScale != 0 {
		return v
	}
	return f.scale26Dot6Y(v)
}

func shouldHintGlyph(loadFlags int) bool {
	return loadFlags&(api.LoadNoHinting|api.LoadNoScale) == 0
}

func shouldGridFitSlotMetrics(loadFlags int) bool {
	return shouldHintGlyph(loadFlags)
}

func useMinimalSubpixelHinting(loadFlags int) bool {
	mode := renderModeForLoadFlags(loadFlags)
	return shouldHintGlyph(loadFlags) && mode != api.RenderModeNone && mode != api.RenderModeMono
}

func (f *Face) scaleOutline(outline *core.Outline) {
	if outline == nil {
		return
	}
	unitsPerEm := f.GetUnitsPerEm()
	xPPEM := f.xPPEM
	yPPEM := f.yPPEM
	xScale266 := f.xScale266
	if xScale266 == 0 && unitsPerEm > 0 && xPPEM > 0 {
		xScale266 = ftmath.DivFix(int32(xPPEM<<6), int32(unitsPerEm))
	}
	yScale266 := f.yScale266
	if yScale266 == 0 && unitsPerEm > 0 && yPPEM > 0 {
		yScale266 = ftmath.DivFix(int32(yPPEM<<6), int32(unitsPerEm))
	}
	pts := outline.Points
	for i := range pts {
		px := pts[i].X
		if xScale266 != 0 {
			if px&63 == 0 {
				pts[i].X = ftmath.MulFix(px>>6, xScale266)
			} else {
				pts[i].X = scaleFractionalTTOutlineCoord(px, xPPEM, unitsPerEm)
			}
		}
		py := pts[i].Y
		if yScale266 != 0 {
			if py&63 == 0 {
				pts[i].Y = ftmath.MulFix(py>>6, yScale266)
			} else {
				pts[i].Y = scaleFractionalTTOutlineCoord(py, yPPEM, unitsPerEm)
			}
		}
	}
}

func (f *Face) scaleTTOutlineCoordX(v int32) int32 {
	return scaleTTOutlineCoord(v, f.xPPEM, f.GetUnitsPerEm())
}

func (f *Face) scaleTTOutlineCoordY(v int32) int32 {
	return scaleTTOutlineCoord(v, f.yPPEM, f.GetUnitsPerEm())
}

func scaleTTOutlineCoord(v int32, ppem int, unitsPerEm uint16) int32 {
	if unitsPerEm == 0 || ppem <= 0 {
		return v
	}
	// FreeType's TrueType loader scales integer design-unit outline points with
	// size->metrics.[xy]_scale, i.e. a 16.16 scale for 26.6 pixel output.
	if v%64 == 0 {
		return scaleTTFUnits(v>>6, ppem, unitsPerEm)
	}
	return scaleFractionalTTOutlineCoord(v, ppem, unitsPerEm)
}

func scaleTTFUnits(v int32, ppem int, unitsPerEm uint16) int32 {
	if unitsPerEm == 0 || ppem <= 0 {
		return v << 6
	}
	return ftmath.MulFix(v, ftmath.DivFix(int32(ppem<<6), int32(unitsPerEm)))
}

func scaleFractionalTTOutlineCoord(v int32, ppem int, unitsPerEm uint16) int32 {
	num := int64(v) * int64(ppem)
	den := int64(unitsPerEm)
	if num >= 0 {
		return int32((num + den/2) / den)
	}
	return -int32((-num + den/2) / den)
}

func (f *Face) scaleCFFOutline(outline *core.Outline) {
	if outline == nil {
		return
	}
	// OpenType CFF glyph coordinates are already in the SFNT design space.
	// FreeType scales them with head.unitsPerEm; applying the CFF FontMatrix
	// here double-scales fonts whose Top DICT matrix is 1/unitsPerEm.
	unitsPerEm := f.GetUnitsPerEm()
	xScale := f.computeCFFSizeScale(f.xPPEM)
	yScale := f.computeCFFSizeScale(f.yPPEM)
	for i := range outline.Points {
		px := outline.Points[i].X
		py := outline.Points[i].Y
		if px&63 != 0 && unitsPerEm > 0 && f.xPPEM > 0 {
			outline.Points[i].X = scaleFractionalTTOutlineCoord(px, f.xPPEM, unitsPerEm)
		} else {
			outline.Points[i].X = ftmath.MulFix(cffDesignUnit(px), xScale)
		}
		if py&63 != 0 && unitsPerEm > 0 && f.yPPEM > 0 {
			outline.Points[i].Y = scaleFractionalTTOutlineCoord(py, f.yPPEM, unitsPerEm)
		} else {
			outline.Points[i].Y = ftmath.MulFix(cffDesignUnit(py), yScale)
		}
	}
}

func (f *Face) computeCFFSizeScale(ppem int) int32 {
	unitsPerEm := f.GetUnitsPerEm()
	if unitsPerEm == 0 || ppem <= 0 {
		return 1 << 16
	}
	return ftmath.DivFix(int32(ppem)<<6, int32(unitsPerEm))
}

func cffDesignUnit(v int32) int32 {
	return v / 64
}

func copyTTOrusPoints(outline *core.Outline) []api.Vector {
	if outline == nil || len(outline.Points) == 0 {
		return nil
	}
	points := make([]api.Vector, len(outline.Points))
	for i, p := range outline.Points {
		points[i] = api.Vector{X: p.X >> 6, Y: p.Y >> 6}
	}
	return points
}

func cloneVectors(points []api.Vector) []api.Vector {
	if len(points) == 0 {
		return nil
	}
	return append([]api.Vector(nil), points...)
}

const defaultGlyphInstructionBudget = 1_000_000

func (f *Face) runGlyphProgram(outline *core.Outline, instructions []byte, loadFlags int, unscaledOriginalPoints []api.Vector, isComposite bool) error {
	return f.runGlyphProgramWithContext(outline, instructions, loadFlags, unscaledOriginalPoints, isComposite, nil, nil)
}

func (f *Face) runGlyphProgramWithBudget(outline *core.Outline, instructions []byte, loadFlags int, unscaledOriginalPoints []api.Vector, isComposite bool, budget *int) error {
	return f.runGlyphProgramWithContext(outline, instructions, loadFlags, unscaledOriginalPoints, isComposite, budget, nil)
}

func (f *Face) runGlyphProgramWithContext(outline *core.Outline, instructions []byte, loadFlags int, unscaledOriginalPoints []api.Vector, isComposite bool, budget *int, ctx *glyphLoadContext) error {
	if outline == nil || len(instructions) == 0 {
		return nil
	}
	if f.hasPrepGS && (f.prepGS.InstructControl&0x01) != 0 {
		return nil
	}
	if budget != nil && *budget <= 0 {
		return truetype.ErrInstructionBudgetExceeded
	}

	points := make([]api.Vector, len(outline.Points))
	copy(points, outline.Points)
	originalPoints := make([]api.Vector, len(outline.Points))
	if len(points) >= 4 && !useMinimalSubpixelHinting(loadFlags) {
		pp1 := len(points) - 4
		pp2 := len(points) - 3
		pp3 := len(points) - 2
		pp4 := len(points) - 1
		if origin := roundToPixel26Dot6(points[pp1].X) - points[pp1].X; origin != 0 {
			for i := range points {
				points[i].X += origin
			}
		}
		copy(originalPoints, points)
		points[pp2].X = roundToPixel26Dot6(points[pp2].X)
		points[pp3].Y = roundToPixel26Dot6(points[pp3].Y)
		points[pp4].Y = roundToPixel26Dot6(points[pp4].Y)
	} else {
		copy(originalPoints, points)
	}

	var vm *truetype.ExecutionEnv
	reused := false
	if ctx != nil {
		if ctx.vm == nil {
			ctx.vm = f.getVM()
		} else {
			ctx.vm.ResetRunState()
			reused = true
		}
		vm = ctx.vm
	} else {
		vm = f.getVM()
		defer vm.Free()
	}
	if f.hasPrepGS {
		if f.prepGS.InstructControl&0x02 == 0 {
			*vm.GS = f.prepGS
		} else {
			vm.GS.InstructControl = f.prepGS.InstructControl
		}
	}
	f.configureVM(vm, loadFlags)
	vm.IsComposite = isComposite
	vm.GS.BackwardCompatibility = vm.InterpreterVersion >= 40 && useMinimalSubpixelHinting(loadFlags) && (vm.GS.InstructControl&0x04 == 0)
	// Per TrueType spec and FreeType TT_Run_Context, vectors and loop count always reset at glyph start.
	vm.GS.ProjVector = api.Vector{X: 0x4000, Y: 0}
	vm.GS.FreeVector = vm.GS.ProjVector
	vm.GS.DualVector = vm.GS.ProjVector
	vm.GS.Loop = 1

	vm.Functions = f.funcs
	vm.Instructions = f.instrs
	vm.DisallowFunctionDefs = true
	copyIntoVMcvt(vm, f.scaledCVT)
	if len(f.prepStorage) > 0 {
		n := copy(vm.Storage, f.prepStorage)
		if reused && n < len(vm.Storage) {
			clear(vm.Storage[n:])
		}
	} else if reused {
		clear(vm.Storage)
	}
	if reused {
		clearTwilightZone(&vm.Zones[0])
	}
	copyIntoTwilightZone(&vm.Zones[0], f.prepTwilight)
	tags := append([]byte{}, outline.Tags...)
	if isComposite {
		for i := range tags {
			tags[i] &^= outlineTagTouchBoth
		}
	}
	vm.Zones[1] = truetype.Zone{
		Points:                 points,
		OriginalPoints:         originalPoints,
		UnscaledOriginalPoints: nil,
		TouchedX:               make([]bool, len(outline.Points)),
		TouchedY:               make([]bool, len(outline.Points)),
		Contours:               outline.Contours,
		Tags:                   tags,
	}
	if len(unscaledOriginalPoints) == len(outline.Points) {
		vm.Zones[1].UnscaledOriginalPoints = cloneVectors(unscaledOriginalPoints)
	}

	vm.Code = instructions
	vm.IP = 0
	vm.ZP0 = 1
	vm.ZP1 = 1
	vm.ZP2 = 1
	vm.RP0 = 0
	vm.RP1 = 0
	vm.RP2 = 0
	if budget == nil {
		vm.InstructionBudget = 0
	}

	if err := runVMWithBudget(vm, budget); err != nil {
		return err
	}

	applyScanModeTag(vm.Zones[1].Tags[:clampRealPointCount(realPointCount(outline), outline)], vm.GS.ScanControl, vm.GS.ScanType)
	copy(outline.Points, points)
	if len(vm.Zones[1].Tags) == len(outline.Tags) {
		copy(outline.Tags, vm.Zones[1].Tags)
	}
	return nil
}

func runVMWithBudget(vm *truetype.ExecutionEnv, budget *int) error {
	if budget == nil {
		return vm.Run()
	}
	if *budget <= 0 {
		return truetype.ErrInstructionBudgetExceeded
	}
	vm.InstructionBudget = *budget
	err := vm.Run()
	used := vm.StepsExecuted()
	if used >= *budget || errors.Is(err, truetype.ErrInstructionBudgetExceeded) {
		*budget = 0
	} else if used > 0 {
		*budget -= used
	}
	return err
}

func roundOutlinePhantomPoints(points []api.Vector) {
	n := len(points)
	if n < 4 {
		return
	}
	pp1 := n - 4
	pp2 := n - 3
	pp3 := n - 2
	pp4 := n - 1
	if origin := roundToPixel26Dot6(points[pp1].X) - points[pp1].X; origin != 0 {
		for i := range points {
			points[i].X += origin
		}
	}
	points[pp2].X = roundToPixel26Dot6(points[pp2].X)
	points[pp3].Y = roundToPixel26Dot6(points[pp3].Y)
	points[pp4].Y = roundToPixel26Dot6(points[pp4].Y)
}

func applyScanModeTag(tags []byte, scanControl bool, scanType int32) {
	if len(tags) == 0 || !scanControl {
		return
	}
	tags[0] &^= outlineTagHasScanMode | outlineTagScanMode
	tags[0] |= outlineTagHasScanMode | byte(scanType&7)<<5
}

// SetVariationNormalizedCoordinates sets normalized variation coordinates in [-1, 1].
func (f *Face) SetVariationNormalizedCoordinates(coords []float32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.varEngine == nil {
		return errors.New("font has no variation axes")
	}
	f.varEngine.SetNormalizedCoordinates(coords)
	f.loadedMetrics = nil
	f.bumpSizeGenLocked()
	return f.refreshVariationDependentState()
}

// SetVariationDesignCoordinates sets design-space variation coordinates.
func (f *Face) SetVariationDesignCoordinates(coords []ftvar.Fixed) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.varEngine == nil {
		return errors.New("font has no variation axes")
	}
	f.varEngine.SetDesignCoordinates(coords)
	f.loadedMetrics = nil
	f.bumpSizeGenLocked()
	return f.refreshVariationDependentState()
}

func (f *Face) refreshVariationDependentState() error {
	f.syncCFFVariationCoordinates()
	f.prepReady = false
	if err := f.scaleCVT(); err != nil {
		return fmt.Errorf("failed to apply CVT variations: %w", err)
	}
	if err := f.runPrep(); err != nil {
		return fmt.Errorf("failed to run prep program: %w", err)
	}
	f.applyMVARMetricDeltas()
	return nil
}

func (f *Face) syncCFFVariationCoordinates() {
	if f == nil || f.cff == nil || f.varEngine == nil {
		return
	}
	f.cff.SetVariationCoordinates(f.normalizedVariationCoordinates64())
}

func (f *Face) normalizedVariationCoordinates64() []float64 {
	if f == nil || f.varEngine == nil {
		return nil
	}
	coords := make([]float64, len(f.varEngine.Coords))
	for i, coord := range f.varEngine.Coords {
		coords[i] = float64(coord)
	}
	return coords
}

func (f *Face) applyMVARMetricDeltas() {
	if f.varEngine == nil {
		return
	}
	if f.hasBaseHhea {
		hhea := f.baseHhea
		hhea.CaretSlopeRise = f.mvarInt16("hcrs", hhea.CaretSlopeRise)
		hhea.CaretSlopeRun = f.mvarInt16("hcrn", hhea.CaretSlopeRun)
		hhea.CaretOffset = f.mvarInt16("hcof", hhea.CaretOffset)
		f.hhea = hhea
	}
	if f.hasBaseVhea {
		vhea := f.baseVhea
		vhea.Ascent = f.mvarInt16("vasc", vhea.Ascent)
		vhea.Descent = f.mvarInt16("vdsc", vhea.Descent)
		vhea.LineGap = f.mvarInt16("vlgp", vhea.LineGap)
		vhea.CaretSlopeRise = f.mvarInt16("vcrs", vhea.CaretSlopeRise)
		vhea.CaretSlopeRun = f.mvarInt16("vcrn", vhea.CaretSlopeRun)
		vhea.CaretOffset = f.mvarInt16("vcof", vhea.CaretOffset)
		f.vhea = vhea
	}
	if f.hasBaseOS2 {
		os2 := f.baseOS2
		os2.STypoAscender = f.mvarInt16("hasc", os2.STypoAscender)
		os2.STypoDescender = f.mvarInt16("hdsc", os2.STypoDescender)
		os2.STypoLineGap = f.mvarInt16("hlgp", os2.STypoLineGap)
		os2.UsWinAscent = f.mvarUint16("hcla", os2.UsWinAscent)
		os2.UsWinDescent = f.mvarUint16("hcld", os2.UsWinDescent)
		os2.SxHeight = f.mvarInt16("xhgt", os2.SxHeight)
		os2.SCapHeight = f.mvarInt16("cpht", os2.SCapHeight)
		os2.YSubscriptXSize = f.mvarInt16("sbxs", os2.YSubscriptXSize)
		os2.YSubscriptYSize = f.mvarInt16("sbys", os2.YSubscriptYSize)
		os2.YSubscriptXOffset = f.mvarInt16("sbxo", os2.YSubscriptXOffset)
		os2.YSubscriptYOffset = f.mvarInt16("sbyo", os2.YSubscriptYOffset)
		os2.YSuperscriptXSize = f.mvarInt16("spxs", os2.YSuperscriptXSize)
		os2.YSuperscriptYSize = f.mvarInt16("spys", os2.YSuperscriptYSize)
		os2.YSuperscriptXOffset = f.mvarInt16("spxo", os2.YSuperscriptXOffset)
		os2.YSuperscriptYOffset = f.mvarInt16("spyo", os2.YSuperscriptYOffset)
		os2.YStrikeoutSize = f.mvarInt16("strs", os2.YStrikeoutSize)
		os2.YStrikeoutPosition = f.mvarInt16("stro", os2.YStrikeoutPosition)
		f.os2 = os2
	}
	if f.hasBasePost {
		post := f.basePost
		post.UnderlineThickness = f.mvarInt16("unds", post.UnderlineThickness)
		post.UnderlinePosition = f.mvarInt16("undo", post.UnderlinePosition)
		f.post = post
	}
}

func (f *Face) mvarInt16(tag string, value int16) int16 {
	return clampInt16Metric(int32(value) + f.varEngine.GetMetricDelta(stringToTag(tag)))
}

func (f *Face) mvarUint16(tag string, value uint16) uint16 {
	return clampUint16Metric(int32(value) + f.varEngine.GetMetricDelta(stringToTag(tag)))
}

func clampInt16Metric(value int32) int16 {
	if value < -32768 {
		return -32768
	}
	if value > 32767 {
		return 32767
	}
	return int16(value)
}

func clampUint16Metric(value int32) uint16 {
	if value < 0 {
		return 0
	}
	if value > 65535 {
		return 65535
	}
	return uint16(value)
}
