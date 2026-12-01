package archive_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/cruffinoni/goreleasekit/internal/archive"
)

type entry struct {
	name     string
	body     string
	typeflag byte
	mode     fs.FileMode
	size     int64
}

var defaultLimits = archive.Limits{File: 1 << 20, Total: 4 << 20, Entries: 100}

func writeFile(t *testing.T, name string, data []byte) string {
	t.Helper()

	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func writeTarGz(t *testing.T, entries ...entry) string {
	t.Helper()

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Mode: 0o755, Size: int64(len(e.body)), Typeflag: e.typeflag}
		switch e.typeflag {
		case 0:
			hdr.Typeflag = tar.TypeReg
		case tar.TypeSymlink, tar.TypeLink:
			hdr.Linkname, hdr.Size = "/etc/passwd", 0
		case tar.TypeDir, tar.TypeChar, tar.TypeBlock, tar.TypeFifo:
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write tar header %q: %v", e.name, err)
		}
		if _, err := tw.Write([]byte(e.body)); err != nil {
			t.Fatalf("write tar body %q: %v", e.name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return writeFile(t, "archive.tar.gz", buf.Bytes())
}

func writeZip(t *testing.T, entries ...entry) string {
	t.Helper()

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		hdr := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		mode := e.mode
		if mode == 0 {
			mode = 0o755
		}
		hdr.SetMode(mode)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("create zip entry %q: %v", e.name, err)
		}
		if _, err := w.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return writeFile(t, "archive.zip", buf.Bytes())
}

func extract(t *testing.T, p string, format archive.Format, name string, limits archive.Limits) (string, error) {
	t.Helper()

	var out bytes.Buffer
	err := archive.ExtractFile(t.Context(), archive.Request{Path: p, Format: format, Name: name, Limits: limits}, &out)
	return out.String(), err
}

func TestExtractTarGz(t *testing.T) {
	t.Parallel()

	p := writeTarGz(t,
		entry{name: "docs/", typeflag: tar.TypeDir},
		entry{name: "docs/README.md", body: "readme"},
		entry{name: "./tool", body: "#!binary"},
		entry{name: "LICENSE", body: "license"},
	)
	got, err := extract(t, p, archive.TarGz, "tool", defaultLimits)
	if err != nil || got != "#!binary" {
		t.Fatalf("ExtractFile() = %q, %v", got, err)
	}
}

func TestExtractZip(t *testing.T) {
	t.Parallel()

	p := writeZip(t,
		entry{name: "docs/", mode: fs.ModeDir | 0o755},
		entry{name: "docs/README.md", body: "readme"},
		entry{name: "tool.exe", body: "MZbinary"},
	)
	got, err := extract(t, p, archive.Zip, "tool.exe", defaultLimits)
	if err != nil || got != "MZbinary" {
		t.Fatalf("ExtractFile() = %q, %v", got, err)
	}
}

func TestExtractRejectsMaliciousTarGz(t *testing.T) {
	t.Parallel()

	tests := map[string][]entry{
		"parent traversal":    {{name: "../tool", body: "x"}},
		"nested traversal":    {{name: "docs/../../tool", body: "x"}},
		"absolute path":       {{name: "/usr/local/bin/tool", body: "x"}},
		"backslash traversal": {{name: `..\tool`, body: "x"}},
		"drive letter":        {{name: "C:/Windows/tool", body: "x"}},
		"symlink target":      {{name: "tool", typeflag: tar.TypeSymlink}},
		"symlink elsewhere":   {{name: "tool", body: "x"}, {name: "link", typeflag: tar.TypeSymlink}},
		"hard link":           {{name: "tool", typeflag: tar.TypeLink}},
		"character device":    {{name: "tool", body: "x"}, {name: "dev", typeflag: tar.TypeChar}},
		"block device":        {{name: "dev", typeflag: tar.TypeBlock}, {name: "tool", body: "x"}},
		"fifo":                {{name: "tool", body: "x"}, {name: "fifo", typeflag: tar.TypeFifo}},
		"duplicated target":   {{name: "tool", body: "good"}, {name: "./tool", body: "evil"}},
		"unsafe after target": {{name: "tool", body: "x"}, {name: "../../.bashrc", body: "evil"}},
	}
	for name, entries := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := writeTarGz(t, entries...)
			if _, err := extract(t, p, archive.TarGz, "tool", defaultLimits); !errors.Is(err, archive.ErrUnsafeEntry) {
				t.Fatalf("ExtractFile() error = %v, want ErrUnsafeEntry", err)
			}
		})
	}
}

func TestExtractRejectsMaliciousZip(t *testing.T) {
	t.Parallel()

	tests := map[string][]entry{
		"parent traversal":  {{name: "../tool.exe", body: "x"}},
		"backslash":         {{name: `..\..\tool.exe`, body: "x"}},
		"absolute path":     {{name: "/tool.exe", body: "x"}},
		"drive letter":      {{name: "C:tool.exe", body: "x"}},
		"symlink":           {{name: "tool.exe", body: "/etc/passwd", mode: fs.ModeSymlink | 0o777}},
		"device":            {{name: "tool.exe", body: "x"}, {name: "dev", mode: fs.ModeDevice | 0o600}},
		"duplicated target": {{name: "tool.exe", body: "good"}, {name: "tool.exe", body: "evil"}},
	}
	for name, entries := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := writeZip(t, entries...)
			if _, err := extract(t, p, archive.Zip, "tool.exe", defaultLimits); !errors.Is(err, archive.ErrUnsafeEntry) {
				t.Fatalf("ExtractFile() error = %v, want ErrUnsafeEntry", err)
			}
		})
	}
}

