package rust

// This file completes the by-name references with those of a SCIP index, in
// which rust-analyzer has resolved every name with the types.

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ImFlog/affected/internal/lang"
	"github.com/ImFlog/affected/internal/lang/rust/scip"
)

const (
	scipScope = "scip" // the symbols of the index, by their SCIP name
	AutoIndex = "auto" // run rust-analyzer for each project
)

// site is a place where a method is called on an unknown receiver.
type site struct {
	at   lang.Position
	name string
}

// Index attaches to each file of the working tree its document of the index.
// An index file is taken to be made at the root of the repository; without one
// for a file, its references stay by name.
func (a Adapter) Index(dir, root string, head map[string]*lang.File) error {
	if a.SCIP == "" {
		return nil
	}
	file := a.SCIP
	if file == AutoIndex {
		tmp, err := os.MkdirTemp("", "affected-scip-")
		if err != nil {
			return err
		}
		file = filepath.Join(tmp, "index.scip")
		defer os.Remove(tmp)
		defer os.Remove(file)
		cmd := exec.Command("rust-analyzer", "scip", dir, "--output", file)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("rust-analyzer scip: %w\n%s", err, out)
		}
		root = "."
	}
	index, err := scip.Read(file)
	if err != nil {
		return err
	}
	found := false
	for rel, f := range head {
		// Another column unit would need the source to be converted.
		if doc := index[path.Join(root, rel)]; doc != nil && doc.Encoding == scip.UTF8 {
			fl := f.Links.(*links)
			fl.doc, fl.rel, found = doc, rel, true
		}
	}
	if !found && len(head) > 0 {
		return errors.New("the SCIP index has no UTF-8 document for any file of " + dir)
	}
	return nil
}

// methodName returns the name of the function a SCIP symbol ends with, as in
// `...impl#[Shop]total().` or `total(+1).`, and "" for anything else.
func methodName(symbol string) string {
	s, ok := strings.CutSuffix(symbol, ").")
	i := strings.LastIndex(s, "(")
	if !ok || i < 0 {
		return ""
	}
	s = s[:i]
	return s[strings.LastIndexAny(s, "#/]. ")+1:]
}

// innermost returns the index of the smallest symbol that holds p, or -1.
func innermost(symbols []lang.Symbol, p lang.Position) int {
	best := -1
	for i, s := range symbols {
		if s.Start.After(p) || !s.End.After(p) {
			continue
		}
		if best < 0 || s.Start.After(symbols[best].Start) || symbols[best].End.After(s.End) {
			best = i
		}
	}
	return best
}

// useIndex gives each symbol the SCIP names it defines and uses, and drops the
// by-name method references the index has resolved.
func useIndex(files []*lang.File) {
	// Two test crates can give the same name to two items: such a name is
	// bound to the file that defines it, when used there.
	firstDef, shared := map[string]*scip.Document{}, map[string]bool{}
	for _, f := range files {
		if doc := f.Links.(*links).doc; doc != nil {
			for _, o := range doc.Occurrences {
				if o.Roles&scip.Definition == 0 {
					continue
				}
				if d, ok := firstDef[o.Symbol]; ok && d != doc {
					shared[o.Symbol] = true
				}
				firstDef[o.Symbol] = doc
			}
		}
	}

	for _, f := range files {
		fl := f.Links.(*links)
		if fl.doc == nil {
			continue
		}
		own := map[string]bool{}
		for _, o := range fl.doc.Occurrences {
			if o.Roles&scip.Definition != 0 && shared[o.Symbol] {
				own[o.Symbol] = true
			}
		}
		provides, refs := make([]lang.RefSet, len(f.Symbols)), make([]lang.RefSet, len(f.Symbols))
		for i, s := range f.Symbols {
			for _, r := range s.Provides {
				provides[i].Add(r.Scope, r.Name)
			}
		}
		resolved := map[site]bool{}
		for _, o := range fl.doc.Occurrences {
			if strings.HasPrefix(o.Symbol, "local ") {
				continue
			}
			at := lang.Position{Line: o.Line, Col: o.Col}
			if name := methodName(o.Symbol); name != "" {
				resolved[site{at, name}] = true
			}
			i := innermost(f.Symbols, at)
			if i < 0 {
				continue
			}
			name := o.Symbol
			if own[name] {
				name += "@" + fl.rel
			}
			if o.Roles&scip.Definition != 0 {
				provides[i].Add(scipScope, name)
				provides[i].Add(scipScope, o.Symbol)
			} else {
				refs[i].Add(scipScope, name)
			}
		}

		// A method name is dropped from a symbol only when the index resolved
		// every one of its calls there.
		calls := make([]map[string]bool, len(f.Symbols)) // name -> all resolved
		for _, s := range fl.sites {
			i := innermost(f.Symbols, s.at)
			if i < 0 {
				continue
			}
			if calls[i] == nil {
				calls[i] = map[string]bool{}
			}
			all, seen := calls[i][s.name]
			calls[i][s.name] = (all || !seen) && resolved[s]
		}
		for i := range f.Symbols {
			s := &f.Symbols[i]
			s.Refs = slices.DeleteFunc(s.Refs, func(r lang.Ref) bool {
				return r.Scope == lang.AnyMethod && calls[i][r.Name]
			})
			s.Refs = append(s.Refs, refs[i].List()...)
			s.Provides = provides[i].List()
		}
	}

	// A call on a trait of the project reaches every implementation. The index
	// does not relate them, so the trait and the method names do. Files of the
	// base commit take part: deleting an override changes what is called.
	declared := map[lang.Ref][]string{} // {module::Trait, method} -> SCIP names
	for _, f := range files {
		for i := range f.Links.(*links).traits {
			s := f.Symbols[i]
			for _, d := range s.Provides {
				if d.Scope != scipScope {
					continue
				}
				for _, r := range s.Provides {
					if r.Scope != scipScope && r.Scope != lang.AnyMethod && r.Name == methodName(d.Name) {
						declared[r] = append(declared[r], d.Name)
					}
				}
			}
		}
	}
	for _, f := range files {
		for i, of := range f.Links.(*links).impls {
			if of.method == "" || len(of.trait) == 0 {
				continue
			}
			s := &f.Symbols[i]
			for _, r := range slices.Clone(s.Provides) { // {module::Trait, method} is among them
				for _, d := range declared[r] {
					if ref := (lang.Ref{Scope: scipScope, Name: d}); !slices.Contains(s.Provides, ref) {
						s.Provides = append(s.Provides, ref)
					}
				}
			}
		}
	}
}
