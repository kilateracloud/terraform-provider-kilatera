package utils

import "testing"

func TestQuote(t *testing.T) {
	for text, want := range map[string]string{
		"":              "''",
		"$HOME; rm *":   "'$HOME; rm *'",
		"it's":          `'it'\''s'`,
		"two\nlines \"": "'two\nlines \"'",
	} {
		if got := Quote(text); got != want {
			t.Errorf("%q: got %s, want %s", text, got, want)
		}
	}
}
