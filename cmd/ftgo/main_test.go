package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

func TestRunValidatesCharacterAndFontPath(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"-char", ""}, &out); err == nil || !strings.Contains(err.Error(), "provide a character") {
		t.Fatalf("run empty char err = %v, want character validation", err)
	}
	if out.Len() != 0 {
		t.Fatalf("empty char wrote output %q, want none", out.String())
	}

	missingFont := filepath.Join(t.TempDir(), "missing.ttf")
	err := run([]string{"-font", missingFont, "-char", "A"}, &out)
	if err == nil {
		t.Fatal("run missing font returned nil error")
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing font err = %v, want os.ErrNotExist", err)
	}
	if !strings.Contains(out.String(), "Loading font: "+missingFont) {
		t.Fatalf("missing font output = %q, want loading line", out.String())
	}
}

func TestGetBBoxHandlesOutlineBounds(t *testing.T) {
	if minX, minY, maxX, maxY := getBBox(nil); minX != 0 || minY != 0 || maxX != 0 || maxY != 0 {
		t.Fatalf("nil bbox = %d,%d,%d,%d, want zeros", minX, minY, maxX, maxY)
	}

	outline := &core.Outline{
		Points: []api.Vector{
			{X: 10, Y: 20},
			{X: -5, Y: 30},
			{X: 100, Y: -40},
		},
		Tags:     []byte{1, 1, 1},
		Contours: []int{1},
	}
	minX, minY, maxX, maxY := getBBox(outline)
	if minX != -5 || minY != 20 || maxX != 10 || maxY != 30 {
		t.Fatalf("bbox first contour = %d,%d,%d,%d, want -5,20,10,30", minX, minY, maxX, maxY)
	}

	outline.Contours = []int{99}
	minX, minY, maxX, maxY = getBBox(outline)
	if minX != -5 || minY != -40 || maxX != 100 || maxY != 30 {
		t.Fatalf("bbox clamped contour = %d,%d,%d,%d, want -5,-40,100,30", minX, minY, maxX, maxY)
	}

	outline.Contours = []int{-1}
	minX, minY, maxX, maxY = getBBox(outline)
	if minX != 0 || minY != 0 || maxX != 0 || maxY != 0 {
		t.Fatalf("negative contour bbox = %d,%d,%d,%d, want zeros", minX, minY, maxX, maxY)
	}
}

func TestPrintASCIISkipsBlankRowsAndDoublesColumns(t *testing.T) {
	bitmap := &core.Bitmap{
		Rows:      2,
		Width:     3,
		Pitch:     3,
		Buffer:    []byte{0, 0, 0, 0, 255, 128},
		PixelMode: api.MODE_GRAY,
	}

	var out bytes.Buffer
	printASCII(&out, bitmap)
	if got, want := out.String(), "  @@==\n"; got != want {
		t.Fatalf("ASCII output = %q, want %q", got, want)
	}

	out.Reset()
	printASCII(&out, nil)
	if out.Len() != 0 {
		t.Fatalf("nil bitmap output = %q, want none", out.String())
	}
}

func TestRunProfileSelectionAndRendering(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"-profile", "unknown", "-char", "A"}, &out); err == nil || !strings.Contains(err.Error(), "unsupported render profile") {
		t.Fatalf("run invalid profile err = %v, want unsupported render profile error", err)
	}
	if out.Len() != 0 {
		t.Fatalf("invalid profile wrote output %q, want none", out.String())
	}

	fontPath := filepath.Join(t.TempDir(), "square.ttf")
	if err := os.WriteFile(fontPath, buildMinimalCLITTF(t), 0o600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	for _, profile := range []string{"freetype", "canvas2d"} {
		out.Reset()
		err := run([]string{"-font", fontPath, "-char", "A", "-size", "16", "-profile", profile}, &out)
		if err != nil {
			t.Fatalf("run(-profile %s) failed: %v", profile, err)
		}
		got := out.String()
		if !strings.Contains(got, "Profile: "+profile) {
			t.Fatalf("run(-profile %s) output missing profile header:\n%s", profile, got)
		}
		if !strings.Contains(got, "@@") {
			t.Fatalf("run(-profile %s) output missing rendered ASCII pixels:\n%s", profile, got)
		}
	}
}

