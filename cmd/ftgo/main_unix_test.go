//go:build unix

package main

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestReadBoundedFontFileRejectsFIFONonBlocking(t *testing.T) {
	fifoPath := filepath.Join(t.TempDir(), "font.ttf")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Skipf("mkfifo unsupported in this environment: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		_, readErr := readBoundedFontFile(fifoPath, maxCLIFontBytes)
		done <- readErr
	}()

	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("readBoundedFontFile(FIFO) err = %v, want non-regular file error", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("readBoundedFontFile(FIFO) blocked indefinitely instead of rejecting non-regular file")
	}
}
