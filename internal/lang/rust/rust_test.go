package rust

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ImFlog/needtest/internal/lang"
)

const manifest = `[package]
name = "my-shop"
[[bin]]
name = "shop"
path = "src/main.rs"
`

// twoBins has two binaries, and neither a library nor a main one.
const twoBins = `[package]
name = "two"
[[bin]]
name = "a"
path = "src/a.rs"
[[bin]]
name = "b"
path = "src/b.rs"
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
	Adapter{}.Link([]lang.Project{{Files: all}})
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
	m := project(map[string]string{"Cargo.toml": manifest, "src/lib.rs": "", "src/main.rs": ""})
	got := fmt.Sprint(Adapter{}.TestCommands(m, []lang.Test{{File: "src/a/mod.rs", Name: "tests::x"}, {File: "src/b.rs", Name: "tests::y"},
		{File: "tests/it.rs", Name: "z"}, {File: "src/main.rs", Name: "tests::w"}}, false, lang.Options{Verbose: true}))
	want := "[[cargo test --bin shop -- --exact tests::w] [cargo test --lib -- --exact a::tests::x b::tests::y] [cargo test --test it -- --exact z]]"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}

	m = project(map[string]string{"Cargo.toml": twoBins, "src/a.rs": "mod util;", "src/b.rs": "mod util;", "src/util.rs": ""})
	got = fmt.Sprint(Adapter{}.TestCommands(m, []lang.Test{{File: "src/util.rs", Name: "tests::u"}, {File: "src/a.rs", Name: "tests::x"}}, false, lang.Options{Verbose: true}))
	want = "[[cargo test --bin a -- --exact tests::x] [cargo test --bins -- --exact util::tests::u]]"
	if got != want {
		t.Errorf("a file that two binaries share:\ngot  %s\nwant %s", got, want)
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

// A conversion is called from the type that it converts, by a trait that the
// caller never names.
func TestConversionsToTypesOfOtherCrates(t *testing.T) {
	files := load(t, map[string]string{"src/lib.rs": `
pub struct Code;
pub struct Other;
impl From<Code> for i32 { fn from(c: Code) -> i32 { 0 } }
impl PartialEq<Option<Code>> for str { fn eq(&self, c: &Option<Code>) -> bool { true } }
fn exit() { std::process::exit(Code.into()) }
fn other() -> Other { Other }
`})
	f := files["src/lib.rs"]
	for _, c := range []struct {
		from, to string
		want     bool
	}{
		{"exit", "< as From>::from", true},
		{"exit", "< as PartialEq>::eq", true},
		{"other", "< as From>::from", false},
	} {
		if got := uses(find(t, f, c.from), find(t, f, c.to)); got != c.want {
			t.Errorf("%s uses %s = %v, want %v; provides %v", c.from, c.to, got, c.want, find(t, f, c.to).Provides)
		}
	}
}

// project builds what the adapter needs to know of a package.
func project(sources map[string]string) string {
	return Adapter{}.Meta(func(name string) ([]byte, error) {
		if src, ok := sources[name]; ok {
			return []byte(src), nil
		}
		return nil, fmt.Errorf("no %s", name)
	})
}

func TestModulesOutsideTheUsualPlaces(t *testing.T) {
	m := parseMeta(project(map[string]string{
		"Cargo.toml": `[package]
name = "rg"
autotests = false
[[bin]]
name = "rg"
path = "crates/core/main.rs"
[[test]]
name = "integration"
path = "tests/tests.rs"
`,
		"crates/core/main.rs":       "mod flags;\n#[path = \"other.rs\"]\nmod named;",
		"crates/core/flags/mod.rs":  "pub(crate) mod defs;",
		"crates/core/flags/defs.rs": "",
		"crates/core/other.rs":      "",
		"tests/tests.rs":            "#[macro_use]\nmod macros;\nmod feature;",
		"tests/macros.rs":           "",
		"tests/feature.rs":          "",
	}))
	for _, w := range []struct{ file, flags, modules, crate string }{
		{"crates/core/flags/defs.rs", "--bin rg", "flags::defs", "bin/rg"},
		{"crates/core/other.rs", "--bin rg", "named", "bin/rg"},
		{"tests/feature.rs", "--test integration", "feature", "tests::tests"},
	} {
		flags, modules := m.target(w.file)
		if crates := m.crates(w.file, m.scope(w.file)); flags != w.flags || modules != w.modules || !slices.Equal(crates, []string{w.crate}) {
			t.Errorf("%s: %q %q in %q", w.file, flags, modules, crates)
		}
	}
}

func TestWrittenTests(t *testing.T) {
	files := load(t, map[string]string{
		"src/lib.rs": `
