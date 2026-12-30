package selector

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ImFlog/needtest/internal/gitdiff"
	"github.com/ImFlog/needtest/internal/lang"
	"github.com/ImFlog/needtest/internal/lang/rust"
	"github.com/ImFlog/needtest/internal/recording"
)

type repoFixture struct {
	t *testing.T
	*gitdiff.Repo
}

func newRepo(t *testing.T) repoFixture {
	t.Helper()
	dir := t.TempDir()
	r := repoFixture{t, nil}
	r.Repo = &gitdiff.Repo{Root: dir}
	r.git("init", "-q", "-b", "main")
	return r
}

func (r repoFixture) git(args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = r.Root
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// commit writes the files, commits them, and returns the commit.
func (r repoFixture) commit(files map[string]string) string {
	r.t.Helper()
	for name, content := range files {
		p := filepath.Join(r.Root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			r.t.Fatal(err)
		}
	}
	r.git("add", "-A")
	r.git("commit", "-q", "-m", "x")
	return r.git("rev-parse", "HEAD")
}

func lib(add, sub string) string {
	return "pub fn add() -> i32 { " + add + " }\npub fn sub() -> i32 { " + sub + " }\npub fn main_() { add(); sub(); }\n"
}

const threeTests = "use shop::main_;\n#[test]\nfn adds() { main_() }\n#[test]\nfn subs() { main_() }\n#[test]\nfn alone() {}\n"

func names(tests []lang.Test) string {
	var out []string
	for _, t := range tests {
		out = append(out, t.Name)
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

// The code says that adds and subs both reach add and sub, through main_; the
// recording says that adds runs add, and subs runs sub.
func TestSelectWithRecording(t *testing.T) {
	r := newRepo(t)
	first := r.commit(map[string]string{"Cargo.toml": "[package]\nname = \"shop\"\n", "src/lib.rs": lib("1", "1"), "tests/it.rs": threeTests})
	it := func(name string) lang.Test { return lang.Test{File: "tests/it.rs", Name: name} }
	record := func(commit string, unknown ...int) *recording.File {
		return &recording.File{Commit: commit, Projects: []recording.Project{{Root: ".", Language: "rust", Recording: &lang.Recording{
			Tests:     []lang.Test{it("adds"), it("subs"), it("alone")},
			Functions: map[string][]int{"shop::add": {0}, "shop::sub": {1}, "shop::main_": {0, 1}, "tests::it::adds": {0}, "tests::it::subs": {1}, "tests::it::alone": {2}},
			Unknown:   unknown,
		}}}}
	}
	check := func(what, base string, rec *recording.File, want, stale string) {
		t.Helper()
		res, err := Select(r.Repo, base, []lang.Adapter{rust.Adapter{}}, lang.Options{}, rec)
		if err != nil {
			t.Fatal(err)
		}
		if got := names(res.Projects[0].Tests); got != want {
			t.Errorf("%s: selected %q, want %q", what, got, want)
		}
		if got := names(res.Projects[0].Stale); got != stale {
			t.Errorf("%s: stale %q, want %q", what, got, stale)
		}
	}

	check("nothing changed", first, record(first), "", "")
	second := r.commit(map[string]string{"src/lib.rs": lib("2", "1")})
	check("no recording", first, nil, "adds subs", "")
	check("add changed", first, record(first), "adds", "adds")
	check("add changed before the recording", first, record(second), "adds", "")

	// A test whose recording failed follows the code.
	check("subs not recorded", first, record(first, 1), "adds subs", "adds subs")
	check("alone not recorded", first, record(first, 2), "adds", "adds alone")

	// add changed on main since the recording, sub on the branch: adds may run
	// sub by now, and the code says that it can.
	third := r.commit(map[string]string{"src/lib.rs": lib("2", "2")})
	check("an old recording", second, record(first), "adds subs", "adds subs")
	check("a fresh recording", second, record(third), "subs", "")

	// A new manifest on main makes all of the recording doubtful, and selects
	// nothing by itself on the branch.
	r.commit(map[string]string{"Cargo.toml": "[package]\nname = \"shop\"\nversion = \"0.2.0\"\n"})
	fifth := r.commit(map[string]string{"src/lib.rs": lib("2", "3")})
	check("the manifest changed since the recording", fifth+"~1", record(first), "adds subs", "adds alone subs")

	// The recording of another branch: what it does not have counts as changed.
	r.git("switch", "-q", "-c", "other", first)
	other := r.commit(map[string]string{"src/lib.rs": lib("1", "9")})
	r.git("switch", "-q", "main")
	r.git("reset", "-q", "--hard", second)
	check("the recording of another branch", first, record(other), "adds subs", "adds subs")
}

func TestMergeRecordings(t *testing.T) {
	a, b, c, d := lang.Test{Name: "a"}, lang.Test{Name: "b"}, lang.Test{Name: "c"}, lang.Test{Name: "d"}
	old := &lang.Recording{Tests: []lang.Test{a, b, c}, Functions: map[string][]int{"f": {0, 1, 2}, "g": {1}, "gone": {0}}, Unknown: []int{1, 2}}
	fresh := &lang.Recording{Tests: []lang.Test{b, d}, Functions: map[string][]int{"f": {1}, "h": {0}}}
	// c was deleted, b ran again, d is new.
	got := old.Merge(fresh, []lang.Test{a, b, d}, func(key string) bool { return key != "gone" })
	for key, want := range map[string]string{"f": "a d", "g": "", "h": "b"} {
		tests, known, _ := got.Ran([]string{key})
		if !known || names(tests) != want {
			t.Errorf("%s: %q (%v), want %q", key, names(tests), known, want)
		}
	}
	if _, known, _ := got.Ran([]string{"gone"}); known {
		t.Error("gone is still known")
	}
	if len(got.Unknown) > 0 {
		t.Errorf("unknown: %v, want none", got.Unknown)
	}
}

func TestNearestRecording(t *testing.T) {
	r := newRepo(t)
	first := r.commit(map[string]string{"a": "1"})
	if rec, _, err := recording.Nearest(r.Repo); rec != nil || err != nil {
		t.Fatalf("without a recording: %v, %v", rec, err)
	}
	second := r.commit(map[string]string{"a": "2"})
	r.commit(map[string]string{"a": "3"})
	for _, commit := range []string{first, second, strings.Repeat("0", 40)} { // the last one is unknown to Git
		if _, err := (&recording.File{Commit: commit}).Save(r.Repo, ""); err != nil {
			t.Fatal(err)
		}
	}
	rec, distance, err := recording.Nearest(r.Repo)
	if err != nil || rec == nil || rec.Commit != second || distance != 1 {
		t.Errorf("nearest: %+v at %d, %v, want %s at 1", rec, distance, err, second)
	}
	// A worktree shares the recordings.
	tree := filepath.Join(t.TempDir(), "tree")
	r.git("worktree", "add", "-q", tree, first)
	rec, distance, err = recording.Nearest(&gitdiff.Repo{Root: tree})
	if err != nil || rec == nil || rec.Commit != first || distance != 0 {
		t.Errorf("in a worktree: %+v at %d, %v, want %s at 0", rec, distance, err, first)
	}
}
