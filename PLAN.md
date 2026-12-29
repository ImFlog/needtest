# affected — test selection from AST + Git: PoC plan

_Plan reviewed on 2026-12-01 and built the same day. Results are in [README.md](README.md)._

## Goal

`affected` answers one question: given the changes between two Git commits, which tests must run to cover them? It reads the code as syntax trees, so the answer is a list of test functions, not a list of folders.

The proof of concept must show three things on Go and Python:

- A change to one function selects only the tests that reach that function, directly or through other functions.
- A change that cannot alter behaviour (a comment, formatting, a README) selects no test.
- A change the tool cannot reason about (a dependency file, an unknown file type) selects every test, so a test is never skipped by mistake.

## How it works

The tool compares symbols, not lines: a symbol is changed when its syntax tree differs between the base commit and the head commit.

1. **List changed files.** `git diff --name-status <base>...<head>` gives the added, modified, deleted and renamed files.
2. **Classify each file.** Source files of a supported language go to step 3. Project-wide files (`go.mod`, `pyproject.toml`, ...) run every test of their project. Any file is also looked up in the string literals of the code: a symbol that names it, or for a non-source file its folder, is treated as changed. A file that nothing names selects nothing.
3. **Find changed symbols.** Parse the base and head versions of each file with tree-sitter. Hash every top-level symbol (function, method, class, type, constant) with comments removed. A symbol is changed when it is added, removed, or its hash differs. Code outside any symbol, such as imports, is hashed as one extra unit; if it changes, every symbol in the file counts as changed.
4. **Build the reference graph at head.** Parse every source file once. For each symbol, record the symbols it references. Names are resolved through imports: in Go by package directory and `pkg.Name`, in Python by `import` and `from ... import`.
5. **Walk the graph backwards.** Start from the changed symbols and follow the references in reverse until test functions are reached.
6. **Print the result.** Output the selected tests as text, as JSON, or as ready-to-run commands: `go test ./cart -run '^(TestTotal)$'` and `pytest tests/test_cart.py::test_total`.

Name resolution is syntactic, with no type checker. When a name is ambiguous, the tool links to every candidate: it may select too many tests, never too few.

## PoC scope

The PoC covers Go and Python on two small example projects, with selection at test-function level.

| Topic | In the PoC | Left for later |
| --- | --- | --- |
| Languages | Go, Python, Rust since 2026-12-29 ([docs/rust.md](docs/rust.md)) | Any other tree-sitter grammar (TypeScript, Java) |
| Symbols | Functions, methods, classes, types, package-level constants | Struct fields, nested functions, lambdas |
| References | Direct calls and names, across packages through imports | Interfaces, reflection, `getattr`, monkeypatching |
| Tests detected | Go `TestXxx`, `FuzzXxx` and examples in `*_test.go`; pytest `test_*` functions in `test_*.py`; Rust `#[test]` and `#[*::test]` | Subtests, one case of a parametrised test, benchmarks |
| Non-code changes | Files linked to the symbols whose strings name them, their folder or a glob | Paths built only of variables |
| Output | Text, JSON, runnable commands, plus a `run` subcommand | Caching the graph between runs, CI plugins |

The tool itself is written in Go with the official tree-sitter bindings. One binary with no runtime is the easiest thing to drop into a CI job, and adding a language means adding a grammar and a small adapter, not a new parser.

## Architecture and repo layout

The core knows nothing about Go or Python. Each language is an adapter that answers four questions about a file: which symbols it defines, what each symbol references, which imports it has, and which symbols are tests.

```
affected/
├── .tool-versions            # golang 1.27.1, python 3.14.8
├── go.mod
├── cmd/affected/main.go      # CLI: affected [--base main] [--format text|json|cmd], affected run
├── internal/
│   ├── gitdiff/              # changed files, file content at the base commit
│   ├── lang/                 # Adapter interface, comment-free hashing
│   │   ├── golang/           # tree-sitter-go adapter
│   │   └── python/           # tree-sitter-python adapter
│   └── selector/             # projects, classification, symbol diff, graph walk
├── examples/
│   ├── go-shop/              # Go example project (own go.mod)
│   └── py-shop/              # Python example project (pyproject.toml, pytest)
├── scenarios/
│   ├── scenarios.json        # branch name -> expected tests, per language
│   ├── make-branches.sh      # creates the ten mr/* branches from main
│   └── verify.sh             # runs every scenario and compares
├── .github/workflows/affected.yml
└── PLAN.md
```

As built, the symbol diff and the graph live in `selector`, and the comparison is always between the base commit and the working tree (there is no `--head` flag). Each import is a symbol of its own: adding a name to an import line affects only the code that uses that name.

Adapter interface, as first sketched (the final one is in `internal/lang/lang.go`):

```go
type Adapter interface {
    Extensions() []string
    Symbols(file []byte) []Symbol            // name, kind, byte range, comment-free hash
    References(file []byte, s Symbol) []Ref  // names used inside s, with import qualifier
    Imports(file []byte) []Import
    IsTest(path string, s Symbol) bool
    TestCommand(tests []Symbol) []string
}
```

## Example projects

