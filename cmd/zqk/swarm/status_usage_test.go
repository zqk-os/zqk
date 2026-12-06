package swarm

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	pkgswarm "github.com/zqk-os/zqk/pkg/swarm"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestBuildSwarmStatusIncludesPerModelUsageRollup(t *testing.T) {
	root := t.TempDir()
	ledgerPath := paths.LLMUsageLedgerPath(root)
	if err := fileutil.EnsureDir(filepath.Dir(ledgerPath)); err != nil {
		t.Fatalf("mkdir ledger dir: %v", err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	lines := strings.Join([]string{
		`{"timestamp":"` + now + `","execution_id":"e-heavy","task_id":"ATK-1","provider":"anthropic","model":"claude-opus-5-5","prompt_tokens":7,"completion_tokens":3,"total_tokens":10,"cost_usd":0.05,"status":"success"}`,
		`{"timestamp":"` + now + `","execution_id":"e-local","task_id":"ATK-2","provider":"openai","model":"qwen3.8:latest","prompt_tokens":12,"completion_tokens":8,"total_tokens":20,"cost_usd":0,"status":"success"}`,
	}, "\n") + "\n"
	if err := fileutil.WriteFile(ledgerPath, []byte(lines), paths.FilePerm644); err != nil {
		t.Fatalf("write ledger: %v", err)
	}

	sp, err := storage.NewFileObjectStorage(root)
	if err != nil {
		t.Fatalf("NewFileObjectStorage: %v", err)
	}
	payload, err := BuildSwarmStatus(context.Background(), sp, pkgctx.NewSystemSecurityContext())
	if err != nil {
		t.Fatalf("BuildSwarmStatus: %v", err)
	}

	rawJSON, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	text := string(rawJSON)
	for _, want := range []string{"claude-opus-5-5", "qwen3.8:latest", `"total_runs":2`, `"total_tokens":30`} {
		if !strings.Contains(text, want) {
			t.Fatalf("expected swarm status JSON to contain %s, got: %s", want, text)
		}
	}

	swarmMap, ok := payload["swarm"].(map[string]any)
	if !ok {
		t.Fatalf("missing swarm map in payload")
	}
	usageMap, ok := swarmMap["usage"].(map[string]any)
	if !ok {
		t.Fatalf("missing usage map in swarm payload")
	}
	byModel, ok := usageMap["by_model"].([]pkgswarm.ProviderModelUsage)
	if !ok || len(byModel) != 2 {
		t.Fatalf("expected 2 per-model usage entries, got %#v", usageMap["by_model"])
	}
}
