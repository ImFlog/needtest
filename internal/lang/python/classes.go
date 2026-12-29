package python

import (
	"slices"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/ImFlog/needtest/internal/lang"
)

// class is what Link needs to know of a class whose methods are symbols of
// their own: which of them run without being named.
type class struct {
	self    lang.Ref
	scope   string               // that of its methods
	bases   [][]lang.Ref         // the names each base may have
	meta    []lang.Ref           // the names its metaclass may have
	methods []int                // the indexes of their symbols
	wrapped map[int][][]lang.Ref // the names of the decorators of a method, when it depends on them
	builds  bool                 // as a metaclass, it sees the methods of the classes it makes
	open    bool                 // code that is not seen may call any method
	related []*class             // the parents and children in the project
}

const (
	pathScope = "{path}" // a dotted path from an import: which part is a method depends on the modules
	allOf     = "{all}"  // every method of a class
)

// Decorators that only change how a method is called. Another one may keep it
// somewhere, to call it later.
var plainDecorators = set("property", "cached_property", "setter", "getter", "deleter", "staticmethod", "classmethod",
	"abstractmethod", "overload", "override", "final", "contextmanager", "asynccontextmanager", "cache", "lru_cache", "wraps")

// Decorators of a class that call none of its ordinary methods.
var plainClassDecorators = set("dataclass", "final", "total_ordering", "runtime_checkable", "unique")

// Bases outside the project that call no ordinary method of their children.
var plainBases = set("object", "ABC", "Generic", "Protocol", "NamedTuple", "TypedDict", "Enum", "IntEnum", "StrEnum", "Flag", "IntFlag",
	"str", "int", "float", "bytes", "dict", "list", "tuple", "set", "frozenset",
	"BaseException", "Exception", "ArithmeticError", "AssertionError", "AttributeError", "ConnectionError", "ImportError", "IndexError",
	"KeyError", "LookupError", "NotImplementedError", "OSError", "RuntimeError", "TimeoutError", "TypeError", "ValueError",
	"UserWarning", "Warning", "DeprecationWarning")

// Methods that Python and its libraries call on any object that has them: a
// file, a mapping, a generator.
var protocols = set("read", "read1", "readinto", "readline", "readlines", "write", "writelines", "flush", "close", "closed", "fileno",
	"isatty", "seek", "tell", "truncate", "readable", "writable", "seekable", "detach", "buffer", "encoding", "errors", "name", "mode",
	"keys", "items", "values", "get", "send", "throw", "asend", "athrow", "aclose", "acquire", "release")

func set(names ...string) map[string]bool {
	m := map[string]bool{}
	for _, n := range names {
		m[n] = true
	}
	return m
}

// implicit reports a method that runs without being named in the project.
func implicit(name string) bool {
	return protocols[name] || strings.HasPrefix(name, "_") && strings.HasSuffix(name, "_") // __init__, and _missing_ of an Enum
}

// lastName returns c for `a.b.c`, `a.b.c(...)` and `a.b.c[...]`.
func (p *parser) lastName(n *sitter.Node) string {
	for n != nil {
		switch n.Kind() {
		case "identifier":
			return p.text(n)
		case "attribute":
			n = n.ChildByFieldName("attribute")
		case "call":
			n = n.ChildByFieldName("function")
		case "subscript":
			n = n.ChildByFieldName("value")
		default:
			return ""
		}
	}
	return ""
}

// decorators returns the names of each decorator that is not a plain one.
func (p *parser) decorators(n *sitter.Node, plain map[string]bool) (others [][]lang.Ref) {
	for i := uint(0); n.Kind() == "decorated_definition" && i < n.NamedChildCount(); i++ {
		d := n.NamedChild(i)
		if d.Kind() != "decorator" || plain[p.lastName(d.NamedChild(0))] {
			continue
		}
		var names lang.RefSet
		if d.NamedChild(0).Kind() != "call" { // what a call returns is not known
			p.walk(d.NamedChild(0), &names)
		}
		others = append(others, names.List())
	}
	return others
}

