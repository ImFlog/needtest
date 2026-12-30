package python

import (
	"slices"
	"strconv"
	"strings"

	"github.com/ImFlog/needtest/internal/lang"
)

// place says how sure it is that an import of a name can reach the file of a
// project that has it.
type place int

const (
	nowhere place = iota
	inTests       // only its test code has the name
	stray         // the name of a file of no package, in a folder that Python may not look in
	offered       // from the root of the project or from src/, or by a package
	never         // no project is that sure: see least
)

// modules holds, for each project, what an import can name in it.
type modules []struct {
	has map[string]place // the names that its modules are imported by
	// gives holds what those bind outside its test code: "app.db" for a db in
	// its app.
	gives map[string]place
}

// index also sets the short name of each file, from the packages of its own
// project only.
func index(projects []lang.Project) modules {
	out := make(modules, len(projects))
	for i, p := range projects {
		out[i].has = map[string]place{}
		packages := map[string]bool{}
		for _, f := range p.Files {
			if l := f.Links.(*links); l.isInit {
				packages[l.module] = true
			}
		}
		for _, f := range p.Files {
			l := f.Links.(*links)
			l.short = imported(l.module, packages)
			alone := !packages[l.module] && !strings.Contains(l.short, ".")
			for _, name := range []string{l.module, l.short} {
				where := offered
				switch {
				case l.test:
					where = inTests
				case alone && name != l.module && l.module != "src."+name:
					where = stray
				}
				out[i].has[name] = max(out[i].has[name], where)
			}
		}
		out[i].gives = gives(p.Files, out[i].has)
	}
	return out
}

// gives returns what the modules of a project bind outside its test code, the
// star imports of its own modules followed.
func gives(files []*lang.File, has map[string]place) map[string]place {
	binds, stars := map[string][]string{}, map[string][]string{} // by module
	for _, f := range files {
		l := f.Links.(*links)
		for _, module := range []string{l.module, l.short} {
			if l.test || module == "" {
				continue
			}
			for _, s := range f.Symbols {
				binds[module] = append(binds[module], s.Name)
			}
			stars[module] = append(stars[module], l.stars...)
		}
	}
	out := map[string]place{}
	for module := range stars {
		seen := map[string]bool{}
		for todo := []string{module}; len(todo) > 0; todo = todo[1:] {
			if from := todo[0]; !seen[from] {
				seen[from] = true
				for _, name := range binds[from] {
					out[module+"."+name] = max(out[module+"."+name], has[module])
				}
				todo = append(todo, stars[from]...)
			}
		}
	}
	return out
}

// least returns how sure another project must be of a module for an import of it
// in project i to reach it. A name that project i has or gives is its own,
// unless it is that of a stray file.
func (m modules) least(i int, module string) place {
	switch max(m[i].has[module], m[i].gives[module]) {
	case offered:
		return never
	case stray:
		return offered
	}
	return stray
}

// lead returns the projects that a dotted name leads to from project i: those
// that have the longest module that starts it, which it returns too. The test
// code of another project is never offered.
func (m modules) lead(i int, name string) (module string, to []int) {
	for end := len(name); end > 0; end = strings.LastIndexByte(name[:end], '.') {
		module = name[:end]
		least := m.least(i, module)
		if least == never {
			return module, []int{i}
		}
		for j := range m {
			if j != i && m[j].has[module] >= least {
				to = append(to, j)
			}
		}
		// What a stray file binds does not stop the search for a shorter module.
		if m[i].has[module] != nowhere || m[i].gives[module] != nowhere && to != nil {
			to = append(to, i)
		}
		if to != nil {
			return module, to
		}
	}
	return "", nil
}

// visible returns the modules that project i can import.
func (m modules) visible(i int) map[string]bool {
	out := map[string]bool{}
	for j := range m {
		for name, where := range m[j].has {
			if where > inTests || j == i {
				out[name] = true
			}
		}
	}
	return out
}

// Once linked, a scope starts with the number of the project that it is in, so
// that projects with the same names are kept apart.
const markEnd = "\x00"

func mark(project int, scope string) string {
	if scope == "" {
		return ""
	}
	return strconv.Itoa(project) + markEnd + scope
}

func unmark(scope string) string { return scope[strings.Index(scope, markEnd)+1:] }

// refs marks the names that project i uses: one for each project that a name
// leads to.
func (m modules) refs(i int, refs []lang.Ref) []lang.Ref {
	var out []lang.Ref
	for _, r := range refs {
		switch r.Scope {
		case "", lang.AnyMethod, pathScope:
			out = append(out, r)
		case autouse:
			out = append(out, lang.Ref{Scope: mark(i, r.Scope), Name: r.Name})
		case fixtures: // one of its own, or one that any project offers
			out = append(out, lang.Ref{Scope: mark(i, r.Scope), Name: r.Name}, r)
		default:
			_, to := m.lead(i, r.Scope)
			if to == nil {
				to = []int{i}
			}
			for _, j := range to {
				out = append(out, lang.Ref{Scope: mark(j, r.Scope), Name: r.Name})
			}
		}
	}
	return out
}

// markFile marks every scope of a file of project i.
func (m modules) markFile(i int, f *lang.File) {
	l := f.Links.(*links)
	for k := range f.Symbols {
		s := &f.Symbols[k]
		for n, r := range s.Provides {
			// A fixture that is no test code is offered to the other projects.
			if r.Scope != lang.AnyMethod && (r.Scope != fixtures || l.test) {
				s.Provides[n].Scope = mark(i, r.Scope)
			}
		}
		s.Refs = m.refs(i, s.Refs)
	}
	var stars []string
	for _, star := range l.stars {
		for _, r := range m.refs(i, []lang.Ref{{Scope: star}}) {
			stars = append(stars, r.Scope)
		}
	}
	l.stars = stars
	for _, c := range l.classes {
		c.self.Scope, c.scope = mark(i, c.self.Scope), mark(i, c.scope)
		c.meta = m.refs(i, c.meta)
		c.bases = slices.Clone(c.bases)
		for n := range c.bases {
			c.bases[n] = m.refs(i, c.bases[n])
		}
		for _, decorators := range c.wrapped {
			for n := range decorators {
				decorators[n] = m.refs(i, decorators[n])
			}
		}
	}
	l.module, l.short = mark(i, l.module), mark(i, l.short)
}

// Uses links a project to those whose modules it imports.
func (Adapter) Uses(projects []lang.Project) [][]int {
	m := index(projects)
	// imports[a][b] holds the modules that lead a to b: true for those that a
	// imports outside its tests.
	imports := make([]map[int]map[string]bool, len(projects))
	for a, p := range projects {
		imports[a] = map[int]map[string]bool{}
		for _, f := range p.Files {
			l := f.Links.(*links)
			for _, name := range l.named {
				module, to := m.lead(a, name)
				for _, b := range to {
					if imports[a][b] == nil {
						imports[a][b] = map[string]bool{}
					}
					imports[a][b][module] = imports[a][b][module] || !l.test
				}
			}
		}
	}
	return lang.Follow(len(projects), func(root, a, b int) bool {
		for module, outsideTests := range imports[a][b] {
			// The test code of a project only runs in its own tests, and the tested
			// project loads a module from where its own import of it leads.
			if (outsideTests || a == root) && m[b].has[module] >= m.least(root, module) {
				return true
			}
		}
		return false
	})
}

func (Adapter) Rules(string) (string, bool, bool) { return "", false, false }
