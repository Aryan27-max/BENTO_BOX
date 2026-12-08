#!/bin/sh
#
# Bento Box installer for macOS and Linux:
#
#   curl -fsSL https://raw.githubusercontent.com/Aryan27-max/BENTO_BOX/main/scripts/install.sh | sh
#
# Downloads the Bento built for this machine from the latest GitHub release,
# checks it against the release's SHA-256 checksums, puts it in ~/.bento/bin
# and starts it in this terminal. Options after `sh -s --` go to Bento:
#
#   curl -fsSL .../install.sh | sh -s -- --profile web --dry-run
#
# Environment:
#   BENTO_VERSION       install this release (for example 0.2.1), not the latest
#   BENTO_INSTALL_DIR   where to put bento (default: ~/.bento/bin)
#   BENTO_NO_RUN=1      install only; do not start Bento
#   BENTO_DOWNLOAD_URL  download from this base URL instead (mirrors, tests)

set -eu

repository="Aryan27-max/BENTO_BOX"

say() { printf '%s\n' "$*" >&2; }
fail() {
    say "bento install: $*"
    exit 1
}

case "$(uname -s)" in
    Darwin)
        # One universal binary runs on Apple silicon and Intel Macs alike.
        os=darwin archive=bento-macos.zip
        ;;
    Linux)
        case "$(uname -m)" in
            x86_64 | amd64) arch=amd64 ;;
            arm64 | aarch64) arch=arm64 ;;
            *) fail "there is no Bento build for $(uname -m) processors" ;;
        esac
        os=linux archive="bento-linux-$arch.tar.gz"
        for tool in tar gzip; do
            command -v "$tool" >/dev/null 2>&1 || fail "$tool is needed to unpack Bento; install it with your package manager"
        done
        ;;
    *) fail "this installer is for macOS and Linux. On Windows, run this in PowerShell:
  irm https://raw.githubusercontent.com/$repository/main/scripts/install.ps1 | iex" ;;
esac

version="${BENTO_VERSION:-}"
version="${version#v}"
if [ -n "${BENTO_DOWNLOAD_URL:-}" ]; then
    base="${BENTO_DOWNLOAD_URL%/}"
elif [ -n "$version" ]; then
    base="https://github.com/$repository/releases/download/v$version"
else
    base="https://github.com/$repository/releases/latest/download"
fi

if command -v curl >/dev/null 2>&1; then
    fetch() { curl -fsSL --retry 3 -o "$2" "$1"; }
elif command -v wget >/dev/null 2>&1; then
    fetch() { wget -q -O "$2" "$1"; }
else
    fail "curl or wget is needed to download Bento"
fi

if command -v sha256sum >/dev/null 2>&1; then
    sha256() { sha256sum "$1" | { read -r sum _ && printf '%s\n' "$sum"; }; }
elif command -v shasum >/dev/null 2>&1; then
    sha256() { shasum -a 256 "$1" | { read -r sum _ && printf '%s\n' "$sum"; }; }
else
    fail "sha256sum or shasum is needed to check the download"
fi

work="$(mktemp -d 2>/dev/null || mktemp -d -t bento)"
trap 'rm -rf "$work"' EXIT
trap 'exit 130' INT TERM

say "Downloading $archive from $base"
fetch "$base/$archive" "$work/$archive" || fail "could not download $base/$archive"
fetch "$base/checksums.txt" "$work/checksums.txt" || fail "could not download $base/checksums.txt"

expected=""
while read -r sum name; do
    if [ "$name" = "$archive" ] || [ "$name" = "*$archive" ]; then
        expected="$sum"
        break
    fi
done <"$work/checksums.txt"
[ -n "$expected" ] || fail "checksums.txt lists no checksum for $archive"
actual="$(sha256 "$work/$archive")"
[ "$expected" = "$actual" ] || fail "checksum mismatch for $archive: expected $expected, got $actual"

if [ "$os" = darwin ]; then
    ditto -x -k "$work/$archive" "$work"
else
    tar -xzf "$work/$archive" -C "$work" bento
fi
[ -f "$work/bento" ] || fail "$archive does not contain bento"

dir="${BENTO_INSTALL_DIR:-$HOME/.bento/bin}"
mkdir -p "$dir"
mv -f "$work/bento" "$dir/bento"
chmod 755 "$dir/bento"
installed="$("$dir/bento" --version)" || fail "the downloaded Bento does not run on this machine"
say "Installed $installed to $dir/bento"

if [ "${BENTO_NO_RUN:-}" = 1 ]; then
    say "Start it with: $dir/bento"
    exit 0
fi

rm -rf "$work"
trap - EXIT INT TERM

# Piped into sh, this script reads its standard input from the download, not
# from the keyboard. Bento asks questions, so it gets the terminal instead.
if [ ! -t 0 ] && (: </dev/tty) 2>/dev/null; then
    exec "$dir/bento" "$@" </dev/tty
fi
exec "$dir/bento" "$@"
