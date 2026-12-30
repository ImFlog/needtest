// Package selector turns a Git diff into the list of tests to run.
package selector

import (
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/ImFlog/needtest/internal/gitdiff"
	"github.com/ImFlog/needtest/internal/lang"
	"github.com/ImFlog/needtest/internal/recording"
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
	// Recorded is the commit of the recording that was used, if any.
	Recorded string `json:"recorded,omitempty"`
	// Stale lists the tests that may no longer run what was recorded.
	Stale []lang.Test `json:"-"`

	adapter lang.Adapter
	meta    string
	uses    []*Project            // this project, and those whose code it can run
	files   map[string]*lang.File // head files, by path relative to Root
	decls   *declarations         // built when a file changed
	refs    *graph
	record  *lang.Recording
	changed
}

// changed is what the changes since one commit touch in a project.
type changed struct {
	seeds  []lang.Symbol      // changed symbols, from base or head
	local  []lang.Symbol      // those of test code, which no other project runs
	picked map[lang.Test]bool // changed head symbols, by file and name
	all    string             // why every test of the project has to run, "" otherwise
	shared string             // why every test of those that use it has to, "" otherwise
}

type Result struct {
	Base     string     `json:"base"`
	Projects []*Project `json:"projects"`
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
// working tree. rec, when not nil, tells which tests run which functions.
func Select(repo *gitdiff.Repo, baseRev string, adapters []lang.Adapter, verbose bool, rec *recording.File) (*Result, error) {
	base, err := repo.MergeBase(baseRev)
	if err != nil {
		return nil, err
	}
	// The changes since the recording tell which part of it still holds.
	bases := []string{base}
	if rec != nil && rec.Commit != base {
		bases = append(bases, rec.Commit)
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
					files: map[string]*lang.File{}, record: rec.Project(root, a.Name())}
				p.meta = a.Meta(func(name string) ([]byte, error) {
					at := path.Join(root, name)
					if !filepath.IsLocal(at) {
						return nil, fmt.Errorf("%s is outside the repository", at)
					}
					return repo.Read(at)
				})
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
		}
	}

	// 3. Parse the base version of the changed source files, then find which
	// projects use which, and let the adapters resolve the names that go from
	// file to file.
	type key struct {
		base    string
		adapter lang.Adapter
		path    string
	}
	olds := map[key]*lang.File{}
	changes := map[string][]gitdiff.Change{}
	for _, base := range bases {
		changes[base], err = repo.Changed(base)
		if err != nil {
			return nil, err
		}
		for _, c := range changes[base] {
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
				olds[key{base, a, c.Path}] = old
			}
		}
	}
	told := map[*Project]lang.Project{}
	for _, pr := range projects {
		in := lang.Project{Root: pr.Root, Meta: pr.meta}
		for _, f := range pr.files {
			in.Files = append(in.Files, f)
		}
		for k, f := range olds {
			if k.adapter == pr.adapter && nearest(k.path, k.adapter) == pr {
				in.Files = append(in.Files, f)
			}
		}
		told[pr] = in
	}
	connect(projects, told)
	for _, group := range linked(projects) {
		if l, ok := group[0].adapter.(lang.Linker); ok {
			l.Link(pick(told, group))
		}
	}

	// 4. Turn each changed file into changed symbols, or into a fallback.
	touched := map[*Project]map[string]changed{}
	for _, base := range bases {
		for _, pr := range projects {
			pr.changed = changed{picked: map[lang.Test]bool{}}
		}
		for _, c := range changes[base] {
			for _, a := range adapters {
				if !a.IsProjectWide(c.Path) && !a.IsSource(c.Path) {
					continue
				}
				pr := nearest(c.Path, a)
				if a.IsProjectWide(c.Path) {
					dir, only, ruled := "", false, false
					if w, ok := a.(lang.Workspace); ok {
						dir, only, ruled = w.Rules(c.Path)
					}
					if pr != nil && !only {
						pr.runAll(c.Path+" changed", !a.IsTestCode(rel(pr.Root, c.Path), ""))
					}
					if ruled {
						for _, below := range projects {
							if below.adapter == a && (below.Root == dir || inside(dir, below.Root)) {
								below.runAll(c.Path+" changed", !only)
							}
						}
					}
					continue
				}
				if pr == nil {
					continue
				}
				pr.diff(rel(pr.Root, c.Path), olds[key{base, a, c.Path}])
			}
			// Whatever the file is, code that names it may read it.
			owner := nearest(c.Path, nil)
			for _, pr := range projects {
				pr.declared(c.Path, owner != nil && pr.Root == owner.Root)
			}
		}
		for _, pr := range projects {
			if touched[pr] == nil {
				touched[pr] = map[string]changed{}
			}
			touched[pr][base] = pr.changed
		}
	}

	// 5. Walk the reference graph from the changed symbols to the tests.
	for _, pr := range projects {
		since := pr.using(touched, base)
		if pr.record != nil {
			pr.Recorded = rec.Commit
			pr.selectRecorded(since, pr.using(touched, rec.Commit))
		} else {
			pr.selectTests(since)
		}
	}
	setCommands(projects, verbose)
	return &Result{Base: base, Projects: projects}, nil
}

