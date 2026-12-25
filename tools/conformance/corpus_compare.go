package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	defaultCorpusCompareCorpus     = "local-corpus"
	defaultCorpusCompareLimit      = 8
	defaultCorpusComparePPEM       = "12,16,24"
	defaultCorpusCompareGlyphs     = "0"
	defaultCorpusCompareChars      = "U+0020,U+0030,U+0041,U+0061"
	defaultCorpusCompareLoadFlags  = "no-hinting"
	defaultCorpusCompareRenderMode = "none"
)

type corpusDumpBuilder func(opts dumpOptions) (*Dump, error)

type corpusCompareOptions struct {
	FontPaths           []string
	FontDirs            []string
	RequestPath         string
	OutputDir           string
	ReportJSONPath      string
	ReferenceEngine     string
	Corpus              string
	FaceIndex           int
	PPEMList            string
	GlyphList           string
	CharList            string
	LoadFlagList        string
	RenderModeList      string
	IncludeBitmapBuffer bool
	Limit               int
	Compare             compareOptions
	visited             map[string]bool
}

type corpusFontResult struct {
	FontPath        string   `json:"font_path"`
	FontName        string   `json:"font_name"`
	Format          string   `json:"format"`
	Status          string   `json:"status"`
	TotalDiffs      int      `json:"total_diffs"`
	ExpectedDiffs   int      `json:"expected_diffs"`
	UnexpectedDiffs int      `json:"unexpected_diffs"`
	StaleGaps       int      `json:"stale_gaps"`
	Notes           string   `json:"notes,omitempty"`
	Error           string   `json:"error,omitempty"`
	SampleDiffs     []string `json:"sample_diffs,omitempty"`
}

type corpusCompareReport struct {
	Corpus          string             `json:"corpus"`
	ReferenceEngine string             `json:"reference_engine"`
	CandidateEngine string             `json:"candidate_engine"`
	TotalFonts      int                `json:"total_fonts"`
	Clean           int                `json:"clean"`
	ExpectedGap     int                `json:"expected_gap"`
	Failed          int                `json:"failed"`
	StaleGapFailed  int                `json:"stale_gap_failed"`
	Errors          int                `json:"errors"`
	TotalDiffs      int                `json:"total_diffs"`
	ExpectedDiffs   int                `json:"expected_diffs"`
	UnexpectedDiffs int                `json:"unexpected_diffs"`
	StaleGaps       int                `json:"stale_gaps"`
	Results         []corpusFontResult `json:"results"`
}

func runCorpusCompareCommand(args []string, stdout, stderr io.Writer) error {
	opts, err := parseCorpusCompareOptions(args, stdout)
	if err != nil {
		if isHelp(err) {
			return nil
		}
		return err
	}
	refBuilder := buildFreeTypeDump
	if opts.ReferenceEngine == "go" {
		refBuilder = buildGoDump
	}
	return runCorpusCompareWithBuilders(opts, refBuilder, buildGoDump, stdout, stderr)
}

func runCorpusCompareWithBuilders(opts corpusCompareOptions, refBuilder, candBuilder corpusDumpBuilder, stdout, stderr io.Writer) error {
	fonts, err := discoverCorpusFontFiles(opts.FontPaths, opts.FontDirs, opts.Limit)
	if err != nil {
		return err
	}
	if len(fonts) == 0 {
		fmt.Fprintf(stdout, "conformance corpus-compare: SKIP (no local fonts found in %d directories)\n", len(opts.FontDirs))
		return errors.New("no local fonts found")
	}
	if opts.OutputDir != "" {
		if err := os.MkdirAll(opts.OutputDir, 0o755); err != nil {
			return err
		}
	}

	report := corpusCompareReport{
		Corpus:          opts.Corpus,
		ReferenceEngine: opts.ReferenceEngine,
		CandidateEngine: "go",
		TotalFonts:      len(fonts),
		Results:         make([]corpusFontResult, 0, len(fonts)),
	}

	for i, fontPath := range fonts {
		res := compareCorpusFont(opts, fontPath, i, refBuilder, candBuilder, stderr)
		report.Results = append(report.Results, res)
		report.TotalDiffs += res.TotalDiffs
		report.ExpectedDiffs += res.ExpectedDiffs
		report.UnexpectedDiffs += res.UnexpectedDiffs
		report.StaleGaps += res.StaleGaps
		switch res.Status {
		case "PASS":
			report.Clean++
		case "EXPECTED-GAP":
			report.ExpectedGap++
		case "STALE-GAP":
			report.StaleGapFailed++
		case "FAIL":
			report.Failed++
		default:
			report.Errors++
		}
	}

	printCorpusCompareReport(stdout, report)

	if opts.ReportJSONPath != "" {
		if err := writeCorpusCompareReportJSON(report, opts.ReportJSONPath); err != nil {
			return err
		}
	}

	switch {
	case report.Errors > 0:
		return fmt.Errorf("conformance corpus-compare failed: %d error(s), %d failed font(s)", report.Errors, report.Failed)
	case report.Failed > 0 || report.StaleGapFailed > 0:
		return errComparisonFailed
	default:
		return nil
	}
}

