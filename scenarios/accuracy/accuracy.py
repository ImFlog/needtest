#!/usr/bin/env python3
"""Does `affected` miss tests? Break one function of a real project, run its
whole suite, and check that every test that fails was selected. Repeat.

The expected answer comes from the project's own test runner, never from
`affected`: a test that it does not even see counts as missed. Functions are
picked at random, with a fixed seed, among those outside the tests.

Usage: accuracy.py PROJECT --affected BIN [--recorded] [--count 40] [--minutes 20] [--out FILE]
Runs the code of the project: use the container, see run.sh.
"""
import argparse
import ast
import concurrent.futures
import json
import os
import random
import re
import statistics
import subprocess
import sys
import tempfile
import time
import xml.etree.ElementTree

JOBS = int(os.environ.get("JOBS", "2"))
# Two versions of a file with the same size, in the same second: Python would run the first.
os.environ["PYTHONDONTWRITEBYTECODE"] = "1"


def sh(argv, cwd=".", timeout=600, **env):
    """Exit code and output. A command that hangs is a failure, 124."""
    try:
        p = subprocess.run(argv, cwd=cwd, timeout=timeout, text=True, errors="replace", stdin=subprocess.DEVNULL,
                           stdout=subprocess.PIPE, stderr=subprocess.STDOUT, env={**os.environ, **env})
        return p.returncode, p.stdout
    except subprocess.TimeoutExpired as e:
        return 124, (e.stdout or b"").decode(errors="replace")


def tracked(*suffixes):
    return [f for f in sh(["git", "ls-files"])[1].split("\n") if f.endswith(suffixes)]


def pool(f, items):
    with concurrent.futures.ThreadPoolExecutor(JOBS) as ex:
        return list(ex.map(f, items))


class Broken(Exception):
    """The change does not compile: pick another function."""


# Each language gives: the functions of the project, as (file, name, offset,
# text to insert there), and the result of every test, as {id: passed}. An id is
# (folder of the project, file or "", name), as `affected` prints them.

class Go:
    def functions(self):
        import tree_sitter_go
        for f in tracked(".go"):
            if not f.endswith("_test.go"):
                for n in walk(f, tree_sitter_go.language(), ("function_declaration", "method_declaration")):
                    yield f, text(n, "name"), n.child_by_field_name("body").start_byte + 1, ' panic("broken"); '

    def tests(self):
        """Each test alone: a panic ends the process, and the tests after it."""
        out = tempfile.mkdtemp()
        code, listed = sh(["go", "list", "-f", "{{if or .TestGoFiles .XTestGoFiles}}{{.Dir}}{{end}}", "./..."])
        todo = []
        for i, d in enumerate(listed.split()):
            binary = f"{out}/{i}.test"
            code, log = sh(["go", "test", "-c", "-o", binary, "."], cwd=d)
            if code:
                raise Broken(log)
            if i not in self.names:  # listed before anything is broken: init may panic
                self.names[i] = [n for n in sh([binary, "-test.list", "."], cwd=d)[1].split("\n") if re.match("Test|Example|Fuzz", n)]
            todo += [(d, binary, n) for n in self.names[i]]
        res = pool(lambda t: sh([t[1], "-test.run", f"^{t[2]}$"], cwd=t[0], timeout=30)[0] == 0, todo)
        for f in os.listdir(out):
            os.remove(os.path.join(out, f))
        return {(".", os.path.relpath(d), n): ok for (d, _, n), ok in zip(todo, res)}

    names = {}

    def selected(self, project):
        return [(project["root"], os.path.dirname(t["file"]) or ".", t["name"]) for t in project["tests"]]


