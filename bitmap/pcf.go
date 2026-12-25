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
	PCF_FILE_VERSION = 0x66637001 // "\x01fcp" in little-endian? No, wait.
	// PCF header is 1, 'p', 'c', 'f'
)

const (
	PCF_PROPERTIES       = 1 << 0
	PCF_ACCELERATORS     = 1 << 1
	PCF_METRICS          = 1 << 2
	PCF_BITMAPS          = 1 << 3
	PCF_INK_METRICS      = 1 << 4
	PCF_BDF_ENCODINGS    = 1 << 5
	PCF_SWIDTHS          = 1 << 6
	PCF_GLYPH_NAMES      = 1 << 7
	PCF_BDF_ACCELERATORS = 1 << 8
)

const (
	PCF_DEFAULT_FORMAT     = 0x00000000
	PCF_INKBOUNDS          = 0x00000200
	PCF_ACCEL_W_INKBOUNDS  = 0x00000100
	PCF_COMPRESSED_METRICS = 0x00000100
	PCF_GLYPH_PAD_MASK     = 3 << 0
	PCF_BYTE_MASK          = 1 << 2
	PCF_BIT_MASK           = 1 << 3
	PCF_SCAN_UNIT_MASK     = 3 << 4
)

type PCFTable struct {
	Type   uint32
	Format uint32
	Size   uint32
	Offset uint32
}

type PCFMetrics struct {
	Left   int16
	Right  int16
	Width  int16
	Ascent int16
	Desent int16
}

const (
	maxPCFTableCount      = 4096
	maxPCFGlyphs          = 1 << 20
	maxPCFBitmapDimension = maxBitmapFontGlyphDim
	maxPCFBitmapPixels    = maxBitmapFontGlyphBytes
)

// PCFEncoding maps character codes to glyph indices from PCF_BDF_ENCODINGS.
type PCFEncoding struct {
	MinCharOrByte2 uint16
	MaxCharOrByte2 uint16
	MinByte1       uint16
	MaxByte1       uint16
	DefaultChar    uint16
	GlyphIndices   []uint16
}

// Lookup returns the glyph index for character code r, or (-1, false) if unmapped.
func (e *PCFEncoding) Lookup(r rune) (int, bool) {
	if e == nil || r < 0 || r > 0xFFFF {
		return -1, false
	}
	b1 := uint16(r >> 8)
	b2 := uint16(r & 0xFF)
	if b1 < e.MinByte1 || b1 > e.MaxByte1 || b2 < e.MinCharOrByte2 || b2 > e.MaxCharOrByte2 {
		return -1, false
	}
	cols := int(e.MaxCharOrByte2) - int(e.MinCharOrByte2) + 1
	idx := int(b1-e.MinByte1)*cols + int(b2-e.MinCharOrByte2)
	if idx < 0 || idx >= len(e.GlyphIndices) {
		return -1, false
	}
	gid := e.GlyphIndices[idx]
	if gid == 0xFFFF {
		return -1, false
	}
	return int(gid), true
}

type PCF struct {
	Tables    map[uint32]PCFTable
	Metrics   []PCFMetrics
	Encodings *PCFEncoding
	mu        sync.Mutex
	reader    io.ReadSeeker
	fileSize  int64
}

func (p *PCF) streamSizeLocked() (int64, error) {
	if p.fileSize > 0 {
		return p.fileSize, nil
	}
	if p.reader == nil {
		return 0, fmt.Errorf("nil PCF reader")
	}
	cur, err := p.reader.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, err
	}
	end, err := p.reader.Seek(0, io.SeekEnd)
	if err != nil {
		return 0, err
	}
	if _, err := p.reader.Seek(cur, io.SeekStart); err != nil {
		return 0, err
	}
	p.fileSize = end
	return end, nil
}

