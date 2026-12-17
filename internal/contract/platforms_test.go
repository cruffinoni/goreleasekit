package contract_test

import (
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
