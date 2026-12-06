package eval

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestEvalRun_ShortTemplateNameAndFailurePath(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", root)
	t.Chdir(root)

	// 1. Missing --template returns error.
	cmd := NewEvalCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{"run"})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "--template is required") {
		t.Fatalf("expected --template is required error, got %v", err)
	}

	// 2. Short template name resolves under .zqk/eval/templates/<name>.yaml and fails on dirty file.
	tmplDir := filepath.Join(root, paths.ProjectDataDir, "eval", "templates")
	if err := fileutil.MkdirAll(tmplDir, 0o755); err != nil {
		t.Fatalf("mkdir templates: %v", err)
	}
	tmplYAML := `schema_version: 1
kind: eval_template
template_id: EVAL-SHORT-TEST
title: Short Template Test
target:
  kind: file_glob
  patterns:
    - "sample/**/*.go"
fast_path:
  enabled: true
  max_complexity: 25
  rules:
    - no_raw_os_calls
dimensions:
  HCODE:
    weight: 1.0
    threshold: 4.0
remediation:
  auto_mint: false
`
	if err := fileutil.WriteFile(filepath.Join(tmplDir, "short-hygiene.yaml"), []byte(tmplYAML), 0o644); err != nil {
		t.Fatalf("write template: %v", err)
	}
	sampleDir := filepath.Join(root, "sample")
	if err := fileutil.MkdirAll(sampleDir, 0o755); err != nil {
		t.Fatalf("mkdir sample: %v", err)
	}
	dirtyGo := "package sample\n\nimport \"os\"\n\nfunc bad(p string) ([]byte, error) {\n\treturn os." + "ReadFile(p)\n}\n"
	if err := fileutil.WriteFile(filepath.Join(sampleDir, "bad.go"), []byte(dirtyGo), 0o644); err != nil {
		t.Fatalf("write bad.go: %v", err)
	}

	buf.Reset()
	cmd = NewEvalCmd()
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{"run", "--template", "short-hygiene", "--target", "sample", "--auto-mint=false", "--json"})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "evaluation failed against template EVAL-SHORT-TEST") {
		t.Fatalf("expected evaluation failure for dirty file, got %v", err)
	}
	if !strings.Contains(buf.String(), "EVAL-SHORT-TEST") {
		t.Fatalf("expected JSON output with template ID, got %s", buf.String())
	}
}

func TestEvalLLMScrutiny_DirLogTraceModelFilterAndTop(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", root)
	t.Chdir(root)

	logsDir := filepath.Join(root, "custom-logs")
	if err := fileutil.MkdirAll(logsDir, 0o755); err != nil {
		t.Fatalf("mkdir custom-logs: %v", err)
	}
	// Write a .jsonl transcript with 2 models and a .log trace file.
	jsonl := `{"model":"model-a","status":"success","prompt":"p1","response":"r1"}` + "\n" +
		`{"model":"model-b","status":"error","prompt":"p2","error":"timeout"}` + "\n"
	if err := fileutil.WriteFile(filepath.Join(logsDir, "transcript.jsonl"), []byte(jsonl), 0o644); err != nil {
		t.Fatalf("write jsonl: %v", err)
	}
	traceLog := "2026-12-06T00:00:00Z INFO llm_call model=model-a status=success\n"
	if err := fileutil.WriteFile(filepath.Join(logsDir, "trace.log"), []byte(traceLog), 0o644); err != nil {
		t.Fatalf("write trace.log: %v", err)
	}

	// 1. Directory --logs with --top 1 and -f yaml.
	var buf bytes.Buffer
	cmd := NewEvalCmd()
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{"llm-scrutiny", "--logs", logsDir, "--top", "1", "-f", "yaml"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("llm-scrutiny dir failed: %v", err)
	}

	// 2. Single .log file with --model filter.
	buf.Reset()
	cmd = NewEvalCmd()
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{"llm-scrutiny", "--logs", filepath.Join(logsDir, "trace.log"), "--model", "model-b", "-f", "json"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("llm-scrutiny trace.log failed: %v", err)
	}

	// 3. Nonexistent --logs path returns error.
	cmd = NewEvalCmd()
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{"llm-scrutiny", "--logs", filepath.Join(root, "does-not-exist")})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "failed to access logs path") {
		t.Fatalf("expected failed to access logs path error, got %v", err)
	}
}
