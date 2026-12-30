package selector

import (
	"maps"
	"path"
	"strings"
	"testing"

	"github.com/ImFlog/needtest/internal/lang"
	"github.com/ImFlog/needtest/internal/lang/golang"
	"github.com/ImFlog/needtest/internal/lang/python"
	"github.com/ImFlog/needtest/internal/lang/rust"
	"github.com/ImFlog/needtest/internal/recording"
)

// selected returns the tests of each project, after a change.
func (r repoFixture) selected(change map[string]string) map[string]string {
	base := r.git("rev-parse", "HEAD")
	r.commit(change)
	defer r.git("reset", "-q", "--hard", base)
	res, err := Select(r.Repo, base, []lang.Adapter{golang.Adapter{}, python.Adapter{}, rust.Adapter{}}, lang.Options{}, nil)
	if err != nil {
		r.t.Fatal(err)
	}
	got := map[string]string{}
	for _, p := range res.Projects {
		got[p.Root] = names(p.Tests)
	}
	return got
}

func TestWorkspace(t *testing.T) {
	r := newRepo(t)
	r.commit(map[string]string{
		"Cargo.toml":          "[workspace]\nmembers = [\"core\", \"app\", \"other\"]\n",
		"Cargo.lock":          "",
		"core/Cargo.toml":     "[package]\nname = \"shop-core\"\n",
		"core/src/lib.rs":     "pub fn tax() -> u32 { 1 }\npub fn rate() -> u32 { 1 }\n#[test]\nfn t_tax() { tax(); }\n",
		"app/Cargo.toml":      "[package]\nname = \"app\"\n[dependencies]\nshop-core = { path = \"../core\" }\n",
		"app/src/lib.rs":      "use shop_core::tax;\nfn total() -> u32 { tax() }\n#[test]\nfn t_total() { total(); }\n#[test]\nfn t_rate() { shop_core::rate(); }\n",
		"other/Cargo.toml":    "[package]\nname = \"other\"\n",
		"other/src/lib.rs":    "fn tax() {}\n#[test]\nfn t_other() { tax(); }\n",
		"unrelated/README.md": "",
	})
	for _, c := range []struct {
		name   string
		change map[string]string
		want   map[string]string
	}{
		{"a function", map[string]string{"core/src/lib.rs": "pub fn tax() -> u32 { 2 }\npub fn rate() -> u32 { 1 }\n#[test]\nfn t_tax() { tax(); }\n"},
			map[string]string{"core": "t_tax", "app": "t_total", "other": ""}},
		{"the lock file", map[string]string{"Cargo.lock": "x"},
			map[string]string{"core": "t_tax", "app": "t_rate t_total", "other": "t_other"}},
		{"the manifest of a crate", map[string]string{"core/Cargo.toml": "[package]\nname = \"shop-core\"\nversion = \"2.0.0\"\n"},
			map[string]string{"core": "t_tax", "app": "t_rate t_total", "other": ""}},
	} {
		got := r.selected(c.change)
		for root, want := range c.want {
			if got[root] != want {
				t.Errorf("%s: %s selects %q, want %q", c.name, root, got[root], want)
			}
		}
	}
}

// engine calls printer through a trait, without knowing it.
func TestTraitAcrossCrates(t *testing.T) {
	r := newRepo(t)
	printer := func(n string) string {
		return "use engine::Sink;\npub struct Printer;\nimpl Sink for Printer { fn matched(&self) -> u32 { " + n + " } }\n"
	}
	r.commit(map[string]string{
		"engine/Cargo.toml":  "[package]\nname = \"engine\"\n",
		"engine/src/lib.rs":  "pub trait Sink { fn matched(&self) -> u32; }\npub fn search<S: Sink>(s: S) -> u32 { s.matched() }\n",
		"printer/Cargo.toml": "[package]\nname = \"printer\"\n[dependencies]\nengine = { path = \"../engine\" }\n",
		"printer/src/lib.rs": printer("1"),
		"app/Cargo.toml":     "[package]\nname = \"app\"\n[dependencies]\nengine = { path = \"../engine\" }\nprinter = { path = \"../printer\" }\n",
		"app/src/lib.rs":     "#[test]\nfn t() { engine::search(make()); }\nfn make() -> impl engine::Sink { todo!() }\n",
	})
	if got := r.selected(map[string]string{"printer/src/lib.rs": printer("2")})["app"]; got != "t" {
		t.Errorf("app selects %q", got)
	}
}

