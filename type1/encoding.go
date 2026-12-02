package type1

import (
	"fmt"
	"strings"
)

// StandardEncoding returns the Adobe Type 1 StandardEncoding vector.
// Empty strings mark character codes with no glyph assigned.
func StandardEncoding() [256]string {
	return standardEncoding
}

// StandardEncodingGlyphName returns the StandardEncoding glyph name for code.
// It returns an empty string for out-of-range or unassigned codes.
func StandardEncodingGlyphName(code int) string {
	if code < 0 || code >= len(standardEncoding) {
		return ""
	}
	return standardEncoding[code]
}

// ISOLatin1Encoding returns the Adobe PostScript ISOLatin1Encoding vector.
// Empty strings mark character codes with no glyph assigned.
func ISOLatin1Encoding() [256]string {
	return isoLatin1Encoding
}

// ISOLatin1EncodingGlyphName returns the ISOLatin1Encoding glyph name for code.
// It returns an empty string for out-of-range or unassigned codes.
func ISOLatin1EncodingGlyphName(code int) string {
	if code < 0 || code >= len(isoLatin1Encoding) {
		return ""
	}
	return isoLatin1Encoding[code]
}

// ExpertEncoding returns the Adobe Type 1 ExpertEncoding vector.
// Empty strings mark character codes with no glyph assigned.
func ExpertEncoding() [256]string {
	return expertEncoding
}

// ExpertEncodingGlyphName returns the ExpertEncoding glyph name for code.
// It returns an empty string for out-of-range or unassigned codes.
func ExpertEncodingGlyphName(code int) string {
	if code < 0 || code >= len(expertEncoding) {
		return ""
	}
	return expertEncoding[code]
}

var standardEncoding = [256]string{
	32:  "space",
	33:  "exclam",
	34:  "quotedbl",
	35:  "numbersign",
	36:  "dollar",
	37:  "percent",
	38:  "ampersand",
	39:  "quoteright",
	40:  "parenleft",
	41:  "parenright",
	42:  "asterisk",
	43:  "plus",
	44:  "comma",
	45:  "hyphen",
	46:  "period",
	47:  "slash",
	48:  "zero",
	49:  "one",
	50:  "two",
	51:  "three",
	52:  "four",
	53:  "five",
	54:  "six",
	55:  "seven",
	56:  "eight",
	57:  "nine",
	58:  "colon",
	59:  "semicolon",
	60:  "less",
	61:  "equal",
	62:  "greater",
	63:  "question",
	64:  "at",
	65:  "A",
	66:  "B",
	67:  "C",
	68:  "D",
	69:  "E",
	70:  "F",
	71:  "G",
	72:  "H",
	73:  "I",
	74:  "J",
	75:  "K",
	76:  "L",
	77:  "M",
	78:  "N",
	79:  "O",
	80:  "P",
	81:  "Q",
	82:  "R",
	83:  "S",
	84:  "T",
	85:  "U",
	86:  "V",
	87:  "W",
	88:  "X",
	89:  "Y",
	90:  "Z",
	91:  "bracketleft",
	92:  "backslash",
	93:  "bracketright",
	94:  "asciicircum",
	95:  "underscore",
	96:  "quoteleft",
	97:  "a",
	98:  "b",
	99:  "c",
	100: "d",
	101: "e",
	102: "f",
	103: "g",
	104: "h",
	105: "i",
	106: "j",
	107: "k",
	108: "l",
	109: "m",
	110: "n",
	111: "o",
	112: "p",
	113: "q",
	114: "r",
	115: "s",
	116: "t",
	117: "u",
	118: "v",
	119: "w",
	120: "x",
	121: "y",
	122: "z",
	123: "braceleft",
	124: "bar",
	125: "braceright",
	126: "asciitilde",
	161: "exclamdown",
	162: "cent",
	163: "sterling",
	164: "fraction",
	165: "yen",
	166: "florin",
	167: "section",
	168: "currency",
	169: "quotesingle",
	170: "quotedblleft",
	171: "guillemotleft",
	172: "guilsinglleft",
	173: "guilsinglright",
	174: "fi",
	175: "fl",
	177: "endash",
	178: "dagger",
	179: "daggerdbl",
	180: "periodcentered",
	182: "paragraph",
	183: "bullet",
	184: "quotesinglbase",
	185: "quotedblbase",
	186: "quotedblright",
	187: "guillemotright",
	188: "ellipsis",
	189: "perthousand",
	191: "questiondown",
	193: "grave",
	194: "acute",
	195: "circumflex",
	196: "tilde",
	197: "macron",
	198: "breve",
	199: "dotaccent",
	200: "dieresis",
	202: "ring",
	203: "cedilla",
	205: "hungarumlaut",
	206: "ogonek",
	207: "caron",
	208: "emdash",
	225: "AE",
	227: "ordfeminine",
	232: "Lslash",
	233: "Oslash",
	234: "OE",
	235: "ordmasculine",
	241: "ae",
	245: "dotlessi",
	248: "lslash",
	249: "oslash",
	250: "oe",
	251: "germandbls",
}

