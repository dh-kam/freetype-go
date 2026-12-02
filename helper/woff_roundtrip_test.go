package helper

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/andybalholm/brotli"
	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
	"github.com/dh-kam/freetype-go/sfnt"
)

type parsedSFNT struct {
	flavor uint32
	tables []sfntOutputTable
}

func parseRawSFNT(t *testing.T, data []byte, dirOffset int) parsedSFNT {
	t.Helper()
	if dirOffset < 0 || dirOffset+12 > len(data) {
		t.Fatalf("SFNT header out of bounds at offset %d (len=%d)", dirOffset, len(data))
	}
	flavor := binary.BigEndian.Uint32(data[dirOffset : dirOffset+4])
	numTables := int(binary.BigEndian.Uint16(data[dirOffset+4 : dirOffset+6]))
	if dirOffset+12+numTables*16 > len(data) {
		t.Fatalf("SFNT table directory out of bounds")
	}
	tables := make([]sfntOutputTable, numTables)
	for i := 0; i < numTables; i++ {
		off := dirOffset + 12 + i*16
		tag := binary.BigEndian.Uint32(data[off : off+4])
		checksum := binary.BigEndian.Uint32(data[off+4 : off+8])
		tableOff := binary.BigEndian.Uint32(data[off+8 : off+12])
		length := binary.BigEndian.Uint32(data[off+12 : off+16])
		if uint64(tableOff)+uint64(length) > uint64(len(data)) {
			t.Fatalf("table %s out of bounds: off=%d len=%d file=%d", tagString(tag), tableOff, length, len(data))
		}
		tables[i] = sfntOutputTable{
			tag:      tag,
			offset:   tableOff,
			checksum: checksum,
			data:     append([]byte(nil), data[tableOff:tableOff+length]...),
		}
	}
	return parsedSFNT{flavor: flavor, tables: tables}
}

func encodeTestWOFF1FromSFNT(t *testing.T, sfntBytes []byte) []byte {
	t.Helper()
	parsed := parseRawSFNT(t, sfntBytes, 0)
	sort.Slice(parsed.tables, func(i, j int) bool {
		return parsed.tables[i].tag < parsed.tables[j].tag
	})

	numTables := uint16(len(parsed.tables))
	totalSfntSize := uint32(12) + uint32(numTables)*16
	for _, tbl := range parsed.tables {
		totalSfntSize += align4(uint32(len(tbl.data)))
	}

	dirSize := uint32(numTables) * 20
	dataOffset := uint32(44) + dirSize
	var tableBlobs bytes.Buffer
	dir := make([]byte, dirSize)

	for i, tbl := range parsed.tables {
		var zbuf bytes.Buffer
		zw := zlib.NewWriter(&zbuf)
		if _, err := zw.Write(tbl.data); err != nil {
			t.Fatalf("zlib write %s: %v", tagString(tbl.tag), err)
		}
		if err := zw.Close(); err != nil {
			t.Fatalf("zlib close %s: %v", tagString(tbl.tag), err)
		}

		stored := tbl.data
		if zbuf.Len() < len(tbl.data) {
			stored = zbuf.Bytes()
		}

		entryOff := i * 20
		binary.BigEndian.PutUint32(dir[entryOff:entryOff+4], tbl.tag)
		binary.BigEndian.PutUint32(dir[entryOff+4:entryOff+8], dataOffset)
		binary.BigEndian.PutUint32(dir[entryOff+8:entryOff+12], uint32(len(stored)))
		binary.BigEndian.PutUint32(dir[entryOff+12:entryOff+16], uint32(len(tbl.data)))
		binary.BigEndian.PutUint32(dir[entryOff+16:entryOff+20], tbl.checksum)

		tableBlobs.Write(stored)
		pad := int(align4(uint32(len(stored))) - uint32(len(stored)))
		if pad > 0 {
			tableBlobs.Write(zeroPadding[:pad])
		}
		dataOffset += align4(uint32(len(stored)))
	}

	header := make([]byte, 44)
	binary.BigEndian.PutUint32(header[0:4], 0x774F4646) // wOFF
	binary.BigEndian.PutUint32(header[4:8], parsed.flavor)
	binary.BigEndian.PutUint32(header[8:12], dataOffset)
	binary.BigEndian.PutUint16(header[12:14], numTables)
	binary.BigEndian.PutUint32(header[16:20], totalSfntSize)
	binary.BigEndian.PutUint16(header[20:22], 1)

	out := make([]byte, 0, dataOffset)
	out = append(out, header...)
	out = append(out, dir...)
	out = append(out, tableBlobs.Bytes()...)
	return out
}

func woff2KnownTagIndex(tag uint32) (byte, bool) {
	for i, known := range woff2KnownTags {
		if known == tag {
			return byte(i), true
		}
	}
	return 0x3f, false
}

func encodeTestWOFF2NullTransformFromSFNT(t *testing.T, sfntBytes []byte) []byte {
	t.Helper()
	parsed := parseRawSFNT(t, sfntBytes, 0)
	sort.Slice(parsed.tables, func(i, j int) bool {
		return parsed.tables[i].tag < parsed.tables[j].tag
	})

	var dir bytes.Buffer
	var rawData bytes.Buffer
	totalSfntSize := uint32(12 + len(parsed.tables)*16)

	for _, tbl := range parsed.tables {
		totalSfntSize += align4(uint32(len(tbl.data)))
		idx, ok := woff2KnownTagIndex(tbl.tag)
		flags := idx
		if tbl.tag == tagGlyf || tbl.tag == tagLoca {
			flags |= woff2TransformNull << 6
		}
		dir.WriteByte(flags)
		if !ok {
			appendUint32(&dir, tbl.tag)
		}
		dir.Write(testBase128(uint32(len(tbl.data))))
		rawData.Write(tbl.data)
	}

	var compressed bytes.Buffer
	bw := brotli.NewWriterLevel(&compressed, brotli.BestSpeed)
	if _, err := bw.Write(rawData.Bytes()); err != nil {
		t.Fatalf("brotli write: %v", err)
	}
	if err := bw.Close(); err != nil {
		t.Fatalf("brotli close: %v", err)
	}

	totalLen := uint32(48 + dir.Len() + compressed.Len())
	pad := int(align4(totalLen) - totalLen)
	totalLen += uint32(pad)

	header := make([]byte, 48)
	binary.BigEndian.PutUint32(header[0:4], 0x774F4632) // wOF2
	binary.BigEndian.PutUint32(header[4:8], parsed.flavor)
	binary.BigEndian.PutUint32(header[8:12], totalLen)
	binary.BigEndian.PutUint16(header[12:14], uint16(len(parsed.tables)))
	binary.BigEndian.PutUint32(header[16:20], totalSfntSize)
	binary.BigEndian.PutUint32(header[20:24], uint32(compressed.Len()))

	out := make([]byte, 0, totalLen)
	out = append(out, header...)
	out = append(out, dir.Bytes()...)
	out = append(out, compressed.Bytes()...)
	if pad > 0 {
		out = append(out, zeroPadding[:pad]...)
	}
	return out
}

