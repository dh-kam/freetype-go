package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dh-kam/freetype-go/api"
	t1 "github.com/dh-kam/freetype-go/type1"
)

func TestParsePPEMList(t *testing.T) {
	ppems, err := parsePPEMList("12,16x20,24")
	if err != nil {
		t.Fatalf("parsePPEMList failed: %v", err)
	}
	want := []SizeSpec{{X: 12, Y: 12}, {X: 16, Y: 20}, {X: 24, Y: 24}}
	if len(ppems) != len(want) {
		t.Fatalf("len(ppems) = %d, want %d", len(ppems), len(want))
	}
	for i := range want {
		if ppems[i] != want[i] {
			t.Fatalf("ppems[%d] = %+v, want %+v", i, ppems[i], want[i])
		}
	}
}

func TestParseGlyphList(t *testing.T) {
	glyphs, err := parseGlyphList("0,3,5-7")
	if err != nil {
		t.Fatalf("parseGlyphList failed: %v", err)
	}
	want := []int{0, 3, 5, 6, 7}
	if len(glyphs) != len(want) {
		t.Fatalf("len(glyphs) = %d, want %d", len(glyphs), len(want))
	}
	for i := range want {
		if glyphs[i] != want[i] {
			t.Fatalf("glyphs[%d] = %d, want %d", i, glyphs[i], want[i])
		}
	}
}

func TestParseLoadFlagSets(t *testing.T) {
	specs, err := parseLoadFlagSets("default,no-hinting+target-light,no-bitmap+target-mono")
	if err != nil {
		t.Fatalf("parseLoadFlagSets failed: %v", err)
	}
	if len(specs) != 3 {
		t.Fatalf("len(specs) = %d, want 3", len(specs))
	}
	if specs[0].Name != "default" || specs[0].Value != api.LoadDefault {
		t.Fatalf("default spec = %+v", specs[0])
	}
	if specs[1].Name != "no-hinting+target-light" {
		t.Fatalf("specs[1].Name = %q", specs[1].Name)
	}
	if specs[1].Value&api.LoadNoHinting == 0 || specs[1].Value&api.LoadTargetMask != api.LoadTargetLight {
		t.Fatalf("specs[1].Value = %#x", specs[1].Value)
	}
	if specs[2].Value&api.LoadNoBitmap == 0 || specs[2].Value&api.LoadTargetMask != api.LoadTargetMono {
		t.Fatalf("specs[2].Value = %#x", specs[2].Value)
	}
}

func TestParseLoadFlagCanonicalAliases(t *testing.T) {
	spec, err := parseLoadFlagSet("FT_LOAD_NO_HINTING | LOAD-NO_BITMAP | FT_LOAD_TARGET_LCD_V")
	if err != nil {
		t.Fatalf("parseLoadFlagSet failed: %v", err)
	}
	if spec.Name != "no-hinting+no-bitmap+target-lcd-v" {
		t.Fatalf("Name = %q", spec.Name)
	}
	if spec.Value&api.LoadNoHinting == 0 {
		t.Fatalf("LoadNoHinting missing from %#x", spec.Value)
	}
	if spec.Value&api.LoadNoBitmap == 0 {
		t.Fatalf("LoadNoBitmap missing from %#x", spec.Value)
	}
	if spec.Value&api.LoadTargetMask != api.LoadTargetLCDV {
		t.Fatalf("target = %#x, want %#x", spec.Value&api.LoadTargetMask, api.LoadTargetLCDV)
	}
}

func TestParseLoadFlagRejectsMultipleTargets(t *testing.T) {
	if _, err := parseLoadFlagSet("target-light+target-mono"); err == nil {
		t.Fatal("parseLoadFlagSet succeeded with multiple targets")
	}
}

func TestParseRenderModeList(t *testing.T) {
	modes, err := parseRenderModeList("none,normal,lcd-v")
	if err != nil {
		t.Fatalf("parseRenderModeList failed: %v", err)
	}
	if len(modes) != 3 {
		t.Fatalf("len(modes) = %d, want 3", len(modes))
	}
	if modes[0].Value != api.RenderModeNone || modes[1].Value != api.RenderModeNormal || modes[2].Value != api.RenderModeLCDV {
		t.Fatalf("modes = %+v", modes)
	}
}

func TestParseRenderModeCanonicalAliases(t *testing.T) {
	modes, err := parseRenderModeList("off,FT_RENDER_MODE_LCD_V,render-light,monochrome")
	if err != nil {
		t.Fatalf("parseRenderModeList failed: %v", err)
	}
	got := renderModeNames(modes)
	want := []string{"none", "lcd-v", "light", "mono"}
	if !slices.Equal(got, want) {
		t.Fatalf("modes = %v, want %v", got, want)
	}
}

func TestParseDumpOptionsRequestFile(t *testing.T) {
	dir := t.TempDir()
	requestPath := filepath.Join(dir, "request.json")
	if err := os.WriteFile(requestPath, []byte(`{
		"font": "fixture.ttf",
		"face_index": 2,
		"ppem": ["9", "16x20"],
		"glyphs": [0, 3],
		"glyph_ranges": ["5-6"],
		"chars": "U+0041,U+0061",
		"load_flags": ["default", "no-hinting+target-light"],
		"render_mode": "none,normal",
		"corpus": "smoke",
		"include_bitmap_buffer": true
	}`), 0o600); err != nil {
		t.Fatalf("write request: %v", err)
	}

	opts, err := parseDumpOptions("dump", []string{"-request", requestPath, "-font", "override.ttf"}, os.Stderr)
	if err != nil {
		t.Fatalf("parseDumpOptions failed: %v", err)
	}
	if opts.FontPath != "override.ttf" {
		t.Fatalf("FontPath = %q", opts.FontPath)
	}
	if opts.FaceIndex != 2 || opts.Corpus != "smoke" {
		t.Fatalf("opts = %+v", opts)
	}
	if len(opts.PPEMs) != 2 || opts.PPEMs[1] != (SizeSpec{X: 16, Y: 20}) {
		t.Fatalf("PPEMs = %+v", opts.PPEMs)
	}
	if got, want := opts.Glyphs, []int{0, 3, 5, 6}; len(got) != len(want) || got[3] != want[3] {
		t.Fatalf("Glyphs = %+v, want %+v", got, want)
	}
	if len(opts.Chars) != 2 || opts.Chars[0].Label != "U+0041" {
		t.Fatalf("Chars = %+v", opts.Chars)
	}
	if len(opts.LoadFlags) != 2 || opts.LoadFlags[1].Name != "no-hinting+target-light" {
		t.Fatalf("LoadFlags = %+v", opts.LoadFlags)
	}
	if len(opts.RenderModes) != 2 || opts.RenderModes[1].Name != "normal" {
		t.Fatalf("RenderModes = %+v", opts.RenderModes)
	}
	if !opts.IncludeBitmapBuffer {
		t.Fatalf("IncludeBitmapBuffer = false, want true")
	}
}

func TestReadDumpRequestFlexibleGlyphs(t *testing.T) {
	dir := t.TempDir()
	requestPath := filepath.Join(dir, "request.json")
	if err := os.WriteFile(requestPath, []byte(`{
		"description": "local request fixture",
		"font": "fixture.ttf",
		"glyphs": ["0", "3-4", "7"],
		"glyph_ranges": ["10-11"]
	}`), 0o600); err != nil {
		t.Fatalf("write request: %v", err)
	}

	request, err := readDumpRequest(requestPath)
	if err != nil {
		t.Fatalf("readDumpRequest failed: %v", err)
	}
	if got, want := []int(request.Glyphs), []int{0, 3, 4, 7}; !slices.Equal(got, want) {
		t.Fatalf("Glyphs = %v, want %v", got, want)
	}
	if got, want := []string(request.GlyphRanges), []string{"10-11"}; !slices.Equal(got, want) {
		t.Fatalf("GlyphRanges = %v, want %v", got, want)
	}
}

func TestReadDumpRequestExpectedGaps(t *testing.T) {
	dir := t.TempDir()
	requestPath := filepath.Join(dir, "request.json")
	if err := os.WriteFile(requestPath, []byte(`{
		"description": "request with known expected gaps",
		"expected_gaps": [
			{"kind": "go render unsupported", "note": "rendering not ported yet"},
			{"path": "sizes[16x16/no-hinting/render-normal]*"}
		]
	}`), 0o600); err != nil {
		t.Fatalf("write request: %v", err)
	}

	request, err := readDumpRequest(requestPath)
	if err != nil {
		t.Fatalf("readDumpRequest failed: %v", err)
	}
	if len(request.ExpectedGaps) != 2 {
		t.Fatalf("ExpectedGaps = %+v, want 2 entries", request.ExpectedGaps)
	}
	if request.ExpectedGaps[0].Kind != "go render unsupported" {
		t.Fatalf("ExpectedGaps[0] = %+v", request.ExpectedGaps[0])
	}
	if request.ExpectedGaps[1].Path == "" {
		t.Fatalf("ExpectedGaps[1] missing path: %+v", request.ExpectedGaps[1])
	}
}

func TestCheckedInConformanceRequestsParse(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("..", "..", "testdata", "conformance", "*.json"))
	if err != nil {
		t.Fatalf("glob requests: %v", err)
	}
	if len(paths) == 0 {
		t.Fatal("no checked-in conformance requests found")
	}
	for _, path := range paths {
		path := path
		t.Run(filepath.Base(path), func(t *testing.T) {
			base := filepath.Base(path)
			request, err := readDumpRequest(path)
			if err != nil {
				t.Fatalf("readDumpRequest failed: %v", err)
			}
			if !strings.HasSuffix(base, "-request.json") {
				t.Fatalf("checked-in request fixture %q must use the -request.json suffix", base)
			}
			if strings.TrimSpace(request.Description) == "" {
				t.Fatal("description is required for checked-in request fixtures")
			}
			if strings.TrimSpace(request.Corpus) == "" {
				t.Fatal("corpus is required for checked-in request fixtures")
			}
			if wantCorpus := strings.TrimSuffix(base, "-request.json"); request.Corpus != wantCorpus {
				t.Fatalf("corpus = %q, want %q from fixture filename", request.Corpus, wantCorpus)
			}
			if len(request.PPEM) == 0 {
				t.Fatal("ppem is required for checked-in request fixtures")
			}
			if len(request.Glyphs) == 0 && len(request.GlyphRanges) == 0 && len(request.Chars) == 0 {
				t.Fatal("at least one glyph, glyph range, or char selection is required")
			}
			for i, gap := range request.ExpectedGaps {
				if strings.TrimSpace(gap.Note) == "" {
					t.Fatalf("expected_gaps[%d] must explain the measured gap", i)
				}
			}
		})
	}
}

