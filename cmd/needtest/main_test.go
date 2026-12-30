package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// runMain makes the test binary run as needtest, so that no build is needed.
const runMain = "NEEDTEST_TEST_RUN_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(runMain) != "" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// command runs needtest on a repository.
func command(t *testing.T, dir string, args ...string) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	at := slices.Index(args, "--")
	if at < 0 {
		at = len(args)
	}
	cmd := exec.Command(exe, slices.Insert(slices.Clone(args), at, "--repo", dir)...)
	cmd.Env = append(os.Environ(), runMain+"=1")
	return cmd
}

func needtest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := command(t, dir, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("needtest %v: %v: %s", args, err, stderr.String())
	}
	return string(out)
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// repository returns a new Git repository whose one commit holds the files.
func repository(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	write(t, dir, files)
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "x")
	return dir
}

// changedShop holds a Go and a Python project, with a change that selects one of
// the two tests of each.
func changedShop(t *testing.T) (dir, base string) {
	t.Helper()
	dir = repository(t, map[string]string{
		"shop/go.mod":            "module example.com/shop\n",
		"shop/cart/cart.go":      "package cart\n\nfunc Total() int { return 1 }\n\nfunc Tax() int { return 1 }\n",
		"shop/cart/cart_test.go": "package cart\n\nimport \"testing\"\n\nfunc TestTotal(t *testing.T) { Total() }\n\nfunc TestTax(t *testing.T) { Tax() }\n",
		"web/pyproject.toml":     "",
		"web/app.py":             "def total():\n    return 1\n\ndef tax():\n    return 1\n",
		"web/test_app.py":        "from app import total, tax\n\ndef test_total():\n    total()\n\ndef test_tax():\n    tax()\n",
	})
	write(t, dir, map[string]string{
		"shop/cart/cart.go": "package cart\n\nfunc Total() int { return 2 }\n\nfunc Tax() int { return 1 }\n",
		"web/app.py":        "def total():\n    return 2\n\ndef tax():\n    return 1\n",
	})
	return dir, git(t, dir, "rev-parse", "HEAD")
}

func TestJSONOutput(t *testing.T) {
	dir, base := changedShop(t)
	want := `{
  "base": "BASE",
  "projects": [
    {
      "root": "shop",
      "language": "go",
      "all": false,
      "total": 2,
      "tests": [
        {
          "file": "cart/cart_test.go",
          "name": "TestTotal"
        }
      ],
      "commands": [
        [
          "go",
          "test",
          "-count=1",
          "-run",
          "^(TestTotal)$",
          "./cart"
        ]
      ]
    },
    {
      "root": "web",
      "language": "python",
      "all": false,
      "total": 2,
      "tests": [
        {
          "file": "test_app.py",
          "name": "test_total"
        }
      ],
      "commands": [
        [
          "python3",
          "-m",
          "pytest",
          "-q",
          "test_app.py::test_total"
        ]
      ]
    }
  ]
}
`
	want = strings.Replace(want, "BASE", base, 1)
	if got := needtest(t, dir, "--format", "json"); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

// The pattern of the Go problem matcher of actions/setup-go (matchers.json).
var goError = regexp.MustCompile(`^\s*(.+\.go):(?:(\d+):(\d+):)? (.*)`)

func checkNoGoError(t *testing.T, out string) {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if goError.MatchString(line) {
			t.Errorf("actions/setup-go takes this line for an error: %q", line)
		}
	}
}

func TestListIsNoGoError(t *testing.T) {
	if !goError.MatchString("./main.go:3:5: undefined: x") {
		t.Fatal("the pattern misses a compiler error")
	}
	dir, _ := changedShop(t)
	out := needtest(t, dir)
	if !strings.Contains(out, "TestTotal") {
		t.Fatalf("the Go test is not listed:\n%s", out)
	}
	checkNoGoError(t, out)
}

func TestListText(t *testing.T) {
	dir, _ := changedShop(t)
	want := "shop (go): 1 of 2 tests\n" +
		"  TestTotal (cart/cart_test.go)\n" +
		"web (python): 1 of 2 tests [no recording: run `needtest collect`]\n" +
		"  test_total (test_app.py)\n"
	if got := needtest(t, dir); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestImpactIsNoGoError(t *testing.T) {
	dir, _ := changedShop(t)
	out := needtest(t, dir, "impact")
	if !strings.Contains(out, "\n      1  Total (cart/cart.go)\n") {
		t.Errorf("no line gives Total, its 1 test and its file:\n%s", out)
	}
	checkNoGoError(t, out)
}
