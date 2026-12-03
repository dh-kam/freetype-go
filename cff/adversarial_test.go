package cff

import (
	"strings"
	"testing"
)

func TestDecodeCharString_BlocksSubroutineBomb(t *testing.T) {
	// 10 local subroutines (bias = 107 for count < 1240).
	// Each subroutine i (0..8) calls subroutine i+1 eight times (8^9 > 134,000,000 calls),
	// staying within the 10-level recursion limit while attempting exponential CPU blowup.
	subrs := make([][]byte, 10)
	for i := 0; i < 9; i++ {
		var body []byte
		target := csNumber((i + 1) - 107)
		for k := 0; k < 8; k++ {
			body = append(body, target, 10) // callsubr
		}
		body = append(body, 11) // return
		subrs[i] = body
	}
	subrs[9] = []byte{csNumber(1), csNumber(1), 21, 11} // rmoveto, return

	localSubrs := testIndex(subrs...)
	topLevel := []byte{csNumber(0 - 107), 10, 14} // callsubr 0, endchar

	_, err := DecodeCharString(topLevel, nil, localSubrs, nil)
	if err == nil {
		t.Fatal("expected subroutine bomb to exceed instruction budget, got nil error")
	}
	if !strings.Contains(err.Error(), "budget") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestParseDict_BlendSignedIntOverflowRejected(t *testing.T) {
	// Push n = 4611686018427387904 (1<<62, exact float64) via BCD float so n + n*k wraps negative in int64!
	// BCD encoding for "4611686018427387904":
	bcd := []byte{
		30, // real number (BCD)
		0x46, 0x11, 0x68, 0x60, 0x18, 0x42, 0x73, 0x87, 0x90, 0x4f,
		23, // blend
		10, // StdHW
	}
	vs := &VariationStore{
		ItemVariationRegionCounts: []uint16{1},
	}

	if _, err := parseDict(bcd, vs, nil); err == nil {
		t.Fatal("expected parseDict blend with signed-int-overflowing n to fail")
	}

	// Also reject n = 0
	zeroBlend := []byte{139, 23, 10} // 0 blend StdHW
	if _, err := parseDict(zeroBlend, vs, nil); err == nil {
		t.Fatal("expected parseDict blend with n=0 to fail")
	}
}

func TestDecodeCharString_BlendSignedIntOverflowRejected(t *testing.T) {
	// Construct a charstring that computes n = 1<<62 (exact float64) using mul, then invokes blend (16)
	// with k = 1 region so n + n*k overflows signed int64 to MinInt64!
	// Push 32768 (1<<15), square it twice -> 1<<60, multiply by 4 -> 1<<62.
	var cs []byte
	pushFixed16 := func(v int16) {
		cs = append(cs, 255, byte(uint16(v)>>8), byte(v), 0, 0)
	}
	pushFixed16(1 << 14) // 16384
	cs = append(cs, 12, 27) // dup -> 16384, 16384
	cs = append(cs, 12, 24) // mul -> 1<<28
	cs = append(cs, 12, 27) // dup -> 1<<28, 1<<28
	cs = append(cs, 12, 24) // mul -> 1<<56
	pushFixed16(64)         // 1<<6
	cs = append(cs, 12, 24) // mul -> 1<<62
	cs = append(cs, 16, 14) // blend, endchar

	if _, err := DecodeCharString(cs, nil, nil, []float64{1.0}); err == nil {
		t.Fatal("expected DecodeCharString blend with signed-int-overflowing n to fail")
	}

	// Also reject n = 0
	if _, err := DecodeCharString([]byte{139, 16, 14}, nil, nil, []float64{1.0}); err == nil {
		t.Fatal("expected DecodeCharString blend with n=0 to fail")
	}
}
