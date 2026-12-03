package type1

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"

	"github.com/dh-kam/freetype-go/api"
)

func TestType1Face_ConcurrentOperationsSafe(t *testing.T) {
	data := testType1FacePFA()
	driver := NewLoader(nil)
	face, err := driver.LoadFace(type1TestStream{data: data})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		px := 16 + g*4
		go func(size int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				if err := face.SetPixelSizes(size, size); err != nil {
					errs <- err
					return
				}
				if _, err := face.LoadGlyph(1, api.LoadDefault); err != nil {
					errs <- err
					return
				}
				if _, _, err := face.GetGlyphMetrics(1); err != nil {
					errs <- err
					return
				}
			}
		}(px)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Type1 Face error: %v", err)
	}
}

func TestReadPSToken_TrailingBackslashAndFuzzParseFontCrashNoPanic(t *testing.T) {
	// Direct trailing backslash in PostScript string literal previously caused slice out-of-bounds panic.
	tok, start, end, ok := readPSToken([]byte(`(abc\`), 0)
	if !ok || start != 0 || end != 5 || tok != `(abc\` {
		t.Fatalf("readPSToken trailing backslash = (%q, %d, %d, %v), want (%q, 0, 5, true)", tok, start, end, ok, `(abc\`)
	}

	// Live fuzz reproducer from FuzzParseFont that previously panicked with slice bounds out of range [:53] with capacity 52.
	fuzzInput := []byte("eexec d803371aec262a13a99e893c011235c0d3b9cc0da0cdd0x0c36e\n000")
	_, _ = ParseFont(fuzzInput)
}

func TestParseFont_RejectsHugeSubrsCountAndIndex(t *testing.T) {
	t.Run("huge_declared_count", func(t *testing.T) {
		private := []byte("/Private 8 dict dup begin\n/lenIV 4 def\n/Subrs 200000000 array\n/CharStrings 1 dict dup begin\nend\nend\n")
		if _, err := parseType1Subrs(private, 4); err == nil {
			t.Fatal("expected parseType1Subrs to reject /Subrs 200000000")
		}
	})

	t.Run("huge_subr_index", func(t *testing.T) {
		subrData := encryptedTestCharString([]byte{11}, 4) // return
		private := []byte(fmt.Sprintf("/Private 8 dict dup begin\n/lenIV 4 def\n/Subrs 1 array\ndup 200000000 %d RD ", len(subrData)))
		private = append(private, subrData...)
		private = append(private, []byte(" NP\n/CharStrings 1 dict dup begin\nend\nend\n")...)
		if _, err := parseType1Subrs(private, 4); err == nil {
			t.Fatal("expected parseType1Subrs to reject subr index 200000000")
		}
	})
}

func TestDecodePFB_HighBitLengthRejected(t *testing.T) {
	// On 32-bit platforms, 0xFFFFFFFF and 0xFFFFFFFA previously wrapped negative when decoded as int.
	for _, length := range []uint32{0xFFFFFFFF, 0xFFFFFFFA, 0x80000000} {
		pfb := []byte{
			0x80, 0x01,
			byte(length), byte(length >> 8), byte(length >> 16), byte(length >> 24),
			'a', 'b', 'c', 'd',
		}
		if _, err := DecodePFB(pfb); err == nil {
			t.Fatalf("expected DecodePFB to reject high-bit length 0x%08x", length)
		}
	}
}

func TestLexerAndParseFont_ScientificNotationFontMatrix(t *testing.T) {
	for _, valid := range []string{"1e-3", "1.5E-4", ".5e+2", "-2.5E3", "0.001", "+42"} {
		if !isNumber(valid) {
			t.Fatalf("isNumber(%q) = false, want true", valid)
		}
	}
	for _, invalid := range []string{"", "e3", "1e", "1e-", "1e+", "1.2.3", "1e2.5", "eexec", "def"} {
		if isNumber(invalid) {
			t.Fatalf("isNumber(%q) = true, want false", invalid)
		}
	}

	// Verify ParseFont parses /FontMatrix with scientific notation (as emitted by PDF/Ghostscript).
	pfa := testType1FacePFA()
	replaced := bytes.Replace(pfa, []byte("[0.001 0 0 0.001 0 0]"), []byte("[1e-3 0 0 1.5E-4 0 0]"), 1)
	if bytes.Equal(pfa, replaced) {
		t.Fatal("test setup failed: FontMatrix not replaced")
	}
	font, err := ParseFont(replaced)
	if err != nil {
		t.Fatalf("ParseFont with scientific FontMatrix failed: %v", err)
	}
	if math.Abs(font.FontMatrix[0]-1e-3) > 1e-12 || math.Abs(font.FontMatrix[3]-1.5e-4) > 1e-12 {
		t.Fatalf("FontMatrix = %v, want [1e-3 0 0 1.5e-4 0 0]", font.FontMatrix)
	}
}

func TestDecodeCharString_BlocksSubroutineBillionLaughsAndOutlinePointBomb(t *testing.T) {
	t.Run("subroutine_billion_laughs", func(t *testing.T) {
		// 10-level subroutine DAG: subr[i] calls subr[i+1] 8 times -> 8^9 = 134M calls within nesting cap 10.
		subrs := make([][]byte, 10)
		for i := 0; i < 9; i++ {
			var body []byte
			for k := 0; k < 8; k++ {
				body = append(body, byte(139+i+1), 10) // push i+1, callsubr
			}
			body = append(body, 11) // return
			subrs[i] = body
		}
		subrs[9] = []byte{139, 139, 21, 11} // 0 0 rmoveto, return
		top := []byte{139, 10, 14}          // 0 callsubr, endchar

		_, err := DecodeCharString(top, subrs)
		if err == nil {
			t.Fatal("expected Type 1 subroutine billion-laughs bomb to fail")
		}
		if !strings.Contains(err.Error(), "budget") && !strings.Contains(err.Error(), "limit") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("outline_point_cap", func(t *testing.T) {
		// Each rrcurveto adds 3 outline points per instruction, hitting outline point cap (or step cap).
		// Use subr 0 containing 20 pairs of rlineto args + rlineto (adds 10 points in 21 steps) called repeatedly.
		var subr []byte
		for j := 0; j < 10; j++ {
			subr = append(subr, 140, 140) // dx=1, dy=1
		}
		subr = append(subr, 5, 11) // rlineto (consumes all 20 operands -> 10 points), return

		// Call subr 0 repeatedly via a 2-level fanout so steps stay modest while points grow.
		var caller []byte
		for j := 0; j < 100; j++ {
			caller = append(caller, 139, 10) // 0 callsubr
		}
		caller = append(caller, 11) // return

		var top []byte
		top = append(top, 139, 139, 21) // 0 0 rmoveto
		for j := 0; j < 100; j++ {
			top = append(top, 140, 10) // 1 callsubr
		}
		top = append(top, 14) // endchar

		_, err := DecodeCharString(top, [][]byte{subr, caller})
		if err == nil {
			t.Fatal("expected oversized Type 1 charstring to exceed budget/point limit")
		}
	})
}

func TestFace_RejectsNestedSEACDAG(t *testing.T) {
	// Construct a nested SEAC chain: C (67) -> SEAC(B, B), B (66) -> SEAC(A, A), A (65) -> simple square.
	// Depth > 1 must be rejected immediately to prevent exponential 2^N SEAC DAG blowup.
	notdef := encryptedTestCharString(t1prog(t1nums(0, 500), t1ops(13, 14)), 4)
	glyphA := encryptedTestCharString(t1prog(
		t1nums(0, 500), t1ops(13),
		t1nums(0, 0), t1ops(21),
		t1nums(10, 0, 0, 10), t1ops(5),
		t1ops(9, 14),
	), 4)
	glyphB := encryptedTestCharString(t1prog(
		t1nums(0, 500), t1ops(13),
		t1nums(0, 10, 0, 65, 65), t1ops(12, 6), // seac(A, A)
		t1ops(14),
	), 4)
	glyphC := encryptedTestCharString(t1prog(
		t1nums(0, 500), t1ops(13),
		t1nums(0, 10, 0, 66, 66), t1ops(12, 6), // seac(B, B) -> depth 2!
		t1ops(14),
	), 4)

	private := []byte("/Private 8 dict dup begin\n/lenIV 4 def\n/CharStrings 4 dict dup begin\n")
	private = appendType1SEACCharString(private, ".notdef", notdef)
	private = appendType1SEACCharString(private, "A", glyphA)
	private = appendType1SEACCharString(private, "B", glyphB)
	private = appendType1SEACCharString(private, "C", glyphC)
	private = append(private, []byte("end\nend\n")...)

	pfa := []byte("%!PS-AdobeFont-1.0: SEACDAG 1.0\n/FontName /SEACDAG def\n/FontMatrix [0.001 0 0 0.001 0 0] readonly def\n/Encoding StandardEncoding def\ncurrentfile eexec\n")
	pfa = append(pfa, []byte(hex.EncodeToString(encryptedEexecForTest(private)))...)
	pfa = append(pfa, []byte("\n0000000000000000\ncleartomark\n")...)

	loaded, err := NewLoader(nil).LoadFace(type1TestStream{data: pfa})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face := loaded.(*Face)

	// Depth-1 SEAC (B -> A + A) must still succeed.
	gidB, ok := face.GetGlyphIndexByName("B")
	if !ok {
		t.Fatal("missing glyph B")
	}
	if _, err := face.LoadGlyph(gidB, api.LoadNoScale); err != nil {
		t.Fatalf("depth-1 SEAC glyph B unexpectedly failed: %v", err)
	}

	// Depth-2 SEAC (C -> B + B -> A + A) must be rejected.
	gidC, ok := face.GetGlyphIndexByName("C")
	if !ok {
		t.Fatal("missing glyph C")
	}
	if _, err := face.LoadGlyph(gidC, api.LoadNoScale); err == nil {
		t.Fatal("expected nested depth-2 SEAC glyph C to fail")
	}
}

func TestFace_GetUnitsPerEmConcurrentRaceSafe(t *testing.T) {
	loaded, err := NewLoader(nil).LoadFace(type1TestStream{data: testMultipleMastersTwoAxisPFA()})
	if err != nil {
		t.Fatalf("LoadFace MM failed: %v", err)
	}
	face := loaded.(*Face)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			if i%2 == 0 {
				_ = face.SetWeightVector([]float64{1, 0, 0, 0})
			} else {
				_ = face.SetWeightVector([]float64{0, 0, 0, 1})
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			if upem := face.GetUnitsPerEm(); upem == 0 {
				t.Errorf("GetUnitsPerEm returned 0")
				return
			}
		}
	}()
	wg.Wait()
}