func TestExtractNotFound(t *testing.T) {
	t.Parallel()

	tgz := writeTarGz(t, entry{name: "bin/tool", body: "x"}, entry{name: "tool.sh", body: "x"})
	if _, err := extract(t, tgz, archive.TarGz, "tool", defaultLimits); !errors.Is(err, archive.ErrNotFound) {
		t.Errorf("tar.gz: error = %v, want ErrNotFound", err)
	}
	zp := writeZip(t, entry{name: "bin/tool.exe", body: "x"})
	if _, err := extract(t, zp, archive.Zip, "tool.exe", defaultLimits); !errors.Is(err, archive.ErrNotFound) {
		t.Errorf("zip: error = %v, want ErrNotFound", err)
	}
}

func TestExtractEnforcesLimits(t *testing.T) {
	t.Parallel()

	big := string(bytes.Repeat([]byte("A"), 4096))
	small := archive.Limits{File: 1024, Total: 1 << 20, Entries: 100}
	tests := map[string]struct {
		path   string
		format archive.Format
		name   string
		limits archive.Limits
	}{
		"tar file size": {
			path: writeTarGz(t, entry{name: "tool", body: big}), format: archive.TarGz, name: "tool", limits: small,
		},
		"tar total bytes": {
			path:   writeTarGz(t, entry{name: "padding", body: big}, entry{name: "tool", body: "x"}),
			format: archive.TarGz, name: "tool",
			limits: archive.Limits{File: 1024, Total: 2048, Entries: 100},
		},
		"tar entry count": {
			path:   writeTarGz(t, entry{name: "a", body: "x"}, entry{name: "b", body: "x"}, entry{name: "tool", body: "x"}),
			format: archive.TarGz, name: "tool",
			limits: archive.Limits{File: 1024, Total: 1 << 20, Entries: 2},
		},
		"zip file size": {
			path: writeZip(t, entry{name: "tool.exe", body: big}), format: archive.Zip, name: "tool.exe", limits: small,
		},
		"zip total bytes": {
			path:   writeZip(t, entry{name: "padding", body: big}, entry{name: "tool.exe", body: "x"}),
			format: archive.Zip, name: "tool.exe",
			limits: archive.Limits{File: 1024, Total: 2048, Entries: 100},
		},
		"zip entry count": {
			path:   writeZip(t, entry{name: "a", body: "x"}, entry{name: "b", body: "x"}, entry{name: "tool.exe", body: "x"}),
			format: archive.Zip, name: "tool.exe",
			limits: archive.Limits{File: 1024, Total: 1 << 20, Entries: 2},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if _, err := extract(t, tt.path, tt.format, tt.name, tt.limits); !errors.Is(err, archive.ErrTooLarge) {
				t.Fatalf("ExtractFile() error = %v, want ErrTooLarge", err)
			}
		})
	}
}

func TestExtractRejectsCorruptArchives(t *testing.T) {
	t.Parallel()

	garbage := writeFile(t, "garbage", []byte("this is not an archive"))
	if _, err := extract(t, garbage, archive.TarGz, "tool", defaultLimits); err == nil {
		t.Error("tar.gz: corrupt archive accepted")
	}
	if _, err := extract(t, garbage, archive.Zip, "tool", defaultLimits); err == nil {
		t.Error("zip: corrupt archive accepted")
	}
	missing := filepath.Join(t.TempDir(), "missing.tar.gz")
	if _, err := extract(t, missing, archive.TarGz, "tool", defaultLimits); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing archive: error = %v, want fs.ErrNotExist", err)
	}
}

func TestExtractValidatesRequest(t *testing.T) {
	t.Parallel()

	p := writeTarGz(t, entry{name: "tool", body: "x"})
	if _, err := extract(t, p, archive.TarGz, "../tool", defaultLimits); err == nil {
		t.Error("unsafe requested name accepted")
	}
	if _, err := extract(t, p, archive.TarGz, "tool", archive.Limits{}); err == nil {
		t.Error("zero limits accepted")
	}
	if _, err := extract(t, p, archive.Format(99), "tool", defaultLimits); err == nil {
		t.Error("unknown format accepted")
	}
}

func TestFormatFor(t *testing.T) {
	t.Parallel()

	if f, err := archive.FormatFor("tool_1.0.0_linux_amd64.tar.gz"); err != nil || f != archive.TarGz {
		t.Errorf("FormatFor(tar.gz) = %v, %v", f, err)
	}
	if f, err := archive.FormatFor("tool_1.0.0_windows_amd64.zip"); err != nil || f != archive.Zip {
		t.Errorf("FormatFor(zip) = %v, %v", f, err)
	}
	if _, err := archive.FormatFor("tool.7z"); err == nil {
		t.Error("FormatFor(7z) succeeded")
	}
}

func TestExtractHonoursCancellation(t *testing.T) {
	t.Parallel()

	tgz := writeTarGz(t, entry{name: "tool", body: "x"})
	zp := writeZip(t, entry{name: "tool", body: "x"})
	for name, tt := range map[string]struct {
		path   string
		format archive.Format
	}{"tar.gz": {tgz, archive.TarGz}, "zip": {zp, archive.Zip}} {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		err := archive.ExtractFile(ctx, archive.Request{Path: tt.path, Format: tt.format, Name: "tool", Limits: defaultLimits}, &bytes.Buffer{})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("%s: error = %v, want context.Canceled", name, err)
		}
	}
}
