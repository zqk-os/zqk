package mutate

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/mutation"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

type errReader struct {
	err error
}

func (r errReader) Read(_ []byte) (int, error) {
	return 0, r.err
}

type stubMutateStorage struct {
	storage.ObjectStorageProvider
	readFn   func(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error)
	createFn func(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error
	updateFn func(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, updates map[string]any) error
	deleteFn func(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, cascade bool) error
}

func (s *stubMutateStorage) Read(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if s.readFn != nil {
		return s.readFn(ctx, secCtx, id)
	}
	return nil, errors.New("not found")
}

func (s *stubMutateStorage) Create(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error {
	if s.createFn != nil {
		return s.createFn(ctx, secCtx, obj)
	}
	return nil
}

func (s *stubMutateStorage) Update(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, updates map[string]any) error {
	if s.updateFn != nil {
		return s.updateFn(ctx, secCtx, id, updates)
	}
	return nil
}

func (s *stubMutateStorage) Delete(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, cascade bool) error {
	if s.deleteFn != nil {
		return s.deleteFn(ctx, secCtx, id, cascade)
	}
	return nil
}

func newMutateCmdWithStubStorage(t *testing.T, st storage.ObjectStorageProvider) *cobra.Command {
	t.Helper()
	tmpDir := t.TempDir()
	cmd := NewMutateCmd()
	ctx := cli.WithStorageProvider(context.Background(), st)
	ctx = pkgctx.WithSecurityContext(ctx, pkgctx.NewTestSecurityContext())
	cmd.SetContext(ctx)
	cli.SetContext(cmd, cli.ContextForProjectRoot(tmpDir))
	return cmd
}

func newProcessorWithStubStorage(t *testing.T, st storage.ObjectStorageProvider) *cli.Processor {
	t.Helper()
	cmd := newMutateCmdWithStubStorage(t, st)
	proc, err := cli.NewProcessor(cmd)
	if err != nil {
		t.Fatalf("cli.NewProcessor failed: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := proc.Close(); closeErr != nil {
			t.Logf("proc close notice: %v", closeErr)
		}
	})
	return proc
}

func TestMutateBoundary_StdinReadErrors(t *testing.T) {
	boom := errors.New("simulated stdin read error")

	for _, args := range [][]string{
		{"--file", "-", "--dry-run"},
		{"-", "--dry-run"},
	} {
		cmd := NewMutateCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetIn(errReader{err: boom})
		cmd.SetArgs(args)

		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "failed to read mutation script from stdin") {
			t.Errorf("args=%v: expected stdin read error, got %v", args, err)
		}
	}
}

func TestMutateBoundary_RollbackPartialCommitAndYAMLOutput(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	// 1. Explicit ROLLBACK TRANSACTION renders ROLLED BACK in table mode.
	rbCmd := NewMutateCmd()
	var rbBuf bytes.Buffer
	rbCmd.SetOut(&rbBuf)
	rbCmd.SetErr(&rbBuf)
	rbCmd.SetArgs([]string{
		`BEGIN TRANSACTION; UPSERT goal { id: "GOAL-RB-01", title: "Rollback Target", status: "originated" }; ROLLBACK TRANSACTION;`,
		"--format", "table",
	})
	if err := rbCmd.Execute(); err != nil {
		t.Fatalf("rollback mutate failed: %v", err)
	}
	if !strings.Contains(rbBuf.String(), "ROLLED BACK") {
		t.Fatalf("expected ROLLED BACK in table output, got:\n%s", rbBuf.String())
	}

	// 2. partial_commit quarantines invalid statement and renders per-receipt (error: ...) in table mode.
	pcCmd := newMutateCmdWithStubStorage(t, &stubMutateStorage{})
	var pcBuf bytes.Buffer
	pcCmd.SetOut(&pcBuf)
	pcCmd.SetErr(&pcBuf)
	pcCmd.SetArgs([]string{
		`BEGIN TRANSACTION ISOLATION LEVEL partial_commit;
		UPSERT backlog_item { title: "Valid Item", priority_tier: "P1", status: "planned" };
		UPSERT backlog_item { title: "Forged Timestamp", created_at: "2020-01-01T00:00:00Z", priority_tier: "P1", status: "planned" };
		COMMIT TRANSACTION;`,
		"--format", "table",
	})
	if err := pcCmd.Execute(); err != nil {
		t.Fatalf("partial_commit mutate failed: %v", err)
	}
	if !strings.Contains(pcBuf.String(), "(error:") {
		t.Fatalf("expected per-receipt error text in table output, got:\n%s", pcBuf.String())
	}

	// 3. YAML output mode emits valid receipt YAML.
	yamlCmd := NewMutateCmd()
	var yamlBuf bytes.Buffer
	yamlCmd.SetOut(&yamlBuf)
	yamlCmd.SetErr(&yamlBuf)
	yamlCmd.SetArgs([]string{
		`BEGIN; UPSERT goal { id: "GOAL-YAML-01", title: "YAML Goal", status: "originated" }; COMMIT;`,
		"--dry-run", "--format", "yaml",
	})
	if err := yamlCmd.Execute(); err != nil {
		t.Fatalf("yaml mutate failed: %v", err)
	}
	if !strings.Contains(yamlBuf.String(), "transactionid:") || !strings.Contains(yamlBuf.String(), "GOAL-YAML-01") {
		t.Fatalf("expected transactionid and GOAL-YAML-01 in YAML output, got:\n%s", yamlBuf.String())
	}
}

