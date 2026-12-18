package system

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"github.com/zqk-os/zqk/pkg/zqksession"
)

// scopedSeatSecurityContext builds a SecurityContext for a provisioned ACC-AGENT-* seat
// using the live ROL-AGENT-SEAT permissions from storage (CRIT-1797560008792536000-8e76ff77).
func scopedSeatSecurityContext(t *testing.T, ctx context.Context, sp storage.ObjectStorageProvider, accountID string) *pkgctx.SecurityContext {
	t.Helper()
	secCtx := pkgctx.NewSystemSecurityContext()
	accObj, err := sp.Read(ctx, secCtx, accountID)
	if err != nil {
		t.Fatalf("read scoped seat account %s: %v", accountID, err)
	}
	roles := extractStringSlice(accObj[objects.FieldKeyRoles])
	if !slices.Contains(roles, defaultAgentSeatRoleID) {
		t.Fatalf("account %s roles = %v, want %s", accountID, roles, defaultAgentSeatRoleID)
	}
	if slices.Contains(roles, "admin") {
		t.Fatalf("scoped seat account %s must not carry admin role: %v", accountID, roles)
	}
	roleObj, err := sp.Read(ctx, secCtx, defaultAgentSeatRoleID)
	if err != nil {
		t.Fatalf("read role %s: %v", defaultAgentSeatRoleID, err)
	}
	perms := extractStringSlice(roleObj[objects.FieldKeyPermissions])
	for _, forbidden := range []string{"write:*", "delete:*", "*", "delete:object", pkgctx.PermissionDeleteAll, pkgctx.PermissionDeleteCore} {
		if slices.Contains(perms, forbidden) {
			t.Fatalf("ROL-AGENT-SEAT must not grant %q, got %v", forbidden, perms)
		}
	}
	return pkgctx.NewSecurityContext(accountID, roles, perms)
}

type memIdentityStorage struct {
	storage.ObjectStorageProvider
	objs map[string]map[string]any
}

func newMemIdentityStorage() *memIdentityStorage {
	return &memIdentityStorage{objs: make(map[string]map[string]any)}
}

func (m *memIdentityStorage) Create(_ context.Context, _ *pkgctx.SecurityContext, obj map[string]any) error {
	id := objects.GetString(obj, objects.FieldKeyID)
	cp := make(map[string]any, len(obj))
	for k, v := range obj {
		cp[k] = v
	}
	m.objs[id] = cp
	return nil
}

func (m *memIdentityStorage) Update(_ context.Context, _ *pkgctx.SecurityContext, id string, updates map[string]any) error {
	existing, ok := m.objs[id]
	if !ok {
		existing = make(map[string]any, len(updates)+1)
	}
	if objects.GetString(existing, objects.FieldKeyKind) == objects.KindZqkSession {
		if acc, hasAcc := updates[objects.FieldKeyAccountID]; hasAcc && acc != existing[objects.FieldKeyAccountID] {
			return os.ErrPermission
		}
		if _, hasRoles := updates[objects.FieldKeyRoles]; hasRoles {
			return os.ErrInvalid
		}
		for _, forbidden := range []string{objects.FieldKeyUpdatedAt, objects.FieldKeyUpdatedBy, objects.FieldKeyCreatedAt, objects.FieldKeyCreatedBy} {
			if _, exists := updates[forbidden]; exists {
				return os.ErrPermission
			}
		}
	}
	cp := make(map[string]any, len(existing)+len(updates))
	for k, v := range existing {
		cp[k] = v
	}
	for k, v := range updates {
		cp[k] = v
	}
	cp[objects.FieldKeyID] = id
	m.objs[id] = cp
	return nil
}

func (m *memIdentityStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if obj, ok := m.objs[id]; ok {
		return obj, nil
	}
	return nil, os.ErrNotExist
}

func (m *memIdentityStorage) List(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	var out []map[string]any
	for _, obj := range m.objs {
		if filter.Kind == "" || objects.GetString(obj, objects.FieldKeyKind) == filter.Kind {
			out = append(out, obj)
		}
	}
	return &storage.QueryResult{Objects: out}, nil
}