var expertEncoding = [256]string{
	32:  "space",
	33:  "exclamsmall",
	34:  "Hungarumlautsmall",
	36:  "dollaroldstyle",
	37:  "dollarsuperior",
	38:  "ampersandsmall",
	39:  "Acutesmall",
	40:  "parenleftsuperior",
	41:  "parenrightsuperior",
	42:  "twodotenleader",
	43:  "onedotenleader",
	44:  "comma",
	45:  "hyphen",
	46:  "period",
	47:  "fraction",
	48:  "zerooldstyle",
	49:  "oneoldstyle",
	50:  "twooldstyle",
	51:  "threeoldstyle",
	52:  "fouroldstyle",
	53:  "fiveoldstyle",
	54:  "sixoldstyle",
	55:  "sevenoldstyle",
	56:  "eightoldstyle",
	57:  "nineoldstyle",
	58:  "colon",
	59:  "semicolon",
	60:  "commasuperior",
	61:  "threequartersemdash",
	62:  "periodsuperior",
	63:  "questionsmall",
	65:  "asuperior",
	66:  "bsuperior",
	67:  "centsuperior",
	68:  "dsuperior",
	69:  "esuperior",
	73:  "isuperior",
	76:  "lsuperior",
	77:  "msuperior",
	78:  "nsuperior",
	79:  "osuperior",
	82:  "rsuperior",
	83:  "ssuperior",
	84:  "tsuperior",
	86:  "ff",
	87:  "fi",
	88:  "fl",
	89:  "ffi",
	90:  "ffl",
	91:  "parenleftinferior",
	93:  "parenrightinferior",
	94:  "Circumflexsmall",
	95:  "hyphensuperior",
	96:  "Gravesmall",
	97:  "Asmall",
	98:  "Bsmall",
	99:  "Csmall",
	100: "Dsmall",
	101: "Esmall",
	102: "Fsmall",
	103: "Gsmall",
	104: "Hsmall",
	105: "Ismall",
	106: "Jsmall",
	107: "Ksmall",
	108: "Lsmall",
	109: "Msmall",
	110: "Nsmall",
	111: "Osmall",
	112: "Psmall",
	113: "Qsmall",
	114: "Rsmall",
	115: "Ssmall",
	116: "Tsmall",
	117: "Usmall",
	118: "Vsmall",
	119: "Wsmall",
	120: "Xsmall",
	121: "Ysmall",
	122: "Zsmall",
	123: "colonmonetary",
	124: "onefitted",
	125: "rupiah",
	126: "Tildesmall",
	161: "exclamdownsmall",
	162: "centoldstyle",
	163: "Lslashsmall",
	166: "Scaronsmall",
	167: "Zcaronsmall",
	168: "Dieresissmall",
	169: "Brevesmall",
	170: "Caronsmall",
	172: "Dotaccentsmall",
	175: "Macronsmall",
	178: "figuredash",
	179: "hypheninferior",
	182: "Ogoneksmall",
	183: "Ringsmall",
	184: "Cedillasmall",
	188: "onequarter",
	189: "onehalf",
	190: "threequarters",
	191: "questiondownsmall",
	192: "oneeighth",
	193: "threeeighths",
	194: "fiveeighths",
	195: "seveneighths",
	196: "onethird",
	197: "twothirds",
	200: "zerosuperior",
	201: "onesuperior",
	202: "twosuperior",
	203: "threesuperior",
	204: "foursuperior",
	205: "fivesuperior",
	206: "sixsuperior",
	207: "sevensuperior",
	208: "eightsuperior",
	209: "ninesuperior",
	210: "zeroinferior",
	211: "oneinferior",
	212: "twoinferior",
	213: "threeinferior",
	214: "fourinferior",
	215: "fiveinferior",
	216: "sixinferior",
	217: "seveninferior",
	218: "eightinferior",
	219: "nineinferior",
	220: "centinferior",
	221: "dollarinferior",
	222: "periodinferior",
	223: "commainferior",
	224: "Agravesmall",
	225: "Aacutesmall",
	226: "Acircumflexsmall",
	227: "Atildesmall",
	228: "Adieresissmall",
	229: "Aringsmall",
	230: "AEsmall",
	231: "Ccedillasmall",
	232: "Egravesmall",
	233: "Eacutesmall",
	234: "Ecircumflexsmall",
	235: "Edieresissmall",
	236: "Igravesmall",
	237: "Iacutesmall",
	238: "Icircumflexsmall",
	239: "Idieresissmall",
	240: "Ethsmall",
	241: "Ntildesmall",
	242: "Ogravesmall",
	243: "Oacutesmall",
	244: "Ocircumflexsmall",
	245: "Otildesmall",
	246: "Odieresissmall",
	247: "OEsmall",
	248: "Oslashsmall",
	249: "Ugravesmall",
	250: "Uacutesmall",
	251: "Ucircumflexsmall",
	252: "Udieresissmall",
	253: "Yacutesmall",
	254: "Thornsmall",
	255: "Ydieresissmall",
}

