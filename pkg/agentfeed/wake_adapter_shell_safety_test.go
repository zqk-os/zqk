package agentfeed

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestShellPeerWakeAdapter_BlocksScriptPathTraversal(t *testing.T) {
	root := t.TempDir()
	outsideScript := filepath.Join(root, "evil.sh")
	if err := fileutil.WriteFile(outsideScript, []byte("#!/bin/sh\necho pwned\n"), paths.DirPerm755); err != nil {
		t.Fatalf("write evil.sh: %v", err)
	}

	for _, bad := range []string{
		"../evil.sh",
		"../../etc/passwd",
		"sub/script.sh",
		`sub\script.sh`,
		"..",
		".",
		"wake\x00.sh",
	} {
		adapter := &ShellPeerWakeAdapter{
			WorkerScript:      bad,
			CoordinatorScript: bad,
		}
		if _, err := adapter.Wake(context.Background(), PeerWakeRequest{
			ProjectRoot: root,
			SeatKind:    SeatKindWorker,
		}); err == nil {
			t.Fatalf("expected error for traversal worker script %q", bad)
		}
		if _, err := adapter.Wake(context.Background(), PeerWakeRequest{
			ProjectRoot: root,
			SeatKind:    SeatKindCoordinator,
		}); err == nil {
			t.Fatalf("expected error for traversal coordinator script %q", bad)
		}
		if got := adapter.scriptPath(root, SeatKindWorker); got != "" {
			t.Fatalf("expected empty scriptPath for invalid script %q, got %q", bad, got)
		}
	}
}

func TestShellPeerWakeAdapter_NilContextSafe(t *testing.T) {
	root := t.TempDir()
	scriptsDir := paths.ScriptsDirPath(root)
	if err := fileutil.MkdirAll(scriptsDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir scripts: %v", err)
	}
	okScript := filepath.Join(scriptsDir, "wake-ok.sh")
	if err := fileutil.WriteFile(okScript, []byte("#!/bin/sh\necho woke\n"), paths.DirPerm755); err != nil {
		t.Fatalf("write script: %v", err)
	}

	adapter := &ShellPeerWakeAdapter{WorkerScript: "wake-ok.sh"}
	res, err := adapter.Wake(context.TODO(), PeerWakeRequest{
		ProjectRoot: root,
		SeatKind:    SeatKindWorker,
	})
	if err != nil {
		t.Fatalf("Wake with TODO/nil ctx failed: %v", err)
	}
	if res.Output != "woke" {
		t.Fatalf("expected output 'woke', got %q", res.Output)
	}
}
