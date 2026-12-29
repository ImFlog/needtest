// Package python is the Python language adapter.
package python

import (
	"path"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
	tspy "github.com/tree-sitter/tree-sitter-python/bindings/go"

	"github.com/ImFlog/affected/internal/lang"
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
	return b == "conftest.py" || strings.HasPrefix(b, "test_") || strings.HasSuffix(b, "_test.py") ||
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
			out.Symbols = append(out.Symbols, imports...)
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
		var literals []string
		p.strings(n, &literals)
		if name == "" {
			out.RestStrings = append(out.RestStrings, literals...)
			rest.Add(n, src)
			continue
		}
		var refs lang.RefSet
		p.walk(n, &refs)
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
		case "class_definition":
			sym.IsTest = isTestFile && strings.HasPrefix(name, "Test")
			for _, m := range p.methods(def) {
				sym.Provides = append(sym.Provides, lang.Ref{Scope: lang.AnyMethod, Name: m})
			}
		}
		out.Symbols = append(out.Symbols, sym)
	}
	out.RestHash = rest.Sum()
	return out, nil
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
				first := strings.SplitN(mod, ".", 2)[0]
				p.plain[first] = append(p.plain[first], mod)
			case "aliased_import":
				p.aliases[p.text(c.ChildByFieldName("alias"))] = p.text(c.ChildByFieldName("name"))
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
			case "aliased_import":
				p.from[p.text(c.ChildByFieldName("alias"))] = member{mod, p.text(c.ChildByFieldName("name"))}
			case "wildcard_import":
				p.stars = append(p.stars, mod)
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
	case "attribute":
		parts, ok := p.chain(n)
		if !ok {
			refs.Add(lang.AnyMethod, p.text(n.ChildByFieldName("attribute")))
			p.walk(n.ChildByFieldName("object"), refs)
			return
		}
		head, tail := parts[0], parts[1:]
		refs.Add(p.module, head) // a local symbol, or the import that binds head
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
					name := strings.SplitN(strings.TrimPrefix(dotted, mod+"."), ".", 2)[0]
					refs.Add(mod, name)
				}
			}
		default:
			p.bare(head, refs)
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

// qualified records `module.a.b` as a in module, b in module.a, and so on,
// since each part may be a submodule or a symbol.
func (p *parser) qualified(module string, tail []string, refs *lang.RefSet) {
	for _, name := range tail {
		refs.Add(module, name)
		module = join(module, name)
	}
}

// TestCommands returns a single pytest invocation with one node id per test.
func (Adapter) TestCommands(_ string, tests []lang.Test, _, verbose bool) [][]string {
	cmd := []string{"python3", "-m", "pytest"}
	if verbose {
		cmd = append(cmd, "-v")
	} else {
		cmd = append(cmd, "-q")
	}
	for _, t := range tests {
		cmd = append(cmd, t.File+"::"+t.Name)
	}
	return [][]string{cmd}
}
