package layout

import (
	"cmp"
	"slices"
)

import "unicode"

// JoiningType classifies characters per Unicode ArabicShaping.txt.
type JoiningType uint8

const (
	JoiningU JoiningType = iota // Non-joining
	JoiningT                    // Transparent (combining marks, format controls)
	JoiningR                    // Right-joining (joins with preceding character)
	JoiningD                    // Dual-joining (joins on both sides)
	JoiningC                    // Join-causing (Tatweel, ZWJ)
	JoiningL                    // Left-joining (joins with following character)
)

// ArabicForm represents the resolved positional joining form of a rune.
type ArabicForm uint8

const (
	ArabicFormNone ArabicForm = iota
	ArabicFormIsol
	ArabicFormInit
	ArabicFormMedi
	ArabicFormFina
)

// Feature mask bitflags used during masked OpenType GSUB execution.
const (
	FeatureMaskGlobal uint32 = 1 << 0
	FeatureMaskIsol   uint32 = 1 << 1
	FeatureMaskInit   uint32 = 1 << 2
	FeatureMaskMedi   uint32 = 1 << 3
	FeatureMaskFina   uint32 = 1 << 4
)

// OpenType script & feature tags commonly used in Arabic/Hebrew/RTL shaping.
const (
	TagScriptArab uint32 = 0x61726162 // "arab"
	TagScriptHebr uint32 = 0x68656272 // "hebr"
	TagScriptLatn uint32 = 0x6c61746e // "latn"

	TagFeatCcmp uint32 = 0x63636d70 // "ccmp"
	TagFeatLocl uint32 = 0x6c6f636c // "locl"
	TagFeatLtra uint32 = 0x6c747261 // "ltra"
	TagFeatLtrm uint32 = 0x6c74726d // "ltrm"
	TagFeatRtla uint32 = 0x72746c61 // "rtla"
	TagFeatIsol uint32 = 0x69736f6c // "isol"
	TagFeatFina uint32 = 0x66696e61 // "fina"
	TagFeatMedi uint32 = 0x6d656469 // "medi"
	TagFeatInit uint32 = 0x696e6974 // "init"
	TagFeatRlig uint32 = 0x726c6967 // "rlig"
	TagFeatRclt uint32 = 0x72636c74 // "rclt"
	TagFeatCalt uint32 = 0x63616c74 // "calt"
	TagFeatLiga uint32 = 0x6c696761 // "liga"
	TagFeatClig uint32 = 0x636c6967 // "clig"
	TagFeatMset uint32 = 0x6d736574 // "mset"
)

type joiningRange struct {
	lo rune
	hi rune
	jt JoiningType
}

