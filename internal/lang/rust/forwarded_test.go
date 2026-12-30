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

// cargo and nextest refuse an option that is given twice, or both --quiet and
// --verbose.
func TestForwardedOptionWins(t *testing.T) {
	t.Run("cargo test", cargoTestOptionWins)
	t.Run("nextest", nextestOptionWins)
}

func cargoTestOptionWins(t *testing.T) {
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
		// cargo hands its --quiet to the test binary, which refuses it twice.
		{false, []string{"--", "-q"}, "[[cargo test --lib -- --exact b::tests::y -q]]"},
		{false, []string{"--", "--quiet"}, "[[cargo test --lib -- --exact b::tests::y --quiet]]"},
		{true, []string{"--", "-q"}, "[[cargo test --no-fail-fast -- -q]]"},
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

func nextestOptionWins(t *testing.T) {
	// The options of needtest that are left, without -v and with it.
	const (
		failFast, failFastV   = "--no-tests=warn --cargo-quiet --status-level=fail", "--no-tests=warn --status-level=pass"
		noTests, noTestsV     = "--no-fail-fast --cargo-quiet --status-level=fail", "--no-fail-fast --status-level=pass"
		level, levelV         = "--no-fail-fast --no-tests=warn --cargo-quiet", "--no-fail-fast --no-tests=warn"
		cargoLog, cargoLogV   = "--no-fail-fast --no-tests=warn --status-level=fail", "--no-fail-fast --no-tests=warn --status-level=pass"
		untouched, untouchedV = "--no-fail-fast --no-tests=warn --cargo-quiet --status-level=fail", "--no-fail-fast --no-tests=warn --status-level=pass"
	)
	for _, c := range []struct {
		args           []string
		quiet, verbose string
	}{
		{[]string{"--no-fail-fast"}, failFast, failFastV},
		{[]string{"--nff"}, failFast, failFastV},
		{[]string{"--fail-fast"}, failFast, failFastV},
		{[]string{"--ff"}, failFast, failFastV},
		{[]string{"--max-fail", "1"}, failFast, failFastV},
		{[]string{"--max-fail=1"}, failFast, failFastV},
		{[]string{"--no-tests", "pass"}, noTests, noTestsV},
		{[]string{"--no-tests=pass"}, noTests, noTestsV},
		{[]string{"--status-level", "all"}, level, levelV},
		{[]string{"--status-level=all"}, level, levelV},
		{[]string{"--cargo-verbose"}, cargoLog, cargoLogV},
		{[]string{"--final-status-level=all"}, untouched, untouchedV},
		{[]string{"--", "--max-fail=1"}, untouched, untouchedV},
	} {
		for verbose, own := range map[bool]string{false: c.quiet, true: c.verbose} {
			want := slices.Concat(nextestRun("-p shop-core@0.0.0 "+own+" --lib", "(binary_id(=shop-core) & (test(=tests::x)))"), c.args)
			got := groupedWith(twoCrates, lang.Options{Verbose: verbose, Args: c.args},
				lang.Selection{Root: "core", Tests: []lang.Test{{File: "src/lib.rs", Name: "tests::x"}}})[0]
			if !reflect.DeepEqual(got, [][]string{want}) {
				t.Errorf("%q, verbose %v:\ngot  %q\nwant %q", c.args, verbose, got, want)
			}
		}
	}
}

// A documentation test has to be built as the other tests are, and `cargo test`
// refuses the options that only nextest knows.
func TestForwardedToDocTests(t *testing.T) {
	for _, c := range []struct{ args, want []string }{
		{[]string{"-F", "x"}, []string{"-F", "x"}},
		{[]string{"-Fx"}, []string{"-Fx"}},
		{[]string{"-F=x"}, []string{"-F=x"}},
		{[]string{"--features", "x"}, []string{"--features", "x"}},
		{[]string{"--features=x"}, []string{"--features=x"}},
		{[]string{"--all-features", "--no-default-features"}, []string{"--all-features", "--no-default-features"}},
		{[]string{"-r"}, []string{"-r"}},
		{[]string{"--release"}, []string{"--release"}},
		{[]string{"--target", "wasm32-wasip1"}, []string{"--target", "wasm32-wasip1"}},
		{[]string{"--target=wasm32-wasip1"}, []string{"--target=wasm32-wasip1"}},
		{[]string{"--target-dir", "out"}, []string{"--target-dir", "out"}},
		{[]string{"--target-dir=out"}, []string{"--target-dir=out"}},
		{[]string{"--locked", "--offline", "--frozen"}, []string{"--locked", "--offline", "--frozen"}},
		{[]string{"--ignore-rust-version"}, []string{"--ignore-rust-version"}},
		{[]string{"--config", "net.offline=true"}, []string{"--config", "net.offline=true"}},
		{[]string{"--config=net.offline=true"}, []string{"--config=net.offline=true"}},
		{[]string{"--cargo-profile", "fast"}, []string{"--profile", "fast"}},
		{[]string{"--cargo-profile=fast"}, []string{"--profile=fast"}},
		{[]string{"-v", "--quiet", "--no-fail-fast", "--max-fail", "1", "-P", "ci", "--profile=ci"}, nil},
		{[]string{"--retries", "2", "--profile", "ci", "--features", "x", "--", "--nocapture"}, []string{"--features", "x"}},
		{[]string{"--", "--release"}, nil},
	} {
		got := groupedWith(twoCrates, lang.Options{Args: c.args},
			lang.Selection{Root: "core", Tests: []lang.Test{{File: "src/lib.rs", Name: "tests::x"}}, All: true})[0]
		want := append(strings.Fields("cargo test --quiet --no-fail-fast --doc -p shop-core@0.0.0"), c.want...)
		if len(got) != 2 || !slices.Equal(got[1], want) {
			t.Errorf("%q:\ngot  %q\nwant %q", c.args, got, want)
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
