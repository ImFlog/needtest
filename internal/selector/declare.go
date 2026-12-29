package selector

import (
	"path"
	"regexp"
	"strings"

	"github.com/ImFlog/affected/internal/lang"
)

// declaration is a symbol with a string literal that names a file or a folder.
type declaration struct {
	file    string       // relative to the project root
	sym     *lang.Symbol // nil for code that belongs to no symbol
	test    bool         // it only serves the tests
	literal string
}

// declarations finds, from the path of a changed file, the code that names it
// in a string:
//
//   - A file name counts when the path written before it, if any, agrees:
//     "docs/a.md" and "a.md" name x/docs/a.md, "y/a.md" does not. The start of
//     a path is often joined at run time, so it is not checked, except for a
//     file outside the project.
//   - A folder ("testdata"), a glob ("docs/*.md") or a name with a hole
//     ("docs/{name}.md") says little alone: it must lead to the file from the
//     folder of the source file, or from one above it.
//   - One word is often no path in the code under test ("tests" can be a kind
//     of proof): there it only counts next to the source file.
//
// The paths of files, folders and globs are relative to the repository.
type declarations struct {
	root    string                   // of the project
	names   map[string][]declaration // as written: "a.md", "docs/a.md"
	files   map[string][]declaration
	folders map[string][]declaration
	globs   map[string][]declaration // of files, or of folders above one
}

var (
	// escapes turns the text of a literal, as written, into words and paths.
	escapes = strings.NewReplacer(`\\`, "/", `\n`, " ", `\t`, " ", `\r`, " ", `\"`, " ", `\`, " ")
	// hole is a part of a string only known at run time: {name}, {}, %s, ${x}.
	hole = regexp.MustCompile(`\$?\{[^{}]*\}|\$[A-Za-z_]\w*|%[-+#0]*[0-9.]*[a-zA-Z]`)
	// word is the least a glob must say.
	word = regexp.MustCompile(`[A-Za-z0-9_]{2}`)
)

func breaksWord(r rune) bool {
	return strings.ContainsRune(" \t\r\n\"'`,;:()<>|=#&", r)
}

func newDeclarations(root string) *declarations {
	return &declarations{root, map[string][]declaration{}, map[string][]declaration{}, map[string][]declaration{}, map[string][]declaration{}}
}

func (p *Project) declarations() *declarations {
	d := newDeclarations(p.Root)
	for file, f := range p.files {
		for _, s := range f.RestStrings {
			d.add(path.Join(p.Root, file), declaration{file, nil, p.adapter.IsTestCode(file, ""), s})
		}
		for i := range f.Symbols {
			sym := &f.Symbols[i]
			for _, s := range sym.Strings {
				d.add(path.Join(p.Root, file), declaration{file, sym, p.adapter.IsTestCode(file, sym.Name), s})
			}
		}
	}
	return d
}

// add records a literal of the source file from.
func (d *declarations) add(from string, by declaration) {
	text := by.literal
	if strings.Contains(text, `\`) {
		text = escapes.Replace(text)
	}
	if strings.ContainsAny(text, "{$%") {
		text = hole.ReplaceAllString(text, "*")
	}
	text = strings.TrimSpace(text)
	if len(text) < 256 {
		d.path(from, text, true, by)
	}
	// A path inside a longer text: a command line, a message.
	for _, w := range strings.FieldsFunc(text, breaksWord) {
		if w = strings.TrimRight(w, ".!?"); w != text && strings.ContainsAny(w, "./") {
			d.path(from, w, false, by)
		}
	}
}

func (d *declarations) path(from, text string, whole bool, by declaration) {
	// "{root}/docs" and "/docs", after a concatenation, are docs.
	for strings.HasPrefix(text, "*/") || strings.HasPrefix(text, "/") {
		text = strings.TrimLeft(strings.TrimPrefix(text, "*"), "/")
	}
	oneWord := !strings.Contains(text, "/")
	if text = path.Clean(text); text == "." || text == ".." {
		return
	}
	glob := strings.ContainsAny(text, "*?[")
	first, _, _ := strings.Cut(text, "/")
	if glob && !word.MatchString(text) {
		return
	}
	// "../a.md" says where it starts.
	if !glob && !strings.HasPrefix(text, "../") && (by.test || !oneWord || strings.Contains(text, ".")) {
		d.names[text] = append(d.names[text], by)
	}
	for dir := path.Dir(from); ; dir = path.Dir(dir) {
		at := path.Join(dir, text)
		switch {
		case strings.HasPrefix(at, ".."):
		case glob:
			d.globs[at] = append(d.globs[at], by)
		default:
			if oneWord && !by.test && dir != path.Dir(from) {
				break
			}
			d.files[at] = append(d.files[at], by)
			// The folder of the project is also its name, in any message.
			if whole && at != d.root && !inside(at, d.root) {
				d.folders[at] = append(d.folders[at], by)
			}
		}
		// "*.md" is about one folder, not about every folder above it.
		if dir == "." || strings.ContainsAny(first, "*?[") {
			return
		}
	}
}

// of returns the code that names the file p; own says that p belongs to the
// project. A source file must be named itself: "src" in a string says little
// about each file under it, and the references already tell who depends on it.
func (d *declarations) of(p string, own, source bool) []declaration {
	var found []declaration
	if own {
		for name := p; ; {
			found = append(found, d.names[name]...)
			_, rest, more := strings.Cut(name, "/")
			if !more {
				break
			}
			name = rest
		}
	}
	found = append(found, d.files[p]...)
	if source {
		return found
	}
	above := []string{p}
	for dir := path.Dir(p); dir != "."; dir = path.Dir(dir) {
		found = append(found, d.folders[dir]...)
		above = append(above, dir)
	}
	for glob, by := range d.globs {
		for _, at := range above {
			if ok, err := path.Match(glob, at); ok && err == nil {
				found = append(found, by...)
				break
			}
		}
	}
	return found
}

// declared marks as changed the symbols that name the changed file p.
func (pr *Project) declared(p string, own bool) {
	if pr.decls == nil {
		pr.decls = pr.declarations()
	}
	for _, by := range pr.decls.of(p, own, pr.adapter.IsSource(p)) {
		switch {
		case path.Join(pr.Root, by.file) == p:
		case pr.adapter.IsProjectWide(by.file): // conftest.py, build.rs: no reference leads to the tests
			pr.runAll(p + " changed and " + by.file + " names it")
		case by.sym == nil:
			pr.changeFile(by.file)
		default:
			pr.seeds = append(pr.seeds, *by.sym)
			pr.picked[lang.Test{File: by.file, Name: by.sym.Name}] = true
		}
	}
}
