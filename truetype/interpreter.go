package truetype

import (
	"errors"
	"fmt"
	"sync"

	"github.com/dh-kam/freetype-go/api"
)

// F26Dot6 represents a 26.6 fixed-point number.
type F26Dot6 int32

const (
	defaultInstructionBudget  = 1_000_000
	defaultMaxStackElements   = 4096
	maxStackElementsHardCap   = 65536
	maxTwilightPointsHardCap  = 4096
	maxStorageElementsHardCap = 16384
	maxFunctionDefsHardCap    = 4096
	defaultMaxCallDepth       = 64
	maxCallDepthHardCap       = 1024
	defaultLoopCallRepeat     = 65535
)

var (
	ErrInstructionBudgetExceeded = errors.New("truetype: instruction budget exceeded")
	ErrStackOverflow             = errors.New("truetype: stack overflow")
	ErrCallDepthExceeded         = errors.New("truetype: call depth exceeded")
	ErrLoopCallRepeatExceeded    = errors.New("truetype: loop call repeat count exceeded")
)

// Zone represents a TrueType zone (Twilight or Glyph).
type Zone struct {
	Points                 []api.Vector
	OriginalPoints         []api.Vector
	UnscaledOriginalPoints []api.Vector
	TouchedX               []bool
	TouchedY               []bool
	Contours               []int
	Tags                   []byte
}

// CallRecord stores the state to return to after a function call.
type CallRecord struct {
	ReturnIP   int
	ReturnCode []byte
	Repeat     int32
}

// GraphicsState contains standard TTF Graphics State variables.
type GraphicsState struct {
	AutoFlip              bool
	ControlValueCutIn     F26Dot6
	DeltaBase             int32
	DeltaShift            int32
	FreeVector            api.Vector
	ProjVector            api.Vector
	DualVector            api.Vector
	Loop                  int32
	MinimumDistance       F26Dot6
	RoundState            int32
	SingleWidthCutIn      F26Dot6
	SingleWidthValue      F26Dot6
	SuperRoundPeriod      int32
	SuperRoundPhase       int32
	SuperRoundThreshold   int32
	Compensations         [4]F26Dot6
	InstructControl       byte
	ScanControl           bool
	ScanType              int32
	BackwardCompatibility bool // ClearType/Infinality subpixel pooling hacks
}

// ExecutionEnv represents the VM state for the TrueType interpreter.
type ExecutionEnv struct {
	GS           *GraphicsState
	Stack        []int32
	StackTop     int
	IP           int
	Code         []byte
	CallStack    []CallRecord
	Storage      []int32
	CVT          []int32
	Functions    map[int32][]byte
	Instructions map[int32][]byte

	Zones [2]Zone
	ZP0   int
	ZP1   int
	ZP2   int

	RP0      int
	RP1      int
	RP2      int
	RefPoint api.Vector

	System api.FreetypeSystem

	PPEM           int
	XPPEM          int
	YPPEM          int
	PointSize      int32
	UnitsPerEm     uint16
	XScale         int32
	YScale         int32
	XRatio         int32
	YRatio         int32
	TTMetricsScale int32

	InterpreterVersion int32
	Rotated            bool
	Stretched          bool
	Variation          bool
	VariationCoords    []int16 // Normalized variation axis coordinates in F2Dot14 (-0x4000..0x4000)
	Grayscale          bool
	IsComposite        bool
	RenderMode         api.RenderMode

	InstructionBudget    int
	MaxCallDepth         int
	MaxLoopCallRepeat    int32
	DisallowFunctionDefs bool

	steps      int
	pendingErr error
	iupXCalled bool
	iupYCalled bool
}

const (
	defaultPoolCVTElements     = 4096
	defaultPoolStorageElements = 4096
	maxPooledTwilightPoints    = 4096
	maxPooledStorageElements   = 16384
	maxPooledCVTElements       = 16384
	maxPooledStackElements     = 16384
)

var contextPool = sync.Pool{
	New: func() interface{} {
		return &ExecutionEnv{
			GS:           &GraphicsState{},
			Stack:        make([]int32, defaultMaxStackElements),
			Storage:      make([]int32, defaultPoolStorageElements),
			CVT:          make([]int32, defaultPoolCVTElements),
			CallStack:    make([]CallRecord, 0, 128),
			Functions:    make(map[int32][]byte),
			Instructions: make(map[int32][]byte),
		}
	},
}