func setAgentIdentityTestEnv(t *testing.T, agentID, accountID string) {
	t.Helper()
	t.Setenv(zqkenv.AgentID().Name(), agentID)
	t.Setenv(zqkenv.AccountID().Name(), accountID)
	t.Setenv(zqkenv.HostSessionID().Name(), "")
	t.Setenv(zqkenv.ParentSessionID().Name(), "")
}

// TestScopedSeatAdminWritesDeniedFailClosed_CRIT8e76ff77 proves ROL-AGENT-SEAT /
// ACC-AGENT-* seats are denied admin-only writes (delete:object and system-account
// ops) while ACC-SYSTEM retains elevated admin access (CRIT-1797560008792536000-8e76ff77).
func TestScopedSeatAdminWritesDeniedFailClosed_CRIT8e76ff77(t *testing.T) {
	tmp := t.TempDir()
	sp := newMemIdentityStorage()
	ctx := context.Background()

	createdAccs, _, err := EnsurePerSeatAgentAccounts(ctx, tmp, sp, []string{"coder", "reviewer"}, nil)
	if err != nil {
		t.Fatalf("EnsurePerSeatAgentAccounts: %v", err)
	}
	if len(createdAccs) == 0 {
		t.Fatal("expected at least one provisioned ACC-AGENT-* account")
	}

	systemCtx := pkgctx.NewSystemSecurityContext()
	if !pkgctx.IsSystemAccount(systemCtx.AccountID) {
		t.Fatalf("ACC-SYSTEM path weakened: NewSystemSecurityContext AccountID=%q", systemCtx.AccountID)
	}

	// ACC-SYSTEM admin path must remain elevated (do not weaken).
	if err := storage.CheckPermission(systemCtx, storage.OpDelete, "object"); err != nil {
		t.Fatalf("ACC-SYSTEM must retain delete:object: %v", err)
	}
	if err := storage.CheckPermission(systemCtx, storage.OpDelete, objects.KindAccount); err != nil {
		t.Fatalf("ACC-SYSTEM must retain delete:account: %v", err)
	}
	if err := storage.CheckPermission(systemCtx, "write", objects.KindAccount); err != nil {
		t.Fatalf("ACC-SYSTEM must retain write:account: %v", err)
	}
	if !pkgctx.MayHardDeleteCoreWithoutReason(systemCtx) {
		t.Fatal("ACC-SYSTEM must retain MayHardDeleteCoreWithoutReason elevation")
	}

	adminDeniedOps := []struct {
		name string
		op   string
		kind string
	}{
		{name: "delete:object", op: storage.OpDelete, kind: "object"},
		{name: "delete:account (system-account admin)", op: storage.OpDelete, kind: objects.KindAccount},
		{name: "write:account (system-account admin)", op: "write", kind: objects.KindAccount},
		{name: "delete:role (system-account admin)", op: storage.OpDelete, kind: objects.KindRole},
		{name: "write:role (system-account admin)", op: "write", kind: objects.KindRole},
	}

	for _, accID := range createdAccs {
		if !strings.HasPrefix(accID, "ACC-AGENT-") {
			t.Fatalf("provisioned account %q must use ACC-AGENT-* prefix", accID)
		}
		seatCtx := scopedSeatSecurityContext(t, ctx, sp, accID)

		for _, tc := range adminDeniedOps {
			if err := storage.CheckPermission(seatCtx, tc.op, tc.kind); err == nil {
				t.Fatalf("%s seat %s must be denied %s fail-closed", defaultAgentSeatRoleID, accID, tc.name)
			} else if err != storage.ErrPermissionDenied {
				t.Fatalf("%s seat %s %s: want ErrPermissionDenied, got %v", defaultAgentSeatRoleID, accID, tc.name, err)
			}
		}

		if pkgctx.MayHardDeleteCoreWithoutReason(seatCtx) {
			t.Fatalf("%s seat %s must not receive core hard-delete elevation", defaultAgentSeatRoleID, accID)
		}
		if pkgctx.MaySweepObjectDraftPlane(seatCtx) {
			t.Fatalf("%s seat %s must not receive draft-plane sweep elevation", defaultAgentSeatRoleID, accID)
		}
		if pkgctx.IsSystemAccount(seatCtx.AccountID) {
			t.Fatalf("scoped seat %s must not resolve as system account", accID)
		}

		// Scoped seat retains its intended non-admin writes (least privilege, not zero privilege).
		if err := storage.CheckPermission(seatCtx, "write", objects.KindBacklogItem); err != nil {
			t.Fatalf("scoped seat %s should retain write:backlog_item, got %v", accID, err)
		}
		if err := storage.CheckPermission(seatCtx, "read", objects.KindBacklogItem); err != nil {
			t.Fatalf("scoped seat %s should retain read:*, got %v", accID, err)
		}
	}
}