func TestPytest(t *testing.T) {
	r := newRepo(t)
	app := func(n string) string {
		return "def create():\n    return " + n + "\n\ndef reset():\n    return 1\n\ndef lone():\n    return 1\n\ndef marked():\n    return 1\n"
	}
	r.commit(map[string]string{
		"pyproject.toml":      "",
		"src/web/__init__.py": "",
		"src/web/app.py":      app("1"),
		"src/web/_impl.py":    "class Bag:\n    def items(self):\n        return 1\n",
		"tests/conftest.py": `import pytest
from web.app import create, reset, lone, marked

@pytest.fixture
def app():
    return create()

@pytest.fixture
def client(app):
    return app

@pytest.fixture(name="other")
def _other():
    return marked()

@pytest.fixture(autouse=True)
def clean():
    reset()
    {}.items()
`,
		"tests/test_web.py": `import web._impl

def test_client(client):
    pass

def test_nothing():
    pass

@pytest.mark.usefixtures("other")
class TestMarked:
    def test_one(self, x):
        pass

def test_parent():
    web.app.lone()
`,
	})
	if got := r.selected(map[string]string{"src/web/_impl.py": "class Bag:\n    def items(self):\n        return 2\n"})["."]; got != "" {
		t.Errorf("a method that an autouse fixture may call selects %q", got)
	}
	src := app("1")
	for _, c := range []struct{ name, from, want string }{
		{"behind a fixture of a fixture", "def create():\n    return 1", "test_client"},
		{"behind an autouse fixture", "def reset():\n    return 1", "TestMarked test_client test_nothing test_parent"},
		{"behind usefixtures", "def marked():\n    return 1", "TestMarked"},
		{"in the src layout", "def lone():\n    return 1", "test_parent"},
	} {
		changed := strings.Replace(src, c.from, strings.Replace(c.from, "return 1", "return 2", 1), 1)
		if got := r.selected(map[string]string{"src/web/app.py": changed})["."]; got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestStarImports(t *testing.T) {
	r := newRepo(t)
	r.commit(map[string]string{
		"pyproject.toml":    "",
		"http/__init__.py":  "from ._api import *\nfrom ._models import *\ntry:\n    from ._main import main\nexcept ImportError:\n    def main():\n        pass\n",
		"http/_main.py":     "def main():\n    return 1\n",
		"http/_api.py":      "def get():\n    return 1\n",
		"http/_models.py":   "class Headers:\n    def __repr__(self):\n        return 'a'\n",
		"tests/test_all.py": "import http\nfrom http import get\n\ndef test_repr():\n    repr(http.Headers())\n\ndef test_get():\n    get()\n\nif True:\n    def test_main():\n        http.main()\n",
	})
	got := r.selected(map[string]string{"http/_models.py": "class Headers:\n    def __repr__(self):\n        return 'b'\n"})["."]
	if got != "test_repr" {
		t.Errorf("the class behind a star import selects %q", got)
	}
	got = r.selected(map[string]string{"http/_main.py": "def main():\n    return 2\n"})["."]
	if got != "test_main" {
		t.Errorf("a function imported in a try selects %q", got)
	}
}

func TestNewGoFile(t *testing.T) {
	r := newRepo(t)
	code := "package a\n\nimport \"fmt\"\n\nfunc Name() { fmt.Println() }\n\nfunc Other() { fmt.Println() }\n"
	moved := "\nfunc Moved() { fmt.Println() }\n"
	r.commit(map[string]string{
		"go.mod":      "module m\n",
		"a/a.go":      code + moved,
		"a/a_test.go": "package a\n\nimport \"testing\"\n\nfunc TestName(t *testing.T) { Name() }\n\nfunc TestOther(t *testing.T) { Other() }\n\nfunc TestMoved(t *testing.T) { Moved() }\n",
	})
	for _, c := range []struct {
		name   string
		change map[string]string
		want   string
	}{
		{"a test file with a helper only", map[string]string{"a/new_test.go": "package a\n\nimport \"testing\"\n\nfunc h2(t *testing.T) {}\n"}, ""},
		{"a test file with a test", map[string]string{"a/new_test.go": "package a\n\nimport \"testing\"\n\nfunc TestNew(t *testing.T) {}\n"}, "TestNew"},
		{"a function moved to a new file", map[string]string{"a/a.go": code, "a/moved.go": "package a\n\nimport \"fmt\"\n" + moved}, "TestMoved"},
	} {
		if got := r.selected(c.change)["."]; got != c.want {
			t.Errorf("%s selects %q, want %q", c.name, got, c.want)
		}
	}
}

func TestGoImportOfAnotherFile(t *testing.T) {
	r := newRepo(t)
	code := func(imports, plain, print string) string {
		return "package a\n\n" + imports + "\n\nfunc Plain() {" + plain + "}\n\nfunc Print() {" + print + "}\n"
	}
	r.commit(map[string]string{
		"go.mod":      "module m\n",
		"a/a.go":      "package a\n\nimport (\n\t\"fmt\"\n\t\"strings\"\n)\n\nfunc Other() { fmt.Println(strings.Fields(\"\")) }\n",
		"a/a_test.go": "package a\n\nimport \"testing\"\n\nfunc TestOther(t *testing.T) { Other() }\n",
		"a/b.go":      code(`import "fmt"`, "", "fmt.Println()"),
		"a/b_test.go": "package a\n\nimport \"testing\"\n\nfunc TestPlain(t *testing.T) { Plain() }\n\nfunc TestPrint(t *testing.T) { Print() }\n",
	})
	for _, c := range []struct{ name, b, want string }{
		{"an added import", code("import (\n\t\"fmt\"\n\t\"strings\"\n)", `strings.Fields("")`, "fmt.Println()"), "TestPlain"},
		{"a changed import", code(`import fmt "log"`, "", "fmt.Println()"), "TestPrint"},
		{"a removed import", code("", "", ""), "TestPrint"},
	} {
		if got := r.selected(map[string]string{"a/b.go": c.b})["."]; got != c.want {
			t.Errorf("%s selects %q, want %q", c.name, got, c.want)
		}
	}
	r.git("rm", "-q", "a/b_test.go")
	if got := r.selected(nil)["."]; got != "" {
		t.Errorf("a deleted test file selects %q", got)
	}
}

// The package of m/one and of m/two is named y, so the alias can be dropped.
func TestChangedGoImport(t *testing.T) {
	r := newRepo(t)
	code := func(spec string) string {
		return "package a\n\nimport " + spec + "\n\nfunc Call() { y.Do() }\n\nfunc Size(v *y.T) {}\n\nfunc Alone() {}\n"
	}
	r.commit(map[string]string{
		"go.mod":      "module m\n",
		"one/one.go":  "package y\n\ntype T struct{}\n\nfunc Do() {}\n",
		"two/two.go":  "package y\n\ntype T struct{}\n\nfunc Do() {}\n",
		"a/a.go":      code(`y "m/one"`),
		"a/a_test.go": "package a\n\nimport \"testing\"\n\nfunc TestCall(t *testing.T) { Call() }\n\nfunc TestSize(t *testing.T) { Size(nil) }\n\nfunc TestAlone(t *testing.T) { Alone() }\n",
	})
	for _, c := range []struct{ name, spec string }{
		{"another path under the same name", `y "m/two"`},
		{"a dropped alias", `"m/one"`},
	} {
		if got := r.selected(map[string]string{"a/a.go": code(c.spec)})["."]; got != "TestCall TestSize" {
			t.Errorf("%s selects %q", c.name, got)
		}
	}
}

// An import without an alias whose package is not named like its path.
func TestGoImportOfUnknownName(t *testing.T) {
	r := newRepo(t)
	const tea, tea2 = `"github.com/charmbracelet/bubbletea"`, `"charm.land/bubbletea/v2"`
	code := func(imports, funcs string) string {
		return "package a\n\nimport (\n\t\"fmt\"\n\t" + imports + "\n)\n\nfunc Print() { fmt.Println() }\n\n" + funcs
	}
	calls := "func Call() { tea.Quit() }\n\nfunc Size(m *tea.Model) {}\n"
	r.commit(map[string]string{
		"go.mod":      "module m\n",
		"a/a_test.go": "package a\n\nimport \"testing\"\n\nfunc TestCall(t *testing.T) { Call() }\n\nfunc TestSize(t *testing.T) { Size(nil) }\n\nfunc TestPrint(t *testing.T) { Print() }\n",
	})
	for _, c := range []struct{ name, before, after, funcs, want string }{
		{"another path", tea, tea2, calls, "TestCall TestSize"},
		{"a version in the path", `"gopkg.in/yaml.v3"`, `"gopkg.in/yaml.v2"`, "func Call() { yaml.Marshal() }\n\nfunc Size(n *yaml.Node) {}\n", "TestCall TestSize"},
		{"a dropped alias", "tea " + tea, tea, calls, "TestCall TestSize"},
		{"one of two unknown names", tea + "\n\t\"github.com/charmbracelet/ultraviolet\"", tea2 + "\n\t\"github.com/charmbracelet/ultraviolet\"",
			"func Call() { tea.Quit() }\n\nfunc Size(c *uv.Cell) {}\n", "TestCall TestSize"},
		{"a parameter with the guessed name", tea, tea2, "func Call() { tea.Quit() }\n\nfunc Size(bubbletea *int) { bubbletea.Len() }\n", "TestCall TestSize"},
		{"a variable with the guessed name", tea, tea2, "func Call() { bubbletea := tea.New(); bubbletea.Run() }\n\nfunc Size(m *tea.Model) {}\n", "TestCall TestSize"},
		{"a variable of the package with the guessed name", tea, tea2, "var bubbletea T\n\nfunc Call() { tea.Quit(bubbletea.X) }\n\nfunc Size(m *tea.Model) {}\n", "TestCall TestSize"},
		{"a name that can be guessed", `"github.com/go-yaml/yaml"`, `"gopkg.in/yaml"`, "func Call() { yaml.Marshal() }\n\nfunc Size(v *int) { v.Len() }\n", "TestCall"},
	} {
		r.commit(map[string]string{"a/a.go": code(c.before, c.funcs)})
		if got := r.selected(map[string]string{"a/a.go": code(c.after, c.funcs)})["."]; got != c.want {
			t.Errorf("%s selects %q, want %q", c.name, got, c.want)
		}
	}
}

// The folder of a package of the module does not tell its name.
func TestGoPackageNamedUnlikeItsFolder(t *testing.T) {
	r := newRepo(t)
	lib := func(typ, total string) string {
		return "package pricing\n\ntype Rate struct{ N " + typ + " }\n\nfunc Total() int { return " + total + " }\n"
	}
	r.commit(map[string]string{
		"go.mod":                "module m\n",
		"pricing-lib/p.go":      lib("int", "1"),
		"pricing-lib/p_test.go": "package pricing_test\n\nimport \"m/pricing-lib\"\n\nfunc TestInside(t *testing.T) { pricing.Total() }\n",
		"b/b.go":                "package b\n\nimport \"m/pricing-lib\"\n\nfunc Call() int { return pricing.Total() }\n\nfunc Size(r *pricing.Rate) {}\n",
		"b/b_test.go":           "package b\n\nimport \"testing\"\n\nfunc TestCall(t *testing.T) { Call() }\n\nfunc TestSize(t *testing.T) { Size(nil) }\n",
	})
	for _, c := range []struct{ name, code, want string }{
		{"a function", lib("int", "2"), "TestCall TestInside"},
		{"a type", lib("int64", "1"), "TestSize"},
	} {
		if got := r.selected(map[string]string{"pricing-lib/p.go": c.code})["."]; got != c.want {
			t.Errorf("%s selects %q, want %q", c.name, got, c.want)
		}
	}
}

func TestGoModuleNamedUnlikeItsPath(t *testing.T) {
	r := newRepo(t)
	lib := func(n string) string { return "package pricing\n\nfunc Total() int { return " + n + " }\n" }
	r.commit(map[string]string{
		"lib/go.mod":    "module example.com/pricing-lib\n",
		"lib/p.go":      lib("1"),
		"app/go.mod":    "module example.com/app\n\nrequire example.com/pricing-lib v1.0.0\n\nreplace example.com/pricing-lib => ../lib\n",
		"app/a_test.go": "package app\n\nimport (\n\t\"testing\"\n\n\t\"example.com/pricing-lib\"\n)\n\nfunc TestTotal(t *testing.T) { pricing.Total() }\n\nfunc TestAlone(t *testing.T) {}\n",
	})
	if got := r.selected(map[string]string{"lib/p.go": lib("2")})["app"]; got != "TestTotal" {
		t.Errorf("a function of another module selects %q", got)
	}
}

// A variable can hide an import: its methods are called, not the package.
func TestGoVariableNamedLikeAnImport(t *testing.T) {
	r := newRepo(t)
	cart := func(n string) string {
		return "package cart\n\ntype Cart struct{}\n\nfunc New() Cart { return Cart{} }\n\nfunc (c Cart) Total() int { return " + n + " }\n"
	}
	r.commit(map[string]string{
		"go.mod":       "module m\n",
		"cart/cart.go": cart("1"),
		"a/a.go":       "package a\n\nimport \"m/cart\"\n\nfunc Call() int {\n\tcart := cart.New()\n\treturn cart.Total()\n}\n",
		"a/a_test.go":  "package a\n\nimport \"testing\"\n\nfunc TestCall(t *testing.T) { Call() }\n",
	})
	if got := r.selected(map[string]string{"cart/cart.go": cart("2")})["."]; got != "TestCall" {
		t.Errorf("a method called on a variable named like an import selects %q", got)
	}
}

// pricingModule is a module with a function, total, and a class with a method, sum.
func pricingModule(total, sum string) string {
	return "def total():\n    return " + total + "\n\nclass Cart:\n    def sum(self):\n        return " + sum + "\n\ndef new():\n    return Cart()\n"
}

// pricingTest is a test file that imports the module, with a test of these parameters and lines.
func pricingTest(params string, body ...string) string {
	return "from contextlib import nullcontext\nfrom shop import pricing\nfrom shop.pricing import new\n\ndef test_sum(" + params + "):\n    " + strings.Join(body, "\n    ") + "\n"
}

// selectedByPricing returns the tests of a test file that a change of the module selects.
func selectedByPricing(t *testing.T, tests, changed string) string {
	t.Helper()
	r := newRepo(t)
	r.commit(map[string]string{
		"pyproject.toml":   "",
		"shop/__init__.py": "",
		"shop/pricing.py":  pricingModule("1", "1"),
		"test_pricing.py":  tests + "\ndef test_alone():\n    pass\n",
	})
	return r.selected(map[string]string{"shop/pricing.py": changed})["."]
}

// A variable can hide an import: its methods are called, not the functions of the module.
func TestPythonVariableNamedLikeAnImport(t *testing.T) {
	const fixture = `import pytest

from shop import pricing


@pytest.fixture(name="pricing")
def cart():
    return pricing.new()


def test_sum(pricing):
    assert pricing.sum() == 1
`
	for _, c := range []struct{ name, tests, want string }{
		{"the fixture of the issue", fixture, "test_sum"},
		{"an assignment", pricingTest("", "pricing = new()", "pricing.sum()"), "test_sum"},
		{"a chain of assignments", pricingTest("", "cart = pricing = new()", "pricing.sum()"), "test_sum"},
		{"an augmented assignment", pricingTest("", "pricing += new()", "pricing.sum()"), "test_sum"},
		{"for", pricingTest("", "for pricing in [new()]:", "    pricing.sum()"), "test_sum"},
		{"with as", pricingTest("", "with nullcontext(new()) as pricing:", "    pricing.sum()"), "test_sum"},
		{"a tuple after as", pricingTest("", "with nullcontext((new(), 1)) as (pricing, _):", "    pricing.sum()"), "test_sum"},
		{"a list after as", pricingTest("", "with nullcontext([1, new()]) as [_, *pricing]:", "    pricing.sum()"), "test_sum"},
		{"a name in parentheses after as", pricingTest("", "with nullcontext(new()) as (pricing):", "    pricing.sum()"), "test_sum"},
		{"import as", "import shop.pricing as pricing\n\ndef test_sum(pricing):\n    pricing.sum()\n", "test_sum"},
		{"import of a dotted name", "import shop.pricing\n\ndef test_sum(shop):\n    shop.sum()\n", "test_sum"},
		{"an import from outside the repository", "from requests import session\n\ndef test_sum(session):\n    session.sum()\n", "test_sum"},
		{"a typed parameter", pricingTest("pricing: object", "pricing.sum()"), "test_sum"},
		{"a parameter with a default", pricingTest("pricing=None", "pricing.sum()"), "test_sum"},
		{"a typed parameter with a default", pricingTest("pricing: object = None", "pricing.sum()"), "test_sum"},
		{"the other arguments", pricingTest("*pricing", "pricing.sum()"), "test_sum"},
		{"the typed keyword arguments", pricingTest("**pricing: object", "pricing.sum()"), "test_sum"},
		{"an unpacked tuple", pricingTest("", "pricing, _ = new(), 1", "pricing.sum()"), "test_sum"},
		{"nested unpacking", pricingTest("", "(_, [*pricing]) = 1, [new()]", "pricing.sum()"), "test_sum"},
		{":=", pricingTest("", "if pricing := new():", "    pricing.sum()"), "test_sum"},
		{":= in a comprehension", pricingTest("", "[1 for _ in [1] if (pricing := new())]", "pricing.sum()"), "test_sum"},
		{"except as", pricingTest("", "try:", "    new()", "except ValueError as pricing:", "    pricing.sum()"), "test_sum"},
		{"a capture of match", pricingTest("", "match new():", "    case pricing:", "        pricing.sum()"), "test_sum"},
		{"a starred capture of match", pricingTest("", "match [new()]:", "    case [*pricing]:", "        pricing.sum()"), "test_sum"},
		{"as in match", pricingTest("", "match new():", "    case object() as pricing:", "        pricing.sum()"), "test_sum"},
		{"a keyword pattern of match", pricingTest("", "match new():", "    case object(real=pricing):", "        pricing.sum()"), "test_sum"},
		{"a lambda", pricingTest("", "(lambda pricing: pricing.sum())(new())"), "test_sum"},
		{"a list comprehension", pricingTest("", "[pricing.sum() for pricing in [new()]]"), "test_sum"},
		{"a set comprehension", pricingTest("", "{pricing.sum() for pricing in [new()]}"), "test_sum"},
		{"a dictionary comprehension", pricingTest("", "{1: pricing.sum() for pricing in [new()]}"), "test_sum"},
		{"a generator", pricingTest("", "list(pricing.sum() for pricing in [new()])"), "test_sum"},
		{"a condition of a comprehension", pricingTest("", "[1 for pricing in [new()] if pricing.sum()]"), "test_sum"},
		{"a later clause of a comprehension", pricingTest("", "[1 for pricing in [new()] for _ in [pricing.sum()]]"), "test_sum"},
		{"the first iterable, of a parameter", pricingTest("pricing", "[1 for pricing in [pricing.sum()]]"), "test_sum"},
		{"a default, of a parameter", pricingTest("pricing", "def check(pricing=pricing.sum()):", "    pass"), "test_sum"},
		{"a nested function that reads a parameter", pricingTest("pricing", "def check():", "    pricing.sum()", "check()"), "test_sum"},
		{"a function defined in the function", pricingTest("", "def pricing():", "    pass", "pricing.sum()"), "test_sum"},
		{"a class defined in the function", pricingTest("", "class pricing:", "    pass", "pricing.sum()"), "test_sum"},
		{"a method of a test class", "from shop import pricing\n\nclass TestCart:\n    def test_sum(self, pricing):\n        pricing.sum()\n", "TestCart"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := selectedByPricing(t, c.tests, pricingModule("1", "2")); got != c.want {
				t.Errorf("selects %q, want %q", got, c.want)
			}
		})
	}
}

// Where the function does not bind the name, it is the import: it has no method.
func TestPythonImportNotBound(t *testing.T) {
	for _, c := range []struct{ name, tests string }{
		{"nothing binds it", pricingTest("", "pricing.sum()")},
		{"another function binds it", pricingTest("", "pricing.sum()") + "\ndef helper(pricing):\n    pricing = new()\n"},
		{"only a nested function binds it", pricingTest("", "def check(pricing):", "    other = pricing", "pricing.sum()")},
		{"only a lambda binds it", pricingTest("", "(lambda pricing: 1)(new())", "pricing.sum()")},
		{"only a comprehension binds it", pricingTest("", "[1 for pricing in [new()]]", "pricing.sum()")},
		{"only an inner comprehension binds it", pricingTest("", "[pricing.sum() for _ in [[1 for pricing in [new()]]]]")},
		{"only a class body binds it", pricingTest("", "class Till:", "    pricing = new()", "pricing.sum()")},
		{"an attribute of it is assigned", pricingTest("", "pricing.RATE = 2", "pricing.sum()")},
		{"an item of it is assigned", pricingTest("", "pricing[0] = 1", "pricing.sum()")},
		{"a keyword argument has its name", pricingTest("", "new(pricing=1)", "pricing.sum()")},
		{"an import inside the function", pricingTest("", "from shop import pricing", "pricing.sum()")},
		{"it is the value of with", pricingTest("", "with pricing as cart:", "    pricing.sum()")},
		{"a match reads a value of it", pricingTest("", "match new():", "    case pricing.RATE:", "        pricing.sum()")},
		{"it is the class and a keyword of a pattern", pricingTest("", "match new():", "    case pricing(pricing=1):", "        pricing.sum()")},
		// Python evaluates these outside the function or the comprehension that binds the name.
		{"the first iterable of a comprehension", pricingTest("", "[1 for pricing in pricing.sum()]")},
		{"a default of a lambda", pricingTest("", "(lambda pricing=pricing.sum(): 1)()")},
		{"a default of a nested function", pricingTest("", "def check(pricing=pricing.sum()):", "    pass")},
		{"a typed default of a nested function", pricingTest("", "def check(pricing: object = pricing.sum()):", "    pass")},
		{"an annotation of a nested function", pricingTest("", "def check(pricing: pricing.sum()):", "    pass")},
		{"an annotation with a default", pricingTest("", "def check(pricing: pricing.sum() = None):", "    pass")},
		{"a return annotation of a nested function", pricingTest("", "def check(pricing) -> pricing.sum():", "    pass")},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := selectedByPricing(t, c.tests, pricingModule("1", "2")); got != "" {
				t.Errorf("selects %q, want nothing", got)
			}
		})
	}
}

