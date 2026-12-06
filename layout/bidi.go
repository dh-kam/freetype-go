package layout

import (
	"sort"
	"unicode"
	"unicode/utf8"
)

// Direction specifies paragraph or run text direction.
type Direction uint8

const (
	// DirAuto resolves paragraph direction from the first strong directional
	// character per UAX #9 rules P2 and P3 (defaulting to DirLTR).
	DirAuto Direction = iota
	// DirLTR indicates left-to-right text direction.
	DirLTR
	// DirRTL indicates right-to-left text direction.
	DirRTL
)

// String returns a human-readable direction name.
func (d Direction) String() string {
	switch d {
	case DirLTR:
		return "ltr"
	case DirRTL:
		return "rtl"
	default:
		return "auto"
	}
}

// Run represents a visually ordered, directionally and script-homogeneous
// slice of a source string. Start and End are UTF-8 byte offsets into text.
type Run struct {
	Start     int
	End       int
	Script    uint32
	Direction Direction
	Level     uint8
}

// UAX #9 bidirectional character classes.
type bidiClass uint8

const (
	bidiL bidiClass = iota
	bidiR
	bidiAL
	bidiEN
	bidiES
	bidiET
	bidiAN
	bidiCS
	bidiNSM
	bidiBN
	bidiB
	bidiS
	bidiWS
	bidiON
	bidiLRE
	bidiLRO
	bidiRLE
	bidiRLO
	bidiPDF
	bidiLRI
	bidiRLI
	bidiFSI
	bidiPDI
)

const maxBidiDepth = 125

// ResolveParagraphDirection implements UAX #9 rules P2 and P3 to determine the
// base paragraph direction from the first strong directional rune (skipping
// characters inside explicit isolate scopes). Defaults to DirLTR.
func ResolveParagraphDirection(text string) Direction {
	isolateDepth := 0
	for _, r := range text {
		cls := classifyBidi(r)
		switch cls {
		case bidiLRI, bidiRLI, bidiFSI:
			isolateDepth++
		case bidiPDI:
			if isolateDepth > 0 {
				isolateDepth--
			}
		case bidiL:
			if isolateDepth == 0 {
				return DirLTR
			}
		case bidiR, bidiAL:
			if isolateDepth == 0 {
				return DirRTL
			}
		}
	}
	return DirLTR
}

// MirrorRune returns the Unicode Bidi_Mirrored counterpart of r when r is a
// mirrored punctuation, bracket, or mathematical symbol, or r unchanged.
func MirrorRune(r rune) rune {
	if m, ok := bidiMirrorMap[r]; ok {
		return m
	}
	return r
}

