package python

import (
	"strings"

	"github.com/ImFlog/needtest/internal/lang"
)

// modules holds, for each project, the names that its modules are imported by:
// true for those that it has outside its test code.
type modules []map[string]bool

func index(projects []lang.Project) modules {
	out := make(modules, len(projects))
	for i, p := range projects {
		out[i] = map[string]bool{}
		packages := map[string]bool{}
		for _, f := range p.Files {
			if l := f.Links.(*links); l.isInit {
				packages[l.module] = true
			}
		}
		for _, f := range p.Files {
			l := f.Links.(*links)
			for _, name := range []string{l.module, imported(l.module, packages)} {
				out[i][name] = out[i][name] || !l.test
			}
		}
	}
	return out
}

// lead returns the projects that a dotted name leads to from project i: those
// that have the longest module that starts it. The test code of another project
// is never offered.
func (m modules) lead(i int, name string) (to []int) {
	for end := len(name); end > 0 && to == nil; end = strings.LastIndexByte(name[:end], '.') {
		module := name[:end]
		if m[i][module] {
			return []int{i}
		}
		for j := range m {
			if outsideTests, ok := m[j][module]; outsideTests || ok && j == i {
				to = append(to, j)
			}
		}
	}
	return to
}

// Uses links a project to those whose modules it imports.
func (Adapter) Uses(projects []lang.Project) [][]int {
	m := index(projects)
	imports := make([]map[int]bool, len(projects))
	for a, p := range projects {
		imports[a] = map[int]bool{}
		for _, f := range p.Files {
			for _, name := range f.Links.(*links).named {
				for _, b := range m.lead(a, name) {
					imports[a][b] = true
				}
			}
		}
	}
	return lang.Follow(len(projects), func(_, a, b int) bool { return imports[a][b] })
}

func (Adapter) Rules(string) (string, bool) { return "", false }
