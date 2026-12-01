package installer_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/cruffinoni/goreleasekit/installer"
	"github.com/cruffinoni/goreleasekit/release"
)

func env(goos string, vars map[string]string, home string) installer.Environment {
	return installer.Environment{
		GOOS:   goos,
		Getenv: func(k string) string { return vars[k] },
		UserHomeDir: func() (string, error) {
			if home == "" {
				return "", errors.New("no home")
			}
			return home, nil
		},
	}
}

type fakeEditor struct {
	value   string
	readErr error
	writes  []string
}

func (f *fakeEditor) UserPath() (string, error) { return f.value, f.readErr }

func (f *fakeEditor) SetUserPath(v string) error {
	f.writes = append(f.writes, v)
	f.value = v
	return nil
}

func writeSource(t *testing.T, body string) string {
	t.Helper()

	p := filepath.Join(t.TempDir(), "build-output")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func assertFile(t *testing.T, path, want string) {
	t.Helper()

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(got) != want {
		t.Fatalf("%s = %q, want %q", path, got, want)
	}
}

func TestDefaultDir(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		env  installer.Environment
		want string
	}{
		"xdg bin home": {
			env:  env("linux", map[string]string{"XDG_BIN_HOME": "/opt/me/bin"}, "/home/me"),
			want: "/opt/me/bin",
		},
		"relative xdg bin home is ignored": {
			env:  env("linux", map[string]string{"XDG_BIN_HOME": "bin"}, "/home/me"),
			want: "/home/me/.local/bin",
		},
		"darwin home": {
			env:  env("darwin", nil, "/Users/me"),
			want: "/Users/me/.local/bin",
		},
		"windows local app data": {
			env:  env("windows", map[string]string{"LOCALAPPDATA": `C:\Users\me\AppData\Local`}, `C:\Users\me`),
			want: `C:\Users\me\AppData\Local\Programs\tool`,
		},
		"windows without local app data": {
			env:  env("windows", nil, `C:\Users\me`),
			want: `C:\Users\me\AppData\Local\Programs\tool`,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := tt.env.DefaultDir("tool")
			if err != nil {
				t.Fatalf("DefaultDir() error = %v", err)
			}
			if got != tt.want {
				t.Fatalf("DefaultDir() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDefaultDirErrors(t *testing.T) {
	t.Parallel()

	for _, goos := range []string{"linux", "windows"} {
		if _, err := env(goos, nil, "").DefaultDir("tool"); !errors.Is(err, installer.ErrNoDirectory) {
			t.Errorf("%s without home: error = %v, want ErrNoDirectory", goos, err)
		}
	}
	if _, err := env("linux", nil, "/home/me").DefaultDir("../tool"); !errors.Is(err, release.ErrInvalidBinaryName) {
		t.Errorf("invalid binary: error = %v", err)
	}
}

func TestInPath(t *testing.T) {
	t.Parallel()

	unix := env("linux", map[string]string{"PATH": "/usr/bin:/home/me/.local/bin/:/bin"}, "")
	if !unix.InPath("/home/me/.local/bin") || unix.InPath("/home/me/bin") {
		t.Errorf("unix InPath mismatch")
	}
	win := env("windows", map[string]string{"PATH": `C:\Windows;"C:\Users\Me\AppData\Local\Programs\Tool\";`}, "")
	if !win.InPath(`c:\users\me\appdata\local\programs\tool`) || win.InPath(`C:\Tools`) {
		t.Errorf("windows InPath mismatch")
	}
}

func TestInstallCopiesExecutable(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "nested", "bin")
	e := env(runtime.GOOS, map[string]string{"PATH": dir}, "")
	inst, err := e.New("tool", installer.WithDir(dir))
	if err != nil {
		t.Fatal(err)
	}

	res, err := inst.Install(writeSource(t, "v1"))
	if err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	want := filepath.Join(dir, release.Platform{OS: runtime.GOOS}.Executable("tool"))
	if res.Path != want || res.Dir != dir || !res.InPath || res.PathUpdated {
		t.Fatalf("Install() = %+v, want path %s in PATH", res, want)
	}
	assertFile(t, want, "v1")
	if runtime.GOOS != "windows" {
		info, err := os.Stat(want)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o755 {
			t.Errorf("mode = %v, want 0755", info.Mode().Perm())
		}
	}

	if _, err := inst.Install(writeSource(t, "v2")); err != nil {
		t.Fatalf("reinstall error = %v", err)
	}
	assertFile(t, want, "v2")
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("installation directory has %d entries (%v), want 1", len(entries), err)
	}

	// Installing the installed file onto itself is a no-op.
	if _, err := inst.Install(want); err != nil {
		t.Fatalf("self install error = %v", err)
	}
	assertFile(t, want, "v2")
}

func TestInstallUsesDefaultDirectory(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("Unix conventions need Unix absolute paths")
	}
	xdg := filepath.Join(t.TempDir(), "xdg-bin")
	e := env("linux", map[string]string{"XDG_BIN_HOME": xdg}, "/nonexistent")
	inst, err := e.New("tool")
	if err != nil {
		t.Fatal(err)
	}
	if dir, err := inst.Dir(); err != nil || dir != xdg {
		t.Fatalf("Dir() = %q, %v; want %q", dir, err, xdg)
	}
	res, err := inst.Install(writeSource(t, "bin"))
	if err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	if res.InPath {
		t.Errorf("InPath = true with an empty PATH")
	}
	assertFile(t, filepath.Join(xdg, "tool"), "bin")
}

func TestInstallWindowsUserPath(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		initial     string
		wantValue   string
		wantUpdated bool
	}{
		"empty":           {initial: "", wantUpdated: true},
		"appended":        {initial: `C:\Tools;`, wantUpdated: true},
		"already present": {initial: `C:\Tools;%DIR%\`, wantUpdated: false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			editor := &fakeEditor{value: strings.ReplaceAll(tt.initial, "%DIR%", dir)}
			inst, err := env("windows", nil, "").New("tool",
				installer.WithDir(dir), installer.WithUserPathUpdate(true), installer.WithPathEditor(editor))
			if err != nil {
				t.Fatal(err)
			}

			res, err := inst.Install(writeSource(t, "MZ"))
			if err != nil {
				t.Fatalf("Install() error = %v", err)
			}
			if res.PathUpdated != tt.wantUpdated {
				t.Fatalf("PathUpdated = %v, want %v", res.PathUpdated, tt.wantUpdated)
			}
			if res.Path != filepath.Join(dir, "tool.exe") {
				t.Errorf("Path = %q, want tool.exe in %s", res.Path, dir)
			}
			if !tt.wantUpdated {
				if len(editor.writes) != 0 {
					t.Fatalf("PATH rewritten although it already contained %s", dir)
				}
				return
			}
			if len(editor.writes) != 1 || !strings.HasSuffix(editor.value, dir) || strings.Contains(editor.value, ";;") {
				t.Fatalf("user PATH = %q after writes %v", editor.value, editor.writes)
			}
		})
	}
}

func TestInstallPathUpdateErrors(t *testing.T) {
	t.Parallel()

	editor := &fakeEditor{readErr: errors.New("access denied")}
	inst, err := env("windows", nil, "").New("tool",
		installer.WithDir(t.TempDir()), installer.WithUserPathUpdate(true), installer.WithPathEditor(editor))
	if err != nil {
		t.Fatal(err)
	}
	res, err := inst.Install(writeSource(t, "MZ"))
	if err == nil || !strings.Contains(err.Error(), "access denied") {
		t.Fatalf("Install() error = %v", err)
	}
	if res.Path == "" {
		t.Fatalf("Install() must report the installed path even when PATH update fails")
	}
}

func TestInstallIgnoresPathUpdateOutsideWindows(t *testing.T) {
	t.Parallel()

	editor := &fakeEditor{}
	inst, err := env("linux", nil, "").New("tool",
		installer.WithDir(t.TempDir()), installer.WithUserPathUpdate(true), installer.WithPathEditor(editor))
	if err != nil {
		t.Fatal(err)
	}
	res, err := inst.Install(writeSource(t, "bin"))
	if err != nil || res.PathUpdated || len(editor.writes) != 0 {
		t.Fatalf("Install() = %+v, %v; writes %v", res, err, editor.writes)
	}
}

func TestInstallErrors(t *testing.T) {
	t.Parallel()

	if _, err := installer.New("bad/name"); !errors.Is(err, release.ErrInvalidBinaryName) {
		t.Errorf("New(bad/name) error = %v", err)
	}

	inst, err := env(runtime.GOOS, nil, "").New("tool", installer.WithDir(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inst.Install(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Errorf("Install(missing source) succeeded")
	}
	if _, err := inst.Install(t.TempDir()); err == nil {
		t.Errorf("Install(directory) succeeded")
	}

	file := writeSource(t, "not a dir")
	blocked, err := env(runtime.GOOS, nil, "").New("tool", installer.WithDir(filepath.Join(file, "bin")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := blocked.Install(writeSource(t, "x")); err == nil {
		t.Errorf("Install() below a regular file succeeded")
	}
}

func TestSystemDefaults(t *testing.T) {
	t.Parallel()

	inst, err := installer.New("tool")
	if err != nil {
		t.Fatal(err)
	}
	if dir, err := inst.Dir(); err != nil || dir == "" {
		t.Fatalf("Dir() = %q, %v", dir, err)
	}
	if runtime.GOOS != "windows" {
		if _, err := installer.SystemPathEditor().UserPath(); !errors.Is(err, errors.ErrUnsupported) {
			t.Fatalf("UserPath() error = %v, want ErrUnsupported", err)
		}
		if err := installer.SystemPathEditor().SetUserPath("x"); !errors.Is(err, errors.ErrUnsupported) {
			t.Fatalf("SetUserPath() error = %v, want ErrUnsupported", err)
		}
	}
}
