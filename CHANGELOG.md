# Changelog

All notable changes to this project will be documented in this file.

## [0.2.0] - 2026-12-29

### Added
- `updater.WithAPI` and `release.WithAPI` resolve and download releases
  through the authenticated GitHub REST API, for private repositories on
  github.com and GitHub Enterprise (Cloud and Server).
- `release.TokenFunc` supplies the bearer token lazily, before every API
  request.
- `release.Client.AssetRequest` returns a download request that works with
  both the web endpoints and the REST API.
- `updater.ErrUnauthorized` (`release.ErrUnauthorized`) reports a 401 or 403
  from the API or an asset download.

### Changed
- `updater.ErrAssetNotFound` is now `release.ErrAssetNotFound`. `errors.Is`
  checks against either keep working.
- Asset downloads drop the `Authorization` header when a redirect leaves the
  original scheme and host.

## [0.1.1] - 2026-12-17

### Added
- Version bump to 0.1.1

## [0.1.0] - 2026-12-12

### Added
- `buildinfo.IsRelease` distinguishes release binaries from development, local
  and GoReleaser snapshot builds.
- The GoReleaser template marks snapshot builds with
  `-X .../buildinfo.snapshot={{ .IsSnapshot }}`.

### Changed
- The example `update -check` skips non-release builds without contacting
  GitHub.
