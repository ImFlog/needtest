package rust

import (
	"slices"
	"testing"

	"github.com/ImFlog/affected/internal/lang"
)

func TestPlainPath(t *testing.T) {
	for in, want := range map[string]string{
		"factory::plan::parse":                                     "factory::plan::parse",
		"factory::plan::parse::{closure#0}::{closure#1}":           "factory::plan::parse",
		"<factory::plan::Plan>::new":                               "factory::plan::Plan::new",
		"<factory::a::B<u8> as core::convert::From<&str>>::from":   "factory::a::B::from",
		"factory::git::with::<factory::a::B, fn(u8) -> u8>::inner": "factory::git::with::inner",
		"<&factory::a::B as core::fmt::Display>::fmt":              "factory::a::B::fmt",
	} {
		if got := plainPath(in); got != want {
			t.Errorf("plainPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFunctionKeys(t *testing.T) {
	files := load(t, map[string]string{
		"src/lib.rs":          "pub struct A;\nimpl A { pub fn go(&self) {} pub const fn size() -> u8 { 1 } }",
		"src/main.rs":         "fn main() {}",
		"tests/it.rs":         "mod common;\nfn local() {}",
		"tests/common/mod.rs": "pub fn helper() {}",
	})
	// What a recording calls the function a binary holds.
	names := meta{Lib: "my_shop", Crate: "my_shop", Bins: map[string]string{"src/main.rs": "shop"}}.crateNames(map[string]string{"--test it": ""})
	for _, w := range []struct {
		file, name string
		compiled   string // "" when it cannot be recorded
	}{
		{"src/lib.rs", "A::go", "my_shop::A::go"},
		{"src/lib.rs", "A::size", ""}, // const: may run in the compiler
		{"src/lib.rs", "A", ""},       // a type
		{"src/main.rs", "main", "shop::main"},
		{"tests/it.rs", "local", "it::local"},
		{"tests/common/mod.rs", "helper", "it::common::helper"},
	} {
		s := find(t, files[w.file], w.name)
		keys := Adapter{}.FunctionKeys(&s)
		if w.compiled == "" {
			if len(keys) > 0 {
				t.Errorf("%s: %v, want no key", w.name, keys)
			}
			continue
		}
		if !slices.ContainsFunc(names.keys(w.compiled), func(k string) bool { return slices.Contains(keys, k) }) {
			t.Errorf("%s: %v, recorded as %v", w.name, keys, names.keys(w.compiled))
		}
	}
	if keys := names.keys("serde::de::parse"); len(keys) > 0 {
		t.Errorf("a dependency is recorded: %v", keys)
	}
}

func TestCommandsOfATest(t *testing.T) {
	binaries := map[string]string{"--lib": "L", "--bin shop": "B", "--test it": "I"}
	for _, w := range []struct {
		m    meta
		file string
		want []testCommand
	}{
		{meta{Lib: "s", LibPath: "src/lib.rs", Crate: "s"}, "src/a.rs", []testCommand{{"L", "a::t", false}}},
		{meta{Lib: "s", LibPath: "src/lib.rs", Crate: "s", BinMods: true}, "src/a.rs", []testCommand{{"L", "a::t", false}, {"B", "a::t", false}}},
		{meta{Lib: "s", LibPath: "src/lib.rs", Crate: "s"}, "tests/it.rs", []testCommand{{"I", "t", false}}},
		{meta{Lib: "s", LibPath: "src/lib.rs", Crate: "s"}, "tests/common/mod.rs", []testCommand{{"I", "common::t", false}, {"I", "t", false}}},
	} {
		if got := w.m.commands(lang.Test{File: w.file, Name: "t"}, binaries); !slices.Equal(got, w.want) {
			t.Errorf("%s: %v, want %v", w.file, got, w.want)
		}
	}
}