func TestMutateBoundary_ObjectResolverSeedsAndHitsEngine(t *testing.T) {
	st := &stubMutateStorage{
		readFn: func(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
			if id == "GOAL-SEED-01" {
				return map[string]any{
					objects.FieldKeyID:    "GOAL-SEED-01",
					objects.FieldKeyKind:  objects.KindGoal,
					objects.FieldKeyTitle: "Existing Goal",
				}, nil
			}
			return nil, errors.New("not found")
		},
	}

	cmd := newMutateCmdWithStubStorage(t, st)
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)

	// Two UPSERTs on the same existing ID: first seeds engine from storage, second hits engine.Get.
	cmd.SetArgs([]string{
		`BEGIN;
		UPSERT goal { id: "GOAL-SEED-01", title: "First Update" };
		UPSERT goal { id: "GOAL-SEED-01", title: "Second Update" };
		COMMIT;`,
		"--dry-run", "--format", "table",
	})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("double upsert dry-run failed: %v\n%s", err, buf.String())
	}
	if !strings.Contains(buf.String(), "DRY-RUN VALIDATED") {
		t.Fatalf("expected DRY-RUN VALIDATED output, got:\n%s", buf.String())
	}
}

func TestMutateBoundary_IsObjectExistsAndPersistErrorPaths(t *testing.T) {
	if isObjectExistsErr(nil) {
		t.Fatalf("expected isObjectExistsErr(nil) == false")
	}
	if isObjectExistsErr(errors.New("validation errors block save")) {
		t.Fatalf("expected non-exists error == false")
	}
	if !isObjectExistsErr(storage.ErrObjectExists) || !isObjectExistsErr(errors.New("object GOAL-1 already exists")) {
		t.Fatalf("expected exists errors == true")
	}

	ctx := context.Background()
	engine := mutation.NewTransactionEngine()
	engine.Seed("GOAL-P1", map[string]any{
		objects.FieldKeyID:    "GOAL-P1",
		objects.FieldKeyKind:  objects.KindGoal,
		objects.FieldKeyTitle: "Persisted Goal",
		"created_at":          "2026-01-01T00:00:00Z",
		"created_by":          "tester",
	})

	updateReceipt := &mutation.ZQLExecutionReceipt{
		Committed: true,
		Receipts: []mutation.DiagnosticReceipt{{
			TargetID:   "GOAL-P1",
			TargetKind: objects.KindGoal,
			Status:     mutation.ReceiptStatusCommitted,
			Action:     mutation.ActionUpdateNode,
		}},
	}

	// 1. Missing security context fails closed immediately.
	if err := persistCommittedMutations(ctx, &cli.Processor{}, engine, updateReceipt); err == nil || !strings.Contains(err.Error(), "missing security context") {
		t.Fatalf("expected missing security context error, got %v", err)
	}

	// 2. Existing object update error strips provenance fields and surfaces wrapped error.
	var capturedUpdates map[string]any
	stUpdateFail := &stubMutateStorage{
		readFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string) (map[string]any, error) {
			return map[string]any{objects.FieldKeyID: "GOAL-P1", objects.FieldKeyKind: objects.KindGoal}, nil
		},
		updateFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string, updates map[string]any) error {
			capturedUpdates = updates
			return errors.New("version conflict")
		},
	}
	procUpdateFail := newProcessorWithStubStorage(t, stUpdateFail)
	err := persistCommittedMutations(ctx, procUpdateFail, engine, updateReceipt)
	if err == nil || !strings.Contains(err.Error(), "failed to update node GOAL-P1") {
		t.Fatalf("expected update node error, got %v", err)
	}
	if _, hasCreatedAt := capturedUpdates["created_at"]; hasCreatedAt {
		t.Fatalf("expected created_at to be stripped without break-glass")
	}

	// 3. Create fallback succeeds via Update when Create reports the object already exists.
	fallbackUpdated := false
	stFallback := &stubMutateStorage{
		readFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string) (map[string]any, error) {
			return nil, errors.New("not found")
		},
		createFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
			return errors.New("already exists")
		},
		updateFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ map[string]any) error {
			fallbackUpdated = true
			return nil
		},
	}
	procFallback := newProcessorWithStubStorage(t, stFallback)
	createReceipt := &mutation.ZQLExecutionReceipt{
		Committed: true,
		Receipts: []mutation.DiagnosticReceipt{{
			TargetID:   "GOAL-P1",
			TargetKind: objects.KindGoal,
			Status:     mutation.ReceiptStatusCommitted,
			Action:     mutation.ActionCreateNode,
		}},
	}
	if err := persistCommittedMutations(ctx, procFallback, engine, createReceipt); err != nil || !fallbackUpdated {
		t.Fatalf("expected create->update fallback success, got err=%v updated=%v", err, fallbackUpdated)
	}

	// 4. Any other create error (here permission denied) returns immediately without fallback Update.
	fallbackCalled := false
	stPermDenied := &stubMutateStorage{
		createFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
			return errors.New("permission denied: viewer")
		},
		updateFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ map[string]any) error {
			fallbackCalled = true
			return nil
		},
	}
	procPerm := newProcessorWithStubStorage(t, stPermDenied)
	if err := persistCommittedMutations(ctx, procPerm, engine, createReceipt); err == nil || !strings.Contains(err.Error(), "failed to create node") || fallbackCalled {
		t.Fatalf("expected permission denied short-circuit, got err=%v fallbackCalled=%v", err, fallbackCalled)
	}
}
