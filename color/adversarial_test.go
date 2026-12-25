package color

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

func putOffset24(dst []byte, v uint32) {
	dst[0] = byte(v >> 16)
	dst[1] = byte(v >> 8)
	dst[2] = byte(v)
}

func TestParseAndEvaluateCOLR_DiamondDAGMemoized(t *testing.T) {
	// Build a 28-level diamond DAG of PaintComposite (format 32, 8 bytes each),
	// ending in a single PaintSolid (format 2, 6 bytes).
	// Without memoization, parsing or evaluating visits 2^28 (>268M) nodes.
	const levels = 28
	paintBuf := make([]byte, levels*8+6)
	for i := 0; i < levels; i++ {
		off := i * 8
		childRel := uint32(8) // next node starts 8 bytes later
		paintBuf[off] = 32    // PaintComposite
		putOffset24(paintBuf[off+1:off+4], childRel)
		paintBuf[off+4] = 3 // SRC_OVER
		putOffset24(paintBuf[off+5:off+8], childRel)
	}
	solidOff := levels * 8
	paintBuf[solidOff] = 2 // PaintSolid
	binary.BigEndian.PutUint16(paintBuf[solidOff+1:solidOff+3], 0)
	binary.BigEndian.PutUint16(paintBuf[solidOff+3:solidOff+5], 16384) // alpha = 1.0

	colrBytes := colrV1WithPaint(paintBuf)
	colr, err := ParseCOLR(&mockStream{data: colrBytes})
	if err != nil {
		t.Fatalf("ParseCOLR diamond DAG failed: %v", err)
	}
	rec, ok := colr.BaseGlyphV1Records[42]
	if !ok || rec.Paint == nil {
		t.Fatal("missing parsed glyph 42 paint")
	}

	evalPaint, err := colr.EvaluatePaint(rec.Paint, nil)
	if err != nil {
		t.Fatalf("EvaluatePaint diamond DAG failed: %v", err)
	}
	if evalPaint == nil || evalPaint.Format() != 32 {
		t.Fatalf("unexpected evaluated root paint: %#v", evalPaint)
	}
}

func TestParseCOLR_DetectsDirectPaintCycle(t *testing.T) {
	// PaintTranslate (format 14): [format:1][paintOffset:3][dx:2][dy:2] pointing to itself (offset 0).
	var paint bytes.Buffer
	paint.WriteByte(14)
	paint.Write([]byte{0, 0, 0}) // self-offset 0 -> cycle!
	paint.Write([]byte{0, 1, 0, 1})

	colrBytes := colrV1WithPaint(paint.Bytes())
	if _, err := ParseCOLR(&mockStream{data: colrBytes}); err == nil {
		t.Fatal("expected ParseCOLR to reject cyclic PaintTranslate")
	}
}

func TestParseCOLR_HighCountSharedDAGRealEmojiScale(t *testing.T) {
	// Subtest 1: >25,000 shared paint references across 2,500 base glyphs + 25,000 layer list entries
	// pointing into a shared DAG of Paint subtables (memoized by offset).
	t.Run("shared_dag_over_25k_references", func(t *testing.T) {
		const (
			numGlyphs = 2500
			numLayers = 25000
		)

		var b bytes.Buffer
		wu16 := func(v uint16) { _ = binary.Write(&b, binary.BigEndian, v) }
		wu32 := func(v uint32) { _ = binary.Write(&b, binary.BigEndian, v) }

		// Layout:
		// [0..34) header
		// BaseGlyphList at 34: 4 + numGlyphs*6 bytes + shared PaintColrLayers (6 bytes)
		// LayerList after BaseGlyphList: 4 + numLayers*4 bytes + shared PaintGlyph (6 bytes) + shared PaintSolid (5 bytes)
		baseGlyphListOff := uint32(34)
		baseGlyphListSize := uint32(4 + numGlyphs*6 + 6)
		layerListOff := baseGlyphListOff + baseGlyphListSize

		// Header (34 bytes)
		wu16(1)                // version
		wu16(0)                // numBaseGlyphRecords (v0)
		wu32(0)                // baseGlyphRecordsOffset
		wu32(0)                // layerRecordsOffset
		wu16(0)                // numLayerRecords
		wu32(baseGlyphListOff) // baseGlyphListOffset
		wu32(layerListOff)     // layerListOffset
		wu32(0)                // clipListOffset
		wu32(0)                // varIndexMapOffset
		wu32(0)                // itemVariationStoreOffset

		// BaseGlyphList: all 2,500 glyphs share one PaintColrLayers offset.
		wu32(numGlyphs)
		sharedBasePaintRel := uint32(4 + numGlyphs*6)
		for g := 0; g < numGlyphs; g++ {
			wu16(uint16(g + 1))
			wu32(sharedBasePaintRel)
		}
		// Shared PaintColrLayers (format 1, 6 bytes): 10 layers starting at 0.
		b.WriteByte(1)
		b.WriteByte(10)
		wu32(0)

		// LayerList: 25,000 entries all referencing the same shared PaintGlyph -> PaintSolid DAG.
		wu32(numLayers)
		sharedLayerPaintRel := uint32(4 + numLayers*4)
		for i := 0; i < numLayers; i++ {
			wu32(sharedLayerPaintRel)
		}
		// Shared PaintGlyph (format 10, 6 bytes) -> PaintSolid (format 2, 5 bytes)
		b.WriteByte(10)
		writeOffset24(&b, 6)
		wu16(1)
		b.Write(solidPaint(0, 16384))

		colr, err := ParseCOLR(&mockStream{data: b.Bytes()})
		if err != nil {
			t.Fatalf("ParseCOLR failed on >25k shared DAG references: %v", err)
		}
		if len(colr.BaseGlyphV1Records) != numGlyphs {
			t.Fatalf("expected %d base glyph records, got %d", numGlyphs, len(colr.BaseGlyphV1Records))
		}
		if len(colr.LayerList) != numLayers {
			t.Fatalf("expected %d layer entries, got %d", numLayers, len(colr.LayerList))
		}
		// Verify pointer deduplication (offset memoization).
		if colr.LayerList[0] != colr.LayerList[numLayers-1] {
			t.Fatal("expected shared LayerList paint offsets to deduplicate to identical Paint pointer")
		}
	})

	// Subtest 2: 20,000 UNIQUE paint subtables across 4,000 emoji base glyphs
	// (5 unique paint nodes per glyph = 20,000 > old global 16,384 cap, modeling Noto Color Emoji COLR v1).
	t.Run("unique_nodes_over_20k_across_emoji_font", func(t *testing.T) {
		const (
			numGlyphs      = 4000
			nodesPerGlyph  = 5
			bytesPerGlyph  = 8*4 + 5 // 4 chained PaintTranslate (8 bytes each) + 1 PaintSolid (5 bytes)
			baseListHeader = 4 + numGlyphs*6
		)

		var b bytes.Buffer
		wu16 := func(v uint16) { _ = binary.Write(&b, binary.BigEndian, v) }
		wu32 := func(v uint32) { _ = binary.Write(&b, binary.BigEndian, v) }

		wu16(1)
		wu16(0)
		wu32(0)
		wu32(0)
		wu16(0)
		wu32(34) // baseGlyphListOffset
		wu32(0)
		wu32(0)
		wu32(0)
		wu32(0)

		wu32(numGlyphs)
		for g := 0; g < numGlyphs; g++ {
			wu16(uint16(g + 1))
			wu32(uint32(baseListHeader + g*bytesPerGlyph))
		}
		for g := 0; g < numGlyphs; g++ {
			for k := 0; k < nodesPerGlyph-1; k++ {
				b.WriteByte(14) // PaintTranslate (8 bytes)
				writeOffset24(&b, 8)
				binary.Write(&b, binary.BigEndian, int16(k+1))
				binary.Write(&b, binary.BigEndian, int16(0))
			}
			b.Write(solidPaint(uint16(g%16), 16384))
		}

		colr, err := ParseCOLR(&mockStream{data: b.Bytes()})
		if err != nil {
			t.Fatalf("ParseCOLR failed on 20,000 unique emoji paint nodes: %v", err)
		}
		if len(colr.BaseGlyphV1Records) != numGlyphs {
			t.Fatalf("expected %d base glyph records, got %d", numGlyphs, len(colr.BaseGlyphV1Records))
		}
	})
}

