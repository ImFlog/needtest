// Package gitdiff reads what the selector needs from Git: the files of the
// working tree, the files changed since a base commit, and file contents at
// that commit.
package gitdiff

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type Repo struct{ Root string }

// Change is one changed path. Status is A, M or D; renames are reported as
// a deletion plus an addition.
type Change struct {
	Status string
	Path   string
}

// Open finds the repository that contains dir.
func Open(dir string) (*Repo, error) {
	out, err := run(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	return &Repo{Root: strings.TrimSpace(string(out))}, nil
}

func run(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", append([]string{"-c", "core.quotepath=off"}, args...)...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func lines(b []byte) []string {
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

// MergeBase returns the commit the current branch forked from rev.
func (r *Repo) MergeBase(rev string) (string, error) {
	out, err := run(r.Root, "merge-base", rev, "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// Files lists the files of the working tree, tracked or new, that Git does
// not ignore.
func (r *Repo) Files() ([]string, error) {
	out, err := run(r.Root, "ls-files", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range lines(out) {
		if st, err := os.Stat(filepath.Join(r.Root, f)); err == nil && st.Mode().IsRegular() {
			files = append(files, f)
		}
	}
	return files, nil
}

// Changed lists the differences between commit base and the working tree,
// uncommitted and untracked files included.
func (r *Repo) Changed(base string) ([]Change, error) {
	out, err := run(r.Root, "diff", "--name-status", "--no-renames", base)
	if err != nil {
		return nil, err
	}
	var changes []Change
	for _, l := range lines(out) {
		status, p, ok := strings.Cut(l, "\t")
		if !ok {
			continue
		}
		if status != "A" && status != "D" {
			status = "M"
		}
		changes = append(changes, Change{status, p})
	}
	out, err = run(r.Root, "ls-files", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	for _, p := range lines(out) {
		changes = append(changes, Change{"A", p})
	}
	return changes, nil
}

// Show returns the content of path at commit rev.
func (r *Repo) Show(rev, path string) ([]byte, error) {
	return run(r.Root, "show", rev+":"+path)
}

// Read returns the content of path in the working tree.
func (r *Repo) Read(path string) ([]byte, error) {
	return os.ReadFile(filepath.Join(r.Root, path))
}
