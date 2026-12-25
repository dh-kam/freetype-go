package bitmap

import (
	"encoding/binary"
	"fmt"
	"io"
	"sync"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

const (
	maxBitmapFontGlyphDim   = 4096
	maxBitmapFontGlyphBytes = 4 << 20
	maxBitmapFontTotalBytes = 32 << 20

	fntV2HeaderBytes = 118
	fntV3ExtBytes    = 30
	fntV3HeaderBytes = fntV2HeaderBytes + fntV3ExtBytes
)

type FNTHeader struct {
	Version         uint16
	Size            uint32
	Copyright       [60]byte
	Type            uint16
	Points          uint16
	VertRes         uint16
	HorizRes        uint16
	Ascent          uint16
	InternalLeading uint16
	ExternalLeading uint16
	Italic          byte
	Underline       byte
	StrikeOut       byte
	Weight          uint16
	CharSet         byte
	PixWidth        uint16
	PixHeight       uint16
	PitchAndFamily  byte
	AvgWidth        uint16
	MaxWidth        uint16
	FirstChar       byte
	LastChar        byte
	DefaultChar     byte
	BreakChar       byte
	WidthBytes      uint16
	Device          uint32
	Face            uint32
	BitsPointer     uint32
	BitsOffset      uint32
	Reserved        byte
}

// FNTHeaderV3Ext holds the 30-byte Windows FNT 3.0 header extension following
// the 118-byte common FNTHeader (offsets 118..147).
type FNTHeaderV3Ext struct {
	Flags        uint32
	ASpace       uint16
	BSpace       uint16
	CSpace       uint16
	ColorPointer uint32
	Reserved1    [16]byte
}

type FNTCharEntry struct {
	Width  uint16
	Offset uint32
}

type FNT struct {
	Header   FNTHeader
	V3Ext    FNTHeaderV3Ext
	HasV3Ext bool
	Chars    []FNTCharEntry
	mu       sync.Mutex
	reader   io.ReadSeeker
	fileSize int64
}

func (f *FNT) streamSizeLocked() (int64, error) {
	if f.fileSize > 0 {
		return f.fileSize, nil
	}
	if f.reader == nil {
		return 0, fmt.Errorf("nil FNT reader")
	}
	cur, err := f.reader.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, err
	}
	end, err := f.reader.Seek(0, io.SeekEnd)
	if err != nil {
		return 0, err
	}
	if _, err := f.reader.Seek(cur, io.SeekStart); err != nil {
		return 0, err
	}
	f.fileSize = end
	return end, nil
}

// ParseFNT parses a Windows FNT 2.0 or 3.0 raster bitmap font from r.
// Both standard 148-byte Windows 3.0 headers (with FNTHeaderV3Ext) and compact
// 118-byte FNTHeader-only v3.0 streams are accepted.
func ParseFNT(r io.ReadSeeker) (*FNT, error) {
	if r == nil {
		return nil, fmt.Errorf("nil FNT reader")
	}
	fileSize, err := r.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, err
	}
	if fileSize < fntV2HeaderBytes {
		return nil, fmt.Errorf("FNT file too short: %d bytes", fileSize)
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	var header FNTHeader
	if err := binary.Read(r, binary.LittleEndian, &header); err != nil {
		return nil, err
	}

	if header.Version != 0x0200 && header.Version != 0x0300 {
		return nil, fmt.Errorf("unsupported FNT version: 0x%04x", header.Version)
	}
	if header.Type&1 != 0 {
		return nil, fmt.Errorf("vector FNT fonts are not supported")
	}

	numChars := int(header.LastChar) - int(header.FirstChar) + 1
	if numChars <= 0 || numChars > 256 {
		return nil, fmt.Errorf("invalid character range")
	}

	fnt := &FNT{
		Header:   header,
		reader:   r,
		fileSize: fileSize,
	}

	if header.Version == 0x0300 {
		minV3 := int64(fntV3HeaderBytes) + int64(numChars*6)
		// Standard Windows 3.0 FNT files contain a 30-byte extension between
		// offset 118 and the character table at offset 148. Fall back to offset
		// 118 for compact 118-byte FNTHeader-only fixtures.
		if fileSize >= minV3 && (header.BitsOffset == 0 || uint64(header.BitsOffset) >= uint64(minV3)) {
			if err := binary.Read(r, binary.LittleEndian, &fnt.V3Ext); err != nil {
				return nil, err
			}
			fnt.HasV3Ext = true
		}
	}

	fnt.Chars = make([]FNTCharEntry, numChars)
	for i := 0; i < numChars; i++ {
		if header.Version == 0x0200 {
			var w uint16
			var off uint16
			if err := binary.Read(r, binary.LittleEndian, &w); err != nil {
				return nil, err
			}
			if err := binary.Read(r, binary.LittleEndian, &off); err != nil {
				return nil, err
			}
			fnt.Chars[i] = FNTCharEntry{Width: w, Offset: uint32(off)}
		} else {
			if err := binary.Read(r, binary.LittleEndian, &fnt.Chars[i]); err != nil {
				return nil, err
			}
		}
	}

	return fnt, nil
}

