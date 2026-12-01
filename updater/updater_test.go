package updater_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cruffinoni/goreleasekit/internal/checksum"
	"github.com/cruffinoni/goreleasekit/internal/releasetest"
	"github.com/cruffinoni/goreleasekit/release"
	"github.com/cruffinoni/goreleasekit/updater"
)

var (
	linuxAMD64   = release.Platform{OS: "linux", Arch: "amd64"}
	windowsARM64 = release.Platform{OS: "windows", Arch: "arm64"}
	testRepo     = release.Repository{Owner: "acme", Name: "tool"}
)

func linuxRelease(t *testing.T, fake *releasetest.Server, version string) {
	t.Helper()
	fake.Publish("v"+version, map[string][]byte{
		"tool_" + version + "_linux_amd64.tar.gz": releasetest.TarGz(t, releasetest.File{Name: "tool", Body: "binary " + version}, releasetest.File{Name: "README.md", Body: "docs"}),
	})
}

func writeExecutable(t *testing.T, name, body string) string {
	t.Helper()

	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(body), 0o750); err != nil {
		t.Fatal(err)
	}
	return p
}

func newUpdater(t *testing.T, fake *releasetest.Server, exe string, opts ...updater.Option) *updater.Updater {
	t.Helper()

	all := []updater.Option{
		updater.WithBaseURL(fake.URL),
		updater.WithHTTPClient(fake.Client),
		updater.WithPlatform(linuxAMD64),
		updater.WithExecutable(exe),
	}
	u, err := updater.New(testRepo, "tool", append(all, opts...)...)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return u
}

func assertContent(t *testing.T, path, want string) {
	t.Helper()

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(got) != want {
		t.Fatalf("%s = %q, want %q", path, got, want)
	}
}

// assertOnlyFile checks that no temporary or backup file was left next to
// the executable.
func assertOnlyFile(t *testing.T, path string) {
	t.Helper()

	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !slices.Equal(names, []string{filepath.Base(path)}) {
		t.Fatalf("directory contains %v, want only %s", names, filepath.Base(path))
	}
}

func TestUpdateInstallsLatestRelease(t *testing.T) {
	t.Parallel()

	fake := releasetest.NewServer(t, testRepo)
	fake.SetLatest("v1.1.0")
	linuxRelease(t, fake, "1.1.0")
	exe := writeExecutable(t, "tool", "binary 1.0.0")

	var stages []updater.Stage
	u := newUpdater(t, fake, exe, updater.WithProgress(func(p updater.Progress) {
		if len(stages) == 0 || stages[len(stages)-1] != p.Stage {
			stages = append(stages, p.Stage)
		}
		if p.Stage == updater.StageDownload && (p.Done <= 0 || p.Total < p.Done) {
			t.Errorf("download progress %d/%d", p.Done, p.Total)
		}
	}))

	res, err := u.Update(t.Context(), updater.Request{Current: "v1.0.0"})
	if err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	if !res.Updated || res.Release.Tag != "v1.1.0" || res.Previous != "v1.0.0" {
		t.Fatalf("Update() = %+v", res)
	}
	wantPath, _ := filepath.EvalSymlinks(exe)
	if res.Path != wantPath {
		t.Errorf("Result.Path = %q, want %q", res.Path, wantPath)
	}
	assertContent(t, exe, "binary 1.1.0")
	assertOnlyFile(t, exe)
	if runtime.GOOS != "windows" {
		info, err := os.Stat(exe)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o750 {
			t.Errorf("mode = %v, want the original 0750", info.Mode().Perm())
		}
	}
	want := []updater.Stage{
		updater.StageResolve, updater.StageChecksums, updater.StageDownload, updater.StageVerify,
		updater.StageExtract, updater.StageReplace, updater.StageDone,
	}
	if !slices.Equal(stages, want) {
		t.Errorf("stages = %v, want %v", stages, want)
	}
}

func TestUpdateWindowsZipArchive(t *testing.T) {
	t.Parallel()

	fake := releasetest.NewServer(t, testRepo)
	fake.SetLatest("v2.0.0")
	fake.Publish("v2.0.0", map[string][]byte{
		"tool_2.0.0_windows_arm64.zip": releasetest.Zip(t, releasetest.File{Name: "tool.exe", Body: "MZ 2.0.0"}),
	})
	exe := writeExecutable(t, "tool.exe", "MZ 1.0.0")
	u := newUpdater(t, fake, exe, updater.WithPlatform(windowsARM64))

	if _, err := u.Update(t.Context(), updater.Request{Current: "1.0.0"}); err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	assertContent(t, exe, "MZ 2.0.0")
	assertOnlyFile(t, exe)
}