func TestParseCOLR_SingleGlyphNodeLimitStillEnforced(t *testing.T) {
	// Build a single base glyph containing a 15-level binary tree of unique
	// PaintComposite nodes (2^15 - 1 = 32,767 unique offsets > maxGlyphPaintNodes = 16,384)
	// within depth 15 <= maxPaintDepth (32). ParseCOLR must reject it.
	const levels = 15
	totalNodes := (1 << levels) - 1 // 32767
	// Each internal node is PaintComposite (8 bytes); each leaf is PaintSolid (5 bytes).
	internalCount := (1 << (levels - 1)) - 1 // 16383
	leafCount := 1 << (levels - 1)           // 16384

	offsets := make([]uint32, totalNodes)
	var cur uint32
	for i := 0; i < totalNodes; i++ {
		offsets[i] = cur
		if i < internalCount {
			cur += 8
		} else {
			cur += 5
		}
	}

	paintBuf := make([]byte, cur)
	for i := 0; i < internalCount; i++ {
		off := offsets[i]
		left := offsets[2*i+1] - off
		right := offsets[2*i+2] - off
		paintBuf[off] = 32 // PaintComposite
		putOffset24(paintBuf[off+1:off+4], left)
		paintBuf[off+4] = 3 // SRC_OVER
		putOffset24(paintBuf[off+5:off+8], right)
	}
	for i := internalCount; i < internalCount+leafCount; i++ {
		off := offsets[i]
		paintBuf[off] = 2 // PaintSolid
		binary.BigEndian.PutUint16(paintBuf[off+1:off+3], 0)
		binary.BigEndian.PutUint16(paintBuf[off+3:off+5], 16384)
	}

	colrBytes := colrV1WithPaint(paintBuf)
	if _, err := ParseCOLR(&mockStream{data: colrBytes}); err == nil {
		t.Fatal("expected ParseCOLR to reject single glyph exceeding maxGlyphPaintNodes")
	}
}

