// Package rust is the Rust language adapter.
//
// Every item is read as a flat list of tokens rather than as a typed tree:
// the arguments of a macro (assert_eq!, format!, json!) are only tokens to
// tree-sitter, and most of a test's code sits there. One scanner then finds
// the paths of ordinary code and of macros alike.
package rust

import (
	"cmp"
	"encoding/json"
	"errors"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
	sitter "github.com/tree-sitter/go-tree-sitter"
	tsrust "github.com/tree-sitter/tree-sitter-rust/bindings/go"

	"github.com/ImFlog/needtest/internal/lang"
)

const (
	macroScope = "!"     // macros are looked up by name alone, whatever their module
	binScope   = "{bin}" // the binaries of the package, by name
	anyBin     = "*"
)

type Adapter struct{}

func (Adapter) Name() string      { return "rust" }
func (Adapter) Markers() []string { return []string{"Cargo.toml"} }
func (Adapter) IsSource(p string) bool {
	return strings.HasSuffix(p, ".rs")
}

func (Adapter) IsProjectWide(p string) bool {
	switch path.Base(p) {
	case "Cargo.toml", "Cargo.lock", "build.rs", "rust-toolchain.toml", "rust-toolchain":
		return true
	case "config.toml", "config":
		return path.Base(path.Dir(p)) == ".cargo"
	}
	return false
}

// IsTestCode knows the usual name of a #[cfg(test)] module, not the attribute.
func (Adapter) IsTestCode(p, symbol string) bool {
	return strings.HasPrefix(p, "tests/") || strings.HasPrefix(symbol, "tests::") || strings.Contains(symbol, "::tests::")
}

// Rules: a workspace has one lock file, and its manifest holds the versions
// that its members inherit.
func (Adapter) Rules(p string) (string, bool, bool) {
	dir := path.Dir(p)
	if path.Base(dir) == ".cargo" {
		dir = path.Dir(dir)
	}
	return dir, false, path.Base(p) != "build.rs"
}

func (Adapter) Uses(projects []lang.Project) [][]int {
	metas := make([]meta, len(projects))
	for i, p := range projects {
		metas[i] = parseMeta(p.Meta)
	}
	return lang.Follow(len(projects), func(_, a, b int) bool { return slices.Contains(metas[a].Deps, metas[b].Crate) })
}

// meta is what the manifest says about the targets of the package.
type meta struct {
	Lib     string            // crate name of the library, "" without one
	LibPath string            // its root file
	Crate   string            // the package's name as an identifier
	Package string            // the package's name as written
	Version string            // of the package, "" when its workspace gives it
	Bins    map[string]string // root file -> binary name, for main.rs and the [[bin]] entries
	Tests   map[string]string // root file -> test target name, for the [[test]] entries
	Gated   map[string]bool   // the cargo flags of the targets with required-features
	Off     map[string]bool   // the cargo flags of the test targets with test = false
	BinMods bool              // the main binary declares modules of its own, next to a library
	Deps    []string          // the crates it uses that may be in this repository, by package name
	Names   map[string]string // the name its code gives to each of Deps -> the crate name of the library
	Mods    map[string]module // the files that the path alone puts in the wrong crate

	Workspaces []workspace // those declared in its folder or above, nearest first
	Nextest    bool        // its folder chooses nextest, which counts when it is in no workspace
	ProcMacro  bool        // the library is a procedural macro
	Doctests   bool        // a plain `cargo test` runs its documentation tests
}

// workspace is a manifest with a [workspace] table.
type workspace struct {
	Dir     string `toml:"-"` // relative to the package's folder
	Members []string
	Exclude []string
	Package struct{ Version string } // what its members may inherit
	Nextest bool                     `toml:"-"` // its folder chooses nextest

	Dependencies map[string]any `json:"-"` // out of the JSON, which every Parse decodes
}

// choosesNextest reports whether a folder has the configuration of nextest.
func choosesNextest(read func(string) ([]byte, error), dir string) bool {
	_, err := read(path.Join(dir, ".config/nextest.toml"))
	return err == nil
}

// dependencies are the tables of a manifest that name other crates.
type dependencies struct {
	Dependencies      map[string]any
	DevDependencies   map[string]any `toml:"dev-dependencies"`
	BuildDependencies map[string]any `toml:"build-dependencies"`
}

// dependency is one entry of these tables.
type dependency struct {
	key, pkg string
	dir      string // from `path`, relative to the package's folder, "" without one
	renamed  bool   // by `package`: the code then calls it by its key
}

// local returns the crates that come from a folder, or from the workspace,
// which may take them from one.
func (d dependencies) local(workspaces []workspace) []dependency {
	var out []dependency
	for _, table := range []map[string]any{d.Dependencies, d.DevDependencies, d.BuildDependencies} {
		for key, v := range table {
			t, _ := v.(map[string]any)
			if t["path"] == nil && t["workspace"] == nil {
				continue
			}
			dep := dependency{key: key, pkg: key}
			from := "."
			if t["workspace"] != nil {
				t, from = inherited(workspaces, key)
			}
			if p, ok := t["path"].(string); ok {
				dep.dir = path.Join(from, p)
			}
			if pkg, ok := t["package"].(string); ok {
				dep.pkg, dep.renamed = pkg, true
			}
			out = append(out, dep)
		}
	}
	return out
}

