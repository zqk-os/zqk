package graph

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestGraphExportCommand_Structure(t *testing.T) {
	cmd := NewExportCmd()
	if cmd.Use != "export" {
		t.Fatalf("expected Use 'export', got %q", cmd.Use)
	}

	formatFlag := cmd.Flag("format")
	if formatFlag == nil {
		t.Fatal("missing --format flag")
	}
	assert.Equal(t, "f", formatFlag.Shorthand)
	assert.Equal(t, "databook", formatFlag.DefValue)
	assert.Contains(t, formatFlag.Usage, "databook, turtle, json-ld")
	assert.NotContains(t, formatFlag.Usage, "jsonl")
	assert.NotContains(t, formatFlag.Usage, "yaml")

	kindFlag := cmd.Flag("kind")
	if kindFlag == nil {
		t.Fatal("missing --kind flag")
	}

	outputFlag := cmd.Flag("output")
	if outputFlag == nil {
		t.Fatal("missing --output flag")
	}

	buf := new(bytes.Buffer)
	cmd.SetOut(buf)
	cmd.SetErr(buf)
	cmd.SetArgs([]string{"--help"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("help execution failed: %v", err)
	}
	output := buf.String()
	if !strings.Contains(output, "W3C Holon DataBook") {
		t.Errorf("expected help to mention W3C Holon DataBook, got:\n%s", output)
	}
	assert.Contains(t, output, "databook, turtle, json-ld")
	assert.NotContains(t, output, "jsonl")
}

func TestGraphExportCmd_AllKindsDefault(t *testing.T) {
	testRoot := setupGraphIsolatedProject(t)

	proc := createGraphTestProcessor(t, NewExportCmd(), testRoot)
	ctx := context.Background()
	secCtx := proc.SecurityContext()

	require.NoError(t, proc.Storage().Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:    "GOAL-EXPORT-ALL-001",
		objects.FieldKeyKind:  objects.KindGoal,
		objects.FieldKeyTitle: "Export All Goal",
	}))
	require.NoError(t, proc.Storage().Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:    "BLI-EXPORT-ALL-001",
		objects.FieldKeyKind:  objects.KindBacklogItem,
		objects.FieldKeyTitle: "Export All Backlog Item",
	}))

	// 1. Default format (databook / JSON-LD) with no --kind flag exports all kinds cleanly
	outJSONLD, err := executeGraphCmd(t, NewExportCmd(), testRoot)
	require.NoError(t, err)
	assert.Contains(t, outJSONLD, "@context")
	assert.Contains(t, outJSONLD, "GOAL-EXPORT-ALL-001")
	assert.Contains(t, outJSONLD, "BLI-EXPORT-ALL-001")

	// 2. Turtle format with no --kind flag exports all kinds cleanly
	outTurtle, err := executeGraphCmd(t, NewExportCmd(), testRoot, "--format", "turtle")
	require.NoError(t, err)
	assert.Contains(t, outTurtle, "GOAL-EXPORT-ALL-001")
	assert.Contains(t, outTurtle, "BLI-EXPORT-ALL-001")
}
