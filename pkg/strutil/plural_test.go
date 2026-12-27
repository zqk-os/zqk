package strutil

import "testing"

func TestPluralForm(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		count int
		want  string
	}{
		{name: "one is singular", count: 1, want: "y"},
		{name: "zero is plural", count: 0, want: "ies"},
		{name: "many is plural", count: 5, want: "ies"},
		{name: "negative is plural", count: -1, want: "ies"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := PluralForm(tt.count, "y", "ies"); got != tt.want {
				t.Errorf("PluralForm(%d, %q, %q) = %q, want %q", tt.count, "y", "ies", got, tt.want)
			}
		})
	}
}

func TestPluralize(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		word  string
		count int
		want  string
	}{
		{name: "singular keeps word", word: "commit", count: 1, want: "commit"},
		{name: "regular word gains s", word: "commit", count: 2, want: "commits"},
		{name: "zero is plural", word: "commit", count: 0, want: "commits"},
		{name: "negative is plural", word: "week", count: -3, want: "weeks"},
		{name: "consonant y becomes ies", word: "category", count: 3, want: "categories"},
		{name: "consonant y singular", word: "category", count: 1, want: "category"},
		{name: "entry becomes entries", word: "entry", count: 0, want: "entries"},
		{name: "vowel y gains s", word: "day", count: 2, want: "days"},
		{name: "sprint gains s", word: "sprint", count: 4, want: "sprints"},
		{name: "lone y gains s", word: "y", count: 2, want: "ys"},
		{name: "empty word", word: "", count: 2, want: "s"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := Pluralize(tt.word, tt.count); got != tt.want {
				t.Errorf("Pluralize(%q, %d) = %q, want %q", tt.word, tt.count, got, tt.want)
			}
		})
	}
}