// NewContext returns a pooled ExecutionEnv or a new one.
func NewContext(sys api.FreetypeSystem) *ExecutionEnv {
	e := contextPool.Get().(*ExecutionEnv)
	e.Reset(sys)
	return e
}

// Free clears external references, drops oversized buffers, and returns the context to the pool.
func (e *ExecutionEnv) Free() {
	if e == nil {
		return
	}
	e.Code = nil
	e.Functions = nil
	e.Instructions = nil
	e.System = nil
	e.VariationCoords = nil
	e.DisallowFunctionDefs = false
	e.pendingErr = nil
	clear(e.CallStack[:cap(e.CallStack)])
	e.CallStack = e.CallStack[:0]
	e.Zones[1] = Zone{}

	if cap(e.Zones[0].Points) > maxPooledTwilightPoints {
		e.Zones[0] = Zone{}
	}
	if cap(e.Stack) > maxPooledStackElements {
		e.Stack = nil
	}
	if cap(e.Storage) > maxPooledStorageElements {
		e.Storage = nil
	}
	if cap(e.CVT) > maxPooledCVTElements {
		e.CVT = nil
	}
	contextPool.Put(e)
}

func resetGraphicsState(gs *GraphicsState) {
	gs.AutoFlip = true
	gs.ControlValueCutIn = 68
	gs.DeltaBase = 9
	gs.DeltaShift = 3
	gs.Loop = 1
	gs.MinimumDistance = 64
	gs.RoundState = 1
	gs.SingleWidthCutIn = 0
	gs.SingleWidthValue = 0
	gs.SuperRoundPeriod = 64
	gs.SuperRoundPhase = 0
	gs.SuperRoundThreshold = 0
	gs.Compensations = [4]F26Dot6{}
	gs.InstructControl = 0
	gs.ScanControl = false
	gs.ScanType = 0
	gs.BackwardCompatibility = false
	gs.ProjVector = api.Vector{X: 0x4000, Y: 0}
	gs.FreeVector = api.Vector{X: 0x4000, Y: 0}
	gs.DualVector = api.Vector{X: 0x4000, Y: 0}
}

// ResetRunState resets per-glyph runtime execution state while preserving
// allocated Stack, Storage, CVT, and Twilight Zone (Zones[0]) slices as well as
// configuration fields (System, metrics, Functions, Instructions, limits).
func (e *ExecutionEnv) ResetRunState() {
	if e == nil {
		return
	}
	if e.GS == nil {
		e.GS = &GraphicsState{}
	}
	resetGraphicsState(e.GS)
	if e.StackTop > 0 {
		top := e.StackTop
		if top > len(e.Stack) {
			top = len(e.Stack)
		}
		clear(e.Stack[:top])
	}
	e.StackTop = 0
	clear(e.CallStack[:cap(e.CallStack)])
	e.CallStack = e.CallStack[:0]
	e.Code = nil
	e.IP = 0
	e.steps = 0
	e.pendingErr = nil
	e.iupXCalled = false
	e.iupYCalled = false
	e.IsComposite = false
	e.ZP0 = 1
	e.ZP1 = 1
	e.ZP2 = 1
	e.RP0 = 0
	e.RP1 = 0
	e.RP2 = 0
	e.RefPoint = api.Vector{}
	e.Zones[1] = Zone{}
}