func TestParseItemVariationStore_MemoizedZeroRegionAndBudget(t *testing.T) {
	// 1. Duplicate dataOffsets memoize backing slices without re-parsing or duplicating memory.
	t.Run("duplicate_data_offsets_memoized", func(t *testing.T) {
		const dupCount = 200
		const itemCount = 100
		const regionIndexCount = 4

		var b bytes.Buffer
		wu16 := func(v uint16) { _ = binary.Write(&b, binary.BigEndian, v) }
		wu32 := func(v uint32) { _ = binary.Write(&b, binary.BigEndian, v) }

		// Header: format(2)=1, regionListOffset(4), dataCount(2)
		regionListOff := uint32(8 + dupCount*4)
		// RegionList: axisCount(2)=1, regionCount(2)=4, 4*6=24 bytes -> 28 bytes total
		dataOff := regionListOff + 28

		wu16(1)
		wu32(regionListOff)
		wu16(dupCount)
		for i := 0; i < dupCount; i++ {
			wu32(dataOff)
		}

		// VariationRegionList
		wu16(1) // axisCount
		wu16(regionIndexCount)
		for i := 0; i < regionIndexCount; i++ {
			wu16(0)
			wu16(16384)
			wu16(16384)
		}

		// ItemVariationData
		wu16(itemCount)
		wu16(0) // wordDeltaCount=0 (all 1-byte deltas)
		wu16(regionIndexCount)
		for i := 0; i < regionIndexCount; i++ {
			wu16(uint16(i))
		}
		for i := 0; i < itemCount*regionIndexCount; i++ {
			b.WriteByte(1)
		}

		store, err := parseItemVariationStore(&mockStream{data: b.Bytes()}, 0)
		if err != nil {
			t.Fatalf("parseItemVariationStore failed: %v", err)
		}
		if len(store.ItemVariationData) != dupCount {
			t.Fatalf("expected %d entries, got %d", dupCount, len(store.ItemVariationData))
		}
		if &store.ItemVariationData[0].Deltas[0][0] != &store.ItemVariationData[dupCount-1].Deltas[0][0] {
			t.Fatal("expected duplicate ItemVariationData offsets to share backing Deltas slice")
		}
	})

	// 2. Zero regionIndexCount with huge itemCount must NOT allocate Deltas,
	//    and zero axisCount with huge regionCount must NOT allocate Regions.
	t.Run("zero_region_index_and_zero_axis_no_alloc", func(t *testing.T) {
		var b bytes.Buffer
		wu16 := func(v uint16) { _ = binary.Write(&b, binary.BigEndian, v) }
		wu32 := func(v uint32) { _ = binary.Write(&b, binary.BigEndian, v) }

		wu16(1)  // format
		wu32(12) // regionListOffset
		wu16(1)  // itemVariationDataCount
		wu32(16) // dataOffset[0]

		// VariationRegionList: axisCount=0, regionCount=65535 (only 4 bytes!)
		wu16(0)
		wu16(65535)

		// ItemVariationData: itemCount=65535, wordDeltaCount=0, regionIndexCount=0 (only 6 bytes!)
		wu16(65535)
		wu16(0)
		wu16(0)

		store, err := parseItemVariationStore(&mockStream{data: b.Bytes()}, 0)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(store.VariationRegionList.Regions) != 0 {
			t.Fatalf("expected 0 allocated Regions for axisCount=0, got %d", len(store.VariationRegionList.Regions))
		}
		if len(store.ItemVariationData[0].Deltas) != 0 {
			t.Fatalf("expected 0 allocated Deltas for regionIndexCount=0, got %d", len(store.ItemVariationData[0].Deltas))
		}
	})

	// 3. Exceeding cumulative entry budget across distinct ItemVariationData subtables fails cleanly.
	t.Run("variation_store_entry_budget_enforced", func(t *testing.T) {
		const subtables = 20 // 20 * (1 + 0 + 60000 + 0) = 1,200,020 > maxCOLRVariationEntries (1,048,576)
		var b bytes.Buffer
		wu16 := func(v uint16) { _ = binary.Write(&b, binary.BigEndian, v) }
		wu32 := func(v uint32) { _ = binary.Write(&b, binary.BigEndian, v) }

		wu16(1)
		wu32(0) // no region list
		wu16(subtables)
		baseDataOff := uint32(8 + subtables*4)
		for i := 0; i < subtables; i++ {
			wu32(baseDataOff + uint32(i)*6)
		}
		for i := 0; i < subtables; i++ {
			wu16(60000) // itemCount
			wu16(0)
			wu16(0) // regionIndexCount=0 (0 delta bytes needed in stream)
		}

		if _, err := parseItemVariationStore(&mockStream{data: b.Bytes()}, 0); err == nil {
			t.Fatal("expected parseItemVariationStore to reject store exceeding entry budget")
		}
	})
}

func TestParseCOLR_ColorLineCachingAndBudgetAndLayerRecordsOffsetZero(t *testing.T) {
	// L-07: layerRecordsOffset == 0 with numLayerRecords == 65535 must not allocate LayerRecords.
	t.Run("layer_records_offset_zero_no_alloc", func(t *testing.T) {
		var b bytes.Buffer
		_ = binary.Write(&b, binary.BigEndian, uint16(0))     // version
		_ = binary.Write(&b, binary.BigEndian, uint16(0))     // numBaseGlyphRecords
		_ = binary.Write(&b, binary.BigEndian, uint32(0))     // baseGlyphRecordsOffset
		_ = binary.Write(&b, binary.BigEndian, uint32(0))     // layerRecordsOffset = 0
		_ = binary.Write(&b, binary.BigEndian, uint16(65535)) // numLayerRecords

		colr, err := ParseCOLR(&mockStream{data: b.Bytes()})
		if err != nil {
			t.Fatalf("ParseCOLR failed: %v", err)
		}
		if len(colr.LayerRecords) != 0 {
			t.Fatalf("expected 0 LayerRecords when layerRecordsOffset==0, got %d", len(colr.LayerRecords))
		}
	})

	// C-02: Many distinct PaintLinearGradient nodes sharing one ColorLine offset share the backing slice.
	t.Run("shared_color_line_deduplicated", func(t *testing.T) {
		const numGlyphs = 500
		const numStops = 2500
		// Each PaintLinearGradient (format 4) is 16 bytes; all point to one shared ColorLine at the end.
		baseListHeader := 4 + numGlyphs*6
		colorLineOffInBase := baseListHeader + numGlyphs*16

		var b bytes.Buffer
		wu16 := func(v uint16) { _ = binary.Write(&b, binary.BigEndian, v) }
		wu32 := func(v uint32) { _ = binary.Write(&b, binary.BigEndian, v) }

		// COLR v1 header (34 bytes)
		wu16(1)
		wu16(0)
		wu32(0)
		wu32(0)
		wu16(0)
		wu32(34) // baseGlyphListOffset
		wu32(0)
		wu32(0)
		wu32(0)
		wu32(0)

		wu32(numGlyphs)
		for g := 0; g < numGlyphs; g++ {
			wu16(uint16(g + 1))
			wu32(uint32(baseListHeader + g*16))
		}
		for g := 0; g < numGlyphs; g++ {
			paintPos := baseListHeader + g*16
			relCL := uint32(colorLineOffInBase - paintPos)
			b.WriteByte(4) // PaintLinearGradient
			writeOffset24(&b, relCL)
			for k := 0; k < 6; k++ {
				wu16(0)
			}
		}
		// Shared ColorLine: extend(1) + numStops(2) + numStops*6 bytes
		b.WriteByte(0)
		wu16(numStops)
		for i := 0; i < numStops; i++ {
			wu16(uint16(i))
			wu16(0)
			wu16(16384)
		}

		// Without caching, 500 * 2500 = 1,250,000 stops > maxCOLRTotalColorStops.
		// With caching, only 2,500 stops are parsed and all share one backing slice!
		colr, err := ParseCOLR(&mockStream{data: b.Bytes()})
		if err != nil {
			t.Fatalf("ParseCOLR failed on shared ColorLine: %v", err)
		}
		p1 := colr.BaseGlyphV1Records[1].Paint.(*PaintLinearGradient)
		pN := colr.BaseGlyphV1Records[numGlyphs].Paint.(*PaintLinearGradient)
		if len(p1.ColorLine.ColorStops) != numStops {
			t.Fatalf("expected %d stops, got %d", numStops, len(p1.ColorLine.ColorStops))
		}
		if &p1.ColorLine.ColorStops[0] != &pN.ColorLine.ColorStops[0] {
			t.Fatal("expected gradients referencing same ColorLine offset to share ColorStops backing slice")
		}
	})

	// C-02: Exceeding maxCOLRTotalColorStops across distinct ColorLines fails cleanly.
	t.Run("distinct_color_lines_budget_enforced", func(t *testing.T) {
		const numGlyphs = 17
		const numStops = 65000 // 17 * 65000 = 1,105,000 > 1,048,576
		stopRecordSize := 6
		colorLineBytes := 3 + numStops*stopRecordSize
		baseListHeader := 4 + numGlyphs*6

		var b bytes.Buffer
		wu16 := func(v uint16) { _ = binary.Write(&b, binary.BigEndian, v) }
		wu32 := func(v uint32) { _ = binary.Write(&b, binary.BigEndian, v) }

		wu16(1)
		wu16(0)
		wu32(0)
		wu32(0)
		wu16(0)
		wu32(34)
		wu32(0)
		wu32(0)
		wu32(0)
		wu32(0)

		wu32(numGlyphs)
		for g := 0; g < numGlyphs; g++ {
			wu16(uint16(g + 1))
			wu32(uint32(baseListHeader + g*16))
		}
		clSectionStart := baseListHeader + numGlyphs*16
		for g := 0; g < numGlyphs; g++ {
			paintPos := baseListHeader + g*16
			relCL := uint32(clSectionStart + g*colorLineBytes - paintPos)
			b.WriteByte(4)
			writeOffset24(&b, relCL)
			for k := 0; k < 6; k++ {
				wu16(0)
			}
		}
		oneCL := make([]byte, colorLineBytes)
		binary.BigEndian.PutUint16(oneCL[1:3], numStops)
		for g := 0; g < numGlyphs; g++ {
			b.Write(oneCL)
		}

		if _, err := ParseCOLR(&mockStream{data: b.Bytes()}); err == nil {
			t.Fatal("expected ParseCOLR to reject distinct ColorLines exceeding total stop budget")
		}
	})
}

