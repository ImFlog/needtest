#!/usr/bin/env bash
# Downloads a release, verifies its checksum and puts the binary on PATH.
#
# Environment:
#   INSTALL_REPOSITORY  owner/name of the repository that has the releases
#   INSTALL_VERSION     tag such as v0.1.0, or latest (default)
#   INSTALL_DIR         where to put the binary (default: a new temporary folder)
#   INSTALL_BASE_URL    folder holding the archives and checksums.txt, instead of
#                       the GitHub release, for example file:///tmp/dist
#   GH_TOKEN            to download with gh, needed by a private repository
#   RUNNER_OS, RUNNER_ARCH  set by GitHub Actions; uname is used otherwise
set -euo pipefail

name=affected

die() {
  echo "$name install: $*" >&2
  exit 1
}

runner_os=${RUNNER_OS:-$(uname -s)}
runner_arch=${RUNNER_ARCH:-$(uname -m)}
case "$runner_os" in
  Linux) os=linux ;;
  macOS | Darwin) os=darwin ;;
  *) die "unsupported operating system $runner_os: only Linux and macOS have a release" ;;
esac
case "$runner_arch" in
  X64 | x86_64 | amd64) arch=amd64 ;;
  ARM64 | arm64 | aarch64) arch=arm64 ;;
  *) die "unsupported architecture $runner_arch: only amd64 and arm64 have a release" ;;
esac

version=${INSTALL_VERSION:-latest}
archive="${name}_${os}_${arch}.tar.gz"
# Left in the temporary folder, which the runner empties.
tmp=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/$name.XXXXXX")

fetch() {
  curl -fsSL --retry 3 -o "$tmp/$1" "$base/$1" || die "cannot download $base/$1"
}

if [[ -z ${INSTALL_BASE_URL:-} && -n ${GH_TOKEN:-} ]] && command -v gh >/dev/null; then
  [[ -n ${INSTALL_REPOSITORY:-} ]] || die "INSTALL_REPOSITORY is not set"
  tag=()
  [[ $version == latest ]] || tag=("$version")
  # ${tag[@]+...}: bash 3.2, on macOS, rejects an empty array with set -u.
  gh release download ${tag[@]+"${tag[@]}"} --repo "$INSTALL_REPOSITORY" --dir "$tmp" \
    --pattern "$archive" --pattern checksums.txt ||
    die "cannot download the release $version of $INSTALL_REPOSITORY"
else
  base=${INSTALL_BASE_URL:-}
  if [[ -z $base ]]; then
    [[ -n ${INSTALL_REPOSITORY:-} ]] || die "INSTALL_REPOSITORY is not set"
    base="https://github.com/$INSTALL_REPOSITORY/releases"
    if [[ $version == latest ]]; then
      base="$base/latest/download"
    else
      base="$base/download/$version"
    fi
  fi
  fetch "$archive"
  fetch checksums.txt
fi

want=$(awk -v f="$archive" '$2 == f || $2 == "*" f { print $1 }' "$tmp/checksums.txt")
[[ -n $want ]] || die "checksums.txt has no line for $archive"
if command -v sha256sum >/dev/null; then
  got=$(sha256sum "$tmp/$archive")
else
  got=$(shasum -a 256 "$tmp/$archive")
fi
got=${got%% *}
[[ $got == "$want" ]] || die "checksum mismatch for $archive: expected $want, got $got"

dir=${INSTALL_DIR:-$tmp/bin}
mkdir -p "$dir"
dir=$(cd "$dir" && pwd)
tar -xzf "$tmp/$archive" -C "$dir" "$name"

if [[ -n ${GITHUB_PATH:-} ]]; then echo "$dir" >>"$GITHUB_PATH"; fi
if [[ -n ${GITHUB_OUTPUT:-} ]]; then echo "bin=$dir/$name" >>"$GITHUB_OUTPUT"; fi
"$dir/$name" --version
echo "installed in $dir"
