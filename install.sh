#!/bin/sh
# Install the WazzAPI CLI from a GitHub release.
#
#   curl -fsSL https://raw.githubusercontent.com/wazzapihq/wazzapi-cli/main/install.sh | sh
#
# Environment:
#   WAZZAPI_VERSION      release to install, for example v0.1.0 (default: latest)
#   WAZZAPI_INSTALL_DIR  target directory (default: /usr/local/bin if writable, else ~/.local/bin)
#
# The script verifies the archive against the release checksums.txt.
set -eu

repo="wazzapihq/wazzapi-cli"

fail() {
	echo "wazzapi install: $*" >&2
	exit 1
}

need() {
	command -v "$1" >/dev/null 2>&1 || fail "$1 is required"
}

need curl
need tar
need uname

case "$(uname -s)" in
Linux) os=linux ;;
Darwin) os=darwin ;;
*) fail "unsupported OS $(uname -s); download a release from https://github.com/$repo/releases" ;;
esac

case "$(uname -m)" in
x86_64 | amd64) arch=amd64 ;;
arm64 | aarch64) arch=arm64 ;;
*) fail "unsupported architecture $(uname -m)" ;;
esac

version="${WAZZAPI_VERSION:-}"
if [ -z "$version" ]; then
	version="$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$repo/releases/latest")"
	version="${version##*/}"
fi
case "$version" in
v*) ;;
*) fail "could not find the latest release; set WAZZAPI_VERSION, for example WAZZAPI_VERSION=v0.1.0" ;;
esac

archive="wazzapi_${version#v}_${os}_${arch}.tar.gz"
base="https://github.com/$repo/releases/download/$version"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

echo "Downloading wazzapi $version for $os/$arch..."
curl -fsSL "$base/$archive" -o "$tmp/$archive" || fail "download failed: $base/$archive"
curl -fsSL "$base/checksums.txt" -o "$tmp/checksums.txt" || fail "download failed: $base/checksums.txt"

expected="$(grep " $archive\$" "$tmp/checksums.txt" | cut -d ' ' -f 1)"
[ -n "$expected" ] || fail "$archive is not in checksums.txt"
if command -v sha256sum >/dev/null 2>&1; then
	actual="$(sha256sum "$tmp/$archive" | cut -d ' ' -f 1)"
else
	actual="$(shasum -a 256 "$tmp/$archive" | cut -d ' ' -f 1)"
fi
[ "$expected" = "$actual" ] || fail "checksum mismatch for $archive"

tar -xzf "$tmp/$archive" -C "$tmp" wazzapi

dir="${WAZZAPI_INSTALL_DIR:-}"
if [ -z "$dir" ]; then
	if [ -w /usr/local/bin ]; then
		dir=/usr/local/bin
	else
		dir="$HOME/.local/bin"
	fi
fi
mkdir -p "$dir"
install -m 0755 "$tmp/wazzapi" "$dir/wazzapi" 2>/dev/null || {
	cp "$tmp/wazzapi" "$dir/wazzapi"
	chmod 0755 "$dir/wazzapi"
}

echo "Installed $("$dir/wazzapi" --version) to $dir/wazzapi"
case ":$PATH:" in
*":$dir:"*) ;;
*) echo "Add $dir to your PATH, for example: export PATH=\"$dir:\$PATH\"" ;;
esac