// inherited returns the entry of [workspace.dependencies] for a key, in the
// nearest workspace that has it, and the folder its path starts from.
func inherited(workspaces []workspace, key string) (map[string]any, string) {
	for _, w := range workspaces {
		if v, ok := w.Dependencies[key]; ok {
			entry, _ := v.(map[string]any)
			return entry, w.Dir
		}
	}
	return nil, ""
}

// libraryName returns the [lib] name of the manifest in dir, "" when none can
// be read.
func libraryName(read func(string) ([]byte, error), dir string) string {
	data, _ := read(path.Join(dir, "Cargo.toml"))
	var manifest struct{ Lib struct{ Name string } }
	toml.Unmarshal(data, &manifest) // a broken manifest leaves the defaults
	return manifest.Lib.Name
}

// depend records the name the code gives to each local dependency of the
// tables, and returns their packages.
func (m *meta) depend(read func(string) ([]byte, error), d dependencies) []string {
	var packages []string
	for _, dep := range d.local(m.Workspaces) {
		lib := dep.pkg
		if dep.dir != "" {
			lib = cmp.Or(libraryName(read, dep.dir), dep.pkg)
		}
		name := lib
		if dep.renamed {
			name = dep.key
		}
		m.Names[ident(name)] = ident(lib)
		packages = append(packages, ident(dep.pkg))
	}
	slices.Sort(packages)
	return slices.Compact(packages)
}

// module is the place of a file in the crate that holds it.
type module struct{ Root, Path string }

var modDecl = regexp.MustCompile(`(?m)^\s*(pub(\([^)]*\))?\s+)?mod\s+\w+\s*;`)

func ident(name string) string { return strings.ReplaceAll(name, "-", "_") }

// Meta reads the targets from Cargo.toml, and the workspaces from there up.
func (Adapter) Meta(read func(string) ([]byte, error)) string {
	type target struct {
		Name, Path       string
		ProcMacro        bool     `toml:"proc-macro"`
		CrateType        []string `toml:"crate-type"`
		OldProcMacro     bool     `toml:"proc_macro"` // cargo reads both until the 2024 edition
		OldCrateType     []string `toml:"crate_type"`
		RequiredFeatures []string `toml:"required-features"`
		Test, Doctest    *bool
	}
	var manifest struct {
		Package struct {
			Name      string
			Autotests *bool
			Workspace string
			Version   any // a string, or a table that takes the workspace's
		}
		Lib    *target
		Bin    []target
		Test   []target
		Target map[string]dependencies
		dependencies
	}
	data, _ := read("Cargo.toml")
	toml.Unmarshal(data, &manifest) // a broken manifest leaves the defaults
	if manifest.Package.Name == "" {
		return lang.NotAProject
	}
	m := meta{Crate: ident(manifest.Package.Name), Package: manifest.Package.Name, Bins: map[string]string{}, Tests: map[string]string{},
		Gated: map[string]bool{}, Off: map[string]bool{}, Names: map[string]string{}}
	m.Mods = map[string]module{}
	switch v := manifest.Package.Version.(type) {
	case nil:
		m.Version = "0.0.0" // what cargo takes
	case string:
		m.Version = v
	}
	m.Workspaces = workspaces(read, manifest.Package.Workspace)
	m.Nextest = choosesNextest(read, ".")
	m.Deps = m.depend(read, manifest.dependencies)
	for _, d := range manifest.Target {
		m.Deps = append(m.Deps, m.depend(read, d)...)
	}
	libPath := "src/lib.rs"
	if manifest.Lib != nil && manifest.Lib.Path != "" {
		libPath = path.Clean(manifest.Lib.Path)
	}
	if _, err := read(libPath); err == nil {
		lib := target{}
		if manifest.Lib != nil {
			lib = *manifest.Lib
		}
		m.Lib, m.LibPath = m.Crate, libPath
		if lib.Name != "" {
			m.Lib = ident(lib.Name)
		}
		types := slices.Concat(lib.CrateType, lib.OldCrateType)
		m.ProcMacro = lib.ProcMacro || lib.OldProcMacro || slices.Contains(types, "proc-macro")
		// cargo only tests the documentation of a library that Rust code can link to.
		linkable := m.ProcMacro || len(types) == 0 || slices.Contains(types, "lib") || slices.Contains(types, "rlib")
		m.Doctests = linkable && (lib.Doctest == nil || *lib.Doctest)
	}
	mainRs, err := read("src/main.rs")
	if err == nil {
		m.Bins["src/main.rs"] = manifest.Package.Name
	}
	for _, b := range manifest.Bin {
		if len(b.RequiredFeatures) > 0 {
			m.Gated["--bin "+b.Name] = true
		}
		if b.Path != "" {
			m.Bins[path.Clean(b.Path)] = b.Name
		}
	}
	for _, t := range manifest.Test {
		if len(t.RequiredFeatures) > 0 {
			m.Gated["--test "+t.Name] = true
		}
		if t.Test != nil && !*t.Test {
			m.Off["--test "+t.Name] = true
		}
		if t.Path != "" {
			m.Tests[path.Clean(t.Path)] = t.Name
		}
	}
	m.BinMods = m.Lib != "" && modDecl.Match(mainRs)
	auto := manifest.Package.Autotests == nil || *manifest.Package.Autotests
	roots := map[string]bool{m.LibPath: m.Lib != ""}
	for root := range m.Bins {
		roots[root] = true
	}
	for root := range m.Tests {
		roots[root] = true
	}
	placed := map[string]module{}
	for root := range roots {
		place(placed, root, auto && !strings.HasPrefix(root, "src/"), read)
	}
	for rel, mod := range placed {
		if mod.Root != "" && m.scope(rel) != m.scope(mod.Root)+"::"+mod.Path {
			m.Mods[rel] = mod
		}
	}
	out, _ := json.Marshal(m)
	return string(out)
}