// cached reports a function that keeps its results: only the first test that
// asks for one runs it.
func (p *parser) cached(n *sitter.Node) bool {
	for i := uint(0); n.Kind() == "decorated_definition" && i < n.NamedChildCount(); i++ {
		if d := n.NamedChild(i); d.Kind() == "decorator" {
			if name := p.lastName(d.NamedChild(0)); name == "cache" || name == "lru_cache" {
				return true
			}
		}
	}
	return false
}

// wraps reports a decorator that only calls the function it is given: it
// keeps it nowhere else.
func (p *parser) wraps(def *sitter.Node) bool {
	params := def.ChildByFieldName("parameters")
	if params.NamedChildCount() != 1 {
		return false
	}
	param := params.NamedChild(0)
	if param.Kind() == "typed_parameter" {
		param = param.NamedChild(0)
	}
	if param.Kind() != "identifier" {
		return false
	}
	f := p.text(param)
	var harmless func(n *sitter.Node) bool
	harmless = func(n *sitter.Node) bool {
		if n.Kind() == "identifier" && p.text(n) == f {
			up := n.Parent()
			switch up.Kind() {
			case "return_statement":
				return true
			case "call":
				return up.ChildByFieldName("function").Id() == n.Id()
			case "attribute":
				return strings.HasPrefix(p.text(up.ChildByFieldName("attribute")), "__")
			case "argument_list":
				return wrappers[p.lastName(up.Parent().ChildByFieldName("function"))]
			}
			return false
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			if !harmless(n.NamedChild(i)) {
				return false
			}
		}
		return true
	}
	return harmless(def.ChildByFieldName("body"))
}

var wrappers = set("wraps", "update_wrapper", "cast", "iscoroutinefunction", "isgeneratorfunction", "isasyncgenfunction", "signature")

// class turns a class into a symbol for each method, and one for the rest. A
// method depends on the rest. n is def with its decorators.
func (p *parser) class(n, def *sitter.Node, name string, out *lang.File) {
	c := &class{self: lang.Ref{Scope: p.module, Name: name}, scope: join(p.module, name), open: len(p.decorators(n, plainClassDecorators)) > 0, wrapped: map[int][][]lang.Ref{}}
	var refs lang.RefSet
	var literals []string
	hash := lang.NewHasher()
	rest := func(n *sitter.Node) {
		p.walk(n, &refs)
		p.strings(n, &literals)
		hash.Add(n, p.src)
	}
	for i := uint(0); n.Id() != def.Id() && i < n.NamedChildCount(); i++ {
		if d := n.NamedChild(i); d.Kind() == "decorator" {
			rest(d)
		}
	}
	if supers := def.ChildByFieldName("superclasses"); supers != nil {
		rest(supers)
		for i := uint(0); i < supers.NamedChildCount(); i++ {
			b := supers.NamedChild(i)
			switch {
			case b.Kind() == "comment":
			case b.Kind() == "keyword_argument":
				if p.text(b.ChildByFieldName("name")) == "metaclass" && p.lastName(b.ChildByFieldName("value")) != "ABCMeta" {
					var names lang.RefSet
					p.walk(b.ChildByFieldName("value"), &names)
					c.meta = append(names.List(), lang.Ref{})
				}
			case plainBases[p.lastName(b)]:
			default:
				if b.Kind() == "subscript" { // Base[int]
					b = b.ChildByFieldName("value")
				}
				var names lang.RefSet
				p.walk(b, &names)
				c.bases = append(c.bases, names.List())
			}
		}
	}
	body := def.ChildByFieldName("body")
	own := map[string]bool{}
	for _, m := range p.methods(def) {
		own[m] = true
	}
	for i := uint(0); i < body.NamedChildCount(); i++ {
		m := body.NamedChild(i)
		fn := m
		if m.Kind() == "decorated_definition" {
			fn = m.ChildByFieldName("definition")
		}
		if fn.Kind() != "function_definition" {
			if m.Kind() != "comment" {
				rest(m)
			}
			continue
		}
		var called lang.RefSet
		var strs []string
		p.walk(m, &called)
		p.strings(m, &strs)
		called.Add(p.module, name)
		method := p.text(fn.ChildByFieldName("name"))
		s := lang.Symbol{
			Name:     name + "." + method,
			Hash:     lang.HashNode(m, p.src),
			Provides: []lang.Ref{{Scope: lang.AnyMethod, Name: method}, {Scope: c.scope, Name: method}, {Scope: c.scope, Name: allOf}},
			Refs:     called.List(),
			Strings:  strs,
			Function: !p.cached(m),
		}
		if implicit(method) {
			s.Provides = append(s.Provides, c.self)
		} else if others := p.decorators(m, plainDecorators); others != nil {
			c.wrapped[len(out.Symbols)] = others
		}
		c.builds = c.builds || method == "__new__" || method == "__init__"
		c.open = c.open || p.looksUp(m, true)
		c.methods = append(c.methods, len(out.Symbols))
		p.dynamic(m, len(out.Symbols))
		out.Symbols = append(out.Symbols, s)
	}
	for _, r := range refs.List() { // `size = property(_size)`
		if r.Scope == p.module && own[r.Name] {
			refs.Add(c.scope, r.Name)
		}
	}
	p.classes = append(p.classes, c)
	out.Symbols = append(out.Symbols, lang.Symbol{Name: name, Hash: hash.Sum(), Provides: []lang.Ref{c.self}, Refs: refs.List(), Strings: literals})
}

