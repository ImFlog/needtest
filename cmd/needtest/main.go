// Command needtest lists, or runs, the tests that cover the changes between
// a base commit and the working tree.
//
//	needtest [--base main] [--format text|json|cmd]   list them
//	needtest run [--base main] [-v] [-- arguments]    run them
//	needtest collect [--full] [--jobs 4]              record which functions each test runs
//	needtest impact [--format text|json]              the tests each symbol would select
//	needtest version                                  print the version, also --version
//
// What follows -- goes to the test runners of the first two, which take it as
// if typed after their own command.
//
// The first two use the recording made nearest to the commit checked out, if
// there is one; --static ignores it.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/ImFlog/needtest/internal/gitdiff"
	"github.com/ImFlog/needtest/internal/lang"
	"github.com/ImFlog/needtest/internal/lang/golang"
	"github.com/ImFlog/needtest/internal/lang/python"
	"github.com/ImFlog/needtest/internal/lang/rust"
	"github.com/ImFlog/needtest/internal/recording"
	"github.com/ImFlog/needtest/internal/selector"
)

// version is set at release time with -ldflags "-X main.version=...".
var version string

// buildVersion falls back to what Go records, so that a binary made by
// `go install` knows its version too.
func buildVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

func main() {
	command, args := "list", os.Args[1:]
	// Before the flags: --version would be read as a flag of list.
	if len(args) == 1 && (args[0] == "version" || args[0] == "--version" || args[0] == "-version") {
		fmt.Println("needtest", buildVersion())
		return
	}
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		command, args = args[0], args[1:]
	}
	// Cut before parsing: the flag package forgets where the -- was.
	var forwarded []string
	if at := slices.Index(args, "--"); at >= 0 {
		args, forwarded = args[:at], args[at+1:]
	}
	fs := flag.NewFlagSet("needtest "+command, flag.ExitOnError)
	dir := fs.String("repo", ".", "path inside the Git repository")
	coverage := fs.String("coverage", "", "recording to use, instead of the nearest one in .git/needtest")
	var base, format, out *string
	var verbose, static, full *bool
	var jobs *int
	switch command {
	case "list", "run", "impact":
		base = fs.String("base", "main", "commit, branch or tag to compare the working tree with")
		format = fs.String("format", "text", "output format: text, json or cmd")
		verbose = fs.Bool("v", false, "make the test runners print each test")
		static = fs.Bool("static", false, "ignore the recordings")
	case "collect":
		out = fs.String("out", "", "file to write, instead of .git/needtest/<commit>.json")
		full = fs.Bool("full", false, "record every test again")
		jobs = fs.Int("jobs", 4, "tests run at the same time")
	default:
		fatal(fmt.Errorf("unknown command %q: run, collect, impact, or none to list the tests", command))
	}
	fs.Parse(args)
	extra := fs.Args()
	if command == "collect" || command == "impact" { // they start no test runner of their own
		extra = append(extra, forwarded...)
	}
	if len(extra) > 0 {
		fatal(fmt.Errorf("unexpected argument %q", extra[0]))
	}

	repo, err := gitdiff.Open(*dir)
	if err != nil {
		fatal(err)
	}
	if command == "collect" {
		if err := collect(repo, *coverage, *out, *full, *jobs); err != nil {
			fatal(err)
		}
		return
	}
	var rec *recording.File
	distance := 0
	if !*static {
		if rec, distance, err = findRecording(repo, *coverage); err != nil {
			fatal(err)
		}
	}
	res, err := selector.Select(repo, *base, adapters, lang.Options{Verbose: *verbose, Args: forwarded}, rec)
	if err != nil {
		fatal(err)
	}
	describe := func(p *selector.Project) string { return summary(p, distance, *static) }

	switch {
	case command == "run":
		os.Exit(run(repo, res, describe))
	case command == "impact":
		printImpact(res, *format)
	case *format == "json":
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(res); err != nil {
			fatal(err)
		}
	case *format == "cmd":
		for _, p := range res.Projects {
			for _, c := range p.Commands {
				fmt.Printf("(cd %s && %s)\n", quote(p.Root), shellJoin(c))
			}
		}
	default:
		printText(res, describe)
	}
}

var adapters = []lang.Adapter{golang.Adapter{}, python.Adapter{}, rust.Adapter{}}

// findRecording loads the recording in file, or the nearest one. The tests are
// selected without a recording when Git does not know its commit: a shallow
// clone, a branch rewritten since.
func findRecording(repo *gitdiff.Repo, file string) (*recording.File, int, error) {
	if file == "" {
		return recording.Nearest(repo)
	}
	rec, err := recording.Load(file)
	if err != nil {
		return nil, 0, err
	}
	distance, err := repo.Distance(rec.Commit)
	if err != nil {
		fmt.Fprintf(os.Stderr, "needtest: %s ignored, its commit %.7s is not in this repository\n", file, rec.Commit)
		return nil, 0, nil
	}
	return rec, distance, nil
}