// Reset resets the ExecutionEnv to default values.
func (e *ExecutionEnv) Reset(sys api.FreetypeSystem) {
	if e.GS == nil {
		e.GS = &GraphicsState{}
	}
	resetGraphicsState(e.GS)

	e.StackTop = 0
	if cap(e.Stack) >= defaultMaxStackElements {
		e.Stack = e.Stack[:defaultMaxStackElements]
	} else {
		e.Stack = make([]int32, defaultMaxStackElements)
	}
	clear(e.Stack)

	if cap(e.Storage) >= defaultPoolStorageElements {
		e.Storage = e.Storage[:defaultPoolStorageElements]
	} else {
		e.Storage = make([]int32, defaultPoolStorageElements)
	}
	clear(e.Storage)

	if cap(e.CVT) >= defaultPoolCVTElements {
		e.CVT = e.CVT[:defaultPoolCVTElements]
	} else {
		e.CVT = make([]int32, defaultPoolCVTElements)
	}
	clear(e.CVT)

	e.Code = nil
	e.IP = 0
	clear(e.CallStack[:cap(e.CallStack)])
	e.CallStack = e.CallStack[:0]
	e.Functions = make(map[int32][]byte)
	e.Instructions = make(map[int32][]byte)
	e.InstructionBudget = defaultInstructionBudget
	e.MaxCallDepth = defaultMaxCallDepth
	e.MaxLoopCallRepeat = defaultLoopCallRepeat
	e.DisallowFunctionDefs = false
	e.UnitsPerEm = 0
	e.XPPEM = 0
	e.YPPEM = 0
	e.XScale = 1 << 16
	e.YScale = 1 << 16
	e.XRatio = 1 << 16
	e.YRatio = 1 << 16
	e.TTMetricsScale = 0
	e.InterpreterVersion = 35
	e.Rotated = false
	e.Stretched = false
	e.Variation = false
	e.VariationCoords = nil
	e.Grayscale = false
	e.IsComposite = false
	e.RenderMode = api.RenderModeNone
	e.steps = 0
	e.pendingErr = nil
	e.iupXCalled = false
	e.iupYCalled = false

	e.ZP0 = 1
	e.ZP1 = 1
	e.ZP2 = 1
	e.RP0 = 0
	e.RP1 = 0
	e.RP2 = 0
	e.System = sys
	e.Zones[1] = Zone{}

	// Clear Zone 0 (Twilight Zone)
	for i := range e.Zones[0].Points {
		e.Zones[0].Points[i] = api.Vector{}
		e.Zones[0].OriginalPoints[i] = api.Vector{}
		if i < len(e.Zones[0].UnscaledOriginalPoints) {
			e.Zones[0].UnscaledOriginalPoints[i] = api.Vector{}
		}
		e.Zones[0].TouchedX[i] = false
		e.Zones[0].TouchedY[i] = false
		if i < len(e.Zones[0].Tags) {
			e.Zones[0].Tags[i] = 0
		}
	}
}

// Prepare initializes the buffers and Twilight Zone based on the provided limits.
func (e *ExecutionEnv) Prepare(maxTwilightPoints, maxStorage, maxStack int, ppem int, pointSize int32) {
	e.PPEM = ppem
	e.PointSize = pointSize

	maxTwilightPoints = sanitizeBoundedSize(maxTwilightPoints, maxTwilightPointsHardCap)
	if maxTwilightPoints > cap(e.Zones[0].Points) ||
		maxTwilightPoints > cap(e.Zones[0].OriginalPoints) ||
		maxTwilightPoints > cap(e.Zones[0].UnscaledOriginalPoints) ||
		maxTwilightPoints > cap(e.Zones[0].TouchedX) ||
		maxTwilightPoints > cap(e.Zones[0].TouchedY) ||
		maxTwilightPoints > cap(e.Zones[0].Tags) {
		e.Zones[0].Points = make([]api.Vector, maxTwilightPoints)
		e.Zones[0].OriginalPoints = make([]api.Vector, maxTwilightPoints)
		e.Zones[0].UnscaledOriginalPoints = make([]api.Vector, maxTwilightPoints)
		e.Zones[0].TouchedX = make([]bool, maxTwilightPoints)
		e.Zones[0].TouchedY = make([]bool, maxTwilightPoints)
		e.Zones[0].Tags = make([]byte, maxTwilightPoints)
	} else {
		e.Zones[0].Points = e.Zones[0].Points[:maxTwilightPoints]
		e.Zones[0].OriginalPoints = e.Zones[0].OriginalPoints[:maxTwilightPoints]
		e.Zones[0].UnscaledOriginalPoints = e.Zones[0].UnscaledOriginalPoints[:maxTwilightPoints]
		e.Zones[0].TouchedX = e.Zones[0].TouchedX[:maxTwilightPoints]
		e.Zones[0].TouchedY = e.Zones[0].TouchedY[:maxTwilightPoints]
		e.Zones[0].Tags = e.Zones[0].Tags[:maxTwilightPoints]
		clear(e.Zones[0].Points)
		clear(e.Zones[0].OriginalPoints)
		clear(e.Zones[0].UnscaledOriginalPoints)
		clear(e.Zones[0].TouchedX)
		clear(e.Zones[0].TouchedY)
		clear(e.Zones[0].Tags)
	}

	maxStorage = sanitizeBoundedSize(maxStorage, maxStorageElementsHardCap)
	if maxStorage > cap(e.Storage) {
		e.Storage = make([]int32, maxStorage)
	} else {
		e.Storage = e.Storage[:maxStorage]
		clear(e.Storage)
	}

	stackLimit := sanitizeMaxStack(maxStack)
	if stackLimit > cap(e.Stack) {
		e.Stack = make([]int32, stackLimit)
	} else {
		e.Stack = e.Stack[:stackLimit]
		clear(e.Stack)
	}
	e.StackTop = 0
}