func compareCorpusFont(opts corpusCompareOptions, fontPath string, index int, refBuilder, candBuilder corpusDumpBuilder, stderr io.Writer) corpusFontResult {
	res := corpusFontResult{
		FontPath: fontPath,
		FontName: filepath.Base(fontPath),
		Format:   corpusFontFormat(fontPath),
	}

	dumpArgs := corpusDumpArgs(opts, fontPath)
	parsed, err := parseDumpOptions("corpus-compare", dumpArgs, stderr)
	if err != nil {
		res.Status = "ERROR"
		res.Error = fmt.Sprintf("parse options: %v", err)
		res.Notes = res.Error
		return res
	}

	refDump, err := refBuilder(parsed)
	if err != nil {
		res.Status = "ERROR"
		res.Error = fmt.Sprintf("reference(%s): %v", opts.ReferenceEngine, err)
		res.Notes = res.Error
		return res
	}
	candDump, err := candBuilder(parsed)
	if err != nil {
		res.Status = "ERROR"
		res.Error = fmt.Sprintf("candidate(go): %v", err)
		res.Notes = res.Error
		return res
	}

	if opts.OutputDir != "" {
		stem := fmt.Sprintf("%02d-%s", index+1, sanitizeFileStem(strings.TrimSuffix(res.FontName, filepath.Ext(res.FontName))))
		refSuffix := batchEngineSuffix(opts.ReferenceEngine)
		if opts.ReferenceEngine == "go" {
			refSuffix = ".ref.go.json"
		}
		refPath := filepath.Join(opts.OutputDir, stem+refSuffix)
		candPath := filepath.Join(opts.OutputDir, stem+".go.json")
		if err := writeDump(refDump, refPath, io.Discard); err != nil {
			res.Status = "ERROR"
			res.Error = fmt.Sprintf("write reference dump: %v", err)
			res.Notes = res.Error
			return res
		}
		if err := writeDump(candDump, candPath, io.Discard); err != nil {
			res.Status = "ERROR"
			res.Error = fmt.Sprintf("write candidate dump: %v", err)
			res.Notes = res.Error
			return res
		}
	}

	compareOpts := opts.Compare
	compareOpts.ExpectedGaps = append(append([]ExpectedGap(nil), opts.Compare.ExpectedGaps...), parsed.ExpectedGaps...)

	diffs := compareDumps(refDump, candDump, compareOpts)
	gaps := expectedGapsForCompare(refDump, candDump, compareOpts)
	stale := staleExpectedGaps(expectedGapUsage(diffs, gaps))
	expected, unexpected := splitExpectedDiffs(diffs, gaps)

	res.TotalDiffs = len(diffs)
	res.ExpectedDiffs = len(expected)
	res.UnexpectedDiffs = len(unexpected)
	res.StaleGaps = len(stale)

	if len(diffs) == 0 {
		if len(stale) > 0 && compareOpts.FailStaleExpectedGaps {
			res.Status = "STALE-GAP"
			res.Notes = fmt.Sprintf("%d stale expected gap(s)", len(stale))
			return res
		}
		res.Status = "PASS"
		if len(stale) > 0 {
			res.Notes = fmt.Sprintf("%d stale expected gap(s)", len(stale))
		}
		return res
	}

	if len(unexpected) == 0 && compareOpts.AcceptExpectedGaps {
		if len(stale) > 0 && compareOpts.FailStaleExpectedGaps {
			res.Status = "STALE-GAP"
			res.Notes = fmt.Sprintf("expected gaps ok, %d stale", len(stale))
			return res
		}
		res.Status = "EXPECTED-GAP"
		res.Notes = summarizeDiffKinds(expected)
		return res
	}

	res.Status = "FAIL"
	res.Notes = summarizeDiffKinds(unexpected)
	if res.Notes == "" {
		res.Notes = summarizeDiffKinds(diffs)
	}
	sampleSource := unexpected
	if len(sampleSource) == 0 {
		sampleSource = diffs
	}
	limit := compareOpts.MaxDiffs
	if limit <= 0 || limit > len(sampleSource) {
		limit = len(sampleSource)
	}
	if limit > 0 {
		res.SampleDiffs = make([]string, 0, limit)
		for _, d := range sampleSource[:limit] {
			res.SampleDiffs = append(res.SampleDiffs, fmt.Sprintf("%s [%s]: want=%s got=%s", d.Path, d.Kind, d.Want, d.Got))
		}
	}
	return res
}

