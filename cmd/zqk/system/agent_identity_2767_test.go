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
	if slices.Contains(perms, "write:*") || slices.Contains(perms, "*") {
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
	t.Setenv(zqkenv.AgentID().Name(), "")
	t.Setenv(zqkenv.HostSessionID().Name(), "")
	t.Setenv(zqkenv.ParentSessionID().Name(), "")
	if warnings := checkAgentHostWriteStarAccounts(ctx, tmp, sp); len(warnings) != 0 {
		t.Fatalf("expected 0 warnings for scoped non-admin seats, got %+v", warnings)
	}

	// Seating an agent host on ACC-SYSTEM (write:*) must trigger a system check warning.
	t.Setenv(zqkenv.AgentID().Name(), "seat-unsafe")
	t.Setenv(zqkenv.AccountID().Name(), pkgctx.SystemAccountID)
	warnings := checkAgentHostWriteStarAccounts(ctx, tmp, sp)
	if len(warnings) == 0 {
		t.Fatal("expected system check warning when agent host is seated on ACC-SYSTEM with write:*")
	}
	if warnings[0].ObjectID != agentSeatWriteStarWarningObjID {
		t.Errorf("warning ObjectID = %q, want %q", warnings[0].ObjectID, agentSeatWriteStarWarningObjID)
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