type noopRasterizer struct{}

func (noopRasterizer) Render(outline api.Outline, target api.Bitmap) error { return nil }
func (noopRasterizer) SetLCDFilter(int)                                    {}

func tinyTestOutline() api.Outline {
	return &core.Outline{
		Points:   []api.Vector{{X: 0, Y: 0}, {X: 10, Y: 0}, {X: 0, Y: 10}},
		Tags:     []byte{1, 1, 1},
		Contours: []int{2},
	}
}

func TestRenderer_SurfaceMemoryBudgetPixelBudgetAndRectOverflow(t *testing.T) {
	cpal := &CPAL{
		NumPaletteEntries: 1,
		NumPalettes:       1,
		NumColorRecords:   1,
		ColorRecords:      []RGBA{{R: 255, G: 0, B: 0, A: 255}},
		PaletteOffsets:    []uint16{0},
	}

	// M-10: Rect subtraction overflow and clampFloat NaN.
	overflowRect := Rect{MinX: math.MinInt, MaxX: 10, MinY: 0, MaxY: 10}
	if w := overflowRect.Width(); w != math.MaxInt {
		t.Fatalf("expected saturated Width() = math.MaxInt, got %d", w)
	}
	if err := validateCanvas(overflowRect, 4096); !errors.Is(err, ErrCanvasTooLarge) {
		t.Fatalf("expected ErrCanvasTooLarge on overflowing Rect, got %v", err)
	}
	if got := clampFloat(math.NaN(), 0, 1); got != 0 || math.IsNaN(got) {
		t.Fatalf("expected clampFloat(NaN, 0, 1) == 0, got %v", got)
	}

	// H-10: Root dst + output buffer charged against MaxSurfaceMemoryBytes in v1 and v0.
	colrV1 := &COLR{
		Version: 1,
		BaseGlyphV1Records: map[uint16]BaseGlyphV1Record{
			1: {GlyphID: 1, Paint: &PaintSolid{PaletteIndex: 0, Alpha: 1}},
		},
	}
	hugeCanvas := Rect{MinX: 0, MinY: 0, MaxX: 4096, MaxY: 4096}
	if _, err := colrV1.RenderGlyph(cpal, 1, RenderOptions{Canvas: &hugeCanvas}); !errors.Is(err, ErrSurfaceMemoryBudgetExceeded) {
		t.Fatalf("expected ErrSurfaceMemoryBudgetExceeded for 4096x4096 v1 canvas under default 64MiB budget, got %v", err)
	}
	medCanvas := Rect{MinX: 0, MinY: 0, MaxX: 512, MaxY: 512}
	if _, err := colrV1.RenderGlyph(cpal, 1, RenderOptions{Canvas: &medCanvas, MaxSurfaceMemoryBytes: 1 << 20}); !errors.Is(err, ErrSurfaceMemoryBudgetExceeded) {
		t.Fatalf("expected ErrSurfaceMemoryBudgetExceeded for 512x512 v1 canvas under 1MiB budget, got %v", err)
	}

	colrV0 := &COLR{
		Version: 0,
		BaseGlyphRecords: map[uint16]BaseGlyphRecord{
			1: {GlyphID: 1, FirstLayerIndex: 0, NumLayers: 1},
		},
		LayerRecords: []LayerRecord{{GlyphID: 1, PaletteIndex: 0}},
	}
	loader := OutlineLoaderFunc(func(uint16) (api.Outline, error) { return tinyTestOutline(), nil })
	if _, err := colrV0.RenderGlyph(cpal, 1, RenderOptions{
		Canvas:        &hugeCanvas,
		OutlineLoader: loader,
		Rasterizer:    noopRasterizer{},
	}); !errors.Is(err, ErrSurfaceMemoryBudgetExceeded) {
		t.Fatalf("expected ErrSurfaceMemoryBudgetExceeded for 4096x4096 v0 canvas under default 64MiB budget, got %v", err)
	}
	if _, err := colrV0.RenderGlyph(cpal, 1, RenderOptions{
		Canvas:                &medCanvas,
		OutlineLoader:         loader,
		Rasterizer:            noopRasterizer{},
		MaxSurfaceMemoryBytes: 1 << 20,
	}); !errors.Is(err, ErrSurfaceMemoryBudgetExceeded) {
		t.Fatalf("expected ErrSurfaceMemoryBudgetExceeded for 512x512 v0 canvas under 1MiB budget, got %v", err)
	}

	// H-10: Cumulative pixel-operation budget enforced in v1 and v0.
	// 100 layers on 1024x1024 = 104,857,600 pixel ops > defaultMaxGlyphPixelOps (64,000,000),
	// while surface memory is only 16 MiB + 4 MiB = 20 MiB <= 64 MiB!
	layerList := make([]Paint, 100)
	for i := range layerList {
		layerList[i] = &PaintSolid{PaletteIndex: 0, Alpha: 1}
	}
	heavyV1 := &COLR{
		Version:   1,
		LayerList: layerList,
		BaseGlyphV1Records: map[uint16]BaseGlyphV1Record{
			1: {GlyphID: 1, Paint: &PaintColrLayers{FirstLayerIndex: 0, NumLayers: 100}},
		},
	}
	canvas1024 := Rect{MinX: 0, MinY: 0, MaxX: 1024, MaxY: 1024}
	if _, err := heavyV1.RenderGlyph(cpal, 1, RenderOptions{Canvas: &canvas1024}); !errors.Is(err, ErrPixelBudgetExceeded) {
		t.Fatalf("expected ErrPixelBudgetExceeded for 100x 1024x1024 v1 layers, got %v", err)
	}

	v0Layers := make([]LayerRecord, 100)
	for i := range v0Layers {
		v0Layers[i] = LayerRecord{GlyphID: 1, PaletteIndex: 0}
	}
	heavyV0 := &COLR{
		Version: 0,
		BaseGlyphRecords: map[uint16]BaseGlyphRecord{
			1: {GlyphID: 1, FirstLayerIndex: 0, NumLayers: 100},
		},
		LayerRecords: v0Layers,
	}
	if _, err := heavyV0.RenderGlyph(cpal, 1, RenderOptions{
		Canvas:        &canvas1024,
		OutlineLoader: loader,
		Rasterizer:    noopRasterizer{},
	}); !errors.Is(err, ErrPixelBudgetExceeded) {
		t.Fatalf("expected ErrPixelBudgetExceeded for 100x 1024x1024 v0 layers, got %v", err)
	}
}

