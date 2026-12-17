# Changelog

All notable changes to this project will be documented in this file.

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
