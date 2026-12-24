package eval

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	cliapp "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubEvalStorage struct {
	storage.ObjectStorageProvider
	objs    map[string]map[string]any
	readErr map[string]error
}

func (s *stubEvalStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if err, ok := s.readErr[id]; ok {
		return nil, err
	}
	if obj, ok := s.objs[id]; ok {
		return obj, nil
	}
	return nil, nil
}

func newCmdWithStorage(st storage.ObjectStorageProvider) *cobra.Command {
	parent := &cobra.Command{Use: "root"}
	parent.SetContext(cliapp.WithStorageProvider(context.Background(), st))
	child := &cobra.Command{Use: "sub"}
	parent.AddCommand(child)
	return child
}

func TestEvalBoundary_LoadSkillForReductionFromStorage(t *testing.T) {
	dir := t.TempDir()
	st := &stubEvalStorage{
		objs: map[string]map[string]any{
			"ASK-INSTR": {
				objects.FieldKeyKind:         objects.KindAgentSkill,
				objects.FieldKeyInstructions: "Always verify output.",
				"imported":                   true,
			},
			"ASK-DESC": {
				objects.FieldKeyKind:        objects.KindAgentSkill,
				objects.FieldKeyDescription: "Fallback description text.",
				"source_path":               "skills/external.md",
			},
			"ASK-EMPTY": {
				objects.FieldKeyKind: objects.KindAgentSkill,
			},
			"ASK-NIL": nil,
		},
		readErr: map[string]error{
			"ASK-ERR": errors.New("storage read boom"),
		},
	}

	cmd := newCmdWithStorage(st)

	id, text, imported, err := loadSkillForReduction(cmd, dir, "ASK-INSTR")
	if err != nil || id != "ASK-INSTR" || text != "Always verify output." || !imported {
		t.Fatalf("ASK-INSTR got id=%q text=%q imported=%v err=%v", id, text, imported, err)
	}

	id, text, imported, err = loadSkillForReduction(cmd, dir, "ASK-DESC")
	if err != nil || id != "ASK-DESC" || text != "Fallback description text." || !imported {
		t.Fatalf("ASK-DESC got id=%q text=%q imported=%v err=%v", id, text, imported, err)
	}

	if _, _, _, err := loadSkillForReduction(cmd, dir, "ASK-EMPTY"); err == nil || !strings.Contains(err.Error(), "does not contain instructions") {
		t.Fatalf("expected missing instructions error, got %v", err)
	}

	if _, _, _, err := loadSkillForReduction(cmd, dir, "ASK-NIL"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected nil object not found error, got %v", err)
	}

	if _, _, _, err := loadSkillForReduction(cmd, dir, "ASK-ERR"); err == nil || !strings.Contains(err.Error(), "failed to load skill") {
		t.Fatalf("expected storage read error, got %v", err)
	}

	bare := &cobra.Command{Use: "reduce"}
	if _, _, _, err := loadSkillForReduction(bare, dir, "ASK-UNSET-STORAGE"); err == nil || !strings.Contains(err.Error(), "not found as a file or kernel object") {
		t.Fatalf("expected file/object not found error, got %v", err)
	}
}

