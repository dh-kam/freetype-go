package type1

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// FontPathStream is an optional interface for streams that can report the
// filesystem path of the Type 1 font data they expose.
//
// LoadFace uses this path, when present and non-empty, to discover adjacent
// same-stem AFM and PFM companion metrics. Plain memory streams and streams
// that do not implement this interface keep the existing no-auto-attach
// behavior.
type FontPathStream interface {
	Type1FontPath() string
}

const (
	maxAFMBytes int64 = 16 << 20
	maxPFMBytes int64 = 1 << 20
)

func readLimitedCompanionBytes(r io.Reader, maxBytes int64, kind string) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("type1: %s exceeds maximum size of %d bytes", kind, maxBytes)
	}
	return data, nil
}

// ReadAFM reads and parses an Adobe Font Metrics companion file.
//
// The returned AFM can be attached to a Face with SetAFM.
func ReadAFM(r io.Reader) (*AFM, error) {
	if r == nil {
		return nil, errors.New("type1: nil AFM reader")
	}
	data, err := readLimitedCompanionBytes(r, maxAFMBytes, "AFM companion metrics")
	if err != nil {
		return nil, err
	}
	return ParseAFM(data)
}

// ReadPFM reads and parses a Windows Printer Font Metrics companion file.
//
// The returned PFM can be attached to a Face with SetPFM.
func ReadPFM(r io.Reader) (*PFM, error) {
	if r == nil {
		return nil, errors.New("type1: nil PFM reader")
	}
	data, err := readLimitedCompanionBytes(r, maxPFMBytes, "PFM companion metrics")
	if err != nil {
		return nil, err
	}
	return ParsePFM(data)
}

// ReadCompanionMetrics reads optional AFM and PFM companion metric files.
//
// A nil AFM or PFM reader means that companion file is absent and is not an
// error. Non-nil readers are parsed with ReadAFM and ReadPFM. The returned
// metrics use encoding for glyph-name lookups and can be queried directly or
// attached to a Face with SetCompanionMetrics.
func ReadCompanionMetrics(afm io.Reader, pfm io.Reader, encoding [256]string) (*CompanionMetrics, error) {
	metrics := &CompanionMetrics{Encoding: encoding}

	if afm != nil {
		parsed, err := ReadAFM(afm)
		if err != nil {
			return nil, fmt.Errorf("type1: read AFM companion metrics: %w", err)
		}
		metrics.AFM = parsed
	}
	if pfm != nil {
		parsed, err := ReadPFM(pfm)
		if err != nil {
			return nil, fmt.Errorf("type1: read PFM companion metrics: %w", err)
		}
		metrics.PFM = parsed
	}

	return metrics, nil
}

// ReadCompanionMetricsFiles reads optional AFM and PFM companion metric files
// from explicit filesystem paths.
//
// An empty path means the corresponding companion file is absent and is not an
// error. Non-empty paths are opened and parsed as supplied; this helper does
// not discover or infer companion files from a Type 1 font path. The returned
// metrics use encoding for glyph-name lookups and can be queried directly or
// attached to a Face with SetCompanionMetrics.
func ReadCompanionMetricsFiles(afmPath, pfmPath string, encoding [256]string) (*CompanionMetrics, error) {
	metrics := &CompanionMetrics{Encoding: encoding}

	if afmPath != "" {
		parsed, err := readAFMFile(afmPath)
		if err != nil {
			return nil, err
		}
		metrics.AFM = parsed
	}
	if pfmPath != "" {
		parsed, err := readPFMFile(pfmPath)
		if err != nil {
			return nil, err
		}
		metrics.PFM = parsed
	}

	return metrics, nil
}

func splitCompanionFontPath(fontPath string) (dir, baseStem string, err error) {
	if fontPath == "" {
		return "", "", errors.New("type1: empty Type 1 font path")
	}
	if strings.HasSuffix(fontPath, string(os.PathSeparator)) || strings.HasSuffix(fontPath, "/") {
		return "", "", fmt.Errorf("type1: invalid Type 1 font path %q", fontPath)
	}
	baseName := filepath.Base(fontPath)
	if baseName == "" || baseName == "." || baseName == ".." {
		return "", "", fmt.Errorf("type1: invalid Type 1 font path %q", fontPath)
	}
	baseStem = strings.TrimSuffix(baseName, filepath.Ext(baseName))
	if baseStem == "" || baseStem == "." || baseStem == ".." {
		return "", "", fmt.Errorf("type1: empty Type 1 companion stem for %q", fontPath)
	}
	return filepath.Dir(fontPath), baseStem, nil
}

