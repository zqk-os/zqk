package strutil

// ShortHash returns the first n bytes of an ASCII digest, commit SHA, or hash-like ID
// for display. Values no longer than n are returned unchanged; n <= 0 returns "".
func ShortHash(hash string, n int) string {
	if n <= 0 {
		return emptyString
	}
	if len(hash) <= n {
		return hash
	}
	return hash[:n]
}
