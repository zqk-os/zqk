package system

import (
	"bytes"
	"context"
	"maps"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCov85Init_BuildEvolutionPrompt_SchedulerAndDefaultKinds(t *testing.T) {
	skills := evolveSkillSections{ast: "AST-SKILL", arch: "ARCH-SKILL", brand: "BRAND-SKILL"}
	job := EvolutionCandidate{ID: "SCH-COV85", Name: "stale job", Kind: objects.KindSchedulerJob, Reason: "stale log path"}
	cov85InitAssertContains(t, buildEvolutionPrompt(job, "/cov85/root", "POLICY", 15, skills),
		"System Object Healing", "ID: SCH-COV85", "ARCH-SKILL", "`/cov85/root`")

	fn := EvolutionCandidate{Name: "runBig", Kind: "function", Location: "big.go:10", Reason: "complexity 40"}
	cov85InitAssertContains(t, buildEvolutionPrompt(fn, "/cov85/root", "POLICY", 15, skills),
		"Autonomous Refactoring", "Location: `big.go:10`", "AST-SKILL", "below 15")
}

func TestCov85Init_RunAutonomousSkillRecombination_ReportsNewSkill(t *testing.T) {
	root := cov85InitProject(t, "cmd.system.cov85.init.evolve")
	cmd := &cobra.Command{}
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)
	cmd.SetContext(ctx)

	runAutonomousSkillRecombination(ctx, cmd)
	cov85InitAssertContains(t, buf.String(),
		"Triggering skill recombination",
		"Successfully recombined into new skill: System Architect Healing+Brand Specialist Cleanup")
}

func TestCov85Init_PruneOrphans_WalkBranches(t *testing.T) {
	root := cov85InitProject(t, "cmd.system.cov85.init.prune")
	cmd := &cobra.Command{}
	var out bytes.Buffer
	cmd.SetOut(&out)
	ctx := context.Background()
	if err := pruneOrphans(ctx, t.TempDir(), nil, cmd); err == nil {
		t.Fatal("pruneOrphans without a process directory succeeded, want walk error")
	}

	processDir := filepath.Join(root, paths.ProcessDir)
	internal := filepath.Join(processDir, "_internal", "keep.yaml")
	notes := filepath.Join(processDir, "cov85_scratch", "notes.txt")
	expected := filepath.Join(processDir, "cov85_scratch", "expected.yaml")
	orphan := filepath.Join(processDir, "cov85_scratch", "orphan.yaml")
	for _, path := range []string{internal, notes, expected, orphan} {
		cov85InitWriteFile(t, path, "id: placeholder\n")
	}
	if err := pruneOrphans(ctx, root, map[string]bool{expected: true}, cmd); err != nil {
		t.Fatalf("pruneOrphans: %v\n%s", err, out.String())
	}
	for _, kept := range []string{internal, notes, expected} {
		if !fileutil.Exists(kept) {
			t.Errorf("pruneOrphans removed %s", kept)
		}
	}
	if fileutil.Exists(orphan) {
		t.Errorf("pruneOrphans kept orphan %s\n%s", orphan, out.String())
	}
	cov85InitAssertContains(t, out.String(), "Pruned 1 orphaned files")
}

func TestCov85Init_FindUnresolvedRestoredReferences_NoLookups(t *testing.T) {
	ctx := context.Background()
	goal := map[string]any{objects.FieldKeyID: "GOAL-COV85-A", objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyTitle: "No refs"}
	if got := findUnresolvedRestoredReferences(ctx, nil, []map[string]any{goal}); got != nil {
		t.Errorf("nil provider unresolved = %v, want nil", got)
	}
	if got := findUnresolvedRestoredReferences(ctx, newCov85InitFakeStore(), []map[string]any{goal}); got != nil {
		t.Errorf("object without external refs unresolved = %v, want nil", got)
	}
}

func TestCov85Init_RetentionResultMessages_PreCommitAndUnknownJobs(t *testing.T) {
	r := &EnsureRetentionJobsResult{}
	for _, id := range []string{"SCH-pre-commit-lint", "SCH-pre-commit-policy", "SCH-pre-commit-integrity", "SCH-cov85-unknown"} {
		setResultCreatedByID(r, id, true)
	}
	if !r.PreCommitLintJobCreated || !r.PreCommitPolicyJobCreated || !r.PreCommitIntegrityJobCreated {
		t.Errorf("pre-commit created flags = %+v, want all set", r)
	}
	cov85InitAssertContains(t, buildEnsureResultMessage(r),
		"created pre-commit lint job (SCH-pre-commit-lint)",
		"created pre-commit integrity job (SCH-pre-commit-integrity)",
		"created job (SCH-cov85-unknown)")
}

func TestCov85Init_RetentionTemplateEnvironmentShapes(t *testing.T) {
	cases := []struct {
		name       string
		yaml       string
		wantHasEnv bool
		wantEnv    map[string]any
	}{
		{name: "null env", yaml: "environment_variables: null\n", wantHasEnv: true, wantEnv: map[string]any{}},
		{name: "non-string keys", yaml: "environment_variables:\n  1: one\n  KEY: value\n", wantHasEnv: true, wantEnv: map[string]any{"KEY": "value"}},
		{name: "list env", yaml: "environment_variables: [A=1]\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			schedule, env, hasEnv, command, args, err := parseTemplateSyncFields([]byte(tc.yaml))
			if err != nil || schedule != "" || command != "" || args != nil {
				t.Fatalf("parseTemplateSyncFields = (%q, %q, %v, %v), want only env fields", schedule, command, args, err)
			}
			if hasEnv != tc.wantHasEnv || !maps.Equal(env, tc.wantEnv) {
				t.Errorf("env = (%v, %v), want (%v, %v)", env, hasEnv, tc.wantEnv, tc.wantHasEnv)
			}
		})
	}
	listEnv := map[string]any{objects.FieldKeyEnvironmentVariables: []string{"A=1"}}
	if got := environmentVariablesMapFromObject(listEnv); got != nil {
		t.Errorf("environmentVariablesMapFromObject(list) = %v, want nil", got)
	}
}
