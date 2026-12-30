// Package python is the Python language adapter.
package python

import (
	"path"
	"regexp"
	"slices"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
	tspy "github.com/tree-sitter/tree-sitter-python/bindings/go"

	"github.com/ImFlog/needtest/internal/lang"
)

type Adapter struct{}

func (Adapter) Name() string           { return "python" }
func (Adapter) Markers() []string      { return []string{"pyproject.toml", "setup.py"} }
func (Adapter) IsSource(p string) bool { return strings.HasSuffix(p, ".py") }

func (Adapter) IsProjectWide(p string) bool {
	b := path.Base(p)
	switch b {
	case "pyproject.toml", "setup.py", "setup.cfg", "conftest.py", "pytest.ini", "tox.ini", "poetry.lock", "uv.lock":
		return true
	}
	switch path.Ext(b) {
	case ".pyx", ".pxd", ".pxi", ".c", ".cc", ".cpp", ".h", ".hpp": // extension modules
		return true
	}
	return strings.HasPrefix(b, "requirements") && strings.HasSuffix(b, ".txt")
}

func (Adapter) IsTestCode(p, _ string) bool {
	b := path.Base(p)
	return b == "conftest.py" || b == "pytest.ini" || b == "tox.ini" || strings.HasPrefix(b, "test_") || strings.HasSuffix(b, "_test.py") ||
		strings.HasPrefix(p, "tests/") || strings.Contains(p, "/tests/")
}

func (Adapter) Meta(func(string) ([]byte, error)) string { return "" }

// member is what `from module import name` binds.
type member struct{ module, name string }

type parser struct {
	src     []byte
	module  string              // dotted name of this file's module
	pkg     string              // dotted name of the package that contains it
	from    map[string]member   // `from m import x [as y]`: y -> (m, x)
	aliases map[string]string   // `import a.b as m`: m -> a.b
	plain   map[string][]string // `import a.b`: a -> [a.b]
	stars   []string            // `from m import *`
	named   []string            // every module that an import names, m.x for `from m import x`
	scopes  []map[string]bool   // the names bound by each function around the code that walk reads

	classes []*class
	imports map[int]bool // the symbols that are imports
	lookups map[int]bool // the symbols that look up attributes by a computed name
	wrapper map[int]bool // the functions that only wrap another one, as decorators
}

func (p *parser) text(n *sitter.Node) string { return n.Utf8Text(p.src) }

