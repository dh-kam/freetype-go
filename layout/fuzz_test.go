package layout

import (
	"encoding/binary"
	"testing"
)

func fuzzMinimalGDEF() []byte {
	buf := make([]byte, 12)
	binary.BigEndian.PutUint32(buf[0:4], 0x00010000)
	return buf
}

func fuzzMinimalGSUB() []byte {
	// Minimal valid GSUB v1.0 with empty ScriptList, FeatureList, LookupList.
	buf := make([]byte, 16)
	binary.BigEndian.PutUint16(buf[0:2], 1)   // major
	binary.BigEndian.PutUint16(buf[2:4], 0)   // minor
	binary.BigEndian.PutUint16(buf[4:6], 10)  // scriptListOffset
	binary.BigEndian.PutUint16(buf[6:8], 12)  // featureListOffset
	binary.BigEndian.PutUint16(buf[8:10], 14) // lookupListOffset
	return buf
}

func FuzzParseAndShapeLayout(f *testing.F) {
	f.Add([]byte{})
	f.Add(fuzzMinimalGDEF())
	f.Add(fuzzMinimalGSUB())

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 256<<10 {
			t.Skip("keeping layout fuzz input bounded")
		}

		_, _ = ParseCoverage(data, 0)
		_, _ = ParseClassDef(data, 0)
		gdef, _ := ParseGDEF(data)

		// Build a short glyph run derived from the input.
		nGlyphs := 6
		if len(data) < nGlyphs {
			nGlyphs = len(data)
		}
		if nGlyphs == 0 {
			nGlyphs = 4
		}
		glyphs := make([]int, nGlyphs)
		masks := make([]uint32, nGlyphs)
		for i := 0; i < nGlyphs; i++ {
			if i < len(data) {
				glyphs[i] = int(data[i])
			} else {
				glyphs[i] = i + 1
			}
			masks[i] = FeatureMaskGlobal | FeatureMaskIsol
		}

		if gsub, err := ParseGSUB(data); err == nil && gsub != nil {
			gsub.GDEF = gdef
			_ = gsub.CollectOutputGlyphsForScripts([]uint32{TagScriptLatn, TagScriptArab, TagScriptHebr})
			outL, _ := gsub.SubstituteRunDetailed(glyphs, TagScriptLatn, DirLTR, masks)
			if len(outL) > GSUBGlyphLimit(len(glyphs)) {
				t.Fatalf("GSUB LTR output exceeded limit: got %d, limit %d", len(outL), GSUBGlyphLimit(len(glyphs)))
			}
			outR, _ := gsub.SubstituteRunDetailed(glyphs, TagScriptArab, DirRTL, masks)
			if len(outR) > GSUBGlyphLimit(len(glyphs)) {
				t.Fatalf("GSUB RTL output exceeded limit: got %d, limit %d", len(outR), GSUBGlyphLimit(len(glyphs)))
			}
		}

		if gpos, err := ParseGPOS(data); err == nil && gpos != nil {
			gpos.GDEF = gdef
			ligComps := make([]int, len(glyphs))
			pos := make([]GlyphPosition, len(glyphs))
			gpos.PositionDefaultDetailedForRunWithLigCompsInto(glyphs, ligComps, TagScriptLatn, DirLTR, pos)
			gpos.PositionDefaultDetailedForRunWithLigCompsInto(glyphs, ligComps, TagScriptArab, DirRTL, pos)
		}
	})
}

func FuzzBiDiAndArabic(f *testing.F) {
	f.Add("")
	f.Add("Hello, world! 123")
	f.Add("مرحبا بالعالم — العربية 2026")
	f.Add("مَرْحَباً (Hello 123) شָׁלוֹם עוֹלָם")
	f.Add("\u2067\u2066abc\u2069(123)\u202eשלום\u202c\u2069")
	f.Add("ا\u064e\u0651\u064b\u0650\u064f\u0652ب\u200dت\u200cث")

	f.Fuzz(func(t *testing.T, text string) {
		if len(text) > 8192 {
			t.Skip("keeping BiDi/Arabic fuzz input bounded")
		}

		_ = ResolveParagraphDirection(text)
		_ = DetectOpenTypeScriptTag(text)
		for _, dir := range []Direction{DirAuto, DirLTR, DirRTL} {
			runs := ItemizeRuns(text, dir)
			for _, run := range runs {
				if run.Start < 0 || run.End < run.Start || run.End > len(text) {
					t.Fatalf("ItemizeRuns returned out-of-bounds span [%d:%d] for len=%d", run.Start, run.End, len(text))
				}
				cp := []rune(text[run.Start:run.End])
				if len(cp) == 0 {
					continue
				}
				ReorderCombiningMarks(cp)
				_ = ArabicJoiningForms(cp)
				_ = ArabicJoiningMasks(cp)
				for _, r := range cp {
					_ = MirrorRune(r)
				}
			}
		}
	})
}
