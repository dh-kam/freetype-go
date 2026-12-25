package sfnt

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sort"

	"github.com/dh-kam/freetype-go/api"
)

type HeadTable struct {
	MajorVersion       uint16
	MinorVersion       uint16
	FontRevision       int32
	CheckSumAdjustment uint32
	MagicNumber        uint32
	Flags              uint16
	UnitsPerEm         uint16
	Created            int64
	Modified           int64
	XMin               int16
	YMin               int16
	XMax               int16
	YMax               int16
	MacStyle           uint16
	LowestRecPPEM      uint16
	FontDirectionHint  int16
	IndexToLocFormat   int16 // 0 for short offsets (uint16), 1 for long (uint32)
	GlyphDataFormat    int16
}

// MaxpTable represents the 'maxp' maximum profile table.
type MaxpTable struct {
	Version               uint32
	NumGlyphs             uint16
	MaxPoints             uint16
	MaxContours           uint16
	MaxCompositePoints    uint16
	MaxCompositeContours  uint16
	MaxZones              uint16
	MaxTwilightPoints     uint16
	MaxStorage            uint16
	MaxFunctionDefs       uint16
	MaxInstructionDefs    uint16
	MaxStackElements      uint16
	MaxSizeOfInstructions uint16
	MaxComponentElements  uint16
	MaxComponentDepth     uint16
}

func parseHead(s api.Stream) (HeadTable, error) {
	var h HeadTable
	if s.Size() < 54 {
		return h, errors.New("head table too short")
	}

	var buf [54]byte
	var data []byte
	if bs, ok := s.(bytesStream); ok {
		if raw := bs.Bytes(); len(raw) >= 54 {
			data = raw[:54]
		}
	}
	if data == nil {
		if err := readExactAt(s, buf[:], 0); err != nil {
			return h, err
		}
		data = buf[:]
	}

	h.MajorVersion = binary.BigEndian.Uint16(data[0:2])
	h.MinorVersion = binary.BigEndian.Uint16(data[2:4])
	h.FontRevision = int32(binary.BigEndian.Uint32(data[4:8]))
	h.CheckSumAdjustment = binary.BigEndian.Uint32(data[8:12])
	h.MagicNumber = binary.BigEndian.Uint32(data[12:16])
	h.Flags = binary.BigEndian.Uint16(data[16:18])
	h.UnitsPerEm = binary.BigEndian.Uint16(data[18:20])
	h.Created = int64(binary.BigEndian.Uint64(data[20:28]))
	h.Modified = int64(binary.BigEndian.Uint64(data[28:36]))
	h.XMin = int16(binary.BigEndian.Uint16(data[36:38]))
	h.YMin = int16(binary.BigEndian.Uint16(data[38:40]))
	h.XMax = int16(binary.BigEndian.Uint16(data[40:42]))
	h.YMax = int16(binary.BigEndian.Uint16(data[42:44]))
	h.MacStyle = binary.BigEndian.Uint16(data[44:46])
	h.LowestRecPPEM = binary.BigEndian.Uint16(data[46:48])
	h.FontDirectionHint = int16(binary.BigEndian.Uint16(data[48:50]))
	h.IndexToLocFormat = int16(binary.BigEndian.Uint16(data[50:52]))
	h.GlyphDataFormat = int16(binary.BigEndian.Uint16(data[52:54]))

	return h, nil
}

// HheaTable represents the 'hhea' horizontal header table.
type HheaTable struct {
	Ascender            int16
	Descender           int16
	LineGap             int16
	AdvanceWidthMax     uint16
	MinLeftSideBearing  int16
	MinRightSideBearing int16
	XMaxExtent          int16
	CaretSlopeRise      int16
	CaretSlopeRun       int16
	CaretOffset         int16
	MetricDataFormat    int16
	NumberOfHMetrics    uint16
}

func parseHhea(s api.Stream) (HheaTable, error) {
	var h HheaTable
	if s.Size() < 36 {
		return h, errors.New("hhea table too short")
	}

	var buf [36]byte
	var data []byte
	if bs, ok := s.(bytesStream); ok {
		if raw := bs.Bytes(); len(raw) >= 36 {
			data = raw[:36]
		}
	}
	if data == nil {
		if err := readExactAt(s, buf[:], 0); err != nil {
			return h, err
		}
		data = buf[:]
	}

	h.Ascender = int16(binary.BigEndian.Uint16(data[4:6]))
	h.Descender = int16(binary.BigEndian.Uint16(data[6:8]))
	h.LineGap = int16(binary.BigEndian.Uint16(data[8:10]))
	h.AdvanceWidthMax = binary.BigEndian.Uint16(data[10:12])
	h.MinLeftSideBearing = int16(binary.BigEndian.Uint16(data[12:14]))
	h.MinRightSideBearing = int16(binary.BigEndian.Uint16(data[14:16]))
	h.XMaxExtent = int16(binary.BigEndian.Uint16(data[16:18]))
	h.CaretSlopeRise = int16(binary.BigEndian.Uint16(data[18:20]))
	h.CaretSlopeRun = int16(binary.BigEndian.Uint16(data[20:22]))
	h.CaretOffset = int16(binary.BigEndian.Uint16(data[22:24]))
	h.MetricDataFormat = int16(binary.BigEndian.Uint16(data[32:34]))
	h.NumberOfHMetrics = binary.BigEndian.Uint16(data[34:36])

	return h, nil
}