var isoLatin1Encoding = func() [256]string {
	enc := standardEncoding
	enc[45] = "minus"
	for i := 128; i < len(enc); i++ {
		enc[i] = ""
	}

	enc[144] = "dotlessi"
	enc[145] = "grave"
	enc[146] = "acute"
	enc[147] = "circumflex"
	enc[148] = "tilde"
	enc[149] = "macron"
	enc[150] = "breve"
	enc[151] = "dotaccent"
	enc[152] = "dieresis"
	enc[154] = "ring"
	enc[155] = "cedilla"
	enc[157] = "hungarumlaut"
	enc[158] = "ogonek"
	enc[159] = "caron"
	enc[160] = "space"
	enc[161] = "exclamdown"
	enc[162] = "cent"
	enc[163] = "sterling"
	enc[164] = "currency"
	enc[165] = "yen"
	enc[166] = "brokenbar"
	enc[167] = "section"
	enc[168] = "dieresis"
	enc[169] = "copyright"
	enc[170] = "ordfeminine"
	enc[171] = "guillemotleft"
	enc[172] = "logicalnot"
	enc[173] = "hyphen"
	enc[174] = "registered"
	enc[175] = "macron"
	enc[176] = "degree"
	enc[177] = "plusminus"
	enc[178] = "twosuperior"
	enc[179] = "threesuperior"
	enc[180] = "acute"
	enc[181] = "mu"
	enc[182] = "paragraph"
	enc[183] = "periodcentered"
	enc[184] = "cedilla"
	enc[185] = "onesuperior"
	enc[186] = "ordmasculine"
	enc[187] = "guillemotright"
	enc[188] = "onequarter"
	enc[189] = "onehalf"
	enc[190] = "threequarters"
	enc[191] = "questiondown"
	enc[192] = "Agrave"
	enc[193] = "Aacute"
	enc[194] = "Acircumflex"
	enc[195] = "Atilde"
	enc[196] = "Adieresis"
	enc[197] = "Aring"
	enc[198] = "AE"
	enc[199] = "Ccedilla"
	enc[200] = "Egrave"
	enc[201] = "Eacute"
	enc[202] = "Ecircumflex"
	enc[203] = "Edieresis"
	enc[204] = "Igrave"
	enc[205] = "Iacute"
	enc[206] = "Icircumflex"
	enc[207] = "Idieresis"
	enc[208] = "Eth"
	enc[209] = "Ntilde"
	enc[210] = "Ograve"
	enc[211] = "Oacute"
	enc[212] = "Ocircumflex"
	enc[213] = "Otilde"
	enc[214] = "Odieresis"
	enc[215] = "multiply"
	enc[216] = "Oslash"
	enc[217] = "Ugrave"
	enc[218] = "Uacute"
	enc[219] = "Ucircumflex"
	enc[220] = "Udieresis"
	enc[221] = "Yacute"
	enc[222] = "Thorn"
	enc[223] = "germandbls"
	enc[224] = "agrave"
	enc[225] = "aacute"
	enc[226] = "acircumflex"
	enc[227] = "atilde"
	enc[228] = "adieresis"
	enc[229] = "aring"
	enc[230] = "ae"
	enc[231] = "ccedilla"
	enc[232] = "egrave"
	enc[233] = "eacute"
	enc[234] = "ecircumflex"
	enc[235] = "edieresis"
	enc[236] = "igrave"
	enc[237] = "iacute"
	enc[238] = "icircumflex"
	enc[239] = "idieresis"
	enc[240] = "eth"
	enc[241] = "ntilde"
	enc[242] = "ograve"
	enc[243] = "oacute"
	enc[244] = "ocircumflex"
	enc[245] = "otilde"
	enc[246] = "odieresis"
	enc[247] = "divide"
	enc[248] = "oslash"
	enc[249] = "ugrave"
	enc[250] = "uacute"
	enc[251] = "ucircumflex"
	enc[252] = "udieresis"
	enc[253] = "yacute"
	enc[254] = "thorn"
	enc[255] = "ydieresis"
	return enc
}()

