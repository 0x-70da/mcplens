#!/bin/sh
# mcplens installer: curl -fsSL https://raw.githubusercontent.com/0x-70da/mcplens/main/install.sh | sh
# Env: MCPLENS_VERSION=v1.0.0 (default latest), MCPLENS_INSTALL_DIR=~/.local/bin
set -eu
REPO="0x-70da/mcplens"
VERSION="${MCPLENS_VERSION:-latest}"
INSTALL_DIR="${MCPLENS_INSTALL_DIR:-$HOME/.local/bin}"

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$os" in
  linux|darwin) ;;
  *) echo "unsupported OS: $os (use install.ps1 on Windows)" >&2; exit 1 ;;
esac
arch=$(uname -m)
case "$arch" in
  x86_64|amd64) arch=amd64 ;;
  arm64|aarch64) arch=arm64 ;;
  *) echo "unsupported arch: $arch" >&2; exit 1 ;;
esac

if [ "$VERSION" = "latest" ]; then
  VERSION=$(curl -fsSL "https://api.github.com/repos/$REPO/releases/latest" \
    | sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -1)
fi
num=${VERSION#v}
archive="mcplens_${num}_${os}_${arch}.tar.gz"
base="https://github.com/$REPO/releases/download/$VERSION"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
echo "downloading mcplens $VERSION ($os/$arch)..."
curl -fsSL "$base/$archive" -o "$tmp/$archive"
curl -fsSL "$base/checksums.txt" -o "$tmp/checksums.txt"
(cd "$tmp" && grep " $archive\$" checksums.txt | sha256sum -c - >/dev/null 2>&1 \
  || grep " $archive\$" checksums.txt | shasum -a 256 -c -)
tar -xzf "$tmp/$archive" -C "$tmp"
mkdir -p "$INSTALL_DIR"
install -m 0755 "$tmp/mcplens" "$INSTALL_DIR/mcplens"
echo "installed: $INSTALL_DIR/mcplens ($("$INSTALL_DIR/mcplens" --version))"
case ":$PATH:" in
  *":$INSTALL_DIR:"*) ;;
  *) echo "note: add $INSTALL_DIR to your PATH" ;;
esac
echo "next: mcplens up"
