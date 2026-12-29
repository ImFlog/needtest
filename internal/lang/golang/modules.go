package golang

import (
	"encoding/json"
	"path"
	"regexp"
	"strings"

	"golang.org/x/mod/modfile"

	"github.com/ImFlog/needtest/internal/lang"
)

var moduleLine = regexp.MustCompile(`(?m)^module\s+(\S+)`)

// meta is what the module files say. Folders are relative to the module's own.
type meta struct {
	Module   string
	Replaced []string // the folders that go.mod takes modules from
}

func (Adapter) Meta(read func(string) ([]byte, error)) string {
	var m meta
	gomod, _ := read("go.mod")
	// modfile refuses a whole file for one directive that it does not know.
	if found := moduleLine.FindSubmatch(gomod); found != nil {
		m.Module = strings.Trim(string(found[1]), `"`)
	}
	m.Replaced = replaced(".", gomod)
	out, _ := json.Marshal(m)
	return string(out)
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
	imports := make([]map[string]bool, len(projects)) // module paths
	for i, p := range projects {
		folders[i], imports[i] = map[string]bool{}, map[string]bool{}
		for _, dir := range metas[i].Replaced {
			folders[i][path.Join(p.Root, dir)] = true
		}
		for _, f := range p.Files {
			for _, ip := range f.Links.(links).imports {
				imports[i][owner(ip, metas)] = true
			}
		}
	}
	return lang.Follow(len(projects), func(root, a, b int) bool {
		return folders[root][projects[b].Root] && imports[a][metas[b].Module]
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

func (Adapter) Rules(string) (string, bool) { return "", false }
