package sfnt

import (
	"github.com/dh-kam/freetype-go/layout"
)

// ShapeOptions configures bidirectional multi-run text shaping.
type ShapeOptions struct {
	// Direction sets the base paragraph direction (DirAuto resolves via UAX #9 P2/P3).
	Direction layout.Direction
	// ScriptTag optionally forces an explicit 4-byte OpenType script tag across
	// all runs; when 0, each itemized run uses its own detected OpenType script.
	ScriptTag uint32
}

// ShapedFallbackGlyph pairs a shaped glyph ID and position with the index into
// the face fallback chain that produced it (0 = primary face).
type ShapedFallbackGlyph struct {
	FaceIndex int
	GlyphID   int
	Position  ShapedPosition
}

// shapePreparedRunLocked shapes a single already-mirrored, mark-reordered rune
// slice using f. Caller must hold f.mu.
func (f *Face) shapePreparedRunLocked(runRunes []rune, rawMasks []uint32, scriptTag uint32, dir layout.Direction, maxOutputGlyphs int, opsBudget *int) ([]int, []ShapedPosition) {
	glyphs := make([]int, 0, len(runRunes))
	var glyphMasks []uint32
	if rawMasks != nil {
		glyphMasks = make([]uint32, 0, len(runRunes))
	}
	for i, r := range runRunes {
		if layout.IsDefaultIgnorableBidiControl(r) {
			continue
		}
		gid, _ := f.GetGlyphIndex(r)
		glyphs = append(glyphs, gid)
		if rawMasks != nil {
			glyphMasks = append(glyphMasks, rawMasks[i])
		}
	}
	if len(glyphs) == 0 {
		return nil, nil
	}

	var ligComps []int
	if f.gsub != nil {
		glyphs, ligComps = f.gsub.SubstituteRunDetailedWithBudget(glyphs, scriptTag, dir, glyphMasks, maxOutputGlyphs, opsBudget)
	}
	if len(glyphs) == 0 {
		return nil, nil
	}

	origAdvFU := make([]int32, len(glyphs))
	gposPos := make([]layout.GlyphPosition, len(glyphs))
	for i, gid := range glyphs {
		// OpenType/HarfBuzz shaping reads base horizontal advances directly from
		// hmtx rather than traversing TrueType composite USE_MY_METRICS.
		if advFU, _, err := f.getGlyphMetricsFUnitsDirect(gid); err == nil {
			origAdvFU[i] = advFU
			gposPos[i].XAdvance = advFU
		}
	}

	if f.gpos != nil {
		f.gpos.PositionDefaultDetailedForRunWithLigCompsBudgetInto(glyphs, ligComps, scriptTag, dir, gposPos, opsBudget)
		if dir == layout.DirRTL {
			for a, b := 0, len(origAdvFU)-1; a < b; a, b = a+1, b-1 {
				origAdvFU[a], origAdvFU[b] = origAdvFU[b], origAdvFU[a]
			}
		}
	} else if dir == layout.DirRTL {
		for a, b := 0, len(glyphs)-1; a < b; a, b = a+1, b-1 {
			glyphs[a], glyphs[b] = glyphs[b], glyphs[a]
			gposPos[a], gposPos[b] = gposPos[b], gposPos[a]
			origAdvFU[a], origAdvFU[b] = origAdvFU[b], origAdvFU[a]
		}
	}

	// Legacy TrueType 'kern' fallback only when GPOS has no active 'kern'
	// feature for this run's script.
	if f.kern != nil && (f.gpos == nil || !f.gpos.HasKernFeatureForScript(scriptTag)) {
		for i := 0; i+1 < len(glyphs); i++ {
			kernFU := f.kern.Pair(glyphs[i], glyphs[i+1])
			if kernFU != 0 {
				gposPos[i].XAdvance += kernFU
			}
		}
	}

	f.syncSystemGenerationsLocked()
	outPositions := make([]ShapedPosition, len(glyphs))
	for i, gid := range glyphs {
		var baseAdv26 int32
		if metrics, ok := f.loadedMetrics[gid]; ok {
			baseAdv26 = metrics.advance
		} else {
			baseAdv26 = f.scaleFUnitsX(origAdvFU[i])
		}
		deltaXAdvFU := gposPos[i].XAdvance - origAdvFU[i]
		deltaYAdvFU := gposPos[i].YAdvance
		gposXAdv26 := f.scaleFUnitsX(deltaXAdvFU)
		gposYAdv26 := f.scaleFUnitsY(deltaYAdvFU)
		outPositions[i] = ShapedPosition{
			XAdvance:       baseAdv26 + gposXAdv26,
			YAdvance:       gposYAdv26,
			XPlacement:     f.scaleFUnitsX(gposPos[i].XPlacement),
			YPlacement:     f.scaleFUnitsY(gposPos[i].YPlacement),
			GPOSXAdvance:   gposXAdv26,
			GPOSYAdvance:   gposYAdv26,
			XAdvanceFU:     gposPos[i].XAdvance,
			YAdvanceFU:     gposPos[i].YAdvance,
			GPOSXAdvanceFU: deltaXAdvFU,
			XPlacementFU:   gposPos[i].XPlacement,
			YPlacementFU:   gposPos[i].YPlacement,
		}
	}
	return glyphs, outPositions
}

