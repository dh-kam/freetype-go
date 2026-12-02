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
