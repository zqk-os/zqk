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
)

// TestFoundationSecurityZeroQAASTRegression enforces zero blocking ASTAuditor
// findings across every Go source and test file in the foundation and security
// core packages (pkg/security, pkg/circuitbreaker, pkg/events, pkg/policy,
// pkg/errfmt) as well as this regression guard itself.
func TestFoundationSecurityZeroQAASTRegression(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	targetPackages := []string{
		"pkg/security",
		"pkg/circuitbreaker",
		"pkg/events",
		"pkg/policy",
		"pkg/errfmt",
	}

	var files []string
	for _, pkgDir := range targetPackages {
		matches, err := filepath.Glob(filepath.Join(repoRoot, pkgDir, "*.go"))
		if err != nil {
			t.Fatalf("filepath.Glob(%s) failed: %v", pkgDir, err)
		}
		if len(matches) == 0 {
			t.Fatalf("expected at least one .go file in %s, found none", pkgDir)
		}
		files = append(files, matches...)
	}
	files = append(files, filepath.Join(repoRoot, "pkg/validation/qa/foundation_security_zero_qa_ast_regression_test.go"))

	auditor := NewASTAuditor()
	for _, absPath := range files {
		rel, err := filepath.Rel(repoRoot, absPath)
		if err != nil {
			rel = absPath
		}
		violations, err := auditor.AuditFile(absPath)
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", rel, err)
		}
		for _, v := range violations {
			if isBlockingASTSeverity(v.Severity) {
				t.Errorf("unwanted AST violation in %s [%s/%s] %s: %s", rel, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}

// TestFoundationSecurityZeroQAASTRegression_NegativeBoundary verifies that the
// ASTAuditor fails closed when presented with synthetic blocking anti-patterns
// (swallowed error and unmanaged goroutine), proving the regression guard cannot
// pass vacuously.
func TestFoundationSecurityZeroQAASTRegression_NegativeBoundary(t *testing.T) {
	t.Parallel()

	auditor := NewASTAuditor()
	synthetic := strings.Join([]string{
		"package synthetic",
		"",
		"func work() error { return nil }",
		"func bg() {}",
		"",
		"func badPatterns() {",
		"\t_ = work()",
		"\tgo bg()",
		"}",
	}, "\n")

	violations, err := auditor.AuditSource("synthetic_foundation_security_negative_test.go", synthetic)
	if err != nil {
		t.Fatalf("AuditSource failed: %v", err)
	}

	foundSwallowed := false
	foundConcurrency := false
	for _, v := range violations {
		if !isBlockingASTSeverity(v.Severity) {
			continue
		}
		switch v.Type {
		case "error_handling_debt":
			foundSwallowed = true
		case "concurrency_violation":
			foundConcurrency = true
		}
	}
	if !foundSwallowed || !foundConcurrency {
		t.Fatalf("expected ASTAuditor to flag synthetic swallowed error and unmanaged goroutine, got violations=%v", violations)
	}
}
