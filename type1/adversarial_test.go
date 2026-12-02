package type1

import (
	"sync"
	"testing"

	"github.com/dh-kam/freetype-go/api"
)

func TestType1Face_ConcurrentOperationsSafe(t *testing.T) {
	data := testType1FacePFA()
	driver := NewLoader(nil)
	face, err := driver.LoadFace(type1TestStream{data: data})
	if err != nil {
		t.Fatalf("LoadFace failed: %v", err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		px := 16 + g*4
		go func(size int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				if err := face.SetPixelSizes(size, size); err != nil {
					errs <- err
					return
				}
				if _, err := face.LoadGlyph(1, api.LoadDefault); err != nil {
					errs <- err
					return
				}
				if _, _, err := face.GetGlyphMetrics(1); err != nil {
					errs <- err
					return
				}
			}
		}(px)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Type1 Face error: %v", err)
	}
}
