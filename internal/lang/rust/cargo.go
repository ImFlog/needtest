package rust

import (
	"cmp"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/ImFlog/needtest/internal/lang"
)

// target returns the `cargo test` flags that build the test binary holding
// the tests of a file, and the module path the file has in it. Where the
// binary cannot be told from the path, it returns every binary it can be:
// --exact makes the others run nothing.
func (m meta) target(rel string) (flags, modules string) {
	if mod, ok := m.Mods[rel]; ok {
		flags, _ = m.target(mod.Root)
		return flags, mod.Path
	}
	if name, ok := m.Tests[rel]; ok {
		return "--test " + name, ""
	}
	if name, ok := m.Bins[rel]; ok {
		return "--bin " + name, ""
	}
	scope := m.scope(rel)
	_, inner, _ := strings.Cut(scope, "::")
	switch {
	case strings.HasPrefix(scope, "bin/"):
		name, _, _ := strings.Cut(strings.TrimPrefix(scope, "bin/"), "::")
		return "--bin " + name, inner
	case strings.HasPrefix(rel, "tests/"):
		dir, base := path.Split(strings.TrimPrefix(rel, "tests/"))
		if dir == "" {
			return "--test " + strings.TrimSuffix(base, ".rs"), ""
		}
		if base == "main.rs" && strings.Count(dir, "/") == 1 {
			return "--test " + strings.TrimSuffix(dir, "/"), ""
		}
		return "--tests", inner
	case m.Lib == "":
		if name, ok := m.Bins["src/main.rs"]; ok {
			return "--bin " + name, inner
		}
		return "--bins", inner
	case m.BinMods:
		return "--lib --bins", inner
	}
	return "--lib", inner
}

func (m meta) isTestTarget(rel string) bool {
	_, placed := m.Mods[rel]
	return placed || strings.HasPrefix(rel, "src/") || strings.HasPrefix(rel, "tests/") || m.Tests[rel] != "" ||
		m.Bins[rel] != "" || rel == m.LibPath
}

// GroupCommands runs the selected tests of a workspace that chooses nextest in
// one command, given to its last selected crate. The others keep TestCommands.
func (a Adapter) GroupCommands(selections []lang.Selection, opts lang.Options) [][][]string {
	out := make([][][]string, len(selections))
	workspaces := map[string][]int{} // folder -> the selections it holds
	for i, s := range selections {
		dir, w := parseMeta(s.Meta).workspace(s.Root)
		if !w.Nextest {
			out[i] = a.TestCommands(s.Meta, s.Tests, s.All, opts)
			continue
		}
		out[i] = [][]string{}
		workspaces[dir] = append(workspaces[dir], i)
	}
	for _, held := range workspaces {
		crates := make([]lang.Selection, len(held))
		for i, j := range held {
			crates[i] = selections[j]
		}
		out[held[len(held)-1]] = nextestCommands(crates, opts)
	}
	return out
}

// nextestCommands runs the selections of one workspace, from the folder of any
// of its crates.
func nextestCommands(crates []lang.Selection, opts lang.Options) [][]string {
	cmd := []string{"cargo", "nextest", "run"}
	targets := map[string]bool{}
	gated := map[string]bool{}
	needed := map[string]bool{} // targets with a selected test that --tests or --bins may leave out
	off := false                // whether one of them has test = false
	var clauses []clause
	var documented []string
	var whole, part bool // whether some crate is selected whole, or in part
	for _, c := range crates {
		m := parseMeta(c.Meta)
		spec := m.spec(c.Root)
		cmd = append(cmd, "-p", spec)
		maps.Copy(gated, m.Gated)
		byFlags := m.clauses(c)
		clauses = slices.AppendSeq(clauses, maps.Values(byFlags))
		if c.All {
			whole = true
			if m.Doctests {
				documented = append(documented, "-p", spec)
			}
			continue
		}
		part = true
		for flags := range byFlags {
			if flags == "--lib --bins" { // nextest takes each flag once
				targets["--lib"], targets["--bins"] = true, true
				continue
			}
			targets[flags] = true
			off = off || m.Off[flags]
			if m.Gated[flags] || m.Off[flags] {
				needed[flags] = true
			}
		}
	}
	cmd = append(cmd, runOptions(opts)...)
	if !whole { // only cargo's own targets are all those of a crate
		widen(targets, gated, needed, off)
		for _, flags := range slices.Sorted(maps.Keys(targets)) {
			cmd = append(cmd, strings.Fields(flags)...)
		}
	}
	if part {
		cmd = append(cmd, "-E", joinClauses(clauses))
	}
	cmd = append(cmd, opts.Args...) // nextest reads a second -- itself
	cmds := [][]string{cmd}
	if len(documented) > 0 { // nextest runs no documentation test
		doc := []string{"cargo", "test"}
		if !opts.Verbose {
			doc = append(doc, "--quiet")
		}
		toCargo, _ := split(opts.Args)
		cmds = append(cmds, slices.Concat(doc, []string{"--no-fail-fast", "--doc"}, documented, buildOptions(toCargo)))
	}
	return cmds
}

