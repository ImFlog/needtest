#!/usr/bin/env python3
"""Benchmarks for needtest: full test suite versus selection + selected tests.

Part A times the example projects on a few scenario branches.
Part B times a generated repository of growing size, to show how the
selection cost scales with the amount of code.

Usage: scenarios/bench.py [--sizes 100,1000,5000] [--suite-size 200]
Needs a clean working tree, bin/needtest built, go, and python3 with pytest.
"""
import argparse
import os
import statistics
import subprocess
import sys
import tempfile
import time

ROOT = subprocess.check_output(["git", "rev-parse", "--show-toplevel"], text=True).strip()
BIN = os.path.join(ROOT, "bin", "needtest")


def timed(cmds, cwd, runs):
    """Median wall time in ms of running the (cwd, argv) list in sequence."""
    samples = []
    for _ in range(runs):
        start = time.perf_counter()
        for sub, argv in cmds:
            r = subprocess.run(argv, cwd=os.path.join(cwd, sub), stdout=subprocess.PIPE,
                               stderr=subprocess.STDOUT, text=True)
            if r.returncode != 0:
                sys.exit(f"command failed in {sub}: {' '.join(argv)}\n{r.stdout[-2000:]}")
        samples.append((time.perf_counter() - start) * 1000)
    return statistics.median(samples)


def git(cwd, *args):
    subprocess.run(["git", *args], cwd=cwd, check=True, stdout=subprocess.DEVNULL,
                   stderr=subprocess.DEVNULL)


def part_a(runs):
    print("## A. Example projects (6 Go tests, 6 Python tests)\n")
    print("| Branch | Tests selected (go; python) | Full suite | Selection only | Selection + selected tests | Difference |")
    print("| --- | --- | --- | --- | --- | --- |")
    full = [("examples/go-shop", ["go", "test", "-count=1", "./..."]),
            ("examples/py-shop", ["python3", "-m", "pytest", "-q"])]
    for branch in ["mr/comment", "mr/leaf", "mr/transitive", "mr/deps"]:
        git(ROOT, "switch", "-q", branch)
        timed(full, ROOT, 1)  # warm the build cache
        t_full = timed(full, ROOT, runs)
        t_sel = timed([(".", [BIN, "--base", "main", "--format", "json"])], ROOT, runs)
        t_with = timed([(".", [BIN, "run", "--base", "main"])], ROOT, runs)
        counts = "; ".join(p.split(": ")[1].split(" tests")[0] for p in subprocess.check_output(
            [BIN, "--base", "main"], cwd=ROOT, text=True).splitlines()
            if p.startswith("examples/"))
        print(f"| `{branch}` | {counts} | {t_full:.0f} ms | {t_sel:.0f} ms | {t_with:.0f} ms | {t_with - t_full:+.0f} ms |")
    git(ROOT, "switch", "-q", "main")
    print()


