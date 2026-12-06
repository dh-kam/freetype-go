package type1

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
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

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = ' '
	}
	return len(p), nil
}

func TestCompanionMetrics_SizeBoundsStemValidationAndSymlinkRejection(t *testing.T) {
	t.Run("oversized_afm_and_pfm_readers", func(t *testing.T) {
		if _, err := ReadAFM(io.LimitReader(zeroReader{}, maxAFMBytes+10)); err == nil {
			t.Fatal("expected oversized AFM reader to fail")
		}
		if _, err := ReadPFM(io.LimitReader(zeroReader{}, maxPFMBytes+10)); err == nil {
			t.Fatal("expected oversized PFM reader to fail")
		}
	})

	t.Run("empty_stem_rejected", func(t *testing.T) {
		dir := t.TempDir()
		for _, bad := range []string{"", ".pfb", filepath.Join(dir, ".pfb"), dir + string(os.PathSeparator), ".."} {
			if _, _, err := DiscoverCompanionMetricsFiles(bad); err == nil {
				t.Fatalf("expected DiscoverCompanionMetricsFiles(%q) to fail", bad)
			}
			if _, err := ReadCompanionMetricsForFont(bad, [256]string{}); err == nil {
				t.Fatalf("expected ReadCompanionMetricsForFont(%q) to fail", bad)
			}
		}
	})

	t.Run("symlink_escape_ignored", func(t *testing.T) {
		fontDir := t.TempDir()
		outsideDir := t.TempDir()
		secretAFM := filepath.Join(outsideDir, "secret.afm")
		if err := os.WriteFile(secretAFM, []byte("StartFontMetrics 4.1\nFontName Secret\nEndFontMetrics\n"), 0o600); err != nil {
			t.Fatalf("WriteFile secret AFM failed: %v", err)
		}
		fontPath := filepath.Join(fontDir, "Demo.pfb")
		if err := os.WriteFile(fontPath, []byte("font"), 0o600); err != nil {
			t.Fatalf("WriteFile font failed: %v", err)
		}
		symlinkAFM := filepath.Join(fontDir, "Demo.afm")
		if err := os.Symlink(secretAFM, symlinkAFM); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}

		gotAFM, gotPFM, err := DiscoverCompanionMetricsFiles(fontPath)
		if err != nil {
			t.Fatalf("DiscoverCompanionMetricsFiles failed: %v", err)
		}
		if gotAFM != "" || gotPFM != "" {
			t.Fatalf("expected symlinked companion to be ignored, got afm=%q pfm=%q", gotAFM, gotPFM)
		}

		metrics, err := ReadCompanionMetricsForFont(fontPath, [256]string{})
		if err != nil {
			t.Fatalf("ReadCompanionMetricsForFont failed: %v", err)
		}
		if metrics.AFM != nil || metrics.PFM != nil {
			t.Fatalf("expected symlinked companion metrics not to be loaded, got %+v", metrics)
		}
	})

	t.Run("explicit_non_regular_file_rejected", func(t *testing.T) {
		dir := t.TempDir()
		if _, err := ReadCompanionMetricsFiles(dir, "", [256]string{}); err == nil {
			t.Fatal("expected directory path to fail ReadCompanionMetricsFiles")
		}
	})
}