func (Adapter) Parse(rel, _ string, src []byte) (*lang.File, error) {
	ts := sitter.NewParser()
	defer ts.Close()
	if err := ts.SetLanguage(sitter.NewLanguage(tspy.Language())); err != nil {
		return nil, err
	}
	tree := ts.Parse(src, nil)
	defer tree.Close()
	root := tree.RootNode()

	parts := strings.Split(strings.TrimSuffix(rel, ".py"), "/")
	isInit := parts[len(parts)-1] == "__init__"
	if isInit {
		parts = parts[:len(parts)-1]
	}
	p := &parser{
		src:     src,
		module:  strings.Join(parts, "."),
		from:    map[string]member{},
		aliases: map[string]string{},
		plain:   map[string][]string{},
		imports: map[int]bool{},
		lookups: map[int]bool{},
		wrapper: map[int]bool{},
	}
	p.pkg = p.module
	if !isInit && len(parts) > 0 {
		p.pkg = strings.Join(parts[:len(parts)-1], ".")
	}
	base := path.Base(rel)
	isTestFile := strings.HasPrefix(base, "test_") || strings.HasSuffix(base, "_test.py")

	// Imports are collected over the whole file, including the ones made
	// inside functions: one binding table per file is a safe over-estimate.
	p.collectImports(root)

	out := &lang.File{}
	rest := lang.NewHasher()
	for i := uint(0); i < root.NamedChildCount(); i++ {
		n := root.NamedChild(i)
		if n.Kind() == "comment" {
			continue
		}
		if imports, ok := p.importSymbols(n); ok {
			for _, s := range imports {
				p.imports[len(out.Symbols)] = true
				out.Symbols = append(out.Symbols, s)
			}
			continue
		}
		def := n
		if n.Kind() == "decorated_definition" {
			def = n.ChildByFieldName("definition")
		}
		name := ""
		switch def.Kind() {
		case "function_definition", "class_definition":
			name = p.text(def.ChildByFieldName("name"))
		case "expression_statement":
			if a := def.NamedChild(0); a != nil && a.Kind() == "assignment" {
				if left := a.ChildByFieldName("left"); left != nil && left.Kind() == "identifier" {
					name = p.text(left)
				}
			}
		}
		if name == "__getattr__" || name == "__dir__" {
			rest.Add(n, src) // Python calls it for whoever imports the module
		}
		if def.Kind() == "class_definition" && !(Adapter{}).IsTestCode(rel, name) {
			p.class(n, def, name, out)
			continue
		}
		var literals []string
		p.strings(n, &literals)
		if name == "pytest_plugins" { // pytest imports the modules that it lists
			p.named = append(p.named, literals...)
		}
		if name == "" {
			out.RestStrings = append(out.RestStrings, literals...)
			rest.Add(n, src)
			out.Symbols = append(out.Symbols, p.blockSymbols(n, isTestFile)...)
			continue
		}
		var refs lang.RefSet
		p.walk(n, &refs)
		p.asksFixtures(n, &refs)
		sym := lang.Symbol{
			Name:     name,
			Hash:     lang.HashNode(n, src),
			Provides: []lang.Ref{{Scope: p.module, Name: name}},
			Refs:     refs.List(),
			Strings:  literals,
		}
		switch def.Kind() {
		case "function_definition":
			sym.IsTest = isTestFile && strings.HasPrefix(name, "test")
			p.wrapper[len(out.Symbols)] = n == def && p.wraps(def)
			sym.Function = !p.cached(n)
			names := p.fixture(n, name, rel)
			sym.Provides = append(sym.Provides, names...)
			if slices.ContainsFunc(names, func(r lang.Ref) bool { return r.Scope == autouse }) {
				// Every test gets it: a method whose receiver is unknown, such
				// as items(), would link them all to every class that has one.
				sym.Refs = slices.DeleteFunc(sym.Refs, func(r lang.Ref) bool { return r.Scope == lang.AnyMethod })
			}
		case "class_definition":
			sym.IsTest = isTestFile && strings.HasPrefix(name, "Test")
			for _, m := range p.methods(def) {
				sym.Provides = append(sym.Provides, lang.Ref{Scope: lang.AnyMethod, Name: m})
			}
		}
		if sym.IsTest {
			// The fixtures that every test gets, from its file or a conftest.py
			// of a folder above, and the marks of the file.
			sym.Refs = append(sym.Refs, lang.Ref{Scope: p.module, Name: "pytestmark"}, lang.Ref{Scope: autouse, Name: rel})
			for dir := path.Dir(rel); ; dir = path.Dir(dir) {
				sym.Refs = append(sym.Refs, lang.Ref{Scope: autouse, Name: dir})
				if dir == "." || dir == "/" {
					break
				}
			}
		}
		p.dynamic(n, len(out.Symbols))
		out.Symbols = append(out.Symbols, sym)
	}
	out.RestHash = rest.Sum()
	out.Links = &links{module: p.module, isInit: isInit, test: Adapter{}.IsTestCode(rel, ""), stars: p.stars, named: p.named,
		classes: p.classes, imports: p.imports, lookups: p.lookups, wrappers: p.wrapper}
	return out, nil
}

