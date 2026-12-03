package testutil

import (
	"path/filepath"
	"testing"
)

// IsolateHome redirects HOME, XDG_CONFIG_HOME, APPDATA, and USERPROFILE to a
// fresh per-test temporary directory via t.Setenv so tests that spawn binaries
// or touch user-global host configs never pollute the developer's real $HOME.
func IsolateHome(t testing.TB) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("USERPROFILE", home)
	return home
}
