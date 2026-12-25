//go:build unix

package type1

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestCompanionMetrics_UnixFIFONonBlockingAndExplicitSymlinkRejected(t *testing.T) {
	t.Run("explicit_fifo_fails_without_blocking", func(t *testing.T) {
		dir := t.TempDir()
		fifoPath := filepath.Join(dir, "trap.afm")
		if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
			t.Skipf("mkfifo unsupported: %v", err)
		}
		if _, err := ReadCompanionMetricsFiles(fifoPath, "", [256]string{}); err == nil {
			t.Fatal("expected FIFO path to fail ReadCompanionMetricsFiles")
		}
	})

	t.Run("discovered_fifo_ignored_without_blocking", func(t *testing.T) {
		dir := t.TempDir()
		fontPath := filepath.Join(dir, "Demo.pfb")
		if err := os.WriteFile(fontPath, []byte("font"), 0o600); err != nil {
			t.Fatalf("WriteFile font failed: %v", err)
		}
		fifoPath := filepath.Join(dir, "Demo.afm")
		if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
			t.Skipf("mkfifo unsupported: %v", err)
		}
		metrics, err := ReadCompanionMetricsForFont(fontPath, [256]string{})
		if err != nil {
			t.Fatalf("ReadCompanionMetricsForFont failed: %v", err)
		}
		if metrics.AFM != nil {
			t.Fatal("expected FIFO companion to be ignored")
		}
	})

	t.Run("explicit_symlink_rejected", func(t *testing.T) {
		dir := t.TempDir()
		realAFM := filepath.Join(dir, "real.afm")
		if err := os.WriteFile(realAFM, []byte("StartFontMetrics 4.1\nFontName Real\nEndFontMetrics\n"), 0o600); err != nil {
			t.Fatalf("WriteFile AFM failed: %v", err)
		}
		linkAFM := filepath.Join(dir, "link.afm")
		if err := os.Symlink(realAFM, linkAFM); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		if _, err := ReadCompanionMetricsFiles(linkAFM, "", [256]string{}); err == nil {
			t.Fatal("expected explicit symlink AFM path to be rejected with O_NOFOLLOW")
		}
	})
}
