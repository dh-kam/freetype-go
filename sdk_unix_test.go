//go:build unix

package freetype_test

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"

	freetype "github.com/dh-kam/freetype-go"
)

func TestSDKLoadFaceFromFileRejectsFIFONonBlocking(t *testing.T) {
	eng, err := freetype.NewFreeType()
	if err != nil {
		t.Fatalf("NewFreeType() failed: %v", err)
	}

	fifoPath := filepath.Join(t.TempDir(), "font.ttf")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Skipf("mkfifo unsupported in this environment: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		_, loadErr := eng.LoadFaceFromFile(fifoPath)
		done <- loadErr
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("LoadFaceFromFile(FIFO) succeeded, want non-regular file error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("LoadFaceFromFile(FIFO) blocked indefinitely instead of rejecting non-regular file")
	}
}
