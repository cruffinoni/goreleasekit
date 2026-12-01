// Package releasetest provides an in-process fake of the GitHub release web
// endpoints and helpers that build release archives, for tests of the
// updater and the installer scripts. It never touches the network.
package releasetest

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cruffinoni/goreleasekit/internal/checksum"
	"github.com/cruffinoni/goreleasekit/release"
)

// File is an archive member. A zero Mode means 0755.
type File struct {
	Name string
	Body string
	Mode int64
}

// TarGz builds a gzip-compressed tar archive of regular files.
func TarGz(t testing.TB, files ...File) []byte {
	t.Helper()

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, f := range files {
		mode := f.Mode
		if mode == 0 {
			mode = 0o755
		}
		hdr := &tar.Header{Name: f.Name, Mode: mode, Size: int64(len(f.Body)), Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write tar header %q: %v", f.Name, err)
		}
		if _, err := tw.Write([]byte(f.Body)); err != nil {
			t.Fatalf("write tar body %q: %v", f.Name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}

// Zip builds a zip archive of regular files.
func Zip(t testing.TB, files ...File) []byte {
	t.Helper()

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range files {
		w, err := zw.Create(f.Name)
		if err != nil {
			t.Fatalf("create zip entry %q: %v", f.Name, err)
		}
		if _, err := w.Write([]byte(f.Body)); err != nil {
			t.Fatalf("write zip entry %q: %v", f.Name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

// WithChecksums returns assets plus a checksums.txt listing all of them.
func WithChecksums(assets map[string][]byte) map[string][]byte {
	out := map[string][]byte{release.ChecksumsFile: checksum.Format(assets)}
	for name, body := range assets {
		out[name] = body
	}
	return out
}

// Server fakes https://github.com for one repository: the /releases/latest
// redirect, tag pages and release asset downloads.
type Server struct {
	// URL is the base URL to pass to the updater or scripts.
	URL string
	// Client is an HTTP client configured for the server.
	Client *http.Client

	prefix string

	mu       sync.Mutex
	latest   string
	assets   map[string][]byte
	requests []string
	block    bool
}

func (s *Server) state(r *http.Request) (latest string, block bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, r.Method+" "+r.URL.Path)
	return s.latest, s.block
}

func (s *Server) asset(key string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	body, ok := s.assets[key]
	return body, ok
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	latest, block := s.state(r)
	if block {
		<-r.Context().Done()
		return
	}

	rest, ok := strings.CutPrefix(r.URL.Path, s.prefix)
	switch {
	case !ok:
		http.NotFound(w, r)
	case rest == "/releases/latest" && latest == "":
		http.Redirect(w, r, s.prefix+"/releases", http.StatusFound)
	case rest == "/releases/latest":
		http.Redirect(w, r, s.prefix+"/releases/tag/"+latest, http.StatusFound)
	case rest == "/releases" || strings.HasPrefix(rest, "/releases/tag/"):
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html></html>"))
	case strings.HasPrefix(rest, "/releases/download/"):
		body, found := s.asset(strings.TrimPrefix(rest, "/releases/download/"))
		if !found {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	default:
		http.NotFound(w, r)
	}
}

// NewServer starts a fake for repo and stops it when the test ends.
func NewServer(t testing.TB, repo release.Repository) *Server {
	t.Helper()

	s := &Server{prefix: "/" + repo.Owner + "/" + repo.Name, assets: make(map[string][]byte)}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	s.URL, s.Client = srv.URL, srv.Client()
	return s
}

// SetLatest sets the tag GitHub reports as latest; an empty tag means the
// repository has no release.
func (s *Server) SetLatest(tag string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.latest = tag
}

// Block makes every request wait until the client gives up.
func (s *Server) Block() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.block = true
}

// PublishRaw adds assets to the release at tag exactly as given.
func (s *Server) PublishRaw(tag string, assets map[string][]byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for name, body := range assets {
		s.assets[tag+"/"+name] = body
	}
}

// Publish adds assets and a matching checksums.txt to the release at tag.
func (s *Server) Publish(tag string, assets map[string][]byte) {
	s.PublishRaw(tag, WithChecksums(assets))
}

// Requests returns every request received so far as "METHOD /path".
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

// Downloads returns the asset download requests received so far.
func (s *Server) Downloads() []string {
	var out []string
	for _, r := range s.Requests() {
		if strings.Contains(r, "/releases/download/") {
			out = append(out, r)
		}
	}
	return out
}
