package cff

import (
	"bytes"
	"encoding/binary"
	"io"
	"math"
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

func TestCFF2_ZeroRegionBlendRejectedAndBlendChargesSteps(t *testing.T) {
	t.Run("dict_zero_region_blend_rejected", func(t *testing.T) {
		vs := &VariationStore{
			ItemVariationData:         []ItemVariationData{{RegionIndexes: nil}},
			ItemVariationRegionCounts: []uint16{0},
		}
		// 10 1 blend StdHW
		data := []byte{csNumber(10), csNumber(1), 23, 10}
		if _, err := parseDict(data, vs, nil); err == nil {
			t.Fatal("expected DICT blend with k=0 regions to fail")
		}
	})

	t.Run("charstring_zero_region_blend_rejected", func(t *testing.T) {
		vs := &VariationStore{
			ItemVariationData:         []ItemVariationData{{RegionIndexes: nil}},
			ItemVariationRegionCounts: []uint16{0},
		}
		// 10 1 blend
		cs := []byte{csNumber(10), csNumber(1), 16}
		_, err := decodeCharString(cs, charStringDecodeOptions{
			variationStore: vs,
			maxStack:       maxCFF2ArgumentStack,
		})
		if err == nil {
			t.Fatal("expected charstring blend with k=0 regions to fail")
		}
	})

	t.Run("charstring_blend_charges_steps", func(t *testing.T) {
		// Subr 0 pushes 200 pairs (base + 1 delta) and calls blend(200) -> 400 steps per blend.
		// Calling it 300 times exceeds maxCharStringSteps=100000 well before 100k opcodes.
		subr := make([]byte, 0, 410)
		for i := 0; i < 200; i++ {
			subr = append(subr, csNumber(1), csNumber(1))
		}
		subr = append(subr, 28, 0, 200, 16) // 200 blend (leaves 200 on stack)
		// Drop the 200 values with hmoveto/rmoveto? Just clear via a short drop loop is slow;
		// instead push 100 deltas and blend(100) repeatedly on the existing 200 stack elements!
		// Even simpler: subr pushes 100 deltas + 100 + blend (leaves 100 on stack), repeated with drop.
		var loopSubr []byte
		for i := 0; i < 100; i++ {
			loopSubr = append(loopSubr, csNumber(1))
		}
		loopSubr = append(loopSubr, csNumber(100), 16, 11) // 100 blend, return
		localSubrs := testIndex(loopSubr)

		top := make([]byte, 0, 1200)
		for i := 0; i < 100; i++ {
			top = append(top, csNumber(1))
		}
		// Each callsubr runs 103 opcodes + 200 blend work = 303 steps; 400 calls > 100000 steps.
		for i := 0; i < 400; i++ {
			top = append(top, csNumber(0-107), 10)
		}
		_, err := decodeCharString(top, charStringDecodeOptions{
			localSubrs:  localSubrs,
			blendVector: []float64{0.5},
			maxStack:    maxCFF2ArgumentStack,
		})
		if err == nil || !strings.Contains(err.Error(), "budget") {
			t.Fatalf("expected blend step budget error, got: %v", err)
		}
	})
}

func TestCFF_DictOpBudgetAndOverlappingPrivateDictRejected(t *testing.T) {
	t.Run("dict_op_budget_exceeded", func(t *testing.T) {
		// Each 2-byte entry "139 10" (0 -> op 10) is 2 dict ops; 600000 entries = 1.2M ops > 1M.
		data := bytes.Repeat([]byte{139, 10}, (maxCFFDictOps/2)+100)
		if _, err := ParseDict(data); err == nil {
			t.Fatal("expected ParseDict to fail when exceeding maxCFFDictOps")
		}
	})

	t.Run("overlapping_private_dict_ranges_rejected", func(t *testing.T) {
		// Build a CFF1 CID font where FD 0 points to [privOff, privOff+6) and FD 1 points to [privOff+2, privOff+6).
		privateBytes := []byte{csNumber(50), 10, csNumber(60), 11, csNumber(70), 10}
		charStrings := encodeTestIndex([][]byte{{14}})

		csOff := 100
		privOff := 150
		fdArrOff := 200
		fdSelOff := 320

		var b bytes.Buffer
		b.Write([]byte{1, 0, 4, 4})
		b.Write(encodeTestIndex([][]byte{[]byte("T")}))
		var topDict []byte
		topDict = append(topDict, dictEntry(opCharStrings, csOff)...)
		topDict = append(topDict, dictEntry(opFDArray, fdArrOff)...)
		topDict = append(topDict, dictEntry(opFDSelect, fdSelOff)...)
		b.Write(encodeTestIndex([][]byte{topDict}))
		b.Write(encodeTestIndex(nil))
		b.Write(encodeTestIndex(nil))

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
		fd0 := append(dictIntBytes(len(privateBytes)), dictIntBytes(privOff)...)
		fd0 = append(fd0, opPrivate)
		fd1 := append(dictIntBytes(len(privateBytes)-2), dictIntBytes(privOff+2)...)
		fd1 = append(fd1, opPrivate)
		b.Write(encodeTestIndex([][]byte{fd0, fd1}))
		for b.Len() < fdSelOff {
			b.WriteByte(0)
		}
		b.Write([]byte{0, 0})

		_, err := ParseCFF(core.NewMemoryStream(b.Bytes()), 0)
		if err == nil || !strings.Contains(err.Error(), "overlapping") {
			t.Fatalf("expected overlapping Private DICT error, got: %v", err)
		}
	})

	t.Run("private_dict_charges_parsed_float64_bytes", func(t *testing.T) {
		// 100-byte Private DICT containing 99 operands -> 99*8 + 32 = 824 parsed heap bytes.
		priv := make([]byte, 0, 100)
		for i := 0; i < 99; i++ {
			priv = append(priv, 139)
		}
		priv = append(priv, 6) // BlueValues
		cache := newPrivateDictCache()
		cache.totalBytes = maxCFFPrivateTotalBytes - 200 // room for 100 raw bytes, not 100 + 824 parsed bytes
		_, err := parsePrivateDictCached(core.NewMemoryStream(priv), 0, []float64{float64(len(priv)), 0}, 2, nil, cache)
		if err == nil {
			t.Fatal("expected Private DICT parsed float64 heap bytes to exceed remaining budget")
		}
	})

	t.Run("set_variation_coordinates_respects_dict_op_budget", func(t *testing.T) {
		vs := &VariationStore{
			AxisCount:                 1,
			RegionCount:               1,
			Regions:                   []VariationRegion{{Axes: []VariationRegionAxis{{Start: 0, Peak: 1, End: 1}}}},
			ItemVariationData:         []ItemVariationData{{RegionIndexes: []uint16{0}}},
			ItemVariationRegionCounts: []uint16{1},
		}
		// 200 distinct rawData slices each with 10,000 ops = 2,000,000 ops > maxCFFDictOps.
		fds := make([]FontDict, 200)
		for i := range fds {
			raw := bytes.Repeat([]byte{csNumber(10), 10}, 5000)
			fds[i] = FontDict{PrivateDict: PrivateDict{rawData: raw}}
		}
		face := &CFF{
			Major:          2,
			VariationStore: vs,
			FontDicts:      fds,
		}
		face.SetVariationCoordinates([]float64{0.5})
		// First ~100 FDs parsed, later FDs skipped once budget hits 0.
		if face.FontDicts[0].PrivateDict.Dict == nil {
			t.Fatal("expected initial FontDict to be updated before budget exhaustion")
		}
		if face.FontDicts[len(fds)-1].PrivateDict.Dict != nil {
			t.Fatal("expected trailing FontDict to be skipped after cumulative DICT op budget exhaustion")
		}
	})
}

func TestDecodeCharString_RollInPlaceZeroAllocsAndChargesSteps(t *testing.T) {
	t.Run("functional_positive_and_negative_shifts", func(t *testing.T) {
		c := &charStringContext{stack: []float64{10, 20, 30, 40, 50, 5, 2}}
		if err := c.roll(); err != nil {
			t.Fatalf("roll(5, 2) failed: %v", err)
		}
		want := []float64{40, 50, 10, 20, 30}
		if len(c.stack) != len(want) {
			t.Fatalf("stack = %v, want %v", c.stack, want)
		}
		for i := range want {
			if c.stack[i] != want[i] {
				t.Fatalf("stack = %v, want %v", c.stack, want)
			}
		}

		c2 := &charStringContext{stack: []float64{1, 2, 3, 3, -1}}
		if err := c2.roll(); err != nil {
			t.Fatalf("roll(3, -1) failed: %v", err)
		}
		want2 := []float64{2, 3, 1}
		for i := range want2 {
			if c2.stack[i] != want2[i] {
				t.Fatalf("stack = %v, want %v", c2.stack, want2)
			}
		}
	})

	t.Run("zero_allocations", func(t *testing.T) {
		c := &charStringContext{stack: make([]float64, 0, 64)}
		allocs := testing.AllocsPerRun(50, func() {
			c.steps = 0
			c.stack = append(c.stack[:0], 1, 2, 3, 4, 5, 6, 7, 8, 8, 3)
			if err := c.roll(); err != nil {
				t.Fatalf("roll failed: %v", err)
			}
		})
		if allocs != 0 {
			t.Fatalf("roll allocated %v times per run, want 0", allocs)
		}
	})

	t.Run("charges_steps_against_budget", func(t *testing.T) {
		// Push 400 values, then execute roll(400, 1) 300 times -> 300*400 = 120,000 steps > 100,000.
		subr := []byte{28, 1, 144, csNumber(1), 12, 30, 11} // 400 1 roll return
		localSubrs := testIndex(subr)

		top := make([]byte, 0, 1100)
		for i := 0; i < 400; i++ {
			top = append(top, csNumber(1))
		}
		for i := 0; i < 300; i++ {
			top = append(top, csNumber(0-107), 10)
		}
		_, err := decodeCharString(top, charStringDecodeOptions{
			localSubrs: localSubrs,
			maxStack:   maxCFF2ArgumentStack,
		})
		if err == nil || !strings.Contains(err.Error(), "budget") {
			t.Fatalf("expected roll step budget error, got: %v", err)
		}
	})
}

func TestCFF_OffsetOverflowAndIndexPrematureAllocationPrevented(t *testing.T) {
	t.Run("truncated_index_offsets_rejected_before_alloc", func(t *testing.T) {
		// Count=65535, offSize=4, but stream is only 10 bytes total.
		raw := []byte{0xFF, 0xFF, 4, 0, 0, 0, 1, 0, 0, 0}
		_, _, err := parseIndexWithCountSize(core.NewMemoryStream(raw), 0, 2)
		if err != io.ErrUnexpectedEOF {
			t.Fatalf("parseIndexWithCountSize err = %v, want io.ErrUnexpectedEOF", err)
		}
	})

	t.Run("local_subr_index_max_bytes_rejected_before_data_alloc", func(t *testing.T) {
		// Valid 1-entry INDEX claiming 10000 data bytes, parsed with maxBytes=500.
		idx := encodeTestIndex([][]byte{make([]byte, 10000)})
		_, _, err := parseIndexWithCountSizeMaxBytes(core.NewMemoryStream(idx), 0, 2, 500)
		if err == nil {
			t.Fatal("expected parseIndexWithCountSizeMaxBytes to reject oversized INDEX")
		}
	})

	t.Run("addOffset_overflow_in_dict_derived_offsets", func(t *testing.T) {
		if _, err := addOffset(math.MaxInt64-5, 10); err == nil {
			t.Fatal("expected addOffset overflow error")
		}
		// Non-finite and >=MaxInt64 float64 rejected by dictUint.
		for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -1, float64(math.MaxInt64), 1e20} {
			if _, err := dictUint([]float64{v}, 0, "test"); err == nil {
				t.Fatalf("expected dictUint(%v) to fail", v)
			}
		}
	})
}

