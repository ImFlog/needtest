// Package recording keeps the recordings of a repository: which tests run
// which functions, at one commit.
package recording

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ImFlog/affected/internal/gitdiff"
	"github.com/ImFlog/affected/internal/lang"
)

// File is the recordings of the projects of a repository.
type File struct {
	Commit   string    `json:"commit"`
	Projects []Project `json:"projects"`
}

type Project struct {
	Root     string `json:"root"`
	Language string `json:"language"`
	*lang.Recording
}

// Project returns the recording of a project, nil without one.
func (f *File) Project(root, language string) *lang.Recording {
	if f != nil {
		for _, p := range f.Projects {
			if p.Root == root && p.Language == language {
				return p.Recording
			}
		}
	}
	return nil
}

func Load(file string) (*File, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	f := &File{}
	if err := json.Unmarshal(data, f); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return f, nil
}

// kept is how many recordings stay: enough for the branches in progress.
const kept = 10

// dir is in the .git folder that the worktrees of a repository share.
func dir(repo *gitdiff.Repo) (string, error) {
	common, err := repo.CommonDir()
	return filepath.Join(common, "affected"), err
}

// Nearest loads the recording made the fewest commits away from HEAD, on its
// history or not. It returns nil when there is none, and that distance.
func Nearest(repo *gitdiff.Repo) (*File, int, error) {
	d, err := dir(repo)
	if err != nil {
		return nil, 0, err
	}
	files, _ := filepath.Glob(filepath.Join(d, "*.json"))
	best, distance := "", 0
	for _, file := range files {
		n, err := repo.Distance(strings.TrimSuffix(filepath.Base(file), ".json"))
		if err == nil && (best == "" || n < distance) { // an error: Git dropped the commit
			best, distance = file, n
		}
	}
	if best == "" {
		return nil, 0, nil
	}
	f, err := Load(best)
	return f, distance, err
}

// Save writes a recording to file, or next to the others when it is empty, and
// returns its path.
func (f *File) Save(repo *gitdiff.Repo, file string) (string, error) {
	data, err := json.Marshal(f)
	if err != nil {
		return "", err
	}
	if file != "" {
		return file, os.WriteFile(file, data, 0o644)
	}
	d, err := dir(repo)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(d, 0o755); err != nil {
		return "", err
	}
	file = filepath.Join(d, f.Commit+".json")
	// Written aside first: another worktree may be reading.
	tmp, err := os.CreateTemp(d, "writing-*")
	if err != nil {
		return "", err
	}
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), file)
	}
	if err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	return file, prune(d)
}

// prune removes the oldest recordings.
func prune(d string) error {
	files, err := filepath.Glob(filepath.Join(d, "*.json"))
	if err != nil || len(files) <= kept {
		return err
	}
	age := map[string]int64{}
	for _, f := range files {
		if st, err := os.Stat(f); err == nil {
			age[f] = st.ModTime().UnixNano()
		}
	}
	sort.Slice(files, func(i, j int) bool { return age[files[i]] > age[files[j]] })
	for _, f := range files[kept:] {
		if err := os.Remove(f); err != nil {
			return err
		}
	}
	return nil
}
