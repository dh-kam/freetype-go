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
