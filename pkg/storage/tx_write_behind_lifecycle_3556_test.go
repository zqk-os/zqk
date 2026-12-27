package storage

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// transitionRecorder captures lifecycle hook calls (the lifecycle WAL feed) per object id.
type transitionRecorder struct {
	mu   sync.Mutex
	byID map[string][]string
}

func installTransitionRecorder(t *testing.T) *transitionRecorder {
	t.Helper()
	rec := &transitionRecorder{byID: map[string][]string{}}
	SetLifecycleHookHandler(func(_ context.Context, _, from, to string, obj map[string]any) error {
		if from == emptyValue || from == to {
			return nil
		}
		rec.mu.Lock()
		defer rec.mu.Unlock()
		id := objects.GetString(obj, objects.FieldKeyID)
		rec.byID[id] = append(rec.byID[id], from+"->"+to)
		return nil
	})
	t.Cleanup(func() { SetLifecycleHookHandler(nil) })
	return rec
}

func (r *transitionRecorder) transitions(id string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.byID[id])
}

func newTransitionTestStorage(t *testing.T, open func(string) (*FileObjectStorage, error)) *FileObjectStorage {
	t.Helper()
	tmpDir := t.TempDir()
	t.Setenv(zqkenv.TestRoot().Name(), tmpDir)
	setupTestRootLikeSetupTestEnvironmentWithSpecsOrSkip(t, tmpDir)
	st, err := open(tmpDir)
	require.NoError(t, err)
	t.Cleanup(func() {
		if err := RunProjectTestTeardown(TempProjectTeardown(tmpDir, st)); err != nil {
			t.Logf("project test teardown: %v", err)
		}
	})
	return st
}

func newWriteBehindStorageForTransitions(t *testing.T) *FileObjectStorage {
	t.Helper()
	st := newTransitionTestStorage(t, func(root string) (*FileObjectStorage, error) { return NewFileObjectStorage(root) })
	require.NotNil(t, st.loadWriteBuffer(), "write-behind buffer must be enabled")
	require.NotNil(t, st.loadWAL(), "write-behind WAL must be enabled")
	return st
}

func createBacklogItemForTransitions(t *testing.T, st *FileObjectStorage, id string) {
	t.Helper()
	ctx := pkgctx.WithCacheUpdate(pkgctx.NewSystemContext(), id, objects.KindBacklogItem, "")
	require.NoError(t, st.Create(ctx, pkgctx.NewSystemSecurityContext(), minimalBacklogItemForWriteBehind(id)))
}

