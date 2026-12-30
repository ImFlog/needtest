package python

import (
	"slices"
	"strconv"
	"strings"

	"github.com/ImFlog/needtest/internal/lang"
)

// modules holds, for each project, what an import can name in it.
type modules []struct {
	// has holds the names that its modules are imported by: true for those that
	// it has outside its test code.
	has map[string]bool
	// gives holds what those bind outside its test code: "app.db" for a db in
	// its app.
	gives map[string]bool
}

// index also sets the short name of each file, from the packages of its own
// project only.
func index(projects []lang.Project) modules {
	out := make(modules, len(projects))
	for i, p := range projects {
		out[i].has = map[string]bool{}
		packages := map[string]bool{}
		for _, f := range p.Files {
			if l := f.Links.(*links); l.isInit {
				packages[l.module] = true
			}
		}
		for _, f := range p.Files {
			l := f.Links.(*links)
			l.short = imported(l.module, packages)
			for _, name := range []string{l.module, l.short} {
				out[i].has[name] = out[i].has[name] || !l.test
			}
		}
		out[i].gives = gives(p.Files)
	}
	return out
}

// gives returns what the modules of a project bind outside its test code, the
// star imports of its own modules followed.
func gives(files []*lang.File) map[string]bool {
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
	out := map[string]bool{}
	for module := range stars {
		seen := map[string]bool{}
		for todo := []string{module}; len(todo) > 0; todo = todo[1:] {
			if from := todo[0]; !seen[from] {
				seen[from] = true
				for _, name := range binds[from] {
					out[module+"."+name] = true
				}
				todo = append(todo, stars[from]...)
			}
		}
	}
	return out
}

// lead returns the projects that a dotted name leads to from project i: those
// that have the longest module that starts it, which it returns too. A name
// that project i gives is its own. The test code of another project is never
// offered.
func (m modules) lead(i int, name string) (module string, to []int) {
	for end := len(name); end > 0; end = strings.LastIndexByte(name[:end], '.') {
		module = name[:end]
		if m[i].has[module] || m[i].gives[module] {
			return module, []int{i}
		}
		for j := range m {
			if outsideTests, ok := m[j].has[module]; outsideTests || ok && j == i {
				to = append(to, j)
			}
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
		for name, outsideTests := range m[j].has {
			if outsideTests || j == i {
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
			// The test code of a project only runs in its own tests, and a module
			// that the tested project has is loaded from it.
			if (outsideTests || a == root) && !m[root].has[module] && !m[root].gives[module] {
				return true
			}
		}
		return false
	})
}

func (Adapter) Rules(string) (string, bool, bool) { return "", false, false }
