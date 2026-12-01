// Package archive extracts a single executable from a release archive while
// rejecting archives that contain unsafe entries.
//
// The whole archive is validated, not only the extracted file: absolute
// paths, parent-directory traversal, backslashes, drive letters, links,
// devices and duplicated target entries make the archive invalid. Extraction
// is bounded by entry count and byte limits so that decompression bombs fail
// early instead of filling the disk.
package archive

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
)

// ErrUnsafeEntry is returned when an archive contains an entry that could
// escape the extraction directory or is not a regular file or directory.
var ErrUnsafeEntry = errors.New("unsafe archive entry")

// ErrNotFound is returned when the archive does not contain the requested
// file at its root.
var ErrNotFound = errors.New("file not found in archive")

// ErrTooLarge is returned when an archive exceeds a configured limit.
var ErrTooLarge = errors.New("archive exceeds limit")

// Format is an archive container format.
type Format int

// Supported archive formats.
const (
	TarGz Format = iota + 1
	Zip
)

// Limits bounds the work done while reading an archive.
type Limits struct {
	// File is the maximum size of the extracted file.
	File int64
	// Total is the maximum number of uncompressed bytes read from the archive.
	Total int64
	// Entries is the maximum number of entries.
	Entries int
}

// Request describes the file to extract.
type Request struct {
	// Path is the archive on disk.
	Path string
	// Format is the container format of Path.
	Format Format
	// Name is the file to extract; it must be at the root of the archive.
	Name   string
	Limits Limits
}

// countingReader fails once more than limit bytes have been read.
type countingReader struct {
	r     io.Reader
	read  int64
	limit int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.read += int64(n)
	if c.read > c.limit {
		return n, fmt.Errorf("%w: more than %d uncompressed bytes", ErrTooLarge, c.limit)
	}
	return n, err
}

// readerFunc adapts a function to io.Reader.
type readerFunc func(p []byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) {
	return f(p)
}

// withContext returns a reader that fails once ctx is done, so that long
// extractions honour cancellation and deadlines.
func withContext(ctx context.Context, r io.Reader) io.Reader {
	return readerFunc(func(p []byte) (int, error) {
		if err := ctx.Err(); err != nil {
			return 0, fmt.Errorf("extract: %w", err)
		}
		return r.Read(p)
	})
}

// FormatFor returns the format matching the extension of name.
func FormatFor(name string) (Format, error) {
	switch {
	case strings.HasSuffix(name, ".tar.gz"):
		return TarGz, nil
	case strings.HasSuffix(name, ".zip"):
		return Zip, nil
	default:
		return 0, fmt.Errorf("unsupported archive format for %q", name)
	}
}

// cleanEntryName validates an entry name and returns its cleaned form.
func cleanEntryName(name string) (string, error) {
	switch {
	case name == "":
		return "", fmt.Errorf("%w: empty name", ErrUnsafeEntry)
	case strings.ContainsAny(name, "\\\x00"):
		return "", fmt.Errorf("%w %q: backslash or NUL in name", ErrUnsafeEntry, name)
	case strings.HasPrefix(name, "/"):
		return "", fmt.Errorf("%w %q: absolute path", ErrUnsafeEntry, name)
	case len(name) >= 2 && name[1] == ':':
		return "", fmt.Errorf("%w %q: drive letter", ErrUnsafeEntry, name)
	}
	for part := range strings.SplitSeq(name, "/") {
		if part == ".." {
			return "", fmt.Errorf("%w %q: parent directory reference", ErrUnsafeEntry, name)
		}
	}
	return path.Clean(name), nil
}

func copyBounded(w io.Writer, r io.Reader, limit int64) error {
	n, err := io.Copy(w, io.LimitReader(r, limit+1))
	if err != nil {
		return fmt.Errorf("extract: %w", err)
	}
	if n > limit {
		return fmt.Errorf("%w: extracted file larger than %d bytes", ErrTooLarge, limit)
	}
	return nil
}