// runOptions are the options that needtest gives to nextest, but for those that
// an option of the user replaces.
func runOptions(opts lang.Options) (out []string) {
	toCargo, _ := split(opts.Args)
	if !given(toCargo, "--no-fail-fast", "--nff", "--fail-fast", "--ff", "--max-fail") {
		out = append(out, "--no-fail-fast")
	}
	if !given(toCargo, "--no-tests") {
		out = append(out, "--no-tests=warn")
	}
	if !opts.Verbose && !given(toCargo, "--cargo-verbose") {
		out = append(out, "--cargo-quiet")
	}
	if !given(toCargo, "--status-level") {
		level := "--status-level=fail"
		if opts.Verbose {
			level = "--status-level=pass"
		}
		out = append(out, level)
	}
	return out
}

// buildOptions returns those of the arguments for nextest that `cargo test`
// reads too, and that decide what is built.
func buildOptions(args []string) (out []string) {
	for i := 0; i < len(args); i++ {
		name, _, inline := strings.Cut(args[i], "=")
		switch name {
		case "--all-features", "--no-default-features", "-r", "--release", "--locked", "--offline", "--frozen",
			"--ignore-rust-version":
			out = append(out, args[i])
		case "-F", "--features", "--target", "--target-dir", "--config":
			out = append(out, args[i])
			if !inline && i+1 < len(args) {
				i++
				out = append(out, args[i])
			}
		case "--cargo-profile": // nextest keeps --profile for its own profiles
			out = append(out, "--profile"+strings.TrimPrefix(args[i], name))
			if !inline && i+1 < len(args) {
				i++
				out = append(out, args[i])
			}
		default:
			if strings.HasPrefix(name, "-F") {
				out = append(out, args[i])
			}
		}
	}
	return out
}

// widen replaces the names that cargo would refuse or ignore. A flag that names
// a target gated behind missing features in one package fails, even when it is
// meant for another. --tests and --bins skip such a target without a word, so
// the names stay when a selected test is in one. --tests also drops the names
// and the targets with test = false: a glob takes them, but fails on a gated one.
func widen(targets, gated, needed map[string]bool, off bool) {
	for kind, all := range map[string]string{"--test ": "--tests", "--bin ": "--bins"} {
		var refused, skipped bool
		for flags := range targets {
			refused = refused || strings.HasPrefix(flags, kind) && gated[flags]
		}
		for flags := range needed {
			skipped = skipped || strings.HasPrefix(flags, kind)
		}
		if refused && !skipped {
			maps.DeleteFunc(targets, func(flags string, _ bool) bool { return strings.HasPrefix(flags, kind) })
			targets[all] = true
		}
	}
	gatedTest := false
	for flags := range gated {
		gatedTest = gatedTest || strings.HasPrefix(flags, "--test ")
	}
	if targets["--tests"] && off && !gatedTest {
		maps.DeleteFunc(targets, func(flags string, _ bool) bool { return flags == "--tests" || strings.HasPrefix(flags, "--test ") })
		targets["--test *"] = true
	}
}

