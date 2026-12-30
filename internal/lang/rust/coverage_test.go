package rust

import (
	"slices"
	"testing"

	"github.com/ImFlog/needtest/internal/lang"
)

func TestPlainPath(t *testing.T) {
	for in, want := range map[string]string{
		"shop::plan::parse":                                   "shop::plan::parse",
		"shop::plan::parse::{closure#0}::{closure#1}":         "shop::plan::parse",
		"<shop::plan::Plan>::new":                             "shop::plan::Plan::new",
		"<shop::a::B<u8> as core::convert::From<&str>>::from": "shop::a::B::from",
		"shop::git::with::<shop::a::B, fn(u8) -> u8>::inner":  "shop::git::with::inner",
		"<&shop::a::B as core::fmt::Display>::fmt":            "shop::a::B::fmt",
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

	// Without a library nor a main binary, any binary may hold a shared file.
	got := meta{Crate: "s"}.commands(lang.Test{File: "src/util.rs", Name: "t"}, map[string]string{"--bin b": "B", "--bin a": "A"})
	want := []testCommand{{"A", "util::t", false}, {"B", "util::t", false}}
	if !slices.Equal(got, want) {
		t.Errorf("a file that two binaries share: %v, want %v", got, want)
	}
}
