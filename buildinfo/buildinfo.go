// Package buildinfo exposes standardised build metadata: version, commit and
// build timestamp.
//
// Release builds inject the metadata at link time:
//
//	go build -ldflags "\
//	  -X github.com/cruffinoni/goreleasekit/buildinfo.version=1.2.3 \
//	  -X github.com/cruffinoni/goreleasekit/buildinfo.commit=$(git rev-parse HEAD) \
//	  -X github.com/cruffinoni/goreleasekit/buildinfo.date=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
//
// The GoReleaser template shipped with goreleasekit sets these flags. When a
// value is not injected, for example after go install or go build, Read falls
// back to the module version and VCS settings recorded by the Go toolchain.
//
// IsRelease tells a published release binary apart from a development, local
// or GoReleaser snapshot build. Update notices should only be shown when it
// returns true.
package buildinfo

import (
	"fmt"
	"runtime/debug"
	"strings"
	"time"

	"github.com/cruffinoni/goreleasekit/semver"
)

// DevVersion is reported when neither the linker nor the Go toolchain
// recorded a release version.
const DevVersion = "dev"

// Linker-injected values. They are written only by the Go linker through -X
// flags and never modified at run time.
var (
	version  string
	commit   string
	date     string
	snapshot string
)

// Injected holds the raw values set through -X linker flags. Empty fields
// mean the value was not injected.
type Injected struct {
	Version string
	Commit  string
	Date    string
	// Snapshot is "true" for a GoReleaser snapshot build, which carries a
	// version no release was ever published under.
	Snapshot string
}

// Info is the resolved build metadata of a binary.
type Info struct {
	// Version is the release version, for example "1.2.3" or "1.3.0-rc.1",
	// or DevVersion when unknown. A leading "v" from the Go toolchain is kept.
	Version string
	// Commit is the full VCS revision, or empty when unknown.
	Commit string
	// Date is the build or commit time in UTC, or the zero time when unknown
	// or not formatted as RFC 3339.
	Date time.Time
	// Modified reports whether the toolchain recorded uncommitted changes.
	Modified bool
	// Snapshot reports whether the linker marked the build as a GoReleaser
	// snapshot, which is not published as a release.
	Snapshot bool
	// GoVersion is the toolchain that built the binary, when known.
	GoVersion string

	// injected records whether Version came from the linker rather than from
	// the module information the Go toolchain records.
	injected bool
}

func parseDate(s string) time.Time {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(s))
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

func moduleVersion(bi *debug.BuildInfo) string {
	if bi == nil || bi.Main.Version == "" || bi.Main.Version == "(devel)" {
		return ""
	}
	return bi.Main.Version
}

func setting(bi *debug.BuildInfo, key string) string {
	if bi == nil {
		return ""
	}
	for _, s := range bi.Settings {
		if s.Key == key {
			return s.Value
		}
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

// SemVer parses Info.Version as a release version. It fails for DevVersion,
// pseudo-versions with build metadata and other non-release values.
func (i Info) SemVer() (semver.Version, error) {
	v, err := semver.Parse(i.Version)
	if err != nil {
		return semver.Version{}, fmt.Errorf("build version: %w", err)
	}
	return v, nil
}

// IsRelease reports whether the binary was built as a release: the linker
// injected a valid release version, the linker did not mark the build as a
// snapshot, and the Go toolchain did not record uncommitted changes.
//
// Development and local builds (go build, go run, go test) and GoReleaser
// snapshot builds return false. A module version recorded by go install
// pkg@vX.Y.Z is not enough on its own: only the release pipeline injects the
// linker flags, so only its binaries are treated as releases. An Info value
// assembled by hand is therefore never a release build.
func (i Info) IsRelease() bool {
	if !i.injected || i.Snapshot || i.Modified {
		return false
	}
	_, err := i.SemVer()
	return err == nil
}

// String formats the metadata on one line, for example
// "1.2.3 (commit 0123456789ab, built 2026-01-02T03:04:05Z)".
func (i Info) String() string {
	var details []string
	if i.Commit != "" {
		c := i.Commit
		if len(c) > 12 {
			c = c[:12]
		}
		if i.Modified {
			c += "-dirty"
		}
		details = append(details, "commit "+c)
	}
	if !i.Date.IsZero() {
		details = append(details, "built "+i.Date.Format(time.RFC3339))
	}
	if len(details) == 0 {
		return i.Version
	}
	return i.Version + " (" + strings.Join(details, ", ") + ")"
}

// Resolve combines linker-injected values with Go build information. Injected
// values win; bi may be nil when the toolchain recorded nothing.
func Resolve(injected Injected, bi *debug.BuildInfo) Info {
	info := Info{
		Version:  firstNonEmpty(injected.Version, moduleVersion(bi), DevVersion),
		Commit:   firstNonEmpty(injected.Commit, setting(bi, "vcs.revision")),
		Date:     parseDate(firstNonEmpty(injected.Date, setting(bi, "vcs.time"))),
		Modified: setting(bi, "vcs.modified") == "true",
		Snapshot: strings.EqualFold(strings.TrimSpace(injected.Snapshot), "true"),
		injected: strings.TrimSpace(injected.Version) != "",
	}
	if bi != nil {
		info.GoVersion = bi.GoVersion
	}
	return info
}

// Read returns the metadata of the running binary.
func Read() Info {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		bi = nil
	}
	return Resolve(Injected{Version: version, Commit: commit, Date: date, Snapshot: snapshot}, bi)
}

// IsRelease reports whether the running binary was built as a release. See
// Info.IsRelease for the exact conditions.
func IsRelease() bool {
	return Read().IsRelease()
}
