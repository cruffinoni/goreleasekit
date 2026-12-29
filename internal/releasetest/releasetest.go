// Package releasetest provides an in-process fake of the GitHub release web
// and REST API endpoints and helpers that build release archives, for tests
// of the updater and the installer scripts. It never touches the network.
package releasetest

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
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
// redirect, tag pages and release asset downloads. Under APIURL it also fakes
// the REST API: the latest release, releases by tag and asset downloads,
// which redirect to a separate storage host as GitHub does.
type Server struct {
	// URL is the base URL to pass to the updater or scripts.
	URL string
	// APIURL is the REST API base URL to pass to WithAPI.
	APIURL string
	// Client is an HTTP client configured for the server.
	Client *http.Client

	prefix    string
	apiPrefix string
	storage   string

	mu          sync.Mutex
	latest      string
	assets      map[string][]byte
	assetIDs    map[string]int64
	token       string
	requests    []string
	storageAuth []string
	block       bool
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

type apiAsset struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type apiRelease struct {
	TagName string     `json:"tag_name"`
	Assets  []apiAsset `json:"assets"`
}

func (s *Server) authorized(r *http.Request) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token == "" || r.Header.Get("Authorization") == "Bearer "+s.token
}

func (s *Server) releaseByTag(tag string) (apiRelease, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rel := apiRelease{TagName: tag}
	for key, id := range s.assetIDs {
		if name, ok := strings.CutPrefix(key, tag+"/"); ok {
			rel.Assets = append(rel.Assets, apiAsset{ID: id, Name: name})
		}
	}
	slices.SortFunc(rel.Assets, func(a, b apiAsset) int { return int(a.ID - b.ID) })
	return rel, len(rel.Assets) > 0
}

func (s *Server) assetKey(id int64) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, assetID := range s.assetIDs {
		if assetID == id {
			return key, true
		}
	}
	return "", false
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// serveAPI fakes the REST API endpoints under /repos/OWNER/REPO.
func (s *Server) serveAPI(w http.ResponseWriter, r *http.Request, latest, rest string) {
	if !s.authorized(r) {
		http.Error(w, `{"message":"Bad credentials"}`, http.StatusUnauthorized)
		return
	}
	switch {
	case rest == "/releases/latest" && latest == "":
		http.NotFound(w, r)
	case rest == "/releases/latest":
		writeJSON(w, apiRelease{TagName: latest})
	case strings.HasPrefix(rest, "/releases/tags/"):
		rel, ok := s.releaseByTag(strings.TrimPrefix(rest, "/releases/tags/"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, rel)
	case strings.HasPrefix(rest, "/releases/assets/"):
		id, err := strconv.ParseInt(strings.TrimPrefix(rest, "/releases/assets/"), 10, 64)
		key, ok := s.assetKey(id)
		if err != nil || !ok {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Accept") != "application/octet-stream" {
			writeJSON(w, apiAsset{ID: id, Name: key})
			return
		}
		http.Redirect(w, r, s.storage+"/storage/"+key, http.StatusFound)
	default:
		http.NotFound(w, r)
	}
}

// serveStorage fakes the host that serves asset content after the API
// redirect. It records the Authorization header of every request.
func (s *Server) serveStorage(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.requests = append(s.requests, r.Method+" "+r.URL.Path)
	s.storageAuth = append(s.storageAuth, r.Header.Get("Authorization"))
	s.mu.Unlock()

	body, found := s.asset(strings.TrimPrefix(r.URL.Path, "/storage/"))
	if !found {
		http.NotFound(w, r)
		return
	}
	_, _ = w.Write(body)
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	latest, block := s.state(r)
	if block {
		<-r.Context().Done()
		return
	}

	if rest, ok := strings.CutPrefix(r.URL.Path, s.apiPrefix); ok {
		s.serveAPI(w, r, latest, rest)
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

	s := &Server{
		prefix:    "/" + repo.Owner + "/" + repo.Name,
		apiPrefix: "/api/repos/" + repo.Owner + "/" + repo.Name,
		assets:    make(map[string][]byte),
		assetIDs:  make(map[string]int64),
	}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	storage := httptest.NewServer(http.HandlerFunc(s.serveStorage))
	t.Cleanup(storage.Close)
	s.URL, s.APIURL, s.Client, s.storage = srv.URL, srv.URL+"/api", srv.Client(), storage.URL
	return s
}

// RequireToken makes every REST API request fail with 401 unless it carries
// "Authorization: Bearer token".
func (s *Server) RequireToken(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.token = token
}

// StorageAuthorizations returns the Authorization header of every request
// the storage host received, in order. Empty strings mean no header.
func (s *Server) StorageAuthorizations() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.storageAuth)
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
		key := tag + "/" + name
		s.assets[key] = body
		if _, ok := s.assetIDs[key]; !ok {
			s.assetIDs[key] = int64(len(s.assetIDs) + 1)
		}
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

// Downloads returns the asset download requests received so far, through
// the web endpoints or the storage host.
func (s *Server) Downloads() []string {
	var out []string
	for _, r := range s.Requests() {
		if strings.Contains(r, "/releases/download/") || strings.Contains(r, " /storage/") {
			out = append(out, r)
		}
	}
	return out
}
