package system

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func plan361G03StubCLI(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	stub := filepath.Join(bin, paths.CLICommandName)
	if err := fileutil.WriteFile(stub, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write stub cli: %v", err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestPlan361G03Cascade_ShockwaveAndAgentNotify(t *testing.T) {
	plan361G03StubCLI(t)
	root := plan361G03Wave2Root(t)

	for _, kind := range []string{"validation_rule", "verification_matrix", "rule"} {
		CascadeOnObjectChange(context.Background(), root, storage.OpUpdate, kind, "RULE-G03-"+kind, "SES-G03")
	}
	CascadeOnObjectChange(nil, root, storage.OpCreate, objects.KindGoal, "GOAL-G03-WAKE", "SES-G03") //nolint:staticcheck // intentionally testing nil context handling
	CascadeOnObjectChange(context.Background(), root, storage.OpDelete, objects.KindBacklogItem, "BLI-G03-WAKE", "")
	notifyAgentsOfKernelChange(root, storage.OpCreate, objects.KindGoal, "GOAL-G03-WAKE", "SES-G03")
	plan361G03JoinRoot(t, root)

	chatPath := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, paths.IDEHooksLogsSubdir, paths.AgentChatChannelEventsFile)
	if !fileutil.Exists(chatPath) {
		t.Fatalf("expected agent chat channel at %s after notifiable cascade", chatPath)
	}
}

func TestPlan361G03Cascade_DefaultCacheModeAndRefreshGuards(t *testing.T) {
	plan361G03Isolate(t)
	if ctx := withDefaultCacheMode(nil); ctx == nil { //nolint:staticcheck // intentionally testing nil context handling
		t.Fatal("nil context should become a system context")
	}
	guardRoot := t.TempDir()
	refreshObjectIDCachePathAfterUpdate("", objects.KindGoal, "GOAL-1")
	refreshObjectIDCachePathAfterUpdate(guardRoot, "", "GOAL-1")
	refreshObjectIDCachePathAfterUpdate(guardRoot, objects.KindGoal, "")
	if !isAgentNotifiableKind(objects.KindRequirement) || isAgentNotifiableKind(objects.KindAuditEvent) {
		t.Fatal("agent notifiable kind table mismatch")
	}
}

func TestPlan361G03Cascade_NotifyErrorPaths(t *testing.T) {
	plan361G03Isolate(t)
	root := t.TempDir()
	blocker := filepath.Join(root, paths.ProjectDataDir)
	if err := fileutil.WriteFile(blocker, []byte("not-a-dir"), paths.FilePerm600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	notifyAgentsOfKernelChange(root, storage.OpUpdate, objects.KindGoal, "GOAL-MKDIR", "")

	okRoot := newSystemWave2TempRoot(t)
	chatPath := filepath.Join(okRoot, paths.ProjectDataDir, paths.LogsDir, paths.IDEHooksLogsSubdir, paths.AgentChatChannelEventsFile)
	if err := fileutil.MkdirAll(chatPath, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir chat path as dir: %v", err)
	}
	notifyAgentsOfKernelChange(okRoot, storage.OpCreate, objects.KindRequirement, "REQ-OPEN", "SES-OPEN")
}
