// Package installer installs an executable into a per-user directory and
// optionally adds that directory to the Windows user PATH.
//
// The default directory is $XDG_BIN_HOME, or ~/.local/bin, on Unix and
// %LOCALAPPDATA%\Programs\BINARY on Windows. These are the same defaults as
// the install.sh and install.ps1 scripts shipped with goreleasekit.
package installer

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/cruffinoni/goreleasekit/internal/swap"
	"github.com/cruffinoni/goreleasekit/release"
)

// ErrNoDirectory is returned when no default installation directory can be
// derived from the environment.
var ErrNoDirectory = errors.New("cannot determine installation directory")

// Environment holds the operating-system inputs used to choose directories.
// Use Environment.New with a custom value in tests instead of mutating
// process state.
type Environment struct {
	// GOOS selects Unix or Windows conventions.
	GOOS string
	// Getenv looks up environment variables.
	Getenv func(key string) string
	// UserHomeDir returns the home directory.
	UserHomeDir func() (string, error)
}

// SystemEnvironment returns the Environment of the running process.
func SystemEnvironment() Environment {
	return Environment{GOOS: runtime.GOOS, Getenv: os.Getenv, UserHomeDir: os.UserHomeDir}
}

// PathEditor reads and writes the persistent user PATH. Only Windows has a
// system implementation; on Unix PATH is owned by shell profiles.
type PathEditor interface {
	UserPath() (string, error)
	SetUserPath(value string) error
}

func windowsJoin(base string, elem ...string) string {
	return strings.Join(append([]string{strings.TrimRight(base, `\/`)}, elem...), `\`)
}

func (e Environment) join(base string, elem ...string) string {
	switch {
	case e.GOOS == runtime.GOOS:
		return filepath.Join(append([]string{base}, elem...)...)
	case e.GOOS == "windows":
		return windowsJoin(base, elem...)
	default:
		return path.Join(append([]string{base}, elem...)...)
	}
}

func (e Environment) isAbs(p string) bool {
	if e.GOOS == runtime.GOOS {
		return filepath.IsAbs(p)
	}
	if e.GOOS == "windows" {
		return len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') || strings.HasPrefix(p, `\\`)
	}
	return strings.HasPrefix(p, "/")
}

func (e Environment) home() (string, error) {
	home, err := e.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrNoDirectory, err)
	}
	if home == "" {
		return "", fmt.Errorf("%w: empty home directory", ErrNoDirectory)
	}
	return home, nil
}

// DefaultDir returns the default installation directory for binary:
// %LOCALAPPDATA%\Programs\BINARY on Windows, falling back to
// %USERPROFILE%\AppData\Local; $XDG_BIN_HOME on Unix when it is an absolute
// path, falling back to ~/.local/bin.
func (e Environment) DefaultDir(binary string) (string, error) {
	if err := release.ValidateBinaryName(binary); err != nil {
		return "", err
	}
	if e.GOOS == "windows" {
		base := e.Getenv("LOCALAPPDATA")
		if !e.isAbs(base) {
			home, err := e.home()
			if err != nil {
				return "", err
			}
			base = e.join(home, "AppData", "Local")
		}
		return e.join(base, "Programs", binary), nil
	}
	if xdg := e.Getenv("XDG_BIN_HOME"); e.isAbs(xdg) {
		return e.join(xdg), nil
	}
	home, err := e.home()
	if err != nil {
		return "", err
	}
	return e.join(home, ".local", "bin"), nil
}

func (e Environment) listSeparator() string {
	if e.GOOS == "windows" {
		return ";"
	}
	return ":"
}

func (e Environment) samePath(a, b string) bool {
	if e.GOOS == "windows" {
		trim := func(s string) string { return strings.TrimRight(strings.ReplaceAll(s, "/", `\`), `\`) }
		return strings.EqualFold(trim(a), trim(b))
	}
	return path.Clean(a) == path.Clean(b)
}

func (e Environment) listContains(list, dir string) bool {
	for entry := range strings.SplitSeq(list, e.listSeparator()) {
		if entry = strings.Trim(strings.TrimSpace(entry), `"`); entry != "" && e.samePath(entry, dir) {
			return true
		}
	}
	return false
}

// appendPathList returns list with dir appended unless it is already
// present, using the separator and case rules of e.GOOS. The boolean reports
// whether list changed.
func (e Environment) appendPathList(list, dir string) (string, bool) {
	if e.listContains(list, dir) {
		return list, false
	}
	list = strings.TrimRight(list, e.listSeparator())
	if list == "" {
		return dir, true
	}
	return list + e.listSeparator() + dir, true
}

// InPath reports whether dir is listed in the PATH of the environment.
func (e Environment) InPath(dir string) bool {
	return e.listContains(e.Getenv("PATH"), dir)
}

