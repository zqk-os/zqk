package object

import "testing"

func TestUnescapeFieldDescription(t *testing.T) {
	cases := map[string]string{
		`Actual effort expended (e.g., \\\"5.2 days\\\").`: `Actual effort expended (e.g., "5.2 days").`,
		`Lifecycle stage (\"proposed\").`:                  `Lifecycle stage ("proposed").`,
		`Plain description.`:                               `Plain description.`,
	}
	for input, want := range cases {
		if got := unescapeFieldDescription(input); got != want {
			t.Errorf("unescapeFieldDescription(%q) = %q, want %q", input, got, want)
		}
	}
}
