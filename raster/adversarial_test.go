package raster

import (
	"bytes"
	"sync"
	"testing"

	"github.com/dh-kam/freetype-go/api"
)

func TestSmoothRasterizer_ConcurrentRenderSafe(t *testing.T) {
	r := NewSmoothRasterizer()
	outline := &mockOutline{
		points: []api.Vector{
			{X: 4 * 64, Y: 4 * 64},
			{X: 28 * 64, Y: 4 * 64},
			{X: 20 * 64, Y: 28 * 64},
			{X: 8 * 64, Y: 24 * 64},
		},
		tags:     []byte{1, 0, 1, 1},
		contours: []int{3},
	}

	ref := &mockBitmap{
		rows:   32,
		width:  32,
		pitch:  32,
		buffer: make([]byte, 32*32),
	}
	if err := r.Render(outline, ref); err != nil {
		t.Fatalf("reference Render failed: %v", err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 16)
	mismatch := make(chan bool, 16)
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for iter := 0; iter < 25; iter++ {
				bmp := &mockBitmap{
					rows:   32,
					width:  32,
					pitch:  32,
					buffer: make([]byte, 32*32),
				}
				if err := r.Render(outline, bmp); err != nil {
					errs <- err
					return
				}
				if !bytes.Equal(bmp.buffer, ref.buffer) {
					mismatch <- true
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	close(mismatch)

	for err := range errs {
		t.Fatalf("concurrent Render error: %v", err)
	}
	for range mismatch {
		t.Fatal("concurrent Render produced nondeterministic pixel buffer")
	}
}