// spec names the package for -p. The version tells it apart from a dependency
// of the same name.
func (m meta) spec(root string) string {
	version := m.Version
	if version == "" {
		_, w := m.workspace(root)
		version = w.Package.Version
	}
	if version == "" {
		return m.Package
	}
	return m.Package + "@" + version
}

// clauses selects the tests of one crate, by the cargo flags of their binaries,
// or under "" for a crate selected whole.
func (m meta) clauses(s lang.Selection) map[string]clause {
	if s.All {
		return map[string]clause{"": {binary: "package(=" + m.Package + ")"}}
	}
	full := m.fullBinaries(s.Every, s.Tests)
	out := map[string]clause{}
	for flags, names := range m.names(s.Tests) {
		if full[flags] {
			names = []string{"*"}
		}
		out[flags] = newClause(m.binaryFilter(flags), names)
	}
	return out
}

// fullBinaries returns the cargo flags of the binaries whose tests are all
// selected, among the flags that build one binary.
func (m meta) fullBinaries(every, selected []lang.Test) map[string]bool {
	picked := map[lang.Test]bool{}
	for _, t := range selected {
		picked[t] = true
	}
	full, missed := map[string]bool{}, map[string]bool{} // by cargo flags
	for _, t := range every {
		flags, _ := m.target(t.File)
		if picked[t] {
			full[flags] = true
		} else {
			missed[flags] = true
		}
	}
	for flags := range full {
		shared := missed["--lib --bins"] || missed["--bins"] // in a file that the binary may hold with others
		if strings.HasPrefix(flags, "--test ") {
			shared = missed["--tests"]
		}
		if flags == "--tests" || flags == "--bins" || flags == "--lib --bins" || missed[flags] || shared {
			delete(full, flags)
		}
	}
	return full
}

// clause selects some tests of the binaries that binary matches, all of them
// when tests is empty.
type clause struct{ binary, tests string }

// newClause selects some names. A name that ends with * is a part of them, as
// libtest reads it: a * alone is all of them.
func newClause(binary string, names []string) clause {
	matchers := make([]string, len(names))
	for i, n := range names {
		start, many := strings.CutSuffix(n, "*")
		switch {
		case !many:
			matchers[i] = "test(=" + n + ")"
		case start == "":
			return clause{binary: binary}
		default:
			matchers[i] = "test(~" + start + ")"
		}
	}
	slices.Sort(matchers)
	return clause{binary, strings.Join(slices.Compact(matchers), " | ")}
}

func (c clause) String() string {
	if c.tests == "" {
		return "(" + c.binary + ")"
	}
	return "(" + c.binary + " & (" + c.tests + "))"
}

// maxFilter keeps a filter under what Linux accepts as one argument, 128 kB.
const maxFilter = 120_000

// joinClauses makes one filter. When it is too long, the longest clauses select
// their whole binaries: more tests rather than a command that cannot start.
func joinClauses(clauses []clause) string {
	slices.SortFunc(clauses, func(a, b clause) int {
		return cmp.Or(cmp.Compare(len(b.tests), len(a.tests)), cmp.Compare(a.binary, b.binary))
	})
	parts := make([]string, len(clauses))
	for i, c := range clauses {
		parts[i] = c.String()
	}
	for i := 0; i < len(parts) && len(strings.Join(parts, " | ")) > maxFilter; i++ {
		parts[i] = clause{binary: clauses[i].binary}.String()
	}
	slices.Sort(parts)
	return strings.Join(parts, " | ")
}

// binaryFilter matches the binaries that some `cargo test` flags build.
func (m meta) binaryFilter(flags string) string {
	ofPackage := "package(=" + m.Package + ")"
	switch flags {
	case "--tests":
		return ofPackage + " & kind(=test)"
	case "--bins":
		return ofPackage + " & kind(=bin)"
	case "--lib --bins":
		kinds := "kind(=lib) | kind(=bin)"
		if m.ProcMacro {
			kinds += " | kind(=proc-macro)"
		}
		return ofPackage + " & (" + kinds + ")"
	case "--lib":
		return "binary_id(=" + m.Package + ")"
	}
	kind, name, _ := strings.Cut(flags, " ")
	if kind == "--bin" {
		name = "bin/" + name
	}
	return "binary_id(=" + m.Package + "::" + name + ")"
}

