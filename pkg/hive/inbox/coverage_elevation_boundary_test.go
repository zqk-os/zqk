package inbox

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type storageCtxAlias = pkgctx.StorageContext

type failingInboxStorage struct {
	storage.ObjectStorageProvider
	existsVal bool
	existsErr error
	createErr error
	readObj   map[string]any
	readErr   error
	updateErr error
	listRes   *storage.QueryResult
	listErr   error
}

func (f *failingInboxStorage) Exists(_ context.Context, _ *pkgctx.SecurityContext, _ string) (bool, error) {
	return f.existsVal, f.existsErr
}

func (f *failingInboxStorage) Create(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
	return f.createErr
}

func (f *failingInboxStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, _ string) (map[string]any, error) {
	if f.readErr != nil {
		return nil, f.readErr
	}
	return f.readObj, nil
}

func (f *failingInboxStorage) Update(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ map[string]any) error {
	return f.updateErr
}

func (f *failingInboxStorage) List(_ context.Context, _ *pkgctx.SecurityContext, _ *storageCtxAlias, _ storage.ListFilter) (*storage.QueryResult, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.listRes, nil
}

func TestPersistentInbox_OpenReplayAndWriteErrorBoundaries(t *testing.T) {
	// stateDir pointing to an existing regular file must fail EnsureDir deterministically (even as root).
	baseDir := t.TempDir()
	blockerFile := filepath.Join(baseDir, "not-a-dir")
	if err := fileutil.WriteFile(blockerFile, []byte("file"), paths.FilePerm600); err != nil {
		t.Fatalf("write blocker file: %v", err)
	}
	if _, err := NewPersistentInbox(blockerFile); err == nil {
		t.Fatal("expected error when stateDir is a regular file")
	}

	// logPath occupied by a directory must fail OpenFile deterministically on all OSes.
	dirLogDir := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(dirLogDir, "inbox_tde.jsonl"), paths.DirPerm750); err != nil {
		t.Fatalf("mkdir inbox_tde.jsonl: %v", err)
	}
	if _, err := NewPersistentInbox(dirLogDir); err == nil {
		t.Fatal("expected error when inbox_tde.jsonl is a directory")
	}

	// Replay errors (duplicate submit, approving/rejecting missing IDs) must be swallowed cleanly.
	replayDir := t.TempDir()
	wal := strings.Join([]string{
		`{"op":"submit","envelope":{"ID":"env-dup","AgentID":"a1","Intent":"first"}}`,
		`{"op":"submit","envelope":{"ID":"env-dup","AgentID":"a1","Intent":"duplicate"}}`,
		`{"op":"approve","envelope_id":"missing-id"}`,
		`{"op":"reject","envelope_id":"missing-id","reason":"nope"}`,
	}, "\n") + "\n"
	if err := fileutil.WriteFile(filepath.Join(replayDir, "inbox_tde.jsonl"), []byte(wal), paths.FilePerm600); err != nil {
		t.Fatalf("write wal: %v", err)
	}
	pi, err := NewPersistentInbox(replayDir)
	if err != nil {
		t.Fatalf("NewPersistentInbox replay failed: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := pi.Close(); closeErr != nil {
			t.Logf("close replay inbox: %v", closeErr)
		}
	})

	if got, err := pi.Get("env-dup"); err != nil || got.Intent != "first" {
		t.Fatalf("expected original env-dup replayed, got %+v err=%v", got, err)
	}
}