func TestDiscoverFontFiles(t *testing.T) {
	dir := t.TempDir()
	nested := filepath.Join(dir, "nested")
	if err := os.Mkdir(nested, 0o700); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	fontA := filepath.Join(dir, "A.ttf")
	fontB := filepath.Join(nested, "B.OTF")
	fontC := filepath.Join(dir, "Z.ttc")
	for _, path := range []string{fontB, fontA, fontC, filepath.Join(dir, "notes.txt")} {
		if err := os.WriteFile(path, []byte("fixture"), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}

	got, err := discoverFontFiles([]string{fontC, filepath.Join(dir, "notes.txt")}, []string{dir, dir, filepath.Join(dir, "missing")}, 10)
	if err != nil {
		t.Fatalf("discoverFontFiles failed: %v", err)
	}
	want := []string{fontA, fontB, fontC}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("fonts = %v, want %v", got, want)
	}

	limited, err := discoverFontFiles(nil, []string{dir}, 1)
	if err != nil {
		t.Fatalf("discoverFontFiles limited failed: %v", err)
	}
	if !slices.Equal(limited, []string{fontA}) {
		t.Fatalf("limited fonts = %v, want [%s]", limited, fontA)
	}
}

func TestRunSmokeCommandSkipsWhenNoFontsFound(t *testing.T) {
	var out bytes.Buffer
	err := runSmokeCommand([]string{
		"-font-dir", t.TempDir(),
		"-out-dir", filepath.Join(t.TempDir(), "out"),
	}, &out, os.Stderr)
	if err != nil {
		t.Fatalf("runSmokeCommand failed: %v", err)
	}
	if !strings.Contains(out.String(), "SKIP (no local system fonts found") {
		t.Fatalf("output missing skip message:\n%s", out.String())
	}
}

func TestRunGoDumpCommandWritesFixtureDump(t *testing.T) {
	dir := t.TempDir()
	fontPath := writeConformanceFixtureFont(t, dir)
	outputPath := filepath.Join(dir, "dump.json")

	var out bytes.Buffer
	err := runGoDumpCommand([]string{
		"-font", fontPath,
		"-out", outputPath,
		"-ppem", "12",
		"-glyphs", "0",
		"-load-flags", "no-hinting",
		"-render-mode", "none,normal",
		"-corpus", "fixture-cli",
	}, &out, os.Stderr)
	if err != nil {
		t.Fatalf("runGoDumpCommand failed: %v\n%s", err, out.String())
	}
	if out.Len() != 0 {
		t.Fatalf("stdout = %q, want empty when writing -out file", out.String())
	}

	dump, err := readDump(outputPath)
	if err != nil {
		t.Fatalf("read dump: %v", err)
	}
	if dump.Engine.Name != "go-freetype" || dump.Request.Corpus != "fixture-cli" {
		t.Fatalf("dump identity = engine %q corpus %q", dump.Engine.Name, dump.Request.Corpus)
	}
	if dump.Source.Path != fontPath || dump.Source.Size == 0 || dump.Source.SHA256 == "" {
		t.Fatalf("source info = %+v", dump.Source)
	}
	if dump.Face.NumFaces != 1 || dump.Face.NumGlyphs != 1 || dump.Face.UnitsPerEm != 1000 {
		t.Fatalf("face info = %+v", dump.Face)
	}
	if len(dump.Sizes) != 2 {
		t.Fatalf("size count = %d, want 2", len(dump.Sizes))
	}
	loaded := dump.Sizes[0].Glyphs[0]
	if !loaded.Metrics.Available || loaded.SlotMetrics == nil || !loaded.SlotMetrics.Available {
		t.Fatalf("glyph metrics missing: %+v slot=%+v", loaded.Metrics, loaded.SlotMetrics)
	}
	if !loaded.Outline.Available || loaded.Outline.PointCount != 4 || loaded.Outline.BBox == nil {
		t.Fatalf("outline missing or incomplete: %+v", loaded.Outline)
	}

	rendered := dump.Sizes[1].Glyphs[0]
	if dump.Sizes[1].RenderMode != "normal" {
		t.Fatalf("render mode = %q, want normal", dump.Sizes[1].RenderMode)
	}
	if !rendered.Bitmap.Available || rendered.Bitmap.BufferSize == 0 || rendered.Bitmap.SHA256 == "" {
		t.Fatalf("rendered bitmap missing: %+v", rendered.Bitmap)
	}
	if rendered.RenderedFormat != "bitmap" {
		t.Fatalf("rendered format = %q, want bitmap", rendered.RenderedFormat)
	}
}

func TestRunBatchCommandWritesFixtureDump(t *testing.T) {
	dir := t.TempDir()
	fontPath := writeConformanceFixtureFont(t, dir)
	requestPath := filepath.Join(dir, "fixture-request.json")
	if err := os.WriteFile(requestPath, []byte(fmt.Sprintf(`{
		"font": %q,
		"corpus": "fixture-batch",
		"ppem": "10",
		"glyphs": "0",
		"load_flags": "no-hinting",
		"render_mode": "none"
	}`, fontPath)), 0o600); err != nil {
		t.Fatalf("write request: %v", err)
	}

	outputDir := filepath.Join(dir, "out")
	var out bytes.Buffer
	err := runBatchCommand([]string{
		"-request", requestPath,
		"-out-dir", outputDir,
	}, &out, os.Stderr)
	if err != nil {
		t.Fatalf("runBatchCommand failed: %v\n%s", err, out.String())
	}
	text := out.String()
	if !strings.Contains(text, "PASS") {
		t.Fatalf("batch output missing PASS:\n%s", text)
	}

	dump, err := readDump(filepath.Join(outputDir, "fixture-request.go.json"))
	if err != nil {
		t.Fatalf("read batch dump: %v", err)
	}
	if dump.Request.RequestPath != requestPath || dump.Request.Corpus != "fixture-batch" {
		t.Fatalf("request info = %+v", dump.Request)
	}
	if len(dump.Sizes) != 1 || len(dump.Sizes[0].Glyphs) != 1 || !dump.Sizes[0].Glyphs[0].Outline.Available {
		t.Fatalf("batch dump glyphs = %+v", dump.Sizes)
	}
}

func TestExpandRequestPaths(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "a.json")
	second := filepath.Join(dir, "b.json")
	for _, path := range []string{second, first} {
		if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
			t.Fatalf("write request %s: %v", path, err)
		}
	}

	got, err := expandRequestPaths([]string{filepath.Join(dir, "*.json"), first})
	if err != nil {
		t.Fatalf("expandRequestPaths failed: %v", err)
	}
	want := []string{first, second}
	if !slices.Equal(got, want) {
		t.Fatalf("paths = %v, want %v", got, want)
	}
}

func TestCompareDumpsPointTolerance(t *testing.T) {
	reference := minimalDumpWithPoint(Point{X: 100, Y: 200})
	candidate := minimalDumpWithPoint(Point{X: 101, Y: 198})

	noTolerance := compareDumps(reference, candidate, compareOptions{})
	if len(noTolerance) != 2 {
		t.Fatalf("diff count without tolerance = %d, want 2", len(noTolerance))
	}

	withTolerance := compareDumps(reference, candidate, compareOptions{PointTolerance: 2})
	if len(withTolerance) != 0 {
		t.Fatalf("diff count with tolerance = %d, want 0: %+v", len(withTolerance), withTolerance)
	}
}

func TestBatchCompareReportsKnownGaps(t *testing.T) {
	dir := t.TempDir()
	requestPath := filepath.Join(dir, "render-gap.json")
	if err := os.WriteFile(requestPath, []byte(`{"description":"batch compare key"}`), 0o600); err != nil {
		t.Fatalf("write request: %v", err)
	}

	reference := minimalDumpWithPoint(Point{X: 100, Y: 200})
	reference.Sizes[0].RenderMode = "normal"
	reference.Sizes[0].Glyphs[0].RenderedFormat = "bitmap"
	reference.Sizes[0].Glyphs[0].Bitmap = BitmapRecord{Available: true, Rows: 1, Width: 1, Pitch: 1, PixelModeName: "gray", BufferSize: 1, SHA256: "ref"}
	reference.Sizes[0].Glyphs[0].SlotMetrics = &SlotMetricsRecord{Available: true, Width: 20}

	candidate := minimalDumpWithPoint(Point{X: 100, Y: 200})
	candidate.Sizes[0].RenderMode = "normal"
	candidate.Sizes[0].Glyphs[0].RenderedFormat = "outline"
	candidate.Sizes[0].Glyphs[0].RenderError = "render mode normal unsupported by Go conformance dumper"
	candidate.Sizes[0].Glyphs[0].SlotMetrics = &SlotMetricsRecord{Available: false, Error: "glyph slot metrics unavailable"}

	if err := writeDump(reference, filepath.Join(dir, "render-gap.freetype.json"), ioDiscard{}); err != nil {
		t.Fatalf("write reference: %v", err)
	}
	if err := writeDump(candidate, filepath.Join(dir, "render-gap.go.json"), ioDiscard{}); err != nil {
		t.Fatalf("write candidate: %v", err)
	}

	var out bytes.Buffer
	err := runBatchCompareCommand([]string{
		"-request", requestPath,
		"-reference-dir", dir,
		"-candidate-dir", dir,
		"-max-diffs", "10",
	}, &out, os.Stderr)
	if !errors.Is(err, errComparisonFailed) {
		t.Fatalf("err = %v, want errComparisonFailed", err)
	}
	text := out.String()
	for _, want := range []string{"known conformance gaps", "go render unsupported", "go render bitmap missing", "go slot metrics unavailable"} {
		if !strings.Contains(text, want) {
			t.Fatalf("output missing %q:\n%s", want, text)
		}
	}
}

