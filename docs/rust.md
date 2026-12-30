# Rust

What the Rust adapter does, what it cannot see, and how it runs the selection,
with `cargo test` or cargo-nextest. The figures come from a command-line tool,
called `tool` below: one crate, 1,616 tests, 45,000 lines in `src/`. Most of its
integration tests start its binary.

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
  `path` or `workspace = true`. With `workspace = true`, the `package` and the
  `path` are those of `[workspace.dependencies]`. A dependency with a `path` is
  followed under the name that the code of its user gives it: its key when it has
  a `package`, else the `[lib] name` of the crate, else its package name. The
  `Cargo.toml` and the `Cargo.lock` of a workspace run every test of its
  members.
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
  apart, without `--exact`. When everything is selected, a plain `cargo test`
  runs, documentation tests included. A workspace can choose
  [cargo-nextest](#cargo-nextest) instead.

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
- **With nextest, a binary whose tests are all selected is named alone** in the
  filter. It then also runs the tests of a module that `needtest` lists under
  another binary: `tests/common.rs` declared by `tests/it.rs`, or a file of
  `src/` that the library shares with a second `[[bin]]`.
- **With nextest, a filter above 120,000 bytes** does not fit in one argument on
  Linux: its longest parts then run their whole binaries.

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
- **A crate brought in by `[patch]`**, which is not read, is only followed when
  its user takes it with `workspace = true`, and then not when its `[lib] name`
  differs from its package name.
- **Documentation tests** run only when everything is selected.
- **With nextest, a `test = false` target** of a crate selected in part does not
  run when another crate of the same command is selected whole: the command then
  names no target, and cargo leaves this one out. Nor does it when a file that
  several test binaries may hold is selected too, and a test target of one of
  these crates has `required-features`: the command then needs `--tests`.
- **`#[ignore]`d tests** are left out, as `cargo test` does.
- **`needtest impact` stops at the crate**: the tests of the other members of a
  workspace are selected, but not counted there.

## cargo-nextest

A Cargo workspace chooses [cargo-nextest](https://nexte.st) with a
`.config/nextest.toml` at its root, even an empty one. A crate that is in no
workspace, or that its workspace excludes, is its own root. Only the root counts:
the file in the folder of a member changes nothing. `needtest run` then needs
cargo-nextest installed. Remove the file to go back to `cargo test`. Selection
does not change, only the way the tests are run. Checked with nextest 0.9.154.

**One command per workspace** runs the selected tests of all its crates, in
parallel:

- It names with `-p` the crates that have a selected test, each with its version
  so that a dependency of the same name does not make `-p` ambiguous.
- It filters on the binary and the test together, so the names of one binary do
  not run the tests of another. Nothing selected, no command.
- A failing test does not stop the others, and a selected test that is not in the
  build (`#[cfg(windows)]`) is no failure.
- When a rule selects every test of all these crates, there is no filter. nextest
  runs no documentation test: a `cargo test --doc` follows for the crates that a
  rule selects whole.
- It runs from the folder of the last of these crates. In the JSON and with
  `--format cmd`, the command is that crate's, and the others have none.

What one command for several crates changes:

- **A crate that does not compile stops the tests of the whole workspace.** So
  does a crate in its folder that is neither a member nor excluded: cargo refuses
  it. With `cargo test`, the other crates still run.
- **Crates built together share their features**, as with
  `cargo test --workspace`: a test under `#[cfg(not(feature = "x"))]` does not
  run when another selected crate turns `x` on, and nothing fails.
- **Cargo rebuilds some dependencies for a set of crates it has not built yet**,
  since their features are those of the set.
- **A `.cargo/config.toml` in the folder of a crate** counts only when the command
  runs from there.
- **A target whose `required-features` are off** is no problem when nothing
  selected is in it: where a flag naming it would make cargo refuse the command,
  `--tests` or `--bins` replaces the names. When a selected test is in it, cargo
  refuses the whole command, or leaves the target out without an error when the
  command does not name it: another crate is selected whole, or a file that
  several binaries may hold.
- **cargo refuses `-p` when a dependency has both the name and the version of a
  crate**, such as its published release brought back by a dev-dependency: no
  test of the command runs.
- **The configuration of nextest applies**: a test that its `default-filter`
  leaves out does not run.

### Arguments after `--`

They go to the nextest run, after its filter, as if typed after
`cargo nextest run`: `needtest run -- --retries 2`. nextest reads a second `--`
itself. After it, it only takes the few arguments of a test binary that it
emulates, such as `--ignored`, `--include-ignored`, `--skip`, `--exact` and
`--nocapture`, and refuses the others: give its own option before the second
`--`, such as `--test-threads 1`. A crate that keeps `cargo test` next to a
nextest workspace gets the same arguments, and cargo refuses those that only
nextest knows, such as `--retries`.

```sh
needtest run -- --features x -- --nocapture
```

nextest refuses an option given twice, so yours takes the place of the one of
needtest, as long as it comes before a second `--`:

| needtest adds | Left out when you give |
| --- | --- |
| `--no-fail-fast` | `--no-fail-fast`, `--nff`, `--fail-fast`, `--ff`, `--max-fail` |
| `--no-tests=warn` | `--no-tests` |
| `--status-level=…` | `--status-level` |
| `--cargo-quiet` | `--cargo-verbose` |

With `cargo test`, `-q`, `--quiet`, `-v`, `-vv` and `--verbose` replace its
`--quiet`. So do `-q` and `--quiet` after a second `--`, because cargo hands its
own `--quiet` to the test binary, which refuses it twice. `--no-fail-fast` is
given once. The options that carry the selection (`-p`, `--lib`, `--test`, `-E`)
stay.

The `cargo test --doc` that runs next to nextest only gets the options that
decide what is built, so that both commands have the same features on: `-F` and
`--features`, `--all-features`, `--no-default-features`, `-r` and `--release`,
`--target`, `--target-dir`, `--locked`, `--offline`, `--frozen`, `--config` and
`--ignore-rust-version`.
`--cargo-profile x` becomes `--profile x`, and the `--profile` of nextest is left
out, like everything else and what follows a second `--`. That command may name
fewer crates than the nextest run: cargo then refuses `--features x` there when
none of them has `x`.

An argument that chooses tests changes the selection: nextest adds the tests of
a second `-E` to those of needtest, and of the names given to it, only runs those
that the filter also selects. When a rule selects every test of all the crates,
the command has no filter: a `-E` or a name then narrows the run to what it
matches. So does a name given to a `cargo test` command that has none.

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
