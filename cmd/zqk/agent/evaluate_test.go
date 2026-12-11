package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

func seedEvaluateTestSession(t *testing.T, provider storage.ObjectStorageProvider, sessionID string) {
	t.Helper()
	ctx := context.Background()
	sec := pkgctx.NewSystemSecurityContext()
	obj := map[string]any{
		objects.FieldKeyID:            sessionID,
		objects.FieldKeyKind:          objects.KindConvergenceSession,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyTitle:         "Test session " + sessionID,
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
	}
	if err := provider.Create(ctx, sec, obj); err != nil {
		t.Fatalf("seed session %s: %v", sessionID, err)
	}
}

func TestNewEvaluateCmd(t *testing.T) {
	cmd := NewEvaluateCmd()
	if cmd == nil {
		t.Fatalf("expected non-nil evaluate command")
	}
	if cmd.Flags().Lookup("session-id") == nil {
		t.Errorf("expected --session-id flag")
	}
}

func TestEvaluateCmd_MissingSessionID(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	out, err := executeAgentCommand(t, tempDir, provider, "evaluate-run")
	if err == nil || !strings.Contains(err.Error(), "requires --session-id") {
		t.Fatalf("expected requires --session-id error, got: %v (out: %s)", err, out)
	}
}

func TestEvaluateCmd_UnknownSessionReturnsError(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	out, err := executeAgentCommand(t, tempDir, provider, "evaluate-run", "--session-id", "SES-DOES-NOT-EXIST")
	if err == nil {
		t.Fatalf("expected non-zero error for unknown session ID, got nil (out: %s)", out)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "not found") {
		t.Errorf("expected 'not found' error, got: %v", err)
	}
}

func TestEvaluateCmd_Success(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	seedEvaluateTestSession(t, provider, "CVS-12345")

	out, err := executeAgentCommand(t, tempDir, provider, "evaluate-run", "--session-id", "CVS-12345")
	if err != nil {
		t.Fatalf("unexpected error executing evaluate: %v", err)
	}

	if !strings.Contains(out, "Evaluated session CVS-12345") {
		t.Errorf("expected output to contain session id, got: %s", out)
	}
}

func TestEvaluateCmd_JSONOutput(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	seedEvaluateTestSession(t, provider, "CVS-JSON-001")

	out, err := executeAgentCommand(t, tempDir, provider, "evaluate-run", "--session-id", "CVS-JSON-001", "-f", "json")
	if err != nil {
		t.Fatalf("unexpected error executing evaluate -f json: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &parsed); err != nil {
		t.Fatalf("expected valid JSON output, got error %v, raw: %s", err, out)
	}
	if parsed["session_id"] != "CVS-JSON-001" {
		t.Errorf("expected session_id CVS-JSON-001, got %v", parsed["session_id"])
	}
	if parsed["adherence"] != true {
		t.Errorf("expected adherence=true, got %v", parsed["adherence"])
	}
}
