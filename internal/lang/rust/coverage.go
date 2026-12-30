package rust

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ianlancetaylor/demangle"

	"github.com/ImFlog/needtest/internal/lang"
)

const testTimeout = 3 * time.Minute

// Collect builds the tests with coverage and runs each one in a process of its
// own. The processes a test starts count too: they write their own profile.
func (Adapter) Collect(root, metaJSON string, tests []lang.Test, jobs int, progress func(done int)) (*lang.Recording, error) {
	m := parseMeta(metaJSON)
	tmp, err := os.MkdirTemp("", "needtest-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	profdata, err := findProfdata()
	if err != nil {
		return nil, err
	}

	// 1. Build only the binaries these tests need. The build scripts are
	// instrumented too: their profiles would land in the project without a
	// path of their own.
	args := []string{"test", "--no-run", "--message-format=json"}
	asked := map[string]bool{}
	for _, t := range tests {
		flags, _ := m.target(t.File)
		if !asked[flags] {
			asked[flags] = true
			args = append(args, strings.Fields(flags)...)
		}
	}
	build := exec.Command("cargo", args...)
	build.Dir = root
	build.Stderr = os.Stderr
	build.Env = append(os.Environ(),
		"RUSTFLAGS="+strings.TrimSpace(os.Getenv("RUSTFLAGS")+" -C instrument-coverage"),
		"CARGO_TARGET_DIR="+filepath.Join(root, "target", "needtest"),
		"LLVM_PROFILE_FILE="+filepath.Join(tmp, "build-%m.profraw"))
	out, err := build.Output()
	if err != nil {
		return nil, fmt.Errorf("cargo test --no-run: %w", err)
	}
	binaries := map[string]string{} // "--test config" -> its executable
	env := append(os.Environ(), "CARGO_MANIFEST_DIR="+root)
	for _, line := range bytes.Split(out, []byte("\n")) {
		var msg struct {
			Executable string
			Target     struct {
				Name string
				Kind []string
			}
			Profile struct{ Test bool }
		}
		if json.Unmarshal(line, &msg) != nil || msg.Executable == "" {
			continue
		}
		if !msg.Profile.Test {
			if msg.Target.Kind[0] == "bin" { // cargo tells the tests where they are
				env = append(env, "CARGO_BIN_EXE_"+msg.Target.Name+"="+msg.Executable)
			}
			continue
		}
		flag := "--" + msg.Target.Kind[0]
		if strings.HasSuffix(flag, "lib") {
			flag = "--lib"
		} else {
			flag += " " + msg.Target.Name
		}
		binaries[flag] = msg.Executable
	}

	// 2. Run each test alone.
	names := m.crateNames(binaries)
	rec := &lang.Recording{Tests: tests, Functions: map[string][]int{}}
	var mu sync.Mutex
	var wg sync.WaitGroup
	queue := make(chan int)
	done := 0
	for w := 0; w < max(jobs, 1); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range queue {
				ran, known, err := cover(root, filepath.Join(tmp, fmt.Sprint(i)), env, m.commands(tests[i], binaries), profdata, names)
				mu.Lock()
				if err != nil {
					fmt.Fprintf(os.Stderr, "needtest: %s: %s: %v\n", tests[i].File, tests[i].Name, err)
					rec.Unknown = append(rec.Unknown, i)
				}
				for _, f := range known {
					if _, ok := rec.Functions[f]; !ok {
						rec.Functions[f] = []int{}
					}
				}
				for _, f := range ran {
					rec.Functions[f] = append(rec.Functions[f], i)
				}
				done++
				progress(done)
				mu.Unlock()
			}
		}()
	}
	for i := range tests {
		queue <- i
	}
	close(queue)
	wg.Wait()
	for f := range rec.Functions {
		sort.Ints(rec.Functions[f])
	}
	sort.Ints(rec.Unknown)
	return rec, nil
}

// crateNames tells, for each crate compiled from the project, whether it is
// its code, a test binary, or both.
type crateNames struct {
	code, test map[string]bool
	cache      *sync.Map // mangled function name -> its keys
}

func (m meta) crateNames(binaries map[string]string) crateNames {
	names := crateNames{map[string]bool{m.Lib: true, m.Crate: true}, map[string]bool{}, &sync.Map{}}
	for _, name := range m.Bins {
		names.code[ident(name)] = true
	}
	for flag := range binaries {
		kind, name, _ := strings.Cut(flag, " ")
		switch kind {
		case "--test":
			names.test[ident(name)] = true
		case "--bin":
			names.code[ident(name)] = true
		}
	}
	return names
}