func TestEnsurePerSeatAgentAccountsAndWriteStarCheck_2767(t *testing.T) {
	tmp := t.TempDir()
	sp := newMemIdentityStorage()
	ctx := context.Background()

	// Provision two non-admin agent seats.
	createdAccs, createdRoles, err := EnsurePerSeatAgentAccounts(ctx, tmp, sp, []string{"coder", "reviewer"}, nil)
	if err != nil {
		t.Fatalf("EnsurePerSeatAgentAccounts: %v", err)
	}
	if len(createdRoles) != 1 || createdRoles[0] != defaultAgentSeatRoleID {
		t.Fatalf("createdRoles = %v, want [%s]", createdRoles, defaultAgentSeatRoleID)
	}
	if len(createdAccs) != 2 {
		t.Fatalf("createdAccs = %v, want 2 accounts", createdAccs)
	}

	secCtx := pkgctx.NewSystemSecurityContext()
	roleObj, err := sp.Read(ctx, secCtx, defaultAgentSeatRoleID)
	if err != nil {
		t.Fatalf("read role %s: %v", defaultAgentSeatRoleID, err)
	}
	perms := extractStringSlice(roleObj[objects.FieldKeyPermissions])
	if slices.Contains(perms, permWriteStar) || slices.Contains(perms, permWildcard) {
		t.Fatalf("scoped agent role must not grant write:*, got %v", perms)
	}

	for _, accID := range createdAccs {
		accObj, err := sp.Read(ctx, secCtx, accID)
		if err != nil {
			t.Fatalf("read account %s: %v", accID, err)
		}
		roles := extractStringSlice(accObj[objects.FieldKeyRoles])
		if slices.Contains(roles, "admin") {
			t.Fatalf("agent seat account %s must not have admin role: %v", accID, roles)
		}
	}

	// Clean non-admin seats should produce zero write:* warnings.
	setAgentIdentityTestEnv(t, "", "")
	if warnings := checkAgentHostWriteStarAccounts(ctx, tmp, sp); len(warnings) != 0 {
		t.Fatalf("expected 0 warnings for scoped non-admin seats, got %+v", warnings)
	}

	// Seating an agent host on ACC-SYSTEM (write:*) must trigger a system check warning.
	setAgentIdentityTestEnv(t, "seat-unsafe", pkgctx.SystemAccountID)
	warnings := checkAgentHostWriteStarAccounts(ctx, tmp, sp)
	if len(warnings) == 0 {
		t.Fatal("expected system check warning when agent host is seated on ACC-SYSTEM with write:*")
	}
	if warnings[0].ObjectID != agentSeatWriteStarWarningObjID {
		t.Errorf("warning ObjectID = %q, want %q", warnings[0].ObjectID, agentSeatWriteStarWarningObjID)
	}
}

