package selector

import (
	"strings"
	"testing"

	"github.com/ImFlog/needtest/internal/lang"
	"github.com/ImFlog/needtest/internal/lang/golang"
	"github.com/ImFlog/needtest/internal/lang/python"
	"github.com/ImFlog/needtest/internal/lang/rust"
)

// selected returns the tests of each project, after a change.
func (r repoFixture) selected(change map[string]string) map[string]string {
	base := r.git("rev-parse", "HEAD")
	r.commit(change)
	defer r.git("reset", "-q", "--hard", base)
	res, err := Select(r.Repo, base, []lang.Adapter{golang.Adapter{}, python.Adapter{}, rust.Adapter{}}, false, nil)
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