func encodeTest255UInt16(buf *bytes.Buffer, v uint16) {
	switch {
	case v < 253:
		buf.WriteByte(byte(v))
	case v < 506:
		buf.WriteByte(255)
		buf.WriteByte(byte(v - 253))
	case v < 762:
		buf.WriteByte(254)
		buf.WriteByte(byte(v - 506))
	default:
		buf.WriteByte(253)
		appendUint16(buf, v)
	}
}

func encodeTestWOFF2CollectionFromTTC(t *testing.T, ttcBytes []byte, maxFaces int) ([]byte, int) {
	t.Helper()
	if len(ttcBytes) < 16 || binary.BigEndian.Uint32(ttcBytes[0:4]) != tagTTCF {
		t.Fatalf("not a valid TTC stream")
	}
	version := binary.BigEndian.Uint32(ttcBytes[4:8])
	numFonts := int(binary.BigEndian.Uint32(ttcBytes[8:12]))
	if maxFaces > 0 && numFonts > maxFaces {
		numFonts = maxFaces
	}

	type tableKey struct {
		tag    uint32
		offset uint32
		length uint32
	}
	tableIndexByKey := make(map[tableKey]uint16)
	var sharedTables []sfntOutputTable
	type fontSpec struct {
		flavor  uint32
		indices []uint16
	}
	fonts := make([]fontSpec, numFonts)

	for i := 0; i < numFonts; i++ {
		dirOffset := int(binary.BigEndian.Uint32(ttcBytes[12+i*4 : 16+i*4]))
		parsed := parseRawSFNT(t, ttcBytes, dirOffset)
		spec := fontSpec{flavor: parsed.flavor, indices: make([]uint16, 0, len(parsed.tables))}
		for _, tbl := range parsed.tables {
			k := tableKey{tag: tbl.tag, offset: tbl.offset, length: uint32(len(tbl.data))}
			idx, ok := tableIndexByKey[k]
			if !ok {
				idx = uint16(len(sharedTables))
				tableIndexByKey[k] = idx
				sharedTables = append(sharedTables, tbl)
			}
			spec.indices = append(spec.indices, idx)
		}
		fonts[i] = spec
	}

	var dir bytes.Buffer
	var rawData bytes.Buffer
	totalSfntSize := uint32(12 + 4*numFonts)
	if version == 0x00020000 {
		totalSfntSize += 12
	}
	for _, f := range fonts {
		totalSfntSize += uint32(12 + len(f.indices)*16)
	}
	for _, tbl := range sharedTables {
		totalSfntSize += align4(uint32(len(tbl.data)))
		idx, ok := woff2KnownTagIndex(tbl.tag)
		flags := idx
		if tbl.tag == tagGlyf || tbl.tag == tagLoca {
			flags |= woff2TransformNull << 6
		}
		dir.WriteByte(flags)
		if !ok {
			appendUint32(&dir, tbl.tag)
		}
		dir.Write(testBase128(uint32(len(tbl.data))))
		rawData.Write(tbl.data)
	}

	// Collection directory.
	appendUint32(&dir, version)
	encodeTest255UInt16(&dir, uint16(numFonts))
	for _, f := range fonts {
		encodeTest255UInt16(&dir, uint16(len(f.indices)))
		appendUint32(&dir, f.flavor)
		for _, idx := range f.indices {
			encodeTest255UInt16(&dir, idx)
		}
	}

	var compressed bytes.Buffer
	bw := brotli.NewWriterLevel(&compressed, brotli.BestSpeed)
	if _, err := bw.Write(rawData.Bytes()); err != nil {
		t.Fatalf("brotli write: %v", err)
	}
	if err := bw.Close(); err != nil {
		t.Fatalf("brotli close: %v", err)
	}

	totalLen := uint32(48 + dir.Len() + compressed.Len())
	pad := int(align4(totalLen) - totalLen)
	totalLen += uint32(pad)

	header := make([]byte, 48)
	binary.BigEndian.PutUint32(header[0:4], 0x774F4632)
	binary.BigEndian.PutUint32(header[4:8], tagTTCF)
	binary.BigEndian.PutUint32(header[8:12], totalLen)
	binary.BigEndian.PutUint16(header[12:14], uint16(len(sharedTables)))
	binary.BigEndian.PutUint32(header[16:20], totalSfntSize)
	binary.BigEndian.PutUint32(header[20:24], uint32(compressed.Len()))

	out := make([]byte, 0, totalLen)
	out = append(out, header...)
	out = append(out, dir.Bytes()...)
	out = append(out, compressed.Bytes()...)
	if pad > 0 {
		out = append(out, zeroPadding[:pad]...)
	}
	return out, numFonts
}

func encodeTestWOFF2Triplet(flagBuf, glyphBuf *bytes.Buffer, dx, dy int, onCurve bool) {
	// Use the universal 4-byte triplet forms (flags 124..127) which encode
	// any 16-bit signed delta cleanly and deterministically.
	var flag byte = 124
	if dx >= 0 {
		flag |= 1
	} else {
		dx = -dx
	}
	if dy >= 0 {
		flag |= 2
	} else {
		dy = -dy
	}
	if !onCurve {
		flag |= 0x80
	}
	flagBuf.WriteByte(flag)
	appendUint16(glyphBuf, uint16(dx))
	appendUint16(glyphBuf, uint16(dy))
}