// Sorted non-JoiningU ranges from Unicode ArabicShaping.txt covering:
// - Arabic (U+0600..U+06FF)
// - Arabic Supplement (U+0750..U+077F)
// - Arabic Extended-B & Extended-A (U+0870..U+08FF)
var arabicJoiningRanges = []joiningRange{
	// Arabic (U+0600..U+06FF)
	{0x0610, 0x061A, JoiningT},
	{0x061C, 0x061C, JoiningT},
	{0x0620, 0x0620, JoiningD},
	{0x0622, 0x0625, JoiningR},
	{0x0626, 0x0626, JoiningD},
	{0x0627, 0x0627, JoiningR},
	{0x0628, 0x0628, JoiningD},
	{0x0629, 0x0629, JoiningR},
	{0x062A, 0x062E, JoiningD},
	{0x062F, 0x0632, JoiningR},
	{0x0633, 0x063F, JoiningD},
	{0x0640, 0x0640, JoiningC}, // ARABIC TATWEEL
	{0x0641, 0x0647, JoiningD},
	{0x0648, 0x0648, JoiningR},
	{0x0649, 0x064A, JoiningD},
	{0x064B, 0x065F, JoiningT},
	{0x066E, 0x066F, JoiningD},
	{0x0670, 0x0670, JoiningT},
	{0x0671, 0x0673, JoiningR},
	{0x0675, 0x0677, JoiningR},
	{0x0678, 0x0687, JoiningD},
	{0x0688, 0x0699, JoiningR},
	{0x069A, 0x06BF, JoiningD},
	{0x06C0, 0x06C0, JoiningR},
	{0x06C1, 0x06C2, JoiningD},
	{0x06C3, 0x06CB, JoiningR},
	{0x06CC, 0x06CC, JoiningD},
	{0x06CD, 0x06CD, JoiningR},
	{0x06CE, 0x06CE, JoiningD},
	{0x06CF, 0x06CF, JoiningR},
	{0x06D0, 0x06D1, JoiningD},
	{0x06D2, 0x06D3, JoiningR},
	{0x06D5, 0x06D5, JoiningR},
	{0x06D6, 0x06DC, JoiningT},
	{0x06DF, 0x06E4, JoiningT},
	{0x06E7, 0x06E8, JoiningT},
	{0x06EA, 0x06ED, JoiningT},
	{0x06EE, 0x06EF, JoiningR},
	{0x06FA, 0x06FC, JoiningD},
	{0x06FF, 0x06FF, JoiningD},

	// Arabic Supplement (U+0750..U+077F)
	{0x0750, 0x0758, JoiningD},
	{0x0759, 0x075B, JoiningR},
	{0x075C, 0x076A, JoiningD},
	{0x076B, 0x076C, JoiningR},
	{0x076D, 0x0770, JoiningD},
	{0x0771, 0x0771, JoiningR},
	{0x0772, 0x0772, JoiningD},
	{0x0773, 0x0774, JoiningR},
	{0x0775, 0x0777, JoiningD},
	{0x0778, 0x0779, JoiningR},
	{0x077A, 0x077F, JoiningD},

	// Arabic Extended-B & Extended-A (U+0870..U+08FF)
	{0x0870, 0x0882, JoiningR},
	{0x0883, 0x0885, JoiningC},
	{0x0886, 0x0886, JoiningD},
	{0x0889, 0x088D, JoiningD},
	{0x088E, 0x088E, JoiningR},
	{0x088F, 0x088F, JoiningD},
	{0x0897, 0x089F, JoiningT},
	{0x08A0, 0x08A9, JoiningD},
	{0x08AA, 0x08AC, JoiningR},
	{0x08AE, 0x08AE, JoiningR},
	{0x08AF, 0x08B0, JoiningD},
	{0x08B1, 0x08B2, JoiningR},
	{0x08B3, 0x08B8, JoiningD},
	{0x08B9, 0x08B9, JoiningR},
	{0x08BA, 0x08C8, JoiningD},
	{0x08CA, 0x08E1, JoiningT},
	{0x08E3, 0x08FF, JoiningT},
}