// workspaces reads the manifests from the package's folder up, to the root of
// the repository, above which read refuses to go. named, the folder that
// package.workspace gives, is the only one read when set.
func workspaces(read func(string) ([]byte, error), named string) []workspace {
	var out []workspace
	// visit keeps the workspace of a folder, and reports whether read let it in.
	visit := func(dir string) bool {
		data, err := read(path.Join(dir, "Cargo.toml"))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false
		}
		var manifest struct{ Workspace *workspace }
		toml.Unmarshal(data, &manifest) // a broken manifest leaves the defaults
		if w := manifest.Workspace; w != nil {
			w.Dir, w.Nextest = dir, choosesNextest(read, dir)
			out = append(out, *w)
		}
		return true
	}
	if named != "" {
		visit(path.Clean(named))
		return out
	}
	for dir := "."; visit(dir); dir = path.Join(dir, "..") {
	}
	return out
}

// workspace returns the folder of the workspace of the package in the folder
// root, which is root itself when it is in none, and what that folder says.
func (m meta) workspace(root string) (dir string, w workspace) {
	for _, w := range m.Workspaces {
		at := path.Join(root, w.Dir)
		if w.Dir == "." || !w.excludes(at, root) {
			return at, w
		}
	}
	return root, workspace{Nextest: m.Nextest}
}

// excludes reports whether the workspace of the folder dir leaves out the
// package of the folder root. As in cargo, members wins over exclude, and a
// glob counts in neither.
func (w workspace) excludes(dir, root string) bool {
	holds := func(paths []string) bool {
		return slices.ContainsFunc(paths, func(p string) bool {
			p = path.Join(dir, p)
			return p == "." || p == root || strings.HasPrefix(root, p+"/")
		})
	}
	return holds(w.Exclude) && !holds(w.Members)
}

// place follows the `mod x;` of a crate from its root, and notes where each
// file is; a file that several crates hold gets no place. autotests says that a
// file of tests/ is a crate of its own as well.
func place(placed map[string]module, root string, autotests bool, read func(string) ([]byte, error)) {
	type file struct{ rel, inner string }
	seen := map[string]bool{root: true}
	for queue := []file{{root, ""}}; len(queue) > 0; queue = queue[1:] {
		f := queue[0]
		src, err := read(f.rel)
		if err != nil {
			continue
		}
		dir := path.Dir(f.rel)
		if f.rel != root && path.Base(f.rel) != "mod.rs" {
			dir = strings.TrimSuffix(f.rel, ".rs")
		}
		for _, d := range modFiles.FindAllSubmatch(src, -1) {
			name := string(d[2])
			at := []string{path.Join(dir, name+".rs"), path.Join(dir, name, "mod.rs")}
			if len(d[1]) > 0 {
				at = []string{path.Join(path.Dir(f.rel), string(d[1]))}
			}
			for _, rel := range at {
				if _, err := read(rel); err != nil || seen[rel] {
					continue
				}
				seen[rel] = true
				inner := strings.TrimPrefix(f.inner+"::"+name, "::")
				queue = append(queue, file{rel, inner})
				if _, shared := placed[rel]; shared || autotests && path.Dir(rel) == "tests" {
					placed[rel] = module{}
				} else {
					placed[rel] = module{root, inner}
				}
			}
		}
	}
}

var modFiles = regexp.MustCompile(`(?m)^[ \t]*(?:#\[path\s*=\s*"([^"]+)"\]\s*)?(?:#\[[^\]]*\]\s*)*(?:pub(?:\([^)]*\))?\s+)?mod\s+(\w+)\s*;`)

func parseMeta(s string) meta {
	var m meta
	json.Unmarshal([]byte(s), &m)
	return m
}

// root is the scope of the crate the files of src/ belong to.
func (m meta) root() string {
	if m.Lib != "" {
		return m.Lib
	}
	return m.Crate
}

// scope names the module a file holds. It comes from the file's path alone;
// a `mod x;` that puts the file elsewhere becomes an alias (see modFile).
func (m meta) scope(rel string) string {
	if mod, ok := m.Mods[rel]; ok {
		return m.scope(mod.Root) + "::" + mod.Path
	}
	if rel == m.LibPath {
		return m.Lib
	}
	if name, ok := m.Bins[rel]; ok {
		if m.Lib == "" && rel == "src/main.rs" {
			return m.Crate
		}
		return "bin/" + name
	}
	p := strings.TrimSuffix(rel, ".rs")
	p = strings.TrimSuffix(strings.TrimSuffix(p, "/mod"), "/main")
	if rest, ok := strings.CutPrefix(p, "src/bin/"); ok {
		return "bin/" + strings.ReplaceAll(rest, "/", "::")
	}
	if rest, ok := strings.CutPrefix(p, "src/"); ok {
		return m.root() + "::" + strings.ReplaceAll(rest, "/", "::")
	}
	return strings.ReplaceAll(p, "/", "::")
}

