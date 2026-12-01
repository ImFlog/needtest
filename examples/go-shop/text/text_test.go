package text

import "testing"

func TestSlugify(t *testing.T) {
	if got := Slugify("The Quick Brown Fox"); got != "quick-brown-fox" {
		t.Errorf("Slugify = %q, want %q", got, "quick-brown-fox")
	}
}