// HMetric represents a single horizontal metric.
type HMetric struct {
	AdvanceWidth    uint16
	LeftSideBearing int16
}

// HmtxTable represents the 'hmtx' horizontal metrics table.
type HmtxTable struct {
	HMetrics         []HMetric
	LeftSideBearings []int16
}

func parseHmtx(s api.Stream, numGlyphs int, numberOfHMetrics int) (HmtxTable, error) {
	var h HmtxTable

	if numberOfHMetrics < 0 || numGlyphs < 0 || numberOfHMetrics > numGlyphs {
		return h, errors.New("invalid hmtx metrics count")
	}
	required := int64(numberOfHMetrics)*4 + int64(numGlyphs-numberOfHMetrics)*2
	if s.Size() < required {
		return h, errors.New("hmtx table too short")
	}

	data, err := readStreamView(s)
	if err != nil {
		return h, err
	}
	if int64(len(data)) < required {
		return h, errors.New("hmtx table too short")
	}

	h.HMetrics = make([]HMetric, numberOfHMetrics)
	for i := 0; i < numberOfHMetrics; i++ {
		off := i * 4
		h.HMetrics[i].AdvanceWidth = binary.BigEndian.Uint16(data[off : off+2])
		h.HMetrics[i].LeftSideBearing = int16(binary.BigEndian.Uint16(data[off+2 : off+4]))
	}

	numLSB := numGlyphs - numberOfHMetrics
	if numLSB > 0 {
		h.LeftSideBearings = make([]int16, numLSB)
		offset := numberOfHMetrics * 4
		for i := 0; i < numLSB; i++ {
			off := offset + i*2
			h.LeftSideBearings[i] = int16(binary.BigEndian.Uint16(data[off : off+2]))
		}
	}

	return h, nil
}

func parseMaxp(s api.Stream) (MaxpTable, error) {
	var m MaxpTable
	var err error

	if s.Size() < 6 {
		return m, errors.New("maxp table too short")
	}

	m.Version, err = readUint32(s, 0)
	if err != nil {
		return m, err
	}
	m.NumGlyphs, err = readUint16(s, 4)
	if err != nil {
		return m, err
	}

	if m.Version == 0x00010000 {
		if s.Size() < 32 {
			return m, errors.New("maxp table version 1.0 too short")
		}
		m.MaxPoints, _ = readUint16(s, 6)
		m.MaxContours, _ = readUint16(s, 8)
		m.MaxCompositePoints, _ = readUint16(s, 10)
		m.MaxCompositeContours, _ = readUint16(s, 12)
		m.MaxZones, _ = readUint16(s, 14)
		m.MaxTwilightPoints, _ = readUint16(s, 16)
		m.MaxStorage, _ = readUint16(s, 18)
		m.MaxFunctionDefs, _ = readUint16(s, 20)
		m.MaxInstructionDefs, _ = readUint16(s, 22)
		m.MaxStackElements, _ = readUint16(s, 24)
		m.MaxSizeOfInstructions, _ = readUint16(s, 26)
		m.MaxComponentElements, _ = readUint16(s, 28)
		m.MaxComponentDepth, _ = readUint16(s, 30)
	}

	return m, nil
}

func parseFpgm(s api.Stream) ([]byte, error) {
	return readStreamData(s)
}

func parsePrep(s api.Stream) ([]byte, error) {
	return readStreamData(s)
}

const (
	maxCVTEntries     = 65536
	maxHdmxTotalBytes = 32 << 20
)

func parseCvt(s api.Stream) ([]int32, error) {
	if s == nil {
		return nil, errors.New("nil cvt stream")
	}
	size := s.Size()
	if size < 0 {
		return nil, errors.New("negative cvt table size")
	}
	if size > maxSFNTTableStreamBytes {
		return nil, fmt.Errorf("cvt table size %d exceeds maximum allowed table size", size)
	}
	n := size / 2
	if n > maxCVTEntries {
		return nil, fmt.Errorf("cvt table entry count %d exceeds maximum allowed %d", n, maxCVTEntries)
	}
	cvt := make([]int32, n)
	for i := int64(0); i < n; i++ {
		val, err := readInt16(s, i*2)
		if err != nil {
			return nil, err
		}
		// CVT values are initially in FUnits.
		// They will be scaled by the interpreter if needed,
		// but the table itself stores them as-is.
		cvt[i] = int32(val)
	}
	return cvt, nil
}

// OS2Table represents the 'OS/2' OS/2 and Windows metrics table.
type OS2Table struct {
	Version             uint16
	XAvgCharWidth       int16
	UsWeightClass       uint16
	UsWidthClass        uint16
	FsType              uint16
	YSubscriptXSize     int16
	YSubscriptYSize     int16
	YSubscriptXOffset   int16
	YSubscriptYOffset   int16
	YSuperscriptXSize   int16
	YSuperscriptYSize   int16
	YSuperscriptXOffset int16
	YSuperscriptYOffset int16
	YStrikeoutSize      int16
	YStrikeoutPosition  int16
	SFamilyClass        int16
	Panose              [10]byte
	UlUnicodeRange1     uint32
	UlUnicodeRange2     uint32
	UlUnicodeRange3     uint32
	UlUnicodeRange4     uint32
	AchVendID           [4]byte
	FsSelection         uint16
	UsFirstCharIndex    uint16
	UsLastCharIndex     uint16
	STypoAscender       int16
	STypoDescender      int16
	STypoLineGap        int16
	UsWinAscent         uint16
	UsWinDescent        uint16
	UlCodePageRange1    uint32
	UlCodePageRange2    uint32
	SxHeight            int16
	SCapHeight          int16
	UsDefaultChar       uint16
	UsBreakChar         uint16
	UsMaxContext        uint16
}