func buildTestIVSStream(axisCount, regionCount, regionIndexCount, itemCount uint16, fillAxis func(region, axis int) (int16, int16, int16)) []byte {
	var b bytes.Buffer
	wu16 := func(v uint16) { _ = binary.Write(&b, binary.BigEndian, v) }
	wi16 := func(v int16) { _ = binary.Write(&b, binary.BigEndian, v) }
	wu32 := func(v uint32) { _ = binary.Write(&b, binary.BigEndian, v) }

	// Header (8 bytes) + 1 dataOffset (4 bytes) = 12 bytes
	regionListOff := uint32(12)
	regionListSize := uint32(4 + int(regionCount)*int(axisCount)*6)
	dataOff := regionListOff + regionListSize

	wu16(1) // format
	wu32(regionListOff)
	wu16(1) // itemVariationDataCount
	wu32(dataOff)

	// VariationRegionList
	wu16(axisCount)
	wu16(regionCount)
	for r := 0; r < int(regionCount); r++ {
		for a := 0; a < int(axisCount); a++ {
			st, pk, en := fillAxis(r, a)
			wi16(st)
			wi16(pk)
			wi16(en)
		}
	}

	// ItemVariationData (all 1-byte deltas)
	wu16(itemCount)
	wu16(0) // wordDeltaCount = 0
	wu16(regionIndexCount)
	for i := 0; i < int(regionIndexCount); i++ {
		if regionCount > 0 {
			wu16(uint16(i) % regionCount)
		} else {
			wu16(0)
		}
	}
	for i := 0; i < int(itemCount)*int(regionIndexCount); i++ {
		b.WriteByte(1)
	}
	return b.Bytes()
}