func summarizeDiffKinds(diffs []comparisonDiff) string {
	if len(diffs) == 0 {
		return ""
	}
	counts := make(map[string]int)
	for _, d := range diffs {
		kind := d.Kind
		if kind == "" {
			kind = "other"
		}
		counts[kind]++
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s(%d)", k, counts[k]))
	}
	return strings.Join(parts, ", ")
}

func printCorpusCompareReport(w io.Writer, report corpusCompareReport) {
	nameWidth := len("FONT")
	for _, r := range report.Results {
		if len(r.FontName) > nameWidth {
			nameWidth = len(r.FontName)
		}
	}
	if nameWidth > 44 {
		nameWidth = 44
	}

	fmt.Fprintf(w, "%-*s  %-6s  %-12s  %6s  %8s  %10s  %5s  %s\n",
		nameWidth, "FONT", "FORMAT", "STATUS", "TOTAL", "EXPECTED", "UNEXPECTED", "STALE", "NOTES")
	fmt.Fprintln(w, strings.Repeat("-", nameWidth+62))
	for _, r := range report.Results {
		name := r.FontName
		if len(name) > nameWidth {
			name = name[:nameWidth-3] + "..."
		}
		fmt.Fprintf(w, "%-*s  %-6s  %-12s  %6d  %8d  %10d  %5d  %s\n",
			nameWidth, name, r.Format, r.Status, r.TotalDiffs, r.ExpectedDiffs, r.UnexpectedDiffs, r.StaleGaps, r.Notes)
	}
	fmt.Fprintln(w, strings.Repeat("-", nameWidth+62))

	for _, r := range report.Results {
		if len(r.SampleDiffs) == 0 {
			continue
		}
		fmt.Fprintf(w, "diffs for %s (%s):\n", r.FontName, r.FontPath)
		for _, sample := range r.SampleDiffs {
			fmt.Fprintf(w, "  - %s\n", sample)
		}
	}

	overall := "PASS"
	if report.Errors > 0 || report.Failed > 0 || report.StaleGapFailed > 0 {
		overall = "FAIL"
	}
	fmt.Fprintf(w, "conformance corpus-compare: %s (%d fonts: %d clean, %d expected-gap, %d failed, %d stale-gap, %d errors; diffs=%d expected=%d unexpected=%d stale=%d)\n",
		overall, report.TotalFonts, report.Clean, report.ExpectedGap, report.Failed, report.StaleGapFailed, report.Errors,
		report.TotalDiffs, report.ExpectedDiffs, report.UnexpectedDiffs, report.StaleGaps)
}