// bidiMirrorMap covers Unicode BidiMirroring.txt common brackets, quotes,
// CJK/fullwidth brackets, and mathematical delimiters/relations.
var bidiMirrorMap = map[rune]rune{
	'(':      ')',
	')':      '(',
	'<':      '>',
	'>':      '<',
	'[':      ']',
	']':      '[',
	'{':      '}',
	'}':      '{',
	'\u00AB': '\u00BB', // « »
	'\u00BB': '\u00AB',
	'\u2039': '\u203A', // ‹ ›
	'\u203A': '\u2039',
	'\u2045': '\u2046', // ⁅ ⁆
	'\u2046': '\u2045',
	'\u207D': '\u207E', // ⁽ ⁾
	'\u207E': '\u207D',
	'\u208D': '\u208E', // ₍ ₎
	'\u208E': '\u208D',
	'\u2208': '\u220B', // ∈ ∋
	'\u220B': '\u2208',
	'\u2209': '\u220C', // ∉ ∌
	'\u220C': '\u2209',
	'\u2264': '\u2265', // ≤ ≥
	'\u2265': '\u2264',
	'\u226A': '\u226B', // ≪ ≫
	'\u226B': '\u226A',
	'\u227A': '\u227B', // ≺ ≻
	'\u227B': '\u227A',
	'\u2282': '\u2283', // ⊂ ⊃
	'\u2283': '\u2282',
	'\u2284': '\u2285', // ⊄ ⊅
	'\u2285': '\u2284',
	'\u2286': '\u2287', // ⊆ ⊇
	'\u2287': '\u2286',
	'\u2308': '\u2309', // ⌈ ⌉
	'\u2309': '\u2308',
	'\u230A': '\u230B', // ⌊ ⌋
	'\u230B': '\u230A',
	'\u2329': '\u232A', // 〈 〉
	'\u232A': '\u2329',
	'\u2768': '\u2769', // ❨ ❩
	'\u2769': '\u2768',
	'\u276A': '\u276B', // ❪ ❫
	'\u276B': '\u276A',
	'\u276C': '\u276D', // ❬ ❭
	'\u276D': '\u276C',
	'\u276E': '\u276F', // ❮ ❯
	'\u276F': '\u276E',
	'\u2770': '\u2771', // ❰ ❱
	'\u2771': '\u2770',
	'\u2772': '\u2773', // ❲ ❳
	'\u2773': '\u2772',
	'\u2774': '\u2775', // ❴ ❵
	'\u2775': '\u2774',
	'\u27E6': '\u27E7', // ⟦ ⟧
	'\u27E7': '\u27E6',
	'\u27E8': '\u27E9', // ⟨ ⟩
	'\u27E9': '\u27E8',
	'\u27EA': '\u27EB', // ⟪ ⟫
	'\u27EB': '\u27EA',
	'\u27EC': '\u27ED', // 〘 〙
	'\u27ED': '\u27EC',
	'\u27EE': '\u27EF', // ⟮ ⟯
	'\u27EF': '\u27EE',
	'\u2983': '\u2984', // ⦃ ⦄
	'\u2984': '\u2983',
	'\u2985': '\u2986', // ⦅ ⦆
	'\u2986': '\u2985',
	'\u2987': '\u2988', // ⦇ ⦈
	'\u2988': '\u2987',
	'\u2989': '\u298A', // ⦉ ⦊
	'\u298A': '\u2989',
	'\u298B': '\u298C', // ⦋ ⦌
	'\u298C': '\u298B',
	'\u298D': '\u298E', // ⦍ ⦎
	'\u298E': '\u298D',
	'\u298F': '\u2990', // ⦏ ⦐
	'\u2990': '\u298F',
	'\u2991': '\u2992', // ⦑ ⦒
	'\u2992': '\u2991',
	'\u2993': '\u2994', // ⦓ ⦔
	'\u2994': '\u2993',
	'\u2995': '\u2996', // ⦕ ⦖
	'\u2996': '\u2995',
	'\u2997': '\u2998', // ⦗ ⦘
	'\u2998': '\u2997',
	'\u29FC': '\u29FD', // ⧼ ⧽
	'\u29FD': '\u29FC',
	'\u3008': '\u3009', // 〈 〉
	'\u3009': '\u3008',
	'\u300A': '\u300B', // 《 》
	'\u300B': '\u300A',
	'\u300C': '\u300D', // 「 」
	'\u300D': '\u300C',
	'\u300E': '\u300F', // 『 』
	'\u300F': '\u300E',
	'\u3010': '\u3011', // 【 】
	'\u3011': '\u3010',
	'\u3014': '\u3015', // 〔 〕
	'\u3015': '\u3014',
	'\u3016': '\u3017', // 〖 〗
	'\u3017': '\u3016',
	'\u3018': '\u3019', // 〘 〙
	'\u3019': '\u3018',
	'\u301A': '\u301B', // 〚 〛
	'\u301B': '\u301A',
	'\uFD3E': '\uFD3F', // ﴾ ﴿
	'\uFD3F': '\uFD3E',
	'\uFF08': '\uFF09', // （ ）
	'\uFF09': '\uFF08',
	'\uFF1C': '\uFF1E', // ＜ ＞
	'\uFF1E': '\uFF1C',
	'\uFF3B': '\uFF3D', // ［ ］
	'\uFF3D': '\uFF3B',
	'\uFF5B': '\uFF5D', // ｛ ｝
	'\uFF5D': '\uFF5B',
	'\uFF5F': '\uFF60', // ｟ ｠
	'\uFF60': '\uFF5F',
	'\uFF62': '\uFF63', // ｢ ｣
	'\uFF63': '\uFF62',
}

// UAX #9 N0 paired brackets (opening -> closing, closing -> opening).
var bidiOpenToClose = map[rune]rune{
	'(':      ')',
	'[':      ']',
	'{':      '}',
	'\u0F3A': '\u0F3B',
	'\u0F3C': '\u0F3D',
	'\u169B': '\u169C',
	'\u2045': '\u2046',
	'\u207D': '\u207E',
	'\u208D': '\u208E',
	'\u2308': '\u2309',
	'\u230A': '\u230B',
	'\u2329': '\u232A',
	'\u2768': '\u2769',
	'\u276A': '\u276B',
	'\u276C': '\u276D',
	'\u276E': '\u276F',
	'\u2770': '\u2771',
	'\u2772': '\u2773',
	'\u2774': '\u2775',
	'\u27C5': '\u27C6',
	'\u27E6': '\u27E7',
	'\u27E8': '\u27E9',
	'\u27EA': '\u27EB',
	'\u27EC': '\u27ED',
	'\u27EE': '\u27EF',
	'\u2983': '\u2984',
	'\u2985': '\u2986',
	'\u2987': '\u2988',
	'\u2989': '\u298A',
	'\u298B': '\u298C',
	'\u298D': '\u298E',
	'\u298F': '\u2990',
	'\u2991': '\u2992',
	'\u2993': '\u2994',
	'\u2995': '\u2996',
	'\u2997': '\u2998',
	'\u29D8': '\u29D9',
	'\u29DA': '\u29DB',
	'\u29FC': '\u29FD',
	'\u2E22': '\u2E23',
	'\u2E24': '\u2E25',
	'\u2E26': '\u2E27',
	'\u2E28': '\u2E29',
	'\u3008': '\u3009',
	'\u300A': '\u300B',
	'\u300C': '\u300D',
	'\u300E': '\u300F',
	'\u3010': '\u3011',
	'\u3014': '\u3015',
	'\u3016': '\u3017',
	'\u3018': '\u3019',
	'\u301A': '\u301B',
	'\uFE59': '\uFE5A',
	'\uFE5B': '\uFE5C',
	'\uFE5D': '\uFE5E',
	'\uFF08': '\uFF09',
	'\uFF3B': '\uFF3D',
	'\uFF5B': '\uFF5D',
	'\uFF5F': '\uFF60',
	'\uFF62': '\uFF63',
}

var bidiCloseToOpen map[rune]rune

func init() {
	bidiCloseToOpen = make(map[rune]rune, len(bidiOpenToClose))
	for o, c := range bidiOpenToClose {
		bidiCloseToOpen[c] = o
	}
}

