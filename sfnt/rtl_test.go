package sfnt

import (
	"os"
	"testing"

	"github.com/dh-kam/freetype-go/core"
	"github.com/dh-kam/freetype-go/layout"
)

type wantShapedGlyph struct {
	gid int
	xa  int32
	xp  int32
	yp  int32
}

func loadSystemFontOrSkip(t *testing.T, path string) *Face {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("system font not available (%s): %v", path, err)
	}
	apiFace, err := LoadFaceIndex(nil, core.NewMemoryStream(data), 0)
	if err != nil {
		t.Fatalf("LoadFaceIndex(%s) failed: %v", path, err)
	}
	face, ok := apiFace.(*Face)
	if !ok {
		t.Fatalf("unexpected face type %T", apiFace)
	}
	if err := face.SetPixelSizes(64, 64); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}
	return face
}

func assertShapedEquals(t *testing.T, face *Face, text string, opts ShapeOptions, want []wantShapedGlyph) {
	t.Helper()
	gids, pos := face.ShapeWithOptions(text, opts)
	if len(gids) != len(want) || len(pos) != len(want) {
		t.Fatalf("ShapeWithOptions(%q): got %d glyphs %v, want %d glyphs %+v", text, len(gids), gids, len(want), want)
	}
	for i, w := range want {
		if gids[i] != w.gid || pos[i].XAdvanceFU != w.xa || pos[i].XPlacementFU != w.xp || pos[i].YPlacementFU != w.yp {
			t.Fatalf("ShapeWithOptions(%q)[%d] = {gid:%d xa:%d xp:%d yp:%d}, want {gid:%d xa:%d xp:%d yp:%d}",
				text, i, gids[i], pos[i].XAdvanceFU, pos[i].XPlacementFU, pos[i].YPlacementFU,
				w.gid, w.xa, w.xp, w.yp)
		}
	}
}

