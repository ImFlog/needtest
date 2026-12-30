# Design

How `needtest` goes from a Git diff to a list of tests, where the code is, and
how to add a language. What is particular to one language is in [go.md](go.md),
[python.md](python.md) and [rust.md](rust.md).

## From a diff to the tests

A symbol is a function, a method, a type, a constant or an import. `needtest`
compares symbols, not lines.

1. **Find the projects**: the folders with a `go.mod`, a `pyproject.toml`, a
   `Cargo.toml`...
2. **List the changed files**, between the commit where the branch left `--base`
   and the working tree. Files not committed yet count, unless Git ignores them.
3. **Read the code.** tree-sitter parses every source file of the working tree,
   and the old version of the changed ones. Each symbol gets a hash of its syntax
   tree, without comments nor spaces, and the list of the names it uses.
4. **Find the changed symbols**: added, removed, or with another hash. When the
   code outside any symbol changes, the whole file counts.
5. **Look at the other files.** A dependency file runs every test of its project
   and of those that use it, the file of a workspace those of the projects under
   its folder, the configuration of the tests those of its project only. Any
   other file changes the symbols that declare it, see
   [What gets selected](../README.md#what-gets-selected).
6. **Walk back**, from the changed symbols to those that use them, up to the
   tests. With a recording, the walk stops at the first functions of the project
   that were recorded: the tests that ran them are known.
7. **Print** the tests, or the commands that run exactly these, or run them.

**When in doubt, more tests.** Names are resolved from the syntax, without a type
checker: an ambiguous name leads to every candidate. This can select too many
tests, not too few. What the code does not name is another matter.

**Projects that use one another** are read together: the crates of a Rust
workspace, Go modules, Python projects that import one another. How each language
finds them is in its page. A change to the test code of one selects its own tests
only: the others do not run it. `needtest impact` stops at the project: the tests
of the projects that use a symbol are selected, but not counted there.

## Limits of every language

Can miss a test:

- **What the code does not name**: reflection, a name computed at run time, a file
  whose path is built only of variables.
- **Another process or service.** A Python test that calls a Go server over HTTP
  is not linked to the Go code. The binaries of a Rust package are: see
  [rust.md](rust.md).

Selects too much:

- **The test function is the smallest unit.** Its subtests, or the cases of a
  parametrised test, run together.

Benchmarks are not tests: they are never selected. Nothing is cached between two
runs, every source file is parsed each time: see
[Performance](../README.md#performance).

## Where the code is

| Folder | What it does |
| --- | --- |
| `cmd/needtest` | The command line |
| `internal/gitdiff` | The changed files, and their content at a commit |
| `internal/selector` | Projects, changed symbols, declared files, the walk to the tests |
| `internal/lang` | What a language must provide, and the helpers they share |
| `internal/lang/golang`, `python`, `rust` | One adapter per language |
| `internal/recording` | The recordings that `collect` writes in `.git/needtest` |
| `examples`, `scenarios` | The checks: see [the examples](../examples/README.md) |

It is written in Go for a single binary that needs no runtime, easy to add to a
CI job.

## Adding a language

`selector` knows no language. An adapter implements `Adapter`, in
[internal/lang/lang.go](../internal/lang/lang.go), on top of a tree-sitter
grammar. It tells which files mark a project, which ones run every test, what
symbols a file has, which are tests, and how to run them. A command that runs
tests also takes the arguments that the user gave after `--`, where its runner
expects them. The other interfaces are optional:

- `Linker`, when names can only be resolved once every file is read.
- `Workspace`, when projects can use the code of one another: it tells which
  ones each project uses.
- `Collector`, to record what the tests run.
- `Grouped`, when the tests of several projects can run in one command: it gives
  their commands.

Then add an example project with the same functions and tests as the others, and
its expected tests in `scenarios/scenarios.json`.