func encodeTestWOFF2TransformedGlyfLocaHmtxFromSFNT(t *testing.T, sfntBytes []byte) []byte {
	t.Helper()
	parsed := parseRawSFNT(t, sfntBytes, 0)
	sort.Slice(parsed.tables, func(i, j int) bool {
		return parsed.tables[i].tag < parsed.tables[j].tag
	})

	byTag := make(map[uint32][]byte, len(parsed.tables))
	for _, tbl := range parsed.tables {
		byTag[tbl.tag] = tbl.data
	}
	head := byTag[tagHead]
	hhea := byTag[tagHhea]
	maxp := byTag[tagMaxp]
	glyf := byTag[tagGlyf]
	loca := byTag[tagLoca]
	hmtx := byTag[tagHmtx]
	if len(head) < 54 || len(hhea) < 36 || len(maxp) < 6 || len(glyf) == 0 || len(loca) == 0 || len(hmtx) == 0 {
		t.Fatalf("SFNT missing required TrueType tables for WOFF2 glyf/loca/hmtx transform")
	}

	indexFormat := binary.BigEndian.Uint16(head[50:52])
	numGlyphs := int(binary.BigEndian.Uint16(maxp[4:6]))
	numHMetrics := int(binary.BigEndian.Uint16(hhea[34:36]))

	bitmapLength := int(((uint32(numGlyphs) + 31) >> 5) << 2)
	bboxBitmap := make([]byte, bitmapLength)
	overlapBitmap := make([]byte, bitmapLength)
	hasAnyOverlap := false

	var nContourStream, nPointsStream, flagStream, glyphStream, compositeStream, bboxDataStream, instructionStream bytes.Buffer

	setBit := func(bm []byte, idx int) {
		bm[idx>>3] |= 0x80 >> uint(idx&7)
	}

	for gid := 0; gid < numGlyphs; gid++ {
		start, end, err := woff2GlyphBounds(loca, indexFormat, gid)
		if err != nil {
			t.Fatalf("glyph %d loca bounds: %v", gid, err)
		}
		if start == end {
			appendUint16(&nContourStream, 0)
			continue
		}
		g := glyf[start:end]
		nContours := int16(binary.BigEndian.Uint16(g[0:2]))
		origBBox := g[2:10]
		if nContours == -1 {
			appendUint16(&nContourStream, 0xffff)
			setBit(bboxBitmap, gid)
			bboxDataStream.Write(origBBox)

			off := 10
			haveInstr := false
			for {
				flags := binary.BigEndian.Uint16(g[off : off+2])
				compGID := binary.BigEndian.Uint16(g[off+2 : off+4])
				haveInstr = haveInstr || (flags&(1<<8) != 0)
				appendUint16(&compositeStream, flags)
				appendUint16(&compositeStream, compGID)
				off += 4

				argSize := 2
				if flags&(1<<0) != 0 {
					argSize = 4
				}
				if flags&(1<<3) != 0 {
					argSize += 2
				} else if flags&(1<<6) != 0 {
					argSize += 4
				} else if flags&(1<<7) != 0 {
					argSize += 8
				}
				compositeStream.Write(g[off : off+argSize])
				off += argSize
				if flags&(1<<5) == 0 {
					break
				}
			}
			if haveInstr {
				instrLen := binary.BigEndian.Uint16(g[off : off+2])
				off += 2
				encodeTest255UInt16(&glyphStream, instrLen)
				instructionStream.Write(g[off : off+int(instrLen)])
			}
			continue
		}

		if nContours <= 0 {
			t.Fatalf("unexpected contour count %d for glyph %d", nContours, gid)
		}
		appendUint16(&nContourStream, uint16(nContours))
		off := 10
		prevEnd := -1
		for c := 0; c < int(nContours); c++ {
			endPt := int(binary.BigEndian.Uint16(g[off : off+2]))
			off += 2
			encodeTest255UInt16(&nPointsStream, uint16(endPt-prevEnd))
			prevEnd = endPt
		}
		totalPoints := prevEnd + 1
		instrLen := binary.BigEndian.Uint16(g[off : off+2])
		off += 2
		instrBytes := g[off : off+int(instrLen)]
		off += int(instrLen)

		rawFlags := make([]byte, 0, totalPoints)
		for len(rawFlags) < totalPoints {
			fl := g[off]
			off++
			rep := 1
			if fl&(1<<3) != 0 {
				rep += int(g[off])
				off++
			}
			for r := 0; r < rep; r++ {
				rawFlags = append(rawFlags, fl)
			}
		}
		if len(rawFlags) > 0 && rawFlags[0]&(1<<6) != 0 {
			setBit(overlapBitmap, gid)
			hasAnyOverlap = true
		}

		xs := make([]int, totalPoints)
		curX := 0
		for i, fl := range rawFlags {
			var dx int
			if fl&(1<<1) != 0 {
				v := int(g[off])
				off++
				if fl&(1<<4) != 0 {
					dx = v
				} else {
					dx = -v
				}
			} else if fl&(1<<4) == 0 {
				dx = int(int16(binary.BigEndian.Uint16(g[off : off+2])))
				off += 2
			}
			curX += dx
			xs[i] = curX
		}
		ys := make([]int, totalPoints)
		curY := 0
		for i, fl := range rawFlags {
			var dy int
			if fl&(1<<2) != 0 {
				v := int(g[off])
				off++
				if fl&(1<<5) != 0 {
					dy = v
				} else {
					dy = -v
				}
			} else if fl&(1<<5) == 0 {
				dy = int(int16(binary.BigEndian.Uint16(g[off : off+2])))
				off += 2
			}
			curY += dy
			ys[i] = curY
		}

		xMin, xMax := xs[0], xs[0]
		yMin, yMax := ys[0], ys[0]
		lastX, lastY := 0, 0
		for i := 0; i < totalPoints; i++ {
			if xs[i] < xMin {
				xMin = xs[i]
			}
			if xs[i] > xMax {
				xMax = xs[i]
			}
			if ys[i] < yMin {
				yMin = ys[i]
			}
			if ys[i] > yMax {
				yMax = ys[i]
			}
			encodeTestWOFF2Triplet(&flagStream, &glyphStream, xs[i]-lastX, ys[i]-lastY, rawFlags[i]&1 != 0)
			lastX, lastY = xs[i], ys[i]
		}
		encodeTest255UInt16(&glyphStream, instrLen)
		instructionStream.Write(instrBytes)

		var computedBBox [8]byte
		binary.BigEndian.PutUint16(computedBBox[0:2], uint16(int16(xMin)))
		binary.BigEndian.PutUint16(computedBBox[2:4], uint16(int16(yMin)))
		binary.BigEndian.PutUint16(computedBBox[4:6], uint16(int16(xMax)))
		binary.BigEndian.PutUint16(computedBBox[6:8], uint16(int16(yMax)))
		if !bytes.Equal(origBBox, computedBBox[:]) {
			setBit(bboxBitmap, gid)
			bboxDataStream.Write(origBBox)
		}
	}

	var fullBBoxStream bytes.Buffer
	fullBBoxStream.Write(bboxBitmap)
	fullBBoxStream.Write(bboxDataStream.Bytes())

	streams := [][]byte{
		nContourStream.Bytes(),
		nPointsStream.Bytes(),
		flagStream.Bytes(),
		glyphStream.Bytes(),
		compositeStream.Bytes(),
		fullBBoxStream.Bytes(),
		instructionStream.Bytes(),
	}

	var optionFlags uint16
	if hasAnyOverlap {
		optionFlags = 1
	}
	var transformedGlyf bytes.Buffer
	appendUint16(&transformedGlyf, 0)
	appendUint16(&transformedGlyf, optionFlags)
	appendUint16(&transformedGlyf, uint16(numGlyphs))
	appendUint16(&transformedGlyf, indexFormat)
	for _, s := range streams {
		appendUint32(&transformedGlyf, uint32(len(s)))
	}
	for _, s := range streams {
		transformedGlyf.Write(s)
	}
	if hasAnyOverlap {
		transformedGlyf.Write(overlapBitmap)
	}

	// Check whether hmtx can be transformed (prop &/or mono LSBs match glyf xMin).
	propMatches := numHMetrics > 0
	for i := 0; i < numHMetrics && propMatches; i++ {
		lsb := int16(binary.BigEndian.Uint16(hmtx[i*4+2 : i*4+4]))
		xMin, err := woff2GlyphXMin(glyf, loca, indexFormat, i)
		if err != nil || lsb != xMin {
			propMatches = false
		}
	}
	monoMatches := numGlyphs > numHMetrics
	for i := numHMetrics; i < numGlyphs && monoMatches; i++ {
		off := numHMetrics*4 + (i-numHMetrics)*2
		lsb := int16(binary.BigEndian.Uint16(hmtx[off : off+2]))
		xMin, err := woff2GlyphXMin(glyf, loca, indexFormat, i)
		if err != nil || lsb != xMin {
			monoMatches = false
		}
	}
	var hmtxFlags byte
	if propMatches {
		hmtxFlags |= 1
	}
	if monoMatches {
		hmtxFlags |= 2
	}
	var transformedHmtx bytes.Buffer
	if hmtxFlags != 0 {
		transformedHmtx.WriteByte(hmtxFlags)
		for i := 0; i < numHMetrics; i++ {
			transformedHmtx.Write(hmtx[i*4 : i*4+2])
		}
		if hmtxFlags&1 == 0 {
			for i := 0; i < numHMetrics; i++ {
				transformedHmtx.Write(hmtx[i*4+2 : i*4+4])
			}
		}
		if hmtxFlags&2 == 0 {
			for i := numHMetrics; i < numGlyphs; i++ {
				off := numHMetrics*4 + (i-numHMetrics)*2
				transformedHmtx.Write(hmtx[off : off+2])
			}
		}
	}

	var dir bytes.Buffer
	var rawData bytes.Buffer
	totalSfntSize := uint32(12 + len(parsed.tables)*16)

	for _, tbl := range parsed.tables {
		totalSfntSize += align4(uint32(len(tbl.data)))
		idx, ok := woff2KnownTagIndex(tbl.tag)
		switch tbl.tag {
		case tagGlyf:
			dir.WriteByte(idx) // transform version 0
			dir.Write(testBase128(uint32(len(tbl.data))))
			dir.Write(testBase128(uint32(transformedGlyf.Len())))
			rawData.Write(transformedGlyf.Bytes())
		case tagLoca:
			dir.WriteByte(idx) // transform version 0
			dir.Write(testBase128(uint32(len(tbl.data))))
			dir.Write(testBase128(0))
		case tagHmtx:
			if hmtxFlags != 0 {
				dir.WriteByte(idx | (woff2TransformHmtx << 6))
				dir.Write(testBase128(uint32(len(tbl.data))))
				dir.Write(testBase128(uint32(transformedHmtx.Len())))
				rawData.Write(transformedHmtx.Bytes())
			} else {
				dir.WriteByte(idx)
				dir.Write(testBase128(uint32(len(tbl.data))))
				rawData.Write(tbl.data)
			}
		default:
			dir.WriteByte(idx)
			if !ok {
				appendUint32(&dir, tbl.tag)
			}
			dir.Write(testBase128(uint32(len(tbl.data))))
			rawData.Write(tbl.data)
		}
	}

	var compressed bytes.Buffer
	bw := brotli.NewWriterLevel(&compressed, brotli.BestSpeed)
	if _, err := bw.Write(rawData.Bytes()); err != nil {
		t.Fatalf("brotli write: %v", err)
	}
	if err := bw.Close(); err != nil {
		t.Fatalf("brotli close: %v", err)
	}

	totalLen := uint32(48 + dir.Len() + compressed.Len())
	pad := int(align4(totalLen) - totalLen)
	totalLen += uint32(pad)

	header := make([]byte, 48)
	binary.BigEndian.PutUint32(header[0:4], 0x774F4632)
	binary.BigEndian.PutUint32(header[4:8], parsed.flavor)
	binary.BigEndian.PutUint32(header[8:12], totalLen)
	binary.BigEndian.PutUint16(header[12:14], uint16(len(parsed.tables)))
	binary.BigEndian.PutUint32(header[16:20], totalSfntSize)
	binary.BigEndian.PutUint32(header[20:24], uint32(compressed.Len()))

	out := make([]byte, 0, totalLen)
	out = append(out, header...)
	out = append(out, dir.Bytes()...)
	out = append(out, compressed.Bytes()...)
	if pad > 0 {
		out = append(out, zeroPadding[:pad]...)
	}
	return out
}

