package rust

import (
	"maps"
	"slices"
	"strings"

	"github.com/ImFlog/needtest/internal/lang"
)

// links is what a file says about names, which only makes sense once every
// file is read.
type links struct {
	aliases map[string][]string // full path -> the paths it stands for (use, mod, type)
	globs   map[string][]string // module -> the modules and enums it imports with ::*
	impls   map[int]implOf      // index of a symbol -> the impl block it comes from

	signatures map[int][]lang.Ref // index of a function -> what its signature names
	macros     map[int]bool       // the symbols that define or call a macro at item level
	testMacros map[string]bool    // the macros that hold a #[test]
	calls      map[int]bool       // the symbols that call a macro at item level, in a file with tests
}

// implOf is one method of an impl block, or the rest of it when method is "".
type implOf struct {
	typ, trait []lang.Ref // the paths of the type and the trait; the last one is the item
	named      []lang.Ref // all that the type and the trait name, `Code` in `From<Code> for i32`
	method     string
}

const (
	maxHops  = 8 // use config::config makes a path that contains itself
	maxPaths = 256
)

// lastSegment returns the name at the end of a path.
func lastSegment(path string) string {
	if i := strings.LastIndex(path, "::"); i >= 0 {
		return path[i+2:]
	}
	return path
}

type linker struct {
	links
	memo map[string][]string
}

// Link follows the imports: it adds to each reference the names it reaches
// through `use`, `pub use`, `mod` and globs, and gives the methods of the impl
// blocks the names they are called by.
func (Adapter) Link(projects []lang.Project) {
	files := lang.Files(projects)
	l := &linker{links{aliases: map[string][]string{}, globs: map[string][]string{}}, map[string][]string{}}
	defined := map[lang.Ref]bool{} // the items of the project, imports left out
	for _, f := range files {
		fl := f.Links.(*links)
		for k, v := range fl.aliases {
			l.aliases[k] = append(l.aliases[k], v...)
		}
		for k, v := range fl.globs {
			l.globs[k] = append(l.globs[k], v...)
		}
		for _, s := range f.Symbols {
			if strings.HasPrefix(lastSegment(s.Name), "use ") {
				continue
			}
			for _, r := range s.Provides {
				defined[r] = true
			}
		}
	}
	for _, f := range files {
		for i, of := range f.Links.(*links).impls {
			f.Symbols[i].Provides = l.implProvides(of, defined)
		}
		for i := range f.Symbols {
			var refs lang.RefSet
			for _, r := range f.Symbols[i].Refs {
				for _, e := range l.expand(r) {
					refs.Add(e.Scope, e.Name)
				}
			}
			f.Symbols[i].Refs = refs.List()
		}
	}
	l.narrowMethods(files)
	findTests(files)
}

// findTests marks the calls to the macros that write tests, themselves or
// through another macro.
func findTests(files []*lang.File) {
	writes := maps.Clone(testMacros)
	for _, f := range files {
		maps.Copy(writes, f.Links.(*links).testMacros)
	}
	calls := func(s *lang.Symbol) bool {
		return slices.ContainsFunc(s.Refs, func(r lang.Ref) bool { return r.Scope == macroScope && writes[r.Name] })
	}
	for grew := true; grew; {
		grew = false
		for _, f := range files {
			for i := range f.Symbols {
				s := &f.Symbols[i]
				if name, ok := strings.CutSuffix(lastSegment(s.Name), "!"); ok && !writes[name] && calls(s) {
					writes[name], grew = true, true
				}
			}
		}
	}
	for _, f := range files {
		for i := range f.Links.(*links).calls {
			s := &f.Symbols[i]
			s.IsTest = s.IsTest || calls(s)
		}
	}
}

func (l *linker) implProvides(of implOf, defined map[lang.Ref]bool) []lang.Ref {
	var out lang.RefSet
	var types, traits []lang.Ref
	if len(of.typ) > 0 {
		types = l.expand(of.typ[len(of.typ)-1])
	}
	if len(of.trait) > 0 {
		traits = l.expand(of.trait[len(of.trait)-1])
	}
	if of.method != "" {
		out.Add(lang.AnyMethod, of.method)
		for _, r := range append(slices.Clone(types), traits...) {
			out.Add(join(r), of.method)
		}
	}
	// A trait of another crate is called without its name: Drop, Display in a
	// format!, Add as +, From in a `?`. Whoever names the type depends on it, or
	// any type of the project in the header: `code.into()` never names the i32.
	external := len(of.trait) > 0 && !slices.ContainsFunc(traits, func(r lang.Ref) bool { return defined[r] })
	if of.method == "" || external {
		for _, r := range types {
			out.Add(r.Scope, r.Name)
		}
	}
	if external {
		for _, n := range of.named {
			for _, r := range l.expand(n) {
				if defined[r] {
					out.Add(r.Scope, r.Name)
				}
			}
		}
	}
	return out.List()
}

func (l *linker) expand(r lang.Ref) []lang.Ref {
	if r.Scope == lang.AnyMethod || r.Scope == macroScope || r.Scope == binScope {
		return []lang.Ref{r}
	}
	full := join(r)
	paths, ok := l.memo[full]
	if !ok {
		paths = l.paths(full)
		l.memo[full] = paths
	}
	out := make([]lang.Ref, 0, len(paths))
	for _, p := range paths {
		i := strings.LastIndex(p, "::")
		if i < 0 {
			continue // a crate or a test file: no item
		}
		out = append(out, lang.Ref{Scope: p[:i], Name: p[i+2:]})
	}
	return out
}

func (l *linker) paths(full string) []string {
	seen := map[string]bool{full: true}
	out := []string{full}
	for level, hop := []string{full}, 0; len(level) > 0 && hop < maxHops; hop++ {
		var next []string
		visit := func(p string) {
			if !seen[p] && len(out) < maxPaths {
				seen[p] = true
				out = append(out, p)
				next = append(next, p)
			}
		}
		for _, p := range level {
			for end := len(p); end > 0; end = strings.LastIndex(p[:end], "::") {
				for _, t := range l.aliases[p[:end]] {
					visit(t + p[end:])
				}
				if end < len(p) {
					for _, g := range l.globs[p[:end]] {
						visit(g + p[end:])
					}
				}
			}
		}
		level = next
	}
	return out
}
