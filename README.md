# goreleasekit

Shared release, distribution, installation and self-update tooling for Go
CLIs whose releases are driven by Git tags and published on GitHub.

goreleasekit gives every project the same contract and the same code:

| Piece | What it does |
| --- | --- |
| [`semver`](semver) | Parses, validates, normalises and compares release versions. |
| [`buildinfo`](buildinfo) | Exposes version, commit and build time from linker flags, falling back to Go build info. |
| [`release`](release) | Artifact naming, supported platforms and latest-release discovery, without the GitHub API by default or through the authenticated REST API for private repositories. |
| [`updater`](updater) | Downloads, verifies and safely replaces the running executable. |
| [`installer`](installer) | Installs an executable into the per-user bin directory, optionally updating the Windows user PATH. |
| [`.github/workflows/release.yml`](.github/workflows/release.yml) | Reusable, gated release workflow. |
| [`.github/workflows/go-ci.yml`](.github/workflows/go-ci.yml) | Reusable cross-platform Go CI. |
| [`templates/goreleaser.yaml`](templates/goreleaser.yaml) | GoReleaser v2 configuration implementing the contract. |
| [`scripts/install.sh`](scripts/install.sh), [`scripts/install.ps1`](scripts/install.ps1) | Installers for Linux/macOS and Windows. |
| [`scripts/release.sh`](scripts/release.sh) | Tags and pushes a release only when the commit is ready. |

The Go packages depend only on the standard library, plus `golang.org/x/sys`
on Windows for the registry. They do not depend on any CLI framework. Go 1.27
or later is required.

## The release contract

- **Tags are the source of truth.** Releases come from tags `vMAJOR.MINOR.PATCH`
  or `vMAJOR.MINOR.PATCH-PRERELEASE` (for example `v1.2.3`, `v1.3.0-rc.1`).
  Build metadata (`+build`), leading zeros and malformed versions are rejected.
  At user-facing inputs (`--version`, `Request.Version`) the `v` is optional.
  One regular expression, [`semver.Pattern`](semver/semver.go), is shared by
  the Go code, the workflow and both scripts. A test keeps them identical.
- **Archives**: `BINARY_VERSION_OS_ARCH.tar.gz`, or `.zip` on Windows. `VERSION`
  has no `v`. The executable (`BINARY` or `BINARY.exe`) sits at the archive root.
- **Checksums**: `checksums.txt` lists the SHA-256 hash of every archive in
  `sha256sum` format.
- **Platforms**: by default linux, darwin and windows on amd64 and arm64, built
  with `CGO_ENABLED=0`. A project may publish a subset: set `platforms` on the
  release workflow and the same `goos` values in its GoReleaser configuration.
  Both architectures are required for every selected operating system.
- **Latest**: a stable release becomes GitHub's "latest" only if it is newer
  than the current latest. Prereleases never become latest.
- **Discovery**: the latest release is found from the
  `https://github.com/OWNER/REPO/releases/latest` redirect. No token is needed
  and the API rate limit does not apply.

## Quick start

1. Copy [`templates/goreleaser.yaml`](templates/goreleaser.yaml) to `.goreleaser.yaml`. Edit the values marked EDIT: `project_name` (your binary name), `builds[0].main` (your main package) and `builds[0].goos` (only when you do not ship linux, darwin and windows).
2. Add the two caller workflows from [`examples/hello/workflows`](examples/hello/workflows) to `.github/workflows/`. They call goreleasekit at `@v0.1.0`; pin a commit SHA instead if you need an unreleased change. Keep the `concurrency:` block in `ci.yml`, and replace `master` there if your release branch differs.
3. Wire the packages into your CLI (see below, or the full [example](examples/hello/main.go)).
4. Copy [`scripts/install.sh`](scripts/install.sh) and [`scripts/install.ps1`](scripts/install.ps1). Set `DEFAULT_REPO` / `DEFAULT_BINARY` (`$DefaultRepo` / `$DefaultBinary`).
5. Copy [`scripts/release.sh`](scripts/release.sh) (needs `git`, `gh` and `jq`). Release with `scripts/release.sh v1.0.0`: it refuses to tag unless the working tree is clean, `HEAD` is the pushed tip of the release branch, CI succeeded for it, and no tag or release exists for the version. It then pushes only the new annotated tag. Use `--branch`, `--remote` and `--ci-workflow` when you differ from `master`, `origin` and `ci.yml`.

### Version command

```go
fmt.Println(buildinfo.Read()) // 1.2.3 (commit 0123456789ab, built 2026-01-02T03:04:05Z)
```

