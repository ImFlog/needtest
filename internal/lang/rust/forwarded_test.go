package rust

import (
	"fmt"
	"testing"

	"github.com/ImFlog/needtest/internal/lang"
)

func TestForwardedToCargo(t *testing.T) {
	m := project(map[string]string{"Cargo.toml": manifest, "src/lib.rs": ""})
	exact := []lang.Test{{File: "src/b.rs", Name: "tests::y"}}
	pattern := []lang.Test{{File: "src/a.rs", Name: "tests::*"}, {File: "src/b.rs", Name: "tests::y"}}
	binaries := []lang.Test{{File: "src/b.rs", Name: "tests::y"}, {File: "tests/it.rs", Name: "z"}}
	macro := []lang.Test{{File: "tests/it.rs", Name: "*"}}
	before := []string{"--locked"}
	after := []string{"--", "--nocapture"}
	both := []string{"--locked", "--", "--nocapture"}
	for _, c := range []struct {
		what  string
		tests []lang.Test
		all   bool
		args  []string
		want  string
	}{
		{"exact names", exact, false, before, "[[cargo test --quiet --lib --locked -- --exact b::tests::y]]"},
		{"exact names", exact, false, after, "[[cargo test --quiet --lib -- --exact b::tests::y --nocapture]]"},
		{"exact names", exact, false, both, "[[cargo test --quiet --lib --locked -- --exact b::tests::y --nocapture]]"},
		{"pattern and name", pattern, false, before, "[[cargo test --quiet --lib --locked -- a::tests::] [cargo test --quiet --lib --locked -- --exact b::tests::y]]"},
		{"pattern and name", pattern, false, after, "[[cargo test --quiet --lib -- a::tests:: --nocapture] [cargo test --quiet --lib -- --exact b::tests::y --nocapture]]"},
		{"pattern and name", pattern, false, both, "[[cargo test --quiet --lib --locked -- a::tests:: --nocapture] [cargo test --quiet --lib --locked -- --exact b::tests::y --nocapture]]"},
		{"two binaries", binaries, false, before, "[[cargo test --quiet --lib --locked -- --exact b::tests::y] [cargo test --quiet --test it --locked -- --exact z]]"},
		{"two binaries", binaries, false, after, "[[cargo test --quiet --lib -- --exact b::tests::y --nocapture] [cargo test --quiet --test it -- --exact z --nocapture]]"},
		{"two binaries", binaries, false, both, "[[cargo test --quiet --lib --locked -- --exact b::tests::y --nocapture] [cargo test --quiet --test it --locked -- --exact z --nocapture]]"},
		{"macro at the root", macro, false, before, "[[cargo test --quiet --test it --locked]]"},
		{"macro at the root", macro, false, after, "[[cargo test --quiet --test it -- --nocapture]]"},
		{"macro at the root", macro, false, both, "[[cargo test --quiet --test it --locked -- --nocapture]]"},
		{"whole crate", exact, true, before, "[[cargo test --quiet --no-fail-fast --locked]]"},
		{"whole crate", exact, true, after, "[[cargo test --quiet --no-fail-fast -- --nocapture]]"},
		{"whole crate", exact, true, both, "[[cargo test --quiet --no-fail-fast --locked -- --nocapture]]"},
		{"nothing after the second --", macro, false, []string{"--locked", "--"}, "[[cargo test --quiet --test it --locked]]"},
		{"a third -- is for the test binary", exact, false, []string{"--", "--", "x"}, "[[cargo test --quiet --lib -- --exact b::tests::y -- x]]"},
	} {
		got := fmt.Sprint(Adapter{}.TestCommands(m, c.tests, c.all, lang.Options{Args: c.args}))
		if got != c.want {
			t.Errorf("%s, %q:\ngot  %s\nwant %s", c.what, c.args, got, c.want)
		}
	}
}

// cargo refuses an option that is given twice, or both --quiet and --verbose.
func TestForwardedOptionWins(t *testing.T) {
	m := project(map[string]string{"Cargo.toml": manifest, "src/lib.rs": ""})
	tests := []lang.Test{{File: "src/b.rs", Name: "tests::y"}}
	type run struct {
		all  bool
		args []string
		want string
	}
	cases := []run{
		{true, []string{"--no-fail-fast"}, "[[cargo test --quiet --no-fail-fast]]"},
		{false, []string{"--no-fail-fast"}, "[[cargo test --quiet --lib --no-fail-fast -- --exact b::tests::y]]"},
		{false, []string{"--", "-q"}, "[[cargo test --quiet --lib -- --exact b::tests::y -q]]"},
		{true, []string{"--", "--no-fail-fast"}, "[[cargo test --quiet --no-fail-fast -- --no-fail-fast]]"},
	}
	for _, option := range []string{"-q", "--quiet", "-v", "-vv", "--verbose"} {
		cases = append(cases,
			run{false, []string{option}, "[[cargo test --lib " + option + " -- --exact b::tests::y]]"},
			run{true, []string{option}, "[[cargo test --no-fail-fast " + option + "]]"})
	}
	for _, c := range cases {
		got := fmt.Sprint(Adapter{}.TestCommands(m, tests, c.all, lang.Options{Args: c.args}))
		if got != c.want {
			t.Errorf("cargo test, %q:\ngot  %s\nwant %s", c.args, got, c.want)
		}
	}
}