func TestPersistentInbox_OperationAndClosedLogErrorBoundaries(t *testing.T) {
	var nilPI *PersistentInbox
	if err := nilPI.Reject("env-1", "reason"); !errors.Is(err, ErrInboxClosed) {
		t.Fatalf("expected ErrInboxClosed on nil Reject, got %v", err)
	}
	if err := (&PersistentInbox{}).writeEventLocked(TDEEvent{Op: OpSubmit}); !errors.Is(err, ErrInboxClosed) {
		t.Fatalf("expected ErrInboxClosed on writeEventLocked with nil logFile, got %v", err)
	}

	dir := t.TempDir()
	pi, err := NewPersistentInbox(dir)
	if err != nil {
		t.Fatalf("NewPersistentInbox: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := pi.Close(); closeErr != nil {
			t.Logf("close replay inbox: %v", closeErr)
		}
	})

	if err := pi.Submit(TDEEnvelope{ID: "   "}); err == nil {
		t.Fatal("expected blank ID error on PersistentInbox.Submit")
	}
	if err := pi.Approve("missing-approve"); !errors.Is(err, ErrEnvelopeNotFound) {
		t.Fatalf("expected ErrEnvelopeNotFound on Approve, got %v", err)
	}
	if err := pi.Reject("missing-reject", "no"); !errors.Is(err, ErrEnvelopeNotFound) {
		t.Fatalf("expected ErrEnvelopeNotFound on Reject, got %v", err)
	}

	// Closing the underlying file descriptor directly triggers writeEventLocked Write error.
	if err := pi.logFile.Close(); err != nil {
		t.Fatalf("close underlying logFile: %v", err)
	}
	if err := pi.Submit(TDEEnvelope{ID: "env-write-fail", AgentID: "a1"}); err == nil {
		t.Fatal("expected write error when underlying logFile is closed")
	}
}

func TestStorageInbox_ErrorAndMappingBoundaries(t *testing.T) {
	secCtx := pkgctx.NewSystemSecurityContext()
	boom := errors.New("storage failure")

	// Submit blank ID, Exists error, Create error.
	ibxExistsErr := NewStorageInbox(&failingInboxStorage{existsErr: boom}, secCtx)
	if err := ibxExistsErr.Submit(TDEEnvelope{ID: "   "}); err == nil {
		t.Fatal("expected blank ID error on StorageInbox.Submit")
	}
	if err := ibxExistsErr.Submit(TDEEnvelope{ID: "env-1"}); err == nil || !errors.Is(err, boom) {
		t.Fatalf("expected wrapped exists error, got %v", err)
	}

	ibxCreateErr := NewStorageInbox(&failingInboxStorage{createErr: boom}, secCtx)
	if err := ibxCreateErr.Submit(TDEEnvelope{ID: "env-1"}); err == nil || !errors.Is(err, boom) {
		t.Fatalf("expected wrapped create error, got %v", err)
	}

	// ListPending error returns nil; multi-envelope list sorts deterministically and maps []any capability_refs.
	ibxListErr := NewStorageInbox(&failingInboxStorage{listErr: boom}, secCtx)
	if got := ibxListErr.ListPending(); got != nil {
		t.Fatalf("expected nil on ListPending error, got %+v", got)
	}

	ibxListOK := NewStorageInbox(&failingInboxStorage{
		listRes: &storage.QueryResult{
			Objects: []map[string]any{
				{
					objects.FieldKeyID:             "env-z",
					objects.FieldKeyStatus:         string(StatusPending),
					objects.FieldKeyCapabilityRefs: []any{"cap-1", 42, "cap-2"},
				},
				{
					objects.FieldKeyID:     "env-a",
					objects.FieldKeyStatus: string(StatusPending),
				},
			},
		},
	}, secCtx)
	pending := ibxListOK.ListPending()
	if len(pending) != 2 || pending[0].ID != "env-a" || pending[1].ID != "env-z" {
		t.Fatalf("expected sorted pending [env-a env-z], got %+v", pending)
	}
	if len(pending[1].CapabilityRefs) != 2 || pending[1].CapabilityRefs[0] != "cap-1" || pending[1].CapabilityRefs[1] != "cap-2" {
		t.Fatalf("expected []any capability_refs decoded to [cap-1 cap-2], got %v", pending[1].CapabilityRefs)
	}

	// Update error on Approve and Reject.
	ibxUpdErr := NewStorageInbox(&failingInboxStorage{
		readObj:   map[string]any{objects.FieldKeyID: "env-1", objects.FieldKeyStatus: string(StatusPending)},
		updateErr: boom,
	}, secCtx)
	if err := ibxUpdErr.Approve("env-1"); err == nil || !errors.Is(err, boom) {
		t.Fatalf("expected wrapped update error on Approve, got %v", err)
	}
	if err := ibxUpdErr.Reject("env-1", "denied"); err == nil || !errors.Is(err, boom) {
		t.Fatalf("expected wrapped update error on Reject, got %v", err)
	}
}
