// Package golang is the Go language adapter.
package golang

import (
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
	tsgo "github.com/tree-sitter/tree-sitter-go/bindings/go"

	"github.com/ImFlog/needtest/internal/lang"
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
	switch path.Base(p) {
	case "go.mod", "go.sum", "go.work", "go.work.sum":
		return true
	}
	return false
}

func (Adapter) IsTestCode(p, _ string) bool { return strings.HasSuffix(p, "_test.go") }

type parser struct {
	src     []byte
	pkg     string     // import path of the file's package
	file    string     // scope of its imports: only this file sees their names
	imports []imported // but the blank and dot ones
	dots    []string   // import . "path"
	paths   []string   // every package it imports
	uses    []use      // of the declaration being walked
}

// imported is an import that the code uses by a name.
type imported struct {
	path, alias string
}

// symbol is the name of the import among the symbols of its file.
func (i imported) symbol() string {
	if i.alias != "" {
		return i.alias
	}
	return path.Base(i.path)
}

// use is a x.name in the code, where x can be a package.
type use struct {
	x, name  string
	isType   bool // so x is a package
	variable bool // x may be a variable of the declaration
}

func (p *parser) text(n *sitter.Node) string { return n.Utf8Text(p.src) }

// implicit are the methods that the standard library calls on a value it is
// given: sort.Sort calls Less, fmt.Println calls String. Who names the type
// depends on them.
var implicit = map[string]bool{
	"Len": true, "Less": true, "Swap": true, "Push": true, "Pop": true, // sort, container/heap
	"String": true, "GoString": true, "Format": true, "Error": true, "Unwrap": true, "Is": true, "As": true,
	"MarshalJSON": true, "UnmarshalJSON": true, "MarshalText": true, "UnmarshalText": true, "MarshalXML": true, "UnmarshalXML": true,
	"MarshalBinary": true, "UnmarshalBinary": true, "MarshalYAML": true, "UnmarshalYAML": true, "GobEncode": true, "GobDecode": true,
	"Read": true, "Write": true, "Close": true, "Seek": true, "ReadFrom": true, "WriteTo": true, "ReadAt": true, "WriteAt": true,
	"ReadByte": true, "WriteByte": true, "ReadRune": true, "WriteString": true, "Flush": true,
	"ServeHTTP": true, "RoundTrip": true, "Scan": true, "Value": true, "Set": true, "Open": true, "Enabled": true, "Handle": true,
}

var exampleOutput = regexp.MustCompile(`(?i)//\s*(unordered )?output:[^\x00]*`)

func (Adapter) Parse(rel, metaText string, src []byte) (*lang.File, error) {
	module := modulePath(metaText)
	ts := sitter.NewParser()
	defer ts.Close()
	if err := ts.SetLanguage(sitter.NewLanguage(tsgo.Language())); err != nil {
		return nil, err
	}
	tree := ts.Parse(src, nil)
	defer tree.Close()
	root := tree.RootNode()

	// No import path holds a ':', so a file scope is never taken for a package.
	p := &parser{src: src, pkg: module, file: "file:" + module + "/" + rel}
	if dir := path.Dir(rel); dir != "." {
		p.pkg = module + "/" + dir
	}
	isTestFile := strings.HasSuffix(rel, "_test.go")

	out := &lang.File{}
	uses := map[int][]use{}
	name := ""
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
		case "package_clause":
			if !isTestFile { // it may be of pricing_test, that no code imports
				name = p.text(n.NamedChild(0))
			}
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
		p.uses = nil
		p.walk(n, &refs)
		p.operands(&refs)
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
				if implicit[method] {
					sym.Provides = append(sym.Provides, lang.Ref{Scope: p.pkg, Name: p.receiver(n)})
				}
			}
			if isTestFile && n.Kind() == "function_declaration" {
				output := exampleOutput.FindString(p.text(n))
				sym.IsTest = strings.HasPrefix(name, "Test") && name != "TestMain" || strings.HasPrefix(name, "Fuzz") ||
					strings.HasPrefix(name, "Example") && output != ""
				if strings.HasPrefix(name, "Example") { // the comment is what it checks
					sym.Hash = lang.HashString(hash + output)
				}
			}
			if sym.IsTest { // they run before it
				sym.Refs = append(slices.Clip(sym.Refs), lang.Ref{Scope: p.pkg, Name: "TestMain"})
			}
			uses[len(out.Symbols)] = p.uses
			out.Symbols = append(out.Symbols, sym)
		}
	}
	out.RestHash = rest.Sum()
	out.Links = links{pkg: p.pkg, name: name, file: p.file, paths: p.paths, imports: p.imports, uses: uses, test: isTestFile}
	return out, nil
}

