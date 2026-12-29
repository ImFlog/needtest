package selector

import (
	"testing"

	"github.com/ImFlog/affected/internal/lang"
)

func TestDeclarations(t *testing.T) {
	const testFile, codeFile = "shop/tests/docs.rs", "shop/src/page/site.rs"
	for _, c := range []struct {
		literal, from, changed string
		want                   bool
	}{
		// A file, by its name or by a path that agrees.
		{"docs/usage.md", testFile, "shop/docs/usage.md", true},
		{"usage.md", testFile, "shop/docs/usage.md", true},
		{"/docs/usage.md", testFile, "shop/docs/usage.md", true},
		{"../../docs/usage.md", codeFile, "shop/docs/usage.md", true},
		{"../usage.md", testFile, "shop/usage.md", true},
		{"../usage.md", testFile, "shop/docs/usage.md", false},
		{"other/usage.md", testFile, "shop/docs/usage.md", false},
		{"age.md", testFile, "shop/docs/usage.md", false},
		{"usage", testFile, "shop/docs/usage.md", false},
		{`docs\\usage.md`, testFile, "shop/docs/usage.md", true},
		// Mentioned in a message.
		{"see docs/usage.md", testFile, "shop/docs/usage.md", false},
		{`docs/usage.md says {needle:?}`, testFile, "shop/docs/usage.md", false},
		{"docs/{name}.md is missing", testFile, "shop/docs/usage.md", false},
		// A file of another project, or of none, needs the whole path.
		{"../../guide.md", testFile, "guide.md", true},
		{"usage.md", testFile, "docs/usage.md", false},
		{"docs/usage.md", testFile, "docs/usage.md", true},
		// A folder, a glob, a hole.
		{"docs", testFile, "shop/docs/a/b.html", true},
		{"docs/", codeFile, "shop/docs/a/b.html", true},
		{"a", testFile, "shop/docs/a/b.html", false},
		{"shop", testFile, "shop/docs/a/b.html", false},
		{"docs/*.md", testFile, "shop/docs/usage.md", true},
		{"docs/*.md", testFile, "shop/docs/a/usage.md", false},
		{"{root}/docs/{name}.md", testFile, "shop/docs/usage.md", true},
		{"$ROOT/docs/%s.md", testFile, "shop/docs/usage.md", true},
		{"{name}.md", testFile, "shop/docs/usage.md", false},
		{"{}-{}", testFile, "shop/tests/a-b", false},
		{".", testFile, "shop/docs/usage.md", false},
		// One word in the code under test: next to the source file only.
		{"docs", codeFile, "shop/docs/usage.md", false},
		{"vendor", codeFile, "shop/src/page/vendor/x.js", true},
		{"NOTICE", testFile, "shop/NOTICE", true},
		{"NOTICE", codeFile, "shop/NOTICE", false},
		// A source file must be named itself.
		{"src", testFile, "shop/src/lib.rs", false},
		{"src/lib.rs", testFile, "shop/src/lib.rs", true},
	} {
		d := newDeclarations("shop")
		d.add(c.from, declaration{file: c.from, sym: &lang.Symbol{}, test: c.from == testFile, literal: c.literal})
		own := inside("shop", c.changed)
		if got := len(d.of(c.changed, own, c.changed == "shop/src/lib.rs")) > 0; got != c.want {
			t.Errorf("%q in %s names %s: %v, want %v", c.literal, c.from, c.changed, got, c.want)
		}
	}
}
