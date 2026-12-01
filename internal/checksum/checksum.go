// Package checksum parses SHA-256 checksum manifests in the sha256sum format
// produced by GoReleaser and verifies digests against them.
package checksum

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// ErrMalformed is returned when a manifest line is not "<sha256>  <name>".
var ErrMalformed = errors.New("malformed checksum manifest")

// ErrNotListed is returned when a manifest has no entry for a file.
var ErrNotListed = errors.New("file not listed in checksum manifest")

// ErrMismatch is returned when a computed digest differs from the manifest.
var ErrMismatch = errors.New("checksum mismatch")

var lineRegexp = regexp.MustCompile(`^([0-9a-fA-F]{64})[ \t]+\*?([^\s/\\][^/\\]*)$`)

// Manifest maps file names to SHA-256 digests.
type Manifest map[string][sha256.Size]byte

// Parse reads a manifest. Blank lines are ignored; any other malformed line,
// or a file listed twice with different digests, is rejected.
func Parse(r io.Reader) (Manifest, error) {
	m := make(Manifest)
	sc := bufio.NewScanner(r)
	for lineNo := 1; sc.Scan(); lineNo++ {
		line := strings.TrimRight(sc.Text(), "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		match := lineRegexp.FindStringSubmatch(line)
		if match == nil {
			return nil, fmt.Errorf("%w: line %d", ErrMalformed, lineNo)
		}
		var sum [sha256.Size]byte
		if _, err := hex.Decode(sum[:], []byte(match[1])); err != nil {
			return nil, fmt.Errorf("%w: line %d: %w", ErrMalformed, lineNo, err)
		}
		name := strings.TrimRight(match[2], " \t")
		if prev, ok := m[name]; ok && prev != sum {
			return nil, fmt.Errorf("%w: line %d: conflicting digests for %q", ErrMalformed, lineNo, name)
		}
		m[name] = sum
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read checksum manifest: %w", err)
	}
	return m, nil
}

// Lookup returns the digest listed for name.
func (m Manifest) Lookup(name string) ([sha256.Size]byte, error) {
	sum, ok := m[name]
	if !ok {
		return sum, fmt.Errorf("%w: %q", ErrNotListed, name)
	}
	return sum, nil
}

// Verify compares got with the digest listed for name.
func (m Manifest) Verify(name string, got []byte) error {
	want, err := m.Lookup(name)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare(want[:], got) != 1 {
		return fmt.Errorf("%w for %q: want %x, got %x", ErrMismatch, name, want, got)
	}
	return nil
}

// Format renders entries in the manifest format, sorted by name, for tools
// and tests that build release fixtures.
func Format(entries map[string][]byte) []byte {
	var b bytes.Buffer
	for _, name := range slices.Sorted(maps.Keys(entries)) {
		sum := sha256.Sum256(entries[name])
		fmt.Fprintf(&b, "%x  %s\n", sum, name)
	}
	return b.Bytes()
}
