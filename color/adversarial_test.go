package color

import (
	"bytes"
	"encoding/binary"
	"testing"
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
