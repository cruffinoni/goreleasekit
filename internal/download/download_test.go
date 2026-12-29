package download_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/cruffinoni/goreleasekit/internal/download"
)

func serve(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

func TestFetchReportsProgress(t *testing.T) {
	t.Parallel()

	body := strings.Repeat("x", 100_000)
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write([]byte(body))
	})

	var (
		buf      bytes.Buffer
		lastDone int64
		total    int64
	)
	n, err := download.Fetch(t.Context(), srv.Client(), srv.URL, &buf, download.Options{
		Limit: int64(len(body)),
		Progress: func(done, tot int64) {
			if done < lastDone {
				t.Errorf("progress went backwards: %d < %d", done, lastDone)
			}
			lastDone, total = done, tot
		},
	})
	if err != nil {
		t.Fatalf("Fetch() error = %v", err)
	}
	if n != int64(len(body)) || buf.String() != body {
		t.Fatalf("Fetch() wrote %d bytes, want %d", n, len(body))
	}
	if lastDone != n || total != n {
		t.Fatalf("final progress = %d/%d, want %d/%d", lastDone, total, n, n)
	}
}

func TestFetchRejectsOversizedBodies(t *testing.T) {
	t.Parallel()

	announced := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("0123456789"))
	})
	_, err := download.Fetch(t.Context(), announced.Client(), announced.URL, &bytes.Buffer{}, download.Options{Limit: 5})
	if !errors.Is(err, download.ErrTooLarge) {
		t.Fatalf("announced oversized body: error = %v, want ErrTooLarge", err)
	}

	chunked := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.(http.Flusher).Flush()
		_, _ = w.Write([]byte("0123456789"))
	})
	var buf bytes.Buffer
	_, err = download.Fetch(t.Context(), chunked.Client(), chunked.URL, &buf, download.Options{Limit: 5})
	if !errors.Is(err, download.ErrTooLarge) {
		t.Fatalf("streamed oversized body: error = %v, want ErrTooLarge", err)
	}
	if buf.Len() > 6 {
		t.Fatalf("wrote %d bytes past the limit", buf.Len())
	}
}

func TestFetchStatusErrors(t *testing.T) {
	t.Parallel()

	notFound := serve(t, http.NotFound)
	_, err := download.Fetch(t.Context(), notFound.Client(), notFound.URL, &bytes.Buffer{}, download.Options{Limit: 10})
	if !errors.Is(err, download.ErrNotFound) {
		t.Fatalf("404: error = %v, want ErrNotFound", err)
	}

	failing := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	})
	_, err = download.Fetch(t.Context(), failing.Client(), failing.URL, &bytes.Buffer{}, download.Options{Limit: 10})
	if err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("502: error = %v", err)
	}
}

func TestFetchRequiresPositiveLimit(t *testing.T) {
	t.Parallel()

	if _, err := download.Fetch(t.Context(), http.DefaultClient, "http://127.0.0.1:1", &bytes.Buffer{}, download.Options{}); err == nil {
		t.Fatal("Fetch() with zero limit succeeded")
	}
}

func TestFetchTruncatedBody(t *testing.T) {
	t.Parallel()

	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write([]byte("short"))
	})
	if _, err := download.Fetch(t.Context(), srv.Client(), srv.URL, &bytes.Buffer{}, download.Options{Limit: 1000}); err == nil {
		t.Fatal("Fetch() of truncated body succeeded")
	}
}

func TestFetchCancellationMidStream(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000000")
		_, _ = w.Write(make([]byte, 1024))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})

	_, err := download.Fetch(ctx, srv.Client(), srv.URL, &bytes.Buffer{}, download.Options{
		Limit:    1 << 20,
		Progress: func(int64, int64) { cancel() },
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Fetch() error = %v, want context.Canceled", err)
	}
}

func TestFetchUnauthorized(t *testing.T) {
	t.Parallel()

	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
		})
		_, err := download.Fetch(t.Context(), srv.Client(), srv.URL, &bytes.Buffer{}, download.Options{Limit: 10})
		if !errors.Is(err, download.ErrUnauthorized) {
			t.Fatalf("%d: error = %v, want ErrUnauthorized", status, err)
		}
	}
}

func TestFetchRequestDropsAuthorizationOnCrossHostRedirect(t *testing.T) {
	t.Parallel()

	var storageAuth []string
	storage := serve(t, func(w http.ResponseWriter, r *http.Request) {
		storageAuth = append(storageAuth, r.Header.Get("Authorization"))
		_, _ = w.Write([]byte("payload"))
	})
	var apiAuth []string
	api := serve(t, func(w http.ResponseWriter, r *http.Request) {
		apiAuth = append(apiAuth, r.Header.Get("Authorization"))
		if r.URL.Path == "/asset" {
			http.Redirect(w, r, "/moved", http.StatusFound)
			return
		}
		http.Redirect(w, r, storage.URL+"/blob", http.StatusFound)
	})

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, api.URL+"/asset", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer secret")
	var buf bytes.Buffer
	if _, err := download.FetchRequest(api.Client(), req, &buf, download.Options{Limit: 100}); err != nil {
		t.Fatalf("FetchRequest() error = %v", err)
	}
	if buf.String() != "payload" {
		t.Fatalf("body = %q", buf.String())
	}
	if len(apiAuth) != 2 || apiAuth[0] != "Bearer secret" || apiAuth[1] != "Bearer secret" {
		t.Errorf("same-host Authorization = %q, want the token on both requests", apiAuth)
	}
	if len(storageAuth) != 1 || storageAuth[0] != "" {
		t.Errorf("cross-host Authorization = %q, want none", storageAuth)
	}
}

func TestFetchRequestKeepsCallerRedirectPolicy(t *testing.T) {
	t.Parallel()

	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	})
	errStop := errors.New("no redirects")
	client := *srv.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return errStop }

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := download.FetchRequest(&client, req, &bytes.Buffer{}, download.Options{Limit: 10}); !errors.Is(err, errStop) {
		t.Fatalf("FetchRequest() error = %v, want the caller's redirect error", err)
	}
}