// crates lists what `crate` can mean in a module of the given scope. A file
// under tests/<dir>/ belongs to tests/<dir>/main.rs or to the tests that
// include it: both are kept.
func (m meta) crates(rel, scope string) []string {
	if mod, ok := m.Mods[rel]; ok {
		return []string{m.scope(mod.Root)}
	}
	if strings.HasPrefix(rel, "src/") && !strings.HasPrefix(scope, "bin/") {
		return []string{m.root()}
	}
	segs := strings.Split(scope, "::")
	if strings.HasPrefix(scope, "bin/") {
		return segs[:1]
	}
	if len(segs) > 2 || path.Base(rel) == "mod.rs" {
		return []string{segs[0], segs[0] + "::" + segs[1]}
	}
	return []string{scope}
}

// crateScope returns the scope of the crate that a path starting with name can
// reach, "" when it names none.
func (m meta) crateScope(name string) string {
	if name == m.Lib {
		return name
	}
	return m.Names[name]
}

// isRoot reports whether the modules a file declares sit next to it, rather
// than in a folder of its name.
func (m meta) isRoot(rel string) bool {
	if _, ok := m.Mods[rel]; ok && path.Base(rel) != "mod.rs" {
		return false
	}
	if rel == m.LibPath || m.Bins[rel] != "" || path.Base(rel) == "mod.rs" || path.Base(rel) == "main.rs" {
		return true
	}
	dir := path.Dir(rel)
	return dir == "tests" || dir == "src/bin" || dir == "examples" || dir == "benches"
}

// token is one leaf of the syntax tree.
type token struct {
	kind string
	text string
	attr bool // inside an attribute
}

type parser struct {
	src    []byte
	rel    string
	meta   meta
	crates []string
	out    *lang.File
	links  *links
}

func (p *parser) text(n *sitter.Node) string {
	if n == nil {
		return ""
	}
	return n.Utf8Text(p.src)
}

func isDoc(n *sitter.Node) bool {
	return n.ChildByFieldName("doc") != nil
}

// tokens appends the leaves under n, comments excluded. Doc comments stay
// when docs is set: they are data to a derive macro such as clap's.
func (p *parser) tokens(n *sitter.Node, docs, attr bool, out *[]token) {
	kind := n.Kind()
	switch kind {
	case "line_comment", "block_comment":
		if docs && isDoc(n) {
			*out = append(*out, token{"doc", p.text(n), true})
		}
		return
	case "attribute_item", "inner_attribute_item":
		attr = true
	case "string_literal", "raw_string_literal", "char_literal", "lifetime":
		*out = append(*out, token{kind, p.text(n), attr})
		return
	}
	if n.ChildCount() == 0 {
		*out = append(*out, token{kind, p.text(n), attr})
		return
	}
	for i := uint(0); i < n.ChildCount(); i++ {
		p.tokens(n.Child(i), docs, attr, out)
	}
}

func hashTokens(toks []token) string {
	var b strings.Builder
	for _, t := range toks {
		b.WriteString(t.text)
		b.WriteByte(0)
	}
	return lang.HashString(b.String())
}

// literals returns the strings among the tokens, #[doc = ...] left out: a
// README shown as documentation is read by no test function.
func literals(toks []token) []string {
	var out []string
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t.attr && t.text == "doc" && i+1 < len(toks) && toks[i+1].text == "=" {
			for i < len(toks) && toks[i].attr && toks[i].text != "]" {
				i++
			}
			continue
		}
		if t.kind == "string_literal" || t.kind == "raw_string_literal" {
			s := strings.TrimLeft(t.text, "bcr#")
			out = append(out, strings.Trim(strings.TrimRight(s, "#"), `"`))
		}
	}
	return out
}

// quietDerives never read the doc comments of the item they are put on.
var quietDerives = map[string]bool{
	"derive": true, "Debug": true, "Clone": true, "Copy": true, "PartialEq": true, "Eq": true, "PartialOrd": true,
	"Ord": true, "Hash": true, "Default": true, "Serialize": true, "Deserialize": true, "serde": true, "std": true, "fmt": true,
}

// testAttribute tells whether an attribute makes a function a test, and whether
// it can make several of it: rstest calls them name::case_1.
func testAttribute(name string) (test, many bool) {
	switch name {
	case "test", "gtest", "proptest", "quickcheck":
		return true, false
	case "rstest", "test_case", "test_matrix", "apply", "parameterized":
		return true, true
	}
	return false, false
}

// testMacros are the macros of other crates that write tests without a #[test]
// at the place they are called.
var testMacros = map[string]bool{"proptest": true, "quickcheck": true, "rusty_fork_test": true, "speculate": true, "test_suite": true}

// writesTests reports whether some tokens, of a macro or of a call to one,
// hold a test attribute.
func writesTests(toks []token) bool {
	for i := 0; i+2 < len(toks); i++ {
		if toks[i].text != "#" || toks[i+1].text != "[" {
			continue
		}
		last := ""
		for _, t := range toks[i+2:] {
			if t.kind != "identifier" && t.text != "::" {
				break
			}
			last = t.text
		}
		if test, _ := testAttribute(last); test {
			return true
		}
	}
	return false
}

// attrInfo is what the attributes put before an item say.
type attrInfo struct {
	nodes  []*sitter.Node
	isTest bool
	many   bool // one test for each case, named after the function
	ignore bool
	docs   bool   // a derive that may read the doc comments
	path   string // #[path = "..."]
}

