package helper

import (
	"compress/bzip2"
	"compress/gzip"
	"compress/zlib"
	"errors"
	"io"

	"github.com/dh-kam/freetype-go/api"
	"github.com/dh-kam/freetype-go/core"
)

const (
	maxDecompressedStreamSize = 64 << 20
	maxDecodedFontSize        = 64 << 20
	maxCompressedFontDataSize = 64 << 20
	maxExactInitialAlloc      = 64 << 10
	maxConsecutiveZeroReads   = 100
)

var errDecompressedDataTooLarge = errors.New("decompressed data too large")

type readerAtStream struct {
	api.Stream
}

func (s readerAtStream) ReadAt(p []byte, off int64) (n int, err error) {
	return s.Stream.ReadAt(p, off)
}

func streamToReader(s api.Stream) io.Reader {
	return io.NewSectionReader(readerAtStream{s}, 0, s.Size())
}

func readAllLimited(r io.Reader, limit int64) ([]byte, error) {
	lr := &io.LimitedReader{R: r, N: limit + 1}
	data, err := io.ReadAll(lr)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errDecompressedDataTooLarge
	}
	return data, nil
}

// appendExactLimited reads up to exactSize bytes from r, appending them to dst,
// and verifies that no extra uncompressed bytes follow. It grows incrementally
// rather than preallocating exactSize upfront and bounds consecutive zero reads.
func appendExactLimited(dst []byte, r io.Reader, exactSize int64) ([]byte, int64, error) {
	if exactSize < 0 || exactSize > maxDecodedFontSize {
		return nil, 0, errDecompressedDataTooLarge
	}
	var chunk [32 << 10]byte
	var total int64
	zeroReads := 0
	for total < exactSize {
		rem := exactSize - total
		toRead := len(chunk)
		if rem < int64(toRead) {
			toRead = int(rem)
		}
		n, err := r.Read(chunk[:toRead])
		if n > 0 {
			dst = append(dst, chunk[:n]...)
			total += int64(n)
			zeroReads = 0
		}
		if err == io.EOF {
			return dst, total, nil
		}
		if err != nil {
			return nil, total, err
		}
		if n == 0 {
			zeroReads++
			if zeroReads >= maxConsecutiveZeroReads {
				return nil, total, io.ErrNoProgress
			}
		}
	}
	var extra [1]byte
	zeroReads = 0
	for {
		m, err := r.Read(extra[:])
		if m > 0 {
			return nil, total, errDecompressedDataTooLarge
		}
		if err == io.EOF {
			return dst, total, nil
		}
		if err != nil {
			return nil, total, err
		}
		zeroReads++
		if zeroReads >= maxConsecutiveZeroReads {
			return nil, total, io.ErrNoProgress
		}
	}
}

// readExactLimited reads up to exactSize bytes incrementally and verifies that
// no extra uncompressed bytes follow.
func readExactLimited(r io.Reader, exactSize int64) ([]byte, error) {
	if exactSize < 0 || exactSize > maxDecodedFontSize {
		return nil, errDecompressedDataTooLarge
	}
	initCap := exactSize
	if initCap > maxExactInitialAlloc {
		initCap = maxExactInitialAlloc
	}
	dst := make([]byte, 0, int(initCap))
	data, _, err := appendExactLimited(dst, r, exactSize)
	return data, err
}

// NewGzipStream wraps the input stream and transparently decompresses it using gzip.
func NewGzipStream(in api.Stream) (api.Stream, error) {
	if in == nil {
		return nil, errors.New("nil stream")
	}
	r, err := gzip.NewReader(streamToReader(in))
	if err != nil {
		return nil, err
	}
	defer r.Close()

	data, err := readAllLimited(r, maxDecompressedStreamSize)
	if err != nil {
		return nil, err
	}
	return core.NewMemoryStream(data), nil
}

// NewBzip2Stream wraps the input stream and transparently decompresses it using bzip2.
func NewBzip2Stream(in api.Stream) (api.Stream, error) {
	if in == nil {
		return nil, errors.New("nil stream")
	}
	r := bzip2.NewReader(streamToReader(in))
	data, err := readAllLimited(r, maxDecompressedStreamSize)
	if err != nil {
		return nil, err
	}
	return core.NewMemoryStream(data), nil
}

// NewZlibStream wraps the input stream and transparently decompresses it using zlib.
func NewZlibStream(in api.Stream) (api.Stream, error) {
	if in == nil {
		return nil, errors.New("nil stream")
	}
	r, err := zlib.NewReader(streamToReader(in))
	if err != nil {
		return nil, err
	}
	defer r.Close()

	data, err := readAllLimited(r, maxDecompressedStreamSize)
	if err != nil {
		return nil, err
	}
	return core.NewMemoryStream(data), nil
}
