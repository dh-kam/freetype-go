package math

import (
	"math"
	"testing"
)

func TestMulFix(t *testing.T) {
	engine := NewMathEngine()

	tests := []struct {
		a, b int32
		want int32
	}{
		{0, 0, 0},
		{1 << 16, 1 << 16, 1 << 16},
		{1 << 16, 2 << 16, 2 << 16},
		{0x8000, 0x8000, 0x4000}, // 0.5 * 0.5 = 0.25
		{-1 << 16, 1 << 16, -1 << 16},
		{-1 << 16, -1 << 16, 1 << 16},
		{0x10000, 0x08000, 0x08000}, // 1.0 * 0.5 = 0.5
		{0x10000, 0x08001, 0x08001},
		{0x08001, 0x08001, 0x04001},
	}

	for _, tt := range tests {
		got := engine.MulFix(tt.a, tt.b)
		if got != tt.want {
			t.Errorf("MulFix(%d, %d) = %d; want %d", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestDivFix(t *testing.T) {
	engine := NewMathEngine()

	tests := []struct {
		a, b int32
		want int32
	}{
		{0, 1 << 16, 0},
		{1 << 16, 1 << 16, 1 << 16},
		{2 << 16, 1 << 16, 2 << 16},
		{1 << 16, 2 << 16, 0x8000}, // 1.0 / 2.0 = 0.5
		{-1 << 16, 1 << 16, -1 << 16},
		{1 << 16, -1 << 16, -1 << 16},
		{-1 << 16, -1 << 16, 1 << 16},
		{1 << 16, 3 << 16, 21845}, // 1/3 in 16.16 is approx 0.33333 * 65536 = 21845.333... -> 21845
		{1 << 16, 2 << 16, 32768}, // 1/2 in 16.16 is 0.5 * 65536 = 32768
		{math.MinInt32, math.MinInt32, 1 << 16},
		{math.MinInt32, 1 << 16, -0x7FFFFFFF},
		{1 << 16, math.MinInt32, -2},
		{1, math.MinInt32, 0},
		{-0x40000000, -0x40000000, 1 << 16},
		{0x40000000, 1, 0x7FFFFFFF},
		{-0x40000000, 1, -0x7FFFFFFF},
		{1 << 16, 0, 0x7FFFFFFF},
		{-1 << 16, 0, -0x7FFFFFFF},
	}

	for _, tt := range tests {
		got := engine.DivFix(tt.a, tt.b)
		if got != tt.want {
			t.Errorf("DivFix(%d, %d) = %d; want %d", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestCosSin(t *testing.T) {
	engine := NewMathEngine()

	// Test 0 radians
	if got := engine.Cos(0); got != 1<<16 {
		t.Errorf("Cos(0) = %d; want %d", got, 1<<16)
	}
	if got := engine.Sin(0); got != 0 {
		t.Errorf("Sin(0) = %d; want 0", got)
	}

	// Test PI/2 radians (approx 1.570796 * 65536 = 102943.7... -> 102944)
	pi2 := int32(math.Round(math.Pi / 2 * 65536))
	if got := engine.Cos(pi2); got != 0 {
		// math.Cos(math.Pi/2) is extremely small, but let's see what we get
		if got > 1 || got < -1 {
			t.Errorf("Cos(PI/2) = %d; want approx 0", got)
		}
	}
	if got := engine.Sin(pi2); got != 1<<16 {
		t.Errorf("Sin(PI/2) = %d; want %d", got, 1<<16)
	}

	// Test PI radians
	pi := int32(math.Round(math.Pi * 65536))
	if got := engine.Cos(pi); got != -1<<16 {
		t.Errorf("Cos(PI) = %d; want %d", got, -1<<16)
	}
	if got := engine.Sin(pi); got > 1 || got < -1 {
		t.Errorf("Sin(PI) = %d; want approx 0", got)
	}
}

func TestMul26SymmetricRounding(t *testing.T) {
	tests := []struct {
		a, b int32
		want int32
	}{
		{0, 64, 0},
		{64, 64, 64},
		{1, 32, 1},   // +0.5 -> +1
		{-1, 32, -1}, // -0.5 -> -1 (symmetric away from zero, matching FT_MulDiv)
		{1, -32, -1}, // -0.5 -> -1
		{-1, -32, 1}, // +0.5 -> +1
		{3, 32, 2},   // +1.5 -> +2
		{-3, 32, -2}, // -1.5 -> -2
		{1, 31, 0},   // +31/64 -> 0
		{-1, 31, 0},  // -31/64 -> 0
		{-5, 96, -8}, // -480/64 = -7.5 -> -8
		{5, 96, 8},   // +480/64 = +7.5 -> +8
		{-100, 32, -50},
	}
	for _, tt := range tests {
		if got := Mul26(tt.a, tt.b); got != tt.want {
			t.Errorf("Mul26(%d, %d) = %d; want %d", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestDiv26TruncatesTowardZero(t *testing.T) {
	tests := []struct {
		a, b int32
		want int32
	}{
		{0, 64, 0},
		{64, 64, 64},
		{1, 3, 21},       // 64/3 = 21.333... -> 21
		{-1, 3, -21},     // -64/3 = -21.333... -> -21
		{2, 3, 42},       // 128/3 = 42.666... -> 42 (truncated toward zero, matching FT_MulDiv_No_Round)
		{-2, 3, -42},     // -128/3 = -42.666... -> -42
		{100, 3, 2133},   // 6400/3 = 2133.333... -> 2133
		{-100, 3, -2133}, // -6400/3 = -2133.333... -> -2133
		{1, 0, 0},
		{-1, 0, 0},
	}
	for _, tt := range tests {
		if got := Div26(tt.a, tt.b); got != tt.want {
			t.Errorf("Div26(%d, %d) = %d; want %d", tt.a, tt.b, got, tt.want)
		}
	}
	// Overflow saturation checks.
	if got := Div26(math.MaxInt32, 1); got != math.MaxInt32 {
		t.Errorf("Div26(MaxInt32, 1) = %d; want MaxInt32", got)
	}
	if got := Div26(math.MinInt32, 1); got != math.MinInt32 {
		t.Errorf("Div26(MinInt32, 1) = %d; want MinInt32", got)
	}
	if got := Div26(math.MinInt32, -1); got != math.MaxInt32 {
		t.Errorf("Div26(MinInt32, -1) = %d; want MaxInt32", got)
	}
}