func (p *parser) attributes(nodes []*sitter.Node) attrInfo {
	info := attrInfo{nodes: nodes}
	for _, n := range nodes {
		if n.Kind() != "attribute_item" {
			continue
		}
		var toks []token
		p.tokens(n, false, true, &toks)
		var name []string // the path of the attribute
		for _, t := range toks[min(2, len(toks)):] {
			if t.kind != "identifier" && t.text != "::" {
				break
			}
			name = append(name, t.text)
		}
		full := strings.Join(name, "")
		if test, many := testAttribute(lastSegment(full)); test {
			info.isTest, info.many = true, info.many || many
		}
		switch {
		case full == "ignore":
			info.ignore = true
		case full == "path":
			info.path = strings.Trim(toks[len(toks)-2].text, `"`)
		case full == "derive":
			for _, t := range toks {
				if t.kind == "identifier" && !quietDerives[t.text] {
					info.docs = true
				}
			}
		}
	}
	return info
}

func (Adapter) Parse(rel, metaJSON string, src []byte) (*lang.File, error) {
	ts := sitter.NewParser()
	defer ts.Close()
	if err := ts.SetLanguage(sitter.NewLanguage(tsrust.Language())); err != nil {
		return nil, err
	}
	tree := ts.Parse(src, nil)
	defer tree.Close()

	m := parseMeta(metaJSON)
	scope := m.scope(rel)
	p := &parser{src: src, rel: rel, meta: m, crates: m.crates(rel, scope), out: &lang.File{},
		links: &links{aliases: map[string][]string{}, globs: map[string][]string{}, impls: map[int]implOf{},
			signatures: map[int][]lang.Ref{}, macros: map[int]bool{}, testMacros: map[string]bool{}, calls: map[int]bool{}}}
	p.out.Links = p.links
	rest := p.module(tree.RootNode(), scope, "")
	p.out.RestHash, p.out.RestStrings = hashTokens(rest), literals(rest)
	return p.out, nil
}

// module reads the items of a file or of an inline module, and returns the
// tokens that belong to no item. prefix is the path of the module in its file.
func (p *parser) module(body *sitter.Node, scope, prefix string) []token {
	var rest []token
	var pending []*sitter.Node // attributes and doc comments of the next item
	for i := uint(0); i < body.NamedChildCount(); i++ {
		n := body.NamedChild(i)
		switch n.Kind() {
		case "attribute_item":
			pending = append(pending, n)
			continue
		case "line_comment", "block_comment":
			if isDoc(n) {
				pending = append(pending, n)
			}
			continue
		}
		attrs := p.attributes(pending)
		pending = nil
		if !p.item(n, attrs, scope, prefix) {
			p.tokens(n, false, false, &rest)
		}
	}
	return rest
}

// item records one item as symbols; false when it is none.
func (p *parser) item(n *sitter.Node, attrs attrInfo, scope, prefix string) bool {
	name := p.text(n.ChildByFieldName("name"))
	var toks []token
	for _, a := range attrs.nodes {
		p.tokens(a, attrs.docs, true, &toks)
	}
	head := len(toks) // the tokens of the attributes

	switch n.Kind() {
	case "empty_statement", ";":
		return true

	case "use_declaration":
		return p.use(n.ChildByFieldName("argument"), nil, scope, prefix)

	case "extern_crate_declaration": // pub extern crate shop_cart as cart
		if alias := p.text(n.ChildByFieldName("alias")); alias != "" {
			p.links.aliases[scope+"::"+alias] = append(p.links.aliases[scope+"::"+alias], cmp.Or(p.meta.crateScope(name), name))
		}
		return true

	case "type_item":
		// Alias::new is the method of the type it stands for.
		for _, r := range p.resolve(p.pathOf(n.ChildByFieldName("type")), scope, "", generics(p, n)) {
			p.links.aliases[scope+"::"+name] = append(p.links.aliases[scope+"::"+name], join(r))
		}
		p.tokens(n, attrs.docs, false, &toks)
		sym := p.symbol(prefix+name, toks, scope, "", generics(p, n))
		sym.Provides = []lang.Ref{{Scope: scope, Name: name}}
		p.out.Symbols = append(p.out.Symbols, sym)
		return true

	case "function_item", "struct_item", "enum_item", "union_item", "trait_item", "const_item", "static_item":
		p.tokens(n, attrs.docs, false, &toks)
		p.localUses(n, scope)
		self := ""
		if n.Kind() != "function_item" {
			self = scope + "::" + name
		}
		sym := p.symbol(prefix+name, toks, scope, self, generics(p, n))
		sym.Provides = []lang.Ref{{Scope: scope, Name: name}}
		if n.Kind() == "function_item" {
			p.links.signatures[len(p.out.Symbols)] = p.signature(n, scope, "", generics(p, n))
			sym.Function = !isConst(p, n)
			sym.IsTest = attrs.isTest && !attrs.ignore && p.meta.isTestTarget(p.rel)
			if attrs.many {
				sym.Tests = prefix + name + "*"
			}
			if bin := p.binary(scope); name == "main" && bin != "" {
				sym.Provides = append(sym.Provides, lang.Ref{Scope: binScope, Name: bin}, lang.Ref{Scope: binScope, Name: anyBin})
			}
		}
		if n.Kind() == "trait_item" { // its default methods
			for _, m := range methodNames(toks) {
				sym.Provides = append(sym.Provides, lang.Ref{Scope: lang.AnyMethod, Name: m}, lang.Ref{Scope: scope + "::" + name, Name: m})
			}
		}
		p.out.Symbols = append(p.out.Symbols, sym)
		return true

	case "macro_definition":
		p.tokens(n, false, false, &toks)
		sym := p.symbol(prefix+name+"!", toks, scope, "", nil)
		sym.Provides = []lang.Ref{{Scope: macroScope, Name: name}}
		p.links.macros[len(p.out.Symbols)] = true
		if writesTests(toks) {
			p.links.testMacros[name] = true
		}
		p.out.Symbols = append(p.out.Symbols, sym)
		return true

	case "macro_invocation", "expression_statement":
		// What it declares is unknown: every name in it may be an item.
		p.tokens(n, attrs.docs, false, &toks)
		sym := p.symbol("", toks, scope, "", nil)
		label := []string{}
		for _, t := range toks[head:] {
			if t.kind != "identifier" {
				continue
			}
			sym.Provides = append(sym.Provides, lang.Ref{Scope: scope, Name: t.text})
			if len(label) < 3 {
				label = append(label, t.text)
			}
		}
		sym.Name = prefix + strings.Join(label, " ")
		p.links.macros[len(p.out.Symbols)] = true
		if p.meta.isTestTarget(p.rel) {
			// Link tells whether it writes tests, once every macro is known.
			sym.Tests, sym.IsTest = prefix+"*", writesTests(toks)
			p.links.calls[len(p.out.Symbols)] = true
		}
		p.out.Symbols = append(p.out.Symbols, sym)
		return true

	case "impl_item":
		p.impl(n, attrs, scope, prefix)
		return true

	case "mod_item":
		// The declaration is a symbol its content uses, so that a new
		// attribute on it (#[cfg]) reaches what it holds.
		body := n.ChildByFieldName("body")
		inner := scope + "::" + name
		if body == nil {
			p.modFile(attrs, scope, inner, prefix, name)
		} else {
			first := len(p.out.Symbols)
			toks = append(toks, p.module(body, inner, prefix+name+"::")...)
			for i := first; i < len(p.out.Symbols); i++ {
				p.out.Symbols[i].Refs = append(p.out.Symbols[i].Refs, lang.Ref{Scope: scope, Name: name})
			}
		}
		p.out.Symbols = append(p.out.Symbols, lang.Symbol{Name: prefix + "mod " + name, Hash: hashTokens(toks), Strings: literals(toks),
			Provides: []lang.Ref{{Scope: scope, Name: name}}})
		return true
	}
	return false
}

