package checksum_test

import (
	"crypto/sha256"
	"errors"
	"strings"
	"testing"

	"github.com/cruffinoni/goreleasekit/internal/checksum"
)

const (
	sumA = "ca978112ca1bbdcafac231b39a23dc4da786eff8147c4e72b9807785afee48bb"
	sumB = "3e23e8160039594a33894f6564e1b1348bbd7a0088d42c4acb73eeaed59c009d"
)

func TestParseAndVerify(t *testing.T) {
	t.Parallel()

	manifest := sumA + "  tool_1.0.0_linux_amd64.tar.gz\r\n\n" +
		strings.ToUpper(sumB) + " *tool_1.0.0_windows_amd64.zip\n" +
		sumA + "  tool_1.0.0_linux_amd64.tar.gz\n"
	m, err := checksum.Parse(strings.NewReader(manifest))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	a := sha256.Sum256([]byte("a"))
	if err := m.Verify("tool_1.0.0_linux_amd64.tar.gz", a[:]); err != nil {
		t.Errorf("Verify(linux) error = %v", err)
	}
	b := sha256.Sum256([]byte("b"))
	if err := m.Verify("tool_1.0.0_windows_amd64.zip", b[:]); err != nil {
		t.Errorf("Verify(windows) error = %v", err)
	}
	if err := m.Verify("tool_1.0.0_windows_amd64.zip", a[:]); !errors.Is(err, checksum.ErrMismatch) {
		t.Errorf("Verify(wrong digest) error = %v, want ErrMismatch", err)
	}
	if err := m.Verify("tool_1.0.0_windows_amd64.zip", a[:4]); !errors.Is(err, checksum.ErrMismatch) {
		t.Errorf("Verify(short digest) error = %v, want ErrMismatch", err)
	}
	if err := m.Verify("missing.tar.gz", a[:]); !errors.Is(err, checksum.ErrNotListed) {
		t.Errorf("Verify(missing) error = %v, want ErrNotListed", err)
	}
}

func TestParseRejectsMalformedManifests(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"short digest":       sumA[:63] + "  file",
		"non hex digest":     strings.Repeat("z", 64) + "  file",
		"missing name":       sumA,
		"missing separator":  sumA + "file",
		"path traversal":     sumA + "  ../file",
		"nested path":        sumA + "  dir/file",
		"windows path":       sumA + `  dir\file`,
		"conflicting digest": sumA + "  file\n" + sumB + "  file",
		"html error page":    "<html><body>Not Found</body></html>",
	}
	for name, manifest := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if _, err := checksum.Parse(strings.NewReader(manifest)); !errors.Is(err, checksum.ErrMalformed) {
				t.Fatalf("Parse() error = %v, want ErrMalformed", err)
			}
		})
	}
}

func TestFormatRoundTrip(t *testing.T) {
	t.Parallel()

	data := checksum.Format(map[string][]byte{"b.zip": []byte("b"), "a.tar.gz": []byte("a")})
	if want := sumA + "  a.tar.gz\n" + sumB + "  b.zip\n"; string(data) != want {
		t.Fatalf("Format() = %q, want %q", data, want)
	}
	m, err := checksum.Parse(strings.NewReader(string(data)))
	if err != nil || len(m) != 2 {
		t.Fatalf("Parse(Format()) = %v, %v", m, err)
	}
}
