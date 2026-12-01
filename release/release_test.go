package release_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cruffinoni/goreleasekit/release"
	"github.com/cruffinoni/goreleasekit/semver"
)

var testRepo = release.Repository{Owner: "acme", Name: "tool"}

func newClient(t *testing.T, handler http.HandlerFunc) *release.Client {
	t.Helper()

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	base, err := release.ParseBaseURL(srv.URL)
	if err != nil {
		t.Fatalf("ParseBaseURL() error = %v", err)
	}
	return release.NewClient(testRepo, release.WithBaseURL(base), release.WithHTTPClient(srv.Client()))
}

func TestArchiveName(t *testing.T) {
	t.Parallel()

	v, err := semver.Parse("v1.2.3-rc.1")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		platform release.Platform
		want     string
	}{
		{release.Platform{OS: "linux", Arch: "amd64"}, "tool_1.2.3-rc.1_linux_amd64.tar.gz"},
		{release.Platform{OS: "linux", Arch: "arm64"}, "tool_1.2.3-rc.1_linux_arm64.tar.gz"},
		{release.Platform{OS: "darwin", Arch: "arm64"}, "tool_1.2.3-rc.1_darwin_arm64.tar.gz"},
		{release.Platform{OS: "windows", Arch: "amd64"}, "tool_1.2.3-rc.1_windows_amd64.zip"},
	}
	for _, tt := range tests {
		got, err := release.ArchiveName("tool", v, tt.platform)
		if err != nil || got != tt.want {
			t.Errorf("ArchiveName(%s) = %q, %v; want %q", tt.platform, got, err, tt.want)
		}
	}
}

func TestArchiveNameRejectsUnsupportedInputs(t *testing.T) {
	t.Parallel()

	v := semver.Version{Major: 1}
	for _, p := range []release.Platform{{OS: "freebsd", Arch: "amd64"}, {OS: "linux", Arch: "386"}, {}} {
		if _, err := release.ArchiveName("tool", v, p); !errors.Is(err, release.ErrUnsupportedPlatform) {
			t.Errorf("ArchiveName(%s) error = %v, want ErrUnsupportedPlatform", p, err)
		}
	}
	for _, name := range []string{"", "../tool", "tool/x", "-tool", "tool name", `tool\x`} {
		_, err := release.ArchiveName(name, v, release.Platform{OS: "linux", Arch: "amd64"})
		if !errors.Is(err, release.ErrInvalidBinaryName) {
			t.Errorf("ArchiveName(%q) error = %v, want ErrInvalidBinaryName", name, err)
		}
	}
}

func TestSupportedPlatforms(t *testing.T) {
	t.Parallel()

	platforms := release.SupportedPlatforms()
	if len(platforms) != 6 {
		t.Fatalf("SupportedPlatforms() = %v, want 6 platforms", platforms)
	}
	for _, p := range platforms {
		if err := p.Validate(); err != nil {
			t.Errorf("Validate(%s) error = %v", p, err)
		}
	}
}

func TestPlatformExecutable(t *testing.T) {
	t.Parallel()

	if got := (release.Platform{OS: "windows", Arch: "arm64"}).Executable("tool"); got != "tool.exe" {
		t.Errorf("windows Executable() = %q", got)
	}
	if got := (release.Platform{OS: "darwin", Arch: "arm64"}).Executable("tool"); got != "tool" {
		t.Errorf("darwin Executable() = %q", got)
	}
}

func TestParseRepository(t *testing.T) {
	t.Parallel()

	repo, err := release.ParseRepository("acme/tool.go")
	if err != nil || repo.String() != "acme/tool.go" {
		t.Fatalf("ParseRepository() = %v, %v", repo, err)
	}
	for _, in := range []string{"", "acme", "acme/", "/tool", "acme/tool/extra", "../tool", "acme/..", "ac me/tool"} {
		if _, err := release.ParseRepository(in); !errors.Is(err, release.ErrInvalidRepository) {
			t.Errorf("ParseRepository(%q) error = %v, want ErrInvalidRepository", in, err)
		}
	}
}

func TestParseBaseURL(t *testing.T) {
	t.Parallel()

	for _, in := range []string{"", "github.com", "ftp://example.com", "https://", "://bad"} {
		if _, err := release.ParseBaseURL(in); err == nil {
			t.Errorf("ParseBaseURL(%q) succeeded", in)
		}
	}
}