func TestReadBoundedFontFileGuardsSizeAndRegularFiles(t *testing.T) {
	dir := t.TempDir()
	if _, err := readBoundedFontFile(dir, 1024); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("readBoundedFontFile(dir) err = %v, want non-regular error", err)
	}

	filePath := filepath.Join(dir, "font.bin")
	if err := os.WriteFile(filePath, bytes.Repeat([]byte("A"), 32), 0o600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	if _, err := readBoundedFontFile(filePath, 16); err == nil || !strings.Contains(err.Error(), "exceeds maximum size") {
		t.Fatalf("readBoundedFontFile(oversized) err = %v, want size limit error", err)
	}
	got, err := readBoundedFontFile(filePath, 32)
	if err != nil || len(got) != 32 {
		t.Fatalf("readBoundedFontFile(valid) = len %d err %v, want 32 nil", len(got), err)
	}
}

func TestRunEnforcesConsistentSizeAndRegularFileLimitsForFaceZero(t *testing.T) {
	dir := t.TempDir()
	var out bytes.Buffer
	if err := run([]string{"-font", dir, "-char", "A", "-face-index", "0"}, &out); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("run(dir, face-index=0) err = %v, want regular-file check", err)
	}

	fontPath := filepath.Join(dir, "square.ttf")
	fontBytes := buildMinimalCLITTF(t)
	if err := os.WriteFile(fontPath, fontBytes, 0o600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	origCap := maxCLIFontBytes
	maxCLIFontBytes = int64(len(fontBytes) - 1)
	t.Cleanup(func() { maxCLIFontBytes = origCap })

	out.Reset()
	if err := run([]string{"-font", fontPath, "-char", "A", "-face-index", "0"}, &out); err == nil || !strings.Contains(err.Error(), "exceeds maximum size") {
		t.Fatalf("run(oversized, face-index=0) err = %v, want size limit error", err)
	}
	out.Reset()
	if err := run([]string{"-font", fontPath, "-char", "A", "-face-index", "1"}, &out); err == nil || !strings.Contains(err.Error(), "exceeds maximum size") {
		t.Fatalf("run(oversized, face-index=1) err = %v, want size limit error", err)
	}
	out.Reset()
	if err := run([]string{"-font", fontPath, "-char", "A", "-face-index", "-1"}, &out); err == nil || !strings.Contains(err.Error(), "invalid face index") {
		t.Fatalf("run(negative face-index) err = %v, want invalid face index error", err)
	}
}

func TestPrintASCIIHandlesPackedMonoAndNegativePitch(t *testing.T) {
	mono := core.NewBitmapWithPixelMode(4, 2, api.MODE_MONO)
	mono.SetMonoPixel(0, 0, true)
	mono.SetMonoPixel(3, 0, true)
	mono.SetMonoPixel(1, 1, true)

	var out bytes.Buffer
	printASCII(&out, mono)
	if got, want := out.String(), "@@    @@\n  @@    \n"; got != want {
		t.Fatalf("packed mono ASCII = %q, want %q", got, want)
	}

	negPitch := &core.Bitmap{
		Rows:      2,
		Width:     3,
		Pitch:     -3,
		Buffer:    []byte{0, 255, 128, 0, 0, 0}, // bottom-up: row 1 is blank, row 0 is [0,255,128]
		PixelMode: api.MODE_GRAY,
	}
	out.Reset()
	printASCII(&out, negPitch)
	if got, want := out.String(), "  @@==\n"; got != want {
		t.Fatalf("negative pitch ASCII = %q, want %q", got, want)
	}
}

