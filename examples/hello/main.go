// Command hello is a minimal goreleasekit consumer. It prints build metadata,
// updates itself from GitHub releases and installs itself into the user's
// binary directory, using only the standard flag package.
//
// Usage:
//
//	hello version
//	hello update [-check] [-version VERSION]
//	hello install [-dir DIR] [-add-to-path]
//
// HELLO_RELEASES_BASE_URL overrides https://github.com, which lets tests and
// mirrors serve releases.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/cruffinoni/goreleasekit/buildinfo"
	"github.com/cruffinoni/goreleasekit/installer"
	"github.com/cruffinoni/goreleasekit/release"
	"github.com/cruffinoni/goreleasekit/updater"
)

const (
	binaryName = "hello"
	// repository publishes the releases; replace it with your OWNER/NAME.
	repository = "cruffinoni/hello"
)

type app struct {
	stdout io.Writer
	stderr io.Writer
	getenv func(string) string
}

func (a *app) version() error {
	fmt.Fprintln(a.stdout, buildinfo.Read())
	return nil
}

func (a *app) newUpdater() (*updater.Updater, error) {
	repo, err := release.ParseRepository(repository)
	if err != nil {
		return nil, err
	}
	opts := []updater.Option{updater.WithProgress(a.reportProgress)}
	if base := a.getenv("HELLO_RELEASES_BASE_URL"); base != "" {
		opts = append(opts, updater.WithBaseURL(base))
	}
	return updater.New(repo, binaryName, opts...)
}

func (a *app) reportProgress(p updater.Progress) {
	switch {
	case p.Stage == updater.StageDownload && p.Total > 0:
		fmt.Fprintf(a.stderr, "\rdownloading %s: %3d%%", p.Release.Tag, p.Done*100/p.Total)
		if p.Done == p.Total {
			fmt.Fprintln(a.stderr)
		}
	case p.Stage == updater.StageVerify:
		fmt.Fprintln(a.stderr, "verifying checksum")
	}
}

func (a *app) update(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	fs.SetOutput(a.stderr)
	check := fs.Bool("check", false, "only report whether an update is available")
	version := fs.String("version", "", "install this exact version (allows prereleases and downgrades)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	info := buildinfo.Read()
	// Development, local and snapshot builds were never published, so no
	// release can be newer than them. Skip the check without contacting
	// GitHub instead of announcing a bogus update.
	if *check && !info.IsRelease() {
		fmt.Fprintln(a.stdout, "update check skipped: not a release build")
		return nil
	}

	u, err := a.newUpdater()
	if err != nil {
		return err
	}
	current := info.Version
	if *check {
		res, err := u.Check(ctx, current)
		if err != nil {
			return err
		}
		if res.UpdateAvailable {
			fmt.Fprintf(a.stdout, "update available: %s -> %s\n", res.Current.Tag(), res.Latest.Tag)
		} else {
			fmt.Fprintf(a.stdout, "%s is up to date\n", res.Current.Tag())
		}
		return nil
	}

	res, err := u.Update(ctx, updater.Request{Current: current, Version: *version})
	if err != nil {
		return err
	}
	if !res.Updated {
		fmt.Fprintf(a.stdout, "already up to date (%s)\n", current)
		return nil
	}
	fmt.Fprintf(a.stdout, "updated %s to %s\n", res.Path, res.Release.Tag)
	return nil
}

func (a *app) install(args []string) error {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	fs.SetOutput(a.stderr)
	dir := fs.String("dir", "", "installation directory (default: $XDG_BIN_HOME, ~/.local/bin or %LOCALAPPDATA%\\Programs\\hello)")
	addToPath := fs.Bool("add-to-path", false, "add the directory to the user PATH (Windows)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	opts := []installer.Option{installer.WithUserPathUpdate(*addToPath)}
	if *dir != "" {
		opts = append(opts, installer.WithDir(*dir))
	}
	inst, err := installer.New(binaryName, opts...)
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate executable: %w", err)
	}
	res, err := inst.Install(self)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.stdout, "installed %s\n", res.Path)
	switch {
	case res.PathUpdated:
		fmt.Fprintf(a.stdout, "added %s to your user PATH; open a new terminal\n", res.Dir)
	case !res.InPath:
		fmt.Fprintf(a.stdout, "%s is not in your PATH\n", res.Dir)
	}
	return nil
}

func (a *app) run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Fprintln(a.stdout, "hello from goreleasekit!")
		return nil
	}
	switch args[0] {
	case "version", "-version", "--version":
		return a.version()
	case "update":
		return a.update(ctx, args[1:])
	case "install":
		return a.install(args[1:])
	default:
		return fmt.Errorf("unknown command %q (want version, update or install)", args[0])
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	// A Windows update leaves the previous executable behind while it runs.
	if exe, err := os.Executable(); err == nil {
		_ = updater.RemoveBackup(exe)
	}

	a := &app{stdout: os.Stdout, stderr: os.Stderr, getenv: os.Getenv}
	if err := a.run(ctx, os.Args[1:]); err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(os.Stderr, "hello:", err)
		}
		stop()
		os.Exit(1)
	}
}
