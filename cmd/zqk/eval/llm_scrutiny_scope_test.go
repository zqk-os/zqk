package eval

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	pkgeval "github.com/zqk-os/zqk/pkg/eval"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestLLMScrutiny_FreshProjectDefaultScansProjectOnly(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)

	// Seed a cross-project transcript in the user's home harness brain directory.
	brainDir := filepath.Join(fakeHome, ".gemini", "antigravity-cli", "brain")
	if err := fileutil.EnsureDir(brainDir); err != nil {
		t.Fatalf("mkdir brainDir: %v", err)
	}
	transcriptLine := `{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"SUCCESS","created_at":"2026-12-10T10:00:00Z","tool_calls":[{"name":"invoke_subagent","args":{"Model":"\"claude-3.5\""}}]}` + "\n"
	if err := fileutil.WriteSecureFile(filepath.Join(brainDir, "transcript-other-project.jsonl"), []byte(transcriptLine)); err != nil {
		t.Fatalf("write external transcript: %v", err)
	}

	// Fresh project with zero local logs.
	freshProject := t.TempDir()
	t.Chdir(freshProject)

	// 1. Default run (no --include-user-logs) must NOT read fakeHome logs.
	cmd := NewEvalCmd()
	var jsonBuf bytes.Buffer
	cmd.SetOut(&jsonBuf)
	cmd.SetArgs([]string{"llm-scrutiny", "--format", "json"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("llm-scrutiny default failed: %v", err)
	}

	var rep pkgeval.ScrutinyReport
	if err := json.Unmarshal(jsonBuf.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal default JSON report: %v (raw: %s)", err, jsonBuf.String())
	}
	if rep.TotalInteractions != 0 || rep.LogsParsed != 0 {
		t.Fatalf("fresh project default run must return 0 interactions and 0 logs parsed, got interactions=%d logs=%d", rep.TotalInteractions, rep.LogsParsed)
	}
	if len(rep.ScannedLocations) != 1 || rep.ScannedLocations[0].Scope != "project" {
		t.Fatalf("expected only project-scoped scanned location, got %+v", rep.ScannedLocations)
	}

	// 2. Explicit opt-in with --include-user-logs discovers user logs and sanitizes quoted model names.
	cmdOptIn := NewEvalCmd()
	var optInBuf bytes.Buffer
	cmdOptIn.SetOut(&optInBuf)
	cmdOptIn.SetArgs([]string{"llm-scrutiny", "--include-user-logs", "--format", "json"})
	if err := cmdOptIn.Execute(); err != nil {
		t.Fatalf("llm-scrutiny --include-user-logs failed: %v", err)
	}

	var repOptIn pkgeval.ScrutinyReport
	if err := json.Unmarshal(optInBuf.Bytes(), &repOptIn); err != nil {
		t.Fatalf("unmarshal opt-in JSON report: %v", err)
	}
	if repOptIn.LogsParsed != 1 || repOptIn.TotalInteractions != 1 {
		t.Fatalf("expected 1 user log and 1 interaction with --include-user-logs, got logs=%d interactions=%d", repOptIn.LogsParsed, repOptIn.TotalInteractions)
	}
	if len(repOptIn.Rankings) != 1 || repOptIn.Rankings[0].Model != "claude-3.5" {
		t.Fatalf("expected sanitized model name 'claude-3.5' (no literal quotes), got %+v", repOptIn.Rankings)
	}
	if len(repOptIn.ScannedLocations) != 2 {
		t.Fatalf("expected 2 scanned locations (project + user), got %+v", repOptIn.ScannedLocations)
	}

	// 3. Table output includes scanned locations.
	cmdTable := NewEvalCmd()
	var tableBuf bytes.Buffer
	cmdTable.SetOut(&tableBuf)
	cmdTable.SetArgs([]string{"llm-scrutiny", "--format", "table"})
	if err := cmdTable.Execute(); err != nil {
		t.Fatalf("llm-scrutiny table failed: %v", err)
	}
	if !strings.Contains(tableBuf.String(), "Scanned Locations") {
		t.Errorf("expected table output to list Scanned Locations, got:\n%s", tableBuf.String())
	}
}
