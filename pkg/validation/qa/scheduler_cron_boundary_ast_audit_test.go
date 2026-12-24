// Copyright (c) 2026 ZQK Authors.
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package qa

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestSchedulerCronBoundaryASTAudit verifies zero blocking ASTAuditor findings
// across the scheduler 5-field cron regression test and this guard, and confirms
// no post-flush wall-clock After(time.Now()...) comparison remains.
func TestSchedulerCronBoundaryASTAudit(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	targets := []string{
		"pkg/scheduler/cap_heartbeat_issue1611_regression_test.go",
		"pkg/validation/qa/scheduler_cron_boundary_ast_audit_test.go",
	}
	for _, rel := range targets {
		target := filepath.Join("..", "..", "..", rel)
		violations, err := auditor.AuditFile(target)
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", rel, err)
		}
		for _, v := range violations {
			if isBlockingASTSeverity(v.Severity) {
				t.Errorf("unwanted AST violation in %s [%s/%s] %s: %s", rel, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}

	regressionPath := filepath.Join("..", "..", "..", "pkg/scheduler/cap_heartbeat_issue1611_regression_test.go")
	raw, err := fileutil.ReadFile(regressionPath)
	if err != nil {
		t.Fatalf("fileutil.ReadFile(%s): %v", regressionPath, err)
	}
	if strings.Contains(string(raw), ".After(time.Now()") {
		t.Fatalf("regression test %s still contains wall-clock .After(time.Now()...) assertion", regressionPath)
	}
}

// TestSchedulerCronBoundaryASTAudit_NegativeBoundary ensures the AST guard
// fails closed when presented with a synthetic swallowed-error violation.
func TestSchedulerCronBoundaryASTAudit_NegativeBoundary(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	synthetic := strings.Join([]string{
		"package synthetic",
		"",
		"func flushStub() error { return nil }",
		"",
		"func badSwallow() {",
		"\t_ = flushStub()",
		"}",
	}, "\n")
	violations, err := auditor.AuditSource("synthetic_scheduler_cron_negative_test.go", synthetic)
	if err != nil {
		t.Fatalf("AuditSource failed: %v", err)
	}
	foundBlocking := false
	for _, v := range violations {
		if isBlockingASTSeverity(v.Severity) {
			foundBlocking = true
			break
		}
	}
	if !foundBlocking {
		t.Fatalf("expected ASTAuditor to flag synthetic swallowed error, got violations=%v", violations)
	}
}
