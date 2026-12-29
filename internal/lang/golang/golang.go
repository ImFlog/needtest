// Package golang is the Go language adapter.
package golang

import (
	"path"
	"regexp"
	"sort"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
	tsgo "github.com/tree-sitter/tree-sitter-go/bindings/go"

	"github.com/ImFlog/affected/internal/lang"
)

type Adapter struct{}

func (Adapter) Name() string           { return "go" }
func (Adapter) Markers() []string      { return []string{"go.mod"} }
func (Adapter) IsSource(p string) bool { return strings.HasSuffix(p, ".go") }
func (Adapter) IsProjectWide(p string) bool {
	switch path.Ext(p) {
	case ".c", ".cc", ".cpp", ".cxx", ".h", ".hh", ".hpp", ".m", ".s", ".S", ".syso": // built into their package unnamed
		return true
	}
	return path.Base(p) == "go.mod" || path.Base(p) == "go.sum"
}

func (Adapter) IsTestCode(p, _ string) bool { return strings.HasSuffix(p, "_test.go") }

var moduleLine = regexp.MustCompile(`(?m)^module\s+(\S+)`)

// Meta returns the module path declared in go.mod.
func (Adapter) Meta(read func(string) ([]byte, error)) string {
	data, err := read("go.mod")
	if err != nil {
		return ""
	}
	if m := moduleLine.FindSubmatch(data); m != nil {
		return strings.Trim(string(m[1]), `"`)
	}
	return ""
}

type parser struct {
	src     []byte
	pkg     string            // import path of the file's package
	imports map[string]string // local name -> import path
}

func (p *parser) text(n *sitter.Node) string { return n.Utf8Text(p.src) }

func (Adapter) Parse(rel, module string, src []byte) (*lang.File, error) {
	ts := sitter.NewParser()
	defer ts.Close()
	if err := ts.SetLanguage(sitter.NewLanguage(tsgo.Language())); err != nil {
		return nil, err
	}
	tree := ts.Parse(src, nil)
	defer tree.Close()
	root := tree.RootNode()

	p := &parser{src: src, pkg: module, imports: map[string]string{}}
	if dir := path.Dir(rel); dir != "." {
		p.pkg = module + "/" + dir
	}
	isTestFile := strings.HasSuffix(rel, "_test.go")

	out := &lang.File{}
	rest := lang.NewHasher()
	for i := uint(0); i < root.NamedChildCount(); i++ {
		if n := root.NamedChild(i); n.Kind() == "import_declaration" {
			p.collectImports(n, out, rest)
		}
	}
	var embeds []string // the //go:embed patterns above the next declaration
	for i := uint(0); i < root.NamedChildCount(); i++ {
		n := root.NamedChild(i)
		var names []string
		method := ""
		switch n.Kind() {
		case "comment":
			embeds = append(embeds, p.embeds(n)...)
			continue
		case "import_declaration":
			continue
		case "function_declaration":
			names = []string{p.text(n.ChildByFieldName("name"))}
		case "method_declaration":
			method = p.text(n.ChildByFieldName("name"))
			names = []string{p.receiver(n) + "." + method}
		case "type_declaration", "const_declaration", "var_declaration":
			names = p.declaredNames(n)
		}
		var literals []string
		if n.Kind() == "var_declaration" {
			literals = embeds
		}
		embeds = nil
		p.strings(n, &literals)
		if len(names) == 0 {
			out.RestStrings = append(out.RestStrings, literals...)
			rest.Add(n, src)
			continue
		}
		var refs lang.RefSet
		p.walk(n, &refs)
		hash := lang.HashNode(n, src)
		for _, name := range names {
			sym := lang.Symbol{
				Name:     name,
				Hash:     hash,
				Provides: []lang.Ref{{Scope: p.pkg, Name: name}},
				Refs:     refs.List(),
				Strings:  literals,
			}
			if method != "" {
				sym.Provides = append(sym.Provides, lang.Ref{Scope: lang.AnyMethod, Name: method})
			}
			sym.IsTest = isTestFile && n.Kind() == "function_declaration" &&
				strings.HasPrefix(name, "Test") && name != "TestMain"
			out.Symbols = append(out.Symbols, sym)
		}
	}
	out.RestHash = rest.Sum()
	return out, nil
}

// collectImports records the imports of the file. Each named import becomes
// a symbol of its own, so that changing one import only affects the code
// that uses it. Blank and dot imports go to the rest of the file.
func (p *parser) collectImports(n *sitter.Node, out *lang.File, rest *lang.Hasher) {
	if n.Kind() == "import_spec" {
		ip := strings.Trim(p.text(n.ChildByFieldName("path")), "\"`")
		name := path.Base(ip)
		if alias := n.ChildByFieldName("name"); alias != nil {
			name = p.text(alias)
		}
		if name == "_" || name == "." {
			rest.Add(n, p.src)
			return
		}
		p.imports[name] = ip
		out.Symbols = append(out.Symbols, lang.Symbol{
			Name:     name,
			Hash:     lang.HashString("import " + ip),
			Provides: []lang.Ref{{Scope: p.pkg, Name: name}},
		})
		return
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		p.collectImports(n.NamedChild(i), out, rest)
	}
}

