package rust

import (
	"slices"

	"github.com/ImFlog/needtest/internal/lang"
)

// narrowMethods replaces the references to "any method called m" by the
// methods the caller can really reach, without a type checker: to call T::m, a
// function must hold a T, so T is named by the function itself, or by the
// signature of something it calls, or by a field of a type it holds, and so on.
//
// The set of types found this way is larger than the real one, never smaller,
// except through macros, whose callers bring types the macro does not name:
// the references of a macro are left as they are.
func (l *linker) narrowMethods(files []*lang.File) {
	type symbol struct {
		*lang.Symbol
		surface []lang.Ref // what holding or calling it gives access to
		owners  []lang.Ref // of a method: its type and its trait
		macro   bool
	}
	var syms []*symbol
	providers := map[lang.Ref][]*symbol{} // by name, any-method names left out
	methods := map[string][]*symbol{}
	for _, f := range files {
		fl := f.Links.(*links)
		for i := range f.Symbols {
			s := &symbol{Symbol: &f.Symbols[i], macro: fl.macros[i]}
			s.surface = s.Refs
			if sig, ok := fl.signatures[i]; ok {
				var refs lang.RefSet
				for _, r := range sig {
					for _, e := range l.expand(r) {
						refs.Add(e.Scope, e.Name)
					}
				}
				s.surface = refs.List()
			}
			if of, ok := fl.impls[i]; ok {
				for _, path := range [][]lang.Ref{of.typ, of.trait} {
					if len(path) > 0 {
						s.owners = append(s.owners, l.expand(path[len(path)-1])...)
					}
				}
			} else {
				s.owners = s.Provides // the default methods of a trait
			}
			syms = append(syms, s)
			for _, r := range s.Provides {
				if r.Scope == lang.AnyMethod {
					methods[r.Name] = append(methods[r.Name], s)
				} else {
					providers[r] = append(providers[r], s)
				}
			}
		}
	}

	// The names become numbers: the walk below runs once per symbol.
	ids := map[lang.Ref]int{}
	var holds [][]int    // name -> the names it gives access to
	var gives [][]method // name -> the methods it is an owner of
	id := func(r lang.Ref) int {
		n, ok := ids[r]
		if !ok {
			n = len(ids)
			ids[r] = n
			holds, gives = append(holds, nil), append(gives, nil)
		}
		return n
	}
	known := func(refs []lang.Ref) []int { // those that lead somewhere
		var out []int
		for _, r := range refs {
			if _, ok := providers[r]; ok {
				out = append(out, id(r))
			}
		}
		return out
	}
	surfaces := map[*symbol][]int{}
	for _, s := range syms {
		surfaces[s] = known(s.surface)
	}
	for r, ps := range providers {
		n := id(r)
		for _, p := range ps {
			holds[n] = append(holds[n], surfaces[p]...)
		}
		slices.Sort(holds[n])
		holds[n] = slices.Compact(holds[n])
	}
	ownerless := map[string]bool{} // impl<T> Trait for T: any receiver
	for name, ms := range methods {
		for _, m := range ms {
			if len(m.owners) == 0 {
				ownerless[name] = true
			}
			for _, o := range m.owners {
				if o.Scope != lang.AnyMethod {
					n := id(o)
					gives[n] = append(gives[n], method{name, o, surfaces[m]})
				}
			}
		}
	}

	held := make([]int, len(ids)) // the last symbol each name was within reach of
	for at, s := range syms {
		names := map[string]bool{} // the methods it calls
		for _, r := range s.Refs {
			if r.Scope == lang.AnyMethod && len(methods[r.Name]) > 0 {
				names[r.Name] = true
			}
		}
		if s.macro {
			continue
		}
		var refs lang.RefSet
		for _, r := range s.Refs {
			if r.Scope != lang.AnyMethod || ownerless[r.Name] {
				refs.Add(r.Scope, r.Name)
			}
		}
		if len(names) > 0 {
			queue := known(s.Refs)
			for len(queue) > 0 {
				n := queue[len(queue)-1]
				queue = queue[:len(queue)-1]
				if held[n] == at+1 {
					continue
				}
				held[n] = at + 1
				queue = append(queue, holds[n]...)
				for _, m := range gives[n] {
					if names[m.name] {
						refs.Add(join(m.owner), m.name)
						queue = append(queue, m.surface...)
					}
				}
			}
		}
		s.Refs = refs.List()
	}
}

// method is a method seen from one of its owners, its type or its trait.
type method struct {
	name    string
	owner   lang.Ref
	surface []int
}
