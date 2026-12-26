// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"context"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/graph/provider"
	graphsync "github.com/zqk-os/zqk/pkg/graph/sync"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	graphQAMinProductionFiles = 36
	graphQAOversizedLineCount = 108
	graphQARegressionTestRel  = "pkg/validation/qa/graph_zero_qa_ast_regression_test.go"
)

var graphQARemediatedRelPaths = []string{
	"pkg/graph/memgraph/connection.go",
	"pkg/graph/memgraph/pool.go",
	"pkg/graph/memgraph/provider.go",
	"pkg/graph/memgraph/safe_cypher.go",
	"pkg/graph/memgraph/transaction.go",
	"pkg/graph/provider/base_connection.go",
	"pkg/graph/provider/base_pool.go",
	"pkg/graph/provider/base_pool_recorder.go",
	"pkg/graph/provider/bound_edge_traverser.go",
	"pkg/graph/provider/health.go",
	"pkg/graph/provider/metrics.go",
	"pkg/graph/provider/mock_provider.go",
	"pkg/graph/provider/retry.go",
	"pkg/graph/rpcpool/init.go",
	"pkg/graph/sync/protocol.go",
}

func graphQARepoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("filepath.Abs(repoRoot) failed: %v", err)
	}
	return root
}

// TestGraphZeroQAAST_StaticFloorInvariant walks every non-test .go file
// recursively under pkg/graph plus this regression guard itself, verifying
// minimum file-count floors and zero blocking ASTAuditor findings.
func TestGraphZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := graphQARepoRoot(t)
	prodFiles := collectProductionGoFilesRecursive(t, repoRoot, "pkg/graph")
	if len(prodFiles) < graphQAMinProductionFiles {
		t.Fatalf("expected at least %d production .go files under pkg/graph, got %d", graphQAMinProductionFiles, len(prodFiles))
	}

	auditTargets := append([]string(nil), prodFiles...)
	auditTargets = append(auditTargets, graphQARegressionTestRel)
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

func exerciseGraphProviderAndPool(t *testing.T, ctx context.Context) {
	t.Helper()

	mockProv := provider.NewMockGraphProvider()
	pool, err := mockProv.CreatePool(ctx, provider.ConnectionConfig{MaxConns: 2})
	if err != nil {
		t.Fatalf("CreatePool failed: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := pool.Close(); closeErr != nil {
			t.Errorf("pool.Close failed: %v", closeErr)
		}
	})

	conn, err := pool.GetConnection(ctx)
	if err != nil {
		t.Fatalf("GetConnection failed: %v", err)
	}
	defer func() {
		if retErr := pool.ReturnConnection(conn); retErr != nil {
			t.Errorf("ReturnConnection failed: %v", retErr)
		}
	}()

	if err := conn.CreateNode(ctx, provider.Node{ID: "n1", Labels: []string{"Service"}}); err != nil {
		t.Fatalf("CreateNode(n1) failed: %v", err)
	}
	if err := conn.CreateNode(ctx, provider.Node{ID: "n2", Labels: []string{"Service"}}); err != nil {
		t.Fatalf("CreateNode(n2) failed: %v", err)
	}
	if err := conn.CreateEdge(ctx, provider.Edge{FromID: "n1", ToID: "n2", Type: "CALLS"}); err != nil {
		t.Fatalf("CreateEdge failed: %v", err)
	}
	if err := conn.UpdateEdge(ctx, "n1", "n2", "CALLS", provider.EdgeUpdates{
		Properties: map[string]any{"weight": 2},
	}); err != nil {
		t.Fatalf("UpdateEdge failed: %v", err)
	}

	travRes, err := conn.ExecuteTraversal(ctx, provider.TraversalQuery{
		StartNodeID:  "n1",
		Relationship: "CALLS",
		Direction:    provider.DirectionOutgoing,
		MaxDepth:     1,
	})
	if err != nil || len(travRes.Nodes) != 1 || travRes.Nodes[0].ID != "n2" {
		t.Fatalf("ExecuteTraversal returned (%+v, %v), want single node n2", travRes, err)
	}

	lockRes, err := conn.ExecuteQuery(ctx, provider.Query{
		Language: provider.QueryLanguageCypher,
		Query:    "MERGE (l:Lock {id: $resourceID}) RETURN l",
		Params:   map[string]any{"resourceID": "res-1", "ownerID": "agent-1", "now": int64(100), "expiresAt": int64(200)},
	})
	if err != nil || len(lockRes.Rows) != 1 || lockRes.Rows[0]["acquired"] != true {
		t.Fatalf("ExecuteQuery lock merge returned (%+v, %v), want acquired=true", lockRes, err)
	}
}

