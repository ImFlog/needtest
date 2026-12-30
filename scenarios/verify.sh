#!/usr/bin/env bash
# For every scenario branch: ask `needtest` which tests to run, run them,
# and check that both the selection and the tests that really executed are
# exactly the expected ones. Needs a clean working tree, go, cargo,
# python3 with pytest, and jq. With --recorded, records main first: the
# selection then uses the recording. With --nextest, rs-shop chooses
# cargo-nextest, which must be installed, to run the Rust tests.
set -uo pipefail
cd "$(git rev-parse --show-toplevel)"
[ -z "$(git status --porcelain)" ] || { echo "working tree is not clean" >&2; exit 2; }
[ -d .venv ] && . .venv/bin/activate

recorded= nextest=
for arg; do
  case $arg in
    --recorded) recorded=1 ;;
    --nextest) nextest=1 ;;
    *) echo "unknown option $arg: --recorded or --nextest" >&2; exit 2 ;;
  esac
done

start=$(git rev-parse --abbrev-ref HEAD)
git switch -q main
go build -o bin/needtest ./cmd/needtest || exit 2
static=--static
if [ -n "$recorded" ]; then
  static=
  bin/needtest collect --full || exit 2
fi
# Written only now: the check above and collect want a clean tree.
if [ -n "$nextest" ]; then
  config=examples/rs-shop/.config/nextest.toml
  trap 'rm -f "$config"; rmdir "${config%/*}"' EXIT
  mkdir -p "${config%/*}" && : >"$config" || exit 2
fi

fail=0
printf '%-15s %-7s %-9s %-9s %s\n' SCENARIO LANG SELECTED EXECUTED RESULT
for branch in $(jq -r 'keys_unsorted[]' scenarios/scenarios.json); do
  git switch -q "$branch" || { fail=1; continue; }
  json=$(bin/needtest --base main $static --format json)
  log=$(bin/needtest run --base main $static -v 2>&1); status=$?
  for lang in go python rust; do
    case $lang in
      go) root=examples/go-shop ;;
      python) root=examples/py-shop ;;
      rust) root=examples/rs-shop ;;
    esac
    expected=$(jq -r --arg b "$branch" --arg l $lang '.[$b][$l][]' scenarios/scenarios.json | sort)
    selected=$(jq -r --arg r $root '.projects[] | select(.root == $r) | .tests[].name' <<<"$json" | sed 's/.*:://' | sort)
    total=$(jq -r --arg r $root '.projects[] | select(.root == $r) | .total' <<<"$json")
    if [ $lang = go ]; then
      executed=$(grep -E '^=== RUN' <<<"$log" | awk '{print $3}' | sort)
    elif [ $lang = python ]; then
      executed=$(grep -oE '::[A-Za-z0-9_]+ (PASSED|FAILED)' <<<"$log" | sed -E 's/^::| (PASSED|FAILED)$//g' | sort)
    elif [ -n "$nextest" ]; then
      # "PASS [time] (1/8) id name"; a failed test comes again in the summary.
      executed=$(grep -E '^ *(PASS|FAIL) \[' <<<"$log" | awk '{print $(NF-1), $NF}' | sort -u | sed 's/.*[ :]//' | sort)
    else
      # libtest prints the module path of a test; keep the function name.
      executed=$(grep -E '^test [^ ]+ \.\.\. (ok|FAILED)' <<<"$log" | awk '{print $2}' | sed 's/.*:://' | sort)
    fi
    count() { [ -z "$1" ] && echo 0 || wc -l <<<"$1" | tr -d ' '; }
    result=ok
    [ "$selected" = "$expected" ] && [ "$executed" = "$expected" ] && [ $status -eq 0 ] || { result=FAIL; fail=1; }
    printf '%-15s %-7s %-9s %-9s %s\n' "$branch" $lang "$(count "$selected") of $total" "$(count "$executed") of $total" $result
    if [ $result = FAIL ]; then
      echo "  expected: $(tr '\n' ' ' <<<"$expected")"
      echo "  selected: $(tr '\n' ' ' <<<"$selected")"
      echo "  executed: $(tr '\n' ' ' <<<"$executed")"
    fi
  done
done
git switch -q "$start"
[ $fail -eq 0 ] && echo "all scenarios pass" || echo "some scenarios FAILED"
exit $fail