// GetBitmap unpacks the monochrome bitmap for charIndex from the Windows FNT
// column-major 8-pixel-strip glyph data into an api.Bitmap (MODE_MONO, 1 byte
// per pixel: 255 = foreground, 0 = background).
func (f *FNT) GetBitmap(charIndex int) (api.Bitmap, error) {
	if f == nil {
		return nil, fmt.Errorf("nil FNT")
	}
	if charIndex < int(f.Header.FirstChar) || charIndex > int(f.Header.LastChar) {
		return nil, fmt.Errorf("char index out of range")
	}
	idx := charIndex - int(f.Header.FirstChar)
	if idx < 0 || idx >= len(f.Chars) {
		return nil, fmt.Errorf("char index out of range")
	}

	entry := f.Chars[idx]
	width := int(entry.Width)
	height := int(f.Header.PixHeight)

	if width <= 0 || height <= 0 {
		return nil, fmt.Errorf("empty glyph")
	}
	if width > maxBitmapFontGlyphDim || height > maxBitmapFontGlyphDim || uint64(width)*uint64(height) > maxBitmapFontGlyphBytes {
		return nil, fmt.Errorf("FNT glyph bitmap dimensions %dx%d exceed limits", width, height)
	}

	numCols := (width + 7) >> 3
	bytesNeeded := uint64(numCols) * uint64(height)
	if bytesNeeded > maxBitmapFontGlyphBytes {
		return nil, fmt.Errorf("FNT glyph %d packed bitmap size %d exceeds limit %d", charIndex, bytesNeeded, maxBitmapFontGlyphBytes)
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	fileSize, err := f.streamSizeLocked()
	if err != nil {
		return nil, err
	}
	if uint64(entry.Offset) > uint64(fileSize) || bytesNeeded > uint64(fileSize)-uint64(entry.Offset) {
		return nil, fmt.Errorf("FNT glyph %d bitmap offset %d needs %d bytes, file size %d", charIndex, entry.Offset, bytesNeeded, fileSize)
	}

	if _, err := f.reader.Seek(int64(entry.Offset), io.SeekStart); err != nil {
		return nil, err
	}
	raw := make([]byte, int(bytesNeeded))
	if _, err := io.ReadFull(f.reader, raw); err != nil {
		return nil, err
	}

	bm := core.NewBitmap(width, height)
	bm.SetPixelMode(api.MODE_MONO)
	if err := unpackFNTBitmap(bm.GetBuffer(), bm.GetPitch(), width, height, raw); err != nil {
		return nil, err
	}
	return bm, nil
}

// unpackFNTBitmap decodes Windows FNT v2.0/v3.0 column-major 8-pixel vertical
// strips (MSB-first within each byte) into a row-major 1-byte-per-pixel buffer.
func unpackFNTBitmap(dst []byte, dstPitch, width, height int, src []byte) error {
	if width <= 0 || height <= 0 {
		return nil
	}
	numCols := (width + 7) >> 3
	bytesNeeded := uint64(numCols) * uint64(height)
	if uint64(len(src)) < bytesNeeded {
		return fmt.Errorf("FNT source bitmap truncated: have %d bytes, need %d", len(src), bytesNeeded)
	}
	if dstPitch < width || uint64(dstPitch)*uint64(height) > uint64(len(dst)) {
		return fmt.Errorf("FNT destination buffer too small for %dx%d (pitch %d)", width, height, dstPitch)
	}

	for col := 0; col < numCols; col++ {
		colBaseX := col << 3
		colWidth := width - colBaseX
		if colWidth > 8 {
			colWidth = 8
		}
		colSrcOff := col * height
		for y := 0; y < height; y++ {
			b := src[colSrcOff+y]
			if b == 0 {
				continue
			}
			rowOff := y*dstPitch + colBaseX
			for bit := 0; bit < colWidth; bit++ {
				if b&(0x80>>uint(bit)) != 0 {
					dst[rowOff+bit] = 255
				}
			}
		}
	}
	return nil
}