func assertFacesMatchOnSampleChars(t *testing.T, origFace, decodedFace api.Face, label string) {
	t.Helper()
	if origFace.GetNumGlyphs() != decodedFace.GetNumGlyphs() {
		t.Fatalf("%s: NumGlyphs mismatch: orig=%d decoded=%d", label, origFace.GetNumGlyphs(), decodedFace.GetNumGlyphs())
	}
	if origFace.GetUnitsPerEm() != decodedFace.GetUnitsPerEm() {
		t.Fatalf("%s: UnitsPerEm mismatch: orig=%d decoded=%d", label, origFace.GetUnitsPerEm(), decodedFace.GetUnitsPerEm())
	}
	if err := origFace.SetPixelSizes(24, 24); err != nil {
		t.Fatalf("%s: orig SetPixelSizes: %v", label, err)
	}
	if err := decodedFace.SetPixelSizes(24, 24); err != nil {
		t.Fatalf("%s: decoded SetPixelSizes: %v", label, err)
	}

	testedGlyphs := 0
	for _, r := range []rune{'A', 'B', 'g', '0', '9', '!', ' '} {
		gidOrig, errOrig := origFace.GetGlyphIndex(r)
		gidDec, errDec := decodedFace.GetGlyphIndex(r)
		if errOrig != nil || errDec != nil {
			continue
		}
		if gidOrig != gidDec {
			t.Fatalf("%s: cmap(%q) mismatch: orig=%d decoded=%d", label, r, gidOrig, gidDec)
		}
		advOrig, lsbOrig, errOrig := origFace.GetGlyphMetrics(gidOrig)
		advDec, lsbDec, errDec := decodedFace.GetGlyphMetrics(gidDec)
		if (errOrig != nil) != (errDec != nil) || advOrig != advDec || lsbOrig != lsbDec {
			t.Fatalf("%s: metrics(gid=%d) mismatch: orig=(%d,%d,%v) decoded=(%d,%d,%v)",
				label, gidOrig, advOrig, lsbOrig, errOrig, advDec, lsbDec, errDec)
		}
		slotOrig, errOrig := origFace.LoadGlyph(gidOrig, api.LoadNoHinting)
		slotDec, errDec := decodedFace.LoadGlyph(gidDec, api.LoadNoHinting)
		if (errOrig != nil) != (errDec != nil) {
			t.Fatalf("%s: LoadGlyph(gid=%d) err mismatch: orig=%v decoded=%v", label, gidOrig, errOrig, errDec)
		}
		if errOrig == nil {
			o1 := slotOrig.GetOutline()
			o2 := slotDec.GetOutline()
			if (o1 == nil) != (o2 == nil) {
				t.Fatalf("%s: outline nil mismatch for gid=%d", label, gidOrig)
			}
			if o1 != nil {
				p1, p2 := o1.GetPoints(), o2.GetPoints()
				if len(p1) != len(p2) {
					t.Fatalf("%s: gid=%d point count mismatch: orig=%d decoded=%d", label, gidOrig, len(p1), len(p2))
				}
				for i := range p1 {
					if p1[i] != p2[i] {
						t.Fatalf("%s: gid=%d point[%d] mismatch: orig=%+v decoded=%+v", label, gidOrig, i, p1[i], p2[i])
					}
				}
				if !bytes.Equal(o1.GetTags(), o2.GetTags()) {
					t.Fatalf("%s: gid=%d tags mismatch", label, gidOrig)
				}
			}
			testedGlyphs++
		}
	}
	if testedGlyphs == 0 {
		// Fall back to checking glyph 0 and 1 directly if cmap had no ASCII glyphs.
		for gid := 0; gid < 2 && gid < origFace.GetNumGlyphs(); gid++ {
			slotOrig, errOrig := origFace.LoadGlyph(gid, api.LoadNoHinting)
			slotDec, errDec := decodedFace.LoadGlyph(gid, api.LoadNoHinting)
			if (errOrig != nil) != (errDec != nil) {
				t.Fatalf("%s: fallback LoadGlyph(gid=%d) err mismatch: orig=%v decoded=%v", label, gid, errOrig, errDec)
			}
			if errOrig == nil && slotOrig.GetOutline() != nil && slotDec.GetOutline() != nil {
				if len(slotOrig.GetOutline().GetPoints()) != len(slotDec.GetOutline().GetPoints()) {
					t.Fatalf("%s: fallback gid=%d point count mismatch", label, gid)
				}
			}
		}
	}
}