The template injects the values with
`-X github.com/cruffinoni/goreleasekit/buildinfo.{version,commit,date,snapshot}`.
Plain `go build` and `go install` builds fall back to the module version and
VCS stamps that the Go toolchain records.

`buildinfo.IsRelease()` reports whether the binary is a release build: the
linker injected a valid version, did not mark the build as a GoReleaser
snapshot, and the toolchain did not record uncommitted changes. Development,
local and snapshot builds return false. Gate update notices on it.

### Update command

```go
repo, _ := release.ParseRepository("acme/mytool")
u, err := updater.New(repo, "mytool",
	updater.WithProgress(func(p updater.Progress) { /* render p.Stage, p.Done, p.Total */ }),
)
if err != nil {
	return err
}
res, err := u.Update(ctx, updater.Request{
	Current: buildinfo.Read().Version, // required for default updates
	Version: flagVersion,              // "" = latest stable; otherwise exact version
})
```

- **Default update** (`Version == ""`): installs the latest stable release only
  if it is newer than `Current`. It never downgrades. A development build
  (`Current == "dev"`) fails with `ErrInvalidCurrentVersion`.
- **Explicit version**: installs exactly that version. It may be a prerelease,
  the current version (reinstall) or an older one (downgrade).
- `Check` reports whether an update is available without downloading anything.
- **Notices**: only announce updates for release builds. Development builds
  report `dev` and fail a default `Check` with `ErrInvalidCurrentVersion`;
  GoReleaser snapshot builds report versions such as `1.2.3-snapshot` that
  parse as prereleases, so a default `Check` can claim an update is available.
  Skip the check when `buildinfo.IsRelease()` is false, as the
  [example](examples/hello/main.go) does for `update -check`.

Every update does the same steps in order:

1. Download `checksums.txt` (at most 1 MiB).
2. Download the archive with a size limit (`WithMaxArchiveSize`, default 256 MiB), hashing it as it streams.
3. Verify SHA-256 before opening the archive.
4. Extract only the executable. The whole archive is rejected if any entry is unsafe: absolute paths, `..`, backslashes, drive letters, links, devices, duplicates, or more than the size and entry limits.
5. Write the executable to a temporary file next to the target and swap it in. Unix uses one atomic `rename`. Windows moves the running file to `NAME.old`, moves the new file in, and restores the backup on failure.

If any step fails, the executable is left unchanged and temporary files are
removed.

On Windows, call `updater.RemoveBackup(exe)` at startup to delete the `.old`
file left by the previous update. The OS keeps it locked while the old process
runs.

Calls respect context cancellation and an overall timeout (`WithTimeout`,
default 10 minutes). You can inject the HTTP client (`WithHTTPClient`) and the
base URL (`WithBaseURL`) for proxies, mirrors and tests. Errors wrap sentinels
(`ErrChecksumMismatch`, `ErrUnsafeArchive`, `ErrAssetNotFound`, `ErrTooLarge`,
`ErrUnauthorized`, `release.ErrNoRelease`, `release.ErrUnsupportedPlatform`, …) so you can check
them with `errors.Is`.

### Private repositories and GitHub Enterprise

The web endpoints that discovery and downloads use by default need no token,
so they only serve public repositories. A private repository, on github.com
or GitHub Enterprise, redirects them to a login page, even when the request
carries a token. Use `WithAPI` to go through the REST API instead:

```go
u, err := updater.New(repo, "mytool",
	updater.WithAPI("https://api.github.com", func(ctx context.Context) (string, error) {
		return os.Getenv("GITHUB_TOKEN"), nil
	}),
)
```

- The API base URL is `https://api.github.com`, `https://api.SUBDOMAIN.ghe.com`
  (GitHub Enterprise Cloud with data residency) or `https://HOST/api/v3`
  (GitHub Enterprise Server). `WithAPI` cannot be combined with `WithBaseURL`.
- The latest release comes from `GET /repos/OWNER/REPO/releases/latest`.
  Assets are found in `GET /repos/OWNER/REPO/releases/tags/TAG` and downloaded
  from `GET /repos/OWNER/REPO/releases/assets/ID` with
  `Accept: application/octet-stream`.
- The token function runs before every API request, so it can resolve the
  token lazily, for example from `gh auth token`. Cache the value if that is
  slow. An empty token sends unauthenticated requests.
- The token is sent as `Authorization: Bearer TOKEN` to the API host only. It
  is dropped when the asset download redirects to another host.
- A missing, expired or under-privileged token fails with `ErrUnauthorized`
  (`release.ErrUnauthorized`). A missing release or asset fails with
  `ErrAssetNotFound`.