func TestEnsurePerSeatAgentAccounts_IdempotentConvergenceAndClearsWarning(t *testing.T) {
	tmp := t.TempDir()
	sp := newMemIdentityStorage()
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	// Seed an overprivileged ROL-AGENT-SEAT, an admin-drifted agent account, and an active
	// agent_worker session seated on ACC-SYSTEM.
	if err := sp.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:          defaultAgentSeatRoleID,
		objects.FieldKeyKind:        objects.KindRole,
		objects.FieldKeyPermissions: []string{permReadStar, permWriteStar},
	}); err != nil {
		t.Fatal(err)
	}
	if err := sp.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:    "ACC-AGENT-CURSOR-TPM",
		objects.FieldKeyKind:  objects.KindAccount,
		objects.FieldKeyRoles: []string{"admin"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := sp.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:          "ZQK-SESS-AGENT-1",
		objects.FieldKeyKind:        objects.KindZqkSession,
		objects.FieldKeyStatus:      "active",
		objects.FieldKeySessionType: "agent_worker",
		objects.FieldKeyAgentID:     "cursor-tpm",
		objects.FieldKeyAccountID:   pkgctx.SystemAccountID,
	}); err != nil {
		t.Fatal(err)
	}

	setAgentIdentityTestEnv(t, "cursor-tpm", "")

	// Before onboarding, active ACC-SYSTEM agent session triggers AGENT-SEAT-WRITE-STAR-WARNING.
	if before := checkAgentHostWriteStarAccounts(ctx, tmp, sp); len(before) == 0 {
		t.Fatal("expected AGENT-SEAT-WRITE-STAR-WARNING before onboarding convergence")
	}

	// First run converges overprivileged role, account, active session, and discovers ZQK_AGENT_ID.
	if _, _, err := EnsurePerSeatAgentAccounts(ctx, tmp, sp, nil, nil); err != nil {
		t.Fatalf("first EnsurePerSeatAgentAccounts failed: %v", err)
	}
	// Second run is strictly idempotent (0 newly created accounts/roles) and preserves seats.
	accs2, roles2, err := EnsurePerSeatAgentAccounts(ctx, tmp, sp, nil, nil)
	if err != nil {
		t.Fatalf("second EnsurePerSeatAgentAccounts failed: %v", err)
	}
	if len(accs2) != 0 || len(roles2) != 0 {
		t.Fatalf("expected idempotent re-run with 0 new objects, got accs=%v roles=%v", accs2, roles2)
	}

	// After onboarding, AGENT-SEAT-WRITE-STAR-WARNING is completely cleared for the seated agent,
	// and legacy ACC-SYSTEM agent_worker sessions are cleanly retired to status=completed
	// without mutating schema-immutable account_id.
	if after := checkAgentHostWriteStarAccounts(ctx, tmp, sp); len(after) != 0 {
		t.Fatalf("expected 0 warnings after idempotent onboarding convergence, got %+v", after)
	}
	retiredSess, err := sp.Read(ctx, secCtx, "ZQK-SESS-AGENT-1")
	if err != nil {
		t.Fatalf("read retired session ZQK-SESS-AGENT-1: %v", err)
	}
	if got := objects.GetString(retiredSess, objects.FieldKeyStatus); got != zqksession.StatusCompleted {
		t.Fatalf("expected ZQK-SESS-AGENT-1 status=%q after onboard reconciliation, got %q", zqksession.StatusCompleted, got)
	}
	if got := objects.GetString(retiredSess, objects.FieldKeyAccountID); got != pkgctx.SystemAccountID {
		t.Fatalf("expected immutable account_id on ZQK-SESS-AGENT-1 to remain %q, got %q", pkgctx.SystemAccountID, got)
	}

	// Explicit ZQK_ACCOUNT_ID=ACC-SYSTEM override MUST still raise AGENT-SEAT-WRITE-STAR-WARNING.
	t.Setenv(zqkenv.AccountID().Name(), pkgctx.SystemAccountID)
	if explicit := checkAgentHostWriteStarAccounts(ctx, tmp, sp); len(explicit) == 0 {
		t.Fatal("expected explicit ACC-SYSTEM override to still trigger AGENT-SEAT-WRITE-STAR-WARNING")
	}
}