func TestItemVariationStore_C2_AxisCapRegionIndexCapAndScalarCaching(t *testing.T) {
	// 1. Axis count exceeding maxCOLRVariationAxes is rejected; exact limit succeeds and preserves Axes.
	t.Run("axis_count_cap_enforced", func(t *testing.T) {
		over := buildTestIVSStream(maxCOLRVariationAxes+1, 1, 1, 1, func(_, _ int) (int16, int16, int16) {
			return 0, 0, 0
		})
		if _, err := parseItemVariationStore(&mockStream{data: over}, 0); err == nil {
			t.Fatalf("expected parseItemVariationStore to reject axisCount=%d", maxCOLRVariationAxes+1)
		}

		// Huge 65535-axis header (even with valid bytes) must be rejected immediately.
		hugeHdr := make([]byte, 16)
		binary.BigEndian.PutUint16(hugeHdr[0:2], 1)
		binary.BigEndian.PutUint32(hugeHdr[2:6], 12)
		binary.BigEndian.PutUint16(hugeHdr[6:8], 0)
		binary.BigEndian.PutUint16(hugeHdr[12:14], 65535) // axisCount
		binary.BigEndian.PutUint16(hugeHdr[14:16], 1)     // regionCount
		if _, err := parseItemVariationStore(&mockStream{data: hugeHdr}, 0); err == nil {
			t.Fatal("expected parseItemVariationStore to reject axisCount=65535")
		}

		// Exact maxCOLRVariationAxes (64) succeeds and keeps all Axes intact.
		atMax := buildTestIVSStream(maxCOLRVariationAxes, 1, 1, 1, func(_, a int) (int16, int16, int16) {
			if a == 3 {
				return 0, 16384, 16384
			}
			return 0, 0, 0
		})
		store, err := parseItemVariationStore(&mockStream{data: atMax}, 0)
		if err != nil {
			t.Fatalf("expected axisCount=%d to succeed, got %v", maxCOLRVariationAxes, err)
		}
		if len(store.VariationRegionList.Regions) != 1 || len(store.VariationRegionList.Regions[0].Axes) != maxCOLRVariationAxes {
			t.Fatalf("expected preserved %d axes, got %d", maxCOLRVariationAxes, len(store.VariationRegionList.Regions[0].Axes))
		}
		if got := store.Delta(0, 0, nil); got != 0 {
			t.Fatalf("expected 0 delta at origin, got %v", got)
		}
		if got := store.Delta(0, 0, []float32{0, 0, 0, 0.5}); got != 0.5 {
			t.Fatalf("expected 0.5 delta on active axis 3, got %v", got)
		}
		if got := store.Delta(0, 0, []float32{0, 0, 0, float32(math.NaN())}); got != 0 || math.IsNaN(float64(got)) {
			t.Fatalf("expected 0 delta for NaN coord, got %v", got)
		}
	})

	// 2. RegionIndexCount exceeding maxCOLRVariationRegionIndexes is rejected.
	t.Run("region_index_count_cap_enforced", func(t *testing.T) {
		over := buildTestIVSStream(1, 1, maxCOLRVariationRegionIndexes+1, 1, func(_, _ int) (int16, int16, int16) {
			return 0, 16384, 16384
		})
		if _, err := parseItemVariationStore(&mockStream{data: over}, 0); err == nil {
			t.Fatalf("expected parseItemVariationStore to reject regionIndexCount=%d", maxCOLRVariationRegionIndexes+1)
		}
	})

	// 3. All-inactive region (peak==0 on all axes) evaluates to scalar 1 even at origin (coords==nil).
	t.Run("all_inactive_region_non_zero_at_origin", func(t *testing.T) {
		data := buildTestIVSStream(8, 1, 1, 1, func(_, _ int) (int16, int16, int16) {
			return 0, 0, 0
		})
		store, err := parseItemVariationStore(&mockStream{data: data}, 0)
		if err != nil {
			t.Fatalf("parseItemVariationStore failed: %v", err)
		}
		if got := store.Delta(0, 0, nil); got != 1 {
			t.Fatalf("expected scalar 1 -> delta 1 at origin for all-inactive region, got %v", got)
		}
		colr := &COLR{Version: 1, ItemVariationStore: store}
		box := colr.EvaluateClipBox(&ClipBox{Format: 2, XMin: 10, YMin: 10, XMax: 20, YMax: 20, VarIndexBase: 0}, nil)
		if box.XMin != 11 {
			t.Fatalf("expected EvaluateClipBox XMin=11 at origin for all-inactive region, got %d", box.XMin)
		}
	})

	// 4. Synthetic 65535x65535 ItemVariationStore (bypassing parser) does not suffer quadratic CPU blowup
	//    in standalone Delta, EvaluateClipBox, EvaluatePaint, or RenderGlyph diamond DAG.
	t.Run("synthetic_65535x65535_no_quadratic_blowup", func(t *testing.T) {
		const n = 65535
		axes := make([]VariationRegionAxis, n) // all peak == 0 -> scalar == 1
		regionIndexes := make([]uint16, n)     // all index 0
		row := make([]int32, n)
		for i := range row {
			row[i] = 1
		}
		store := &ItemVariationStore{
			Format: 1,
			VariationRegionList: VariationRegionList{
				AxisCount: n,
				Regions:   []VariationRegion{{Axes: axes}},
			},
			ItemVariationData: []ItemVariationData{{
				ItemCount:        1,
				RegionIndexCount: n,
				RegionIndexes:    regionIndexes,
				Deltas:           [][]int32{row},
			}},
		}
		if got := store.Delta(0, 0, []float32{0.5}); got != float32(n) {
			t.Fatalf("expected standalone Delta=%d, got %v", n, got)
		}

		// Build a 12-level diamond DAG (4,096 visits to leaf PaintVarSolid).
		var dag Paint = &PaintVarSolid{PaletteIndex: 0, Alpha: 0, VarIndexBase: 0}
		for i := 0; i < 12; i++ {
			dag = &PaintComposite{SourcePaint: dag, BackdropPaint: dag, CompositeMode: CompositeSrcOver}
		}
		colr := &COLR{
			Version:            1,
			ItemVariationStore: store,
			BaseGlyphV1Records: map[uint16]BaseGlyphV1Record{
				1: {GlyphID: 1, Paint: dag},
			},
		}
		cpal := &CPAL{
			NumPaletteEntries: 1,
			NumPalettes:       1,
			NumColorRecords:   1,
			ColorRecords:      []RGBA{{R: 255, G: 0, B: 0, A: 255}},
			PaletteOffsets:    []uint16{0},
		}
		if _, err := colr.EvaluatePaint(dag, []float32{0.5}); err != nil {
			t.Fatalf("EvaluatePaint failed: %v", err)
		}
		canvas := Rect{MinX: 0, MinY: 0, MaxX: 1, MaxY: 1}
		img, err := colr.RenderGlyph(cpal, 1, RenderOptions{Canvas: &canvas, VarCoords: []float32{0.5}})
		if err != nil {
			t.Fatalf("RenderGlyph failed: %v", err)
		}
		if got := img.At(0, 0); got != (RGBA{R: 255, G: 0, B: 0, A: 255}) {
			t.Fatalf("expected opaque red pixel after clamped positive alpha delta, got %+v", got)
		}
	})
}

func heavyTestOutline(numPoints int, x0, y0, x1, y1 int32) api.Outline {
	pts := make([]api.Vector, numPoints)
	tags := make([]byte, numPoints)
	for i := 0; i < numPoints; i++ {
		switch i % 4 {
		case 0:
			pts[i] = api.Vector{X: x0, Y: y0}
		case 1:
			pts[i] = api.Vector{X: x1, Y: y0}
		case 2:
			pts[i] = api.Vector{X: x1, Y: y1}
		default:
			pts[i] = api.Vector{X: x0, Y: y1}
		}
		tags[i] = 1
	}
	return &core.Outline{
		Points:   pts,
		Tags:     tags,
		Contours: []int{numPoints - 1},
	}
}