// blockSymbols returns a symbol for each name that a top-level try, if or with
// binds: `try: from ._main import main`. Each depends on the whole block.
func (p *parser) blockSymbols(n *sitter.Node, isTestFile bool) []lang.Symbol {
	switch n.Kind() {
	case "try_statement", "if_statement", "with_statement", "for_statement", "match_statement":
	default:
		return nil
	}
	var refs lang.RefSet
	p.walk(n, &refs)
	p.asksFixtures(n, &refs)
	hash := lang.HashNode(n, p.src)
	seen := map[string]bool{}
	var syms []lang.Symbol
	add := func(name string, isTest bool, methods []string) {
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		s := lang.Symbol{Name: name, Hash: hash, IsTest: isTest, Provides: []lang.Ref{{Scope: p.module, Name: name}}, Refs: refs.List()}
		for _, m := range methods {
			s.Provides = append(s.Provides, lang.Ref{Scope: lang.AnyMethod, Name: m})
		}
		syms = append(syms, s)
	}
	var visit func(n *sitter.Node)
	visit = func(n *sitter.Node) {
		if imports, ok := p.importSymbols(n); ok {
			for _, s := range imports {
				add(s.Name, false, nil)
			}
			return
		}
		switch n.Kind() {
		case "function_definition":
			name := p.text(n.ChildByFieldName("name"))
			add(name, isTestFile && strings.HasPrefix(name, "test"), nil)
			return
		case "class_definition":
			name := p.text(n.ChildByFieldName("name"))
			add(name, isTestFile && strings.HasPrefix(name, "Test"), p.methods(n))
			return
		case "assignment":
			if left := n.ChildByFieldName("left"); left != nil && left.Kind() == "identifier" {
				add(p.text(left), false, nil)
			}
			return
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			visit(n.NamedChild(i))
		}
	}
	visit(n)
	return syms
}

// links is what a file says that only makes sense once every file is read.
type links struct {
	module string
	isInit bool     // an __init__.py
	test   bool     // only the tests use it
	stars  []string // `from m import *`
	named  []string // the modules that its imports name
	short  string   // the name the module is imported by

	classes  []*class
	imports  map[int]bool
	lookups  map[int]bool
	wrappers map[int]bool
}

// Link gives the modules the names they are imported by, and follows the star
// imports: with `from ._models import *` in httpx/__init__.py, httpx.Headers is
// httpx._models.Headers.
func (Adapter) Link(projects []lang.Project) {
	m := index(projects)
	stars := map[string][]string{}
	for i, p := range projects {
		for _, f := range p.Files {
			l := f.Links.(*links)
			if l.short != l.module {
				for k := range f.Symbols {
					for _, r := range f.Symbols[k].Provides {
						if r.Scope == l.module {
							f.Symbols[k].Provides = append(f.Symbols[k].Provides, lang.Ref{Scope: l.short, Name: r.Name})
						}
					}
				}
			}
			m.markFile(i, f)
			for _, star := range l.stars {
				stars[l.module] = append(stars[l.module], star)
				if l.short != l.module {
					stars[l.short] = append(stars[l.short], star)
				}
			}
		}
	}
	for i, p := range projects {
		own, visible := map[string]bool{}, m.visible(i)
		for name := range m[i].has {
			own[name] = true
		}
		for _, f := range p.Files {
			for k := range f.Symbols {
				var refs lang.RefSet
				var add func(scope, name string)
				add = func(scope, name string) {
					if !refs.Has(scope, name) {
						refs.Add(scope, name)
						for _, star := range stars[scope] {
							add(star, name)
						}
					}
				}
				for _, r := range f.Symbols[k].Refs {
					if r.Scope == pathScope {
						// The modules of another project never take away what its own give.
						for _, known := range []map[string]bool{own, visible} {
							for _, method := range methodsOf(r.Name, known) {
								refs.Add(lang.AnyMethod, method)
							}
						}
						continue
					}
					add(r.Scope, r.Name)
				}
				f.Symbols[k].Refs = refs.List()
			}
		}
	}
	linkClasses(lang.Files(projects))
}

// imported returns the name a module is imported by: it starts at its top
// package, click for src/click/core.py, or at the file without one.
func imported(module string, packages map[string]bool) string {
	parts := strings.Split(module, ".")
	for i := range parts {
		if packages[strings.Join(parts[:i+1], ".")] {
			return strings.Join(parts[i:], ".")
		}
	}
	return parts[len(parts)-1]
}

const (
	fixtures = "{fixture}" // the pytest fixtures, by name
	autouse  = "{autouse}" // those that no test asks for, by file, or by folder for a conftest.py
)

