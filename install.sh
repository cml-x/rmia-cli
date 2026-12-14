#!/bin/sh
# Installs rmia and sets the region it talks to.
#
#   curl -sfL https://github.com/cml-x/rmia-cli/releases/latest/download/install.sh | sh
#   curl -sfL .../install.sh | sh -s -- --region eu
#
# Options:
#   --region <name>     region of the platform, https://<name>.platform.rmia.io
#                       (default https://platform.rmia.io)
#   --version <tag>     version to install, such as v0.3.0 (default the latest)
#   --dir <folder>      where to place rmia (default /usr/local/bin; on Windows
#                       %LOCALAPPDATA%\Programs\rmia, added to the PATH of the user)
#
# On Windows, it runs in Git Bash; install.ps1 does the same from PowerShell.
#
# The archive is checked against the checksums of the release before it is installed. Then
# rmia config init asks the platform of the region, at <platform>/api/cli, where to sign in and
# where its API is, and writes it in ~/.rmia/config.json; running the script again keeps the
# organization and the business unit of that region.
set -eu

repo="cml-x/rmia-cli"
dest="${RMIA_INSTALL_DIR:-}"
version="${RMIA_VERSION:-}"
region=""

while [ $# -gt 0 ]; do
  case "$1" in
    --region) region="${2:?--region needs a value}"; shift 2 ;;
    --region=*) region="${1#*=}"; shift ;;
    --version) version="${2:?--version needs a value}"; shift 2 ;;
    --version=*) version="${1#*=}"; shift ;;
    --dir) dest="${2:?--dir needs a value}"; shift 2 ;;
    --dir=*) dest="${1#*=}"; shift ;;
    -h|--help) echo "usage: install.sh [--region <name>] [--version <tag>] [--dir <folder>]"; exit 0 ;;
    *) echo "rmia: unknown option $1" >&2; exit 2 ;;
  esac
done

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$os" in
  linux|darwin) ext=tar.gz; binary=rmia; default_dest=/usr/local/bin ;;
  mingw*|msys*|cygwin*)
    os=windows; ext=zip; binary=rmia.exe
    default_dest=$(cygpath -u "${LOCALAPPDATA:?LOCALAPPDATA is not set}\\Programs\\rmia") ;;
  *) echo "rmia: no build for $os" >&2; exit 1 ;;
esac
dest="${dest:-$default_dest}"
case "$(uname -m)" in
  x86_64|amd64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  *) echo "rmia: no build for $(uname -m)" >&2; exit 1 ;;
esac

if [ -n "$version" ]; then
  base="https://github.com/$repo/releases/download/$version"
else
  base="https://github.com/$repo/releases/latest/download"
fi
archive="rmia_${os}_${arch}.${ext}"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
curl -sfL "$base/$archive" -o "$tmp/$archive" || { echo "rmia: $base/$archive cannot be downloaded" >&2; exit 1; }
curl -sfL "$base/checksums.txt" -o "$tmp/checksums.txt" || { echo "rmia: the checksums cannot be downloaded" >&2; exit 1; }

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

if [ "$os" = windows ]; then
  if command -v unzip >/dev/null; then
    unzip -oq "$tmp/$archive" "$binary" -d "$tmp"
  else
    powershell.exe -NoProfile -Command "Expand-Archive -Force '$(cygpath -w "$tmp/$archive")' '$(cygpath -w "$tmp")'"
  fi
  mkdir -p "$dest"
  cp "$tmp/$binary" "$dest/$binary"
  # The PATH of the user, so that PowerShell, cmd and the next Git Bash find it.
  folder=$(cygpath -w "$dest")
  powershell.exe -NoProfile -Command "\$p = [Environment]::GetEnvironmentVariable('Path', 'User'); if (-not ((\$p -split ';') -contains '$folder')) { [Environment]::SetEnvironmentVariable('Path', ((@(\$p, '$folder') | Where-Object { \$_ }) -join ';'), 'User') }"
else
  tar -xzf "$tmp/$archive" -C "$tmp" "$binary"
  if [ -w "$dest" ] || { [ ! -e "$dest" ] && mkdir -p "$dest" 2>/dev/null; }; then
    install -m 0755 "$tmp/$binary" "$dest/$binary"
  else
    sudo install -m 0755 "$tmp/$binary" "$dest/$binary"
  fi
fi
echo "rmia $("$dest/$binary" version) installed in $dest"

# As the user who runs the script, not as root: the file belongs in their own ~/.rmia.
set -- config init
[ -n "$region" ] && set -- "$@" --region "$region"
"$dest/$binary" "$@"
case ":$PATH:" in *":$dest:"*) ;; *) echo "Open a new terminal to have rmia in the PATH." ;; esac
