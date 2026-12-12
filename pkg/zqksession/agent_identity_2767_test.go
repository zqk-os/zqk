package zqksession

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type inMemorySessionStorage struct {
	mockSessionStorage
	byID map[string]map[string]any
}

func newInMemorySessionStorage() *inMemorySessionStorage {
	return &inMemorySessionStorage{byID: make(map[string]map[string]any)}
}

func (s *inMemorySessionStorage) Create(_ context.Context, _ *storage.SecurityContext, obj map[string]any) error {
	id := objects.GetString(obj, objects.FieldKeyID)
	cp := make(map[string]any, len(obj))
	for k, v := range obj {
		cp[k] = v
	}
	s.byID[id] = cp
	s.created = append(s.created, cp)
	return nil
}

func (s *inMemorySessionStorage) Read(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
	if obj, ok := s.byID[id]; ok {
		return obj, nil
	}
	return nil, os.ErrNotExist
}

func (s *inMemorySessionStorage) Update(_ context.Context, _ *storage.SecurityContext, id string, updates map[string]any) error {
	obj, ok := s.byID[id]
	if !ok {
		return os.ErrNotExist
	}
	for k, v := range updates {
		obj[k] = v
	}
	return nil
}

func TestAgentProcessSessions_IsolatedPerProcessAndPopulatesHostSession(t *testing.T) {
	tmp := t.TempDir()
	sp := newInMemorySessionStorage()
	ctx := context.Background()

	// 1. Human session uses shared state file.
	t.Setenv(zqkenv.SessionID().Name(), "")
	t.Setenv(zqkenv.AgentID().Name(), "")
	t.Setenv(zqkenv.HostSessionID().Name(), "")
	t.Setenv(zqkenv.ParentSessionID().Name(), "")
	t.Setenv(zqkenv.Persona().Name(), "")

	humanSID := StartCLISession(ctx, tmp, "human-cli", "ACC-HUMAN-1", sp)
	if humanSID == "" {
		t.Fatal("expected human session ID")
	}
	if !WritePersistedID(ctx, tmp, humanSID, "ACC-HUMAN-1", sp) {
		t.Fatal("expected WritePersistedID to succeed for human session")
	}
	reusedHuman, ok := TryReuse(ctx, tmp, "human-cli-2", "ACC-HUMAN-1", sp)
	if !ok || reusedHuman != humanSID {
		t.Fatalf("human TryReuse = (%q, %v), want (%q, true)", reusedHuman, ok, humanSID)
	}

	// 2. Agent host process does NOT reuse the human shared state file and gets its own agent_worker session.
	t.Setenv(zqkenv.AgentID().Name(), "seat-coder-1")
	t.Setenv(zqkenv.HostSessionID().Name(), "host-sess-abc-123")
	t.Setenv(zqkenv.Persona().Name(), "PER-DEFAULT-DEV")

	if _, reused := TryReuse(ctx, tmp, "agent-host", "ACC-AGENT-SEAT-1", sp); reused {
		t.Fatal("agent process must not reuse human shared state-file session")
	}
	agentSID := StartCLISession(ctx, tmp, "agent-host", "ACC-AGENT-SEAT-1", sp)
	if agentSID == "" || agentSID == humanSID {
		t.Fatalf("expected distinct agent session ID, got %q (human=%q)", agentSID, humanSID)
	}

	// 3. Subagent gets its own session with parent_session_ref pointing to agentSID.
	t.Setenv(zqkenv.AgentID().Name(), "seat-subagent-1")
	t.Setenv(zqkenv.HostSessionID().Name(), "host-sess-sub-456")
	t.Setenv(zqkenv.ParentSessionID().Name(), agentSID)
	t.Setenv(zqkenv.Persona().Name(), "PER-DEFAULT-QA")

	subSID := StartCLISession(ctx, tmp, "subagent", "ACC-AGENT-SEAT-2", sp)
	if subSID == "" || subSID == agentSID || subSID == humanSID {
		t.Fatalf("expected distinct subagent session ID, got %q", subSID)
	}

	subObj, err := sp.Read(ctx, pkgctx.NewSystemSecurityContext(), subSID)
	if err != nil {
		t.Fatalf("read subagent session %s: %v", subSID, err)
	}
	if got := objects.GetString(subObj, objects.FieldKeySessionType); got != SessionTypeAgentWorker {
		t.Errorf("session_type = %q, want %q", got, SessionTypeAgentWorker)
	}
	if got := objects.GetString(subObj, objects.FieldKeyAccountID); got != "ACC-AGENT-SEAT-2" {
		t.Errorf("account_id = %q, want ACC-AGENT-SEAT-2", got)
	}
	if got := objects.GetString(subObj, objects.FieldKeyAgentID); got != "seat-subagent-1" {
		t.Errorf("agent_id = %q, want seat-subagent-1", got)
	}
	if got := objects.GetString(subObj, objects.FieldKeyPersonaRef); got != "PER-DEFAULT-QA" {
		t.Errorf("persona_ref = %q, want PER-DEFAULT-QA", got)
	}
	if got := objects.GetString(subObj, objects.FieldKeyParentSessionRef); got != agentSID {
		t.Errorf("parent_session_ref = %q, want %q", got, agentSID)
	}
	if got := objects.GetString(subObj, objects.FieldKeyHostSessionID); got != "host-sess-sub-456" {
		t.Errorf("host_session_id = %q, want host-sess-sub-456", got)
	}

	// Verify UpdatePersona leaves account_id and session ID unchanged.
	oldP, updatedObj, err := UpdatePersona(ctx, tmp, subSID, "PER-DEFAULT-ARCH", "ACC-AGENT-SEAT-2", sp)
	if err != nil {
		t.Fatalf("UpdatePersona: %v", err)
	}
	if oldP != "PER-DEFAULT-QA" {
		t.Errorf("oldPersona = %q, want PER-DEFAULT-QA", oldP)
	}
	if objects.GetString(updatedObj, objects.FieldKeyAccountID) != "ACC-AGENT-SEAT-2" {
		t.Errorf("account_id changed after persona update: %+v", updatedObj)
	}
	if objects.GetString(updatedObj, objects.FieldKeyPersonaRef) != "PER-DEFAULT-ARCH" {
		t.Errorf("persona_ref = %q, want PER-DEFAULT-ARCH", objects.GetString(updatedObj, objects.FieldKeyPersonaRef))
	}

	// Human shared state file is still untouched.
	if persisted := ReadPersistedID(tmp); persisted != humanSID {
		t.Errorf("human persisted session = %q, want %q", persisted, humanSID)
	}
}