// fixture returns the names a function has as a pytest fixture, none when it
// is not one.
func (p *parser) fixture(n *sitter.Node, name, rel string) []lang.Ref {
	for i := uint(0); n.Kind() == "decorated_definition" && i < n.NamedChildCount(); i++ {
		d := n.NamedChild(i)
		if d.Kind() != "decorator" || !strings.Contains(p.text(d), "fixture") {
			continue
		}
		refs := []lang.Ref{{Scope: fixtures, Name: name}}
		text := p.text(d)
		if m := fixtureName.FindStringSubmatch(text); m != nil {
			refs = append(refs, lang.Ref{Scope: fixtures, Name: m[1]})
		}
		if strings.Contains(text, "autouse") {
			where := rel
			if path.Base(rel) == "conftest.py" {
				where = path.Dir(rel)
			}
			refs = append(refs, lang.Ref{Scope: autouse, Name: where})
		}
		return refs
	}
	return nil
}

var fixtureName = regexp.MustCompile(`\bname\s*=\s*["'](\w+)["']`)

// asksFixtures records the fixtures that some code asks for: a parameter with
// their name, usefixtures("name"), getfixturevalue("name").
func (p *parser) asksFixtures(n *sitter.Node, refs *lang.RefSet) {
	switch n.Kind() {
	case "parameters":
		for i := uint(0); i < n.NamedChildCount(); i++ {
			c := n.NamedChild(i)
			if c.Kind() == "typed_parameter" {
				c = c.NamedChild(0)
			}
			if c != nil && c.Kind() == "identifier" {
				refs.Add(fixtures, p.text(c))
			}
		}
		return
	case "call":
		if f := p.text(n.ChildByFieldName("function")); strings.HasSuffix(f, "usefixtures") || strings.HasSuffix(f, "getfixturevalue") {
			var names []string
			p.strings(n.ChildByFieldName("arguments"), &names)
			for _, name := range names {
				refs.Add(fixtures, name)
			}
		}
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		p.asksFixtures(n.NamedChild(i), refs)
	}
}

// methods lists the functions defined directly in a class body.
func (p *parser) methods(class *sitter.Node) []string {
	body := class.ChildByFieldName("body")
	if body == nil {
		return nil
	}
	var names []string
	for i := uint(0); i < body.NamedChildCount(); i++ {
		n := body.NamedChild(i)
		if n.Kind() == "decorated_definition" {
			n = n.ChildByFieldName("definition")
		}
		if n.Kind() == "function_definition" {
			names = append(names, p.text(n.ChildByFieldName("name")))
		}
	}
	return names
}

func (p *parser) collectImports(n *sitter.Node) {
	switch n.Kind() {
	case "import_statement":
		for i := uint(0); i < n.NamedChildCount(); i++ {
			c := n.NamedChild(i)
			switch c.Kind() {
			case "dotted_name":
				mod := p.text(c)
				p.named = append(p.named, mod)
				first := strings.SplitN(mod, ".", 2)[0]
				for m := mod; m != ""; { // import a.b gives a as well
					p.plain[first] = append(p.plain[first], m)
					m = m[:max(strings.LastIndex(m, "."), 0)]
				}
			case "aliased_import":
				mod := p.text(c.ChildByFieldName("name"))
				p.named = append(p.named, mod)
				p.aliases[p.text(c.ChildByFieldName("alias"))] = mod
			}
		}
		return
	case "import_from_statement":
		modNode := n.ChildByFieldName("module_name")
		mod := p.resolveModule(modNode)
		for i := uint(0); i < n.NamedChildCount(); i++ {
			c := n.NamedChild(i)
			if c.StartByte() == modNode.StartByte() {
				continue
			}
			switch c.Kind() {
			case "dotted_name":
				p.from[p.text(c)] = member{mod, p.text(c)}
				p.named = append(p.named, join(mod, p.text(c)))
			case "aliased_import":
				name := p.text(c.ChildByFieldName("name"))
				p.from[p.text(c.ChildByFieldName("alias"))] = member{mod, name}
				p.named = append(p.named, join(mod, name))
			case "wildcard_import":
				p.stars = append(p.stars, mod)
				p.named = append(p.named, mod)
			}
		}
		return
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		p.collectImports(n.NamedChild(i))
	}
}