func parseOS2(s api.Stream) (OS2Table, error) {
	var t OS2Table
	var err error

	if s.Size() < 78 {
		return t, errors.New("OS/2 table too short")
	}

	t.Version, err = readUint16(s, 0)
	if err != nil {
		return t, err
	}
	t.XAvgCharWidth, err = readInt16(s, 2)
	if err != nil {
		return t, err
	}
	t.UsWeightClass, err = readUint16(s, 4)
	if err != nil {
		return t, err
	}
	t.UsWidthClass, err = readUint16(s, 6)
	if err != nil {
		return t, err
	}
	t.FsType, err = readUint16(s, 8)
	if err != nil {
		return t, err
	}
	t.YSubscriptXSize, err = readInt16(s, 10)
	if err != nil {
		return t, err
	}
	t.YSubscriptYSize, err = readInt16(s, 12)
	if err != nil {
		return t, err
	}
	t.YSubscriptXOffset, err = readInt16(s, 14)
	if err != nil {
		return t, err
	}
	t.YSubscriptYOffset, err = readInt16(s, 16)
	if err != nil {
		return t, err
	}
	t.YSuperscriptXSize, err = readInt16(s, 18)
	if err != nil {
		return t, err
	}
	t.YSuperscriptYSize, err = readInt16(s, 20)
	if err != nil {
		return t, err
	}
	t.YSuperscriptXOffset, err = readInt16(s, 22)
	if err != nil {
		return t, err
	}
	t.YSuperscriptYOffset, err = readInt16(s, 24)
	if err != nil {
		return t, err
	}
	t.YStrikeoutSize, err = readInt16(s, 26)
	if err != nil {
		return t, err
	}
	t.YStrikeoutPosition, err = readInt16(s, 28)
	if err != nil {
		return t, err
	}
	t.SFamilyClass, err = readInt16(s, 30)
	if err != nil {
		return t, err
	}
	if err := readExactAt(s, t.Panose[:], 32); err != nil {
		return t, err
	}
	t.UlUnicodeRange1, err = readUint32(s, 42)
	if err != nil {
		return t, err
	}
	t.UlUnicodeRange2, err = readUint32(s, 46)
	if err != nil {
		return t, err
	}
	t.UlUnicodeRange3, err = readUint32(s, 50)
	if err != nil {
		return t, err
	}
	t.UlUnicodeRange4, err = readUint32(s, 54)
	if err != nil {
		return t, err
	}
	if err := readExactAt(s, t.AchVendID[:], 58); err != nil {
		return t, err
	}
	t.FsSelection, err = readUint16(s, 62)
	if err != nil {
		return t, err
	}
	t.UsFirstCharIndex, err = readUint16(s, 64)
	if err != nil {
		return t, err
	}
	t.UsLastCharIndex, err = readUint16(s, 66)
	if err != nil {
		return t, err
	}
	t.STypoAscender, err = readInt16(s, 68)
	if err != nil {
		return t, err
	}
	t.STypoDescender, err = readInt16(s, 70)
	if err != nil {
		return t, err
	}
	t.STypoLineGap, err = readInt16(s, 72)
	if err != nil {
		return t, err
	}
	t.UsWinAscent, err = readUint16(s, 74)
	if err != nil {
		return t, err
	}
	t.UsWinDescent, err = readUint16(s, 76)
	if err != nil {
		return t, err
	}

	if t.Version >= 1 && s.Size() >= 86 {
		t.UlCodePageRange1, err = readUint32(s, 78)
		if err != nil {
			return t, err
		}
		t.UlCodePageRange2, err = readUint32(s, 82)
		if err != nil {
			return t, err
		}
	}

	if t.Version >= 2 && s.Size() >= 96 {
		t.SxHeight, err = readInt16(s, 86)
		if err != nil {
			return t, err
		}
		t.SCapHeight, err = readInt16(s, 88)
		if err != nil {
			return t, err
		}
		t.UsDefaultChar, err = readUint16(s, 90)
		if err != nil {
			return t, err
		}
		t.UsBreakChar, err = readUint16(s, 92)
		if err != nil {
			return t, err
		}
		t.UsMaxContext, err = readUint16(s, 94)
		if err != nil {
			return t, err
		}
	}

	return t, nil
}

// PostTable represents the 'post' PostScript information table.
type PostTable struct {
	Version            uint32
	ItalicAngle        int32
	UnderlinePosition  int16
	UnderlineThickness int16
	IsFixedPitch       uint32
	MinMemType42       uint32
	MaxMemType42       uint32
	MinMemType1        uint32
	MaxMemType1        uint32
	// Version 2.0 fields
	NumGlyphs   uint16
	GlyphNameID []uint16
	Names       []string
}

