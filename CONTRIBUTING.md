# Contributing to Pail

Issues are tracked on GitHub; the GitHub repository is a read-only mirror of the main repository on Forgejo.

## Prerequisites

- Go 1.27.4 (`mise.toml` pins Go and Node.js; run `mise trust` and `mise install go node`, then prefix with `mise exec --` if mise is not activated).
- Node.js 26.13.1 is used only by CI scripts. Building and testing the application needs only Go.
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

## Release packaging

```sh
go run ./tools/release -version 0.8.0
go run ./tools/verify-release -dir build/release/0.8.0 -version 0.8.0
```

The Windows installers need NSIS (`makensis` on the `PATH`, or its path in `PAIL_MAKENSIS`) and the RPM packages need `rpmbuild` (or `PAIL_RPMBUILD`); a build without them skips those files, and `-require-installers` makes that an error. The macOS disk images are made on a Mac from the archives with `scripts/make-dmg.sh`, which the release workflow does.

After changing `assets/brand/pail-icon.svg`, regenerate icons with `go run ./tools/genicons`.

## Tests

```sh
gofmt -l .
go vet ./...
go test ./...
```

MinIO integration (Linux + Docker): `bash scripts/integration-minio.sh` (or `./scripts/test-integration.ps1` on Windows with WSL). External S3 endpoint: `./scripts/test-external.ps1` using `PAIL_EXT_*` env vars (writes only under `pail-e2e/<run>/` and cleans up).

## Website & documentation

```sh
go run ./tools/site -out build/site -version 0.8.0
```

`README.md`, `docs/cli.md`, `CHANGELOG.md`, and `docs/guide/*.md` each have a Chinese counterpart (`*.zh-CN.md`) updated in the same commit with matching headings; `go test ./tools/site/` enforces copy, link, and heading rules.
