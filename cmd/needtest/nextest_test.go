package main

import (
	"maps"
	"strings"
	"testing"
)

const shopManifest = "[package]\nname = \"my-shop\"\n[dependencies]\nshop-core = { path = \"../core\" }\n"

func coreLib(tax string) string {
	return "pub fn tax() -> u32 { " + tax + " }\n#[test]\nfn taxes() { tax(); }\n#[test]\nfn rounds() {}\n"
}

func shopLib(label string) string {
	return "use shop_core::tax;\nfn total() -> u32 { tax() }\nfn label() -> u32 { " + label + " }\n" +
		"#[test]\nfn totals() { total(); }\n#[test]\nfn labels() { label(); }\n"
}

func ping(n string) string { return "package ping\n\nfunc Ping() int { return " + n + " }\n" }

// cargoWorkspace is a repository with a Cargo workspace of two crates, my-shop
// using shop-core, and a Go project beside it. more adds or replaces files.
func cargoWorkspace(t *testing.T, more map[string]string) string {
	t.Helper()
	files := map[string]string{
		"Cargo.toml":             "[workspace]\nmembers = [\"crates/*\"]\n",
		"crates/core/Cargo.toml": "[package]\nname = \"shop-core\"\n",
		"crates/core/src/lib.rs": coreLib("1"),
		"crates/shop/Cargo.toml": shopManifest,
		"crates/shop/src/lib.rs": shopLib("1"),
		"svc/go.mod":             "module example.com/svc\n",
		"svc/ping/ping.go":       ping("1"),
		"svc/ping/ping_test.go":  "package ping\n\nimport \"testing\"\n\nfunc TestPing(t *testing.T) { Ping() }\n\nfunc TestIdle(t *testing.T) {}\n",
	}
	maps.Copy(files, more)
	return repository(t, files)
}

// The command that runs taxes and totals, which a change of tax selects.
const nextestTax = `(cd crates/shop && cargo nextest run -p shop-core@0.0.0 -p my-shop@0.0.0 --no-fail-fast --no-tests=warn` +
	` --cargo-quiet --status-level=fail --lib -E '(binary_id(=my-shop) & (test(=totals))) | (binary_id(=shop-core) & (test(=taxes)))')` + "\n"