func TestVariationStore_AxisAndRegionIndexCaps(t *testing.T) {
	buildStore := func(axisCount, regionCount, regionIndexCount int) []byte {
		const regionOff = 12
		regionBytes := axisCount * regionCount * 6
		itemOff := regionOff + 4 + regionBytes
		itemBytes := 6 + regionIndexCount*2
		buf := make([]byte, itemOff+itemBytes)
		binary.BigEndian.PutUint16(buf[0:2], 1)
		binary.BigEndian.PutUint32(buf[2:6], regionOff)
		binary.BigEndian.PutUint16(buf[6:8], 1)
		binary.BigEndian.PutUint32(buf[8:12], uint32(itemOff))
		binary.BigEndian.PutUint16(buf[regionOff:regionOff+2], uint16(axisCount))
		binary.BigEndian.PutUint16(buf[regionOff+2:regionOff+4], uint16(regionCount))
		binary.BigEndian.PutUint16(buf[itemOff:itemOff+2], 0) // itemCount
		binary.BigEndian.PutUint16(buf[itemOff+2:itemOff+4], 0)
		binary.BigEndian.PutUint16(buf[itemOff+4:itemOff+6], uint16(regionIndexCount))
		return buf
	}

	t.Run("axis_count_over_cap_rejected", func(t *testing.T) {
		vs := &VariationStore{Data: buildStore(int(maxCFFVariationAxes)+1, 1, 1)}
		err := parseItemVariationStore(vs)
		if err == nil || !strings.Contains(err.Error(), "axis count") {
			t.Fatalf("expected axis count cap error, got %v", err)
		}
	})

	t.Run("axis_count_at_cap_accepted", func(t *testing.T) {
		vs := &VariationStore{Data: buildStore(int(maxCFFVariationAxes), 1, 1)}
		if err := parseItemVariationStore(vs); err != nil {
			t.Fatalf("expected axisCount=%d to succeed, got %v", maxCFFVariationAxes, err)
		}
	})

	t.Run("region_index_count_over_cap_rejected", func(t *testing.T) {
		vs := &VariationStore{Data: buildStore(1, 1, int(maxCFFVariationRegionIndexes)+1)}
		err := parseItemVariationStore(vs)
		if err == nil || !strings.Contains(err.Error(), "region index count") {
			t.Fatalf("expected region index count cap error, got %v", err)
		}
	})

	t.Run("region_index_count_at_cap_accepted", func(t *testing.T) {
		vs := &VariationStore{Data: buildStore(1, 1, int(maxCFFVariationRegionIndexes))}
		if err := parseItemVariationStore(vs); err != nil {
			t.Fatalf("expected regionIndexCount=%d to succeed, got %v", maxCFFVariationRegionIndexes, err)
		}
	})
}