func isCanonicalBracketEquivalent(a, b rune) bool {
	if a == b {
		return true
	}
	// Canonical equivalents per UAX #9 N0: U+2329 <-> U+3008, U+232A <-> U+3009.
	return (a == '\u2329' && b == '\u3008') || (a == '\u3008' && b == '\u2329') ||
		(a == '\u232A' && b == '\u3009') || (a == '\u3009' && b == '\u232A')
}

// classifyBidi maps a Unicode rune to its UAX #9 bidirectional class.
func classifyBidi(r rune) bidiClass {
	// Fast path for ASCII.
	if r < 0x80 {
		switch {
		case (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z'):
			return bidiL
		case r >= '0' && r <= '9':
			return bidiEN
		case r == ' ' || r == '\f':
			return bidiWS
		case r == '\n' || r == '\r' || r == 0x1C || r == 0x1D || r == 0x1E:
			return bidiB
		case r == '\t' || r == 0x0B || r == 0x1F:
			return bidiS
		case r == '+' || r == '-':
			return bidiES
		case r == '#' || r == '$' || r == '%':
			return bidiET
		case r == ',' || r == '.' || r == '/' || r == ':':
			return bidiCS
		case r <= 0x1B || r == 0x7F:
			return bidiBN
		default:
			return bidiON
		}
	}

	// Explicit directional controls and common format characters.
	switch r {
	case '\u00A0', '\u202F': // NBSP, NNBSP
		return bidiCS
	case '\u00A2', '\u00A3', '\u00A4', '\u00A5', '\u00B0', '\u00B1', '\u20AC': // currency / degree / ±
		return bidiET
	case '\u0085', '\u2029': // NEL, Paragraph Separator
		return bidiB
	case '\u2028': // Line Separator
		return bidiWS
	case '\u00AD', '\u200B', '\u200C', '\u200D', '\u2060', '\uFEFF':
		return bidiBN
	case '\u200E': // LRM
		return bidiL
	case '\u200F': // RLM
		return bidiR
	case '\u061C': // ALM
		return bidiAL
	case '\u202A':
		return bidiLRE
	case '\u202B':
		return bidiRLE
	case '\u202C':
		return bidiPDF
	case '\u202D':
		return bidiLRO
	case '\u202E':
		return bidiRLO
	case '\u2066':
		return bidiLRI
	case '\u2067':
		return bidiRLI
	case '\u2068':
		return bidiFSI
	case '\u2069':
		return bidiPDI
	case '\u2212': // MINUS SIGN
		return bidiES
	case '\u2030', '\u2031': // per mille
		return bidiET
	}

	// Hebrew block (U+0590..U+05FF)
	if r >= 0x0590 && r <= 0x05FF {
		switch {
		case (r >= 0x0591 && r <= 0x05BD) || r == 0x05BF || r == 0x05C1 || r == 0x05C2 || r == 0x05C4 || r == 0x05C5 || r == 0x05C7:
			return bidiNSM
		default:
			return bidiR
		}
	}

	// Arabic block (U+0600..U+06FF)
	if r >= 0x0600 && r <= 0x06FF {
		switch {
		case r <= 0x0605 || (r >= 0x0660 && r <= 0x0669) || r == 0x066B || r == 0x066C || r == 0x06DD:
			return bidiAN
		case r == 0x0606 || r == 0x0607 || r == 0x060E || r == 0x060F || r == 0x06DE || r == 0x06E9:
			return bidiON
		case r == 0x0609 || r == 0x060A || r == 0x066A:
			return bidiET
		case r == 0x060C:
			return bidiCS
		case (r >= 0x0610 && r <= 0x061A) || (r >= 0x064B && r <= 0x065F) || r == 0x0670 ||
			(r >= 0x06D6 && r <= 0x06DC) || (r >= 0x06DF && r <= 0x06E4) || r == 0x06E7 || r == 0x06E8 ||
			(r >= 0x06EA && r <= 0x06ED):
			return bidiNSM
		case r >= 0x06F0 && r <= 0x06F9:
			return bidiEN
		default:
			return bidiAL
		}
	}

	// Syriac (0700..074F), Arabic Supplement (0750..077F), Thaana (0780..07BF),
	// NKo (07C0..07FF), Samaritan (0800..083F), Mandaic (0840..085F),
	// Arabic Extended-B/A (0870..08FF).
	if r >= 0x0700 && r <= 0x08FF {
		if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) {
			return bidiNSM
		}
		if r == 0x0890 || r == 0x0891 || r == 0x08E2 {
			return bidiAN
		}
		if (r >= 0x0700 && r <= 0x077F) || (r >= 0x0860 && r <= 0x08FF) {
			return bidiAL
		}
		return bidiR
	}

	// Hebrew Presentation Forms (FB1D..FB4F)
	if r >= 0xFB1D && r <= 0xFB4F {
		if r == 0xFB1E {
			return bidiNSM
		}
		return bidiR
	}

	// Arabic Presentation Forms-A (FB50..FDFF) and Forms-B (FE70..FEFF)
	if (r >= 0xFB50 && r <= 0xFDFF) || (r >= 0xFE70 && r <= 0xFEFC) {
		if r == 0xFD3E || r == 0xFD3F || r == 0xFDCF || (r >= 0xFDFD && r <= 0xFDFF) {
			return bidiON
		}
		return bidiAL
	}

	// Ancient/extended RTL scripts in SMP (U+10800..U+10FFF, U+1E800..U+1EFFF)
	if (r >= 0x10800 && r <= 0x10FFF) || (r >= 0x1E800 && r <= 0x1EFFF) {
		if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) {
			return bidiNSM
		}
		if r >= 0x1EE00 && r <= 0x1EEFF {
			return bidiAL
		}
		return bidiR
	}

	// General Unicode category fallbacks.
	if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) {
		return bidiNSM
	}
	if unicode.Is(unicode.Cf, r) {
		return bidiBN
	}
	if unicode.Is(unicode.Zs, r) {
		return bidiWS
	}
	if unicode.Is(unicode.Sc, r) {
		return bidiET
	}
	if unicode.Is(unicode.P, r) || unicode.Is(unicode.S, r) {
		return bidiON
	}
	if unicode.Is(unicode.Nd, r) {
		return bidiEN
	}
	return bidiL
}

