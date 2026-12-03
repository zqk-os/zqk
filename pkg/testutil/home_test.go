package testutil_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/testutil"
)

func TestIsolateHome(t *testing.T) {
	home := testutil.IsolateHome(t)
	if home == "" {
		t.Fatal("expected non-empty isolated home directory")
	}
	if got := os.Getenv("HOME"); got != home {
		t.Errorf("HOME = %q, want %q", got, home)
	}
	if got := os.Getenv("USERPROFILE"); got != home {
		t.Errorf("USERPROFILE = %q, want %q", got, home)
	}
	wantXDG := filepath.Join(home, ".config")
	if got := os.Getenv("XDG_CONFIG_HOME"); got != wantXDG {
		t.Errorf("XDG_CONFIG_HOME = %q, want %q", got, wantXDG)
	}
	wantAppData := filepath.Join(home, "AppData", "Roaming")
	if got := os.Getenv("APPDATA"); got != wantAppData {
		t.Errorf("APPDATA = %q, want %q", got, wantAppData)
	}
}
