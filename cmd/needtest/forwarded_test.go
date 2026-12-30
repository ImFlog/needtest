package main

import (
	"encoding/json"
	"errors"
	"os/exec"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// changedLanguages holds a Go, a Python and a Rust project, with a change that
// selects one of the two tests of each.
func changedLanguages(t *testing.T) string {
	t.Helper()
	dir := repository(t, map[string]string{
		"go/go.mod":            "module example.com/shop\n",
		"go/cart/cart.go":      "package cart\n\nfunc Total() int { return 1 }\n\nfunc Tax() int { return 1 }\n",
		"go/cart/cart_test.go": "package cart\n\nimport \"testing\"\n\nfunc TestTotal(t *testing.T) { Total() }\n\nfunc TestTax(t *testing.T) { Tax() }\n",
		"py/pyproject.toml":    "",
		"py/app.py":            "def total():\n    return 1\n\ndef tax():\n    return 1\n",
		"py/test_app.py":       "from app import total, tax\n\ndef test_total():\n    total()\n\ndef test_tax():\n    tax()\n",
		"rs/Cargo.toml":        "[package]\nname = \"shop\"\n",
		"rs/src/lib.rs":        rustLib("1"),
	})
	write(t, dir, map[string]string{
		"go/cart/cart.go": "package cart\n\nfunc Total() int { return 2 }\n\nfunc Tax() int { return 1 }\n",
		"py/app.py":       "def total():\n    return 2\n\ndef tax():\n    return 1\n",
		"rs/src/lib.rs":   rustLib("2"),
	})
	return dir
}

func rustLib(total string) string {
	return "pub fn total() -> u8 { " + total + " }\npub fn tax() -> u8 { 1 }\n" +
		"#[cfg(test)]\nmod tests {\n    #[test]\n    fn adds() { super::total(); }\n    #[test]\n    fn taxes() { super::tax(); }\n}\n"
}

// commandsOf returns the commands of each project of the JSON output.
func commandsOf(t *testing.T, out string) map[string][][]string {
	t.Helper()
	var res struct {
		Projects []struct {
			Root     string
			Commands [][]string
		}
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	commands := map[string][][]string{}
	for _, p := range res.Projects {
		commands[p.Root] = p.Commands
	}
	return commands
}

func TestForwardedArguments(t *testing.T) {
	dir := changedLanguages(t)
	plain := "(cd go && go test -count=1 -run '^(TestTotal)$' ./cart)\n" +
		"(cd py && python3 -m pytest -q test_app.py::test_total)\n" +
		"(cd rs && cargo test --quiet --lib -- --exact tests::adds)\n"
	forwarded := "(cd go && go test -count=1 -run '^(TestTotal)$' ./cart --opt 'a b')\n" +
		"(cd py && python3 -m pytest -q test_app.py::test_total --opt 'a b')\n" +
		"(cd rs && cargo test --quiet --lib --opt 'a b' -- --exact tests::adds)\n"
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--format", "cmd"}, plain},
		{[]string{"--format", "cmd", "--"}, plain},
		{[]string{"--format", "cmd", "--", "--opt", "a b"}, forwarded},
	} {
		if got := needtest(t, dir, c.args...); got != c.want {
			t.Errorf("%q: got:\n%s\nwant:\n%s", c.args, got, c.want)
		}
	}

	plainJSON := map[string][][]string{
		"go": {{"go", "test", "-count=1", "-run", "^(TestTotal)$", "./cart"}},
		"py": {{"python3", "-m", "pytest", "-q", "test_app.py::test_total"}},
		"rs": {{"cargo", "test", "--quiet", "--lib", "--", "--exact", "tests::adds"}},
	}
	forwardedJSON := map[string][][]string{
		"go": {{"go", "test", "-count=1", "-run", "^(TestTotal)$", "./cart", "--opt", "a b"}},
		"py": {{"python3", "-m", "pytest", "-q", "test_app.py::test_total", "--opt", "a b"}},
		"rs": {{"cargo", "test", "--quiet", "--lib", "--opt", "a b", "--", "--exact", "tests::adds"}},
	}
	for _, c := range []struct {
		args []string
		want map[string][][]string
	}{
		{[]string{"--format", "json"}, plainJSON},
		{[]string{"--format", "json", "--"}, plainJSON},
		{[]string{"--format", "json", "--", "--opt", "a b"}, forwardedJSON},
	} {
		if got := commandsOf(t, needtest(t, dir, c.args...)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: got %q, want %q", c.args, got, c.want)
		}
	}
}

func TestForwardedRefused(t *testing.T) {
	dir := changedLanguages(t)
	for _, c := range []struct {
		args    []string
		refused string
	}{
		{[]string{"run", "foo"}, "foo"},
		{[]string{"run", "foo", "--", "x"}, "foo"},
		{[]string{"impact", "--", "--features"}, "--features"},
		{[]string{"collect", "--", "--features"}, "--features"},
	} {
		cmd := command(t, dir, c.args...)
		var stderr strings.Builder
		cmd.Stderr = &stderr
		err := cmd.Run()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 2 {
			t.Errorf("%q: %v, want exit status 2", c.args, err)
		}
		if want := "needtest: unexpected argument \"" + c.refused + "\"\n"; stderr.String() != want {
			t.Errorf("%q: got %q, want %q", c.args, stderr.String(), want)
		}
	}
	list := needtest(t, dir)
	if got := needtest(t, dir, "--format", "nextest"); got != list {
		t.Errorf("--format nextest: got:\n%s\nwant the plain list:\n%s", got, list)
	}
}

// A shell must read the printed arguments back as they were given.
func TestForwardedQuoting(t *testing.T) {
	dir, _ := changedShop(t)
	want := "(cd shop && go test -count=1 -run '^(TestTotal)$' ./cart '#1' '~/x' 'a[1]' '{a,b}')\n" +
		"(cd web && python3 -m pytest -q test_app.py::test_total '#1' '~/x' 'a[1]' '{a,b}')\n"
	if got := needtest(t, dir, "--format", "cmd", "--", "#1", "~/x", "a[1]", "{a,b}"); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

// featureLib has a test and a documentation test that exist only with the
// feature x. The test prints what total returns.
func featureLib(total string) string {
	return "pub fn total() -> u32 { " + total + " }\n" +
		"/// ```\n/// assert!(shop::documented() > 0);\n/// ```\n#[cfg(feature = \"x\")]\npub fn documented() -> u32 { total() }\n" +
		"#[cfg(feature = \"x\")]\n#[test]\nfn totals() { println!(\"total is {}\", total()); }\n"
}

// Only the real cargo and nextest tell that they accept the arguments where
// they are put.
func TestForwardedRun(t *testing.T) {
	if exec.Command("cargo", "nextest", "--version").Run() != nil {
		t.Skip("cargo-nextest is not installed")
	}
	dir := repository(t, map[string]string{
		".gitignore": "Cargo.lock\n",
		"Cargo.toml": "[package]\nname = \"shop\"\nedition = \"2021\"\n[features]\nx = []\n",
		"src/lib.rs": featureLib("1"),
	})
	write(t, dir, map[string]string{"src/lib.rs": featureLib("2")})
	t.Setenv("CARGO_TARGET_DIR", t.TempDir())
	t.Setenv("CARGO_TERM_COLOR", "never")
	run := func(args ...string) string {
		t.Helper()
		out, err := command(t, dir, append([]string{"run", "--"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("needtest run -- %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	shows := func(runner string) {
		t.Helper()
		out := run("--features", "x", "--", "--nocapture")
		if !strings.Contains(out, "$ "+runner+" ") || !strings.Contains(out, "total is 2") {
			t.Errorf("%s did not run the test with the feature and show its text:\n%s", runner, out)
		}
	}

	shows("cargo test")
	run("-v")
	run("--features", "x", "--", "-q")

	write(t, dir, map[string]string{".config/nextest.toml": ""})
	shows("cargo nextest run")
	out := run("--status-level=all", "--max-fail", "1", "--no-tests=pass", "--cargo-verbose", "--features", "x")
	if !regexp.MustCompile(`PASS .*totals`).MatchString(out) {
		t.Errorf("nextest did not report the test that it ran:\n%s", out)
	}

	// A change of the manifest selects every test, the documentation tests too.
	write(t, dir, map[string]string{"Cargo.toml": "[package]\nname = \"shop\"\nedition = \"2021\"\n[features]\nx = []\ny = []\n"})
	// Only libtest writes this line: nextest hides the output of a test that passes.
	if out := run("--features", "x"); !strings.Contains(out, "test result: ok. 1 passed") {
		t.Errorf("the documentation test did not run with the feature:\n%s", out)
	}
}