func TestUpdateNeverDowngradesByDefault(t *testing.T) {
	t.Parallel()

	for _, current := range []string{"1.1.0", "v1.2.0", "1.2.0-rc.1"} {
		t.Run(current, func(t *testing.T) {
			t.Parallel()

			fake := releasetest.NewServer(t, testRepo)
			fake.SetLatest("v1.1.0")
			linuxRelease(t, fake, "1.1.0")
			exe := writeExecutable(t, "tool", "current")

			res, err := newUpdater(t, fake, exe).Update(t.Context(), updater.Request{Current: current})
			if err != nil {
				t.Fatalf("Update() error = %v", err)
			}
			if res.Updated {
				t.Fatalf("Update() replaced %s with older or equal v1.1.0", current)
			}
			if d := fake.Downloads(); len(d) != 0 {
				t.Fatalf("downloaded %v while up to date", d)
			}
			assertContent(t, exe, "current")
		})
	}
}

func TestUpdateExplicitVersion(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		current string
		version string
	}{
		"downgrade":       {current: "1.1.0", version: "1.0.0"},
		"prerelease":      {current: "1.0.0", version: "v1.2.0-rc.1"},
		"reinstall":       {current: "1.0.0", version: "1.0.0"},
		"from dev builds": {current: "dev", version: "v1.0.0"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := releasetest.NewServer(t, testRepo)
			fake.SetLatest("v1.1.0")
			for _, v := range []string{"1.0.0", "1.1.0", "1.2.0-rc.1"} {
				linuxRelease(t, fake, v)
			}
			exe := writeExecutable(t, "tool", "current")

			res, err := newUpdater(t, fake, exe).Update(t.Context(), updater.Request{Current: tt.current, Version: tt.version})
			if err != nil {
				t.Fatalf("Update() error = %v", err)
			}
			want := strings.TrimPrefix(tt.version, "v")
			if !res.Updated || res.Release.Version.String() != want {
				t.Fatalf("Update() = %+v, want %s installed", res, want)
			}
			assertContent(t, exe, "binary "+want)
			for _, p := range fake.Requests() {
				if strings.HasSuffix(p, "/releases/latest") {
					t.Errorf("explicit version resolved the latest release")
				}
			}
		})
	}
}

func TestUpdateRejectsInvalidRequests(t *testing.T) {
	t.Parallel()

	fake := releasetest.NewServer(t, testRepo)
	fake.SetLatest("v1.1.0")
	exe := writeExecutable(t, "tool", "current")
	u := newUpdater(t, fake, exe)

	if _, err := u.Update(t.Context(), updater.Request{Current: "dev"}); !errors.Is(err, updater.ErrInvalidCurrentVersion) {
		t.Errorf("dev build default update: error = %v, want ErrInvalidCurrentVersion", err)
	}
	if _, err := u.Update(t.Context(), updater.Request{Current: "1.0.0", Version: "1.0"}); err == nil {
		t.Errorf("malformed explicit version accepted")
	}
	if _, err := u.Update(t.Context(), updater.Request{Current: "1.0.0", Version: "1.0.0+meta"}); err == nil {
		t.Errorf("explicit version with build metadata accepted")
	}
	assertContent(t, exe, "current")
}

func TestUpdateRejectsPrereleaseMarkedLatest(t *testing.T) {
	t.Parallel()

	fake := releasetest.NewServer(t, testRepo)
	fake.SetLatest("v2.0.0-rc.1")
	exe := writeExecutable(t, "tool", "current")

	_, err := newUpdater(t, fake, exe).Update(t.Context(), updater.Request{Current: "1.0.0"})
	if !errors.Is(err, updater.ErrPrereleaseLatest) {
		t.Fatalf("Update() error = %v, want ErrPrereleaseLatest", err)
	}
}

func TestUpdateNoRelease(t *testing.T) {
	t.Parallel()

	exe := writeExecutable(t, "tool", "current")
	_, err := newUpdater(t, releasetest.NewServer(t, testRepo), exe).Update(t.Context(), updater.Request{Current: "1.0.0"})
	if !errors.Is(err, release.ErrNoRelease) {
		t.Fatalf("Update() error = %v, want release.ErrNoRelease", err)
	}
}