func parsePost(s api.Stream) (PostTable, error) {
	var t PostTable
	var err error

	if s.Size() < 32 {
		return t, errors.New("post table too short")
	}

	t.Version, err = readUint32(s, 0)
	if err != nil {
		return t, err
	}
	t.ItalicAngle, err = readInt32(s, 4)
	if err != nil {
		return t, err
	}
	t.UnderlinePosition, err = readInt16(s, 8)
	if err != nil {
		return t, err
	}
	t.UnderlineThickness, err = readInt16(s, 10)
	if err != nil {
		return t, err
	}
	t.IsFixedPitch, err = readUint32(s, 12)
	if err != nil {
		return t, err
	}
	t.MinMemType42, err = readUint32(s, 16)
	if err != nil {
		return t, err
	}
	t.MaxMemType42, err = readUint32(s, 20)
	if err != nil {
		return t, err
	}
	t.MinMemType1, err = readUint32(s, 24)
	if err != nil {
		return t, err
	}
	t.MaxMemType1, err = readUint32(s, 28)
	if err != nil {
		return t, err
	}

	if t.Version == 0x00020000 && s.Size() >= 34 {
		t.NumGlyphs, err = readUint16(s, 32)
		if err != nil {
			return t, err
		}
		offset := 34 + int64(t.NumGlyphs)*2
		if offset > s.Size() {
			return t, errors.New("post table too short for glyph name indices")
		}
		t.GlyphNameID = make([]uint16, t.NumGlyphs)
		maxCustomNames := 0
		for i := 0; i < int(t.NumGlyphs); i++ {
			t.GlyphNameID[i], err = readUint16(s, 34+int64(i)*2)
			if err != nil {
				return t, err
			}
			if id := int(t.GlyphNameID[i]); id >= len(macintoshPostGlyphNames) {
				needed := id - len(macintoshPostGlyphNames) + 1
				if needed > maxCustomNames {
					maxCustomNames = needed
				}
			}
		}

		// Read Pascal strings, capped to the highest custom name index referenced
		// (and bounded by uint16 glyph name ID space).
		for offset < s.Size() && len(t.Names) < maxCustomNames {
			length, err := readByte(s, offset)
			if err != nil {
				break
			}
			offset++
			if length == 0 {
				t.Names = append(t.Names, "")
				continue
			}
			name := make([]byte, length)
			if err := readExactAt(s, name, offset); err != nil {
				break
			}
			t.Names = append(t.Names, string(name))
			offset += int64(length)
		}
	}

	return t, nil
}

func (t PostTable) GlyphName(glyphIndex int) (string, bool) {
	if glyphIndex < 0 {
		return "", false
	}
	switch t.Version {
	case 0x00010000:
		if glyphIndex >= len(macintoshPostGlyphNames) {
			return "", false
		}
		name := macintoshPostGlyphNames[glyphIndex]
		return name, name != ""
	case 0x00020000:
		if glyphIndex >= len(t.GlyphNameID) {
			return "", false
		}
		nameID := int(t.GlyphNameID[glyphIndex])
		if nameID < len(macintoshPostGlyphNames) {
			name := macintoshPostGlyphNames[nameID]
			return name, name != ""
		}
		customIndex := nameID - len(macintoshPostGlyphNames)
		if customIndex < 0 || customIndex >= len(t.Names) {
			return "", false
		}
		name := t.Names[customIndex]
		return name, name != ""
	default:
		return "", false
	}
}

var macintoshPostGlyphNames = [...]string{
	".notdef", ".null", "nonmarkingreturn", "space", "exclam", "quotedbl",
	"numbersign", "dollar", "percent", "ampersand", "quotesingle",
	"parenleft", "parenright", "asterisk", "plus", "comma", "hyphen",
	"period", "slash", "zero", "one", "two", "three", "four", "five", "six",
	"seven", "eight", "nine", "colon", "semicolon", "less", "equal",
	"greater", "question", "at", "A", "B", "C", "D", "E", "F", "G", "H",
	"I", "J", "K", "L", "M", "N", "O", "P", "Q", "R", "S", "T", "U", "V",
	"W", "X", "Y", "Z", "bracketleft", "backslash", "bracketright",
	"asciicircum", "underscore", "grave", "a", "b", "c", "d", "e", "f",
	"g", "h", "i", "j", "k", "l", "m", "n", "o", "p", "q", "r", "s",
	"t", "u", "v", "w", "x", "y", "z", "braceleft", "bar",
	"braceright", "asciitilde", "Adieresis", "Aring", "Ccedilla",
	"Eacute", "Ntilde", "Odieresis", "Udieresis", "aacute", "agrave",
	"acircumflex", "adieresis", "atilde", "aring", "ccedilla", "eacute",
	"egrave", "ecircumflex", "edieresis", "iacute", "igrave",
	"icircumflex", "idieresis", "ntilde", "oacute", "ograve",
	"ocircumflex", "odieresis", "otilde", "uacute", "ugrave",
	"ucircumflex", "udieresis", "dagger", "degree", "cent", "sterling",
	"section", "bullet", "paragraph", "germandbls", "registered",
	"copyright", "trademark", "acute", "dieresis", "notequal", "AE",
	"Oslash", "infinity", "plusminus", "lessequal", "greaterequal", "yen",
	"mu", "partialdiff", "summation", "product", "pi", "integral",
	"ordfeminine", "ordmasculine", "Omega", "ae", "oslash",
	"questiondown", "exclamdown", "logicalnot", "radical", "florin",
	"approxequal", "Delta", "guillemotleft", "guillemotright", "ellipsis",
	"nonbreakingspace", "Agrave", "Atilde", "Otilde", "OE", "oe",
	"endash", "emdash", "quotedblleft", "quotedblright", "quoteleft",
	"quoteright", "divide", "lozenge", "ydieresis", "Ydieresis",
	"fraction", "currency", "guilsinglleft", "guilsinglright", "fi", "fl",
	"daggerdbl", "periodcentered", "quotesinglbase", "quotedblbase",
	"perthousand", "Acircumflex", "Ecircumflex", "Aacute", "Edieresis",
	"Egrave", "Iacute", "Icircumflex", "Idieresis", "Igrave", "Oacute",
	"Ocircumflex", "apple", "Ograve", "Uacute", "Ucircumflex", "Ugrave",
	"dotlessi", "circumflex", "tilde", "macron", "breve", "dotaccent",
	"ring", "cedilla", "hungarumlaut", "ogonek", "caron", "Lslash",
	"lslash", "Scaron", "scaron", "Zcaron", "zcaron", "brokenbar", "Eth",
	"eth", "Yacute", "yacute", "Thorn", "thorn", "minus", "multiply",
	"onesuperior", "twosuperior", "threesuperior", "onehalf", "onequarter",
	"threequarters", "franc", "Gbreve", "gbreve", "Idotaccent", "Scedilla",
	"scedilla", "Cacute", "cacute", "Ccaron", "ccaron", "dcroat",
}

