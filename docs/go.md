# Go

What the Go adapter does, and what it cannot see.

## How it reads the code

- **A project** is a `go.mod`. `go.mod`, `go.sum` and the C or assembly files run
  every test of it, and of the modules that use it.
- **Modules of the repository are linked** by a `replace` with a relative path. A
  change to one selects the tests that reach it in the modules that take it from
  that folder and import it, directly or through a third module. As for `go`,
  only the `replace` lines of the tested module count: without one it is built
  with the published version, and a change to the folder selects nothing in it.
- **Tests** are the `TestXxx` and `FuzzXxx` functions, and the examples with an
  `// Output:` comment, which counts as code. They depend on the `TestMain` of
  their package, and on the `init` functions of all the packages they import,
  directly or not.
- **Names are resolved through the imports**, dot imports and packages named
  unlike their folder (`yaml` for `go-yaml/v3`) included.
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
- **Another module of the repository**, joined by a `go.work`.
- **A `replace` towards a folder whose `go.mod` names another module**: its
  packages are only known by that name.

`needtest impact` counts the tests of one module at a time, and `needtest collect`
does not record Go tests.
