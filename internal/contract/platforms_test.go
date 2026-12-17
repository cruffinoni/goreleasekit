package contract_test

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// workflowScript extracts the shell block delimited by two marker comments
// from a workflow file and removes the YAML indentation.
func workflowScript(t *testing.T, rel, begin, end string) string {
	t.Helper()

	var (
		lines []string
		in    bool
	)
	for _, line := range strings.Split(readRepoFile(t, rel), "\n") {
		switch {
		case strings.Contains(line, begin):
			in = true
		case strings.Contains(line, end):
			in = false
		case in:
			lines = append(lines, strings.TrimPrefix(line, "          "))
		}
	}
	if len(lines) == 0 {
		t.Fatalf("%s: no block between %q and %q", rel, begin, end)
	}
	return strings.Join(lines, "\n") + "\n"
}

// runBashScript runs script with bash in dir and the given extra environment.
func runBashScript(t *testing.T, dir, script string, env map[string]string) (string, error) {
	t.Helper()

	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("bash not available: %v", err)
	}
	cmd := exec.CommandContext(t.Context(), bash, "-c", script)
	cmd.Dir = dir
	cmd.Env = os.Environ()
	for key, value := range env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

type smokeRunner struct {
	Runner string `json:"runner"`
	OS     string `json:"os"`
	Arch   string `json:"arch"`
}

func defaultSmoke(platforms ...string) []smokeRunner {
	hosts := map[string]smokeRunner{
		"linux":   {Runner: "ubuntu-latest", OS: "linux", Arch: "amd64"},
		"darwin":  {Runner: "macos-latest", OS: "darwin", Arch: "arm64"},
		"windows": {Runner: "windows-latest", OS: "windows", Arch: "amd64"},
	}
	runners := make([]smokeRunner, 0, len(platforms))
	for _, goos := range platforms {
		runners = append(runners, hosts[goos])
	}
	return runners
}

func readGitHubOutput(t *testing.T, path string) map[string]string {
	t.Helper()

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read GITHUB_OUTPUT: %v", err)
	}
	outputs := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			t.Fatalf("malformed GITHUB_OUTPUT line %q", line)
		}
		outputs[key] = value
	}
	return outputs
}