// VMetric represents a single vertical metric.
type VMetric struct {
	AdvanceHeight  uint16
	TopSideBearing int16
}

// VmtxTable represents the 'vmtx' vertical metrics table.
type VmtxTable struct {
	VMetrics        []VMetric
	TopSideBearings []int16
}

func parseVmtx(s api.Stream, numGlyphs int, numberOfVMetrics int) (VmtxTable, error) {
	var v VmtxTable
	var err error

	if numberOfVMetrics < 0 || numGlyphs < 0 || numberOfVMetrics > numGlyphs {
		return v, errors.New("invalid vmtx metrics count")
	}
	required := int64(numberOfVMetrics)*4 + int64(numGlyphs-numberOfVMetrics)*2
	if required > maxSFNTTableStreamBytes {
		return v, fmt.Errorf("vmtx table size %d exceeds maximum allowed table size", required)
	}
	if s.Size() < required {
		return v, errors.New("vmtx table too short")
	}

	v.VMetrics = make([]VMetric, numberOfVMetrics)
	for i := 0; i < numberOfVMetrics; i++ {
		v.VMetrics[i].AdvanceHeight, err = readUint16(s, int64(i*4))
		if err != nil {
			return v, err
		}
		v.VMetrics[i].TopSideBearing, err = readInt16(s, int64(i*4+2))
		if err != nil {
			return v, err
		}
	}

	numTSB := numGlyphs - numberOfVMetrics
	if numTSB > 0 {
		v.TopSideBearings = make([]int16, numTSB)
		offset := int64(numberOfVMetrics * 4)
		for i := 0; i < numTSB; i++ {
			v.TopSideBearings[i], err = readInt16(s, offset+int64(i*2))
			if err != nil {
				return v, err
			}
		}
	}

	return v, nil
}

// VheaTable represents the 'vhea' vertical header table.
type VheaTable struct {
	Version              uint32
	Ascent               int16
	Descent              int16
	LineGap              int16
	AdvanceHeightMax     uint16
	MinTopSideBearing    int16
	MinBottomSideBearing int16
	YMaxExtent           int16
	CaretSlopeRise       int16
	CaretSlopeRun        int16
	CaretOffset          int16
	Reserved             [4]int16
	MetricDataFormat     int16
	NumOfLongVerMetrics  uint16

	advanceHeightMax     int16
	minTopSideBearing    int16
	minBottomSideBearing int16
	yMaxExtent           int16
	caretSlopeRise       int16
	caretSlopeRun        int16
	caretOffset          int16
	metricDataFormat     int16
}

