# Contributing to Pail

The canonical source is on Forgejo: branch, commit and push to `ssh://git@ssh.via.moe/dejavu/Pail.git`. `github.com/DejavuMoe/Pail` is a read-only mirror that runs Actions, publishes releases and tracks issues; never commit, merge or push there.

## Prerequisites

- Go 1.27.5 (`mise.toml` pins Go and Node.js; run `mise trust` and `mise install go node`, then prefix with `mise exec --` if mise is not activated).
- Node.js 26.15.0 is used only by CI scripts. Building and testing the application needs only Go.
- No cgo and no C compiler, except for race tests (`go test -race ./...`).

## Build

```sh
go build -trimpath -ldflags "-s -w" -o build/ ./cmd/pail-desktop ./cmd/pail
```

To run the desktop app in local demo mode (in-memory S3 server, nothing leaves the machine):

```sh
go run -tags pail_demo ./cmd/pail-desktop --demo
```

To profile the desktop app, build with `-tags pail_pprof` and pass `--pprof 127.0.0.1:6060`.

## Before you push

These are the local gates behind CI; all of them must pass:

```sh
gofmt -l .          # must print nothing
go vet ./...
go vet -tags pail_demo,pail_pprof ./cmd/pail-desktop
go test ./...
go test ./tools/site/
node --test scripts/*.test.mjs
```

CI also runs `staticcheck`, `govulncheck`, `actionlint`, the site publish test, the race shards and the MinIO integration.

MinIO integration (Linux + Docker): `bash scripts/integration-minio.sh` (or `./scripts/test-integration.ps1` on Windows with WSL). External S3 endpoint: `./scripts/test-external.ps1` using `PAIL_EXT_*` env vars (writes only under `pail-e2e/<run>/` and cleans up).

## Release packaging

```sh
go run ./tools/release -version X.Y.Z
go run ./tools/verify-release -dir build/release/X.Y.Z -version X.Y.Z
```

The Windows installers need NSIS (`makensis` on the `PATH`, or its path in `PAIL_MAKENSIS`) and the RPM packages need `rpmbuild` (or `PAIL_RPMBUILD`); a build without them skips those files, and `-require-installers` makes that an error. The macOS disk images are made on a Mac from the archives with `scripts/make-dmg.sh`, which the release workflow does.

After changing `assets/brand/pail-icon.svg`, regenerate icons with `go run ./tools/genicons`.

Publish a tag only on a `master` commit whose GitHub Actions run passed every required job; the push mirror carries the tag to GitHub, where the release workflow builds and publishes the files.

## Website & documentation

```sh
go run ./tools/site -out build/site -version X.Y.Z
```

`README.md`, `docs/cli.md`, `CHANGELOG.md`, and `docs/guide/*.md` each have a Chinese counterpart (`*.zh-CN.md`) updated in the same commit with matching headings; `go test ./tools/site/` enforces copy, link, and heading rules.