func extractTarGz(ctx context.Context, req Request, w io.Writer) error {
	f, err := os.Open(req.Path)
	if err != nil {
		return fmt.Errorf("open archive: %w", err)
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("read gzip stream: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(&countingReader{r: withContext(ctx, gz), limit: req.Limits.Total})
	found := false
	for entries := 0; ; entries++ {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read tar entry: %w", err)
		}
		if entries >= req.Limits.Entries {
			return fmt.Errorf("%w: more than %d entries", ErrTooLarge, req.Limits.Entries)
		}
		name, err := cleanEntryName(hdr.Name)
		if err != nil {
			return err
		}
		switch hdr.Typeflag {
		case tar.TypeDir, tar.TypeXGlobalHeader:
			continue
		case tar.TypeReg:
		default:
			return fmt.Errorf("%w %q: tar entry type %q is not a regular file or directory", ErrUnsafeEntry, hdr.Name, hdr.Typeflag)
		}
		if name != req.Name {
			continue
		}
		if found {
			return fmt.Errorf("%w %q: duplicated entry", ErrUnsafeEntry, hdr.Name)
		}
		found = true
		if hdr.Size > req.Limits.File {
			return fmt.Errorf("%w: %q is %d bytes, limit is %d", ErrTooLarge, hdr.Name, hdr.Size, req.Limits.File)
		}
		if err := copyBounded(w, tr, req.Limits.File); err != nil {
			return err
		}
	}
	if !found {
		return fmt.Errorf("%w: %q", ErrNotFound, req.Name)
	}
	return nil
}

func validateZip(req Request, files []*zip.File) (*zip.File, error) {
	if len(files) > req.Limits.Entries {
		return nil, fmt.Errorf("%w: more than %d entries", ErrTooLarge, req.Limits.Entries)
	}
	var (
		target *zip.File
		total  uint64
	)
	for _, zf := range files {
		name, err := cleanEntryName(zf.Name)
		if err != nil {
			return nil, err
		}
		mode := zf.Mode()
		if mode.IsDir() {
			continue
		}
		if !mode.IsRegular() || mode&fs.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w %q: mode %s is not a regular file or directory", ErrUnsafeEntry, zf.Name, mode)
		}
		total += zf.UncompressedSize64
		if total > uint64(req.Limits.Total) {
			return nil, fmt.Errorf("%w: more than %d uncompressed bytes", ErrTooLarge, req.Limits.Total)
		}
		if name != req.Name {
			continue
		}
		if target != nil {
			return nil, fmt.Errorf("%w %q: duplicated entry", ErrUnsafeEntry, zf.Name)
		}
		target = zf
	}
	if target == nil {
		return nil, fmt.Errorf("%w: %q", ErrNotFound, req.Name)
	}
	if target.UncompressedSize64 > uint64(req.Limits.File) {
		return nil, fmt.Errorf("%w: %q is %d bytes, limit is %d", ErrTooLarge, target.Name, target.UncompressedSize64, req.Limits.File)
	}
	return target, nil
}

func extractZip(ctx context.Context, req Request, w io.Writer) error {
	zr, err := zip.OpenReader(req.Path)
	if err != nil {
		return fmt.Errorf("open zip archive: %w", err)
	}
	defer zr.Close()

	target, err := validateZip(req, zr.File)
	if err != nil {
		return err
	}
	rc, err := target.Open()
	if err != nil {
		return fmt.Errorf("open %q in zip archive: %w", target.Name, err)
	}
	defer rc.Close()
	return copyBounded(w, withContext(ctx, rc), req.Limits.File)
}

// ExtractFile validates the archive described by req and copies the file
// named req.Name into w. It stops with ctx's error once ctx is done. Nothing is written to w unless the file is found;
// for tar archives, entries after the file are still validated, so callers
// must discard w when an error is returned.
func ExtractFile(ctx context.Context, req Request, w io.Writer) error {
	if path.Clean(req.Name) != req.Name || strings.Contains(req.Name, "/") {
		return fmt.Errorf("extract %q: name must be a plain file name", req.Name)
	}
	if req.Limits.File <= 0 || req.Limits.Total <= 0 || req.Limits.Entries <= 0 {
		return fmt.Errorf("extract %q: limits must be positive", req.Name)
	}
	switch req.Format {
	case TarGz:
		return extractTarGz(ctx, req, w)
	case Zip:
		return extractZip(ctx, req, w)
	default:
		return fmt.Errorf("extract %q: unsupported archive format %d", req.Name, req.Format)
	}
}
