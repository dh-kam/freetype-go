//go:build !unix

package type1

import "os"

func openDiscoveredCompanionFileHandle(root *os.Root, name string) (*os.File, error) {
	return root.Open(name)
}

func openExplicitCompanionFileHandle(path string) (*os.File, error) {
	return os.Open(path)
}

func isSymlinkOpenError(error) bool {
	return false
}