func ParsePCF(r io.ReadSeeker) (*PCF, error) {
	if r == nil {
		return nil, fmt.Errorf("nil PCF reader")
	}
	fileSize, err := r.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, err
	}
	if fileSize < 8 {
		return nil, fmt.Errorf("PCF file too short")
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	var magic [4]byte
	if _, err := io.ReadFull(r, magic[:]); err != nil {
		return nil, err
	}
	if magic[0] != 0x01 || magic[1] != 'p' || magic[2] != 'c' || magic[3] != 'f' {
		return nil, fmt.Errorf("not a PCF file")
	}

	var tableCount uint32
	if err := binary.Read(r, binary.LittleEndian, &tableCount); err != nil {
		return nil, err
	}
	if tableCount > maxPCFTableCount || uint64(tableCount)*16 > uint64(fileSize-8) {
		return nil, fmt.Errorf("PCF table count %d exceeds file bounds", tableCount)
	}

	pcf := &PCF{
		Tables:   make(map[uint32]PCFTable),
		reader:   r,
		fileSize: fileSize,
	}

	for i := uint32(0); i < tableCount; i++ {
		var table PCFTable
		if err := binary.Read(r, binary.LittleEndian, &table.Type); err != nil {
			return nil, err
		}
		if err := binary.Read(r, binary.LittleEndian, &table.Format); err != nil {
			return nil, err
		}
		if err := binary.Read(r, binary.LittleEndian, &table.Size); err != nil {
			return nil, err
		}
		if err := binary.Read(r, binary.LittleEndian, &table.Offset); err != nil {
			return nil, err
		}
		pcf.Tables[table.Type] = table
	}

	if err := pcf.parseMetrics(); err != nil {
		return nil, err
	}
	if _, hasEnc := pcf.Tables[PCF_BDF_ENCODINGS]; hasEnc {
		// Best-effort optional encoding table parsing; malformed encoding tables
		// do not break low-level ParsePCF metric/bitmap callers.
		_ = pcf.parseEncodings()
	}

	return pcf, nil
}

func (p *PCF) parseEncodings() error {
	table, ok := p.Tables[PCF_BDF_ENCODINGS]
	if !ok {
		return nil
	}
	fileSize, err := p.streamSizeLocked()
	if err != nil {
		return err
	}
	if uint64(table.Offset) > uint64(fileSize) {
		return fmt.Errorf("PCF encodings offset %d exceeds file size %d", table.Offset, fileSize)
	}
	avail := uint64(fileSize) - uint64(table.Offset)
	if avail < 14 {
		return fmt.Errorf("PCF encodings table too short: %d", avail)
	}
	if _, err := p.reader.Seek(int64(table.Offset), io.SeekStart); err != nil {
		return err
	}

	var format uint32
	if err := binary.Read(p.reader, binary.LittleEndian, &format); err != nil {
		return err
	}
	var order binary.ByteOrder = binary.LittleEndian
	if (format & PCF_BYTE_MASK) != 0 {
		order = binary.BigEndian
	}

	var hdr struct {
		MinCharOrByte2 uint16
		MaxCharOrByte2 uint16
		MinByte1       uint16
		MaxByte1       uint16
		DefaultChar    uint16
	}
	if err := binary.Read(p.reader, order, &hdr); err != nil {
		return err
	}
	if hdr.MaxCharOrByte2 < hdr.MinCharOrByte2 || hdr.MaxByte1 < hdr.MinByte1 {
		return fmt.Errorf("invalid PCF encoding ranges")
	}
	cols := uint64(hdr.MaxCharOrByte2) - uint64(hdr.MinCharOrByte2) + 1
	rows := uint64(hdr.MaxByte1) - uint64(hdr.MinByte1) + 1
	count := cols * rows
	if count > maxPCFGlyphs || count*2 > avail-14 {
		return fmt.Errorf("PCF encodings count %d exceeds bounds", count)
	}

	indices := make([]uint16, int(count))
	if err := binary.Read(p.reader, order, indices); err != nil {
		return err
	}
	p.Encodings = &PCFEncoding{
		MinCharOrByte2: hdr.MinCharOrByte2,
		MaxCharOrByte2: hdr.MaxCharOrByte2,
		MinByte1:       hdr.MinByte1,
		MaxByte1:       hdr.MaxByte1,
		DefaultChar:    hdr.DefaultChar,
		GlyphIndices:   indices,
	}
	return nil
}

