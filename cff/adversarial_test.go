package cff

import (
	"bytes"
	"encoding/binary"
	"strings"
	"sync"
	"testing"

	"github.com/dh-kam/freetype-go/core"
)

func TestDecodeCharString_BlocksSubroutineBomb(t *testing.T) {
	// 10 local subroutines (bias = 107 for count < 1240).
	// Each subroutine i (0..8) calls subroutine i+1 eight times (8^9 > 134,000,000 calls),
	// staying within the 10-level recursion limit while attempting exponential CPU blowup.
	subrs := make([][]byte, 10)
	for i := 0; i < 9; i++ {
		var body []byte
		target := csNumber((i + 1) - 107)
		for k := 0; k < 8; k++ {
			body = append(body, target, 10) // callsubr
		}
		body = append(body, 11) // return
		subrs[i] = body
	}
	subrs[9] = []byte{csNumber(1), csNumber(1), 21, 11} // rmoveto, return

	localSubrs := testIndex(subrs...)
	topLevel := []byte{csNumber(0 - 107), 10, 14} // callsubr 0, endchar

	_, err := DecodeCharString(topLevel, nil, localSubrs, nil)
	if err == nil {
		t.Fatal("expected subroutine bomb to exceed instruction budget, got nil error")
	}
	if !strings.Contains(err.Error(), "budget") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestParseDict_BlendSignedIntOverflowRejected(t *testing.T) {
	// Push n = 4611686018427387904 (1<<62, exact float64) via BCD float so n + n*k wraps negative in int64!
	// BCD encoding for "4611686018427387904":
	bcd := []byte{
		30, // real number (BCD)
		0x46, 0x11, 0x68, 0x60, 0x18, 0x42, 0x73, 0x87, 0x90, 0x4f,
		23, // blend
		10, // StdHW
	}
	vs := &VariationStore{
		ItemVariationRegionCounts: []uint16{1},
	}

	if _, err := parseDict(bcd, vs, nil); err == nil {
		t.Fatal("expected parseDict blend with signed-int-overflowing n to fail")
	}

	// Also reject n = 0
	zeroBlend := []byte{139, 23, 10} // 0 blend StdHW
	if _, err := parseDict(zeroBlend, vs, nil); err == nil {
		t.Fatal("expected parseDict blend with n=0 to fail")
	}
}

func TestDecodeCharString_BlendSignedIntOverflowRejected(t *testing.T) {
	// Construct a charstring that computes n = 1<<62 (exact float64) using mul, then invokes blend (16)
	// with k = 1 region so n + n*k overflows signed int64 to MinInt64!
	// Push 32768 (1<<15), square it twice -> 1<<60, multiply by 4 -> 1<<62.
	var cs []byte
	pushFixed16 := func(v int16) {
		cs = append(cs, 255, byte(uint16(v)>>8), byte(v), 0, 0)
	}
	pushFixed16(1 << 14)    // 16384
	cs = append(cs, 12, 27) // dup -> 16384, 16384
	cs = append(cs, 12, 24) // mul -> 1<<28
	cs = append(cs, 12, 27) // dup -> 1<<28, 1<<28
	cs = append(cs, 12, 24) // mul -> 1<<56
	pushFixed16(64)         // 1<<6
	cs = append(cs, 12, 24) // mul -> 1<<62
	cs = append(cs, 16, 14) // blend, endchar

	if _, err := DecodeCharString(cs, nil, nil, []float64{1.0}); err == nil {
		t.Fatal("expected DecodeCharString blend with signed-int-overflowing n to fail")
	}

	// Also reject n = 0
	if _, err := DecodeCharString([]byte{139, 16, 14}, nil, nil, []float64{1.0}); err == nil {
		t.Fatal("expected DecodeCharString blend with n=0 to fail")
	}
}

func TestParseItemVariationStore_Adversarial(t *testing.T) {
	t.Run("uint32_high_bit_region_offset", func(t *testing.T) {
		var buf [12]byte
		binary.BigEndian.PutUint16(buf[0:2], 1)
		binary.BigEndian.PutUint32(buf[2:6], 0x80000000)
		binary.BigEndian.PutUint16(buf[6:8], 0)
		vs := &VariationStore{Data: buf[:]}
		if err := parseItemVariationStore(vs); err == nil {
			t.Fatal("expected error for out-of-bounds high-bit regionListOffset")
		}
	})

	t.Run("uint32_high_bit_item_offset", func(t *testing.T) {
		var buf [16]byte
		binary.BigEndian.PutUint16(buf[0:2], 1)
		binary.BigEndian.PutUint32(buf[2:6], 12) // region list at 12
		binary.BigEndian.PutUint16(buf[6:8], 1)  // 1 item data
		binary.BigEndian.PutUint32(buf[8:12], 0xFFFFFFFF)
		// region list: axisCount=0, regionCount=0
		vs := &VariationStore{Data: buf[:]}
		if err := parseItemVariationStore(vs); err == nil {
			t.Fatal("expected error for out-of-bounds high-bit itemOffset")
		}
	})

	t.Run("zero_axis_and_zero_region_index_skip_allocations", func(t *testing.T) {
		// RegionList: axisCount=0, regionCount=1000
		// ItemVariationData: itemCount=50000, wordDeltaCount=0, regionIndexCount=0
		var buf [22]byte
		binary.BigEndian.PutUint16(buf[0:2], 1)
		binary.BigEndian.PutUint32(buf[2:6], 12) // regionListOffset
		binary.BigEndian.PutUint16(buf[6:8], 1)  // itemVariationDataCount
		binary.BigEndian.PutUint32(buf[8:12], 16)
		// RegionList at 12:
		binary.BigEndian.PutUint16(buf[12:14], 0)    // axisCount
		binary.BigEndian.PutUint16(buf[14:16], 1000) // regionCount
		// ItemVariationData at 16:
		binary.BigEndian.PutUint16(buf[16:18], 50000) // itemCount
		binary.BigEndian.PutUint16(buf[18:20], 0)     // wordDeltaCount
		binary.BigEndian.PutUint16(buf[20:22], 0)     // regionIndexCount
		vs := &VariationStore{Data: buf[:]}
		if err := parseItemVariationStore(vs); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if vs.Regions != nil {
			t.Fatalf("expected nil Regions when axisCount == 0, got len=%d", len(vs.Regions))
		}
		if vs.ItemVariationData[0].DeltaSets != nil {
			t.Fatalf("expected nil DeltaSets when regionIndexCount == 0, got len=%d", len(vs.ItemVariationData[0].DeltaSets))
		}
	})

	t.Run("duplicate_item_offsets_deduplicated", func(t *testing.T) {
		const dupCount = 200
		regionOff := 8 + dupCount*4
		itemOff := regionOff + 4 + 6 // 1 axis, 1 region
		buf := make([]byte, itemOff+6+2+10)
		binary.BigEndian.PutUint16(buf[0:2], 1)
		binary.BigEndian.PutUint32(buf[2:6], uint32(regionOff))
		binary.BigEndian.PutUint16(buf[6:8], dupCount)
		for i := 0; i < dupCount; i++ {
			binary.BigEndian.PutUint32(buf[8+i*4:12+i*4], uint32(itemOff))
		}
		// RegionList: 1 axis, 1 region
		binary.BigEndian.PutUint16(buf[regionOff:regionOff+2], 1)
		binary.BigEndian.PutUint16(buf[regionOff+2:regionOff+4], 1)
		binary.BigEndian.PutUint16(buf[regionOff+6:regionOff+8], 0x4000) // peak=1.0
		binary.BigEndian.PutUint16(buf[regionOff+8:regionOff+10], 0x4000)
		// ItemVariationData: 10 items, 0 word deltas, 1 region index (0)
		binary.BigEndian.PutUint16(buf[itemOff:itemOff+2], 10)
		binary.BigEndian.PutUint16(buf[itemOff+2:itemOff+4], 0)
		binary.BigEndian.PutUint16(buf[itemOff+4:itemOff+6], 1)
		binary.BigEndian.PutUint16(buf[itemOff+6:itemOff+8], 0)

		vs := &VariationStore{Data: buf}
		if err := parseItemVariationStore(vs); err != nil {
			t.Fatalf("parseItemVariationStore failed: %v", err)
		}
		if &vs.ItemVariationData[0].DeltaSets[0][0] != &vs.ItemVariationData[dupCount-1].DeltaSets[0][0] {
			t.Fatal("expected duplicate itemOffset entries to share parsed DeltaSets backing storage")
		}
	})

	t.Run("cumulative_entry_budget_enforced", func(t *testing.T) {
		// 20 unique ItemVariationData blocks each with itemCount=60000, regionIndexCount=0 -> 1,200,020 > 1<<20
		const numUnique = 20
		regionOff := 8 + numUnique*4
		firstItemOff := regionOff + 4
		buf := make([]byte, firstItemOff+numUnique*6)
		binary.BigEndian.PutUint16(buf[0:2], 1)
		binary.BigEndian.PutUint32(buf[2:6], uint32(regionOff))
		binary.BigEndian.PutUint16(buf[6:8], numUnique)
		for i := 0; i < numUnique; i++ {
			off := firstItemOff + i*6
			binary.BigEndian.PutUint32(buf[8+i*4:12+i*4], uint32(off))
			binary.BigEndian.PutUint16(buf[off:off+2], 60000)
			binary.BigEndian.PutUint16(buf[off+2:off+4], 0)
			binary.BigEndian.PutUint16(buf[off+4:off+6], 0)
		}
		vs := &VariationStore{Data: buf}
		if err := parseItemVariationStore(vs); err == nil {
			t.Fatal("expected cumulative entry budget error")
		}
	})
}

func TestCFF_FDArrayDedupAndCap(t *testing.T) {
	// Build a minimal CFF1 stream with FDArray exceeding maxCFFFDArrayCount.
	makeCIDFont := func(fdCount int) []byte {
		var out bytes.Buffer
		// Header: 1.0, hdrSize=4, offSize=4
		out.Write([]byte{1, 0, 4, 4})
		// Name INDEX: 1 entry "T"
		out.Write(encodeTestIndex([][]byte{[]byte("T")}))

		// Build Top DICT placeholder, then rebuild with real offsets.
		charStrings := encodeTestIndex([][]byte{{14}}) // .notdef: endchar
		privateBytes := dictEntry(10, 50)              // StdHW=50

		build := func(csOff, fdArrOff, fdSelOff, privOff int) []byte {
			var b bytes.Buffer
			b.Write([]byte{1, 0, 4, 4})
			b.Write(encodeTestIndex([][]byte{[]byte("T")}))
			var topDict []byte
			topDict = append(topDict, dictEntry(opCharStrings, csOff)...)
			topDict = append(topDict, dictEntry(opFDArray, fdArrOff)...)
			if fdCount > 1 {
				topDict = append(topDict, dictEntry(opFDSelect, fdSelOff)...)
			}
			b.Write(encodeTestIndex([][]byte{topDict}))
			b.Write(encodeTestIndex(nil)) // String INDEX
			b.Write(encodeTestIndex(nil)) // Global Subr INDEX

			for b.Len() < csOff {
				b.WriteByte(0)
			}
			b.Write(charStrings)
			for b.Len() < privOff {
				b.WriteByte(0)
			}
			b.Write(privateBytes)
			for b.Len() < fdArrOff {
				b.WriteByte(0)
			}
			// FDArray: fdCount entries all pointing to the same Private DICT.
			fdEntry := append(dictIntBytes(len(privateBytes)), dictIntBytes(privOff)...)
			fdEntry = append(fdEntry, opPrivate)
			fds := make([][]byte, fdCount)
			for i := range fds {
				fds[i] = fdEntry
			}
			b.Write(encodeTestIndex(fds))
			if fdCount > 1 {
				for b.Len() < fdSelOff {
					b.WriteByte(0)
				}
				// Format 0 FDSelect for 1 glyph -> FD 0
				b.Write([]byte{0, 0})
			}
			return b.Bytes()
		}

		// Estimate generous offsets
		csOff := 100
		privOff := 150
		fdArrOff := 200
		fdSelOff := fdArrOff + 2 + 1 + (fdCount+1)*4 + fdCount*16 + 64
		return build(csOff, fdArrOff, fdSelOff, privOff)
	}

	// Over cap -> must fail
	tooMany := makeCIDFont(maxCFFFDArrayCount + 1)
	if _, err := ParseCFF(core.NewMemoryStream(tooMany), 0); err == nil {
		t.Fatal("expected FDArray exceeding maxCFFFDArrayCount to fail")
	}

	// Within cap with shared Private DICT -> succeeds and deduplicates PrivateDict maps
	shared := makeCIDFont(16)
	face, err := ParseCFF(core.NewMemoryStream(shared), 0)
	if err != nil {
		t.Fatalf("ParseCFF failed: %v", err)
	}
	if len(face.FontDicts) != 16 {
		t.Fatalf("FontDicts = %d, want 16", len(face.FontDicts))
	}
	if face.FontDicts[0].PrivateDict.Dict[10][0] != 50 || face.FontDicts[15].PrivateDict.Dict[10][0] != 50 {
		t.Fatal("expected deduplicated Private DICT values across FontDicts")
	}
}

func encodeTestIndex(items [][]byte) []byte {
	var b bytes.Buffer
	var hdr [2]byte
	binary.BigEndian.PutUint16(hdr[:], uint16(len(items)))
	b.Write(hdr[:])
	if len(items) == 0 {
		return b.Bytes()
	}
	b.WriteByte(4) // offSize=4
	off := uint32(1)
	var o4 [4]byte
	for _, it := range items {
		binary.BigEndian.PutUint32(o4[:], off)
		b.Write(o4[:])
		off += uint32(len(it))
	}
	binary.BigEndian.PutUint32(o4[:], off)
	b.Write(o4[:])
	for _, it := range items {
		b.Write(it)
	}
	return b.Bytes()
}

func dictIntBytes(v int) []byte {
	var b [5]byte
	b[0] = 29
	binary.BigEndian.PutUint32(b[1:5], uint32(int32(v)))
	return b[:]
}

func TestCFF_VariationStateConcurrency(t *testing.T) {
	vs := &VariationStore{
		AxisCount:   1,
		RegionCount: 1,
		Regions: []VariationRegion{
			{Axes: []VariationRegionAxis{{Start: 0, Peak: 1, End: 1}}},
		},
		ItemVariationData: []ItemVariationData{
			{RegionIndexes: []uint16{0}},
		},
		ItemVariationRegionCounts: []uint16{1},
	}
	// Private DICT: 50 10 1 blend StdHW(10)
	rawPriv := []byte{csNumber(50), csNumber(10), csNumber(1), 23, 10}
	// CFF2 charstring: rmoveto(10+20*coord, 0), rlineto(10, 10)
	cs := []byte{csNumber(10), csNumber(20), csNumber(1), 16, csNumber(0), 21, csNumber(10), csNumber(10), 5}
	face := &CFF{
		Major:            2,
		CharStringsIndex: *testIndex(cs),
		VariationStore:   vs,
		FontDicts: []FontDict{
			{PrivateDict: PrivateDict{rawData: rawPriv}},
			{PrivateDict: PrivateDict{rawData: rawPriv}},
		},
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				coord := float64((i+id)%10) / 10.0
				face.SetVariationCoordinates([]float64{coord})
				_ = face.VariationCoordinates()
				if _, err := face.LoadGlyphOutline(0); err != nil {
					t.Errorf("LoadGlyphOutline failed: %v", err)
					return
				}
				if _, err := face.LoadGlyphOutlineAt(0, []float64{coord}); err != nil {
					t.Errorf("LoadGlyphOutlineAt failed: %v", err)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestCFF_CustomCharsetZeroCopyStringPool(t *testing.T) {
	bigName := bytes.Repeat([]byte("A"), 8192)
	strIdx := testIndex(bigName)
	face := &CFF{
		StringIndex: *strIdx,
	}
	face.initStringPool()

	// Format 0 custom charset referencing SID 391 (first custom string) 1000 times
	const glyphs = 1001
	charsetData := make([]byte, 1+(glyphs-1)*2)
	charsetData[0] = 0 // format 0
	for i := 0; i < glyphs-1; i++ {
		binary.BigEndian.PutUint16(charsetData[1+i*2:3+i*2], 391)
	}

	cs, err := face.parseCFFCustomCharset(core.NewMemoryStream(charsetData), 0, glyphs, false)
	if err != nil {
		t.Fatalf("parseCFFCustomCharset failed: %v", err)
	}
	if len(cs) != glyphs || cs[1] != string(bigName) || cs[glyphs-1] != string(bigName) {
		t.Fatal("unexpected decoded charset names")
	}
}

func TestDecodeCharString_HintAndPointLimits(t *testing.T) {
	t.Run("exceeds_96_stems", func(t *testing.T) {
		// 97 stems via repeated hstem calls (40 + 40 + 17 = 97 > 96)
		var cs []byte
		addStems := func(n int) {
			for i := 0; i < n; i++ {
				cs = append(cs, csNumber(1), csNumber(1))
			}
			cs = append(cs, 1) // hstem
		}
		addStems(20)
		addStems(20)
		addStems(20)
		addStems(20)
		addStems(17)
		cs = append(cs, 14) // endchar
		if _, err := DecodeCharString(cs, nil, nil, nil); err == nil {
			t.Fatal("expected error for >96 stem hints")
		}
	})

	t.Run("exceeds_hintmask_limit", func(t *testing.T) {
		// 1 stem + 1025 hintmasks
		cs := []byte{csNumber(0), csNumber(10), 1} // hstem
		for i := 0; i <= maxCFFHintMasks; i++ {
			cs = append(cs, 19, 0x80) // hintmask
		}
		cs = append(cs, 14)
		if _, err := DecodeCharString(cs, nil, nil, nil); err == nil {
			t.Fatal("expected error for excessive hintmasks")
		}
	})

	t.Run("exceeds_outline_point_limit", func(t *testing.T) {
		// CFF2 charstring: subr emits 512 points via hlineto (512 numbers + hlineto + return).
		// 129 calls -> 66048 points > 65536 within < 70,000 steps.
		subr := make([]byte, 0, 514)
		for i := 0; i < 512; i++ {
			subr = append(subr, csNumber(1))
		}
		subr = append(subr, 6, 11) // hlineto, return
		localSubrs := testIndex(subr)

		top := []byte{csNumber(0), csNumber(0), 21} // rmoveto
		for i := 0; i < 129; i++ {
			top = append(top, csNumber(0-107), 10) // callsubr 0
		}
		_, err := decodeCharString(top, charStringDecodeOptions{
			localSubrs: localSubrs,
			maxStack:   maxCFF2ArgumentStack,
		})
		if err == nil {
			t.Fatal("expected error when exceeding maxCFFOutlinePoints")
		}
		if !strings.Contains(err.Error(), "point count") {
			t.Fatalf("expected point count error, got: %v", err)
		}
	})
}
