package objects

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const builtinBaseFixture = `object_type: base_object
statuses:
  - value: proposed
    display: Proposed
    origin: true
  - value: approved
    display: Approved
transitions:
  - from: proposed
    to: approved
`

const widgetExtendsBaseFixture = `object_type: widget
extends: base_lifecycle
statuses:
  - value: shipped
    display: Shipped
transitions:
  - from: approved
    to: shipped
`

// withBuiltinBaseSource registers src for the test and restores the prior source.
func withBuiltinBaseSource(t *testing.T, src func() ([]byte, error)) {
	t.Helper()
	prev := builtinBaseLifecycleSource()
	SetBuiltinBaseLifecycleSource(src)
	t.Cleanup(func() { SetBuiltinBaseLifecycleSource(prev) })
}

func staticBuiltin(data string) func() ([]byte, error) {
	return func() ([]byte, error) { return []byte(data), nil }
}

func writeLifecycleFixture(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := fileutil.WriteFile(filepath.Join(dir, name), []byte(body), paths.FilePerm644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

func TestLoadLifecycle_BuiltinBaseWhenFileMissing_Issue3603(t *testing.T) {
	dir := t.TempDir()
	writeLifecycleFixture(t, dir, "widget_lifecycle.yaml", widgetExtendsBaseFixture)
	withBuiltinBaseSource(t, staticBuiltin(builtinBaseFixture))
	ll := NewLifecycleLoader(dir)

	team, err := ll.LoadLifecycle("team")
	if err != nil {
		t.Fatalf("inherit_base kind must resolve the built-in base: %v", err)
	}
	if team.Location != BuiltinLifecycleRefPrefix+"base_object_lifecycle.yaml" {
		t.Errorf("Location = %q, want built-in ref", team.Location)
	}
	if got := team.InitialStatus(); got != "proposed" {
		t.Errorf("InitialStatus = %q, want proposed", got)
	}
	if ok, err := ll.IsValidTransition("team", "proposed", "approved"); err != nil || !ok {
		t.Errorf("IsValidTransition(proposed->approved) = %v, %v", ok, err)
	}

	widget, err := ll.LoadLifecycle("widget")
	if err != nil {
		t.Fatalf("kind extending base_lifecycle must resolve the built-in parent: %v", err)
	}
	if !strings.HasPrefix(widget.Location, paths.PathSchemeAbs) {
		t.Errorf("widget Location = %q, want its own file", widget.Location)
	}
	if ok, err := ll.IsValidStatus("widget", "approved"); err != nil || !ok {
		t.Errorf("widget must inherit approved from the built-in base: %v, %v", ok, err)
	}
}

func TestLoadLifecycle_OnDiskBaseWinsOverBuiltin_Issue3603(t *testing.T) {
	dir := t.TempDir()
	writeLifecycleFixture(t, dir, "base_object_lifecycle.yaml",
		"object_type: base_object\nstatuses:\n  - value: active\n    display: Active\n    origin: true\n")
	withBuiltinBaseSource(t, staticBuiltin(builtinBaseFixture))

	lc, err := NewLifecycleLoader(dir).LoadLifecycle("team")
	if err != nil {
		t.Fatalf("LoadLifecycle: %v", err)
	}
	if got := lc.InitialStatus(); got != "active" {
		t.Errorf("InitialStatus = %q, want on-disk active", got)
	}
	if strings.HasPrefix(lc.Location, BuiltinLifecycleRefPrefix) {
		t.Errorf("Location = %q, want the on-disk file", lc.Location)
	}
}

func TestLoadLifecycle_BuiltinBaseFailures_Issue3603(t *testing.T) {
	cases := []struct {
		name string
		src  func() ([]byte, error)
		want string
	}{
		{"no source", nil, "failed to read lifecycle file"},
		{"source error", func() ([]byte, error) { return nil, errors.New("archive unreadable") }, "built-in base lifecycle failed to load"},
		{"invalid yaml", staticBuiltin("statuses: [unclosed"), "failed to parse built-in base lifecycle"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withBuiltinBaseSource(t, tc.src)
			_, err := NewLifecycleLoader(t.TempDir()).LoadLifecycle("team")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("LoadLifecycle error = %v, want containing %q", err, tc.want)
			}
		})
	}
}
