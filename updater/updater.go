// Package updater replaces a running executable with a verified build from a
// GitHub release.
//
// An update resolves the target release (the latest stable release via the
// /releases/latest redirect, or through the REST API with WithAPI, or an
// explicit version), downloads checksums.txt
// and the platform archive with size bounds, verifies the archive's SHA-256
// digest before reading it, extracts the executable while rejecting unsafe
// entries, and swaps it in place: an atomic rename on Unix, and a
// rename/backup/restore sequence on Windows.
//
// Default updates never downgrade and never install prereleases. Explicit
// versions may select a prerelease, reinstall the current version or
// downgrade.
package updater

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"

	"github.com/cruffinoni/goreleasekit/internal/archive"
	"github.com/cruffinoni/goreleasekit/internal/checksum"
	"github.com/cruffinoni/goreleasekit/internal/download"
	"github.com/cruffinoni/goreleasekit/internal/swap"
	"github.com/cruffinoni/goreleasekit/release"
	"github.com/cruffinoni/goreleasekit/semver"
)

// Errors returned, wrapped, by Check and Update.
var (
	// ErrInvalidCurrentVersion is returned when a default update cannot
	// compare the running version with the latest release. Pass an explicit
	// Request.Version to update development builds.
	ErrInvalidCurrentVersion = errors.New("current version is not a release version")
	// ErrPrereleaseLatest is returned when the release marked latest is a
	// prerelease, which the release pipeline never produces.
	ErrPrereleaseLatest = errors.New("latest release is a prerelease")
	// ErrAssetNotFound is returned when the release has no archive or
	// checksum entry for the platform. It is release.ErrAssetNotFound.
	ErrAssetNotFound = release.ErrAssetNotFound
	// ErrUnauthorized is returned when a client configured with WithAPI is
	// denied access, typically because the token is missing or expired. It
	// is release.ErrUnauthorized.
	ErrUnauthorized = release.ErrUnauthorized
	// ErrChecksumMismatch is returned when the archive digest differs from
	// checksums.txt or checksums.txt is malformed.
	ErrChecksumMismatch = errors.New("checksum verification failed")
	// ErrUnsafeArchive is returned when the archive contains unsafe entries
	// or exceeds extraction limits.
	ErrUnsafeArchive = errors.New("unsafe release archive")
	// ErrTooLarge is returned when a download exceeds its size limit.
	ErrTooLarge = errors.New("download too large")
)

// Updater downloads and installs releases of one binary.
type Updater struct {
	binary string
	client *release.Client
	cfg    config
	goos   string
}

// Request selects the version to install.
type Request struct {
	// Current is the running version, with or without the leading "v". It is
	// required for default updates and only reported for explicit ones.
	Current string
	// Version, when set, installs exactly this version even if it is a
	// prerelease, the current version or older. When empty, the latest
	// stable release is installed only if it is newer than Current.
	Version string
}

// Result reports the outcome of Update.
type Result struct {
	// Release is the target release.
	Release release.Release
	// Previous is Request.Current as given.
	Previous string
	// Path is the executable that was, or would have been, replaced.
	Path string
	// Updated is false when the executable was already up to date.
	Updated bool
}

// CheckResult reports the outcome of Check.
type CheckResult struct {
	Current         semver.Version
	Latest          release.Release
	UpdateAvailable bool
}

func resolveExecutable(configured string) (string, error) {
	exe := configured
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return "", fmt.Errorf("locate running executable: %w", err)
		}
	}
	resolved, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return "", fmt.Errorf("resolve executable %s: %w", exe, err)
	}
	return resolved, nil
}

func translateDownloadError(err error) error {
	switch {
	case errors.Is(err, download.ErrNotFound):
		return fmt.Errorf("%w: %w", ErrAssetNotFound, err)
	case errors.Is(err, download.ErrTooLarge):
		return fmt.Errorf("%w: %w", ErrTooLarge, err)
	case errors.Is(err, download.ErrUnauthorized):
		return fmt.Errorf("%w: %w", ErrUnauthorized, err)
	default:
		return err
	}
}

