// Package selector turns a Git diff into the list of tests to run.
package selector

import (
	"bytes"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/ImFlog/affected/internal/gitdiff"
	"github.com/ImFlog/affected/internal/lang"
)

// Project is the selection for one project: a directory holding a marker
// file such as go.mod, for one language.
type Project struct {
	Root     string      `json:"root"`
	Language string      `json:"language"`
	All      bool        `json:"all"`              // every test was selected by a fallback rule
	Reason   string      `json:"reason,omitempty"` // why, when All is set
	Total    int         `json:"total"`
	Tests    []lang.Test `json:"tests"`
	Commands [][]string  `json:"commands"`

	adapter lang.Adapter
	meta    string
	files   map[string]*lang.File // head files, by path relative to Root
	sources map[string][]byte
	seeds   []lang.Symbol      // changed symbols, from base or head
	picked  map[lang.Test]bool // changed head symbols, by file and name
}

type Result struct {
	Base     string     `json:"base"`
	Projects []*Project `json:"projects"`
}

// Ignored reports whether a change to this path can never affect a test.
func Ignored(p string) bool {
	base := path.Base(p)
	return strings.HasSuffix(base, ".md") || strings.HasPrefix(base, "LICENSE") || base == ".gitignore"
}

func rel(root, p string) string {
	if root == "." {
		return p
	}
	return strings.TrimPrefix(p, root+"/")
}

func inside(root, p string) bool {
	return root == "." || strings.HasPrefix(p, root+"/")
}

// Select computes the tests affected by the changes between baseRev and the
// working tree.
func Select(repo *gitdiff.Repo, baseRev string, adapters []lang.Adapter, verbose bool) (*Result, error) {
	base, err := repo.MergeBase(baseRev)
	if err != nil {
		return nil, err
	}
	files, err := repo.Files()
	if err != nil {
		return nil, err
	}

	// 1. Discover the projects from their marker files.
	var projects []*Project
	seen := map[string]bool{}
	for _, f := range files {
		for _, a := range adapters {
			for _, m := range a.Markers() {
				root := path.Dir(f)
				if path.Base(f) != m || seen[a.Name()+"|"+root] {
					continue
				}
				seen[a.Name()+"|"+root] = true
				p := &Project{Root: root, Language: a.Name(), adapter: a,
					files: map[string]*lang.File{}, sources: map[string][]byte{}, picked: map[lang.Test]bool{}}
				p.meta = a.Meta(func(name string) ([]byte, error) { return repo.Read(path.Join(root, name)) })
				projects = append(projects, p)
			}
		}
	}
	sort.Slice(projects, func(i, j int) bool {
		if projects[i].Root != projects[j].Root {
			return projects[i].Root < projects[j].Root
		}
		return projects[i].Language < projects[j].Language
	})

	// nearest returns the deepest project that contains p, optionally for one language.
	nearest := func(p string, a lang.Adapter) *Project {
		var best *Project
		for _, pr := range projects {
			if (a == nil || pr.adapter == a) && inside(pr.Root, p) && (best == nil || len(pr.Root) > len(best.Root)) {
				best = pr
			}
		}
		return best
	}

	// 2. Parse every source file of the working tree.
	for _, f := range files {
		for _, a := range adapters {
			pr := nearest(f, a)
			if pr == nil || !a.IsSource(f) {
				continue
			}
			src, err := repo.Read(f)
			if err != nil {
				return nil, err
			}
			parsed, err := a.Parse(rel(pr.Root, f), pr.meta, src)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", f, err)
			}
			pr.files[rel(pr.Root, f)] = parsed
			pr.sources[rel(pr.Root, f)] = src
		}
	}

	// 3. Turn each changed file into changed symbols, or into a fallback.
	changes, err := repo.Changed(base)
	if err != nil {
		return nil, err
	}
	for _, c := range changes {
		if Ignored(c.Path) {
			continue
		}
		name := path.Base(c.Path)
		handled := false
		for _, a := range adapters {
			if !a.IsProjectWide(name) && !a.IsSource(c.Path) {
				continue
			}
			handled = true
			pr := nearest(c.Path, a)
			if pr == nil {
				continue
			}
			if a.IsProjectWide(name) {
				pr.runAll(c.Path + " changed")
				continue
			}
			var old *lang.File
			if c.Status != "A" {
				src, err := repo.Show(base, c.Path)
				if err != nil {
					return nil, err
				}
				if old, err = a.Parse(rel(pr.Root, c.Path), pr.meta, src); err != nil {
					return nil, fmt.Errorf("%s at %s: %w", c.Path, base, err)
				}
			}
			pr.diff(rel(pr.Root, c.Path), old)
		}
		if handled {
			continue
		}
		// A data file: find the source files that mention its name.
		owner := nearest(c.Path, nil)
		for _, pr := range projects {
			if owner != nil && pr.Root != owner.Root {
				continue
			}
			if owner == nil || !pr.mentions(name) {
				pr.runAll(c.Path + " changed and no source file mentions it")
			}
		}
	}

	// 4. Walk the reference graph from the changed symbols to the tests.
	for _, pr := range projects {
		pr.selectTests()
		pr.Commands = [][]string{}
		if len(pr.Tests) > 0 {
			pr.Commands = pr.adapter.TestCommands(pr.Tests, verbose)
		}
	}
	return &Result{Base: base, Projects: projects}, nil
}