Both example projects hold the same six functions and six tests, so every scenario can be checked in both languages.

```
checkout.Checkout ──> cart.Total ──> pricing.Tax
        │
        └───────────> pricing.Discount

cart.Count        (calls nothing)
text.Slugify      (calls nothing, called by nothing)
```

| Function | Test (Go / Python) |
| --- | --- |
| `pricing.Discount` | `TestDiscount` / `test_discount` |
| `pricing.Tax` | `TestTax` / `test_tax` |
| `cart.Total` | `TestTotal` / `test_total` |
| `cart.Count` | `TestCount` / `test_count` |
| `checkout.Checkout` | `TestCheckout` / `test_checkout` |
| `text.Slugify` | `TestSlugify` / `test_slugify` |

## Demo scenarios (the merge requests)

Each scenario is one branch off `main` and one merge request. Unless noted, the branch makes the same change in the Go and the Python project, and the expected tests are the same in both.

| # | Branch | Change | Expected tests | What it proves |
| --- | --- | --- | --- | --- |
| 1 | `mr/leaf` | Body of `Slugify` | Slugify | An isolated function selects 1 test out of 6 |
| 2 | `mr/transitive` | Body of `Tax` | Tax, Total, Checkout | Callers of callers are followed |
| 3 | `mr/shared` | Body of `Discount` | Discount, Checkout | Only the real callers, not the whole package |
| 4 | `mr/test-only` | Body of the Count test | Count | A changed test selects itself |
| 5 | `mr/new-code` | New `pricing.Round` + its test | Round | New code selects only its new test |
| 6 | `mr/comment` | Comment and whitespace inside `Tax` | none | AST comparison ignores non-code edits |
| 7 | `mr/docs` | `README.md` only | none | No code names it |
| 8 | `mr/deps` | `go.mod` only | all 6 Go tests, 0 Python tests | Fallback, scoped to the project it belongs to |
| 9 | `mr/mixed` | Go `Slugify` + Python `tax` | Go: Slugify. Python: tax, total, checkout | Languages are selected independently |
| 10 | `mr/data-file` | `stopwords.txt`, read by `Slugify` | Slugify | A data file is linked to the code that names it |

## Verification

A scenario passes only when the tests that actually ran are exactly the expected ones: none missing, none extra.

`scenarios/verify.sh` does this for each branch:

1. Check out the branch and run `affected --base main --format json`.
2. Compare the selection with `scenarios.json`, as sets.
3. Run the generated commands, with `go test -json` and `pytest --junitxml`, and read back the names of the tests that executed.
4. Compare the executed tests with the expected set.
5. Print one line per scenario and language: selected, executed, total, pass or fail.

Expected final output: 9 scenarios × 2 languages, all passing, with a "ran 1 of 6" style count on each line.

Stretch check, if you want a stronger proof: run each test alone with coverage on, record which tests execute each function, and check that the tool's selection contains that set. This validates the tool against real execution rather than against a hand-written expectation.

## Known limits and safety fallbacks

The rule is: when the tool is not sure, it selects more tests.

- **No type information.** A method call such as `x.Total()` is linked to every method named `Total`. Correct but sometimes too wide.
- **Dynamic behaviour is invisible.** Go reflection and interface values, monkeypatching and decorators that register functions are not followed; Python `getattr` is, in part ([docs/python.md](docs/python.md)). A change reached only that way is missed. This is the one case where a test can be skipped wrongly, and it is out of scope for the PoC.
- **Non-code inputs.** A changed file is linked to the symbols whose string literals name it, its folder, a glob or a path with a part filled in at run time. A path built only of variables is not seen, and its test is missed: the test has to name the file or its folder. This used to run every test of the project, which made each documentation change cost a full run.
- **Project-wide files.** `go.mod`, `go.sum`, `pyproject.toml`, `requirements*.txt`, `conftest.py` run every test of their project.
- **Granularity.** Selection stops at the test function. Subtests and parametrised cases run together.
- **Cross-language calls.** A Python test that calls a Go service over HTTP is not linked to the Go code.

## Implementation steps

1. `git init`, `.tool-versions`, Go module, CLI skeleton.
2. The two example projects with their 6 tests each, all green, committed on `main`.
3. `gitdiff` and file classification, with the fallback rules.
4. Go adapter, `symdiff`, `graph`, selection: scenarios 1 to 8 pass for Go, locally.
5. Python adapter: scenarios 1 to 9 pass for both languages.
6. The 9 scenario branches and `verify.sh`.
7. If you want real merge requests: push to a remote, open the 9 MRs, add a CI job that runs `affected` and then only the selected tests.
8. Short README with the results table.

## Decisions (review of 2026-12-01)

1. **Tool language.** Go with tree-sitter.
2. **Merge requests.** Real pull requests on `github.com/ImFlog/affected`, one per scenario, with a GitHub Actions job that runs `affected` and then only the selected tests.
3. **Granularity.** Test-function level.
4. **Unknown files.** Linked to the symbols that name them in a string; since 2026-12-29 a file that nothing names selects nothing, instead of everything.
5. **Coverage check.** Not in the PoC.
