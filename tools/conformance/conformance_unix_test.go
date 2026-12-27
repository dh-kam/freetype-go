//go:build unix

package main

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestConformanceFileReadersRejectFIFONonBlocking(t *testing.T) {
	fifoPath := filepath.Join(t.TempDir(), "font.ttf")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Skipf("mkfifo unsupported in this environment: %v", err)
	}

	check := func(name string, fn func() error) {
		t.Helper()
		done := make(chan error, 1)
		go func() {
			done <- fn()
		}()
		select {
		case err := <-done:
			if err == nil || !strings.Contains(err.Error(), "not a regular file") {
				t.Fatalf("%s(FIFO) err = %v, want non-regular file error", name, err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s(FIFO) blocked indefinitely", name)
		}
	}

	check("readBoundedRegularFile", func() error {
		_, err := readBoundedRegularFile(fifoPath, maxConformanceFontBytes)
		return err
	})
	check("openFileStream", func() error {
		_, closeFn, err := openFileStream(fifoPath)
		if closeFn != nil {
			closeFn()
		}
		return err
	})
	check("buildSourceInfo", func() error {
		_, err := buildSourceInfo(fifoPath)
		return err
	})
}