- API requests count against the GitHub API rate limit. The checksum, archive
  and verification steps are unchanged.

`release.NewClient` accepts the same mode through `release.WithAPI`. Use
`Client.AssetRequest` instead of `AssetURL` to get a download request that
works in both modes.

The installer scripts still use only the web endpoints.

### Install command

```go
inst, err := installer.New("mytool",
	installer.WithDir(flagDir),               // optional
	installer.WithUserPathUpdate(flagAddPath), // Windows only
)
self, _ := os.Executable()
res, err := inst.Install(self)
fmt.Println("installed", res.Path)
if !res.InPath && !res.PathUpdated {
	fmt.Println(res.Dir, "is not in your PATH")
}
```

Default directories are `$XDG_BIN_HOME` (when absolute), then `~/.local/bin`
on Unix, and `%LOCALAPPDATA%\Programs\BINARY` on Windows. The scripts use the
same defaults.

### Installer scripts

Replace `OWNER/REPO` below with the repository that hosts your copies of the
scripts.

```sh
curl -fsSL https://raw.githubusercontent.com/OWNER/REPO/master/install.sh | sh
curl -fsSL https://raw.githubusercontent.com/OWNER/REPO/master/install.sh | sh -s -- --version 1.3.0-rc.1 --dir /usr/local/bin
```

```powershell
irm https://raw.githubusercontent.com/OWNER/REPO/master/install.ps1 | iex
& ([scriptblock]::Create((irm https://raw.githubusercontent.com/OWNER/REPO/master/install.ps1))) -Version v1.3.0-rc.1 -AddToPath
```

The scripts follow the same rules as the updater:

- same version pattern;
- the latest release must be stable;
- the archive must be listed exactly once in `checksums.txt` and match its SHA-256;
- the same unsafe-entry rules apply;
- the binary is installed atomically, or with backup/restore on Windows;
- the installed path is printed.

`GORELEASEKIT_BASE_URL` points them at a mirror.
`GORELEASEKIT_MAX_DOWNLOAD_BYTES` (default 256 MiB) caps each download while
it streams.

## Release workflow

The caller workflow, triggered by `push: tags: ["v*"]`:

```yaml
jobs:
  release:
    uses: cruffinoni/goreleasekit/.github/workflows/release.yml@v0.1.0
    permissions:
      contents: write
      actions: read
    with:
      binary: mytool
```

The workflow publishes only after every gate passes:

1. The event is a push that **created** a tag. Moved or force-updated tags are rejected, and a re-run cannot fix that: it replays the original push. See [Release tags](#release-tags).
2. The tag is valid and has no release yet.
3. The tagged commit is on `release-branch` (default `master`). A re-run helps only once that exact commit is reachable from the branch again (a merge or fast-forward; squash and rebase do not count).
4. The `ci-workflow` (default `ci.yml`) succeeded for that exact commit. The wait is bounded by `ci-timeout-minutes` (default 30) and a failed run stops the release. A re-run helps after a transient failure, a cancelled run or a timeout once CI has succeeded for the commit; re-run CI first. See [release-branch CI concurrency](MIGRATION.md#keep-ci-running-on-the-release-branch) to keep a later push from cancelling the run.
5. `goreleaser check` passes and a snapshot build produces both architectures for every selected platform, listed in `checksums.txt`.
6. On each `smoke-runners` entry, the snapshot archive is verified, extracted and run with `smoke-args` (default `--version`). Skipped when `smoke` is `false`.
7. Right before GoReleaser, the publish job checks again that the tag still points to the pushed commit and that the commit is still on `release-branch`, so a force-push or tag change during the CI wait stops the release. A moved or deleted tag cannot be fixed by a re-run: push a new version tag, or re-push it at the same commit under the conditions in [Recovering a failed release](#recovering-a-failed-release).
8. GoReleaser publishes. `GORELEASEKIT_MAKE_LATEST` is set to `true` only for a stable version newer than the current latest.

Every gate failure message says whether a re-run can help. An invalid tag or input cannot be fixed by a re-run, since it replays the original commit: fix the input and push a new tag. An existing release blocks a re-run until it is deleted, which is safe only for a leftover of a failed run (see [Recovering a failed release](#recovering-a-failed-release)).

Inputs:

| Input | Default |
| --- | --- |
| `binary` | required |
| `release-branch` | `master` |
| `ci-workflow` | `ci.yml` |
| `ci-timeout-minutes` | `30` |
| `go-version-file` | `go.mod` |
| `goreleaser-version` | `~> v2` |
| `goreleaser-config` | `.goreleaser.yaml` |
| `smoke-args` | `--version` |
| `platforms` | `["linux", "darwin", "windows"]` |
| `smoke-runners` | one hosted runner per selected platform |
| `smoke` | `true` |

`platforms` accepts a non-empty subset of `linux`, `darwin` and `windows`. The
GoReleaser configuration must build the same `goos` values; the snapshot gate
rejects a missing archive or a platform outside the selection. A Unix-only
project, for example, uses:

```yaml
    with:
      binary: mytool
      platforms: '["linux", "darwin"]'
```

When `smoke-runners` is empty, the workflow derives one runner per selected
platform (linux/amd64, darwin/arm64, windows/amd64). Pass an explicit JSON list
of `{runner, os, arch}` objects to change the runners or architectures; every
selected platform must be covered, and no entry may use an unselected platform.

Set `smoke: false` to skip the smoke job, for example when your CI already
runs the binary on the tagged commit and you do not want the release to wait
for a second scarce runner. The snapshot job still checks archive names and
checksums and `publish` runs once the gates and snapshot pass, but the
extracted archives are never executed, so a packaging problem that CI's own
build would not reveal goes unnoticed. `smoke: false` cannot be combined with a
non-empty `smoke-runners`.

Permissions are least-privilege. Each job asks only for what it needs:
`contents: read` and `actions: read` for the gates, `contents: write` only for
the publish job. Publish jobs share a concurrency group so the "latest"
decision cannot race. Push one release tag at a time: GitHub keeps at most one
queued job per concurrency group.

## Release tags

Treat a release tag as immutable. The Go module proxy caches the first content
it sees for a version and never refetches it, and the checksum database is
append-only. A tag moved to different code leaves `go install` users on the old
content, or failing with a `SECURITY ERROR` checksum mismatch.

The first gate rejects a push that updates an existing tag. It stays as a guard
against an accidental `git push --force`, not a security boundary: deleting a
tag and pushing it again looks like a first push and passes. What blocks a
second publication is the "no release yet" check (gate 2).

### Recovering a failed release

A re-run replays the original push, so it cannot fix a moved tag. After a
failed release:

- If the tagged commit left `release-branch`, a re-run passes only once that
  exact commit is reachable from the branch (a regular merge or fast-forward;
  squash and rebase merges create new commits and do not count). Otherwise tag
  a commit on the branch with a new version.
- To reuse the same tag, delete and re-push it. This is safe only when all of
  these hold:
  - no GitHub release exists for the tag (`gh release view vX.Y.Z` fails). If a
    failed run left a partial or draft release, delete it first with
    `gh release delete vX.Y.Z --yes`, and only if nobody has downloaded its
    assets;
  - nobody fetched the version through the Go proxy (`go install`, `go get`,
    `go list -m` or a pkg.go.dev visit). Do not probe the proxy to check: the
    request may itself cache the version. If you can't rule out a fetch, the
    re-pushed tag must point at a commit with an identical tree.

```sh
git push origin :refs/tags/vX.Y.Z
git tag -f vX.Y.Z <commit>
git push origin vX.Y.Z
```

When `<commit>` is the tip of `release-branch`, check it out, delete the local
tag too (`git tag -d vX.Y.Z`) and run `scripts/release.sh vX.Y.Z` instead of the
last two commands, so CI is checked before the tag is pushed.

If the conditions for reusing the tag do not hold, release a new patch version
whose `go.mod` retracts the bad one (`retract vX.Y.Z`). Retracted versions stay
available, but `go get` and `go list -m -u` warn about them.

### Protecting tags

Recommended: add a tag ruleset on `v*` that restricts updates and deletions and
blocks force pushes, so a release tag cannot be moved or deleted by mistake.
Rulesets on private repositories need a paid plan; public repositories on Free
have them. Keep repository admins on the bypass list, since recovery deletes a
tag.

## Development

```sh
go test ./...
go test -race ./...
go vet ./...
go build ./...
gg-lint scan --fail-on info ./...
```

The tests do not use the network. Updater, installer-script and self-update
tests run against an in-process fake of the GitHub release endpoints
(`internal/releasetest`). Contract tests in `internal/contract`:

- build the [example](examples/hello) with the template's linker flags and let it update itself;
- run `install.sh` under `sh` and `dash` (and `install.ps1` on Windows);
- validate the GoReleaser configurations when `goreleaser` is installed.

See [MIGRATION.md](MIGRATION.md) to move an existing project onto
goreleasekit.
