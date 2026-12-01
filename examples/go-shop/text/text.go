// Package text holds string helpers.
package text

import (
	_ "embed"
	"strings"
)

//go:embed stopwords.txt
var stopwords string

// Slugify turns a title into a URL slug, dropping the stop words.
func Slugify(s string) string {
	skip := map[string]bool{}
	for _, w := range strings.Fields(stopwords) {
		skip[w] = true
	}
	var kept []string
	for _, w := range strings.Fields(strings.ToLower(strings.TrimSpace(s))) {
		if !skip[w] {
			kept = append(kept, w)
		}
	}
	return strings.Join(kept, "-")
}