// DiscoverCompanionMetricsFiles finds optional AFM and PFM companion metric
// files adjacent to a Type 1 font path.
//
// Discovery probes files with the same stem as fontPath and .afm/.AFM and
// .pfm/.PFM extensions. Missing companion files are not errors.
func DiscoverCompanionMetricsFiles(fontPath string) (afmPath, pfmPath string, err error) {
	dir, baseStem, err := splitCompanionFontPath(fontPath)
	if err != nil {
		return "", "", err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", "", nil
		}
		return "", "", fmt.Errorf("type1: open companion metrics directory %q: %w", dir, err)
	}
	defer root.Close()

	afmPath, err = discoverCompanionMetricFileInRoot(root, dir, baseStem, ".afm")
	if err != nil {
		return "", "", err
	}
	pfmPath, err = discoverCompanionMetricFileInRoot(root, dir, baseStem, ".pfm")
	if err != nil {
		return "", "", err
	}
	return afmPath, pfmPath, nil
}

// ReadCompanionMetricsForFont reads optional AFM and PFM companion metric files
// discovered next to fontPath.
//
// The returned metrics use encoding for glyph-name lookups and can be queried
// directly or attached to a Face with SetCompanionMetrics.
func ReadCompanionMetricsForFont(fontPath string, encoding [256]string) (*CompanionMetrics, error) {
	dir, baseStem, err := splitCompanionFontPath(fontPath)
	if err != nil {
		return nil, err
	}
	metrics := &CompanionMetrics{Encoding: encoding}
	root, err := os.OpenRoot(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return metrics, nil
		}
		return nil, fmt.Errorf("type1: open companion metrics directory %q: %w", dir, err)
	}
	defer root.Close()

	afmFile, afmPath, err := openDiscoveredCompanionFile(root, dir, baseStem, ".afm", maxAFMBytes, "AFM")
	if err != nil {
		return nil, err
	}
	if afmFile != nil {
		afm, readErr := ReadAFM(afmFile)
		_ = afmFile.Close()
		if readErr != nil {
			return nil, fmt.Errorf("type1: read AFM companion metrics %q: %w", afmPath, readErr)
		}
		metrics.AFM = afm
	}

	pfmFile, pfmPath, err := openDiscoveredCompanionFile(root, dir, baseStem, ".pfm", maxPFMBytes, "PFM")
	if err != nil {
		return nil, err
	}
	if pfmFile != nil {
		pfm, readErr := ReadPFM(pfmFile)
		_ = pfmFile.Close()
		if readErr != nil {
			return nil, fmt.Errorf("type1: read PFM companion metrics %q: %w", pfmPath, readErr)
		}
		metrics.PFM = pfm
	}

	return metrics, nil
}

func readCompanionMetricsForStream(stream interface{}, encoding [256]string) (*CompanionMetrics, bool, error) {
	pathStream, ok := stream.(FontPathStream)
	if !ok {
		return nil, false, nil
	}
	fontPath := pathStream.Type1FontPath()
	if fontPath == "" {
		return nil, false, nil
	}

	metrics, err := ReadCompanionMetricsForFont(fontPath, encoding)
	if err != nil {
		return nil, true, err
	}
	return metrics, true, nil
}

// SetCompanionMetricsFiles reads optional AFM and PFM companion metric files
// from explicit filesystem paths and attaches them to the face.
//
// Empty paths have the same meaning as ReadCompanionMetricsFiles: the
// corresponding companion file is absent and is not an error. Paths are opened
// exactly as supplied; this helper does not discover companion files from a
// Type 1 font path or probe alternate extensions.
func (f *Face) SetCompanionMetricsFiles(afmPath, pfmPath string, encoding [256]string) error {
	metrics, err := ReadCompanionMetricsFiles(afmPath, pfmPath, encoding)
	if err != nil {
		return err
	}
	f.SetCompanionMetrics(metrics)
	return nil
}

// SetCompanionMetricsForFont reads optional AFM and PFM companion metric files
// discovered next to fontPath and attaches them to the face.
func (f *Face) SetCompanionMetricsForFont(fontPath string) error {
	if f == nil || f.font == nil {
		return errors.New("type1: nil Type 1 face")
	}
	metrics, err := ReadCompanionMetricsForFont(fontPath, f.font.Encoding)
	if err != nil {
		return err
	}
	f.SetCompanionMetrics(metrics)
	return nil
}

