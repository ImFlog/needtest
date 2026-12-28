// Package selector turns a Git diff into the list of tests to run.
package selector

import (
	"bytes"
	"fmt"
	"path"
	"path/filepath"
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
				if p.meta != lang.NotAProject {
					projects = append(projects, p)
				}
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

	// 3. Parse the base version of the changed source files, then let the
	// adapters resolve the names that go from file to file.
	changes, err := repo.Changed(base)
	if err != nil {
		return nil, err
	}
	type key struct {
		adapter lang.Adapter
		path    string
	}
	olds := map[key]*lang.File{}
	for _, c := range changes {
		for _, a := range adapters {
			pr := nearest(c.Path, a)
			if pr == nil || c.Status == "A" || !a.IsSource(c.Path) || a.IsProjectWide(c.Path) {
				continue
			}
			src, err := repo.Show(base, c.Path)
			if err != nil {
				return nil, err
			}
			old, err := a.Parse(rel(pr.Root, c.Path), pr.meta, src)
			if err != nil {
				return nil, fmt.Errorf("%s at %s: %w", c.Path, base, err)
			}
			olds[key{a, c.Path}] = old
		}
	}
	for _, pr := range projects {
		if l, ok := pr.adapter.(lang.Linker); ok {
			var all []*lang.File
			for _, f := range pr.files {
				all = append(all, f)
			}
			for k, f := range olds {
				if k.adapter == pr.adapter && nearest(k.path, k.adapter) == pr {
					all = append(all, f)
				}
			}
			if i, ok := pr.adapter.(lang.Indexer); ok {
				if err := i.Index(filepath.Join(repo.Root, pr.Root), pr.Root, pr.files); err != nil {
					return nil, err
				}
			}
			l.Link(all)
		}
	}

	// 4. Turn each changed file into changed symbols, or into a fallback.
	for _, c := range changes {
		if Ignored(c.Path) {
			continue
		}
		name := path.Base(c.Path)
		handled := false
		for _, a := range adapters {
			if !a.IsProjectWide(c.Path) && !a.IsSource(c.Path) {
				continue
			}
			handled = true
			pr := nearest(c.Path, a)
			if pr == nil {
				continue
			}
			if a.IsProjectWide(c.Path) {
				pr.runAll(c.Path + " changed")
				continue
			}
			pr.diff(rel(pr.Root, c.Path), olds[key{a, c.Path}])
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

	// 5. Walk the reference graph from the changed symbols to the tests.
	for _, pr := range projects {
		pr.selectTests()
		pr.Commands = [][]string{}
		if len(pr.Tests) > 0 {
			pr.Commands = pr.adapter.TestCommands(pr.meta, pr.Tests, pr.All, verbose)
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

// node is a symbol of the working tree, with its file.
type node struct {
	id  lang.Test
	sym *lang.Symbol
}

// graph is the reference graph of a project, backwards.
type graph struct {
	dependents map[lang.Ref][]node // a name -> the symbols that use it
	tests      []lang.Test         // sorted by file and name
}

func (p *Project) graph() *graph {
	g := &graph{dependents: map[lang.Ref][]node{}}
	for file, f := range p.files {
		for i := range f.Symbols {
			s := &f.Symbols[i]
			n := node{lang.Test{File: file, Name: s.Name}, s}
			for _, r := range s.Refs {
				g.dependents[r] = append(g.dependents[r], n)
			}
			if s.IsTest {
				g.tests = append(g.tests, n.id)
			}
		}
	}
	sort.Slice(g.tests, func(i, j int) bool {
		if g.tests[i].File != g.tests[j].File {
			return g.tests[i].File < g.tests[j].File
		}
		return g.tests[i].Name < g.tests[j].Name
	})
	return g
}

// reach returns the tests that reach the seeds, or are among the picked.
func (g *graph) reach(seeds []lang.Symbol, picked map[lang.Test]bool) []lang.Test {
	visited := map[lang.Test]bool{}
	for id := range picked {
		visited[id] = true
	}
	queue := append([]lang.Symbol(nil), seeds...)
	done := map[lang.Ref]bool{}
	for len(queue) > 0 {
		s := queue[0]
		queue = queue[1:]
		for _, name := range s.Provides {
			if done[name] {
				continue
			}
			done[name] = true
			for _, d := range g.dependents[name] {
				if !visited[d.id] {
					visited[d.id] = true
					queue = append(queue, *d.sym)
				}
			}
		}
	}
	selected := []lang.Test{}
	for _, t := range g.tests {
		if visited[t] {
			selected = append(selected, t)
		}
	}
	return selected
}

// selectTests fills Tests and Total.
func (p *Project) selectTests() {
	g := p.graph()
	p.Total = len(g.tests)
	p.Tests = g.tests
	if !p.All {
		p.Tests = g.reach(p.seeds, p.picked)
	}
	if p.Tests == nil {
		p.Tests = []lang.Test{}
	}
}

// Impact is the tests that a change to one symbol would select.
type Impact struct {
	File   string      `json:"file"`
	Symbol string      `json:"symbol"`
	Tests  []lang.Test `json:"tests"`
}

// Impacts computes the impact of every symbol of the project, tests left out.
func (p *Project) Impacts() []Impact {
	g := p.graph()
	out := []Impact{}
	for file, f := range p.files {
		for _, s := range f.Symbols {
			if !s.IsTest {
				id := lang.Test{File: file, Name: s.Name}
				out = append(out, Impact{file, s.Name, g.reach([]lang.Symbol{s}, map[lang.Test]bool{id: true})})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].File != out[j].File {
			return out[i].File < out[j].File
		}
		return out[i].Symbol < out[j].Symbol
	})
	return out
}
