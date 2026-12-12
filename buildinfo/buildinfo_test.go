package buildinfo_test

import (
	"errors"
	"runtime/debug"
	"testing"
	"time"

	"github.com/cruffinoni/goreleasekit/buildinfo"
	"github.com/cruffinoni/goreleasekit/semver"
)

func vcsBuildInfo(mainVersion string) *debug.BuildInfo {
	return &debug.BuildInfo{
		GoVersion: "go1.26.4",
		Main:      debug.Module{Path: "example.com/tool", Version: mainVersion},
		Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "fedcba9876543210fedcba9876543210fedcba98"},
			{Key: "vcs.time", Value: "2026-03-04T05:06:07Z"},
			{Key: "vcs.modified", Value: "true"},
		},
	}
}

// cleanBuildInfo is vcsBuildInfo without the uncommitted-changes marker.
func cleanBuildInfo(mainVersion string) *debug.BuildInfo {
	bi := vcsBuildInfo(mainVersion)
	settings := bi.Settings[:0]
	for _, s := range bi.Settings {
		if s.Key != "vcs.modified" {
			settings = append(settings, s)
		}
	}
	bi.Settings = settings
	return bi
}

func TestResolveInjectedValuesWin(t *testing.T) {
	t.Parallel()

	info := buildinfo.Resolve(buildinfo.Injected{
		Version: "1.2.3",
		Commit:  "0123456789abcdef0123456789abcdef01234567",
		Date:    "2026-01-02T03:04:05Z",
	}, vcsBuildInfo("v9.9.9"))

	if info.Version != "1.2.3" {
		t.Errorf("Version = %q, want 1.2.3", info.Version)
	}
	if info.Commit != "0123456789abcdef0123456789abcdef01234567" {
		t.Errorf("Commit = %q", info.Commit)
	}
	if want := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC); !info.Date.Equal(want) {
		t.Errorf("Date = %v, want %v", info.Date, want)
	}
	if info.GoVersion != "go1.26.4" {
		t.Errorf("GoVersion = %q", info.GoVersion)
	}
	if got, want := info.String(), "1.2.3 (commit 0123456789ab-dirty, built 2026-01-02T03:04:05Z)"; got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
}

func TestResolveFallsBackToBuildInfo(t *testing.T) {
	t.Parallel()

	info := buildinfo.Resolve(buildinfo.Injected{}, vcsBuildInfo("v1.4.0"))

	if info.Version != "v1.4.0" {
		t.Errorf("Version = %q, want v1.4.0", info.Version)
	}
	if info.Commit != "fedcba9876543210fedcba9876543210fedcba98" {
		t.Errorf("Commit = %q", info.Commit)
	}
	if want := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC); !info.Date.Equal(want) {
		t.Errorf("Date = %v, want %v", info.Date, want)
	}
	if !info.Modified {
		t.Errorf("Modified = false, want true")
	}
	v, err := info.SemVer()
	if err != nil || v.Tag() != "v1.4.0" {
		t.Errorf("SemVer() = %v, %v", v, err)
	}
}

func TestResolveDevelopmentBuild(t *testing.T) {
	t.Parallel()

	for name, bi := range map[string]*debug.BuildInfo{
		"nil build info": nil,
		"devel module":   {Main: debug.Module{Version: "(devel)"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			info := buildinfo.Resolve(buildinfo.Injected{Date: "not a date"}, bi)
			if info.Version != buildinfo.DevVersion {
				t.Errorf("Version = %q, want %q", info.Version, buildinfo.DevVersion)
			}
			if !info.Date.IsZero() {
				t.Errorf("Date = %v, want zero for malformed input", info.Date)
			}
			if info.String() != buildinfo.DevVersion {
				t.Errorf("String() = %q", info.String())
			}
			if _, err := info.SemVer(); !errors.Is(err, semver.ErrInvalid) {
				t.Errorf("SemVer() error = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestReadReturnsVersion(t *testing.T) {
	t.Parallel()

	if info := buildinfo.Read(); info.Version == "" {
		t.Fatalf("Read().Version is empty")
	}
}

func TestInfoIsRelease(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		injected buildinfo.Injected
		bi       *debug.BuildInfo
		want     bool
	}{
		"release":               {injected: buildinfo.Injected{Version: "1.2.3"}, bi: cleanBuildInfo("(devel)"), want: true},
		"release prerelease":    {injected: buildinfo.Injected{Version: "1.3.0-rc.1"}, bi: cleanBuildInfo("(devel)"), want: true},
		"snapshot marker false": {injected: buildinfo.Injected{Version: "1.2.3", Snapshot: "false"}, bi: cleanBuildInfo("(devel)"), want: true},
		"snapshot build":        {injected: buildinfo.Injected{Version: "1.2.3-snapshot", Snapshot: "true"}, bi: cleanBuildInfo("(devel)"), want: false},
		"dirty build":           {injected: buildinfo.Injected{Version: "1.2.3"}, bi: vcsBuildInfo("(devel)"), want: false},
		"local build":           {bi: cleanBuildInfo("(devel)"), want: false},
		"no build info":         {want: false},
		"module version only":   {bi: cleanBuildInfo("v1.2.3"), want: false},
		"dev injected":          {injected: buildinfo.Injected{Version: "dev"}, bi: cleanBuildInfo("(devel)"), want: false},
		"build metadata":        {injected: buildinfo.Injected{Version: "1.2.3+meta"}, bi: cleanBuildInfo("(devel)"), want: false},
		"blank injected":        {injected: buildinfo.Injected{Version: "   "}, bi: cleanBuildInfo("(devel)"), want: false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := buildinfo.Resolve(tt.injected, tt.bi).IsRelease(); got != tt.want {
				t.Errorf("IsRelease() = %t, want %t", got, tt.want)
			}
		})
	}
}