// setCommands gives each project the commands that run its selected tests.
func setCommands(projects []*Project, verbose bool) {
	for _, p := range projects {
		p.Commands = [][]string{}
		if _, grouped := p.adapter.(lang.Grouped); !grouped && len(p.Tests) > 0 {
			p.Commands = p.adapter.TestCommands(p.meta, p.Tests, p.All, verbose)
		}
	}
	for adapter, group := range together(projects) {
		for i, commands := range adapter.GroupCommands(selections(group), verbose) {
			group[i].Commands = commands
		}
	}
}

// Filter returns the expression that selects the tests of the projects that can
// run together, "" for none.
func (r *Result) Filter() string {
	for adapter, group := range together(r.Projects) { // Rust alone can, with nextest
		return adapter.Filter(selections(group))
	}
	return ""
}

// together returns the projects with selected tests whose adapter can run them
// at once, by adapter.
func together(projects []*Project) map[lang.Grouped][]*Project {
	out := map[lang.Grouped][]*Project{}
	for _, p := range projects {
		if g, ok := p.adapter.(lang.Grouped); ok && len(p.Tests) > 0 {
			out[g] = append(out[g], p)
		}
	}
	return out
}

func selections(projects []*Project) []lang.Selection {
	out := make([]lang.Selection, len(projects))
	for i, p := range projects {
		out[i] = lang.Selection{Root: p.Root, Meta: p.meta, Tests: p.Tests, Every: p.graph().tests, All: p.All}
	}
	return out
}

// connect finds, for each project, those it uses: other crates, other modules.
func connect(projects []*Project, told map[*Project]lang.Project) {
	languages := map[lang.Adapter][]*Project{}
	for _, p := range projects {
		p.uses = []*Project{p}
		languages[p.adapter] = append(languages[p.adapter], p)
	}
	for a, same := range languages {
		w, ok := a.(lang.Workspace)
		if !ok {
			continue
		}
		for i, uses := range w.Uses(pick(told, same)) {
			for _, j := range uses[1:] { // itself comes first
				same[i].uses = append(same[i].uses, same[j])
			}
		}
	}
}

func pick(told map[*Project]lang.Project, projects []*Project) []lang.Project {
	out := make([]lang.Project, len(projects))
	for i, p := range projects {
		out[i] = told[p]
	}
	return out
}

// linked groups the projects that use one another, directly or not: their
// names are resolved together.
func linked(projects []*Project) [][]*Project {
	group := map[*Project]int{}
	for i, p := range projects {
		group[p] = i
	}
	for _, p := range projects {
		for _, q := range p.uses {
			from, to := group[q], group[p]
			for r, g := range group {
				if g == from {
					group[r] = to
				}
			}
		}
	}
	members := make([][]*Project, len(projects))
	for _, p := range projects {
		members[group[p]] = append(members[group[p]], p)
	}
	return slices.DeleteFunc(members, func(m []*Project) bool { return m == nil })
}

// using adds up what changed since a commit in the projects that p uses.
func (p *Project) using(touched map[*Project]map[string]changed, since string) changes {
	all := changes{}
	for _, q := range p.uses {
		all[q] = touched[q][since]
	}
	return all
}

// runAll makes every test of the project run, and of those that use it when
// users is set.
func (c *changed) runAll(reason string, users bool) {
	if c.all == "" {
		c.all = reason
	}
	if users && c.shared == "" {
		c.shared = reason
	}
}

// changeFile marks every symbol of a head file as changed.
func (p *Project) changeFile(file string) {
	if f := p.files[file]; f != nil {
		for _, s := range f.Symbols {
			p.seed(file, s)
			p.picked[lang.Test{File: file, Name: s.Name}] = true
		}
	}
}

