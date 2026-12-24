// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"context"
	"io/fs"
	"math"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/metrics"
	"github.com/zqk-os/zqk/pkg/metrics/tsdb"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	metricsMinProductionFiles = 20
	metricsRegressionTestRel  = "pkg/validation/qa/metrics_zero_qa_ast_regression_test.go"
)

// TestMetricsZeroQAAST_StaticFloorInvariant walks every non-test .go file under
// pkg/metrics (including pkg/metrics/tsdb) plus this regression guard itself,
// verifying minimum file-count floors and zero blocking ASTAuditor findings.
func TestMetricsZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	metricsRoot := filepath.Join(repoRoot, "pkg", "metrics")

	var prodFiles []string
	walkErr := filepath.WalkDir(metricsRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		rel, relErr := filepath.Rel(repoRoot, path)
		if relErr != nil {
			return relErr
		}
		prodFiles = append(prodFiles, filepath.ToSlash(rel))
		return nil
	})
	if walkErr != nil {
		t.Fatalf("WalkDir(%s) failed: %v", metricsRoot, walkErr)
	}
	if len(prodFiles) < metricsMinProductionFiles {
		t.Fatalf("expected at least %d production .go files under pkg/metrics, got %d", metricsMinProductionFiles, len(prodFiles))
	}

	auditTargets := append([]string(nil), prodFiles...)
	auditTargets = append(auditTargets, metricsRegressionTestRel)
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestMetricsZeroQAAST_OperationalDynamicProof exercises live refactored
// pkg/metrics and pkg/metrics/tsdb surfaces to verify zero behavioral regressions.
func TestMetricsZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	// 1. Effort variance calculation (including non-numeric/empty fallback handling).
	if got := metrics.ComputeEffortVariance("10", "15"); math.Abs(got-50.0) > 1e-9 {
		t.Fatalf("ComputeEffortVariance(10, 15) = %v, want 50.0", got)
	}
	if got := metrics.ComputeEffortVariance("", "10"); got != 0.0 {
		t.Fatalf("ComputeEffortVariance('', 10) = %v, want 0.0", got)
	}

	// 2. SamplerRegistry lifecycle (register, lookup, stats, stop).
	reg := metrics.NewSamplerRegistry(nil)
	t.Cleanup(func() {
		if err := reg.StopAll(); err != nil {
			t.Errorf("SamplerRegistry.StopAll failed: %v", err)
		}
	})
	cfg := metrics.DefaultSamplerConfig()
	cfg.ObjectKind = "backlog_item"
	cfg.MetricType = metrics.MetricTypeScalar
	cfg.FlushInterval = 0
	if err := reg.RegisterSampler(cfg); err != nil {
		t.Fatalf("RegisterSampler failed: %v", err)
	}
	if s := reg.GetSampler("backlog_item", "", metrics.MetricTypeScalar); s == nil {
		t.Fatal("GetSampler returned nil for registered sampler")
	}
	stats := reg.GetStats()
	if count, _ := stats["sampler_count"].(int); count != 1 {
		t.Fatalf("GetStats sampler_count = %v, want 1", stats["sampler_count"])
	}

	// 3. FileTSDB write, read, and close lifecycle.
	dbRoot := filepath.Join(t.TempDir(), "tsdb")
	db, err := tsdb.OpenFileTSDB(dbRoot)
	if err != nil {
		t.Fatalf("OpenFileTSDB failed: %v", err)
	}
	ctx := context.Background()
	ts := time.Unix(1_700_000_000, 0).UTC()
	if err := db.Write(ctx, "qa_dynamic_metric", tsdb.DataPoint{Timestamp: ts, Value: 12.5}); err != nil {
		t.Fatalf("FileTSDB.Write failed: %v", err)
	}
	points, err := db.Read(ctx, "qa_dynamic_metric", ts.Add(-time.Minute), ts.Add(time.Minute))
	if err != nil {
		t.Fatalf("FileTSDB.Read failed: %v", err)
	}
	if len(points) != 1 || math.Abs(points[0].Value-12.5) > 0.001 {
		t.Fatalf("FileTSDB.Read returned %+v, want single point ~12.5", points)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("FileTSDB.Close failed: %v", err)
	}
}

// TestMetricsZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor remains
// fail-closed against synthetic blocking qa_ast violations.
func TestMetricsZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "metrics_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc flush() error { return nil }\n\nfunc run() {\n\t_ = flush()\n}\n",
		},
		{
			name:     "direct NewStorageContext instantiation",
			fileName: "metrics_neg_di.go",
			wantType: "di_violation",
			src:      "package neg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc query() any {\n\treturn pkgctx.NewStorageContext()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "metrics_neg_godfunc.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(105),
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
