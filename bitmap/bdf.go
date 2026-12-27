package bitmap

import (
	"bufio"
	"encoding/hex"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

// BDFGlyph represents a single glyph in a BDF font.
type BDFGlyph struct {
	Name      string
	Encoding  int
	DWidth    [2]int // device width (dx, dy) in pixels
	HasDWidth bool
	BBX       [4]int // width, height, xoff, yoff
	Bitmap    api.Bitmap
}

// BDF represents a parsed BDF font.
type BDF struct {
	Name       string
	PixelSize  int
	FontBBX    [4]int // width, height, xoff, yoff
	Properties map[string]string
	Glyphs     map[int]*BDFGlyph
}

const (
	maxBDFScannerLineBytes = 1024 * 1024
	maxBDFBitmapDimension  = maxBitmapFontGlyphDim
	maxBDFBitmapPixels     = maxBitmapFontGlyphBytes
	maxBDFGlyphs           = 1 << 20
	maxBDFProperties       = 4096
	maxBDFNameBytes        = 4096
	maxBDFStringBytes      = 4 << 20
	minBDFMetricValue      = -32768
	maxBDFMetricValue      = 32767
)

// ParseBDF parses a BDF font from the provided reader.
func ParseBDF(r io.Reader) (*BDF, error) {
	if r == nil {
		return nil, fmt.Errorf("nil BDF reader")
	}
	limited := &io.LimitedReader{R: r, N: maxBitmapStreamBytes + 1}
	scanner := bufio.NewScanner(limited)
	scanner.Buffer(make([]byte, 4096), maxBDFScannerLineBytes)
	bdf := &BDF{
		Properties: make(map[string]string),
		Glyphs:     make(map[int]*BDFGlyph),
	}

	var currentGlyph *BDFGlyph
	var hasBBX bool
	var glyphBlocksParsed int
	var totalBitmapBytes uint64
	var totalStringBytes uint64
	inBitmap := false
	y := 0

	addStringBytes := func(n int) error {
		if n < 0 || uint64(n) > maxBDFStringBytes || totalStringBytes > maxBDFStringBytes-uint64(n) {
			return fmt.Errorf("BDF cumulative string size exceeds limit %d", maxBDFStringBytes)
		}
		totalStringBytes += uint64(n)
		return nil
	}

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
				hasBBX = false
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
				if pitch > 0 && y >= 0 && y < currentGlyph.Bitmap.GetRows() {
					width := currentGlyph.BBX[0]
					if bmWidth := currentGlyph.Bitmap.GetWidth(); width > bmWidth {
						width = bmWidth
					}
					for i := 0; i < width; i++ {
						idx := y*pitch + i
						if idx < 0 || idx >= len(buffer) {
							break
						}
						byteIdx := i / 8
						bitIdx := 7 - (i % 8)
						if byteIdx < len(data) {
							if (data[byteIdx] & (1 << bitIdx)) != 0 {
								buffer[idx] = 255
							} else {
								buffer[idx] = 0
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
		case "SIZE":
			if len(fields) >= 2 && bdf.PixelSize == 0 {
				if sz, err := strconv.Atoi(fields[1]); err == nil && sz > 0 && sz <= maxBDFBitmapDimension {
					bdf.PixelSize = sz
				}
			}
		case "FONTBOUNDINGBOX":
			if len(fields) >= 5 {
				var fbbx [4]int
				ok := true
				for i := 0; i < 4; i++ {
					val, err := strconv.Atoi(fields[i+1])
					if err != nil {
						ok = false
						break
					}
					fbbx[i] = val
				}
				if ok && fbbx[0] >= 0 && fbbx[0] <= maxBDFBitmapDimension &&
					fbbx[1] >= 0 && fbbx[1] <= maxBDFBitmapDimension &&
					fbbx[2] >= minBDFMetricValue && fbbx[2] <= maxBDFMetricValue &&
					fbbx[3] >= minBDFMetricValue && fbbx[3] <= maxBDFMetricValue {
					bdf.FontBBX = fbbx
				}
			}
		case "FONT":
			if len(fields) > 1 {
				name := strings.Join(fields[1:], " ")
				if len(name) > maxBDFNameBytes {
					return nil, fmt.Errorf("BDF FONT name length %d exceeds limit %d", len(name), maxBDFNameBytes)
				}
				if err := addStringBytes(len(name)); err != nil {
					return nil, err
				}
				bdf.Name = name
			}
		case "STARTPROPERTIES":
			// Properties parsing could be more robust
		case "ENDPROPERTIES":
			// skip
		case "CHARS":
			// skip
		case "STARTCHAR":
			if glyphBlocksParsed >= maxBDFGlyphs || len(bdf.Glyphs) >= maxBDFGlyphs {
				return nil, fmt.Errorf("BDF glyph count exceeds limit %d", maxBDFGlyphs)
			}
			name := strings.Join(fields[1:], " ")
			if len(name) > maxBDFNameBytes {
				return nil, fmt.Errorf("BDF glyph name length %d exceeds limit %d", len(name), maxBDFNameBytes)
			}
			if err := addStringBytes(len(name)); err != nil {
				return nil, err
			}
			glyphBlocksParsed++
			hasBBX = false
			currentGlyph = &BDFGlyph{
				Name: name,
			}
		case "ENCODING":
			if currentGlyph == nil {
				return nil, fmt.Errorf("BDF ENCODING outside STARTCHAR")
			}
			if len(fields) < 2 {
				return nil, fmt.Errorf("invalid BDF ENCODING entry")
			}
			enc, err := strconv.Atoi(fields[1])
			if err != nil {
				return nil, fmt.Errorf("invalid BDF ENCODING %q: %w", fields[1], err)
			}
			if enc < -1 || enc > int(unicode.MaxRune) {
				return nil, fmt.Errorf("BDF ENCODING %d out of bounds", enc)
			}
			currentGlyph.Encoding = enc
		case "DWIDTH":
			if currentGlyph != nil {
				if len(fields) < 3 {
					return nil, fmt.Errorf("invalid BDF DWIDTH entry")
				}
				dx, errX := strconv.Atoi(fields[1])
				dy, errY := strconv.Atoi(fields[2])
				if errX != nil || errY != nil {
					return nil, fmt.Errorf("invalid BDF DWIDTH values %q %q", fields[1], fields[2])
				}
				if dx < minBDFMetricValue || dx > maxBDFMetricValue || dy < minBDFMetricValue || dy > maxBDFMetricValue {
					return nil, fmt.Errorf("BDF DWIDTH (%d, %d) out of bounds", dx, dy)
				}
				currentGlyph.DWidth = [2]int{dx, dy}
				currentGlyph.HasDWidth = true
			}
		case "BBX":
			if currentGlyph == nil {
				return nil, fmt.Errorf("BDF BBX outside STARTCHAR")
			}
			if hasBBX {
				return nil, fmt.Errorf("duplicate BDF BBX in glyph %q", currentGlyph.Name)
			}
			if len(fields) < 5 {
				return nil, fmt.Errorf("invalid BDF BBX entry")
			}
			for i := 0; i < 4; i++ {
				val, err := strconv.Atoi(fields[i+1])
				if err != nil {
					return nil, fmt.Errorf("invalid BDF BBX value %q: %w", fields[i+1], err)
				}
				currentGlyph.BBX[i] = val
			}
			w, h := currentGlyph.BBX[0], currentGlyph.BBX[1]
			xOff, yOff := currentGlyph.BBX[2], currentGlyph.BBX[3]
			if w < 0 || h < 0 || w > maxBDFBitmapDimension || h > maxBDFBitmapDimension {
				return nil, fmt.Errorf("BDF BBX dimensions %dx%d out of bounds", w, h)
			}
			if xOff < minBDFMetricValue || xOff > maxBDFMetricValue || yOff < minBDFMetricValue || yOff > maxBDFMetricValue {
				return nil, fmt.Errorf("BDF BBX offsets (%d, %d) out of bounds", xOff, yOff)
			}
			glyphBytes := uint64(w) * uint64(h)
			if glyphBytes > maxBDFBitmapPixels {
				return nil, fmt.Errorf("BDF BBX bitmap size %d exceeds per-glyph limit %d", glyphBytes, maxBDFBitmapPixels)
			}
			if glyphBytes > maxBitmapFontTotalBytes || totalBitmapBytes > maxBitmapFontTotalBytes-glyphBytes {
				return nil, fmt.Errorf("BDF cumulative bitmap allocation exceeds limit %d", maxBitmapFontTotalBytes)
			}
			hasBBX = true
			currentGlyph.Bitmap = nil
			if w > 0 && h > 0 {
				totalBitmapBytes += glyphBytes
				bm := core.NewBitmap(w, h)
				bm.SetPixelMode(api.MODE_MONO)
				currentGlyph.Bitmap = bm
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
			hasBBX = false
		case "ENDFONT":
			if limited.N == 0 {
				return nil, fmt.Errorf("BDF stream exceeds maximum size %d", maxBitmapStreamBytes)
			}
			return bdf, nil
		default:
			if len(fields) >= 2 {
				key := fields[0]
				val := strings.Join(fields[1:], " ")
				if _, exists := bdf.Properties[key]; !exists && len(bdf.Properties) >= maxBDFProperties {
					return nil, fmt.Errorf("BDF property count exceeds limit %d", maxBDFProperties)
				}
				if err := addStringBytes(len(key) + len(val)); err != nil {
					return nil, err
				}
				bdf.Properties[key] = val
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if limited.N == 0 {
		return nil, fmt.Errorf("BDF stream exceeds maximum size %d", maxBitmapStreamBytes)
	}

	return bdf, nil
}
