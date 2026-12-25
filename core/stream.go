package core

import (
	"errors"
	"io"
	"os"

	"github.com/dh-kam/freetype-go/api"
)

// MemoryStream implements api.Stream using a byte slice.
type MemoryStream struct {
	data []byte
}

func NewMemoryStream(data []byte) *MemoryStream {
	return &MemoryStream{data: data}
}

func (s *MemoryStream) ReadAt(p []byte, off int64) (int, error) {
	if s == nil {
		return 0, ErrInvalidStream
	}
	if off < 0 {
		return 0, errors.New("negative offset")
	}
	if off >= int64(len(s.data)) {
		return 0, io.EOF
	}
	n := copy(p, s.data[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (s *MemoryStream) Size() int64 {
	if s == nil {
		return 0
	}
	return int64(len(s.data))
}

// Bytes returns the underlying byte slice backing this MemoryStream.
// Callers must treat the returned slice as read-only.
func (s *MemoryStream) Bytes() []byte {
	if s == nil {
		return nil
	}
	return s.data
}

// FileStream implements api.Stream using an os.File.
type FileStream struct {
	file *os.File
	size int64
}

func NewFileStream(file *os.File) (*FileStream, error) {
	if file == nil {
		return nil, ErrInvalidStream
	}
	stat, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !stat.Mode().IsRegular() {
		return nil, errors.New("core: stream file is not a regular file")
	}
	size := stat.Size()
	if size < 0 {
		return nil, errors.New("core: negative stream file size")
	}
	return &FileStream{
		file: file,
		size: size,
	}, nil
}

func (s *FileStream) ReadAt(p []byte, off int64) (int, error) {
	if s == nil || s.file == nil {
		return 0, ErrInvalidStream
	}
	return s.file.ReadAt(p, off)
}

func (s *FileStream) Size() int64 {
	if s == nil {
		return 0
	}
	return s.size
}

// Type1FontPath returns the filesystem path backing this stream, when known.
func (s *FileStream) Type1FontPath() string {
	if s == nil || s.file == nil {
		return ""
	}
	return s.file.Name()
}

var _ api.Stream = (*MemoryStream)(nil)
var _ api.Stream = (*FileStream)(nil)