// TestReleasePlatformValidation runs the platform gate of the release workflow
// with valid and invalid inputs.
func TestReleasePlatformValidation(t *testing.T) {
	t.Parallel()

	requireTools(t, "bash", "jq")
	script := workflowScript(t, ".github/workflows/release.yml",
		"goreleasekit:begin-platform-validation", "goreleasekit:end-platform-validation")

	tests := map[string]struct {
		platforms   string
		smoke       string
		smokeFlag   string
		wantErr     string
		wantOS      []string
		wantRunners []smokeRunner
	}{
		"default platforms": {
			platforms:   `["linux", "darwin", "windows"]`,
			wantOS:      []string{"linux", "darwin", "windows"},
			wantRunners: defaultSmoke("linux", "darwin", "windows"),
		},
		"windows omitted": {
			platforms:   `["linux", "darwin"]`,
			wantOS:      []string{"linux", "darwin"},
			wantRunners: defaultSmoke("linux", "darwin"),
		},
		"single platform": {
			platforms:   `["linux"]`,
			wantOS:      []string{"linux"},
			wantRunners: defaultSmoke("linux"),
		},
		"explicit runners": {
			platforms: `["linux", "darwin"]`,
			smoke:     `[{"runner":"ubuntu-24.04","os":"linux","arch":"arm64"},{"runner":"macos-15","os":"darwin","arch":"amd64"}]`,
			wantOS:    []string{"linux", "darwin"},
			wantRunners: []smokeRunner{
				{Runner: "ubuntu-24.04", OS: "linux", Arch: "arm64"},
				{Runner: "macos-15", OS: "darwin", Arch: "amd64"},
			},
		},
		"smoke disabled": {
			platforms: `["linux", "darwin"]`,
			smokeFlag: "false",
			wantOS:    []string{"linux", "darwin"},
		},
		"smoke explicitly enabled": {
			platforms:   `["linux"]`,
			smokeFlag:   "true",
			wantOS:      []string{"linux"},
			wantRunners: defaultSmoke("linux"),
		},
		"smoke disabled with runners": {
			platforms: `["linux"]`,
			smokeFlag: "false",
			smoke:     `[{"runner":"ubuntu-latest","os":"linux","arch":"amd64"}]`,
			wantErr:   "smoke-runners must be empty when smoke is false",
		},
		"smoke disabled with empty list": {
			platforms: `["linux"]`,
			smokeFlag: "false",
			smoke:     `[]`,
			wantErr:   "smoke-runners must be empty when smoke is false",
		},
		"smoke disabled with blank runners": {
			platforms: `["linux"]`,
			smokeFlag: "false",
			smoke:     " \t ",
			wantOS:    []string{"linux"},
		},
		"malformed json":      {platforms: `not-json`, smoke: ``, wantErr: "must be a JSON array"},
		"not an array":        {platforms: `"linux"`, wantErr: "must be a JSON array"},
		"empty selection":     {platforms: `[]`, wantErr: "must not be empty"},
		"non-string entry":    {platforms: `[1]`, wantErr: "only strings"},
		"unknown platform":    {platforms: `["plan9"]`, wantErr: "unsupported platforms: plan9"},
		"case sensitive":      {platforms: `["Linux"]`, wantErr: "unsupported platforms: Linux"},
		"duplicate platform":  {platforms: `["linux", "linux"]`, wantErr: "must not contain duplicates"},
		"empty smoke matrix":  {platforms: `["linux"]`, smoke: `[]`, wantErr: "smoke-runners must not be empty"},
		"smoke not an array":  {platforms: `["linux"]`, smoke: `{}`, wantErr: "smoke-runners must be a JSON array"},
		"smoke not an object": {platforms: `["linux"]`, smoke: `[1]`, wantErr: "must be an object"},
		"smoke missing field": {platforms: `["linux"]`, smoke: `[{"os":"linux"}]`, wantErr: "non-empty runner"},
		"smoke empty runner": {
			platforms: `["linux"]`, smoke: `[{"runner":"","os":"linux","arch":"amd64"}]`, wantErr: "non-empty runner",
		},
		"smoke unselected platform": {
			platforms: `["linux"]`, smoke: `[{"runner":"macos-latest","os":"darwin","arch":"arm64"}]`,
			wantErr: "outside platforms: darwin",
		},
		"smoke unknown arch": {
			platforms: `["linux"]`, smoke: `[{"runner":"ubuntu-latest","os":"linux","arch":"386"}]`,
			wantErr: "unsupported smoke-runners architectures: 386",
		},
		"smoke duplicate tuple": {
			platforms: `["linux"]`,
			smoke:     `[{"runner":"ubuntu-latest","os":"linux","arch":"amd64"},{"runner":"ubuntu-latest","os":"linux","arch":"amd64"}]`,
			wantErr:   "duplicate runner/os/arch",
		},
		"smoke missing platform": {
			platforms: `["linux", "darwin"]`, smoke: `[{"runner":"ubuntu-latest","os":"linux","arch":"amd64"}]`,
			wantErr: "do not cover selected platforms: darwin",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			output := filepath.Join(t.TempDir(), "output")
			out, err := runBashScript(t, repoRoot(t), script, map[string]string{
				"GITHUB_OUTPUT": output,
				"PLATFORMS":     tt.platforms,
				"SMOKE_RUNNERS": tt.smoke,
				"SMOKE":         tt.smokeFlag,
			})
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("validation succeeded, want error containing %q", tt.wantErr)
				}
				if !strings.Contains(out, tt.wantErr) {
					t.Fatalf("output = %q, want %q", out, tt.wantErr)
				}
				if want := "re-running cannot help"; !strings.Contains(out, want) {
					t.Fatalf("output = %q, want %q", out, want)
				}
				return
			}
			if err != nil {
				t.Fatalf("validation failed: %v\n%s", err, out)
			}

			outputs := readGitHubOutput(t, output)
			var platforms []string
			if err := json.Unmarshal([]byte(outputs["platforms"]), &platforms); err != nil {
				t.Fatalf("platforms output %q: %v", outputs["platforms"], err)
			}
			if !reflect.DeepEqual(platforms, tt.wantOS) {
				t.Errorf("platforms = %v, want %v", platforms, tt.wantOS)
			}
			var runners []smokeRunner
			if err := json.Unmarshal([]byte(outputs["smoke-runners"]), &runners); err != nil {
				t.Fatalf("smoke-runners output %q: %v", outputs["smoke-runners"], err)
			}
			if !slices.Equal(runners, tt.wantRunners) {
				t.Errorf("smoke-runners = %v, want %v", runners, tt.wantRunners)
			}
		})
	}
}