// CRIT-1797560007167595000-a9d05145 residual paths: after scoped seating, unmatched agent
// seat IDs and stale ACC-SYSTEM agent_worker sessions must not keep raising
// AGENT-SEAT-WRITE-STAR-WARNING. Explicit ACC-SYSTEM override remains a true positive.
func TestAgentSeatWriteStarCheck_ResidualPathsClearAfterSeating_CRIT_a9d05145(t *testing.T) {
	tmp := t.TempDir()
	sp := newMemIdentityStorage()
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	if _, _, err := EnsurePerSeatAgentAccounts(ctx, tmp, sp, []string{"coder", "reviewer"}, nil); err != nil {
		t.Fatalf("EnsurePerSeatAgentAccounts: %v", err)
	}

	// Stale ACC-SYSTEM agent_worker for a provisioned seat (simulates pre-reconcile residue).
	if err := sp.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:          "ZQK-SESS-STALE-CODER",
		objects.FieldKeyKind:        objects.KindZqkSession,
		objects.FieldKeyStatus:      "active",
		objects.FieldKeySessionType: "agent_worker",
		objects.FieldKeyAgentID:     "coder",
		objects.FieldKeyAccountID:   pkgctx.SystemAccountID,
	}); err != nil {
		t.Fatal(err)
	}

	// Unmatched live seat id (eng-seat-2) with provisioned seats present: must resolve via
	// the same non-admin fallback used when binding new agent_worker sessions.
	setAgentIdentityTestEnv(t, "eng-seat-2", "")
	if warnings := checkAgentHostWriteStarAccounts(ctx, tmp, sp); len(warnings) != 0 {
		t.Fatalf("expected 0 AGENT-SEAT-WRITE-STAR-WARNING after seating for unmatched seat + stale session, got %+v", warnings)
	}

	// Host-session agent (no ZQK_AGENT_ID) must also stay clear once seats are scoped.
	setAgentIdentityTestEnv(t, "", "")
	t.Setenv(zqkenv.HostSessionID().Name(), "host-session-residual")
	if warnings := checkAgentHostWriteStarAccounts(ctx, tmp, sp); len(warnings) != 0 {
		t.Fatalf("expected 0 warnings for host-session after seating, got %+v", warnings)
	}

	// Explicit ACC-SYSTEM override remains a correct residual warning.
	t.Setenv(zqkenv.AccountID().Name(), pkgctx.SystemAccountID)
	if explicit := checkAgentHostWriteStarAccounts(ctx, tmp, sp); len(explicit) == 0 {
		t.Fatal("expected explicit ACC-SYSTEM override to still trigger AGENT-SEAT-WRITE-STAR-WARNING")
	}
}

