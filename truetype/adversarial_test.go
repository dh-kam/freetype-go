package truetype

import (
	"bytes"
	"errors"
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

func TestExecutionContext_FreeClearsReferencesAndResetZeroesState(t *testing.T) {
	sys := core.NewSystem()
	ctx := NewContext(sys)
	ctx.Code = []byte{0x00}
	ctx.Functions[1] = []byte{0x2C}
	ctx.Instructions[0x89] = []byte{0x2D}
	ctx.Storage[0] = 999
	ctx.CVT = append(ctx.CVT, 1234)
	ctx.Zones[1].Points = []api.Vector{{X: 64, Y: 64}}
	ctx.VariationCoords = []int16{0x4000}

	ctx.Free()
	if ctx.Code != nil || ctx.System != nil || ctx.VariationCoords != nil {
		t.Fatal("expected Free() to nil Code, System, and VariationCoords references")
	}
	if len(ctx.Functions) != 0 || len(ctx.Instructions) != 0 {
		t.Fatal("expected Free() to clear Functions and Instructions maps")
	}
	if ctx.Zones[1].Points != nil {
		t.Fatal("expected Free() to release glyph zone slice references")
	}

	ctx2 := NewContext(sys)
	defer ctx2.Free()
	for i, v := range ctx2.Storage {
		if v != 0 {
			t.Fatalf("pooled Storage[%d] = %d, want 0", i, v)
		}
	}
}

func makeTestZone(n int) Zone {
	pts := make([]api.Vector, n)
	orig := make([]api.Vector, n)
	for i := 0; i < n; i++ {
		pts[i] = api.Vector{X: int32(i * 64), Y: int32(i * 64)}
		orig[i] = pts[i]
	}
	return Zone{
		Points:         pts,
		OriginalPoints: orig,
		TouchedX:       make([]bool, n),
		TouchedY:       make([]bool, n),
		Contours:       []int{n - 1},
		Tags:           make([]byte, n),
	}
}

func TestInstructionBudgetChargedInInternalLoops(t *testing.T) {
	sys := core.NewSystem()

	t.Run("IUP", func(t *testing.T) {
		ctx := NewContext(sys)
		defer ctx.Free()
		ctx.InstructionBudget = 50
		ctx.Zones[1] = makeTestZone(200)
		ctx.Zones[1].TouchedY[0] = true
		ctx.Code = []byte{0x30} // IUP[y] over 200 points > budget 50
		if err := ctx.Run(); !errors.Is(err, ErrInstructionBudgetExceeded) {
			t.Fatalf("IUP error = %v, want ErrInstructionBudgetExceeded", err)
		}
	})

	t.Run("SHZ", func(t *testing.T) {
		ctx := NewContext(sys)
		defer ctx.Free()
		ctx.InstructionBudget = 50
		ctx.Zones[1] = makeTestZone(200)
		ctx.Code = []byte{0xB0, 0x01, 0x36} // PUSHB 1, SHZ[0] over 200 points > budget 50
		if err := ctx.Run(); !errors.Is(err, ErrInstructionBudgetExceeded) {
			t.Fatalf("SHZ error = %v, want ErrInstructionBudgetExceeded", err)
		}
	})

	t.Run("SHC", func(t *testing.T) {
		ctx := NewContext(sys)
		defer ctx.Free()
		ctx.InstructionBudget = 50
		ctx.Zones[1] = makeTestZone(200)
		ctx.Code = []byte{0xB0, 0x00, 0x34} // PUSHB 0, SHC[0] over 200 points > budget 50
		if err := ctx.Run(); !errors.Is(err, ErrInstructionBudgetExceeded) {
			t.Fatalf("SHC error = %v, want ErrInstructionBudgetExceeded", err)
		}
	})

	t.Run("FLIPRGON", func(t *testing.T) {
		ctx := NewContext(sys)
		defer ctx.Free()
		ctx.InstructionBudget = 50
		ctx.Zones[1] = makeTestZone(200)
		ctx.Code = []byte{0xB1, 0x00, 0xC7, 0x81} // PUSHB 0 199, FLIPRGON > budget 50
		if err := ctx.Run(); !errors.Is(err, ErrInstructionBudgetExceeded) {
			t.Fatalf("FLIPRGON error = %v, want ErrInstructionBudgetExceeded", err)
		}
	})

	t.Run("SLOOP_SHP", func(t *testing.T) {
		ctx := NewContext(sys)
		defer ctx.Free()
		ctx.InstructionBudget = 50
		ctx.Zones[1] = makeTestZone(10)
		for i := 0; i < 60; i++ {
			ctx.Stack[i] = 0
		}
		ctx.StackTop = 60
		ctx.Code = []byte{0xB0, 60, 0x17, 0x32} // PUSHB 60, SLOOP, SHP[0] > budget 50
		if err := ctx.Run(); !errors.Is(err, ErrInstructionBudgetExceeded) {
			t.Fatalf("SLOOP+SHP error = %v, want ErrInstructionBudgetExceeded", err)
		}
	})

	t.Run("skip_IF", func(t *testing.T) {
		ctx := NewContext(sys)
		defer ctx.Free()
		ctx.InstructionBudget = 50
		code := append([]byte{0xB0, 0x00, 0x58}, bytes.Repeat([]byte{0x18}, 100)...) // PUSHB 0, IF, 100x RTG, EIF
		code = append(code, 0x59)
		ctx.Code = code
		if err := ctx.Run(); !errors.Is(err, ErrInstructionBudgetExceeded) {
			t.Fatalf("skip IF error = %v, want ErrInstructionBudgetExceeded", err)
		}
	})

	t.Run("FDEF_body_scan", func(t *testing.T) {
		ctx := NewContext(sys)
		defer ctx.Free()
		ctx.InstructionBudget = 50
		code := append([]byte{0xB0, 0x00, 0x2C}, bytes.Repeat([]byte{0x18}, 100)...) // PUSHB 0, FDEF, 100x RTG, ENDF
		code = append(code, 0x2D)
		ctx.Code = code
		if err := ctx.Run(); !errors.Is(err, ErrInstructionBudgetExceeded) {
			t.Fatalf("FDEF scan error = %v, want ErrInstructionBudgetExceeded", err)
		}
	})

	t.Run("IDEF_body_scan", func(t *testing.T) {
		ctx := NewContext(sys)
		defer ctx.Free()
		ctx.InstructionBudget = 50
		code := append([]byte{0xB0, 0x28, 0x89}, bytes.Repeat([]byte{0x18}, 100)...) // PUSHB 0x28, IDEF, 100x RTG, ENDF
		code = append(code, 0x2D)
		ctx.Code = code
		if err := ctx.Run(); !errors.Is(err, ErrInstructionBudgetExceeded) {
			t.Fatalf("IDEF scan error = %v, want ErrInstructionBudgetExceeded", err)
		}
	})
}

func TestVariableFontOpcodes_GETVARIATION_And_GETDATA(t *testing.T) {
	sys := core.NewSystem()

	t.Run("GETVARIATION_pushes_F2Dot14_coords", func(t *testing.T) {
		ctx := NewContext(sys)
		defer ctx.Free()
		ctx.Variation = true
		ctx.VariationCoords = []int16{0x4000, -0x2000, 0}
		ctx.Code = []byte{0x91} // GETVARIATION
		if err := ctx.Run(); err != nil {
			t.Fatalf("GETVARIATION failed: %v", err)
		}
		if ctx.StackTop != 3 {
			t.Fatalf("StackTop = %d, want 3", ctx.StackTop)
		}
		want := []int32{0x4000, -0x2000, 0}
		for i, w := range want {
			if ctx.Stack[i] != w {
				t.Fatalf("Stack[%d] = %d, want %d", i, ctx.Stack[i], w)
			}
		}
	})

	t.Run("GETVARIATION_zero_axes_when_variation_enabled", func(t *testing.T) {
		ctx := NewContext(sys)
		defer ctx.Free()
		ctx.Variation = true
		ctx.Code = []byte{0x91} // GETVARIATION
		if err := ctx.Run(); err != nil {
			t.Fatalf("GETVARIATION with 0 axes failed: %v", err)
		}
		if ctx.StackTop != 0 {
			t.Fatalf("StackTop = %d, want 0", ctx.StackTop)
		}
	})

	t.Run("GETDATA_pushes_17", func(t *testing.T) {
		ctx := NewContext(sys)
		defer ctx.Free()
		ctx.Code = []byte{0x92} // GETDATA
		if err := ctx.Run(); err != nil {
			t.Fatalf("GETDATA failed: %v", err)
		}
		if ctx.StackTop != 1 || ctx.Stack[0] != 17 {
			t.Fatalf("GETDATA stack = %v (top=%d), want [17]", ctx.Stack[:ctx.StackTop], ctx.StackTop)
		}
	})
}

func TestPrepare_ClampsNegativeAndOversizedLimits(t *testing.T) {
	sys := core.NewSystem()
	ctx := NewContext(sys)
	defer ctx.Free()

	ctx.Prepare(-10, -5, -1, 16, 16)
	if len(ctx.Zones[0].Points) != 0 || len(ctx.Storage) != 0 {
		t.Fatalf("negative Prepare limits not clamped: twilight=%d storage=%d", len(ctx.Zones[0].Points), len(ctx.Storage))
	}

	ctx.Prepare(65535, 65535, 32, 16, 16)
	if len(ctx.Zones[0].Points) > maxTwilightPointsHardCap {
		t.Fatalf("twilight points = %d, want <= %d", len(ctx.Zones[0].Points), maxTwilightPointsHardCap)
	}
	if len(ctx.Storage) > maxStorageElementsHardCap {
		t.Fatalf("storage = %d, want <= %d", len(ctx.Storage), maxStorageElementsHardCap)
	}
}

func TestDisallowFunctionDefs_BlocksFDEFAndIDEF(t *testing.T) {
	sys := core.NewSystem()
	for _, tc := range []struct {
		name string
		code []byte
	}{
		{"FDEF", []byte{0xB0, 0x01, 0x2C, 0x2D}},
		{"IDEF", []byte{0xB0, 0x28, 0x89, 0x2D}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := NewContext(sys)
			defer ctx.Free()
			ctx.DisallowFunctionDefs = true
			ctx.Code = tc.code
			if err := ctx.Run(); err == nil {
				t.Fatalf("expected %s to fail when DisallowFunctionDefs is true", tc.name)
			}
		})
	}
}

func TestStep_PropagatesPendingStackOverflow(t *testing.T) {
	sys := core.NewSystem()
	ctx := NewContext(sys)
	defer ctx.Free()
	ctx.Prepare(0, 0, 1, 16, 16)
	ctx.Stack[0] = 42
	ctx.StackTop = 1
	ctx.Code = []byte{0x20} // DUP on full 1-element stack -> stack overflow
	ctx.IP = 0
	if err := ctx.Step(0x20); !errors.Is(err, ErrStackOverflow) {
		t.Fatalf("Step(DUP) err = %v, want ErrStackOverflow", err)
	}
}
