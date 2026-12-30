package rust

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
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

// twoCrates is a workspace that chooses nextest, and a crate that it excludes,
// which does not.
var twoCrates = map[string]string{
	"Cargo.toml":           "[workspace]\nmembers = [\"core\", \"shop\"]\nexclude = [\"tool\"]\n",
	".config/nextest.toml": "",
	"core/Cargo.toml":      "[package]\nname = \"shop-core\"\n",
	"core/src/lib.rs":      "",
	"shop/Cargo.toml":      "[package]\nname = \"my-shop\"\n",
	"shop/src/lib.rs":      "",
	"tool/Cargo.toml":      "[package]\nname = \"tool\"\n",
	"tool/src/lib.rs":      "",
}

func TestForwardedToNextest(t *testing.T) {
	one := []lang.Test{{File: "src/lib.rs", Name: "tests::x"}}
	args := []string{"--retries", "2", "--", "--nocapture"}
	for _, c := range []struct {
		name       string
		selections []lang.Selection
		want       [][][]string
	}{
		{"after the filter of two crates",
			[]lang.Selection{{Root: "core", Tests: one}, {Root: "shop", Tests: one}},
			[][][]string{{}, {slices.Concat(nextestRun("-p shop-core@0.0.0 -p my-shop@0.0.0"+quietRun+"--lib",
				"(binary_id(=my-shop) & (test(=tests::x))) | (binary_id(=shop-core) & (test(=tests::x)))"), args)}},
		},
		{"a crate selected whole",
			[]lang.Selection{{Root: "core", Tests: one, All: true}},
			[][][]string{{strings.Fields("cargo nextest run -p shop-core@0.0.0" + quietRun + "--retries 2 -- --nocapture"),
				strings.Fields("cargo test --quiet --no-fail-fast --doc -p shop-core@0.0.0")}},
		},
		{"an excluded crate keeps cargo test",
			[]lang.Selection{{Root: "core", Tests: one}, {Root: "tool", Tests: one}},
			[][][]string{
				{slices.Concat(nextestRun("-p shop-core@0.0.0"+quietRun+"--lib", "(binary_id(=shop-core) & (test(=tests::x)))"), args)},
				{strings.Fields("cargo test --quiet --lib --retries 2 -- --exact tests::x --nocapture")},
			},
		},
	} {
		if got := groupedWith(twoCrates, lang.Options{Args: args}, c.selections...); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\ngot  %q\nwant %q", c.name, got, c.want)
		}
	}
}
