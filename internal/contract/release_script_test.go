package contract_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// stubGH is a gh replacement: `gh api` applies the --jq expression it is given
// to the JSON in $STUB_RUNS, so the script's real CI query is exercised.
const stubGH = `#!/bin/sh
case "$1 $2" in
"release view")
	case "$STUB_RELEASE" in
	exists) echo "v1.0.0" ;;
	error) echo "HTTP 502: bad gateway" >&2; exit 1 ;;
	*) echo "release not found" >&2; exit 1 ;;
	esac
	;;
"api repos/acme/tool/actions/workflows/"*)
	query=""
	while [ $# -gt 0 ]; do
		[ "$1" = --jq ] && query="$2"
		shift
	done
	jq -r "$query" "$STUB_RUNS"
	;;
*) echo "unexpected gh call: $*" >&2; exit 99 ;;
esac
`

const (
	runSuccess   = `{"workflow_runs":[{"event":"push","status":"completed","conclusion":"success","created_at":"2026-01-01T00:00:00Z","html_url":"https://ci/1"}]}`
	runFailure   = `{"workflow_runs":[{"event":"push","status":"completed","conclusion":"failure","created_at":"2026-01-01T00:00:00Z","html_url":"https://ci/1"}]}`
	runCancelled = `{"workflow_runs":[{"event":"push","status":"completed","conclusion":"cancelled","created_at":"2026-01-01T00:00:00Z","html_url":"https://ci/1"}]}`
	runPending   = `{"workflow_runs":[{"event":"push","status":"in_progress","conclusion":null,"created_at":"2026-01-01T00:00:00Z","html_url":"https://ci/1"}]}`
	runMissing   = `{"workflow_runs":[]}`
	// A newer failed rerun supersedes an older success; pull request runs are ignored.
	runLatestFailed = `{"workflow_runs":[
		{"event":"push","status":"completed","conclusion":"success","created_at":"2026-01-01T00:00:00Z","html_url":"https://ci/1"},
		{"event":"push","status":"completed","conclusion":"failure","created_at":"2026-01-02T00:00:00Z","html_url":"https://ci/2"}]}`
	runPROnly = `{"workflow_runs":[{"event":"pull_request","status":"completed","conclusion":"success","created_at":"2026-01-01T00:00:00Z","html_url":"https://ci/1"}]}`
)

type releaseEnv struct {
	work, remote string
	env          []string
}

func (e releaseEnv) git(t *testing.T, dir string, args ...string) string {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = e.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (e releaseEnv) commit(t *testing.T, name string) {
	t.Helper()

	if err := os.WriteFile(filepath.Join(e.work, name), []byte(name), 0o644); err != nil {
		t.Fatal(err)
	}
	e.git(t, e.work, "add", name)
	e.git(t, e.work, "commit", "--quiet", "-m", name)
}

func newReleaseEnv(t *testing.T, runs string) releaseEnv {
	t.Helper()

	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(stubGH), 0o755); err != nil {
		t.Fatal(err)
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Skipf("git not available: %v", err)
	}
	// A git wrapper that can make ls-remote fail, to check the script fails closed.
	wrapper := "#!/bin/sh\nif [ \"$1\" = ls-remote ] && [ -n \"$STUB_LSREMOTE_FAIL\" ]; then exit 128; fi\nexec " + realGit + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	runsFile := filepath.Join(root, "runs.json")
	if err := os.WriteFile(runsFile, []byte(runs), 0o644); err != nil {
		t.Fatal(err)
	}
	e := releaseEnv{
		work:   filepath.Join(root, "work"),
		remote: filepath.Join(root, "remote.git"),
		env: append(os.Environ(),
			"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
			"HOME="+root,
			"GIT_CONFIG_GLOBAL="+os.DevNull,
			"GIT_CONFIG_SYSTEM="+os.DevNull,
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
			"STUB_RUNS="+runsFile,
			"STUB_RELEASE=",
			"GITHUB_REPOSITORY=acme/tool",
		),
	}
	e.git(t, root, "init", "--quiet", "--bare", "--initial-branch=master", e.remote)
	e.git(t, root, "init", "--quiet", "--initial-branch=master", e.work)
	e.git(t, e.work, "remote", "add", "origin", e.remote)
	e.commit(t, "one")
	e.git(t, e.work, "push", "--quiet", "origin", "master")
	return e
}

func (e releaseEnv) release(t *testing.T, args ...string) (string, error) {
	t.Helper()

	script := filepath.Join(repoRoot(t), "scripts", "release.sh")
	cmd := exec.CommandContext(t.Context(), "bash", append([]string{script}, args...)...)
	cmd.Dir = e.work
	cmd.Env = e.env
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.String(), err
}

