package stampmemo

import "sync"

// Fingerprints skips a side effect when the payload fingerprint is unchanged.
// Same key-space rule as Table: one stable key per destination, not per write.
type Fingerprints struct {
	m sync.Map
}

// Unchanged is true when key was Remember'd with the same fingerprint.
func (f *Fingerprints) Unchanged(key, fingerprint string) bool {
	if f == nil {
		return false
	}
	prev, ok := f.m.Load(key)
	return ok && prev.(string) == fingerprint
}

// Remember records fingerprint after a successful side effect.
func (f *Fingerprints) Remember(key, fingerprint string) {
	if f == nil {
		return
	}
	f.m.Store(key, fingerprint)
}
