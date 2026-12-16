# Install

trailvault is one static binary with no runtime dependencies. The SQLite it
uses is pure Go, so there's nothing to install alongside it. The git sync
backend needs `git` on your PATH; nothing else does.

## Prebuilt binaries

Each release has archives for Linux, macOS and Windows on amd64 and arm64,
plus `checksums.txt`. Download the one for your machine, check it, unpack it
and put `trailvault` (or `trailvault.exe`) somewhere on your PATH.

```
sha256sum -c checksums.txt --ignore-missing          # Linux
shasum -a 256 -c checksums.txt --ignore-missing      # macOS
Get-FileHash .\trailvault_<version>_windows_amd64.zip  # Windows: compare with checksums.txt
```

On macOS the binary isn't signed or notarized, so Gatekeeper may block the
first run. `xattr -d com.apple.quarantine ./trailvault` clears it.

## Scoop (Windows)

Every release has a Scoop manifest, `trailvault.json`, attached. There's no
bucket yet, so install straight from the manifest URL:

```
scoop install https://github.com/kundan121/trailvault/releases/download/<tag>/trailvault.json
```

## Homebrew

Not yet. A tap may come later.

## From source

With Go 1.23 or newer:

```
go install github.com/kundan121/trailvault/cmd/trailvault@latest
```

## Making a release (maintainers)

Releases are built by GoReleaser from `.goreleaser.yaml`. Before tagging,
check the config and build everything locally, in Docker:

```
docker run --rm -v "$PWD":/src -w /src --entrypoint sh goreleaser/goreleaser:v2.20.6 \
  -c 'git config --global --add safe.directory /src && goreleaser check && goreleaser release --snapshot --clean'
```

Pushing a `v*` tag runs `.github/workflows/release.yml`, which runs the tests
and creates a **draft** GitHub release with the archives, checksums and the
Scoop manifest. A tag with a suffix like `v0.1.0-rc1` is marked as a
pre-release. Nothing is public until the draft is published.