// New returns an Updater for binary published in repo. Options override the
// defaults: the running platform and executable, http.Client{} and
// https://github.com, or the REST API given to WithAPI.
func New(repo release.Repository, binary string, opts ...Option) (*Updater, error) {
	cfg := config{
		httpClient:     &http.Client{},
		platform:       release.CurrentPlatform(),
		progress:       func(Progress) {},
		timeout:        DefaultTimeout,
		maxArchiveSize: DefaultMaxArchiveSize,
		maxBinarySize:  DefaultMaxBinarySize,
	}
	for _, opt := range opts {
		opt(&cfg)
	}

	if err := release.ValidateBinaryName(binary); err != nil {
		return nil, fmt.Errorf("new updater: %w", err)
	}
	if err := cfg.platform.Validate(); err != nil {
		return nil, fmt.Errorf("new updater: %w", err)
	}
	if cfg.timeout <= 0 || cfg.maxArchiveSize <= 0 || cfg.maxBinarySize <= 0 {
		return nil, errors.New("new updater: timeout and size limits must be positive")
	}
	clientOpts := []release.ClientOption{release.WithHTTPClient(cfg.httpClient)}
	if cfg.apiURL != "" {
		if cfg.baseURL != "" {
			return nil, errors.New("new updater: WithBaseURL and WithAPI are mutually exclusive")
		}
		api, err := release.ParseBaseURL(cfg.apiURL)
		if err != nil {
			return nil, fmt.Errorf("new updater: %w", err)
		}
		clientOpts = append(clientOpts, release.WithAPI(api, cfg.token))
	}
	if cfg.baseURL != "" {
		base, err := release.ParseBaseURL(cfg.baseURL)
		if err != nil {
			return nil, fmt.Errorf("new updater: %w", err)
		}
		clientOpts = append(clientOpts, release.WithBaseURL(base))
	}

	return &Updater{
		binary: binary,
		client: release.NewClient(repo, clientOpts...),
		cfg:    cfg,
		goos:   runtime.GOOS,
	}, nil
}

func (u *Updater) latestStable(ctx context.Context) (release.Release, error) {
	u.cfg.progress(Progress{Stage: StageResolve})
	rel, err := u.client.Latest(ctx)
	if err != nil {
		return release.Release{}, fmt.Errorf("find latest release: %w", err)
	}
	if rel.Version.IsPrerelease() {
		return release.Release{}, fmt.Errorf("%w: %s", ErrPrereleaseLatest, rel.Tag)
	}
	return rel, nil
}

// fetch downloads the named asset of rel into w.
func (u *Updater) fetch(ctx context.Context, rel release.Release, asset string, w io.Writer, opts download.Options) error {
	req, err := u.client.AssetRequest(ctx, rel, asset)
	if err != nil {
		return err
	}
	_, err = download.FetchRequest(u.cfg.httpClient, req, w, opts)
	return translateDownloadError(err)
}

// checksums downloads checksums.txt and ensures it lists asset.
func (u *Updater) checksums(ctx context.Context, rel release.Release, asset string) (checksum.Manifest, error) {
	u.cfg.progress(Progress{Stage: StageChecksums, Release: rel})
	var buf bytes.Buffer
	err := u.fetch(ctx, rel, release.ChecksumsFile, &buf, download.Options{Limit: maxChecksumsSize})
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", release.ChecksumsFile, err)
	}
	manifest, err := checksum.Parse(&buf)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrChecksumMismatch, err)
	}
	if _, err := manifest.Lookup(asset); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrAssetNotFound, err)
	}
	return manifest, nil
}

// downloadArchive stores the archive in a temporary file and returns its
// path once its digest matches manifest. The caller removes the file.
func (u *Updater) downloadArchive(ctx context.Context, rel release.Release, asset string, manifest checksum.Manifest) (string, error) {
	f, err := os.CreateTemp("", "goreleasekit-*-"+asset)
	if err != nil {
		return "", fmt.Errorf("create temporary archive: %w", err)
	}
	path := f.Name()
	fail := func(err error) (string, error) {
		_ = f.Close()
		_ = os.Remove(path)
		return "", err
	}

	hash := sha256.New()
	err = u.fetch(ctx, rel, asset, io.MultiWriter(f, hash), download.Options{
		Limit: u.cfg.maxArchiveSize,
		Progress: func(done, total int64) {
			u.cfg.progress(Progress{Stage: StageDownload, Release: rel, Done: done, Total: total})
		},
	})
	if err != nil {
		return fail(fmt.Errorf("download %s: %w", asset, err))
	}
	if err := f.Close(); err != nil {
		return fail(fmt.Errorf("write temporary archive: %w", err))
	}

	u.cfg.progress(Progress{Stage: StageVerify, Release: rel})
	if err := manifest.Verify(asset, hash.Sum(nil)); err != nil {
		return fail(fmt.Errorf("%w: %w", ErrChecksumMismatch, err))
	}
	return path, nil
}