func exerciseGraphMetricsHealthRetryAndSync(t *testing.T, ctx context.Context) {
	t.Helper()

	cfg := provider.DefaultMetricsConfig()
	cfg.AsyncRecording = false
	collector := provider.NewMetricsCollectorWithConfig(&cfg)
	collector.RecordOperation("query", 5*time.Millisecond, nil)
	collector.RecordPoolSizeChange(1, 3, 4)
	snap := collector.GetMetrics()
	if snap.TotalOperations != 1 {
		t.Fatalf("TotalOperations = %d, want 1", snap.TotalOperations)
	}
	indicator := provider.DiagnoseHealth(snap)
	if indicator.Status != provider.HealthStateHealthy {
		t.Fatalf("DiagnoseHealth status = %s, want %s", indicator.Status, provider.HealthStateHealthy)
	}

	attempts := 0
	retryCfg := &provider.RetryConfig{
		MaxAttempts:   3,
		InitialDelay:  time.Millisecond,
		MaxDelay:      5 * time.Millisecond,
		BackoffFactor: 2.0,
	}
	if err := provider.Retry(ctx, retryCfg, func() error {
		attempts++
		if attempts == 1 {
			return &provider.GraphError{Code: provider.ErrorCodeTimeout, Message: "transient"}
		}
		return nil
	}); err != nil || attempts != 2 {
		t.Fatalf("Retry returned (%v, attempts=%d), want (nil, 2)", err, attempts)
	}

	proto := graphsync.NewMemorySyncProtocol()
	if err := proto.RegisterOperation(ctx, graphsync.SyncOperation{ID: "op-1", Type: "upsert"}); err != nil {
		t.Fatalf("RegisterOperation failed: %v", err)
	}
	if err := proto.Sync(ctx); err != nil {
		t.Fatalf("Sync failed: %v", err)
	}
	release, err := proto.AcquireConsensusLock(ctx, "graph:res-1", time.Second)
	if err != nil {
		t.Fatalf("AcquireConsensusLock failed: %v", err)
	}
	if err := release(); err != nil {
		t.Fatalf("consensus lock release failed: %v", err)
	}
}

// TestGraphZeroQAAST_OperationalDynamicProof exercises live refactored
// pkg/graph provider/pool/metrics/health/retry/sync surfaces and ASTAuditor.
func TestGraphZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	exerciseGraphProviderAndPool(t, ctx)
	exerciseGraphMetricsHealthRetryAndSync(t, ctx)

	repoRoot := graphQARepoRoot(t)
	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, graphQARemediatedRelPaths)
}

// TestGraphZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor remains
// fail-closed against synthetic swallowed-error, long-conditional-chain,
// oversized-function, and identical-body duplication fixtures.
func TestGraphZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "graph_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package graphneg\n\nfunc closeConn() error { return nil }\n\nfunc dropErr() {\n\t_ = closeConn()\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "graph_neg_condchain.go",
			wantType: "abstraction_violation",
			src:      "package graphneg\n\nfunc classify(x int) string {\n\tif x > 10 {\n\t\treturn \"high\"\n\t} else if x > 5 {\n\t\treturn \"mid\"\n\t} else {\n\t\treturn \"low\"\n\t}\n}\n",
		},
		{
			name:     "oversized function",
			fileName: "graph_neg_oversized.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(graphQAOversizedLineCount),
		},
		{
			name:     "identical body duplication",
			fileName: "graph_neg_duplicate_body.go",
			wantType: ViolationTypeDuplication,
			src:      "package graphneg\n\nfunc scoreAlpha(v int) int {\n\ta := v + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n\nfunc scoreBeta(v int) int {\n\ta := v + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n",
		},
	}

	auditor := NewASTAuditor()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tmpFile := filepath.Join(t.TempDir(), tc.fileName)
			if err := fileutil.WriteFile(tmpFile, []byte(tc.src), paths.FilePerm644); err != nil {
				t.Fatalf("WriteFile(%s) failed: %v", tc.fileName, err)
			}
			violations, err := auditor.AuditFile(tmpFile)
			if err != nil {
				t.Fatalf("AuditFile(%s) failed: %v", tc.fileName, err)
			}
			for _, v := range violations {
				if v.Type == tc.wantType && isBlockingASTSeverity(v.Severity) {
					return
				}
			}
			t.Fatalf("expected blocking %s violation for %s, got %+v", tc.wantType, tc.name, violations)
		})
	}
}