// importSymbols turns a top-level import statement into one symbol per name
// it binds, so that changing one import only affects the code that uses it.
// ok is false for anything else, and for `from m import *`.
func (p *parser) importSymbols(n *sitter.Node) (syms []lang.Symbol, ok bool) {
	add := func(local, module, name string) {
		s := lang.Symbol{
			Name:     local,
			Hash:     lang.HashString("import " + module + " " + name),
			Provides: []lang.Ref{{Scope: p.module, Name: local}},
		}
		if name != "" {
			s.Refs = []lang.Ref{{Scope: module, Name: name}}
		}
		syms = append(syms, s)
	}
	switch n.Kind() {
	case "import_statement":
		for i := uint(0); i < n.NamedChildCount(); i++ {
			c := n.NamedChild(i)
			switch c.Kind() {
			case "dotted_name":
				mod := p.text(c)
				add(strings.SplitN(mod, ".", 2)[0], mod, "")
			case "aliased_import":
				add(p.text(c.ChildByFieldName("alias")), p.text(c.ChildByFieldName("name")), "")
			}
		}
	case "import_from_statement":
		modNode := n.ChildByFieldName("module_name")
		mod := p.resolveModule(modNode)
		for i := uint(0); i < n.NamedChildCount(); i++ {
			c := n.NamedChild(i)
			if c.StartByte() == modNode.StartByte() {
				continue
			}
			switch c.Kind() {
			case "dotted_name":
				add(p.text(c), mod, p.text(c))
			case "aliased_import":
				add(p.text(c.ChildByFieldName("alias")), mod, p.text(c.ChildByFieldName("name")))
			default:
				return nil, false
			}
		}
	default:
		return nil, false
	}
	return syms, true
}

// resolveModule turns the module part of a from-import into an absolute
// dotted name, resolving leading dots against this file's package.
func (p *parser) resolveModule(n *sitter.Node) string {
	if n.Kind() != "relative_import" {
		return p.text(n)
	}
	t := p.text(n)
	name := strings.TrimLeft(t, ".")
	dots := len(t) - len(name)
	var base []string
	if p.pkg != "" {
		base = strings.Split(p.pkg, ".")
	}
	if up := dots - 1; up > 0 && up <= len(base) {
		base = base[:len(base)-up]
	}
	if name != "" {
		base = append(base, name)
	}
	return strings.Join(base, ".")
}

func join(scope, name string) string {
	if scope == "" {
		return name
	}
	return scope + "." + name
}

// chain flattens `a.b.c` into its parts; ok is false when the expression is
// not a pure chain of names (for example `f().x`).
func (p *parser) chain(n *sitter.Node) (parts []string, ok bool) {
	switch n.Kind() {
	case "identifier":
		return []string{p.text(n)}, true
	case "attribute":
		head, ok := p.chain(n.ChildByFieldName("object"))
		if !ok {
			return nil, false
		}
		return append(head, p.text(n.ChildByFieldName("attribute"))), true
	}
	return nil, false
}

func (p *parser) bare(name string, refs *lang.RefSet) {
	if m, ok := p.from[name]; ok {
		refs.Add(m.module, m.name)
	}
	refs.Add(p.module, name)
	for _, s := range p.stars {
		refs.Add(s, name)
	}
}

// strings collects the string literals under n, docstrings left out.
func (p *parser) strings(n *sitter.Node, out *[]string) {
	switch n.Kind() {
	case "expression_statement":
		if c := n.NamedChild(0); c != nil && c.Kind() == "string" {
			return
		}
	case "string":
		*out = append(*out, strings.Trim(strings.TrimLeft(p.text(n), "rRbBfFuUtT"), `"'`))
	}
	for i := uint(0); i < n.NamedChildCount(); i++ { // an f-string can hold more
		p.strings(n.NamedChild(i), out)
	}
}

