# Example projects

`go-shop`, `py-shop` and `rs-shop` hold the same six functions and six tests.
The scenario branches change them to show which tests `needtest` selects.

```
checkout ──> total ──> tax
    │
    └──────> discount

count      (calls nothing)
slugify    (calls nothing, no function calls it; reads the stop words from a file)
```

Each function has one test, `TestTax` in Go, `test_tax` in Python and Rust.
`rs-shop` also has a binary and two tests of its own: one runs the built
binary, the other reads `docs/usage.md`.

## Scenarios

Each `mr/*` branch makes one small change, in every project unless noted.
`scenarios/make-branches.sh` creates them, `scenarios/verify.sh` checks that the
tests selected, and those that really ran, are the expected ones.

| Branch | Change | Tests | What it shows |
| --- | --- | --- | --- |
| `mr/leaf` | `slugify` | slugify | One function alone selects one test |
| `mr/transitive` | `tax` | tax, total, checkout | The callers of the callers are followed |
| `mr/shared` | `discount` | discount, checkout | The callers only, not the whole package |
| `mr/test-only` | The test of `count` | count | A changed test selects itself |
| `mr/new-code` | A new function and its test | The new test | New code selects nothing else |
| `mr/comment` | A comment in `tax` | None | A comment is not code |
| `mr/docs` | This file | None | No code names it |
| `mr/deps` | Go: `go.mod` | Every Go test | A dependency file runs its own project |
| `mr/rs-deps` | Rust: `Cargo.toml` | Every Rust test | The same in Rust |
| `mr/mixed` | Go: `slugify`; Python: `tax` | Go: slugify; Python: tax, total, checkout | Each language is selected apart |
| `mr/data-file` | `stopwords.txt` | slugify | A data file leads to the code that names it |
| `mr/undeclared` | New files that no code names | None | The same, the other way round |
| `mr/rs-binary` | Rust: the text of the receipt | The test that runs the binary | The binary is followed |
| `mr/rs-docs` | Rust: `docs/usage.md` | The test that reads it | A document counts when a test names it |