func sanitizeBoundedSize(n, hardCap int) int {
	if n < 0 {
		return 0
	}
	if n > hardCap {
		return hardCap
	}
	return n
}

func sanitizeMaxStack(maxStack int) int {
	if maxStack <= 0 || maxStack > maxStackElementsHardCap {
		return defaultMaxStackElements
	}
	return maxStack
}

func (e *ExecutionEnv) effectiveInstructionBudget() int {
	if e.InstructionBudget <= 0 {
		return defaultInstructionBudget
	}
	return e.InstructionBudget
}

func (e *ExecutionEnv) effectiveMaxCallDepth() int {
	if e.MaxCallDepth <= 0 || e.MaxCallDepth > maxCallDepthHardCap {
		return defaultMaxCallDepth
	}
	return e.MaxCallDepth
}

func (e *ExecutionEnv) effectiveMaxLoopCallRepeat() int32 {
	if e.MaxLoopCallRepeat <= 0 {
		return defaultLoopCallRepeat
	}
	return e.MaxLoopCallRepeat
}

func (e *ExecutionEnv) recordError(err error) error {
	if e.pendingErr == nil {
		e.pendingErr = err
	}
	return err
}

func (e *ExecutionEnv) consumeStep() error {
	e.steps++
	if e.steps > e.effectiveInstructionBudget() {
		return fmt.Errorf("%w: limit %d", ErrInstructionBudgetExceeded, e.effectiveInstructionBudget())
	}
	return nil
}

func (e *ExecutionEnv) consumeSteps(n int) error {
	if n <= 0 {
		return nil
	}
	budget := e.effectiveInstructionBudget()
	if n > budget || e.steps > budget-n {
		e.steps = budget + 1
		return fmt.Errorf("%w: limit %d", ErrInstructionBudgetExceeded, budget)
	}
	e.steps += n
	return nil
}

// StepsExecuted returns the number of instruction steps consumed by the most recent Run.
func (e *ExecutionEnv) StepsExecuted() int {
	if e == nil {
		return 0
	}
	return e.steps
}

// Run executes the bytecode until the end or an error occurs.
func (e *ExecutionEnv) Run() error {
	e.steps = 0
	e.pendingErr = nil
	for e.IP < len(e.Code) {
		if e.IP < 0 {
			return fmt.Errorf("instruction pointer out of bounds: %d", e.IP)
		}
		opcode := e.Code[e.IP]
		if err := e.consumeStep(); err != nil {
			return fmt.Errorf("error at IP %d (opcode 0x%02x): %w", e.IP, opcode, err)
		}
		startIP := e.IP
		if err := e.Step(opcode); err != nil {
			return fmt.Errorf("error at IP %d (opcode 0x%02x): %w", startIP, opcode, err)
		}
		if e.pendingErr != nil {
			return fmt.Errorf("error at IP %d (opcode 0x%02x): %w", startIP, opcode, e.pendingErr)
		}
		if e.IP < 0 || e.IP > len(e.Code) {
			return fmt.Errorf("error at IP %d (opcode 0x%02x): instruction pointer out of bounds: %d", startIP, opcode, e.IP)
		}
	}
	return nil
}
