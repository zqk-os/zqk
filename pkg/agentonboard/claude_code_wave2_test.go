package agentonboard

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRun_ExplicitVendorsClaudeCodeWithoutMarkers(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	res, err := Run(Options{
		ProjectRoot:  root,
		SkipSeat:     true,
		VendorFilter: NormalizeVendorFilter("claude_code"),
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if res.Status != ResultSuccess {
		t.Fatalf("expected status=%s, got %s", ResultSuccess, res.Status)
	}

	// #1306: CLAUDE.md and .zqk/agent_packs/claude_code/BOOT.md must be written
	claudeMDPath := filepath.Join(root, "CLAUDE.md")
	if !fileutil.Exists(claudeMDPath) {
		t.Fatal("expected CLAUDE.md to be written when --vendors claude_code is set")
	}
	bootPath := filepath.Join(root, ".zqk", "agent_packs", "claude_code", "BOOT.md")
	if !fileutil.Exists(bootPath) {
		t.Fatal("expected .zqk/agent_packs/claude_code/BOOT.md to be written")
	}

	// #1308: CLAUDE.md must respect Claude Code's human-in-the-loop permission model
	rawClaudeMD, err := fileutil.ReadFile(claudeMDPath)
	if err != nil {
		t.Fatalf("read CLAUDE.md: %v", err)
	}
	claudeMD := string(rawClaudeMD)
	if strings.Contains(claudeMD, "NEVER yield control or go idle") {
		t.Fatal("CLAUDE.md must not contain anti-idle mandate (#1308)")
	}
	if strings.Contains(claudeMD, "./scripts/install.sh") {
		t.Fatal("CLAUDE.md must not reference internal ./scripts/install.sh (#1308)")
	}
	if !strings.Contains(claudeMD, "permission") {
		t.Fatal("CLAUDE.md should document Claude Code permission model (#1308)")
	}
	if !strings.Contains(claudeMD, "--max-tokens 2000 -f compact") {
		t.Fatal("CLAUDE.md should recommend compact grep output mode (#1353)")
	}
	if strings.Contains(claudeMD, "sub-15ms") {
		t.Fatal("CLAUDE.md must not include unverified sub-15ms latency claims (#1353)")
	}

	// #1309: .claude/settings.json must be written with Agent matcher, and not Antigravity .agents/hooks.json
	settingsPath := filepath.Join(root, ".claude", "settings.json")
	if !fileutil.Exists(settingsPath) {
		t.Fatal("expected .claude/settings.json to be written for Claude Code (#1309)")
	}
	rawSettings, err := fileutil.ReadFile(settingsPath)
	if err != nil {
		t.Fatalf("read .claude/settings.json: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(rawSettings, &parsed); err != nil {
		t.Fatalf("invalid JSON in .claude/settings.json: %v", err)
	}
	if !strings.Contains(string(rawSettings), `"matcher": "Agent"`) {
		t.Fatal(".claude/settings.json must use Claude Code Agent matcher (#1309)")
	}
	if fileutil.Exists(filepath.Join(root, ".agents", "hooks.json")) {
		t.Fatal("Antigravity .agents/hooks.json should not be created for --vendors claude_code (#1309)")
	}
}

func TestDetectVendors_MCPJSONDetectsClaudeCode(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := fileutil.WriteStandardFile(filepath.Join(root, ".mcp.json"), []byte(`{"mcpServers":{}}`)); err != nil {
		t.Fatalf("write .mcp.json: %v", err)
	}
	detected := DetectVendors(root)
	if !hasVendor(detected, VendorClaudeCode) {
		t.Fatalf("expected .mcp.json to detect claude_code (#1307), got %+v", detected)
	}
}
