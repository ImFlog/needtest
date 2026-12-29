package rust

import (
	"path"
	"sort"
	"strings"

	"github.com/ImFlog/affected/internal/lang"
)

// target returns the `cargo test` flags that build the test binary holding
// the tests of a file, and the module path the file has in it. Where the
// binary cannot be told from the path, it returns every binary it can be:
// --exact makes the others run nothing.
func (m meta) target(rel string) (flags, modules string) {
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
		return "--bin " + m.Bins["src/main.rs"], inner
	case m.BinMods:
		return "--lib --bins", inner
	}
	return "--lib", inner
}

func (m meta) isTestTarget(rel string) bool {
	return strings.HasPrefix(rel, "src/") || strings.HasPrefix(rel, "tests/") || m.Tests[rel] != "" ||
		m.Bins[rel] != "" || rel == m.LibPath
}

// TestCommands returns one `cargo test` per test binary. The names given to
// libtest apply to every binary of a call, so a shared call would also run
// the tests of the same name in the others.
func (Adapter) TestCommands(metaJSON string, tests []lang.Test, all, verbose bool) [][]string {
	base := []string{"cargo", "test"}
	if !verbose {
		base = append(base, "--quiet")
	}
	if all { // the documentation tests too, which no selection lists
		return [][]string{append(base, "--no-fail-fast")}
	}
	m := parseMeta(metaJSON)
	names := map[string][]string{}
	for _, t := range tests {
		flags, modules := m.target(t.File)
		name := t.Name
		if modules != "" {
			name = modules + "::" + name
		}
		names[flags] = append(names[flags], name)
		if flags == "--tests" { // tests/a/b.rs, when tests/a/main.rs holds it
			if _, inner, ok := strings.Cut(name, "::"); ok {
				names[flags] = append(names[flags], inner)
			}
		}
	}
	targets := make([]string, 0, len(names))
	for f := range names {
		targets = append(targets, f)
	}
	sort.Strings(targets)
	cmds := [][]string{}
	for _, f := range targets {
		sort.Strings(names[f])
		cmd := append(append([]string{}, base...), strings.Fields(f)...)
		cmds = append(cmds, append(append(cmd, "--", "--exact"), names[f]...))
	}
	return cmds
}