// links is what Link needs to know about a file.
type links struct {
	pkg     string // import path of its package
	name    string // that its package clause gives, "" in a test file
	file    string // scope of its imports
	paths   []string
	imports []imported
	uses    map[int][]use // by index in the symbols of the file
	test    bool
}

// Link resolves the names of the imports, then ties each test to the init
// functions that run before it.
func (Adapter) Link(projects []lang.Project) {
	files := lang.Files(projects)
	linkImports(files)
	linkInits(files)
}

// linkImports adds to each symbol the names it uses in other packages, and the
// imports that give them. Only the package clause tells the name of a package:
// that of a module read elsewhere is out of reach, so its import is known by its
// use.
func linkImports(files []*lang.File) {
	names := map[string][]string{} // import path -> the names its files give, main included
	declared := map[lang.Ref]bool{}
	for _, f := range files {
		l := f.Links.(links)
		if l.name != "" && !slices.Contains(names[l.pkg], l.name) {
			names[l.pkg] = append(names[l.pkg], l.name)
		}
		for _, s := range f.Symbols {
			for _, r := range s.Provides {
				declared[r] = true
			}
		}
	}
	for _, f := range files {
		l := f.Links.(links)
		known := map[string][]imported{} // the name in the code -> its imports
		var others []imported
		for _, i := range l.imports {
			switch ours := names[i.path]; {
			case i.alias != "":
				known[i.alias] = append(known[i.alias], i)
			case ours != nil:
				for _, name := range ours {
					known[name] = append(known[name], i)
				}
			default:
				others = append(others, i)
			}
		}
		packages := map[string]bool{} // the names that are a package for sure
		for _, uses := range l.uses {
			for _, u := range uses {
				if u.isType || !u.variable && !declared[lang.Ref{Scope: l.pkg, Name: u.x}] {
					packages[u.x] = true
				}
			}
		}
		guessed := map[string][]imported{}
		var unknown []imported
		for _, i := range others {
			found := false
			for _, name := range packageNames(i.path) {
				if packages[name] && known[name] == nil {
					guessed[name] = append(guessed[name], i)
					found = true
				}
			}
			if !found { // Go wants every import used: it has a name not guessed
				unknown = append(unknown, i)
			}
		}
		for at, uses := range l.uses {
			s := &f.Symbols[at]
			var refs lang.RefSet
			for _, r := range s.Refs {
				refs.Add(r.Scope, r.Name)
			}
			for _, u := range uses {
				from := slices.Concat(known[u.x], guessed[u.x])
				if !u.isType && (from == nil || u.variable) {
					// Receiver type unknown: link to every method with that name.
					refs.Add(lang.AnyMethod, u.name)
				}
				if from == nil {
					from = unknown
				}
				for _, i := range from {
					refs.Add(i.path, u.name)
					refs.Add(l.file, i.symbol()) // the import itself
				}
			}
			s.Refs = refs.List()
		}
	}
}

// linkInits ties each test to the init functions of all the packages its own
// one imports, directly or not.
func linkInits(files []*lang.File) {
	imports, inits := map[string][]string{}, map[string]bool{}
	for _, f := range files {
		l := f.Links.(links)
		imports[l.pkg] = append(imports[l.pkg], l.paths...)
		for _, s := range f.Symbols {
			if s.Name == "init" {
				inits[l.pkg] = true
			}
		}
	}
	before := map[string][]lang.Ref{}
	for _, f := range files {
		pkg := f.Links.(links).pkg
		if _, ok := before[pkg]; !ok {
			refs, seen := []lang.Ref{}, map[string]bool{pkg: true}
			for queue := []string{pkg}; len(queue) > 0; queue = queue[1:] {
				if inits[queue[0]] {
					refs = append(refs, lang.Ref{Scope: queue[0], Name: "init"})
				}
				for _, ip := range imports[queue[0]] {
					if _, ours := imports[ip]; ours && !seen[ip] {
						seen[ip] = true
						queue = append(queue, ip)
					}
				}
			}
			before[pkg] = refs
		}
		for i := range f.Symbols {
			if s := &f.Symbols[i]; s.IsTest {
				s.Refs = append(slices.Clip(s.Refs), before[pkg]...)
			}
		}
	}
}

