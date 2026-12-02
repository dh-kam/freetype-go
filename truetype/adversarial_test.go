package truetype

import (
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

	ctx.Free()
	if ctx.Code != nil || ctx.System != nil {
		t.Fatal("expected Free() to nil Code and System references")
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