func TestPythonVariableKeepsTheImport(t *testing.T) {
	for _, c := range []struct{ name, tests string }{
		{"a name from a package", "from shop import pricing\n\ndef test_total(pricing):\n    pricing.total()\n"},
		{"import as", "import shop.pricing as pricing\n\ndef test_total(pricing):\n    pricing.total()\n"},
		{"import of a dotted name", "import shop.pricing\n\ndef test_total(shop):\n    shop.pricing.total()\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := selectedByPricing(t, c.tests, pricingModule("2", "1")); got != "test_total" {
				t.Errorf("selects %q, want %q", got, "test_total")
			}
		})
	}
}

func TestInitBeforeTests(t *testing.T) {
	r := newRepo(t)
	keys := func(n string) string {
		return "package tui\n\nvar keys = map[string]int{}\n\nfunc load() { keys[\"a\"] = " + n + " }\n\nfunc init() { load() }\n"
	}
	r.commit(map[string]string{
		"go.mod":          "module example.com/m\n",
		"tui/keys.go":     keys("1"),
		"mid/mid.go":      "package mid\n\nimport _ \"example.com/m/tui\"\n",
		"src/a.go":        "package src\n\nimport \"example.com/m/mid\"\n\nvar X = mid.Y\n",
		"src/a_test.go":   "package src\n\nfunc TestA(t *testing.T) {}\n",
		"other/a_test.go": "package other\n\nfunc TestOther(t *testing.T) {}\n",
	})
	if got := r.selected(map[string]string{"tui/keys.go": keys("2")})["."]; got != "TestA" {
		t.Errorf("an init function of an imported package selects %q", got)
	}
}