func findSystemFontsByExt(maxPerFamily, maxTotal int, exts ...string) []string {
	want := make(map[string]bool, len(exts))
	for _, e := range exts {
		want[strings.ToLower(e)] = true
	}
	roots := []string{"/usr/share/fonts", "/usr/local/share/fonts", "/System/Library/Fonts", "/Library/Fonts"}
	var all []string
	for _, root := range roots {
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			continue
		}
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d == nil || d.IsDir() {
				return nil
			}
			if want[strings.ToLower(filepath.Ext(path))] {
				if fi, statErr := d.Info(); statErr == nil && fi.Size() > 0 && fi.Size() < 2<<20 {
					all = append(all, path)
				}
			}
			return nil
		})
	}
	sort.Strings(all)
	perDir := make(map[string]int)
	out := make([]string, 0, maxTotal)
	for _, path := range all {
		dir := filepath.Dir(path)
		if maxPerFamily > 0 && perDir[dir] >= maxPerFamily {
			continue
		}
		perDir[dir]++
		out = append(out, path)
		if maxTotal > 0 && len(out) >= maxTotal {
			break
		}
	}
	return out
}

func findSystemFontByExt(exts ...string) string {
	fonts := findSystemFontsByExt(1, 1, exts...)
	if len(fonts) == 0 {
		return ""
	}
	return fonts[0]
}