func TestShapeWithOptions_NotoNaskhArabic_HarfBuzzParity(t *testing.T) {
	face := loadSystemFontOrSkip(t, "/usr/share/fonts/truetype/noto/NotoNaskhArabic-Regular.ttf")
	opts := ShapeOptions{Direction: layout.DirAuto}

	t.Run("lam_alef", func(t *testing.T) {
		assertShapedEquals(t, face, "لا", opts, []wantShapedGlyph{
			{gid: 6, xa: 0, xp: 0, yp: 0},
			{gid: 450, xa: 518, xp: 0, yp: 0},
		})
	})

	t.Run("allah_ligature", func(t *testing.T) {
		assertShapedEquals(t, face, "الله", opts, []wantShapedGlyph{
			{gid: 1062, xa: 952, xp: 0, yp: 0},
			{gid: 3, xa: 238, xp: 0, yp: 0},
		})
	})

	t.Run("allah_vocalized_mark_to_ligature_component1", func(t *testing.T) {
		assertShapedEquals(t, face, "اللَّه", opts, []wantShapedGlyph{
			{gid: 1418, xa: 0, xp: 497, yp: 117},
			{gid: 1062, xa: 952, xp: 0, yp: 0},
			{gid: 3, xa: 238, xp: 0, yp: 0},
		})
	})

	t.Run("marhaba_vocalized_harakat", func(t *testing.T) {
		assertShapedEquals(t, face, "مَرْحَباً", opts, []wantShapedGlyph{
			{gid: 1404, xa: 0, xp: 33, yp: 270},
			{gid: 4, xa: 253, xp: 0, yp: 0},
			{gid: 37, xa: 292, xp: 0, yp: 0},
			{gid: 1416, xa: 0, xp: 209, yp: 134},
			{gid: 140, xa: 636, xp: 0, yp: 0},
			{gid: 1436, xa: 0, xp: 135, yp: 89},
			{gid: 212, xa: 404, xp: 0, yp: 0},
			{gid: 1416, xa: 0, xp: 166, yp: 110},
			{gid: 485, xa: 456, xp: 0, yp: 0},
		})
	})

	t.Run("marhaba_bil_alam", func(t *testing.T) {
		assertShapedEquals(t, face, "مرحبا بالعالم", opts, []wantShapedGlyph{
			{gid: 483, xa: 528}, {gid: 449, xa: 212}, {gid: 4, xa: 253},
			{gid: 309, xa: 414}, {gid: 449, xa: 212}, {gid: 4, xa: 253},
			{gid: 38, xa: 275}, {gid: 1364, xa: 221}, {gid: 4, xa: 253},
			{gid: 37, xa: 292}, {gid: 140, xa: 636}, {gid: 212, xa: 404},
			{gid: 485, xa: 456},
		})
	})

	t.Run("as_salamu_alaykum", func(t *testing.T) {
		assertShapedEquals(t, face, "السلام عليكم", opts, []wantShapedGlyph{
			{gid: 483, xa: 528}, {gid: 373, xa: 459}, {gid: 576, xa: 360},
			{gid: 447, xa: 245}, {gid: 310, xa: 505}, {gid: 1364, xa: 221},
			{gid: 482, xa: 489}, {gid: 1565, xa: 0}, {gid: 448, xa: 610},
			{gid: 249, xa: 663}, {gid: 449, xa: 212}, {gid: 3, xa: 238},
		})
	})

	t.Run("arabic_with_digits_2026", func(t *testing.T) {
		gids, pos := face.ShapeWithOptions("العربية 2026", opts)
		// "2026" is visually first (4 glyphs), then space + 7 Arabic glyphs = 12 total.
		if len(gids) != 12 || len(pos) != 12 {
			t.Fatalf("expected 12 glyphs for 'العربية 2026', got %d: %v", len(gids), gids)
		}
		g2, _ := face.GetGlyphIndex('2')
		g0, _ := face.GetGlyphIndex('0')
		g6, _ := face.GetGlyphIndex('6')
		if gids[0] != g2 || gids[1] != g0 || gids[2] != g2 || gids[3] != g6 {
			t.Fatalf("expected leading visual LTR digits '2026' (%d,%d,%d,%d), got %v", g2, g0, g2, g6, gids[:4])
		}
	})

	t.Run("default_ignorable_controls_strip_no_tofu_and_preserve_joining", func(t *testing.T) {
		// ZWNJ between two Beh letters forces both into isolated form (gid 35), with zero .notdef!
		gidsZWNJ, _ := face.ShapeWithOptions("ب\u200Cب", opts)
		if len(gidsZWNJ) != 2 || gidsZWNJ[0] != 35 || gidsZWNJ[1] != 35 {
			t.Fatalf("ZWNJ joining break = %v, want [35 35]", gidsZWNJ)
		}
		// ZWJ before Beh forces final form (gid 36), with zero .notdef!
		gidsZWJ, _ := face.ShapeWithOptions("\u200Dب", opts)
		if len(gidsZWJ) != 1 || gidsZWJ[0] != 36 {
			t.Fatalf("ZWJ joining force = %v, want [36]", gidsZWJ)
		}
		// RLM / LRI / RLI / PDI around Arabic produce zero .notdef glyphs.
		gidsCtrl, _ := face.ShapeWithOptions("\u200F\u2067مرحبا\u2069\u200E", opts)
		if len(gidsCtrl) != 5 {
			t.Fatalf("expected 5 glyphs after stripping BiDi controls, got %d: %v", len(gidsCtrl), gidsCtrl)
		}
		for i, gid := range gidsCtrl {
			if gid == 0 {
				t.Fatalf("unexpected .notdef tofu at index %d in %v", i, gidsCtrl)
			}
		}
	})
}