func (p *PCF) parseMetrics() error {
	table, ok := p.Tables[PCF_METRICS]
	if !ok {
		return fmt.Errorf("no metrics table")
	}
	fileSize, err := p.streamSizeLocked()
	if err != nil {
		return err
	}
	if uint64(table.Offset) > uint64(fileSize) {
		return fmt.Errorf("PCF metrics offset %d exceeds file size %d", table.Offset, fileSize)
	}
	avail := uint64(fileSize) - uint64(table.Offset)
	if avail < 6 {
		return fmt.Errorf("PCF metrics table too short: %d", avail)
	}

	if _, err := p.reader.Seek(int64(table.Offset), io.SeekStart); err != nil {
		return err
	}

	var format uint32
	if err := binary.Read(p.reader, binary.LittleEndian, &format); err != nil {
		return err
	}

	var order binary.ByteOrder = binary.LittleEndian
	if (format & PCF_BYTE_MASK) != 0 {
		order = binary.BigEndian
	}

	var count uint32
	if (format & PCF_COMPRESSED_METRICS) != 0 {
		var c16 uint16
		if err := binary.Read(p.reader, order, &c16); err != nil {
			return err
		}
		count = uint32(c16)
		if uint64(count)*5 > avail-6 {
			return fmt.Errorf("PCF compressed metrics count %d exceeds available bytes %d", count, avail)
		}
		p.Metrics = make([]PCFMetrics, int(count))
		for i := uint32(0); i < count; i++ {
			var b [5]byte
			if _, err := io.ReadFull(p.reader, b[:]); err != nil {
				return err
			}
			p.Metrics[i] = PCFMetrics{
				Left:   int16(b[0]) - 0x80,
				Right:  int16(b[1]) - 0x80,
				Width:  int16(b[2]) - 0x80,
				Ascent: int16(b[3]) - 0x80,
				Desent: int16(b[4]) - 0x80,
			}
		}
	} else {
		if avail < 8 {
			return fmt.Errorf("PCF uncompressed metrics table too short: %d", avail)
		}
		if err := binary.Read(p.reader, order, &count); err != nil {
			return err
		}
		if count > maxPCFGlyphs {
			return fmt.Errorf("PCF metrics count %d exceeds limit %d", count, maxPCFGlyphs)
		}
		if uint64(count)*12 > avail-8 {
			return fmt.Errorf("PCF metrics count %d exceeds available bytes %d", count, avail)
		}
		p.Metrics = make([]PCFMetrics, int(count))
		for i := uint32(0); i < count; i++ {
			var m struct {
				Left, Right, Width, Ascent, Descent, Attr int16
			}
			if err := binary.Read(p.reader, order, &m); err != nil {
				return err
			}
			p.Metrics[i] = PCFMetrics{
				Left:   m.Left,
				Right:  m.Right,
				Width:  m.Width,
				Ascent: m.Ascent,
				Desent: m.Descent,
			}
		}
	}
	return nil
}

