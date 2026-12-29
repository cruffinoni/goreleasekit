package updater_test

import (
	"context"
	"errors"
	"testing"

	"github.com/cruffinoni/goreleasekit/internal/releasetest"
	"github.com/cruffinoni/goreleasekit/release"
	"github.com/cruffinoni/goreleasekit/updater"
)

func tokenFunc(token string) release.TokenFunc {
	return func(context.Context) (string, error) { return token, nil }
}

func newAPIUpdater(t *testing.T, fake *releasetest.Server, exe, token string) *updater.Updater {
	t.Helper()

	u, err := updater.New(testRepo, "tool",
		updater.WithAPI(fake.APIURL, tokenFunc(token)),
		updater.WithHTTPClient(fake.Client),
		updater.WithPlatform(linuxAMD64),
		updater.WithExecutable(exe),
	)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return u
}

func TestUpdateThroughAPIInstallsLatestRelease(t *testing.T) {
	t.Parallel()

	fake := releasetest.NewServer(t, testRepo)
	fake.RequireToken("secret")
	fake.SetLatest("v1.1.0")
	linuxRelease(t, fake, "1.1.0")
	exe := writeExecutable(t, "tool", "binary 1.0.0")

	res, err := newAPIUpdater(t, fake, exe, "secret").Update(t.Context(), updater.Request{Current: "1.0.0"})
	if err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	if !res.Updated || res.Release.Tag != "v1.1.0" {
		t.Fatalf("Update() = %+v", res)
	}
	assertContent(t, exe, "binary 1.1.0")
	assertOnlyFile(t, exe)

	auth := fake.StorageAuthorizations()
	if len(auth) != 2 {
		t.Fatalf("storage received %d requests, want checksums and archive", len(auth))
	}
	for _, a := range auth {
		if a != "" {
			t.Errorf("storage host received Authorization %q", a)
		}
	}
}

func TestUpdateThroughAPIExplicitPrerelease(t *testing.T) {
	t.Parallel()

	fake := releasetest.NewServer(t, testRepo)
	fake.RequireToken("secret")
	fake.SetLatest("v1.1.0")
	linuxRelease(t, fake, "1.2.0-rc.1")
	exe := writeExecutable(t, "tool", "binary 1.1.0")

	res, err := newAPIUpdater(t, fake, exe, "secret").Update(t.Context(), updater.Request{Current: "1.1.0", Version: "v1.2.0-rc.1"})
	if err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	if !res.Updated || res.Release.Tag != "v1.2.0-rc.1" {
		t.Fatalf("Update() = %+v", res)
	}
	assertContent(t, exe, "binary 1.2.0-rc.1")
}

func TestUpdateThroughAPIErrors(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		token   string
		version string
		wantErr error
	}{
		"wrong token":     {token: "expired", wantErr: updater.ErrUnauthorized},
		"missing token":   {token: "", wantErr: updater.ErrUnauthorized},
		"missing release": {token: "secret", version: "9.9.9", wantErr: updater.ErrAssetNotFound},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := releasetest.NewServer(t, testRepo)
			fake.RequireToken("secret")
			fake.SetLatest("v1.1.0")
			linuxRelease(t, fake, "1.1.0")
			exe := writeExecutable(t, "tool", "binary 1.0.0")

			_, err := newAPIUpdater(t, fake, exe, tt.token).Update(t.Context(), updater.Request{Current: "1.0.0", Version: tt.version})
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Update() error = %v, want %v", err, tt.wantErr)
			}
			assertContent(t, exe, "binary 1.0.0")
			assertOnlyFile(t, exe)
			if d := fake.Downloads(); len(d) != 0 {
				t.Errorf("downloads = %v, want none", d)
			}
		})
	}
}

func TestCheckThroughAPI(t *testing.T) {
	t.Parallel()

	fake := releasetest.NewServer(t, testRepo)
	fake.RequireToken("secret")
	fake.SetLatest("v1.1.0")
	exe := writeExecutable(t, "tool", "binary 1.0.0")

	res, err := newAPIUpdater(t, fake, exe, "secret").Check(t.Context(), "1.0.0")
	if err != nil {
		t.Fatalf("Check() error = %v", err)
	}
	if !res.UpdateAvailable || res.Latest.Tag != "v1.1.0" {
		t.Fatalf("Check() = %+v", res)
	}
	if d := fake.Downloads(); len(d) != 0 {
		t.Errorf("downloads = %v, want none", d)
	}
}

func TestCheckThroughAPINoRelease(t *testing.T) {
	t.Parallel()

	fake := releasetest.NewServer(t, testRepo)
	exe := writeExecutable(t, "tool", "binary 1.0.0")

	_, err := newAPIUpdater(t, fake, exe, "").Check(t.Context(), "1.0.0")
	if !errors.Is(err, release.ErrNoRelease) {
		t.Fatalf("Check() error = %v, want ErrNoRelease", err)
	}
}

func TestNewRejectsInvalidAPIConfiguration(t *testing.T) {
	t.Parallel()

	tests := map[string][]updater.Option{
		"relative API URL": {updater.WithAPI("api.github.com", tokenFunc(""))},
		"with base URL":    {updater.WithAPI("https://api.github.com", tokenFunc("")), updater.WithBaseURL("https://github.com")},
	}
	for name, opts := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if _, err := updater.New(testRepo, "tool", opts...); err == nil {
				t.Fatal("New() succeeded, want error")
			}
		})
	}
}