func TestShapeWithOptions_NotoSansAndKufiArabic_HarfBuzzParity(t *testing.T) {
	opts := ShapeOptions{Direction: layout.DirAuto}

	t.Run("NotoSansArabic", func(t *testing.T) {
		face := loadSystemFontOrSkip(t, "/usr/share/fonts/truetype/noto/NotoSansArabic-Regular.ttf")
		// Lam-Alef single ligature glyph (gid 704, adv 582)
		assertShapedEquals(t, face, "لا", opts, []wantShapedGlyph{
			{gid: 704, xa: 582, xp: 0, yp: 0},
		})
		// Vocalized Marhaba with RTL kerning on Hah (gid 417: hmtx 589 -> kerned 549!)
		assertShapedEquals(t, face, "مَرْحَباً", opts, []wantShapedGlyph{
			{gid: 299, xa: 0, xp: -50, yp: 257},
			{gid: 47, xa: 291, xp: 0, yp: 0},
			{gid: 104, xa: 343, xp: 0, yp: 0},
			{gid: 291, xa: 0, xp: 4, yp: -106},
			{gid: 417, xa: 549, xp: 0, yp: 0},
			{gid: 1217, xa: 0, xp: 35, yp: -107},
			{gid: 979, xa: 396, xp: 0, yp: 0},
			{gid: 291, xa: 0, xp: 142, yp: -100},
			{gid: 771, xa: 525, xp: 0, yp: 0},
		})
	})

	t.Run("NotoKufiArabic", func(t *testing.T) {
		face := loadSystemFontOrSkip(t, "/usr/share/fonts/truetype/noto/NotoKufiArabic-Regular.ttf")
		// Allah single presentation ligature (gid 587, adv 1569)
		assertShapedEquals(t, face, "الله", opts, []wantShapedGlyph{
			{gid: 587, xa: 1569, xp: 0, yp: 0},
		})
		assertShapedEquals(t, face, "مَرْحَباً", opts, []wantShapedGlyph{
			{gid: 679, xa: 0, xp: 146, yp: 39},
			{gid: 3, xa: 316, xp: 0, yp: 0},
			{gid: 24, xa: 341, xp: 0, yp: 0},
			{gid: 685, xa: 0, xp: 205, yp: -205},
			{gid: 123, xa: 580, xp: 0, yp: 0},
			{gid: 699, xa: 0, xp: 183, yp: -263},
			{gid: 177, xa: 359, xp: 0, yp: 0},
			{gid: 685, xa: 0, xp: 273, yp: -215},
			{gid: 404, xa: 574, xp: 0, yp: 0},
		})
	})
}

func TestShapeWithOptions_NotoHebrew_HarfBuzzParity(t *testing.T) {
	opts := ShapeOptions{Direction: layout.DirAuto}

	t.Run("NotoSansHebrew", func(t *testing.T) {
		face := loadSystemFontOrSkip(t, "/usr/share/fonts/truetype/noto/NotoSansHebrew-Regular.ttf")
		assertShapedEquals(t, face, "שלום עולם", opts, []wantShapedGlyph{
			{gid: 23, xa: 684}, {gid: 55, xa: 522}, {gid: 124, xa: 301},
			{gid: 10, xa: 593}, {gid: 106, xa: 270}, {gid: 23, xa: 684},
			{gid: 124, xa: 291, xp: -10}, {gid: 55, xa: 522}, {gid: 96, xa: 730},
		})
		// Both Qamats+ShinDot and ShinDot+Qamats normalize identically to HarfBuzz.
		wantShalom := []wantShapedGlyph{
			{gid: 23, xa: 684},
			{gid: 46, xa: 0, xp: 82},
			{gid: 124, xa: 291, xp: -10},
			{gid: 55, xa: 522},
			{gid: 79, xa: 0, xp: 227},
			{gid: 100, xa: 0, xp: 539},
			{gid: 96, xa: 730},
		}
		assertShapedEquals(t, face, "שָׁלוֹם", opts, wantShalom)
		assertShapedEquals(t, face, "שָׁלוֹם", opts, wantShalom)
	})

	t.Run("NotoSerifHebrew", func(t *testing.T) {
		face := loadSystemFontOrSkip(t, "/usr/share/fonts/truetype/noto/NotoSerifHebrew-Regular.ttf")
		assertShapedEquals(t, face, "שלום עולם", opts, []wantShapedGlyph{
			{gid: 23, xa: 582},
			{gid: 55, xa: 463, xp: -40},
			{gid: 124, xa: 306, xp: -20},
			{gid: 10, xa: 534},
			{gid: 106, xa: 260},
			{gid: 23, xa: 582},
			{gid: 124, xa: 326},
			{gid: 55, xa: 503},
			{gid: 96, xa: 727},
		})
		assertShapedEquals(t, face, "שָׁלוֹם", opts, []wantShapedGlyph{
			{gid: 23, xa: 582},
			{gid: 46, xa: 0, xp: -85},
			{gid: 124, xa: 326},
			{gid: 55, xa: 503},
			{gid: 79, xa: 0, xp: 178},
			{gid: 100, xa: 0, xp: 544},
			{gid: 96, xa: 727},
		})
	})
}

