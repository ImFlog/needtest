# Rust

What the Rust adapter does, what it cannot see, and what running the
selection with cargo-nextest would take. The figures come from ai-factory at
`3cadb56`: one crate, 1,616 tests, 45,000 lines in `src/`.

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
- **A trait of another crate is called without its name** (`Drop`, `Display`,
  `From` in a `?`): whoever names the type depends on its implementation.
- **A doc comment is not code**, unless the item derives something that may
  read it, such as clap's `Parser`, which prints it in `--help`.
- **A test that uses `CARGO_BIN_EXE_<name>`** depends on the `main` of that
  binary, and so on everything `main` reaches. `assert_cmd`'s `cargo_bin`
  counts as every binary.
- **A test is run by its exact name**, with one `cargo test` per test binary:
  the names given to libtest apply to every binary of a call. When everything
  is selected, a plain `cargo test` runs, documentation tests included.

## Limits

Selects too much, never too little:

- **Tests that run the binary.** `main` reaches nearly every function, so a
  change to `src/` selects the 963 tests of ai-factory that start `factory`,
  when half of the functions are really run by 39 tests or fewer. No reading
  of the code by names or types can fix it: which subcommand a test runs is
  data (`f.factory("config")`), and what a subcommand does is clap's.
- **A method call links to every method of that name.**
- **A changed file that no source file names runs every test**: a page under
  `docs/`, a workflow.

Can miss a test:

- **`*.md` files are ignored**, and 49 of the 63 of ai-factory are named by
  its code or its tests.
- **A file `build.rs` includes.** ai-factory's includes `src/fingerprint.rs`,
  and records a hash of all of `src/` in the binary: a test that compares it
  depends on every file, which nothing in the code says.
- **Tests a macro writes** (`proptest!`, `#[rstest]` cases, a `macro_rules!`
  that holds a `#[test]`) are not seen, so never listed.
- **Documentation tests** run only when everything is selected.
- **`#[ignore]`d tests** are left out, as `cargo test` does.
- **Workspaces**: each member is a project of its own, and a change to one
  does not select the tests of those that depend on it.
- **Tests in a module moved with `#[path]`** get the module path of the file,
  not of the declaration, so libtest does not find them.

## Follow-up: cargo-nextest

Selection does not change: only the way the tests are run. To add:

1. **Choosing the runner**: `--runner nextest`, or the presence of
   `.config/nextest.toml`.
2. **One command instead of one per binary.** nextest filters on the binary
   and the test at once, so the 49 `cargo test` calls of a 970-test selection
   become a single `cargo nextest run -E '<filter>'`, in parallel across the
   binaries. The filter is a list of
   `(binary_id(=factory::config) & (test(=a) | test(=b)))` joined by `|`.
   The ids, checked with nextest 0.9.154: `factory` for the unit tests of the
   library, `factory::<file>` for `tests/<file>.rs`, `factory::bin/<name>` for
   those of a binary. They start with the package's name, which `meta` keeps
   only as an identifier today (`my_shop` for `my-shop`).
3. **Nothing selected, everything selected**: no call at all, and no filter.
   nextest runs no documentation test: `cargo test --doc` stays next to it.
4. **The size of the filter**: 64 kB for 970 tests. Linux refuses an argument
   above 128 kB. When all the tests of a binary are selected,
   `binary_id(=factory::config)` alone is enough.
5. **`--format nextest`**, which prints only the filter, for ai-factory's
   Taskfile: it passes its own `--locked --test-threads`.
6. **`scenarios/verify.sh`**: reading nextest's output (`PASS [time] id name`).

## Resolving the names with rust-analyzer

```sh
rust-analyzer scip . --output /tmp/index.scip
affected --scip /tmp/index.scip    # with an index made on this very tree
affected --scip auto               # run rust-analyzer first
```

The index gives the type of every receiver, `assert_eq!` arguments included.
A call it resolves loses its links by name; one it does not keeps them. It says
nothing of which type implements which trait, so that still comes from the
source. rust-analyzer takes 23 s on ai-factory once the dependencies are
checked, 48 s before. An index older than the code can hide a reference, and
nothing checks it.
