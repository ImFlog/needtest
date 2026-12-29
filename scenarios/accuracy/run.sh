#!/usr/bin/env bash
# Measures the tests that `affected` misses on real projects, in a container
# without network: it runs their code. Usage: run.sh OUT_DIR [PROJECT...]
# ARGS=--recorded run.sh OUT_DIR flask httpx click: with a recording.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
out=$1; shift
[ $# -gt 0 ] || set -- fzf gin cobra click flask httpx ripgrep fd just
mkdir -p "$out"
image=${IMAGE:-affected-accuracy}
docker build -q -t "$image" -f scenarios/accuracy/Dockerfile . >/dev/null
one() {
  local venv=/venv id
  case $1 in click | flask | httpx) venv=/venv-$1 ;; esac
  id=$(docker create --network none --cpus 2 -e JOBS=2 -e "PATH=$venv/bin:/root/.cargo/bin:/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin" "$image" "$venv/bin/python" \
    /src/scenarios/accuracy/accuracy.py "/p/$1" --affected affected --out /out.json ${ARGS:-})
  docker start -a "$id" >"$out/$1.log" 2>&1 || echo "$1 failed, see $out/$1.log" >&2
  docker cp -q "$id:/out.json" "$out/$1.json" || true
  docker rm "$id" >/dev/null
}
export -f one; export out image
printf '%s\n' "$@" | xargs -P "${PARALLEL:-2}" -I{} bash -c 'one {}'