func TestShapeWithOptions_MixedBidiAndMirroredBrackets(t *testing.T) {
	face := loadSystemFontOrSkip(t, "/usr/share/fonts/truetype/noto/NotoSansArabic-Regular.ttf")
	text := "مرحبا (Hello 123) بالعالم"
	runs := layout.ItemizeRuns(text, layout.DirAuto)
	if len(runs) != 3 {
		t.Fatalf("expected 3 visual runs for %q, got %d: %+v", text, len(runs), runs)
	}
	// Run 0 is ") بالعالم" (RTL) -> ')' mirrors to '(' and appears right before "Hello 123" visually.
	// Run 2 is "مرحبا (" (RTL) -> '(' mirrors to ')' and appears right after "Hello 123" visually.
	gOpen, _ := face.GetGlyphIndex('(')
	gClose, _ := face.GetGlyphIndex(')')
	gids, pos := face.ShapeWithOptions(text, ShapeOptions{Direction: layout.DirAuto})
	if len(gids) != len(pos) || len(gids) == 0 {
		t.Fatalf("unexpected empty shape output")
	}
	if gOpen != 0 && gClose != 0 {
		openIdx, closeIdx := -1, -1
		for i, g := range gids {
			if g == gOpen && openIdx < 0 {
				openIdx = i
			}
			if g == gClose && closeIdx < 0 {
				closeIdx = i
			}
		}
		if openIdx < 0 || closeIdx < 0 || openIdx >= closeIdx {
			t.Fatalf("expected visual mirrored '(' before ')' around 'Hello 123', got openIdx=%d closeIdx=%d in %v", openIdx, closeIdx, gids)
		}
	}
}

func TestShapeWithOptions_LTRMatchesShapeDetailed(t *testing.T) {
	// Verify zero behavioral drift on pure LTR Latin text.
	face := loadSystemFontOrSkip(t, "/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf")
	for _, sample := range []string{"Hello, World!", "AVATAR To WA 0123456789", "a -> b != c"} {
		wantGIDs, wantPos := face.ShapeDetailed(sample)
		gotGIDs, gotPos := face.ShapeWithOptions(sample, ShapeOptions{Direction: layout.DirAuto})
		if len(gotGIDs) != len(wantGIDs) {
			t.Fatalf("LTR %q len mismatch: got %d want %d", sample, len(gotGIDs), len(wantGIDs))
		}
		for i := range wantGIDs {
			if gotGIDs[i] != wantGIDs[i] || gotPos[i] != wantPos[i] {
				t.Fatalf("LTR %q[%d] mismatch:\n got: gid=%d pos=%+v\nwant: gid=%d pos=%+v",
					sample, i, gotGIDs[i], gotPos[i], wantGIDs[i], wantPos[i])
			}
		}
	}
}

func TestShapeDetailed_SupportsAutoRTL(t *testing.T) {
	face := loadSystemFontOrSkip(t, "/usr/share/fonts/truetype/noto/NotoNaskhArabic-Regular.ttf")
	for _, sample := range []string{"مرحبا بالعالم", "بِسْمِ اللَّهِ الرَّحْمَٰنِ الرَّحِيمِ", "مرحبا (Hello 123) بالعالم"} {
		wantGIDs, wantPos := face.ShapeWithOptions(sample, ShapeOptions{Direction: layout.DirAuto})
		gotGIDs, gotPos := face.ShapeDetailed(sample)
		if len(gotGIDs) != len(wantGIDs) || len(gotGIDs) == 0 {
			t.Fatalf("ShapeDetailed(%q) len=%d, want %d", sample, len(gotGIDs), len(wantGIDs))
		}
		for i := range wantGIDs {
			if gotGIDs[i] != wantGIDs[i] || gotPos[i] != wantPos[i] {
				t.Fatalf("ShapeDetailed(%q)[%d] mismatch:\n got: gid=%d pos=%+v\nwant: gid=%d pos=%+v",
					sample, i, gotGIDs[i], gotPos[i], wantGIDs[i], wantPos[i])
			}
		}
	}
}

