# Python

What the Python adapter does, and what it cannot see.

## How it reads the code

- **A project** is a `pyproject.toml` or a `setup.py`. Its dependency files run
  every test of it, and of the projects that use it. `conftest.py`,
  `pytest.ini`, `tox.ini`, a file that a `conftest.py` names and the dependency
  files under `tests/` run its own tests only.
- **Names are resolved through the imports**, `from m import *`, re-exports and
  the `src/` layout included.
- **pytest fixtures** are followed from the tests that ask for them, by a
  parameter, `usefixtures` or `getfixturevalue`. An `autouse` one counts for every
  test under it.
- **Each method is tracked apart**, outside the tests. `x.total()` links to every
  method called `total`: the type of `x` is not known. What is left of the class,
  its bases, attributes and decorators, counts for all its methods.
- **The `__getattr__` of a module** counts for the whole module.
- **A test class is one test**, and runs whole.

## Several projects

A project uses another one of the repository when it imports one of its modules,
or lists it in `pytest_plugins`: nothing else has to declare it, in
`pyproject.toml` or elsewhere. A change then selects the tests that reach it in
the projects that import it, directly or through others.

An import stays in its project when the project has the module outside its tests,
or when one of its modules gives the name: `from app import db` with a `db` in its
`app`, even one that a `from .extensions import *` brings. Otherwise it leads to
every other project that has it outside theirs. So two services that both have an
`app` package, or a `tests/helpers.py`, are kept apart, even when they share a
library.

A file in no package, outside the root and `src/`, such as `adapters/mylib.py`,
is only guessed to be imported as `mylib`. When another project offers a `mylib`
from its root, its `src/` or a package, the import leads to both.

What only the tests of a project import does not make its users use it, and a
change to its test code selects nothing in them. And a library that imports
`settings` from whoever runs it gets, in the tests of a service, the one of that
service.

The fixtures of a `conftest.py` or of a test file stay in their project. One
defined in other code, a `mylib/testing.py`, is offered to the projects that use
it.

## Methods that run without being named

A change to these selects every test that reaches their class:

- `__init__`, `__iter__` and the others that Python calls.
- Those of a file, a mapping or a lock (`read`, `keys`, `release`, ...): any
  library may call them on an object it is given.
- Every method of a class with a base outside the project: `Thread` calls `run`.
  The bases that call nothing, such as `ABC`, `Generic` or `Exception`, are left
  out.
- Every method of a class that looks up its own by a computed name:
  `getattr(self, "visit_" + kind)`. So are those of its parents and children.
- A method with a decorator that may keep it: one from outside the project,
  `@property` and the like left out, or one that does more than call it.

`getattr(x, name)` elsewhere counts for every method of the classes named next to
it, and for the methods whose names are among the strings next to it.

## Limits

Can miss a test:

- **A method that only a template calls**, `{{ cart.total }}` in Jinja.
- **A method that a library calls on an object without a base of that library**,
  when its name is not one of a file, a mapping or a lock.
- **A name computed in one function and looked up in another.**
- **Python code held in a string**, run by another process.
- **Code that runs when a module is imported** is followed only in part.
- **A project used without an import**: a pytest plugin declared as an entry
  point, a module name computed at run time.
- **A package of the project named like another one**, in a folder without
  `__init__.py`, such as `test/mylib/`: every import of `mylib` in the project is
  taken for it.
- **A package that setuptools' `package-dir` maps to a folder of another name**,
  such as `code/` or `src/code/`: it is not linked to the code that imports it.
- **A `conftest.py` or a test file of another project**, imported for its
  fixtures.

Selects too much:

- **The core that every test goes through.** In Flask, a test that opens an
  application context can reach the code that reads the session cookie. It only
  runs when there is a cookie, which the code does not tell.
- **A project that installs the published version** of a library whose code is
  also in the repository: imports alone link them.
- **A file in a folder without `__init__.py`** is imported by its file name: with
  a `scripts/types.py`, every project that imports `types`, even the one of the
  standard library, uses the project that holds it.

## Recording the tests

`needtest collect` runs the tests once, in one pytest, with a plugin that it brings:
nothing is installed in the project. The plugin notes the functions that each test
runs, with `sys.monitoring`, so it takes Python 3.12 or later. With an older one, the
code alone is used. Recording makes a suite 10 to 30% slower.

- **A test covers its fixtures**, their setup and teardown. One shared by a module or
  a session counts for all the tests that use it, not only for the first.
- **What a test file runs when it loads** counts for all its tests.
- **The Python processes that a test starts** count for it, forked ones included.
- **A function that runs when a module is imported**, such as a decorator, belongs to
  no test: a change to it follows the code, as without a recording.
- **A constant, a class attribute or a new function** has no recording: the code is
  followed up to the functions that have one.
- **A recording holds the functions of its own project only.** A change in
  [another one](#several-projects) is followed through the code, up to the
  functions of this one, whatever their names.
- **A test that fails or is skipped** is selected from the code until it passes.
- **pytest-cov** works at the same time, its data is thrown away. **pytest-xdist** is
  turned off while recording, and used as usual by `needtest run`.

Limits of its own:

- **Values kept from one test to the next.** Only the first test runs the code that
  fills a cache; the others seem not to need it. `@cache` and `@lru_cache` functions
  are followed through the code, but not what they call, nor a cache made by hand.
- **A process that is killed, or started without the environment** of the test, leaves
  nothing.
- **A decorator from another project** runs when the module is loaded, which the
  recording does not know: a change to it selects the tests that run the decorated
  function, not those that only name it.
- **A mistake stays** until the test runs again: `collect --full` once a week.

The idea of recording a test with its fixtures, and of following the names for what
leaves no trace, comes from
[pytest-testmon](https://github.com/tarpas/pytest-testmon), which does this for Python
alone.