// walk records every name used under n.
func (p *parser) walk(n *sitter.Node, refs *lang.RefSet) {
	switch n.Kind() {
	case "comment":
		return
	case "identifier":
		p.bare(p.text(n), refs)
		return
	case "function_definition", "lambda":
		// Python evaluates the defaults and the annotations around the function.
		for i := uint(0); i < n.ChildCount(); i++ {
			if n.FieldNameForChild(uint32(i)) == "body" {
				p.walkWithin(p.bound(n), n.Child(i), refs)
			} else {
				p.walk(n.Child(i), refs)
			}
		}
		return
	case "list_comprehension", "set_comprehension", "dictionary_comprehension", "generator_expression":
		p.walkComprehension(n, refs)
		return
	case "call":
		refs.Add(lang.AnyMethod, p.namedAttribute(n))
	case "attribute":
		parts, ok := p.chain(n)
		if !ok {
			refs.Add(lang.AnyMethod, p.text(n.ChildByFieldName("attribute")))
			p.walk(n.ChildByFieldName("object"), refs)
			return
		}
		head, tail := parts[0], parts[1:]
		refs.Add(p.module, head)  // a local symbol, or the import that binds head
		variable := p.binds(head) // it can hide an import: head.name is then read both ways
		switch {
		case p.from[head] != member{}:
			// `from shop import pricing` then `pricing.tax`.
			m := p.from[head]
			refs.Add(m.module, m.name)
			p.qualified(join(m.module, m.name), tail, refs)
		case p.aliases[head] != "":
			p.qualified(p.aliases[head], tail, refs)
		case len(p.plain[head]) > 0:
			// `import shop.pricing` then `shop.pricing.tax`.
			dotted := strings.Join(parts, ".")
			for _, mod := range p.plain[head] {
				if strings.HasPrefix(dotted, mod+".") {
					p.qualified(mod, strings.Split(strings.TrimPrefix(dotted, mod+"."), "."), refs)
				}
			}
		default:
			p.bare(head, refs)
			variable = true // no import has the name
		}
		if variable {
			for _, name := range tail {
				refs.Add(lang.AnyMethod, name)
			}
		}
		return
	}
	for i := uint(0); i < n.ChildCount(); i++ {
		p.walk(n.Child(i), refs)
	}
}

// walkWithin records every name used under n, which sees the names bound.
func (p *parser) walkWithin(names map[string]bool, n *sitter.Node, refs *lang.RefSet) {
	p.scopes = append(p.scopes, names)
	p.walk(n, refs)
	p.scopes = p.scopes[:len(p.scopes)-1]
}

func (p *parser) walkComprehension(n *sitter.Node, refs *lang.RefSet) {
	names := p.bound(n)
	first := true
	for i := uint(0); i < n.NamedChildCount(); i++ {
		c := n.NamedChild(i)
		if first && c.Kind() == "for_in_clause" {
			first = false
			// Python evaluates the first iterable around the comprehension.
			p.walk(c.ChildByFieldName("right"), refs)
			c = c.ChildByFieldName("left")
		}
		p.walkWithin(names, c, refs)
	}
}

// qualified records `module.a.b` as a in module, b in module.a, and so on,
// since each part may be a submodule or a symbol.
func (p *parser) qualified(module string, tail []string, refs *lang.RefSet) {
	if len(tail) > 0 {
		refs.Add(pathScope, join(module, strings.Join(tail, ".")))
	}
	for _, name := range tail {
		refs.Add(module, name)
		module = join(module, name)
	}
}

// TestCommands returns a single pytest invocation with one node id per test.
func (Adapter) TestCommands(_ string, tests []lang.Test, _ bool, opts lang.Options) [][]string {
	cmd := []string{"python3", "-m", "pytest"}
	if opts.Verbose {
		cmd = append(cmd, "-v")
	} else {
		cmd = append(cmd, "-q")
	}
	for _, t := range tests {
		cmd = append(cmd, t.File+"::"+t.Name)
	}
	return [][]string{append(cmd, opts.Args...)}
}
