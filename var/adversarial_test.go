package ftvar

import (
	"encoding/binary"
	"testing"
)

func TestParseGvar_MaxUint16GlyphCountDoesNotWrapOffsetCount(t *testing.T) {
	// glyphCount = 0xFFFF previously overflowed uint16(glyphCount+1) to 0,
	// bypassing offset array validation on a tiny 20-byte header.
	hdr := make([]byte, 24)
	binary.BigEndian.PutUint16(hdr[0:2], 1)       // major = 1
	binary.BigEndian.PutUint16(hdr[2:4], 0)       // minor = 0
	binary.BigEndian.PutUint16(hdr[4:6], 1)       // axisCount = 1
	binary.BigEndian.PutUint16(hdr[12:14], 65535) // glyphCount = 65535
	binary.BigEndian.PutUint32(hdr[16:20], 24)    // glyphDataArrayOffset

	if _, err := ParseGvar(&memStream{data: hdr}); err == nil {
		t.Fatal("expected ParseGvar to reject truncated offset table for glyphCount=65535")
	}
}

func TestReadHelpers_RejectTruncatedStream(t *testing.T) {
	short := &memStream{data: []byte{0x12}}
	if _, err := readUint16(short, 0); err == nil {
		t.Fatal("expected readUint16 error on 1-byte stream")
	}
	if _, err := readUint32(short, 0); err == nil {
		t.Fatal("expected readUint32 error on 1-byte stream")
	}
	if _, err := readByte(short, 1); err == nil {
		t.Fatal("expected readByte error at EOF")
	}
}
