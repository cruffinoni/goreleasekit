// Package release implements GitHub release discovery and the artifact naming
// conventions shared by the GoReleaser template, the installer scripts and the
// updater.
//
// A release of BINARY at tag vX.Y.Z publishes, for every supported platform,
// an archive named BINARY_X.Y.Z_OS_ARCH.tar.gz (.zip on Windows) containing
// the executable at its root, plus a checksums.txt file listing the SHA-256
// hash of every archive.
package release

import (
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"slices"

	"github.com/cruffinoni/goreleasekit/semver"
)

// ChecksumsFile is the name of the release asset listing SHA-256 hashes.
const ChecksumsFile = "checksums.txt"

// ErrUnsupportedPlatform is returned when an operating system or architecture
// is outside the published release matrix.
var ErrUnsupportedPlatform = errors.New("unsupported platform")

// ErrInvalidBinaryName is returned when a binary name cannot be used safely in
// asset names and file paths.
var ErrInvalidBinaryName = errors.New("invalid binary name")

var (
	supportedOS   = []string{"linux", "darwin", "windows"}
	supportedArch = []string{"amd64", "arm64"}
	binaryRegexp  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
)

// Platform identifies a release target by GOOS and GOARCH values.
type Platform struct {
	OS   string
	Arch string
}

// CurrentPlatform returns the platform of the running process.
func CurrentPlatform() Platform {
	return Platform{OS: runtime.GOOS, Arch: runtime.GOARCH}
}

// SupportedPlatforms returns every platform published by the release
// pipeline.
func SupportedPlatforms() []Platform {
	platforms := make([]Platform, 0, len(supportedOS)*len(supportedArch))
	for _, goos := range supportedOS {
		for _, goarch := range supportedArch {
			platforms = append(platforms, Platform{OS: goos, Arch: goarch})
		}
	}
	return platforms
}

// String formats p as OS/ARCH.
func (p Platform) String() string {
	return p.OS + "/" + p.Arch
}

// Validate returns an error wrapping ErrUnsupportedPlatform when p is not
// published by the release pipeline.
func (p Platform) Validate() error {
	if !slices.Contains(supportedOS, p.OS) || !slices.Contains(supportedArch, p.Arch) {
		return fmt.Errorf("%w %s: releases are published for linux, darwin and windows on amd64 and arm64",
			ErrUnsupportedPlatform, p)
	}
	return nil
}

// ArchiveExt returns ".zip" on Windows and ".tar.gz" elsewhere.
func (p Platform) ArchiveExt() string {
	if p.OS == "windows" {
		return ".zip"
	}
	return ".tar.gz"
}

// Executable returns the executable file name of binary on p, adding ".exe"
// on Windows.
func (p Platform) Executable(binary string) string {
	if p.OS == "windows" {
		return binary + ".exe"
	}
	return binary
}

// ValidateBinaryName reports whether name is usable as a binary name: it must
// start with an ASCII letter or digit and contain only letters, digits, dots,
// hyphens and underscores.
func ValidateBinaryName(name string) error {
	if !binaryRegexp.MatchString(name) {
		return fmt.Errorf("%w %q: use letters, digits, '.', '-' and '_'", ErrInvalidBinaryName, name)
	}
	return nil
}

// ArchiveName returns the release archive name of binary at version v for
// platform p, for example "tool_1.2.3_linux_amd64.tar.gz".
func ArchiveName(binary string, v semver.Version, p Platform) (string, error) {
	if err := ValidateBinaryName(binary); err != nil {
		return "", err
	}
	if err := p.Validate(); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s_%s_%s_%s%s", binary, v, p.OS, p.Arch, p.ArchiveExt()), nil
}
