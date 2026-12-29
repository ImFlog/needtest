#!/usr/bin/env bash
# Creates one branch per scenario from main. Each branch holds one small
# change to the example projects. Safe to re-run: branches are recreated.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"

GO=examples/go-shop
PY=examples/py-shop
RS=examples/rs-shop
FOOTER="🤖 Generated with Claude Opus 5.6 (claude-opus-5-6)"

# sub FILE PERL_EXPR: edit a file in place and fail if nothing changed.
sub() {
  local before; before=$(shasum "$1")
  perl -0pi -e "$2" "$1"
  [ "$before" != "$(shasum "$1")" ] || { echo "no change made to $1" >&2; exit 1; }
}

branch() { git switch -q -C "$1" main; }
commit() { git add -A; git commit -q -m "$1" -m "$FOOTER"; }

leaf_go()  { sub $GO/text/text.go 's/strings\.ToLower\(s\)/strings.ToLower(strings.TrimSpace(s))/'; }
tax_py()   { sub $PY/shop/pricing.py 's{amount \* TAX_RATE_PERCENT // 100}{(amount * TAX_RATE_PERCENT + 50) // 100}'; }
leaf_rs()  { sub $RS/src/text.rs 's/s\.to_lowercase\(\)/s.trim().to_lowercase()/'; }
tax_rs()   { sub $RS/src/pricing.rs 's{amount \* TAX_RATE_PERCENT / 100}{(amount * TAX_RATE_PERCENT + 50) / 100}'; }

branch mr/leaf
leaf_go
sub $PY/shop/text.py 's/s\.lower\(\)/s.strip().lower()/'
leaf_rs
commit "refactor(examples): trim the title before slugifying"

branch mr/transitive
sub $GO/pricing/pricing.go 's{amount \* TaxRatePercent / 100}{(amount*TaxRatePercent + 50) / 100}'
tax_py
tax_rs
commit "fix(examples): round the tax to the nearest cent"

branch mr/shared
sub $GO/pricing/pricing.go 's{price - price\*pct/100}{price * (100 - pct) / 100}'
sub $PY/shop/pricing.py 's{price - price \* pct // 100}{price * (100 - pct) // 100}'
sub $RS/src/pricing.rs 's{price - price \* pct / 100}{price * (100 - pct) / 100}'
commit "refactor(examples): compute the discount in one step"

branch mr/test-only
sub $GO/cart/cart_test.go 's/"Count = %d, want 3"/"Count(items) = %d, want 3"/'
sub $PY/tests/test_cart.py 's/(    assert cart\.count\(ITEMS\) == 3\n)/$1    assert cart.count([]) == 0\n/'
sub $RS/tests/cart.rs 's/"wrong count"/"wrong number of units"/'
commit "test(examples): cover the empty cart in the count test"

branch mr/new-code
cat >> $GO/pricing/pricing.go <<'GOEOF'

// RoundTo rounds amount down to a multiple of step.
func RoundTo(amount, step int) int {
	return amount - amount%step
}
GOEOF
cat >> $GO/pricing/pricing_test.go <<'GOEOF'

func TestRoundTo(t *testing.T) {
	if got := RoundTo(1234, 100); got != 1200 {
		t.Errorf("RoundTo(1234, 100) = %d, want 1200", got)
	}
}
GOEOF
cat >> $PY/shop/pricing.py <<'PYEOF'


def round_to(amount, step):
    """Round amount down to a multiple of step."""
    return amount - amount % step
PYEOF
sub $PY/tests/test_pricing.py 's/import discount, tax/import discount, round_to, tax/'
cat >> $PY/tests/test_pricing.py <<'PYEOF'


def test_round_to():
    assert round_to(1234, 100) == 1200
PYEOF
sub $RS/src/pricing.rs 's{\n#\[cfg\(test\)\]}{\n/// Rounds amount down to a multiple of step.\npub fn round_to(amount: i64, step: i64) -> i64 {\n    amount - amount % step\n}\n$&}'
sub $RS/src/pricing.rs 's{\}\n\z}{\n    #[test]\n    fn test_round_to() {\n        assert_eq!(round_to(1234, 100), 1200);\n    }\n\}\n}'
commit "feat(examples): add a round-to-step helper"

branch mr/comment
sub $GO/pricing/pricing.go 's{(\treturn amount \* TaxRatePercent / 100)}{\t// Integer division: the result is rounded down.\n\n$1}'
sub $PY/shop/pricing.py 's{(    return amount \* TAX_RATE_PERCENT // 100)}{    # Integer division: the result is rounded down.\n\n$1}'
sub $RS/src/pricing.rs 's{(/// Returns the tax due on amount\.\n)}{$1///\n/// The result is rounded down.\n}'
sub $RS/src/pricing.rs 's{(    amount \* TAX_RATE_PERCENT / 100)}{    // Integer division: the result is rounded down.\n\n$1}'
commit "docs(examples): explain the rounding of the tax"

branch mr/docs
echo >> examples/README.md
echo "Run \`needtest --base main\` on a scenario branch to see the selection." >> examples/README.md
commit "docs(examples): say how to try a scenario"

branch mr/deps
printf '\n// The toolchain version is pinned in .tool-versions.\n' >> $GO/go.mod
commit "chore(examples): note where the Go toolchain is pinned"

branch mr/mixed
leaf_go
tax_py
commit "refactor(examples): change the Go slug and the Python tax"

branch mr/data-file
echo of >> $GO/text/stopwords.txt
echo of >> $PY/shop/stopwords.txt
echo of >> $RS/src/stopwords.txt
commit "feat(examples): treat 'of' as a stop word"

branch mr/rs-binary
sub $RS/src/receipt.rs 's/Thank you for your order\./Thank you for your order. See you soon./'
commit "feat(examples): say goodbye on the receipt"

branch mr/rs-deps
printf '\n# The package has no dependencies.\n' >> $RS/Cargo.toml
commit "chore(examples): note that rs-shop has no dependencies"

branch mr/rs-docs
echo >> $RS/docs/usage.md
echo "The binary takes no argument." >> $RS/docs/usage.md
commit "docs(examples): say that rs-shop takes no argument"

branch mr/undeclared
for d in $GO $PY $RS; do
  echo "Ideas for later." > $d/ideas.txt
  mkdir -p $d/docs && echo "<h1>Design</h1>" > $d/docs/design.html
done
# A comment that names a file does not use it.
sub $GO/cart/cart_test.go 's{(func TestCount\(.*\n)}{// TestCount follows "ideas.txt".\n$1\t// See "docs/design.html".\n}'
sub $PY/tests/test_cart.py 's{(def test_count\(.*\n)}{# Follows "ideas.txt".\n$1    # See "docs/design.html".\n}'
sub $RS/tests/cart.rs 's{(fn test_count\(.*\n)}{$1    // See "ideas.txt" and "docs/design.html".\n}'
commit "docs(examples): add files that only comments name"

git switch -q main
git branch --list 'mr/*'