func TestWOFF2KnownTagTableMatchesSpec(t *testing.T) {
	if len(woff2KnownTags) != 63 {
		t.Fatalf("len(woff2KnownTags) = %d, want 63 (indices 0..62)", len(woff2KnownTags))
	}
	checks := map[int]string{
		0:  "cmap",
		10: "glyf",
		11: "loca",
		13: "CFF ",
		37: "sbix",
		43: "cvar",
		44: "fdsc",
		45: "feat",
		46: "fmtx",
		47: "fvar",
		48: "gvar",
		49: "hsty",
		50: "just",
		57: "Zapf",
		62: "Sill",
	}
	for idx, wantTag := range checks {
		got := tagString(woff2KnownTags[idx])
		if got != wantTag {
			t.Fatalf("woff2KnownTags[%d] = %q, want %q", idx, got, wantTag)
		}
	}
}

func TestSFNTSearchParamsEdgeCasesAndNoInfiniteLoop(t *testing.T) {
	sr, es, rs := sfntSearchParams(0)
	if sr != 0 || es != 0 || rs != 0 {
		t.Fatalf("sfntSearchParams(0) = (%d,%d,%d), want (0,0,0)", sr, es, rs)
	}
	sr, es, rs = sfntSearchParams(1)
	if sr != 16 || es != 0 || rs != 0 {
		t.Fatalf("sfntSearchParams(1) = (%d,%d,%d), want (16,0,0)", sr, es, rs)
	}
	// Regression test: numTables >= 32768 previously caused a uint16 wraparound infinite loop.
	_, esHigh, _ := sfntSearchParams(0x8000)
	if esHigh != 15 {
		t.Fatalf("sfntSearchParams(0x8000) entrySelector = %d, want 15", esHigh)
	}
	_, esMax, _ := sfntSearchParams(0xffff)
	if esMax != 15 {
		t.Fatalf("sfntSearchParams(0xffff) entrySelector = %d, want 15", esMax)
	}
}

func TestWOFF2TruncatedCustomTagRejected(t *testing.T) {
	// WOFF2 header claiming 1 table with custom tag flag 0x3f and only 2 bytes of tag data.
	header := make([]byte, 48)
	binary.BigEndian.PutUint32(header[0:4], 0x774F4632)
	binary.BigEndian.PutUint32(header[4:8], 0x00010000)
	binary.BigEndian.PutUint32(header[8:12], 51)
	binary.BigEndian.PutUint16(header[12:14], 1)
	binary.BigEndian.PutUint32(header[16:20], 28)

	data := append(header, 0x3f, 'X', 'Y')
	if _, err := DecodeWOFF2(core.NewMemoryStream(data)); err == nil {
		t.Fatal("expected truncated custom 4-byte tag to be rejected")
	}
}

func TestWOFF1AndWOFF2ZeroTablesHeader(t *testing.T) {
	woff := make([]byte, 44)
	binary.BigEndian.PutUint32(woff[0:4], 0x774F4646)
	binary.BigEndian.PutUint32(woff[4:8], 0x00010000)
	binary.BigEndian.PutUint32(woff[8:12], 44)
	binary.BigEndian.PutUint16(woff[12:14], 0)
	binary.BigEndian.PutUint32(woff[16:20], 12)

	out, err := DecodeWOFF(core.NewMemoryStream(woff))
	if err != nil {
		t.Fatalf("DecodeWOFF(0 tables) failed: %v", err)
	}
	buf := make([]byte, out.Size())
	if _, err := out.ReadAt(buf, 0); err != nil {
		t.Fatalf("ReadAt failed: %v", err)
	}
	if sr := binary.BigEndian.Uint16(buf[6:8]); sr != 0 {
		t.Fatalf("searchRange = %d, want 0", sr)
	}
	if rs := binary.BigEndian.Uint16(buf[10:12]); rs != 0 {
		t.Fatalf("rangeShift = %d, want 0", rs)
	}
}

func TestWOFF2KnownTagsVariableTablesRoundtrip(t *testing.T) {
	// Verify WOFF2 decodes known tag indices 44 (fdsc), 47 (fvar), 48 (gvar), 49 (hsty), 62 (Sill).
	tables := []sfntOutputTable{
		{tag: 0x66647363, data: []byte("fdsc")},
		{tag: 0x66766172, data: []byte("fvar")},
		{tag: 0x67766172, data: []byte("gvar")},
		{tag: 0x68737479, data: []byte("hsty")},
		{tag: 0x53696c6c, data: []byte("Sill")},
	}
	sfntBytes, err := buildSFNT(0x00010000, tables, 0)
	if err != nil {
		t.Fatalf("buildSFNT failed: %v", err)
	}
	woff2Bytes := encodeTestWOFF2NullTransformFromSFNT(t, sfntBytes)
	decodedStream, err := DecodeWOFF2(core.NewMemoryStream(woff2Bytes))
	if err != nil {
		t.Fatalf("DecodeWOFF2 failed: %v", err)
	}
	decodedBytes := make([]byte, decodedStream.Size())
	if _, err := decodedStream.ReadAt(decodedBytes, 0); err != nil {
		t.Fatalf("ReadAt failed: %v", err)
	}
	if !bytes.Equal(decodedBytes, sfntBytes) {
		t.Fatal("WOFF2 known-tags SFNT roundtrip mismatch")
	}
}