// keys returns the names under which a function is recorded: the scopes the
// parser gives to the files, see meta.scope.
func (n crateNames) keys(p string) []string {
	crate, inner, _ := strings.Cut(p, "::")
	var keys []string
	if n.code[crate] {
		keys = append(keys, p)
	}
	if n.test[crate] {
		keys = append(keys, "tests::"+p)
		if strings.Contains(inner, "::") { // tests/common/ is compiled into each test binary
			keys = append(keys, "tests::"+inner)
		}
	}
	return keys
}

// testCommand is a test binary and the name of a test in it, or how the names
// of several start.
type testCommand struct {
	binary, name string
	several      bool
}

// commands returns the ways to run a test: more than one when the binary that
// holds it cannot be told from its file.
func (m meta) commands(t lang.Test, binaries map[string]string) []testCommand {
	flags, modules := m.target(t.File)
	name := t.Name
	if modules != "" {
		name = modules + "::" + name
	}
	name, several := strings.CutSuffix(name, "*")
	if b := binaries[flags]; b != "" {
		return []testCommand{{b, name, several}}
	}
	var held []string // the flags of the binaries that may hold it
	ofSrc := flags == "--lib --bins" || flags == "--bins"
	for f := range binaries {
		if ofSrc && (f == "--lib" || strings.HasPrefix(f, "--bin ")) || flags == "--tests" && strings.HasPrefix(f, "--test ") {
			held = append(held, f)
		}
	}
	sort.Slice(held, func(i, j int) bool { // the library first
		return held[i] == "--lib" || held[j] != "--lib" && held[i] < held[j]
	})
	var out []testCommand
	for _, f := range held {
		out = append(out, testCommand{binaries[f], name, several})
		if _, inner, ok := strings.Cut(name, "::"); ok && flags == "--tests" { // tests/a/b.rs, when tests/a/main.rs holds it
			out = append(out, testCommand{binaries[f], inner, several})
		}
	}
	return out
}

// cover runs one test and returns the functions it ran, and all those of the
// binaries it started.
func cover(root, dir string, env []string, commands []testCommand, profdata string, names crateNames) (ran, known []string, err error) {
	defer os.RemoveAll(dir)
	err = fmt.Errorf("no test binary")
	raws := ""
	for i, c := range commands {
		raws = filepath.Join(dir, fmt.Sprint(i))
		home := filepath.Join(raws, "tmp") // what a test leaves in its temporary folder goes with the rest
		if err := os.MkdirAll(home, 0o755); err != nil {
			return nil, nil, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
		args := []string{"--exact", c.name}
		if c.several {
			args = []string{c.name}
		}
		cmd := exec.CommandContext(ctx, c.binary, args...)
		cmd.Dir = root
		cmd.Env = append(slices.Clip(env), "TMPDIR="+home, "LLVM_PROFILE_FILE="+filepath.Join(raws, "%m.profraw"))
		cmd.WaitDelay = 5 * time.Second // a process left behind keeps the output open
		var out []byte
		out, err = cmd.CombinedOutput()
		cancel()
		if err != nil || bytes.Contains(out, []byte("1 passed")) || c.several && !bytes.Contains(out, []byte(" 0 passed")) {
			break
		}
		err = fmt.Errorf("the test did not run")
	}
	profiles, _ := filepath.Glob(filepath.Join(raws, "*.profraw"))
	if len(profiles) == 0 {
		if err == nil {
			err = fmt.Errorf("no profile written")
		}
		return nil, nil, err
	}
	merged := filepath.Join(raws, "merged.profdata")
	args := append([]string{"merge", "--failure-mode=all", "-o", merged}, profiles...)
	if out, err := exec.Command(profdata, args...).CombinedOutput(); err != nil {
		return nil, nil, fmt.Errorf("llvm-profdata merge: %v: %s", err, out)
	}
	counts, showErr := exec.Command(profdata, "show", "--all-functions", "--counts", merged).Output()
	if showErr != nil {
		return nil, nil, fmt.Errorf("llvm-profdata show: %w", showErr)
	}
	ran, known = functions(counts, names)
	return ran, known, err
}

var countLine = regexp.MustCompile(`^    (?:Function count|Block counts): ?\[?(.*)`)

// functions reads the output of `llvm-profdata show --all-functions --counts`:
// a mangled name, then its counters. Any of them above zero means it ran: the
// first one is not always the function's entry.
func functions(out []byte, names crateNames) (ran, known []string) {
	seenRan, seenKnown := map[string]bool{}, map[string]bool{}
	name := ""
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "  _R") && strings.HasSuffix(line, ":") {
			name = strings.TrimSuffix(strings.TrimSpace(line), ":")
			continue
		}
		c := countLine.FindStringSubmatch(line)
		if c == nil || name == "" {
			continue
		}
		for _, f := range names.mangled(name) {
			if !seenKnown[f] {
				seenKnown[f] = true
				known = append(known, f)
			}
			if strings.Trim(c[1], "0, ]") != "" && !seenRan[f] {
				seenRan[f] = true
				ran = append(ran, f)
			}
		}
	}
	return ran, known
}