class Python:
    def functions(self):
        for f in tracked(".py"):
            if re.match("(tests|docs|examples|scripts)/|(setup|conftest|noxfile).py", f):
                continue
            src = open(f, "rb").read()
            starts = [0]
            for line in src.split(b"\n"):
                starts.append(starts[-1] + len(line) + 1)
            for n in ast.walk(ast.parse(src)):
                if not isinstance(n, (ast.FunctionDef, ast.AsyncFunctionDef)) or "overload" in ast.dump(ast.Module(n.decorator_list, [])):
                    continue
                body = n.body[1:] if isinstance(n.body[0], ast.Expr) and isinstance(n.body[0].value, ast.Constant) else n.body
                if body and body[0].lineno > n.lineno:  # neither a stub nor on one line
                    at = min([body[0].lineno] + [d.lineno for d in getattr(body[0], "decorator_list", [])])
                    yield f, n.name, starts[at - 1], " " * body[0].col_offset + 'raise RuntimeError("broken")\n'

    def tests(self):
        report = tempfile.mktemp(suffix=".xml")  # a test may break what pytest prints
        sh([sys.executable, "-m", "pytest", "-q", "--tb=no", "-p", "no:cacheprovider", "--timeout=20", "-W", "ignore",
            "--continue-on-collection-errors", "-o", "junit_family=xunit1", f"--junitxml={report}"], timeout=300)
        cases = xml.etree.ElementTree.parse(report).iter("testcase") if os.path.exists(report) else []
        res, files = {}, set()
        for c in cases:
            file = c.get("file") or c.get("name").replace(".", "/") + ".py"
            module = file.removesuffix(".py").replace("/", ".")
            if not c.get("classname"):  # the file does not load
                files.add(file)
            elif c.find("skipped") is None or c.find("skipped").get("type") == "pytest.xfail":
                name = "::".join(filter(None, [c.get("classname")[len(module) + 1:], c.get("name").split("[")[0]]))
                t = (".", file, name)
                res[t] = res.get(t, True) and c.find("failure") is None and c.find("error") is None
        for t in self.known:  # the file, or conftest.py, does not even load
            if t[1] in files or not res:
                res[t] = False
        self.known = self.known or set(res)
        return res

    known = set()

    def selected(self, project):
        asked = {(project["root"], os.path.join(project["root"], t["file"]).removeprefix("./"), t["name"]) for t in project["tests"]}
        return [t for t in self.known if (t[0], t[1], t[2].split("::")[0]) in asked]  # a class is selected whole


class Rust:
    def functions(self):
        import tree_sitter_rust
        for f in tracked(".rs"):
            if re.search(r"(^|/)(tests?|benches|examples|fuzz)(/|\.rs$)|build\.rs$", f):
                continue
            for n in walk(f, tree_sitter_rust.language(), ("function_item",)):
                at = n
                while at and not (at.type == "mod_item" and text(at, "name").startswith("test")):
                    at = at.parent
                if at is None and not (n.prev_sibling and b"test" in n.prev_sibling.text and n.prev_sibling.type == "attribute_item"):
                    yield f, text(n, "name"), n.child_by_field_name("body").start_byte + 1, ' panic!("broken"); '

    def tests(self):
        code, log = sh(["cargo", "test", "--workspace", "--no-run", "--message-format=json"])
        if code:
            raise Broken(log)
        res = {}
        built = [json.loads(l) for l in log.split("\n") if l.startswith("{")]
        # As cargo does when it runs the tests itself.
        bins = {"CARGO_BIN_EXE_" + m["target"]["name"]: m["executable"] for m in built
                if m.get("executable") and m["target"]["kind"] == ["bin"] and not m["profile"]["test"]}
        for m in built:
            if m.get("executable") and m["profile"]["test"]:
                d = os.path.dirname(m["manifest_path"])
                env = {"CARGO_MANIFEST_DIR": d, "RUST_BACKTRACE": "0", **bins}
                code, out = sh([m["executable"], f"--test-threads={JOBS}"], cwd=d, timeout=120, **env)
                failed = set(re.findall(r"^    (\S+)$", out.split("\nfailures:\n")[-1], re.M)) if code == 101 else set()
                names = re.findall(r"^test (\S+)(?: - should panic)? \.\.\. ", out, re.M)
                if code not in (0, 101):  # aborted, or hangs: each test alone
                    names = [n[:-6] for n in sh([m["executable"], "--list"], cwd=d)[1].split("\n") if n.endswith(": test")]
                    ok = pool(lambda n: sh([m["executable"], "--exact", n], cwd=d, timeout=20, **env)[0] == 0, names)
                    failed = {n for n, k in zip(names, ok) if not k}
                kind = "tests/" + m["target"]["name"] if m["target"]["kind"][0] == "test" else ""
                for n in names:
                    res[(os.path.relpath(d), kind, n)] = n not in failed
        self.known = self.known or set(res)
        return res

    known = set()

    def selected(self, project):
        """From the commands, which hold the names that libtest knows."""
        out = []
        for c in project["commands"]:
            flags, names = (c[:c.index("--")], c[c.index("--") + 1:]) if "--" in c else (c, [""])
            target = "tests/" + flags[flags.index("--test") + 1] if "--test" in flags else ""
            if names[0] == "--exact":
                out += [(project["root"], target, n) for n in names[1:]]
            else:  # parts of names
                out += [t for t in self.known if t[:2] == (project["root"], target) and any(n in t[2] for n in names)]
        return out


