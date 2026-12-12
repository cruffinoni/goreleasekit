package contract_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/cruffinoni/goreleasekit/buildinfo"
	"github.com/cruffinoni/goreleasekit/internal/releasetest"
	"github.com/cruffinoni/goreleasekit/release"
	"github.com/cruffinoni/goreleasekit/semver"
)

const buildinfoPkg = "github.com/cruffinoni/goreleasekit/buildinfo"

// buildHelloWith compiles the example. When injected carries no version the
// binary is built without linker flags, like a plain go build.
func buildHelloWith(t *testing.T, goTool string, injected buildinfo.Injected, outDir string) string {
	t.Helper()

	out := filepath.Join(outDir, release.CurrentPlatform().Executable("hello"))
	args := []string{"build", "-buildvcs=false", "-trimpath"}
	if injected.Version != "" {
		ldflags := strings.Join([]string{
			"-X", buildinfoPkg + ".version=" + injected.Version,
			"-X", buildinfoPkg + ".commit=" + injected.Commit,
			"-X", buildinfoPkg + ".date=" + injected.Date,
			"-X", buildinfoPkg + ".snapshot=" + injected.Snapshot,
		}, " ")
		args = append(args, "-ldflags", ldflags)
	}
	args = append(args, "-o", out, "./examples/hello")
	// -buildvcs=false keeps the linker-injected commit and date authoritative
	// even when the work tree has uncommitted changes, which would otherwise
	// add a "-dirty" marker that the release build never has.
	cmd := exec.CommandContext(t.Context(), goTool, args...)
	cmd.Dir = repoRoot(t)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build hello %s: %v\n%s", injected.Version, err, b)
	}
	return out
}

// buildHello compiles the example with the linker flags of the GoReleaser
// template and returns the executable path.
func buildHello(t *testing.T, goTool, version, outDir string) string {
	t.Helper()

	return buildHelloWith(t, goTool, buildinfo.Injected{
		Version:  version,
		Commit:   "0123456789abcdef0123456789abcdef01234567",
		Date:     "2026-01-02T03:04:05Z",
		Snapshot: "false",
	}, outDir)
}

// publishHello publishes a hello build for the host platform as a release.
func publishHello(t *testing.T, srv *releasetest.Server, goTool, version string) {
	t.Helper()

	bin, err := os.ReadFile(buildHello(t, goTool, version, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	v, err := semver.Parse(version)
	if err != nil {
		t.Fatal(err)
	}
	platform := release.CurrentPlatform()
	name, err := release.ArchiveName("hello", v, platform)
	if err != nil {
		t.Fatal(err)
	}
	member := releasetest.File{Name: platform.Executable("hello"), Body: string(bin)}
	archive := releasetest.TarGz(t, member)
	if platform.OS == "windows" {
		archive = releasetest.Zip(t, member)
	}
	srv.Publish(v.Tag(), map[string][]byte{name: archive})
}

func runHello(t *testing.T, exe, baseURL string, args ...string) string {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), exe, args...)
	cmd.Env = append(os.Environ(), "HELLO_RELEASES_BASE_URL="+baseURL)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("hello %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// TestExampleSelfUpdate builds the example consumer, publishes newer builds
// on a fake GitHub and lets the running binary replace itself.
func TestExampleSelfUpdate(t *testing.T) {
	t.Parallel()

	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Skipf("go tool not available: %v", err)
	}
	if err := release.CurrentPlatform().Validate(); err != nil {
		t.Skip(err)
	}

	srv := releasetest.NewServer(t, release.Repository{Owner: "cruffinoni", Name: "hello"})
	publishHello(t, srv, goTool, "1.0.0")
	publishHello(t, srv, goTool, "1.1.0")
	publishHello(t, srv, goTool, "1.2.0-rc.1")
	srv.SetLatest("v1.1.0")

	exe := buildHello(t, goTool, "1.0.0", t.TempDir())
	if got, want := runHello(t, exe, srv.URL, "version"), "1.0.0 (commit 0123456789ab, built 2026-01-02T03:04:05Z)\n"; got != want {
		t.Fatalf("version = %q, want %q (linker flags of the template do not reach buildinfo)", got, want)
	}

	if out := runHello(t, exe, srv.URL, "update", "-check"); !strings.Contains(out, "update available: v1.0.0 -> v1.1.0") {
		t.Fatalf("update -check = %q", out)
	}
	if out := runHello(t, exe, srv.URL, "update"); !strings.Contains(out, "to v1.1.0") {
		t.Fatalf("update = %q", out)
	}
	if out := runHello(t, exe, srv.URL, "version"); !strings.HasPrefix(out, "1.1.0 ") {
		t.Fatalf("version after update = %q, want 1.1.0", out)
	}
	if out := runHello(t, exe, srv.URL, "update"); !strings.Contains(out, "already up to date") {
		t.Fatalf("second update = %q", out)
	}

	runHello(t, exe, srv.URL, "update", "-version", "v1.2.0-rc.1")
	if out := runHello(t, exe, srv.URL, "version"); !strings.HasPrefix(out, "1.2.0-rc.1 ") {
		t.Fatalf("version after prerelease update = %q", out)
	}
	runHello(t, exe, srv.URL, "update", "-version", "1.0.0")
	if out := runHello(t, exe, srv.URL, "version"); !strings.HasPrefix(out, "1.0.0 ") {
		t.Fatalf("version after downgrade = %q", out)
	}

	installDir := filepath.Join(t.TempDir(), "bin")
	out := runHello(t, exe, srv.URL, "install", "-dir", installDir)
	installed := filepath.Join(installDir, release.CurrentPlatform().Executable("hello"))
	if !strings.Contains(out, "installed "+installed) {
		t.Fatalf("install = %q, want installed path %s", out, installed)
	}
	if out := runHello(t, installed, srv.URL, "version"); !strings.HasPrefix(out, "1.0.0 ") {
		t.Fatalf("installed version = %q", out)
	}
	if runtime.GOOS != "windows" {
		entries, err := os.ReadDir(filepath.Dir(exe))
		if err != nil || len(entries) != 1 {
			t.Fatalf("updates left files next to the executable: %v, %v", entries, err)
		}
	}
}

// TestExampleSkipsUpdateCheckForLocalBuilds checks that binaries that were
// never published (go build and GoReleaser snapshot builds) do not announce
// updates and do not contact the release server.
func TestExampleSkipsUpdateCheckForLocalBuilds(t *testing.T) {
	t.Parallel()

	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Skipf("go tool not available: %v", err)
	}
	if err := release.CurrentPlatform().Validate(); err != nil {
		t.Skip(err)
	}

	srv := releasetest.NewServer(t, release.Repository{Owner: "cruffinoni", Name: "hello"})
	publishHello(t, srv, goTool, "1.1.0")
	srv.SetLatest("v1.1.0")

	builds := map[string]string{
		"local build": buildHelloWith(t, goTool, buildinfo.Injected{}, t.TempDir()),
		"snapshot build": buildHelloWith(t, goTool, buildinfo.Injected{
			Version:  "1.2.3",
			Commit:   "0123456789abcdef0123456789abcdef01234567",
			Date:     "2026-01-02T03:04:05Z",
			Snapshot: "true",
		}, t.TempDir()),
	}
	for name, exe := range builds {
		t.Run(name, func(t *testing.T) {
			before := len(srv.Requests())
			out := runHello(t, exe, srv.URL, "update", "-check")
			if !strings.Contains(out, "update check skipped: not a release build") {
				t.Fatalf("update -check = %q, want a skip notice", out)
			}
			if strings.Contains(out, "update available") || strings.Contains(out, "up to date") {
				t.Fatalf("update -check = %q, want neither an update nor an up-to-date notice", out)
			}
			if reqs := srv.Requests(); len(reqs) != before {
				t.Fatalf("update -check contacted the release server: %v", reqs[before:])
			}
		})
	}
}