func TestVariationStore_BlendVectorDedupCachingAndBudget(t *testing.T) {
	makeRegion := func(axisCount int, peak float64) VariationRegion {
		axes := make([]VariationRegionAxis, axisCount)
		for i := range axes {
			axes[i] = VariationRegionAxis{Start: 0, Peak: peak, End: 1}
		}
		return VariationRegion{Axes: axes}
	}

	t.Run("direct_blend_vector_deduplicates_duplicate_regions", func(t *testing.T) {
		const dupRegions = 512
		idxs := make([]uint16, dupRegions)
		for i := range idxs {
			idxs[i] = uint16(i % 2)
		}
		vs := &VariationStore{
			AxisCount:   256,
			RegionCount: 2,
			Regions: []VariationRegion{
				makeRegion(256, 1.0),
				makeRegion(256, 0.5),
			},
			ItemVariationData:         []ItemVariationData{{RegionIndexes: idxs}},
			ItemVariationRegionCounts: []uint16{dupRegions},
		}
		coords := make([]float64, 256)
		for i := range coords {
			coords[i] = 1.0
		}
		vec, ok := vs.BlendVector(0, coords)
		if !ok || len(vec) != dupRegions {
			t.Fatalf("BlendVector = (len=%d, ok=%v), want (%d, true)", len(vec), ok, dupRegions)
		}
		for i, v := range vec {
			want := 1.0
			if i%2 == 1 {
				want = 0.0
			}
			if v != want {
				t.Fatalf("vec[%d] = %v, want %v", i, v, want)
			}
		}
	})

	t.Run("blend_vector_cache_dedups_regions_and_aliased_slices", func(t *testing.T) {
		sharedIdxs := []uint16{0, 0, 1, 1}
		distinctIdxs := []uint16{1, 0, 1, 0}
		vs := &VariationStore{
			AxisCount:   100,
			RegionCount: 2,
			Regions: []VariationRegion{
				makeRegion(100, 1.0),
				makeRegion(100, 0.5),
			},
			ItemVariationData: []ItemVariationData{
				{RegionIndexes: sharedIdxs},
				{RegionIndexes: sharedIdxs}, // aliased backing slice (as from parsedCache)
				{RegionIndexes: distinctIdxs},
			},
			ItemVariationRegionCounts: []uint16{4, 4, 4},
		}
		coords := make([]float64, 100)
		for i := range coords {
			coords[i] = 1.0
		}
		bc := newBlendVectorCache(vs, coords)
		charged := 0
		charge := func(n int) error {
			charged += n
			return nil
		}

		v0, err := bc.blendVector(0, charge)
		if err != nil {
			t.Fatalf("blendVector(0) failed: %v", err)
		}
		// 4 (vector assembly) + 100 (region 0) + 100 (region 1) = 204 (duplicates skipped).
		if charged != 204 {
			t.Fatalf("first charge = %d, want 204", charged)
		}
		if len(v0) != 4 || v0[0] != 1 || v0[1] != 1 || v0[2] != 0 || v0[3] != 0 {
			t.Fatalf("v0 = %v, want [1 1 0 0]", v0)
		}

		// Repeat vsIndex 0 -> cached vector hit, 0 cost.
		charged = 0
		if _, err := bc.blendVector(0, charge); err != nil {
			t.Fatalf("repeat blendVector(0) failed: %v", err)
		}
		if charged != 0 {
			t.Fatalf("repeat charge = %d, want 0", charged)
		}

		// Aliased vsIndex 1 -> backing-slice hit, 0 cost and shared vector.
		charged = 0
		v1, err := bc.blendVector(1, charge)
		if err != nil {
			t.Fatalf("aliased blendVector(1) failed: %v", err)
		}
		if charged != 0 || &v1[0] != &v0[0] {
			t.Fatalf("expected aliased slice cache hit with 0 cost, got charged=%d", charged)
		}

		// Distinct vsIndex 2 referencing already-evaluated regions 0 & 1 -> only vector assembly cost (4), 0 axis evaluations.
		charged = 0
		v2, err := bc.blendVector(2, charge)
		if err != nil {
			t.Fatalf("distinct blendVector(2) failed: %v", err)
		}
		if charged != 4 {
			t.Fatalf("distinct slice cached-region charge = %d, want 4", charged)
		}
		if len(v2) != 4 || v2[0] != 0 || v2[1] != 1 || v2[2] != 0 || v2[3] != 1 {
			t.Fatalf("v2 = %v, want [0 1 0 1]", v2)
		}
	})

	t.Run("dict_blend_prevalidates_before_vector_and_budgets_region_work", func(t *testing.T) {
		const numRegions = 500
		const numAxes = 256
		regions := make([]VariationRegion, numRegions)
		idxs := make([]uint16, numRegions)
		for i := 0; i < numRegions; i++ {
			regions[i] = makeRegion(numAxes, 1.0)
			idxs[i] = uint16(i)
		}
		vs := &VariationStore{
			AxisCount:                 numAxes,
			RegionCount:               numRegions,
			Regions:                   regions,
			ItemVariationData:         []ItemVariationData{{RegionIndexes: idxs}},
			ItemVariationRegionCounts: []uint16{numRegions},
		}

		// Failing DICT blend (stack underflow: only 1 base value, missing 500 deltas) must NOT evaluate BlendVector.
		budget := 1000
		_, err := parseDictWithBudget([]byte{csNumber(10), csNumber(1), 23, 10}, vs, nil, &budget)
		if err == nil || !strings.Contains(err.Error(), "underflow") {
			t.Fatalf("expected DICT blend stack underflow, got %v", err)
		}
		if budget < 990 {
			t.Fatalf("failing DICT blend drained opsBudget to %d; expected pre-validation before BlendVector", budget)
		}

		// Valid DICT blend with 500 unique regions x 256 axes = 128,500 ops must fail tight opsBudget.
		validBlend := make([]byte, 0, numRegions+4)
		validBlend = append(validBlend, csNumber(10)) // base
		for i := 0; i < numRegions; i++ {
			validBlend = append(validBlend, csNumber(1)) // delta
		}
		validBlend = append(validBlend, csNumber(1), 23, 10) // n=1 blend StdHW
		tightBudget := 5000
		_, err = parseDictWithBudget(validBlend, vs, nil, &tightBudget)
		if err == nil || !strings.Contains(err.Error(), "budget") {
			t.Fatalf("expected DICT blend region work to fail tight budget, got %v", err)
		}

		// Repeated blends in one DICT pay region evaluation cost only once.
		smallVS := &VariationStore{
			AxisCount:   200,
			RegionCount: 2,
			Regions:     []VariationRegion{makeRegion(200, 1.0), makeRegion(200, 0.5)},
			ItemVariationData: []ItemVariationData{
				{RegionIndexes: []uint16{0, 1}},
			},
			ItemVariationRegionCounts: []uint16{2},
		}
		// 5 consecutive valid blends (each 1 base + 2 deltas + n=1 + blend + StdHW)
		var repeated []byte
		for i := 0; i < 5; i++ {
			repeated = append(repeated, csNumber(10), csNumber(1), csNumber(2), csNumber(1), 23, 10)
		}
		// Region cost = 2 + 200 + 200 = 402 once; 5 blends opcode+loop cost = 5*(6 + 3) = 45 -> total 447 << 1000.
		// Without caching, 5 * 402 = 2010 > 1000!
		repBudget := 1000
		if _, err := parseDictWithBudget(repeated, smallVS, nil, &repBudget); err != nil {
			t.Fatalf("expected cached repeated DICT blends to fit budget 1000, got %v", err)
		}
		if repBudget < 500 {
			t.Fatalf("expected cached repeated DICT blends to leave >500 budget, left %d", repBudget)
		}
	})

	t.Run("charstring_blend_prevalidates_and_budgets_region_work", func(t *testing.T) {
		const numRegions = 500
		const numAxes = 256
		regions := make([]VariationRegion, numRegions)
		idxs := make([]uint16, numRegions)
		for i := 0; i < numRegions; i++ {
			regions[i] = makeRegion(numAxes, 1.0)
			idxs[i] = uint16(i)
		}
		vs := &VariationStore{
			AxisCount:                 numAxes,
			RegionCount:               numRegions,
			Regions:                   regions,
			ItemVariationData:         []ItemVariationData{{RegionIndexes: idxs}},
			ItemVariationRegionCounts: []uint16{numRegions},
		}

		// Failing blend (stack underflow) must fail with underflow, NOT budget, proving pre-validation runs first.
		_, err := decodeCharString([]byte{csNumber(10), csNumber(1), 16}, charStringDecodeOptions{
			variationStore: vs,
			maxStack:       maxCFF2ArgumentStack,
		})
		if err == nil || !strings.Contains(err.Error(), "underflow") {
			t.Fatalf("expected charstring blend stack underflow before BlendVector, got %v", err)
		}

		// Valid blend with 500 unique regions x 256 axes (> maxCharStringSteps=100,000) hits budget.
		cs := make([]byte, 0, numRegions+4)
		cs = append(cs, csNumber(10))
		for i := 0; i < numRegions; i++ {
			cs = append(cs, csNumber(1))
		}
		cs = append(cs, csNumber(1), 16, 22) // 1 blend hmoveto
		_, err = decodeCharString(cs, charStringDecodeOptions{
			variationStore: vs,
			maxStack:       maxCFF2ArgumentStack,
		})
		if err == nil || !strings.Contains(err.Error(), "budget") {
			t.Fatalf("expected charstring blend region evaluation to exceed budget, got %v", err)
		}

		// Switching across 100 aliased vsIndex entries (shared RegionIndexes slice) succeeds cheaply without recomputing axes.
		shared := []uint16{0}
		aliasedData := make([]ItemVariationData, 100)
		aliasedCounts := make([]uint16, 100)
		for i := range aliasedData {
			aliasedData[i] = ItemVariationData{RegionIndexes: shared}
			aliasedCounts[i] = 1
		}
		aliasedVS := &VariationStore{
			AxisCount:                 256,
			RegionCount:               1,
			Regions:                   []VariationRegion{makeRegion(256, 1.0)},
			ItemVariationData:         aliasedData,
			ItemVariationRegionCounts: aliasedCounts,
		}
		var aliasedCS []byte
		for i := 0; i < 100; i++ {
			aliasedCS = append(aliasedCS, csNumber(i), 15, csNumber(10), csNumber(5), csNumber(1), 16, 22) // vsindex, 10 5 1 blend, hmoveto
		}
		if _, err := decodeCharString(aliasedCS, charStringDecodeOptions{
			variationStore:  aliasedVS,
			variationCoords: make([]float64, 256),
			maxStack:        maxCFF2ArgumentStack,
		}); err != nil {
			t.Fatalf("expected aliased vsIndex charstring to succeed via cache, got %v", err)
		}
	})
}

