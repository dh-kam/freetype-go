package sfnt

import (
	"encoding/binary"
	"sync"
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

func buildAdversarialTTF(glyphInstr []byte) []byte {
	data := make([]byte, 700)
	binary.BigEndian.PutUint32(data[0:4], 0x00010000)
	binary.BigEndian.PutUint16(data[4:6], 6) // glyf, head, hhea, hmtx, loca, maxp

	// glyf at 200..300
	copy(data[12:16], "glyf")
	binary.BigEndian.PutUint32(data[20:24], 200)
	binary.BigEndian.PutUint32(data[24:28], 100)
	// head at 300..354
	copy(data[28:32], "head")
	binary.BigEndian.PutUint32(data[36:40], 300)
	binary.BigEndian.PutUint32(data[40:44], 54)
	// hhea at 360..396
	copy(data[44:48], "hhea")
	binary.BigEndian.PutUint32(data[52:56], 360)
	binary.BigEndian.PutUint32(data[56:60], 36)
	// hmtx at 400..408
	copy(data[60:64], "hmtx")
	binary.BigEndian.PutUint32(data[68:72], 400)
	binary.BigEndian.PutUint32(data[72:76], 8)
	// loca at 420..440
	copy(data[76:80], "loca")
	binary.BigEndian.PutUint32(data[84:88], 420)
	binary.BigEndian.PutUint32(data[88:92], 20)
	// maxp at 500..506
	copy(data[92:96], "maxp")
	binary.BigEndian.PutUint32(data[100:104], 500)
	binary.BigEndian.PutUint32(data[104:108], 6)

	// head: unitsPerEm = 1000, indexToLocFormat = 0
	binary.BigEndian.PutUint16(data[300+18:300+20], 1000)
	binary.BigEndian.PutUint16(data[300+50:300+52], 0)

	// hhea: numberOfHMetrics = 2
	binary.BigEndian.PutUint16(data[360+34:360+36], 2)

	// hmtx: advance=500, lsb=0 for glyphs 0 & 1
	binary.BigEndian.PutUint16(data[400:402], 500)
	binary.BigEndian.PutUint16(data[404:406], 500)

	// maxp: numGlyphs = 2
	binary.BigEndian.PutUint16(data[500+4:500+6], 2)

	// loca: glyph 0 empty (0..0), glyph 1 at 10..80
	binary.BigEndian.PutUint16(data[420:422], 0)
	binary.BigEndian.PutUint16(data[422:424], 5)
	binary.BigEndian.PutUint16(data[424:426], 40)

	g := 200 + 10
	binary.BigEndian.PutUint16(data[g:g+2], 1)
	binary.BigEndian.PutUint16(data[g+6:g+8], 100)
	binary.BigEndian.PutUint16(data[g+8:g+10], 100)
	binary.BigEndian.PutUint16(data[g+10:g+12], 2)
	binary.BigEndian.PutUint16(data[g+12:g+14], uint16(len(glyphInstr)))
	pos := g + 14
	copy(data[pos:], glyphInstr)
	pos += len(glyphInstr)
	data[pos] = 0x37
	data[pos+1] = 0x25
	data[pos+2] = 0x17
	data[pos+3] = 10
	data[pos+4] = 5
	data[pos+5] = 20
	data[pos+6] = 30
	data[pos+7] = 10
	data[pos+8] = 15
	return data
}

func TestFaceGetTable_RejectsForgedHugeTableLength(t *testing.T) {
	data := buildAdversarialTTF(nil)
	loader := NewLoader(core.NewSystem())
	loaded, err := loader.LoadFace(&mockStream{data: data})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	face := loaded.(*Face)
	fakeTag := binary.BigEndian.Uint32([]byte("FAKE"))
	face.tables[fakeTag] = Table{Tag: fakeTag, Offset: 100, Length: 0xFFFFFFFF}

	if _, err := face.GetTable("FAKE"); err == nil {
		t.Fatal("expected GetTable to reject forged 4GB table length")
	}
}

func TestFaceLoadGlyph_LoadPedanticPropagatesTrueTypeVMError(t *testing.T) {
	// POP (0x21) on empty VM stack causes stack underflow.
	data := buildAdversarialTTF([]byte{0x21})
	loader := NewLoader(core.NewSystem())
	face, err := loader.LoadFace(&mockStream{data: data})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	if err := face.SetPixelSizes(16, 16); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}

	// Non-pedantic mode falls back to unhinted outline without failing.
	if _, err := face.LoadGlyph(1, api.LoadDefault); err != nil {
		t.Fatalf("LoadDefault unexpectedly failed on bad hint: %v", err)
	}

	// LoadPedantic must propagate the VM error.
	if _, err := face.LoadGlyph(1, api.LoadPedantic); err == nil {
		t.Fatal("expected LoadPedantic to return error on malformed glyph instructions")
	}
}

func TestFace_ConcurrentOperationsSafe(t *testing.T) {
	data := buildAdversarialTTF(nil)
	loader := NewLoader(core.NewSystem())
	face, err := loader.LoadFace(&mockStream{data: data})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}
	if err := face.SetPixelSizes(24, 24); err != nil {
		t.Fatalf("SetPixelSizes failed: %v", err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for g := 0; g < 12; g++ {
		wg.Add(1)
		px := 12 + (g%4)*4
		go func(size int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				if err := face.SetPixelSizes(size, size); err != nil {
					errs <- err
					return
				}
				if _, err := face.LoadGlyph(1, api.LoadDefault); err != nil {
					errs <- err
					return
				}
				if _, _, err := face.GetGlyphMetrics(1); err != nil {
					errs <- err
					return
				}
				_, _ = face.Shape("AB")
			}
		}(px)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Face error: %v", err)
	}
}