func TestBatchCompareAcceptsExpectedGaps(t *testing.T) {
	dir := t.TempDir()
	requestPath := filepath.Join(dir, "render-gap.json")
	if err := os.WriteFile(requestPath, []byte(`{
		"description": "batch compare key",
		"expected_gaps": [
			{"kind": "go render unsupported"},
			{"kind": "go render bitmap missing"},
			{"kind": "go render output mismatch"},
			{"kind": "go slot metrics unavailable"}
		]
	}`), 0o600); err != nil {
		t.Fatalf("write request: %v", err)
	}

	reference := minimalDumpWithPoint(Point{X: 100, Y: 200})
	reference.Sizes[0].RenderMode = "normal"
	reference.Sizes[0].Glyphs[0].RenderedFormat = "bitmap"
	reference.Sizes[0].Glyphs[0].Bitmap = BitmapRecord{Available: true, Rows: 1, Width: 1, Pitch: 1, PixelModeName: "gray", BufferSize: 1, SHA256: "ref"}
	reference.Sizes[0].Glyphs[0].SlotMetrics = &SlotMetricsRecord{Available: true, Width: 20}

	candidate := minimalDumpWithPoint(Point{X: 100, Y: 200})
	candidate.Sizes[0].RenderMode = "normal"
	candidate.Sizes[0].Glyphs[0].RenderedFormat = "outline"
	candidate.Sizes[0].Glyphs[0].RenderError = "render mode normal unsupported by Go conformance dumper"
	candidate.Sizes[0].Glyphs[0].SlotMetrics = &SlotMetricsRecord{Available: false, Error: "glyph slot metrics unavailable"}

	if err := writeDump(reference, filepath.Join(dir, "render-gap.freetype.json"), ioDiscard{}); err != nil {
		t.Fatalf("write reference: %v", err)
	}
	if err := writeDump(candidate, filepath.Join(dir, "render-gap.go.json"), ioDiscard{}); err != nil {
		t.Fatalf("write candidate: %v", err)
	}

	var out bytes.Buffer
	err := runBatchCompareCommand([]string{
		"-request", requestPath,
		"-reference-dir", dir,
		"-candidate-dir", dir,
		"-accept-expected-gaps",
	}, &out, os.Stderr)
	if err != nil {
		t.Fatalf("runBatchCompareCommand failed: %v\n%s", err, out.String())
	}
	text := out.String()
	for _, want := range []string{"PASS with expected gaps", "expected known gaps", "conformance batch summary", "conformance batch compare: PASS"} {
		if !strings.Contains(text, want) {
			t.Fatalf("output missing %q:\n%s", want, text)
		}
	}
}

func TestBatchCompareSummaryReportsMetricDeltaDetails(t *testing.T) {
	dir := t.TempDir()
	requestPath := filepath.Join(dir, "metric-delta.json")
	if err := os.WriteFile(requestPath, []byte(`{"description":"metric delta summary"}`), 0o600); err != nil {
		t.Fatalf("write request: %v", err)
	}

	reference := minimalDumpWithPoint(Point{X: 100, Y: 200})
	reference.Sizes[0].Glyphs[0].Metrics.Advance = 64
	candidate := minimalDumpWithPoint(Point{X: 100, Y: 200})
	candidate.Sizes[0].Glyphs[0].Metrics.Advance = 68

	if err := writeDump(reference, filepath.Join(dir, "metric-delta.freetype.json"), ioDiscard{}); err != nil {
		t.Fatalf("write reference: %v", err)
	}
	if err := writeDump(candidate, filepath.Join(dir, "metric-delta.go.json"), ioDiscard{}); err != nil {
		t.Fatalf("write candidate: %v", err)
	}

	var out bytes.Buffer
	err := runBatchCompareCommand([]string{
		"-request", requestPath,
		"-reference-dir", dir,
		"-candidate-dir", dir,
	}, &out, os.Stderr)
	if !errors.Is(err, errComparisonFailed) {
		t.Fatalf("err = %v, want errComparisonFailed\n%s", err, out.String())
	}
	text := out.String()
	for _, want := range []string{
		"conformance batch summary",
		"metric delta details",
		"glyph metrics: 1 fields, max_abs_delta=4",
		"unexpected diff kinds",
		"glyph metric delta",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("output missing %q:\n%s", want, text)
		}
	}
}

func TestBatchCompareSummaryReportsUnexpectedLoadFlagBuckets(t *testing.T) {
	dir := t.TempDir()
	requestPath := filepath.Join(dir, "outline-buckets.json")
	if err := os.WriteFile(requestPath, []byte(`{"description":"outline bucket summary"}`), 0o600); err != nil {
		t.Fatalf("write request: %v", err)
	}

	reference := minimalDumpWithPoint(Point{X: 100, Y: 200})
	reference.Sizes = []SizeDump{
		{
			PPEMX:     12,
			PPEMY:     12,
			LoadFlags: "default",
			Glyphs:    []GlyphRecord{reference.Sizes[0].Glyphs[0]},
		},
		{
			PPEMX:     12,
			PPEMY:     12,
			LoadFlags: "no-hinting",
			Glyphs:    []GlyphRecord{reference.Sizes[0].Glyphs[0]},
		},
		{
			PPEMX:      12,
			PPEMY:      12,
			LoadFlags:  "no-hinting",
			RenderMode: "normal",
			Glyphs:     []GlyphRecord{reference.Sizes[0].Glyphs[0]},
		},
	}

	candidate := minimalDumpWithPoint(Point{X: 100, Y: 200})
	candidate.Sizes = []SizeDump{
		{
			PPEMX:     12,
			PPEMY:     12,
			LoadFlags: "default",
			Glyphs:    []GlyphRecord{candidate.Sizes[0].Glyphs[0]},
		},
		{
			PPEMX:     12,
			PPEMY:     12,
			LoadFlags: "no-hinting",
			Glyphs:    []GlyphRecord{candidate.Sizes[0].Glyphs[0]},
		},
		{
			PPEMX:      12,
			PPEMY:      12,
			LoadFlags:  "no-hinting",
			RenderMode: "normal",
			Glyphs:     []GlyphRecord{candidate.Sizes[0].Glyphs[0]},
		},
	}
	candidate.Sizes[0].Glyphs[0].Metrics.Advance = 12
	candidate.Sizes[1].Glyphs[0].Metrics.Advance = 13
	candidate.Sizes[2].Glyphs[0].Metrics.Advance = 14

	if err := writeDump(reference, filepath.Join(dir, "outline-buckets.freetype.json"), ioDiscard{}); err != nil {
		t.Fatalf("write reference: %v", err)
	}
	if err := writeDump(candidate, filepath.Join(dir, "outline-buckets.go.json"), ioDiscard{}); err != nil {
		t.Fatalf("write candidate: %v", err)
	}

	var out bytes.Buffer
	err := runBatchCompareCommand([]string{
		"-request", requestPath,
		"-reference-dir", dir,
		"-candidate-dir", dir,
	}, &out, os.Stderr)
	if !errors.Is(err, errComparisonFailed) {
		t.Fatalf("err = %v, want errComparisonFailed\n%s", err, out.String())
	}
	text := out.String()
	for _, want := range []string{
		"unexpected diff size/load/render keys",
		"12x12/default: 1",
		"12x12/no-hinting: 1",
		"12x12/no-hinting/render-normal: 1",
		"unexpected diff load flags",
		"no-hinting: 2",
		"default: 1",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("output missing %q:\n%s", want, text)
		}
	}
}

func TestCompareReportsStaleExpectedGaps(t *testing.T) {
	dir := t.TempDir()
	reference := minimalDumpWithPoint(Point{X: 100, Y: 200})
	candidate := minimalDumpWithPoint(Point{X: 100, Y: 200})
	reference.Request.ExpectedGaps = []ExpectedGap{{Kind: "go render output mismatch", Note: "should be removed after parity lands"}}

	refPath := filepath.Join(dir, "ref.json")
	candPath := filepath.Join(dir, "cand.json")
	if err := writeDump(reference, refPath, ioDiscard{}); err != nil {
		t.Fatalf("write reference: %v", err)
	}
	if err := writeDump(candidate, candPath, ioDiscard{}); err != nil {
		t.Fatalf("write candidate: %v", err)
	}

	var out bytes.Buffer
	err := runCompareCommand([]string{
		"-reference", refPath,
		"-candidate", candPath,
		"-fail-stale-expected-gaps",
	}, &out, os.Stderr)
	if !errors.Is(err, errComparisonFailed) {
		t.Fatalf("err = %v, want errComparisonFailed\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "stale expected gaps") {
		t.Fatalf("output missing stale expected gaps:\n%s", out.String())
	}
}

func TestCompareReportsRenderBitmapPlacementMismatch(t *testing.T) {
	dir := t.TempDir()
	reference := minimalDumpWithPoint(Point{X: 100, Y: 200})
	reference.Sizes[0].RenderMode = "normal"
	reference.Sizes[0].Glyphs[0].Bitmap = BitmapRecord{
		Available:     true,
		Rows:          2,
		Width:         2,
		Pitch:         2,
		PixelModeName: "gray",
		Left:          1,
		Top:           7,
		BufferSize:    4,
		SHA256:        "same",
	}

	candidate := minimalDumpWithPoint(Point{X: 100, Y: 200})
	candidate.Sizes[0].RenderMode = "normal"
	candidate.Sizes[0].Glyphs[0].Bitmap = reference.Sizes[0].Glyphs[0].Bitmap
	candidate.Sizes[0].Glyphs[0].Bitmap.Left = 2
	candidate.Sizes[0].Glyphs[0].Bitmap.Top = 6

	refPath := filepath.Join(dir, "ref.json")
	candPath := filepath.Join(dir, "cand.json")
	if err := writeDump(reference, refPath, ioDiscard{}); err != nil {
		t.Fatalf("write reference: %v", err)
	}
	if err := writeDump(candidate, candPath, ioDiscard{}); err != nil {
		t.Fatalf("write candidate: %v", err)
	}

	var out bytes.Buffer
	err := runCompareCommand([]string{"-reference", refPath, "-candidate", candPath}, &out, os.Stderr)
	if !errors.Is(err, errComparisonFailed) {
		t.Fatalf("err = %v, want errComparisonFailed\n%s", err, out.String())
	}
	text := out.String()
	for _, want := range []string{"go render output mismatch", "render mismatch details", "bitmap placement"} {
		if !strings.Contains(text, want) {
			t.Fatalf("output missing %q:\n%s", want, text)
		}
	}
}

func TestCompareReportsBitmapBufferByteDiff(t *testing.T) {
	dir := t.TempDir()
	reference := minimalDumpWithPoint(Point{X: 100, Y: 200})
	reference.Sizes[0].RenderMode = "normal"
	reference.Sizes[0].Glyphs[0].Bitmap = BitmapRecord{
		Available:     true,
		Rows:          2,
		Width:         3,
		Pitch:         3,
		PixelModeName: "gray",
		BufferSize:    6,
		SHA256:        "ref",
		BufferHex:     "010203040506",
	}

	candidate := minimalDumpWithPoint(Point{X: 100, Y: 200})
	candidate.Sizes[0].RenderMode = "normal"
	candidate.Sizes[0].Glyphs[0].Bitmap = reference.Sizes[0].Glyphs[0].Bitmap
	candidate.Sizes[0].Glyphs[0].Bitmap.SHA256 = "cand"
	candidate.Sizes[0].Glyphs[0].Bitmap.BufferHex = "010209040809"

	refPath := filepath.Join(dir, "ref.json")
	candPath := filepath.Join(dir, "cand.json")
	if err := writeDump(reference, refPath, ioDiscard{}); err != nil {
		t.Fatalf("write reference: %v", err)
	}
	if err := writeDump(candidate, candPath, ioDiscard{}); err != nil {
		t.Fatalf("write candidate: %v", err)
	}

	var out bytes.Buffer
	err := runCompareCommand([]string{"-reference", refPath, "-candidate", candPath}, &out, os.Stderr)
	if !errors.Is(err, errComparisonFailed) {
		t.Fatalf("err = %v, want errComparisonFailed\n%s", err, out.String())
	}
	text := out.String()
	for _, want := range []string{
		"bitmap buffer byte diff",
		"first_diff_offset=2",
		"byte_diff_count=3",
		"row_diff_rows=2",
		"row=0 count=1 first_col=2",
		"row=1 count=2 first_col=1",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("output missing %q:\n%s", want, text)
		}
	}
}