// runeOpenTypeScriptTag returns the 4-byte OpenType script tag for r, or 0 for
// Common/Inherited characters (spaces, digits, punctuation, generic marks).
func runeOpenTypeScriptTag(r rune) uint32 {
	if r < 0x80 {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') {
			return 0x6c61746e // "latn"
		}
		return 0
	}
	switch {
	case unicode.Is(unicode.Arabic, r):
		return 0x61726162 // "arab"
	case unicode.Is(unicode.Hebrew, r):
		return 0x68656272 // "hebr"
	case unicode.Is(unicode.Latin, r):
		return 0x6c61746e // "latn"
	case unicode.Is(unicode.Cyrillic, r):
		return 0x6379726c // "cyrl"
	case unicode.Is(unicode.Greek, r):
		return 0x6772656b // "grek"
	case unicode.Is(unicode.Hangul, r):
		return 0x68616e67 // "hang"
	case unicode.Is(unicode.Hiragana, r), unicode.Is(unicode.Katakana, r):
		return 0x6b616e61 // "kana"
	case unicode.Is(unicode.Han, r):
		return 0x68616e69 // "hani"
	case unicode.Is(unicode.Devanagari, r):
		return 0x64657661 // "deva"
	case unicode.Is(unicode.Bengali, r):
		return 0x62656e67 // "beng"
	case unicode.Is(unicode.Gurmukhi, r):
		return 0x67757275 // "guru"
	case unicode.Is(unicode.Gujarati, r):
		return 0x67756a72 // "gujr"
	case unicode.Is(unicode.Oriya, r):
		return 0x6f727961 // "orya"
	case unicode.Is(unicode.Tamil, r):
		return 0x74616d6c // "taml"
	case unicode.Is(unicode.Telugu, r):
		return 0x74656c75 // "telu"
	case unicode.Is(unicode.Kannada, r):
		return 0x6b6e6461 // "knda"
	case unicode.Is(unicode.Malayalam, r):
		return 0x6d6c796d // "mlym"
	case unicode.Is(unicode.Sinhala, r):
		return 0x73696e68 // "sinh"
	case unicode.Is(unicode.Thai, r):
		return 0x74686169 // "thai"
	case unicode.Is(unicode.Lao, r):
		return 0x6c616f6f // "laoo"
	case unicode.Is(unicode.Tibetan, r):
		return 0x74696274 // "tibt"
	case unicode.Is(unicode.Myanmar, r):
		return 0x6d796d72 // "mymr"
	case unicode.Is(unicode.Georgian, r):
		return 0x67656f72 // "geor"
	case unicode.Is(unicode.Armenian, r):
		return 0x61726d6e // "armn"
	case unicode.Is(unicode.Ethiopic, r):
		return 0x65746869 // "ethi"
	case unicode.Is(unicode.Khmer, r):
		return 0x6b686d72 // "khmr"
	case unicode.Is(unicode.Mongolian, r):
		return 0x6d6f6e67 // "mong"
	default:
		return 0
	}
}

type bidiItem struct {
	r         rune
	start     int
	end       int
	origClass bidiClass
	cls       bidiClass
	level     uint8
	script    uint32
	removedX9 bool
}

type bidiStackEntry struct {
	level    uint8
	override bidiClass // bidiON = neutral (no override), bidiL or bidiR
	isolate  bool
}

func nextEvenLevel(level uint8) uint8 {
	return (level + 2) &^ 1
}

func nextOddLevel(level uint8) uint8 {
	return (level + 1) | 1
}

func levelDirClass(level uint8) bidiClass {
	if level&1 == 1 {
		return bidiR
	}
	return bidiL
}

func isX9Removed(c bidiClass) bool {
	switch c {
	case bidiRLE, bidiLRE, bidiRLO, bidiLRO, bidiPDF, bidiBN:
		return true
	default:
		return false
	}
}

func isIsolateInitiator(c bidiClass) bool {
	return c == bidiLRI || c == bidiRLI || c == bidiFSI
}

func isNeutralOrIsolate(c bidiClass) bool {
	switch c {
	case bidiB, bidiS, bidiWS, bidiON, bidiFSI, bidiLRI, bidiRLI, bidiPDI:
		return true
	default:
		return false
	}
}

