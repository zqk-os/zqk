package zqksession

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type boundarySessionStorage struct {
	storage.NoopObjectStorage
	byID          map[string]map[string]any
	readErr       error
	readErrAfter  int
	readCalls     int
	returnNilObj  bool
	updateErr     error
	lastUpdateMap map[string]any
}

func (s *boundarySessionStorage) Create(_ context.Context, _ *storage.SecurityContext, obj map[string]any) error {
	if s.byID == nil {
		s.byID = make(map[string]map[string]any)
	}
	id := objects.GetString(obj, objects.FieldKeyID)
	s.byID[id] = obj
	return nil
}

func (s *boundarySessionStorage) Read(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
	s.readCalls++
	if s.readErr != nil && (s.readErrAfter == 0 || s.readCalls > s.readErrAfter) {
		return nil, s.readErr
	}
	if s.returnNilObj {
		return nil, nil
	}
	if obj, ok := s.byID[id]; ok {
		return obj, nil
	}
	return nil, errors.New("not found")
}

func (s *boundarySessionStorage) Update(_ context.Context, _ *storage.SecurityContext, id string, updates map[string]any) error {
	s.lastUpdateMap = updates
	if s.updateErr != nil {
		return s.updateErr
	}
	if s.byID == nil {
		return errors.New("not found")
	}
	obj, ok := s.byID[id]
	if !ok {
		return errors.New("not found")
	}
	for k, v := range updates {
		obj[k] = v
	}
	return nil
}

func clearSessionAndGitEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		zqkenv.AgentGitName().Name(),
		zqkenv.AgentGitEmail().Name(),
		zqkenv.AgentGitCarrier().Name(),
		zqkenv.AgentID().Name(),
		zqkenv.HostSessionID().Name(),
		zqkenv.ParentSessionID().Name(),
		zqkenv.Persona().Name(),
		zqkenv.SessionID().Name(),
	} {
		t.Setenv(key, "")
	}
}

