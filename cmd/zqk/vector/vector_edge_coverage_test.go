package vector

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	vectorpkg "github.com/zqk-os/zqk/pkg/vector"
)

func TestVectorCmd_RootDefaultsToList(t *testing.T) {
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
	if !strings.Contains(buf.String(), "VEC-SECURITY") {
		t.Fatalf("expected default list output with VEC-SECURITY, got:\n%s", buf.String())
	}
}

func TestVectorCmd_SteerErrorAndColonAndReducePaths(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", t.TempDir())

	t.Run("missing directive returns usage error", func(t *testing.T) {
		cmd := NewSteerCmd()
		err := runVectorSteer(cmd, nil)
		if err == nil || !strings.Contains(err.Error(), "steering directive required") {
			t.Fatalf("expected missing directive error, got: %v", err)
		}
	})

	t.Run("colon syntax with prefixless ID and json output", func(t *testing.T) {
		cmd := NewVectorCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"steer", "security:0.85", "-f", "json"})
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("colon steer failed: %v", err)
		}
		if !strings.Contains(buf.String(), `"id": "VEC-SECURITY"`) {
			t.Fatalf("expected JSON VEC-SECURITY output, got:\n%s", buf.String())
		}
	})

	t.Run("invalid delta float", func(t *testing.T) {
		cmd := NewVectorCmd()
		cmd.SetArgs([]string{"steer", "VEC-SECURITY=+notanumber"})
		err := cmd.ExecuteContext(context.Background())
		if err == nil || !strings.Contains(err.Error(), "invalid delta value") {
			t.Fatalf("expected invalid delta value error, got: %v", err)
		}
	})

	t.Run("invalid absolute weight float", func(t *testing.T) {
		cmd := NewVectorCmd()
		cmd.SetArgs([]string{"steer", "VEC-SECURITY=notanumber"})
		err := cmd.ExecuteContext(context.Background())
		if err == nil || !strings.Contains(err.Error(), "invalid weight value") {
			t.Fatalf("expected invalid weight value error, got: %v", err)
		}
	})

	t.Run("natural language reduce direction", func(t *testing.T) {
		cmd := NewVectorCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"steer", "reduce reliability pressure"})
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("natural language reduce steer failed: %v", err)
		}
		if !strings.Contains(buf.String(), "VEC-RELIABILITY") {
			t.Fatalf("expected VEC-RELIABILITY output, got:\n%s", buf.String())
		}
	})

	t.Run("unknown vector ID returns registry error", func(t *testing.T) {
		cmd := NewVectorCmd()
		cmd.SetArgs([]string{"steer", "VEC-DOESNOTEXIST=+0.1"})
		err := cmd.ExecuteContext(context.Background())
		if err == nil || !strings.Contains(err.Error(), "steering vector") {
			t.Fatalf("expected steering vector error, got: %v", err)
		}
	})
}

func TestWriteVectorStructured_JSONMarshalChannelError(t *testing.T) {
	cmd := &cobra.Command{}
	handled, err := writeVectorStructured(cmd, "json", make(chan int))
	if !handled || err == nil {
		t.Fatalf("expected handled=true and marshal error, got handled=%v err=%v", handled, err)
	}
}

func TestWriteVectorListTable_PinsLayout(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	writeVectorListTable(&out, []vectorpkg.Vector{
		{ID: "VEC-SECURITY", Dimension: "security", PriorityRank: 100, Weight: 0.9, Threshold: 0.85, CurrentScore: 0.91, Status: "passing"},
		{ID: "VEC-A-VERY-LONG-IDENTIFIER", Dimension: "custom", PriorityRank: 7, Weight: 0.25, Threshold: 0.5, Status: "pending", LastEvaluated: time.Time{}},
	}, map[string]float64{"VEC-SECURITY": -0.125})
	const want = "VECTOR ID          DIMENSION      RANK   WEIGHT   THRESHOLD  SCORE    OFFSET   STATUS\n" +
		"────────────────────────────────────────────────────────────────────────────────────────────\n" +
		"VEC-SECURITY       security       100    0.90     0.85       0.91     -0.13    PASSING\n" +
		"VEC-A-VERY-LONG-IDENTIFIER custom         7      0.25     0.50       -        +0.00    PENDING\n"
	if out.String() != want {
		t.Errorf("vector list table:\n got: %q\nwant: %q", out.String(), want)
	}
}