// ItemizeRuns splits text into visually ordered runs, each homogeneous in
// resolved BiDi Direction/Level and OpenType Script tag.
func ItemizeRuns(text string, baseDir Direction) []Run {
	if len(text) == 0 {
		return nil
	}

	// Fast check: detect whether full UAX #9 BiDi processing is required and
	// whether the string is pure single-script LTR.
	needsBidi := baseDir == DirRTL
	var firstScript uint32
	multiScript := false
	runeCount := 0

	for _, r := range text {
		runeCount++
		cls := classifyBidi(r)
		if !needsBidi {
			switch cls {
			case bidiR, bidiAL, bidiAN, bidiLRE, bidiRLE, bidiPDF, bidiLRO, bidiRLO, bidiLRI, bidiRLI, bidiFSI, bidiPDI:
				needsBidi = true
			}
		}
		if sc := runeOpenTypeScriptTag(r); sc != 0 {
			if firstScript == 0 {
				firstScript = sc
			} else if sc != firstScript {
				multiScript = true
			}
		}
	}

	// Ultra-fast zero-overhead path for pure LTR single-script strings.
	if !needsBidi && !multiScript {
		return []Run{{
			Start:     0,
			End:       len(text),
			Script:    firstScript,
			Direction: DirLTR,
			Level:     0,
		}}
	}

	items := make([]bidiItem, 0, runeCount)
	for pos := 0; pos < len(text); {
		r, w := utf8.DecodeRuneInString(text[pos:])
		cls := classifyBidi(r)
		items = append(items, bidiItem{
			r:         r,
			start:     pos,
			end:       pos + w,
			origClass: cls,
			cls:       cls,
			script:    runeOpenTypeScriptTag(r),
		})
		pos += w
	}

	if !needsBidi {
		// Pure LTR with multiple explicit scripts: resolve Common/Inherited scripts
		// and emit LTR runs directly without BiDi reordering.
		resolveScriptsInSlice(items)
		return groupRuns(items)
	}

	// Resolve base paragraph direction (P2/P3).
	resolvedBase := baseDir
	if resolvedBase == DirAuto {
		resolvedBase = ResolveParagraphDirection(text)
	}
	paraLevel := uint8(0)
	if resolvedBase == DirRTL {
		paraLevel = 1
	}

	// X1-X8: Compute explicit levels and directional overrides/isolates.
	applyExplicitLevels(items, paraLevel)

	// X9-X10: Build isolating run sequences and resolve W1-W7, N0, N1-N2.
	resolveIsolatingRunSequences(items, paraLevel)

	// I1-I2: Resolve implicit embedding levels.
	for i := range items {
		if items[i].removedX9 {
			continue
		}
		lvl := items[i].level
		if lvl&1 == 0 { // even (LTR)
			switch items[i].cls {
			case bidiR:
				items[i].level = lvl + 1
			case bidiAN, bidiEN:
				items[i].level = lvl + 2
			}
		} else { // odd (RTL)
			switch items[i].cls {
			case bidiL, bidiEN, bidiAN:
				items[i].level = lvl + 1
			}
		}
	}

	// L1: Reset whitespace/isolates before line/paragraph separators and at end of text.
	applyRuleL1(items, paraLevel)

	// Assign X9-removed formatting characters the level of their neighbor so they
	// do not spuriously split runs.
	for i := range items {
		if items[i].removedX9 {
			if i > 0 {
				items[i].level = items[i-1].level
			} else {
				items[i].level = paraLevel
			}
		}
	}

	// Resolve Common/Inherited script tags within each contiguous level slice.
	for i := 0; i < len(items); {
		j := i + 1
		for j < len(items) && items[j].level == items[i].level {
			j++
		}
		resolveScriptsInSlice(items[i:j])
		i = j
	}

	// Group into logical runs by (Level, Script).
	runs := groupRuns(items)

	// L2: Visual reordering of runs by resolved embedding level.
	reorderRunsL2(runs)
	return runs
}