// ShapeWithOptions shapes text with UAX #9 BiDi itemization, bracket mirroring,
// canonical Hebrew/Arabic mark reordering, Arabic joining analysis, OpenType
// GSUB/GPOS, legacy kern fallback, and visual-order left-to-right output
// matching HarfBuzz.
func (f *Face) ShapeWithOptions(text string, opts ShapeOptions) ([]int, []ShapedPosition) {
	if len(text) == 0 {
		return nil, nil
	}

	runs := layout.ItemizeRuns(text, opts.Direction)
	if len(runs) == 0 {
		return nil, nil
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	allGlyphs := make([]int, 0, len(text))
	allPositions := make([]ShapedPosition, 0, len(text))
	maxTotalGlyphs := layout.GSUBGlyphLimit(len(text))
	opsBudget := layout.LayoutOpBudget(len(text))

	for _, run := range runs {
		runText := text[run.Start:run.End]
		if len(runText) == 0 {
			continue
		}

		scriptTag := run.Script
		if opts.ScriptTag != 0 {
			scriptTag = opts.ScriptTag
		}

		runRunes := []rune(runText)
		if run.Direction == layout.DirRTL {
			for i, r := range runRunes {
				runRunes[i] = layout.MirrorRune(r)
			}
		}

		// Reorder Hebrew/Arabic combining mark sequences to HarfBuzz canonical order
		// before GSUB/GPOS so mark ligatures and attachments match HarfBuzz.
		if scriptTag == layout.TagScriptArab || scriptTag == layout.TagScriptHebr || run.Direction == layout.DirRTL {
			layout.ReorderCombiningMarks(runRunes)
		}

		// Compute Arabic positional joining masks BEFORE stripping ZWJ/ZWNJ
		// so explicit joiners affect neighboring character forms.
		var rawMasks []uint32
		if scriptTag == layout.TagScriptArab {
			rawMasks = layout.ArabicJoiningMasks(runRunes)
		}

		remainingGlyphs := maxTotalGlyphs - len(allGlyphs)
		if remainingGlyphs < len(runRunes) {
			remainingGlyphs = len(runRunes)
		}
		glyphs, positions := f.shapePreparedRunLocked(runRunes, rawMasks, scriptTag, run.Direction, remainingGlyphs, &opsBudget)
		allGlyphs = append(allGlyphs, glyphs...)
		allPositions = append(allPositions, positions...)
	}

	return allGlyphs, allPositions
}

// ShapeWithFallback shapes text across an ordered font fallback chain
// (faces[0] = primary, faces[1:] = fallbacks), matching Chromium/HarfBuzz's
// per-BiDi-run font-fallback segmentation and visual sub-run ordering.
func ShapeWithFallback(faces []*Face, text string, opts ShapeOptions) []ShapedFallbackGlyph {
	if len(faces) == 0 || faces[0] == nil || len(text) == 0 {
		return nil
	}
	if len(faces) == 1 {
		gids, pos := faces[0].ShapeWithOptions(text, opts)
		out := make([]ShapedFallbackGlyph, len(gids))
		for i, gid := range gids {
			out[i] = ShapedFallbackGlyph{FaceIndex: 0, GlyphID: gid, Position: pos[i]}
		}
		return out
	}

	runs := layout.ItemizeRuns(text, opts.Direction)
	if len(runs) == 0 {
		return nil
	}

	resolveFace := func(r rune) int {
		for fi, face := range faces {
			if face == nil {
				continue
			}
			if gid, err := face.GetGlyphIndex(r); err == nil && gid != 0 {
				return fi
			}
		}
		return 0
	}

	type fontSubRun struct {
		faceIdx int
		start   int
		end     int
	}

	out := make([]ShapedFallbackGlyph, 0, len(text))
	maxTotalGlyphs := layout.GSUBGlyphLimit(len(text))
	opsBudget := layout.LayoutOpBudget(len(text))

	for _, run := range runs {
		runText := text[run.Start:run.End]
		if len(runText) == 0 {
			continue
		}

		scriptTag := run.Script
		if opts.ScriptTag != 0 {
			scriptTag = opts.ScriptTag
		}

		runRunes := []rune(runText)
		if run.Direction == layout.DirRTL {
			for i, r := range runRunes {
				runRunes[i] = layout.MirrorRune(r)
			}
		}

		if scriptTag == layout.TagScriptArab || scriptTag == layout.TagScriptHebr || run.Direction == layout.DirRTL {
			layout.ReorderCombiningMarks(runRunes)
		}

		var rawMasks []uint32
		if scriptTag == layout.TagScriptArab {
			rawMasks = layout.ArabicJoiningMasks(runRunes)
		}

		// Assign each rune to the first face in the chain that maps it.
		// Default-ignorable BiDi controls inherit their neighbor's face so they
		// do not split contiguous font runs.
		runeFaces := make([]int, len(runRunes))
		firstNonIgnorable := -1
		for i, r := range runRunes {
			if layout.IsDefaultIgnorableBidiControl(r) {
				runeFaces[i] = -1
				continue
			}
			fi := resolveFace(r)
			runeFaces[i] = fi
			if firstNonIgnorable < 0 {
				firstNonIgnorable = fi
			}
		}
		if firstNonIgnorable < 0 {
			continue
		}
		cur := firstNonIgnorable
		for i := range runeFaces {
			if runeFaces[i] < 0 {
				runeFaces[i] = cur
			} else {
				cur = runeFaces[i]
			}
		}

		// Group contiguous runes with the same resolved face.
		subRuns := make([]fontSubRun, 0, 4)
		segStart := 0
		for i := 1; i < len(runRunes); i++ {
			if runeFaces[i] != runeFaces[segStart] {
				subRuns = append(subRuns, fontSubRun{faceIdx: runeFaces[segStart], start: segStart, end: i})
				segStart = i
			}
		}
		subRuns = append(subRuns, fontSubRun{faceIdx: runeFaces[segStart], start: segStart, end: len(runRunes)})

		// In RTL BiDi runs, later logical sub-runs appear visually to the left of
		// earlier sub-runs; emit sub-runs in reverse order to maintain visual L->R order.
		emitSubRun := func(sr fontSubRun) {
			face := faces[sr.faceIdx]
			if face == nil {
				face = faces[0]
			}
			var subMasks []uint32
			if rawMasks != nil {
				subMasks = rawMasks[sr.start:sr.end]
			}
			remainingGlyphs := maxTotalGlyphs - len(out)
			if remainingGlyphs < sr.end-sr.start {
				remainingGlyphs = sr.end - sr.start
			}
			face.mu.Lock()
			glyphs, positions := face.shapePreparedRunLocked(runRunes[sr.start:sr.end], subMasks, scriptTag, run.Direction, remainingGlyphs, &opsBudget)
			face.mu.Unlock()
			for i, gid := range glyphs {
				out = append(out, ShapedFallbackGlyph{
					FaceIndex: sr.faceIdx,
					GlyphID:   gid,
					Position:  positions[i],
				})
			}
		}

		if run.Direction == layout.DirRTL {
			for i := len(subRuns) - 1; i >= 0; i-- {
				emitSubRun(subRuns[i])
			}
		} else {
			for i := 0; i < len(subRuns); i++ {
				emitSubRun(subRuns[i])
			}
		}
	}

	return out
}
