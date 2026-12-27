package system

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var errSeatStoreRefused = errors.New("seat store refused the write")

// failingSeatStorage refuses Create for failCreateKind and Update for failUpdateID.
type failingSeatStorage struct {
	*memIdentityStorage
	failCreateKind string
	failUpdateID   string
}

func (f *failingSeatStorage) Create(ctx context.Context, sec *pkgctx.SecurityContext, obj map[string]any) error {
	if objects.GetString(obj, objects.FieldKeyKind) == f.failCreateKind {
		return errSeatStoreRefused
	}
	return f.memIdentityStorage.Create(ctx, sec, obj)
}

func (f *failingSeatStorage) Update(ctx context.Context, sec *pkgctx.SecurityContext, id string, updates map[string]any) error {
	if id == f.failUpdateID {
		return errSeatStoreRefused
	}
	return f.memIdentityStorage.Update(ctx, sec, id, updates)
}

func TestEnsurePerSeatAgentAccounts_StorageFailuresAreReturned(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name  string
		store func() *failingSeatStorage
		want  string
	}{
		{"role create refused", func() *failingSeatStorage {
			return &failingSeatStorage{memIdentityStorage: newMemIdentityStorage(), failCreateKind: objects.KindRole}
		}, "create agent seat role " + defaultAgentSeatRoleID},
		{"account create refused", func() *failingSeatStorage {
			return &failingSeatStorage{memIdentityStorage: newMemIdentityStorage(), failCreateKind: objects.KindAccount}
		}, "create agent seat account ACC-AGENT-OSS-OLLAMA"},
		{"write-star role converge refused", func() *failingSeatStorage {
			mem := newMemIdentityStorage()
			mem.objs[defaultAgentSeatRoleID] = map[string]any{objects.FieldKeyPermissions: []string{permWriteStar}}
			return &failingSeatStorage{memIdentityStorage: mem, failUpdateID: defaultAgentSeatRoleID}
		}, "converge agent seat role"},
		{"admin account converge refused", func() *failingSeatStorage {
			mem := newMemIdentityStorage()
			mem.objs["ACC-AGENT-OSS-OLLAMA"] = map[string]any{objects.FieldKeyRoles: []string{"admin"}}
			return &failingSeatStorage{memIdentityStorage: mem, failUpdateID: "ACC-AGENT-OSS-OLLAMA"}
		}, "converge agent seat account ACC-AGENT-OSS-OLLAMA"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			accountID, err := EnsureAgentSeatAccountKeepingExisting(ctx, root, tc.store(), "oss-ollama", nil)
			if !errors.Is(err, errSeatStoreRefused) || !strings.Contains(err.Error(), tc.want) || accountID != "" {
				t.Fatalf("seat account = (%q, %v), want an error mentioning %q", accountID, err, tc.want)
			}
			if _, statErr := fileutil.Stat(agentSeatsStatePath(root)); statErr == nil {
				t.Fatal("a failed provisioning must not record seat bindings")
			}
		})
	}
}

func TestEnsureAgentSeatAccountKeepingExisting_RejectsCorruptSeatsState(t *testing.T) {
	root := t.TempDir()
	statePath := agentSeatsStatePath(root)
	if err := fileutil.EnsureDir(filepath.Dir(statePath)); err != nil {
		t.Fatalf("mkdir state: %v", err)
	}
	if err := fileutil.WriteSecureFile(statePath, []byte("{not json")); err != nil {
		t.Fatalf("seed corrupt seats state: %v", err)
	}
	sp := newMemIdentityStorage()
	_, err := EnsureAgentSeatAccountKeepingExisting(context.Background(), root, sp, "oss-ollama", nil)
	if err == nil || !strings.Contains(err.Error(), "read agent seats state") {
		t.Fatalf("err = %v, want the corrupt seats state refused rather than overwritten", err)
	}
	if len(sp.objs) != 0 {
		t.Fatalf("corrupt seats state must not provision anything; storage has %d objects", len(sp.objs))
	}
}

func TestEnsurePerSeatAgentAccounts_StateDirBlocked(t *testing.T) {
	root := t.TempDir()
	if err := fileutil.EnsureDir(filepath.Join(root, paths.ProjectDataDir)); err != nil {
		t.Fatalf("mkdir data dir: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(root, paths.ProjectDataDir, paths.StateDir), []byte("blocker\n")); err != nil {
		t.Fatalf("seed state blocker: %v", err)
	}
	created, _, err := EnsurePerSeatAgentAccounts(context.Background(), root, newMemIdentityStorage(), []string{"oss-ollama"}, nil)
	if err == nil || !strings.Contains(err.Error(), "create agent seats state dir") {
		t.Fatalf("err = %v, want a state-dir failure", err)
	}
	if len(created) != 1 || created[0] != "ACC-AGENT-OSS-OLLAMA" {
		t.Fatalf("created = %v, want the account reported even though the binding write failed", created)
	}
}