func parseVhea(s api.Stream) (VheaTable, error) {
	var h VheaTable
	var err error

	if s.Size() < 36 {
		return h, errors.New("vhea table too short")
	}

	h.Version, err = readUint32(s, 0)
	if err != nil {
		return h, err
	}
	h.Ascent, err = readInt16(s, 4)
	if err != nil {
		return h, err
	}
	h.Descent, err = readInt16(s, 6)
	if err != nil {
		return h, err
	}
	h.LineGap, err = readInt16(s, 8)
	if err != nil {
		return h, err
	}
	h.AdvanceHeightMax, err = readUint16(s, 10)
	if err != nil {
		return h, err
	}
	h.advanceHeightMax = int16(h.AdvanceHeightMax)
	h.MinTopSideBearing, err = readInt16(s, 12)
	if err != nil {
		return h, err
	}
	h.minTopSideBearing = h.MinTopSideBearing
	h.MinBottomSideBearing, err = readInt16(s, 14)
	if err != nil {
		return h, err
	}
	h.minBottomSideBearing = h.MinBottomSideBearing
	h.YMaxExtent, err = readInt16(s, 16)
	if err != nil {
		return h, err
	}
	h.yMaxExtent = h.YMaxExtent
	h.CaretSlopeRise, err = readInt16(s, 18)
	if err != nil {
		return h, err
	}
	h.caretSlopeRise = h.CaretSlopeRise
	h.CaretSlopeRun, err = readInt16(s, 20)
	if err != nil {
		return h, err
	}
	h.caretSlopeRun = h.CaretSlopeRun
	h.CaretOffset, err = readInt16(s, 22)
	if err != nil {
		return h, err
	}
	h.caretOffset = h.CaretOffset
	for i := range h.Reserved {
		h.Reserved[i], err = readInt16(s, 24+int64(i*2))
		if err != nil {
			return h, err
		}
	}
	h.MetricDataFormat, err = readInt16(s, 32)
	if err != nil {
		return h, err
	}
	h.metricDataFormat = h.MetricDataFormat
	h.NumOfLongVerMetrics, err = readUint16(s, 34)
	if err != nil {
		return h, err
	}

	return h, nil
}

// VertOriginYMetric represents a single vertical origin Y metric.
type VertOriginYMetric struct {
	GlyphIndex  uint16
	VertOriginY int16
}

// VORGTable represents the 'VORG' vertical origin table.
type VORGTable struct {
	MajorVersion          uint16
	MinorVersion          uint16
	DefaultVertOriginY    int16
	NumVertOriginYMetrics uint16
	VertOriginYMetrics    []VertOriginYMetric
}

func parseVORG(s api.Stream) (VORGTable, error) {
	var t VORGTable
	var err error

	if s.Size() < 8 {
		return t, errors.New("VORG table too short")
	}

	t.MajorVersion, err = readUint16(s, 0)
	if err != nil {
		return t, err
	}
	t.MinorVersion, err = readUint16(s, 2)
	if err != nil {
		return t, err
	}
	t.DefaultVertOriginY, err = readInt16(s, 4)
	if err != nil {
		return t, err
	}
	t.NumVertOriginYMetrics, err = readUint16(s, 6)
	if err != nil {
		return t, err
	}

	if s.Size() < 8+int64(t.NumVertOriginYMetrics)*4 {
		return t, errors.New("VORG table too short for metrics")
	}

	t.VertOriginYMetrics = make([]VertOriginYMetric, t.NumVertOriginYMetrics)
	unsorted := false
	for i := 0; i < int(t.NumVertOriginYMetrics); i++ {
		t.VertOriginYMetrics[i].GlyphIndex, err = readUint16(s, int64(8+i*4))
		if err != nil {
			return t, err
		}
		t.VertOriginYMetrics[i].VertOriginY, err = readInt16(s, int64(8+i*4+2))
		if err != nil {
			return t, err
		}
		if i > 0 && t.VertOriginYMetrics[i].GlyphIndex < t.VertOriginYMetrics[i-1].GlyphIndex {
			unsorted = true
		}
	}
	if unsorted {
		sort.Slice(t.VertOriginYMetrics, func(i, j int) bool {
			return t.VertOriginYMetrics[i].GlyphIndex < t.VertOriginYMetrics[j].GlyphIndex
		})
	}

	return t, nil
}

type GaspRange struct {
	RangeMaxPPEM      uint16
	RangeGaspBehavior uint16
}

type GaspTable struct {
	Version    uint16
	NumRanges  uint16
	GaspRanges []GaspRange
}

func parseGasp(s api.Stream) (GaspTable, error) {
	var t GaspTable
	var err error
	if s.Size() < 4 {
		return t, errors.New("gasp table too short")
	}
	t.Version, err = readUint16(s, 0)
	if err != nil {
		return t, err
	}
	t.NumRanges, err = readUint16(s, 2)
	if err != nil {
		return t, err
	}

	if s.Size() < 4+int64(t.NumRanges)*4 {
		return t, errors.New("gasp table too short for ranges")
	}
	t.GaspRanges = make([]GaspRange, t.NumRanges)
	for i := 0; i < int(t.NumRanges); i++ {
		t.GaspRanges[i].RangeMaxPPEM, err = readUint16(s, 4+int64(i*4))
		if err != nil {
			return t, err
		}
		t.GaspRanges[i].RangeGaspBehavior, err = readUint16(s, 4+int64(i*4)+2)
		if err != nil {
			return t, err
		}
	}
	return t, nil
}

type VDMXTable struct {
	Version       uint16
	NumRatios     uint16
	NumVDMXGroups uint16
	RatioRanges   []VDMXRatioRange
	GroupOffsets  []uint16
	Groups        []VDMXGroup
}

type VDMXRatioRange struct {
	CharSet     byte
	XRatio      byte
	YStartRatio byte
	YEndRatio   byte
}

type VDMXGroup struct {
	StartSize byte
	EndSize   byte
	Records   []VDMXRecord
}

type VDMXRecord struct {
	YPelHeight uint16
	YMax       int16
	YMin       int16
}

