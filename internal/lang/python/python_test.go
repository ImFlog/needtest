package python

import (
	"slices"
	"testing"

	"github.com/ImFlog/affected/internal/lang"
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
	if !slices.Contains(syms["Basket"].Provides, lang.Ref{Scope: lang.AnyMethod, Name: "add"}) {
		t.Error("Basket does not provide its method add")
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
