package bitmap

import (
	"bufio"
	"encoding/hex"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

// BDFGlyph represents a single glyph in a BDF font.
type BDFGlyph struct {
	Name     string
	Encoding int
	BBX      [4]int // width, height, xoff, yoff
	Bitmap   api.Bitmap
}

// BDF represents a parsed BDF font.
type BDF struct {
	Name       string
	Properties map[string]string
	Glyphs     map[int]*BDFGlyph
}

const (
	maxBDFScannerLineBytes = 1024 * 1024
	maxBDFBitmapDimension  = maxBitmapFontGlyphDim
	maxBDFBitmapPixels     = maxBitmapFontGlyphBytes
	maxBDFGlyphs           = 1 << 20
)

// ParseBDF parses a BDF font from the provided reader.
func ParseBDF(r io.Reader) (*BDF, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 4096), maxBDFScannerLineBytes)
	bdf := &BDF{
		Properties: make(map[string]string),
		Glyphs:     make(map[int]*BDFGlyph),
	}

	var currentGlyph *BDFGlyph
	var totalBitmapBytes uint64
	inBitmap := false
	y := 0

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}

		if inBitmap {
			if fields[0] == "ENDCHAR" {
				inBitmap = false
				if currentGlyph != nil {
					bdf.Glyphs[currentGlyph.Encoding] = currentGlyph
					currentGlyph = nil
				}
				continue
			}
			// Hex data for bitmap
			data, err := hex.DecodeString(line)
			if err != nil {
				return nil, fmt.Errorf("invalid bitmap data: %v", err)
			}

			if currentGlyph != nil && currentGlyph.Bitmap != nil {
				buffer := currentGlyph.Bitmap.GetBuffer()
				pitch := currentGlyph.Bitmap.GetPitch()
				if y < currentGlyph.Bitmap.GetRows() {
					width := currentGlyph.BBX[0]
					for i := 0; i < width; i++ {
						byteIdx := i / 8
						bitIdx := 7 - (i % 8)
						if byteIdx < len(data) {
							if (data[byteIdx] & (1 << bitIdx)) != 0 {
								buffer[y*pitch+i] = 255
							} else {
								buffer[y*pitch+i] = 0
							}
						}
					}
					y++
				}
			}
			continue
		}

		switch fields[0] {
		case "STARTFONT":
			// skip
		case "FONT":
			if len(fields) > 1 {
				bdf.Name = strings.Join(fields[1:], " ")
			}
		case "STARTPROPERTIES":
			// Properties parsing could be more robust
		case "ENDPROPERTIES":
			// skip
		case "CHARS":
			// skip
		case "STARTCHAR":
			if len(bdf.Glyphs) >= maxBDFGlyphs {
				return nil, fmt.Errorf("BDF glyph count exceeds limit %d", maxBDFGlyphs)
			}
			currentGlyph = &BDFGlyph{
				Name: strings.Join(fields[1:], " "),
			}
		case "ENCODING":
			if currentGlyph == nil {
				return nil, fmt.Errorf("BDF ENCODING outside STARTCHAR")
			}
			if len(fields) > 1 {
				enc, err := strconv.Atoi(fields[1])
				if err != nil {
					return nil, fmt.Errorf("invalid BDF ENCODING %q: %w", fields[1], err)
				}
				currentGlyph.Encoding = enc
			}
		case "BBX":
			if currentGlyph == nil {
				return nil, fmt.Errorf("BDF BBX outside STARTCHAR")
			}
			if len(fields) >= 5 {
				for i := 0; i < 4; i++ {
					val, err := strconv.Atoi(fields[i+1])
					if err != nil {
						return nil, fmt.Errorf("invalid BDF BBX value %q: %w", fields[i+1], err)
					}
					currentGlyph.BBX[i] = val
				}
				w, h := currentGlyph.BBX[0], currentGlyph.BBX[1]
				if w < 0 || h < 0 || w > maxBDFBitmapDimension || h > maxBDFBitmapDimension {
					return nil, fmt.Errorf("BDF BBX dimensions %dx%d out of bounds", w, h)
				}
				glyphBytes := uint64(w) * uint64(h)
				if glyphBytes > maxBDFBitmapPixels {
					return nil, fmt.Errorf("BDF BBX bitmap size %d exceeds per-glyph limit %d", glyphBytes, maxBDFBitmapPixels)
				}
				if glyphBytes > maxBitmapFontTotalBytes || totalBitmapBytes > maxBitmapFontTotalBytes-glyphBytes {
					return nil, fmt.Errorf("BDF cumulative bitmap allocation exceeds limit %d", maxBitmapFontTotalBytes)
				}
				if w > 0 && h > 0 {
					totalBitmapBytes += glyphBytes
					bm := core.NewBitmap(w, h)
					bm.SetPixelMode(api.MODE_MONO)
					currentGlyph.Bitmap = bm
				}
			}
		case "BITMAP":
			if currentGlyph == nil {
				return nil, fmt.Errorf("BDF BITMAP outside STARTCHAR")
			}
			inBitmap = true
			y = 0
		case "ENDCHAR":
			if currentGlyph != nil {
				bdf.Glyphs[currentGlyph.Encoding] = currentGlyph
			}
			currentGlyph = nil
		case "ENDFONT":
			return bdf, nil
		default:
			if len(fields) >= 2 {
				bdf.Properties[fields[0]] = strings.Join(fields[1:], " ")
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	return bdf, nil
}
