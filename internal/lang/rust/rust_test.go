package rust

import (
	"fmt"
	"slices"
	"testing"

	"github.com/ImFlog/affected/internal/lang"
)

const manifest = `[package]
name = "my-shop"
[[bin]]
name = "shop"
path = "src/main.rs"
`

// load parses and links a small crate: path -> source.
func load(t *testing.T, sources map[string]string) map[string]*lang.File {
	t.Helper()
	m := Adapter{}.Meta(func(name string) ([]byte, error) {
		if name == "Cargo.toml" {
			return []byte(manifest), nil
		}
		if src, ok := sources[name]; ok {
			return []byte(src), nil
		}
		return nil, fmt.Errorf("no %s", name)
	})
	files := map[string]*lang.File{}
	var all []*lang.File
	for rel, src := range sources {
		f, err := Adapter{}.Parse(rel, m, []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		files[rel] = f
		all = append(all, f)
	}
	Adapter{}.Link(all)
	return files
}

func find(t *testing.T, f *lang.File, name string) lang.Symbol {
	t.Helper()
	var names []string
	for _, s := range f.Symbols {
		if s.Name == name {
			return s
		}
		names = append(names, s.Name)
	}
	t.Fatalf("symbol %q not found in %q", name, names)
	return lang.Symbol{}
}

// uses reports whether a names b directly.
func uses(a, b lang.Symbol) bool {
	return slices.ContainsFunc(a.Refs, func(r lang.Ref) bool { return slices.Contains(b.Provides, r) })
}

func TestReferences(t *testing.T) {
	files := load(t, map[string]string{
		"src/lib.rs":  "pub mod a;\npub mod b;\npub use a::inner::*;\n#[macro_export]\nmacro_rules! say { () => { $crate::b::log() }; }\n",
		"src/main.rs": "fn main() { my_shop::b::log() }",
		"src/a/mod.rs": `pub mod inner { pub struct Deep; impl Deep { pub fn new() -> Self { Deep } } }
use crate::b::{self, log as write_log};
pub struct Cart { n: u8 }
impl Cart { pub fn total(&self) -> u8 { self.n } fn twice(&self) -> u8 { self.total() * 2 } }
impl std::fmt::Display for Cart { fn fmt(&self, f: &mut std::fmt::Formatter) -> std::fmt::Result { b::pad(); Ok(()) } }
fn caller() { write_log() }
fn in_macro() { assert_eq!(b::pad(), json!({"x": [super::b::log()]})) }
fn captures() { println!("{NAME}") }
const NAME: &str = "x";
mod wire { use std::fmt::Display; pub struct Note; impl Display for Note { fn fmt(&self) {} } fn send(n: Note) {} }
#[cfg(test)]
mod tests { use super::*; #[test] fn t() { caller(); } #[test] #[ignore] fn slow() {} fn helper() {} }
`,
		"src/b.rs":            "pub fn log() {}\npub fn pad() {}\n",
		"tests/common/mod.rs": "pub fn bin() -> &'static str { env!(\"CARGO_BIN_EXE_shop\") }",
		"tests/it.rs":         "mod common;\n#[tokio::test]\nasync fn runs() { common::bin(); }\n#[test] fn deep() { my_shop::Deep::new(); }\n#[test] fn macros() { my_shop::say!() }\n#[test] fn again() { rerun(std::env::current_exe(), \"child\") }\n#[test] fn child() {}",
	})
	a, b, it, common := files["src/a/mod.rs"], files["src/b.rs"], files["tests/it.rs"], files["tests/common/mod.rs"]
	log, pad := find(t, b, "log"), find(t, b, "pad")
	for _, c := range []struct {
		what     string
		from, to lang.Symbol
		want     bool
	}{
		{"renamed import", find(t, a, "caller"), log, true},
		{"import is not the module's other items", find(t, a, "caller"), pad, false},
		{"path in a macro", find(t, a, "in_macro"), pad, true},
		{"super in a macro", find(t, a, "in_macro"), log, true},
		{"format capture", find(t, a, "captures"), find(t, a, "NAME"), true},
		{"glob of the parent", find(t, a, "tests::t"), find(t, a, "caller"), true},
		{"method call", find(t, a, "Cart::twice"), find(t, a, "Cart::total"), true},
		{"trait of another crate, through the type", find(t, a, "Cart::twice"), find(t, a, "<Cart as std::fmt::Display>::fmt"), true},
		{"pub use glob", find(t, it, "deep"), find(t, a, "inner::Deep::new"), true},
		{"mod common", find(t, it, "runs"), find(t, common, "bin"), true},
		{"binary", find(t, common, "bin"), find(t, files["src/main.rs"], "main"), true},
		{"library from the binary", find(t, files["src/main.rs"], "main"), log, true},
		{"exported macro", find(t, it, "macros"), find(t, files["src/lib.rs"], "say!"), true},
		{"test run again by its name", find(t, it, "again"), find(t, it, "child"), true},
		{"trait of another crate, in a module", find(t, a, "wire::send"), find(t, a, "wire::<Note as Display>::fmt"), true},
		{"$crate", find(t, files["src/lib.rs"], "say!"), log, true},
	} {
		if uses(c.from, c.to) != c.want {
			t.Errorf("%s: %s uses %v = %v, want %v; refs %v", c.what, c.from.Name, c.to.Provides, !c.want, c.want, c.from.Refs)
		}
	}
	for name, want := range map[string]bool{"tests::t": true, "tests::slow": false, "tests::helper": false} {
		if find(t, a, name).IsTest != want {
			t.Errorf("IsTest of %s is not %v", name, want)
		}
	}
	if !find(t, it, "runs").IsTest {
		t.Error("#[tokio::test] is not a test")
	}
}

func TestStrings(t *testing.T) {
	files := load(t, map[string]string{
		"src/lib.rs": `#![doc = include_str!("../guide.md")]
/// See a.md.
#[doc = include_str!("../docs/site.md")]
#[template(path = "site.html")]
pub struct Site;
// b.md
pub const WORDS: &str = include_str!(concat!(env!("CARGO_MANIFEST_DIR"), "/words.txt"));
`,
		"build.rs": `#[path = "src/print.rs"]
mod print;
fn main() {}
`})
	for _, c := range []struct {
		got  []string
		want []string
	}{
		{files["src/lib.rs"].RestStrings, nil},
		{find(t, files["src/lib.rs"], "Site").Strings, []string{"site.html"}},
		{find(t, files["src/lib.rs"], "WORDS").Strings, []string{"CARGO_MANIFEST_DIR", "/words.txt"}},
		{find(t, files["build.rs"], "mod print").Strings, []string{"src/print.rs"}},
	} {
		if !slices.Equal(c.got, c.want) {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
}

func TestHash(t *testing.T) {
	hash := func(src, name string) string {
		return find(t, load(t, map[string]string{"src/lib.rs": src})["src/lib.rs"], name).Hash
	}
	if hash("fn f() -> u8 { 1 }", "f") != hash("/// One.\nfn f() -> u8 {\n    // one\n    1\n}", "f") {
		t.Error("a comment changed the hash")
	}
	if hash("fn f() -> u8 { 1 }", "f") == hash("#[inline]\nfn f() -> u8 { 1 }", "f") {
		t.Error("an attribute did not change the hash")
	}
	if hash("#[derive(Parser)] struct A { /// Help.\n x: u8 }", "A") == hash("#[derive(Parser)] struct A { /// Other.\n x: u8 }", "A") {
		t.Error("the doc comments of a derive macro did not change the hash")
	}
}

func TestCommandPerBinary(t *testing.T) {
	m := Adapter{}.Meta(func(name string) ([]byte, error) {
		return map[string][]byte{"Cargo.toml": []byte(manifest), "src/lib.rs": {}, "src/main.rs": {}}[name], nil
	})
	got := fmt.Sprint(Adapter{}.TestCommands(m, []lang.Test{{File: "src/a/mod.rs", Name: "tests::x"}, {File: "src/b.rs", Name: "tests::y"},
		{File: "tests/it.rs", Name: "z"}, {File: "src/main.rs", Name: "tests::w"}}, false, true))
	want := "[[cargo test --bin shop -- --exact tests::w] [cargo test --lib -- --exact a::tests::x b::tests::y] [cargo test --test it -- --exact z]]"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestMethodsOfTypesWithinReach(t *testing.T) {
	files := load(t, map[string]string{"src/lib.rs": `
pub struct Shop { cart: Cart }
pub struct Cart;
pub struct Engine;
pub trait Pay { fn pay(&self); fn twice(&self) { self.pay() } }
impl Shop { pub fn cart(&self) -> &Cart { &self.cart } }
impl Cart { pub fn run(&self) -> Receipt { Receipt } }
pub struct Receipt;
impl Receipt { pub fn len(&self) -> usize { 0 } }
impl Engine { pub fn run(&self) {} }
impl Pay for Engine { fn pay(&self) {} }
fn open() -> Shop { todo!() }
fn chained() -> usize { open().cart().run().len() }
fn unrelated(s: &str) -> usize { s.len() }
fn dynamic(p: &dyn Pay) { p.pay() }
fn bounded<P: Pay>(p: P) { p.twice() }
`})
	f := files["src/lib.rs"]
	for _, c := range []struct {
		from, to string
		want     bool
	}{
		{"chained", "Cart::run", true},
		{"chained", "Receipt::len", true},
		{"chained", "Engine::run", false},
		{"unrelated", "Receipt::len", false},
		{"dynamic", "<Engine as Pay>::pay", true},
		{"bounded", "Pay", true},
	} {
		if got := uses(find(t, f, c.from), find(t, f, c.to)); got != c.want {
			t.Errorf("%s uses %s = %v, want %v; refs %v", c.from, c.to, got, c.want, find(t, f, c.from).Refs)
		}
	}
}
