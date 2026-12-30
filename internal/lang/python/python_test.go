package python

import (
	"slices"
	"testing"

	"github.com/ImFlog/needtest/internal/lang"
)

func parse(t *testing.T, rel, code string) map[string]lang.Symbol {
	t.Helper()
	f, err := Adapter{}.Parse(rel, "", []byte(code))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]lang.Symbol{}
	for _, s := range f.Symbols {
		out[s.Name] = s
	}
	return out
}

func TestParseSymbolsAndRefs(t *testing.T) {
	code := `import shop.text
from shop import pricing
from shop.cart import total as cart_total
from . import helpers

RATE = 2


class Basket:
    def add(self, item):
        self.items.append(item)


def checkout(items):
    b = Basket()
    b.add(items)
    return pricing.tax(cart_total(items)) + helpers.fee() + len(shop.text.slugify("x")) * RATE
`
	syms := parse(t, "shop/checkout.py", code)
	for _, name := range []string{"RATE", "Basket", "checkout"} {
		if _, ok := syms[name]; !ok {
			t.Errorf("symbol %s not found", name)
		}
	}
	refs := syms["checkout"].Refs
	for _, want := range []lang.Ref{
		{Scope: "shop.pricing", Name: "tax"},
		{Scope: "shop.cart", Name: "total"},
		{Scope: "shop.helpers", Name: "fee"},
		{Scope: "shop.text", Name: "slugify"},
		{Scope: "shop.checkout", Name: "Basket"},
		{Scope: "shop.checkout", Name: "RATE"},
		{Scope: lang.AnyMethod, Name: "add"},
	} {
		if !slices.Contains(refs, want) {
			t.Errorf("checkout does not reference %v; refs = %v", want, refs)
		}
	}
	if !slices.Contains(syms["Basket.add"].Provides, lang.Ref{Scope: lang.AnyMethod, Name: "add"}) {
		t.Error("Basket.add does not provide the method add")
	}
}

func TestHashIgnoresComments(t *testing.T) {
	a := parse(t, "m.py", "def f():\n    return 1\n")
	b := parse(t, "m.py", "def f():\n    # one\n\n    return 1\n")
	c := parse(t, "m.py", "def f():\n    return 2\n")
	if a["f"].Hash != b["f"].Hash {
		t.Error("a comment or a blank line changed the hash")
	}
	if a["f"].Hash == c["f"].Hash {
		t.Error("a code change did not change the hash")
	}
	d, _ := Adapter{}.Parse("m.py", "", []byte("def __getattr__(name):\n    return 1\n"))
	e, _ := Adapter{}.Parse("m.py", "", []byte("def __getattr__(name):\n    return 2\n"))
	if d.RestHash == e.RestHash {
		t.Error("the __getattr__ of a module does not count for the whole module")
	}
}

func TestDetectsTests(t *testing.T) {
	code := "def test_a():\n    pass\n\n\ndef helper():\n    pass\n"
	if !parse(t, "tests/test_m.py", code)["test_a"].IsTest {
		t.Error("test_a in a test file is not a test")
	}
	if parse(t, "tests/test_m.py", code)["helper"].IsTest || parse(t, "shop/m.py", code)["test_a"].IsTest {
		t.Error("a non-test was detected as a test")
	}
}

func TestStrings(t *testing.T) {
	syms := parse(t, "tests/test_docs.py", "\"\"\"Reads x.md.\"\"\"\n\n# y.md\ndef test_docs(name):\n    \"\"\"Reads z.md.\"\"\"\n    assert open('a.md') and open(f\"docs/{name}.md\")\n")
	if got, want := syms["test_docs"].Strings, []string{"a.md", "docs/{name}.md"}; !slices.Equal(got, want) {
		t.Errorf("test_docs: %q, want %q", got, want)
	}
}

// reached returns the symbols that depend on one, itself included, by name.
func reached(t *testing.T, sources map[string]string, from string) map[string]bool {
	t.Helper()
	var files []*lang.File
	for rel, src := range sources {
		f, err := Adapter{}.Parse(rel, "", []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	Adapter{}.Link([]lang.Project{{Files: files}})
	out := map[string]bool{from: true}
	names := map[lang.Ref]bool{}
	for grew := true; grew; {
		grew = false
		for _, f := range files {
			for _, s := range f.Symbols {
				if !out[s.Name] && slices.ContainsFunc(s.Refs, func(r lang.Ref) bool { return names[r] }) {
					out[s.Name] = true
				}
				if out[s.Name] {
					for _, r := range s.Provides {
						grew = grew || !names[r]
						names[r] = true
					}
				}
			}
		}
	}
	return out
}

func TestMethodsAreTrackedApart(t *testing.T) {
	sources := map[string]string{
		"src/shop/__init__.py": "from .cart import Cart as Cart\nfrom .cart import current\n",
		"src/shop/cart.py": `import threading
from abc import ABC
from other import register

def checked(f):
    def wrapper(*args): return f(*args)
    return wraps(f)(wrapper)

hooks = []
def kept(f):
    hooks.append(f)
    return f

class Base(ABC):
    def total(self): return 0
    def run(self): pass

class Cart(Base):
    RATE = 2
    def __init__(self): self.reset()
    def reset(self): pass
    def total(self): return self.rate()
    def rate(self): return self.RATE
    def label(self): return "x"
    def _size(self): return 1
    size = property(_size)
    @register
    def hook(self): pass
    @checked
    def ship(self): pass
    @kept
    def bill(self): pass
    @classmethod
    def empty(cls): return cls()

class Job(threading.Thread):
    def run(self): pass

class Visitor:
    def visit(self, kind): return getattr(self, "visit_" + kind)()

class Printer(Visitor):
    def visit_item(self): pass

class Plain:
    def one(self): pass
    def two(self): pass

current = Cart()

def pick(kind): return getattr(Plain(), kind)()
def named(): return getattr(object(), "two")
`,
		"tests/test_cart.py": `import shop
from shop import Cart, current
from shop.cart import Job, Printer, pick, named

def test_make(): Cart()
def test_total(c): assert c.total() == 0
def test_label(): current.label()
def test_empty(): shop.Cart.empty()
def test_job(): Job().start()
def test_visit(): Printer().visit("item")
def test_pick(): pick("one")
def test_named(): named()
`,
	}
	all := []string{"test_make", "test_total", "test_label", "test_empty", "test_job", "test_visit", "test_pick", "test_named"}
	for from, want := range map[string][]string{
		"Cart.label":         {"test_label"},
		"Cart.rate":          {"test_total"},
		"Cart.empty":         {"test_empty"},
		"Cart.reset":         {"test_make", "test_total", "test_label", "test_empty"}, // __init__ calls it
		"Cart._size":         {"test_make", "test_total", "test_label", "test_empty"}, // the class body names it
		"Cart.hook":          {"test_make", "test_total", "test_label", "test_empty"}, // a decorator may keep it
		"Cart.bill":          {"test_make", "test_total", "test_label", "test_empty"},
		"Cart.ship":          {},
		"Cart":               {"test_make", "test_total", "test_label", "test_empty"},
		"Job.run":            {"test_job"},   // Thread calls it
		"Printer.visit_item": {"test_visit"}, // found by a computed name
		"Plain.one":          {"test_pick"},
		"Plain.two":          {"test_pick", "test_named"},
	} {
		got := reached(t, sources, from)
		for _, name := range all {
			if got[name] != slices.Contains(want, name) {
				t.Errorf("%s reaches %s: %v, want %v", from, name, got[name], !got[name])
			}
		}
	}
}