func TestGitQueryByCommit_AllCarriers_2767(t *testing.T) {
	tmp := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(tmp, paths.ProjectDataDir, paths.StateDir), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}

	// Initialize a real git repo in tmp.
	runGit := func(args ...string) string {
		t.Helper()
		cmd := execwrap.Command("git", append([]string{"-C", tmp}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=ZQK Agent",
			"GIT_AUTHOR_EMAIL=agent@zqk.local",
			"GIT_COMMITTER_NAME=ZQK Agent",
			"GIT_COMMITTER_EMAIL=agent@zqk.local",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	runGit("init", "-b", "main")
	if err := fileutil.WriteSecureFile(filepath.Join(tmp, "README.md"), []byte("hello\n")); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README.md")

	// Commit 1: trailers carrier with linked BLI-123.
	msg1 := "feat: wire agent identity (BLI-123)\n\nZQK-Account: ACC-AGENT-CODER\nZQK-Roles: ROL-AGENT-SEAT\nZQK-Persona: PER-DEFAULT-DEV\nZQK-Session: ZQK-010\nZQK-Host-Session: host-abc\nZQK-Parent-Session: ZQK-001\n"
	runGit("commit", "-m", msg1)
	sha1 := runGit("rev-parse", "HEAD")

	// Commit 2: notes carrier.
	if err := fileutil.WriteSecureFile(filepath.Join(tmp, "README.md"), []byte("hello 2\n")); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README.md")
	runGit("commit", "-m", "fix: notes carrier test (REQ-456)")
	sha2 := runGit("rev-parse", "HEAD")
	noteRec := pkgctx.IdentityRecord{
		AccountID:     "ACC-AGENT-REVIEWER",
		Roles:         []string{"ROL-AGENT-SEAT"},
		PersonaID:     "PER-DEFAULT-QA",
		SessionID:     "ZQK-020",
		HostSessionID: "host-notes-2",
	}
	noteBytes, _ := json.Marshal(noteRec)
	runGit("notes", "--ref="+zqksession.GitNotesRef, "add", "-f", "-m", string(noteBytes), sha2)

	// Commit 3: kernel carrier.
	if err := fileutil.WriteSecureFile(filepath.Join(tmp, "README.md"), []byte("hello 3\n")); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README.md")
	runGit("commit", "-m", "chore: kernel carrier test (GOAL-789)")
	sha3 := runGit("rev-parse", "HEAD")
	if err := zqksession.WriteKernelCommitIdentity(tmp, sha3, pkgctx.IdentityRecord{
		AccountID:     "ACC-AGENT-CODER",
		Roles:         []string{"ROL-AGENT-SEAT"},
		PersonaID:     "PER-DEFAULT-ARCH",
		SessionID:     "ZQK-030",
		HostSessionID: "host-kernel-3",
	}); err != nil {
		t.Fatalf("WriteKernelCommitIdentity: %v", err)
	}

	sp := newMemIdentityStorage()

	queryCommit := func(sha string) CommitIdentityQueryResult {
		t.Helper()
		outFile := filepath.Join(tmp, "query-"+sha[:8]+".json")
		cmd := NewGitCmd()
		var errBuf bytes.Buffer
		cmd.SetErr(&errBuf)
		cmd.SetArgs([]string{"query", "--commit", sha, "--format", "json", "--output", outFile})
		baseCtx := pkgctx.WithSecurityContext(context.Background(), pkgctx.NewSystemSecurityContext())
		baseCtx = cli.WithStorageProvider(baseCtx, sp)
		cmd.SetContext(baseCtx)
		t.Setenv(zqkenv.ProjectRoot().Name(), tmp)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("git query --commit %s failed: %v\n%s", sha, err, errBuf.String())
		}
		data, err := fileutil.ReadFile(outFile)
		if err != nil {
			t.Fatalf("read output file %s: %v", outFile, err)
		}
		var res CommitIdentityQueryResult
		if err := json.Unmarshal(data, &res); err != nil {
			t.Fatalf("unmarshal output for %s: %v\nraw: %s", sha, err, string(data))
		}
		return res
	}

	r1 := queryCommit(sha1)
	if r1.Carrier != zqksession.GitCarrierTrailers || r1.Identity == nil || r1.Identity.AccountID != "ACC-AGENT-CODER" || r1.Identity.HostSessionID != "host-abc" || r1.Identity.ParentSessionID != "ZQK-001" {
		t.Errorf("trailers query mismatch: %+v", r1)
	}
	if !slices.Contains(r1.LinkedObjects, "BLI-123") {
		t.Errorf("expected BLI-123 in linked_objects, got %v", r1.LinkedObjects)
	}

	r2 := queryCommit(sha2)
	if r2.Carrier != zqksession.GitCarrierNotes || r2.Identity == nil || r2.Identity.AccountID != "ACC-AGENT-REVIEWER" || r2.Identity.HostSessionID != "host-notes-2" {
		t.Errorf("notes query mismatch: %+v", r2)
	}
	if !slices.Contains(r2.LinkedObjects, "REQ-456") {
		t.Errorf("expected REQ-456 in linked_objects, got %v", r2.LinkedObjects)
	}

	r3 := queryCommit(sha3)
	if r3.Carrier != zqksession.GitCarrierKernel || r3.Identity == nil || r3.Identity.AccountID != "ACC-AGENT-CODER" || r3.Identity.HostSessionID != "host-kernel-3" {
		t.Errorf("kernel query mismatch: %+v", r3)
	}
	if !slices.Contains(r3.LinkedObjects, "GOAL-789") {
		t.Errorf("expected GOAL-789 in linked_objects, got %v", r3.LinkedObjects)
	}
}

func TestPreCommitHookTemplate_RefusesNonAgentAuthorIdentity_2767(t *testing.T) {
	if !strings.Contains(defaultPreCommitHookScript, "AGENT GIT IDENTITY VIOLATION") {
		t.Fatal("defaultPreCommitHookScript must enforce agent git identity")
	}
	if !strings.Contains(defaultPreCommitHookScript, "auth whoami -f json") {
		t.Fatal("defaultPreCommitHookScript must invoke auth whoami -f json")
	}
	if !strings.Contains(defaultPreCommitHookScript, "Expected agent git identity") {
		t.Fatal("defaultPreCommitHookScript must name the expected agent identity on refusal")
	}
	if !strings.Contains(defaultPrepareCommitMsgHookScript, "ZQK-Host-Session:") {
		t.Fatal("defaultPrepareCommitMsgHookScript must write ZQK identity trailers")
	}
	if !strings.Contains(defaultPostCommitHookScript, "refs/notes/zqk-identity") || !strings.Contains(defaultPostCommitHookScript, "commit_identities") {
		t.Fatal("defaultPostCommitHookScript must support notes and kernel carriers")
	}
}