// TestReleaseScriptRefuses runs scripts/release.sh against a temporary
// repository with a bare remote and a stub gh.
func TestReleaseScriptRefuses(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("release.sh is tested on Linux and macOS")
	}
	requireTools(t, "bash", "git", "jq")

	tests := map[string]struct {
		runs    string
		version string
		setup   func(t *testing.T, e *releaseEnv)
		want    string
	}{
		"invalid version": {version: "1.0.0", want: "not a valid release version"},
		"build metadata":  {version: "v1.0.0+build", want: "not a valid release version"},
		"leading zero":    {version: "v01.0.0", want: "not a valid release version"},
		"dirty tree": {
			setup: func(t *testing.T, e *releaseEnv) {
				if err := os.WriteFile(filepath.Join(e.work, "scratch"), []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			want: "working tree is not clean",
		},
		"wrong branch": {
			setup: func(t *testing.T, e *releaseEnv) { e.git(t, e.work, "switch", "--quiet", "-c", "topic") },
			want:  "not the release branch 'master'",
		},
		"detached HEAD": {
			setup: func(t *testing.T, e *releaseEnv) { e.git(t, e.work, "checkout", "--quiet", "--detach") },
			want:  "detached HEAD",
		},
		"ahead of remote": {
			setup: func(t *testing.T, e *releaseEnv) { e.commit(t, "unpushed") },
			want:  "not on origin/master",
		},
		"behind remote": {
			setup: func(t *testing.T, e *releaseEnv) {
				e.commit(t, "two")
				e.git(t, e.work, "push", "--quiet", "origin", "master")
				e.git(t, e.work, "reset", "--quiet", "--hard", "HEAD~1")
			},
			want: "behind origin/master",
		},
		"diverged from remote": {
			setup: func(t *testing.T, e *releaseEnv) {
				e.commit(t, "two")
				e.git(t, e.work, "push", "--quiet", "origin", "master")
				e.git(t, e.work, "reset", "--quiet", "--hard", "HEAD~1")
				e.commit(t, "other")
			},
			want: "diverged",
		},
		"CI failed":            {runs: runFailure, want: "concluded 'failure'"},
		"CI cancelled":         {runs: runCancelled, want: "concluded 'cancelled'"},
		"CI pending":           {runs: runPending, want: "has not finished"},
		"CI missing":           {runs: runMissing, want: "status: not started"},
		"CI only on a PR":      {runs: runPROnly, want: "status: not started"},
		"latest CI run failed": {runs: runLatestFailed, want: "concluded 'failure'"},
		"tag exists locally": {
			setup: func(t *testing.T, e *releaseEnv) { e.git(t, e.work, "tag", "v1.0.0") },
			want:  "already exists locally",
		},
		"tag exists on remote": {
			setup: func(t *testing.T, e *releaseEnv) {
				e.git(t, e.work, "tag", "v1.0.0")
				e.git(t, e.work, "push", "--quiet", "origin", "refs/tags/v1.0.0")
				e.git(t, e.work, "tag", "-d", "v1.0.0")
			},
			want: "already exists on origin",
		},
		"release check fails": {
			setup: func(t *testing.T, e *releaseEnv) { e.env = append(e.env, "STUB_RELEASE=error") },
			want:  "cannot check releases of acme/tool: HTTP 502",
		},
		"remote tag listing fails": {
			setup: func(t *testing.T, e *releaseEnv) { e.env = append(e.env, "STUB_LSREMOTE_FAIL=1") },
			want:  "cannot list tags on origin",
		},
		"no repository for the remote": {
			setup: func(t *testing.T, e *releaseEnv) { e.env = append(e.env, "GITHUB_REPOSITORY=") },
			want:  "cannot derive OWNER/NAME",
		},
		"release exists": {
			setup: func(t *testing.T, e *releaseEnv) { e.env = append(e.env, "STUB_RELEASE=exists") },
			want:  "release for v1.0.0 already exists",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			runs := tt.runs
			if runs == "" {
				runs = runSuccess
			}
			version := tt.version
			if version == "" {
				version = "v1.0.0"
			}
			e := newReleaseEnv(t, runs)
			if tt.setup != nil {
				tt.setup(t, &e)
			}
			before := e.git(t, e.remote, "for-each-ref", "--format=%(refname)")
			out, err := e.release(t, version)
			if err == nil {
				t.Fatalf("release.sh succeeded, want failure containing %q\n%s", tt.want, out)
			}
			if !strings.Contains(out, tt.want) {
				t.Errorf("output = %q, want it to contain %q", out, tt.want)
			}
			if after := e.git(t, e.remote, "for-each-ref", "--format=%(refname)"); after != before {
				t.Errorf("remote refs changed:\n%s\nto:\n%s", before, after)
			}
			if !strings.Contains(before, "refs/heads/master") {
				t.Errorf("test setup lost the remote branch: %q", before)
			}
		})
	}
}

