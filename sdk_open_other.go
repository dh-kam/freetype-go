//go:build !unix

package freetype

import "os"

func openRegularFontFile(path string) (*os.File, error) {
	return os.Open(path)
}