func TestUpdateVerificationFailures(t *testing.T) {
	t.Parallel()

	const asset = "tool_1.1.0_linux_amd64.tar.gz"
	good := releasetest.TarGz(t, releasetest.File{Name: "tool", Body: "binary 1.1.0"})
	tests := map[string]struct {
		assets  map[string][]byte
		opts    []updater.Option
		wantErr error
	}{
		"checksum mismatch": {
			assets: map[string][]byte{
				asset:                 good,
				release.ChecksumsFile: checksum.Format(map[string][]byte{asset: []byte("tampered")}),
			},
			wantErr: updater.ErrChecksumMismatch,
		},
		"malformed checksums": {
			assets:  map[string][]byte{asset: good, release.ChecksumsFile: []byte("<html>rate limited</html>")},
			wantErr: updater.ErrChecksumMismatch,
		},
		"archive not listed": {
			assets: map[string][]byte{
				asset:                 good,
				release.ChecksumsFile: checksum.Format(map[string][]byte{"other.tar.gz": good}),
			},
			wantErr: updater.ErrAssetNotFound,
		},
		"checksums missing": {
			assets:  map[string][]byte{asset: good},
			wantErr: updater.ErrAssetNotFound,
		},
		"archive missing": {
			assets:  map[string][]byte{release.ChecksumsFile: checksum.Format(map[string][]byte{asset: good})},
			wantErr: updater.ErrAssetNotFound,
		},
		"binary missing from archive": {
			assets:  releasetest.WithChecksums(map[string][]byte{asset: releasetest.TarGz(t, releasetest.File{Name: "other", Body: "x"})}),
			wantErr: updater.ErrAssetNotFound,
		},
		"path traversal": {
			assets: releasetest.WithChecksums(map[string][]byte{
				asset: releasetest.TarGz(t, releasetest.File{Name: "tool", Body: "binary"}, releasetest.File{Name: "../../escape", Body: "evil"}),
			}),
			wantErr: updater.ErrUnsafeArchive,
		},
		"archive too large": {
			assets:  releasetest.WithChecksums(map[string][]byte{asset: good}),
			opts:    []updater.Option{updater.WithMaxArchiveSize(16)},
			wantErr: updater.ErrTooLarge,
		},
		"binary too large": {
			assets:  releasetest.WithChecksums(map[string][]byte{asset: good}),
			opts:    []updater.Option{updater.WithMaxBinarySize(4)},
			wantErr: updater.ErrUnsafeArchive,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := releasetest.NewServer(t, testRepo)
			fake.SetLatest("v1.1.0")
			fake.PublishRaw("v1.1.0", tt.assets)
			exe := writeExecutable(t, "tool", "binary 1.0.0")

			_, err := newUpdater(t, fake, exe, tt.opts...).Update(t.Context(), updater.Request{Current: "1.0.0"})
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Update() error = %v, want %v", err, tt.wantErr)
			}
			assertContent(t, exe, "binary 1.0.0")
			assertOnlyFile(t, exe)
			if _, err := os.Stat(filepath.Join(filepath.Dir(filepath.Dir(exe)), "escape")); err == nil {
				t.Fatalf("archive entry escaped the extraction directory")
			}
		})
	}
}

func TestUpdateCancellationDuringDownload(t *testing.T) {
	t.Parallel()

	fake := releasetest.NewServer(t, testRepo)
	fake.SetLatest("v1.1.0")
	linuxRelease(t, fake, "1.1.0")
	exe := writeExecutable(t, "tool", "binary 1.0.0")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	u := newUpdater(t, fake, exe, updater.WithProgress(func(p updater.Progress) {
		if p.Stage == updater.StageDownload {
			cancel()
		}
	}))

	if _, err := u.Update(ctx, updater.Request{Current: "1.0.0"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Update() error = %v, want context.Canceled", err)
	}
	assertContent(t, exe, "binary 1.0.0")
	assertOnlyFile(t, exe)
}

func TestUpdateTimeout(t *testing.T) {
	t.Parallel()

	fake := releasetest.NewServer(t, testRepo)
	fake.Block()
	exe := writeExecutable(t, "tool", "binary 1.0.0")
	u := newUpdater(t, fake, exe, updater.WithTimeout(50*time.Millisecond))

	if _, err := u.Update(t.Context(), updater.Request{Current: "1.0.0"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Update() error = %v, want context.DeadlineExceeded", err)
	}
	assertContent(t, exe, "binary 1.0.0")
}

func TestUpdateFollowsSymlinkedExecutable(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("symlinks require extra privileges on Windows")
	}
	fake := releasetest.NewServer(t, testRepo)
	fake.SetLatest("v1.1.0")
	linuxRelease(t, fake, "1.1.0")
	real := writeExecutable(t, "tool", "binary 1.0.0")
	link := filepath.Join(t.TempDir(), "tool")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}

	if _, err := newUpdater(t, fake, link).Update(t.Context(), updater.Request{Current: "1.0.0"}); err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	assertContent(t, real, "binary 1.1.0")
	if target, err := os.Readlink(link); err != nil || target != real {
		t.Fatalf("symlink changed: %q, %v", target, err)
	}
}