// packageNames guesses the name of a package from its path: yaml for
// go-yaml/v3.
func packageNames(ip string) []string {
	last := path.Base(ip)
	if version.MatchString(path.Base(ip)) {
		ip = path.Dir(ip)
	}
	base := path.Base(ip)
	bare := strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(base, "go-"), "-go"), ".go")
	names := []string{last, base, bare, strings.ReplaceAll(bare, "-", ""), strings.ReplaceAll(bare, "-", "_")}
	slices.Sort(names)
	return slices.Compact(names)
}

var version = regexp.MustCompile(`^v\d+$`)

// collectImports records the imports of the file. Each named import becomes
// a symbol of its own, so that changing one import only affects the code
// that uses it. Blank and dot imports go to the rest of the file.
func (p *parser) collectImports(n *sitter.Node, out *lang.File, rest *lang.Hasher) {
	if n.Kind() == "import_spec" {
		ip := strings.Trim(p.text(n.ChildByFieldName("path")), "\"`")
		p.paths = append(p.paths, ip)
		i := imported{path: ip}
		if alias := n.ChildByFieldName("name"); alias != nil {
			i.alias = p.text(alias)
		}
		if i.alias == "_" || i.alias == "." {
			rest.Add(n, p.src)
			if i.alias == "." {
				p.dots = append(p.dots, ip)
			}
			return
		}
		p.imports = append(p.imports, i)
		out.Symbols = append(out.Symbols, lang.Symbol{
			Name:     i.symbol(),
			Hash:     lang.HashString("import " + ip),
			Provides: []lang.Ref{{Scope: p.file, Name: i.symbol()}},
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
			p.uses = append(p.uses, use{x: p.text(operand), name: p.text(field)})
			return
		}
		// Receiver type unknown: link to every method with that name.
		refs.Add(lang.AnyMethod, p.text(field))
		p.walk(operand, refs)
		return
	case "qualified_type":
		p.uses = append(p.uses, use{x: p.text(n.ChildByFieldName("package")), name: p.text(n.ChildByFieldName("name")), isType: true})
		return
	case "identifier", "type_identifier":
		p.name(p.text(n), refs)
	}
	for i := uint(0); i < n.ChildCount(); i++ {
		p.walk(n.Child(i), refs)
	}
}

// name records a name of the package, or of one imported with a dot.
func (p *parser) name(name string, refs *lang.RefSet) {
	refs.Add(p.pkg, name)
	for _, ip := range p.dots {
		refs.Add(ip, name)
	}
}

// operands records the x of each x.name, once the declaration is walked. A
// package never stands without a name after it, and a variable does where it is
// declared: an x also seen alone may be a variable.
func (p *parser) operands(refs *lang.RefSet) {
	for i := range p.uses {
		p.uses[i].variable = !p.uses[i].isType && refs.Has(p.pkg, p.uses[i].x)
	}
	for _, u := range p.uses {
		refs.Add(p.file, u.x) // an import, even one that lost this name
		if !u.isType {
			p.name(u.x, refs)
		}
	}
}

// TestCommands returns `go test` invocations that run exactly these tests.
// -run applies to every package of an invocation, so packages share one
// only when they have the same test names selected; go then builds and runs
// them in parallel.
func (Adapter) TestCommands(_ string, tests []lang.Test, _ bool, opts lang.Options) [][]string {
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
		if opts.Verbose {
			cmd = append(cmd, "-v")
		}
		cmd = append(cmd, "-run", pattern)
		cmds = append(cmds, slices.Concat(cmd, byPattern[pattern], opts.Args))
	}
	return cmds
}