func TestReleaseScriptTags(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("release.sh is tested on Linux and macOS")
	}
	requireTools(t, "bash", "git", "jq")

	e := newReleaseEnv(t, runSuccess)
	// Other local refs must not be pushed.
	e.git(t, e.work, "tag", "v0.0.1-local")
	e.git(t, e.work, "tag", "-a", "-m", "other", "v0.0.2-annotated")
	e.git(t, e.work, "config", "push.followTags", "true")
	e.git(t, e.work, "branch", "topic")

	out, err := e.release(t, "v1.2.3-rc.1")
	if err != nil {
		t.Fatalf("release.sh: %v\n%s", err, out)
	}
	if got := e.git(t, e.work, "cat-file", "-t", "refs/tags/v1.2.3-rc.1"); got != "tag" {
		t.Errorf("tag object type = %q, want an annotated tag", got)
	}
	head := e.git(t, e.work, "rev-parse", "HEAD")
	if got := e.git(t, e.remote, "rev-parse", "refs/tags/v1.2.3-rc.1^{commit}"); got != head {
		t.Errorf("remote tag points at %s, want HEAD %s", got, head)
	}
	want := "refs/heads/master\nrefs/tags/v1.2.3-rc.1"
	if got := e.git(t, e.remote, "for-each-ref", "--format=%(refname)"); got != want {
		t.Errorf("remote refs = %q, want %q", got, want)
	}
}

func TestReleaseScriptOptions(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("release.sh is tested on Linux and macOS")
	}
	requireTools(t, "bash", "git", "jq")

	e := newReleaseEnv(t, runSuccess)
	e.git(t, e.work, "switch", "--quiet", "-c", "main")
	e.git(t, e.work, "push", "--quiet", "origin", "main")
	e.git(t, e.work, "remote", "rename", "origin", "upstream")

	if out, err := e.release(t, "v1.0.0"); err == nil {
		t.Fatalf("release.sh with default branch succeeded\n%s", out)
	}
	out, err := e.release(t, "--branch", "main", "--remote", "upstream", "--ci-workflow", "build.yml", "v1.0.0")
	if err != nil {
		t.Fatalf("release.sh with options: %v\n%s", err, out)
	}
	e.git(t, e.remote, "rev-parse", "refs/tags/v1.0.0")
}

// TestReleaseScriptSharesCIQuery keeps the CI query of the release script and
// of the release workflow gate identical.
func TestReleaseScriptSharesCIQuery(t *testing.T) {
	t.Parallel()

	normalize := func(s string) string {
		var lines []string
		for _, line := range strings.Split(s, "\n") {
			lines = append(lines, strings.TrimSpace(line))
		}
		return strings.Join(lines, "\n")
	}
	const begin, end = "goreleasekit:begin-ci-query", "goreleasekit:end-ci-query"
	workflow := normalize(workflowScript(t, ".github/workflows/release.yml", begin, end))
	script := normalize(workflowScript(t, "scripts/release.sh", begin, end))
	if workflow != script {
		t.Errorf("CI query differs.\nrelease.yml:\n%s\nrelease.sh:\n%s", workflow, script)
	}
}

func TestReleaseScriptRepoFromURL(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("release.sh is tested on Linux and macOS")
	}
	requireTools(t, "bash")

	tests := map[string]struct {
		url, want string
	}{
		"https":                 {"https://github.com/acme/tool", "acme/tool"},
		"https .git":            {"https://github.com/acme/tool.git", "acme/tool"},
		"https trailing slash":  {"https://github.com/acme/tool/", "acme/tool"},
		"https with credential": {"https://user:token@github.com/acme/tool.git", "acme/tool"},
		"scp-like":              {"git@github.com:acme/tool.git", "acme/tool"},
		"scp-like no .git":      {"git@github.com:acme/tool", "acme/tool"},
		"ssh://":                {"ssh://git@github.com/acme/tool.git", "acme/tool"},
		"ssh:// with port":      {"ssh://git@github.com:22/acme/tool", "acme/tool"},
		"git://":                {"git://github.com/acme/tool.git", "acme/tool"},
		"dotted name":           {"https://github.com/acme/tool.js.git", "acme/tool.js"},
		"local path":            {"/srv/git/remote.git", ""},
		"too deep":              {"https://example.com/a/b/c", ""},
		"no repository":         {"https://github.com/acme", ""},
	}
	script := filepath.Join(repoRoot(t), "scripts", "release.sh")
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cmd := exec.CommandContext(t.Context(), "bash", "-c", `source "$1"; repo_from_url "$2"`, "bash", script, tt.url)
			out, err := cmd.Output()
			if tt.want == "" {
				if err == nil {
					t.Fatalf("repo_from_url(%q) = %q, want failure", tt.url, out)
				}
				return
			}
			if err != nil {
				t.Fatalf("repo_from_url(%q): %v", tt.url, err)
			}
			if got := strings.TrimSpace(string(out)); got != tt.want {
				t.Errorf("repo_from_url(%q) = %q, want %q", tt.url, got, tt.want)
			}
		})
	}
}

func TestReleaseScriptHelp(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("release.sh is tested on Linux and macOS")
	}
	requireTools(t, "bash")

	script := filepath.Join(repoRoot(t), "scripts", "release.sh")
	out, err := exec.CommandContext(t.Context(), "bash", script, "--help").Output()
	if err != nil || !strings.Contains(string(out), "usage:") {
		t.Errorf("--help = %q, %v; want usage on stdout and exit 0", out, err)
	}
}
