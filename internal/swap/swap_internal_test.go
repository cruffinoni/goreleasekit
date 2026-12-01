package swap

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var errInjected = errors.New("injected failure")

// failingOps wraps the real filesystem and fails selected calls, numbered
// from 1 in call order per operation.
type failingOps struct {
	renames, removes       int
	failRename, failRemove map[int]bool
}

func (f *failingOps) ops() fileOps {
	return fileOps{
		rename: func(oldpath, newpath string) error {
			f.renames++
			if f.failRename[f.renames] {
				return errInjected
			}
			return os.Rename(oldpath, newpath)
		},
		remove: func(path string) error {
			f.removes++
			if f.failRemove[f.removes] {
				return errInjected
			}
			return os.Remove(path)
		},
	}
}

func setupReplacement(t *testing.T) (src, dst string) {
	t.Helper()

	dir := t.TempDir()
	src, dst = filepath.Join(dir, ".tool.exe.new-1"), filepath.Join(dir, "tool.exe")
	if err := os.WriteFile(src, []byte("new"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	return src, dst
}

func readFile(t *testing.T, path string) string {
	t.Helper()

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func assertAlone(t *testing.T, path string) {
	t.Helper()

	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(path) {
		t.Fatalf("directory has %d entries, want only %s", len(entries), filepath.Base(path))
	}
}

func TestReplaceWithBackupMissingDestination(t *testing.T) {
	t.Parallel()

	src, dst := setupReplacement(t)
	if err := os.Remove(dst); err != nil {
		t.Fatal(err)
	}
	if err := osFileOps().replaceWithBackup(src, dst); err != nil {
		t.Fatalf("replaceWithBackup() error = %v", err)
	}
	if got := readFile(t, dst); got != "new" {
		t.Fatalf("dst = %q, want new", got)
	}
}

func TestReplaceStrategiesSucceed(t *testing.T) {
	t.Parallel()

	for _, goos := range []string{"linux", "darwin", "windows"} {
		t.Run(goos, func(t *testing.T) {
			t.Parallel()

			src, dst := setupReplacement(t)
			if err := osFileOps().replace(goos, src, dst); err != nil {
				t.Fatalf("replace() error = %v", err)
			}
			if got := readFile(t, dst); got != "new" {
				t.Fatalf("dst = %q, want new", got)
			}
			if exists(src) || exists(BackupPath(dst)) {
				t.Fatalf("replacement left temporary or backup files")
			}
		})
	}
}

func TestReplaceWithBackupRemovesStaleBackup(t *testing.T) {
	t.Parallel()

	src, dst := setupReplacement(t)
	if err := os.WriteFile(BackupPath(dst), []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := osFileOps().replaceWithBackup(src, dst); err != nil {
		t.Fatalf("replaceWithBackup() error = %v", err)
	}
	if got := readFile(t, dst); got != "new" {
		t.Fatalf("dst = %q, want new", got)
	}
}

func TestReplaceWithBackupFailures(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		ops        failingOps
		wantDst    string
		wantBackup bool
		wantErr    string
	}{
		"executable cannot be moved aside": {
			ops:     failingOps{failRename: map[int]bool{1: true}},
			wantDst: "old",
			wantErr: "move",
		},
		"new executable cannot be installed": {
			ops:     failingOps{failRename: map[int]bool{2: true}},
			wantDst: "old",
			wantErr: "previous version restored",
		},
		"install and restore both fail": {
			ops:        failingOps{failRename: map[int]bool{2: true, 3: true}},
			wantBackup: true,
			wantErr:    "restoring backup",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			src, dst := setupReplacement(t)
			err := tt.ops.ops().replaceWithBackup(src, dst)
			if !errors.Is(err, errInjected) || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("replaceWithBackup() error = %v, want %q", err, tt.wantErr)
			}
			if tt.wantDst != "" {
				if got := readFile(t, dst); got != tt.wantDst {
					t.Fatalf("dst = %q, want %q", got, tt.wantDst)
				}
			}
			if tt.wantBackup && readFile(t, BackupPath(dst)) != "old" {
				t.Fatalf("backup does not hold the previous executable")
			}
			if !tt.wantBackup && exists(BackupPath(dst)) {
				t.Fatalf("unexpected backup left behind")
			}
		})
	}
}

func TestReplaceWithBackupKeepsLockedBackup(t *testing.T) {
	t.Parallel()

	// On Windows the old executable is still running and cannot be deleted.
	src, dst := setupReplacement(t)
	ops := failingOps{failRemove: map[int]bool{2: true}}
	if err := ops.ops().replaceWithBackup(src, dst); err != nil {
		t.Fatalf("replaceWithBackup() error = %v", err)
	}
	if readFile(t, dst) != "new" || readFile(t, BackupPath(dst)) != "old" {
		t.Fatalf("unexpected files after replacement with a locked backup")
	}
	if err := RemoveBackup(dst); err != nil || exists(BackupPath(dst)) {
		t.Fatalf("RemoveBackup() = %v, backup still present: %v", err, exists(BackupPath(dst)))
	}
}

func TestReplaceAtomicFailureKeepsExecutable(t *testing.T) {
	t.Parallel()

	src, dst := setupReplacement(t)
	ops := failingOps{failRename: map[int]bool{1: true}}
	if err := ops.ops().replaceAtomic(src, dst); !errors.Is(err, errInjected) {
		t.Fatalf("replaceAtomic() error = %v", err)
	}
	if got := readFile(t, dst); got != "old" {
		t.Fatalf("dst = %q, want old", got)
	}
}

func TestInstallWritesNewFile(t *testing.T) {
	t.Parallel()

	for _, goos := range []string{"linux", "windows"} {
		t.Run(goos, func(t *testing.T) {
			t.Parallel()

			dst := filepath.Join(t.TempDir(), "tool")
			write := func(w io.Writer) error {
				_, err := io.WriteString(w, "content")
				return err
			}
			if err := Install(goos, dst, 0o755, write); err != nil {
				t.Fatalf("Install() error = %v", err)
			}
			if got := readFile(t, dst); got != "content" {
				t.Fatalf("dst = %q", got)
			}
			assertAlone(t, dst)
		})
	}
}

func TestInstallWriteFailureKeepsDestination(t *testing.T) {
	t.Parallel()

	_, dst := setupReplacement(t)
	if err := os.Remove(filepath.Join(filepath.Dir(dst), ".tool.exe.new-1")); err != nil {
		t.Fatal(err)
	}
	err := Install("windows", dst, 0o755, func(w io.Writer) error {
		_, _ = io.WriteString(w, "partial")
		return errInjected
	})
	if !errors.Is(err, errInjected) {
		t.Fatalf("Install() error = %v", err)
	}
	if got := readFile(t, dst); got != "old" {
		t.Fatalf("dst = %q, want old", got)
	}
	assertAlone(t, dst)
}

func TestInstallReplaceFailureRemovesTemporaryFile(t *testing.T) {
	t.Parallel()

	_, dst := setupReplacement(t)
	if err := os.Remove(filepath.Join(filepath.Dir(dst), ".tool.exe.new-1")); err != nil {
		t.Fatal(err)
	}
	ops := failingOps{failRename: map[int]bool{1: true}}
	err := ops.ops().install("linux", dst, 0o755, func(w io.Writer) error {
		_, err := io.WriteString(w, "new")
		return err
	})
	if !errors.Is(err, errInjected) {
		t.Fatalf("install() error = %v", err)
	}
	if got := readFile(t, dst); got != "old" {
		t.Fatalf("dst = %q, want old", got)
	}
	assertAlone(t, dst)
}

func TestInstallUnwritableDirectory(t *testing.T) {
	t.Parallel()

	dst := filepath.Join(t.TempDir(), "missing", "tool")
	err := Install("linux", dst, 0o755, func(io.Writer) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "writable") {
		t.Fatalf("Install() error = %v", err)
	}
}

func TestReplaceWithBackupLockedStaleBackup(t *testing.T) {
	t.Parallel()

	src, dst := setupReplacement(t)
	if err := os.WriteFile(BackupPath(dst), []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The first remove simulates a stale backup locked by a running process.
	ops := failingOps{failRemove: map[int]bool{1: true}}
	if err := ops.ops().replaceWithBackup(src, dst); err != nil {
		t.Fatalf("replaceWithBackup() error = %v", err)
	}
	if got := readFile(t, dst); got != "new" {
		t.Fatalf("dst = %q, want new", got)
	}
	if got := readFile(t, BackupPath(dst)); got != "stale" {
		t.Fatalf("stale backup = %q, want it untouched", got)
	}
	if err := RemoveBackup(dst); err != nil {
		t.Fatalf("RemoveBackup() error = %v", err)
	}
	assertAlone(t, dst)
}

func TestRemoveBackupRemovesUniqueBackups(t *testing.T) {
	t.Parallel()

	_, dst := setupReplacement(t)
	if err := os.Remove(filepath.Join(filepath.Dir(dst), ".tool.exe.new-1")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{BackupPath(dst), BackupPath(dst) + "-123"} {
		if err := os.WriteFile(name, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	unrelated := filepath.Join(filepath.Dir(dst), "tool.exe.oldish")
	if err := os.WriteFile(unrelated, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RemoveBackup(dst); err != nil {
		t.Fatalf("RemoveBackup() error = %v", err)
	}
	if exists(BackupPath(dst)) || exists(BackupPath(dst)+"-123") || !exists(unrelated) {
		t.Fatalf("RemoveBackup() removed the wrong files")
	}
}
