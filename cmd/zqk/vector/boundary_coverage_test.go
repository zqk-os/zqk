package vector

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestVectorCmd_RootDelegatesToList(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", t.TempDir())
	cmd := NewVectorCmd()

	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{})

	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("root vector command failed: %v", err)
	}
	if !strings.Contains(buf.String(), "VECTOR ID") {
		t.Fatalf("expected table header from root command, got:\n%s", buf.String())
	}
}

func TestVectorCmd_ListShowsPopulatedScore(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", root)

	evalCmd := NewVectorCmd()
	var evalBuf bytes.Buffer
	evalCmd.SetOut(&evalBuf)
	evalCmd.SetArgs([]string{"evaluate", "--all"})
	if err := evalCmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("vector evaluate failed: %v", err)
	}

	listCmd := NewVectorCmd()
	var listBuf bytes.Buffer
	listCmd.SetOut(&listBuf)
	listCmd.SetArgs([]string{"list"})
	if err := listCmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("vector list failed: %v", err)
	}
	if !strings.Contains(listBuf.String(), "VEC-SECURITY") {
		t.Fatalf("expected VEC-SECURITY in list output, got:\n%s", listBuf.String())
	}
}

func TestWriteVectorStructured_JSONMarshalError(t *testing.T) {
	cmd := NewVectorCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)

	handled, err := writeVectorStructured(cmd, "json", func() {})
	if !handled || err == nil {
		t.Fatalf("expected handled=true and json marshal error, got handled=%v err=%v", handled, err)
	}
}

func TestVectorCmd_SteerBoundariesAndFormats(t *testing.T) {
	t.Run("missing_directive_arg", func(t *testing.T) {
		t.Setenv("ZQK_PROJECT_ROOT", "")
		t.Setenv("ZQK_TEST_ROOT", t.TempDir())
		cmd := NewSteerCmd()
		if err := runVectorSteer(cmd, nil); err == nil || !strings.Contains(err.Error(), "steering directive required") {
			t.Fatalf("expected missing directive error, got %v", err)
		}
	})

	t.Run("colon_separator_short_name_and_json_output", func(t *testing.T) {
		t.Setenv("ZQK_PROJECT_ROOT", "")
		t.Setenv("ZQK_TEST_ROOT", t.TempDir())
		cmd := NewVectorCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"steer", "security:0.92", "-f", "json"})
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("vector steer colon absolute weight failed: %v", err)
		}
		if !strings.Contains(buf.String(), `"id": "VEC-SECURITY"`) {
			t.Fatalf("expected JSON VEC-SECURITY output, got:\n%s", buf.String())
		}
	})

	t.Run("invalid_delta_value", func(t *testing.T) {
		t.Setenv("ZQK_PROJECT_ROOT", "")
		t.Setenv("ZQK_TEST_ROOT", t.TempDir())
		cmd := NewVectorCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"steer", "VEC-SECURITY=+notanumber"})
		err := cmd.ExecuteContext(context.Background())
		if err == nil || !strings.Contains(err.Error(), "invalid delta value") {
			t.Fatalf("expected invalid delta value error, got %v", err)
		}
	})

	t.Run("invalid_weight_value", func(t *testing.T) {
		t.Setenv("ZQK_PROJECT_ROOT", "")
		t.Setenv("ZQK_TEST_ROOT", t.TempDir())
		cmd := NewVectorCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"steer", "VEC-SECURITY:notanumber"})
		err := cmd.ExecuteContext(context.Background())
		if err == nil || !strings.Contains(err.Error(), "invalid weight value") {
			t.Fatalf("expected invalid weight value error, got %v", err)
		}
	})

	t.Run("natural_language_unparseable_rejected", func(t *testing.T) {
		t.Setenv("ZQK_PROJECT_ROOT", "")
		t.Setenv("ZQK_TEST_ROOT", t.TempDir())
		cmd := NewVectorCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"steer", "hello world nothing matches"})
		err := cmd.ExecuteContext(context.Background())
		if err == nil {
			t.Fatalf("expected error on unparseable steer intent, got nil (out=%q)", buf.String())
		}
		if !strings.Contains(err.Error(), "could not identify target vector") {
			t.Fatalf("expected target vector identification error, got: %v", err)
		}
	})

	t.Run("natural_language_reduce_direction", func(t *testing.T) {
		t.Setenv("ZQK_PROJECT_ROOT", "")
		t.Setenv("ZQK_TEST_ROOT", t.TempDir())
		cmd := NewVectorCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"steer", "reduce security priority"})
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("vector steer reduce failed: %v", err)
		}
		if !strings.Contains(buf.String(), "VEC-SECURITY") {
			t.Fatalf("expected VEC-SECURITY in output, got:\n%s", buf.String())
		}
	})

	t.Run("unknown_vector_id_returns_error", func(t *testing.T) {
		t.Setenv("ZQK_PROJECT_ROOT", "")
		t.Setenv("ZQK_TEST_ROOT", t.TempDir())
		cmd := NewVectorCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"steer", "VEC-UNKNOWN-XYZ=+0.1"})
		err := cmd.ExecuteContext(context.Background())
		if err == nil || !strings.Contains(err.Error(), "steering vector") {
			t.Fatalf("expected steering vector error, got %v", err)
		}
	})
}
