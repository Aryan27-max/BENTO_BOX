#!/usr/bin/env bash
#
# Cross-compile every release binary and package it the way the release
# publishes it. Requires Go; produces artefacts that require nothing at all.
#
# Usage: ./scripts/build-release.sh [version]
#
# dist/ ends up holding bento-darwin-<arch>.zip, bento-linux-<arch>.tar.gz,
# bento-windows-<arch>.exe and checksums.txt. The archives keep the binary
# executable, which a lone downloaded file does not: see scripts/package.

set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."

VERSION="${1:-dev}"
MODULE="github.com/Aryan27-max/bento-box"
LDFLAGS="-s -w -X ${MODULE}/internal/cli.Version=${VERSION}"

rm -rf dist
mkdir -p dist
build_dir="$(mktemp -d)"
trap 'rm -rf "$build_dir"' EXIT

# CGO_ENABLED=0 is what makes the output a static binary with no libc
# dependency, which is the whole promise of the release artefacts.
export CGO_ENABLED=0

build() {
    local goos="$1" goarch="$2" name="bento"
    if [ "$goos" = windows ]; then
        name="bento.exe"
    fi
    local output="$build_dir/${goos}-${goarch}/${name}"

    printf '  building %-32s' "${goos}/${goarch}"
    GOOS="$goos" GOARCH="$goarch" go build -trimpath -ldflags "$LDFLAGS" -o "$output" ./cmd/bento
    printf 'ok  (%s)\n' "$(du -h "$output" | cut -f1)"
}

echo "Building Bento Box ${VERSION}"
build windows amd64
build windows arm64
build linux   amd64
build linux   arm64
build darwin  amd64
build darwin  arm64

echo
echo "Packaging"
go run ./scripts/package "$build_dir" dist
ls -l dist

echo
echo "Checksums"
cat dist/checksums.txt
