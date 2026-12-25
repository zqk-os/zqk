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
	cmdOrgDaemonLLMMinProdFiles      = 10
	cmdOrgDaemonLLMOversizedLines    = 105
	cmdOrgDaemonLLMRegressionRelPath = "pkg/validation/qa/cmd_org_daemon_llm_zero_qa_ast_regression_test.go"
)

func cmdOrgDaemonLLMCollectProdRelPaths(t *testing.T, repoRoot string) []string {
	t.Helper()

	targetDirs := []string{
		"cmd/zqk/organizational",
		"cmd/zqk/daemon",
		"cmd/zqk/llm",
	}
	var relPaths []string
	for _, dir := range targetDirs {
		relPaths = append(relPaths, collectProductionGoFilesRecursive(t, repoRoot, dir)...)
	}
	if len(relPaths) < cmdOrgDaemonLLMMinProdFiles {
		t.Fatalf("expected at least %d production .go files across cmd/zqk/{organizational,daemon,llm}, got %d", cmdOrgDaemonLLMMinProdFiles, len(relPaths))
	}
	sort.Strings(relPaths)
	return relPaths
}

// TestCmdOrgDaemonLLMZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// across every non-test .go file under cmd/zqk/organizational, cmd/zqk/daemon, cmd/zqk/llm,
// and this regression test itself.
func TestCmdOrgDaemonLLMZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	auditTargets := cmdOrgDaemonLLMCollectProdRelPaths(t, repoRoot)
	auditTargets = append(auditTargets, cmdOrgDaemonLLMRegressionRelPath)
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestCmdOrgDaemonLLMZeroQAAST_OperationalDynamicProof dynamically runs ASTAuditor across
// all 7 remediated production files across cmd/zqk/organizational, cmd/zqk/daemon, and
// cmd/zqk/llm (pkg/validation/qa cannot import cmd/zqk/*; live command behavior is verified
// directly via race-enabled package tests in those three packages).
func TestCmdOrgDaemonLLMZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	remediatedFiles := []string{
		"cmd/zqk/organizational/analyze_impact.go",
		"cmd/zqk/organizational/propagate.go",
		"cmd/zqk/organizational/record_change.go",
		"cmd/zqk/organizational/sync.go",
		"cmd/zqk/daemon/daemon.go",
		"cmd/zqk/llm/llm.go",
		"cmd/zqk/llm/huggingface.go",
	}
	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, remediatedFiles)
}

// TestCmdOrgDaemonLLMZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed
// on synthetic Go anti-patterns matching every debt class eliminated in cmd/zqk/organizational,
// cmd/zqk/daemon, and cmd/zqk/llm so the zero-debt guard cannot pass vacuously.
func TestCmdOrgDaemonLLMZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "cmd_org_daemon_llm_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package negfixture\n\nfunc runOp() error { return nil }\n\nfunc caller() {\n\t_ = runOp()\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "cmd_org_daemon_llm_neg_chain.go",
			wantType: "abstraction_violation",
			src:      "package negfixture\n\nfunc stateLabel(a, b bool) string {\n\tif a {\n\t\treturn \"running\"\n\t} else if b {\n\t\treturn \"started\"\n\t} else {\n\t\treturn \"stopped\"\n\t}\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "cmd_org_daemon_llm_neg_godfunc.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(cmdOrgDaemonLLMOversizedLines),
		},
		{
			name:     "verbose map extraction",
			fileName: "cmd_org_daemon_llm_neg_mapextract.go",
			wantType: "abstraction_violation",
			src:      "package negfixture\n\nfunc pickID(obj map[string]any) string {\n\tif id, ok := obj[\"id\"].(string); ok && id != \"\" {\n\t\treturn id\n\t}\n\treturn \"\"\n}\n",
		},
		{
			name:     "direct NewProcessGroupManager DI violation",
			fileName: "cmd_org_daemon_llm_neg_pgmgr_di.go",
			wantType: "di_violation",
			src:      "package negfixture\n\nimport \"github.com/zqk-os/zqk/pkg/daemon/overseer\"\n\nfunc startMgr() error {\n\t_, err := overseer.NewProcessGroupManager(true)\n\treturn err\n}\n",
		},
		{
			name:     "direct NewOrganizationalStorageAdapter DI violation",
			fileName: "cmd_org_daemon_llm_neg_orgadapter_di.go",
			wantType: "di_violation",
			src:      "package negfixture\n\nimport \"github.com/zqk-os/zqk/pkg/storage\"\n\nfunc wrapStore(sp storage.ObjectStorageProvider) any {\n\treturn storage.NewOrganizationalStorageAdapter(sp)\n}\n",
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
