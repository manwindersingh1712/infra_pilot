#!/usr/bin/env bash
# Install a pinned Railpack CLI, verified against the release's checksums.txt.
#
#   scripts/install-railpack.sh <version> <dest-dir> [<sha256>]
#   scripts/install-railpack.sh 0.46.2 "$HOME/bin"
#
# Downloads railpack-v<version>-<arch>-<triple>.tar.gz for this host from
# https://github.com/railwayapp/railpack/releases/download/v<version>/, checks
# its sha256 against that release's checksums.txt (aborts on a mismatch or a
# missing line) and installs <dest-dir>/railpack. Supported: macOS and Linux
# (musl build) on arm64 and x86_64.
#
# Optional <sha256>: a hash pinned by the caller (the worker Dockerfile pins one
# per arch). The asset must then match it AND checksums.txt, so a replaced
# release fails even if its checksums.txt was replaced too.
# Optional env RAILPACK_TARGET_ARCH (amd64|arm64|x86_64|aarch64) overrides
# `uname -m`; the Dockerfile passes TARGETARCH, the same source as mise. An operator tool (and the worker image
# build): Go code never runs it. Works on macOS (no `timeout`, no `sha256sum`).
set -euo pipefail

die() { echo "install-railpack: $*" >&2; exit 1; }

[[ $# -eq 2 || $# -eq 3 ]] || die "usage: $0 <version> <dest-dir> [<sha256>]   (e.g. $0 0.46.2 \"\$HOME/bin\")"
version=$1
dest=$2
pinned=${3:-}
[[ -z $pinned || $pinned =~ ^[0-9a-f]{64}$ ]] || die "sha256 must be 64 lowercase hex digits, got '$pinned'"
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "version must look like 0.46.2, got '$version'"
[[ -n $dest ]] || die "dest-dir is empty"

case "$(uname -s)" in
  Darwin) triple=apple-darwin ;;
  Linux) triple=unknown-linux-musl ;;
  *) die "unsupported OS: $(uname -s)" ;;
esac
machine=${RAILPACK_TARGET_ARCH:-$(uname -m)}
case "$machine" in
  arm64 | aarch64) arch=arm64 ;;
  x86_64 | amd64) arch=x86_64 ;;
  *) die "unsupported architecture: $machine" ;;
esac

if command -v shasum >/dev/null 2>&1; then
  sha256() { shasum -a 256 "$1" | awk '{print $1}'; }
elif command -v sha256sum >/dev/null 2>&1; then
  sha256() { sha256sum "$1" | awk '{print $1}'; }
else
  die "need shasum or sha256sum"
fi

asset="railpack-v${version}-${arch}-${triple}.tar.gz"
base="https://github.com/railwayapp/railpack/releases/download/v${version}"

tmp=$(mktemp -d "${TMPDIR:-/tmp}/install-railpack.XXXXXX")
trap 'rm -rf "$tmp"' EXIT

fetch() { # url out
  curl --fail --silent --show-error --location --proto '=https' --tlsv1.2 \
    --connect-timeout 20 --max-time 300 --retry 2 -o "$2" "$1"
}

echo "install-railpack: downloading $asset" >&2
fetch "$base/checksums.txt" "$tmp/checksums.txt"
fetch "$base/$asset" "$tmp/$asset"

# Exactly one line "<64 hex>  <asset>" (an optional leading ./ or * is tolerated).
want=$(awk -v a="$asset" '$2 == a || $2 == "./" a || $2 == "*" a { print $1 }' "$tmp/checksums.txt")
[[ -n $want ]] || die "checksums.txt has no line for $asset"
[[ $(printf '%s\n' "$want" | wc -l) -eq 1 ]] || die "checksums.txt has more than one line for $asset"
[[ $want =~ ^[0-9a-f]{64}$ ]] || die "checksums.txt entry for $asset is not a sha256"
got=$(sha256 "$tmp/$asset")
[[ $got == "$want" ]] || die "sha256 mismatch for $asset: got $got, want $want"
[[ -z $pinned || $got == "$pinned" ]] || die "sha256 mismatch for $asset: got $got, pinned $pinned"
echo "install-railpack: sha256 ok ($got)" >&2

mkdir -p "$tmp/x"
tar -xzf "$tmp/$asset" -C "$tmp/x" railpack
[[ -f $tmp/x/railpack && ! -L $tmp/x/railpack ]] || die "$asset has no regular file 'railpack'"

mkdir -p "$dest"
install -m 0755 "$tmp/x/railpack" "$dest/railpack.new"
mv -f "$dest/railpack.new" "$dest/railpack"
if [[ -z ${RAILPACK_TARGET_ARCH:-} ]]; then
  echo "install-railpack: installed $dest/railpack ($("$dest/railpack" --version))" >&2
else # a cross-arch binary may not run on the build host
  echo "install-railpack: installed $dest/railpack ($arch-$triple)" >&2
fi