// seed records a changed symbol of a file.
func (p *Project) seed(file string, s lang.Symbol) {
	if p.adapter.IsTestCode(file, "") {
		p.local = append(p.local, s)
	} else {
		p.seeds = append(p.seeds, s)
	}
}

// diff compares the base version of a file (nil when added) with its head
// version (absent when deleted) and records the symbols that differ.
func (p *Project) diff(file string, old *lang.File) {
	cur := p.files[file]
	if old == nil || cur == nil || old.RestHash != cur.RestHash {
		// Added, deleted, or the code outside symbols changed: everything
		// in the file counts.
		if old != nil {
			for _, s := range old.Symbols {
				p.seed(file, s)
			}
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
			p.seed(file, s)
		}
	}
	for _, s := range cur.Symbols {
		if before[s.Name] != after[s.Name] {
			p.seed(file, s)
			p.picked[lang.Test{File: file, Name: s.Name}] = true
		}
	}
}

// changes is what changed in each of the projects that one uses.
type changes map[*Project]changed

// node is a symbol of the working tree, with its file.
type node struct {
	id  lang.Test
	sym *lang.Symbol
}

// graph is the reference graph of a project, backwards.
type graph struct {
	dependents map[lang.Ref][]node       // a name -> the symbols that use it
	tests      []lang.Test               // sorted by file and name
	symbols    map[lang.Test][]lang.Test // a test -> its symbols: several, when a macro writes the tests
}

