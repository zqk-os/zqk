package system

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/authcred"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type plan361G03StorageContext = pkgctx.StorageContext

type plan361G03ListFailStorage struct {
	*memIdentityStorage
	listErr error
	readErr error
}

func (s *plan361G03ListFailStorage) List(ctx context.Context, sec *pkgctx.SecurityContext, st *plan361G03StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	return s.memIdentityStorage.List(ctx, sec, st, filter)
}

func (s *plan361G03ListFailStorage) Read(ctx context.Context, sec *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if s.readErr != nil {
		return nil, s.readErr
	}
	return s.memIdentityStorage.Read(ctx, sec, id)
}

func plan361G03CreateIdentity(t *testing.T, sp *memIdentityStorage, obj map[string]any) {
	t.Helper()
	if err := sp.Create(context.Background(), pkgctx.NewSystemSecurityContext(), obj); err != nil {
		t.Fatal(err)
	}
}

func TestPlan361G03AgentIdentity_ExtractStringSliceAndWriteStar(t *testing.T) {
	plan361G03Isolate(t)
	if got := extractStringSlice([]string{"admin", "viewer"}); len(got) != 2 || got[0] != "admin" {
		t.Fatalf("[]string slice = %v", got)
	}
	got := extractStringSlice([]any{" admin ", "", 7, "writer"})
	if len(got) != 2 || got[0] != "admin" || got[1] != "writer" {
		t.Fatalf("[]any slice = %v", got)
	}
	if extractStringSlice(12) != nil {
		t.Fatal("non-slice input should return nil")
	}

	ctx := context.Background()
	sp := newMemIdentityStorage()
	plan361G03CreateIdentity(t, sp, map[string]any{
		objects.FieldKeyID: "ACC-ADMIN-G03", objects.FieldKeyKind: objects.KindAccount, objects.FieldKeyRoles: []string{"admin"},
	})
	plan361G03CreateIdentity(t, sp, map[string]any{
		objects.FieldKeyID: "ROL-WRITE-G03", objects.FieldKeyKind: objects.KindRole, objects.FieldKeyPermissions: []any{"write:*"},
	})
	plan361G03CreateIdentity(t, sp, map[string]any{
		objects.FieldKeyID: "ACC-ROLE-G03", objects.FieldKeyKind: objects.KindAccount, objects.FieldKeyRoles: []string{"ROL-WRITE-G03", "ROL-MISSING"},
	})
	plan361G03CreateIdentity(t, sp, map[string]any{
		objects.FieldKeyID: "ROL-STAR-G03", objects.FieldKeyKind: objects.KindRole, objects.FieldKeyPermissions: []string{"*"},
	})
	plan361G03CreateIdentity(t, sp, map[string]any{
		objects.FieldKeyID: "ACC-STAR-G03", objects.FieldKeyKind: objects.KindAccount, objects.FieldKeyRoles: []string{"ROL-STAR-G03"},
	})

	cases := []struct {
		name string
		id   string
		sp   storage.ObjectStorageProvider
		want string
	}{
		{name: "empty", id: "  ", sp: sp, want: ""},
		{name: "system", id: pkgctx.SystemAccountID, sp: sp, want: "system account has implicit write:*"},
		{name: "nil storage", id: "ACC-ADMIN-G03", sp: nil, want: ""},
		{name: "missing", id: "ACC-MISSING", sp: sp, want: ""},
		{name: "admin", id: "ACC-ADMIN-G03", sp: sp, want: "account has admin role (write:*)"},
		{name: "role write star", id: "ACC-ROLE-G03", sp: sp, want: "role ROL-WRITE-G03 grants write:*"},
		{name: "role wildcard", id: "ACC-STAR-G03", sp: sp, want: "role ROL-STAR-G03 grants write:*"},
	}
	for _, tc := range cases {
		if got := accountHasWriteStar(ctx, tc.id, tc.sp); got != tc.want {
			t.Errorf("%s: accountHasWriteStar = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestPlan361G03AgentIdentity_SeatResolutionAndSessions(t *testing.T) {
	root, sp := plan361G03IdentityFixture(t)
	ctx := context.Background()
	plan361G03CreateIdentity(t, sp, map[string]any{
		objects.FieldKeyID: "ACC-SCOPED-G03", objects.FieldKeyKind: objects.KindAccount, objects.FieldKeyRoles: []string{"viewer"},
	})
	plan361G03CreateIdentity(t, sp, map[string]any{
		objects.FieldKeyID: "ACC-ADMIN-G03", objects.FieldKeyKind: objects.KindAccount, objects.FieldKeyRoles: []string{"admin"},
	})

	cache := newAgentIdentityCheckCache(ctx, root, sp)
	if cache.writeStarReason("  ") != "" {
		t.Fatal("blank account should have empty write-star reason")
	}
	if cache.resolveProvisionedSeat("coder") != "" {
		t.Fatal("missing seats file should resolve empty")
	}

	plan361G03WriteSeats(t, root, []AgentSeatBinding{
		{SeatName: "coder", AccountID: "ACC-ADMIN-G03"},
		{SeatName: "reviewer", AccountID: "  "},
		{SeatName: "ops", AccountID: "ACC-SCOPED-G03"},
	})
	cache = newAgentIdentityCheckCache(ctx, root, sp)
	if got := cache.resolveProvisionedSeat("coder"); got != "" {
		t.Fatalf("write-star matching seat should resolve empty, got %q", got)
	}
	if got := cache.resolveProvisionedSeat("coder"); got != "" {
		t.Fatalf("cached write-star seat should stay empty, got %q", got)
	}
	if got := cache.resolveProvisionedSeat("ops"); got != "ACC-SCOPED-G03" {
		t.Fatalf("scoped matching seat = %q", got)
	}
	if got := cache.resolveProvisionedSeat("unmatched"); got != "ACC-SCOPED-G03" {
		t.Fatalf("fallback scoped seat = %q", got)
	}

	plan361G03WriteSeats(t, root, []AgentSeatBinding{{SeatName: "coder", AccountID: "ACC-ADMIN-G03"}})
	cache = newAgentIdentityCheckCache(ctx, root, sp)
	if got := cache.resolveProvisionedSeat("nobody"); got != "" {
		t.Fatalf("all write-star seats should resolve empty, got %q", got)
	}

	if isActiveAgentSession(map[string]any{objects.FieldKeyStatus: "completed"}) {
		t.Fatal("completed session must not be active")
	}
	if !isActiveAgentSession(map[string]any{objects.FieldKeyStatus: "active", objects.FieldKeyHostSessionID: "host-1"}) {
		t.Fatal("active host session should count as agent session")
	}
}

func TestPlan361G03AgentIdentity_ResolveAccountFallbacks(t *testing.T) {
	root, sp := plan361G03IdentityFixture(t)
	setAgentIdentityTestEnv(t, "", "")

	cache := newAgentIdentityCheckCache(context.Background(), root, sp)
	secCtx := pkgctx.WithSecurityContext(context.Background(), &pkgctx.SecurityContext{AccountID: "ACC-FROM-CTX"})
	cache.ctx = secCtx
	if got := resolveActiveAgentAccountIDWithCache(cache); got != "ACC-FROM-CTX" {
		t.Fatalf("security context account = %q", got)
	}

	credPath := paths.CredentialsPath(root)
	if err := fileutil.MkdirAll(filepath.Dir(credPath), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(credPath, []byte("ACC-BARE-G03\n"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	cache = newAgentIdentityCheckCache(context.Background(), root, sp)
	if got := resolveActiveAgentAccountIDWithCache(cache); got != "ACC-BARE-G03" {
		t.Fatalf("bare credential account = %q", got)
	}

	if err := fileutil.WriteFile(credPath, []byte(authcred.CredentialEnvelopePrefix+"not-valid\n"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	cache = newAgentIdentityCheckCache(context.Background(), root, sp)
	if got := resolveActiveAgentAccountIDWithCache(cache); got != pkgctx.SystemAccountID {
		t.Fatalf("invalid envelope should fall back to system account, got %q", got)
	}

	plan361G03WriteSeats(t, root, []AgentSeatBinding{{SeatName: "coder", AccountID: "ACC-SCOPED-G03"}})
	plan361G03CreateIdentity(t, sp, map[string]any{
		objects.FieldKeyID: "ACC-SCOPED-G03", objects.FieldKeyKind: objects.KindAccount, objects.FieldKeyRoles: []string{"viewer"},
	})
	t.Setenv(zqkenv.AgentID().Name(), "coder")
	t.Setenv(zqkenv.AccountID().Name(), "")
	cache = newAgentIdentityCheckCache(context.Background(), root, sp)
	if got := resolveActiveAgentAccountIDWithCache(cache); got != "ACC-SCOPED-G03" {
		t.Fatalf("provisioned seat account = %q", got)
	}
}

func TestPlan361G03AgentIdentity_CheckErrorAndWarningPaths(t *testing.T) {
	root, sp := plan361G03IdentityFixture(t)
	ctx := context.Background()
	setAgentIdentityTestEnv(t, "seat-admin", pkgctx.SystemAccountID)

	if results, err := checkAgentHostWriteStarAccountsWithContext(ctx, "", sp); err != nil || results != nil {
		t.Fatalf("empty root: results=%v err=%v", results, err)
	}
	if results, err := checkAgentHostWriteStarAccountsWithContext(nil, root, sp); err != nil { //nolint:staticcheck // intentionally testing nil context handling
		t.Fatalf("nil ctx: %v", err)
	} else if len(results) == 0 {
		t.Fatal("nil ctx with ACC-SYSTEM agent env should warn")
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := checkAgentHostWriteStarAccountsWithContext(canceled, root, sp); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ctx err = %v", err)
	}
	if warnings := checkAgentHostWriteStarAccounts(canceled, root, sp); warnings != nil {
		t.Fatalf("wrapper should hide cancel error, got %+v", warnings)
	}

	plan361G03WriteSeats(t, root, []AgentSeatBinding{{SeatName: "admin-seat", AccountID: pkgctx.SystemAccountID}})
	setAgentIdentityTestEnv(t, "", "")
	warnings := checkAgentHostWriteStarAccounts(ctx, root, sp)
	if len(warnings) == 0 {
		t.Fatal("seat on ACC-SYSTEM should warn")
	}

	failSP := &plan361G03ListFailStorage{memIdentityStorage: sp, listErr: errors.New("list failed")}
	if err := checkActiveSessionsWriteStarAccounts(ctx, newAgentIdentityCheckCache(ctx, root, failSP), failSP, map[string]string{}); err != nil {
		t.Fatalf("list error should be ignored, got %v", err)
	}
	if err := checkActiveSessionsWriteStarAccounts(ctx, newAgentIdentityCheckCache(ctx, root, nil), nil, map[string]string{}); err != nil {
		t.Fatalf("nil storage: %v", err)
	}

	plan361G03CreateIdentity(t, sp, map[string]any{
		objects.FieldKeyID: "ZQK-SESS-G03", objects.FieldKeyKind: objects.KindZqkSession,
		objects.FieldKeyStatus: "active", objects.FieldKeySessionType: "agent_worker",
		objects.FieldKeyAgentID: "orphan-seat", objects.FieldKeyAccountID: pkgctx.SystemAccountID,
	})
	flagged := map[string]string{}
	if err := checkActiveSessionsWriteStarAccounts(ctx, newAgentIdentityCheckCache(ctx, root, sp), sp, flagged); err != nil {
		t.Fatal(err)
	}
	if flagged[pkgctx.SystemAccountID] == "" {
		t.Fatal("active ACC-SYSTEM agent session should be flagged")
	}

	readFail := &plan361G03ListFailStorage{memIdentityStorage: sp, readErr: os.ErrNotExist}
	if err := checkActiveSessionsWriteStarAccounts(canceled, newAgentIdentityCheckCache(canceled, root, readFail), readFail, map[string]string{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled read path err = %v", err)
	}
}

func TestPlan361G03AgentIdentity_AppendResultsFromCommand(t *testing.T) {
	root, sp := plan361G03IdentityFixture(t)
	setAgentIdentityTestEnv(t, "seat-admin", pkgctx.SystemAccountID)

	base := []CheckResult{{ObjectID: "GOAL-1", ObjectKind: objects.KindGoal}}
	got, err := appendAgentIdentityCheckResultsWithContext(context.Background(), nil, root, base)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) < 2 {
		t.Fatalf("expected warning appended, got %d results", len(got))
	}

	cmd := &cobra.Command{Use: "check"}
	cmd.SetContext(cli.WithStorageProvider(context.Background(), sp))
	got, err = appendAgentIdentityCheckResultsWithContext(nil, cmd, root, base) //nolint:staticcheck // intentionally testing nil context handling
	if err != nil {
		t.Fatal(err)
	}
	if len(got) < 2 {
		t.Fatalf("command storage path should append warning, got %d", len(got))
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := appendAgentIdentityCheckResultsWithContext(canceled, cmd, root, base); !errors.Is(err, context.Canceled) {
		t.Fatalf("append cancel err = %v", err)
	}

	setAgentIdentityTestEnv(t, "", "")
	clean, err := appendAgentIdentityCheckResultsWithContext(context.Background(), cmd, root, base)
	if err != nil {
		t.Fatal(err)
	}
	if len(clean) != 1 {
		t.Fatalf("clean env should keep original results, got %d", len(clean))
	}
}