// goModule returns a module whose TestCall runs a function of another package,
// and whose TestAlone does not. directives end its go.mod.
func goModule(dir, directives, imported, call string) map[string]string {
	name := path.Base(dir)
	return map[string]string{
		dir + "/go.mod":        "module example.com/" + name + "\n" + directives,
		dir + "/calls.go":      "package " + name + "\n\nimport \"example.com/" + imported + "\"\n\nfunc Call() { " + call + " }\n\nfunc Alone() {}\n",
		dir + "/calls_test.go": "package " + name + "\n\nimport \"testing\"\n\nfunc TestCall(t *testing.T) { Call() }\n\nfunc TestAlone(t *testing.T) { Alone() }\n",
	}
}

// goLibrary returns a module with two functions and a test for each.
func goLibrary(dir string) map[string]string {
	name := path.Base(dir)
	return map[string]string{
		dir + "/go.mod":               "module example.com/" + name + "\n",
		dir + "/" + name + ".go":      goFunctions(name, "1"),
		dir + "/" + name + "_test.go": "package " + name + "\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) { F() }\n\nfunc TestG(t *testing.T) { G() }\n",
	}
}

// goFunctions is the code of a library, whose F returns f.
func goFunctions(name, f string) string {
	return "package " + name + "\n\nfunc F() int { return " + f + " }\n\nfunc G() int { return 1 }\n"
}

func merged(sets ...map[string]string) map[string]string {
	all := map[string]string{}
	for _, set := range sets {
		maps.Copy(all, set)
	}
	return all
}

func (r repoFixture) wantSelected(name string, change, want map[string]string) {
	r.t.Helper()
	got := r.selected(change)
	for root, tests := range want {
		if got[root] != tests {
			r.t.Errorf("%s: %s selects %q, want %q", name, root, got[root], tests)
		}
	}
}

func TestGoModules(t *testing.T) {
	r := newRepo(t)
	// top runs lib through mid alone, and only the go.mod of top says where both are.
	r.commit(merged(
		goLibrary("lib"),
		goModule("app", "\nrequire example.com/lib v0.0.0\n\nreplace example.com/lib => ../lib\n", "lib", "lib.F()"),
		goModule("tool", "\nreplace (\n\texample.com/lib v0.0.0 => ../lib\n)\n", "lib", "lib.F()"),
		goModule("mid", "", "lib", "lib.F()"),
		goModule("top", "\nreplace (\n\texample.com/lib => ../lib\n\texample.com/mid => ../mid\n)\n", "mid", "mid.Call()"),
		// old/sub is a stray copy, at the path of a package of lib: nothing joins it.
		goModule("nest", "\nreplace example.com/lib => ../lib\n", "lib/sub", "sub.F()"),
		map[string]string{
			"lib/sub/sub.go": goFunctions("sub", "1"),
			"old/sub/go.mod": "module example.com/lib/sub\n",
			"old/sub/sub.go": goFunctions("sub", "1"),
		},
	))
	r.wantSelected("a function", map[string]string{"lib/lib.go": goFunctions("lib", "2")},
		map[string]string{"lib": "TestF", "app": "TestCall", "tool": "TestCall", "top": "TestCall", "mid": ""})
	r.wantSelected("an added init", map[string]string{"lib/init.go": "package lib\n\nfunc init() {}\n"},
		map[string]string{"lib": "TestF TestG", "app": "TestAlone TestCall", "top": "TestAlone TestCall", "mid": ""})

	r.wantSelected("a package at the path of a module that nothing joins", map[string]string{"lib/sub/sub.go": goFunctions("sub", "2")},
		map[string]string{"nest": "TestCall", "app": "", "lib": ""})

	ws := newRepo(t)
	ws.commit(merged(
		map[string]string{
			".gitignore": "go.work\n", // go reads it even so
			"ws/go.work": "go 1.27\n\nuse (\n\t./core\n\t./web\n\t./plugin\n\t./mid\n\t./far\n)\n\nreplace example.com/ext => ./ext\n",
		},
		goLibrary("ws/core"),
		goLibrary("ws/ext"),
		goLibrary("ws/deep"),
		goModule("ws/web", "", "core", "core.F()"),
		goModule("ws/plugin", "", "ext", "ext.F()"),
		goModule("ws/mid", "\nreplace example.com/deep => ../deep\n", "deep", "deep.F()"),
		goModule("ws/far", "\nrequire example.com/deep v1.0.0\n", "deep", "deep.F()"),
	))
	ws.wantSelected("a module of go.work", map[string]string{"ws/core/core.go": goFunctions("core", "2")},
		map[string]string{"ws/core": "TestF", "ws/web": "TestCall", "ws/plugin": ""})
	ws.wantSelected("a replace of go.work", map[string]string{"ws/ext/ext.go": goFunctions("ext", "2")},
		map[string]string{"ws/ext": "TestF", "ws/plugin": "TestCall", "ws/web": ""})
	// go applies the replace of one module of a workspace to all of them.
	ws.wantSelected("a replace of another module of go.work", map[string]string{"ws/deep/deep.go": goFunctions("deep", "2")},
		map[string]string{"ws/deep": "TestF", "ws/mid": "TestCall", "ws/far": "TestCall", "ws/web": ""})
}

