# Rust

What the Rust adapter does, what it cannot see, and what running the
selection with cargo-nextest would take. The figures come from a command-line
tool, called `tool` below: one crate, 1,616 tests, 45,000 lines in `src/`. Most
of its integration tests start its binary.

## How it reads the code

- **A project** is a `Cargo.toml` with a `[package]`. `Cargo.toml`,
  `Cargo.lock`, `build.rs`, `rust-toolchain(.toml)` and `.cargo/config.toml`
  run every test of it.
- **An item is a list of tokens.** To tree-sitter the arguments of
  `assert_eq!` or `json!` are only tokens, so the paths of ordinary code and
  of macros are found by the same scanner. `format!("{NAME}")` and
  `#[serde(default = "a::b")]` count as references too.
- **Names are resolved once every file is read** (`Link`): `use`, `pub use`,
  globs, `mod`, `#[path]`, type aliases.
- **The crates of a workspace are read together**, when one names another with
  `path` or `workspace = true`. The `Cargo.toml` and the `Cargo.lock` of a
  workspace run every test of its members.
- **A test that a macro writes has no name in the code.** The call to the macro
  stands for it, and is listed as `tests::*`: every test of its module runs.
  `#[rstest]` and `#[test_case]` give `name*`, every case of the function.
- **A trait of another crate is called without its name** (`Drop`, `Display`,
  `From` in a `?`): whoever names the type depends on its implementation, and so
  does whoever names `Code` in `impl From<Code> for i32`.
- **A doc comment is not code**, unless the item derives something that may
  read it, such as clap's `Parser`, which prints it in `--help`.
- **A test that uses `CARGO_BIN_EXE_<name>`** depends on the `main` of that
  binary, and so on everything `main` reaches. `assert_cmd`'s `cargo_bin`
  counts as every binary.
- **A test is run by its exact name**, with one `cargo test` per test binary:
  the names given to libtest apply to every binary of a call. A `name*` is run
  apart, without `--exact`. When everything
  is selected, a plain `cargo test` runs, documentation tests included.

## Limits

Selects too much, never too little:

- **Tests that run the binary.** `main` reaches nearly every function, so a
  change to `src/` selects the 963 tests that start `tool`, when half of the functions are really run by 39 tests or fewer. No reading
  of the code by names or types can fix it: which subcommand a test runs is
  data (`run("config")`), and what a subcommand does is clap's.
- **The types a caller can hold are more than those it does hold.** They are
  found without a type checker: a function that calls `T::m` holds a `T`, so `T`
  is named by the function, or by the signature of something it calls, or by a
  field of a type it holds. A macro keeps every method: its caller brings types
  it does not name. Within these types:
- **A method call links to every method of that name.**
- **A string equal to the path of a file** counts, even when the code only
  compares it: nothing tells that it is never opened.

Can miss a test:

- **A file whose path is built only of variables**: the rule needs a string
  with its name, its folder, or a pattern such as `"docs/{name}.md"`.
- **A test that hands the whole repository to a program** names no file of it.
  With 55 documents and settings broken at once, 65 tests fail and 64 of them
  are among the 405 selected; the other one runs a validator on the root.
- **A source file read as data through its folder.** A string must name the
  `.rs` file itself: when a test walks `src/`, or `build.rs` hashes it, `"src"`
  alone does not tell.
- **Tests written by a macro of another crate** are seen when the call holds a
  `#[test]`, and for `proptest!` and `quickcheck!`. Others are not.
- **Documentation tests** run only when everything is selected.
- **`#[ignore]`d tests** are left out, as `cargo test` does.
- **`needtest impact` stops at the crate**: the tests of the other members of a
  workspace are selected, but not counted there.

## Follow-up: cargo-nextest

Tracked in [#28](https://github.com/ImFlog/needtest/issues/28).
Selection does not change: only the way the tests are run. To add:

1. **Choosing the runner**: `--runner nextest`, or the presence of
   `.config/nextest.toml`.
2. **One command instead of one per binary.** nextest filters on the binary
   and the test at once, so the 49 `cargo test` calls of a 970-test selection
   become a single `cargo nextest run -E '<filter>'`, in parallel across the
   binaries. The filter is a list of
   `(binary_id(=tool::config) & (test(=a) | test(=b)))` joined by `|`.
   The ids, checked with nextest 0.9.154: `tool` for the unit tests of the
   library, `tool::<file>` for `tests/<file>.rs`, `tool::bin/<name>` for
   those of a binary. They start with the package's name, which `meta` keeps
   only as an identifier today (`my_shop` for `my-shop`).
3. **Nothing selected, everything selected**: no call at all, and no filter.
   nextest runs no documentation test: `cargo test --doc` stays next to it.
4. **The size of the filter**: 64 kB for 970 tests. Linux refuses an argument
   above 128 kB. When all the tests of a binary are selected,
   `binary_id(=tool::config)` alone is enough.
5. **`--format nextest`**, which prints only the filter, for the projects that
   pass their own flags, such as `--locked --test-threads`.
6. **`scenarios/verify.sh`**: reading nextest's output (`PASS [time] id name`).

## Recording the tests

`needtest collect` builds the tests with `-C instrument-coverage`, runs each one
in a process of its own, and keeps the functions it ran. The binary a test starts
is instrumented too and inherits `LLVM_PROFILE_FILE`, so its functions count:
this is what the reading of the code cannot give. It needs the `llvm-profdata`
of the toolchain (`rustup component add llvm-tools`).

The selection still starts from the references. A changed function that was
recorded gives the tests that ran it; a type, a constant, a macro, a `const fn`
or new code is followed up to the first recorded functions.

On the same crate, at 4 jobs on a busy machine, builds included:

| `needtest collect` | Tests run | Time |
| --- | --- | --- |
| The first one, or `--full` | 1,625 | 6 min 53 s |
| After three commits, 40 files | 1,131 | 6 min 37 s |
| After a small change to the pages | 19 | 24 s |

The second one gives the same recording as the first for the 494 tests it did not
run again. A change to the median item of `src/` selects 63 tests with a recording,
971 without.

Limits of its own:

- **A type or a constant has no recording of its own**: the tests are those of
  the functions that name it. An edit to the help text of a subcommand, held by
  the struct clap reads, selects 935 tests: the
  function that dispatches the commands names it, and they all run it.
- **A process killed with SIGKILL, or that starts with a cleared environment,
  leaves no profile**, and the functions only it ran look unused.
- **A test that depends on time, on order or on the machine** may run other
  functions the next time.
- **A mistake stays.** `collect` keeps what it believes still holds, so a test
  that it should have run again keeps an old recording until it does:
  `collect --full` once a week, on a schedule.
- **What a test reads is not recorded**: files keep the rule of the strings.
- **One process per test.** Tests that need others to run first, or that share a
  fixture in memory, fail alone: they are selected from the code.
- **The build takes room**: 1.9 GB for this crate, in `target/needtest`.

When to collect, and the workflow to copy: see
[the README](../README.md#when-to-collect). To save the build too, cache
`target/needtest`.