// looksUp reports code that finds an attribute by a name it computes, on self
// or on something else: getattr(self, "visit_" + kind).
func (p *parser) looksUp(n *sitter.Node, self bool) bool {
	if n.Kind() == "attribute" && self && p.text(n) == "cls.__dict__" {
		return true
	}
	if n.Kind() == "call" {
		args := n.ChildByFieldName("arguments")
		switch p.lastName(n.ChildByFieldName("function")) {
		case "getattr", "getmembers", "dir", "vars":
			if args.Kind() != "argument_list" || args.NamedChildCount() == 0 || p.namedAttribute(n) != "" {
				break
			}
			if args.NamedChildCount() > 1 && strings.HasSuffix(p.text(args.NamedChild(1)), ".__name__") {
				break // the name of a method that the code names already
			}
			on := p.text(args.NamedChild(0))
			if on == "self" && p.text(n.ChildByFieldName("function")) == "vars" {
				break // its values, not its methods
			}
			if (on == "self" || on == "cls" || on == "type(self)" || on == "self.__class__") == self {
				return true
			}
		case "attrgetter", "methodcaller":
			if !self {
				return true
			}
		}
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		if p.looksUp(n.NamedChild(i), self) {
			return true
		}
	}
	return false
}

// namedAttribute returns the name in getattr(x, "name"), "" for any other call.
func (p *parser) namedAttribute(call *sitter.Node) string {
	args := call.ChildByFieldName("arguments")
	if p.lastName(call.ChildByFieldName("function")) != "getattr" || args.Kind() != "argument_list" || args.NamedChildCount() < 2 {
		return ""
	}
	s := args.NamedChild(1)
	if s.Kind() != "string" {
		return ""
	}
	for i := uint(0); i < s.NamedChildCount(); i++ {
		if s.NamedChild(i).Kind() == "interpolation" {
			return ""
		}
	}
	return strings.Trim(p.text(s), `"'`)
}

// dynamic remembers the symbols that look up attributes of other objects.
func (p *parser) dynamic(n *sitter.Node, index int) {
	if p.looksUp(n, false) {
		p.lookups[index] = true
	}
}