// AGLGlyphName returns the canonical Adobe Glyph List (AGL) glyph name for
// Unicode scalar value r, or an empty string when r has no named entry in the
// built-in AGL table. Callers needing uniXXXX / uXXXX fallback names can use
// AGLGlyphNames.
func AGLGlyphName(r rune) string {
	if name, ok := aglRuneToName[r]; ok {
		return name
	}
	return ""
}

// AGLGlyphNames returns candidate Adobe Glyph List glyph names for Unicode
// scalar value r in preference order, including canonical AGL name, standard
// aliases, and uniXXXX / uXXXX fallback names.
func AGLGlyphNames(r rune) []string {
	if r < 0 || r > 0x10FFFF || (r >= 0xD800 && r <= 0xDFFF) {
		return nil
	}
	names := make([]string, 0, 4)
	if name, ok := aglRuneToName[r]; ok {
		names = append(names, name)
	}
	if aliases, ok := aglRuneAliases[r]; ok {
		names = append(names, aliases...)
	}
	if r <= 0xFFFF {
		names = append(names, fmt.Sprintf("uni%04X", r), fmt.Sprintf("u%04X", r))
	} else {
		names = append(names, fmt.Sprintf("u%X", r))
	}
	return names
}

// AGLRuneForGlyphName resolves an Adobe Glyph List glyph name (including
// uniXXXX and uXXXX/uXXXXX/uXXXXXX fallback names) to its Unicode scalar value.
func AGLRuneForGlyphName(name string) (rune, bool) {
	if name == "" {
		return 0, false
	}
	if r, ok := aglNameToRune[name]; ok {
		return r, true
	}
	// Strip glyph variant suffixes (e.g. "A.sc", "fi.liga") before fallback lookup.
	if dot := strings.IndexByte(name, '.'); dot > 0 {
		base := name[:dot]
		if r, ok := aglNameToRune[base]; ok {
			return r, true
		}
		name = base
	}
	if strings.HasPrefix(name, "uni") && len(name) == 7 {
		if r, ok := parseUpperHexRune(name[3:]); ok {
			return r, true
		}
	}
	if strings.HasPrefix(name, "u") && len(name) >= 5 && len(name) <= 7 {
		if r, ok := parseUpperHexRune(name[1:]); ok {
			return r, true
		}
	}
	return 0, false
}

func parseUpperHexRune(s string) (rune, bool) {
	if len(s) < 4 || len(s) > 6 {
		return 0, false
	}
	var v uint32
	for i := 0; i < len(s); i++ {
		c := s[i]
		var digit uint32
		switch {
		case c >= '0' && c <= '9':
			digit = uint32(c - '0')
		case c >= 'A' && c <= 'F':
			digit = uint32(c-'A') + 10
		default:
			return 0, false
		}
		v = (v << 4) | digit
	}
	if v > 0x10FFFF || (v >= 0xD800 && v <= 0xDFFF) {
		return 0, false
	}
	return rune(v), true
}

