package golang

import (
	"slices"
	"testing"

	"github.com/ImFlog/affected/internal/lang"
)

const src = `package cart

import "example.com/shop/pricing"

type Item struct{ Price int }

func (i Item) Cost() int { return i.Price }

// Total adds tax.
func Total(items []Item) int {
	return pricing.Tax(len(items)) + items[0].Cost()
}
`

func parse(t *testing.T, rel, code string) map[string]lang.Symbol {
	t.Helper()
	f, err := Adapter{}.Parse(rel, "example.com/shop", []byte(code))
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
	syms := parse(t, "cart/cart.go", src)
	for _, name := range []string{"Item", "Item.Cost", "Total"} {
		if _, ok := syms[name]; !ok {
			t.Errorf("symbol %s not found", name)
		}
	}
	refs := syms["Total"].Refs
	for _, want := range []lang.Ref{
		{Scope: "example.com/shop/pricing", Name: "Tax"},
		{Scope: "example.com/shop/cart", Name: "Item"},
		{Scope: lang.AnyMethod, Name: "Cost"},
	} {
		if !slices.Contains(refs, want) {
			t.Errorf("Total does not reference %v; refs = %v", want, refs)
		}
	}
}

func TestHashIgnoresCommentsAndFormatting(t *testing.T) {
	a := parse(t, "p/p.go", "package p\n\nfunc F() int { return 1 }\n")
	b := parse(t, "p/p.go", "package p\n\n// F returns one.\nfunc F() int {\n\t// one\n\n\treturn 1\n}\n")
	c := parse(t, "p/p.go", "package p\n\nfunc F() int { return 2 }\n")
	if a["F"].Hash != b["F"].Hash {
		t.Error("a comment or a line break changed the hash")
	}
	if a["F"].Hash == c["F"].Hash {
		t.Error("a code change did not change the hash")
	}
}

func TestDetectsTests(t *testing.T) {
	code := "package p\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n\nfunc helper() {}\n"
	if !parse(t, "p/p_test.go", code)["TestA"].IsTest {
		t.Error("TestA in a _test.go file is not a test")
	}
	if parse(t, "p/p_test.go", code)["helper"].IsTest || parse(t, "p/p.go", code)["TestA"].IsTest {
		t.Error("a non-test was detected as a test")
	}
}
