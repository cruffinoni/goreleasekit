# hello: a goreleasekit consumer

`hello` is a minimal CLI wired to every goreleasekit package. It uses only the
standard `flag` package.

```sh
go run ./examples/hello version             # build metadata
go run ./examples/hello update -check       # is a newer stable release available?
go run ./examples/hello update              # update to the latest stable release
go run ./examples/hello update -version v1.2.0-rc.1   # exact version
go run ./examples/hello install -dir ~/bin  # copy itself into a bin directory
```

Files to copy into a consumer repository:

| File | Destination |
| --- | --- |
| [`main.go`](main.go) | your CLI; adapt the `version`, `update` and `install` commands |
| [`.goreleaser.yaml`](.goreleaser.yaml) | `.goreleaser.yaml`; set `main: .` or `./cmd/NAME` |
| [`workflows/ci.yml`](workflows/ci.yml) | `.github/workflows/ci.yml` |
| [`workflows/release.yml`](workflows/release.yml) | `.github/workflows/release.yml` |

`HELLO_RELEASES_BASE_URL` replaces `https://github.com`.

`update -check` reports `update check skipped: not a release build` when
`buildinfo.IsRelease()` is false: builds made with `go build` or `go run` and
GoReleaser snapshot builds were never published, so announcing a newer release
for them would be wrong. The same guard belongs in any CLI that prints update
notices.

`internal/contract/example_test.go` builds this program, publishes releases on
a fake GitHub, and checks that the running binary updates itself: stable
update, no-op, explicit prerelease, explicit downgrade, then install. It also
checks that local and snapshot builds skip the check without contacting the
server.
