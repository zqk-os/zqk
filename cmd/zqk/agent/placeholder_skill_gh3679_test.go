package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAgentNew_PlaceholderSkillStaysProposedAndExportWarns_GH3679(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	out, err := executeAgentCommand(t, tempDir, provider, "new", "Field Researcher")
	if err != nil {
		t.Fatalf("agent new: %v\n%s", err, out)
	}
	personaID, skillID := parseAgentNewIDs(t, out)
	flushAgentNewObjects(t, tempDir, provider)

	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	assertObjectStatus(t, provider, ctx, secCtx, personaID, objects.ObjectStatusProposed)
	assertObjectStatus(t, provider, ctx, secCtx, skillID, objects.ObjectStatusProposed)
	skill, readErr := provider.Read(ctx, secCtx, skillID)
	if readErr != nil {
		t.Fatalf("read skill %s: %v", skillID, readErr)
	}
	if got := objects.GetString(skill, objects.FieldKeyInstructions); got != "TODO: Add instructions here." {
		t.Fatalf("skill instructions = %q, want placeholder", got)
	}

	exportOut, exportErr := executeAgentCommand(t, tempDir, provider, "roster", "export", "--vendor", "claude_code", "-f", "json")
	if exportErr != nil {
		t.Fatalf("roster export: %v\n%s", exportErr, exportOut)
	}
	var payload struct {
		Warnings []string `json:"warnings"`
		Written  []string `json:"written"`
	}
	if err := json.Unmarshal([]byte(exportOut), &payload); err != nil {
		t.Fatalf("decode export: %v\n%s", err, exportOut)
	}
	if !warningsNameSkill(payload.Warnings, skillID) {
		t.Fatalf("export warnings = %v, want a warning naming placeholder skill %s", payload.Warnings, skillID)
	}
	if fileutil.Exists(filepath.Join(tempDir, ".claude", "agents", "zqk-agent-2.md")) {
		t.Fatalf("unequipped Field Researcher was exported as ready")
	}
	if !fileutil.Exists(filepath.Join(tempDir, ".claude", "agents", "zqk-operator.md")) {
		t.Fatalf("existing operator persona with real instructions was not exported")
	}
}

func parseAgentNewIDs(t *testing.T, out string) (string, string) {
	t.Helper()
	var personaID, skillID string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Persona ID:") {
			personaID = strings.TrimSpace(strings.TrimPrefix(line, "Persona ID:"))
		}
		if strings.HasPrefix(line, "Skill Placeholder ID:") {
			skillID = strings.TrimSpace(strings.TrimPrefix(line, "Skill Placeholder ID:"))
		}
	}
	if personaID == "" || skillID == "" {
		t.Fatalf("agent new output missing IDs:\n%s", out)
	}
	return personaID, skillID
}

func flushAgentNewObjects(t *testing.T, root string, store storage.ObjectStorageProvider) {
	t.Helper()
	flushCtx, flushCancel := storage.DurabilityFlushContext()
	defer flushCancel()
	if err := storage.EnsureCLIObjectMutationVisibleForProvider(flushCtx, store, root, []string{"persona", "agent_skill"}); err != nil {
		t.Fatalf("EnsureCLIObjectMutationVisibleForProvider: %v", err)
	}
}

func assertObjectStatus(t *testing.T, store storage.ObjectStorageProvider, ctx context.Context, secCtx *pkgctx.SecurityContext, id, want string) {
	t.Helper()
	obj, err := store.Read(ctx, secCtx, id)
	if err != nil {
		t.Fatalf("read %s: %v", id, err)
	}
	if got := objects.GetString(obj, objects.FieldKeyStatus); got != want {
		t.Fatalf("%s status=%q want %q", id, got, want)
	}
}

func warningsNameSkill(warnings []string, skillID string) bool {
	for _, w := range warnings {
		if strings.Contains(w, skillID) && strings.Contains(strings.ToLower(w), "todo") {
			return true
		}
	}
	return false
}