// writeSnapshot writes a fake dist directory with the archives and checksums
// that the release workflow expects for platforms.
func writeSnapshot(t *testing.T, dir string, platforms []string) {
	t.Helper()

	dist := filepath.Join(dir, "dist")
	if err := os.MkdirAll(dist, 0o755); err != nil {
		t.Fatal(err)
	}
	var checksums []string
	for _, goos := range platforms {
		for _, arch := range []string{"amd64", "arm64"} {
			ext := "tar.gz"
			if goos == "windows" {
				ext = "zip"
			}
			name := "tool_1.2.3-snapshot_" + goos + "_" + arch + "." + ext
			body := []byte("payload " + name)
			if err := os.WriteFile(filepath.Join(dist, name), body, 0o600); err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(body)
			checksums = append(checksums, hex.EncodeToString(sum[:])+"  "+name)
		}
	}
	body := strings.Join(checksums, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dist, "checksums.txt"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestReleaseArchiveVerification runs the snapshot verification of the release
// workflow against fake artifacts.
func TestReleaseArchiveVerification(t *testing.T) {
	t.Parallel()

	requireTools(t, "bash", "jq", "sha256sum", "awk")
	script := workflowScript(t, ".github/workflows/release.yml",
		"goreleasekit:begin-archive-verification", "goreleasekit:end-archive-verification")

	tests := map[string]struct {
		platforms []string
		mutate    func(t *testing.T, dir string)
		wantErr   string
	}{
		"all platforms": {platforms: []string{"linux", "darwin", "windows"}},
		"windows omitted": {
			platforms: []string{"linux", "darwin"},
		},
		"single platform": {platforms: []string{"linux"}},
		"missing archive": {
			platforms: []string{"linux"},
			mutate: func(t *testing.T, dir string) {
				t.Helper()
				if err := os.Remove(filepath.Join(dir, "dist", "tool_1.2.3-snapshot_linux_amd64.tar.gz")); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: "missing archive tool_1.2.3-snapshot_linux_amd64.tar.gz",
		},
		"archive not listed": {
			platforms: []string{"linux"},
			mutate: func(t *testing.T, dir string) {
				t.Helper()
				path := filepath.Join(dir, "dist", "checksums.txt")
				b, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				var kept []string
				for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
					if !strings.Contains(line, "linux_amd64") {
						kept = append(kept, line)
					}
				}
				if err := os.WriteFile(path, []byte(strings.Join(kept, "\n")+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: "tool_1.2.3-snapshot_linux_amd64.tar.gz not listed",
		},
		"checksum mismatch": {
			platforms: []string{"linux"},
			mutate: func(t *testing.T, dir string) {
				t.Helper()
				path := filepath.Join(dir, "dist", "tool_1.2.3-snapshot_linux_amd64.tar.gz")
				if err := os.WriteFile(path, []byte("tampered"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: "FAILED",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			writeSnapshot(t, dir, tt.platforms)
			if tt.mutate != nil {
				tt.mutate(t, dir)
			}
			platforms, err := json.Marshal(tt.platforms)
			if err != nil {
				t.Fatal(err)
			}
			out, err := runBashScript(t, dir, script, map[string]string{
				"BINARY":    "tool",
				"TAG":       "v1.2.3",
				"PLATFORMS": string(platforms),
			})
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("verification failed: %v\n%s", err, out)
				}
				return
			}
			if err == nil {
				t.Fatalf("verification succeeded, want error containing %q", tt.wantErr)
			}
			if !strings.Contains(out, tt.wantErr) {
				t.Fatalf("output = %q, want %q", out, tt.wantErr)
			}
		})
	}
}

// TestReleaseWorkflowWiring guards the release workflow settings that make the
// platform gates effective.
func TestReleaseWorkflowWiring(t *testing.T) {
	t.Parallel()

	workflow := readRepoFile(t, ".github/workflows/release.yml")
	for _, want := range []string{
		`default: '["linux", "darwin", "windows"]'`,
		"smoke-runners: ${{ steps.platforms.outputs.smoke-runners }}",
		"platforms: ${{ steps.platforms.outputs.platforms }}",
		"include: ${{ fromJSON(needs.gate.outputs.smoke-runners) }}",
		"PLATFORMS: ${{ needs.gate.outputs.platforms }}",
		"SMOKE: ${{ inputs.smoke }}",
		"if: ${{ inputs.smoke }}",
		"needs: [gate, snapshot, smoke]",
		"&& needs.gate.result == 'success'",
		"&& needs.snapshot.result == 'success'",
		"|| !inputs.smoke && needs.smoke.result == 'skipped'",
	} {
		if !strings.Contains(workflow, want) {
			t.Errorf("release workflow does not contain %q", want)
		}
	}
}

// gitRun runs git in dir and fails the test on error.
func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull,
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// TestReleaseRefCheckIdentical asserts the gate and the publish job run the
// same check.
func TestReleaseRefCheckIdentical(t *testing.T) {
	t.Parallel()

	const rel = ".github/workflows/release.yml"
	const begin, end = "goreleasekit:begin-release-ref-check", "goreleasekit:end-release-ref-check"
	text := readRepoFile(t, rel)
	if got := strings.Count(text, begin); got != 2 {
		t.Fatalf("%s has %d ref checks, want 2 (gate and publish)", rel, got)
	}
	lines := strings.Split(text, "\n")
	var blocks []string
	var cur []string
	in := false
	for _, line := range lines {
		switch {
		case strings.Contains(line, begin):
			in, cur = true, nil
		case strings.Contains(line, end):
			in = false
			blocks = append(blocks, strings.Join(cur, "\n"))
		case in:
			cur = append(cur, line)
		}
	}
	if len(blocks) != 2 || blocks[0] != blocks[1] {
		t.Fatalf("the gate and publish ref checks differ:\n%s\n---\n%s", blocks[0], blocks[len(blocks)-1])
	}
}

// TestReleaseRefCheck runs the tag and branch check of the release workflow
// against a local origin whose tag or branch is changed after the clone.
func TestReleaseRefCheck(t *testing.T) {
	t.Parallel()

	requireTools(t, "bash", "git")
	script := workflowScript(t, ".github/workflows/release.yml",
		"goreleasekit:begin-release-ref-check", "goreleasekit:end-release-ref-check")

	const tag, branch = "v1.2.3", "main"
	tests := map[string]struct {
		annotated bool
		// mutate changes origin after the runner cloned it.
		mutate   func(t *testing.T, origin string)
		wantErr  string
		wantHint string
	}{
		"lightweight tag on branch": {},
		"annotated tag on branch":   {annotated: true},
		"branch advanced": {
			mutate: func(t *testing.T, origin string) {
				t.Helper()
				gitRun(t, origin, "commit", "--allow-empty", "-m", "next")
			},
		},
		"tag moved": {
			mutate: func(t *testing.T, origin string) {
				t.Helper()
				gitRun(t, origin, "commit", "--allow-empty", "-m", "next")
				gitRun(t, origin, "tag", "-f", tag)
			},
			wantErr:  "the tag now points to",
			wantHint: "re-push this tag at",
		},
		"annotated tag moved": {
			annotated: true,
			mutate: func(t *testing.T, origin string) {
				t.Helper()
				gitRun(t, origin, "commit", "--allow-empty", "-m", "next")
				gitRun(t, origin, "tag", "-f", "-a", "-m", "again", tag)
			},
			wantErr:  "the tag now points to",
			wantHint: "re-push this tag at",
		},
		"tag deleted": {
			mutate: func(t *testing.T, origin string) {
				t.Helper()
				gitRun(t, origin, "tag", "-d", tag)
			},
			wantErr:  "the tag no longer exists on origin",
			wantHint: "re-push this tag at",
		},
		"branch force-pushed": {
			mutate: func(t *testing.T, origin string) {
				t.Helper()
				gitRun(t, origin, "reset", "--hard", "HEAD~1")
				gitRun(t, origin, "commit", "--allow-empty", "-m", "rewritten")
			},
			wantErr:  "the commit is no longer on the branch",
			wantHint: "re-running helps only once this exact commit is reachable",
		},
		"branch deleted": {
			mutate: func(t *testing.T, origin string) {
				t.Helper()
				gitRun(t, origin, "checkout", "--detach")
				gitRun(t, origin, "branch", "-D", branch)
			},
			wantErr:  "cannot fetch the branch from origin",
			wantHint: "re-running may help",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			origin := filepath.Join(root, "origin")
			gitRun(t, root, "init", "-q", "-b", branch, origin)
			gitRun(t, origin, "commit", "--allow-empty", "-m", "base")
			gitRun(t, origin, "commit", "--allow-empty", "-m", "release")
			sha := gitRun(t, origin, "rev-parse", "HEAD")
			if tt.annotated {
				gitRun(t, origin, "tag", "-a", "-m", "release", tag)
			} else {
				gitRun(t, origin, "tag", tag)
			}
			clone := filepath.Join(root, "clone")
			gitRun(t, root, "clone", "-q", origin, clone)
			// Stand-in for a stale tag left by the runner checkout.
			gitRun(t, clone, "fetch", "-q", "--tags", "origin")
			if tt.mutate != nil {
				tt.mutate(t, origin)
			}

			out, err := runBashScript(t, clone, script, map[string]string{
				"BRANCH": branch, "SHA": sha, "TAG": tag,
			})
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("check failed: %v\n%s", err, out)
				}
				return
			}
			if err == nil {
				t.Fatalf("check succeeded, want error containing %q\n%s", tt.wantErr, out)
			}
			for _, want := range []string{tt.wantErr, tt.wantHint, tag, sha, branch} {
				if !strings.Contains(out, want) {
					t.Errorf("output missing %q:\n%s", want, out)
				}
			}
		})
	}
}

// TestReleaseCIErrors runs the CI failure messages of the release workflow.
func TestReleaseCIErrors(t *testing.T) {
	t.Parallel()

	requireTools(t, "bash")
	script := workflowScript(t, ".github/workflows/release.yml",
		"goreleasekit:begin-ci-errors", "goreleasekit:end-ci-errors")

	const (
		workflow = "ci.yml"
		sha      = "abc123"
		url      = "https://example.test/run/1"
	)
	tests := map[string]struct {
		outcome string
		status  string
		want    []string
	}{
		"failure": {
			outcome: "failure",
			want:    []string{"concluded 'failure'", url, "re-run CI for this commit, then re-run this release", "release a new version"},
		},
		"conclusion timed_out": {
			outcome: "timed_out",
			want:    []string{"concluded 'timed_out'", "release a new version"},
		},
		"conclusion action_required": {
			outcome: "action_required",
			want:    []string{"concluded 'action_required'", "release a new version"},
		},
		"conclusion startup_failure": {
			outcome: "startup_failure",
			want:    []string{"concluded 'startup_failure'", "release a new version"},
		},
		"conclusion stale": {
			outcome: "stale",
			want:    []string{"concluded 'stale'", "release a new version"},
		},
		"cancelled": {
			outcome: "cancelled",
			want:    []string{"was cancelled", "superseded by a newer push", url, "Re-run CI for this commit, then re-run this release", "MIGRATION.md#keep-ci-running-on-the-release-branch"},
		},
		"wait deadline": {
			outcome: "timeout",
			want:    []string{"within 30 minutes", "status: in_progress", "ci-timeout-minutes", "helps once CI has succeeded"},
		},
		"wait deadline before any run": {
			outcome: "timeout",
			status:  "-",
			want:    []string{"within 30 minutes", "status: not started", "ci-timeout-minutes"},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			status := cmp.Or(tt.status, "in_progress")
			if status == "-" {
				status = ""
			}
			out, err := runBashScript(t, t.TempDir(), "set -euo pipefail\n"+script+"ci_failure "+tt.outcome+"\n", map[string]string{
				"WORKFLOW": workflow, "SHA": sha, "TIMEOUT_MINUTES": "30",
				"status": status, "url": url,
			})
			if err == nil {
				t.Fatalf("ci_failure succeeded, want exit 1\n%s", out)
			}
			for _, want := range append([]string{workflow, sha}, tt.want...) {
				if !strings.Contains(out, want) {
					t.Errorf("output missing %q:\n%s", want, out)
				}
			}
		})
	}
}

// TestReleaseCIWaitCallsCIFailure asserts the CI wait loop reports through
// ci_failure, so the tested messages are the ones users see.
func TestReleaseCIWaitCallsCIFailure(t *testing.T) {
	t.Parallel()

	text := readRepoFile(t, ".github/workflows/release.yml")
	for _, call := range []string{`ci_failure "$conclusion"`, `ci_failure timeout`} {
		if !strings.Contains(text, call) {
			t.Errorf("release.yml does not call %s", call)
		}
	}
}