// ArabicJoiningType returns the Unicode ArabicShaping.txt joining type of r.
func ArabicJoiningType(r rune) JoiningType {
	switch r {
	case '\u200C': // ZERO WIDTH NON-JOINER
		return JoiningU
	case '\u200D': // ZERO WIDTH JOINER
		return JoiningC
	case '\u0640': // ARABIC TATWEEL
		return JoiningC
	case '\uA872': // PHAGS-PA SUPERFIXED LETTER RA (example JoiningL)
		return JoiningL
	}

	if r >= 0x0600 && r <= 0x08FF {
		// Binary search arabicJoiningRanges.
		lo, hi := 0, len(arabicJoiningRanges)
		for lo < hi {
			mid := int(uint(lo+hi) >> 1)
			if arabicJoiningRanges[mid].hi < r {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		if lo < len(arabicJoiningRanges) && r >= arabicJoiningRanges[lo].lo && r <= arabicJoiningRanges[lo].hi {
			return arabicJoiningRanges[lo].jt
		}
		// Arabic non-joining format signs (e.g. U+0600..U+0605, U+06DD, U+0890..U+0891, U+08E2) are JoiningU.
		if (r >= 0x0600 && r <= 0x0605) || r == 0x06DD || r == 0x0890 || r == 0x0891 || r == 0x08E2 {
			return JoiningU
		}
		if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) {
			return JoiningT
		}
		return JoiningU
	}

	// Per Unicode ArabicShaping.txt: nonspacing/enclosing marks and format
	// controls (except ZWNJ/ZWJ handled above) default to JoiningT.
	if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || unicode.Is(unicode.Cf, r) {
		return JoiningT
	}
	return JoiningU
}

// ArabicJoiningForms computes the positional Arabic joining form (isol, init,
// medi, fina, or none) for each rune in logical order, skipping JoiningT
// (transparent combining marks) when evaluating adjacent joining neighbors.
func ArabicJoiningForms(runes []rune) []ArabicForm {
	n := len(runes)
	if n == 0 {
		return nil
	}
	forms := make([]ArabicForm, n)

	prevIdx := -1
	prevType := JoiningU

	for i, r := range runes {
		jt := ArabicJoiningType(r)
		if jt == JoiningT {
			forms[i] = ArabicFormNone
			continue
		}

		prevJoinsLeft := prevIdx >= 0 && (prevType == JoiningD || prevType == JoiningL || prevType == JoiningC)
		currJoinsRight := jt == JoiningR || jt == JoiningD || jt == JoiningC

		if prevJoinsLeft && currJoinsRight {
			switch forms[prevIdx] {
			case ArabicFormIsol:
				forms[prevIdx] = ArabicFormInit
			case ArabicFormFina:
				forms[prevIdx] = ArabicFormMedi
			}
			if jt == JoiningR || jt == JoiningD {
				forms[i] = ArabicFormFina
			} else {
				forms[i] = ArabicFormNone
			}
		} else {
			if jt == JoiningR || jt == JoiningD || jt == JoiningL {
				forms[i] = ArabicFormIsol
			} else {
				forms[i] = ArabicFormNone
			}
		}

		prevIdx = i
		prevType = jt
	}

	return forms
}

// FormFeatureMask converts an ArabicForm to its GSUB feature mask combined
// with FeatureMaskGlobal.
func FormFeatureMask(form ArabicForm) uint32 {
	switch form {
	case ArabicFormIsol:
		return FeatureMaskGlobal | FeatureMaskIsol
	case ArabicFormInit:
		return FeatureMaskGlobal | FeatureMaskInit
	case ArabicFormMedi:
		return FeatureMaskGlobal | FeatureMaskMedi
	case ArabicFormFina:
		return FeatureMaskGlobal | FeatureMaskFina
	default:
		return FeatureMaskGlobal
	}
}

// ArabicJoiningMasks computes per-rune GSUB feature bitmasks for an Arabic run.
func ArabicJoiningMasks(runes []rune) []uint32 {
	forms := ArabicJoiningForms(runes)
	if len(forms) == 0 {
		return nil
	}
	masks := make([]uint32, len(forms))
	for i, f := range forms {
		masks[i] = FormFeatureMask(f)
	}
	return masks
}

// IsDefaultIgnorableBidiControl reports whether r is a Unicode BiDi/joining
// format control that should participate in BiDi/joining analysis without
// rendering as a visible .notdef glyph.
func IsDefaultIgnorableBidiControl(r rune) bool {
	switch r {
	case '\u061C', // ARABIC LETTER MARK
		'\u200B', // ZERO WIDTH SPACE
		'\u200C', // ZERO WIDTH NON-JOINER
		'\u200D', // ZERO WIDTH JOINER
		'\u200E', // LEFT-TO-RIGHT MARK
		'\u200F', // RIGHT-TO-LEFT MARK
		'\u202A', // LEFT-TO-RIGHT EMBEDDING
		'\u202B', // RIGHT-TO-LEFT EMBEDDING
		'\u202C', // POP DIRECTIONAL FORMATTING
		'\u202D', // LEFT-TO-RIGHT OVERRIDE
		'\u202E', // RIGHT-TO-LEFT OVERRIDE
		'\u2060', // WORD JOINER
		'\u2066', // LEFT-TO-RIGHT ISOLATE
		'\u2067', // RIGHT-TO-LEFT ISOLATE
		'\u2068', // FIRST STRONG ISOLATE
		'\u2069', // POP DIRECTIONAL ISOLATE
		'\uFEFF': // ZERO WIDTH NO-BREAK SPACE
		return true
	default:
		return false
	}
}

// modifiedCombiningClass returns HarfBuzz's modified combining class for
// Hebrew and Arabic marks so consecutive marks on the same base normalize into
// the exact logical order expected by OpenType GSUB/GPOS tables.
func modifiedCombiningClass(r rune) uint8 {
	// Hebrew combining marks (U+0591..U+05C7).
	// Matches HarfBuzz modified_combining_class:
	//   Shin dot (05C1) = 10, Sin dot (05C2) = 11, Dagesh (05BC) = 21,
	//   Vowels (05B0..05BB, 05C7) = 22..32, Meteg (05BD) = 33, Rafe (05BF) = 23.
	if r >= 0x0591 && r <= 0x05C7 {
		switch r {
		case 0x05C1: // SHIN DOT (CCC 24 -> 10)
			return 10
		case 0x05C2: // SIN DOT (CCC 25 -> 11)
			return 11
		case 0x05BC: // DAGESH (CCC 21 -> 21)
			return 21
		case 0x05B0: // SHEVA (CCC 10 -> 22)
			return 22
		case 0x05B1: // HATAF SEGOL (CCC 11 -> 23)
			return 23
		case 0x05B2: // HATAF PATAH (CCC 12 -> 24)
			return 24
		case 0x05B3: // HATAF QAMATS (CCC 13 -> 25)
			return 25
		case 0x05B4: // HIRIQ (CCC 14 -> 26)
			return 26
		case 0x05B5: // TSERE (CCC 15 -> 27)
			return 27
		case 0x05B6: // SEGOL (CCC 16 -> 28)
			return 28
		case 0x05B7: // PATAH (CCC 17 -> 29)
			return 29
		case 0x05B8, 0x05C7: // QAMATS, QAMATS QATAN (CCC 18 -> 30)
			return 30
		case 0x05B9, 0x05BA: // HOLAM, HOLAM HASER (CCC 19 -> 31)
			return 31
		case 0x05BB: // QUBUTS (CCC 20 -> 32)
			return 32
		case 0x05BD: // METEG (CCC 22 -> 33)
			return 33
		case 0x05BF: // RAFE (CCC 23 -> 34)
			return 34
		case 0x05C4, 0x0591, 0x0592, 0x0593, 0x0594, 0x0595, 0x0597, 0x0598, 0x0599, 0x059C, 0x059D, 0x059E, 0x059F, 0x05A0, 0x05A1, 0x05A8, 0x05A9, 0x05AB, 0x05AC, 0x05AF:
			return 230
		case 0x05C5, 0x0596, 0x059A, 0x059B, 0x05A2, 0x05A3, 0x05A4, 0x05A5, 0x05A6, 0x05A7, 0x05AA, 0x05AD, 0x05AE:
			return 220
		}
	}

	// Arabic combining marks (U+064B..U+0655, U+0670).
	// Matches HarfBuzz modified_combining_class: Shadda (0651, CCC 33) sorts
	// BEFORE tanwin/harakat (064B..0650, CCC 27..32) and Sukun (0652, CCC 34).
	if r >= 0x064B && r <= 0x0670 {
		switch r {
		case 0x0651: // SHADDA (CCC 33 -> 27)
			return 27
		case 0x064B: // FATHATAN (CCC 27 -> 28)
			return 28
		case 0x064C: // DAMMATAN (CCC 28 -> 29)
			return 29
		case 0x064D: // KASRATAN (CCC 29 -> 30)
			return 30
		case 0x064E: // FATHA (CCC 30 -> 31)
			return 31
		case 0x064F: // DAMMA (CCC 31 -> 32)
			return 32
		case 0x0650: // KASRA (CCC 32 -> 33)
			return 33
		case 0x0652: // SUKUN (CCC 34 -> 34)
			return 34
		case 0x0670: // SUPERSCRIPT ALEF (CCC 35 -> 35)
			return 35
		case 0x0653, 0x0654: // MADDAH ABOVE, HAMZA ABOVE
			return 230
		case 0x0655: // HAMZA BELOW
			return 220
		}
	}

	return 0
}

// ReorderCombiningMarks stably sorts contiguous sequences of combining marks
// with non-zero modified combining class (Hebrew niqqud/points and Arabic
// shadda/harakat) to match HarfBuzz canonical mark normalization.
func ReorderCombiningMarks(runes []rune) {
	n := len(runes)
	if n < 2 {
		return
	}
	for i := 0; i < n; {
		if modifiedCombiningClass(runes[i]) == 0 {
			i++
			continue
		}
		j := i + 1
		for j < n && modifiedCombiningClass(runes[j]) != 0 {
			j++
		}
		if j-i <= 16 {
			// Insertion sort (stable) over runes[i:j].
			for a := i + 1; a < j; a++ {
				cur := runes[a]
				curCC := modifiedCombiningClass(cur)
				b := a - 1
				for b >= i && modifiedCombiningClass(runes[b]) > curCC {
					runes[b+1] = runes[b]
					b--
				}
				runes[b+1] = cur
			}
		} else {
			slices.SortStableFunc(runes[i:j], func(a, b rune) int {
				return cmp.Compare(modifiedCombiningClass(a), modifiedCombiningClass(b))
			})
		}
		i = j
	}
}
