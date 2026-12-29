package rust

import (
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/ImFlog/affected/internal/lang"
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
		return "--bin " + m.Bins["src/main.rs"], inner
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
	exact, patterns := map[string][]string{}, map[string][]string{}
	for _, t := range tests {
		flags, modules := m.target(t.File)
		names := []string{strings.TrimPrefix(modules+"::"+t.Name, "::")}
		if flags == "--tests" { // tests/a/b.rs, when tests/a/main.rs holds it
			if _, inner, ok := strings.Cut(names[0], "::"); ok {
				names = append(names, inner)
			}
		}
		for _, n := range names {
			if start, ok := strings.CutSuffix(n, "*"); ok {
				patterns[flags] = append(patterns[flags], start)
			} else {
				exact[flags] = append(exact[flags], n)
			}
		}
	}
	targets := map[string]bool{}
	for f := range exact {
		targets[f] = true
	}
	for f := range patterns {
		targets[f] = true
	}
	cmds := [][]string{}
	for _, f := range slices.Sorted(maps.Keys(targets)) {
		cmd := append(slices.Clone(base), strings.Fields(f)...)
		if ps := patterns[f]; len(ps) > 0 {
			slices.Sort(ps)
			ps = slices.Compact(ps)
			if ps[0] == "" { // a macro at the root of the crate: all of its tests
				cmds = append(cmds, cmd)
				continue
			}
			cmds = append(cmds, slices.Concat(cmd, []string{"--"}, ps))
			// libtest takes a name without --exact for a part of one.
			exact[f] = slices.DeleteFunc(exact[f], func(n string) bool {
				return slices.ContainsFunc(ps, func(p string) bool { return strings.Contains(n, p) })
			})
		}
		if names := exact[f]; len(names) > 0 {
			slices.Sort(names)
			cmds = append(cmds, slices.Concat(cmd, []string{"--", "--exact"}, names))
		}
	}
	return cmds
}