func TestUpdateReadOnlyDirectory(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("directory permissions are not enforced for this user")
	}
	fake := releasetest.NewServer(t, testRepo)
	fake.SetLatest("v1.1.0")
	linuxRelease(t, fake, "1.1.0")
	exe := writeExecutable(t, "tool", "binary 1.0.0")
	dir := filepath.Dir(exe)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	_, err := newUpdater(t, fake, exe).Update(t.Context(), updater.Request{Current: "1.0.0"})
	if err == nil || !strings.Contains(err.Error(), "writable") {
		t.Fatalf("Update() error = %v, want a writable-directory error", err)
	}
	assertContent(t, exe, "binary 1.0.0")
}

func TestUpdateMissingExecutable(t *testing.T) {
	t.Parallel()

	fake := releasetest.NewServer(t, testRepo)
	exe := filepath.Join(t.TempDir(), "tool")
	if _, err := newUpdater(t, fake, exe).Update(t.Context(), updater.Request{Current: "1.0.0"}); err == nil {
		t.Fatal("Update() of a missing executable succeeded")
	}
}

func TestCheck(t *testing.T) {
	t.Parallel()

	fake := releasetest.NewServer(t, testRepo)
	fake.SetLatest("v1.1.0")
	u := newUpdater(t, fake, writeExecutable(t, "tool", "x"))

	res, err := u.Check(t.Context(), "1.0.0")
	if err != nil || !res.UpdateAvailable || res.Latest.Tag != "v1.1.0" || res.Current.String() != "1.0.0" {
		t.Fatalf("Check(1.0.0) = %+v, %v", res, err)
	}
	if res, err = u.Check(t.Context(), "v1.1.0"); err != nil || res.UpdateAvailable {
		t.Fatalf("Check(1.1.0) = %+v, %v", res, err)
	}
	if _, err := u.Check(t.Context(), "dev"); !errors.Is(err, updater.ErrInvalidCurrentVersion) {
		t.Fatalf("Check(dev) error = %v", err)
	}
	if d := fake.Downloads(); len(d) != 0 {
		t.Fatalf("Check downloaded %v", d)
	}
}

func TestNewValidatesConfiguration(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		binary  string
		opts    []updater.Option
		wantErr error
	}{
		"unsupported os":      {binary: "tool", opts: []updater.Option{updater.WithPlatform(release.Platform{OS: "plan9", Arch: "amd64"})}, wantErr: release.ErrUnsupportedPlatform},
		"unsupported arch":    {binary: "tool", opts: []updater.Option{updater.WithPlatform(release.Platform{OS: "linux", Arch: "riscv64"})}, wantErr: release.ErrUnsupportedPlatform},
		"invalid binary":      {binary: "../tool", wantErr: release.ErrInvalidBinaryName},
		"invalid base url":    {binary: "tool", opts: []updater.Option{updater.WithBaseURL("ftp://example.com")}},
		"zero timeout":        {binary: "tool", opts: []updater.Option{updater.WithTimeout(0)}},
		"negative size limit": {binary: "tool", opts: []updater.Option{updater.WithMaxArchiveSize(-1)}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			opts := append([]updater.Option{updater.WithPlatform(linuxAMD64)}, tt.opts...)
			_, err := updater.New(testRepo, tt.binary, opts...)
			if err == nil {
				t.Fatal("New() succeeded")
			}
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Fatalf("New() error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestExecutableDefaultsToRunningBinary(t *testing.T) {
	t.Parallel()

	u, err := updater.New(testRepo, "tool", updater.WithPlatform(linuxAMD64))
	if err != nil {
		t.Fatal(err)
	}
	got, err := u.Executable()
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if want, _ := filepath.EvalSymlinks(self); got != want {
		t.Fatalf("Executable() = %q, want %q", got, want)
	}
}

func TestRemoveBackup(t *testing.T) {
	t.Parallel()

	exe := writeExecutable(t, "tool.exe", "x")
	if err := updater.RemoveBackup(exe); err != nil {
		t.Fatalf("RemoveBackup() without backup error = %v", err)
	}
	if err := os.WriteFile(updater.BackupPath(exe), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := updater.RemoveBackup(exe); err != nil {
		t.Fatalf("RemoveBackup() error = %v", err)
	}
	assertOnlyFile(t, exe)
}

func TestStageString(t *testing.T) {
	t.Parallel()

	if updater.StageDownload.String() != "download" || updater.Stage(0).String() != "unknown" {
		t.Fatalf("unexpected Stage names")
	}
}