func buildMinimalCLITTF(t *testing.T) []byte {
	t.Helper()
	appendU16 := func(b *[]byte, v uint16) { *b = append(*b, byte(v>>8), byte(v)) }
	appendI16 := func(b *[]byte, v int16) { appendU16(b, uint16(v)) }
	appendU32 := func(b *[]byte, v uint32) { *b = append(*b, byte(v>>24), byte(v>>16), byte(v>>8), byte(v)) }

	const (
		upm     uint16 = 1000
		xMin    int16  = 100
		yMin    int16  = 0
		xMax    int16  = 700
		yMax    int16  = 700
		advance uint16 = 800
	)

	glyph1 := make([]byte, 0, 48)
	appendI16(&glyph1, 1)
	appendI16(&glyph1, xMin)
	appendI16(&glyph1, yMin)
	appendI16(&glyph1, xMax)
	appendI16(&glyph1, yMax)
	appendU16(&glyph1, 3)
	appendU16(&glyph1, 0)
	glyph1 = append(glyph1, 0x01, 0x01, 0x01, 0x01)
	appendI16(&glyph1, xMin)
	appendI16(&glyph1, xMax-xMin)
	appendI16(&glyph1, 0)
	appendI16(&glyph1, xMin-xMax)
	appendI16(&glyph1, yMin)
	appendI16(&glyph1, 0)
	appendI16(&glyph1, yMax-yMin)
	appendI16(&glyph1, 0)
	for len(glyph1)%4 != 0 {
		glyph1 = append(glyph1, 0)
	}

	head := make([]byte, 54)
	head[1] = 1
	head[12], head[13], head[14], head[15] = 0x5F, 0x0F, 0x3C, 0xF5
	binary.BigEndian.PutUint16(head[18:20], upm)
	head[50], head[51] = 0, 1

	maxp := make([]byte, 32)
	maxp[1] = 1
	maxp[4], maxp[5] = 0, 2

	hhea := make([]byte, 36)
	hhea[1] = 1
	binary.BigEndian.PutUint16(hhea[4:6], 800)
	desc := int16(-200)
	binary.BigEndian.PutUint16(hhea[6:8], uint16(desc))
	hhea[34], hhea[35] = 0, 2

	hmtx := make([]byte, 8)
	binary.BigEndian.PutUint16(hmtx[0:2], advance)
	binary.BigEndian.PutUint16(hmtx[4:6], advance)
	binary.BigEndian.PutUint16(hmtx[6:8], uint16(xMin))

	loca := make([]byte, 0, 12)
	appendU32(&loca, 0)
	appendU32(&loca, 0)
	appendU32(&loca, uint32(len(glyph1)))

	cmap := make([]byte, 0, 64)
	appendU16(&cmap, 0)
	appendU16(&cmap, 1)
	appendU16(&cmap, 3)
	appendU16(&cmap, 1)
	appendU32(&cmap, 12)
	appendU16(&cmap, 4)
	appendU16(&cmap, 32)
	appendU16(&cmap, 0)
	appendU16(&cmap, 4)
	appendU16(&cmap, 4)
	appendU16(&cmap, 1)
	appendU16(&cmap, 0)
	appendU16(&cmap, 65)
	appendU16(&cmap, 0xFFFF)
	appendU16(&cmap, 0)
	appendU16(&cmap, 65)
	appendU16(&cmap, 0xFFFF)
	appendI16(&cmap, -64)
	appendI16(&cmap, 1)
	appendU16(&cmap, 0)
	appendU16(&cmap, 0)

	type tbl struct {
		tag  string
		data []byte
	}
	tables := []tbl{
		{"cmap", cmap},
		{"glyf", glyph1},
		{"head", head},
		{"hhea", hhea},
		{"hmtx", hmtx},
		{"loca", loca},
		{"maxp", maxp},
	}

	out := make([]byte, 0, 512)
	appendU32(&out, 0x00010000)
	appendU16(&out, uint16(len(tables)))
	appendU16(&out, 64)
	appendU16(&out, 2)
	appendU16(&out, 48)

	offset := uint32(12 + len(tables)*16)
	for _, tb := range tables {
		out = append(out, tb.tag...)
		appendU32(&out, 0)
		appendU32(&out, offset)
		appendU32(&out, uint32(len(tb.data)))
		offset += uint32((len(tb.data) + 3) &^ 3)
	}
	for _, tb := range tables {
		out = append(out, tb.data...)
		for len(out)%4 != 0 {
			out = append(out, 0)
		}
	}
	return out
}