func writeCorpusCompareReportJSON(report corpusCompareReport, path string) error {
	if err := ensureNotSymlinkTarget(path); err != nil {
		return err
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmpFile, err := os.CreateTemp(filepath.Dir(path), ".ftgo-report-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	committed := false
	defer func() {
		if !committed {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmpFile.Write(data); err != nil {
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	if err := ensureNotSymlinkTarget(path); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	committed = true
	return nil
}

func parseCorpusCompareOptions(args []string, output io.Writer) (corpusCompareOptions, error) {
	var fontPaths stringValues
	var fontDirs stringValues
	opts := corpusCompareOptions{
		ReferenceEngine: "freetype",
		Corpus:          defaultCorpusCompareCorpus,
		PPEMList:        defaultCorpusComparePPEM,
		GlyphList:       defaultCorpusCompareGlyphs,
		CharList:        defaultCorpusCompareChars,
		LoadFlagList:    defaultCorpusCompareLoadFlags,
		RenderModeList:  defaultCorpusCompareRenderMode,
		Limit:           defaultCorpusCompareLimit,
		Compare:         compareOptions{MaxDiffs: 10},
	}

	fs := flag.NewFlagSet("corpus-compare", flag.ContinueOnError)
	fs.SetOutput(output)
	fs.Var(&fontPaths, "font", "font file to compare (TTF, OTF, TTC, OTC, PFB, PFA); repeatable")
	fs.Var(&fontDirs, "font-dir", "directory to scan for local fonts; repeatable")
	fs.Var(&fontDirs, "fontdir", "alias for -font-dir")
	fs.StringVar(&opts.RequestPath, "request", "", "optional request JSON file providing dump defaults and expected_gaps")
	fs.StringVar(&opts.OutputDir, "out-dir", "", "optional directory to save per-font reference and candidate JSON dumps")
	fs.StringVar(&opts.ReportJSONPath, "report-json", "", "optional file path to write machine-readable summary JSON")
	fs.StringVar(&opts.ReferenceEngine, "reference-engine", opts.ReferenceEngine, "reference engine: freetype (cgo) or go (self-check)")
	fs.StringVar(&opts.Corpus, "corpus", opts.Corpus, "corpus label recorded in each dump")
	fs.IntVar(&opts.FaceIndex, "face", 0, "face index for collections")
	fs.StringVar(&opts.PPEMList, "ppem", opts.PPEMList, "comma-separated pixel sizes (e.g. 12,16,24)")
	fs.StringVar(&opts.GlyphList, "glyphs", opts.GlyphList, "comma-separated glyph indices")
	fs.StringVar(&opts.CharList, "chars", opts.CharList, "comma-separated Unicode code points or characters")
	fs.StringVar(&opts.LoadFlagList, "load-flags", opts.LoadFlagList, "comma-separated load flag sets")
	fs.StringVar(&opts.RenderModeList, "render-mode", opts.RenderModeList, "comma-separated render modes")
	fs.BoolVar(&opts.IncludeBitmapBuffer, "include-bitmap-buffer", false, "include raw bitmap buffers as hex")
	fs.IntVar(&opts.Limit, "limit", opts.Limit, "maximum fonts to compare")
	fs.Int64Var(&opts.Compare.MetricTolerance, "metric-tolerance", 0, "allowed absolute 26.6 metric delta")
	fs.Int64Var(&opts.Compare.PointTolerance, "point-tolerance", 0, "allowed absolute 26.6 outline point delta")
	fs.BoolVar(&opts.Compare.AllowMissingBitmap, "allow-missing-bitmap", false, "do not fail when only one dump has bitmap data")
	fs.BoolVar(&opts.Compare.AllowMissingSlotMetrics, "allow-missing-slot-metrics", false, "do not fail when only one dump has rich glyph slot metrics")
	fs.BoolVar(&opts.Compare.AcceptExpectedGaps, "accept-expected-gaps", false, "treat expected_gaps annotations as passable known gaps")
	fs.BoolVar(&opts.Compare.FailStaleExpectedGaps, "fail-stale-expected-gaps", false, "fail when an expected_gaps entry matches no current diff")
	fs.IntVar(&opts.Compare.MaxDiffs, "max-diffs", opts.Compare.MaxDiffs, "maximum sample diffs to print per failing font")

	if err := fs.Parse(args); err != nil {
		return opts, err
	}
	opts.visited = visitedFlags(fs)

	engine, err := canonicalBatchEngine(opts.ReferenceEngine)
	if err != nil {
		return opts, err
	}
	opts.ReferenceEngine = engine
	if opts.Limit <= 0 {
		return opts, errors.New("-limit must be positive")
	}
	if opts.FaceIndex < 0 || opts.FaceIndex > maxFaceIndex {
		return opts, fmt.Errorf("invalid -face index %d: must be in [0, %d]", opts.FaceIndex, maxFaceIndex)
	}
	if opts.Compare.MetricTolerance < 0 || opts.Compare.PointTolerance < 0 {
		return opts, errors.New("tolerances must be non-negative")
	}

	opts.FontPaths = cleanPathList([]string(fontPaths))
	opts.FontDirs = cleanPathList([]string(fontDirs))
	if len(opts.FontPaths) == 0 && len(opts.FontDirs) == 0 {
		opts.FontPaths = defaultSystemFontFiles()
		opts.FontDirs = defaultSystemFontDirs()
	}
	opts.FontPaths = cleanPathList(opts.FontPaths)
	opts.FontDirs = cleanPathList(opts.FontDirs)
	return opts, nil
}

func corpusDumpArgs(opts corpusCompareOptions, fontPath string) []string {
	args := []string{
		"-font", fontPath,
		"-corpus", opts.Corpus,
	}
	if opts.RequestPath != "" {
		args = append(args, "-request", opts.RequestPath)
		if opts.visited["face"] {
			args = append(args, "-face", fmt.Sprint(opts.FaceIndex))
		}
		if opts.visited["ppem"] {
			args = append(args, "-ppem", opts.PPEMList)
		}
		if opts.visited["glyphs"] {
			args = append(args, "-glyphs", opts.GlyphList)
		}
		if opts.visited["chars"] {
			args = append(args, "-chars", opts.CharList)
		}
		if opts.visited["load-flags"] {
			args = append(args, "-load-flags", opts.LoadFlagList)
		}
		if opts.visited["render-mode"] {
			args = append(args, "-render-mode", opts.RenderModeList)
		}
		if opts.visited["include-bitmap-buffer"] {
			args = append(args, fmt.Sprintf("-include-bitmap-buffer=%t", opts.IncludeBitmapBuffer))
		}
		return args
	}

	args = append(args,
		"-face", fmt.Sprint(opts.FaceIndex),
		"-ppem", opts.PPEMList,
		"-glyphs", opts.GlyphList,
		"-chars", opts.CharList,
		"-load-flags", opts.LoadFlagList,
		"-render-mode", opts.RenderModeList,
	)
	if opts.IncludeBitmapBuffer {
		args = append(args, "-include-bitmap-buffer")
	}
	return args
}

func isCorpusFontPath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".ttf", ".otf", ".ttc", ".otc", ".pfb", ".pfa":
		return true
	default:
		return false
	}
}

func corpusFontFormat(path string) string {
	ext := strings.TrimPrefix(strings.ToUpper(filepath.Ext(path)), ".")
	if ext == "" {
		return "FONT"
	}
	return ext
}

func discoverCorpusFontFiles(fontPaths, dirs []string, limit int) ([]string, error) {
	if limit <= 0 {
		return nil, errors.New("limit must be positive")
	}
	seen := make(map[string]bool)
	var explicit []string
	var scanned []string

	for _, path := range cleanPathList(fontPaths) {
		info, err := os.Stat(path)
		if err != nil || info.IsDir() || !isCorpusFontPath(path) {
			continue
		}
		clean := filepath.Clean(path)
		if !seen[clean] {
			seen[clean] = true
			explicit = append(explicit, clean)
		}
	}

	for _, dir := range cleanPathList(dirs) {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || d == nil || d.IsDir() || !isCorpusFontPath(path) {
				return nil
			}
			clean := filepath.Clean(path)
			if !seen[clean] {
				seen[clean] = true
				scanned = append(scanned, clean)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(scanned)

	// Preserve caller-supplied -font order first, then deterministic sorted directory scan.
	fonts := append(explicit, scanned...)
	if len(fonts) > limit {
		fonts = fonts[:limit]
	}
	return fonts, nil
}