func parseVDMX(s api.Stream) (VDMXTable, error) {
	var t VDMXTable
	var err error
	if s.Size() < 6 {
		return t, errors.New("VDMX table too short")
	}
	t.Version, err = readUint16(s, 0)
	if err != nil {
		return t, err
	}
	t.NumVDMXGroups, err = readUint16(s, 2)
	if err != nil {
		return t, err
	}
	t.NumRatios, err = readUint16(s, 4)
	if err != nil {
		return t, err
	}

	ratioCount := int(t.NumRatios)
	ratioRangesOffset := int64(6)
	groupOffsetsOffset := ratioRangesOffset + int64(ratioCount*4)
	groupDataMinOffset := groupOffsetsOffset + int64(ratioCount*2)
	if s.Size() < groupDataMinOffset {
		return t, errors.New("VDMX table too short for ratio ranges")
	}

	t.RatioRanges = make([]VDMXRatioRange, ratioCount)
	for i := 0; i < ratioCount; i++ {
		rangeOffset := ratioRangesOffset + int64(i*4)
		t.RatioRanges[i].CharSet, err = readByte(s, rangeOffset)
		if err != nil {
			return t, err
		}
		t.RatioRanges[i].XRatio, err = readByte(s, rangeOffset+1)
		if err != nil {
			return t, err
		}
		t.RatioRanges[i].YStartRatio, err = readByte(s, rangeOffset+2)
		if err != nil {
			return t, err
		}
		t.RatioRanges[i].YEndRatio, err = readByte(s, rangeOffset+3)
		if err != nil {
			return t, err
		}
	}

	const maxVDMXTotalRecords = 65536
	t.GroupOffsets = make([]uint16, ratioCount)
	seenGroupOffsets := make(map[uint16]bool, ratioCount)
	uniqueOffsets := make([]uint16, 0, int(t.NumVDMXGroups))
	for i := 0; i < ratioCount; i++ {
		groupOffset, err := readUint16(s, groupOffsetsOffset+int64(i*2))
		if err != nil {
			return t, err
		}
		t.GroupOffsets[i] = groupOffset
		if seenGroupOffsets[groupOffset] {
			continue
		}
		seenGroupOffsets[groupOffset] = true
		if int64(groupOffset) < groupDataMinOffset {
			return t, errors.New("VDMX group offset points into header")
		}
		if len(uniqueOffsets) >= int(t.NumVDMXGroups) {
			return t, errors.New("VDMX table has more group offsets than declared groups")
		}
		uniqueOffsets = append(uniqueOffsets, groupOffset)
	}

	// Verify unique VDMX group byte ranges do not overlap and stay within a
	// cumulative record budget before allocating records.
	sortedOffsets := make([]uint16, len(uniqueOffsets))
	copy(sortedOffsets, uniqueOffsets)
	sort.Slice(sortedOffsets, func(i, j int) bool {
		return sortedOffsets[i] < sortedOffsets[j]
	})
	var totalRecords int64
	for idx, off16 := range sortedOffsets {
		off := int64(off16)
		if s.Size() < off+4 {
			return t, errors.New("VDMX group too short")
		}
		numRecords, err := readUint16(s, off)
		if err != nil {
			return t, err
		}
		groupEnd := off + 4 + int64(numRecords)*6
		if groupEnd > s.Size() {
			return t, errors.New("VDMX group too short for records")
		}
		if idx+1 < len(sortedOffsets) && groupEnd > int64(sortedOffsets[idx+1]) {
			return t, errors.New("VDMX groups overlap")
		}
		totalRecords += int64(numRecords)
		if totalRecords > maxVDMXTotalRecords {
			return t, errors.New("VDMX total records exceed limit")
		}
	}

	t.Groups = make([]VDMXGroup, 0, len(uniqueOffsets))
	for _, groupOffset := range uniqueOffsets {
		group, err := parseVDMXGroup(s, int64(groupOffset))
		if err != nil {
			return t, err
		}
		t.Groups = append(t.Groups, group)
	}

	return t, nil
}

func parseVDMXGroup(s api.Stream, offset int64) (VDMXGroup, error) {
	var g VDMXGroup
	if offset < 0 || s.Size() < offset+4 {
		return g, errors.New("VDMX group too short")
	}
	numRecords, err := readUint16(s, offset)
	if err != nil {
		return g, err
	}
	g.StartSize, err = readByte(s, offset+2)
	if err != nil {
		return g, err
	}
	g.EndSize, err = readByte(s, offset+3)
	if err != nil {
		return g, err
	}
	if s.Size() < offset+4+int64(numRecords)*6 {
		return g, errors.New("VDMX group too short for records")
	}

	g.Records = make([]VDMXRecord, int(numRecords))
	for i := 0; i < int(numRecords); i++ {
		recordOffset := offset + 4 + int64(i*6)
		g.Records[i].YPelHeight, err = readUint16(s, recordOffset)
		if err != nil {
			return g, err
		}
		g.Records[i].YMax, err = readInt16(s, recordOffset+2)
		if err != nil {
			return g, err
		}
		g.Records[i].YMin, err = readInt16(s, recordOffset+4)
		if err != nil {
			return g, err
		}
	}
	return g, nil
}

type HdmxDeviceRecord struct {
	PixelSize byte
	MaxWidth  byte
	Widths    []byte
}

type HdmxTable struct {
	Version          uint16
	NumRecords       int16
	SizeDeviceRecord int32
	Records          []HdmxDeviceRecord
}