func TestLoadAgentGitIdentityConfig_EnvOverridesAndMalformedYAML(t *testing.T) {
	clearSessionAndGitEnv(t)

	// Malformed project.yaml fails closed to default trailers carrier.
	badRoot := t.TempDir()
	badYAML := filepath.Join(badRoot, paths.ProjectDataDir, "project.yaml")
	if err := fileutil.MkdirAll(filepath.Dir(badYAML), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir bad project dir: %v", err)
	}
	if err := fileutil.WriteSecureFile(badYAML, []byte("agent_identity: [broken\n")); err != nil {
		t.Fatalf("write malformed project.yaml: %v", err)
	}
	badCfg := LoadAgentGitIdentityConfig(badRoot)
	if badCfg.Carrier != GitCarrierTrailers || badCfg.AuthorName != "" || badCfg.AuthorEmail != "" {
		t.Fatalf("unexpected malformed yaml config: %+v", badCfg)
	}

	// Verify normalizeGitCarrier across all carriers and unknown values.
	carrierCases := []struct {
		raw  string
		want string
	}{
		{raw: " TRAILERS ", want: GitCarrierTrailers},
		{raw: "notes", want: GitCarrierNotes},
		{raw: "Kernel", want: GitCarrierKernel},
		{raw: "unknown", want: EmptyValue},
	}
	for _, tc := range carrierCases {
		if got := normalizeGitCarrier(tc.raw); got != tc.want {
			t.Fatalf("normalizeGitCarrier(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	// Env overrides win over project.yaml and auto-append AuthorEmail to AllowedGitEmails.
	envRoot := t.TempDir()
	t.Setenv(zqkenv.AgentGitName().Name(), "Env Bot")
	t.Setenv(zqkenv.AgentGitEmail().Name(), "env-bot@zqk.local")
	t.Setenv(zqkenv.AgentGitCarrier().Name(), "kernel")

	envCfg := LoadAgentGitIdentityConfig(envRoot)
	if envCfg.AuthorName != "Env Bot" || envCfg.AuthorEmail != "env-bot@zqk.local" || envCfg.Carrier != GitCarrierKernel {
		t.Fatalf("unexpected env override config: %+v", envCfg)
	}
	if !slices.Contains(envCfg.AllowedGitEmails, "env-bot@zqk.local") {
		t.Fatalf("expected env email in AllowedGitEmails, got %v", envCfg.AllowedGitEmails)
	}
}

func TestResolveWhoamiRecord_AccountFallbackAndAgentDefaults(t *testing.T) {
	clearSessionAndGitEnv(t)
	ctx := context.Background()

	// 1. Account object provides author email and title fallback.
	sp := &boundarySessionStorage{
		byID: map[string]map[string]any{
			"ZQK-WHOAMI-1": {
				objects.FieldKeyID:          "ZQK-WHOAMI-1",
				objects.FieldKeyAccountID:   "ACC-DEV-1",
				objects.FieldKeyPersonaRef:  "PER-DEV",
				objects.FieldKeySessionType: SessionTypeCLI,
			},
			"ACC-DEV-1": {
				objects.FieldKeyID:    "ACC-DEV-1",
				objects.FieldKeyTitle: "Alice Developer",
				"email":               "alice@example.org",
			},
		},
	}
	rec := ResolveWhoamiRecord(ctx, t.TempDir(), "ZQK-WHOAMI-1", pkgctx.NewSystemSecurityContext(), sp)
	if rec.GitAuthorName != "Alice Developer" || rec.GitAuthorEmail != "alice@example.org" {
		t.Fatalf("account fallback mismatch: %+v", rec)
	}
	if !slices.Contains(rec.AllowedGitEmails, "alice@example.org") {
		t.Fatalf("expected account email in AllowedGitEmails, got %v", rec.AllowedGitEmails)
	}

	// 2. Agent session with explicit agent_id falls back to "ZQK Agent (<id>)" + agent@zqk.local.
	sp.byID["ZQK-WHOAMI-AGENT-NAMED"] = map[string]any{
		objects.FieldKeyID:          "ZQK-WHOAMI-AGENT-NAMED",
		objects.FieldKeyAccountID:   "ACC-MISSING",
		objects.FieldKeyAgentID:     "seat-alpha",
		objects.FieldKeySessionType: SessionTypeAgentWorker,
	}
	namedAgent := ResolveWhoamiRecord(ctx, t.TempDir(), "ZQK-WHOAMI-AGENT-NAMED", pkgctx.NewSystemSecurityContext(), sp)
	if namedAgent.GitAuthorName != "ZQK Agent (seat-alpha)" || namedAgent.GitAuthorEmail != "agent@zqk.local" {
		t.Fatalf("named agent fallback mismatch: %+v", namedAgent)
	}
	if !slices.Contains(namedAgent.AllowedGitEmails, "agent@zqk.local") {
		t.Fatalf("expected default agent email in AllowedGitEmails, got %v", namedAgent.AllowedGitEmails)
	}

	// 3. Agent session without agent_id falls back to generic "ZQK Agent".
	sp.byID["ZQK-WHOAMI-AGENT-ANON"] = map[string]any{
		objects.FieldKeyID:            "ZQK-WHOAMI-AGENT-ANON",
		objects.FieldKeyHostSessionID: "host-99",
		objects.FieldKeySessionType:   SessionTypeAgentWorker,
	}
	anonAgent := ResolveWhoamiRecord(ctx, t.TempDir(), "ZQK-WHOAMI-AGENT-ANON", pkgctx.NewSystemSecurityContext(), sp)
	if anonAgent.GitAuthorName != "ZQK Agent" || anonAgent.GitAuthorEmail != "agent@zqk.local" {
		t.Fatalf("anonymous agent fallback mismatch: %+v", anonAgent)
	}
}

func TestParseIdentityFromTrailers_NegativeAndWhitespaceBoundaries(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		msg       string
		wantOK    bool
		wantAgent bool
		wantRoles int
	}{
		{
			name:   "no trailers",
			msg:    "chore: plain commit\n\nSigned-off-by: Human <h@example.org>",
			wantOK: false,
		},
		{
			name:   "blank trailer values ignored",
			msg:    "no colon line\nZQK-Account:   \nZQK-Roles: \t\n",
			wantOK: false,
		},
		{
			name:      "mixed roles and host session",
			msg:       "feat: work\n\nZQK-Roles: ROL-A, , ROL-B\nZQK-Host-Session: hs-42\n",
			wantOK:    true,
			wantAgent: true,
			wantRoles: 2,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec, ok := ParseIdentityFromTrailers(tc.msg)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v (rec=%+v)", ok, tc.wantOK, rec)
			}
			if !tc.wantOK {
				return
			}
			if rec.IsAgentSession != tc.wantAgent || len(rec.Roles) != tc.wantRoles {
				t.Fatalf("unexpected parsed record: %+v", rec)
			}
		})
	}
}

