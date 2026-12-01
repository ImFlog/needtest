# affected

Proof of concept: given a Git diff, list the test functions that cover the
changed code, and run only those. Works on Go and Python.

It parses the code with tree-sitter, compares each function's syntax tree
between the base commit and the working tree, and walks a reference graph
from the changed functions back to the tests. The design, its limits and the
decisions behind it are in [PLAN.md](PLAN.md).

## Usage

```sh
go build -o bin/affected ./cmd/affected

bin/affected --base main                 # list the affected tests
bin/affected --base main --format json   # same, for scripts
bin/affected --base main --format cmd    # the commands that run them
bin/affected run --base main -v          # run them
```

Building needs a C compiler (tree-sitter is used through cgo).

## What gets selected

| Change | Tests selected |
| --- | --- |
| A function, type, constant or import | The tests that reach it, directly or through other functions |
| A comment, formatting, a `*.md` file | None |
| `go.mod`, `go.sum`, `pyproject.toml`, `conftest.py`, `requirements*.txt`, ... | Every test of that project |
| Any other file (data, templates) | The tests that reach a source file mentioning its name; every test of the project if no source file mentions it |

## Scenarios

`examples/go-shop` and `examples/py-shop` hold the same six functions and six
tests. Ten branches each make one small change; `scenarios/scenarios.json`
lists the tests each branch must select.

```sh
python3 -m venv .venv && .venv/bin/pip install pytest
scenarios/make-branches.sh   # create the mr/* branches from main
scenarios/verify.sh          # select, run, and compare with the expectation
```

Result on 2026-12-01 (selected and executed are counted independently:
selected comes from `affected`, executed from the test runners' output):

```
SCENARIO        LANG    SELECTED  EXECUTED  RESULT
mr/leaf         go      1 of 6    1 of 6    ok
mr/leaf         python  1 of 6    1 of 6    ok
mr/transitive   go      3 of 6    3 of 6    ok
mr/transitive   python  3 of 6    3 of 6    ok
mr/shared       go      2 of 6    2 of 6    ok
mr/shared       python  2 of 6    2 of 6    ok
mr/test-only    go      1 of 6    1 of 6    ok
mr/test-only    python  1 of 6    1 of 6    ok
mr/new-code     go      1 of 7    1 of 7    ok
mr/new-code     python  1 of 7    1 of 7    ok
mr/comment      go      0 of 6    0 of 6    ok
mr/comment      python  0 of 6    0 of 6    ok
mr/docs         go      0 of 6    0 of 6    ok
mr/docs         python  0 of 6    0 of 6    ok
mr/deps         go      6 of 6    6 of 6    ok
mr/deps         python  0 of 6    0 of 6    ok
mr/mixed        go      1 of 6    1 of 6    ok
mr/mixed        python  3 of 6    3 of 6    ok
mr/data-file    go      1 of 6    1 of 6    ok
mr/data-file    python  1 of 6    1 of 6    ok
all scenarios pass
```

On pull requests, `.github/workflows/affected.yml` builds the tool, prints
the selection in the job summary and runs only the selected tests.
