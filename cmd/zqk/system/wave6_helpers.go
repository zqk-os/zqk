package system

// wave6ReadFlag reads an optional cobra flag value, returning the zero value when the flag is unavailable or invalid.
func wave6ReadFlag[T any](read func(string) (T, error), name string) T {
	var zero T
	if read == nil {
		return zero
	}
	val, err := read(name)
	if err != nil {
		return zero
	}
	return val
}
