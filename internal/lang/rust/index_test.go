package rust

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ImFlog/affected/internal/lang"
)

const indexed = `struct Cart;
struct Order;
trait Price { fn total(&self); }
impl Price for Cart { fn total(&self) {} }
impl Order { fn total(&self) {} }
fn on_trait(p: &dyn Price) { p.total(); }
fn on_order(o: &Order) { o.total(); }
fn unknown() { x.total(); }
`

// message encodes protobuf fields: an int is a varint, the rest is bytes.
func message(fields ...any) []byte {
	var out []byte
	for i := 0; i < len(fields); i += 2 {
		num := fields[i].(int)
		switch v := fields[i+1].(type) {
		case int:
			out = binary.AppendUvarint(binary.AppendUvarint(out, uint64(num<<3)), uint64(v))
		case []byte:
			out = binary.AppendUvarint(binary.AppendUvarint(out, uint64(num<<3|2)), uint64(len(v)))
			out = append(out, v...)
		case string:
			out = append(out, message(num, []byte(v))...)
		}
	}
	return out
}

func TestIndex(t *testing.T) {
	// The occurrence of symbol on the first `total` of a line.
	at := func(line int, symbol string, roles int) []byte {
		col := strings.Index(strings.Split(indexed, "\n")[line], "total")
		rng := []byte{byte(line), byte(col), byte(col + 5)}
		return message(1, rng, 2, symbol, 3, roles)
	}
	doc := message(1, "src/lib.rs", 6, 1,
		2, at(2, "Price#total().", 1),
		2, at(3, "impl#[Cart][Price]total().", 1),
		2, at(4, "impl#[Order]total().", 1),
		2, at(5, "Price#total().", 0),
		2, at(6, "impl#[Order]total().", 0))
	file := filepath.Join(t.TempDir(), "index.scip")
	if err := os.WriteFile(file, message(2, doc), 0o600); err != nil {
		t.Fatal(err)
	}

	f, err := Adapter{}.Parse("src/lib.rs", `{"Lib":"shop","LibPath":"src/lib.rs"}`, []byte(indexed))
	if err != nil {
		t.Fatal(err)
	}
	if err := (Adapter{SCIP: file}).Index(".", ".", map[string]*lang.File{"src/lib.rs": f}); err != nil {
		t.Fatal(err)
	}
	Adapter{}.Link([]*lang.File{f})

	// uses reports whether caller reaches one of the names callee provides.
	symbol := func(name string) lang.Symbol {
		i := slices.IndexFunc(f.Symbols, func(s lang.Symbol) bool { return s.Name == name })
		if i < 0 {
			t.Fatalf("no symbol %s", name)
		}
		return f.Symbols[i]
	}
	uses := func(caller, callee string) bool {
		provides := symbol(callee).Provides
		return slices.ContainsFunc(symbol(caller).Refs, func(r lang.Ref) bool { return slices.Contains(provides, r) })
	}
	cart, order := "<Cart as Price>::total", "Order::total"
	for _, c := range []struct {
		caller, callee string
		want           bool
	}{
		{"on_trait", cart, true}, // through the trait
		{"on_trait", order, false},
		{"on_order", order, true},
		{"on_order", cart, false},
		{"unknown", order, true}, // not in the index: by name
		{"unknown", cart, true},
	} {
		if got := uses(c.caller, c.callee); got != c.want {
			t.Errorf("%s uses %s = %v, want %v", c.caller, c.callee, got, c.want)
		}
	}
}