func TestCompareDumpsSlotMetricsAndBBox(t *testing.T) {
	reference := minimalDumpWithPoint(Point{X: 100, Y: 200})
	reference.Sizes[0].Glyphs[0].SlotMetrics = &SlotMetricsRecord{Available: true, Width: 20, HoriAdvance: 64}
	reference.Sizes[0].Glyphs[0].Outline.BBox = &BBox{XMin: 100, YMin: 200, XMax: 100, YMax: 200}

	candidate := minimalDumpWithPoint(Point{X: 100, Y: 200})
	candidate.Sizes[0].Glyphs[0].SlotMetrics = &SlotMetricsRecord{Available: true, Width: 21, HoriAdvance: 64}
	candidate.Sizes[0].Glyphs[0].Outline.BBox = &BBox{XMin: 101, YMin: 200, XMax: 100, YMax: 200}

	diffs := compareDumps(reference, candidate, compareOptions{})
	if len(diffs) != 2 {
		t.Fatalf("diff count = %d, want 2: %+v", len(diffs), diffs)
	}
}

func TestCompareDumpsGlyphName(t *testing.T) {
	reference := minimalDumpWithPoint(Point{X: 100, Y: 200})
	reference.Sizes[0].Glyphs[0].GlyphName = "A.alt"
	candidate := minimalDumpWithPoint(Point{X: 100, Y: 200})
	candidate.Sizes[0].Glyphs[0].GlyphName = "A"

	diffs := compareDumps(reference, candidate, compareOptions{})
	if len(diffs) != 1 {
		t.Fatalf("diff count = %d, want 1: %+v", len(diffs), diffs)
	}
	if got, want := diffs[0].Path, "sizes[12x12/no-hinting].glyphs[0].glyph_name"; got != want {
		t.Fatalf("path = %q, want %q", got, want)
	}
	if diffs[0].Want != `"A.alt"` || diffs[0].Got != `"A"` {
		t.Fatalf("diff = %+v, want glyph names", diffs[0])
	}
}

func TestCompareDumpsType1SegmentsEqual(t *testing.T) {
	reference := minimalDumpWithPoint(Point{X: 100, Y: 200})
	reference.Sizes[0].Glyphs[0].Type1Segments = conformanceType1SegmentRecords()
	candidate := minimalDumpWithPoint(Point{X: 100, Y: 200})
	candidate.Sizes[0].Glyphs[0].Type1Segments = conformanceType1SegmentRecords()

	if diffs := compareDumps(reference, candidate, compareOptions{}); len(diffs) != 0 {
		t.Fatalf("unexpected diffs: %+v", diffs)
	}
}

func TestCompareDumpsType1SegmentsMissingCandidate(t *testing.T) {
	reference := minimalDumpWithPoint(Point{X: 100, Y: 200})
	reference.Sizes[0].Glyphs[0].Type1Segments = conformanceType1SegmentRecords()
	candidate := minimalDumpWithPoint(Point{X: 100, Y: 200})

	diffs := compareDumps(reference, candidate, compareOptions{})
	if len(diffs) != 1 {
		t.Fatalf("diff count = %d, want 1: %+v", len(diffs), diffs)
	}
	if got, want := diffs[0].Path, "sizes[12x12/no-hinting].glyphs[0].type1_segments"; got != want {
		t.Fatalf("path = %q, want %q", got, want)
	}
	if diffs[0].Want != "present" || diffs[0].Got != "missing" {
		t.Fatalf("diff = %+v, want present/missing", diffs[0])
	}
	if got, want := diffs[0].Kind, "type1 segment delta"; got != want {
		t.Fatalf("kind = %q, want %q", got, want)
	}
}

func TestCompareAcceptsType1SegmentExpectedGapByPathAndKind(t *testing.T) {
	dir := t.TempDir()
	reference := minimalDumpWithPoint(Point{X: 100, Y: 200})
	reference.Sizes[0].Glyphs[0].Type1Segments = conformanceType1SegmentRecords()
	reference.Request.ExpectedGaps = []ExpectedGap{{
		Kind: "type1 segment delta",
		Path: "sizes[12x12/no-hinting].glyphs[0].type1_segments",
	}}
	candidate := minimalDumpWithPoint(Point{X: 100, Y: 200})

	refPath := filepath.Join(dir, "ref.json")
	candPath := filepath.Join(dir, "cand.json")
	if err := writeDump(reference, refPath, ioDiscard{}); err != nil {
		t.Fatalf("write reference: %v", err)
	}
	if err := writeDump(candidate, candPath, ioDiscard{}); err != nil {
		t.Fatalf("write candidate: %v", err)
	}

	var out bytes.Buffer
	err := runCompareCommand([]string{"-reference", refPath, "-candidate", candPath, "-accept-expected-gaps"}, &out, os.Stderr)
	if err != nil {
		t.Fatalf("runCompareCommand failed: %v\n%s", err, out.String())
	}
	text := out.String()
	for _, want := range []string{"PASS with expected gaps", "type1 segment delta"} {
		if !strings.Contains(text, want) {
			t.Fatalf("output missing %q:\n%s", want, text)
		}
	}
}

func TestCompareDumpsType1SegmentsKindUnitAndPointMismatch(t *testing.T) {
	reference := minimalDumpWithPoint(Point{X: 100, Y: 200})
	reference.Sizes[0].Glyphs[0].Type1Segments = conformanceType1SegmentRecords()
	candidate := minimalDumpWithPoint(Point{X: 100, Y: 200})
	candidate.Sizes[0].Glyphs[0].Type1Segments = conformanceType1SegmentRecords()
	candidate.Sizes[0].Glyphs[0].Type1Segments[0].Kind = "line"
	candidate.Sizes[0].Glyphs[0].Type1Segments[0].Units = "raw design units"
	candidate.Sizes[0].Glyphs[0].Type1Segments[0].Points[0].X = 641

	diffs := compareDumps(reference, candidate, compareOptions{})
	if len(diffs) != 3 {
		t.Fatalf("diff count = %d, want 3: %+v", len(diffs), diffs)
	}
	want := map[string]comparisonDiff{
		`sizes[12x12/no-hinting].glyphs[0].type1_segments[0].kind`: {
			Want: `"move"`,
			Got:  `"line"`,
		},
		`sizes[12x12/no-hinting].glyphs[0].type1_segments[0].units`: {
			Want: `"26.6 design units"`,
			Got:  `"raw design units"`,
		},
		`sizes[12x12/no-hinting].glyphs[0].type1_segments[0].points[0].x`: {
			Want: "640",
			Got:  "641",
		},
	}
	for _, diff := range diffs {
		wantDiff, ok := want[diff.Path]
		if !ok {
			t.Fatalf("unexpected diff path %q in %+v", diff.Path, diffs)
		}
		if diff.Want != wantDiff.Want || diff.Got != wantDiff.Got {
			t.Fatalf("diff for %s = want %s got %s, want %s/%s", diff.Path, diff.Want, diff.Got, wantDiff.Want, wantDiff.Got)
		}
		delete(want, diff.Path)
	}
	if len(want) != 0 {
		t.Fatalf("missing expected diffs: %+v", want)
	}
}

func TestExpectedGapMatchesType1SegmentPathAndKindTogether(t *testing.T) {
	diff := newComparisonDiff("sizes[12x12/no-hinting].glyphs[0].type1_segments[0].points[0].x", "640", "641")
	if got, want := diff.Kind, "type1 segment delta"; got != want {
		t.Fatalf("kind = %q, want %q", got, want)
	}

	gap := ExpectedGap{
		Kind: "type1 segment delta",
		Path: "sizes[12x12/no-hinting].glyphs[0].type1_segments*",
	}
	if !expectedGapMatches(gap, diff) {
		t.Fatalf("expected gap did not match diff %+v", diff)
	}

	wrongKind := gap
	wrongKind.Kind = "glyph metric delta"
	if expectedGapMatches(wrongKind, diff) {
		t.Fatalf("expected gap with wrong kind matched diff %+v", diff)
	}

	wrongPath := gap
	wrongPath.Path = "sizes[12x12/no-hinting].glyphs[1].type1_segments*"
	if expectedGapMatches(wrongPath, diff) {
		t.Fatalf("expected gap with wrong path matched diff %+v", diff)
	}
}

func TestCompareDumpsIgnoresCandidateType1SegmentsWhenReferenceOmitsThem(t *testing.T) {
	reference := minimalDumpWithPoint(Point{X: 100, Y: 200})
	candidate := minimalDumpWithPoint(Point{X: 100, Y: 200})
	candidate.Sizes[0].Glyphs[0].Type1Segments = conformanceType1SegmentRecords()

	if diffs := compareDumps(reference, candidate, compareOptions{}); len(diffs) != 0 {
		t.Fatalf("unexpected diffs: %+v", diffs)
	}
}

