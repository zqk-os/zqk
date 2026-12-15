package system

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/agentonboard"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage/wal"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestGH2807_DryRunSummaryAndWording(t *testing.T) {
	t.Run("system upgrade dry-run reports would sync and omits up to date", func(t *testing.T) {
		res := &SystemUpgradeResult{
			ProjectRoot:  t.TempDir(),
			DryRun:       true,
			UpToDate:     false,
			PendingCount: 1,
			AgentOnboard: &UpgradeOnboardResult{
				Status: "success",
				Files:  []string{".claude/agents/zqk-qa.md"},
			},
			PendingActions: []string{"sync 1 agent-onboard file(s): .claude/agents/zqk-qa.md"},
		}
		out := formatSystemUpgradeSummary(res)
		if !strings.Contains(out, "would sync 1 file(s): .claude/agents/zqk-qa.md") {
			t.Fatalf("expected dry-run would sync summary, got:\n%s", out)
		}
		if strings.Contains(out, "Workspace is up to date") {
			t.Fatalf("did not expect 'Workspace is up to date' when pending actions exist:\n%s", out)
		}
	})

	t.Run("agent-onboard dry-run prints Would create/overwrite instead of Synced", func(t *testing.T) {
		res := &agentonboard.Result{
			Status: agentonboard.ResultSuccess,
			Stages: map[string]agentonboard.StageResult{
				agentonboard.StagePrimeWorkspace: {
					Status: agentonboard.StageOK,
					Detail: map[string]any{
						"dry_run": true,
						"files":   []string{".claude/agents/zqk-qa.md", "CLAUDE.md"},
						"file_actions": []map[string]string{
							{"path": ".claude/agents/zqk-qa.md", "action": "would_create"},
							{"path": "CLAUDE.md", "action": "would_overwrite"},
						},
					},
				},
			},
		}
		out := formatAgentOnboardSummary(res)
		if strings.Contains(out, "Synced .claude/agents/zqk-qa.md") {
			t.Fatalf("dry-run output must not say Synced:\n%s", out)
		}
		if !strings.Contains(out, "Would create .claude/agents/zqk-qa.md") {
			t.Fatalf("expected 'Would create' in dry-run output:\n%s", out)
		}
		if !strings.Contains(out, "Would overwrite CLAUDE.md") {
			t.Fatalf("expected 'Would overwrite' in dry-run output:\n%s", out)
		}
	})
}

func TestGH2808_EmptyProcessSkeletonIsUninitialized(t *testing.T) {
	root := t.TempDir()
	emptyProcessDir := filepath.Join(root, paths.ProcessDir)
	if err := fileutil.MkdirAll(emptyProcessDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir empty process dir: %v", err)
	}

	if isKernelInitialized(root) {
		t.Fatalf("expected empty %s skeleton to be treated as uninitialized", paths.ProcessDir)
	}
	if err := checkGreenfieldAlreadyInitialized(root, false, nil); err != nil {
		t.Fatalf("expected greenfield init to allow empty %s skeleton, got: %v", paths.ProcessDir, err)
	}

	// Once a real entry exists under .zqk/process, init must refuse without --force.
	if err := fileutil.MkdirAll(filepath.Join(emptyProcessDir, "goal"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir populated process dir: %v", err)
	}
	if !isKernelInitialized(root) {
		t.Fatalf("expected non-empty %s to be treated as initialized", paths.ProcessDir)
	}
	if err := checkGreenfieldAlreadyInitialized(root, false, nil); err == nil {
		t.Fatalf("expected error for non-empty %s without --force", paths.ProcessDir)
	}
}

func TestGH2809_DraftPlaneDanglingRefReportedBySystemCheck(t *testing.T) {
	root := t.TempDir()
	testkit.RegisterTempProjectTeardown(t, root, nil)
	draftDir := filepath.Join(root, paths.ProjectDataDir, paths.ObjectDraftsDir, "question")
	if err := fileutil.MkdirAll(draftDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir draft question dir: %v", err)
	}
	content := "id: QUE-TEST-2809\nkind: question\ntitle: probe\nstatus: draft\nblocking_goal_refs:\n  - GOL-DOES-NOT-EXIST\n"
	if err := fileutil.WriteFile(filepath.Join(draftDir, "QUE-TEST-2809.yaml"), []byte(content), paths.FilePerm644); err != nil {
		t.Fatalf("write draft question: %v", err)
	}

	results := appendDraftPlaneDanglingRefCheckResults(nil, root, nil)
	if refs := wal.ObjectWALRefCountForTest(root); refs != 0 {
		t.Fatalf("expected appendDraftPlaneDanglingRefCheckResults to release WAL handle, got refCount=%d", refs)
	}
	if len(results) != 1 {
		t.Fatalf("expected 1 dangling-ref check result, got %d (%+v)", len(results), results)
	}
	if results[0].ObjectID != "QUE-TEST-2809" {
		t.Fatalf("expected ObjectID QUE-TEST-2809, got %s", results[0].ObjectID)
	}
	if len(results[0].Issues) == 0 || !strings.Contains(results[0].Issues[0].Message, "GOL-DOES-NOT-EXIST") {
		t.Fatalf("expected GhostRef issue mentioning GOL-DOES-NOT-EXIST, got %+v", results[0].Issues)
	}
}