func TestShapeWithFallback_RTLVisualOrderAndScriptFallback(t *testing.T) {
	// Load bundled Noto Sans Arabic & Noto Sans Hebrew fallback fonts alongside a
	// Latin-only primary face (subsetted to ASCII via synthetic cmap wrapper).
	arabFace := loadSystemFontOrSkip(t, "../wasm/fonts/fallback/NotoSansArabic-Regular.ttf")
	hebrFace := loadSystemFontOrSkip(t, "../wasm/fonts/fallback/NotoSansHebrew-Regular.ttf")
	latinFace := loadSystemFontOrSkip(t, "/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf")
	// Restrict latinFace to Basic Latin + em-dash so Arabic & Hebrew must fall back.
	origCMap := latinFace.cmap
	latinFace.cmap = mapCMap{
		' ': origCMap.Lookup(' '),
		'!': origCMap.Lookup('!'),
		'—': origCMap.Lookup('—'),
		'H': origCMap.Lookup('H'),
		'e': origCMap.Lookup('e'),
		'l': origCMap.Lookup('l'),
		'o': origCMap.Lookup('o'),
		'2': origCMap.Lookup('2'),
		'0': origCMap.Lookup('0'),
		'6': origCMap.Lookup('6'),
	}

	faces := []*Face{latinFace, arabFace, hebrFace}

	// 1. RTL paragraph: "مرحبا بالعالم!"
	// Visual L->R order inside RTL run must be: "!" (face 0), "بالعالم" (face 1), " " (face 0), "مرحبا" (face 1).
	shapedAr := ShapeWithFallback(faces, "مرحبا بالعالم!", ShapeOptions{Direction: layout.DirRTL})
	if len(shapedAr) == 0 {
		t.Fatal("expected non-empty Arabic fallback shaping")
	}
	exclGID := int(latinFace.cmap.Lookup('!'))
	if shapedAr[0].FaceIndex != 0 || shapedAr[0].GlyphID != exclGID {
		t.Fatalf("leftmost RTL glyph = (face=%d, gid=%d), want '!' from primary (face=0, gid=%d)",
			shapedAr[0].FaceIndex, shapedAr[0].GlyphID, exclGID)
	}
	seenArab, seenSpace := 0, 0
	spaceGID := int(latinFace.cmap.Lookup(' '))
	for _, g := range shapedAr {
		if g.GlyphID == 0 {
			t.Fatalf("unexpected .notdef glyph in fallback output: %+v", g)
		}
		if g.FaceIndex == 1 {
			seenArab++
		}
		if g.FaceIndex == 0 && g.GlyphID == spaceGID {
			seenSpace++
		}
	}
	if seenArab < 10 || seenSpace != 1 {
		t.Fatalf("unexpected Arabic fallback counts: seenArab=%d seenSpace=%d", seenArab, seenSpace)
	}

	// 2. Mixed LTR + Arabic + Hebrew line: "Hello مرحبا שלום 2026!"
	shapedMix := ShapeWithFallback(faces, "Hello مرحبا שלום 2026!", ShapeOptions{Direction: layout.DirLTR})
	hasFace := [3]bool{}
	for _, g := range shapedMix {
		if g.GlyphID == 0 {
			t.Fatalf("unexpected .notdef glyph in mixed fallback output: %+v", g)
		}
		if g.FaceIndex >= 0 && g.FaceIndex < 3 {
			hasFace[g.FaceIndex] = true
		}
	}
	if !hasFace[0] || !hasFace[1] || !hasFace[2] {
		t.Fatalf("expected all 3 faces (Latin, Arabic, Hebrew) used in mixed line, got %v", hasFace)
	}
}
