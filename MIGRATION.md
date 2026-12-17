# Migrating a project to goreleasekit

This guide moves a Go CLI with its own release workflow, install scripts and
self-update code onto goreleasekit. Do it in one pull request. The final step
is a test release with a prerelease tag.

## 1. Check your current contract

goreleasekit expects:

| Item | Required form |
| --- | --- |
| Tags | `v1.2.3` or `v1.2.3-rc.1`, without build metadata |
| Archives | `BINARY_VERSION_OS_ARCH.tar.gz`, `.zip` on Windows, `VERSION` without `v`, executable at the archive root |
| Checksums | `checksums.txt`, SHA-256, `sha256sum` format |
| Platforms | linux, darwin, windows (or a subset) × amd64, arm64, `CGO_ENABLED=0` |

If your existing releases use other names, the new updater cannot install them
and old clients cannot install new releases. Choose one option:

- **Rename to the new contract (recommended).** Ship the new updater in a
  release built with the new names, and tell users of very old versions to
  reinstall with the new script.
- **Keep the old names for one transition release.** Publish both names from
  GoReleaser: add a second `archives` entry with your old `name_template`.
  Remove it once most users have updated.

## 2. Replace the GoReleaser configuration

1. Copy `templates/goreleaser.yaml` over `.goreleaser.yaml`.
2. Edit `project_name` (the binary name), `builds[0].main` (the main package) and, if you do not publish every platform, `builds[0].goos`. The workflow's `platforms` input must list the same operating systems.
3. Re-apply only what is specific to your project, such as extra `files`, Homebrew taps or signing.
4. Keep `archives.name_template`, `checksum`, `formats`, `release.prerelease` and `release.make_latest` as they are. They are the contract.
5. Add `dist/` to `.gitignore`.
6. Run `goreleaser release --snapshot --clean` and check the archive names in `dist/`.

## 3. Replace version variables with buildinfo

Remove the package-level `version`, `commit` and `date` variables and their
`-ldflags -X main.version=...` flags. Use buildinfo instead:

```go
import "github.com/cruffinoni/goreleasekit/buildinfo"

fmt.Println(buildinfo.Read())          // "1.2.3 (commit …, built …)"
current := buildinfo.Read().Version    // pass to the updater
```

The template already sets the `-X github.com/cruffinoni/goreleasekit/buildinfo.*`
flags. Update any Makefile or script that builds release binaries the same way.

## 4. Replace the self-update code

Delete your own download, extraction and replacement code, and any GitHub API
client used only to find releases. Map the old behaviour to the new API:

| Before | After |
| --- | --- |
| Query `api.github.com/.../releases/latest` | `updater.Updater.Latest` / `Check` (no token, no rate limit) |
| `--version X` flag | `updater.Request{Version: X}` (prereleases, reinstall and downgrade allowed) |
| Default update | `updater.Request{Current: buildinfo.Read().Version}` (never downgrades) |
| Progress bar | `updater.WithProgress` callback |
| Custom HTTP client or test server | `updater.WithHTTPClient`, `updater.WithBaseURL` |
| Leftover `.old` files on Windows | call `updater.RemoveBackup(exe)` at startup |

Development builds report `dev` and cannot run a default update. Your CLI
should tell users to pass an explicit version
(`errors.Is(err, updater.ErrInvalidCurrentVersion)`).

Only show update notices when `buildinfo.IsRelease()` is true. GoReleaser
snapshot builds report versions such as `1.2.3-snapshot`, which parse as
prereleases of a published version, so an unchecked `Check` would announce a
bogus update. The template marks snapshots with
`-X .../buildinfo.snapshot={{ .IsSnapshot }}`; add that flag to any build
script that injects the other `buildinfo` values.

## 5. Replace the install command and scripts

- Replace custom directory logic with `installer.New(binary, ...)` and
  `Install(os.Executable())`. Windows PATH editing is opt-in through
  `installer.WithUserPathUpdate(true)`.
- Replace `install.sh` and `install.ps1` with the goreleasekit scripts. Set
  `DEFAULT_REPO` and `DEFAULT_BINARY` (`$DefaultRepo` and `$DefaultBinary`). The
  flag names changed:

  | Old (typical) | New |
  | --- | --- |
  | `-b DIR`, `INSTALL_DIR` | `--dir DIR`, `GORELEASEKIT_INSTALL_DIR` |
  | `VERSION` | `--version`, `GORELEASEKIT_VERSION` |
  | PowerShell `-NoPath` | PATH is untouched unless `-AddToPath` |

  Keep the old raw URLs working: install docs often link to them.

## 6. Replace the workflows

1. Rename your CI workflow file to `ci.yml`, or pass `ci-workflow: <file>`. Make sure it runs on pushes to the release branch: the release waits for a successful run on the tagged commit. You can use `go-ci.yml` (see `examples/hello/workflows/ci.yml`).
2. Replace the release workflow with `examples/hello/workflows/release.yml` and set `binary`, `release-branch`, `smoke-args` and, when needed, `platforms`. The smoke command must exit 0 without network access or configuration. `--version` or `version` is typical.
3. Remove any token or permission the old workflow needed beyond `contents: write` and `actions: read`.

### Keep CI running on the release branch

The release gate checks CI on the tagged commit, not the latest commit on the branch. If a push cancels the tagged commit's in-progress CI run, the gate treats the `cancelled` result as a failure, even if CI passes on the newer commit.

If your CI workflow cancels older runs in the same concurrency group, keep that behavior off on the release branch. For example:

```yaml
concurrency:
  group: ci-${{ github.workflow }}-${{ github.ref == 'refs/heads/master' && github.sha || github.ref }}
  cancel-in-progress: ${{ github.ref != 'refs/heads/master' }}
```

Replace `master` in both places with your `release-branch` input if it differs. GitHub keeps at most one pending run per concurrency group and cancels it when a newer run arrives, even when `cancel-in-progress` is false, so the example gives each release-branch commit its own group. Release-branch CI runs can then overlap.

## 7. Test the migration

1. Run your tests, plus a local `goreleaser release --snapshot --clean`.
2. Merge, copy `scripts/release.sh` into your repository, then tag a prerelease with `scripts/release.sh v1.5.0-rc.1`. It refuses until CI has succeeded for `HEAD`.
3. Check that the release is marked as a prerelease and **not** latest, and that `checksums.txt` and both architectures of every selected platform are attached.
4. From the previous version, run `mytool update --version v1.5.0-rc.1`. Then run `install.sh --version 1.5.0-rc.1` and `install.ps1 -Version 1.5.0-rc.1`.
5. Tag the stable version with `scripts/release.sh`. Check that it becomes latest and that a default `mytool update` picks it up.