// aglRuneToName maps Unicode scalar values to canonical Adobe Glyph List names.
var aglRuneToName = map[rune]string{
	// Basic ASCII (0x0020..0x007E)
	0x0020: "space",
	0x0021: "exclam",
	0x0022: "quotedbl",
	0x0023: "numbersign",
	0x0024: "dollar",
	0x0025: "percent",
	0x0026: "ampersand",
	0x0027: "quotesingle",
	0x0028: "parenleft",
	0x0029: "parenright",
	0x002A: "asterisk",
	0x002B: "plus",
	0x002C: "comma",
	0x002D: "hyphen",
	0x002E: "period",
	0x002F: "slash",
	0x0030: "zero",
	0x0031: "one",
	0x0032: "two",
	0x0033: "three",
	0x0034: "four",
	0x0035: "five",
	0x0036: "six",
	0x0037: "seven",
	0x0038: "eight",
	0x0039: "nine",
	0x003A: "colon",
	0x003B: "semicolon",
	0x003C: "less",
	0x003D: "equal",
	0x003E: "greater",
	0x003F: "question",
	0x0040: "at",
	0x0041: "A", 0x0042: "B", 0x0043: "C", 0x0044: "D", 0x0045: "E",
	0x0046: "F", 0x0047: "G", 0x0048: "H", 0x0049: "I", 0x004A: "J",
	0x004B: "K", 0x004C: "L", 0x004D: "M", 0x004E: "N", 0x004F: "O",
	0x0050: "P", 0x0051: "Q", 0x0052: "R", 0x0053: "S", 0x0054: "T",
	0x0055: "U", 0x0056: "V", 0x0057: "W", 0x0058: "X", 0x0059: "Y",
	0x005A: "Z",
	0x005B: "bracketleft",
	0x005C: "backslash",
	0x005D: "bracketright",
	0x005E: "asciicircum",
	0x005F: "underscore",
	0x0060: "grave",
	0x0061: "a", 0x0062: "b", 0x0063: "c", 0x0064: "d", 0x0065: "e",
	0x0066: "f", 0x0067: "g", 0x0068: "h", 0x0069: "i", 0x006A: "j",
	0x006B: "k", 0x006C: "l", 0x006D: "m", 0x006E: "n", 0x006F: "o",
	0x0070: "p", 0x0071: "q", 0x0072: "r", 0x0073: "s", 0x0074: "t",
	0x0075: "u", 0x0076: "v", 0x0077: "w", 0x0078: "x", 0x0079: "y",
	0x007A: "z",
	0x007B: "braceleft",
	0x007C: "bar",
	0x007D: "braceright",
	0x007E: "asciitilde",

	// Latin-1 Supplement (0x00A0..0x00FF)
	0x00A0: "space",
	0x00A1: "exclamdown",
	0x00A2: "cent",
	0x00A3: "sterling",
	0x00A4: "currency",
	0x00A5: "yen",
	0x00A6: "brokenbar",
	0x00A7: "section",
	0x00A8: "dieresis",
	0x00A9: "copyright",
	0x00AA: "ordfeminine",
	0x00AB: "guillemotleft",
	0x00AC: "logicalnot",
	0x00AD: "hyphen",
	0x00AE: "registered",
	0x00AF: "macron",
	0x00B0: "degree",
	0x00B1: "plusminus",
	0x00B2: "twosuperior",
	0x00B3: "threesuperior",
	0x00B4: "acute",
	0x00B5: "mu",
	0x00B6: "paragraph",
	0x00B7: "periodcentered",
	0x00B8: "cedilla",
	0x00B9: "onesuperior",
	0x00BA: "ordmasculine",
	0x00BB: "guillemotright",
	0x00BC: "onequarter",
	0x00BD: "onehalf",
	0x00BE: "threequarters",
	0x00BF: "questiondown",
	0x00C0: "Agrave", 0x00C1: "Aacute", 0x00C2: "Acircumflex", 0x00C3: "Atilde",
	0x00C4: "Adieresis", 0x00C5: "Aring", 0x00C6: "AE", 0x00C7: "Ccedilla",
	0x00C8: "Egrave", 0x00C9: "Eacute", 0x00CA: "Ecircumflex", 0x00CB: "Edieresis",
	0x00CC: "Igrave", 0x00CD: "Iacute", 0x00CE: "Icircumflex", 0x00CF: "Idieresis",
	0x00D0: "Eth", 0x00D1: "Ntilde", 0x00D2: "Ograve", 0x00D3: "Oacute",
	0x00D4: "Ocircumflex", 0x00D5: "Otilde", 0x00D6: "Odieresis", 0x00D7: "multiply",
	0x00D8: "Oslash", 0x00D9: "Ugrave", 0x00DA: "Uacute", 0x00DB: "Ucircumflex",
	0x00DC: "Udieresis", 0x00DD: "Yacute", 0x00DE: "Thorn", 0x00DF: "germandbls",
	0x00E0: "agrave", 0x00E1: "aacute", 0x00E2: "acircumflex", 0x00E3: "atilde",
	0x00E4: "adieresis", 0x00E5: "aring", 0x00E6: "ae", 0x00E7: "ccedilla",
	0x00E8: "egrave", 0x00E9: "eacute", 0x00EA: "ecircumflex", 0x00EB: "edieresis",
	0x00EC: "igrave", 0x00ED: "iacute", 0x00EE: "icircumflex", 0x00EF: "idieresis",
	0x00F0: "eth", 0x00F1: "ntilde", 0x00F2: "ograve", 0x00F3: "oacute",
	0x00F4: "ocircumflex", 0x00F5: "otilde", 0x00F6: "odieresis", 0x00F7: "divide",
	0x00F8: "oslash", 0x00F9: "ugrave", 0x00FA: "uacute", 0x00FB: "ucircumflex",
	0x00FC: "udieresis", 0x00FD: "yacute", 0x00FE: "thorn", 0x00FF: "ydieresis",

	// Latin Extended-A (0x0100..0x017F)
	0x0100: "Amacron", 0x0101: "amacron",
	0x0102: "Abreve", 0x0103: "abreve",
	0x0104: "Aogonek", 0x0105: "aogonek",
	0x0106: "Cacute", 0x0107: "cacute",
	0x0108: "Ccircumflex", 0x0109: "ccircumflex",
	0x010A: "Cdotaccent", 0x010B: "cdotaccent",
	0x010C: "Ccaron", 0x010D: "ccaron",
	0x010E: "Dcaron", 0x010F: "dcaron",
	0x0110: "Dcroat", 0x0111: "dcroat",
	0x0112: "Emacron", 0x0113: "emacron",
	0x0114: "Ebreve", 0x0115: "ebreve",
	0x0116: "Edotaccent", 0x0117: "edotaccent",
	0x0118: "Eogonek", 0x0119: "eogonek",
	0x011A: "Ecaron", 0x011B: "ecaron",
	0x011C: "Gcircumflex", 0x011D: "gcircumflex",
	0x011E: "Gbreve", 0x011F: "gbreve",
	0x0120: "Gdotaccent", 0x0121: "gdotaccent",
	0x0122: "Gcommaaccent", 0x0123: "gcommaaccent",
	0x0124: "Hcircumflex", 0x0125: "hcircumflex",
	0x0126: "Hbar", 0x0127: "hbar",
	0x0128: "Itilde", 0x0129: "itilde",
	0x012A: "Imacron", 0x012B: "imacron",
	0x012C: "Ibreve", 0x012D: "ibreve",
	0x012E: "Iogonek", 0x012F: "iogonek",
	0x0130: "Idotaccent", 0x0131: "dotlessi",
	0x0132: "IJ", 0x0133: "ij",
	0x0134: "Jcircumflex", 0x0135: "jcircumflex",
	0x0136: "Kcommaaccent", 0x0137: "kcommaaccent",
	0x0138: "kgreenlandic",
	0x0139: "Lacute", 0x013A: "lacute",
	0x013B: "Lcommaaccent", 0x013C: "lcommaaccent",
	0x013D: "Lcaron", 0x013E: "lcaron",
	0x013F: "Ldot", 0x0140: "ldot",
	0x0141: "Lslash", 0x0142: "lslash",
	0x0143: "Nacute", 0x0144: "nacute",
	0x0145: "Ncommaaccent", 0x0146: "ncommaaccent",
	0x0147: "Ncaron", 0x0148: "ncaron",
	0x0149: "napostrophe",
	0x014A: "Eng", 0x014B: "eng",
	0x014C: "Omacron", 0x014D: "omacron",
	0x014E: "Obreve", 0x014F: "obreve",
	0x0150: "Ohungarumlaut", 0x0151: "ohungarumlaut",
	0x0152: "OE", 0x0153: "oe",
	0x0154: "Racute", 0x0155: "racute",
	0x0156: "Rcommaaccent", 0x0157: "rcommaaccent",
	0x0158: "Rcaron", 0x0159: "rcaron",
	0x015A: "Sacute", 0x015B: "sacute",
	0x015C: "Scircumflex", 0x015D: "scircumflex",
	0x015E: "Scedilla", 0x015F: "scedilla",
	0x0160: "Scaron", 0x0161: "scaron",
	0x0162: "Tcommaaccent", 0x0163: "tcommaaccent",
	0x0164: "Tcaron", 0x0165: "tcaron",
	0x0166: "Tbar", 0x0167: "tbar",
	0x0168: "Utilde", 0x0169: "utilde",
	0x016A: "Umacron", 0x016B: "umacron",
	0x016C: "Ubreve", 0x016D: "ubreve",
	0x016E: "Uring", 0x016F: "uring",
	0x0170: "Uhungarumlaut", 0x0171: "uhungarumlaut",
	0x0172: "Uogonek", 0x0173: "uogonek",
	0x0174: "Wcircumflex", 0x0175: "wcircumflex",
	0x0176: "Ycircumflex", 0x0177: "ycircumflex",
	0x0178: "Ydieresis",
	0x0179: "Zacute", 0x017A: "zacute",
	0x017B: "Zdotaccent", 0x017C: "zdotaccent",
	0x017D: "Zcaron", 0x017E: "zcaron",
	0x017F: "longs",

	// Latin Extended-B & Spacing Modifier Letters
	0x0192: "florin",
	0x01FA: "Aringacute", 0x01FB: "aringacute",
	0x01FC: "AEacute", 0x01FD: "aeacute",
	0x01FE: "Oslashacute", 0x01FF: "oslashacute",
	0x0218: "Scommaaccent", 0x0219: "scommaaccent",
	0x021A: "Tcommaaccent", 0x021B: "tcommaaccent",
	0x0237: "dotlessj",
	0x02C6: "circumflex",
	0x02C7: "caron",
	0x02C9: "macron",
	0x02D8: "breve",
	0x02D9: "dotaccent",
	0x02DA: "ring",
	0x02DB: "ogonek",
	0x02DC: "tilde",
	0x02DD: "hungarumlaut",

	// Greek (0x0384..0x03D6)
	0x0384: "tonos",
	0x0385: "dieresistonos",
	0x0391: "Alpha", 0x0392: "Beta", 0x0393: "Gamma", 0x0394: "Delta",
	0x0395: "Epsilon", 0x0396: "Zeta", 0x0397: "Eta", 0x0398: "Theta",
	0x0399: "Iota", 0x039A: "Kappa", 0x039B: "Lambda", 0x039C: "Mu",
	0x039D: "Nu", 0x039E: "Xi", 0x039F: "Omicron", 0x03A0: "Pi",
	0x03A1: "Rho", 0x03A3: "Sigma", 0x03A4: "Tau", 0x03A5: "Upsilon",
	0x03A6: "Phi", 0x03A7: "Chi", 0x03A8: "Psi", 0x03A9: "Omega",
	0x03B1: "alpha", 0x03B2: "beta", 0x03B3: "gamma", 0x03B4: "delta",
	0x03B5: "epsilon", 0x03B6: "zeta", 0x03B7: "eta", 0x03B8: "theta",
	0x03B9: "iota", 0x03BA: "kappa", 0x03BB: "lambda", 0x03BC: "mu",
	0x03BD: "nu", 0x03BE: "xi", 0x03BF: "omicron", 0x03C0: "pi",
	0x03C1: "rho", 0x03C2: "sigma1", 0x03C3: "sigma", 0x03C4: "tau",
	0x03C5: "upsilon", 0x03C6: "phi", 0x03C7: "chi", 0x03C8: "psi",
	0x03C9: "omega",
	0x03D1: "theta1", 0x03D2: "Upsilon1", 0x03D5: "phi1", 0x03D6: "omega1",

	// Latin Extended Additional
	0x1E80: "Wgrave", 0x1E81: "wgrave",
	0x1E82: "Wacute", 0x1E83: "wacute",
	0x1E84: "Wdieresis", 0x1E85: "wdieresis",
	0x1E9E: "Germandbls",
	0x1EF2: "Ygrave", 0x1EF3: "ygrave",

	// General Punctuation & Typography
	0x2012: "figuredash",
	0x2013: "endash",
	0x2014: "emdash",
	0x2015: "horizontalbar",
	0x2017: "underscoredbl",
	0x2018: "quoteleft",
	0x2019: "quoteright",
	0x201A: "quotesinglbase",
	0x201B: "quotereversed",
	0x201C: "quotedblleft",
	0x201D: "quotedblright",
	0x201E: "quotedblbase",
	0x2020: "dagger",
	0x2021: "daggerdbl",
	0x2022: "bullet",
	0x2024: "onedotenleader",
	0x2025: "twodotenleader",
	0x2026: "ellipsis",
	0x2030: "perthousand",
	0x2032: "minute",
	0x2033: "second",
	0x2039: "guilsinglleft",
	0x203A: "guilsinglright",
	0x203C: "exclamdbl",
	0x2044: "fraction",

	// Currency Symbols
	0x20A1: "colonmonetary",
	0x20A3: "franc",
	0x20A4: "lira",
	0x20A7: "peseta",
	0x20AB: "dong",
	0x20AC: "Euro",

	// Letterlike, Number Forms & Arrows
	0x2111: "Ifraktur",
	0x2116: "afii61352",
	0x2118: "weierstrass",
	0x211C: "Rfraktur",
	0x2122: "trademark",
	0x2126: "Omega",
	0x212E: "estimated",
	0x2135: "aleph",
	0x2153: "onethird",
	0x2154: "twothirds",
	0x215B: "oneeighth",
	0x215C: "threeeighths",
	0x215D: "fiveeighths",
	0x215E: "seveneighths",
	0x2190: "arrowleft",
	0x2191: "arrowup",
	0x2192: "arrowright",
	0x2193: "arrowdown",
	0x2194: "arrowboth",
	0x2195: "arrowupdn",
	0x21D0: "arrowdblleft",
	0x21D1: "arrowdblup",
	0x21D2: "arrowdblright",
	0x21D3: "arrowdbldown",
	0x21D4: "arrowdblboth",

	// Mathematical Operators & Geometric / Misc Symbols
	0x2200: "universal",
	0x2202: "partialdiff",
	0x2203: "existential",
	0x2205: "emptyset",
	0x2206: "Delta",
	0x2207: "gradient",
	0x2208: "element",
	0x2209: "notelement",
	0x220B: "suchthat",
	0x220F: "product",
	0x2211: "summation",
	0x2212: "minus",
	0x2215: "fraction",
	0x2217: "asteriskmath",
	0x2219: "periodcentered",
	0x221A: "radical",
	0x221D: "proportional",
	0x221E: "infinity",
	0x221F: "orthogonal",
	0x2220: "angle",
	0x2227: "logicaland",
	0x2228: "logicalor",
	0x2229: "intersection",
	0x222A: "union",
	0x222B: "integral",
	0x2234: "therefore",
	0x223C: "similar",
	0x2245: "congruent",
	0x2248: "approxequal",
	0x2260: "notequal",
	0x2261: "equivalence",
	0x2264: "lessequal",
	0x2265: "greaterequal",
	0x2282: "propersubset",
	0x2283: "propersuperset",
	0x2284: "notsubset",
	0x2286: "reflexsubset",
	0x2287: "reflexsuperset",
	0x2295: "circleplus",
	0x2297: "circlemultiply",
	0x22A5: "perpendicular",
	0x22C5: "dotmath",
	0x25CA: "lozenge",
	0x2660: "spade",
	0x2663: "club",
	0x2665: "heart",
	0x2666: "diamond",

	// Alphabetic Presentation Forms (Ligatures)
	0xFB00: "ff",
	0xFB01: "fi",
	0xFB02: "fl",
	0xFB03: "ffi",
	0xFB04: "ffl",
}

// aglRuneAliases provides secondary AGL / PostScript glyph names for runes
// that fonts commonly store under alternate names.
var aglRuneAliases = map[rune][]string{
	0x00A0: {"nbspace"},
	0x00AD: {"sfthyphen"},
	0x00B5: {"mu1"},
	0x0162: {"Tcedilla"},
	0x0163: {"tcedilla"},
	0x20AC: {"euro"},
	0x2215: {"divisionslash"},
}

var aglNameToRune = func() map[string]rune {
	m := make(map[string]rune, len(aglRuneToName)+len(aglRuneAliases)*2)
	// Populate canonical entries first; prefer lower codepoints when two
	// Unicode scalars share a canonical PostScript name (e.g. space, Delta,
	// Omega, mu, hyphen, fraction, periodcentered).
	for r, name := range aglRuneToName {
		if prev, exists := m[name]; !exists || r < prev {
			m[name] = r
		}
	}
	for r, aliases := range aglRuneAliases {
		for _, alias := range aliases {
			if _, exists := m[alias]; !exists {
				m[alias] = r
			}
		}
	}
	return m
}()