def generate(root, n):
    """n Go packages and n Python modules, 10 functions and 5 tests each.
    Package i calls package i-1, in chains of 10."""
    go, py = os.path.join(root, "go"), os.path.join(root, "py")
    os.makedirs(go)
    os.makedirs(os.path.join(py, "lib"))
    os.makedirs(os.path.join(py, "tests"))
    with open(os.path.join(go, "go.mod"), "w") as f:
        f.write("module example.com/big\n\ngo 1.27\n")
    with open(os.path.join(py, "pyproject.toml"), "w") as f:
        f.write('[project]\nname = "big"\nversion = "0"\n\n[tool.pytest.ini_options]\npythonpath = ["."]\n')
    open(os.path.join(py, "lib", "__init__.py"), "w").close()
    for i in range(n):
        dep = i % 10 != 0
        d = os.path.join(go, f"p{i}")
        os.makedirs(d)
        body = [f"package p{i}\n"]
        if dep:
            body.append(f'import "example.com/big/p{i - 1}"\n')
        call = f"p{i - 1}.F0(x)" if dep else "x"
        body.append(f"func F0(x int) int {{\n\treturn {call} + 1\n}}\n")
        for k in range(1, 10):
            body.append(f"func F{k}(x int) int {{\n\ty := x * {k}\n\tif y > 100 {{\n\t\ty -= 100\n\t}}\n\treturn y + {k}\n}}\n")
        with open(os.path.join(d, f"p{i}.go"), "w") as f:
            f.write("\n".join(body))
        tests = [f'package p{i}\n\nimport "testing"\n']
        for k in range(5):
            tests.append(f"func TestF{k}(t *testing.T) {{\n\tif F{k}(1) < 0 {{\n\t\tt.Fatal(\"negative\")\n\t}}\n}}\n")
        with open(os.path.join(d, f"p{i}_test.go"), "w") as f:
            f.write("\n".join(tests))

        body = [f"from lib import m{i - 1}\n\n" if dep else ""]
        call = f"m{i - 1}.f0(x)" if dep else "x"
        body.append(f"def f0(x):\n    return {call} + 1\n")
        for k in range(1, 10):
            body.append(f"\n\ndef f{k}(x):\n    y = x * {k}\n    if y > 100:\n        y -= 100\n    return y + {k}\n")
        with open(os.path.join(py, "lib", f"m{i}.py"), "w") as f:
            f.write("".join(body))
        tests = [f"from lib import m{i}\n"]
        for k in range(5):
            tests.append(f"\n\ndef test_f{k}():\n    assert m{i}.f{k}(1) >= 0\n")
        with open(os.path.join(py, "tests", f"test_m{i}_x.py"), "w") as f:
            f.write("".join(tests))
    with open(os.path.join(root, ".gitignore"), "w") as f:
        f.write("__pycache__/\n.pytest_cache/\n")
    with open(os.path.join(ROOT, ".tool-versions")) as src, open(os.path.join(root, ".tool-versions"), "w") as f:
        f.write(src.read())
    git(root, "init", "-q", "-b", "main")
    git(root, "add", "-A")
    git(root, "-c", "user.name=bench", "-c", "user.email=bench@example.com", "commit", "-q", "-m", "init")
    # The change under test: one function body in each language.
    for path, old, new in [(os.path.join(go, "p5", "p5.go"), "+ 1", "+ 1 + 0"),
                           (os.path.join(py, "lib", "m5.py"), "+ 1", "+ 1 + 0")]:
        src = open(path).read()
        open(path, "w").write(src.replace(old, new, 1))


def part_b(sizes, suite_size, runs):
    print("## B. Generated repository, one function changed per language\n")
    print("Each unit is one Go package and one Python module: 10 functions and 5 tests each.\n")
    print("| Units | Source files | Tests | Tests selected | Selection only | Full suite | Selection + selected tests | Saved |")
    print("| --- | --- | --- | --- | --- | --- | --- | --- |")
    for n in sizes:
        with tempfile.TemporaryDirectory(prefix="needtest-bench-") as root:
            generate(root, n)
            sel = [(".", [BIN, "--base", "HEAD", "--format", "json"])]
            t_sel = timed(sel, root, runs)
            picked = sum(int(l.split(": ")[1].split(" of ")[0]) for l in subprocess.check_output(
                [BIN, "--base", "HEAD"], cwd=root, text=True).splitlines() if not l.startswith(" "))
            row = f"| {n} | {4 * n} | {10 * n} | {picked} | {t_sel:.0f} ms |"
            if n <= suite_size:
                full = [("go", ["go", "test", "-count=1", "./..."]), ("py", ["python3", "-m", "pytest", "-q"])]
                timed(full, root, 1)  # warm the build cache
                t_full = timed(full, root, 3)
                t_with = timed([(".", [BIN, "run", "--base", "HEAD"])], root, 3)
                row += f" {t_full / 1000:.1f} s | {t_with / 1000:.1f} s | {100 * (1 - t_with / t_full):.0f}% |"
            else:
                row += " not run | not run | |"
            print(row, flush=True)
    print()


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--sizes", default="100,1000,5000")
    ap.add_argument("--suite-size", type=int, default=200,
                    help="largest size for which the full suite is also run")
    ap.add_argument("--runs", type=int, default=10)
    args = ap.parse_args()
    if subprocess.check_output(["git", "status", "--porcelain", "--untracked-files=no"], cwd=ROOT):
        sys.exit("working tree is not clean")
    subprocess.run(["go", "build", "-o", BIN, "./cmd/needtest"], cwd=ROOT, check=True)
    part_a(args.runs)
    part_b([int(s) for s in args.sizes.split(",")], args.suite_size, args.runs)


if __name__ == "__main__":
    main()