func applyExplicitLevels(items []bidiItem, paraLevel uint8) {
	stack := make([]bidiStackEntry, 1, 16)
	stack[0] = bidiStackEntry{level: paraLevel, override: bidiON, isolate: false}
	overflowIsolateCount := 0
	overflowEmbeddingCount := 0
	validIsolateCount := 0

	// Precompute FSI (X5c) interior strong directions in a single O(N) stack pass
	// scoped to each paragraph (stopping at bidiB).
	fsiDirs := make([]Direction, len(items))
	fsiHasDir := make([]bool, len(items))
	for i := range fsiDirs {
		fsiDirs[i] = DirLTR
	}
	var openIsolates []int
	for i := range items {
		c := items[i].origClass
		switch {
		case c == bidiB:
			openIsolates = openIsolates[:0]
		case isIsolateInitiator(c):
			openIsolates = append(openIsolates, i)
		case c == bidiPDI:
			if len(openIsolates) > 0 {
				openIsolates = openIsolates[:len(openIsolates)-1]
			}
		case c == bidiL || c == bidiR || c == bidiAL:
			if len(openIsolates) > 0 {
				topIdx := openIsolates[len(openIsolates)-1]
				if items[topIdx].origClass == bidiFSI && !fsiHasDir[topIdx] {
					fsiHasDir[topIdx] = true
					if c == bidiR || c == bidiAL {
						fsiDirs[topIdx] = DirRTL
					} else {
						fsiDirs[topIdx] = DirLTR
					}
				}
			}
		}
	}
	fsiDirection := func(start int) Direction {
		return fsiDirs[start]
	}

	for i := range items {
		top := stack[len(stack)-1]
		orig := items[i].origClass

		switch orig {
		case bidiRLE, bidiLRE, bidiRLO, bidiLRO:
			items[i].level = top.level
			items[i].removedX9 = true
			var nextLvl uint8
			var ovr bidiClass = bidiON
			if orig == bidiRLE || orig == bidiRLO {
				nextLvl = nextOddLevel(top.level)
				if orig == bidiRLO {
					ovr = bidiR
				}
			} else {
				nextLvl = nextEvenLevel(top.level)
				if orig == bidiLRO {
					ovr = bidiL
				}
			}
			if nextLvl <= maxBidiDepth && overflowIsolateCount == 0 && overflowEmbeddingCount == 0 {
				stack = append(stack, bidiStackEntry{level: nextLvl, override: ovr, isolate: false})
			} else if overflowIsolateCount == 0 {
				overflowEmbeddingCount++
			}

		case bidiRLI, bidiLRI, bidiFSI:
			items[i].level = top.level
			if top.override != bidiON {
				items[i].cls = top.override
			}
			isRTL := orig == bidiRLI || (orig == bidiFSI && fsiDirection(i) == DirRTL)
			var nextLvl uint8
			if isRTL {
				nextLvl = nextOddLevel(top.level)
			} else {
				nextLvl = nextEvenLevel(top.level)
			}
			if nextLvl <= maxBidiDepth && overflowIsolateCount == 0 && overflowEmbeddingCount == 0 {
				validIsolateCount++
				stack = append(stack, bidiStackEntry{level: nextLvl, override: bidiON, isolate: true})
			} else {
				overflowIsolateCount++
			}

		case bidiPDI:
			if overflowIsolateCount > 0 {
				overflowIsolateCount--
			} else if validIsolateCount > 0 {
				overflowEmbeddingCount = 0
				for len(stack) > 1 && !stack[len(stack)-1].isolate {
					stack = stack[:len(stack)-1]
				}
				if len(stack) > 1 {
					stack = stack[:len(stack)-1]
				}
				validIsolateCount--
			}
			top = stack[len(stack)-1]
			items[i].level = top.level
			if top.override != bidiON {
				items[i].cls = top.override
			}

		case bidiPDF:
			items[i].level = top.level
			items[i].removedX9 = true
			if overflowIsolateCount > 0 {
				// do nothing
			} else if overflowEmbeddingCount > 0 {
				overflowEmbeddingCount--
			} else if len(stack) > 1 && !top.isolate {
				stack = stack[:len(stack)-1]
			}

		case bidiB:
			items[i].level = paraLevel
			items[i].cls = bidiB
			stack = stack[:1]
			overflowIsolateCount = 0
			overflowEmbeddingCount = 0
			validIsolateCount = 0

		case bidiBN:
			items[i].level = top.level
			items[i].removedX9 = true

		default:
			items[i].level = top.level
			if top.override != bidiON {
				items[i].cls = top.override
			}
		}
	}
}

type levelRun struct {
	indices []int
	level   uint8
}

func resolveIsolatingRunSequences(items []bidiItem, paraLevel uint8) {
	// Collect contiguous level runs of non-X9-removed characters.
	var runs []levelRun
	for i := 0; i < len(items); i++ {
		if items[i].removedX9 {
			continue
		}
		if len(runs) == 0 || runs[len(runs)-1].level != items[i].level {
			runs = append(runs, levelRun{level: items[i].level})
		}
		runs[len(runs)-1].indices = append(runs[len(runs)-1].indices, i)
	}
	if len(runs) == 0 {
		return
	}

	// Match each isolate initiator at the end of a level run with its corresponding
	// PDI at the start of a later level run at the same level in a single O(N) pass.
	nextRun := make([]int, len(runs))
	hasPrev := make([]bool, len(runs))
	for i := range nextRun {
		nextRun[i] = -1
	}

	itemRun := make([]int, len(items))
	matchPDI := make([]int, len(items))
	for i := range itemRun {
		itemRun[i] = -1
		matchPDI[i] = -1
	}
	var isoStack []int
	for r := range runs {
		for _, idx := range runs[r].indices {
			itemRun[idx] = r
			c := items[idx].origClass
			if c == bidiB {
				isoStack = isoStack[:0]
			} else if isIsolateInitiator(c) {
				isoStack = append(isoStack, idx)
			} else if c == bidiPDI {
				if len(isoStack) > 0 {
					initIdx := isoStack[len(isoStack)-1]
					isoStack = isoStack[:len(isoStack)-1]
					matchPDI[initIdx] = idx
				}
			}
		}
	}

	for r := 0; r < len(runs); r++ {
		lastIdx := runs[r].indices[len(runs[r].indices)-1]
		if !isIsolateInitiator(items[lastIdx].origClass) {
			continue
		}
		pdiIdx := matchPDI[lastIdx]
		if pdiIdx < 0 {
			continue
		}
		k := itemRun[pdiIdx]
		if k > r && runs[k].level == runs[r].level && runs[k].indices[0] == pdiIdx {
			nextRun[r] = k
			hasPrev[k] = true
		}
	}

	// Build each isolating run sequence and run W1-W7, N0, N1-N2.
	for r := 0; r < len(runs); r++ {
		if hasPrev[r] {
			continue
		}
		var seq []int
		lastRunIdx := r
		for cur := r; cur >= 0; cur = nextRun[cur] {
			seq = append(seq, runs[cur].indices...)
			lastRunIdx = cur
		}
		lvl := runs[r].level

		// sos: max(lvl, level of preceding non-X9 run or paraLevel)
		prevLvl := paraLevel
		if r > 0 {
			prevLvl = runs[r-1].level
		}
		sosLvl := lvl
		if prevLvl > sosLvl {
			sosLvl = prevLvl
		}
		sos := levelDirClass(sosLvl)

		// eos: if last char is an unmatched isolate initiator, use paraLevel;
		// otherwise max(lvl, level of following non-X9 run or paraLevel).
		nextLvl := paraLevel
		lastChar := items[seq[len(seq)-1]].origClass
		if !isIsolateInitiator(lastChar) && lastRunIdx+1 < len(runs) {
			nextLvl = runs[lastRunIdx+1].level
		}
		eosLvl := lvl
		if nextLvl > eosLvl {
			eosLvl = nextLvl
		}
		eos := levelDirClass(eosLvl)

		resolveWeakTypes(items, seq, sos)
		resolvePairedBrackets(items, seq, lvl, sos)
		resolveNeutralTypes(items, seq, lvl, sos, eos)
	}
}

