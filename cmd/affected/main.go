// Command affected lists, or runs, the tests that cover the changes between
// a base commit and the working tree.
//
//	affected [--base main] [--format text|json|cmd]
//	affected run [--base main] [-v]
//	affected impact [--format text|json]   the tests each symbol would select
//
// --scip <file|auto> resolves the Rust names with the index of rust-analyzer.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/ImFlog/affected/internal/gitdiff"
	"github.com/ImFlog/affected/internal/lang"
	"github.com/ImFlog/affected/internal/lang/golang"
	"github.com/ImFlog/affected/internal/lang/python"
	"github.com/ImFlog/affected/internal/lang/rust"
	"github.com/ImFlog/affected/internal/selector"
)

func main() {
	args := os.Args[1:]
	runTests := len(args) > 0 && args[0] == "run"
	impact := len(args) > 0 && args[0] == "impact"
	if runTests || impact {
		args = args[1:]
	}
	fs := flag.NewFlagSet("affected", flag.ExitOnError)
	base := fs.String("base", "main", "commit, branch or tag to compare the working tree with")
	format := fs.String("format", "text", "output format: text, json or cmd")
	verbose := fs.Bool("v", false, "make the test runners print each test")
	dir := fs.String("repo", ".", "path inside the Git repository")
	index := fs.String("scip", "", "rust: SCIP index to resolve names with, or auto to run rust-analyzer")
	fs.Parse(args)

	repo, err := gitdiff.Open(*dir)
	if err != nil {
		fatal(err)
	}
	adapters := []lang.Adapter{golang.Adapter{}, python.Adapter{}, rust.Adapter{SCIP: *index}}
	res, err := selector.Select(repo, *base, adapters, *verbose)
	if err != nil {
		fatal(err)
	}

	if runTests {
		os.Exit(run(repo, res))
	}
	if impact {
		printImpact(res, *format)
		return
	}
	switch *format {
	case "json":
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		enc.Encode(res)
	case "cmd":
		for _, p := range res.Projects {
			for _, c := range p.Commands {
				fmt.Printf("(cd %s && %s)\n", quote(p.Root), shellJoin(c))
			}
		}
	default:
		printText(res)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "affected:", err)
	os.Exit(2)
}

func summary(p *selector.Project) string {
	s := fmt.Sprintf("%s (%s): %d of %d tests", p.Root, p.Language, len(p.Tests), p.Total)
	if p.All {
		s += " [all: " + p.Reason + "]"
	}
	return s
}

func printText(res *selector.Result) {
	for _, p := range res.Projects {
		fmt.Println(summary(p))
		for _, t := range p.Tests {
			fmt.Printf("  %s: %s\n", t.File, t.Name)
		}
	}
}

func printImpact(res *selector.Result, format string) {
	all := map[string][]selector.Impact{}
	for _, p := range res.Projects {
		impacts := p.Impacts()
		all[p.Root+" ("+p.Language+")"] = impacts
		if format != "json" {
			fmt.Printf("%s (%s): %d tests\n", p.Root, p.Language, p.Total)
			for _, i := range impacts {
				fmt.Printf("  %5d  %s: %s\n", len(i.Tests), i.File, i.Symbol)
			}
		}
	}
	if format == "json" {
		json.NewEncoder(os.Stdout).Encode(all)
	}
}

// run executes the selected tests and returns the exit code.
func run(repo *gitdiff.Repo, res *selector.Result) int {
	code := 0
	for _, p := range res.Projects {
		fmt.Println("==>", summary(p))
		for _, c := range p.Commands {
			fmt.Println("$", shellJoin(c))
			cmd := exec.Command(c[0], c[1:]...)
			cmd.Dir = filepath.Join(repo.Root, p.Root)
			cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
			if err := cmd.Run(); err != nil {
				fmt.Fprintln(os.Stderr, "affected: command failed:", err)
				code = 1
			}
		}
	}
	return code
}

func quote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n'\"\\$^()|*?<>&;`") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func shellJoin(args []string) string {
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = quote(a)
	}
	return strings.Join(q, " ")
}