func validateCompanionRegularFile(f *os.File, path string, maxBytes int64, kind string) error {
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("type1: stat %s companion metrics %q: %w", kind, path, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("type1: read %s companion metrics %q: not a regular file", kind, path)
	}
	if info.Size() > maxBytes {
		return fmt.Errorf("type1: read %s companion metrics %q: file size %d exceeds maximum %d", kind, path, info.Size(), maxBytes)
	}
	return nil
}

func validateExplicitCompanionPath(path, kind string) error {
	if strings.HasSuffix(path, string(os.PathSeparator)) || strings.HasSuffix(path, "/") {
		return fmt.Errorf("type1: invalid %s companion metrics path %q", kind, path)
	}
	base := filepath.Base(path)
	if base == "" || base == "." || base == ".." {
		return fmt.Errorf("type1: invalid %s companion metrics path %q", kind, path)
	}
	return nil
}

func readAFMFile(path string) (*AFM, error) {
	if err := validateExplicitCompanionPath(path, "AFM"); err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("type1: open AFM companion metrics %q: %w", path, err)
	}
	defer f.Close()

	if err := validateCompanionRegularFile(f, path, maxAFMBytes, "AFM"); err != nil {
		return nil, err
	}

	afm, err := ReadAFM(f)
	if err != nil {
		return nil, fmt.Errorf("type1: read AFM companion metrics %q: %w", path, err)
	}
	return afm, nil
}

func readPFMFile(path string) (*PFM, error) {
	if err := validateExplicitCompanionPath(path, "PFM"); err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("type1: open PFM companion metrics %q: %w", path, err)
	}
	defer f.Close()

	if err := validateCompanionRegularFile(f, path, maxPFMBytes, "PFM"); err != nil {
		return nil, err
	}

	pfm, err := ReadPFM(f)
	if err != nil {
		return nil, fmt.Errorf("type1: read PFM companion metrics %q: %w", path, err)
	}
	return pfm, nil
}

func discoverCompanionMetricFileInRoot(root *os.Root, dir, baseStem, ext string) (string, error) {
	for _, name := range companionMetricFileCandidates(baseStem, ext) {
		info, err := root.Lstat(name)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return "", fmt.Errorf("type1: probe companion metrics %q: %w", filepath.Join(dir, name), err)
		}
		if !info.Mode().IsRegular() {
			continue
		}
		return filepath.Join(dir, name), nil
	}
	return "", nil
}

func openDiscoveredCompanionFile(root *os.Root, dir, baseStem, ext string, maxBytes int64, kind string) (*os.File, string, error) {
	for _, name := range companionMetricFileCandidates(baseStem, ext) {
		fullPath := filepath.Join(dir, name)
		linfo, err := root.Lstat(name)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, "", fmt.Errorf("type1: probe companion metrics %q: %w", fullPath, err)
		}
		if !linfo.Mode().IsRegular() {
			continue
		}
		f, err := root.Open(name)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, "", fmt.Errorf("type1: open %s companion metrics %q: %w", kind, fullPath, err)
		}
		finfo, err := f.Stat()
		if err != nil {
			_ = f.Close()
			return nil, "", fmt.Errorf("type1: stat %s companion metrics %q: %w", kind, fullPath, err)
		}
		if !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
			_ = f.Close()
			continue
		}
		if finfo.Size() > maxBytes {
			_ = f.Close()
			return nil, "", fmt.Errorf("type1: read %s companion metrics %q: file size %d exceeds maximum %d", kind, fullPath, finfo.Size(), maxBytes)
		}
		return f, fullPath, nil
	}
	return nil, "", nil
}

func discoverCompanionMetricFile(stem, ext string) (string, error) {
	base := filepath.Base(stem)
	if stem == "" || strings.HasSuffix(stem, string(os.PathSeparator)) || strings.HasSuffix(stem, "/") || base == "" || base == "." || base == ".." {
		return "", fmt.Errorf("type1: invalid companion metrics stem %q", stem)
	}
	for _, path := range companionMetricFileCandidates(stem, ext) {
		info, err := os.Lstat(path)
		if err == nil {
			if !info.Mode().IsRegular() {
				continue
			}
			return path, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("type1: probe companion metrics %q: %w", path, err)
		}
	}
	return "", nil
}

func companionMetricFileCandidates(stem, ext string) []string {
	upperExt := strings.ToUpper(ext)
	if upperExt == ext {
		return []string{stem + ext}
	}
	return []string{stem + ext, stem + upperExt}
}