func TestGoModulesApart(t *testing.T) {
	r := newRepo(t)
	// outer builds the published lib: the replace of mid does not count for it.
	r.commit(merged(
		goLibrary("lib"),
		goModule("app", "\nreplace example.com/lib => ../lib\n", "lib", "lib.F()"),
		goModule("published", "\nrequire example.com/lib v1.0.0\n", "lib", "lib.F()"),
		goModule("mid", "\nreplace example.com/lib => ../lib\n", "lib", "lib.F()"),
		goModule("outer", "\nreplace example.com/mid => ../mid\n", "mid", "mid.Call()"),
		// TestGet calls a method that a fake of the tests of lib has too.
		map[string]string{
			"lib/fake_test.go": "package lib\n\ntype fake struct{}\n\nfunc (fake) Get() { F() }\n",
			"app/own.go":       "package app\n\ntype own struct{}\n\nfunc (own) Get() {}\n",
			"app/own_test.go":  "package app\n\nimport \"testing\"\n\nfunc TestGet(t *testing.T) { own{}.Get() }\n",
		},
	))
	r.wantSelected("a function", map[string]string{"lib/lib.go": goFunctions("lib", "2")},
		map[string]string{"app": "TestCall", "mid": "TestCall", "published": "", "outer": ""})
	r.wantSelected("a method of a test file of the library", map[string]string{"lib/fake_test.go": "package lib\n\ntype fake struct{}\n\nfunc (fake) Get() {  }\n"},
		map[string]string{"lib": "", "app": ""})
	r.wantSelected("an init in a test file of the library", map[string]string{"lib/setup_test.go": "package lib\n\nfunc init() {}\n"},
		map[string]string{"lib": "TestF TestG", "app": ""})
	r.wantSelected("a new test file at the path of one of app",
		map[string]string{"lib/calls_test.go": "package lib\n\nimport \"testing\"\n\nfunc helper(t *testing.T) {}\n"},
		map[string]string{"lib": "", "app": ""})

	ws := newRepo(t)
	// go refuses to build solo in the workspace, which does not list it.
	ws.commit(merged(
		map[string]string{
			"go.work":               "go 1.27\n\nuse (\n\t./core\n\t./core/nested\n\t./web\n\t./deepweb\n\t./other\n\t./testutil\n)\n",
			"core/nested/go.mod":    "module example.com/core/nested\n",
			"core/nested/nested.go": goFunctions("nested", "1"),
			"core/helpers_test.go":  "package core\n\nimport \"example.com/testutil\"\n\nfunc helper() { testutil.F() }\n",
		},
		goLibrary("core"),
		goLibrary("other"),
		goLibrary("testutil"),
		goModule("web", "", "core", "core.F()"),
		goModule("deepweb", "", "core/nested", "nested.F()"),
		goModule("solo", "\nrequire example.com/core v1.0.0\n", "core", "core.F()"),
	))
	ws.wantSelected("a function of a module of go.work", map[string]string{"core/core.go": goFunctions("core", "2")},
		map[string]string{"web": "TestCall", "other": "", "solo": ""})
	ws.wantSelected("a module nested in another", map[string]string{"core/nested/nested.go": goFunctions("nested", "2")},
		map[string]string{"deepweb": "TestCall", "web": ""})
	ws.wantSelected("the go.mod of a module that holds the imported one", map[string]string{"core/go.mod": "module example.com/core\n\ngo 1.27\n"},
		map[string]string{"web": "TestAlone TestCall", "deepweb": ""})
	ws.wantSelected("the go.mod of a module that only the tests of core import",
		map[string]string{"testutil/go.mod": "module example.com/testutil\n\ngo 1.27\n"},
		map[string]string{"core": "TestF TestG", "web": ""})
}

// pyProject returns a Python project, its files relative to dir.
func pyProject(dir string, files map[string]string) map[string]string {
	all := map[string]string{dir + "/pyproject.toml": ""}
	for name, content := range files {
		all[dir+"/"+name] = content
	}
	return all
}

// pyFunctions is a module of two functions: f returns n.
func pyFunctions(n string) string {
	return "def f():\n    return " + n + "\n\ndef g():\n    return 1\n"
}