func TestRenderCOLRv0_C3_OutlineCacheLayerCapAndVertexBudget(t *testing.T) {
	cpal := &CPAL{
		NumPaletteEntries: 1,
		NumPalettes:       1,
		NumColorRecords:   1,
		ColorRecords:      []RGBA{{R: 255, G: 0, B: 0, A: 255}},
		PaletteOffsets:    []uint16{0},
	}

	// 1. NumLayers exceeding maxCOLRV0Layers returns ErrPaintNodeLimitExceeded without loading outlines.
	t.Run("layer_count_limit_enforced", func(t *testing.T) {
		const nLayers = maxCOLRV0Layers + 1
		layers := make([]LayerRecord, nLayers)
		for i := range layers {
			layers[i] = LayerRecord{GlyphID: 1, PaletteIndex: 0}
		}
		colr := &COLR{
			Version: 0,
			BaseGlyphRecords: map[uint16]BaseGlyphRecord{
				1: {GlyphID: 1, FirstLayerIndex: 0, NumLayers: nLayers},
			},
			LayerRecords: layers,
		}
		loads := 0
		loader := OutlineLoaderFunc(func(uint16) (api.Outline, error) {
			loads++
			return tinyTestOutline(), nil
		})
		if _, err := colr.RenderGlyph(cpal, 1, RenderOptions{
			OutlineLoader: loader,
			Rasterizer:    noopRasterizer{},
		}); !errors.Is(err, ErrPaintNodeLimitExceeded) {
			t.Fatalf("expected ErrPaintNodeLimitExceeded for %d v0 layers, got %v", nLayers, err)
		}
		if loads != 0 {
			t.Fatalf("expected 0 outline loads when layer cap exceeded, got %d", loads)
		}
	})

	// 2. Repeated GlyphID across layers is loaded/cloned only ONCE (both auto-bounds and fixed-canvas).
	t.Run("repeated_glyph_cached_once", func(t *testing.T) {
		layers := make([]LayerRecord, 32)
		for i := range layers {
			layers[i] = LayerRecord{GlyphID: 7, PaletteIndex: 0}
		}
		colr := &COLR{
			Version: 0,
			BaseGlyphRecords: map[uint16]BaseGlyphRecord{
				1: {GlyphID: 1, FirstLayerIndex: 0, NumLayers: uint16(len(layers))},
			},
			LayerRecords: layers,
		}

		loads := 0
		loader := OutlineLoaderFunc(func(uint16) (api.Outline, error) {
			loads++
			return tinyTestOutline(), nil
		})
		if _, err := colr.RenderGlyph(cpal, 1, RenderOptions{
			OutlineLoader: loader,
			Rasterizer:    noopRasterizer{},
		}); err != nil {
			t.Fatalf("auto-bounds v0 render failed: %v", err)
		}
		if loads != 1 {
			t.Fatalf("expected 1 outline load with auto-bounds caching, got %d", loads)
		}

		loads = 0
		canvas := Rect{MinX: 0, MinY: 0, MaxX: 16, MaxY: 16}
		if _, err := colr.RenderGlyph(cpal, 1, RenderOptions{
			Canvas:        &canvas,
			OutlineLoader: loader,
			Rasterizer:    noopRasterizer{},
		}); err != nil {
			t.Fatalf("fixed-canvas v0 render failed: %v", err)
		}
		if loads != 1 {
			t.Fatalf("expected 1 outline load with fixed-canvas caching, got %d", loads)
		}
	})

	// 3. Repeated 65,535-point outlines on a 1x1 canvas (on-canvas & off-canvas) and distinct glyphs in bounds loop
	//    all fail fast with ErrPixelBudgetExceeded.
	t.Run("vertex_budget_enforced", func(t *testing.T) {
		onCanvasHeavy := heavyTestOutline(65535, 0, 0, 1, 1)
		offCanvasHeavy := heavyTestOutline(65535, 500, 500, 510, 510)
		canvas1x1 := Rect{MinX: 0, MinY: 0, MaxX: 1, MaxY: 1}

		layers := make([]LayerRecord, 1000)
		for i := range layers {
			layers[i] = LayerRecord{GlyphID: 1, PaletteIndex: 0}
		}
		colrRepeated := &COLR{
			Version: 0,
			BaseGlyphRecords: map[uint16]BaseGlyphRecord{
				1: {GlyphID: 1, FirstLayerIndex: 0, NumLayers: uint16(len(layers))},
			},
			LayerRecords: layers,
		}

		for _, tc := range []struct {
			name string
			ol   api.Outline
		}{
			{"on_canvas_1x1", onCanvasHeavy},
			{"off_canvas_1x1", offCanvasHeavy},
		} {
			loads := 0
			loader := OutlineLoaderFunc(func(uint16) (api.Outline, error) {
				loads++
				return tc.ol, nil
			})
			if _, err := colrRepeated.RenderGlyph(cpal, 1, RenderOptions{
				Canvas:        &canvas1x1,
				OutlineLoader: loader,
				Rasterizer:    noopRasterizer{},
			}); !errors.Is(err, ErrPixelBudgetExceeded) {
				t.Fatalf("%s: expected ErrPixelBudgetExceeded, got %v", tc.name, err)
			}
			if loads != 1 {
				t.Fatalf("%s: expected repeated glyph to be loaded once, got %d", tc.name, loads)
			}
		}

		// Distinct heavy glyphs in auto-bounds loop must fail fast before loading all 200.
		distinctLayers := make([]LayerRecord, 200)
		for i := range distinctLayers {
			distinctLayers[i] = LayerRecord{GlyphID: uint16(i + 1), PaletteIndex: 0}
		}
		colrDistinct := &COLR{
			Version: 0,
			BaseGlyphRecords: map[uint16]BaseGlyphRecord{
				1: {GlyphID: 1, FirstLayerIndex: 0, NumLayers: uint16(len(distinctLayers))},
			},
			LayerRecords: distinctLayers,
		}
		loads := 0
		loader := OutlineLoaderFunc(func(uint16) (api.Outline, error) {
			loads++
			return onCanvasHeavy, nil
		})
		if _, err := colrDistinct.RenderGlyph(cpal, 1, RenderOptions{
			OutlineLoader: loader,
			Rasterizer:    noopRasterizer{},
		}); !errors.Is(err, ErrPixelBudgetExceeded) {
			t.Fatalf("distinct bounds loop: expected ErrPixelBudgetExceeded, got %v", err)
		}
		if loads >= 100 {
			t.Fatalf("expected bounds loop to fail fast well before 100 loads, got %d", loads)
		}
	})
}

