package cli

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type orderedRecordingGraphConn struct {
	mockGraphConnection
	createdIDs  []string
	nilQueryRes bool
}

func (c *orderedRecordingGraphConn) CreateNode(ctx context.Context, node provider.Node) error {
	c.createdIDs = append(c.createdIDs, node.ID)
	return nil
}

func (c *orderedRecordingGraphConn) ExecuteQuery(ctx context.Context, query provider.Query) (*provider.QueryResult, error) {
	if c.nilQueryRes {
		return nil, nil
	}
	return c.mockGraphConnection.ExecuteQuery(ctx, query)
}

func TestCommandSpecGraphNilAndZeroValueSafety(t *testing.T) {
	var nilGraph *CommandSpecGraph
	if err := nilGraph.BuildGraph(); err == nil {
		t.Fatalf("expected error from nil BuildGraph")
	}
	if _, err := nilGraph.GetSpecInfo("x"); err == nil {
		t.Fatalf("expected error from nil GetSpecInfo")
	}
	if nilGraph.GetAllSpecs() != nil || nilGraph.GetEdges("x") != nil {
		t.Fatalf("expected nil maps/slices from nil CommandSpecGraph")
	}
	if err := nilGraph.StoreInGraph(context.Background(), &orderedRecordingGraphConn{}); err == nil {
		t.Fatalf("expected error from nil StoreInGraph")
	}

	dir := t.TempDir()
	// AppleDouble sidecar must be skipped, uppercase .YAML must be loaded.
	if err := fileutil.WriteStandardFile(filepath.Join(dir, "._alpha_command.yaml"), []byte("name: sidecar\n")); err != nil {
		t.Fatalf("write sidecar: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(dir, "beta_command.YAML"), []byte("name: beta\ndescription: manages goal objects\n")); err != nil {
		t.Fatalf("write spec: %v", err)
	}

	zeroGraph := &CommandSpecGraph{specsDir: dir}
	if err := zeroGraph.BuildGraph(); err != nil {
		t.Fatalf("zero-value BuildGraph failed: %v", err)
	}
	if _, err := zeroGraph.GetSpecInfo("sidecar"); err == nil {
		t.Fatalf("expected AppleDouble sidecar to be skipped")
	}
	if _, err := zeroGraph.GetSpecInfo("beta"); err != nil {
		t.Fatalf("expected uppercase .YAML spec to be loaded, got err: %v", err)
	}
}

func TestCommandSpecGraphStoreInGraphDeterminismAndContext(t *testing.T) {
	g := NewCommandSpecGraph("")
	g.specs["zeta"] = &CommandSpecInfo{Name: "zeta", Type: commandSpecTypeRegularCommand}
	g.specs["alpha"] = &CommandSpecInfo{Name: "alpha", Type: commandSpecTypeRegularCommand}
	g.specs["mid"] = nil // nil entry must be skipped safely
	g.specs["beta"] = &CommandSpecInfo{Name: "beta", Type: commandSpecTypeRegularCommand}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := g.StoreInGraph(canceledCtx, &orderedRecordingGraphConn{}); err == nil {
		t.Fatalf("expected canceled context error from StoreInGraph")
	}

	conn := &orderedRecordingGraphConn{}
	if err := g.StoreInGraph(nil, conn); err != nil { //nolint:staticcheck // testing nil context fallback
		t.Fatalf("StoreInGraph with nil ctx failed: %v", err)
	}
	want := []string{"cmd_spec_alpha", "cmd_spec_beta", "cmd_spec_zeta"}
	if !slices.Equal(conn.createdIDs, want) {
		t.Fatalf("expected sorted node creation %v, got %v", want, conn.createdIDs)
	}
}

func TestQueryCommandSpecsNilResultAndCanceledContext(t *testing.T) {
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := QueryCommandSpecs(canceledCtx, &orderedRecordingGraphConn{}, CommandSpecFilter{}); err == nil {
		t.Fatalf("expected canceled context error from QueryCommandSpecs")
	}

	conn := &orderedRecordingGraphConn{nilQueryRes: true}
	specs, err := QueryCommandSpecs(nil, conn, CommandSpecFilter{}) //nolint:staticcheck // testing nil context fallback
	if err != nil {
		t.Fatalf("QueryCommandSpecs nil result failed: %v", err)
	}
	if len(specs) != 0 {
		t.Fatalf("expected empty specs for nil query result, got %d", len(specs))
	}
}