func TestType1_HintCapsAndBinarySearchMap(t *testing.T) {
	t.Run("private_hint_array_caps", func(t *testing.T) {
		// 16 BlueValues (>14), 12 OtherBlues (>10), 14 StemSnapH (>12) must be rejected.
		priv := []byte(`
/BlueValues [0 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15] def
/OtherBlues [0 1 2 3 4 5 6 7 8 9 10 11] def
/StemSnapH [1 2 3 4 5 6 7 8 9 10 11 12 13 14] def
/StemSnapV [10 20] def
`)
		font := &Font{}
		parseType1PrivateHints(priv, font)
		if font.BlueValues != nil {
			t.Fatalf("expected oversized BlueValues to be rejected, got len=%d", len(font.BlueValues))
		}
		if font.OtherBlues != nil {
			t.Fatalf("expected oversized OtherBlues to be rejected, got len=%d", len(font.OtherBlues))
		}
		if font.StemSnapH != nil {
			t.Fatalf("expected oversized StemSnapH to be rejected, got len=%d", len(font.StemSnapH))
		}
		if len(font.StemSnapV) != 2 {
			t.Fatalf("valid StemSnapV len = %d, want 2", len(font.StemSnapV))
		}
	})

	t.Run("charstring_stem_per_group_cap", func(t *testing.T) {
		var cs []byte
		for i := 0; i < maxType1StemsPerGroup+1; i++ {
			cs = append(cs, t1nums(i*10, 4)...)
			cs = append(cs, 1) // hstem
		}
		cs = append(cs, 14) // endchar
		if _, err := DecodeCharString(cs, nil); err == nil {
			t.Fatal("expected >96 stems in a single hint group to fail")
		}
	})

	t.Run("charstring_hint_group_cap", func(t *testing.T) {
		var cs []byte
		// Initial group + 256 hint replacements -> 257 groups > 256
		cs = append(cs, t1nums(0, 10)...)
		cs = append(cs, 1) // hstem (group 0)
		for i := 0; i < maxType1HintGroups; i++ {
			// 0 1 3 callothersubr pop (hint replacement), then hstem
			cs = append(cs, t1nums(0, 1, 3)...)
			cs = append(cs, 12, 16, 12, 17) // callothersubr, pop
			// pop pushes 0 on stack, push width 10 and emit hstem
			cs = append(cs, t1nums(10)...)
			cs = append(cs, 1)
		}
		cs = append(cs, 14)
		if _, err := DecodeCharString(cs, nil); err == nil {
			t.Fatal("expected >256 hint groups to fail")
		}
	})

	t.Run("hint_map_binary_search_monotonic", func(t *testing.T) {
		stems := make([]CharStringStemHint, 0, 20)
		// Insert out of order to exercise binary search + in-order insertion.
		for _, pos := range []float64{300, 100, 500, 200, 400, 50} {
			stems = append(stems, CharStringStemHint{
				Orientation: CharStringStemHorizontal,
				Position:    pos,
				Width:       20,
			})
		}
		blues := newType1BlueZones([]float64{0, 20, 500, 520}, nil, nil, nil, defaultType1BlueScale, defaultType1BlueShift, defaultType1BlueFuzz, 1024)
		hm := buildType1HintMap(stems, blues, 1024, nil)
		if len(hm.edges) != 12 {
			t.Fatalf("edge count = %d, want 12", len(hm.edges))
		}
		for i := 1; i < len(hm.edges); i++ {
			if hm.edges[i].cs <= hm.edges[i-1].cs {
				t.Fatalf("edges not strictly sorted at %d: %v", i, hm.edges)
			}
		}
		// Spot-check mapping at exact edge and midpoints.
		for _, e := range hm.edges {
			if got := hm.mapY(e.cs, 1024); got != e.ds {
				t.Fatalf("mapY(%d) = %d, want %d", e.cs, got, e.ds)
			}
		}
	})
}

func TestMultipleMasters_ExactMatchClearsPreviousWeightsAndRejectsOverflow(t *testing.T) {
	// Non-hypercube 2-axis MM font (intermediate master at [0.5, 0.5]).
	mm := &MultipleMasters{
		NumDesigns: 3,
		NumAxes:    2,
		DesignPositions: [][]float64{
			{0, 0},
			{0.5, 0.5},
			{1, 1},
		},
	}
	weights, err := mm.WeightsForNormalizedCoords([]float64{0.5, 0.5})
	if err != nil {
		t.Fatalf("WeightsForNormalizedCoords failed: %v", err)
	}
	if weights[0] != 0 || weights[1] != 1 || weights[2] != 0 {
		t.Fatalf("weights = %v, want [0 1 0]", weights)
	}

	// Overflowing master distances where 1/dist2 underflows to 0 -> sum == 0 must fail.
	badMM := &MultipleMasters{
		NumDesigns: 2,
		NumAxes:    2,
		DesignPositions: [][]float64{
			{1e200, 1e200},
			{-1e200, -1e200},
		},
	}
	if _, err := badMM.WeightsForNormalizedCoords([]float64{0.5, 0.5}); err == nil {
		t.Fatal("expected error for non-convergent inverse-distance weights")
	}
}

func TestType1Face_PixelSizeBoundaryAndNilGlyphSlot(t *testing.T) {
	loaded, err := NewLoader(nil).LoadFace(type1TestStream{data: testType1FacePFA()})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face := loaded.(*Face)
	if err := face.SetPixelSizes(1<<25, 1<<25); err == nil {
		t.Fatal("expected SetPixelSizes(1<<25, 1<<25) to fail")
	}
	var nilSlot *GlyphSlot
	nilSlot.SetOutline(nil) // must not panic
}