func TestKernelCommitIdentity_ExactPrefixAndFailClosedBoundaries(t *testing.T) {
	t.Parallel()

	rec := pkgctx.IdentityRecord{AccountID: "ACC-AGENT-1", AgentID: "seat-1"}
	validSHA := "0123456789abcdef0123456789abcdef01234567"

	// Negative write boundaries.
	if err := WriteKernelCommitIdentity("", validSHA, rec); err == nil {
		t.Fatal("expected error for empty projectRoot")
	}
	if err := WriteKernelCommitIdentity(t.TempDir(), "   ", rec); err == nil {
		t.Fatal("expected error for blank commitSHA")
	}
	if err := WriteKernelCommitIdentity(t.TempDir(), "xyz-not-hex", rec); err == nil {
		t.Fatal("expected error for non-hex commitSHA")
	}

	// Blocked state directory fails closed on MkdirAll.
	blockedRoot := t.TempDir()
	blocker := filepath.Join(blockedRoot, paths.ProjectDataDir)
	if err := fileutil.WriteSecureFile(blocker, []byte("file-blocker")); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if err := WriteKernelCommitIdentity(blockedRoot, validSHA, rec); err == nil {
		t.Fatal("expected MkdirAll error when .zqk is a regular file")
	}

	// Missing directory and empty input read fail-closed.
	emptyRoot := t.TempDir()
	if got, ok := ReadKernelCommitIdentity("", validSHA); ok || got != nil {
		t.Fatalf("expected false on empty root, got (%+v, %v)", got, ok)
	}
	if got, ok := ReadKernelCommitIdentity(emptyRoot, "  "); ok || got != nil {
		t.Fatalf("expected false on blank sha, got (%+v, %v)", got, ok)
	}
	if got, ok := ReadKernelCommitIdentity(emptyRoot, validSHA[:8]); ok || got != nil {
		t.Fatalf("expected false on missing dir, got (%+v, %v)", got, ok)
	}

	// Exact full-SHA read hits direct file lookup.
	okRoot := t.TempDir()
	if err := WriteKernelCommitIdentity(okRoot, strings.ToUpper(validSHA), rec); err != nil {
		t.Fatalf("WriteKernelCommitIdentity: %v", err)
	}
	exact, ok := ReadKernelCommitIdentity(okRoot, validSHA)
	if !ok || exact.AccountID != rec.AccountID {
		t.Fatalf("exact read = (%+v, %v), want AccountID=%s", exact, ok, rec.AccountID)
	}

	// Unreadable dir entry, invalid JSON, and empty AccountID are skipped in prefix lookup.
	dir := filepath.Join(sessionStateDir(okRoot), commitIdentitiesDirName)
	if err := fileutil.MkdirAll(filepath.Join(dir, "deadbeef1111.json"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir unreadable json dir: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(dir, "deadbeef2222.json"), []byte("{corrupt")); err != nil {
		t.Fatalf("write corrupt json: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(dir, "deadbeef3333.json"), []byte(`{"commit":"deadbeef3333","identity":{}}`)); err != nil {
		t.Fatalf("write empty account json: %v", err)
	}
	if got, found := ReadKernelCommitIdentity(okRoot, "deadbeef"); found || got != nil {
		t.Fatalf("expected fail-closed false for corrupt prefix entries, got (%+v, %v)", got, found)
	}
}

func TestHydrateIdentityFromSession_FullAndFallbackPaths(t *testing.T) {
	clearSessionAndGitEnv(t)
	ctx := context.Background()

	// Nil storage and missing session return base record.
	base := HydrateIdentityFromSession(ctx, "ZQK-1", pkgctx.NewSystemSecurityContext(), nil)
	if base.SessionID != "ZQK-1" || base.AccountID != pkgctx.SystemAccountID {
		t.Fatalf("nil storage hydration = %+v", base)
	}
	errStore := &boundarySessionStorage{readErr: errors.New("read failed")}
	fallback := HydrateIdentityFromSession(ctx, "ZQK-1", pkgctx.NewSystemSecurityContext(), errStore)
	if fallback.SessionID != "ZQK-1" || fallback.PersonaID != "" {
		t.Fatalf("read error hydration = %+v", fallback)
	}

	// Full hydration enriches all session fields and sets IsAgentSession.
	store := &boundarySessionStorage{
		byID: map[string]map[string]any{
			"ZQK-FULL": {
				objects.FieldKeyAccountID:        "ACC-SEAT-9",
				objects.FieldKeyPersonaRef:       "PER-ARCHITECT",
				objects.FieldKeyAgentID:          "seat-9",
				objects.FieldKeyHostSessionID:    "host-abc",
				objects.FieldKeyParentSessionRef: "ZQK-PARENT-1",
				objects.FieldKeySessionType:      SessionTypeAgentWorker,
			},
		},
	}
	hydrated := HydrateIdentityFromSession(ctx, "ZQK-FULL", pkgctx.NewSystemSecurityContext(), store)
	if hydrated.AccountID != "ACC-SEAT-9" || hydrated.PersonaID != "PER-ARCHITECT" || hydrated.AgentID != "seat-9" {
		t.Fatalf("hydrated core fields mismatch: %+v", hydrated)
	}
	if hydrated.HostSessionID != "host-abc" || hydrated.ParentSessionID != "ZQK-PARENT-1" || !hydrated.IsAgentSession {
		t.Fatalf("hydrated session bindings mismatch: %+v", hydrated)
	}

	// Explicit non-system AccountID on SecurityContext is preserved.
	explicitSec := pkgctx.NewSecurityContext("ACC-EXPLICIT", nil, nil)
	preserved := HydrateIdentityFromSession(ctx, "ZQK-FULL", explicitSec, store)
	if preserved.AccountID != "ACC-EXPLICIT" {
		t.Fatalf("expected explicit AccountID preserved, got %q", preserved.AccountID)
	}
}

func TestSessionSeatsAndStartAgentProcessBoundaries(t *testing.T) {
	t.Parallel()

	// NormalizeSeatSlug boundaries: separators, symbols, truncation to 24 chars.
	slugCases := []struct {
		raw  string
		want string
	}{
		{raw: "  Team.Alpha/Seat 01!! ", want: "team-alpha-seat-01"},
		{raw: "--__abcdefghijklmnopqrstuvwxyz0123456789__--", want: "abcdefghijklmnopqrstuvwx"},
	}
	for _, tc := range slugCases {
		if got := NormalizeSeatSlug(tc.raw); got != tc.want {
			t.Fatalf("NormalizeSeatSlug(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	// resolveAgentWorkerAccountID fail-closed branches.
	if got := resolveAgentWorkerAccountID("", pkgctx.SystemAccountID, "seat-1"); got != pkgctx.SystemAccountID {
		t.Fatalf("empty root = %q, want %q", got, pkgctx.SystemAccountID)
	}
	corruptRoot := t.TempDir()
	seatsPath := filepath.Join(corruptRoot, paths.ProjectDataDir, paths.StateDir, agentSeatsStateFile)
	if err := fileutil.MkdirAll(filepath.Dir(seatsPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir seats dir: %v", err)
	}
	if err := fileutil.WriteSecureFile(seatsPath, []byte("{bad-json")); err != nil {
		t.Fatalf("write bad seats json: %v", err)
	}
	if got := resolveAgentWorkerAccountID(corruptRoot, "", "seat-1"); got != "" {
		t.Fatalf("bad json seat resolve = %q, want empty", got)
	}

	sysOnlyRoot := t.TempDir()
	sysSeatsPath := filepath.Join(sysOnlyRoot, paths.ProjectDataDir, paths.StateDir, agentSeatsStateFile)
	if err := fileutil.MkdirAll(filepath.Dir(sysSeatsPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir sys seats dir: %v", err)
	}
	if err := fileutil.WriteSecureFile(sysSeatsPath, []byte(`{"seats":[{"seat_name":"seat-1","account_id":"ACC-SYSTEM"},{"seat_name":"seat-2","account_id":""}]}`)); err != nil {
		t.Fatalf("write sys seats json: %v", err)
	}
	if got := resolveAgentWorkerAccountID(sysOnlyRoot, pkgctx.SystemAccountID, "seat-1"); got != pkgctx.SystemAccountID {
		t.Fatalf("system-only seats resolve = %q, want %q", got, pkgctx.SystemAccountID)
	}

	// StartAgentProcessSession populates parent_session_ref and host_session_id.
	sp := &boundarySessionStorage{}
	sid, err := StartAgentProcessSession(
		context.Background(),
		t.TempDir(),
		"agent-proc",
		"ACC-PROC",
		"seat-proc",
		"PER-DEV",
		"ZQK-PARENT-9",
		"host-proc-9",
		sp,
	)
	if err != nil {
		t.Fatalf("StartAgentProcessSession: %v", err)
	}
	created := sp.byID[sid]
	if objects.GetString(created, objects.FieldKeyParentSessionRef) != "ZQK-PARENT-9" || objects.GetString(created, objects.FieldKeyHostSessionID) != "host-proc-9" {
		t.Fatalf("missing parent/host fields on created session: %+v", created)
	}
}

func TestUpdatePersonaTouchAndReuseErrorBoundaries(t *testing.T) {
	clearSessionAndGitEnv(t)
	ctx := context.Background()
	root := t.TempDir()

	// UpdatePersona missing args and read error.
	if _, _, err := UpdatePersona(ctx, "", "ZQK-1", "PER-A", "", &boundarySessionStorage{}); err == nil {
		t.Fatal("expected error for missing projectRoot")
	}
	if _, _, err := UpdatePersona(ctx, root, "ZQK-MISSING", "PER-A", "", &boundarySessionStorage{}); err == nil {
		t.Fatal("expected read error for missing session")
	}

	// UpdatePersona empty accountID fallback to ACC-SYSTEM and update failure.
	updFailStore := &boundarySessionStorage{
		byID: map[string]map[string]any{
			"ZQK-UPD-FAIL": {objects.FieldKeyPersonaRef: "PER-OLD"},
		},
		updateErr: errors.New("write denied"),
	}
	oldP, _, err := UpdatePersona(ctx, root, "ZQK-UPD-FAIL", "PER-NEW", "", updFailStore)
	if err == nil || oldP != "PER-OLD" {
		t.Fatalf("UpdatePersona update failure = (%q, %v), want (PER-OLD, err)", oldP, err)
	}

	// UpdatePersona re-read failure after successful update falls back to mutated existing map.
	rereadFailStore := &boundarySessionStorage{
		byID: map[string]map[string]any{
			"ZQK-REREAD": {
				objects.FieldKeyAccountID:  "ACC-EXISTING",
				objects.FieldKeyPersonaRef: "PER-OLD",
			},
		},
		readErr:      errors.New("transient reread error"),
		readErrAfter: 1,
	}
	_, fallbackObj, err := UpdatePersona(ctx, root, "ZQK-REREAD", "PER-NEXT", "", rereadFailStore)
	if err != nil || objects.GetString(fallbackObj, objects.FieldKeyPersonaRef) != "PER-NEXT" {
		t.Fatalf("UpdatePersona reread fallback = (%+v, %v)", fallbackObj, err)
	}

	// Touch with parent/host bindings, nil session read, and empty map read.
	t.Setenv(zqkenv.ParentSessionID().Name(), "ZQK-P1")
	t.Setenv(zqkenv.HostSessionID().Name(), "host-t1")
	bindStore := &boundarySessionStorage{byID: map[string]map[string]any{"ZQK-T1": {objects.FieldKeyStatus: StatusActive}}}
	if err := Touch(ctx, root, "ZQK-T1", "", "", bindStore); err != nil {
		t.Fatalf("Touch with bindings: %v", err)
	}
	if bindStore.lastUpdateMap[objects.FieldKeyParentSessionRef] != "ZQK-P1" || bindStore.lastUpdateMap[objects.FieldKeyHostSessionID] != "host-t1" {
		t.Fatalf("Touch binding updates = %+v", bindStore.lastUpdateMap)
	}

	clearSessionAndGitEnv(t)
	if err := Touch(ctx, root, "ZQK-NIL", "", "", &boundarySessionStorage{returnNilObj: true}); err == nil {
		t.Fatal("expected error when Read returns nil object")
	}
	emptyMapStore := &boundarySessionStorage{byID: map[string]map[string]any{"ZQK-EMPTY": {}}}
	if err := Touch(ctx, root, "ZQK-EMPTY", "", "", emptyMapStore); err == nil {
		t.Fatal("expected error when session has neither title nor status")
	}

	// TryReuse logs swallowed error when End fails on an idle-expired session.
	expRoot := t.TempDir()
	cfgDir := filepath.Join(expRoot, paths.ConfigDir)
	if err := fileutil.MkdirAll(cfgDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir cfg dir: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(cfgDir, paths.ZqkConfigFileName), []byte("session:\n  idle_timeout: 1ns\n")); err != nil {
		t.Fatalf("write idle timeout cfg: %v", err)
	}
	expStore := &boundarySessionStorage{
		byID: map[string]map[string]any{
			"ZQK-EXP-ERR": {
				objects.FieldKeyStatus:    StatusActive,
				objects.FieldKeyAccountID: pkgctx.SystemAccountID,
				objects.FieldKeyUpdatedAt: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339),
			},
		},
		updateErr: errors.New("end failed"),
	}
	if !WritePersistedID(ctx, expRoot, "ZQK-EXP-ERR", pkgctx.SystemAccountID, expStore) {
		t.Fatal("WritePersistedID failed")
	}
	if sid, ok := TryReuse(ctx, expRoot, "reuse", pkgctx.SystemAccountID, expStore); ok || sid != "" {
		t.Fatalf("expected failed idle reuse, got (%q, %v)", sid, ok)
	}
}