func TestGitIdentityConfigAndCarriers(t *testing.T) {
	tmp := t.TempDir()
	projYAML := filepath.Join(tmp, paths.ProjectDataDir, "project.yaml")
	if err := fileutil.MkdirAll(filepath.Dir(projYAML), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	content := `agent_identity:
  git_author_name: "ZQK Bot"
  git_author_email: "bot@agent.zqk.local"
  git_carrier: "notes"
  allowed_git_emails:
    - "bot@agent.zqk.local"
    - "seat2@agent.zqk.local"
`
	if err := fileutil.WriteSecureFile(projYAML, []byte(content)); err != nil {
		t.Fatal(err)
	}

	cfg := LoadAgentGitIdentityConfig(tmp)
	if cfg.AuthorName != "ZQK Bot" || cfg.AuthorEmail != "bot@agent.zqk.local" || cfg.Carrier != GitCarrierNotes {
		t.Fatalf("unexpected git config: %+v", cfg)
	}
	if len(cfg.AllowedGitEmails) != 2 {
		t.Fatalf("expected 2 allowed git emails, got %v", cfg.AllowedGitEmails)
	}

	// Round-trip trailers carrier.
	rec := pkgctx.IdentityRecord{
		AccountID:       "ACC-AGENT-SEAT-1",
		Roles:           []string{"ROL-AGENT-SEAT"},
		PersonaID:       "PER-DEFAULT-DEV",
		AgentID:         "seat-1",
		SessionID:       "ZQK-042",
		HostSessionID:   "host-999",
		ParentSessionID: "ZQK-001",
		IsAgentSession:  true,
	}
	trailers := FormatIdentityTrailers(rec)
	parsed, ok := ParseIdentityFromTrailers("feat: implement identity\n\n" + trailers)
	if !ok {
		t.Fatal("expected ParseIdentityFromTrailers to parse formatted trailers")
	}
	if parsed.AccountID != rec.AccountID || parsed.PersonaID != rec.PersonaID || parsed.SessionID != rec.SessionID || parsed.HostSessionID != rec.HostSessionID || parsed.ParentSessionID != rec.ParentSessionID {
		t.Fatalf("parsed trailer mismatch: got %+v, want %+v", parsed, rec)
	}

	// Round-trip kernel carrier.
	sha := "abcdef0123456789abcdef0123456789abcdef01"
	if err := WriteKernelCommitIdentity(tmp, sha, rec); err != nil {
		t.Fatalf("WriteKernelCommitIdentity: %v", err)
	}
	loaded, ok := ReadKernelCommitIdentity(tmp, sha[:12])
	if !ok || loaded.AccountID != rec.AccountID || loaded.HostSessionID != rec.HostSessionID {
		t.Fatalf("ReadKernelCommitIdentity(short) = (%+v, %v)", loaded, ok)
	}
}

type strictProvenanceUpdateStub struct {
	*inMemorySessionStorage
	lastUpdates map[string]any
}

func (s *strictProvenanceUpdateStub) Update(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, updates map[string]any) error {
	s.lastUpdates = updates
	for _, forbidden := range []string{objects.FieldKeyUpdatedAt, objects.FieldKeyUpdatedBy, objects.FieldKeyCreatedAt, objects.FieldKeyCreatedBy} {
		if _, exists := updates[forbidden]; exists {
			return fmt.Errorf("manual mutation of system provenance field(s) [%s] is restricted", forbidden)
		}
	}
	return s.inMemorySessionStorage.Update(ctx, secCtx, id, updates)
}

func TestUpdatePersona_OmitsProvenanceFields_GH2811(t *testing.T) {
	tmp := t.TempDir()
	base := newInMemorySessionStorage()
	base.byID["ZQK-001"] = map[string]any{
		objects.FieldKeyID:         "ZQK-001",
		objects.FieldKeyKind:       objects.KindZqkSession,
		objects.FieldKeyAccountID:  "ACC-DEV",
		objects.FieldKeyPersonaRef: "PER-OLD",
	}
	sp := &strictProvenanceUpdateStub{inMemorySessionStorage: base}

	oldPersona, updated, err := UpdatePersona(context.Background(), tmp, "ZQK-001", "PER-DEFAULT-AGENT", "ACC-DEV", sp)
	if err != nil {
		t.Fatalf("UpdatePersona failed: %v", err)
	}
	if oldPersona != "PER-OLD" {
		t.Fatalf("oldPersona = %q, want PER-OLD", oldPersona)
	}
	if got := objects.GetString(updated, objects.FieldKeyPersonaRef); got != "PER-DEFAULT-AGENT" {
		t.Fatalf("updated persona_ref = %q, want PER-DEFAULT-AGENT", got)
	}
	if _, hasUpdatedAt := sp.lastUpdates[objects.FieldKeyUpdatedAt]; hasUpdatedAt {
		t.Fatalf("UpdatePersona must not pass %s in updates map", objects.FieldKeyUpdatedAt)
	}
	if _, hasUpdatedBy := sp.lastUpdates[objects.FieldKeyUpdatedBy]; hasUpdatedBy {
		t.Fatalf("UpdatePersona must not pass %s in updates map", objects.FieldKeyUpdatedBy)
	}
}
