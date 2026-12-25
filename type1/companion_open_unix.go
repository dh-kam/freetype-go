//go:build unix

package type1

import (
	"errors"
	"os"
	"syscall"
)

func openDiscoveredCompanionFileHandle(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
}

func openExplicitCompanionFileHandle(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
}

func isSymlinkOpenError(err error) bool {
	return errors.Is(err, syscall.ELOOP)
}