func TestCFF_SetVariationCoordinatesShortCircuit(t *testing.T) {
	t.Run("parsed_cff2_short_circuits_unchanged_and_default_coords", func(t *testing.T) {
		blob, _ := testCFF2Fixture()
		face, err := ParseCFF(core.NewMemoryStream(blob), 0)
		if err != nil {
			t.Fatalf("ParseCFF failed: %v", err)
		}
		initialPtr := &face.FontDicts[1].PrivateDict.Dict[opPrivateVSIndex][0]

		// ParseCFF already parsed PrivateDicts at default (nil) coords.
		face.SetVariationCoordinates(nil)
		if &face.FontDicts[1].PrivateDict.Dict[opPrivateVSIndex][0] != initialPtr {
			t.Fatal("SetVariationCoordinates(nil) unexpectedly reparsed Private DICT after ParseCFF")
		}
		if got := face.VariationCoordinates(); got != nil {
			t.Fatalf("VariationCoordinates() = %v, want nil", got)
		}

		// Equivalent all-zero coords update stored slice without reparsing Private DICT.
		face.SetVariationCoordinates([]float64{0})
		if &face.FontDicts[1].PrivateDict.Dict[opPrivateVSIndex][0] != initialPtr {
			t.Fatal("SetVariationCoordinates([0]) unexpectedly reparsed Private DICT")
		}
		if got := face.VariationCoordinates(); len(got) != 1 || got[0] != 0 {
			t.Fatalf("VariationCoordinates() = %v, want [0]", got)
		}

		// Repeated identical coordinates short-circuit with zero allocations.
		coords := []float64{0}
		allocs := testing.AllocsPerRun(50, func() {
			face.SetVariationCoordinates(coords)
		})
		if allocs != 0 {
			t.Fatalf("repeated SetVariationCoordinates allocated %v times, want 0", allocs)
		}

		// Non-zero coordinates MUST reparse Private DICT.
		face.SetVariationCoordinates([]float64{1})
		updatedPtr := &face.FontDicts[1].PrivateDict.Dict[opPrivateVSIndex][0]
		if updatedPtr == initialPtr {
			t.Fatal("expected SetVariationCoordinates([1]) to reparse Private DICT")
		}
		// Repeated [1] short-circuits without reparsing.
		face.SetVariationCoordinates([]float64{1})
		if &face.FontDicts[1].PrivateDict.Dict[opPrivateVSIndex][0] != updatedPtr {
			t.Fatal("repeated SetVariationCoordinates([1]) unexpectedly reparsed Private DICT")
		}
	})

	t.Run("manual_cff_parses_first_call_then_short_circuits", func(t *testing.T) {
		vs := &VariationStore{
			AxisCount:                 1,
			RegionCount:               1,
			Regions:                   []VariationRegion{{Axes: []VariationRegionAxis{{Start: 0, Peak: 1, End: 1}}}},
			ItemVariationData:         []ItemVariationData{{RegionIndexes: []uint16{0}}},
			ItemVariationRegionCounts: []uint16{1},
		}
		// 50 10 1 blend StdHW(10)
		rawPriv := []byte{csNumber(50), csNumber(10), csNumber(1), 23, 10}
		face := &CFF{
			Major:          2,
			VariationStore: vs,
			FontDicts: []FontDict{
				{PrivateDict: PrivateDict{rawData: rawPriv}},
			},
		}

		// First call with nil must still parse PrivateDict since variationCoordsSet is false.
		face.SetVariationCoordinates(nil)
		if got := face.FontDicts[0].PrivateDict.Dict[10]; len(got) != 1 || got[0] != 50 {
			t.Fatalf("first SetVariationCoordinates(nil) StdHW = %v, want [50]", got)
		}
		ptr0 := &face.FontDicts[0].PrivateDict.Dict[10][0]

		// Second call with nil short-circuits.
		face.SetVariationCoordinates(nil)
		if &face.FontDicts[0].PrivateDict.Dict[10][0] != ptr0 {
			t.Fatal("second SetVariationCoordinates(nil) unexpectedly reparsed Private DICT")
		}

		// Changing to [1.0] updates StdHW to 60.
		face.SetVariationCoordinates([]float64{1.0})
		if got := face.FontDicts[0].PrivateDict.Dict[10]; len(got) != 1 || got[0] != 60 {
			t.Fatalf("SetVariationCoordinates([1.0]) StdHW = %v, want [60]", got)
		}
		ptr1 := &face.FontDicts[0].PrivateDict.Dict[10][0]

		// Repeat [1.0] short-circuits.
		face.SetVariationCoordinates([]float64{1.0})
		if &face.FontDicts[0].PrivateDict.Dict[10][0] != ptr1 {
			t.Fatal("repeated SetVariationCoordinates([1.0]) unexpectedly reparsed Private DICT")
		}

		// Resetting to [0.0] reparses back to 50.
		face.SetVariationCoordinates([]float64{0.0})
		if got := face.FontDicts[0].PrivateDict.Dict[10]; len(got) != 1 || got[0] != 50 {
			t.Fatalf("SetVariationCoordinates([0.0]) StdHW = %v, want [50]", got)
		}
	})
}