func (p *Project) runAll(reason string) {
	if !p.All {
		p.All, p.Reason = true, reason
	}
}

// changeFile marks every symbol of a head file as changed.
func (p *Project) changeFile(file string) {
	if f := p.files[file]; f != nil {
		for _, s := range f.Symbols {
			p.seeds = append(p.seeds, s)
			p.picked[lang.Test{File: file, Name: s.Name}] = true
		}
	}
}

// mentions marks as changed every source file whose text contains name, and
// reports whether there was one.
func (p *Project) mentions(name string) bool {
	found := false
	for file, src := range p.sources {
		if bytes.Contains(src, []byte(name)) {
			found = true
			p.changeFile(file)
		}
	}
	return found
}

// diff compares the base version of a file (nil when added) with its head
// version (absent when deleted) and records the symbols that differ.
func (p *Project) diff(file string, old *lang.File) {
	cur := p.files[file]
	if old == nil || cur == nil || old.RestHash != cur.RestHash {
		// Added, deleted, or the code outside symbols changed: everything
		// in the file counts.
		if old != nil {
			p.seeds = append(p.seeds, old.Symbols...)
		}
		p.changeFile(file)
		return
	}
	// Same name declared twice (Go init, Python redefinition): join the hashes.
	hashes := func(f *lang.File) map[string]string {
		m := map[string]string{}
		for _, s := range f.Symbols {
			m[s.Name] += s.Hash
		}
		return m
	}
	before, after := hashes(old), hashes(cur)
	for _, s := range old.Symbols {
		if before[s.Name] != after[s.Name] {
			p.seeds = append(p.seeds, s)
		}
	}
	for _, s := range cur.Symbols {
		if before[s.Name] != after[s.Name] {
			p.seeds = append(p.seeds, s)
			p.picked[lang.Test{File: file, Name: s.Name}] = true
		}
	}
}

// selectTests fills Tests and Total.
func (p *Project) selectTests() {
	type node struct {
		id  lang.Test
		sym *lang.Symbol
	}
	// dependents maps a name to the symbols that use it.
	dependents := map[lang.Ref][]node{}
	var tests []lang.Test
	for file, f := range p.files {
		for i := range f.Symbols {
			s := &f.Symbols[i]
			n := node{lang.Test{File: file, Name: s.Name}, s}
			for _, r := range s.Refs {
				dependents[r] = append(dependents[r], n)
			}
			if s.IsTest {
				tests = append(tests, n.id)
			}
		}
	}
	p.Total = len(tests)

	if !p.All {
		visited := map[lang.Test]bool{}
		for id := range p.picked {
			visited[id] = true
		}
		queue := append([]lang.Symbol(nil), p.seeds...)
		for len(queue) > 0 {
			s := queue[0]
			queue = queue[1:]
			for _, name := range s.Provides {
				for _, d := range dependents[name] {
					if !visited[d.id] {
						visited[d.id] = true
						queue = append(queue, *d.sym)
					}
				}
			}
		}
		selected := tests[:0:0]
		for _, t := range tests {
			if visited[t] {
				selected = append(selected, t)
			}
		}
		tests = selected
	}
	sort.Slice(tests, func(i, j int) bool {
		if tests[i].File != tests[j].File {
			return tests[i].File < tests[j].File
		}
		return tests[i].Name < tests[j].Name
	})
	p.Tests = tests
	if p.Tests == nil {
		p.Tests = []lang.Test{}
	}
}
