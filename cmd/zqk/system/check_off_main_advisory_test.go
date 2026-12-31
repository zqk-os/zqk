package system

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

func runCheckGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := testkit.ManagedCommand(t, t.Context(), "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %s: %s", strings.Join(args, " "), string(out))
	return strings.TrimSpace(string(out))
}

func commitCheckFile(t *testing.T, dir, rel, content, msg string) string {
	t.Helper()
	full := filepath.Join(dir, rel)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(full), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(full, []byte(content), paths.FilePerm644))
	runCheckGit(t, dir, "add", "-A")
	runCheckGit(t, dir, "commit", "-m", msg)
	return runCheckGit(t, dir, "rev-parse", "HEAD")
}

func TestCheckOffMainEvidenceAdvisory_LocalVsSquashMergedPR(t *testing.T) {
	bare := t.TempDir()
	runCheckGit(t, bare, "init", "--bare", "-b", "main")
	local := t.TempDir()
	runCheckGit(t, local, "clone", bare, ".")
	runCheckGit(t, local, "checkout", "-B", "main")
	runCheckGit(t, local, "config", "user.email", "test@example.com")
	runCheckGit(t, local, "config", "user.name", "test")
	commitCheckFile(t, local, "README.md", "init\n", "chore: init")
	runCheckGit(t, local, "push", "-u", "origin", "main")

	// Off-main local branch commit
	runCheckGit(t, local, "checkout", "-b", "feat/stranded-check")
	localSHA := commitCheckFile(t, local, "pkg/s/a.go", "package s\n", "feat: [BLI-CHK-OFF] stranded")

	// Squash-merged via PR #55
	runCheckGit(t, local, "checkout", "main")
	runCheckGit(t, local, "checkout", "-b", "feat/squashed-check")
	preSquashSHA := commitCheckFile(t, local, "pkg/s/b.go", "package s\n", "feat: squashed check work")
	runCheckGit(t, local, "checkout", "main")
	runCheckGit(t, local, "merge", "--squash", "feat/squashed-check")
	runCheckGit(t, local, "commit", "-m", "feat: squashed check work (#55)")
	runCheckGit(t, local, "push", "origin", "main")

	bliOff := map[string]any{
		objects.FieldKeyID:              "BLI-CHK-OFF",
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyStatus:          objects.ObjectStatusComplete,
		objects.FieldKeyPriorityPlanRef: "PRI-CHK-OFF",
		objects.FieldKeyBranchName:      "feat/stranded-check",
		objects.FieldKeyCommitHashes:    []string{localSHA},
	}
	bliSquashed := map[string]any{
		objects.FieldKeyID:              "BLI-CHK-SQUASH",
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyStatus:          objects.ObjectStatusComplete,
		objects.FieldKeyPriorityPlanRef: "PRI-CHK-SQUASH",
		objects.FieldKeyBranchName:      "feat/squashed-check",
		objects.FieldKeyNotes:           "PR #55",
		objects.FieldKeyCommitHashes:    []string{preSquashSHA},
	}
	planOff := map[string]any{
		objects.FieldKeyID:     "PRI-CHK-OFF",
		objects.FieldKeyKind:   objects.KindPriorityPlan,
		objects.FieldKeyStatus: objects.ObjectStatusComplete,
	}
	planSquashed := map[string]any{
		objects.FieldKeyID:     "PRI-CHK-SQUASH",
		objects.FieldKeyKind:   objects.KindPriorityPlan,
		objects.FieldKeyStatus: objects.ObjectStatusComplete,
	}

	opts := &validation.ValidationOptions{
		ProjectRoot: local,
		DependentsLookup: func(id string) []string {
			switch id {
			case "PRI-CHK-OFF":
				return []string{"BLI-CHK-OFF"}
			case "PRI-CHK-SQUASH":
				return []string{"BLI-CHK-SQUASH"}
			default:
				return nil
			}
		},
		ObjectLookup: func(id string) (map[string]any, error) {
			switch id {
			case "BLI-CHK-OFF":
				return bliOff, nil
			case "BLI-CHK-SQUASH":
				return bliSquashed, nil
			case "PRI-CHK-OFF":
				return planOff, nil
			case "PRI-CHK-SQUASH":
				return planSquashed, nil
			default:
				return nil, os.ErrNotExist
			}
		},
	}

	// Off-main plan emits Tier 2 non-blocking advisory
	issuesPlanOff := checkPostValidationInvariants(&parser.ParsedObject{ID: "PRI-CHK-OFF"}, objects.KindPriorityPlan, objects.ObjectStatusComplete, planOff, opts)
	require.Len(t, issuesPlanOff, 1)
	assert.Equal(t, 2, issuesPlanOff[0].Tier)
	assert.Equal(t, "evidence_integrity", issuesPlanOff[0].Category)
	assert.Contains(t, issuesPlanOff[0].Message, "BLI-CHK-OFF")
	assert.Contains(t, issuesPlanOff[0].FixCommand, "origin/main")

	// Off-main BLI emits Tier 2 non-blocking advisory
	issuesBLIOff := checkPostValidationInvariants(&parser.ParsedObject{ID: "BLI-CHK-OFF"}, objects.KindBacklogItem, objects.ObjectStatusComplete, bliOff, opts)
	require.Len(t, issuesBLIOff, 1)
	assert.Equal(t, 2, issuesBLIOff[0].Tier)
	assert.Equal(t, "evidence_integrity", issuesBLIOff[0].Category)

	// Squash-merged via PR #55 produces zero advisories
	issuesPlanSquash := checkPostValidationInvariants(&parser.ParsedObject{ID: "PRI-CHK-SQUASH"}, objects.KindPriorityPlan, objects.ObjectStatusComplete, planSquashed, opts)
	assert.Empty(t, issuesPlanSquash)
	issuesBLISquash := checkPostValidationInvariants(&parser.ParsedObject{ID: "BLI-CHK-SQUASH"}, objects.KindBacklogItem, objects.ObjectStatusComplete, bliSquashed, opts)
	assert.Empty(t, issuesBLISquash)
}
