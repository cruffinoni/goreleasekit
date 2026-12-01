// Package swap installs a file in place of another without ever exposing a
// partially written file at the destination.
//
// The new content is written to a temporary file in the destination
// directory, flushed, and then moved over the destination. On Unix the move
// is a single atomic rename; a running executable keeps its open inode. On
// Windows a running executable cannot be overwritten but can be renamed, so
// the destination is moved to a backup, the new file takes its place, and the
// backup is restored if that fails.
package swap

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// backupSuffix is appended to the destination name while it is replaced with
// the Windows strategy.
const backupSuffix = ".old"

// fileOps abstracts the filesystem calls used during replacement so failures
// can be injected in tests.
type fileOps struct {
	rename func(oldpath, newpath string) error
	remove func(path string) error
}

func osFileOps() fileOps {
	return fileOps{rename: os.Rename, remove: os.Remove}
}

// BackupPath returns the backup file that replacing dst on Windows may leave
// behind while the previous executable is still running.
func BackupPath(dst string) string {
	return dst + backupSuffix
}

// RemoveBackup deletes the backups of dst, if any: BackupPath(dst) and the
// uniquely named backups used while an older backup was still locked.
func RemoveBackup(dst string) error {
	entries, err := os.ReadDir(filepath.Dir(dst))
	if err != nil {
		return fmt.Errorf("remove backup of %s: %w", dst, err)
	}
	backup := filepath.Base(BackupPath(dst))
	var errs []error
	for _, e := range entries {
		if name := e.Name(); name == backup || strings.HasPrefix(name, backup+"-") {
			if err := os.Remove(filepath.Join(filepath.Dir(dst), name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("remove backup of %s: %w", dst, err)
	}
	return nil
}

func (o fileOps) replaceAtomic(src, dst string) error {
	if err := o.rename(src, dst); err != nil {
		return fmt.Errorf("replace %s: %w", dst, err)
	}
	return nil
}

func (o fileOps) replaceWithBackup(src, dst string) error {
	backup := BackupPath(dst)
	if err := o.remove(backup); err != nil && !errors.Is(err, fs.ErrNotExist) {
		// An executable started before the previous update may still run
		// from the stale backup and lock it; move this one aside under a
		// unique name instead of failing.
		backup = fmt.Sprintf("%s-%d", backup, time.Now().UnixNano())
	}
	if err := o.rename(dst, backup); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return o.replaceAtomic(src, dst)
		}
		return fmt.Errorf("move %s aside: %w", dst, err)
	}
	if err := o.rename(src, dst); err != nil {
		if restoreErr := o.rename(backup, dst); restoreErr != nil {
			return fmt.Errorf("install %s: %w; restoring backup %s also failed: %w", dst, err, backup, restoreErr)
		}
		return fmt.Errorf("install %s (previous version restored): %w", dst, err)
	}
	// Deleting the backup fails while the old executable is still running;
	// RemoveBackup cleans it up later.
	_ = o.remove(backup)
	return nil
}

func (o fileOps) replace(goos, src, dst string) error {
	if goos == "windows" {
		return o.replaceWithBackup(src, dst)
	}
	return o.replaceAtomic(src, dst)
}

func syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = d.Sync()
	_ = d.Close()
}

func (o fileOps) install(goos, dst string, mode fs.FileMode, write func(io.Writer) error) error {
	dir := filepath.Dir(dst)
	f, err := os.CreateTemp(dir, "."+filepath.Base(dst)+".new-*")
	if err != nil {
		return fmt.Errorf("create temporary file in %s (is the directory writable?): %w", dir, err)
	}
	tmp := f.Name()
	fail := func(err error) error {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}

	if err := write(f); err != nil {
		return fail(err)
	}
	if err := f.Chmod(mode); err != nil {
		return fail(fmt.Errorf("set permissions of %s: %w", tmp, err))
	}
	if err := f.Sync(); err != nil {
		return fail(fmt.Errorf("flush %s: %w", tmp, err))
	}
	if err := f.Close(); err != nil {
		return fail(fmt.Errorf("close %s: %w", tmp, err))
	}
	if err := o.replace(goos, tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	syncDir(dir)
	return nil
}

// Install writes a temporary file next to dst with write, gives it mode and
// moves it over dst using the strategy suited to goos. dst may not exist yet.
// On error dst is unchanged and the temporary file is removed; write must not
// keep a reference to the writer.
func Install(goos, dst string, mode fs.FileMode, write func(io.Writer) error) error {
	return osFileOps().install(goos, dst, mode, write)
}
