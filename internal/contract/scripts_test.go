package contract_test

import (
	"bytes"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/cruffinoni/goreleasekit/internal/releasetest"
	"github.com/cruffinoni/goreleasekit/release"
	"github.com/cruffinoni/goreleasekit/semver"
)

var testRepo = release.Repository{Owner: "acme", Name: "tool"}

func repoRoot(t *testing.T) string {
	t.Helper()

	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func readRepoFile(t *testing.T, rel string) string {
	t.Helper()

	b, err := os.ReadFile(filepath.Join(repoRoot(t), filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(b)
}

// requireTools skips the test when a tool needed by the scripts is missing.
func requireTools(t *testing.T, tools ...string) {
	t.Helper()

	for _, tool := range tools {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not available: %v", tool, err)
		}
	}
}

type scriptRun struct {
	stdout, stderr string
	err            error
}

func runShellInstaller(t *testing.T, shell string, srv *releasetest.Server, home string, args ...string) scriptRun {
	t.Helper()

	// Arguments of the form GORELEASEKIT_X=value are passed as environment.
	var extraEnv, scriptArgs []string
	for _, a := range args {
		if strings.HasPrefix(a, "GORELEASEKIT_") && strings.Contains(a, "=") {
			extraEnv = append(extraEnv, a)
		} else {
			scriptArgs = append(scriptArgs, a)
		}
	}
	script := filepath.Join(repoRoot(t), "scripts", "install.sh")
	cmd := exec.CommandContext(t.Context(), shell, append([]string{script}, scriptArgs...)...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"GORELEASEKIT_BASE_URL=" + srv.URL,
		"GORELEASEKIT_REPO=" + testRepo.String(),
		"GORELEASEKIT_BINARY=tool",
	}
	cmd.Env = append(cmd.Env, extraEnv...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	return scriptRun{stdout: stdout.String(), stderr: stderr.String(), err: err}
}

func hostArchive(version string) string {
	return "tool_" + version + "_" + runtime.GOOS + "_" + runtime.GOARCH + ".tar.gz"
}

func publishHost(t *testing.T, srv *releasetest.Server, version string) {
	t.Helper()

	srv.Publish("v"+version, map[string][]byte{
		hostArchive(version): releasetest.TarGz(t,
			releasetest.File{Name: "tool", Body: "#!/bin/sh\necho " + version + "\n"},
			releasetest.File{Name: "LICENSE", Body: "license", Mode: 0o644}),
	})
}

func assertInstalled(t *testing.T, path, version string) {
	t.Helper()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("binary not installed: %v", err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Errorf("mode = %v, want 0755", info.Mode().Perm())
	}
	out, err := exec.CommandContext(t.Context(), path).Output()
	if err != nil || strings.TrimSpace(string(out)) != version {
		t.Fatalf("installed binary printed %q, %v; want %s", out, err, version)
	}
}

func testShellInstaller(t *testing.T, shell string) {
	t.Run("latest stable release", func(t *testing.T) {
		t.Parallel()

		srv := releasetest.NewServer(t, testRepo)
		srv.SetLatest("v1.1.0")
		publishHost(t, srv, "1.1.0")
		home := t.TempDir()

		run := runShellInstaller(t, shell, srv, home)
		if run.err != nil {
			t.Fatalf("install.sh failed: %v\n%s", run.err, run.stderr)
		}
		target := filepath.Join(home, ".local", "bin", "tool")
		assertInstalled(t, target, "1.1.0")
		if !strings.Contains(run.stderr, "Installed tool v1.1.0 to "+target) {
			t.Errorf("installed path not reported:\n%s", run.stderr)
		}
		if !strings.Contains(run.stderr, "is not in your PATH") {
			t.Errorf("PATH hint missing:\n%s", run.stderr)
		}
	})

	t.Run("explicit prerelease into explicit directory", func(t *testing.T) {
		t.Parallel()

		srv := releasetest.NewServer(t, testRepo)
		srv.SetLatest("v1.1.0")
		publishHost(t, srv, "1.2.0-rc.1")
		for _, version := range []string{"1.2.0-rc.1", "v1.2.0-rc.1"} {
			dir := filepath.Join(t.TempDir(), "bin")
			run := runShellInstaller(t, shell, srv, t.TempDir(), "--version", version, "--dir", dir)
			if run.err != nil {
				t.Fatalf("install.sh --version %s failed: %v\n%s", version, run.err, run.stderr)
			}
			assertInstalled(t, filepath.Join(dir, "tool"), "1.2.0-rc.1")
		}
		for _, r := range srv.Requests() {
			if strings.HasSuffix(r, "/releases/latest") {
				t.Errorf("explicit version resolved the latest release")
			}
		}
	})

	t.Run("bounded downloads", func(t *testing.T) {
		t.Parallel()

		// An incompressible 256 KiB binary makes the archive larger than the
		// HTTP server's buffer, so it is sent without Content-Length and only
		// the streaming cap can stop it.
		noise := make([]byte, 256<<10)
		rand.NewChaCha8([32]byte{}).Read(noise)
		srv := releasetest.NewServer(t, testRepo)
		srv.SetLatest("v1.1.0")
		srv.Publish("v1.1.0", map[string][]byte{
			hostArchive("1.1.0"): releasetest.TarGz(t, releasetest.File{Name: "tool", Body: string(noise)}),
		})
		home := t.TempDir()

		run := runShellInstaller(t, shell, srv, home, "GORELEASEKIT_MAX_DOWNLOAD_BYTES=131072")
		if run.err == nil || !strings.Contains(run.stderr, "download exceeds 131072 bytes") ||
			!strings.Contains(run.stderr, hostArchive("1.1.0")) {
			t.Fatalf("install.sh with a 128 KiB limit: %v\n%s", run.err, run.stderr)
		}
		if _, err := os.Stat(filepath.Join(home, ".local", "bin", "tool")); err == nil {
			t.Fatalf("binary installed despite oversized download")
		}
	})

	t.Run("rejections", func(t *testing.T) {
		t.Parallel()

		v := "1.1.0"
		good := releasetest.TarGz(t, releasetest.File{Name: "tool", Body: "x"})
		tests := map[string]struct {
			latest string
			assets map[string][]byte
			args   []string
			want   string
		}{
			"checksum mismatch": {
				latest: "v1.1.0",
				assets: map[string][]byte{
					hostArchive(v):        good,
					release.ChecksumsFile: releasetest.WithChecksums(map[string][]byte{hostArchive(v): []byte("other")})[release.ChecksumsFile],
				},
				want: "checksum mismatch",
			},
			"archive not listed": {
				latest: "v1.1.0",
				assets: map[string][]byte{hostArchive(v): good, release.ChecksumsFile: []byte("")},
				want:   "not listed",
			},
			"path traversal": {
				latest: "v1.1.0",
				assets: releasetest.WithChecksums(map[string][]byte{hostArchive(v): releasetest.TarGz(t,
					releasetest.File{Name: "tool", Body: "x"}, releasetest.File{Name: "../../escape", Body: "evil"})}),
				want: "unsafe archive entry",
			},
			"binary missing": {
				latest: "v1.1.0",
				assets: releasetest.WithChecksums(map[string][]byte{hostArchive(v): releasetest.TarGz(t,
					releasetest.File{Name: "bin/tool", Body: "x"})}),
				want: "exactly one tool",
			},
			"prerelease marked latest": {latest: "v2.0.0-rc.1", want: "prerelease"},
			"invalid latest tag":       {latest: "v2.0", want: "not a valid version"},
			"no release":               {want: "no published release"},
			"invalid version":          {latest: "v1.1.0", args: []string{"--version", "1.2"}, want: "invalid version"},
			"build metadata":           {latest: "v1.1.0", args: []string{"--version", "1.2.3+build"}, want: "invalid version"},
			"missing release asset":    {latest: "v1.1.0", args: []string{"--version", "9.9.9"}, want: "download failed"},
			"unknown argument":         {latest: "v1.1.0", args: []string{"--bogus"}, want: "unknown argument"},
			"dot repository":           {latest: "v1.1.0", args: []string{"--repo", "acme/.."}, want: "invalid repository"},
		}
		for name, tt := range tests {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				srv := releasetest.NewServer(t, testRepo)
				srv.SetLatest(tt.latest)
				srv.PublishRaw("v"+v, tt.assets)
				home := t.TempDir()

				run := runShellInstaller(t, shell, srv, home, tt.args...)
				if run.err == nil {
					t.Fatalf("install.sh succeeded, want failure containing %q", tt.want)
				}
				if !strings.Contains(run.stderr, tt.want) {
					t.Fatalf("stderr = %q, want %q", run.stderr, tt.want)
				}
				if _, err := os.Stat(filepath.Join(home, ".local", "bin", "tool")); err == nil {
					t.Fatalf("binary installed despite failure")
				}
				if _, err := os.Stat(filepath.Join(filepath.Dir(home), "escape")); err == nil {
					t.Fatalf("archive entry escaped")
				}
			})
		}
	})
}

func TestVersionPatternIsShared(t *testing.T) {
	t.Parallel()

	for _, rel := range []string{"scripts/install.sh", "scripts/install.ps1", "scripts/release.sh", ".github/workflows/release.yml"} {
		if !strings.Contains(readRepoFile(t, rel), semver.Pattern) {
			t.Errorf("%s does not embed semver.Pattern verbatim", rel)
		}
	}
}

func TestShellInstaller(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("install.sh targets Linux and macOS")
	}
	requireTools(t, "sh", "curl", "tar")
	if err := release.CurrentPlatform().Validate(); err != nil {
		t.Skip(err)
	}

	shells := []string{"sh"}
	if _, err := exec.LookPath("dash"); err == nil {
		shells = append(shells, "dash")
	}
	for _, shell := range shells {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()
			testShellInstaller(t, shell)
		})
	}
}

