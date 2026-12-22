package agent

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestHourglassFilePathRejectsTraversalAndBlank(t *testing.T) {
	root := t.TempDir()
	cases := []struct {
		name   string
		root   string
		taskID string
		wantOK bool
	}{
		{name: "valid task id", root: root, taskID: "BLI-123", wantOK: true},
		{name: "blank root", root: "   ", taskID: "BLI-123", wantOK: false},
		{name: "blank task id", root: root, taskID: "  ", wantOK: false},
		{name: "dot", root: root, taskID: ".", wantOK: false},
		{name: "dotdot", root: root, taskID: "..", wantOK: false},
		{name: "parent traversal", root: root, taskID: "../escape", wantOK: false},
		{name: "nested slash", root: root, taskID: "sub/BLI-123", wantOK: false},
		{name: "backslash traversal", root: root, taskID: `..\escape`, wantOK: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, ok := hourglassFilePath(tc.root, tc.taskID)
			if ok != tc.wantOK {
				t.Fatalf("hourglassFilePath(%q, %q) ok=%v, want %v (path=%q)", tc.root, tc.taskID, ok, tc.wantOK, p)
			}
			if ok && filepath.Base(p) != tc.taskID+".json" {
				t.Fatalf("unexpected filename: %q", p)
			}
		})
	}
}

func TestFlipAndRemoveHourglassAtomicUTCAndTraversalSafe(t *testing.T) {
	root := t.TempDir()

	// Seed a sentinel file outside hourglass/ that traversal must NOT touch or delete.
	sentinel := filepath.Join(root, paths.ProjectDataDir, paths.SchedulerDir, "sentinel.json")
	if err := fileutil.EnsureDir(filepath.Dir(sentinel)); err != nil {
		t.Fatalf("ensure sentinel dir: %v", err)
	}
	if err := fileutil.WriteFile(sentinel, []byte(`{"keep":true}`), paths.FilePerm644); err != nil {
		t.Fatalf("write sentinel: %v", err)
	}

	// Nil storage provider and nil context must not panic; traversal must not touch sentinel.
	flipHourglass(nilContext, nil, nil, "../sentinel", root)
	removeHourglass(nilContext, nil, nil, "../sentinel", root)

	gotSentinel, err := fileutil.ReadFile(sentinel)
	if err != nil {
		t.Fatalf("sentinel was unexpectedly removed or unreadable: %v", err)
	}
	if string(gotSentinel) != `{"keep":true}` {
		t.Fatalf("sentinel was unexpectedly modified: %q", string(gotSentinel))
	}

	// Valid taskID writes atomic JSON with UTC RFC3339 expires_at and removes cleanly.
	flipHourglass(nilContext, nil, nil, "BLI-SAFE-1", root)
	p, ok := hourglassFilePath(root, "BLI-SAFE-1")
	if !ok {
		t.Fatalf("expected valid hourglass path")
	}
	raw, err := fileutil.ReadFile(p)
	if err != nil {
		t.Fatalf("read hourglass file: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal hourglass json: %v", err)
	}
	expiresAt, _ := payload[objects.FieldKeyExpiresAt].(string)
	if !strings.HasSuffix(expiresAt, "Z") {
		t.Fatalf("expected UTC RFC3339 expires_at ending in Z, got %q", expiresAt)
	}

	removeHourglass(nilContext, nil, nil, "BLI-SAFE-1", root)
	if _, err := fileutil.Stat(p); !fileutil.IsNotExist(err) {
		t.Fatalf("expected hourglass file to be removed, stat err=%v", err)
	}
}
