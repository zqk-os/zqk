package validation

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func runGitTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitCmdOutput(dir, args...)
	if err != nil {
		t.Fatalf("git %s in %s: %v\n%s", strings.Join(args, " "), dir, err, out)
	}
	return strings.TrimSpace(out)
}

func writeTestCommit(t *testing.T, dir, rel, content, msg string) string {
	t.Helper()
	full := filepath.Join(dir, rel)
	if err := fileutil.MkdirAll(filepath.Dir(full), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(full, []byte(content), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, dir, "add", "-A")
	runGitTest(t, dir, "commit", "-m", msg)
	return runGitTest(t, dir, "rev-parse", "HEAD")
}

func initValidationRemoteRepo(t *testing.T) string {
	t.Helper()
	bare := t.TempDir()
	runGitTest(t, bare, "init", "--bare", "-b", "main")
	local := t.TempDir()
	runGitTest(t, local, "clone", bare, ".")
	runGitTest(t, local, "checkout", "-B", "main")
	runGitTest(t, local, "config", "user.email", "test@example.com")
	runGitTest(t, local, "config", "user.name", "test")
	writeTestCommit(t, local, "README.md", "init\n", "chore: init")
	runGitTest(t, local, "push", "-u", "origin", "main")
	return local
}

func TestPlan344_BLIAndPlanCompleteGatesFailClosedOffMain(t *testing.T) {
	t.Setenv(zqkenv.TestBypassGitevidence().Key, "")

	local := initValidationRemoteRepo(t)
	gv := newPriorityPlanMembershipTestValidator(t)

	// 1. Local-only commit on feature branch
	runGitTest(t, local, "checkout", "-b", "feat/local-plan344")
	localSHA := writeTestCommit(t, local, "pkg/x/x.go", "package x\n", "feat: [BLI-344-LOCAL] local work")

	// 2. Pushed-unmerged commit
	runGitTest(t, local, "checkout", "main")
	runGitTest(t, local, "checkout", "-b", "feat/unmerged-plan344")
	unmergedSHA := writeTestCommit(t, local, "pkg/x/y.go", "package x\n", "feat: [BLI-344-UNMERGED] unmerged work")
	runGitTest(t, local, "push", "-u", "origin", "feat/unmerged-plan344")

	// 3. Squash-merged commit onto origin/main
	runGitTest(t, local, "checkout", "main")
	runGitTest(t, local, "checkout", "-b", "feat/squashed-plan344")
	preSquashSHA := writeTestCommit(t, local, "pkg/x/z.go", "package x\n", "feat: [BLI-344-SQUASH] squash work")
	runGitTest(t, local, "checkout", "main")
	runGitTest(t, local, "merge", "--squash", "feat/squashed-plan344")
	runGitTest(t, local, "commit", "-m", "feat: [BLI-344-SQUASH] squash work (#344)")
	runGitTest(t, local, "push", "origin", "main")

	const planID = "PRI-344-GATE-1"
	makePlan := func() map[string]any {
		return map[string]any{
			objects.FieldKeyID:     planID,
			objects.FieldKeyKind:   objects.KindPriorityPlan,
			objects.FieldKeyStatus: objects.ObjectStatusComplete,
			objects.FieldKeyTitle:  "Plan 344 gate test",
		}
	}
	makeBLI := func(id, branch, sha string, notes string) map[string]any {
		return map[string]any{
			objects.FieldKeyID:              id,
			objects.FieldKeyKind:            objects.KindBacklogItem,
			objects.FieldKeyStatus:          objects.ObjectStatusComplete,
			objects.FieldKeyPriorityPlanRef: planID,
			objects.FieldKeyBranchName:      branch,
			objects.FieldKeyCommitHashes:    []string{sha},
			objects.FieldKeyNotes:           notes,
		}
	}

	cases := []struct {
		name         string
		currentState string
		bli          map[string]any
		wantPass     bool
	}{
		{
			name:         "local-only BLI blocks plan complete",
			currentState: objects.ObjectStatusInProgress,
			bli:          makeBLI("BLI-344-LOCAL", "feat/local-plan344", localSHA, ""),
			wantPass:     false,
		},
		{
			name:         "pushed-unmerged BLI blocks plan complete",
			currentState: objects.ObjectStatusInProgress,
			bli:          makeBLI("BLI-344-UNMERGED", "feat/unmerged-plan344", unmergedSHA, ""),
			wantPass:     false,
		},
		{
			name:         "squash-merged BLI allows plan complete",
			currentState: objects.ObjectStatusInProgress,
			bli:          makeBLI("BLI-344-SQUASH", "feat/squashed-plan344", preSquashSHA, "PR #344"),
			wantPass:     true,
		},
		{
			name:         "already-complete plan is grandfathered",
			currentState: objects.ObjectStatusComplete,
			bli:          makeBLI("BLI-344-LOCAL", "feat/local-plan344", localSHA, ""),
			wantPass:     true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bliID := objects.GetString(tc.bli, objects.FieldKeyID)
			opts := &ValidationOptions{
				ProjectRoot:       local,
				CurrentState:      tc.currentState,
				ValidateLifecycle: true,
				DependentsLookup: func(id string) []string {
					if id == planID {
						return []string{bliID}
					}
					return nil
				},
				ObjectStatusLookup: func(id string) (string, error) {
					if id == bliID {
						return objects.ObjectStatusComplete, nil
					}
					return "", os.ErrNotExist
				},
				ObjectLookup: func(id string) (map[string]any, error) {
					if id == bliID {
						return tc.bli, nil
					}
					return nil, os.ErrNotExist
				},
			}
			errs, _ := gv.ValidateLifecycleState(t.Context(), objects.KindPriorityPlan, objects.ObjectStatusComplete, tc.currentState, makePlan(), opts)
			if tc.wantPass && len(errs) > 0 {
				t.Fatalf("expected pass, got errors: %+v", errs)
			}
			if !tc.wantPass && len(errs) == 0 {
				t.Fatalf("expected plan complete to fail closed for %s", tc.name)
			}
		})
	}
}