// txSetStatus mirrors agent sync-loop applyStateMutation: a status write inside a storage transaction.
func txSetStatus(t *testing.T, st *FileObjectStorage, id, status string) error {
	t.Helper()
	ctx := pkgctx.NewSystemContext()
	tx, err := st.BeginTransaction(ctx)
	require.NoError(t, err)
	if err := tx.Update(ctx, pkgctx.NewSystemSecurityContext(), id, map[string]any{objects.FieldKeyStatus: status}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func drainWriteBehindStorage(t *testing.T, st *FileObjectStorage) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	require.NoError(t, st.Shutdown(ctx))
}

func readStatus(t *testing.T, st *FileObjectStorage, id string) string {
	t.Helper()
	obj, err := st.Read(pkgctx.NewSystemContext(), pkgctx.NewSystemSecurityContext(), id)
	require.NoError(t, err)
	return objects.GetString(obj, objects.FieldKeyStatus)
}

// TestTxWriteBehind_StatusTransitionsJournalInOrder_3556 reproduces GH #3556: two status writes made
// through storage transactions (agent sync-loop pending_verification -> in_progress -> implemented)
// must each reach the lifecycle hook once, in order, with nothing journaled at flush time.
func TestTxWriteBehind_StatusTransitionsJournalInOrder_3556(t *testing.T) {
	st := newWriteBehindStorageForTransitions(t)
	rec := installTransitionRecorder(t)
	id := "BLI-WB-3556-ORDER"
	createBacklogItemForTransitions(t, st, id)

	require.NoError(t, txSetStatus(t, st, id, objects.ObjectStatusPlanned))
	require.NoError(t, txSetStatus(t, st, id, objects.ObjectStatusDeferred))
	drainWriteBehindStorage(t, st)

	assert.Equal(t, []string{
		objects.ObjectStatusExploring + "->" + objects.ObjectStatusPlanned,
		objects.ObjectStatusPlanned + "->" + objects.ObjectStatusDeferred,
	}, rec.transitions(id))
}

type refuseStatusAdapter struct {
	kind   string
	status string
}

func (a refuseStatusAdapter) Kind() string { return a.kind }

func (a refuseStatusAdapter) Process(_ context.Context, _ *KindProcessorContext, obj map[string]any) error {
	if objects.GetString(obj, objects.FieldKeyStatus) == a.status {
		return errors.New("test gate refused " + a.status)
	}
	return nil
}

// TestTxWriteBehind_StatusTransitionRunsKindGate_3556 proves a transactional status write runs the kind
// processors that FileObjectStorage.Update runs (the agent_task commit-evidence gate is one of them).
func TestTxWriteBehind_StatusTransitionRunsKindGate_3556(t *testing.T) {
	st := newWriteBehindStorageForTransitions(t)
	rec := installTransitionRecorder(t)
	id := "BLI-WB-3556-GATE"
	createBacklogItemForTransitions(t, st, id)
	st.GetKindProcessors().Register(refuseStatusAdapter{kind: objects.KindBacklogItem, status: objects.ObjectStatusPlanned})

	err := txSetStatus(t, st, id, objects.ObjectStatusPlanned)
	require.ErrorContains(t, err, "test gate refused")
	assert.Equal(t, objects.ObjectStatusExploring, readStatus(t, st, id))
	assert.Empty(t, rec.transitions(id))
}

// TestWriteBehindFlush_DoesNotJournalFromBufferOverlay_3556 covers the recurrence in GH #3556: when a
// later op for the same object is still buffered, the flush read sees that later state, so comparing
// it with the op being applied journaled a reversed transition (implemented -> in_progress).
func TestWriteBehindFlush_DoesNotJournalFromBufferOverlay_3556(t *testing.T) {
	st := newTransitionTestStorage(t, NewFileObjectStorageForTest)
	id := "BLI-WB-3556-OVERLAY"
	createBacklogItemForTransitions(t, st, id)
	rec := installTransitionRecorder(t)

	buf := NewObjectWriteBuffer()
	st.storeWriteBuffer(buf)
	buf.Enqueue("update", objects.KindBacklogItem, id, 2, backlogItemYAMLWithStatus(t, id, objects.ObjectStatusDeferred))

	older := backlogItemYAMLWithStatus(t, id, objects.ObjectStatusPlanned)
	require.NoError(t, st.applyUpdateFromBuffer(pkgctx.NewSystemContext(), id, objects.KindBacklogItem, older, pkgctx.NewSystemSecurityContext()))
	assert.Empty(t, rec.transitions(id), "flush must not journal a transition read from the buffer overlay")
}

func backlogItemYAMLWithStatus(t *testing.T, id, status string) []byte {
	t.Helper()
	obj := minimalBacklogItemForWriteBehind(id)
	obj[objects.FieldKeyStatus] = status
	data, err := yaml.Marshal(obj)
	require.NoError(t, err)
	return data
}

func gitCommitForGate(t *testing.T, dir string) string {
	t.Helper()
	run := func(args ...string) string {
		cmd := execwrap.CommandContext(context.Background(), "git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, out)
		return strings.TrimSpace(string(out))
	}
	run("init", "-q")
	run("-c", "user.email=gate@example.invalid", "-c", "user.name=gate", "commit", "-q", "--allow-empty", "-m", "evidence")
	return run("rev-parse", "HEAD")
}

// TestAgentTaskProcessorAdapter_CommitEvidence_3556 checks implemented needs commit evidence and that
// the commit_hashes list written by agent orchestrate/CAP counts alongside the singular commit_hash.
func TestAgentTaskProcessorAdapter_CommitEvidence_3556(t *testing.T) {
	dir := t.TempDir()
	head := gitCommitForGate(t, dir)
	kctx := &KindProcessorContext{ProjectRoot: dir}
	adapter := &AgentTaskProcessorAdapter{}
	task := func(fields map[string]any) map[string]any {
		obj := map[string]any{objects.FieldKeyStatus: objects.ObjectStatusImplemented}
		for k, v := range fields {
			obj[k] = v
		}
		return obj
	}

	cases := []struct {
		name    string
		fields  map[string]any
		wantErr string
	}{
		{name: "no evidence", wantErr: "without a valid commit_hash"},
		{name: "singular commit_hash", fields: map[string]any{objects.FieldKeyCommitHash: head}},
		{name: "commit_hashes list", fields: map[string]any{objects.FieldKeyCommitHashes: []any{head}}},
		{name: "empty commit_hashes", fields: map[string]any{objects.FieldKeyCommitHashes: []any{}}, wantErr: "without a valid commit_hash"},
		{name: "unknown hash in list", fields: map[string]any{objects.FieldKeyCommitHashes: []any{head, "0123456789abcdef0123456789abcdef01234567"}}, wantErr: "is not a valid commit"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := adapter.Process(context.Background(), kctx, task(tc.fields))
			if tc.wantErr == emptyValue {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}
