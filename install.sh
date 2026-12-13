#!/bin/sh
# Installs the latest rmia (or RMIA_VERSION, such as v0.1.0) in /usr/local/bin, after checking
# the archive against the checksums of the release.
set -eu

repo="cml-x/rmia-cli"
dest="${RMIA_INSTALL_DIR:-/usr/local/bin}"

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$os" in linux|darwin) ;; *) echo "rmia: no build for $os" >&2; exit 1 ;; esac
case "$(uname -m)" in
  x86_64|amd64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  *) echo "rmia: no build for $(uname -m)" >&2; exit 1 ;;
esac

if [ -n "${RMIA_VERSION:-}" ]; then
  base="https://github.com/$repo/releases/download/$RMIA_VERSION"
else
  base="https://github.com/$repo/releases/latest/download"
fi
archive="rmia_${os}_${arch}.tar.gz"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
curl -sfL "$base/$archive" -o "$tmp/$archive"
curl -sfL "$base/checksums.txt" -o "$tmp/checksums.txt"

want=$(awk -v f="$archive" '$2 == f {print $1}' "$tmp/checksums.txt")
if command -v sha256sum >/dev/null; then
  got=$(sha256sum "$tmp/$archive" | awk '{print $1}')
else
  got=$(shasum -a 256 "$tmp/$archive" | awk '{print $1}')
fi
if [ -z "$want" ] || [ "$want" != "$got" ]; then
  echo "rmia: the checksum of $archive does not match, nothing installed" >&2
  exit 1
fi

tar -xzf "$tmp/$archive" -C "$tmp" rmia
if [ -w "$dest" ]; then
  install -m 0755 "$tmp/rmia" "$dest/rmia"
else
  sudo install -m 0755 "$tmp/rmia" "$dest/rmia"
fi
echo "rmia $("$dest/rmia" version) installed in $dest"
