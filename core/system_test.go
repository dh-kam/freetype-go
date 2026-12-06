package core

import (
	"sync"
	"testing"

	"github.com/dh-kam/freetype-go/api"
)

func TestNewSystem(t *testing.T) {
	sys := NewSystem()
	if sys == nil {
		t.Fatal("NewSystem() returned nil")
	}

	math := sys.Math()
	if math == nil {
		t.Error("sys.Math() returned nil")
	}

	if sys.Rasterizer() != nil {
		t.Error("sys.Rasterizer() should be nil")
	}

	if sys.Hinter() != nil {
		t.Error("sys.Hinter() should be nil")
	}
}

type taggedImageDecoder struct{ id uint64 }

func (d *taggedImageDecoder) Decode(data []byte) (*api.Image, error) { return nil, nil }

type taggedRasterizer struct{ id uint64 }

func (r *taggedRasterizer) Render(outline api.Outline, bitmap api.Bitmap) error { return nil }
func (r *taggedRasterizer) SetLCDFilter(filterType int)                         {}

func TestSystemGenerationStateConsistencyConcurrent(t *testing.T) {
	sys := NewSystemWithServices(nil, nil, nil)

	const iterations = 200
	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		for i := uint64(1); i <= iterations; i++ {
			sys.SetImageDecoder(&taggedImageDecoder{id: i})
			sys.SetRasterizer(&taggedRasterizer{id: i})
		}
	}()

	go func() {
		defer wg.Done()
		var lastDecGen, lastRenGen uint64
		for i := 0; i < iterations*2; i++ {
			dec, decGen := sys.ImageDecoderState()
			if decGen < lastDecGen {
				t.Errorf("ImageDecoderGeneration regressed: %d < %d", decGen, lastDecGen)
			}
			lastDecGen = decGen
			if td, ok := dec.(*taggedImageDecoder); ok && td.id != decGen {
				t.Errorf("inconsistent ImageDecoderState: decoder.id=%d gen=%d", td.id, decGen)
			}

			_, ras, renGen := sys.RendererState()
			if renGen < lastRenGen {
				t.Errorf("RendererGeneration regressed: %d < %d", renGen, lastRenGen)
			}
			lastRenGen = renGen
			if tr, ok := ras.(*taggedRasterizer); ok && tr.id != renGen {
				t.Errorf("inconsistent RendererState: rasterizer.id=%d gen=%d", tr.id, renGen)
			}
		}
	}()

	wg.Wait()
	if got := sys.ImageDecoderGeneration(); got != iterations {
		t.Fatalf("final ImageDecoderGeneration = %d, want %d", got, iterations)
	}
	if got := sys.RendererGeneration(); got != iterations {
		t.Fatalf("final RendererGeneration = %d, want %d", got, iterations)
	}
}
