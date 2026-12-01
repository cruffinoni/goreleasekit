// Package semver parses, validates, normalises and compares release versions.
//
// Versions follow Semantic Versioning 2.0.0 restricted to the subset used by
// Git release tags: MAJOR.MINOR.PATCH with an optional prerelease suffix such
// as -alpha.1, -beta.2 or -rc.1. Build metadata (+build) is rejected because it
// does not participate in precedence and cannot be represented in a release
// tag without ambiguity.
//
// User-facing inputs may carry a leading "v"; Git tags must carry it. The
// canonical tag form is returned by Version.Tag and the bare form, used in
// archive names, by Version.String.
package semver

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Pattern is the regular expression shared by the Go packages, the release
// workflows and the installer scripts to validate versions. It accepts an
// optional leading "v", rejects leading zeros in numeric identifiers and
// rejects build metadata. It is written in the POSIX ERE subset understood by
// Bash, PowerShell (.NET) and Go (RE2) so that every boundary applies the same
// rules.
const Pattern = `^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)` +
	`(-((0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)(\.(0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*))*))?$`

var versionRegexp = regexp.MustCompile(Pattern)

// ErrInvalid is returned, wrapped with the offending input, when a string is
// not a valid release version.
var ErrInvalid = errors.New("invalid version")

// Version is a parsed release version. The zero value is 0.0.0. Versions are
// comparable values; use Compare rather than == to compare precedence.
type Version struct {
	Major      uint64
	Minor      uint64
	Patch      uint64
	prerelease string
}

func parseNumber(s string) (uint64, error) {
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse %q: %w", s, err)
	}
	return n, nil
}

func compareUint(a, b uint64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

func isNumeric(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

func compareIdentifier(a, b string) int {
	aNumeric, bNumeric := isNumeric(a), isNumeric(b)
	switch {
	case aNumeric && bNumeric:
		// Leading zeros are rejected, so a longer digit string is larger and
		// equal lengths compare lexically; this avoids integer overflow.
		if c := compareUint(uint64(len(a)), uint64(len(b))); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	case aNumeric:
		return -1
	case bNumeric:
		return 1
	default:
		return strings.Compare(a, b)
	}
}

// comparePrerelease implements SemVer 2.0.0 rule 11: a stable version
// outranks any prerelease, numeric identifiers compare numerically and rank
// below alphanumeric ones, and a longer identifier list wins a common prefix.
func comparePrerelease(a, b string) int {
	switch {
	case a == b:
		return 0
	case a == "":
		return 1
	case b == "":
		return -1
	}
	ai, bi := strings.Split(a, "."), strings.Split(b, ".")
	for i := range min(len(ai), len(bi)) {
		if c := compareIdentifier(ai[i], bi[i]); c != 0 {
			return c
		}
	}
	return compareUint(uint64(len(ai)), uint64(len(bi)))
}

// Prerelease returns the prerelease suffix without the leading hyphen, or an
// empty string for stable versions.
func (v Version) Prerelease() string {
	return v.prerelease
}

// IsPrerelease reports whether v carries a prerelease suffix.
func (v Version) IsPrerelease() bool {
	return v.prerelease != ""
}

// String formats v without the leading "v", for example "1.2.3-rc.1". This is
// the form used in release archive names.
func (v Version) String() string {
	var b strings.Builder
	b.WriteString(strconv.FormatUint(v.Major, 10))
	b.WriteByte('.')
	b.WriteString(strconv.FormatUint(v.Minor, 10))
	b.WriteByte('.')
	b.WriteString(strconv.FormatUint(v.Patch, 10))
	if v.IsPrerelease() {
		b.WriteByte('-')
		b.WriteString(v.prerelease)
	}
	return b.String()
}

// Tag formats v as a Git release tag, for example "v1.2.3-rc.1".
func (v Version) Tag() string {
	return "v" + v.String()
}

// Compare compares v and o by SemVer precedence and returns -1 when v < o,
// 0 when they are equal and +1 when v > o. A prerelease has lower precedence
// than the stable version with the same core.
func (v Version) Compare(o Version) int {
	if c := compareUint(v.Major, o.Major); c != 0 {
		return c
	}
	if c := compareUint(v.Minor, o.Minor); c != 0 {
		return c
	}
	if c := compareUint(v.Patch, o.Patch); c != 0 {
		return c
	}
	return comparePrerelease(v.prerelease, o.prerelease)
}

// Less reports whether v has lower precedence than o.
func (v Version) Less(o Version) bool {
	return v.Compare(o) < 0
}

// Equal reports whether v and o have the same precedence. Because build
// metadata is rejected, equal precedence also means identical versions.
func (v Version) Equal(o Version) bool {
	return v.Compare(o) == 0
}

// Parse parses a version with or without a leading "v", such as "1.2.3",
// "v1.2.3" or "v1.2.3-rc.1". Surrounding whitespace is ignored.
func Parse(s string) (Version, error) {
	m := versionRegexp.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return Version{}, fmt.Errorf("%w %q: expected MAJOR.MINOR.PATCH[-PRERELEASE] without build metadata", ErrInvalid, s)
	}

	var (
		v   = Version{prerelease: m[5]}
		err error
	)
	if v.Major, err = parseNumber(m[1]); err != nil {
		return Version{}, fmt.Errorf("%w %q: major: %w", ErrInvalid, s, err)
	}
	if v.Minor, err = parseNumber(m[2]); err != nil {
		return Version{}, fmt.Errorf("%w %q: minor: %w", ErrInvalid, s, err)
	}
	if v.Patch, err = parseNumber(m[3]); err != nil {
		return Version{}, fmt.Errorf("%w %q: patch: %w", ErrInvalid, s, err)
	}
	return v, nil
}

// ParseTag parses a Git release tag. Unlike Parse it requires the leading
// "v", which is the tag convention enforced by the release workflows, and it
// does not trim whitespace.
func ParseTag(tag string) (Version, error) {
	if !strings.HasPrefix(tag, "v") || strings.TrimSpace(tag) != tag {
		return Version{}, fmt.Errorf("%w tag %q: release tags must look like v1.2.3 or v1.2.3-rc.1", ErrInvalid, tag)
	}
	return Parse(tag)
}

// Normalize validates a user-supplied version and returns its canonical tag
// form, for example "1.2.3-rc.1" becomes "v1.2.3-rc.1".
func Normalize(s string) (string, error) {
	v, err := Parse(s)
	if err != nil {
		return "", err
	}
	return v.Tag(), nil
}

// Valid reports whether s is a valid version, with or without a leading "v".
func Valid(s string) bool {
	_, err := Parse(s)
	return err == nil
}

// Compare parses a and b and compares them by SemVer precedence, returning
// -1, 0 or +1.
func Compare(a, b string) (int, error) {
	va, err := Parse(a)
	if err != nil {
		return 0, err
	}
	vb, err := Parse(b)
	if err != nil {
		return 0, err
	}
	return va.Compare(vb), nil
}