func (p *Project) graph() *graph {
	if p.refs != nil {
		return p.refs
	}
	g := &graph{dependents: map[lang.Ref][]node{}, tests: []lang.Test{}, symbols: map[lang.Test][]lang.Test{}}
	p.refs = g
	for file, f := range p.files {
		for i := range f.Symbols {
			s := &f.Symbols[i]
			n := node{lang.Test{File: file, Name: s.Name}, s}
			for _, r := range s.Refs {
				g.dependents[r] = append(g.dependents[r], n)
			}
			if s.IsTest {
				t := n.id
				if s.Tests != "" {
					t.Name = s.Tests
				}
				if g.symbols[t] == nil {
					g.tests = append(g.tests, t)
				}
				g.symbols[t] = append(g.symbols[t], n.id)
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

// ran returns the tests known to run a function; ok is false when only the
// graph can tell. outside says that the function runs when a module is loaded:
// so may what names it, a decorator for example, whatever its tests are.
type ran func(s *lang.Symbol) (tests []lang.Test, ok, outside bool)

// reach returns the tests of the project that reach the changes, or are among
// them. recorded, when not nil, ends the walk at the functions of p that it
// knows, but for what is reached from a function that runs outside the tests.
//
// It goes from any project that p uses to any other: one can call the code of
// another that it does not depend on, through a trait. It never goes through the
// test code of another project, which the tests of p do not run.
func (p *Project) reach(c changes, recorded ran) []lang.Test {
	type place struct {
		project *Project
		id      lang.Test
	}
	type use struct {
		project *Project
		name    lang.Ref
		outside bool
	}
	type step struct {
		project *Project
		symbol  lang.Symbol
		outside bool
	}
	visited, beyond, done := map[place]bool{}, map[place]bool{}, map[use]bool{}
	var queue []step
	for _, q := range p.uses {
		for id := range c[q].picked {
			visited[place{q, id}] = true
		}
		seeds := c[q].seeds
		if q == p {
			seeds = slices.Concat(seeds, c[q].local)
		}
		for _, s := range seeds {
			queue = append(queue, step{q, s, false})
		}
	}
	for len(queue) > 0 {
		at := queue[0]
		queue = queue[1:]
		// A function of another project may have the name of a recorded one of p.
		if recorded != nil && at.project == p && !at.outside {
			tests, ok, outside := recorded(&at.symbol)
			at.outside = outside
			if ok {
				for _, t := range tests {
					visited[place{p, t}] = true
				}
				continue
			}
		}
		for _, name := range at.symbol.Provides {
			for _, q := range p.uses {
				if done[use{q, name, at.outside}] || done[use{q, name, true}] {
					continue
				}
				done[use{q, name, at.outside}] = true
				for _, d := range q.graph().dependents[name] {
					if q != p && q.adapter.IsTestCode(d.id.File, "") {
						continue
					}
					id := place{q, d.id}
					if !visited[id] || at.outside && !beyond[id] {
						visited[id] = true
						beyond[id] = beyond[id] || at.outside
						queue = append(queue, step{q, *d.sym, at.outside})
					}
				}
			}
		}
	}
	selected := []lang.Test{}
	for _, t := range p.graph().tests {
		if visited[place{p, t}] || slices.ContainsFunc(p.graph().symbols[t], func(id lang.Test) bool { return visited[place{p, id}] }) {
			selected = append(selected, t)
		}
	}
	return selected
}

// all returns why every test of the project has to run, "" otherwise.
func (p *Project) all(c changes) string {
	if c[p].all != "" {
		return c[p].all
	}
	for _, q := range p.uses {
		if c[q].shared != "" {
			return c[q].shared
		}
	}
	return ""
}

// tests returns the tests that some changes affect.
func (p *Project) tests(c changes, recorded ran) []lang.Test {
	if p.all(c) != "" {
		return p.graph().tests
	}
	return p.reach(c, recorded)
}

// selectTests selects by the references alone.
func (p *Project) selectTests(since changes) {
	p.Total = len(p.graph().tests)
	p.Reason = p.all(since)
	p.All = p.Reason != ""
	p.Tests = p.tests(since, nil)
}

// selectRecorded selects with a recording. since is what changed since the
// base, recorded since the recording was made.
//
// A test that still does what was recorded is selected when it ran something
// that changed. One that may do something else by now, or that has no
// recording, is selected when the references lead to it: an old recording
// selects no more than none.
func (p *Project) selectRecorded(since, recorded changes) {
	runs := p.ran()
	stale := map[lang.Test]bool{}
	for _, t := range p.tests(recorded, runs) {
		stale[t] = true
	}
	known := map[lang.Test]bool{}
	for _, t := range p.record.Tests {
		known[t] = true
	}
	for _, id := range p.record.Unknown {
		stale[p.record.Tests[id]] = true
	}
	p.Stale = []lang.Test{}
	for _, t := range p.graph().tests {
		if !known[t] {
			stale[t] = true
		}
		if stale[t] {
			p.Stale = append(p.Stale, t)
		}
	}
	p.selectTests(since)
	if p.All {
		return
	}
	selected := map[lang.Test]bool{}
	for _, t := range p.tests(since, runs) {
		selected[t] = true
	}
	for _, t := range p.Tests {
		if stale[t] {
			selected[t] = true
		}
	}
	p.Tests = []lang.Test{}
	for _, t := range p.graph().tests {
		if selected[t] {
			p.Tests = append(p.Tests, t)
		}
	}
}

// ran looks functions up in the recording, nil without one.
func (p *Project) ran() ran {
	c, ok := p.adapter.(lang.Collector)
	if p.record == nil || !ok {
		return nil
	}
	return func(s *lang.Symbol) ([]lang.Test, bool, bool) { return p.record.Ran(c.FunctionKeys(s)) }
}

// Collector returns the adapter of the project when it can record its tests.
func (p *Project) Collector() (lang.Collector, bool) {
	c, ok := p.adapter.(lang.Collector)
	return c, ok
}

// Collect records the stale tests of the project, or all of them without a
// recording to start from, and returns the complete recording. dir is the root
// of the project.
func (p *Project) Collect(dir string, jobs int, progress func(done, of int)) (rec *lang.Recording, again int, err error) {
	c, _ := p.Collector()
	all := p.graph().tests
	tests := all
	if p.record != nil {
		tests = p.Stale
	}
	fresh := &lang.Recording{}
	if len(tests) > 0 {
		fresh, err = c.Collect(dir, p.meta, tests, jobs, func(done int) { progress(done, len(tests)) })
		if err != nil {
			return nil, 0, err
		}
	}
	old := p.record
	if old == nil {
		old = &lang.Recording{}
	}
	live := map[string]bool{}
	for _, f := range p.files {
		for i := range f.Symbols {
			for _, k := range c.FunctionKeys(&f.Symbols[i]) {
				live[k] = true
			}
		}
	}
	return old.Merge(fresh, all, func(key string) bool { return live[key] }), len(tests), nil
}

// Impact is the tests that a change to one symbol would select.
type Impact struct {
	File   string      `json:"file"`
	Symbol string      `json:"symbol"`
	Tests  []lang.Test `json:"tests"`
}

// Impacts computes the impact of every symbol of the project, tests left out.
func (p *Project) Impacts() []Impact {
	runs := p.ran()
	out := []Impact{}
	for file, f := range p.files {
		for _, s := range f.Symbols {
			if !s.IsTest {
				id := lang.Test{File: file, Name: s.Name}
				out = append(out, Impact{file, s.Name, p.reach(changes{p: {seeds: []lang.Symbol{s}, picked: map[lang.Test]bool{id: true}}}, runs)})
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