// collect records the tests of the commit checked out, starting from the
// nearest recording: only the tests that the changes since then can affect run
// again.
func collect(repo *gitdiff.Repo, from, out string, full bool, jobs int) error {
	commit, err := repo.Clean(true)
	if err != nil {
		return fmt.Errorf("a recording belongs to a commit: %w", err)
	}
	var old *recording.File
	if !full {
		if old, _, err = findRecording(repo, from); err != nil {
			return err
		}
	}
	res, err := selector.Select(repo, "HEAD", adapters, lang.Options{}, old)
	if err != nil {
		return err
	}
	rec := &recording.File{Commit: commit}
	refused := false
	for _, p := range res.Projects {
		if _, ok := p.Collector(); !ok || p.Total == 0 {
			continue
		}
		start := time.Now()
		r, again, err := p.Collect(filepath.Join(repo.Root, p.Root), jobs, func(done, of int) {
			if done%50 == 0 || done == of {
				fmt.Fprintf(os.Stderr, "%s: %d of %d tests\n", p.Root, done, of)
			}
		})
		var cannot lang.CannotRecord
		if errors.As(err, &cannot) {
			fmt.Fprintf(os.Stderr, "%s (%s): not recorded: %s\n", p.Root, p.Language, cannot)
			refused = true
			continue
		}
		if err != nil {
			return fmt.Errorf("%s: %w", p.Root, err)
		}
		fmt.Printf("%s (%s): recorded %d of %d tests in %s", p.Root, p.Language, again, len(r.Tests), time.Since(start).Round(time.Second))
		if again < len(r.Tests) {
			fmt.Printf(", the others still hold since %.7s", old.Commit)
		}
		fmt.Println()
		if n := len(r.Unknown); n > 0 {
			fmt.Printf("  %d failed, were skipped or took too long: selected from the code alone until they are recorded\n", n)
		}
		rec.Projects = append(rec.Projects, recording.Project{Root: p.Root, Language: p.Language, Recording: r})
	}
	if len(rec.Projects) == 0 {
		if refused {
			return errors.New("nothing recorded")
		}
		return errors.New("nothing to record: only the tests of Python and Rust projects can be, for now")
	}
	// A commit made meanwhile, or a test that writes in the project. The new
	// files that tests leave do not count: they are not in the commit.
	if now, err := repo.Clean(false); err != nil || now != commit {
		return fmt.Errorf("the working tree changed while the tests ran, nothing was kept (%v)", err)
	}
	file, err := rec.Save(repo, out)
	if err != nil {
		return err
	}
	fmt.Println(file)
	return nil
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "needtest:", err)
	os.Exit(2)
}

func summary(p *selector.Project, distance int, static bool) string {
	s := fmt.Sprintf("%s (%s): %d of %d tests", p.Root, p.Language, len(p.Tests), p.Total)
	_, collector := p.Collector()
	switch {
	case p.All:
		s += " [all: " + p.Reason + "]"
	case p.Recorded != "" && distance == 0:
		s += fmt.Sprintf(" [recorded at %.7s]", p.Recorded)
	case p.Recorded != "":
		s += fmt.Sprintf(" [recorded at %.7s, %s away]", p.Recorded, commits(distance))
	case collector && !static:
		s += " [no recording: run `needtest collect`]"
	}
	return s
}

func commits(n int) string {
	if n == 1 {
		return "1 commit"
	}
	return fmt.Sprintf("%d commits", n)
}

// No line may start "<file>.go: ": actions/setup-go annotates it as a compiler error.
func printText(res *selector.Result, describe func(*selector.Project) string) {
	for _, p := range res.Projects {
		fmt.Println(describe(p))
		for _, t := range p.Tests {
			fmt.Printf("  %s (%s)\n", t.Name, t.File)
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
				fmt.Printf("  %5d  %s (%s)\n", len(i.Tests), i.Symbol, i.File)
			}
		}
	}
	if format == "json" {
		json.NewEncoder(os.Stdout).Encode(all)
	}
}

// run executes the selected tests and returns the exit code.
func run(repo *gitdiff.Repo, res *selector.Result, describe func(*selector.Project) string) int {
	code := 0
	for _, p := range res.Projects {
		fmt.Println("==>", describe(p))
		for _, c := range p.Commands {
			fmt.Println("$", shellJoin(c))
			cmd := exec.Command(c[0], c[1:]...)
			cmd.Dir = filepath.Join(repo.Root, p.Root)
			cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
			if err := cmd.Run(); err != nil {
				fmt.Fprintln(os.Stderr, "needtest: command failed:", err)
				code = 1
			}
		}
	}
	return code
}

func quote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n'\"\\$^()[]{}|*?<>&;`#~") {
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
