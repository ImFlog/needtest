// Package lang defines what a language adapter must extract from a source
// file, plus the helpers the adapters share.
package lang

import (
	"crypto/sha1"
	"encoding/hex"
	"hash"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

// AnyMethod is the scope of a reference to a method whose receiver type is
// unknown: it matches every method with that name.
const AnyMethod = "*"

// Ref names a symbol: Scope is a package or module, Name the symbol in it.
type Ref struct {
	Scope string
	Name  string
}

// Symbol is one top-level declaration of a source file.
type Symbol struct {
	Name     string
	Hash     string // hash of the syntax tree, comments excluded
	IsTest   bool
	Tests    string   // of a test, the pattern of the tests it stands for, when it is not one test called Name
	Function bool     // it runs, so that a recording can tell which tests run it
	Provides []Ref    // the names other code can use to reach this symbol
	Refs     []Ref    // the names this symbol uses
	Strings  []string // its string literals as written, without their quotes
}

// File is what an adapter extracts from one source file.
type File struct {
	Symbols     []Symbol
	RestHash    string   // hash of the code that belongs to no symbol (imports, ...)
	RestStrings []string // the string literals of that code
	Links       any      // private to the adapter, for Link
}

// Test identifies a test function by file (relative to the project root) and
// name. A name that ends with * stands for every test that starts like it: the
// code that writes them, a macro, does not tell their names.
type Test struct {
	File string `json:"file"`
	Name string `json:"name"`
}

// NotAProject is the Meta of a folder whose marker file marks no project.
const NotAProject = "\x00"

// Options is how to run the selected tests.
type Options struct {
	Verbose bool
	Args    []string // the user's own, for the test runner
}

// Adapter is everything the core needs to know about one language.
type Adapter interface {
	Name() string
	// Markers are the file names that mark the root of a project.
	Markers() []string
	IsSource(path string) bool
	// IsProjectWide reports whether a change to this file can affect every
	// test of the project (dependency files, test config).
	IsProjectWide(path string) bool
	// IsTestCode reports whether a symbol of a file only serves the tests. A
	// project-wide file that does, with no symbol, leaves the users alone.
	IsTestCode(path, symbol string) bool
	// Meta returns project-level data Parse needs, read once per project, or
	// NotAProject when the marker file marks none (a virtual Cargo workspace).
	// rel is relative to the project root; read refuses a path that leaves the
	// repository.
	Meta(read func(rel string) ([]byte, error)) string
	// Parse extracts the symbols of a file; rel is relative to the project root.
	Parse(rel, meta string, src []byte) (*File, error)
	// TestCommands returns the commands that run exactly these tests, to be
	// executed from the project root. all says that they are every test.
	TestCommands(meta string, tests []Test, all bool, opts Options) [][]string
}

// Project is what an adapter is told about one project.
type Project struct {
	Root  string // its folder in the repository
	Meta  string
	Files []*File // the old versions of the changed files included
}

// Files returns those of all the projects.
func Files(projects []Project) []*File {
	var out []*File
	for _, p := range projects {
		out = append(out, p.Files...)
	}
	return out
}

// Linker is an adapter whose references can only be resolved once every file
// is parsed: Link completes in place the symbols of projects that use one
// another.
type Linker interface {
	Link(projects []Project)
}

// Workspace is an adapter whose projects can use the code of one another.
type Workspace interface {
	// Uses returns, for each project of the language, itself then those whose
	// code its tests can run, as indexes in projects.
	Uses(projects []Project) [][]int
	// Rules returns the folder whose projects a project-wide file rules, those
	// in its subfolders included; ok is false when it only rules its own. only
	// says that no other project is concerned, not even one that uses these.
	Rules(path string) (dir string, only, ok bool)
}

// Selection is what to run in one project.
type Selection struct {
	Root, Meta string
	Tests      []Test // those selected, at least one
	Every      []Test // all those of the project
	All        bool   // a rule selected them all
}

// Grouped is an adapter that can run the tests of several projects at once.
type Grouped interface {
	// GroupCommands returns the commands of each selection, in the same order,
	// each to be executed from the root of its project.
	GroupCommands(selections []Selection, opts Options) [][][]string
}

// Follow returns, for each of n projects, itself then those it uses, directly
// or not. uses tells whether a uses b when the tests of root run.
func Follow(n int, uses func(root, a, b int) bool) [][]int {
	out := make([][]int, n)
	for root := range out {
		seen := map[int]bool{root: true}
		out[root] = []int{root}
		for i := 0; i < len(out[root]); i++ {
			for b := range n {
				if !seen[b] && uses(root, out[root][i], b) {
					seen[b] = true
					out[root] = append(out[root], b)
				}
			}
		}
	}
	return out
}

// Hasher accumulates the comment-free hash of syntax tree nodes.
type Hasher struct{ h hash.Hash }

func NewHasher() *Hasher { return &Hasher{h: sha1.New()} }

// Add hashes the structure and tokens under n. Comments are skipped and
// whitespace never appears in the tree, so only code changes alter the sum.
func (h *Hasher) Add(n *sitter.Node, src []byte) {
	kind := n.Kind()
	if kind == "comment" {
		return
	}
	if n.ChildCount() == 0 || strings.Contains(kind, "string") {
		h.h.Write([]byte(kind))
		h.h.Write([]byte{0})
		h.h.Write(src[n.StartByte():n.EndByte()])
		h.h.Write([]byte{0})
		return
	}
	h.h.Write([]byte("(" + kind))
	for i := uint(0); i < n.ChildCount(); i++ {
		h.Add(n.Child(i), src)
	}
	h.h.Write([]byte(")"))
}

func (h *Hasher) Sum() string { return hex.EncodeToString(h.h.Sum(nil)) }

// HashNode returns the comment-free hash of one node.
func HashNode(n *sitter.Node, src []byte) string {
	h := NewHasher()
	h.Add(n, src)
	return h.Sum()
}

// HashString hashes plain text, for symbols that are not a syntax tree node.
func HashString(s string) string {
	sum := sha1.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

// RefSet collects references without duplicates, in first-seen order.
type RefSet struct {
	seen map[Ref]bool
	list []Ref
}

func (s *RefSet) Add(scope, name string) {
	if scope == "" || name == "" {
		return
	}
	r := Ref{scope, name}
	if s.seen == nil {
		s.seen = map[Ref]bool{}
	}
	if !s.seen[r] {
		s.seen[r] = true
		s.list = append(s.list, r)
	}
}

func (s *RefSet) Has(scope, name string) bool { return s.seen[Ref{scope, name}] }

func (s *RefSet) List() []Ref { return s.list }
