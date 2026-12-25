package bitmap

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

func fuzzMinimalBDF() []byte {
	return []byte("STARTFONT 2.1\n" +
		"FONT -Test-Regular-R-Normal--12-120-75-75-C-60-ISO8859-1\n" +
		"SIZE 12 75 75\n" +
		"FONTBOUNDINGBOX 8 8 0 0\n" +
		"CHARS 1\n" +
		"STARTCHAR A\n" +
		"ENCODING 65\n" +
		"SWIDTH 500 0\n" +
		"DWIDTH 8 0\n" +
		"BBX 8 8 0 0\n" +
		"BITMAP\n" +
		"18\n24\n42\n7E\n42\n42\n42\n00\n" +
		"ENDCHAR\n" +
		"ENDFONT\n")
}

func fuzzMinimalPCFHeader() []byte {
	buf := make([]byte, 24)
	binary.LittleEndian.PutUint32(buf[0:4], PCF_FILE_VERSION)
	binary.LittleEndian.PutUint32(buf[4:8], 1) // 1 table
	binary.LittleEndian.PutUint32(buf[8:12], PCF_BITMAPS)
	binary.LittleEndian.PutUint32(buf[12:16], PCF_DEFAULT_FORMAT)
	binary.LittleEndian.PutUint32(buf[16:20], 0)
	binary.LittleEndian.PutUint32(buf[20:24], 24)
	return buf
}

func fuzzMinimalFNT() []byte {
	buf := make([]byte, 160)
	binary.LittleEndian.PutUint16(buf[0:2], 0x0200) // version 2.0
	binary.LittleEndian.PutUint32(buf[2:6], uint32(len(buf)))
	binary.LittleEndian.PutUint16(buf[88:90], 8)     // pixHeight
	buf[95] = 65                                     // firstChar
	buf[96] = 65                                     // lastChar
	binary.LittleEndian.PutUint32(buf[113:117], 130) // bitsOffset
	// Char table entry at 118 (v2: 4 bytes -> width:2, offset:2)
	binary.LittleEndian.PutUint16(buf[118:120], 8)
	binary.LittleEndian.PutUint16(buf[120:122], 130)
	// Actual 8x8 bitmap strip at offset 130
	copy(buf[130:138], []byte{0x18, 0x24, 0x42, 0x7E, 0x42, 0x42, 0x42, 0x00})
	return buf
}

func FuzzParseBitmapFonts(f *testing.F) {
	f.Add([]byte{})
	f.Add(fuzzMinimalBDF())
	f.Add(fuzzMinimalPCFHeader())
	f.Add(fuzzMinimalFNT())
	f.Add(buildTestFNTBytes())

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 256<<10 {
			t.Skip("keeping bitmap font fuzz input bounded")
		}

		_, _ = ParseBDF(bytes.NewReader(data))

		if pcf, err := ParsePCF(bytes.NewReader(data)); err == nil && pcf != nil {
			_, _ = pcf.GetBitmaps()
		}

		if fnt, err := ParseFNT(bytes.NewReader(data)); err == nil && fnt != nil {
			_, _ = fnt.GetBitmap(0)
			if len(fnt.Chars) > 1 {
				_, _ = fnt.GetBitmap(len(fnt.Chars) - 1)
			}
		}

		drv := NewLoader(nil)
		stream := core.NewMemoryStream(data)
		if drv.Handles(stream) {
			if face, err := drv.LoadFace(stream); err == nil && face != nil {
				if face.GetNumGlyphs() > 0 {
					_, _ = face.LoadGlyph(0, api.LoadDefault)
				}
			}
		}
	})
}