func parseHdmx(s api.Stream, numGlyphs int) (HdmxTable, error) {
	var t HdmxTable
	var err error
	if s == nil {
		return t, errors.New("nil hdmx stream")
	}
	size := s.Size()
	if size < 8 {
		return t, errors.New("hdmx table too short")
	}
	if size > maxSFNTTableStreamBytes {
		return t, fmt.Errorf("hdmx table size %d exceeds maximum allowed table size", size)
	}
	t.Version, err = readUint16(s, 0)
	if err != nil {
		return t, err
	}

	numRecs, err := readInt16(s, 2)
	if err != nil {
		return t, err
	}
	t.NumRecords = numRecs

	t.SizeDeviceRecord, err = readInt32(s, 4)
	if err != nil {
		return t, err
	}

	if numGlyphs < 0 {
		return t, errors.New("negative glyph count")
	}
	if t.NumRecords < 0 {
		return t, fmt.Errorf("invalid hdmx record count: %d", t.NumRecords)
	}
	if int64(t.SizeDeviceRecord) < 2+int64(numGlyphs) {
		return t, fmt.Errorf("invalid hdmx device record size: %d", t.SizeDeviceRecord)
	}
	recordSize := int64(t.SizeDeviceRecord)
	totalRecordBytes := int64(t.NumRecords) * recordSize
	if totalRecordBytes < 0 || size < 8+totalRecordBytes {
		return t, errors.New("hdmx table too short for declared records")
	}
	totalWidthBytes := int64(t.NumRecords) * int64(numGlyphs)
	if totalRecordBytes > maxHdmxTotalBytes || totalWidthBytes > maxHdmxTotalBytes {
		return t, fmt.Errorf("hdmx table size %d exceeds maximum allowed %d", totalRecordBytes, maxHdmxTotalBytes)
	}

	t.Records = make([]HdmxDeviceRecord, int(t.NumRecords))
	offset := int64(8)
	for i := 0; i < int(t.NumRecords); i++ {
		t.Records[i].PixelSize, err = readByte(s, offset)
		if err != nil {
			return t, err
		}
		t.Records[i].MaxWidth, err = readByte(s, offset+1)
		if err != nil {
			return t, err
		}

		t.Records[i].Widths = make([]byte, numGlyphs)
		if err := readExactAt(s, t.Records[i].Widths, offset+2); err != nil {
			return t, err
		}
		offset += recordSize
	}

	return t, nil
}

func (t HdmxTable) RecordForPixelSize(ppem uint8) (HdmxDeviceRecord, bool) {
	for _, record := range t.Records {
		if record.PixelSize == ppem {
			return record, true
		}
	}
	return HdmxDeviceRecord{}, false
}

func (t HdmxTable) Width(glyphIndex int, ppem uint8) (uint8, bool) {
	if glyphIndex < 0 {
		return 0, false
	}
	record, ok := t.RecordForPixelSize(ppem)
	if !ok || glyphIndex >= len(record.Widths) {
		return 0, false
	}
	return record.Widths[glyphIndex], true
}

type LTSHTable struct {
	Version   uint16
	NumGlyphs uint16
	Ypels     []byte
}

func parseLTSH(s api.Stream) (LTSHTable, error) {
	var t LTSHTable
	var err error
	if s.Size() < 4 {
		return t, errors.New("LTSH table too short")
	}
	t.Version, err = readUint16(s, 0)
	if err != nil {
		return t, err
	}
	t.NumGlyphs, err = readUint16(s, 2)
	if err != nil {
		return t, err
	}

	if s.Size() < 4+int64(t.NumGlyphs) {
		return t, errors.New("LTSH table too short for declared glyph count")
	}

	t.Ypels = make([]byte, t.NumGlyphs)
	if err := readExactAt(s, t.Ypels, 4); err != nil {
		return t, err
	}
	return t, nil
}

type STATTable struct {
	MajorVersion         uint16
	MinorVersion         uint16
	DesignAxisSize       uint16
	DesignAxisCount      uint16
	DesignAxesOffset     uint32
	AxisValueCount       uint16
	AxisValueOffset      uint32
	ElidedFallbackNameID uint16
}

func parseSTAT(s api.Stream) (STATTable, error) {
	var t STATTable
	var err error
	if s.Size() < 12 {
		return t, errors.New("STAT table too short")
	}
	t.MajorVersion, err = readUint16(s, 0)
	if err != nil {
		return t, err
	}
	t.MinorVersion, err = readUint16(s, 2)
	if err != nil {
		return t, err
	}
	t.DesignAxisSize, err = readUint16(s, 4)
	if err != nil {
		return t, err
	}
	t.DesignAxisCount, err = readUint16(s, 6)
	if err != nil {
		return t, err
	}
	t.DesignAxesOffset, err = readUint32(s, 8)
	if err != nil {
		return t, err
	}

	if s.Size() >= 18 {
		t.AxisValueCount, err = readUint16(s, 12)
		if err != nil {
			return t, err
		}
		t.AxisValueOffset, err = readUint32(s, 14)
		if err != nil {
			return t, err
		}
		if t.MajorVersion > 1 || (t.MajorVersion == 1 && t.MinorVersion > 1) {
			if s.Size() >= 20 {
				t.ElidedFallbackNameID, err = readUint16(s, 18)
				if err != nil {
					return t, err
				}
			}
		}
	}
	return t, nil
}