def walk(file, language, kinds):
    import tree_sitter
    todo = [tree_sitter.Parser(tree_sitter.Language(language)).parse(open(file, "rb").read()).root_node]
    while todo:
        n = todo.pop()
        if n.type in kinds and n.child_by_field_name("body"):
            yield n
        todo += n.children


def text(node, field):
    return node.child_by_field_name(field).text.decode()


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("project")
    ap.add_argument("--affected", required=True)
    ap.add_argument("--count", type=int, default=40)
    ap.add_argument("--minutes", type=float, default=20)
    ap.add_argument("--seed", type=int, default=3)
    ap.add_argument("--recorded", action="store_true", help="collect first, and select with the recording")
    ap.add_argument("--out")
    a = ap.parse_args()
    os.chdir(a.project)
    lang = Go() if os.path.exists("go.mod") else Rust() if os.path.exists("Cargo.toml") else Python()
    start = time.time()
    first, second = lang.tests(), lang.tests()
    suite = {t for t in first if first[t] and second.get(t)}  # the others fail, or are unstable, without any change
    print(f"{a.project}: {len(suite)} tests, {len(first) - len(suite)} left out, {time.time() - start:.0f} s", flush=True)
    if a.recorded:
        sh(["git", "clean", "-fdq"])  # what the tests of httpx leave
        code, out = sh([a.affected, "collect", "--full"], timeout=1800)
        print(out, flush=True)
        if code:
            sys.exit("collect failed")
    functions = sorted(lang.functions())
    random.Random(a.seed).shuffle(functions)
    rows = []
    for file, name, at, insert in functions:
        if len(rows) >= a.count or time.time() - start > a.minutes * 60:
            break
        src = open(file, "rb").read()
        try:
            open(file, "wb").write(src[:at] + insert.encode() + src[at:])
            code, out = sh([a.affected, "--base", "HEAD", "--format", "json"] + ([] if a.recorded else ["--static"]))
            if code:
                sys.exit(out)
            selected = set()
            for p in json.loads(out)["projects"]:
                selected |= {t for t in suite if t[0] == p["root"]} if p["all"] else set(lang.selected(p))
            res = lang.tests()
            failed = {t for t in suite if not res.get(t, False)}
            if failed - selected:  # a test may fail once by chance
                res = lang.tests()
                failed = {t for t in failed if t in selected or not res.get(t, False)}
        except Broken:
            continue
        finally:
            open(file, "wb").write(src)
        missed = sorted(failed - selected)
        rows.append({"file": file, "function": name, "failed": len(failed), "selected": len(selected & suite), "missed": missed})
        print(f"{file} {name}: {len(failed)} failed, {len(selected & suite)} selected, {len(missed)} missed", *missed[:3], flush=True)
    broke = [r for r in rows if r["failed"]]
    total = {"project": os.path.basename(os.path.abspath(".")), "commit": sh(["git", "rev-parse", "--short=10", "HEAD"])[1].strip(),
             "tests": len(suite), "functions": len(rows), "with_failures": len(broke), "failures": sum(r["failed"] for r in rows),
             "missed": sum(len(r["missed"]) for r in rows), "functions_with_a_miss": sum(bool(r["missed"]) for r in rows),
             "not_caught": sum(r["failed"] == len(r["missed"]) for r in broke),  # no failing test was selected
             "median_failed": statistics.median(r["failed"] for r in broke) if broke else 0,
             "median_selected": statistics.median(r["selected"] for r in broke) if broke else 0, "seconds": round(time.time() - start)}
    print(json.dumps(total))
    if a.out:
        json.dump({**total, "rows": rows}, open(a.out, "w"), indent=1)


main()