// binary returns the name of the binary whose root module is scope.
func (p *parser) binary(scope string) string {
	if name, ok := p.meta.Bins[p.rel]; ok && scope == p.meta.scope(p.rel) {
		return name
	}
	if name, ok := strings.CutPrefix(scope, "bin/"); ok && !strings.Contains(name, "::") {
		return name
	}
	return ""
}

// modFile records the alias a `mod x;` makes when the file it names holds
// another scope: tests/a.rs sees tests/common/mod.rs as its own `common`.
func (p *parser) modFile(attrs attrInfo, scope, inner, prefix, name string) {
	dir := path.Dir(p.rel)
	file := path.Join(dir, attrs.path)
	if attrs.path == "" {
		if !p.meta.isRoot(p.rel) {
			dir = strings.TrimSuffix(p.rel, ".rs")
		}
		file = path.Join(dir, strings.ReplaceAll(prefix, "::", "/"), name+".rs")
	}
	if target := p.meta.scope(file); target != inner {
		p.links.aliases[inner] = append(p.links.aliases[inner], target)
	}
}

// impl records each method as a symbol, and the rest of the block as one more.
func (p *parser) impl(n *sitter.Node, attrs attrInfo, scope, prefix string) {
	typeName := p.pathOf(n.ChildByFieldName("type"))
	traitName := p.pathOf(n.ChildByFieldName("trait"))
	params := generics(p, n)
	of := implOf{typ: p.resolve(typeName, scope, "", params), trait: p.resolve(traitName, scope, "", params)}
	self := ""
	if len(of.typ) > 0 {
		self = join(of.typ[len(of.typ)-1])
	}
	var named []token
	for _, field := range []string{"trait", "type"} {
		if c := n.ChildByFieldName(field); c != nil {
			p.tokens(c, false, false, &named)
		}
	}
	of.named = p.symbol("", named, scope, self, params).Refs
	label := strings.Join(typeName, "::")
	if traitName != nil {
		label = "<" + label + " as " + strings.Join(traitName, "::") + ">"
	}

	var toks []token // the header, with the constants and the types
	for _, a := range attrs.nodes {
		p.tokens(a, false, true, &toks)
	}
	body := n.ChildByFieldName("body")
	for i := uint(0); i < n.ChildCount(); i++ {
		if c := n.Child(i); body == nil || c.Id() != body.Id() {
			p.tokens(c, false, false, &toks)
		}
	}
	add := func(sym lang.Symbol, method string) {
		o := of
		o.method = method
		p.links.impls[len(p.out.Symbols)] = o
		p.out.Symbols = append(p.out.Symbols, sym)
	}
	var pending []*sitter.Node
	for i := uint(0); body != nil && i < body.NamedChildCount(); i++ {
		c := body.NamedChild(i)
		switch c.Kind() {
		case "attribute_item":
			pending = append(pending, c)
			continue
		case "line_comment", "block_comment":
			continue
		}
		var item []token
		for _, a := range pending {
			p.tokens(a, false, true, &item)
		}
		pending = nil
		p.tokens(c, false, false, &item)
		if c.Kind() != "function_item" {
			toks = append(toks, item...)
			continue
		}
		p.localUses(c, scope)
		name := p.text(c.ChildByFieldName("name"))
		all := append(append([]string{}, params...), generics(p, c)...)
		sym := p.symbol(prefix+label+"::"+name, item, scope, self, all)
		sym.Refs = append(sym.Refs, of.typ...)
		p.links.signatures[len(p.out.Symbols)] = append(p.signature(c, scope, self, all), of.typ...)
		sym.Function = !isConst(p, c)
		add(sym, name)
	}
	add(p.symbol(prefix+"impl "+label, toks, scope, self, params), "")
}