func (n crateNames) mangled(name string) []string {
	if v, ok := n.cache.Load(name); ok {
		return v.([]string)
	}
	keys := n.keys(functionPath(name))
	n.cache.Store(name, keys)
	return keys
}

// functionPath turns a mangled name into the path of the function in the
// source: shop::plan::Plan::parse, whatever its closures and type arguments.
func functionPath(mangled string) string {
	s, err := demangle.ToString(mangled, demangle.NoTemplateParams)
	if err != nil {
		return ""
	}
	return plainPath(s)
}

// plainPath reads a demangled path: <a::B as c::D>::e is a::B::e, a::f::<T>
// is a::f, and a::f::{closure#0} is a::f.
func plainPath(s string) string {
	if strings.HasPrefix(s, "<") {
		end := closing(s)
		if end < 0 {
			return ""
		}
		inner, rest := s[1:end], s[end+1:]
		depth := 0
		for i := 0; i < len(inner); i++ {
			switch inner[i] {
			case '<':
				depth++
			case '>':
				depth--
			case ' ':
				if depth == 0 && strings.HasPrefix(inner[i:], " as ") {
					inner = inner[:i]
				}
			}
		}
		inner = strings.TrimLeft(inner, "&*")
		inner = strings.TrimPrefix(strings.TrimPrefix(inner, "mut "), "const ")
		return trimPath(plainPath(inner) + rest)
	}
	return trimPath(s)
}

// closing returns the index of the > that closes the < at 0.
func closing(s string) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '<':
			depth++
		case '>':
			if i > 0 && s[i-1] == '-' {
				continue // ->
			}
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
}

func trimPath(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '<' { // type arguments
			end := closing(s[i:])
			if end < 0 {
				break
			}
			i += end
			continue
		}
		if s[i] == '{' { // {closure#0}, {shim...}
			break
		}
		b.WriteByte(s[i])
	}
	out := b.String()
	for strings.Contains(out, "::::") {
		out = strings.ReplaceAll(out, "::::", "::")
	}
	return strings.TrimSuffix(out, "::")
}

// findProfdata prefers the llvm-profdata of the Rust toolchain: another
// version may not read the profiles.
func findProfdata() (string, error) {
	if out, err := exec.Command("rustc", "--print", "target-libdir").Output(); err == nil {
		p := filepath.Join(filepath.Dir(strings.TrimSpace(string(out))), "bin", "llvm-profdata")
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	if p, err := exec.LookPath("llvm-profdata"); err == nil {
		return p, nil
	}
	if runtime.GOOS == "darwin" {
		if out, err := exec.Command("xcrun", "--find", "llvm-profdata").Output(); err == nil {
			return strings.TrimSpace(string(out)), nil
		}
	}
	return "", fmt.Errorf("llvm-profdata not found: run `rustup component add llvm-tools`")
}

// FunctionKeys returns the paths of the function s holds. A constant function
// may run in the compiler only, and a type is no function: they have none.
func (Adapter) FunctionKeys(s *lang.Symbol) []string {
	if !s.Function {
		return nil
	}
	var keys []string
	last := lastSegment(s.Name)
	for _, p := range s.Provides {
		if p.Name != last || p.Scope == lang.AnyMethod || p.Scope == binScope {
			continue
		}
		at := p.Scope + "::" + p.Name
		if rest, ok := strings.CutPrefix(at, "bin/"); ok { // the binary is a crate of its name
			at = ident(rest)
		}
		keys = append(keys, at)
	}
	return keys
}