func TestChooseRunner(t *testing.T) {
	genLib := func(n string) string {
		return "pub fn make() -> u32 { " + n + " }\n#[test]\nfn makes() { make(); }\n#[test]\nfn waits() {}\n"
	}
	dir := cargoWorkspace(t, map[string]string{
		"Cargo.toml":           "[workspace]\nmembers = [\"crates/*\"]\nexclude = [\"tools/gen\"]\n",
		".config/nextest.toml": "",
		"tools/gen/Cargo.toml": "[package]\nname = \"gen\"\n",
		"tools/gen/src/lib.rs": genLib("1"),
	})
	write(t, dir, map[string]string{"crates/core/src/lib.rs": coreLib("2"), "tools/gen/src/lib.rs": genLib("2")})

	want := nextestTax + "(cd tools/gen && cargo test --quiet --lib -- --exact makes)\n"
	if got := needtest(t, dir, "--format", "cmd"); got != want {
		t.Errorf("the excluded crate has no file of its own:\ngot:\n%s\nwant:\n%s", got, want)
	}

	write(t, dir, map[string]string{"tools/gen/.config/nextest.toml": ""})
	want = nextestTax + "(cd tools/gen && cargo nextest run -p gen@0.0.0 --no-fail-fast --no-tests=warn" +
		" --cargo-quiet --status-level=fail --lib -E '(binary_id(=gen) & (test(=makes)))')\n"
	if got := needtest(t, dir, "--format", "cmd"); got != want {
		t.Errorf("the excluded crate has its own file:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestKeepCargo(t *testing.T) {
	const want = "(cd crates/core && cargo test --quiet --lib -- --exact taxes)\n" +
		"(cd crates/shop && cargo test --quiet --lib -- --exact totals)\n"
	for _, c := range []struct {
		name string
		more map[string]string
	}{
		{"no file", nil},
		{"a file in a member only", map[string]string{"crates/shop/.config/nextest.toml": ""}},
	} {
		dir := cargoWorkspace(t, c.more)
		write(t, dir, map[string]string{"crates/core/src/lib.rs": coreLib("2")})
		if got := needtest(t, dir, "--format", "cmd"); got != want {
			t.Errorf("%s:\ngot:\n%s\nwant:\n%s", c.name, got, want)
		}
	}
}

// run prints each command before it starts it.
func TestNextestNothingSelected(t *testing.T) {
	dir := cargoWorkspace(t, map[string]string{".config/nextest.toml": ""})
	write(t, dir, map[string]string{"crates/core/src/lib.rs": "// A comment selects nothing.\n" + coreLib("1")})

	const want = "==> crates/core (rust): 0 of 2 tests\n" +
		"==> crates/shop (rust): 0 of 2 tests\n" +
		"==> svc (go): 0 of 2 tests\n"
	if got := needtest(t, dir, "run", "--static"); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestNextestWorkspace(t *testing.T) {
	dir := cargoWorkspace(t, map[string]string{
		".config/nextest.toml":   "",
		"crates/zeta/Cargo.toml": "[package]\nname = \"zeta\"\n",
		"crates/zeta/src/lib.rs": "#[test]\nfn alone() {}\n",
	})
	write(t, dir, map[string]string{"crates/core/src/lib.rs": coreLib("2"), "svc/ping/ping.go": ping("2")})

	want := `{
  "base": "BASE",
  "projects": [
    {
      "root": "crates/core",
      "language": "rust",
      "all": false,
      "total": 2,
      "tests": [
        {
          "file": "src/lib.rs",
          "name": "taxes"
        }
      ],
      "commands": []
    },
    {
      "root": "crates/shop",
      "language": "rust",
      "all": false,
      "total": 2,
      "tests": [
        {
          "file": "src/lib.rs",
          "name": "totals"
        }
      ],
      "commands": [
        [
          "cargo",
          "nextest",
          "run",
          "-p",
          "shop-core@0.0.0",
          "-p",
          "my-shop@0.0.0",
          "--no-fail-fast",
          "--no-tests=warn",
          "--cargo-quiet",
          "--status-level=fail",
          "--lib",
          "-E",
          "(binary_id(=my-shop) \u0026 (test(=totals))) | (binary_id(=shop-core) \u0026 (test(=taxes)))"
        ]
      ]
    },
    {
      "root": "crates/zeta",
      "language": "rust",
      "all": false,
      "total": 1,
      "tests": [],
      "commands": []
    },
    {
      "root": "svc",
      "language": "go",
      "all": false,
      "total": 2,
      "tests": [
        {
          "file": "ping/ping_test.go",
          "name": "TestPing"
        }
      ],
      "commands": [
        [
          "go",
          "test",
          "-count=1",
          "-run",
          "^(TestPing)$",
          "./ping"
        ]
      ]
    }
  ]
}
`
	want = strings.Replace(want, "BASE", git(t, dir, "rev-parse", "HEAD"), 1)
	if got := needtest(t, dir, "--format", "json"); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestFormatNextest(t *testing.T) {
	file := map[string]string{".config/nextest.toml": ""}
	both := "(binary_id(=my-shop) & (test(=totals))) | (binary_id(=shop-core) & (test(=taxes)))\n"
	for _, c := range []struct {
		name         string
		more, change map[string]string
		want         string
	}{
		{"one crate", file, map[string]string{"crates/shop/src/lib.rs": shopLib("2"), "svc/ping/ping.go": ping("2")},
			"(binary_id(=my-shop) & (test(=labels)))\n"},
		{"two crates", file, map[string]string{"crates/core/src/lib.rs": coreLib("2"), "svc/ping/ping.go": ping("2")}, both},
		{"a crate selected whole", file, map[string]string{"crates/shop/Cargo.toml": shopManifest + "[features]\n"},
			"(package(=my-shop))\n"},
		{"without the file", nil, map[string]string{"crates/core/src/lib.rs": coreLib("2")}, both},
		{"nothing selected", file, map[string]string{"svc/ping/ping.go": ping("2")}, ""},
	} {
		dir := cargoWorkspace(t, c.more)
		write(t, dir, c.change)
		if got := needtest(t, dir, "--format", "nextest"); got != c.want {
			t.Errorf("%s:\ngot:\n%s\nwant:\n%s", c.name, got, c.want)
		}
	}
}