func TestAssetURL(t *testing.T) {
	t.Parallel()

	c := release.NewClient(testRepo)
	rel := release.ForVersion(semver.Version{Major: 1, Minor: 2, Patch: 3})
	want := "https://github.com/acme/tool/releases/download/v1.2.3/checksums.txt"
	if got := c.AssetURL(rel, release.ChecksumsFile); got != want {
		t.Fatalf("AssetURL() = %q, want %q", got, want)
	}
}

func TestLatestFollowsRedirect(t *testing.T) {
	t.Parallel()

	c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/acme/old/releases/latest":
			http.Redirect(w, r, "/acme/tool/releases/latest", http.StatusMovedPermanently)
		case "/acme/tool/releases/latest":
			http.Redirect(w, r, "/acme/tool/releases/tag/v1.4.2", http.StatusFound)
		default:
			t.Errorf("unexpected request %s; the tag page must not be fetched", r.URL)
			http.NotFound(w, r)
		}
	})

	rel, err := c.Latest(t.Context())
	if err != nil {
		t.Fatalf("Latest() error = %v", err)
	}
	if rel.Tag != "v1.4.2" || rel.Version.String() != "1.4.2" {
		t.Fatalf("Latest() = %+v", rel)
	}
}

func TestLatestFollowsRenamedRepository(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/acme/old/releases/latest":
			http.Redirect(w, r, "/acme/tool/releases/latest", http.StatusMovedPermanently)
		case "/acme/tool/releases/latest":
			http.Redirect(w, r, "/acme/tool/releases/tag/v2.0.0", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	base, err := release.ParseBaseURL(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	c := release.NewClient(release.Repository{Owner: "acme", Name: "old"},
		release.WithBaseURL(base), release.WithHTTPClient(srv.Client()))

	rel, err := c.Latest(t.Context())
	if err != nil || rel.Tag != "v2.0.0" {
		t.Fatalf("Latest() = %+v, %v; want v2.0.0", rel, err)
	}
}

func TestLatestDoesNotModifyHTTPClient(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/acme/tool/releases/tag/v1.0.0", http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	base, err := release.ParseBaseURL(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	hc := srv.Client()
	c := release.NewClient(testRepo, release.WithBaseURL(base), release.WithHTTPClient(hc))
	if _, err := c.Latest(t.Context()); err != nil {
		t.Fatalf("Latest() error = %v", err)
	}
	if hc.CheckRedirect != nil {
		t.Fatalf("Latest() modified the injected client's CheckRedirect")
	}
}

func TestLatestErrors(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		handler http.HandlerFunc
		wantErr error
		wantMsg string
	}{
		"no releases": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "/acme/tool/releases", http.StatusFound)
			},
			wantErr: release.ErrNoRelease,
		},
		"not found": {
			handler: http.NotFound,
			wantErr: release.ErrNoRelease,
		},
		"invalid tag": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "/acme/tool/releases/tag/v1.2", http.StatusFound)
			},
			wantErr: semver.ErrInvalid,
		},
		"tag without v": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "/acme/tool/releases/tag/1.2.3", http.StatusFound)
			},
			wantErr: semver.ErrInvalid,
		},
		"unexpected location": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "/login", http.StatusFound)
			},
			wantMsg: "unexpected redirect",
		},
		"server error": {
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			},
			wantMsg: "unexpected HTTP status",
		},
		"ok without redirect": {
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte("<html></html>"))
			},
			wantMsg: "unexpected HTTP status",
		},
		"redirect loop": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "/acme/tool/releases/latest", http.StatusFound)
			},
			wantMsg: "redirects",
		},
		"redirect to another host": {
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "https://evil.example/acme/tool/releases/tag/v9.9.9", http.StatusFound)
			},
			wantMsg: "unexpected host",
		},
		"missing location": {
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusFound)
			},
			wantMsg: "redirect without location",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := newClient(t, tt.handler).Latest(t.Context())
			if err == nil {
				t.Fatal("Latest() succeeded, want error")
			}
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Errorf("Latest() error = %v, want %v", err, tt.wantErr)
			}
			if tt.wantMsg != "" && !strings.Contains(err.Error(), tt.wantMsg) {
				t.Errorf("Latest() error = %v, want message containing %q", err, tt.wantMsg)
			}
		})
	}
}

func TestLatestHonoursCancellation(t *testing.T) {
	t.Parallel()

	c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/acme/tool/releases/tag/v1.0.0", http.StatusFound)
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.Latest(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Latest() error = %v, want context canceled", err)
	}
}