// names groups some tests by the `cargo test` flags of the binary that holds
// them, under their names in that binary.
func (m meta) names(tests []lang.Test) map[string][]string {
	out := map[string][]string{}
	for _, t := range tests {
		flags, modules := m.target(t.File)
		name := strings.TrimPrefix(modules+"::"+t.Name, "::")
		out[flags] = append(out[flags], name)
		if flags == "--tests" { // tests/a/b.rs, when tests/a/main.rs holds it
			if _, inner, ok := strings.Cut(name, "::"); ok {
				out[flags] = append(out[flags], inner)
			}
		}
	}
	return out
}

// split separates the arguments for cargo from those for the test binary, which
// follow a second --.
func split(args []string) (toCargo, toBinary []string) {
	if at := slices.Index(args, "--"); at >= 0 {
		return args[:at], args[at+1:]
	}
	return args, nil
}

// given reports whether the arguments hold one of the options, with a value
// after = or without. cargo and nextest refuse an option given twice, so that of
// the user takes the place of needtest's.
func given(args []string, options ...string) bool {
	return slices.ContainsFunc(args, func(a string) bool {
		name, _, _ := strings.Cut(a, "=")
		return slices.Contains(options, name)
	})
}

// TestCommands returns one `cargo test` per test binary. The names given to
// libtest apply to every binary of a call, so a shared call would also run
// the tests of the same name in the others.
func (Adapter) TestCommands(metaJSON string, tests []lang.Test, all bool, opts lang.Options) [][]string {
	toCargo, toBinary := split(opts.Args)
	base := []string{"cargo", "test"}
	// cargo hands --quiet to the test binary, so one given after -- counts too.
	if !opts.Verbose && !given(toCargo, "-q", "--quiet", "-v", "-vv", "--verbose") && !given(toBinary, "-q", "--quiet") {
		base = append(base, "--quiet")
	}
	// command adds the arguments of the user around those of the test binary.
	command := func(cmd []string, forBinary ...string) []string {
		cmd = slices.Concat(cmd, toCargo)
		if after := slices.Concat(forBinary, toBinary); len(after) > 0 {
			cmd = append(append(cmd, "--"), after...)
		}
		return cmd
	}
	if all { // the documentation tests too, which no selection lists
		if !given(toCargo, "--no-fail-fast") {
			base = append(base, "--no-fail-fast")
		}
		return [][]string{command(base)}
	}
	names := parseMeta(metaJSON).names(tests)
	exact, patterns := map[string][]string{}, map[string][]string{}
	for flags, ns := range names {
		for _, n := range ns {
			if start, ok := strings.CutSuffix(n, "*"); ok {
				patterns[flags] = append(patterns[flags], start)
			} else {
				exact[flags] = append(exact[flags], n)
			}
		}
	}
	cmds := [][]string{}
	for _, f := range slices.Sorted(maps.Keys(names)) {
		cmd := append(slices.Clone(base), strings.Fields(f)...)
		if ps := patterns[f]; len(ps) > 0 {
			slices.Sort(ps)
			ps = slices.Compact(ps)
			if ps[0] == "" { // a macro at the root of the crate: all of its tests
				cmds = append(cmds, command(cmd))
				continue
			}
			cmds = append(cmds, command(cmd, ps...))
			// libtest takes a name without --exact for a part of one.
			exact[f] = slices.DeleteFunc(exact[f], func(n string) bool {
				return slices.ContainsFunc(ps, func(p string) bool { return strings.Contains(n, p) })
			})
		}
		if names := exact[f]; len(names) > 0 {
			slices.Sort(names)
			cmds = append(cmds, command(cmd, append([]string{"--exact"}, names...)...))
		}
	}
	return cmds
}
