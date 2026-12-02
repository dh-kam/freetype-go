package fuzz

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"testing"

	"github.com/andybalholm/brotli"
	"github.com/dh-kam/freetype-go/core"
	"github.com/dh-kam/freetype-go/helper"
)

const maxDecodedFuzzFontSize = 64 << 20

func FuzzDecodeWOFFWrappedStreams(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte("not a wrapped font"))
	f.Add(minimalWOFFFuzzSeed())
	f.Add(minimalWOFFCompressedTableSeed())
	f.Add(minimalWOFF2FuzzSeed())
	f.Add(minimalWOFF2TransformedGlyfSeed())
	f.Add(minimalWOFF2CollectionSeed())
	f.Add(truncatedWOFF2CustomTagSeed())

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1<<20 {
			t.Skip("keeping WOFF fuzz smoke inputs bounded")
		}

		out, err := helper.DecodeWOFFIfNeeded(core.NewMemoryStream(data))
		if err != nil {
			return
		}
		if out == nil {
			t.Fatal("DecodeWOFFIfNeeded returned nil stream without error")
		}
		if out.Size() > maxDecodedFuzzFontSize {
			t.Fatalf("decoded stream too large: %d", out.Size())
		}
	})
}

func minimalWOFFFuzzSeed() []byte {
	data := make([]byte, 44)
	binary.BigEndian.PutUint32(data[0:4], 0x774f4646) // wOFF
	binary.BigEndian.PutUint32(data[4:8], 0x00010000)
	binary.BigEndian.PutUint32(data[8:12], uint32(len(data)))
	binary.BigEndian.PutUint16(data[12:14], 0)
	binary.BigEndian.PutUint32(data[16:20], 12)
	return data
}

func minimalWOFFCompressedTableSeed() []byte {
	orig := bytes.Repeat([]byte("head-payload-0123"), 4)
	var zbuf bytes.Buffer
	zw := zlib.NewWriter(&zbuf)
	_, _ = zw.Write(orig)
	_ = zw.Close()
	comp := zbuf.Bytes()
	padded := (len(comp) + 3) &^ 3
	total := 44 + 20 + padded

	out := make([]byte, total)
	binary.BigEndian.PutUint32(out[0:4], 0x774f4646)
	binary.BigEndian.PutUint32(out[4:8], 0x00010000)
	binary.BigEndian.PutUint32(out[8:12], uint32(total))
	binary.BigEndian.PutUint16(out[12:14], 1)
	binary.BigEndian.PutUint32(out[16:20], uint32(12+16+len(orig)))
	copy(out[44:48], "test")
	binary.BigEndian.PutUint32(out[48:52], 64)
	binary.BigEndian.PutUint32(out[52:56], uint32(len(comp)))
	binary.BigEndian.PutUint32(out[56:60], uint32(len(orig)))
	copy(out[64:], comp)
	return out
}

func minimalWOFF2FuzzSeed() []byte {
	data := make([]byte, 48)
	binary.BigEndian.PutUint32(data[0:4], 0x774f4632) // wOF2
	binary.BigEndian.PutUint32(data[4:8], 0x00010000)
	binary.BigEndian.PutUint32(data[8:12], uint32(len(data)))
	binary.BigEndian.PutUint16(data[12:14], 0)
	binary.BigEndian.PutUint32(data[16:20], 12)
	binary.BigEndian.PutUint32(data[20:24], 0)
	return data
}

func minimalWOFF2TransformedGlyfSeed() []byte {
	// Transformed 0-glyph glyf + loca seed.
	transformed := make([]byte, 36)
	var comp bytes.Buffer
	bw := brotli.NewWriter(&comp)
	_, _ = bw.Write(transformed)
	_ = bw.Close()

	dir := []byte{
		10, 0, byte(len(transformed)), // glyf: origLen=0, transformLen=36
		11, 2, 0, // loca: origLen=2, transformLen=0
	}
	total := 48 + len(dir) + comp.Len()
	pad := ((total + 3) &^ 3) - total
	total += pad

	out := make([]byte, 48, total)
	binary.BigEndian.PutUint32(out[0:4], 0x774f4632)
	binary.BigEndian.PutUint32(out[4:8], 0x00010000)
	binary.BigEndian.PutUint32(out[8:12], uint32(total))
	binary.BigEndian.PutUint16(out[12:14], 2)
	binary.BigEndian.PutUint32(out[16:20], 48)
	binary.BigEndian.PutUint32(out[20:24], uint32(comp.Len()))
	out = append(out, dir...)
	out = append(out, comp.Bytes()...)
	out = append(out, make([]byte, pad)...)
	return out
}

func minimalWOFF2CollectionSeed() []byte {
	raw := []byte("name")
	var comp bytes.Buffer
	bw := brotli.NewWriter(&comp)
	_, _ = bw.Write(raw)
	_ = bw.Close()

	var dir bytes.Buffer
	dir.Write([]byte{5, 4})                        // name table, len 4
	dir.Write([]byte{0x00, 0x01, 0x00, 0x00})      // TTC v1.0
	dir.WriteByte(1)                               // 1 font
	dir.WriteByte(1)                               // 1 table
	dir.Write([]byte{0x00, 0x01, 0x00, 0x00})      // flavor
	dir.WriteByte(0)                               // table index 0
	total := 48 + dir.Len() + comp.Len()
	pad := ((total + 3) &^ 3) - total
	total += pad

	out := make([]byte, 48, total)
	binary.BigEndian.PutUint32(out[0:4], 0x774f4632)
	binary.BigEndian.PutUint32(out[4:8], 0x74746366) // ttcf
	binary.BigEndian.PutUint32(out[8:12], uint32(total))
	binary.BigEndian.PutUint16(out[12:14], 1)
	binary.BigEndian.PutUint32(out[16:20], 64)
	binary.BigEndian.PutUint32(out[20:24], uint32(comp.Len()))
	out = append(out, dir.Bytes()...)
	out = append(out, comp.Bytes()...)
	out = append(out, make([]byte, pad)...)
	return out
}

func truncatedWOFF2CustomTagSeed() []byte {
	out := make([]byte, 51)
	binary.BigEndian.PutUint32(out[0:4], 0x774f4632)
	binary.BigEndian.PutUint32(out[4:8], 0x00010000)
	binary.BigEndian.PutUint32(out[8:12], 51)
	binary.BigEndian.PutUint16(out[12:14], 1)
	binary.BigEndian.PutUint32(out[16:20], 28)
	out[48] = 0x3f
	out[49] = 'A'
	out[50] = 'B'
	return out
}
