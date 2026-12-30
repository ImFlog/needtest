package python

import (
	"bufio"
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ImFlog/needtest/internal/lang"
)

// recorder runs in the Python of the project: it needs nothing but pytest.
//
//go:embed recorder/*.py
var recorder embed.FS

// Collect runs the tests once, in one pytest, and records the functions that
// each runs. jobs is not used: the tests of a project may share a port or a
// database.
func (Adapter) Collect(root, _ string, tests []lang.Test, _ int, progress func(done int)) (*lang.Recording, error) {
	if err := canRecord(root); err != nil {
		return nil, err
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	if root, err = filepath.Abs(root); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "needtest-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	code := filepath.Join(tmp, "recorder")
	if err := os.CopyFS(tmp, recorder); err != nil {
		return nil, err
	}

	index := map[lang.Test]int{}
	args := []string{"-m", "pytest", "-q", "-p", "needtest_pytest", "--continue-on-collection-errors"}
	var asked [][2]string
	for i, t := range tests {
		index[t] = i
		asked = append(asked, [2]string{t.File, t.Name})
		if i == 0 || tests[i-1].File != t.File {
			args = append(args, t.File)
		}
	}
	list, out := filepath.Join(tmp, "tests.json"), filepath.Join(tmp, "out.json")
	data, err := json.Marshal(asked)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(list, data, 0o644); err != nil {
		return nil, err
	}

	read, write, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer read.Close()
	var log bytes.Buffer
	cmd := exec.Command("python3", args...)
	cmd.Dir = root
	cmd.Stdout, cmd.Stderr = &log, &log
	cmd.ExtraFiles = []*os.File{write} // it gets the number 3
	pythonPath := code
	if p := os.Getenv("PYTHONPATH"); p != "" {
		pythonPath += string(os.PathListSeparator) + p
	}
	cmd.Env = append(os.Environ(), "PYTHONPATH="+pythonPath, "NEEDTEST_ROOT="+root, "NEEDTEST_TESTS="+list, "NEEDTEST_OUT="+out,
		"NEEDTEST_PROGRESS=3", "COVERAGE_FILE="+filepath.Join(tmp, "coverage")) // pytest-cov keeps the project's own
	err = cmd.Start()
	write.Close()
	if err != nil {
		return nil, err
	}
	done := map[string]bool{}
	for sc := bufio.NewScanner(read); sc.Scan(); {
		if t := sc.Text(); !done[t] { // once for all the parameters of a test
			done[t] = true
			progress(len(done))
		}
	}
	runErr := cmd.Wait()
	data, err = os.ReadFile(out)
	if err != nil {
		return nil, fmt.Errorf("pytest stopped before the end (%v):\n%s", runErr, tail(log.String(), 30))
	}
	return parseRecording(data, tests, index)
}

// parseRecording turns what the recorder wrote into a recording.
func parseRecording(data []byte, tests []lang.Test, index map[lang.Test]int) (*lang.Recording, error) {
	var res struct {
		Runs           [][2]json.RawMessage
		Known, Outside [][2]string
		Passed         [][2]string
	}
	if err := json.Unmarshal(data, &res); err != nil {
		return nil, err
	}
	rec := &lang.Recording{Tests: tests, Functions: map[string][]int{}}
	for _, f := range res.Known {
		rec.Functions[key(f)] = []int{}
	}
	for _, run := range res.Runs {
		var t [2]string
		var ran [][2]string
		if err := json.Unmarshal(run[0], &t); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(run[1], &ran); err != nil {
			return nil, err
		}
		i, ok := index[lang.Test{File: t[0], Name: t[1]}]
		if !ok {
			continue
		}
		for _, f := range ran {
			rec.Functions[key(f)] = append(rec.Functions[key(f)], i)
		}
	}
	for f := range rec.Functions {
		sort.Ints(rec.Functions[f])
	}
	for _, f := range res.Outside {
		delete(rec.Functions, key(f))
		rec.Outside = append(rec.Outside, key(f))
	}
	passed := map[int]bool{}
	for _, t := range res.Passed {
		passed[index[lang.Test{File: t[0], Name: t[1]}]] = true
	}
	for i := range tests {
		if !passed[i] {
			rec.Unknown = append(rec.Unknown, i)
		}
	}
	return rec, nil
}

// key names a function as FunctionKeys does: shop.cart.Cart.total.
func key(f [2]string) string {
	module := strings.TrimSuffix(f[0], ".py")
	if path.Base(module) == "__init__" {
		module = path.Dir(module)
	}
	return join(strings.TrimPrefix(strings.ReplaceAll(module, "/", "."), "."), f[1])
}

// canRecord tells why the Python of the project cannot record its tests.
func canRecord(root string) error {
	cmd := exec.Command("python3", "-c", "import sys; print('%d.%d' % sys.version_info[:2], hasattr(sys, 'monitoring')); import pytest")
	cmd.Dir = root
	out, err := cmd.Output()
	version, monitoring, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
	switch {
	case version == "":
		return lang.CannotRecord(fmt.Sprintf("python3 does not run: %v", err))
	case monitoring != "True":
		return lang.CannotRecord("it takes Python 3.12 or later, python3 is " + version)
	case err != nil:
		return lang.CannotRecord("python3 has no pytest: activate the environment of the project")
	}
	return nil
}

func tail(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.Join(lines[max(len(lines)-n, 0):], "\n")
}

// FunctionKeys returns the name a function or a method is recorded under. A
// class has none: its methods have.
func (Adapter) FunctionKeys(s *lang.Symbol) []string {
	if !s.Function {
		return nil
	}
	name := s.Name[strings.LastIndex(s.Name, ".")+1:]
	for _, r := range s.Provides {
		if r.Name == name && r.Scope != lang.AnyMethod {
			return []string{join(unmark(r.Scope), r.Name)}
		}
	}
	return nil
}
