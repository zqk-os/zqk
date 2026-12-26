// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const brokerCoordFedQAExpectedMinFileCount = 40

func brokerCoordFedQATargetFiles() []string {
	return []string{
		filepath.Join("pkg", "broker", "audit.go"),
		filepath.Join("pkg", "broker", "broker.go"),
		filepath.Join("pkg", "broker", "socket.go"),
		filepath.Join("pkg", "coordination", "coordinator.go"),
		filepath.Join("pkg", "coordination", "coordinator_emit_pipeline.go"),
		filepath.Join("pkg", "coordination", "error_helper.go"),
		filepath.Join("pkg", "coordination", "metrics_collector_adapter.go"),
		filepath.Join("pkg", "coordination", "progress_helper.go"),
		filepath.Join("pkg", "federation", "meshbroker", "broker.go"),
		filepath.Join("pkg", "federation", "meshbroker", "transport_mcp_client.go"),
		filepath.Join("pkg", "federation", "query_engine.go"),
	}
}

func brokerCoordFedQACollectProductionFiles(t *testing.T, repoRoot string) []string {
	t.Helper()

	dirs := []string{
		filepath.Join(repoRoot, "pkg", "broker"),
		filepath.Join(repoRoot, "pkg", "coordination"),
		filepath.Join(repoRoot, "pkg", "federation"),
	}
	var relPaths []string
	for _, dir := range dirs {
		if err := filepath.WalkDir(dir, func(path string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d == nil || d.IsDir() {
				return nil
			}
			name := d.Name()
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			rel, err := filepath.Rel(repoRoot, path)
			if err != nil {
				return err
			}
			relPaths = append(relPaths, filepath.ToSlash(rel))
			return nil
		}); err != nil {
			t.Fatalf("WalkDir(%s) failed: %v", dir, err)
		}
	}
	sort.Strings(relPaths)
	return relPaths
}

// TestBrokerCoordFedZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across 100% of non-test Go files in pkg/broker, pkg/coordination, pkg/federation,
// and this regression guard itself.
func TestBrokerCoordFedZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	auditTargets := brokerCoordFedQACollectProductionFiles(t, repoRoot)
	if len(auditTargets) < brokerCoordFedQAExpectedMinFileCount {
		t.Fatalf("expected at least %d non-test .go files across pkg/broker, pkg/coordination, pkg/federation, got %d", brokerCoordFedQAExpectedMinFileCount, len(auditTargets))
	}
	auditTargets = append(auditTargets, "pkg/validation/qa/broker_coord_fed_zero_qa_ast_regression_test.go")
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestBrokerCoordFedZeroQAAST_OperationalDynamicProof verifies live ASTAuditor execution
// across all 11 remediated production files in pkg/broker, pkg/coordination, and pkg/federation.
func TestBrokerCoordFedZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	targets := brokerCoordFedQATargetFiles()
	if len(targets) != 11 {
		t.Fatalf("expected 11 target files across pkg/broker, pkg/coordination, pkg/federation, got %d", len(targets))
	}

	auditor := NewASTAuditor()
	for _, rel := range targets {
		absPath, err := filepath.Abs(filepath.Join(repoRoot, rel))
		if err != nil {
			t.Fatalf("filepath.Abs(%s) failed: %v", rel, err)
		}
		assertZeroBlockingASTFindingsForFile(t, auditor, absPath, rel)
	}
}

func brokerCoordFedQAAssertSyntheticFinding(t *testing.T, auditor *ASTAuditor, fileName, wantType, src string) {
	t.Helper()

	violations, err := auditor.AuditSource(fileName, src)
	if err != nil {
		t.Fatalf("AuditSource(%s) failed: %v", fileName, err)
	}
	for _, v := range violations {
		if v.Type == wantType && isBlockingASTSeverity(v.Severity) {
			return
		}
	}
	t.Fatalf("expected blocking %s finding for %s, got %+v", wantType, fileName, violations)
}

// TestBrokerCoordFedZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// on oversized functions, swallowed errors, long conditional chains, and duplicated helpers.
func TestBrokerCoordFedZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	auditor := NewASTAuditor()
	t.Run("oversized function", func(t *testing.T) {
		t.Parallel()
		brokerCoordFedQAAssertSyntheticFinding(t, auditor, "broker_coord_fed_neg_oversized.go", "abstraction_violation", buildOversizedFunctionFixture(105))
	})
	t.Run("swallowed error", func(t *testing.T) {
		t.Parallel()
		brokerCoordFedQAAssertSyntheticFinding(t, auditor, "broker_coord_fed_neg_swallow.go", "error_handling_debt", "package neg\n\nfunc runBroker() error { return nil }\n\nfunc call() {\n\t_ = runBroker()\n}\n")
	})
	t.Run("long conditional chain", func(t *testing.T) {
		t.Parallel()
		src := "package neg\n\nfunc route(k string) int {\n\tif k == \"a\" {\n\t\treturn 1\n\t} else if k == \"b\" {\n\t\treturn 2\n\t} else {\n\t\treturn 3\n\t}\n}\n"
		brokerCoordFedQAAssertSyntheticFinding(t, auditor, "broker_coord_fed_neg_chain.go", "abstraction_violation", src)
	})
	t.Run("duplicated helper", func(t *testing.T) {
		t.Parallel()
		src := "package neg\n\nfunc readA(m map[string]any, k string) string {\n\tv, ok := m[k]\n\tif !ok {\n\t\treturn \"\"\n\t}\n\ts, _ := v.(string)\n\treturn s\n}\n\nfunc readB(m map[any]any, k string) string {\n\tv, ok := m[k]\n\tif !ok {\n\t\treturn \"\"\n\t}\n\ts, _ := v.(string)\n\treturn s\n}\n"
		brokerCoordFedQAAssertSyntheticFinding(t, auditor, "broker_coord_fed_neg_dup.go", "duplication_anti_pattern", src)
	})
}