func resolveWeakTypes(items []bidiItem, seq []int, sos bidiClass) {
	// W1: NSM takes previous type (or ON after isolate initiator/PDI, or sos at start).
	prev := sos
	for _, idx := range seq {
		if items[idx].cls == bidiNSM {
			if isIsolateInitiator(prev) || prev == bidiPDI {
				items[idx].cls = bidiON
			} else {
				items[idx].cls = prev
			}
		}
		prev = items[idx].cls
	}

	// W2: EN -> AN if last strong type was AL.
	lastStrong := sos
	for _, idx := range seq {
		c := items[idx].cls
		if c == bidiL || c == bidiR || c == bidiAL {
			lastStrong = c
		} else if c == bidiEN && lastStrong == bidiAL {
			items[idx].cls = bidiAN
		}
	}

	// W3: AL -> R.
	for _, idx := range seq {
		if items[idx].cls == bidiAL {
			items[idx].cls = bidiR
		}
	}

	// W4: Single ES between two EN -> EN; single CS between two EN or two AN -> EN/AN.
	for k := 1; k+1 < len(seq); k++ {
		c := items[seq[k]].cls
		p := items[seq[k-1]].cls
		n := items[seq[k+1]].cls
		if c == bidiES && p == bidiEN && n == bidiEN {
			items[seq[k]].cls = bidiEN
		} else if c == bidiCS {
			if p == bidiEN && n == bidiEN {
				items[seq[k]].cls = bidiEN
			} else if p == bidiAN && n == bidiAN {
				items[seq[k]].cls = bidiAN
			}
		}
	}

	// W5: Sequence of ET adjacent to EN -> EN.
	for k := 0; k < len(seq); k++ {
		if items[seq[k]].cls != bidiET {
			continue
		}
		end := k + 1
		for end < len(seq) && items[seq[end]].cls == bidiET {
			end++
		}
		adjEN := (k > 0 && items[seq[k-1]].cls == bidiEN) || (end < len(seq) && items[seq[end]].cls == bidiEN)
		if adjEN {
			for m := k; m < end; m++ {
				items[seq[m]].cls = bidiEN
			}
		}
		k = end - 1
	}

	// W6: Remaining ES, ET, CS -> ON.
	for _, idx := range seq {
		switch items[idx].cls {
		case bidiES, bidiET, bidiCS:
			items[idx].cls = bidiON
		}
	}

	// W7: EN -> L if last strong type (or sos) was L.
	lastStrong = sos
	for _, idx := range seq {
		c := items[idx].cls
		if c == bidiL || c == bidiR {
			lastStrong = c
		} else if c == bidiEN && lastStrong == bidiL {
			items[idx].cls = bidiL
		}
	}
}

type bracketPair struct {
	openPos  int
	closePos int
}

type bracketStackElem struct {
	pos      int
	expected rune
}

func resolvePairedBrackets(items []bidiItem, seq []int, level uint8, sos bidiClass) {
	const maxBracketStack = 63
	var stack []bracketStackElem
	var pairs []bracketPair

	for pos, idx := range seq {
		if items[idx].cls != bidiON {
			continue
		}
		r := items[idx].r
		if closeRune, isOpen := bidiOpenToClose[r]; isOpen {
			if len(stack) >= maxBracketStack {
				break
			}
			stack = append(stack, bracketStackElem{pos: pos, expected: closeRune})
		} else if _, isClose := bidiCloseToOpen[r]; isClose {
			for s := len(stack) - 1; s >= 0; s-- {
				if isCanonicalBracketEquivalent(stack[s].expected, r) {
					pairs = append(pairs, bracketPair{openPos: stack[s].pos, closePos: pos})
					stack = stack[:s]
					break
				}
			}
		}
	}

	if len(pairs) == 0 {
		return
	}

	sort.Slice(pairs, func(i, j int) bool {
		return pairs[i].openPos < pairs[j].openPos
	})

	embDir := levelDirClass(level)
	oppDir := bidiR
	if embDir == bidiR {
		oppDir = bidiL
	}

	strongForN0 := func(c bidiClass) bidiClass {
		switch c {
		case bidiL:
			return bidiL
		case bidiR, bidiEN, bidiAN:
			return bidiR
		default:
			return bidiON
		}
	}

	for _, pair := range pairs {
		foundEmb := false
		foundOpp := false
		for k := pair.openPos + 1; k < pair.closePos; k++ {
			st := strongForN0(items[seq[k]].cls)
			if st == embDir {
				foundEmb = true
				break
			} else if st == oppDir {
				foundOpp = true
			}
		}

		var resolved bidiClass = bidiON
		if foundEmb {
			resolved = embDir
		} else if foundOpp {
			ctx := sos
			for k := pair.openPos - 1; k >= 0; k-- {
				st := strongForN0(items[seq[k]].cls)
				if st == bidiL || st == bidiR {
					ctx = st
					break
				}
			}
			if ctx == oppDir {
				resolved = oppDir
			} else {
				resolved = embDir
			}
		}

		if resolved != bidiON {
			items[seq[pair.openPos]].cls = resolved
			items[seq[pair.closePos]].cls = resolved
			// Propagate to immediately following original NSMs per UAX #9 N0.
			for _, bp := range []int{pair.openPos, pair.closePos} {
				for k := bp + 1; k < len(seq) && items[seq[k]].origClass == bidiNSM; k++ {
					items[seq[k]].cls = resolved
				}
			}
		}
	}
}

