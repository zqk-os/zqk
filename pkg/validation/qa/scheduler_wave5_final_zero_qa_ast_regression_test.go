// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"path/filepath"
	"sort"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	schedulerWave5FinalSelfRelPath   = "pkg/validation/qa/scheduler_wave5_final_zero_qa_ast_regression_test.go"
	schedulerWave5OversizedLineCount = 108
)

func schedulerWave5FinalTargetFiles() []string {
	return []string{
		"pkg/scheduler/activity_cache.go",
		"pkg/scheduler/change_journal_aggregation_pipeline.go",
		"pkg/scheduler/cluster_status_emit.go",
		"pkg/scheduler/convergence_cef_diamond.go",
		"pkg/scheduler/convergence_engine.go",
		"pkg/scheduler/coordination_channel.go",
		"pkg/scheduler/cvs_pipeline_tick_sync.go",
		"pkg/scheduler/envelope_tick_dispatch.go",
		"pkg/scheduler/events_aggregation.go",
		"pkg/scheduler/executor.go",
		"pkg/scheduler/exit_diagnostics.go",
		"pkg/scheduler/handlers_aggregation.go",
		"pkg/scheduler/handlers_auto_transition.go",
		"pkg/scheduler/handlers_cache_prewarm.go",
		"pkg/scheduler/handlers_cap_sentinel.go",
		"pkg/scheduler/handlers_cleanup.go",
		"pkg/scheduler/handlers_context_refresh.go",
		"pkg/scheduler/handlers_convergence_session_tick.go",
		"pkg/scheduler/handlers_hourglass_cleanup.go",
		"pkg/scheduler/handlers_integrity_check.go",
		"pkg/scheduler/handlers_log_rotation.go",
		"pkg/scheduler/handlers_passive_test_sweeper.go",
		"pkg/scheduler/handlers_peer_ack_timeout.go",
		"pkg/scheduler/handlers_watchdog_evaluation.go",
		"pkg/scheduler/health_metric_coordination.go",
		"pkg/scheduler/issues.go",
		"pkg/scheduler/job_admission.go",
		"pkg/scheduler/job_loader.go",
		"pkg/scheduler/job_log_writer.go",
		"pkg/scheduler/jobtype_binding_overlay.go",
		"pkg/scheduler/jobtype_view_cache.go",
		"pkg/scheduler/notifications.go",
		"pkg/scheduler/rollup_status_core_events.go",
		"pkg/scheduler/stale_lock_reconciler.go",
		"pkg/scheduler/stream_summary_health.go",
		"pkg/scheduler/streaming_output.go",
		"pkg/scheduler/stuck_job_drain.go",
		"pkg/scheduler/test_bundle_rerun.go",
		"pkg/scheduler/test_command_detector.go",
	}
}

// TestSchedulerWave5FinalZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor
// findings across all 39 remediated Wave-5 production files in pkg/scheduler and this regression test.
func TestSchedulerWave5FinalZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	targets := append([]string(nil), schedulerWave5FinalTargetFiles()...)
	if len(targets) != 39 {
		t.Fatalf("expected 39 Wave-5 target files in pkg/scheduler, got %d", len(targets))
	}
	targets = append(targets, schedulerWave5FinalSelfRelPath)
	sort.Strings(targets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, targets)
}

// TestSchedulerWave5FinalZeroQAAST_OperationalDynamicProof audits all 39 Wave-5
// production files in pkg/scheduler via resolved absolute paths and verifies a clean audit pass.
func TestSchedulerWave5FinalZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	targets := schedulerWave5FinalTargetFiles()
	absTargets := make([]string, 0, len(targets))
	for _, rel := range targets {
		absPath, err := filepath.Abs(filepath.Join(repoRoot, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("filepath.Abs(%s) failed: %v", rel, err)
		}
		absTargets = append(absTargets, absPath)
	}

	assertZeroBlockingASTFindingsForPaths(t, NewASTAuditor(), repoRoot, absTargets)
}

// TestSchedulerWave5FinalZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor fails closed
// on synthetic Go fixtures containing swallowed errors, direct NewStorageContext DI violations,
// oversized functions, and duplicated closures.
func TestSchedulerWave5FinalZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "wave5_neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package schedulerneg\n\nfunc flushLog() error { return nil }\n\nfunc ignoreFlush() {\n\t_ = flushLog()\n}\n",
		},
		{
			name:     "direct NewStorageContext DI violation",
			fileName: "wave5_neg_di_violation.go",
			wantType: "di_violation",
			src:      "package schedulerneg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc badStorageCtx() any {\n\treturn pkgctx.NewStorageContext()\n}\n",
		},
		{
			name:     "oversized function",
			fileName: "wave5_neg_oversized_func.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(schedulerWave5OversizedLineCount),
		},
		{
			name:     "duplicated helper body",
			fileName: "wave5_neg_dup_helper.go",
			wantType: "duplication_anti_pattern",
			src: "package schedulerneg\n\n" +
				"func readStrA(m map[string]any, key string) string {\n\tv, ok := m[key]\n\tif !ok {\n\t\treturn \"\"\n\t}\n\ts, ok := v.(string)\n\tif !ok {\n\t\treturn \"\"\n\t}\n\treturn s\n}\n\n" +
				"func readStrB(m map[any]any, key string) string {\n\tv, ok := m[key]\n\tif !ok {\n\t\treturn \"\"\n\t}\n\ts, ok := v.(string)\n\tif !ok {\n\t\treturn \"\"\n\t}\n\treturn s\n}\n",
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
			if !hasBlockingViolationType(violations, tc.wantType) {
				t.Fatalf("expected blocking %s finding for %s, got %+v", tc.wantType, tc.name, violations)
			}
		})
	}
}