// linkClasses gives a class the methods that code out of sight may call: those
// of a class with a base or a decorator from elsewhere, and those of a class
// that looks up its own methods by name. Its parents and its children too.
func linkClasses(files []*lang.File) {
	classes := map[lang.Ref]*class{}
	imports := map[lang.Ref][]lang.Ref{}
	wraps := map[lang.Ref]bool{} // the decorators that only wrap
	for _, f := range files {
		l := f.Links.(*links)
		for _, c := range l.classes {
			classes[c.self] = c
			classes[lang.Ref{Scope: l.short, Name: c.self.Name}] = c
		}
		for i := range f.Symbols {
			if l.wrappers[i] {
				for _, r := range f.Symbols[i].Provides {
					wraps[r] = true
				}
			}
			if l.imports[i] {
				for _, r := range f.Symbols[i].Provides {
					imports[r] = append(imports[r], f.Symbols[i].Refs...)
				}
			}
		}
	}
	// follow visits some names, and those they lead to through the imports.
	follow := func(names []lang.Ref, visit func(lang.Ref)) {
		seen := map[lang.Ref]bool{}
		for todo := slices.Clone(names); len(todo) > 0; todo = todo[1:] {
			if r := todo[0]; !seen[r] {
				seen[r] = true
				visit(r)
				todo = append(todo, imports[r]...)
			}
		}
	}
	find := func(names []lang.Ref) (found []*class) {
		follow(names, func(r lang.Ref) {
			if c := classes[r]; c != nil && !slices.Contains(found, c) {
				found = append(found, c)
			}
		})
		return found
	}
	leads := func(names []lang.Ref, to map[lang.Ref]bool) (ok bool) {
		follow(names, func(r lang.Ref) { ok = ok || to[r] })
		return ok
	}
	var open []*class
	for _, f := range files {
		for _, c := range f.Links.(*links).classes {
			if c.meta != nil {
				meta := find(c.meta)
				c.open = c.open || len(meta) == 0 || slices.ContainsFunc(meta, func(m *class) bool { return m.builds })
			}
			for _, names := range c.bases {
				parents := find(names)
				c.open = c.open || len(parents) == 0
				for _, parent := range parents {
					c.related = append(c.related, parent)
					parent.related = append(parent.related, c)
				}
			}
		}
	}
	for _, f := range files {
		for _, c := range f.Links.(*links).classes {
			if c.open {
				open = append(open, c)
			}
		}
	}
	for ; len(open) > 0; open = open[1:] {
		for _, c := range open[0].related {
			if !c.open {
				c.open = true
				open = append(open, c)
			}
		}
	}
	for _, f := range files {
		l := f.Links.(*links)
		for _, c := range l.classes {
			for _, i := range c.methods {
				kept := slices.ContainsFunc(c.wrapped[i], func(names []lang.Ref) bool { return !leads(names, wraps) })
				if s := &f.Symbols[i]; (c.open || kept) && !slices.Contains(s.Provides, c.self) {
					s.Provides = append(s.Provides, c.self, lang.Ref{Scope: l.short, Name: c.self.Name})
				}
			}
		}
		for i := range l.lookups {
			s := &f.Symbols[i]
			for _, c := range find(s.Refs) {
				s.Refs = append(s.Refs, lang.Ref{Scope: c.scope, Name: allOf})
			}
			for _, name := range s.Strings {
				s.Refs = append(s.Refs, lang.Ref{Scope: lang.AnyMethod, Name: name})
			}
		}
	}
}

// methodsOf returns the parts of a dotted path that may be methods: those after
// a name of a module of the project, `get` in httpx.Client.get.
func methodsOf(dotted string, modules map[string]bool) []string {
	parts := strings.Split(dotted, ".")
	for i := len(parts); i > 0; i-- {
		if modules[strings.Join(parts[:i], ".")] {
			return parts[min(i+1, len(parts)):]
		}
	}
	return nil
}