func TestEvalBoundary_BuildParityObjectSpecFromStorage(t *testing.T) {
	dir := t.TempDir()
	st := &stubEvalStorage{
		objs: map[string]map[string]any{
			"ASK-STORED": {
				objects.FieldKeyKind:         objects.KindAgentSkill,
				objects.FieldKeyInstructions: "Kernel instructions body",
			},
			"PER-STORED": {
				objects.FieldKeyKind:        objects.KindPersona,
				objects.FieldKeyDescription: "Kernel persona description",
			},
		},
	}

	cmd := newCmdWithStorage(st)

	spec, err := buildParityObjectSpec(cmd, dir, "ASK-STORED", "", "")
	if err != nil {
		t.Fatalf("buildParityObjectSpec ASK-STORED failed: %v", err)
	}
	if spec.ObjectKind != objects.KindAgentSkill || spec.PreparedContextText != "Kernel instructions body" {
		t.Fatalf("unexpected ASK-STORED spec: %+v", spec)
	}

	spec, err = buildParityObjectSpec(cmd, dir, "PER-STORED", "", "")
	if err != nil {
		t.Fatalf("buildParityObjectSpec PER-STORED failed: %v", err)
	}
	if spec.ObjectKind != objects.KindPersona || spec.PreparedContextText != "Kernel persona description" {
		t.Fatalf("unexpected PER-STORED spec: %+v", spec)
	}

	// Direct SKILL.md inside originalDir is resolved as fallback candidate.
	skillDir := t.TempDir()
	directSkill := filepath.Join(skillDir, "SKILL.md")
	if err := fileutil.WriteFile(directSkill, []byte("# Skill\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}
	spec, err = buildParityObjectSpec(&cobra.Command{Use: "parity"}, dir, "ASK-DIRECT", skillDir, "override")
	if err != nil {
		t.Fatalf("buildParityObjectSpec direct SKILL.md failed: %v", err)
	}
	if spec.OriginalEntryPath != directSkill || spec.PreparedContextText != "override" {
		t.Fatalf("unexpected direct SKILL.md spec: %+v", spec)
	}
}

func TestEvalBoundary_ParityAndReduceEdgeFlagsAndErrors(t *testing.T) {
	root, skillsDir, scenarioPath, runsDir := setupParityReduceFixture(t)
	t.Chdir(root)

	preparedPath := filepath.Join(root, "prepared.txt")
	if err := fileutil.WriteFile(preparedPath, []byte("Prepared kernel context\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write prepared context: %v", err)
	}

	// 1. Parity with --prepared-context-file, --min-samples, and --save-gate=false.
	cmd := NewEvalCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{
		"parity",
		"--targets", "SKILL-DEMO",
		"--original-dir", skillsDir,
		"--scenario-set", scenarioPath,
		"--runs-dir", runsDir,
		"--prepared-context-file", preparedPath,
		"--min-samples", "1",
		"--save-gate=false",
		"-f", "yaml",
	})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("parity with prepared context failed: %v", err)
	}
	if !strings.Contains(buf.String(), "SKILL-DEMO") {
		t.Fatalf("expected SKILL-DEMO in parity yaml output:\n%s", buf.String())
	}

	// 2. Parity missing --prepared-context-file fails closed.
	cmdMissingPrep := NewEvalCmd()
	cmdMissingPrep.SetOut(&buf)
	cmdMissingPrep.SetErr(&buf)
	cmdMissingPrep.SetArgs([]string{
		"parity",
		"--targets", "SKILL-DEMO",
		"--original-dir", skillsDir,
		"--scenario-set", scenarioPath,
		"--prepared-context-file", filepath.Join(root, "no-such-prepared.txt"),
	})
	if err := cmdMissingPrep.Execute(); err == nil || !strings.Contains(err.Error(), "failed to read --prepared-context-file") {
		t.Fatalf("expected missing prepared-context-file error, got %v", err)
	}

	// 3. Missing --scenario-set file fails closed across parity and reduce.
	for _, args := range [][]string{
		{"parity", "--targets", "SKILL-DEMO", "--scenario-set", filepath.Join(root, "missing-scenarios.yaml")},
		{"reduce", "--skill", filepath.Join(skillsDir, "SKILL-DEMO.md"), "--scenario-set", filepath.Join(root, "missing-scenarios.yaml")},
	} {
		c := NewEvalCmd()
		c.SetOut(&buf)
		c.SetErr(&buf)
		c.SetArgs(args)
		if err := c.Execute(); err == nil {
			t.Errorf("args=%v: expected scenario load error", args)
		}
	}

	// 4. Reduce missing --candidate-file and unknown --skill fail closed.
	cmdBadCand := NewEvalCmd()
	cmdBadCand.SetOut(&buf)
	cmdBadCand.SetErr(&buf)
	cmdBadCand.SetArgs([]string{
		"reduce",
		"--skill", filepath.Join(skillsDir, "SKILL-DEMO.md"),
		"--scenario-set", scenarioPath,
		"--candidate-file", filepath.Join(root, "no-such-candidate.md"),
	})
	if err := cmdBadCand.Execute(); err == nil || !strings.Contains(err.Error(), "failed to read --candidate-file") {
		t.Fatalf("expected missing candidate-file error, got %v", err)
	}

	cmdBadSkill := NewEvalCmd()
	cmdBadSkill.SetOut(&buf)
	cmdBadSkill.SetErr(&buf)
	cmdBadSkill.SetArgs([]string{
		"reduce",
		"--skill", "ASK-DOES-NOT-EXIST-ANYWHERE",
		"--scenario-set", scenarioPath,
	})
	if err := cmdBadSkill.Execute(); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected unknown skill error, got %v", err)
	}
}

