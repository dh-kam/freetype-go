//go:build cgo && freetype_harness

package harness

/*
#cgo pkg-config: freetype2
#include <ft2build.h>
#include FT_FREETYPE_H
*/
import "C"
import (
	"github.com/dh-kam/freetype-go/math"
)

// CompareMulFix compares the Go implementation of MulFix with the C implementation.
func CompareMulFix(a, b int32) (goRes, cRes int32, equal bool) {
	engine := math.NewMathEngine()
	goRes = engine.MulFix(a, b)
	cRes = int32(C.FT_MulFix(C.long(a), C.long(b)))
	equal = (goRes == cRes)
	return
}

// CompareDivFix compares the Go implementation of DivFix with the C implementation.
// On 64-bit platforms C FreeType's FT_DivFix returns a 64-bit FT_Long without
// clamping to 32-bit bounds (except division by zero -> ±0x7FFFFFFF), whereas
// Go's int32 DivFix saturates out-of-range results to ±0x7FFFFFFF. Clamp the
// 64-bit C result to [-0x7FFFFFFF, 0x7FFFFFFF] so parity is checked without
// modulo-2^32 truncation artifacts.
func CompareDivFix(a, b int32) (goRes, cRes int32, equal bool) {
	engine := math.NewMathEngine()
	goRes = engine.DivFix(a, b)
	cLong := int64(C.FT_DivFix(C.long(a), C.long(b)))
	switch {
	case cLong > 0x7FFFFFFF:
		cRes = 0x7FFFFFFF
	case cLong < -0x7FFFFFFF:
		cRes = -0x7FFFFFFF
	default:
		cRes = int32(cLong)
	}
	equal = (goRes == cRes)
	return
}
