package selector

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ImFlog/needtest/internal/lang"
	"github.com/ImFlog/needtest/internal/lang/python"
	"github.com/ImFlog/needtest/internal/recording"
)

var pyShop = map[string]string{
	"pyproject.toml":       "[project]\nname = \"shop\"\n[tool.pytest.ini_options]\npythonpath = [\"src\"]\n",
	"src/shop/data.txt":    "a\n",
	"src/shop/__init__.py": "from .cart import Cart\n",
	"src/shop/rules.py": `RATE = 2

def register(f):
    return f

def seed():
    return 1

def serve():
    return 1

def close():
    return 1

def cases():
    return [1]

def child():
    return 1

def forked():
    return 1

def rate():
    return RATE

def text():
    return open(__file__.replace("rules.py", "data.txt")).read()

def unused():
    return 1

@register
def hook():
    return 1
`,
	"src/shop/cart.py": `from . import rules

class Cart:
    def __init__(self):
        self.items = []

    def add(self, item):
        self.items.append(item)
        if item == "rare":
            self.rare()

    def rare(self):
        return rules.hook()

    def total(self):
        return rules.rate() * len(self.items)
`,
	"tests/conftest.py": `import pytest
from shop import rules

@pytest.fixture(scope="session")
def server():
    yield rules.serve()
    rules.close()
`,
	"tests/test_a.py": `import multiprocessing
import subprocess
import sys

import pytest
from shop import Cart, rules

@pytest.fixture
def cart():
    c = Cart()
    c.items = [rules.seed()]
    return c

def test_add():
    c = Cart()
    c.add("x")

def test_rare():
    Cart().add("rare")

def test_total(cart):
    assert cart.total() == 2

def test_first(server):
    assert server

def test_second(server):
    assert server

def test_dynamic(request):
    assert request.getfixturevalue("server")

def test_child():
    subprocess.run([sys.executable, "-c", "import sys; sys.path.insert(0, 'src'); from shop import rules; rules.child()"], check=True)

def test_fork():
    p = multiprocessing.get_context("fork").Process(target=rules.forked)
    p.start()
    p.join()
    assert p.exitcode == 0

def test_text():
    assert rules.text()

class TestClass:
    def test_one(self):
        assert rules.hook()
`,
	"tests/test_b.py": `import pytest
from shop import rules

CASES = rules.cases()

@pytest.mark.parametrize("n", CASES)
def test_case(n):
    assert n

def test_other():
    pass

@pytest.mark.skip
def test_skipped():
    rules.seed()

def test_fails():
    assert rules.rate() == 3
`,
}

// Each function is changed alone: the tests selected are those that ran it.
func TestRecordPython(t *testing.T) {
	r := newRepo(t)
	first := r.commit(pyShop)
	collect := func(rec *recording.File) (*recording.File, int) {
		t.Helper()
		res, err := Select(r.Repo, "HEAD", []lang.Adapter{python.Adapter{}}, lang.Options{}, rec)
		if err != nil {
			t.Fatal(err)
		}
		p := res.Projects[0]
		out, again, err := p.Collect(r.Root, 1, func(int, int) {})
		var cannot lang.CannotRecord
		if errors.As(err, &cannot) {
			t.Skip(cannot)
		}
		if err != nil {
			t.Fatal(err)
		}
		return &recording.File{Commit: r.git("rev-parse", "HEAD"), Projects: []recording.Project{{Root: ".", Language: "python", Recording: out}}}, again
	}
	rec, again := collect(nil)
	if again != 14 {
		t.Errorf("recorded %d tests, want 14", again)
	}
	if out := r.git("status", "--porcelain", "--untracked-files=all"); strings.Contains(out, "coverage") {
		t.Errorf("files left in the project: %s", out)
	}
	unknown := []lang.Test{}
	for _, i := range rec.Projects[0].Unknown {
		unknown = append(unknown, rec.Projects[0].Tests[i])
	}
	if got := names(unknown); got != "test_fails test_skipped" {
		t.Errorf("not recorded: %s", got)
	}

	// The tests that failed or were skipped are selected from the code.
	rules, cart := "src/shop/rules.py", "src/shop/cart.py"
	for _, c := range []struct{ what, file, old, new, want string }{
		{"a method that a test could reach but does not run", cart, "def rare(self):\n        return rules.hook()", "def rare(self):\n        return rules.hook() + 1", "test_rare"},
		{"a method", cart, "* len(self.items)", "* sum(1 for _ in self.items)", "test_total"},
		{"the helper of a fixture", rules, "def seed():\n    return 1", "def seed():\n    return 1 + 0", "test_skipped test_total"},
		{"the helper of a shared fixture", rules, "def serve():\n    return 1", "def serve():\n    return 2", "test_dynamic test_first test_second"},
		{"a file that loads", rules, "def cases():\n    return [1]", "def cases():\n    return [2]", "test_case test_fails test_other test_skipped"},
		{"a child process", rules, "def child():\n    return 1", "def child():\n    return 2", "test_child"},
		{"a forked process", rules, "def forked():\n    return 1", "def forked():\n    return 2", "test_fork"},
		{"a constant", rules, "RATE = 2", "RATE = 1 + 1", "test_fails test_total"},
		{"a decorator, which runs when the module loads", rules, "def register(f):\n    return f", "def register(f):\n    return f or None", "TestClass test_add test_rare"},
		{"a function that no test runs", rules, "def unused():\n    return 1", "def unused():\n    return 2", ""},
		{"a data file", "src/shop/data.txt", "a", "b", "test_text"},
	} {
		src := pyShop[c.file]
		changed := strings.Replace(src, c.old, c.new, 1)
		if changed == src {
			t.Fatalf("%s: nothing changed", c.what)
		}
		write := func(s string) {
			if err := os.WriteFile(filepath.Join(r.Root, c.file), []byte(s), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		write(changed)
		res, err := Select(r.Repo, first, []lang.Adapter{python.Adapter{}}, lang.Options{}, rec)
		write(src)
		if err != nil {
			t.Fatal(err)
		}
		if got := names(res.Projects[0].Tests); got != c.want {
			t.Errorf("%s: selected %q, want %q", c.what, got, c.want)
		}
	}

	// register runs when the module loads: it belongs to no test.
	if p := rec.Projects[0]; p.Functions["src.shop.rules.register"] != nil || len(p.Outside) == 0 {
		t.Errorf("register is recorded as %v, outside: %v", p.Functions["src.shop.rules.register"], p.Outside)
	}

	// Again after a change to one method: only the tests that it can affect.
	r.commit(map[string]string{cart: strings.Replace(pyShop[cart], "* len(self.items)", "* sum(1 for _ in self.items)", 1)})
	rec, again = collect(rec)
	if again != 3 { // test_total, and those with no recording
		t.Errorf("recorded %d tests again, want 3", again)
	}
	if ran := rec.Projects[0].Functions["src.shop.cart.Cart.rare"]; len(ran) != 1 {
		t.Errorf("rare lost its recording: %v", ran)
	}
}
