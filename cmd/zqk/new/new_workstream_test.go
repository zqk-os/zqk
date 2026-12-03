package newcmd

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/cmd/zqk/object"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

func TestNewWorkstream_MintsPromotableDefaults(t *testing.T) {
	testRoot := setupRelationalFlagsTestEnv(t)

	// Seed ACC-SYSTEM account in CAS (present in initialized ZQK workspaces).
	sp, err := storage.NewFileObjectStorage(testRoot)
	if err != nil {
		t.Fatalf("init storage: %v", err)
	}
	if err := sp.Create(pkgctx.WithPromoteOnCreate(context.Background()), pkgctx.NewSystemSecurityContext(), map[string]any{
		objects.FieldKeyID:          "ACC-SYSTEM",
		objects.FieldKeyKind:        objects.KindAccount,
		objects.FieldKeyTitle:       "System Account",
		objects.FieldKeyDescription: "Built-in system account for workstream ownership.",
		objects.FieldKeyStatus:      "active",
	}); err != nil {
		t.Fatalf("seed ACC-SYSTEM: %v", err)
	}

	var buf bytes.Buffer
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)

	cmd := NewNewCmd()
	cmd.SetContext(ctx)
	cmd.SetArgs([]string{
		objects.KindWorkstream,
		"--title", "Core Kernel Stability Track",
		"--description", "Tracks core kernel stability and CLI ergonomics fixes for v0.9.0.",
	})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("new workstream failed: %v", err)
	}

	ws := readLatestDraft(t, testRoot, objects.KindWorkstream)
	wsID, _ := ws[objects.FieldKeyID].(string)
	if wsID == "" {
		t.Fatal("expected non-empty workstream ID")
	}
	ownerRef, _ := ws[objects.FieldKeyOwnerRef].(string)
	if !strings.HasPrefix(ownerRef, "ACC-") {
		t.Fatalf("expected workstream owner_ref to start with ACC-, got %q", ownerRef)
	}
	entryPoint, _ := ws[objects.FieldKeyEntryPoint].(string)
	if strings.TrimSpace(entryPoint) == "" {
		t.Fatalf("expected non-empty workstream entry_point, got %q", entryPoint)
	}

	// Promote the freshly minted workstream to verify it is immediately promotable (#1347).
	var promoteOut bytes.Buffer
	promoteCmd := object.NewPromoteCmd()
	promoteCmd.SetOut(&promoteOut)
	promoteCmd.SetErr(&promoteOut)
	promoteCmd.SetArgs([]string{wsID})
	if err := promoteCmd.Execute(); err != nil {
		t.Fatalf("expected freshly minted workstream %s to be promotable, got error: %v", wsID, err)
	}
	if !storage.CasBackedObjectID(testRoot, objects.KindWorkstream, wsID) {
		t.Fatalf("expected promoted workstream %s to be materialized in CAS", wsID)
	}
}

func TestNewWorkstream_RejectsInvalidOwnerAtMintTime(t *testing.T) {
	testRoot := setupRelationalFlagsTestEnv(t)

	var buf bytes.Buffer
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)

	cmd := NewNewCmd()
	cmd.SetContext(ctx)
	cmd.SetArgs([]string{
		objects.KindWorkstream,
		"--title", "Invalid Owner Workstream",
		"--description", "Workstream attempting to set persona ID as owner_ref.",
		"--owner", "PER-COMMUNITY-TPM",
	})
	err := cmd.Execute()
	if err == nil {
		t.Fatal("expected mint-time error for --owner PER-COMMUNITY-TPM, got nil")
	}
	if !strings.Contains(err.Error(), "must start with ACC-") {
		t.Fatalf("expected 'must start with ACC-' error, got: %v", err)
	}
	if drafts, _ := storage.ListObjectDraftPlaneIDs(testRoot, objects.KindWorkstream); len(drafts) != 0 {
		t.Fatalf("expected no draft workstream created on invalid --owner, got %v", drafts)
	}
}