// TestGoReleaserConfigs validates the template and the example configuration
// with GoReleaser when it is installed.
func TestGoReleaserConfigs(t *testing.T) {
	t.Parallel()

	goreleaser, err := exec.LookPath("goreleaser")
	if err != nil {
		t.Skipf("goreleaser not available: %v", err)
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skipf("git not available: %v", err)
	}

	for _, rel := range []string{"templates/goreleaser.yaml", "examples/hello/.goreleaser.yaml"} {
		t.Run(rel, func(t *testing.T) {
			t.Parallel()

			// GoReleaser only validates configurations inside a Git repository.
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, ".goreleaser.yaml"), []byte(readRepoFile(t, rel)), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://github.com/acme/tool.git"}} {
				cmd := exec.CommandContext(t.Context(), git, args...)
				cmd.Dir = dir
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v\n%s", args, err, out)
				}
			}
			cmd := exec.CommandContext(t.Context(), goreleaser, "check")
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("goreleaser check %s: %v\n%s", rel, err, out)
			}
		})
	}
}

// TestTemplateMatchesContract checks the template settings that the updater
// and installer scripts depend on.
func TestTemplateMatchesContract(t *testing.T) {
	t.Parallel()

	for _, rel := range []string{"templates/goreleaser.yaml", "examples/hello/.goreleaser.yaml"} {
		cfg := readRepoFile(t, rel)
		for _, want := range []string{
			`name_template: "{{ .ProjectName }}_{{ .Version }}_{{ .Os }}_{{ .Arch }}"`,
			"formats: [tar.gz]",
			"formats: [zip]",
			"wrap_in_directory: false",
			"name_template: checksums.txt",
			"algorithm: sha256",
			"CGO_ENABLED=0",
			"goos: [linux, darwin, windows]",
			"goarch: [amd64, arm64]",
			"prerelease: auto",
			`make_latest: '{{ envOrDefault "GORELEASEKIT_MAKE_LATEST" "false" }}'`,
			buildinfoPkg + ".version={{ .Version }}",
			buildinfoPkg + ".commit={{ .FullCommit }}",
			buildinfoPkg + ".date={{ .Date }}",
			buildinfoPkg + ".snapshot={{ .IsSnapshot }}",
		} {
			if !strings.Contains(cfg, want) {
				t.Errorf("%s is missing %q", rel, want)
			}
		}
	}
}