func TestPythonProjects(t *testing.T) {
	r := newRepo(t)
	prices := func(tax, closed string) string {
		return "def tax():\n    return " + tax + "\n\ndef rate():\n    return 1\n\nclass Till:\n    def shut(self):\n        return " + closed + "\n"
	}
	base := func(n string) string {
		return "class Base:\n    def total(self):\n        return " + n + "\n"
	}
	child := func(n string) string {
		return "from base import Base\n\nclass Cart(Base):\n    def label(self):\n        return " + n + "\n"
	}
	r.commit(merged(
		pyProject("lib", map[string]string{"mylib.py": pyFunctions("1")}),
		pyProject("app", map[string]string{"test_app.py": "from mylib import f, g\n\ndef test_f():\n    f()\n\ndef test_g():\n    g()\n"}),

		pyProject("shop", map[string]string{"src/shop/__init__.py": "from .prices import tax, rate, Till\n", "src/shop/prices.py": prices("1", "1")}),
		pyProject("web", map[string]string{
			"test_web.py":  "from shop import tax, rate\n\ndef test_tax():\n    tax()\n\ndef test_rate():\n    rate()\n",
			"test_till.py": "import shop\n\ndef test_shut():\n    shop.Till.shut(None)\n",
		}),

		pyProject("glob", map[string]string{"globbed/__init__.py": "from ._impl import *\n", "globbed/_impl.py": pyFunctions("1")}),
		pyProject("globber", map[string]string{"test_globber.py": "from globbed import *\n\ndef test_f():\n    f()\n\ndef test_g():\n    g()\n"}),

		pyProject("pkg", map[string]string{"pack/__init__.py": "", "pack/core.py": pyFunctions("1"), "pack/gone.py": pyFunctions("1")}),
		pyProject("user", map[string]string{
			"test_core.py": "import pack.core\n\ndef test_f():\n    pack.core.f()\n\ndef test_g():\n    pack.core.g()\n",
			"test_gone.py": "from pack.gone import f\n\ndef test_gone():\n    f()\n",
		}),

		pyProject("kit", map[string]string{"base.py": base("1")}),
		pyProject("carts", map[string]string{
			"cart.py":      child("1"),
			"test_cart.py": "from cart import Cart\n\ndef test_make():\n    Cart()\n\ndef test_total():\n    Cart().total()\n\ndef test_label():\n    Cart().label()\n",
		}),

		// A file of no package, named like the library that it wraps.
		pyProject("wrapper", map[string]string{
			"adapters/mylib.py": "from mylib import f\n",
			"test_wrapper.py":   "from mylib import f\n\ndef test_wrapped():\n    f()\n",
		}),

		// Nothing imports kitfixtures: pytest loads it.
		pyProject("fixtures", map[string]string{"kitfixtures.py": "import pytest\n\ndef connect():\n    return 1\n\n@pytest.fixture\ndef db():\n    return connect()\n"}),
		pyProject("plugged", map[string]string{
			"tests/conftest.py": "pytest_plugins = [\"kitfixtures\"]\n",
			"tests/test_db.py":  "def test_db(db):\n    pass\n\ndef test_alone():\n    pass\n",
		}),

		pyProject("deep", map[string]string{"low.py": pyFunctions("1")}),
		pyProject("mid", map[string]string{"half.py": "from low import f\n\ndef use():\n    f()\n"}),
		pyProject("top", map[string]string{
			"test_top.py":    "from half import use\n\ndef test_use():\n    use()\n\ndef test_alone():\n    pass\n",
			"scripts/low.py": pyFunctions("1"),
		}),
	))

	r.wantSelected("the example of the issue", map[string]string{"lib/mylib.py": pyFunctions("2")},
		map[string]string{"app": "test_f", "wrapper": "test_wrapped", "web": "", "user": "", "carts": "", "top": ""})
	r.wantSelected("a re-export of a src layout", map[string]string{"shop/src/shop/prices.py": prices("2", "1")},
		map[string]string{"web": "test_tax", "app": ""})
	r.wantSelected("a method through a re-export", map[string]string{"shop/src/shop/prices.py": prices("1", "2")},
		map[string]string{"web": "test_shut"})
	r.wantSelected("a star re-export", map[string]string{"glob/globbed/_impl.py": pyFunctions("2")},
		map[string]string{"globber": "test_f", "app": ""})
	r.wantSelected("a dotted import", map[string]string{"pkg/pack/core.py": pyFunctions("2")},
		map[string]string{"user": "test_f"})
	r.wantSelected("a method of a base class", map[string]string{"kit/base.py": base("2")},
		map[string]string{"carts": "test_total"})
	// With a base from nowhere, any method of Cart could be called.
	r.wantSelected("a method of a child class", map[string]string{"carts/cart.py": child("2")},
		map[string]string{"carts": "test_label"})
	r.wantSelected("a fixture of a plugin",
		map[string]string{"fixtures/kitfixtures.py": "import pytest\n\ndef connect():\n    return 2\n\n@pytest.fixture\ndef db():\n    return connect()\n"},
		map[string]string{"plugged": "test_db", "app": ""})
	r.wantSelected("through a third project", map[string]string{"deep/low.py": pyFunctions("2")},
		map[string]string{"top": "test_use"})

	r.git("rm", "-q", "pkg/pack/gone.py")
	r.wantSelected("a deleted module", nil, map[string]string{"user": "test_gone"})
}

// pyLibrary is a library that two services use, with names that they have too.
var pyLibrary = map[string]string{
	"shared.py": "def f():\n    return 1\n\ndef reset():\n    return 1\n\ndef connect():\n    return 1\n\ndef open_db():\n    return 1\n",
	"conftest.py": `import pytest
from shared import reset, connect

@pytest.fixture(autouse=True)
def clean():
    reset()

@pytest.fixture
def client():
    return connect()
`,
	"shared_testing.py": "import pytest\nfrom shared import open_db\n\n@pytest.fixture\ndef db():\n    return open_db()\n",
	"app/__init__.py":   "",
	"app/models.py":     "def name():\n    return 1\n",
	"tests/__init__.py": "",
	"tests/fakes.py":    "from shared import f\n\nclass Fake:\n    def fetch(self):\n        f()\n        return 1\n",
	"tests/helpers.py":  "def make():\n    return 1\n",
	"tests/test_lib.py": "from shared import f\nfrom tests.helpers import make\n\ndef test_lib():\n    f()\n\ndef test_lib_helper():\n    make()\n",
}

// pyService is a service that uses pyLibrary.
var pyService = map[string]string{
	"app/__init__.py":  "",
	"app/models.py":    "def name():\n    return 1\n",
	"tests/helpers.py": "def make():\n    return 1\n",
	"tests/conftest.py": `import pytest

pytest_plugins = ["shared_testing"]

@pytest.fixture
def client():
    return None
`,
	"tests/test_service.py": `from shared import f
from helpers import make
from app.models import name

def test_shared():
    f()

def test_helper():
    make()

def test_models():
    name()

def test_client(client):
    pass

def test_db(db):
    pass
`,
}

func TestPythonProjectsApart(t *testing.T) {
	r := newRepo(t)
	// a has objects named client, db and cache in its app, and b modules of these
	// names.
	aService := merged(pyService, map[string]string{
		"app/__init__.py":     "from app.extensions import *\nfrom app.http import Client\n\nclient = Client()\ndb = SQLAlchemy()\n",
		"app/extensions.py":   "cache = {}\n",
		"app/users.py":        "from app import cache, db\n\ndef users():\n    return cache or db.session.all()\n",
		"tests/test_users.py": "from app.users import users\n\ndef test_users():\n    users()\n",
		"app/http.py":         "class Client:\n    def fetch(self):\n        return 1\n",
		"tests/test_http.py":  "import app\nfrom app import client\n\ndef test_fetch():\n    client.fetch()\n\ndef test_dotted():\n    app.client.fetch()\n",
	})
	bService := merged(pyService, map[string]string{"app/client.py": "", "app/db.py": "def session():\n    return 1\n", "app/cache.py": "def get():\n    return 1\n"})
	// c and d have their package in a folder, and a script in another.
	cService := map[string]string{
		"backend/app/__init__.py":   "db = object()\n",
		"backend/app/models.py":     "def name():\n    return 1\n",
		"backend/app/users.py":      "from app import db\n\ndef users():\n    return db\n",
		"scripts/tool.py":           "def run():\n    return 1\n",
		"backend/tests/test_app.py": "import tool\nfrom app.models import name\nfrom app.users import users\nfrom shared import f\n\ndef test_name():\n    f()\n    name()\n\ndef test_tool():\n    tool.run()\n\ndef test_users():\n    users()\n",
	}
	dService := merged(cService, map[string]string{"backend/app/db.py": "def session():\n    return 1\n"})
	r.commit(merged(
		pyProject("lib", pyLibrary),
		pyProject("a", aService),
		pyProject("b", bService),
		pyProject("c", cService),
		pyProject("d", dService),
		pyProject("alone", map[string]string{"test_alone.py": "def f():\n    return 1\n\ndef test_alone():\n    f()\n"}),
		// Only the tests of tooled use testutil.
		pyProject("testutil", map[string]string{"testutil.py": pyFunctions("1")}),
		pyProject("tooled", map[string]string{"tooled.py": pyFunctions("1"), "test_tooled.py": "from testutil import f\n\ndef test_tooled():\n    f()\n"}),
		pyProject("consumer", map[string]string{"test_consumer.py": "from tooled import g\n\ndef test_consumer():\n    g()\n"}),
		// frame reads the settings of whoever runs it.
		pyProject("frame", map[string]string{"frame.py": "def run():\n    from settings import name\n    name()\n"}),
		pyProject("one", map[string]string{"settings.py": pyLibrary["app/models.py"], "test_one.py": "from frame import run\n\ndef test_one():\n    run()\n"}),
		pyProject("two", map[string]string{"settings.py": pyLibrary["app/models.py"], "test_two.py": "from frame import run\n\ndef test_two():\n    run()\n"}),
	))

	// changed returns a file whose functions return something else.
	changed := func(project, name string, files map[string]string) map[string]string {
		return map[string]string{project + "/" + name: strings.ReplaceAll(files[name], "return 1", "return 2")}
	}
	// shared returns the shared module with one function changed.
	shared := func(function string) map[string]string {
		from := "def " + function + "():\n    return 1"
		return map[string]string{"lib/shared.py": strings.Replace(pyLibrary["shared.py"], from, from+" + 1", 1)}
	}
	r.wantSelected("a function of the library", shared("f"),
		map[string]string{"lib": "test_lib", "a": "test_shared", "b": "test_shared", "c": "test_name", "d": "test_name", "alone": ""})
	// The autouse fixture and the client fixture of the library are for its own tests.
	r.wantSelected("behind an autouse fixture of the library", shared("reset"),
		map[string]string{"lib": "test_lib test_lib_helper", "a": "", "b": ""})
	r.wantSelected("behind a fixture that the services have too", shared("connect"),
		map[string]string{"lib": "", "a": "", "b": ""})
	// shared_testing.py is no test code: its fixtures are for whoever uses the library.
	r.wantSelected("behind a fixture that the library offers", shared("open_db"),
		map[string]string{"lib": "", "a": "test_db", "b": "test_db"})
	r.wantSelected("a module of another service", changed("b", "app/models.py", pyService),
		map[string]string{"a": "", "b": "test_models"})
	r.wantSelected("a method of an object named like a module of another service", changed("a", "app/http.py", aService),
		map[string]string{"a": "test_dotted test_fetch", "b": ""})
	r.wantSelected("a module of another service named like an object of this one", changed("b", "app/db.py", bService),
		map[string]string{"a": "", "b": ""})
	r.wantSelected("a module of another service named like what a star import brings", changed("b", "app/cache.py", bService),
		map[string]string{"a": "", "b": ""})
	r.wantSelected("the pyproject.toml of another service", map[string]string{"b/pyproject.toml": "[project]\n"},
		map[string]string{"a": "", "lib": ""})
	r.wantSelected("a method of a fake of the library", changed("lib", "tests/fakes.py", pyLibrary),
		map[string]string{"a": "", "b": ""})
	r.wantSelected("a package in a folder", changed("c", "backend/app/models.py", cService),
		map[string]string{"a": "", "c": "test_name", "d": ""})
	r.wantSelected("a script", changed("c", "scripts/tool.py", cService),
		map[string]string{"c": "test_tool", "d": ""})
	r.wantSelected("a module named like an object of a package in a folder", map[string]string{"d/pyproject.toml": "[project]\n"},
		map[string]string{"a": "", "c": ""})
	r.wantSelected("a module of the library", changed("lib", "app/models.py", pyLibrary),
		map[string]string{"a": "", "b": "", "c": ""})
	// The library has a package named tests, a service has a folder of this name.
	r.wantSelected("a helper of a service", changed("a", "tests/helpers.py", pyService),
		map[string]string{"lib": "", "a": "test_helper", "b": ""})
	r.wantSelected("a helper of the library", changed("lib", "tests/helpers.py", pyLibrary),
		map[string]string{"lib": "test_lib_helper", "a": "", "b": ""})
	r.wantSelected("the pyproject.toml of what the tests of a library use", map[string]string{"testutil/pyproject.toml": "[project]\n"},
		map[string]string{"tooled": "test_tooled", "consumer": ""})
	r.wantSelected("a module that a library imports from the service that runs it",
		changed("two", "settings.py", map[string]string{"settings.py": pyLibrary["app/models.py"]}),
		map[string]string{"one": "", "two": "test_two"})
}