func TestComparePassesWhenReferenceJSONOmitsType1Segments(t *testing.T) {
	dir := t.TempDir()
	reference := minimalDumpWithPoint(Point{X: 100, Y: 200})
	candidate := minimalDumpWithPoint(Point{X: 100, Y: 200})
	candidate.Sizes[0].Glyphs[0].Type1Segments = conformanceType1SegmentRecords()

	refPath := filepath.Join(dir, "ref.json")
	candPath := filepath.Join(dir, "cand.json")
	if err := writeDump(reference, refPath, ioDiscard{}); err != nil {
		t.Fatalf("write reference: %v", err)
	}
	if err := writeDump(candidate, candPath, ioDiscard{}); err != nil {
		t.Fatalf("write candidate: %v", err)
	}

	var out bytes.Buffer
	err := runCompareCommand([]string{"-reference", refPath, "-candidate", candPath}, &out, os.Stderr)
	if err != nil {
		t.Fatalf("runCompareCommand failed: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "conformance compare: PASS") {
		t.Fatalf("output missing PASS:\n%s", out.String())
	}
}

func TestCompareReportsMetricDeltaDetails(t *testing.T) {
	dir := t.TempDir()
	reference := minimalDumpWithPoint(Point{X: 100, Y: 200})
	reference.Sizes[0].Glyphs[0].Metrics.Advance = 64
	reference.Sizes[0].Glyphs[0].Metrics.LSB = -2
	reference.Sizes[0].Glyphs[0].SlotMetrics = &SlotMetricsRecord{Available: true, Width: 20, HoriAdvance: 64}
	reference.Sizes[0].Glyphs[0].Outline.BBox = &BBox{XMin: 100, YMin: 200, XMax: 160, YMax: 260}

	candidate := minimalDumpWithPoint(Point{X: 103, Y: 196})
	candidate.Sizes[0].Glyphs[0].Metrics.Advance = 66
	candidate.Sizes[0].Glyphs[0].Metrics.LSB = -5
	candidate.Sizes[0].Glyphs[0].SlotMetrics = &SlotMetricsRecord{Available: true, Width: 25, HoriAdvance: 64}
	candidate.Sizes[0].Glyphs[0].Outline.BBox = &BBox{XMin: 99, YMin: 200, XMax: 160, YMax: 260}

	refPath := filepath.Join(dir, "ref.json")
	candPath := filepath.Join(dir, "cand.json")
	if err := writeDump(reference, refPath, ioDiscard{}); err != nil {
		t.Fatalf("write reference: %v", err)
	}
	if err := writeDump(candidate, candPath, ioDiscard{}); err != nil {
		t.Fatalf("write candidate: %v", err)
	}

	var out bytes.Buffer
	err := runCompareCommand([]string{"-reference", refPath, "-candidate", candPath}, &out, os.Stderr)
	if !errors.Is(err, errComparisonFailed) {
		t.Fatalf("err = %v, want errComparisonFailed\n%s", err, out.String())
	}
	text := out.String()
	for _, want := range []string{
		"metric delta details",
		"glyph metrics: 2 fields, max_abs_delta=3",
		"slot metrics: 1 fields, max_abs_delta=5",
		"outline bbox: 1 fields, max_abs_delta=1",
		"outline points: 2 fields, max_abs_delta=4",
		"glyph metric delta",
		"slot metric delta",
		"outline bbox delta",
		"outline point delta",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("output missing %q:\n%s", want, text)
		}
	}
}

func TestCompareReportsOutlinePointTagDetails(t *testing.T) {
	dir := t.TempDir()
	reference := minimalDumpWithPoint(Point{X: 100, Y: 200})
	reference.Sizes[0].Glyphs[0].Outline = OutlineRecord{
		Available:    true,
		PointCount:   3,
		ContourCount: 1,
		Points: []Point{
			{X: 100, Y: 200},
			{X: 300, Y: 400},
			{X: 500, Y: 600},
		},
		Tags:     []int{1, 0, 1},
		Contours: []int{2},
	}

	candidate := minimalDumpWithPoint(Point{X: 100, Y: 200})
	candidate.Sizes[0].Glyphs[0].Outline = OutlineRecord{
		Available:    true,
		PointCount:   3,
		ContourCount: 1,
		Points: []Point{
			{X: 103, Y: 196},
			{X: 300, Y: 400},
			{X: 505, Y: 600},
		},
		Tags:     []int{1, 1, 0},
		Contours: []int{2},
	}

	refPath := filepath.Join(dir, "ref.json")
	candPath := filepath.Join(dir, "cand.json")
	if err := writeDump(reference, refPath, ioDiscard{}); err != nil {
		t.Fatalf("write reference: %v", err)
	}
	if err := writeDump(candidate, candPath, ioDiscard{}); err != nil {
		t.Fatalf("write candidate: %v", err)
	}

	var out bytes.Buffer
	err := runCompareCommand([]string{"-reference", refPath, "-candidate", candPath}, &out, os.Stderr)
	if !errors.Is(err, errComparisonFailed) {
		t.Fatalf("err = %v, want errComparisonFailed\n%s", err, out.String())
	}
	text := out.String()
	for _, want := range []string{
		"outline point/tag details",
		"sizes[12x12/no-hinting].glyphs[0]: coordinate-only_points=1, coordinate+tag_points=1, tag-only_points=1, coordinate_fields=3, max_abs_delta=5, tag_deltas=2, tag_transitions=[0->1,1->0]",
		"point[0]: coordinates axes=x,y fields=2 max_abs_delta=4",
		"point[1]: tag-only tag 0->1",
		"point[2]: coordinate+tag axes=x fields=1 max_abs_delta=5 tag 1->0",
		"outline point delta",
		"outline tag delta",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("output missing %q:\n%s", want, text)
		}
	}
}

func TestLoadFlagsForRenderModeOverridesTarget(t *testing.T) {
	flags := loadFlagsForRenderMode(api.LoadNoHinting|api.LoadTargetMono, api.RenderModeLCDV)
	if flags&api.LoadRender == 0 {
		t.Fatalf("LoadRender missing from %#x", flags)
	}
	if flags&api.LoadNoHinting == 0 {
		t.Fatalf("LoadNoHinting was cleared from %#x", flags)
	}
	if got := flags & api.LoadTargetMask; got != api.LoadTargetLCDV {
		t.Fatalf("target = %#x, want %#x", got, api.LoadTargetLCDV)
	}
}

func TestDumpGoGlyphRecordsMetricsOutlineBitmapAndImage(t *testing.T) {
	face := &conformanceFakeFace{
		slot: &conformanceFakeSlot{
			outline: conformanceFakeOutline{
				points:   []api.Vector{{X: 1, Y: 2}, {X: 5, Y: 9}, {X: 11, Y: 3}, {X: 90, Y: 91}, {X: 92, Y: 93}},
				tags:     []byte{1, 1, 1, 0, 0},
				contours: []int{2},
			},
			bitmap:  conformanceFakeBitmap{rows: 2, width: 3, pitch: 3, pixelMode: api.MODE_GRAY, buffer: []byte{1, 2, 3, 4, 5, 6}, left: -1, top: 7},
			image:   &api.Image{Width: 2, Height: 1, Pixels: []byte{9, 8, 7, 6}},
			metrics: api.GlyphMetrics{Width: 30, Height: 20, HoriBearingX: -2, HoriBearingY: 18, HoriAdvance: 64},
			has:     true,
		},
		advance:    70,
		lsb:        -3,
		glyphNames: map[int]string{4: "A.alt"},
	}
	record := dumpGoGlyph(face, glyphSelection{GlyphIndex: 4, Chars: []string{"U+0041"}}, loadFlagSpec{Name: "no-hinting", Value: api.LoadNoHinting}, renderModeSpec{Name: "lcd-v", Value: api.RenderModeLCDV}, true)

	wantFlags := api.LoadRender | api.LoadNoHinting | api.LoadTargetLCDV
	if face.loadedGlyph != 4 || face.loadedFlags != wantFlags {
		t.Fatalf("LoadGlyph called glyph=%d flags=%#x, want glyph=4 flags=%#x", face.loadedGlyph, face.loadedFlags, wantFlags)
	}
	if !record.Metrics.Available || record.Metrics.Advance != 70 || record.Metrics.LSB != -3 {
		t.Fatalf("metrics = %+v", record.Metrics)
	}
	if record.GlyphName != "A.alt" {
		t.Fatalf("glyph name = %q, want A.alt", record.GlyphName)
	}
	if record.SlotMetrics == nil || !record.SlotMetrics.Available || record.SlotMetrics.HoriAdvance != 64 {
		t.Fatalf("slot metrics = %+v", record.SlotMetrics)
	}
	if !record.Outline.Available || record.Outline.PointCount != 3 || record.Outline.PhantomPointCount != 2 || record.Outline.BBox.XMax != 11 {
		t.Fatalf("outline = %+v", record.Outline)
	}
	bitmapHash := sha256.Sum256([]byte{1, 2, 3, 4, 5, 6})
	if !record.Bitmap.Available || record.Bitmap.Left != -1 || record.Bitmap.Top != 7 || record.Bitmap.SHA256 != fmt.Sprintf("%x", bitmapHash) || record.Bitmap.BufferHex != "010203040506" {
		t.Fatalf("bitmap = %+v", record.Bitmap)
	}
	imageHash := sha256.Sum256([]byte{9, 8, 7, 6})
	if record.Image == nil || !record.Image.Available || record.Image.SHA256 != fmt.Sprintf("%x", imageHash) {
		t.Fatalf("image = %+v", record.Image)
	}
	if record.Format != "outline" || record.RenderedFormat != "bitmap" || record.RenderError != "" {
		t.Fatalf("formats = format %q rendered %q render error %q", record.Format, record.RenderedFormat, record.RenderError)
	}
}

func TestDumpGoGlyphReportsLoadAndRenderFailures(t *testing.T) {
	loadErr := errors.New("fixture load failed")
	record := dumpGoGlyph(&conformanceFakeFace{loadErr: loadErr, glyphNames: map[int]string{9: "broken"}}, glyphSelection{GlyphIndex: 9}, loadFlagSpec{Name: "default"}, renderModeSpec{Name: "none", Value: api.RenderModeNone}, false)
	if record.LoadError != loadErr.Error() || record.Metrics.Error != loadErr.Error() || record.Outline.Error != loadErr.Error() || record.Bitmap.Error != loadErr.Error() {
		t.Fatalf("load failure record = %+v", record)
	}
	if record.GlyphName != "broken" {
		t.Fatalf("load failure glyph name = %q, want broken", record.GlyphName)
	}

	record = dumpGoGlyph(&conformanceFakeFace{slot: &conformanceFakeSlot{}}, glyphSelection{GlyphIndex: 1}, loadFlagSpec{Name: "default"}, renderModeSpec{Name: "normal", Value: api.RenderModeNormal}, false)
	if record.RenderError == "" || record.Bitmap.Error != record.RenderError || record.RenderedFormat != "none" {
		t.Fatalf("render failure record = %+v", record)
	}
}

