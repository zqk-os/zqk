package strutil

import "strings"

const (
	pluralSuffix  = "s"
	trailingY     = "y"
	pluralYSuffix = "ies"
	vowels        = "aeiou"
)

// PluralForm returns one when count is 1 and other for every other count,
// including zero and negative counts. Use it for irregular words or for
// suffix-only forms such as "entr" + PluralForm(n, "y", "ies").
func PluralForm(count int, one, other string) string {
	if count == 1 {
		return one
	}
	return other
}

// Pluralize returns word when count is 1 and its plural otherwise: a trailing
// "y" after a consonant becomes "ies" ("category" -> "categories") and every
// other word gains "s" ("day" -> "days", "commit" -> "commits").
func Pluralize(word string, count int) string {
	return PluralForm(count, word, pluralOf(word))
}

func pluralOf(word string) string {
	stem, endsInY := strings.CutSuffix(word, trailingY)
	if !endsInY || stem == "" || strings.ContainsAny(stem[len(stem)-1:], vowels) {
		return word + pluralSuffix
	}
	return stem + pluralYSuffix
}
