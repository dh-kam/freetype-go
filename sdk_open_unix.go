//go:build unix

package freetype

import (
	"os"
	"syscall"
)

func openRegularFontFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
