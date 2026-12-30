# Go

What the Go adapter does, and what it cannot see.

## How it reads the code

- **A project** is a `go.mod`. `go.mod`, `go.sum` and the C or assembly files run
  every test of it, and of the modules that use it. `go.work` and `go.work.sum`
  run every test of the modules under their folder, and of no other: a module
  outside it is not built with them.
- **Modules of the repository are linked** by a `replace` with a relative path, or
  by a `go.work`. A change to one selects the tests that reach it in the modules
  that take it from its folder and import it, directly or through a third module.
  As for `go`:
  - outside a workspace, only the `replace` lines of the tested module count:
    without one it is built with the published version, and a change to the folder
    selects nothing in it;
  - the `go.work` is the nearest one from the folder of the module up, inside the
    repository, even when Git ignores it. It links the modules that it lists with
    `use`, to one another and to those of its `replace` and of theirs;
  - the `_test.go` files of a module only run in its own tests: a change to one
    selects nothing in the modules that use it.
- **Tests** are the `TestXxx` and `FuzzXxx` functions, and the examples with an
  `// Output:` comment, which counts as code. They depend on the `TestMain` of
  their package, and on the `init` functions of all the packages they import,
  directly or not.
- **Names are resolved through the imports**, dot imports included. The `package`
  clause names a package of the module, or of one linked to it, whatever its folder.
- **The name of any other package is guessed** from its path: `yaml` for
  `go-yaml/v3`. When the file does not use that name, as with `tea` for
  `bubbletea`, the import counts for every `x.Name` whose `x` is no other import.
- **A method call links to every method of that name**, `x.Total()` to every
  `Total`: the type of `x` is not known. So a call through an interface is
  followed.
- **The methods that the standard library calls**, such as `String`, `Less`,
  `MarshalJSON` or `ServeHTTP`, count for whoever names their type.
- **A `//go:embed` above a `var`** declares its files.
- **Each import is a symbol of its file**: a change to one only affects the code
  of that file that uses it.

## Limits

Can miss a test:

- **A method called only by reflection**, `MethodByName("Total")`, or by a library
  through an interface that the project does not name, when it is not one of the
  standard library's.
- **A `go.work` above the repository**, or the one that `GOWORK` names: not read.
- **A change to a `go.work` that Git ignores**: the file links the modules, but
  nothing says that it changed.
- **A `replace` towards a folder whose `go.mod` names another module**: its
  packages are only known by that name.
- **The `go.mod` of another module of a `go.work`**: a workspace builds with one
  list of versions and every `replace`, so a change to it can change what a module
  that does not import that one builds. Its tests are not selected.
- **A module of the repository reached only through one outside it**, an `app`
  that imports a published module which imports the `lib` that `app` replaces:
  the code outside the repository is not read.

`needtest impact` counts the tests of one module at a time, and `needtest collect`
does not record Go tests.