func TestRenderCOLRv1_H10_GradientColorLineMemoizationAndPaintGlyphVertexBudget(t *testing.T) {
	cpal := &CPAL{
		NumPaletteEntries: 2,
		NumPalettes:       1,
		NumColorRecords:   2,
		ColorRecords: []RGBA{
			{R: 255, G: 0, B: 0, A: 255},
			{R: 0, G: 0, B: 255, A: 255},
		},
		PaletteOffsets: []uint16{0},
	}
	canvas1x1 := Rect{MinX: 0, MinY: 0, MaxX: 1, MaxY: 1}

	makeUnsortedStops := func(n int) []ColorStop {
		stops := make([]ColorStop, n)
		for i := 0; i < n; i++ {
			// Descending stop offsets to force sorting on first prepare.
			stops[i] = ColorStop{
				StopOffset:   F2Dot14(float32(n-1-i) / float32(n)),
				PaletteIndex: uint16(i & 1),
				Alpha:        1,
				VarIndexBase: NoVariationIndex,
			}
		}
		return stops
	}

	wrapDiamond := func(leaf Paint, levels int) Paint {
		p := leaf
		for i := 0; i < levels; i++ {
			p = &PaintComposite{SourcePaint: p, BackdropPaint: p, CompositeMode: CompositeSrcOver}
		}
		return p
	}

	// 1. 13-level diamond DAG (8,192 leaf visits, 16,383 total nodes <= maxGlyphPaintNodes)
	//    sharing a 65,535-stop unsorted gradient must memoize ColorLine preparation (and sweep reversal)
	//    so rendering finishes quickly without 536M stop copies/sorts.
	t.Run("shared_gradient_color_line_memoized_in_diamond_dag", func(t *testing.T) {
		stops := makeUnsortedStops(65535)
		cases := []struct {
			name string
			leaf Paint
		}{
			{
				name: "linear",
				leaf: &PaintLinearGradient{
					ColorLine: ColorLine{Extend: ExtendPad, ColorStops: stops},
					X0:        0, Y0: 0, X1: 10, Y1: 0, X2: 0, Y2: 10,
				},
			},
			{
				name: "var_linear",
				leaf: &PaintVarLinearGradient{
					ColorLine: ColorLine{Extend: ExtendPad, ColorStops: stops},
					X0:        0, Y0: 0, X1: 10, Y1: 0, X2: 0, Y2: 10,
					VarIndexBase: NoVariationIndex,
				},
			},
			{
				name: "reversed_sweep",
				leaf: &PaintSweepGradient{
					ColorLine: ColorLine{Extend: ExtendPad, ColorStops: stops},
					CenterX:   0, CenterY: 0, StartAngle: 1, EndAngle: 0,
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				colr := &COLR{
					Version: 1,
					BaseGlyphV1Records: map[uint16]BaseGlyphV1Record{
						1: {GlyphID: 1, Paint: wrapDiamond(tc.leaf, 13)},
					},
				}
				img, err := colr.RenderGlyph(cpal, 1, RenderOptions{Canvas: &canvas1x1})
				if err != nil {
					t.Fatalf("shared %s gradient diamond DAG failed: %v", tc.name, err)
				}
				if got := img.At(0, 0); got.A != 255 {
					t.Fatalf("expected opaque rendered pixel for %s gradient, got %+v", tc.name, got)
				}
			})
		}
	})

	// 2. Many DISTINCT 65,535-stop gradients exceed the ColorStop work budget and fail fast.
	t.Run("distinct_gradient_color_lines_budget_enforced", func(t *testing.T) {
		const numGradients = 8 // 8 * 65535 = 524,280 > defaultMaxGlyphColorStopOps (262,144)
		layers := make([]Paint, numGradients)
		for i := range layers {
			layers[i] = &PaintLinearGradient{
				ColorLine: ColorLine{Extend: ExtendPad, ColorStops: makeUnsortedStops(65535)},
				X0:        0, Y0: 0, X1: 10, Y1: 0, X2: 0, Y2: 10,
			}
		}
		colr := &COLR{
			Version:   1,
			LayerList: layers,
			BaseGlyphV1Records: map[uint16]BaseGlyphV1Record{
				1: {GlyphID: 1, Paint: &PaintColrLayers{FirstLayerIndex: 0, NumLayers: numGradients}},
			},
		}
		if _, err := colr.RenderGlyph(cpal, 1, RenderOptions{Canvas: &canvas1x1}); !errors.Is(err, ErrPixelBudgetExceeded) {
			t.Fatalf("expected ErrPixelBudgetExceeded for %d distinct 65535-stop gradients, got %v", numGradients, err)
		}
	})

	// 3. 13-level diamond DAG visiting a 65,535-point PaintGlyph fails fast in collectBounds,
	//    off-clip renderPaintGlyph, and 1x1 on-clip renderPaintGlyph.
	t.Run("paint_glyph_vertex_budget_enforced", func(t *testing.T) {
		leaf := &PaintGlyph{
			GlyphID: 1,
			Paint:   &PaintSolid{PaletteIndex: 0, Alpha: 1},
		}
		colr := &COLR{
			Version: 1,
			BaseGlyphV1Records: map[uint16]BaseGlyphV1Record{
				1: {GlyphID: 1, Paint: wrapDiamond(leaf, 13)},
			},
		}
		onClip := heavyTestOutline(65535, 0, 0, 1, 1)
		offClip := heavyTestOutline(65535, 500, 500, 510, 510)

		// (a) Auto-bounds (collectBounds) without Canvas or ClipBox
		if _, err := colr.RenderGlyph(cpal, 1, RenderOptions{
			OutlineLoader: OutlineLoaderFunc(func(uint16) (api.Outline, error) { return onClip, nil }),
			Rasterizer:    noopRasterizer{},
		}); !errors.Is(err, ErrPixelBudgetExceeded) {
			t.Fatalf("collectBounds diamond PaintGlyph: expected ErrPixelBudgetExceeded, got %v", err)
		}

		// (b) Off-clip 1x1 Canvas (renderPaintGlyph before outlineCanvasBounds)
		if _, err := colr.RenderGlyph(cpal, 1, RenderOptions{
			Canvas:        &canvas1x1,
			OutlineLoader: OutlineLoaderFunc(func(uint16) (api.Outline, error) { return offClip, nil }),
			Rasterizer:    noopRasterizer{},
		}); !errors.Is(err, ErrPixelBudgetExceeded) {
			t.Fatalf("off-clip diamond PaintGlyph: expected ErrPixelBudgetExceeded, got %v", err)
		}

		// (c) On-clip 1x1 Canvas (renderPaintGlyph before transformOutlineToCanvas / Rasterizer)
		if _, err := colr.RenderGlyph(cpal, 1, RenderOptions{
			Canvas:        &canvas1x1,
			OutlineLoader: OutlineLoaderFunc(func(uint16) (api.Outline, error) { return onClip, nil }),
			Rasterizer:    noopRasterizer{},
		}); !errors.Is(err, ErrPixelBudgetExceeded) {
			t.Fatalf("on-clip diamond PaintGlyph: expected ErrPixelBudgetExceeded, got %v", err)
		}
	})
}