func (u *Updater) extract(ctx context.Context, archivePath string, format archive.Format, w io.Writer) error {
	err := archive.ExtractFile(ctx, archive.Request{
		Path:   archivePath,
		Format: format,
		Name:   u.cfg.platform.Executable(u.binary),
		Limits: archive.Limits{
			File:    u.cfg.maxBinarySize,
			Total:   u.cfg.maxBinarySize + u.cfg.maxArchiveSize,
			Entries: maxArchiveEntries,
		},
	}, w)
	switch {
	case errors.Is(err, archive.ErrNotFound):
		return fmt.Errorf("%w: %w", ErrAssetNotFound, err)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case err != nil:
		return fmt.Errorf("%w: %w", ErrUnsafeArchive, err)
	}
	return nil
}

func (u *Updater) install(ctx context.Context, rel release.Release, exe string) error {
	info, err := os.Stat(exe)
	if err != nil {
		return fmt.Errorf("inspect executable: %w", err)
	}
	asset, err := release.ArchiveName(u.binary, rel.Version, u.cfg.platform)
	if err != nil {
		return fmt.Errorf("archive name: %w", err)
	}
	format, err := archive.FormatFor(asset)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnsafeArchive, err)
	}
	manifest, err := u.checksums(ctx, rel, asset)
	if err != nil {
		return err
	}
	archivePath, err := u.downloadArchive(ctx, rel, asset, manifest)
	if err != nil {
		return err
	}
	defer os.Remove(archivePath)

	u.cfg.progress(Progress{Stage: StageExtract, Release: rel})
	return swap.Install(u.goos, exe, info.Mode().Perm()|0o100, func(w io.Writer) error {
		if err := u.extract(ctx, archivePath, format, w); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("install %s: %w", rel.Tag, err)
		}
		u.cfg.progress(Progress{Stage: StageReplace, Release: rel})
		return nil
	})
}

// target returns the release to install and whether installing it is
// needed.
func (u *Updater) target(ctx context.Context, req Request) (release.Release, bool, error) {
	if req.Version != "" {
		v, err := semver.Parse(req.Version)
		if err != nil {
			return release.Release{}, false, fmt.Errorf("requested version: %w", err)
		}
		return release.ForVersion(v), true, nil
	}

	current, err := semver.Parse(req.Current)
	if err != nil {
		return release.Release{}, false, fmt.Errorf("%w: %w", ErrInvalidCurrentVersion, err)
	}
	latest, err := u.latestStable(ctx)
	if err != nil {
		return release.Release{}, false, err
	}
	return latest, latest.Version.Compare(current) > 0, nil
}

// Latest returns the latest stable release.
func (u *Updater) Latest(ctx context.Context) (release.Release, error) {
	ctx, cancel := context.WithTimeout(ctx, u.cfg.timeout)
	defer cancel()
	return u.latestStable(ctx)
}

// Check compares current with the latest stable release without downloading
// anything. Only announce its result for release builds: see
// buildinfo.IsRelease.
func (u *Updater) Check(ctx context.Context, current string) (CheckResult, error) {
	cur, err := semver.Parse(current)
	if err != nil {
		return CheckResult{}, fmt.Errorf("%w: %w", ErrInvalidCurrentVersion, err)
	}
	latest, err := u.Latest(ctx)
	if err != nil {
		return CheckResult{}, err
	}
	return CheckResult{Current: cur, Latest: latest, UpdateAvailable: latest.Version.Compare(cur) > 0}, nil
}

// Update installs the release selected by req over the executable. On any
// error the executable is left unchanged and temporary files are removed.
func (u *Updater) Update(ctx context.Context, req Request) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, u.cfg.timeout)
	defer cancel()

	exe, err := resolveExecutable(u.cfg.executable)
	if err != nil {
		return Result{}, fmt.Errorf("update: %w", err)
	}
	rel, needed, err := u.target(ctx, req)
	if err != nil {
		return Result{}, fmt.Errorf("update: %w", err)
	}
	result := Result{Release: rel, Previous: req.Current, Path: exe}
	if needed {
		if err := u.install(ctx, rel, exe); err != nil {
			return Result{}, fmt.Errorf("update to %s: %w", rel.Tag, err)
		}
		result.Updated = true
	}
	u.cfg.progress(Progress{Stage: StageDone, Release: rel})
	return result, nil
}

// Executable returns the path Update replaces, resolving symlinks.
func (u *Updater) Executable() (string, error) {
	return resolveExecutable(u.cfg.executable)
}

// BackupPath returns the backup file an update on Windows may leave next to
// executable while the previous version is still running.
func BackupPath(executable string) string {
	return swap.BackupPath(executable)
}

// RemoveBackup deletes the backup left by a previous update of executable,
// if any. Windows programs should call it at startup; on other systems no
// backup is left behind.
func RemoveBackup(executable string) error {
	return swap.RemoveBackup(executable)
}
