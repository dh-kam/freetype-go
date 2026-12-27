package core

import (
	"errors"
	"io"
	"math"
	"os"
	"testing"

	"github.com/dh-kam/freetype-go/api"
)

func TestMemoryStreamReadAtAndSize(t *testing.T) {
	stream := NewMemoryStream([]byte("abc"))
	buf := make([]byte, 2)

	n, err := stream.ReadAt(buf, 1)
	if err != nil {
		t.Fatalf("ReadAt full read failed: %v", err)
	}
	if n != 2 || string(buf) != "bc" {
		t.Fatalf("ReadAt full read = n %d buf %q, want 2 bc", n, string(buf))
	}

	n, err = stream.ReadAt(buf, 2)
	if !errors.Is(err, io.EOF) || n != 1 || buf[0] != 'c' {
		t.Fatalf("partial ReadAt = n %d err %v buf %q, want 1 EOF c", n, err, string(buf))
	}
	if _, err := stream.ReadAt(buf, -1); err == nil {
		t.Fatal("negative offset returned nil error")
	}
	if _, err := stream.ReadAt(buf, 3); !errors.Is(err, io.EOF) {
		t.Fatalf("past-end ReadAt err = %v, want EOF", err)
	}
	if stream.Size() != 3 {
		t.Fatalf("Size = %d, want 3", stream.Size())
	}
}

func TestFileStreamReadAtAndSize(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "font-*.bin")
	if err != nil {
		t.Fatalf("CreateTemp failed: %v", err)
	}
	if _, err := file.WriteString("font"); err != nil {
		t.Fatalf("WriteString failed: %v", err)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		t.Fatalf("Seek failed: %v", err)
	}

	stream, err := NewFileStream(file)
	if err != nil {
		t.Fatalf("NewFileStream failed: %v", err)
	}
	if stream.Size() != 4 {
		t.Fatalf("Size = %d, want 4", stream.Size())
	}
	if stream.Type1FontPath() != file.Name() {
		t.Fatalf("Type1FontPath = %q, want %q", stream.Type1FontPath(), file.Name())
	}

	buf := make([]byte, 2)
	n, err := stream.ReadAt(buf, 1)
	if err != nil || n != 2 || string(buf) != "on" {
		t.Fatalf("ReadAt = n %d err %v buf %q, want 2 nil on", n, err, string(buf))
	}

	// Non-regular files (directories) and nil files must be rejected by NewFileStream.
	if _, err := NewFileStream(nil); err == nil {
		t.Fatal("NewFileStream(nil) returned nil error")
	}
	dirFile, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open temp dir failed: %v", err)
	}
	defer dirFile.Close()
	if _, err := NewFileStream(dirFile); err == nil {
		t.Fatal("NewFileStream(directory) returned nil error")
	}

	// Nil receiver guards on MemoryStream and FileStream.
	var nilMem *MemoryStream
	if nilMem.Size() != 0 || nilMem.Bytes() != nil {
		t.Fatal("nil MemoryStream Size/Bytes returned unexpected values")
	}
	if _, err := nilMem.ReadAt(buf, 0); !errors.Is(err, ErrInvalidStream) {
		t.Fatalf("nil MemoryStream.ReadAt err = %v, want ErrInvalidStream", err)
	}
	var nilFile *FileStream
	if nilFile.Size() != 0 || nilFile.Type1FontPath() != "" {
		t.Fatal("nil FileStream Size/Type1FontPath returned unexpected values")
	}
	if _, err := nilFile.ReadAt(buf, 0); !errors.Is(err, ErrInvalidStream) {
		t.Fatalf("nil FileStream.ReadAt err = %v, want ErrInvalidStream", err)
	}
}

