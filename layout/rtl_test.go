package layout

import (
	"encoding/binary"
	"testing"
)

func TestResolveParagraphDirection(t *testing.T) {
	tests := []struct {
		name string
		text string
		want Direction
	}{
		{"empty", "", DirLTR},
		{"digits_only", "12345 67890", DirLTR},
		{"latin", "Hello world", DirLTR},
		{"arabic", "مرحبا بالعالم", DirRTL},
		{"hebrew", "שלום עולם", DirRTL},
		{"leading_digits_then_arabic", "2026 العربية", DirRTL},
		{"leading_latin_then_arabic", "Hello مرحبا", DirLTR},
		{"leading_rlm_before_latin", "\u200FHello", DirRTL},
		{"leading_lrm_before_arabic", "\u200Eمرحبا", DirLTR},
		{"isolate_skipped_p2", "\u2067مرحبا\u2069 Hello", DirLTR},
		{"ltr_isolate_skipped_p2", "\u2066Hello\u2069 مرحبا", DirRTL},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ResolveParagraphDirection(tc.text); got != tc.want {
				t.Fatalf("ResolveParagraphDirection(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}
}

func TestMirrorRune(t *testing.T) {
	pairs := [][2]rune{
		{'(', ')'},
		{'[', ']'},
		{'{', '}'},
		{'<', '>'},
		{'«', '»'},
		{'‹', '›'},
		{'⟨', '⟩'},
		{'【', '】'},
		{'≤', '≥'},
	}
	for _, p := range pairs {
		if got := MirrorRune(p[0]); got != p[1] {
			t.Fatalf("MirrorRune(%q) = %q, want %q", p[0], got, p[1])
		}
		if got := MirrorRune(p[1]); got != p[0] {
			t.Fatalf("MirrorRune(%q) = %q, want %q", p[1], got, p[0])
		}
	}
	for _, r := range []rune{'A', '0', ' ', 'م', 'ש', '-'} {
		if got := MirrorRune(r); got != r {
			t.Fatalf("MirrorRune(%q) = %q, want unchanged", r, got)
		}
	}
}

func TestItemizeRuns(t *testing.T) {
	type wantRun struct {
		text   string
		dir    Direction
		script uint32
	}

	check := func(t *testing.T, text string, base Direction, want []wantRun) {
		t.Helper()
		got := ItemizeRuns(text, base)
		if len(got) != len(want) {
			t.Fatalf("ItemizeRuns(%q, %v): got %d runs %+v, want %d runs %+v", text, base, len(got), got, len(want), want)
		}
		for i, w := range want {
			gotText := text[got[i].Start:got[i].End]
			if gotText != w.text || got[i].Direction != w.dir || got[i].Script != w.script {
				t.Fatalf("ItemizeRuns(%q, %v) run[%d] = {%q, %v, 0x%x}, want {%q, %v, 0x%x}",
					text, base, i, gotText, got[i].Direction, got[i].Script, w.text, w.dir, w.script)
			}
		}
	}

	t.Run("pure_latin", func(t *testing.T) {
		check(t, "Hello, world 123!", DirAuto, []wantRun{
			{"Hello, world 123!", DirLTR, TagScriptLatn},
		})
	})

	t.Run("pure_arabic", func(t *testing.T) {
		check(t, "مرحبا بالعالم", DirAuto, []wantRun{
			{"مرحبا بالعالم", DirRTL, TagScriptArab},
		})
	})

	t.Run("pure_hebrew", func(t *testing.T) {
		check(t, "שלום עולם", DirAuto, []wantRun{
			{"שלום עולם", DirRTL, TagScriptHebr},
		})
	})

	t.Run("arabic_with_digits", func(t *testing.T) {
		// Visual left-to-right: "2026" (LTR) on left, "العربية " (RTL) on right.
		check(t, "العربية 2026", DirAuto, []wantRun{
			{"2026", DirLTR, 0},
			{"العربية ", DirRTL, TagScriptArab},
		})
	})

	t.Run("arabic_with_mirrored_brackets_and_english", func(t *testing.T) {
		// UAX #9 N0 keeps '(' and ')' in RTL level 1 so they mirror around "Hello 123".
		check(t, "مرحبا (Hello 123) بالعالم", DirAuto, []wantRun{
			{") بالعالم", DirRTL, TagScriptArab},
			{"Hello 123", DirLTR, TagScriptLatn},
			{"مرحبا (", DirRTL, TagScriptArab},
		})
	})

	t.Run("ltr_with_embedded_hebrew_and_digits", func(t *testing.T) {
		check(t, "Hello שלום 123", DirAuto, []wantRun{
			{"Hello ", DirLTR, TagScriptLatn},
			{"123", DirLTR, 0},
			{"שלום ", DirRTL, TagScriptHebr},
		})
	})

	t.Run("ltr_with_embedded_hebrew_word", func(t *testing.T) {
		check(t, "Hello שלום world", DirAuto, []wantRun{
			{"Hello ", DirLTR, TagScriptLatn},
			{"שלום", DirRTL, TagScriptHebr},
			{" world", DirLTR, TagScriptLatn},
		})
	})

	t.Run("explicit_rlo_override", func(t *testing.T) {
		// RLO forces "ABC" to RTL level 1.
		text := "\u202EABC\u202C"
		got := ItemizeRuns(text, DirLTR)
		if len(got) == 0 {
			t.Fatalf("expected non-empty runs")
		}
		foundRTL := false
		for _, r := range got {
			if r.Direction == DirRTL && r.Level == 1 {
				foundRTL = true
			}
		}
		if !foundRTL {
			t.Fatalf("expected RTL run under RLO override, got %+v", got)
		}
	})

	t.Run("mixed_arabic_and_hebrew_splits_scripts", func(t *testing.T) {
		// Both RTL level 1, split by script tag, then visually reversed.
		check(t, "مرحبا שלום", DirRTL, []wantRun{
			{"שלום", DirRTL, TagScriptHebr},
			{"مرحبا ", DirRTL, TagScriptArab},
		})
	})
}

func TestArabicJoiningAnalysis(t *testing.T) {
	if got := ArabicJoiningType('ب'); got != JoiningD {
		t.Fatalf("Beh joining type = %v, want JoiningD", got)
	}
	if got := ArabicJoiningType('ا'); got != JoiningR {
		t.Fatalf("Alef joining type = %v, want JoiningR", got)
	}
	if got := ArabicJoiningType('\u0640'); got != JoiningC {
		t.Fatalf("Tatweel joining type = %v, want JoiningC", got)
	}
	if got := ArabicJoiningType('\u200D'); got != JoiningC {
		t.Fatalf("ZWJ joining type = %v, want JoiningC", got)
	}
	if got := ArabicJoiningType('\u200C'); got != JoiningU {
		t.Fatalf("ZWNJ joining type = %v, want JoiningU", got)
	}
	if got := ArabicJoiningType('\u064E'); got != JoiningT {
		t.Fatalf("Fatha joining type = %v, want JoiningT", got)
	}
	if got := ArabicJoiningType('\u0750'); got != JoiningD {
		t.Fatalf("Arabic Supplement U+0750 joining type = %v, want JoiningD", got)
	}
	if got := ArabicJoiningType('\u08A0'); got != JoiningD {
		t.Fatalf("Arabic Extended-A U+08A0 joining type = %v, want JoiningD", got)
	}

	tests := []struct {
		name string
		text string
		want []ArabicForm
	}{
		{
			name: "marhaba",
			text: "مرحبا",
			want: []ArabicForm{ArabicFormInit, ArabicFormFina, ArabicFormInit, ArabicFormMedi, ArabicFormFina},
		},
		{
			name: "marhaba_with_marks_transparent",
			text: "مَرْحَباً",
			want: []ArabicForm{
				ArabicFormInit, ArabicFormNone,
				ArabicFormFina, ArabicFormNone,
				ArabicFormInit, ArabicFormNone,
				ArabicFormMedi,
				ArabicFormFina, ArabicFormNone,
			},
		},
		{
			name: "lam_alef",
			text: "لا",
			want: []ArabicForm{ArabicFormInit, ArabicFormFina},
		},
		{
			name: "allah",
			text: "الله",
			want: []ArabicForm{ArabicFormIsol, ArabicFormInit, ArabicFormMedi, ArabicFormFina},
		},
		{
			name: "zwnj_breaks_joining",
			text: "ب\u200Cب",
			want: []ArabicForm{ArabicFormIsol, ArabicFormNone, ArabicFormIsol},
		},
		{
			name: "zwj_forces_joining",
			text: "\u200Dب\u200D",
			want: []ArabicForm{ArabicFormNone, ArabicFormMedi, ArabicFormNone},
		},
		{
			name: "tatweel_causes_joining",
			text: "ب\u0640ب",
			want: []ArabicForm{ArabicFormInit, ArabicFormNone, ArabicFormFina},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ArabicJoiningForms([]rune(tc.text))
			if len(got) != len(tc.want) {
				t.Fatalf("ArabicJoiningForms(%q) len = %d, want %d", tc.text, len(got), len(tc.want))
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("ArabicJoiningForms(%q)[%d] = %v, want %v (full: %v)", tc.text, i, got[i], tc.want[i], got)
				}
			}
		})
	}
}

func TestReorderCombiningMarks(t *testing.T) {
	// Hebrew: Shin + Qamats + Dagesh + Shin dot -> Shin + Shin dot + Dagesh + Qamats
	heb := []rune{'\u05E9', '\u05B8', '\u05BC', '\u05C1'}
	ReorderCombiningMarks(heb)
	wantHeb := []rune{'\u05E9', '\u05C1', '\u05BC', '\u05B8'}
	for i := range wantHeb {
		if heb[i] != wantHeb[i] {
			t.Fatalf("Hebrew mark reorder = %U, want %U", heb, wantHeb)
		}
	}

	// Arabic: Sheen + Fatha + Shadda -> Sheen + Shadda + Fatha
	arab := []rune{'\u0634', '\u064E', '\u0651'}
	ReorderCombiningMarks(arab)
	wantArab := []rune{'\u0634', '\u0651', '\u064E'}
	for i := range wantArab {
		if arab[i] != wantArab[i] {
			t.Fatalf("Arabic mark reorder = %U, want %U", arab, wantArab)
		}
	}
}

func TestGSUB_SubstituteRunPerGlyphArabicMasksAndStages(t *testing.T) {
	// Build a minimal GSUB table for script "arab" with 3 features:
	//   0: "init" -> lookup 0 (SingleSubst: 10 -> 110)
	//   1: "fina" -> lookup 1 (SingleSubst: 10 -> 210, 20 -> 220)
	//   2: "rlig" -> lookup 2 (LigatureSubst: 110 + 220 -> 999)
	// Note: lookup 2 is placed AFTER 0 and 1, and even if feature order varies,
	// HarfBuzz stage order guarantees init/fina apply only to masked glyphs BEFORE rlig!
	data := make([]byte, 256)
	binary.BigEndian.PutUint16(data[0:2], 1)   // major
	binary.BigEndian.PutUint16(data[2:4], 0)   // minor
	binary.BigEndian.PutUint16(data[4:6], 10)  // ScriptList at 10
	binary.BigEndian.PutUint16(data[6:8], 40)  // FeatureList at 40
	binary.BigEndian.PutUint16(data[8:10], 90) // LookupList at 90

	// ScriptList at 10: 1 script "arab" -> offset 8 (abs 18)
	binary.BigEndian.PutUint16(data[10:12], 1)
	binary.BigEndian.PutUint32(data[12:16], TagScriptArab)
	binary.BigEndian.PutUint16(data[16:18], 8)
	// ScriptTable at 18: defaultLangSys at 4 (abs 22), langSysCount=0
	binary.BigEndian.PutUint16(data[18:20], 4)
	binary.BigEndian.PutUint16(data[20:22], 0)
	// LangSys at 22: lookupOrder=0, req=0xffff, featureCount=3 -> [0, 1, 2]
	binary.BigEndian.PutUint16(data[22:24], 0)
	binary.BigEndian.PutUint16(data[24:26], 0xffff)
	binary.BigEndian.PutUint16(data[26:28], 3)
	binary.BigEndian.PutUint16(data[28:30], 0)
	binary.BigEndian.PutUint16(data[30:32], 1)
	binary.BigEndian.PutUint16(data[32:34], 2)

	// FeatureList at 40: 3 features (init, fina, rlig)
	binary.BigEndian.PutUint16(data[40:42], 3)
	// Feature 0: init -> rel 20 (abs 60)
	binary.BigEndian.PutUint32(data[42:46], TagFeatInit)
	binary.BigEndian.PutUint16(data[46:48], 20)
	// Feature 1: fina -> rel 26 (abs 66)
	binary.BigEndian.PutUint32(data[48:52], TagFeatFina)
	binary.BigEndian.PutUint16(data[52:54], 26)
	// Feature 2: rlig -> rel 32 (abs 72)
	binary.BigEndian.PutUint32(data[54:58], TagFeatRlig)
	binary.BigEndian.PutUint16(data[58:60], 32)
	// FeatureTables at 60, 66, 72
	binary.BigEndian.PutUint16(data[62:64], 1)
	binary.BigEndian.PutUint16(data[64:66], 0) // init -> lookup 0
	binary.BigEndian.PutUint16(data[68:70], 1)
	binary.BigEndian.PutUint16(data[70:72], 1) // fina -> lookup 1
	binary.BigEndian.PutUint16(data[74:76], 1)
	binary.BigEndian.PutUint16(data[76:78], 2) // rlig -> lookup 2

	// LookupList at 90: 3 lookups at 100, 120, 150
	putLookupList(data, 90, 100, 120, 150)

	// Lookup 0 (Type 1 SingleSubst) at 100 -> subtable at 108
	putLookupTable(data, 100, 1, 108)
	// SingleSubst Format 1 at 108: coverage at +6 (114), delta +100
	binary.BigEndian.PutUint16(data[108:110], 1)
	binary.BigEndian.PutUint16(data[110:112], 6)
	binary.BigEndian.PutUint16(data[112:114], 100)
	putCoverageFormat1(data, 114, 10)

	// Lookup 1 (Type 1 SingleSubst) at 120 -> subtable at 128
	putLookupTable(data, 120, 1, 128)
	// SingleSubst Format 1 at 128: coverage at +6 (134), delta +200
	binary.BigEndian.PutUint16(data[128:130], 1)
	binary.BigEndian.PutUint16(data[130:132], 6)
	binary.BigEndian.PutUint16(data[132:134], 200)
	putCoverageFormat1(data, 134, 10, 20)

	// Lookup 2 (Type 4 LigatureSubst) at 150 -> subtable at 158
	putLookupTable(data, 150, 4, 158)
	// LigatureSubst Format 1 at 158: cov at +8 (166), ligSetCount=1, ligSetOff=+14 (172)
	binary.BigEndian.PutUint16(data[158:160], 1)
	binary.BigEndian.PutUint16(data[160:162], 8)
	binary.BigEndian.PutUint16(data[162:164], 1)
	binary.BigEndian.PutUint16(data[164:166], 14)
	putCoverageFormat1(data, 166, 110)
	// LigatureSet at 172: ligCount=1, ligOff=+4 (176)
	binary.BigEndian.PutUint16(data[172:174], 1)
	binary.BigEndian.PutUint16(data[174:176], 4)
	// Ligature at 176: ligGlyph=999, compCount=2, comp[1]=220
	binary.BigEndian.PutUint16(data[176:178], 999)
	binary.BigEndian.PutUint16(data[178:180], 2)
	binary.BigEndian.PutUint16(data[180:182], 220)

	gsub, err := ParseGSUB(data)
	if err != nil {
		t.Fatalf("ParseGSUB failed: %v", err)
	}

	// Case 1: [10 (init), 20 (fina)] -> init turns 10->110, fina turns 20->220, rlig ligates -> [999]!
	// Crucially, fina must NOT touch glyph 0 (10) because glyph 0 only carries FeatureMaskInit!
	got := gsub.SubstituteRun([]uint16{10, 20}, TagScriptArab, DirRTL, []uint32{
		FeatureMaskGlobal | FeatureMaskInit,
		FeatureMaskGlobal | FeatureMaskFina,
	})
	if len(got) != 1 || got[0] != 999 {
		t.Fatalf("SubstituteRun([10(init), 20(fina)]) = %v, want [999]", got)
	}

	// Case 2: [10 (fina), 20 (isol)] -> fina turns 10->210, 20 stays 20 (no ligature)!
	got2 := gsub.SubstituteRun([]uint16{10, 20}, TagScriptArab, DirRTL, []uint32{
		FeatureMaskGlobal | FeatureMaskFina,
		FeatureMaskGlobal | FeatureMaskIsol,
	})
	if len(got2) != 2 || got2[0] != 210 || got2[1] != 20 {
		t.Fatalf("SubstituteRun([10(fina), 20(isol)]) = %v, want [210 20]", got2)
	}
}

func TestGPOS_RTLCursiveChainingAndRightToLeftFlag(t *testing.T) {
	// Build a 3-glyph RTL CursivePos lookup with LookupFlagRightToLeft (0x0001):
	//   Glyph 100 (adv 500): exit=(100, 50)
	//   Glyph 101 (adv 400): entry=(350, 20), exit=(80, 60)
	//   Glyph 102 (adv 300): entry=(260, 10)
	// With LookupFlagRightToLeft:
	//   - Glyph 102 is anchored to baseline (YPlacement = 0)
	//   - Glyph 101 chains to 102: Y = entry102.Y - exit101.Y = 10 - 60 = -50
	//   - Glyph 100 chains to 101: Y = (entry101.Y - exit100.Y) + Y[101] = (20 - 50) + (-50) = -80
	// Horizontal RTL cursive advance/placement:
	//   Pair (100, 101): d0 = 100 -> adv[0]=400, xp[0]=-100; adv[1]=350
	//   Pair (101, 102): d1 = 80  -> adv[1]=270, xp[1]=-80;  adv[2]=260
	data := make([]byte, 256)
	binary.BigEndian.PutUint16(data[0:2], 1)
	binary.BigEndian.PutUint16(data[2:4], 0)
	binary.BigEndian.PutUint16(data[4:6], 10)  // ScriptList
	binary.BigEndian.PutUint16(data[6:8], 40)  // FeatureList
	binary.BigEndian.PutUint16(data[8:10], 70) // LookupList

	// ScriptList at 10: "arab" -> 18 -> LangSys at 22 -> feature 0
	binary.BigEndian.PutUint16(data[10:12], 1)
	binary.BigEndian.PutUint32(data[12:16], TagScriptArab)
	binary.BigEndian.PutUint16(data[16:18], 8)
	binary.BigEndian.PutUint16(data[18:20], 4)
	binary.BigEndian.PutUint16(data[24:26], 0xffff)
	binary.BigEndian.PutUint16(data[26:28], 1)
	binary.BigEndian.PutUint16(data[28:30], 0)

	// FeatureList at 40: "curs" -> rel 8 (abs 48) -> lookup 0
	binary.BigEndian.PutUint16(data[40:42], 1)
	binary.BigEndian.PutUint32(data[42:46], 0x63757273) // "curs"
	binary.BigEndian.PutUint16(data[46:48], 8)
	binary.BigEndian.PutUint16(data[50:52], 1)
	binary.BigEndian.PutUint16(data[52:54], 0)

	// LookupList at 70 -> Lookup 0 at 80 (Type 3, Flag LookupFlagRightToLeft) -> subtable at 90
	putLookupList(data, 70, 80)
	binary.BigEndian.PutUint16(data[80:82], 3)
	binary.BigEndian.PutUint16(data[82:84], LookupFlagRightToLeft)
	binary.BigEndian.PutUint16(data[84:86], 1)
	binary.BigEndian.PutUint16(data[86:88], 10) // rel 10 -> abs 90

	// CursivePos Format 1 at 90: cov at +18 (108), count=3
	// Records at 96..108 (3 * 4 bytes)
	binary.BigEndian.PutUint16(data[90:92], 1)
	binary.BigEndian.PutUint16(data[92:94], 18)
	binary.BigEndian.PutUint16(data[94:96], 3)
	// Glyph 100: entry=0, exit=+30 (120)
	binary.BigEndian.PutUint16(data[96:98], 0)
	binary.BigEndian.PutUint16(data[98:100], 30)
	// Glyph 101: entry=+36 (126), exit=+42 (132)
	binary.BigEndian.PutUint16(data[100:102], 36)
	binary.BigEndian.PutUint16(data[102:104], 42)
	// Glyph 102: entry=+48 (138), exit=0
	binary.BigEndian.PutUint16(data[104:106], 48)
	binary.BigEndian.PutUint16(data[106:108], 0)
	putCoverageFormat1(data, 108, 100, 101, 102)

	putAnchor := func(off int, x, y int16) {
		binary.BigEndian.PutUint16(data[off:off+2], 1)
		binary.BigEndian.PutUint16(data[off+2:off+4], uint16(x))
		binary.BigEndian.PutUint16(data[off+4:off+6], uint16(y))
	}
	putAnchor(120, 100, 50) // 100 exit
	putAnchor(126, 350, 20) // 101 entry
	putAnchor(132, 80, 60)  // 101 exit
	putAnchor(138, 260, 10) // 102 entry

	gpos, err := ParseGPOS(data)
	if err != nil {
		t.Fatalf("ParseGPOS failed: %v", err)
	}

	glyphs := []int{100, 101, 102}
	positions := []GlyphPosition{
		{XAdvance: 500},
		{XAdvance: 400},
		{XAdvance: 300},
	}
	gpos.PositionDefaultDetailedForRunInto(glyphs, TagScriptArab, DirRTL, positions)

	// Reversed to visual order: [102, 101, 100]
	if glyphs[0] != 102 || glyphs[1] != 101 || glyphs[2] != 100 {
		t.Fatalf("visual glyphs = %v, want [102 101 100]", glyphs)
	}
	// Visual 0 = glyph 102: adv=260, xp=0, yp=0
	if positions[0].XAdvance != 260 || positions[0].XPlacement != 0 || positions[0].YPlacement != 0 {
		t.Fatalf("visual[0] (gid 102) = %+v, want {XA:260 XP:0 YP:0}", positions[0])
	}
	// Visual 1 = glyph 101: adv=270, xp=-80, yp=-50
	if positions[1].XAdvance != 270 || positions[1].XPlacement != -80 || positions[1].YPlacement != -50 {
		t.Fatalf("visual[1] (gid 101) = %+v, want {XA:270 XP:-80 YP:-50}", positions[1])
	}
	// Visual 2 = glyph 100: adv=400, xp=-100, yp=-80
	if positions[2].XAdvance != 400 || positions[2].XPlacement != -100 || positions[2].YPlacement != -80 {
		t.Fatalf("visual[2] (gid 100) = %+v, want {XA:400 XP:-100 YP:-80}", positions[2])
	}
}
