package release_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cruffinoni/goreleasekit/release"
	"github.com/cruffinoni/goreleasekit/semver"
)

func staticToken(token string) release.TokenFunc {
	return func(context.Context) (string, error) { return token, nil }
}

func v120(t *testing.T) release.Release {
	t.Helper()

	v, err := semver.Parse("1.2.0")
	if err != nil {
		t.Fatal(err)
	}
	return release.ForVersion(v)
}

func newAPIClient(t *testing.T, token release.TokenFunc, handler http.HandlerFunc) *release.Client {
	t.Helper()

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	api, err := release.ParseBaseURL(srv.URL + "/api/v3")
	if err != nil {
		t.Fatalf("ParseBaseURL() error = %v", err)
	}
	return release.NewClient(testRepo, release.WithAPI(api, token), release.WithHTTPClient(srv.Client()))
}

func TestAPILatest(t *testing.T) {
	t.Parallel()

	c := newAPIClient(t, staticToken("secret"), func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/repos/acme/tool/releases/latest" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer secret" {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.Header.Get("Accept"); got != "application/vnd.github+json" {
			t.Errorf("Accept = %q", got)
		}
		_, _ = w.Write([]byte(`{"tag_name":"v1.4.2","prerelease":false}`))
	})

	rel, err := c.Latest(t.Context())
	if err != nil {
		t.Fatalf("Latest() error = %v", err)
	}
	if rel.Tag != "v1.4.2" || rel.Version.String() != "1.4.2" {
		t.Fatalf("Latest() = %+v", rel)
	}
}

func TestAPIEmptyTokenSendsNoAuthorization(t *testing.T) {
	t.Parallel()

	c := newAPIClient(t, staticToken(""), func(w http.ResponseWriter, r *http.Request) {
		if _, ok := r.Header["Authorization"]; ok {
			t.Errorf("Authorization sent for an empty token")
		}
		_, _ = w.Write([]byte(`{"tag_name":"v1.0.0"}`))
	})
	if _, err := c.Latest(t.Context()); err != nil {
		t.Fatalf("Latest() error = %v", err)
	}
}

func TestAPILatestErrors(t *testing.T) {
	t.Parallel()

	status := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
	}
	errToken := errors.New("no token")
	tests := map[string]struct {
		token   release.TokenFunc
		handler http.HandlerFunc
		wantErr error
	}{
		"no release":     {handler: status(http.StatusNotFound), wantErr: release.ErrNoRelease},
		"unauthorized":   {handler: status(http.StatusUnauthorized), wantErr: release.ErrUnauthorized},
		"forbidden":      {handler: status(http.StatusForbidden), wantErr: release.ErrUnauthorized},
		"token failure":  {token: func(context.Context) (string, error) { return "", errToken }, wantErr: errToken},
		"token required": {token: func(context.Context) (string, error) { return "", errToken }, wantErr: release.ErrUnauthorized},
		"invalid tag": {
			handler: func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"tag_name":"1.2"}`)) },
			wantErr: semver.ErrInvalid,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			token := tt.token
			if token == nil {
				token = staticToken("secret")
			}
			handler := tt.handler
			if handler == nil {
				handler = func(http.ResponseWriter, *http.Request) { t.Error("request sent without a token") }
			}
			_, err := newAPIClient(t, token, handler).Latest(t.Context())
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Latest() error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestAPILatestServerError(t *testing.T) {
	t.Parallel()

	c := newAPIClient(t, staticToken("secret"), func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	})
	_, err := c.Latest(t.Context())
	if err == nil || errors.Is(err, release.ErrNoRelease) || errors.Is(err, release.ErrUnauthorized) {
		t.Fatalf("Latest() error = %v, want an unclassified error", err)
	}
}

func TestAPIAssetRequest(t *testing.T) {
	t.Parallel()

	var srvURL string
	c := newAPIClient(t, staticToken("secret"), func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/repos/acme/tool/releases/tags/v1.2.0" {
			t.Errorf("path = %s", r.URL.Path)
		}
		srvURL = "http://" + r.Host
		_, _ = w.Write([]byte(`{"tag_name":"v1.2.0","assets":[{"id":7,"name":"checksums.txt"},{"id":9,"name":"tool_1.2.0_linux_amd64.tar.gz"}]}`))
	})

	rel := v120(t)
	req, err := c.AssetRequest(t.Context(), rel, "tool_1.2.0_linux_amd64.tar.gz")
	if err != nil {
		t.Fatalf("AssetRequest() error = %v", err)
	}
	if want := srvURL + "/api/v3/repos/acme/tool/releases/assets/9"; req.URL.String() != want {
		t.Errorf("URL = %s, want %s", req.URL, want)
	}
	if req.Method != http.MethodGet {
		t.Errorf("Method = %s", req.Method)
	}
	if got := req.Header.Get("Accept"); got != "application/octet-stream" {
		t.Errorf("Accept = %q", got)
	}
	if got := req.Header.Get("Authorization"); got != "Bearer secret" {
		t.Errorf("Authorization = %q", got)
	}
}

func TestAPIAssetRequestErrors(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		handler http.HandlerFunc
		wantErr error
	}{
		"missing release": {handler: http.NotFound, wantErr: release.ErrAssetNotFound},
		"missing asset": {
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"tag_name":"v1.2.0","assets":[{"id":7,"name":"checksums.txt"}]}`))
			},
			wantErr: release.ErrAssetNotFound,
		},
		"forbidden": {
			handler: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) },
			wantErr: release.ErrUnauthorized,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rel := v120(t)
			_, err := newAPIClient(t, staticToken("secret"), tt.handler).AssetRequest(t.Context(), rel, "tool_1.2.0_linux_amd64.tar.gz")
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("AssetRequest() error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestWebAssetRequest(t *testing.T) {
	t.Parallel()

	c := release.NewClient(testRepo)
	rel := v120(t)
	req, err := c.AssetRequest(t.Context(), rel, release.ChecksumsFile)
	if err != nil {
		t.Fatalf("AssetRequest() error = %v", err)
	}
	if want := c.AssetURL(rel, release.ChecksumsFile); req.URL.String() != want {
		t.Fatalf("URL = %s, want %s", req.URL, want)
	}
	if _, ok := req.Header["Authorization"]; ok {
		t.Fatal("web request carries Authorization")
	}
}