func TestOutlineScaleTranslateAndAccessors(t *testing.T) {
	outline := &Outline{
		Points:   []api.Vector{{X: 64, Y: -128}, {X: -32, Y: 96}},
		Tags:     []byte{1, 0},
		Contours: []int{1},
	}

	if len(outline.GetPoints()) != 2 || len(outline.GetTags()) != 2 || len(outline.GetContours()) != 1 {
		t.Fatal("outline accessors returned unexpected lengths")
	}

	outline.Scale(2<<16, 1<<15)
	outline.Translate(10, -20)

	want := []api.Vector{{X: 138, Y: -84}, {X: -54, Y: 28}}
	for i, got := range outline.Points {
		if got != want[i] {
			t.Fatalf("point %d = %+v, want %+v", i, got, want[i])
		}
	}
}

func TestOutlineNilSafetyRoundingAndSaturation(t *testing.T) {
	var nilOutline *Outline
	if nilOutline.GetPoints() != nil || nilOutline.GetTags() != nil || nilOutline.GetContours() != nil || nilOutline.GetFlags() != 0 || nilOutline.Clone() != nil {
		t.Fatal("nil Outline getters/Clone returned unexpected non-zero values")
	}
	nilOutline.Scale(1<<16, 1<<16)
	nilOutline.Translate(10, 20)
	nilOutline.Transform(&api.Matrix{XX: 1 << 16, YY: 1 << 16})

	var nilBitmap *Bitmap
	if nilBitmap.GetRows() != 0 || nilBitmap.GetWidth() != 0 || nilBitmap.GetPitch() != 0 ||
		nilBitmap.GetBuffer() != nil || nilBitmap.GetPixelMode() != 0 ||
		nilBitmap.GetLeft() != 0 || nilBitmap.GetTop() != 0 ||
		nilBitmap.HasPlacement() || nilBitmap.IsPackedMono() || nilBitmap.Clone() != nil {
		t.Fatal("nil Bitmap getters/Clone returned unexpected non-zero values")
	}
	nilBitmap.SetPlacement(1, 2)
	nilBitmap.SetPixelMode(api.MODE_GRAY)

	// Rounding in Transform: 1 * 0.5 -> 1, -1 * 0.5 -> -1.
	rounded := &Outline{
		Points: []api.Vector{{X: 1, Y: -1}},
	}
	rounded.Transform(&api.Matrix{XX: 0x8000, YY: 0x8000})
	if rounded.Points[0].X != 1 || rounded.Points[0].Y != -1 {
		t.Fatalf("rounded Transform = %+v, want {1 -1}", rounded.Points[0])
	}

	// Saturation in Translate and Transform.
	sat := &Outline{
		Points: []api.Vector{{X: math.MaxInt32 - 5, Y: math.MinInt32 + 5}},
	}
	sat.Translate(100, -100)
	if sat.Points[0].X != math.MaxInt32 || sat.Points[0].Y != math.MinInt32 {
		t.Fatalf("saturated Translate = %+v, want {%d %d}", sat.Points[0], math.MaxInt32, math.MinInt32)
	}

	satTransform := &Outline{
		Points: []api.Vector{{X: 1 << 30, Y: -1 << 30}},
	}
	satTransform.Transform(&api.Matrix{XX: 4 << 16, YY: 4 << 16})
	if satTransform.Points[0].X != math.MaxInt32 || satTransform.Points[0].Y != math.MinInt32 {
		t.Fatalf("saturated Transform = %+v, want {%d %d}", satTransform.Points[0], math.MaxInt32, math.MinInt32)
	}
}

func TestSystemImageDecoderRoundTrip(t *testing.T) {
	sys := NewSystemWithServices(nil, nil, nil)
	decoder := coreTestImageDecoder{}

	if sys.GetImageDecoder() != nil {
		t.Fatal("new system returned image decoder")
	}
	sys.SetImageDecoder(decoder)
	if sys.GetImageDecoder() != decoder {
		t.Fatal("GetImageDecoder did not return configured decoder")
	}
}

type coreTestImageDecoder struct{}

func (coreTestImageDecoder) Decode(data []byte) (*api.Image, error) {
	return &api.Image{Width: len(data), Height: 1, Pixels: data}, nil
}