// signature returns what the signature of a function names.
func (p *parser) signature(n *sitter.Node, scope, self string, params []string) []lang.Ref {
	var toks []token
	body := n.ChildByFieldName("body")
	for i := uint(0); i < n.ChildCount(); i++ {
		if c := n.Child(i); body == nil || c.Id() != body.Id() {
			p.tokens(c, false, false, &toks)
		}
	}
	return p.symbol("", toks, scope, self, params).Refs
}

// isConst reports a `const fn`, which the compiler may run itself.
func isConst(p *parser, n *sitter.Node) bool {
	for i := uint(0); i < n.NamedChildCount(); i++ {
		if c := n.NamedChild(i); c.Kind() == "function_modifiers" {
			return strings.Contains(p.text(c), "const")
		}
	}
	return false
}

// pathOf returns the path of a type, without its arguments: &x::Foo<T> is x, Foo.
func (p *parser) pathOf(n *sitter.Node) []string {
	if n == nil {
		return nil
	}
	var toks []token
	p.tokens(n, false, false, &toks)
	for i := range toks {
		if segment(toks[i]) {
			segs, _ := readPath(toks, i)
			return segs
		}
	}
	return nil
}

// generics returns the names of the type parameters of an item.
func generics(p *parser, n *sitter.Node) []string {
	list := n.ChildByFieldName("type_parameters")
	if list == nil {
		return nil
	}
	var names []string
	for i := uint(0); i < list.NamedChildCount(); i++ {
		if name := list.NamedChild(i).ChildByFieldName("name"); name != nil {
			names = append(names, p.text(name))
		}
	}
	return names
}

func methodNames(toks []token) []string {
	var names []string
	for i := 1; i < len(toks); i++ {
		if toks[i-1].text == "fn" && toks[i].kind == "identifier" {
			names = append(names, toks[i].text)
		}
	}
	return names
}

// localUses records the `use` declarations inside a function as if they
// were at the level of its module: more candidates, never fewer.
func (p *parser) localUses(n *sitter.Node, scope string) {
	if n.Kind() == "use_declaration" {
		p.useLeaves(n.ChildByFieldName("argument"), nil, scope, func(string, []string) {})
		return
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		p.localUses(n.NamedChild(i), scope)
	}
}

// use records each imported name as a symbol of its own. It returns false
// for a glob: what it brings is unknown, so it counts for the whole module.
func (p *parser) use(n *sitter.Node, base []string, scope, prefix string) bool {
	return p.useLeaves(n, base, scope, func(name string, target []string) {
		p.out.Symbols = append(p.out.Symbols, lang.Symbol{
			Name:     prefix + "use " + name,
			Hash:     lang.HashString("use " + strings.Join(target, "::")),
			Provides: []lang.Ref{{Scope: scope, Name: name}},
		})
	})
}

func (p *parser) useLeaves(n *sitter.Node, base []string, scope string, leaf func(name string, target []string)) bool {
	if n == nil {
		return true
	}
	add := func(name string, target []string) {
		if name == "" {
			return
		}
		key := scope + "::" + name
		for _, r := range p.resolve(target, scope, "", nil) {
			p.links.aliases[key] = append(p.links.aliases[key], join(r))
		}
		if len(target) == 1 {
			if at := p.meta.crateScope(target[0]); at != "" { // pub use shop_cart as cart
				p.links.aliases[key] = append(p.links.aliases[key], at)
			}
		}
		leaf(name, target)
	}
	segs := func(n *sitter.Node) []string {
		if n == nil {
			return base
		}
		return append(append([]string{}, base...), strings.Split(strings.Join(strings.Fields(p.text(n)), ""), "::")...)
	}
	switch n.Kind() {
	case "use_list":
		ok := true
		for i := uint(0); i < n.NamedChildCount(); i++ {
			ok = p.useLeaves(n.NamedChild(i), base, scope, leaf) && ok
		}
		return ok
	case "scoped_use_list":
		return p.useLeaves(n.ChildByFieldName("list"), segs(n.ChildByFieldName("path")), scope, leaf)
	case "use_as_clause":
		add(p.text(n.ChildByFieldName("alias")), segs(n.ChildByFieldName("path")))
	case "use_wildcard":
		target := segs(n.NamedChild(0))
		for _, g := range p.modules(target, scope) {
			p.links.globs[scope] = append(p.links.globs[scope], g)
		}
		return false
	case "self":
		if len(base) > 0 {
			add(base[len(base)-1], base)
		}
	case "line_comment", "block_comment":
	default:
		target := segs(n)
		add(target[len(target)-1], target)
	}
	return true
}

func segment(t token) bool {
	switch t.kind {
	case "identifier", "type_identifier", "crate", "self", "super", "shorthand_field_identifier":
		return true
	case "metavariable":
		return t.text == "$crate"
	}
	return t.text == "Self" || t.text == "$crate"
}