func TestProjectWideFiles(t *testing.T) {
	py := newRepo(t)
	py.commit(merged(
		pyProject("lib", map[string]string{
			"mylib.py":    pyFunctions("1"),
			"conftest.py": "import pytest\n\n@pytest.fixture\ndef rows():\n    return open(\"rows.csv\")\n",
			"pytest.ini":  "[pytest]\n",
			"tox.ini":     "[tox]\n",
			"rows.csv":    "1\n",
			"test_lib.py": "def test_lib():\n    pass\n",
		}),
		pyProject("app", map[string]string{"test_app.py": "from mylib import f\n\ndef test_f():\n    f()\n\ndef test_alone():\n    pass\n"}),
		pyProject("other", map[string]string{"test_other.py": "def test_other():\n    pass\n"}),
	))
	for _, c := range []struct{ file, content string }{
		{"conftest.py", "import pytest\n"},
		{"pytest.ini", "[pytest]\naddopts = -q\n"},
		{"tox.ini", "[tox]\nskipsdist = true\n"},
		{"rows.csv", "2\n"}, // conftest.py names it
		{"tests/requirements.txt", "pytest\n"},
	} {
		py.wantSelected("the "+c.file+" of a used project", map[string]string{"lib/" + c.file: c.content},
			map[string]string{"lib": "test_lib", "app": "", "other": ""})
	}
	py.wantSelected("the pyproject.toml of a used project", map[string]string{"lib/pyproject.toml": "[project]\n"},
		map[string]string{"lib": "test_lib", "app": "test_alone test_f", "other": ""})

	ws := newRepo(t)
	// loose is not listed: a change that unlists a module still has to run it.
	ws.commit(merged(
		map[string]string{
			"go.mod":       "module example.com/root\n",
			"root_test.go": "package root\n\nimport \"testing\"\n\nfunc TestRoot(t *testing.T) {}\n",
			"ws/go.work":   "go 1.27\n\nuse (\n\t./core\n\t./web\n)\n",
		},
		goLibrary("ws/core"),
		goLibrary("ws/loose"),
		goModule("ws/web", "", "core", "core.F()"),
		goModule("cli", "\nreplace example.com/core => ../ws/core\n", "core", "core.F()"),
	))
	for _, c := range []struct{ file, content string }{
		{"ws/go.work", "go 1.27\n\nuse ./core\n"},
		{"ws/go.work.sum", "example.com/dep v1.0.0 h1:x\n"},
	} {
		ws.wantSelected(c.file, map[string]string{c.file: c.content},
			map[string]string{"ws/core": "TestF TestG", "ws/loose": "TestF TestG", "ws/web": "TestAlone TestCall", "cli": "", ".": ""})
	}
	ws.wantSelected("the go.mod of a used module", map[string]string{"ws/core/go.mod": "module example.com/core\n\ngo 1.27\n"},
		map[string]string{"ws/core": "TestF TestG", "ws/loose": "", "ws/web": "TestAlone TestCall", "cli": "TestAlone TestCall", ".": ""})
}

// The app and the library both have a src/run.py with a function f, and the
// recording of the app says that only test_own runs the one of the app.
func TestPythonRecordingOfAnotherProject(t *testing.T) {
	r := newRepo(t)
	run := func(n string) string { return "def f():\n    return " + n + "\n" }
	first := r.commit(merged(
		pyProject("lib", map[string]string{"src/run.py": run("1"), "src/mylib.py": "from run import f\n\ndef use():\n    f()\n"}),
		pyProject("app", map[string]string{
			"src/run.py":  run("1"),
			"test_app.py": "from mylib import use\nfrom run import f\n\ndef test_own():\n    f()\n\ndef test_named():\n    assert f\n\ndef test_lib():\n    use()\n",
		}),
	))
	test := func(name string) lang.Test { return lang.Test{File: "test_app.py", Name: name} }
	rec := &recording.File{Commit: first, Projects: []recording.Project{{Root: "app", Language: "python", Recording: &lang.Recording{
		Tests:     []lang.Test{test("test_own"), test("test_named"), test("test_lib")},
		Functions: map[string][]int{"src.run.f": {0}, "test_app.test_own": {0}, "test_app.test_named": {1}, "test_app.test_lib": {2}},
	}}}}
	for _, c := range []struct{ changed, want string }{
		{"app/src/run.py", "test_own"},
		{"lib/src/run.py", "test_lib"},
	} {
		r.commit(map[string]string{c.changed: run("2")})
		res, err := Select(r.Repo, first, []lang.Adapter{python.Adapter{}}, lang.Options{}, rec)
		if err != nil {
			t.Fatal(err)
		}
		r.git("reset", "-q", "--hard", first)
		app := res.Projects[0]
		if got := names(app.Tests); got != c.want {
			t.Errorf("%s: selected %q, want %q", c.changed, got, c.want)
		}
		if got := names(app.Stale); got != c.want {
			t.Errorf("%s: stale %q, want %q", c.changed, got, c.want)
		}
	}
}