func TestPowerShellInstaller(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "windows" {
		t.Skip("install.ps1 targets Windows")
	}
	shell := "pwsh"
	if _, err := exec.LookPath(shell); err != nil {
		shell = "powershell"
	}
	requireTools(t, shell)
	if err := release.CurrentPlatform().Validate(); err != nil {
		t.Skip(err)
	}

	srv := releasetest.NewServer(t, testRepo)
	srv.SetLatest("v1.1.0")
	archiveName := "tool_1.1.0_windows_" + runtime.GOARCH + ".zip"
	srv.Publish("v1.1.0", map[string][]byte{
		archiveName: releasetest.Zip(t, releasetest.File{Name: "tool.exe", Body: "MZ fake 1.1.0"}),
	})
	srv.Publish("v1.2.0-rc.1", map[string][]byte{
		"tool_1.2.0-rc.1_windows_" + runtime.GOARCH + ".zip": releasetest.Zip(t,
			releasetest.File{Name: "tool.exe", Body: "MZ"}, releasetest.File{Name: "../escape", Body: "evil"}),
	})

	run := func(dir string, extra ...string) (string, error) {
		args := append([]string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
			"-File", filepath.Join(repoRoot(t), "scripts", "install.ps1"),
			"-Repo", testRepo.String(), "-Binary", "tool", "-InstallDir", dir}, extra...)
		cmd := exec.CommandContext(t.Context(), shell, args...)
		cmd.Env = append(os.Environ(), "GORELEASEKIT_BASE_URL="+srv.URL)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	dir := t.TempDir()
	out, err := run(dir)
	if err != nil {
		t.Fatalf("install.ps1 failed: %v\n%s", err, out)
	}
	got, err := os.ReadFile(filepath.Join(dir, "tool.exe"))
	if err != nil || string(got) != "MZ fake 1.1.0" {
		t.Fatalf("tool.exe = %q, %v\n%s", got, err, out)
	}
	if !strings.Contains(out, "Installed tool v1.1.0 to "+filepath.Join(dir, "tool.exe")) {
		t.Errorf("installed path not reported:\n%s", out)
	}

	// Reinstalling over an existing executable uses the backup strategy.
	if out, err := run(dir, "-Version", "1.1.0"); err != nil {
		t.Fatalf("reinstall failed: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "tool.exe.old")); err == nil {
		t.Errorf("backup left behind after reinstall")
	}

	if out, err := run(t.TempDir(), "-Version", "v1.2.0-rc.1"); err == nil || !strings.Contains(out, "unsafe archive entry") {
		t.Fatalf("unsafe archive accepted: %v\n%s", err, out)
	}
	if out, err := run(t.TempDir(), "-Version", "1.2"); err == nil || !strings.Contains(out, "invalid version") {
		t.Fatalf("invalid version accepted: %v\n%s", err, out)
	}
}
