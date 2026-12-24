// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"context"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/migration"
	"github.com/zqk-os/zqk/pkg/migration/detector"
	"github.com/zqk-os/zqk/pkg/migration/reporter"
	"github.com/zqk-os/zqk/pkg/migration/scanner"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	minMigrationProdFiles = 22
	migrationTestFilePath = "pkg/validation/qa/migration_zero_qa_ast_regression_test.go"
)

var migrationQARemediatedFiles = []string{
	"pkg/migration/coordination.go",
	"pkg/migration/datacell_pilot.go",
	"pkg/migration/detector/detector.go",
	"pkg/migration/detector/version.go",
	"pkg/migration/executor.go",
	"pkg/migration/lifecycle_migration.go",
	"pkg/migration/parser/parser.go",
	"pkg/migration/reporter/reporter.go",
	"pkg/migration/scanner/scanner.go",
	"pkg/migration/steps.go",
}

func collectMigrationProdTargets(t *testing.T, repoRoot string) []string {
	t.Helper()

	absDir := filepath.Join(repoRoot, "pkg", "migration")
	var targets []string
	walkErr := filepath.WalkDir(absDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		relPath, relErr := filepath.Rel(repoRoot, path)
		if relErr != nil {
			return relErr
		}
		targets = append(targets, filepath.ToSlash(relPath))
		return nil
	})
	if walkErr != nil {
		t.Fatalf("WalkDir(%s) failed: %v", absDir, walkErr)
	}
	sort.Strings(targets)
	return targets
}

// TestMigrationZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// recursively across every non-test .go file in pkg/migration and this regression guard.
func TestMigrationZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	prodTargets := collectMigrationProdTargets(t, repoRoot)
	if len(prodTargets) < minMigrationProdFiles {
		t.Fatalf("expected at least %d production .go files under pkg/migration, got %d", minMigrationProdFiles, len(prodTargets))
	}

	auditTargets := append([]string(nil), prodTargets...)
	auditTargets = append(auditTargets, migrationTestFilePath)
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

type migrationQAKindResolver struct {
	store storage.ObjectStorageProvider
}

func (r migrationQAKindResolver) GetStorage() storage.ObjectStorageProvider {
	return r.store
}

func (r migrationQAKindResolver) GetStorageForKind(_ string) storage.ObjectStorageProvider {
	return r.store
}

type migrationQANoopStore struct {
	storage.ObjectStorageProvider
}

// TestMigrationZeroQAAST_OperationalDynamicProof audits every live remediated production file
// under pkg/migration and exercises refactored migration executor, detector, scanner, and reporter paths.
func TestMigrationZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	for _, rel := range migrationQARemediatedFiles {
		absPath := filepath.Join(repoRoot, filepath.FromSlash(rel))
		info, err := fileutil.Stat(absPath)
		if err != nil {
			t.Fatalf("Stat(%s) failed: %v", rel, err)
		}
		if info.Size() == 0 {
			t.Errorf("unexpected empty remediated production file: %s", rel)
		}
	}
	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, migrationQARemediatedFiles)

	tmpDir := t.TempDir()
	sampleFile := filepath.Join(tmpDir, "sample.yaml")
	if err := fileutil.WriteFile(sampleFile, []byte("id: BLI-001\nkind: backlog_item\n"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile(%s) failed: %v", sampleFile, err)
	}

	noopStore := migrationQANoopStore{}
	resolver := migrationQAKindResolver{store: noopStore}
	if err := migration.MigrateKindToGraph(context.Background(), resolver, objects.KindGoal); err != nil {
		t.Fatalf("MigrateKindToGraph failed: %v", err)
	}

	t.Cleanup(func() { migration.DrainMigrationEvents(tmpDir) })
	exec := migration.NewExecutor(nil, tmpDir, logging.GetLoggerFromProfile("test"))
	t.Cleanup(exec.Drain)
	spec := &migration.Spec{
		SchemaVersion: "2.0.0",
		ID:            "MIG-QA-PROOF-001",
		Name:          "Migration QA Proof",
		Steps: []migration.Step{
			{
				ID:     "scan",
				Type:   "scan_files",
				Config: map[string]any{"directory": ".", "pattern": "*.yaml"},
			},
		},
	}
	res, err := exec.Execute(context.Background(), spec, migration.ExecutionOptions{})
	if err != nil {
		t.Fatalf("Executor.Execute failed: %v", err)
	}
	if res.StepsCompleted != 1 {
		t.Fatalf("expected 1 completed step, got %d", res.StepsCompleted)
	}

	constraint, err := detector.ParseVersionConstraint(">=1.2.0 <2.0.0")
	if err != nil {
		t.Fatalf("ParseVersionConstraint failed: %v", err)
	}
	if err := detector.VerifyVersionCompatibility("1.5.0", constraint); err != nil {
		t.Fatalf("VerifyVersionCompatibility failed: %v", err)
	}

	scanned, err := scanner.NewYAMLScanner(tmpDir).Scan()
	if err != nil || len(scanned) == 0 {
		t.Fatalf("YAMLScanner.Scan failed or returned empty: files=%d err=%v", len(scanned), err)
	}

	rep := reporter.NewReporter()
	rep.RecordObjectScanned()
	rep.Finish()
	if err := rep.GenerateJSON(filepath.Join(tmpDir, "report.json")); err != nil {
		t.Fatalf("GenerateJSON failed: %v", err)
	}
	if err := rep.GenerateMarkdown(filepath.Join(tmpDir, "report.md")); err != nil {
		t.Fatalf("GenerateMarkdown failed: %v", err)
	}
}

// TestMigrationZeroQAAST_NegativeAdversarialBoundary proves ASTAuditor rules remain
// strictly enforced by auditing synthetic Go files with deliberate blocking defects in t.TempDir().
func TestMigrationZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error discard",
			fileName: "neg_migration_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc runMigration() error { return nil }\n\nfunc swallowMigration() {\n\t_ = runMigration()\n}\n",
		},
		{
			name:     "direct NewStorageContext DI violation",
			fileName: "neg_migration_di_storage_ctx.go",
			wantType: "di_violation",
			src:      "package neg\n\nimport pkgctx \"github.com/zqk-os/zqk/pkg/context\"\n\nfunc badStorageCtx() any {\n\treturn pkgctx.NewStorageContext()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "neg_migration_oversized_func.go",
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