// shopCore is the library of the package shop-core, total returning n.
func shopCore(n string) string {
	return "pub fn total() -> u32 { " + n + " }\npub fn rate() -> u32 { 1 }\n"
}

// twoTests is a module of two tests, t_total and t_rate, which each call a path.
func twoTests(total, rate string) string {
	return "#[test]\nfn t_total() { " + total + "(); }\n#[test]\nfn t_rate() { " + rate + "(); }\n"
}

// workspaceRoot is the manifest of a workspace that gives a dependency to its
// members, core and app.
func workspaceRoot(dependency string) string {
	return "[workspace]\nmembers = [\"core\", \"app\"]\n[workspace.dependencies]\n" + dependency + "\n"
}

func TestCrateNamedByItsUser(t *testing.T) {
	const (
		app    = "[package]\nname = \"app\"\n"
		taxes  = "taxes = { package = \"shop-core\", path = \"../core\" }\n"
		viaMid = app + "[dependencies]\nmid = { path = \"../mid\" }\n"
	)
	// mid renames shop-core and gives it, and one of its functions, to app.
	mid := map[string]string{
		"mid/Cargo.toml": "[package]\nname = \"mid\"\n[dependencies]\n" + taxes,
		"mid/src/lib.rs": "pub use taxes;\npub use taxes::total as sum;\npub use taxes::rate as per;\n",
	}
	uses := func(code string) map[string]string {
		return map[string]string{"app/Cargo.toml": app + "[dependencies]\n" + taxes, "app/src/lib.rs": code}
	}
	for _, c := range []struct {
		name  string
		files map[string]string
	}{
		{"the example of the issue", uses(twoTests("taxes::total", "taxes::rate"))},
		{"a dev-dependency of a target", map[string]string{
			"app/Cargo.toml":  app + "[target.'cfg(unix)'.dev-dependencies]\n" + taxes,
			"app/src/lib.rs":  "",
			"app/tests/it.rs": twoTests("taxes::total", "taxes::rate"),
		}},
		{"a use of the items", uses("use taxes::total;\nuse taxes::rate;\n" + twoTests("total", "rate"))},
		{"a use of the crate under an alias", uses("use taxes as t;\n" + twoTests("t::total", "t::rate"))},
		{"a use of everything", uses("use taxes::*;\n" + twoTests("total", "rate"))},
		{"an extern crate under an alias", uses("extern crate taxes as t;\n" + twoTests("t::total", "t::rate"))},
		{"a crate re-exported in between", merged(mid, map[string]string{
			"app/Cargo.toml": viaMid, "app/src/lib.rs": twoTests("mid::taxes::total", "mid::taxes::rate"),
		})},
		{"an item re-exported in between", merged(mid, map[string]string{
			"app/Cargo.toml": viaMid, "app/src/lib.rs": twoTests("mid::sum", "mid::per"),
		})},
		{"renamed in the workspace", map[string]string{
			"Cargo.toml":     workspaceRoot("taxes = { package = \"shop-core\", path = \"core\" }"),
			"app/Cargo.toml": app + "[dependencies]\ntaxes = { workspace = true }\n",
			"app/src/lib.rs": twoTests("taxes::total", "taxes::rate"),
		}},
		{"renamed in a workspace that the crate names", map[string]string{
			"root/Cargo.toml": "[workspace]\nmembers = [\"../app\"]\n[workspace.dependencies]\ntaxes = { package = \"shop-core\", path = \"../core\" }\n",
			"app/Cargo.toml":  app + "workspace = \"../root\"\n[dependencies]\ntaxes = { workspace = true }\n",
			"app/src/lib.rs":  twoTests("taxes::total", "taxes::rate"),
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRepo(t)
			r.commit(merged(map[string]string{
				"core/Cargo.toml": "[package]\nname = \"shop-core\"\n",
				"core/src/lib.rs": shopCore("1"),
			}, c.files))
			r.wantSelected("a function of the renamed crate", map[string]string{"core/src/lib.rs": shopCore("2")},
				map[string]string{"app": "t_total"})
		})
	}
}

func TestCrateNamedByItsLibrary(t *testing.T) {
	// shared is the entry of [workspace.dependencies], "" without a workspace.
	for _, c := range []struct{ name, shared, dependency, crate string }{
		{"not renamed", "", "shop-core = { path = \"../core\" }", "pricing"},
		{"renamed by its user", "", "taxes = { package = \"shop-core\", path = \"../core\" }", "taxes"},
		// cargo calls it by its package then, not by the name of its library.
		{"with a package equal to its key", "", "shop-core = { package = \"shop-core\", path = \"../core\" }", "shop_core"},
		{"renamed in the workspace", "taxes = { package = \"shop-core\", path = \"core\" }", "taxes.workspace = true", "taxes"},
		{"taken from the workspace", "shop-core = { path = \"core\" }", "shop-core.workspace = true", "pricing"},
	} {
		t.Run(c.name, func(t *testing.T) {
			files := map[string]string{
				"core/Cargo.toml": "[package]\nname = \"shop-core\"\n[lib]\nname = \"pricing\"\n",
				"core/src/lib.rs": shopCore("1"),
				"app/Cargo.toml":  "[package]\nname = \"app\"\n[dependencies]\n" + c.dependency + "\n",
				"app/src/lib.rs":  twoTests(c.crate+"::total", c.crate+"::rate"),
			}
			if c.shared != "" {
				files["Cargo.toml"] = workspaceRoot(c.shared)
			}
			r := newRepo(t)
			r.commit(files)
			r.wantSelected("a function of the library", map[string]string{"core/src/lib.rs": shopCore("2")},
				map[string]string{"app": "t_total"})
		})
	}
}

func TestManifestOfARenamedCrate(t *testing.T) {
	r := newRepo(t)
	r.commit(map[string]string{
		"Cargo.toml":       "[workspace]\nmembers = [\"core\", \"app\", \"other\"]\n[workspace.dependencies]\ntaxes = { package = \"shop-core\", path = \"core\" }\n",
		"core/Cargo.toml":  "[package]\nname = \"shop-core\"\n",
		"core/src/lib.rs":  shopCore("1"),
		"app/Cargo.toml":   "[package]\nname = \"app\"\n[dependencies]\ntaxes.workspace = true\n",
		"app/src/lib.rs":   twoTests("taxes::total", "taxes::rate"),
		"other/Cargo.toml": "[package]\nname = \"other\"\n",
		"other/src/lib.rs": "pub fn total() {}\n#[test]\nfn t_other() { total(); }\n",
	})
	r.wantSelected("a new version", map[string]string{"core/Cargo.toml": "[package]\nname = \"shop-core\"\nversion = \"2.0.0\"\n"},
		map[string]string{"app": "t_rate t_total", "other": ""})
}

// app calls shop-core `taxes`, the name of another crate, which shop uses. shop
// depends on app, so that the names of all these crates are resolved together.
func TestCratesKeptApart(t *testing.T) {
	r := newRepo(t)
	r.commit(map[string]string{
		"core/Cargo.toml":  "[package]\nname = \"shop-core\"\n",
		"core/src/lib.rs":  shopCore("1"),
		"taxes/Cargo.toml": "[package]\nname = \"taxes\"\n",
		"taxes/src/lib.rs": shopCore("1"),
		"app/Cargo.toml":   "[package]\nname = \"app\"\n[dependencies]\ntaxes = { package = \"shop-core\", path = \"../core\" }\n",
		"app/src/lib.rs":   twoTests("taxes::total", "taxes::rate"),
		"shop/Cargo.toml":  "[package]\nname = \"shop\"\n[dependencies]\ntaxes = { path = \"../taxes\" }\napp = { path = \"../app\" }\n",
		"shop/src/lib.rs":  twoTests("taxes::total", "taxes::rate"),
	})
	r.wantSelected("the renamed crate", map[string]string{"core/src/lib.rs": shopCore("2")},
		map[string]string{"app": "t_total", "shop": ""})
	r.wantSelected("the crate that has the name", map[string]string{"taxes/src/lib.rs": shopCore("2")},
		map[string]string{"app": "", "shop": "t_total"})
}