func TestDumpGoGlyphEmptyOutlineParity(t *testing.T) {
	// Smooth / LCD empty glyph renders to a non-nil 0x0 bitmap:
	// RenderedFormat must be "bitmap", RenderError empty, and Bitmap.Available false
	// (matching dumpFreeTypeBitmap on C FreeType's 0x0 bitmap).
	for _, tc := range []struct {
		name      string
		mode      api.RenderMode
		pixelMode uint8
	}{
		{name: "normal", mode: api.RenderModeNormal, pixelMode: api.MODE_GRAY},
		{name: "light", mode: api.RenderModeLight, pixelMode: api.MODE_GRAY},
		{name: "lcd", mode: api.RenderModeLCD, pixelMode: api.MODE_LCD},
		{name: "lcd-v", mode: api.RenderModeLCDV, pixelMode: api.MODE_LCD_V},
	} {
		t.Run(tc.name, func(t *testing.T) {
			face := &conformanceFakeFace{
				slot: &conformanceFakeSlot{
					outline: conformanceFakeOutline{},
					bitmap:  conformanceFakeBitmap{pixelMode: tc.pixelMode},
				},
			}
			record := dumpGoGlyph(face, glyphSelection{GlyphIndex: 0}, loadFlagSpec{Name: "no-hinting", Value: api.LoadNoHinting}, renderModeSpec{Name: tc.name, Value: tc.mode}, true)
			if record.RenderError != "" {
				t.Fatalf("render_error = %q, want empty", record.RenderError)
			}
			if record.Format != "outline" || record.RenderedFormat != "bitmap" {
				t.Fatalf("formats = format %q rendered %q, want outline/bitmap", record.Format, record.RenderedFormat)
			}
			if record.Bitmap.Available || record.Bitmap.Error != "bitmap unavailable" {
				t.Fatalf("bitmap = %+v, want unavailable with 'bitmap unavailable'", record.Bitmap)
			}
		})
	}

	// Mono empty glyph renders to a 1x1 blank packed bitmap at left=0, top=1.
	t.Run("mono", func(t *testing.T) {
		face := &conformanceFakeFace{
			slot: &conformanceFakeSlot{
				outline: conformanceFakeOutline{},
				bitmap: conformanceFakeBitmap{
					rows:      1,
					width:     1,
					pitch:     2,
					pixelMode: api.MODE_MONO,
					buffer:    []byte{0, 0},
					left:      0,
					top:       1,
				},
			},
		}
		record := dumpGoGlyph(face, glyphSelection{GlyphIndex: 0}, loadFlagSpec{Name: "no-hinting", Value: api.LoadNoHinting}, renderModeSpec{Name: "mono", Value: api.RenderModeMono}, true)
		if record.RenderError != "" {
			t.Fatalf("render_error = %q, want empty", record.RenderError)
		}
		if record.Format != "outline" || record.RenderedFormat != "bitmap" {
			t.Fatalf("formats = format %q rendered %q, want outline/bitmap", record.Format, record.RenderedFormat)
		}
		if !record.Bitmap.Available || record.Bitmap.Rows != 1 || record.Bitmap.Width != 1 || record.Bitmap.Pitch != 2 || record.Bitmap.Left != 0 || record.Bitmap.Top != 1 || record.Bitmap.BufferHex != "0000" {
			t.Fatalf("mono empty bitmap = %+v", record.Bitmap)
		}
	})
}

func TestCompareBitmapsTreatsPixelModeNameAsCanonical(t *testing.T) {
	reference := minimalDumpWithPoint(Point{X: 100, Y: 200})
	reference.Sizes[0].Glyphs[0].Bitmap = BitmapRecord{
		Available:     true,
		Rows:          2,
		Width:         6,
		Pitch:         6,
		PixelMode:     5,
		PixelModeName: "lcd",
		BufferSize:    12,
		SHA256:        "same",
	}

	candidate := minimalDumpWithPoint(Point{X: 100, Y: 200})
	candidate.Sizes[0].Glyphs[0].Bitmap = BitmapRecord{
		Available:     true,
		Rows:          2,
		Width:         6,
		Pitch:         6,
		PixelMode:     api.MODE_LCD,
		PixelModeName: "lcd",
		BufferSize:    12,
		SHA256:        "same",
	}

	if diffs := compareDumps(reference, candidate, compareOptions{}); len(diffs) != 0 {
		t.Fatalf("unexpected diffs: %+v", diffs)
	}
}

func TestGoRenderedGlyphFormatPrefersBitmapWhenRendered(t *testing.T) {
	record := GlyphRecord{
		Format:  "outline",
		Bitmap:  BitmapRecord{Available: true},
		Outline: OutlineRecord{Available: true},
	}
	if got := goRenderedGlyphFormat(record, api.RenderModeNormal); got != "bitmap" {
		t.Fatalf("rendered format = %q, want bitmap", got)
	}
	if got := goRenderedGlyphFormat(record, api.RenderModeNone); got != "outline" {
		t.Fatalf("non-rendered format = %q, want outline", got)
	}
}

type ioDiscard struct{}

func (ioDiscard) Write(p []byte) (int, error) {
	return len(p), nil
}

func minimalDumpWithPoint(point Point) *Dump {
	return &Dump{
		Schema: dumpSchema,
		Source: SourceInfo{SHA256: "same"},
		Face:   FaceInfo{FaceIndex: 0, NumGlyphs: 1, UnitsPerEm: 1000},
		Sizes: []SizeDump{
			{
				PPEMX:     12,
				PPEMY:     12,
				LoadFlags: "no-hinting",
				Glyphs: []GlyphRecord{
					{
						GlyphIndex: 0,
						Metrics:    MetricsRecord{Available: true, Advance: 10, LSB: 1},
						Outline: OutlineRecord{
							Available:    true,
							PointCount:   1,
							ContourCount: 1,
							Points:       []Point{point},
							Tags:         []int{1},
							Contours:     []int{0},
						},
						Bitmap: BitmapRecord{Available: false, Error: "bitmap unavailable"},
					},
				},
			},
		},
	}
}

func conformanceType1SegmentRecords() []t1.SegmentRecord {
	return []t1.SegmentRecord{
		{
			Kind:  "move",
			Units: t1.CharStringSegmentUnits,
			Points: []t1.SegmentPoint{
				{X: 640, Y: 640},
			},
		},
		{
			Kind:  "line",
			Units: t1.CharStringSegmentUnits,
			Points: []t1.SegmentPoint{
				{X: 7040, Y: 640},
			},
		},
		{
			Kind:  "close",
			Units: t1.CharStringSegmentUnits,
		},
	}
}

type conformanceTestTable struct {
	tag  string
	data []byte
}

func writeConformanceFixtureFont(t *testing.T, dir string) string {
	t.Helper()

	glyph := conformanceSimpleRectGlyphData(0, 0, 10, 10)
	head := make([]byte, 54)
	binary.BigEndian.PutUint16(head[18:20], 1000)
	binary.BigEndian.PutUint16(head[50:52], 1)

	hhea := make([]byte, 36)
	binary.BigEndian.PutUint16(hhea[34:36], 1)

	hmtx := make([]byte, 4)
	binary.BigEndian.PutUint16(hmtx[0:2], 12)
	binary.BigEndian.PutUint16(hmtx[2:4], 0)

	loca := make([]byte, 8)
	binary.BigEndian.PutUint32(loca[4:8], uint32(len(glyph)))

	maxp := make([]byte, 32)
	binary.BigEndian.PutUint32(maxp[0:4], 0x00010000)
	binary.BigEndian.PutUint16(maxp[4:6], 1)

	path := filepath.Join(dir, "fixture.ttf")
	data := buildConformanceSFNTTestData(t, []conformanceTestTable{
		{tag: "glyf", data: glyph},
		{tag: "head", data: head},
		{tag: "hhea", data: hhea},
		{tag: "hmtx", data: hmtx},
		{tag: "loca", data: loca},
		{tag: "maxp", data: maxp},
	})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write fixture font: %v", err)
	}
	return path
}

func conformanceSimpleRectGlyphData(xMin, yMin, xMax, yMax int16) []byte {
	data := make([]byte, 34)
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], uint16(xMin))
	binary.BigEndian.PutUint16(data[4:6], uint16(yMin))
	binary.BigEndian.PutUint16(data[6:8], uint16(xMax))
	binary.BigEndian.PutUint16(data[8:10], uint16(yMax))
	binary.BigEndian.PutUint16(data[10:12], 3)
	binary.BigEndian.PutUint16(data[12:14], 0)
	for i := 0; i < 4; i++ {
		data[14+i] = 0x01
	}
	offset := 18
	for _, dx := range []int16{xMin, xMax - xMin, 0, xMin - xMax} {
		binary.BigEndian.PutUint16(data[offset:offset+2], uint16(dx))
		offset += 2
	}
	for _, dy := range []int16{yMin, 0, yMax - yMin, 0} {
		binary.BigEndian.PutUint16(data[offset:offset+2], uint16(dy))
		offset += 2
	}
	return data
}

func buildConformanceSFNTTestData(t *testing.T, tables []conformanceTestTable) []byte {
	t.Helper()

	headerLen := align4ConformanceTest(uint32(12 + len(tables)*16))
	data := make([]byte, headerLen)
	binary.BigEndian.PutUint32(data[0:4], 0x00010000)
	binary.BigEndian.PutUint16(data[4:6], uint16(len(tables)))

	offset := headerLen
	for i, table := range tables {
		if len(table.tag) != 4 {
			t.Fatalf("table tag %q is not 4 bytes", table.tag)
		}
		offset = align4ConformanceTest(offset)
		for uint32(len(data)) < offset {
			data = append(data, 0)
		}
		tableOffset := offset
		data = append(data, table.data...)

		entry := 12 + i*16
		copy(data[entry:entry+4], table.tag)
		binary.BigEndian.PutUint32(data[entry+8:entry+12], tableOffset)
		binary.BigEndian.PutUint32(data[entry+12:entry+16], uint32(len(table.data)))
		offset = tableOffset + uint32(len(table.data))
	}
	return data
}

func align4ConformanceTest(v uint32) uint32 {
	return (v + 3) &^ 3
}

type conformanceFakeFace struct {
	slot        api.GlyphSlot
	loadErr     error
	advance     int32
	lsb         int32
	metricErr   error
	glyphNames  map[int]string
	loadedGlyph int
	loadedFlags int
}

func (f *conformanceFakeFace) GetNumGlyphs() int { return 1 }

func (f *conformanceFakeFace) SetPixelSizes(width, height int) error { return nil }

