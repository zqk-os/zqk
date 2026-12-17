package storage_test

import (
	"context"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

func TestStreamBacked_Update_StripsChainEnvelopeFieldsUnderStrictValidation(t *testing.T) {
	enableStreamStorageForTest(t)
	projectRoot, str, secCtx := setupStreamBackedObjectStorageTest(t)

	storage.BuildPathAliasCacheForProject(projectRoot)
	fos, ok := str.(*storage.FileObjectStorage)
	if !ok {
		t.Fatalf("expected *storage.FileObjectStorage, got %T", str)
	}

	ctx := pkgctx.NewSystemContext()
	sessID := "ZQK-90001"
	sessObj := map[string]any{
		objects.FieldKeyID:            sessID,
		objects.FieldKeyKind:          objects.KindZqkSession,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyStatus:        "active",
		objects.FieldKeyTitle:         "Agent worker session",
		objects.FieldKeyAccountID:     pkgctx.SystemAccountID,
		objects.FieldKeySessionType:   "agent_worker",
		objects.FieldKeyAgentID:       "cursor-tpm",
	}
	if err := fos.Create(ctx, secCtx, sessObj); err != nil {
		t.Fatalf("Create stream-backed zqk_session: %v", err)
	}

	// Raw segment read includes chain envelope fields stamped by attachStreamChainFields.
	readBack, err := fos.Read(ctx, secCtx, sessID)
	if err != nil {
		t.Fatalf("Read stream-backed zqk_session: %v", err)
	}
	if objects.GetString(readBack, storage.StreamFieldEntryHash) == "" {
		t.Fatalf("expected raw stream record to carry %s", storage.StreamFieldEntryHash)
	}

	// Updating status under strict validation must succeed without tripping on
	// stream-chain envelope fields (entry_hash, prev_hash, signer).
	if err := fos.Update(ctx, secCtx, sessID, map[string]any{
		objects.FieldKeyStatus: "completed",
	}); err != nil {
		t.Fatalf("Update stream-backed zqk_session status failed: %v", err)
	}

	updated, err := fos.Read(ctx, secCtx, sessID)
	if err != nil {
		t.Fatalf("Read updated zqk_session: %v", err)
	}
	if got := objects.GetString(updated, objects.FieldKeyStatus); got != "completed" {
		t.Fatalf("updated status = %q, want completed", got)
	}

	// Explicitly passing an envelope field as a caller update must still fail closed.
	err = fos.Update(context.Background(), secCtx, sessID, map[string]any{
		storage.StreamFieldEntryHash: "tampered",
	})
	if err == nil || !strings.Contains(err.Error(), storage.StreamFieldEntryHash) {
		t.Fatalf("expected strict validation error when caller supplies %s in updates, got: %v", storage.StreamFieldEntryHash, err)
	}
}
