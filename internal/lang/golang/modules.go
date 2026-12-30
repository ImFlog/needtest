package golang

import (
	"encoding/json"
	"errors"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"

	"github.com/ImFlog/needtest/internal/lang"
)

var moduleLine = regexp.MustCompile(`(?m)^module\s+(\S+)`)

// meta is what the module files say. Folders are relative to the module's own.
type meta struct {
	Module   string
	Replaced []string // the folders that go.mod takes modules from
	Used     []string // the folders of the modules of go.work
	Patched  []string // the folders that the whole workspace takes modules from, with replace
}

func (Adapter) Meta(read func(string) ([]byte, error)) string {
	var m meta
	gomod, _ := read("go.mod")
	// modfile refuses a whole file for one directive that it does not know.
	if found := moduleLine.FindSubmatch(gomod); found != nil {
		m.Module = strings.Trim(string(found[1]), `"`)
	}
	m.Replaced = replaced(".", gomod)
	m.readWorkspace(read)
	out, _ := json.Marshal(m)
	return string(out)
}

// readWorkspace reads the nearest go.work, from the folder of the module up.
func (m *meta) readWorkspace(read func(string) ([]byte, error)) {
	dir := "."
	data, err := read("go.work")
	for errors.Is(err, fs.ErrNotExist) {
		dir = path.Join(dir, "..")
		data, err = read(path.Join(dir, "go.work"))
	}
	if err != nil {
		return
	}
	work, err := modfile.ParseWork("go.work", data, nil)
	if err != nil {
		return
	}
	m.Patched = local(dir, work.Replace)
	for _, u := range work.Use {
		if path.IsAbs(u.Path) {
			continue
		}
		used := path.Join(dir, u.Path)
		m.Used = append(m.Used, used)
		// In a workspace, the replace of one module applies to all of them.
		gomod, _ := read(path.Join(used, "go.mod"))
		m.Patched = append(m.Patched, replaced(used, gomod)...)
	}
}

func parseMeta(s string) meta {
	var m meta
	json.Unmarshal([]byte(s), &m)
	return m
}

// replaced returns the folders that the go.mod of dir takes modules from.
func replaced(dir string, gomod []byte) []string {
	f, err := modfile.Parse("go.mod", gomod, nil)
	if err != nil {
		return nil
	}
	return local(dir, f.Replace)
}

// local returns the folders that the replace directives of a file of dir name.
func local(dir string, replaces []*modfile.Replace) []string {
	var out []string
	for _, r := range replaces {
		if to := r.New.Path; modfile.IsDirectoryPath(to) && !path.IsAbs(to) {
			out = append(out, path.Join(dir, to))
		}
	}
	return out
}

// Uses links a module to those whose packages it imports, among the ones that
// the tested module takes from a folder.
func (Adapter) Uses(projects []lang.Project) [][]int {
	metas := make([]meta, len(projects))
	for i, p := range projects {
		metas[i] = parseMeta(p.Meta)
	}
	folders := make([]map[string]bool, len(projects))
	imports := make([]map[string]bool, len(projects)) // module path -> imported outside the tests
	for i, p := range projects {
		folders[i], imports[i] = map[string]bool{}, map[string]bool{}
		dirs := metas[i].Replaced
		// go refuses to build in a workspace the modules that it does not list.
		if slices.ContainsFunc(metas[i].Used, func(used string) bool { return path.Join(p.Root, used) == p.Root }) {
			dirs = slices.Concat(dirs, metas[i].Used, metas[i].Patched)
		}
		for _, dir := range dirs {
			folders[i][path.Join(p.Root, dir)] = true
		}
		for _, f := range p.Files {
			l := f.Links.(links)
			for _, ip := range l.imports {
				module := owner(ip, metas)
				imports[i][module] = imports[i][module] || !l.test
			}
		}
	}
	return lang.Follow(len(projects), func(root, a, b int) bool {
		outsideTests, imported := imports[a][metas[b].Module]
		// The test files of a module are only built by its own tests.
		return imported && (outsideTests || a == root) && folders[root][projects[b].Root]
	})
}

// owner returns the path of the module that holds a package: the longest one
// that starts its import path.
func owner(ip string, modules []meta) string {
	found := ""
	for _, m := range modules {
		if (ip == m.Module || strings.HasPrefix(ip, m.Module+"/")) && len(m.Module) > len(found) {
			found = m.Module
		}
	}
	return found
}

// Rules: no module outside the folder of a go.work is built with it.
func (Adapter) Rules(p string) (string, bool, bool) {
	b := path.Base(p)
	work := b == "go.work" || b == "go.work.sum"
	return path.Dir(p), work, work
}
