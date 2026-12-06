package helper

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"encoding/binary"
	"testing"

	"github.com/dh-kam/freetype-go/core"
)

func fuzzGzipSeed() []byte {
	var b bytes.Buffer
	gw := gzip.NewWriter(&b)
	_, _ = gw.Write([]byte("freetype-go gzip stream seed"))
	_ = gw.Close()
	return b.Bytes()
}

func fuzzZlibSeed() []byte {
	var b bytes.Buffer
	zw := zlib.NewWriter(&b)
	_, _ = zw.Write([]byte("freetype-go zlib stream seed"))
	_ = zw.Close()
	return b.Bytes()
}

func fuzzMinimalDFONT() []byte {
	// Resource fork header: dataOffset=256, mapOffset=272, dataLen=16, mapLen=38.
	buf := make([]byte, 320)
	binary.BigEndian.PutUint32(buf[0:4], 256)
	binary.BigEndian.PutUint32(buf[4:8], 272)
	binary.BigEndian.PutUint32(buf[8:12], 16)
	binary.BigEndian.PutUint32(buf[12:16], 38)
	// Data entry at 256: length=4 + "true"
	binary.BigEndian.PutUint32(buf[256:260], 4)
	copy(buf[260:264], "true")
	// Map at 272: typeListOffset=28
	binary.BigEndian.PutUint16(buf[272+24:272+26], 28)
	// Type list at 300: countMinus1=0, tag="sfnt", countMinus1=0, refListOffset=10
	binary.BigEndian.PutUint16(buf[300:302], 0)
	copy(buf[302:306], "sfnt")
	binary.BigEndian.PutUint16(buf[306:308], 0)
	binary.BigEndian.PutUint16(buf[308:310], 10)
	return buf
}

func fuzzMinimalWindowsNE() []byte {
	buf := make([]byte, 128)
	buf[0], buf[1] = 'M', 'Z'
	binary.LittleEndian.PutUint32(buf[60:64], 64)
	buf[64], buf[65] = 'N', 'E'
	binary.LittleEndian.PutUint16(buf[64+36:64+38], 32)
	return buf
}

func FuzzExtractContainersAndStreams(f *testing.F) {
	f.Add([]byte{})
	f.Add(fuzzGzipSeed())
	f.Add(fuzzZlibSeed())
	f.Add([]byte("BZh91AY&SY"))
	f.Add(fuzzMinimalDFONT())
	f.Add(fuzzMinimalWindowsNE())

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 256<<10 {
			t.Skip("keeping helper container fuzz input bounded")
		}

		if streams, err := ExtractMacDFONT(core.NewMemoryStream(data)); err == nil {
			for i, s := range streams {
				if i >= 4 || s == nil {
					break
				}
				var hdr [16]byte
				_, _ = s.ReadAt(hdr[:], 0)
			}
		}

		if streams, err := ExtractWindowsFNT(core.NewMemoryStream(data)); err == nil {
			for i, s := range streams {
				if i >= 4 || s == nil {
					break
				}
				var hdr [16]byte
				_, _ = s.ReadAt(hdr[:], 0)
			}
		}

		for _, openFn := range []func(s *core.MemoryStream) (int64, error){
			func(s *core.MemoryStream) (int64, error) {
				out, err := NewGzipStream(s)
				if err != nil || out == nil {
					return 0, err
				}
				return out.Size(), nil
			},
			func(s *core.MemoryStream) (int64, error) {
				out, err := NewZlibStream(s)
				if err != nil || out == nil {
					return 0, err
				}
				return out.Size(), nil
			},
			func(s *core.MemoryStream) (int64, error) {
				out, err := NewBzip2Stream(s)
				if err != nil || out == nil {
					return 0, err
				}
				return out.Size(), nil
			},
		} {
			sz, err := openFn(core.NewMemoryStream(data))
			if err == nil && sz > 64<<20 {
				t.Fatalf("decompressed stream exceeded safety bound: %d", sz)
			}
		}
	})
}