func (f *conformanceFakeFace) LoadGlyph(glyphIndex int, loadFlags int) (api.GlyphSlot, error) {
	f.loadedGlyph = glyphIndex
	f.loadedFlags = loadFlags
	if f.loadErr != nil {
		return nil, f.loadErr
	}
	return f.slot, nil
}

func (f *conformanceFakeFace) GetGlyphSlot() api.GlyphSlot { return f.slot }

func (f *conformanceFakeFace) GetUnitsPerEm() uint16 { return 1000 }

func (f *conformanceFakeFace) GetGlyphIndex(char rune) (int, error) { return 0, nil }

func (f *conformanceFakeFace) GetGlyphName(glyphIndex int) (string, bool) {
	name, ok := f.glyphNames[glyphIndex]
	return name, ok
}

func (f *conformanceFakeFace) GetGlyphMetrics(glyphIndex int) (int32, int32, error) {
	if f.metricErr != nil {
		return 0, 0, f.metricErr
	}
	return f.advance, f.lsb, nil
}

func (f *conformanceFakeFace) Shape(text string) ([]int, []api.Vector) { return nil, nil }

type conformanceFakeSlot struct {
	outline api.Outline
	bitmap  api.Bitmap
	image   *api.Image
	metrics api.GlyphMetrics
	has     bool
}

func (s *conformanceFakeSlot) GetOutline() api.Outline { return s.outline }

func (s *conformanceFakeSlot) SetOutline(outline api.Outline) { s.outline = outline }

func (s *conformanceFakeSlot) GetBitmap() api.Bitmap { return s.bitmap }

func (s *conformanceFakeSlot) GetImage() *api.Image { return s.image }

func (s *conformanceFakeSlot) GetMetrics() (api.GlyphMetrics, bool) {
	return s.metrics, s.has
}

type conformanceFakeOutline struct {
	points   []api.Vector
	tags     []byte
	contours []int
}

func (o conformanceFakeOutline) GetPoints() []api.Vector { return o.points }

func (o conformanceFakeOutline) GetTags() []byte { return o.tags }

func (o conformanceFakeOutline) GetContours() []int { return o.contours }

func (o conformanceFakeOutline) Scale(xScale, yScale int32) {}

func (o conformanceFakeOutline) Translate(x, y int32) {}

func (o conformanceFakeOutline) Transform(matrix *api.Matrix) {}

type conformanceFakeBitmap struct {
	rows      int
	width     int
	pitch     int
	pixelMode uint8
	buffer    []byte
	left      int
	top       int
}

func (b conformanceFakeBitmap) GetRows() int { return b.rows }

func (b conformanceFakeBitmap) GetWidth() int { return b.width }

func (b conformanceFakeBitmap) GetPitch() int { return b.pitch }

func (b conformanceFakeBitmap) GetBuffer() []byte { return b.buffer }

func (b conformanceFakeBitmap) GetPixelMode() uint8 { return b.pixelMode }

func (b conformanceFakeBitmap) SetPixelMode(mode uint8) {}

func (b conformanceFakeBitmap) GetLeft() int { return b.left }

func (b conformanceFakeBitmap) GetTop() int { return b.top }

func TestCorpusCompareDiscoverIncludesMultiFormatFonts(t *testing.T) {
	dir := t.TempDir()
	files := []string{"a.ttf", "b.otf", "c.ttc", "d.pfb", "e.pfa", "ignore.txt"}
	for _, name := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("placeholder"), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	got, err := discoverCorpusFontFiles([]string{filepath.Join(dir, "d.pfb")}, []string{dir}, 10)
	if err != nil {
		t.Fatalf("discoverCorpusFontFiles failed: %v", err)
	}
	wantOrder := []string{"d.pfb", "a.ttf", "b.otf", "c.ttc", "e.pfa"}
	if len(got) != len(wantOrder) {
		t.Fatalf("discovered %d fonts (%v), want %d (%v)", len(got), got, len(wantOrder), wantOrder)
	}
	for i, wantName := range wantOrder {
		if filepath.Base(got[i]) != wantName {
			t.Fatalf("font[%d] = %q, want %q", i, filepath.Base(got[i]), wantName)
		}
	}

	limited, err := discoverCorpusFontFiles(nil, []string{dir}, 2)
	if err != nil {
		t.Fatalf("discoverCorpusFontFiles limit failed: %v", err)
	}
	if len(limited) != 2 {
		t.Fatalf("limited count = %d, want 2", len(limited))
	}
}