// readPath reads the path that starts at toks[i], and returns the index after it.
// Turbofish arguments are skipped over: they are read as paths of their own.
func readPath(toks []token, i int) ([]string, int) {
	segs := []string{toks[i].text}
	i++
	for i+1 < len(toks) && toks[i].text == "::" && (segment(toks[i+1]) || toks[i+1].kind == "field_identifier") {
		segs = append(segs, toks[i+1].text)
		i += 2
	}
	return segs, i
}

var (
	capture  = regexp.MustCompile(`\{([A-Za-z_]\w*)`)
	binEnv   = regexp.MustCompile(`CARGO_BIN_EXE_([\w-]+)`)
	pathOnly = regexp.MustCompile(`^"[A-Za-z_]\w*(::\w+)*"$`)
)

// symbol builds a symbol from its tokens: its hash and everything it names.
func (p *parser) symbol(name string, toks []token, scope, self string, params []string) lang.Symbol {
	var refs lang.RefSet
	add := func(segs []string) {
		for _, r := range p.resolve(segs, scope, self, params) {
			refs.Add(r.Scope, r.Name)
		}
	}
	at := func(i int) string {
		if i < 0 || i >= len(toks) {
			return ""
		}
		return toks[i].text
	}
	// A test that runs its own binary again names the test to run in a string.
	reruns := slices.ContainsFunc(toks, func(t token) bool { return t.text == "current_exe" })
	for i := 0; i < len(toks); {
		t := toks[i]
		switch {
		case t.kind == "string_literal" || t.kind == "raw_string_literal":
			for _, m := range capture.FindAllStringSubmatch(t.text, -1) { // format!("{NAME}")
				add(m[1:])
			}
			for _, m := range binEnv.FindAllStringSubmatch(t.text, -1) {
				refs.Add(binScope, m[1])
			}
			if t.attr && pathOnly.MatchString(t.text) { // #[serde(default = "a::b")]
				add(strings.Split(strings.Trim(t.text, `"`), "::"))
			}
			if reruns && pathOnly.MatchString(t.text) {
				segs := strings.Split(strings.Trim(t.text, `"`), "::")
				add(segs)
				add(append([]string{"crate"}, segs...))
			}
			i++
		case at(i-1) == "." && (segment(t) || t.kind == "field_identifier"):
			// Receiver type unknown: link to every method with that name.
			if at(i+1) == "(" || at(i+1) == "::" {
				refs.Add(lang.AnyMethod, t.text)
			}
			i++
		case at(i-1) == "::" && segment(t): // <T as Trait>::name, Vec::<T>::name
			refs.Add(lang.AnyMethod, t.text)
			i++
		case segment(t):
			segs, next := readPath(toks, i)
			last := segs[len(segs)-1]
			if at(next) == "!" {
				refs.Add(macroScope, last)
			}
			if strings.HasPrefix(last, "cargo_bin") { // assert_cmd: cargo_bin("name")
				refs.Add(binScope, anyBin)
			}
			add(segs)
			i = next
		default:
			i++
		}
	}
	return lang.Symbol{Name: name, Hash: hashTokens(toks), Refs: refs.List(), Strings: literals(toks)}
}

func join(r lang.Ref) string { return r.Scope + "::" + r.Name }

func parent(scope string) string {
	if i := strings.LastIndex(scope, "::"); i >= 0 {
		return scope[:i]
	}
	return scope
}

// modules turns the start of a path into the scopes it can mean.
func (p *parser) modules(segs []string, scope string) []string {
	var out []string
	for _, r := range p.resolve(segs, scope, "", nil) {
		out = append(out, join(r))
	}
	if len(segs) == 1 {
		if at := p.meta.crateScope(segs[0]); at != "" { // use shop::*
			out = append(out, at)
		}
	}
	// `super` or `crate` alone name a module but no item.
	if len(segs) > 0 && len(out) == 0 {
		out = p.bases(&segs, scope, "")
	}
	return out
}

// bases consumes the leading keywords of a path and returns the scopes the
// rest is relative to.
func (p *parser) bases(segs *[]string, scope, self string) []string {
	s := *segs
	switch s[0] {
	case "crate", "$crate":
		*segs = s[1:]
		return p.crates
	case "self", "super":
		for len(s) > 0 && (s[0] == "self" || s[0] == "super") {
			if s[0] == "super" {
				scope = parent(scope)
			}
			s = s[1:]
		}
		*segs = s
		return []string{scope}
	case "Self":
		*segs = s[1:]
		if self == "" {
			return nil
		}
		return []string{self}
	}
	return []string{scope}
}

// resolve returns what a path can name: each module and type on the way, and
// the item at its end last.
func (p *parser) resolve(segs []string, scope, self string, params []string) []lang.Ref {
	if len(segs) == 0 {
		return nil
	}
	for _, g := range params {
		if segs[0] == g { // T::name: any implementation
			if len(segs) > 1 {
				return []lang.Ref{{Scope: lang.AnyMethod, Name: segs[1]}}
			}
			return nil
		}
	}
	first := segs[0]
	bases := p.bases(&segs, scope, self)
	var refs []lang.Ref
	if at := p.meta.crateScope(first); at != "" && len(segs) > 1 { // shop::cart::total, from main.rs, tests/ or another crate
		for _, s := range segs[1:] {
			refs = append(refs, lang.Ref{Scope: at, Name: s})
			at += "::" + s
		}
	}
	for _, b := range bases {
		at := b
		for _, s := range segs {
			refs = append(refs, lang.Ref{Scope: at, Name: s})
			at += "::" + s
		}
	}
	return refs
}
