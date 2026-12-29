# Python

What the Python adapter does, and what it cannot see.

## How it reads the code

- **A project** is a `pyproject.toml` or a `setup.py`. The dependency files, the
  configuration of the tests and `conftest.py` run every test of it.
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

Selects too much:

- **The core that every test goes through.** In Flask, a test that opens an
  application context can reach the code that reads the session cookie. It only
  runs when there is a cookie, which the code does not tell.