func TestEvalBoundary_SessionLookupAndScrutinyHelpers(t *testing.T) {
	// 1. sessionExistsReadOnlyOnDisk edge cases: empty inputs and real file on disk.
	if sessionExistsReadOnlyOnDisk("", "CVS-1") || sessionExistsReadOnlyOnDisk(t.TempDir(), "") {
		t.Fatalf("expected false for empty root or sessionID")
	}

	root := t.TempDir()
	sessDir := filepath.Join(root, paths.ProjectDataDir, "process", objects.GetDirectoryFromKind(objects.KindConvergenceSession))
	if err := fileutil.MkdirAll(sessDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir convergence_sessions: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(sessDir, "CVS-DISK-01.yaml"), []byte("id: CVS-DISK-01\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write disk session: %v", err)
	}
	if !sessionExistsReadOnlyOnDisk(root, "CVS-DISK-01") {
		t.Fatalf("expected sessionExistsReadOnlyOnDisk to find CVS-DISK-01.yaml")
	}

	// validateMatrixSessionExists succeeds via on-disk fallback and fails on nil storage object.
	bare := &cobra.Command{Use: "matrix"}
	if err := validateMatrixSessionExists(bare, root, "CVS-DISK-01"); err != nil {
		t.Fatalf("expected on-disk session validation to succeed, got %v", err)
	}

	nilStCmd := newCmdWithStorage(&stubEvalStorage{objs: map[string]map[string]any{"CVS-NIL": nil}})
	if err := validateMatrixSessionExists(nilStCmd, root, "CVS-NIL"); err == nil || !strings.Contains(err.Error(), "object not found") {
		t.Fatalf("expected object not found error for nil storage object, got %v", err)
	}

	// 2. parseScrutinyLogs skips missing files, malformed jsonl, and unrelated extensions.
	logDir := t.TempDir()
	badJSONL := filepath.Join(logDir, "corrupt.jsonl")
	if err := fileutil.WriteFile(badJSONL, []byte("{not-json\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write bad jsonl: %v", err)
	}
	ignoredTxt := filepath.Join(logDir, "notes.txt")
	if err := fileutil.WriteFile(ignoredTxt, []byte("plain text"), paths.FilePerm644); err != nil {
		t.Fatalf("write txt: %v", err)
	}
	interactions := parseScrutinyLogs([]string{
		filepath.Join(logDir, "nonexistent.jsonl"),
		badJSONL,
		ignoredTxt,
	}, "model-x")
	if len(interactions) != 0 {
		t.Fatalf("expected 0 interactions from missing/corrupt/ignored files, got %d", len(interactions))
	}

	// 3. Bare command flag-parse errors fail closed deterministically.
	bareCmd := &cobra.Command{Use: "bare"}
	if err := runEvalParity(bareCmd, nil); err == nil || !strings.Contains(err.Error(), "failed to parse") {
		t.Fatalf("expected parity flag parse error on bare cmd, got %v", err)
	}
	if err := runEvalReduce(bareCmd, nil); err == nil || !strings.Contains(err.Error(), "failed to parse") {
		t.Fatalf("expected reduce flag parse error on bare cmd, got %v", err)
	}
	if err := runLLMScrutiny(bareCmd, nil); err == nil || !strings.Contains(err.Error(), "failed to parse") {
		t.Fatalf("expected scrutiny flag parse error on bare cmd, got %v", err)
	}
	if err := newRunCmd().RunE(bareCmd, nil); err == nil || !strings.Contains(err.Error(), "failed to parse") {
		t.Fatalf("expected run flag parse error on bare cmd, got %v", err)
	}
	if err := newMatrixCmd().RunE(bareCmd, nil); err == nil || !strings.Contains(err.Error(), "failed to parse") {
		t.Fatalf("expected matrix flag parse error on bare cmd, got %v", err)
	}

	// 4. resolveRoot falls back cleanly when command has no CLI context.
	if got := resolveRoot(bareCmd); strings.TrimSpace(got) == "" {
		t.Fatalf("expected non-empty fallback root from resolveRoot")
	}
}