func sameFile(src, dst string) (bool, error) {
	srcInfo, err := os.Stat(src)
	if err != nil {
		return false, fmt.Errorf("inspect source: %w", err)
	}
	if !srcInfo.Mode().IsRegular() {
		return false, fmt.Errorf("source %s is not a regular file", src)
	}
	dstInfo, err := os.Stat(dst)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("inspect destination: %w", err)
	}
	return os.SameFile(srcInfo, dstInfo), nil
}

func copyExecutable(goos, src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("open source: %w", err)
	}
	defer in.Close()
	return swap.Install(goos, dst, 0o755, func(w io.Writer) error {
		if _, err := io.Copy(w, in); err != nil {
			return fmt.Errorf("copy %s: %w", src, err)
		}
		return nil
	})
}

// Installer copies an executable into an installation directory.
type Installer struct {
	binary     string
	dir        string
	env        Environment
	editor     PathEditor
	updatePath bool
}

// Option configures an Installer.
type Option func(*Installer)

// WithDir installs into dir instead of the default directory.
func WithDir(dir string) Option {
	return func(i *Installer) { i.dir = dir }
}

// WithUserPathUpdate adds the installation directory to the persistent user
// PATH on Windows. It has no effect on other systems, where Result.InPath
// tells whether the user must update a shell profile.
func WithUserPathUpdate(enabled bool) Option {
	return func(i *Installer) { i.updatePath = enabled }
}

// WithPathEditor replaces the Windows registry PATH editor, mainly for tests.
func WithPathEditor(editor PathEditor) Option {
	return func(i *Installer) { i.editor = editor }
}

// Result describes a completed installation.
type Result struct {
	// Path is the installed executable.
	Path string
	// Dir is the installation directory.
	Dir string
	// InPath reports whether Dir is in the PATH of the current process.
	InPath bool
	// PathUpdated reports whether Dir was added to the persistent user PATH.
	// New terminals see the change; the current one does not.
	PathUpdated bool
}

// New returns an Installer for binary that uses the conventions of e. Tests
// use it with a synthetic Environment instead of mutating process state.
func (e Environment) New(binary string, opts ...Option) (*Installer, error) {
	i := &Installer{binary: binary, env: e, editor: SystemPathEditor()}
	for _, opt := range opts {
		opt(i)
	}
	if err := release.ValidateBinaryName(binary); err != nil {
		return nil, fmt.Errorf("new installer: %w", err)
	}
	return i, nil
}

// New returns an Installer for binary in the running process's environment.
func New(binary string, opts ...Option) (*Installer, error) {
	return SystemEnvironment().New(binary, opts...)
}

// Dir returns the directory Install writes to.
func (i *Installer) Dir() (string, error) {
	if i.dir != "" {
		return i.dir, nil
	}
	return i.env.DefaultDir(i.binary)
}

// executableName returns the installed file name, with ".exe" on Windows.
func (i *Installer) executableName() string {
	return release.Platform{OS: i.env.GOOS}.Executable(i.binary)
}

func (i *Installer) ensureUserPath(dir string) (bool, error) {
	current, err := i.editor.UserPath()
	if err != nil {
		return false, fmt.Errorf("read user PATH: %w", err)
	}
	updated, changed := i.env.appendPathList(current, dir)
	if !changed {
		return false, nil
	}
	if err := i.editor.SetUserPath(updated); err != nil {
		return false, fmt.Errorf("update user PATH: %w", err)
	}
	return true, nil
}

// Install copies the executable at src into the installation directory,
// creating it if needed, and replaces any previous installation safely. When
// src already is the installed file, only the PATH handling runs.
func (i *Installer) Install(src string) (Result, error) {
	dir, err := i.Dir()
	if err != nil {
		return Result{}, fmt.Errorf("install %s: %w", i.binary, err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Result{}, fmt.Errorf("install %s: create %s: %w", i.binary, dir, err)
	}
	dst := filepath.Join(dir, i.executableName())

	if same, err := sameFile(src, dst); err != nil {
		return Result{}, fmt.Errorf("install %s: %w", i.binary, err)
	} else if !same {
		if err := copyExecutable(i.env.GOOS, src, dst); err != nil {
			return Result{}, fmt.Errorf("install %s: %w", i.binary, err)
		}
	}

	res := Result{Path: dst, Dir: dir, InPath: i.env.InPath(dir)}
	if i.updatePath && i.env.GOOS == "windows" {
		if res.PathUpdated, err = i.ensureUserPath(dir); err != nil {
			return res, fmt.Errorf("install %s: %w", i.binary, err)
		}
	}
	return res, nil
}