// GetBitmaps extracts bitmaps from the PCF file.
func (p *PCF) GetBitmaps() ([]api.Bitmap, error) {
	if p == nil {
		return nil, fmt.Errorf("nil PCF")
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	table, ok := p.Tables[PCF_BITMAPS]
	if !ok {
		return nil, fmt.Errorf("no bitmaps table found")
	}
	if len(p.Metrics) == 0 {
		return nil, fmt.Errorf("metrics required for bitmap extraction")
	}
	fileSize, err := p.streamSizeLocked()
	if err != nil {
		return nil, err
	}
	if uint64(table.Offset) > uint64(fileSize) {
		return nil, fmt.Errorf("PCF bitmaps offset %d exceeds file size %d", table.Offset, fileSize)
	}
	avail := uint64(fileSize) - uint64(table.Offset)
	if avail < 8 {
		return nil, fmt.Errorf("PCF bitmaps table too short: %d", avail)
	}

	if _, err := p.reader.Seek(int64(table.Offset), io.SeekStart); err != nil {
		return nil, err
	}

	var format uint32
	if err := binary.Read(p.reader, binary.LittleEndian, &format); err != nil {
		return nil, err
	}

	var order binary.ByteOrder = binary.LittleEndian
	if (format & PCF_BYTE_MASK) != 0 {
		order = binary.BigEndian
	}

	var glyphCount uint32
	if err := binary.Read(p.reader, order, &glyphCount); err != nil {
		return nil, err
	}

	if glyphCount > maxPCFGlyphs {
		return nil, fmt.Errorf("bitmap glyph count %d exceeds limit %d", glyphCount, maxPCFGlyphs)
	}
	if uint64(glyphCount) != uint64(len(p.Metrics)) {
		return nil, fmt.Errorf("bitmap glyph count %d does not match metrics count %d", glyphCount, len(p.Metrics))
	}
	headerBytes := uint64(24) + uint64(glyphCount)*4
	if headerBytes > avail {
		return nil, fmt.Errorf("bitmap offset table for %d glyphs exceeds available bytes %d", glyphCount, avail)
	}

	offsets := make([]uint32, int(glyphCount))
	for i := uint32(0); i < glyphCount; i++ {
		if err := binary.Read(p.reader, order, &offsets[i]); err != nil {
			return nil, err
		}
	}

	var bitmapSizes [4]uint32
	for i := 0; i < 4; i++ {
		if err := binary.Read(p.reader, order, &bitmapSizes[i]); err != nil {
			return nil, err
		}
	}

	glyphPadIndex := int(format & PCF_GLYPH_PAD_MASK)
	glyphPad := 1 << glyphPadIndex
	bitmapSize := bitmapSizes[glyphPadIndex]
	if uint64(bitmapSize) > avail-headerBytes || uint64(bitmapSize) > maxBitmapFontTotalBytes {
		return nil, fmt.Errorf("bitmap data size %d exceeds remaining bytes %d", bitmapSize, avail-headerBytes)
	}

	bitmapData := make([]byte, int(bitmapSize))
	if _, err := io.ReadFull(p.reader, bitmapData); err != nil {
		return nil, err
	}

	bitmaps := make([]api.Bitmap, int(glyphCount))
	var totalBitmapBytes uint64
	for i := uint32(0); i < glyphCount; i++ {
		m := p.Metrics[i]
		w := int(m.Right) - int(m.Left)
		h := int(m.Ascent) + int(m.Desent)
		if w <= 0 {
			w = 1
		}
		if h <= 0 {
			h = 1
		}
		if w > maxPCFBitmapDimension || h > maxPCFBitmapDimension {
			return nil, fmt.Errorf("glyph %d bitmap dimensions %dx%d exceed limits", i, w, h)
		}
		glyphBytes := uint64(w) * uint64(h)
		if glyphBytes > maxPCFBitmapPixels {
			return nil, fmt.Errorf("glyph %d bitmap size %d exceeds per-glyph limit %d", i, glyphBytes, maxPCFBitmapPixels)
		}
		if glyphBytes > maxBitmapFontTotalBytes || totalBitmapBytes > maxBitmapFontTotalBytes-glyphBytes {
			return nil, fmt.Errorf("PCF cumulative bitmap allocation exceeds limit %d", maxBitmapFontTotalBytes)
		}
		rowBytes := (w + 7) >> 3
		paddedRowBytes := alignPCFRow(rowBytes, glyphPad)
		bytesNeeded := uint64(paddedRowBytes) * uint64(h)
		if uint64(offsets[i]) > uint64(len(bitmapData)) || bytesNeeded > uint64(len(bitmapData))-uint64(offsets[i]) {
			return nil, fmt.Errorf("glyph %d bitmap: offset %d needs %d bytes, have %d", i, offsets[i], bytesNeeded, len(bitmapData))
		}
		totalBitmapBytes += glyphBytes
		bm := core.NewBitmap(w, h)
		bm.SetPixelMode(api.MODE_MONO)
		if err := unpackPCFBitmap(bm.GetBuffer(), bm.GetPitch(), w, h, bitmapData, offsets[i], glyphPad, format); err != nil {
			return nil, fmt.Errorf("glyph %d bitmap: %w", i, err)
		}
		bitmaps[i] = bm
	}

	return bitmaps, nil
}

func unpackPCFBitmap(dst []byte, dstPitch, width, rows int, src []byte, offset uint32, glyphPad int, format uint32) error {
	if width <= 0 || rows <= 0 {
		return nil
	}
	rowBytes := (width + 7) >> 3
	paddedRowBytes := alignPCFRow(rowBytes, glyphPad)
	bytesNeeded := uint64(paddedRowBytes) * uint64(rows)
	if uint64(offset) > uint64(len(src)) || bytesNeeded > uint64(len(src))-uint64(offset) {
		return fmt.Errorf("offset %d needs %d bytes, have %d", offset, bytesNeeded, len(src))
	}

	msbFirst := (format & PCF_BIT_MASK) != 0
	start := int(offset)
	for y := 0; y < rows; y++ {
		rowStart := start + y*paddedRowBytes
		row := src[rowStart : rowStart+rowBytes]
		for x := 0; x < width; x++ {
			byteIdx := x >> 3
			bitIdx := uint(x & 7)
			if msbFirst {
				bitIdx = 7 - bitIdx
			}
			if row[byteIdx]&(1<<bitIdx) != 0 {
				dst[y*dstPitch+x] = 255
			}
		}
	}
	return nil
}

func alignPCFRow(n, pad int) int {
	if pad <= 1 {
		return n
	}
	return (n + pad - 1) &^ (pad - 1)
}