func TestWOFF1AndWOFF2RealSystemTTFRoundtrip(t *testing.T) {
	fontPaths := findSystemFontsByExt(1, 4, ".ttf")
	if len(fontPaths) == 0 {
		t.Skip("no local system .ttf font available")
	}
	for _, fontPath := range fontPaths {
		fontPath := fontPath
		t.Run(filepath.Base(fontPath), func(t *testing.T) {
			raw, err := os.ReadFile(fontPath)
			if err != nil {
				t.Fatalf("ReadFile(%s): %v", fontPath, err)
			}
			origParsed := parseRawSFNT(t, raw, 0)
			canonicalSFNT, err := buildSFNT(origParsed.flavor, append([]sfntOutputTable(nil), origParsed.tables...), len(raw))
			if err != nil {
				t.Fatalf("canonical buildSFNT(%s): %v", fontPath, err)
			}

			// 1. WOFF1 byte-exact roundtrip of canonical SFNT.
			woff1Canonical := encodeTestWOFF1FromSFNT(t, canonicalSFNT)
			decodedWOFF1Stream, err := DecodeWOFFIfNeeded(core.NewMemoryStream(woff1Canonical))
			if err != nil {
				t.Fatalf("DecodeWOFF(%s): %v", fontPath, err)
			}
			decodedWOFF1 := make([]byte, decodedWOFF1Stream.Size())
			if _, err := decodedWOFF1Stream.ReadAt(decodedWOFF1, 0); err != nil {
				t.Fatalf("ReadAt decoded WOFF1: %v", err)
			}
			if !bytes.Equal(decodedWOFF1, canonicalSFNT) {
				t.Fatalf("WOFF1 decode of %s was not byte-exact against canonical SFNT (orig=%d decoded=%d)", fontPath, len(canonicalSFNT), len(decodedWOFF1))
			}

			// 2. WOFF2 null-transformed roundtrip.
			woff2Null := encodeTestWOFF2NullTransformFromSFNT(t, raw)
			decodedWOFF2NullStream, err := DecodeWOFFIfNeeded(core.NewMemoryStream(woff2Null))
			if err != nil {
				t.Fatalf("DecodeWOFF2 null-transform(%s): %v", fontPath, err)
			}
			decodedWOFF2Null := make([]byte, decodedWOFF2NullStream.Size())
			if _, err := decodedWOFF2NullStream.ReadAt(decodedWOFF2Null, 0); err != nil {
				t.Fatalf("ReadAt decoded WOFF2 null: %v", err)
			}
			if !bytes.Equal(decodedWOFF2Null, canonicalSFNT) {
				t.Fatalf("WOFF2 null-transform decode of %s differed from canonical SFNT", fontPath)
			}

			// 3. WOFF2 transformed glyf/loca (+ hmtx when eligible) roundtrip.
			woff2Transformed := encodeTestWOFF2TransformedGlyfLocaHmtxFromSFNT(t, raw)
			decodedWOFF2TransStream, err := DecodeWOFF2(core.NewMemoryStream(woff2Transformed))
			if err != nil {
				t.Fatalf("DecodeWOFF2 transformed glyf/loca(%s): %v", fontPath, err)
			}

			loader := sfnt.NewLoader(core.NewSystem())
			origFace, err := loader.LoadFace(core.NewMemoryStream(raw))
			if err != nil {
				t.Fatalf("LoadFace orig(%s): %v", fontPath, err)
			}
			woff1Face, err := loader.LoadFace(core.NewMemoryStream(decodedWOFF1))
			if err != nil {
				t.Fatalf("LoadFace WOFF1(%s): %v", fontPath, err)
			}
			woff2Face, err := loader.LoadFace(decodedWOFF2TransStream)
			if err != nil {
				t.Fatalf("LoadFace WOFF2 transformed(%s): %v", fontPath, err)
			}
			assertFacesMatchOnSampleChars(t, origFace, woff1Face, "WOFF1("+filepath.Base(fontPath)+")")
			assertFacesMatchOnSampleChars(t, origFace, woff2Face, "WOFF2-transformed("+filepath.Base(fontPath)+")")
		})
	}
}

func TestWOFF1AndWOFF2RealSystemOTFRoundtrip(t *testing.T) {
	fontPath := findSystemFontByExt(".otf")
	if fontPath == "" {
		t.Skip("no local system .otf font available")
	}
	raw, err := os.ReadFile(fontPath)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", fontPath, err)
	}
	origParsed := parseRawSFNT(t, raw, 0)
	canonicalSFNT, err := buildSFNT(origParsed.flavor, append([]sfntOutputTable(nil), origParsed.tables...), len(raw))
	if err != nil {
		t.Fatalf("canonical buildSFNT(%s): %v", fontPath, err)
	}

	woff1 := encodeTestWOFF1FromSFNT(t, canonicalSFNT)
	dec1, err := DecodeWOFFIfNeeded(core.NewMemoryStream(woff1))
	if err != nil {
		t.Fatalf("DecodeWOFF(%s): %v", fontPath, err)
	}
	dec1Bytes := make([]byte, dec1.Size())
	if _, err := dec1.ReadAt(dec1Bytes, 0); err != nil {
		t.Fatalf("ReadAt WOFF1 OTF: %v", err)
	}
	if !bytes.Equal(dec1Bytes, canonicalSFNT) {
		t.Fatalf("WOFF1 decode of OTF %s was not byte-exact", fontPath)
	}

	woff2 := encodeTestWOFF2NullTransformFromSFNT(t, raw)
	dec2, err := DecodeWOFF2(core.NewMemoryStream(woff2))
	if err != nil {
		t.Fatalf("DecodeWOFF2(%s): %v", fontPath, err)
	}
	dec2Bytes := make([]byte, dec2.Size())
	if _, err := dec2.ReadAt(dec2Bytes, 0); err != nil {
		t.Fatalf("ReadAt WOFF2 OTF: %v", err)
	}
	if !bytes.Equal(dec2Bytes, canonicalSFNT) {
		t.Fatalf("WOFF2 decode of OTF %s differed from canonical SFNT", fontPath)
	}

	loader := sfnt.NewLoader(core.NewSystem())
	origFace, err := loader.LoadFace(core.NewMemoryStream(raw))
	if err != nil {
		t.Fatalf("LoadFace orig OTF: %v", err)
	}
	woff2Face, err := loader.LoadFace(core.NewMemoryStream(dec2Bytes))
	if err != nil {
		t.Fatalf("LoadFace WOFF2 OTF: %v", err)
	}
	assertFacesMatchOnSampleChars(t, origFace, woff2Face, "WOFF2-OTF("+filepath.Base(fontPath)+")")
}