func TestCorpusCompareSelfCheckMultiFormatAndJSONReport(t *testing.T) {
	dir := t.TempDir()
	ttfPath := writeConformanceFixtureFont(t, dir)
	pfbPath := filepath.Join(dir, "sample.pfb")
	outDir := filepath.Join(dir, "dumps")
	reportPath := filepath.Join(dir, "report.json")

	if err := os.WriteFile(pfbPath, type1SmokePFB(type1SmokePFA()), 0o644); err != nil {
		t.Fatalf("write pfb: %v", err)
	}

	var stdout, stderr bytes.Buffer
	err := run([]string{
		"corpus-compare",
		"-reference-engine", "go",
		"-font", ttfPath,
		"-font", pfbPath,
		"-out-dir", outDir,
		"-report-json", reportPath,
		"-ppem", "16",
		"-glyphs", "0,1",
		"-chars", "",
		"-load-flags", "no-hinting",
		"-render-mode", "none",
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("corpus-compare self-check failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}

	out := stdout.String()
	for _, want := range []string{filepath.Base(ttfPath), "TTF", "sample.pfb", "PFB", "PASS", "2 fonts: 2 clean"} {
		if !strings.Contains(out, want) {
			t.Fatalf("stdout missing %q:\n%s", want, out)
		}
	}

	rawReport, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatalf("read report json: %v", err)
	}
	var report corpusCompareReport
	if err := json.Unmarshal(rawReport, &report); err != nil {
		t.Fatalf("unmarshal report json: %v", err)
	}
	if report.TotalFonts != 2 || report.Clean != 2 || report.Failed != 0 || report.Errors != 0 {
		t.Fatalf("unexpected report summary: %+v", report)
	}
}

func TestCorpusCompareSummaryTableExpectedUnexpectedAndStaleGaps(t *testing.T) {
	dir := t.TempDir()
	fontClean := filepath.Join(dir, "clean.ttf")
	fontExpected := filepath.Join(dir, "expected.otf")
	fontFail := filepath.Join(dir, "fail.pfb")
	for _, p := range []string{fontClean, fontExpected, fontFail} {
		if err := os.WriteFile(p, []byte("stub"), 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}

	baseDump := func(path string, adv int32, gaps []ExpectedGap) *Dump {
		return &Dump{
			Schema: dumpSchema,
			Engine: EngineInfo{Name: "test"},
			Source: SourceInfo{Path: path, SHA256: "abc"},
			Request: RequestInfo{
				PPEM:         []string{"16"},
				LoadFlags:    "no-hinting",
				ExpectedGaps: gaps,
			},
			Face: FaceInfo{FaceIndex: 0, NumFaces: 1, NumGlyphs: 2, UnitsPerEm: 1000},
			Sizes: []SizeDump{{
				PPEMX:     16,
				PPEMY:     16,
				LoadFlags: "no-hinting",
				Glyphs: []GlyphRecord{{
					GlyphIndex: 1,
					Metrics:    MetricsRecord{Available: true, Advance: adv, LSB: 0},
				}},
			}},
		}
	}

	refBuilder := func(opts dumpOptions) (*Dump, error) {
		switch filepath.Base(opts.FontPath) {
		case "clean.ttf":
			return baseDump(opts.FontPath, 640, []ExpectedGap{{Kind: "glyph metric delta", Path: "sizes[16x16/no-hinting].glyphs[1].metrics.advance"}}), nil
		case "expected.otf":
			return baseDump(opts.FontPath, 640, []ExpectedGap{{Kind: "glyph metric delta", Path: "sizes[16x16/no-hinting].glyphs[1].metrics.advance"}}), nil
		default:
			return baseDump(opts.FontPath, 640, nil), nil
		}
	}
	candBuilder := func(opts dumpOptions) (*Dump, error) {
		switch filepath.Base(opts.FontPath) {
		case "clean.ttf":
			return baseDump(opts.FontPath, 640, nil), nil
		case "expected.otf":
			return baseDump(opts.FontPath, 704, nil), nil
		default:
			return baseDump(opts.FontPath, 768, nil), nil
		}
	}

	opts := corpusCompareOptions{
		FontPaths:       []string{fontClean, fontExpected, fontFail},
		ReferenceEngine: "freetype",
		Corpus:          "unit-test",
		PPEMList:        "16",
		GlyphList:       "1",
		LoadFlagList:    "no-hinting",
		RenderModeList:  "none",
		Limit:           8,
		Compare: compareOptions{
			AcceptExpectedGaps: true,
			MaxDiffs:           5,
		},
	}

	var stdout, stderr bytes.Buffer
	err := runCorpusCompareWithBuilders(opts, refBuilder, candBuilder, &stdout, &stderr)
	if !errors.Is(err, errComparisonFailed) {
		t.Fatalf("expected errComparisonFailed, got %v", err)
	}
	out := stdout.String()
	for _, want := range []string{
		"clean.ttf", "TTF", "PASS",
		"expected.otf", "OTF", "EXPECTED-GAP",
		"fail.pfb", "PFB", "FAIL",
		"3 fonts: 1 clean, 1 expected-gap, 1 failed, 0 stale-gap, 0 errors; diffs=2 expected=1 unexpected=1 stale=1",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}

	// Verify -fail-stale-expected-gaps turns a clean font with an unused gap into STALE-GAP failure.
	optsStale := opts
	optsStale.FontPaths = []string{fontClean}
	optsStale.Compare.FailStaleExpectedGaps = true
	stdout.Reset()
	err = runCorpusCompareWithBuilders(optsStale, refBuilder, candBuilder, &stdout, &stderr)
	if !errors.Is(err, errComparisonFailed) {
		t.Fatalf("expected errComparisonFailed for stale gap, got %v", err)
	}
	if !strings.Contains(stdout.String(), "STALE-GAP") {
		t.Fatalf("expected STALE-GAP status in output:\n%s", stdout.String())
	}
}

func TestConformanceHardeningInputValidationAndBounds(t *testing.T) {
	// Negative face index rejected.
	if _, err := parseDumpOptions("dump", []string{"-font", "a.ttf", "-face", "-1"}, os.Stderr); err == nil {
		t.Fatal("parseDumpOptions accepted negative -face")
	}

	// Invalid / out-of-range Unicode codepoints rejected in parseRune.
	for _, bad := range []string{"U+-1", "U+110000", "0x110000", "#110000", "-5", "1114112"} {
		if r, err := parseRune(bad); err == nil {
			t.Fatalf("parseRune(%q) succeeded with rune %U, want error", bad, r)
		}
	}
	if r, err := parseRune("U+10FFFF"); err != nil || r != 0x10FFFF {
		t.Fatalf("parseRune(U+10FFFF) = %U, %v; want U+10FFFF, nil", r, err)
	}

	// Glyph range cap enforced without OOM.
	if _, err := parseGlyphList("0-100000"); err == nil {
		t.Fatal("parseGlyphList accepted oversized range 0-100000")
	}
	var il intList
	if err := json.Unmarshal([]byte(`["0-40000","0-40000"]`), &il); err == nil {
		t.Fatal("intList.UnmarshalJSON accepted combined glyph count exceeding cap")
	}

	// Request JSON cannot write outside CWD via "out".
	dir := t.TempDir()
	for _, badOut := range []string{"/tmp/ftgo-escape.json", "../../../tmp/ftgo-escape.json"} {
		reqPath := filepath.Join(dir, "bad-out.json")
		if err := os.WriteFile(reqPath, []byte(fmt.Sprintf(`{"font":"a.ttf","out":%q}`, badOut)), 0o600); err != nil {
			t.Fatalf("write request: %v", err)
		}
		if _, err := parseDumpOptions("dump", []string{"-request", reqPath}, os.Stderr); err == nil {
			t.Fatalf("parseDumpOptions accepted unsafe request out=%q", badOut)
		}
		// Explicit -out CLI flag overrides request.OutputPath safely.
		overrideOut := filepath.Join(dir, "explicit.json")
		opts, err := parseDumpOptions("dump", []string{"-request", reqPath, "-out", overrideOut}, os.Stderr)
		if err != nil {
			t.Fatalf("explicit -out override failed: %v", err)
		}
		if opts.OutputPath != overrideOut {
			t.Fatalf("OutputPath = %q, want %q", opts.OutputPath, overrideOut)
		}
	}

	// Batch suffix rejects path separators and "..".
	for _, badSuffix := range []string{"../evil.json", "sub/file.json", `sub\file.json`, ".."} {
		if _, err := batchOutputPath(dir, "req.json", badSuffix); err == nil {
			t.Fatalf("batchOutputPath accepted unsafe suffix %q", badSuffix)
		}
	}

	// Bounded regular file reader rejects directory and oversized files.
	if _, err := readBoundedRegularFile(dir, 1024); err == nil {
		t.Fatal("readBoundedRegularFile accepted directory")
	}
	bigFile := filepath.Join(dir, "big.pfb")
	if err := os.WriteFile(bigFile, bytes.Repeat([]byte("X"), 64), 0o600); err != nil {
		t.Fatalf("write big file: %v", err)
	}
	if _, err := readBoundedRegularFile(bigFile, 32); err == nil {
		t.Fatal("readBoundedRegularFile accepted file larger than limit")
	}

	// bitmapRowDiffSummaries bounds row iteration to actual buffer length and avoids overflow.
	refBmp := BitmapRecord{Rows: 1_000_000_000, Pitch: 1_000_000_000}
	candBmp := BitmapRecord{Rows: 1_000_000_000, Pitch: 1_000_000_000}
	rows, diffRows, omitted := bitmapRowDiffSummaries(refBmp, candBmp, []byte{1, 2, 3, 4}, []byte{1, 2, 3, 5})
	if diffRows != 1 || omitted != 0 || len(rows) != 1 || rows[0] != "row=0 count=1 first_col=3" {
		t.Fatalf("bitmapRowDiffSummaries huge geometry = rows=%v diffRows=%d omitted=%d", rows, diffRows, omitted)
	}
}

func TestConformanceM6HardeningPathsBoundsAndCollisions(t *testing.T) {
	// Face index upper bound.
	if _, err := parseDumpOptions("dump", []string{"-font", "a.ttf", "-face", "40000"}, os.Stderr); err == nil {
		t.Fatal("parseDumpOptions accepted face index > 0x7fff")
	}

	// PPEM value upper bound and list count + deduplication.
	if _, err := parsePPEMList("65536"); err == nil {
		t.Fatal("parsePPEMList accepted ppem > 65535")
	}
	if _, err := parsePPEMList("16x70000"); err == nil {
		t.Fatal("parsePPEMList accepted ppem Y > 65535")
	}
	dedupPPEM, err := parsePPEMList("12,12,16x16,16")
	if err != nil || len(dedupPPEM) != 2 {
		t.Fatalf("parsePPEMList dedup = %v, %v; want 2 unique entries", dedupPPEM, err)
	}
	var manyPPEMs []string
	for i := 1; i <= maxPPEMListEntries+1; i++ {
		manyPPEMs = append(manyPPEMs, fmt.Sprint(i))
	}
	if _, err := parsePPEMList(strings.Join(manyPPEMs, ",")); err == nil {
		t.Fatal("parsePPEMList accepted > maxPPEMListEntries")
	}

	// Glyph value upper bound (> MaxUint32) rejected.
	if _, err := parseGlyphList("4294967296"); err == nil {
		t.Fatal("parseGlyphList accepted glyph > math.MaxUint32")
	}

	// Load flags and render modes deduplication.
	dedupFlags, err := parseLoadFlagSets("no-hinting,no-hinting,default")
	if err != nil || len(dedupFlags) != 2 {
		t.Fatalf("parseLoadFlagSets dedup = %v, %v; want 2 unique sets", dedupFlags, err)
	}
	dedupModes, err := parseRenderModeList("none,off,normal,normal")
	if err != nil || len(dedupModes) != 2 {
		t.Fatalf("parseRenderModeList dedup = %v, %v; want 2 unique modes", dedupModes, err)
	}

	// Cartesian matrix cap enforced.
	if err := checkDumpMatrixWorkCap(32, 16, 64, 100); err == nil {
		t.Fatal("checkDumpMatrixWorkCap accepted matrix > 1_000_000")
	}
	if err := checkDumpMatrixWorkCap(4, 2, 10, 100); err != nil {
		t.Fatalf("checkDumpMatrixWorkCap rejected valid matrix: %v", err)
	}

	// validateRequestOutputPath rejects dot-prefixed segments, non-.json extensions, and symlink escapes.
	workDir := t.TempDir()
	outsideDir := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	if err := os.Chdir(workDir); err != nil {
		t.Fatalf("Chdir: %v", err)
	}

	if err := os.Symlink(outsideDir, filepath.Join(workDir, "escape-dir")); err != nil {
		t.Fatalf("symlink dir: %v", err)
	}
	if err := os.Symlink(filepath.Join(outsideDir, "target.json"), filepath.Join(workDir, "link.json")); err != nil {
		t.Fatalf("symlink file: %v", err)
	}

	for _, bad := range []string{
		".git/hooks/post.json",
		".hidden.json",
		"sub/.hidden/out.json",
		"out.txt",
		"escape-dir/out.json",
		"escape-dir/nested/out.json",
		"link.json",
	} {
		if _, err := validateRequestOutputPath(bad); err == nil {
			t.Fatalf("validateRequestOutputPath(%q) succeeded, want error", bad)
		}
	}
	if got, err := validateRequestOutputPath("sub/valid.json"); err != nil || got != filepath.Join("sub", "valid.json") {
		t.Fatalf("validateRequestOutputPath(sub/valid.json) = %q, %v", got, err)
	}

	// writeDump refuses symlink targets and writes regular targets atomically.
	dump := minimalDumpWithPoint(Point{X: 10, Y: 20})
	if err := writeDump(dump, filepath.Join(workDir, "link.json"), ioDiscard{}); err == nil {
		t.Fatal("writeDump wrote through symlink target")
	}
	atomicOut := filepath.Join(workDir, "atomic.json")
	if err := writeDump(dump, atomicOut, ioDiscard{}); err != nil {
		t.Fatalf("writeDump atomic failed: %v", err)
	}
	if _, err := readDump(atomicOut); err != nil {
		t.Fatalf("readDump after atomic write failed: %v", err)
	}

	// batchOutputPath rejects symlink dir/target and resolveBatchOutputPaths rejects filename collisions.
	batchOutDir := filepath.Join(workDir, "batch-out")
	if err := os.Mkdir(batchOutDir, 0o755); err != nil {
		t.Fatalf("mkdir batch-out: %v", err)
	}
	if err := os.Symlink(filepath.Join(outsideDir, "collide.go.json"), filepath.Join(batchOutDir, "sym.go.json")); err != nil {
		t.Fatalf("symlink batch target: %v", err)
	}
	if _, err := batchOutputPath(batchOutDir, "sym.json", ".go.json"); err == nil {
		t.Fatal("batchOutputPath accepted symlink target")
	}
	if _, err := batchOutputPath(filepath.Join(workDir, "escape-dir"), "req.json", ".go.json"); err == nil {
		t.Fatal("batchOutputPath accepted symlink output directory")
	}
	if _, err := resolveBatchOutputPaths(batchOutDir, []string{"dirA/same.json", "dirB/same.json"}, ".go.json"); err == nil {
		t.Fatal("resolveBatchOutputPaths accepted colliding request basenames")
	}

	// corpus-compare with -reference-engine go and -out-dir writes distinct .ref.go.json and .go.json files.
	ttfPath := writeConformanceFixtureFont(t, workDir)
	corpusOutDir := filepath.Join(workDir, "corpus-out")
	var stdout, stderr bytes.Buffer
	err = run([]string{
		"corpus-compare",
		"-reference-engine", "go",
		"-font", ttfPath,
		"-out-dir", corpusOutDir,
		"-ppem", "12",
		"-glyphs", "0",
		"-chars", "",
		"-load-flags", "no-hinting",
		"-render-mode", "none",
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("corpus-compare failed: %v", err)
	}
	for _, fname := range []string{"01-fixture.ref.go.json", "01-fixture.go.json"} {
		if _, err := os.Stat(filepath.Join(corpusOutDir, fname)); err != nil {
			t.Fatalf("expected distinct corpus output %s: %v", fname, err)
		}
	}

	// buildSourceInfo and openFileStream reject non-regular files.
	if _, err := buildSourceInfo(workDir); err == nil {
		t.Fatal("buildSourceInfo accepted directory")
	}
	if _, _, err := openFileStream(workDir); err == nil {
		t.Fatal("openFileStream accepted directory")
	}
	if _, err := readDump(workDir); err == nil {
		t.Fatal("readDump accepted directory")
	}
}