// receiver returns the receiver type name of a method, without pointer or
// type parameters.
func (p *parser) receiver(n *sitter.Node) string {
	return p.firstOfKind(n.ChildByFieldName("receiver"), "type_identifier")
}

func (p *parser) firstOfKind(n *sitter.Node, kind string) string {
	if n == nil {
		return ""
	}
	if n.Kind() == kind {
		return p.text(n)
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		if s := p.firstOfKind(n.NamedChild(i), kind); s != "" {
			return s
		}
	}
	return ""
}

// declaredNames lists the names introduced by a type, const or var declaration.
func (p *parser) declaredNames(n *sitter.Node) []string {
	var names []string
	var visit func(n *sitter.Node)
	visit = func(n *sitter.Node) {
		switch n.Kind() {
		case "type_spec", "type_alias":
			names = append(names, p.text(n.ChildByFieldName("name")))
		case "const_spec", "var_spec":
			// The names come first: `a, b = 1, 2` or `a, b int`.
			for i := uint(0); i < n.ChildCount(); i++ {
				c := n.Child(i)
				if c.Kind() == "identifier" {
					names = append(names, p.text(c))
				} else if c.Kind() != "," {
					break
				}
			}
		default:
			for i := uint(0); i < n.NamedChildCount(); i++ {
				visit(n.NamedChild(i))
			}
		}
	}
	visit(n)
	return names
}

// embeds returns the patterns of a //go:embed comment, nil for any other.
func (p *parser) embeds(n *sitter.Node) []string {
	patterns, ok := strings.CutPrefix(p.text(n), "//go:embed ")
	if !ok {
		return nil
	}
	var out []string
	for _, s := range strings.Fields(patterns) {
		out = append(out, strings.TrimPrefix(strings.Trim(s, "\"`"), "all:"))
	}
	return out
}

// strings collects the string literals under n, and the //go:embed patterns of
// a var ( ... ) block.
func (p *parser) strings(n *sitter.Node, out *[]string) {
	switch n.Kind() {
	case "interpreted_string_literal", "raw_string_literal":
		*out = append(*out, strings.Trim(p.text(n), "\"`"))
		return
	case "comment":
		up := n.Parent()
		if up.Kind() == "var_spec_list" {
			up = up.Parent()
		}
		if up.Kind() == "var_declaration" && up.Parent().Kind() == "source_file" {
			*out = append(*out, p.embeds(n)...)
		}
		return
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		p.strings(n.NamedChild(i), out)
	}
}

// walk records every name used under n.
func (p *parser) walk(n *sitter.Node, refs *lang.RefSet) {
	switch n.Kind() {
	case "comment":
		return
	case "selector_expression":
		operand, field := n.ChildByFieldName("operand"), n.ChildByFieldName("field")
		if operand.Kind() == "identifier" {
			if ip, ok := p.imports[p.text(operand)]; ok {
				refs.Add(ip, p.text(field))
				refs.Add(p.pkg, p.text(operand)) // the import itself
				return
			}
		}
		// Receiver type unknown: link to every method with that name.
		refs.Add(lang.AnyMethod, p.text(field))
		p.walk(operand, refs)
		return
	case "qualified_type":
		pkg := p.text(n.ChildByFieldName("package"))
		if ip, ok := p.imports[pkg]; ok {
			refs.Add(ip, p.text(n.ChildByFieldName("name")))
			refs.Add(p.pkg, pkg) // the import itself
		}
		return
	case "identifier", "type_identifier":
		refs.Add(p.pkg, p.text(n))
	}
	for i := uint(0); i < n.ChildCount(); i++ {
		p.walk(n.Child(i), refs)
	}
}

// TestCommands returns `go test` invocations that run exactly these tests.
// -run applies to every package of an invocation, so packages share one
// only when they have the same test names selected; go then builds and runs
// them in parallel.
func (Adapter) TestCommands(_ string, tests []lang.Test, _, verbose bool) [][]string {
	byDir := map[string][]string{}
	for _, t := range tests {
		dir := path.Dir(t.File)
		byDir[dir] = append(byDir[dir], t.Name)
	}
	dirs := make([]string, 0, len(byDir))
	for d := range byDir {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	var patterns []string // in first-seen order
	byPattern := map[string][]string{}
	for _, d := range dirs {
		sort.Strings(byDir[d])
		pattern := "^(" + strings.Join(byDir[d], "|") + ")$"
		if _, ok := byPattern[pattern]; !ok {
			patterns = append(patterns, pattern)
		}
		byPattern[pattern] = append(byPattern[pattern], "./"+d)
	}
	var cmds [][]string
	for _, pattern := range patterns {
		cmd := []string{"go", "test", "-count=1"}
		if verbose {
			cmd = append(cmd, "-v")
		}
		cmd = append(cmd, "-run", pattern)
		cmds = append(cmds, append(cmd, byPattern[pattern]...))
	}
	return cmds
}
