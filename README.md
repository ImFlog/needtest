# needtest

Proof of concept: given a Git diff, list the test functions that cover the
changed code, and run only those. Works on Go, Python and Rust.

It parses the code with tree-sitter, compares each function's syntax tree
between the base commit and the working tree, and walks a reference graph
from the changed functions back to the tests. How it works, its limits and how to
add a language are in [docs/design.md](docs/design.md).

## Install

**Binary.** Each
[release](https://github.com/ImFlog/needtest/releases) has an archive for Linux
and macOS, on amd64 and arm64, and a `checksums.txt` file. The Linux binaries
are static. There is no Windows binary: nobody has tested `needtest` on Windows.

```sh
curl -fsSLO https://github.com/ImFlog/needtest/releases/latest/download/needtest_linux_amd64.tar.gz
tar -xzf needtest_linux_amd64.tar.gz needtest
sudo install needtest /usr/local/bin/
```

**GitHub Action.** It downloads a release, verifies its checksum and runs the
affected tests. It does not install Go, Python or Rust: set them up first.

```yaml
on: pull_request
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
        with:
          fetch-depth: 0 # the base branch is needed
      - uses: actions/setup-go@v7
        with:
          go-version-file: go.mod
      - uses: ImFlog/needtest@v0.1.0
```

On a pull request, the base is the target branch. On other events, set `base`.
The other inputs are in [action.yml](action.yml). Use `command: none` to only
install the binary.

**From source.** This needs a C compiler.

```sh
go install github.com/ImFlog/needtest/cmd/needtest@latest
```

**cargo-nextest.** `needtest run` uses it in a Rust workspace with a
`.config/nextest.toml`, and does not install it: wherever that file is, install
[cargo-nextest](https://nexte.st), on your machine, in the CI and before the
GitHub Action. See [docs/rust.md](docs/rust.md#cargo-nextest).

## Usage

```sh
go build -o bin/needtest ./cmd/needtest

bin/needtest --base main                 # list the affected tests
bin/needtest --base main --format json   # same, for scripts
bin/needtest --base main --format cmd    # the commands that run them
bin/needtest run --base main -v          # run them
bin/needtest run --base main -- -race    # run them, and give -race to the test runners
bin/needtest impact                      # how many tests each symbol would select
bin/needtest collect                     # Python, Rust: record which functions each test runs, see below
```

Building needs a C compiler (tree-sitter is used through cgo).

**Arguments for the test runners.** What follows `--` goes to every command that
runs the tests, in every language, as if typed after the command of the runner:
`go test`, pytest, `cargo test` or `cargo nextest run`. `--format cmd` and the
JSON show them. For Rust, a second `--` starts the arguments of the test binary:

```sh
bin/needtest run -- --features x -- --nocapture
```

- **The runners do not share their options.** One that refuses an argument
  fails, the others still run, and `needtest run` exits with 1.
- **An argument that chooses tests changes the selection**: the `-run` of Go
  replaces it, the `-k` of pytest narrows it, a test binary of Rust adds a name
  to those it got, and nextest adds the tests of a second `-E`. A command of
  Rust with no name and no filter, as when a rule selects every test, is instead
  narrowed to what such a name or `-E` matches.
- **An option that writes a file**, such as `-coverprofile` or `--junitxml`,
  may be given to several commands: the last one overwrites the others.
- **For Rust, your option replaces the one of needtest**, because cargo and
  nextest refuse an option given twice. With `cargo test`, `-q` and `-v` replace
  its `--quiet`, as does a `-q` after the second `--`, and `--no-fail-fast` is
  given once. With nextest, see
  [docs/rust.md](docs/rust.md#arguments-after---), also for what its
  documentation tests get.
- `collect` and `impact` take no such argument.

## What gets selected

| Change | Tests selected |
| --- | --- |
| A function, type, constant or import | The tests that reach it, directly or through other functions |
| A comment, formatting | None |
| `Cargo.toml`, `Cargo.lock`, `build.rs`, `go.mod`, `go.sum`, `pyproject.toml`, `requirements*.txt`, ... | Every test of that project, and of the projects that use it |
| `conftest.py`, `pytest.ini`, `tox.ini` | Every test of that project, not of those that use it |
| `go.work`, `go.work.sum` | Every test of the Go modules under its folder |
| Any other file (data, templates, docs, workflows) | The tests that reach code declaring it, or none |

Code declares a file with a string: its name (`"usage.md"`, `"docs/usage.md"`),
its folder (`"docs"`), a glob (`"docs/*.md"`), a path with a part filled in at
run time (`"docs/{name}.md"`), or a `//go:embed` pattern above a `var`. The
whole string must be the path: a comment, a docstring or a message that mentions
a file declares nothing, and neither does a shell command. A path built only of variables is not seen: name the file or its folder
in the test. A source file that a string names selects that code too.

In Rust, a test that runs a binary of the package (`CARGO_BIN_EXE_<name>`)
depends on everything its `main` reaches. The limits of each language are in
[docs/go.md](docs/go.md), [docs/python.md](docs/python.md) and
[docs/rust.md](docs/rust.md).

## Collect and run

Reading the code tells what a test could run, not what it runs. In a project
whose tests start its binary, or all go through the same core, nearly every change
selects nearly every test. A recording knows better: `collect` runs the tests and
keeps the functions that each one ran.

```sh
needtest collect            # record the commit checked out; the working tree must be clean
needtest                    # list the tests, with the recording made nearest to this commit
needtest run                # run them
needtest run --static       # leave the recording aside
needtest collect --full     # record everything again
```

- **`run` never collects.** Without a recording it selects from the code alone,
  and says so.
- **Only the first `collect` runs every test.** The next ones start from the
  nearest recording, and run again the tests that the changes since then can
  affect.
- **Recordings are in `.git/needtest/`**, the last ten, shared by the worktrees.
  `collect --out FILE` and `run --coverage FILE` use another place, for a CI.
- **An old recording selects no more than none.** A test that may no longer do
  what was recorded is selected as it would be without a recording.

Python and Rust projects are recorded, Go ones are selected from the code. There is
nothing to install in a Python project: it takes Python 3.12 or later, and pytest.
What is recorded, and the limits: [docs/python.md](docs/python.md#recording-the-tests),
[docs/rust.md](docs/rust.md#recording-the-tests). `needtest impact` tells whether a
project would gain from it: do most functions select most of the tests?

### When to collect

Nobody should wait for a recording: the CI makes them on `main`, everyone else
reads them.

| When | Who | Command |
| --- | --- | --- |
| Every push to `main` | CI | `needtest collect` |
| Once a week, at night | CI, on a schedule | `needtest collect --full` |
| Pull request | CI | `needtest run --base origin/main` |
| While coding | You | `needtest run`, with the recording of the CI |

- **Every push**, because a recording ages: the more commits since it was made,
  the more tests are selected from the code alone. It also keeps `collect`
  short, since only the tests affected by that push run again.
- **A full one now and then**, because a mistake lasts: `collect` keeps the
  recording of a test until a change it knows of can affect that test. A full
  one trusts nothing.
- **Never on a pull request**: its recording would serve nobody else, and take
  longer than the tests it saves.
- **`collect` is not a test run.** It succeeds even when tests fail. Selection
  can miss a test, so keep running the whole suite somewhere, each night for
  example.

This repository has too few such tests to gain from it: its own
[collect.yml](.github/workflows/collect.yml) is an example, with the automatic
triggers commented out. The part to copy, once `needtest` is installed:

```yaml
# collect.yml
on:
  push:
    branches: [main]
  schedule:
    - cron: "23 3 * * 1"
  workflow_dispatch:
concurrency: collect # one at a time: each starts from the previous
jobs:
  collect:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
        with:
          fetch-depth: 0 # the whole history, to find the nearest recording
      - run: rustup component add llvm-tools # Rust only; for Python, set up the environment of the tests
      - uses: actions/cache@v6
        with:
          path: .git/needtest
          key: needtest-v1-${{ github.run_id }}-${{ github.run_attempt }}
          restore-keys: needtest-v1-
      - run: needtest collect ${{ github.event_name != 'push' && '--full' || '' }}
      - uses: actions/upload-artifact@v7
        with:
          name: needtest-recording
          path: .git/needtest/${{ github.sha }}.json
          include-hidden-files: true

# On pull requests, after a checkout with fetch-depth: 0
      - uses: actions/cache/restore@v6
        with:
          path: .git/needtest
          key: needtest-v1-${{ github.run_id }}
          restore-keys: needtest-v1-
      - run: needtest run --base origin/${{ github.base_ref }}
```

`v1` stands for the version of `needtest`: change it with the tool, and the next
`collect` starts over. GitHub drops a cache that nobody read for 7 days: the next
`collect` is then a full one, and pull requests select from the code meanwhile.

On your machine, take the last recording of the CI:

```sh
git fetch
gh run download -n needtest-recording -D "$(git rev-parse --git-common-dir)/needtest"
```

`file exists` means that you have it already. A recording made on Linux serves on
macOS too: a function that it does not know is followed through the code.

Without a CI, run `needtest collect` on `main` after pulling.

## Does it miss tests?

Measured on 2026-12-29 on nine public projects. In each, 40 functions picked at random were
broken one at a time: the function fails as soon as it is called. The whole suite
then ran, and every test that failed should have been selected.

| Project | Language | Failing tests | Missed | Selected | Share of the suite |
| --- | --- | --- | --- | --- | --- |
| [fzf](https://github.com/junegunn/fzf) | Go | 53 | 0 | 20 of 201 | 10% |
| [gin](https://github.com/gin-gonic/gin) | Go | 1,535 | 0 | 125 of 669 | 19% |
| [cobra](https://github.com/spf13/cobra) | Go | 1,607 | 0 | 195 of 265 | 74% |
| [click](https://github.com/pallets/click) | Python | 2,532 | 4 | 409 of 421 | 97% |
| [flask](https://github.com/pallets/flask) | Python | 2,459 | 0 | 372 of 372 | 100% |
| [httpx](https://github.com/encode/httpx) | Python | 2,060 | 0 | 511 of 528 | 97% |
| [ripgrep](https://github.com/BurntSushi/ripgrep) | Rust | 4,269 | 0 | 466 of 1,286 | 36% |
| [fd](https://github.com/sharkdp/fd) | Rust | 1,866 | 0 | 111 of 268 | 41% |
| [just](https://github.com/casey/just) | Rust | 10,570 | 0 | 2,613 of 2,641 | 99% |

- **Selected** is the median over the changes that made a test fail.
- **A test that `needtest` does not see counts as missed.** The expected answer
  comes from the test runner alone.
- **The errors found this way were fixed**, on two earlier draws of functions.
  The table is a third draw. It found one more error, on fd (107 tests
  missed): the row is from after the fix, and a fourth draw on fd missed none of
  2,166.
- **The 4 tests missed on click** are one test, which runs Python code held in a
  string, in another process.
- **Not measured**: changes to types, constants and data files, changes of several
  functions, and the selection with a Rust recording.

**Safe is not always fast.** On flask, httpx, click and just, most changes select
nearly every test: their tests go through the same core, or run the binary, and
`needtest` selects every test that could reach the change. On the three Python
projects, about one change in seven selects less than a tenth of the suite, the
others save next to nothing. Run `needtest impact` on your project before adopting
it.

**A recording changes that.** The same measurement on the Python projects, after
`needtest collect`, on three draws of 40 functions:

| Project | Failing tests | Missed | Tests that fail, on average | Selected from the code | Selected with a recording |
| --- | --- | --- | --- | --- | --- |
| flask | 9,130 | 0 | 23% | 78% | 29% |
| httpx | 7,590 | 0 | 12% | 82% | 16% |
| click | 9,045 | 43 | 21% | 87% | 30% |

The 43 use a value that an earlier test computed: only the first one runs that code.
Each time, other tests that fail were selected. See
[Collect and run](#collect-and-run).

Selection can still miss a test: keep running the whole suite somewhere.

```sh
scenarios/accuracy/run.sh out          # all nine, in containers; needs Docker
scenarios/accuracy/run.sh out gin fd   # only these
ARGS=--recorded scenarios/accuracy/run.sh out flask httpx click   # with a recording
```

## Scenarios

`examples/go-shop`, `examples/py-shop` and `examples/rs-shop` hold the same six
functions and six tests, and `rs-shop` two more. Fourteen branches each make one
small change; `scenarios/scenarios.json`
lists the tests each branch must select, and
[examples/README.md](examples/README.md) tells what each one shows.

```sh
python3 -m venv .venv && .venv/bin/pip install pytest
scenarios/make-branches.sh   # create the mr/* branches from main
scenarios/verify.sh          # select, run, and compare with the expectation
scenarios/verify.sh --recorded   # the same, with a recording of main
scenarios/verify.sh --nextest    # the same, rs-shop with cargo-nextest (to install)
```

Result on 2026-12-29 (selected and executed are counted independently:
selected comes from `needtest`, executed from the test runners' output):

```
SCENARIO        LANG    SELECTED  EXECUTED  RESULT
mr/leaf         go      1 of 6    1 of 6    ok
mr/leaf         python  1 of 6    1 of 6    ok
mr/leaf         rust    1 of 8    1 of 8    ok
mr/transitive   go      3 of 6    3 of 6    ok
mr/transitive   python  3 of 6    3 of 6    ok
mr/transitive   rust    3 of 8    3 of 8    ok
mr/shared       go      2 of 6    2 of 6    ok
mr/shared       python  2 of 6    2 of 6    ok
mr/shared       rust    2 of 8    2 of 8    ok
mr/test-only    go      1 of 6    1 of 6    ok
mr/test-only    python  1 of 6    1 of 6    ok
mr/test-only    rust    1 of 8    1 of 8    ok
mr/new-code     go      1 of 7    1 of 7    ok
mr/new-code     python  1 of 7    1 of 7    ok
mr/new-code     rust    1 of 9    1 of 9    ok
mr/comment      go      0 of 6    0 of 6    ok
mr/comment      python  0 of 6    0 of 6    ok
mr/comment      rust    0 of 8    0 of 8    ok
mr/docs         go      0 of 6    0 of 6    ok
mr/docs         python  0 of 6    0 of 6    ok
mr/docs         rust    0 of 8    0 of 8    ok
mr/deps         go      6 of 6    6 of 6    ok
mr/deps         python  0 of 6    0 of 6    ok
mr/deps         rust    0 of 8    0 of 8    ok
mr/mixed        go      1 of 6    1 of 6    ok
mr/mixed        python  3 of 6    3 of 6    ok
mr/mixed        rust    0 of 8    0 of 8    ok
mr/data-file    go      1 of 6    1 of 6    ok
mr/data-file    python  1 of 6    1 of 6    ok
mr/data-file    rust    1 of 8    1 of 8    ok
mr/rs-binary    go      0 of 6    0 of 6    ok
mr/rs-binary    python  0 of 6    0 of 6    ok
mr/rs-binary    rust    1 of 8    1 of 8    ok
mr/rs-docs      go      0 of 6    0 of 6    ok
mr/rs-docs      python  0 of 6    0 of 6    ok
mr/rs-docs      rust    1 of 8    1 of 8    ok
mr/undeclared   go      0 of 6    0 of 6    ok
mr/undeclared   python  0 of 6    0 of 6    ok
mr/undeclared   rust    0 of 8    0 of 8    ok
mr/rs-deps      go      0 of 6    0 of 6    ok
mr/rs-deps      python  0 of 6    0 of 6    ok
mr/rs-deps      rust    8 of 8    8 of 8    ok
all scenarios pass
```

## Performance

Measured on 2026-12-02 with `scenarios/bench.py` on an Apple M5 (10 cores),
build cache warm. Times are medians of 10 runs, 3 for the suite timings on
the generated repository.

**Generated repository, one function changed per language.** Each unit is one
Go package plus one Python module, with 10 functions and 5 tests each. The
change selects 10 tests.

| Source files | Tests | Selection only | Full suite | Selection + selected tests | Saved |
| --- | --- | --- | --- | --- | --- |
| 400 | 1,000 | 0.20 s | 2.7 s | 0.8 s | 72% |
| 800 | 2,000 | 0.39 s | 5.2 s | 0.7 s | 86% |
| 4,000 | 10,000 | 1.2 s | 24.0 s | 1.7 s | 93% |
| 20,000 | 50,000 | 5.5 s | not run | not run | |

Selection costs about 1.2 ms per source file and grows linearly: every source
file is parsed on every run, and nothing is cached yet.

**Example projects (6 Go tests, 6 Python tests).**

| Branch | Selected (Go; Python) | Full suite | Selection only | Selection + selected tests | Difference |
| --- | --- | --- | --- | --- | --- |
| `mr/comment` | 0; 0 | 405 ms | 131 ms | 127 ms | -278 ms |
| `mr/leaf` | 1; 1 | 521 ms | 138 ms | 610 ms | +89 ms |
| `mr/transitive` | 3; 3 | 454 ms | 118 ms | 934 ms | +481 ms |
| `mr/deps` | 6; 0 | 485 ms | 97 ms | 1,049 ms | +564 ms |

On a suite this small the tool is a net loss as soon as it selects tests in
several Go packages. Selection itself takes about 0.1 s; the rest is how the
tests are launched. `-run` applies to every package of a `go test` call, so
packages share a call only when the same test names are selected in each, and
the calls run one after another, while the full suite is a single parallel
`go test ./...`.

Known gaps: when a fallback selects every test, the tool still launches
per-package calls instead of `go test ./...`; parsed files are not cached.

## CI

On pull requests, `.github/workflows/needtest.yml` builds the tool, prints
the selection in the job summary and runs only the selected tests.

## License

[MIT](LICENSE)
