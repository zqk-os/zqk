package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/authcred"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"github.com/zqk-os/zqk/pkg/zqksession"
)

const (
	gh2881SeatAccount = "ACC-AGENT-WORKER-A"
	gh2881SeatKey     = "zqk_ak_seat_worker_a_acceptance_2881"
	gh2881SeatRole    = "ROL-AGENT-SEAT"
)

func setupGH2881SeatProject(t *testing.T) string {
	t.Helper()

	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")
	t.Setenv(zqkenv.AccountID().Name(), "")
	t.Setenv(zqkenv.SessionID().Name(), "")
	t.Setenv(zqkenv.Persona().Name(), "")

	projectRoot := t.TempDir()
	if err := fileutil.EnsureDir(paths.ProjectDataDirPath(projectRoot)); err != nil {
		t.Fatal(err)
	}
	t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)

	createSchemas(t, projectRoot)
	// Agent-onboard seats have roles but no persona_ref — the #2881 failure mode.
	writeBoundAccountFixture(t, projectRoot, gh2881SeatAccount, []string{gh2881SeatRole}, "")

	dir := filepath.Join(projectRoot, paths.ProcessKeystoreDir)
	if err := fileutil.EnsureDir(dir); err != nil {
		t.Fatal(err)
	}
	entry := "account_id: " + gh2881SeatAccount +
		"\ncredential_hash: " + authcred.HashAPIKey(gh2881SeatKey) +
		"\nid: KEY-SEAT-2881\nkey_type: api_key\nrevoked: false\nstatus: active\n"
	if err := fileutil.WriteSecureFile(filepath.Join(dir, "seat-key.yaml"), []byte(entry)); err != nil {
		t.Fatal(err)
	}
	return projectRoot
}

// TestAuthWhoami_SeatKeyIdentityParity_GH2881 ensures whoami's effective-account
// resolution matches ResolveActiveAccountFromEnv (attest record + pre-edit hook)
// for seat keys, including persona-less onboarded seats that fail full RBAC resolve.
func TestAuthWhoami_SeatKeyIdentityParity_GH2881(t *testing.T) {
	projectRoot := setupGH2881SeatProject(t)
	t.Setenv(zqkenv.APIKey().Name(), gh2881SeatKey)
	t.Setenv(zqkenv.AgentID().Name(), "worker-a")

	effective, ok := authcred.ResolveActiveAccountFromEnv(projectRoot)
	if !ok || effective != gh2881SeatAccount {
		t.Fatalf("ResolveActiveAccountFromEnv = (%q,%v), want %s", effective, ok, gh2881SeatAccount)
	}
	// Persona-less onboarded seats authenticate with their seat role (#3128).
	seatCtx, err := resolveSecurityContext(projectRoot, gh2881SeatAccount)
	if err != nil {
		t.Fatalf("resolveSecurityContext for persona-less seat account: %v", err)
	}
	if seatCtx.AccountID != gh2881SeatAccount || len(seatCtx.Roles) != 1 || seatCtx.Roles[0] != gh2881SeatRole {
		t.Fatalf("seat security context = %#v, want %s with role %s", seatCtx, gh2881SeatAccount, gh2881SeatRole)
	}

	secCtx := resolveWhoamiSecurityContext(projectRoot, context.Background())
	if secCtx == nil || secCtx.AccountID != effective {
		t.Fatalf("whoami secCtx.AccountID = %#v, want %s (attest/hook parity)", secCtx, effective)
	}
	if secCtx.AccountID == pkgctx.SystemAccountID {
		t.Fatal("whoami still resolved ACC-SYSTEM for a seat key")
	}
	if len(secCtx.Roles) != 1 || secCtx.Roles[0] != gh2881SeatRole {
		t.Fatalf("whoami roles = %v, want [%s] (not admin)", secCtx.Roles, gh2881SeatRole)
	}

	rec := zqksession.ResolveWhoamiRecord(context.Background(), projectRoot, "", secCtx, nil)
	if rec.AccountID != effective {
		t.Fatalf("whoami record account = %q, want %s", rec.AccountID, effective)
	}
	if strings.Contains(rec.GitAuthorName, "System Account") {
		t.Fatalf("whoami git identity still system: %q <%s>", rec.GitAuthorName, rec.GitAuthorEmail)
	}
}

func TestAuthWhoami_SeatKeyAloneParity_GH2881(t *testing.T) {
	projectRoot := setupGH2881SeatProject(t)
	t.Setenv(zqkenv.APIKey().Name(), gh2881SeatKey)
	t.Setenv(zqkenv.AgentID().Name(), "")

	effective, ok := authcred.ResolveActiveAccountFromEnv(projectRoot)
	if !ok || effective != gh2881SeatAccount {
		t.Fatalf("ResolveActiveAccountFromEnv = (%q,%v), want %s", effective, ok, gh2881SeatAccount)
	}
	secCtx := resolveWhoamiSecurityContext(projectRoot, context.Background())
	if secCtx == nil || secCtx.AccountID != effective {
		t.Fatalf("whoami with key alone = %#v, want %s", secCtx, effective)
	}
}

func TestAuthWhoami_NoKeyFallbackParity_GH2881(t *testing.T) {
	projectRoot := setupGH2881SeatProject(t)
	t.Setenv(zqkenv.APIKey().Name(), "")
	t.Setenv(zqkenv.AgentID().Name(), "")

	if _, ok := authcred.ResolveActiveAccountFromEnv(projectRoot); ok {
		t.Fatal("expected no env account without key/agent")
	}
	secCtx := resolveWhoamiSecurityContext(projectRoot, context.Background())
	if secCtx == nil || secCtx.AccountID != pkgctx.GuestAccountID {
		t.Fatalf("whoami without key = %#v, want guest (attest/hook parity)", secCtx)
	}
}