func resolveNeutralTypes(items []bidiItem, seq []int, level uint8, sos, eos bidiClass) {
	embDir := levelDirClass(level)

	strongForN1 := func(c bidiClass) bidiClass {
		switch c {
		case bidiL:
			return bidiL
		case bidiR, bidiEN, bidiAN:
			return bidiR
		default:
			return bidiON
		}
	}

	n := len(seq)
	for k := 0; k < n; {
		if !isNeutralOrIsolate(items[seq[k]].cls) {
			k++
			continue
		}
		end := k + 1
		for end < n && isNeutralOrIsolate(items[seq[end]].cls) {
			end++
		}

		prevStrong := sos
		if k > 0 {
			if st := strongForN1(items[seq[k-1]].cls); st != bidiON {
				prevStrong = st
			}
		}
		nextStrong := eos
		if end < n {
			if st := strongForN1(items[seq[end]].cls); st != bidiON {
				nextStrong = st
			}
		}

		fill := embDir
		if prevStrong == nextStrong && (prevStrong == bidiL || prevStrong == bidiR) {
			fill = prevStrong
		}
		for m := k; m < end; m++ {
			items[seq[m]].cls = fill
		}
		k = end
	}
}

func applyRuleL1(items []bidiItem, paraLevel uint8) {
	resetTail := func(end int) {
		for k := end; k >= 0; k-- {
			c := items[k].origClass
			if c == bidiWS || isIsolateInitiator(c) || c == bidiPDI || isX9Removed(c) {
				items[k].level = paraLevel
			} else {
				break
			}
		}
	}

	for i := range items {
		c := items[i].origClass
		if c == bidiS || c == bidiB {
			items[i].level = paraLevel
			resetTail(i - 1)
		}
	}
	if len(items) > 0 {
		resetTail(len(items) - 1)
	}
}

// resolveScriptsInSlice resolves Common/Inherited (script == 0) runes within a
// single contiguous BiDi level slice, following UAX #24 script resolution so
// punctuation, spaces, and combining marks stay attached to their host script.
func resolveScriptsInSlice(slice []bidiItem) {
	// Find first explicit script in this level slice.
	var firstExplicit uint32
	for i := range slice {
		if slice[i].script != 0 {
			firstExplicit = slice[i].script
			break
		}
	}
	if firstExplicit == 0 {
		return
	}

	// Propagate explicit script forward across Common/Inherited runes, using
	// firstExplicit for any leading Common/Inherited runes.
	cur := firstExplicit
	for i := range slice {
		if slice[i].script != 0 {
			cur = slice[i].script
		} else {
			slice[i].script = cur
		}
	}
}

func groupRuns(items []bidiItem) []Run {
	if len(items) == 0 {
		return nil
	}
	runs := make([]Run, 0, 4)
	curStart := items[0].start
	curEnd := items[0].end
	curLevel := items[0].level
	curScript := items[0].script

	flush := func() {
		dir := DirLTR
		if curLevel&1 == 1 {
			dir = DirRTL
		}
		runs = append(runs, Run{
			Start:     curStart,
			End:       curEnd,
			Script:    curScript,
			Direction: dir,
			Level:     curLevel,
		})
	}

	for i := 1; i < len(items); i++ {
		if items[i].level == curLevel && items[i].script == curScript {
			curEnd = items[i].end
			continue
		}
		flush()
		curStart = items[i].start
		curEnd = items[i].end
		curLevel = items[i].level
		curScript = items[i].script
	}
	flush()
	return runs
}

func reorderRunsL2(runs []Run) {
	if len(runs) <= 1 {
		return
	}
	var maxLevel uint8
	minOdd := uint8(255)
	for _, r := range runs {
		if r.Level > maxLevel {
			maxLevel = r.Level
		}
		if r.Level&1 == 1 && r.Level < minOdd {
			minOdd = r.Level
		}
	}
	if maxLevel == 0 || minOdd > maxLevel {
		return
	}

	for lvl := maxLevel; lvl >= minOdd; lvl-- {
		for i := 0; i < len(runs); {
			if runs[i].Level < lvl {
				i++
				continue
			}
			j := i + 1
			for j < len(runs) && runs[j].Level >= lvl {
				j++
			}
			for a, b := i, j-1; a < b; a, b = a+1, b-1 {
				runs[a], runs[b] = runs[b], runs[a]
			}
			i = j
		}
		if lvl == 0 {
			break
		}
	}
}