macro_rules! direct { ($name:ident) => { #[test] fn $name() {} } }
macro_rules! nested { ($name:ident) => { direct!($name); } }
macro_rules! plain { ($name:ident) => { fn $name() {} } }
mod tests {
    direct!(one);
    nested! { two }
    plain!(three);
    proptest! { fn four(x in 0..9) {} }
}
`,
		"tests/it.rs": `
#[test_case(1; "first")]
#[test_case(2)]
fn cases(x: u8) {}
#[rstest]
fn fixture() {}
wrap! { #[tokio::test] async fn five() {} }
`})
	got := map[string]string{}
	for _, f := range files {
		for _, s := range f.Symbols {
			if s.IsTest {
				got[s.Name] = s.Tests
			}
		}
	}
	want := map[string]string{"tests::direct one": "tests::*", "tests::nested two": "tests::*", "tests::proptest four x": "tests::*",
		"cases": "cases*", "fixture": "fixture*", "wrap tokio test": "*"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

func TestCommandsOfPatterns(t *testing.T) {
	m := project(map[string]string{"Cargo.toml": manifest, "src/lib.rs": ""})
	got := fmt.Sprint(Adapter{}.TestCommands(m, []lang.Test{{File: "src/a.rs", Name: "tests::*"}, {File: "src/a.rs", Name: "tests::x"},
		{File: "src/b.rs", Name: "tests::y"}, {File: "tests/it.rs", Name: "*"}, {File: "tests/it.rs", Name: "z"}}, false, lang.Options{Verbose: true}))
	want := "[[cargo test --lib -- a::tests::] [cargo test --lib -- --exact b::tests::y] [cargo test --test it]]"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestCratesOfAWorkspace(t *testing.T) {
	facade := map[string]string{"Cargo.toml": `[package]
name = "grep"
[dependencies]
grep-matcher = { version = "1", path = "../matcher" }
serde = "1"
[target.'cfg(unix)'.dev-dependencies]
grep-cli.workspace = true
`, "src/lib.rs": "pub use grep_matcher as matcher; pub extern crate grep_matcher as old;"}
	matcher := map[string]string{"Cargo.toml": "[package]\nname = \"grep-matcher\"", "src/lib.rs": "mod inner; pub use inner::Match;", "src/inner.rs": "pub struct Match; pub fn alone() {}"}
	user := map[string]string{"Cargo.toml": "[package]\nname = \"rg\"\n[dependencies]\ngrep = { path = \"x\" }", "src/main.rs": `
use grep::matcher::Match;
fn typed(m: Match) {}
fn full() { grep::matcher::inner::alone() }
fn old() { grep::old::inner::alone() }
`}
	if m := parseMeta(project(facade)); !slices.Equal(m.Deps, []string{"grep_matcher", "grep_cli"}) {
		t.Errorf("dependencies %v", m.Deps)
	}
	used := Adapter{}.Uses([]lang.Project{{Meta: project(facade)}, {Meta: project(matcher)}})
	if !slices.Equal(used[0], []int{0, 1}) || !slices.Equal(used[1], []int{1}) {
		t.Errorf("uses %v", used)
	}
	files := map[string]*lang.File{}
	var all []*lang.File
	for _, crate := range []map[string]string{facade, matcher, user} {
		m := project(crate)
		for rel, src := range crate {
			if rel == "Cargo.toml" {
				continue
			}
			f, err := Adapter{}.Parse(rel, m, []byte(src))
			if err != nil {
				t.Fatal(err)
			}
			files[parseMeta(m).Crate+"/"+rel] = f
			all = append(all, f)
		}
	}
	Adapter{}.Link([]lang.Project{{Files: all}})
	if !uses(find(t, files["rg/src/main.rs"], "typed"), find(t, files["grep_matcher/src/inner.rs"], "Match")) {
		t.Error("a type re-exported by a facade crate is not found")
	}
	for _, name := range []string{"full", "old"} {
		if !uses(find(t, files["rg/src/main.rs"], name), find(t, files["grep_matcher/src/inner.rs"], "alone")) {
			t.Errorf("%s: a function named by its full path is not found", name)
		}
	}
}

// inRepository builds what the adapter knows of the package in a folder of a
// repository, whose files it reads as the selector does.
func inRepository(repo map[string]string, root string) string {
	return Adapter{}.Meta(func(name string) ([]byte, error) {
		at := path.Join(root, name)
		if !filepath.IsLocal(at) {
			return nil, fmt.Errorf("%s is outside the repository", at)
		}
		if src, ok := repo[at]; ok {
			return []byte(src), nil
		}
		return nil, fs.ErrNotExist
	})
}

// grouped returns the commands of some selections of the crates of a repository.
func grouped(repo map[string]string, verbose bool, selections ...lang.Selection) [][][]string {
	return groupedWith(repo, lang.Options{Verbose: verbose}, selections...)
}

func groupedWith(repo map[string]string, opts lang.Options, selections ...lang.Selection) [][][]string {
	for i := range selections {
		selections[i].Meta = inRepository(repo, selections[i].Root)
	}
	return Adapter{}.GroupCommands(selections, opts)
}

// nextestRun is the command expected for some flags and a filter.
func nextestRun(flags, filter string) []string {
	return append(strings.Fields("cargo nextest run "+flags), "-E", filter)
}

const quietRun = " --no-fail-fast --no-tests=warn --cargo-quiet --status-level=fail "

func TestNextestCommand(t *testing.T) {
	repo := map[string]string{
		"Cargo.toml":                 "[workspace]\nmembers = [\"crates/*\"]\n[workspace.package]\nversion = \"9.0.0-rc.1\"\n",
		".config/nextest.toml":       "",
		"crates/core/Cargo.toml":     "[package]\nname = \"shop-core\"\nversion = \"1.2.0\"\n",
		"crates/core/src/lib.rs":     "",
		"crates/shop/Cargo.toml":     "[package]\nname = \"my-shop\"\nversion.workspace = true\n[[bin]]\nname = \"shop\"\npath = \"src/main.rs\"\n",
		"crates/shop/src/lib.rs":     "",
		"crates/shop/src/main.rs":    "",
		"crates/macros/Cargo.toml":   "[package]\nname = \"macros\"\n[lib]\nproc-macro = true\n",
		"crates/macros/src/lib.rs":   "mod cli;\n",
		"crates/macros/src/main.rs":  "mod cli;\n",
		"crates/macros/src/cli.rs":   "",
		"crates/derive/Cargo.toml":   "[package]\nname = \"derive\"\n[lib]\nproc_macro = true\n",
		"crates/derive/src/lib.rs":   "mod cli;\n",
		"crates/derive/src/main.rs":  "mod cli;\n",
		"crates/derive/src/cli.rs":   "",
		"crates/attrs/Cargo.toml":    "[package]\nname = \"attrs\"\n[lib]\ncrate-type = [\"proc-macro\"]\n",
		"crates/attrs/src/lib.rs":    "mod cli;\n",
		"crates/attrs/src/main.rs":   "mod cli;\n",
		"crates/attrs/src/cli.rs":    "",
		"crates/shared/Cargo.toml":   "[package]\nname = \"shared\"\n",
		"crates/shared/src/lib.rs":   "pub mod both;\n",
		"crates/shared/src/main.rs":  "mod both;\n",
		"crates/shared/src/both.rs":  "",
		"crates/two/Cargo.toml":      twoBins,
		"crates/two/src/a.rs":        "mod util;\n",
		"crates/two/src/b.rs":        "mod util;\n",
		"crates/two/src/util.rs":     "",
		"other/Cargo.toml":           "[workspace]\nmembers = [\"tool\"]\n",
		"other/.config/nextest.toml": "",
		"other/tool/Cargo.toml":      "[package]\nname = \"tool\"\nversion = { workspace = true }\n",
		"other/tool/src/lib.rs":      "",
		"plain/Cargo.toml":           "[package]\nname = \"plain\"\n[workspace]\n",
		"plain/src/lib.rs":           "",
	}
	one := []lang.Test{{File: "src/lib.rs", Name: "tests::x"}}
	for _, c := range []struct {
		name       string
		selections []lang.Selection
		want       [][][]string
	}{
		{"one command for two crates and several binaries, on the last of them",
			[]lang.Selection{
				{Root: "crates/core", Tests: one},
				{Root: "crates/shop", Tests: []lang.Test{{File: "src/b.rs", Name: "tests::y"}, {File: "src/a/mod.rs", Name: "tests::x"},
					{File: "tests/it.rs", Name: "z"}, {File: "tests/api.rs", Name: "y"}, {File: "src/main.rs", Name: "tests::w"}}},
			},
			[][][]string{{}, {nextestRun("-p shop-core@1.2.0 -p my-shop@9.0.0-rc.1"+quietRun+"--bin shop --lib --test api --test it",
				"(binary_id(=my-shop) & (test(=a::tests::x) | test(=b::tests::y)))"+
					" | (binary_id(=my-shop::api) & (test(=y)))"+
					" | (binary_id(=my-shop::bin/shop) & (test(=tests::w)))"+
					" | (binary_id(=my-shop::it) & (test(=z)))"+
					" | (binary_id(=shop-core) & (test(=tests::x)))")}},
		},
		{"a file that two binaries share, in a crate without a library",
			[]lang.Selection{{Root: "crates/core", Tests: one},
				{Root: "crates/two", Tests: []lang.Test{{File: "src/util.rs", Name: "tests::u"}, {File: "src/a.rs", Name: "tests::x"}}}},
			[][][]string{{}, {nextestRun("-p shop-core@1.2.0 -p two@0.0.0"+quietRun+"--bin a --bins --lib",
				"(binary_id(=shop-core) & (test(=tests::x)))"+
					" | (binary_id(=two::bin/a) & (test(=tests::x)))"+
					" | (package(=two) & kind(=bin) & (test(=util::tests::u)))")}},
		},
		{"one command for each workspace, and cargo test for the one without the file",
			[]lang.Selection{{Root: "crates/core", Tests: one}, {Root: "other/tool", Tests: one}, {Root: "plain", Tests: one}},
			[][][]string{
				{nextestRun("-p shop-core@1.2.0"+quietRun+"--lib", "(binary_id(=shop-core) & (test(=tests::x)))")},
				{nextestRun("-p tool"+quietRun+"--lib", "(binary_id(=tool) & (test(=tests::x)))")},
				{strings.Fields("cargo test --quiet --lib -- --exact tests::x")},
			},
		},
		{"a name* matches anywhere in a name, as in libtest, and a * at the root of a crate is its binary alone",
			[]lang.Selection{{Root: "crates/core", Tests: []lang.Test{{File: "src/a.rs", Name: "tests::*"}, {File: "src/lib.rs", Name: "cases*"},
				{File: "src/b.rs", Name: "tests::y"}, {File: "tests/it.rs", Name: "*"}, {File: "tests/it.rs", Name: "z"}}}},
			[][][]string{{nextestRun("-p shop-core@1.2.0"+quietRun+"--lib --test it",
				"(binary_id(=shop-core) & (test(=b::tests::y) | test(~a::tests::) | test(~cases)))"+
					" | (binary_id(=shop-core::it))")}},
		},
		{"the other spellings of a procedural macro",
			[]lang.Selection{{Root: "crates/derive", Tests: []lang.Test{{File: "src/cli.rs", Name: "tests::parses"}}},
				{Root: "crates/attrs", Tests: []lang.Test{{File: "src/cli.rs", Name: "tests::parses"}}}},
			[][][]string{{}, {nextestRun("-p derive@0.0.0 -p attrs@0.0.0"+quietRun+"--bins --lib",
				"(package(=attrs) & (kind(=lib) | kind(=bin) | kind(=proc-macro)) & (test(=cli::tests::parses)))"+
					" | (package(=derive) & (kind(=lib) | kind(=bin) | kind(=proc-macro)) & (test(=cli::tests::parses)))")}},
		},
		{"the binaries that may hold a file, and each flag once",
			[]lang.Selection{
				{Root: "crates/core", Tests: []lang.Test{{File: "src/lib.rs", Name: "tests::x"}, {File: "tests/common/mod.rs", Name: "helper"},
					{File: "tests/deep/inner.rs", Name: "works"}, {File: "tests/it.rs", Name: "z"}}},
				{Root: "crates/macros", Tests: []lang.Test{{File: "src/cli.rs", Name: "tests::parses"}}},
				{Root: "crates/shared", Tests: []lang.Test{{File: "src/both.rs", Name: "tests::both"}}},
			},
			[][][]string{{}, {}, {nextestRun("-p shop-core@1.2.0 -p macros@0.0.0 -p shared@0.0.0"+quietRun+"--bins --lib --test it --tests",
				"(binary_id(=shop-core) & (test(=tests::x)))"+
					" | (binary_id(=shop-core::it) & (test(=z)))"+
					" | (package(=macros) & (kind(=lib) | kind(=bin) | kind(=proc-macro)) & (test(=cli::tests::parses)))"+
					" | (package(=shared) & (kind(=lib) | kind(=bin)) & (test(=both::tests::both)))"+
					" | (package(=shop-core) & kind(=test) & (test(=common::helper) | test(=deep::inner::works) | test(=helper) | test(=inner::works)))")}},
		},
	} {
		if got := grouped(repo, false, c.selections...); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\ngot  %q\nwant %q", c.name, got, c.want)
		}
	}
	got := grouped(repo, true, lang.Selection{Root: "crates/core", Tests: one})
	want := [][][]string{{nextestRun("-p shop-core@1.2.0 --no-fail-fast --no-tests=warn --status-level=pass --lib",
		"(binary_id(=shop-core) & (test(=tests::x)))")}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("verbose:\ngot  %q\nwant %q", got, want)
	}
}

func TestNextestEverything(t *testing.T) {
	repo := map[string]string{
		"Cargo.toml":           "[workspace]\nmembers = [\"crates/*\"]\n",
		".config/nextest.toml": "",
		"crates/a/Cargo.toml":  "[package]\nname = \"tool-a\"\n",
		"crates/a/src/main.rs": "",
		"crates/b/Cargo.toml":  "[package]\nname = \"tool-b\"\n",
		"crates/b/src/main.rs": "",

		"crates/plain/Cargo.toml":  "[package]\nname = \"plain\"\n",
		"crates/plain/src/lib.rs":  "",
		"crates/rlib/Cargo.toml":   "[package]\nname = \"with-rlib\"\n[lib]\ncrate-type = [\"cdylib\", \"rlib\"]\n",
		"crates/rlib/src/lib.rs":   "",
		"crates/macros/Cargo.toml": "[package]\nname = \"macros\"\n[lib]\nproc-macro = true\n",
		"crates/macros/src/lib.rs": "",
		"crates/cdylib/Cargo.toml": "[package]\nname = \"only-c\"\n[lib]\ncrate-type = [\"cdylib\"]\n",
		"crates/cdylib/src/lib.rs": "",
		"crates/off/Cargo.toml":    "[package]\nname = \"no-doc\"\n[lib]\ndoctest = false\n",
		"crates/off/src/lib.rs":    "",

		"crates/c-old/Cargo.toml":  "[package]\nname = \"c-old\"\n[lib]\ncrate_type = [\"cdylib\"]\n",
		"crates/c-old/src/lib.rs":  "",
		"crates/derive/Cargo.toml": "[package]\nname = \"derive\"\n[lib]\nproc_macro = true\n",
		"crates/derive/src/lib.rs": "",
		"crates/attrs/Cargo.toml":  "[package]\nname = \"attrs\"\n[lib]\ncrate-type = [\"proc-macro\"]\n",
		"crates/attrs/src/lib.rs":  "",
	}
	x := []lang.Test{{File: "src/main.rs", Name: "tests::x"}}
	for _, c := range []struct {
		name       string
		selections []lang.Selection
		want       [][][]string
	}{
		{"no filter when all the crates are whole",
			[]lang.Selection{{Root: "crates/a", Tests: x, All: true}, {Root: "crates/b", Tests: x, All: true}},
			[][][]string{{}, {strings.Fields("cargo nextest run -p tool-a@0.0.0 -p tool-b@0.0.0" + quietRun)}},
		},
		{"one crate whole and one in part: no target, which would leave out some of the whole one",
			[]lang.Selection{{Root: "crates/a", Tests: x, All: true}, {Root: "crates/b", Tests: x}},
			[][][]string{{}, {nextestRun("-p tool-a@0.0.0 -p tool-b@0.0.0"+quietRun,
				"(binary_id(=tool-b::bin/tool-b) & (test(=tests::x))) | (package(=tool-a))")}},
		},
	} {
		if got := grouped(repo, false, c.selections...); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\ngot  %q\nwant %q", c.name, got, c.want)
		}
	}

	whole := func(crate string) lang.Selection { return lang.Selection{Root: "crates/" + crate, Tests: x, All: true} }
	libs := []lang.Selection{whole("plain"), whole("rlib"), whole("macros"), whole("cdylib"), whole("off"),
		whole("c-old"), whole("derive"), whole("attrs"), whole("a")}
	const all = "-p plain@0.0.0 -p with-rlib@0.0.0 -p macros@0.0.0 -p only-c@0.0.0 -p no-doc@0.0.0" +
		" -p c-old@0.0.0 -p derive@0.0.0 -p attrs@0.0.0 -p tool-a@0.0.0"
	got := grouped(repo, false, libs...)[8]
	want := [][]string{strings.Fields("cargo nextest run " + all + quietRun),
		strings.Fields("cargo test --quiet --no-fail-fast --doc -p plain@0.0.0 -p with-rlib@0.0.0 -p macros@0.0.0 -p derive@0.0.0 -p attrs@0.0.0")}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("documentation tests of the libraries that have some:\ngot  %q\nwant %q", got, want)
	}

	part := grouped(repo, false, lang.Selection{Root: "crates/plain", Tests: x}, whole("a"))[1]
	if len(part) != 1 {
		t.Errorf("documentation tests of a crate selected in part: %q", part)
	}

	verbose := grouped(repo, true, whole("plain"))[0]
	want = [][]string{strings.Fields("cargo nextest run -p plain@0.0.0 --no-fail-fast --no-tests=warn --status-level=pass"),
		strings.Fields("cargo test --no-fail-fast --doc -p plain@0.0.0")}
	if !reflect.DeepEqual(verbose, want) {
		t.Errorf("verbose:\ngot  %q\nwant %q", verbose, want)
	}
}

// cargo refuses a target named by a flag in every package that gates it behind
// features, and --tests leaves out the targets with test = false.
func TestNextestTargetFlags(t *testing.T) {
	repo := map[string]string{
		"Cargo.toml":           "[workspace]\nmembers = [\"crates/*\"]\n",
		".config/nextest.toml": "",
		"crates/gated/Cargo.toml": "[package]\nname = \"gated\"\n" +
			"[[test]]\nname = \"checks\"\nrequired-features = [\"slow\"]\n" +
			"[[bin]]\nname = \"tool\"\nrequired-features = [\"slow\"]\n",
		"crates/gated/src/lib.rs": "",
		"crates/own/Cargo.toml":   "[package]\nname = \"own\"\n[[test]]\nname = \"mine\"\nrequired-features = [\"slow\"]\n",
		"crates/plain/Cargo.toml": "[package]\nname = \"plain\"\n",
		"crates/plain/src/lib.rs": "",
		"crates/off/Cargo.toml":   "[package]\nname = \"off\"\n[[test]]\nname = \"e2e\"\ntest = false\n",
	}
	e2e, shared := testsIn("tests/e2e.rs", "e"), testsIn("tests/deep/inner.rs", "d")
	lib := testsIn("src/lib.rs", "x")
	checks, tool := testsIn("tests/checks.rs", "c"), testsIn("src/bin/tool.rs", "t")
	named := slices.Concat(checks, tool)
	for _, c := range []struct {
		name       string
		selections []lang.Selection
		want       string // the target flags of the command
	}{
		{"a name that a crate gates and does not need gives way to all of its kind",
			[]lang.Selection{{Root: "crates/gated", Tests: lib}, {Root: "crates/plain", Tests: named}},
			"--bins --lib --tests"},
		{"the crate that gates it needs it: the name stays, for cargo to say what is missing",
			[]lang.Selection{{Root: "crates/gated", Tests: checks}, {Root: "crates/plain", Tests: named}},
			"--bins --test checks"},
		{"a gated target that is needed: all of its kind would skip it without a word",
			[]lang.Selection{{Root: "crates/gated", Tests: lib}, {Root: "crates/own", Tests: testsIn("tests/mine.rs", "m")},
				{Root: "crates/plain", Tests: checks}},
			"--lib --test checks --test mine"},
		{"a name that no crate gates stays",
			[]lang.Selection{{Root: "crates/plain", Tests: named}},
			"--bin tool --test checks"},
		{"a needed target with test = false, which --tests would leave out: a glob takes them all",
			[]lang.Selection{{Root: "crates/off", Tests: e2e}, {Root: "crates/plain", Tests: slices.Concat(lib, shared, checks)}},
			"--lib --test *"},
		{"without the need for --tests, its name is enough",
			[]lang.Selection{{Root: "crates/off", Tests: e2e}, {Root: "crates/plain", Tests: checks}},
			"--test checks --test e2e"},
		{"cargo would refuse the glob for a gated target",
			[]lang.Selection{{Root: "crates/gated", Tests: lib}, {Root: "crates/off", Tests: e2e}, {Root: "crates/plain", Tests: shared}},
			"--lib --test e2e --tests"},
		{"--tests would not replace a refused name without leaving out a needed one",
			[]lang.Selection{{Root: "crates/gated", Tests: lib}, {Root: "crates/off", Tests: e2e}, {Root: "crates/plain", Tests: checks}},
			"--lib --test checks --test e2e"},
	} {
		cmd := grouped(repo, false, c.selections...)[len(c.selections)-1][0]
		got := strings.Join(cmd[slices.Index(cmd, "--status-level=fail")+1:slices.Index(cmd, "-E")], " ")
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func testsIn(file string, names ...string) (tests []lang.Test) {
	for _, n := range names {
		tests = append(tests, lang.Test{File: file, Name: n})
	}
	return tests
}

// filterOf returns the filter of the command that the last selection holds.
func filterOf(repo map[string]string, selections ...lang.Selection) string {
	cmd := grouped(repo, false, selections...)[len(selections)-1][0]
	return cmd[slices.Index(cmd, "-E")+1]
}

func TestNextestFilterSize(t *testing.T) {
	repo := map[string]string{
		"Cargo.toml":              "[workspace]\nmembers = [\"crates/*\"]\n",
		".config/nextest.toml":    "",
		"crates/core/Cargo.toml":  "[package]\nname = \"shop-core\"\n",
		"crates/core/src/lib.rs":  "",
		"crates/shop/Cargo.toml":  manifest,
		"crates/shop/src/lib.rs":  "pub mod both;\n",
		"crates/shop/src/main.rs": "mod both;\n",
		"crates/shop/src/both.rs": "",
		"crates/two/Cargo.toml":   twoBins,
		"crates/two/src/a.rs":     "mod util;\n",
		"crates/two/src/b.rs":     "mod util;\n",
		"crates/two/src/util.rs":  "",
	}

	core := slices.Concat(testsIn("src/lib.rs", "tests::x", "tests::y"), testsIn("tests/it.rs", "a", "b"))
	main, both := testsIn("src/main.rs", "tests::starts"), testsIn("src/both.rs", "tests::both")
	it, helper := testsIn("tests/it.rs", "runs"), testsIn("tests/common/mod.rs", "helper")
	shop := slices.Concat(main, both, it, helper)
	own, u, v := testsIn("src/a.rs", "tests::x"), testsIn("src/util.rs", "tests::u"), testsIn("src/util.rs", "tests::v")
	two := slices.Concat(own, u, v)
	for _, c := range []struct {
		name      string
		selection lang.Selection
		want      string
	}{
		{"a binary with all its tests selected is its id alone, and one with all but one is not",
			lang.Selection{Root: "crates/core", Tests: core[:3], Every: core},
			"(binary_id(=shop-core)) | (binary_id(=shop-core::it) & (test(=a)))"},
		{"the rows of several binaries keep their tests",
			lang.Selection{Root: "crates/shop", Tests: shop, Every: shop},
			"(binary_id(=my-shop::bin/shop)) | (binary_id(=my-shop::it))" +
				" | (package(=my-shop) & (kind(=lib) | kind(=bin)) & (test(=both::tests::both)))" +
				" | (package(=my-shop) & kind(=test) & (test(=common::helper) | test(=helper)))"},
		{"a test left out of a file of src/ that the binary may hold",
			lang.Selection{Root: "crates/shop", Tests: slices.Concat(main, it, helper), Every: shop},
			"(binary_id(=my-shop::bin/shop) & (test(=tests::starts))) | (binary_id(=my-shop::it))" +
				" | (package(=my-shop) & kind(=test) & (test(=common::helper) | test(=helper)))"},
		{"a test left out of a file of tests/ that the binary may hold",
			lang.Selection{Root: "crates/shop", Tests: slices.Concat(main, both, it), Every: shop},
			"(binary_id(=my-shop::bin/shop)) | (binary_id(=my-shop::it) & (test(=runs)))" +
				" | (package(=my-shop) & (kind(=lib) | kind(=bin)) & (test(=both::tests::both)))"},
		{"a test left out of a file that the binaries of a crate without a library share",
			lang.Selection{Root: "crates/two", Tests: slices.Concat(own, u), Every: two},
			"(binary_id(=two::bin/a) & (test(=tests::x))) | (package(=two) & kind(=bin) & (test(=util::tests::u)))"},
		{"the rows of such a file keep their tests",
			lang.Selection{Root: "crates/two", Tests: two, Every: two},
			"(binary_id(=two::bin/a)) | (package(=two) & kind(=bin) & (test(=util::tests::u) | test(=util::tests::v)))"},
	} {
		if got := filterOf(repo, c.selection); got != c.want {
			t.Errorf("%s:\ngot  %s\nwant %s", c.name, got, c.want)
		}
	}

	// many selects n tests of a file, of about 50 bytes each in a filter, and
	// leaves one out so that the binary is not whole.
	many := func(root string, n int, files ...string) lang.Selection {
		s := lang.Selection{Root: root}
		for _, file := range files {
			for i := range n {
				s.Tests = append(s.Tests, testsIn(file, fmt.Sprintf("tests::a_rather_long_name_of_a_test_%05d", i))...)
			}
			s.Every = append(s.Every, testsIn(file, "tests::left_out")...)
		}
		s.Every = append(s.Every, s.Tests...)
		return s
	}
	both2 := many("crates/core", 3500, "src/lib.rs")
	ofIt := many("crates/core", 1500, "tests/it.rs")
	both2.Tests, both2.Every = append(both2.Tests, ofIt.Tests...), append(both2.Every, ofIt.Every...)
	for _, c := range []struct {
		name       string
		selections []lang.Selection
		start      string // of the filter
		kept       int    // the tests it still names
	}{
		{"of two binaries, only the longer clause loses its tests",
			[]lang.Selection{both2},
			"(binary_id(=shop-core)) | (binary_id(=shop-core::it) & (test(=", 1500},
		{"the limit holds for the clauses of two crates joined",
			[]lang.Selection{many("crates/core", 2000, "src/lib.rs"), many("crates/shop", 1000, "tests/it.rs")},
			"(binary_id(=my-shop::it) & (test(=", 1000},
		{"as many clauses as needed lose their tests",
			[]lang.Selection{many("crates/core", 3000, "src/lib.rs"), many("crates/shop", 3000, "tests/it.rs")},
			"(binary_id(=my-shop::it)) | (binary_id(=shop-core))", 0},
		{"a filter under the limit keeps every name",
			[]lang.Selection{many("crates/core", 2300, "src/lib.rs")},
			"(binary_id(=shop-core) & (test(=", 2300},
	} {
		got := filterOf(repo, c.selections...)
		if len(got) >= 120_000 || !strings.HasPrefix(got, c.start) || strings.Count(got, "test(=") != c.kept {
			t.Errorf("%s: %d bytes, %d tests, %.100s...", c.name, len(got), strings.Count(got, "test(="), got)
		}
	}
}

// Only the real nextest tells that it accepts the expressions, and what they
// run.
func TestNextestRunsTheSelection(t *testing.T) {
	if exec.Command("cargo", "nextest", "--version").Run() != nil {
		t.Skip("cargo-nextest is not installed")
	}
	const manyTests = "macro_rules! check {\n    ($name:ident) => {\n        #[test]\n        fn $name() {}\n    };\n}\n"
	repo := map[string]string{
		"Cargo.toml": "[workspace]\nmembers = [\"my-shop\", \"shop-core\", \"gated\", \"plain\", \"two\"]\nexclude = [\"vendor\"]\nresolver = \"2\"\n" +
			"[workspace.package]\nversion = \"0.2.0\"\n",
		".config/nextest.toml": "",
		"my-shop/Cargo.toml":   "[package]\nname = \"my-shop\"\nedition = \"2021\"\n[[test]]\nname = \"e2e\"\ntest = false\n",
		"my-shop/tests/e2e.rs": "#[test]\nfn starts() {}\n",
		"my-shop/src/lib.rs": "mod shared;\n" + manyTests + `
mod r#type;
#[cfg(test)]
mod written {
    check!(one);
    check!(two);
}
#[cfg(test)]
mod tests {
    #[test]
    fn fails() {
        panic!("on purpose")
    }
    #[test]
    fn same() {}
    #[test]
    fn unselected() {}
    #[cfg(windows)]
    #[test]
    fn on_windows() {}
}
`,
		"my-shop/src/type.rs":         "#[cfg(test)]\nmod tests {\n    check!(type_one);\n}\n",
		"my-shop/src/main.rs":         "mod shared;\nfn main() {}\n#[cfg(test)]\nmod tests {\n    #[test]\n    fn starts() {}\n}\n",
		"my-shop/src/shared.rs":       "#[cfg(test)]\nmod tests {\n    #[test]\n    fn both() {}\n}\n",
		"my-shop/tests/it.rs":         "mod common;\n#[test]\nfn runs() {}\n#[test]\nfn skipped() {}\n",
		"my-shop/tests/common/mod.rs": "#[test]\nfn helper() {}\n",
		"my-shop/tests/deep/main.rs":  "mod inner;\n",
		"my-shop/tests/deep/inner.rs": "#[test]\nfn works() {}\n#[test]\nfn skipped() {}\n",
		"my-shop/tests/generated.rs":  manyTests + "check!(alpha);\ncheck!(beta);\n",
		"shop-core/Cargo.toml": "[package]\nname = \"shop-core\"\nversion.workspace = true\nedition = \"2021\"\n" +
			"[dev-dependencies]\nolder = { package = \"shop-core\", path = \"../vendor/shop-core\" }\n",
		"vendor/shop-core/Cargo.toml": "[package]\nname = \"shop-core\"\nversion = \"0.1.0\"\nedition = \"2021\"\n",
		"vendor/shop-core/src/lib.rs": "",
		"gated/Cargo.toml": "[package]\nname = \"gated\"\nedition = \"2021\"\n[features]\nslow = []\n" +
			"[[test]]\nname = \"checks\"\nrequired-features = [\"slow\"]\n" +
			"[[bin]]\nname = \"tool\"\nrequired-features = [\"slow\"]\n",
		"gated/src/lib.rs":      "#[cfg(test)]\nmod tests {\n    #[test]\n    fn runs() {}\n}\n",
		"gated/src/bin/tool.rs": "fn main() {}\n",
		"gated/tests/checks.rs": "#[test]\nfn works() {}\n",
		"plain/Cargo.toml":      "[package]\nname = \"plain\"\nedition = \"2021\"\n",
		"plain/src/bin/tool.rs": "fn main() {}\n#[cfg(test)]\nmod tests {\n    #[test]\n    fn runs() {}\n}\n",
		"plain/tests/checks.rs": "#[test]\nfn works() {}\n",
		"two/Cargo.toml":        twoBins,
		"two/src/a.rs":          "mod util;\nfn main() {}\n#[cfg(test)]\nmod tests {\n    #[test]\n    fn x() {}\n}\n",
		"two/src/b.rs":          "mod util;\nfn main() {}\n",
		"two/src/util.rs":       "#[cfg(test)]\nmod tests {\n    #[test]\n    fn u() {}\n    #[test]\n    fn unselected() {}\n}\n",
		"shop-core/src/lib.rs": `/// ` + "```" + `
/// assert_eq!(1 + 1, 2);
/// ` + "```" + `
pub fn documented() {}
#[cfg(test)]
mod tests {
    #[test]
    fn runs() {}
    #[test]
    fn same() {}
}
`,
	}
	dir := t.TempDir()
	for name, src := range repo {
		at := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	line := regexp.MustCompile(`(?m)^\s*(?:PASS|FAIL)\s+\[[^\]]*\]\s+(?:\(\s*\d+/\d+\)\s+)?(\S+) (\S+)$`)
	// run executes the commands that the last selection holds, and returns the
	// tests that nextest ran.
	run := func(selections ...lang.Selection) (tests []string, output string, failed int) {
		last := len(selections) - 1
		for _, c := range grouped(repo, true, selections...)[last] {
			cmd := exec.Command(c[0], c[1:]...)
			cmd.Dir = filepath.Join(dir, selections[last].Root)
			// One test at a time, so that a first failure could stop the others.
			cmd.Env = append(os.Environ(), "CARGO_TARGET_DIR="+filepath.Join(dir, "target"), "CARGO_TERM_COLOR=never",
				"NEXTEST_TEST_THREADS=1")
			out, err := cmd.CombinedOutput()
			if err != nil {
				failed++
			}
			output += string(out)
		}
		for _, m := range line.FindAllStringSubmatch(output, -1) {
			tests = append(tests, m[1]+" "+m[2])
		}
		slices.Sort(tests)
		return slices.Compact(tests), output, failed
	}
	part := slices.Concat(testsIn("src/lib.rs", "tests::fails", "tests::same", "tests::on_windows", "written::*"),
		testsIn("src/type.rs", "tests::*"),
		testsIn("src/shared.rs", "tests::both"), testsIn("tests/it.rs", "runs"), testsIn("tests/common/mod.rs", "helper"),
		testsIn("tests/deep/inner.rs", "works"), testsIn("tests/generated.rs", "*"), testsIn("src/main.rs", "tests::starts"), testsIn("tests/e2e.rs", "starts"))
	tests, output, failed := run(lang.Selection{Root: "my-shop", Tests: part},
		lang.Selection{Root: "shop-core", Tests: testsIn("src/lib.rs", "tests::runs")})
	want := []string{
		"my-shop r#type::tests::type_one",
		"my-shop shared::tests::both",
		"my-shop tests::fails",
		"my-shop tests::same",
		"my-shop written::one",
		"my-shop written::two",
		"my-shop::bin/my-shop shared::tests::both",
		"my-shop::bin/my-shop tests::starts",
		"my-shop::deep inner::works",
		"my-shop::e2e starts",
		"my-shop::generated alpha",
		"my-shop::generated beta",
		"my-shop::it common::helper",
		"my-shop::it runs",
		"shop-core tests::runs",
	}
	if !slices.Equal(tests, want) || failed != 1 {
		t.Errorf("in part: ran %q with %d failed commands, want %q with 1\n%s", tests, failed, want, output)
	}

	tests, output, failed = run(lang.Selection{Root: "my-shop", Tests: testsIn("src/lib.rs", "tests::on_windows")})
	if len(tests) != 0 || failed != 0 {
		t.Errorf("a test that is not in the build: ran %q with %d failed commands\n%s", tests, failed, output)
	}

	tests, output, failed = run(lang.Selection{Root: "my-shop", Tests: testsIn("src/lib.rs", "tests::same")},
		lang.Selection{Root: "shop-core", Tests: testsIn("src/lib.rs", "tests::runs"), All: true})
	want = []string{"my-shop tests::same", "shop-core tests::runs", "shop-core tests::same"}
	if !slices.Equal(tests, want) || failed != 0 || !strings.Contains(output, "documented (line 1) ... ok") {
		t.Errorf("one crate whole: ran %q with %d failed commands, want %q and the documentation test\n%s", tests, failed, want, output)
	}

	tests, output, failed = run(lang.Selection{Root: "gated", Tests: testsIn("src/lib.rs", "tests::runs")},
		lang.Selection{Root: "plain", Tests: slices.Concat(testsIn("tests/checks.rs", "works"), testsIn("src/bin/tool.rs", "tests::runs"))})
	want = []string{"gated tests::runs", "plain::bin/tool tests::runs", "plain::checks works"}
	if !slices.Equal(tests, want) || failed != 0 {
		t.Errorf("targets that another crate gates: ran %q with %d failed commands, want %q\n%s", tests, failed, want, output)
	}

	tests, output, failed = run(lang.Selection{Root: "two", Tests: slices.Concat(testsIn("src/util.rs", "tests::u"), testsIn("src/a.rs", "tests::x"))})
	want = []string{"two::bin/a tests::x", "two::bin/a util::tests::u", "two::bin/b util::tests::u"}
	if !slices.Equal(tests, want) || failed != 0 {
		t.Errorf("a file that two binaries share: ran %q with %d failed commands, want %q\n%s", tests, failed, want, output)
	}
}

func TestWorkspaceOfACrate(t *testing.T) {
	const crate = "[package]\nname = \"a\"\n"
	const members = "[workspace]\nmembers = [\"crates/*\"]\n"
	for _, c := range []struct {
		name  string
		repo  map[string]string
		crate string
		root  string
	}{
		{"a member two folders down",
			map[string]string{"Cargo.toml": members, "crates/a/Cargo.toml": crate}, "crates/a", "."},
		{"a root that is a package too",
			map[string]string{"Cargo.toml": crate + members}, ".", "."},
		{"the nearest of two workspaces",
			map[string]string{"Cargo.toml": members, "app/Cargo.toml": crate + "[workspace]\n", "app/helper/Cargo.toml": crate}, "app/helper", "app"},
		{"a crate in no workspace",
			map[string]string{"Cargo.toml": crate, "tools/a/Cargo.toml": crate}, "tools/a", "tools/a"},
		{"a parent outside the repository",
			map[string]string{"Cargo.toml": crate}, ".", "."},
		{"an excluded crate",
			map[string]string{"ws/Cargo.toml": "[workspace]\nexclude = [\"vendor\"]\n", "ws/vendor/a/Cargo.toml": crate}, "ws/vendor/a", "ws/vendor/a"},
		{"an excluded crate that a glob of members matches",
			map[string]string{"Cargo.toml": members + "exclude = [\"crates/old\"]\n", "crates/old/Cargo.toml": crate}, "crates/old", "crates/old"},
		{"a crate that members names inside an excluded folder",
			map[string]string{"Cargo.toml": "[workspace]\nmembers = [\"./vendor/a\"]\nexclude = [\"vendor/\"]\n", "vendor/a/Cargo.toml": crate}, "vendor/a", "."},
		{"a folder whose name only starts like an excluded one",
			map[string]string{"Cargo.toml": members + "exclude = [\"crates/a\"]\n", "crates/ab/Cargo.toml": crate}, "crates/ab", "."},
		{"a crate that the nearest workspace excludes",
			map[string]string{"Cargo.toml": "[workspace]\n", "sub/Cargo.toml": "[workspace]\nexclude = [\"a\"]\n", "sub/a/Cargo.toml": crate}, "sub/a", "."},
		{"a root that excludes its own folder",
			map[string]string{"Cargo.toml": "[workspace]\n", "app/Cargo.toml": crate + "[workspace]\nexclude = [\".\"]\n"}, "app", "app"},
		{"the workspace that package.workspace names",
			map[string]string{"Cargo.toml": "[workspace]\n", "ws/Cargo.toml": "[workspace]\n", "tools/a/Cargo.toml": crate + "workspace = \"../../ws\"\n"}, "tools/a", "ws"},
		{"a package.workspace outside the repository",
			map[string]string{"Cargo.toml": "[workspace]\n", "a/Cargo.toml": crate + "workspace = \"../../elsewhere\"\n"}, "a", "a"},
	} {
		if root, _ := parseMeta(inRepository(c.repo, c.crate)).workspace(c.crate); root != c.root {
			t.Errorf("%s: root %q, want %q", c.name, root, c.root)
		}
	}
	const excluding = "[workspace]\nexclude = [\"vendor\"]\n"
	for _, c := range []struct {
		name    string
		repo    map[string]string
		crate   string
		nextest bool
	}{
		{"no file",
			map[string]string{"Cargo.toml": members, "crates/a/Cargo.toml": crate}, "crates/a", false},
		{"the file at the root of the workspace",
			map[string]string{"Cargo.toml": members, ".config/nextest.toml": "", "crates/a/Cargo.toml": crate}, "crates/a", true},
		{"the file in a member only",
			map[string]string{"Cargo.toml": members, "crates/a/Cargo.toml": crate, "crates/a/.config/nextest.toml": ""}, "crates/a", false},
		{"the file in a crate of no workspace",
			map[string]string{"tools/a/Cargo.toml": crate, "tools/a/.config/nextest.toml": ""}, "tools/a", true},
		{"the file in an excluded crate",
			map[string]string{"Cargo.toml": excluding, "vendor/a/Cargo.toml": crate, "vendor/a/.config/nextest.toml": ""}, "vendor/a", true},
		{"the file at the root of the workspace that excludes the crate",
			map[string]string{"Cargo.toml": excluding, ".config/nextest.toml": "", "vendor/a/Cargo.toml": crate}, "vendor/a", false},
	} {
		if _, w := parseMeta(inRepository(c.repo, c.crate)).workspace(c.crate); w.Nextest != c.nextest {
			t.Errorf("%s: nextest %v, want %v", c.name, w.Nextest, c.nextest)
		}
	}
}
