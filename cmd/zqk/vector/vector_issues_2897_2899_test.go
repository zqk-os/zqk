package vector

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestVectorIssue2897_EvaluateYAMLPreservesSnakeCase(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", t.TempDir())

	cmd := NewVectorCmd()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"evaluate", "-f", "yaml"})

	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("vector evaluate -f yaml failed: %v", err)
	}
	if stderr.Len() != 0 {
		t.Errorf("expected empty stderr, got: %q", stderr.String())
	}

	out := stdout.String()
	if !strings.Contains(out, "vector_id:") {
		t.Errorf("expected YAML to contain snake_case key vector_id:, got:\n%s", out)
	}
	if !strings.Contains(out, "evaluated_at:") {
		t.Errorf("expected YAML to contain snake_case key evaluated_at:, got:\n%s", out)
	}
	if strings.Contains(out, "vectorid:") || strings.Contains(out, "evaluatedat:") {
		t.Errorf("unexpected collapsed YAML keys in output:\n%s", out)
	}

	var parsed map[string]any
	if err := yaml.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("failed to unmarshal yaml output: %v", err)
	}
}

func TestVectorIssue2898_SteerRejectsGibberish(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", t.TempDir())

	cmd := NewVectorCmd()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"steer", "gibberish asdf qwer"})

	err := cmd.ExecuteContext(context.Background())
	if err == nil {
		t.Fatalf("expected error for gibberish steer input, got nil (stdout=%q)", stdout.String())
	}
	if !strings.Contains(err.Error(), "gibberish asdf qwer") {
		t.Errorf("expected error to name bad input, got: %v", err)
	}
}

func TestVectorIssue2898_EvaluatePositionalIDAndAll(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", t.TempDir())

	t.Run("unknown positional ID fails non-zero", func(t *testing.T) {
		cmd := NewVectorCmd()
		var stdout, stderr bytes.Buffer
		cmd.SetOut(&stdout)
		cmd.SetErr(&stderr)
		cmd.SetArgs([]string{"evaluate", "NOSUCH-VECTOR"})

		err := cmd.ExecuteContext(context.Background())
		if err == nil {
			t.Fatalf("expected error for unknown vector ID, got nil (stdout=%q)", stdout.String())
		}
		if !strings.Contains(err.Error(), "NOSUCH-VECTOR") {
			t.Errorf("expected error to name NOSUCH-VECTOR, got: %v", err)
		}
	})

	t.Run("valid positional ID filters to single vector", func(t *testing.T) {
		cmd := NewVectorCmd()
		var stdout, stderr bytes.Buffer
		cmd.SetOut(&stdout)
		cmd.SetErr(&stderr)
		cmd.SetArgs([]string{"evaluate", "VEC-SECURITY", "-f", "json"})

		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("vector evaluate VEC-SECURITY failed: %v", err)
		}
		if stderr.Len() != 0 {
			t.Errorf("expected empty stderr, got: %q", stderr.String())
		}

		var payload struct {
			Results []struct {
				VectorID string `json:"vector_id"`
			} `json:"results"`
			TotalEvaluated int `json:"total_evaluated"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
			t.Fatalf("failed to decode JSON: %v\n%s", err, stdout.String())
		}
		if payload.TotalEvaluated != 1 || len(payload.Results) != 1 {
			t.Fatalf("expected 1 evaluated vector, got total=%d len=%d", payload.TotalEvaluated, len(payload.Results))
		}
		if payload.Results[0].VectorID != "VEC-SECURITY" {
			t.Errorf("expected VEC-SECURITY, got %q", payload.Results[0].VectorID)
		}
	})

	t.Run("positional ID combined with --all fails", func(t *testing.T) {
		cmd := NewVectorCmd()
		var stdout, stderr bytes.Buffer
		cmd.SetOut(&stdout)
		cmd.SetErr(&stderr)
		cmd.SetArgs([]string{"evaluate", "VEC-SECURITY", "--all"})

		if err := cmd.ExecuteContext(context.Background()); err == nil {
			t.Fatal("expected error when passing both positional vector ID and --all")
		}
	})
}

func TestVectorIssue2899_ListShowsZeroScoreAs000(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", t.TempDir())

	// 1. Before evaluation, scores should be "-"
	listBefore := NewVectorCmd()
	var beforeOut bytes.Buffer
	listBefore.SetOut(&beforeOut)
	listBefore.SetArgs([]string{"list"})
	if err := listBefore.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("vector list before evaluate failed: %v", err)
	}
	if !strings.Contains(beforeOut.String(), " - ") {
		t.Errorf("expected '-' for unevaluated vectors, got:\n%s", beforeOut.String())
	}

	// 2. Evaluate in empty project -> scores are 0.00
	evalCmd := NewVectorCmd()
	var evalOut bytes.Buffer
	evalCmd.SetOut(&evalOut)
	evalCmd.SetArgs([]string{"evaluate", "--all"})
	if err := evalCmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("vector evaluate failed: %v", err)
	}

	// 3. After evaluation, zero score should display as "0.00", not "-"
	listAfter := NewVectorCmd()
	var afterOut bytes.Buffer
	listAfter.SetOut(&afterOut)
	listAfter.SetArgs([]string{"list"})
	if err := listAfter.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("vector list after evaluate failed: %v", err)
	}
	for _, line := range strings.Split(afterOut.String(), "\n") {
		if strings.HasPrefix(line, "VEC-") {
			if !strings.Contains(line, "0.00") {
				t.Errorf("expected evaluated zero score to render as 0.00, got line: %q", line)
			}
			if strings.Contains(line, " - ") {
				t.Errorf("expected evaluated zero score not to render as '-', got line: %q", line)
			}
		}
	}
}
