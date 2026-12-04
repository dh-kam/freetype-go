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
			continue
		}

		var ligComps []int
		if f.gsub != nil {
			glyphs, ligComps = f.gsub.SubstituteRunDetailed(glyphs, scriptTag, run.Direction, glyphMasks)
		}
		if len(glyphs) == 0 {
			continue
		}

		origAdvFU := make([]int32, len(glyphs))
		gposPos := make([]layout.GlyphPosition, len(glyphs))
		for i, gid := range glyphs {
			if advFU, _, err := f.getGlyphMetricsFUnits(gid); err == nil {
				origAdvFU[i] = advFU
				gposPos[i].XAdvance = advFU
			}
		}

		if f.gpos != nil {
			f.gpos.PositionDefaultDetailedForRunWithLigCompsInto(glyphs, ligComps, scriptTag, run.Direction, gposPos)
			if run.Direction == layout.DirRTL {
				for a, b := 0, len(origAdvFU)-1; a < b; a, b = a+1, b-1 {
					origAdvFU[a], origAdvFU[b] = origAdvFU[b], origAdvFU[a]
				}
			}
		} else if run.Direction == layout.DirRTL {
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

		for i, gid := range glyphs {
			baseAdv26, _, _ := f.getGlyphMetricsLocked(gid)
			deltaXAdvFU := gposPos[i].XAdvance - origAdvFU[i]
			deltaYAdvFU := gposPos[i].YAdvance
			gposXAdv26 := f.scaleFUnitsX(deltaXAdvFU)
			gposYAdv26 := f.scaleFUnitsY(deltaYAdvFU)
			allGlyphs = append(allGlyphs, gid)
			allPositions = append(allPositions, ShapedPosition{
				XAdvance:     baseAdv26 + gposXAdv26,
				YAdvance:     gposYAdv26,
				XPlacement:   f.scaleFUnitsX(gposPos[i].XPlacement),
				YPlacement:   f.scaleFUnitsY(gposPos[i].YPlacement),
				GPOSXAdvance: gposXAdv26,
				GPOSYAdvance: gposYAdv26,
				XAdvanceFU:   gposPos[i].XAdvance,
				YAdvanceFU:   gposPos[i].YAdvance,
				XPlacementFU: gposPos[i].XPlacement,
				YPlacementFU: gposPos[i].YPlacement,
			})
		}
	}

	return allGlyphs, allPositions
}
