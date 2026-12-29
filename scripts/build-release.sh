#!/usr/bin/env bash
# Builds one release archive: scripts/build-release.sh <os> <arch> <version>
# os is linux or darwin, arch is amd64 or arm64. The archive goes to $DIST
# (default: dist). tree-sitter needs cgo, so the C compiler must target os/arch:
# Linux builds are native, unless CC names a cross compiler.
set -euo pipefail

name=needtest

if [[ $# -ne 3 ]]; then
  echo "usage: $0 <linux|darwin> <amd64|arm64> <version>" >&2
  exit 2
fi
os=$1 arch=$2 version=$3

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
dist=${DIST:-$root/dist}
mkdir -p "$dist"
dist=$(cd "$dist" && pwd)
cd "$root"

ldflags="-s -w -X main.version=$version"
tags=""
case "$os/$arch" in
  linux/amd64 | linux/arm64)
    # Static, to run on any distribution, Alpine included. The tags keep out the
    # parts of glibc that load shared libraries at run time.
    ldflags="$ldflags -linkmode external -extldflags -static"
    tags="osusergo,netgo"
    ;;
  darwin/amd64) export CC="${CC:-clang -arch x86_64}" ;;
  darwin/arm64) export CC="${CC:-clang -arch arm64}" ;;
  *)
    echo "$0: unsupported target $os/$arch" >&2
    exit 2
    ;;
esac

# The binary stays here, apart from the other targets.
stage="$dist/stage/${os}_${arch}"
mkdir -p "$stage"

GOOS=$os GOARCH=$arch CGO_ENABLED=1 \
  go build -trimpath -tags "$tags" -ldflags "$ldflags" -o "$stage/$name" "./cmd/$name"

files=(README.md)
if [[ -f LICENSE ]]; then files+=(LICENSE); fi

archive="$dist/${name}_${os}_${arch}.tar.gz"
# COPYFILE_DISABLE: macOS tar would add its ._ files.
COPYFILE_DISABLE=1 tar -czf "$archive" -C "$stage" "$name" -C "$root" "${files[@]}"
echo "$archive"
