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
	Module   string   `json:"-"` // on a line of its own, before the rest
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
	return m.Module + "\n" + string(out)
}

// modulePath reads the module path alone: Parse runs for each file, and the
// rest is long in a large workspace.
func modulePath(metaText string) string {
	module, _, _ := strings.Cut(metaText, "\n")
	return module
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
	// Many modules replace the same ones.
	slices.Sort(m.Patched)
	m.Patched = slices.Compact(m.Patched)
}

func parseMeta(s string) meta {
	_, rest, _ := strings.Cut(s, "\n")
	m := meta{Module: modulePath(s)}
	json.Unmarshal([]byte(rest), &m)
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
	paths := map[string]bool{} // of all the modules
	for i, p := range projects {
		metas[i] = parseMeta(p.Meta)
		paths[metas[i].Module] = true
	}
	folders := make([]map[string]bool, len(projects))
	// What each module imports, true outside its tests: the path of the module
	// that holds it, or the whole import when modules nest, since which one
	// holds it then depends on what the tested module builds.
	imports, nested := make([]map[string]bool, len(projects)), make([]map[string]bool, len(projects))
	for i, p := range projects {
		folders[i], imports[i], nested[i] = map[string]bool{}, map[string]bool{}, map[string]bool{}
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
				module := owner(ip, paths)
				if module == "" {
					continue
				}
				into, key := imports[i], module
				if owner(path.Dir(module), paths) != "" {
					into, key = nested[i], ip
				}
				into[key] = into[key] || !l.test
			}
		}
	}
	built := make([]map[string]bool, len(projects)) // the paths of the modules that each one builds
	for i := range projects {
		built[i] = map[string]bool{metas[i].Module: true}
		for j, p := range projects {
			if folders[i][p.Root] {
				built[i][metas[j].Module] = true
			}
		}
	}
	return lang.Follow(len(projects), func(root, a, b int) bool {
		if !folders[root][projects[b].Root] {
			return false
		}
		module := metas[b].Module
		outsideTests, imported := imports[a][module]
		for ip, outside := range nested[a] {
			if owner(ip, built[root]) == module {
				imported, outsideTests = true, outsideTests || outside
			}
		}
		// The test files of a module are only built by its own tests.
		return imported && (outsideTests || a == root)
	})
}

// owner returns the path of the module that holds a package, among some: the
// longest one that starts its import path.
func owner(ip string, modules map[string]bool) string {
	for ; ip != "."; ip = path.Dir(ip) {
		if modules[ip] {
			return ip
		}
	}
	return ""
}

// Rules: no module outside the folder of a go.work is built with it.
func (Adapter) Rules(p string) (string, bool, bool) {
	b := path.Base(p)
	work := b == "go.work" || b == "go.work.sum"
	return path.Dir(p), work, work
}