func TestCFF_2A4_NaNVariationAndCharStringPointClamping(t *testing.T) {
	t.Run("variationRegionScalar_guards_NaN_Inf_and_zero_denominator", func(t *testing.T) {
		regions := []VariationRegion{
			{Axes: []VariationRegionAxis{{Start: 0, Peak: 1, End: 1}}},   // End == Peak
			{Axes: []VariationRegionAxis{{Start: -1, Peak: -1, End: 0}}}, // Start == Peak
			{Axes: []VariationRegionAxis{{Start: 0, Peak: 0.5, End: 1}}}, // standard triangle
			{Axes: []VariationRegionAxis{{Start: -1, Peak: 0, End: 1}}},  // inactive Peak == 0
			{Axes: []VariationRegionAxis{{Start: math.NaN(), Peak: 1, End: 1}}},
		}
		badCoords := [][]float64{
			{math.NaN()},
			{math.Inf(1)},
			{math.Inf(-1)},
		}
		for rIdx, reg := range regions {
			for _, coords := range badCoords {
				s := variationRegionScalar(reg, coords)
				if math.IsNaN(s) || math.IsInf(s, 0) {
					t.Fatalf("variationRegionScalar(region=%d, coords=%v) = %v, want finite", rIdx, coords, s)
				}
				if rIdx < 3 && s != 0 {
					t.Fatalf("variationRegionScalar(region=%d, coords=%v) = %v, want 0", rIdx, coords, s)
				}
			}
		}
	})

	t.Run("SetVariationCoordinates_sanitizes_NaN_Inf_without_churn", func(t *testing.T) {
		vs := &VariationStore{
			AxisCount:                 1,
			RegionCount:               1,
			Regions:                   []VariationRegion{{Axes: []VariationRegionAxis{{Start: 0, Peak: 1, End: 1}}}},
			ItemVariationData:         []ItemVariationData{{RegionIndexes: []uint16{0}}},
			ItemVariationRegionCounts: []uint16{1},
		}
		rawPriv := []byte{csNumber(50), csNumber(10), csNumber(1), 23, 10}
		// CFF2 charstring: rmoveto(10 + 20*scalar, 5), rlineto(10, 10)
		cs := []byte{csNumber(10), csNumber(20), csNumber(1), 16, csNumber(5), 21, csNumber(10), csNumber(10), 5}
		face := &CFF{
			Major:            2,
			CharStringsIndex: *testIndex(cs),
			VariationStore:   vs,
			FontDicts:        []FontDict{{PrivateDict: PrivateDict{rawData: rawPriv}}},
		}

		face.SetVariationCoordinates([]float64{math.NaN()})
		gotCoords := face.VariationCoordinates()
		if len(gotCoords) != 1 || gotCoords[0] != 0 || math.IsNaN(gotCoords[0]) {
			t.Fatalf("sanitized VariationCoordinates = %v, want [0]", gotCoords)
		}
		if got := face.FontDicts[0].PrivateDict.Dict[10]; len(got) != 1 || got[0] != 50 {
			t.Fatalf("StdHW after NaN coord = %v, want [50]", got)
		}
		ptr := &face.FontDicts[0].PrivateDict.Dict[10][0]

		// Repeated NaN and Inf calls must not reparse Private DICT or allocate.
		face.SetVariationCoordinates([]float64{math.NaN()})
		if &face.FontDicts[0].PrivateDict.Dict[10][0] != ptr {
			t.Fatal("repeated SetVariationCoordinates([NaN]) unexpectedly reparsed Private DICT")
		}
		face.SetVariationCoordinates([]float64{math.Inf(1)})
		if &face.FontDicts[0].PrivateDict.Dict[10][0] != ptr {
			t.Fatal("SetVariationCoordinates([+Inf]) unexpectedly reparsed Private DICT")
		}
		nanCoords := []float64{math.NaN()}
		allocs := testing.AllocsPerRun(50, func() {
			face.SetVariationCoordinates(nanCoords)
		})
		if allocs != 0 {
			t.Fatalf("repeated SetVariationCoordinates([NaN]) allocated %v times, want 0", allocs)
		}

		// Direct LoadGlyphOutlineAt with NaN must match origin coordinates.
		outOrigin, err := face.LoadGlyphOutlineAt(0, []float64{0})
		if err != nil {
			t.Fatalf("LoadGlyphOutlineAt(0) failed: %v", err)
		}
		outNaN, err := face.LoadGlyphOutlineAt(0, []float64{math.NaN()})
		if err != nil {
			t.Fatalf("LoadGlyphOutlineAt(NaN) failed: %v", err)
		}
		if len(outNaN.Points) != len(outOrigin.Points) {
			t.Fatalf("point count mismatch: got %d want %d", len(outNaN.Points), len(outOrigin.Points))
		}
		for i := range outOrigin.Points {
			if outNaN.Points[i] != outOrigin.Points[i] {
				t.Fatalf("point[%d] = %+v, want %+v", i, outNaN.Points[i], outOrigin.Points[i])
			}
		}
	})

	t.Run("charStringPoint_guards_non_finite_and_clamps_int32", func(t *testing.T) {
		p := charStringPoint(math.NaN(), math.Inf(1))
		if p.X != 0 || p.Y != 0 {
			t.Fatalf("charStringPoint(NaN, +Inf) = %+v, want {0, 0}", p)
		}
		p2 := charStringPoint(math.Inf(-1), math.NaN())
		if p2.X != 0 || p2.Y != 0 {
			t.Fatalf("charStringPoint(-Inf, NaN) = %+v, want {0, 0}", p2)
		}
		p3 := charStringPoint(1e20, -1e20)
		if p3.X != math.MaxInt32 || p3.Y != math.MinInt32 {
			t.Fatalf("charStringPoint(1e20, -1e20) = %+v, want {%d, %d}", p3, math.MaxInt32, math.MinInt32)
		}
		p4 := charStringPoint(1e308, -1e308)
		if p4.X != math.MaxInt32 || p4.Y != math.MinInt32 {
			t.Fatalf("charStringPoint(1e308, -1e308) = %+v, want {%d, %d}", p4, math.MaxInt32, math.MinInt32)
		}
		p5 := charStringPoint(10.5, -2.25)
		if p5.X != 672 || p5.Y != -144 {
			t.Fatalf("charStringPoint(10.5, -2.25) = %+v, want {672, -144}", p5)
		}
	})
}