func TestWOFF2RealSystemTTCCollectionRoundtrip(t *testing.T) {
	// TTC collections are typically larger (e.g. Noto CJK ~18 MiB), so search directly.
	var fontPath string
	for _, root := range []string{"/usr/share/fonts", "/usr/local/share/fonts", "/System/Library/Fonts", "/Library/Fonts"} {
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			continue
		}
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d == nil || d.IsDir() || fontPath != "" {
				return nil
			}
			ext := strings.ToLower(filepath.Ext(path))
			if ext == ".ttc" || ext == ".otc" {
				if fi, statErr := d.Info(); statErr == nil && fi.Size() > 0 && fi.Size() < 25<<20 {
					fontPath = path
				}
			}
			return nil
		})
	}
	if fontPath == "" {
		t.Skip("no local system .ttc/.otc collection available")
	}
	raw, err := os.ReadFile(fontPath)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", fontPath, err)
	}
	woff2Bytes, expectedFaces := encodeTestWOFF2CollectionFromTTC(t, raw, 2)
	decodedStream, err := DecodeWOFF2(core.NewMemoryStream(woff2Bytes))
	if err != nil {
		t.Fatalf("DecodeWOFF2 TTC(%s): %v", fontPath, err)
	}
	numFaces, err := sfnt.NumFaces(decodedStream)
	if err != nil {
		t.Fatalf("sfnt.NumFaces decoded TTC: %v", err)
	}
	if numFaces != expectedFaces {
		t.Fatalf("decoded TTC faces = %d, want %d", numFaces, expectedFaces)
	}
	for faceIdx := 0; faceIdx < expectedFaces; faceIdx++ {
		origFace, err := sfnt.LoadFaceIndex(core.NewSystem(), core.NewMemoryStream(raw), faceIdx)
		if err != nil {
			t.Fatalf("orig LoadFaceIndex(%d): %v", faceIdx, err)
		}
		decFace, err := sfnt.LoadFaceIndex(core.NewSystem(), decodedStream, faceIdx)
		if err != nil {
			t.Fatalf("decoded LoadFaceIndex(%d): %v", faceIdx, err)
		}
		assertFacesMatchOnSampleChars(t, origFace, decFace, filepath.Base(fontPath))
	}
}

func TestWOFF2MalformedTransformedEdgeCases(t *testing.T) {
	t.Run("zero_glyphs_transformed_glyf_loca", func(t *testing.T) {
		var transformed bytes.Buffer
		appendUint16(&transformed, 0) // reserved
		appendUint16(&transformed, 0) // optionFlags
		appendUint16(&transformed, 0) // numGlyphs = 0
		appendUint16(&transformed, 0) // indexFormat = 0 (short loca -> 2 bytes)
		for i := 0; i < 7; i++ {
			appendUint32(&transformed, 0)
		}
		glyf, loca, err := reconstructWOFF2GlyfLoca(transformed.Bytes(), 2)
		if err != nil {
			t.Fatalf("reconstructWOFF2GlyfLoca(0 glyphs) failed: %v", err)
		}
		if len(glyf) != 0 || len(loca) != 2 || loca[0] != 0 || loca[1] != 0 {
			t.Fatalf("unexpected 0-glyph reconstruction: glyf=%v loca=%v", glyf, loca)
		}
	})

	t.Run("inverted_explicit_bbox_rejected", func(t *testing.T) {
		var transformed bytes.Buffer
		appendUint16(&transformed, 0)
		appendUint16(&transformed, 0)
		appendUint16(&transformed, 1) // 1 glyph
		appendUint16(&transformed, 0) // short loca -> 4 bytes

		nContour := []byte{0x00, 0x01} // 1 contour
		nPoints := []byte{1}           // 1 point
		flags := []byte{127}           // 4-byte triplet (+dx,+dy, on-curve)
		glyphStream := []byte{
			0, 10, 0, 20, // point (10,20)
			0, // instructionLength = 0
		}
		// bboxBitmap (4 bytes, bit 0 set) + inverted bbox (xMin=100 > xMax=50)
		bboxStream := []byte{
			0x80, 0, 0, 0,
			0, 100, 0, 0, 0, 50, 0, 100,
		}
		streams := [][]byte{nContour, nPoints, flags, glyphStream, nil, bboxStream, nil}
		for _, s := range streams {
			appendUint32(&transformed, uint32(len(s)))
		}
		for _, s := range streams {
			transformed.Write(s)
		}
		if _, _, err := reconstructWOFF2GlyfLoca(transformed.Bytes(), 4); err == nil {
			t.Fatal("expected inverted explicit bbox to be rejected")
		}
	})

	t.Run("truncated_triplet_stream_rejected", func(t *testing.T) {
		var transformed bytes.Buffer
		appendUint16(&transformed, 0)
		appendUint16(&transformed, 0)
		appendUint16(&transformed, 1)
		appendUint16(&transformed, 0)

		nContour := []byte{0x00, 0x01}
		nPoints := []byte{1}
		flags := []byte{127}         // requires 4 bytes in glyphStream
		glyphStream := []byte{0, 10} // truncated!
		bboxStream := []byte{0, 0, 0, 0}
		streams := [][]byte{nContour, nPoints, flags, glyphStream, nil, bboxStream, nil}
		for _, s := range streams {
			appendUint32(&transformed, uint32(len(s)))
		}
		for _, s := range streams {
			transformed.Write(s)
		}
		if _, _, err := reconstructWOFF2GlyfLoca(transformed.Bytes(), 4); err == nil {
			t.Fatal("expected truncated triplet stream to be rejected")
		}
	})

	t.Run("woff1_high_numTables_no_hang", func(t *testing.T) {
		// Regression: numTables=0x8000 must fail immediately without hanging in searchRange calculation.
		woff := make([]byte, 44)
		binary.BigEndian.PutUint32(woff[0:4], 0x774F4646)
		binary.BigEndian.PutUint32(woff[4:8], 0x00010000)
		binary.BigEndian.PutUint32(woff[8:12], 44)
		binary.BigEndian.PutUint16(woff[12:14], 0x8000)
		binary.BigEndian.PutUint32(woff[16:20], 1024)
		if _, err := DecodeWOFF(core.NewMemoryStream(woff)); err == nil {
			t.Fatal("expected truncated WOFF1 with numTables=0x8000 to fail")
		}
	})
}
