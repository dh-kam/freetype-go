//go:build !unix

package main

import "os"

func openRegularFontFile(path string) (*os.File, error) {
	return os.Open(path)
}
