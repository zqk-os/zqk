// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func agentFeedQARepoRoot() string {
	return filepath.Join("..", "..", "..")
}

func agentFeedQACollectProdRelPaths(t *testing.T, repoRoot string) []string {
	t.Helper()

	agentFeedRoot := filepath.Join(repoRoot, "pkg", "agentfeed")
	var relPaths []string
	err := filepath.WalkDir(agentFeedRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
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
		relPaths = append(relPaths, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir(%s) failed: %v", agentFeedRoot, err)
	}
	sort.Strings(relPaths)
	return relPaths
}

// TestAgentFeedZeroQAAST_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// across every production .go file under pkg/agentfeed (including bridge and httpapi)
// and this regression test itself.
func TestAgentFeedZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := agentFeedQARepoRoot()
	prodRelPaths := agentFeedQACollectProdRelPaths(t, repoRoot)
	const minAgentFeedProdFiles = 30
	if len(prodRelPaths) < minAgentFeedProdFiles {
		t.Fatalf("expected at least %d production .go files under pkg/agentfeed, got %d", minAgentFeedProdFiles, len(prodRelPaths))
	}

	targets := append([]string(nil), prodRelPaths...)
	targets = append(targets, "pkg/validation/qa/agentfeed_zero_qa_ast_regression_test.go")
	sort.Strings(targets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, targets)
}

// TestAgentFeedZeroQAAST_OperationalDynamicProof verifies live ASTAuditor.AuditFile execution
// across all 19 remediated pkg/agentfeed production files confirming 0 blocking findings.
func TestAgentFeedZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	repoRoot := agentFeedQARepoRoot()
	remediatedRelPaths := []string{
		"pkg/agentfeed/append.go",
		"pkg/agentfeed/await_peer_ack.go",
		"pkg/agentfeed/bridge/discord.go",
		"pkg/agentfeed/bridge/dlq_ops.go",
		"pkg/agentfeed/bridge/interactive_adapters.go",
		"pkg/agentfeed/bridge/receipts.go",
		"pkg/agentfeed/bridge/security.go",
		"pkg/agentfeed/bridge/sms.go",
		"pkg/agentfeed/correspondence.go",
		"pkg/agentfeed/deliver.go",
		"pkg/agentfeed/doctor.go",
		"pkg/agentfeed/follow.go",
		"pkg/agentfeed/httpapi/server.go",
		"pkg/agentfeed/httpapi/stream.go",
		"pkg/agentfeed/httpapi/webchat.go",
		"pkg/agentfeed/orchestrate_plan.go",
		"pkg/agentfeed/peer_seats_refresh.go",
		"pkg/agentfeed/seat_worker.go",
		"pkg/agentfeed/unrepaired_wake.go",
	}
	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, remediatedRelPaths)
}

func agentFeedQABuildLongFuncSnippet(lines int) string {
	var b strings.Builder
	b.WriteString("package agentfeedneg\n\nfunc oversizedHandler() int {\n\tsum := 0\n")
	for i := 0; i < lines; i++ {
		b.WriteString("\tsum += ")
		b.WriteString(strconv.Itoa(i + 1))
		b.WriteString("\n")
	}
	b.WriteString("\treturn sum\n}\n")
	return b.String()
}

// TestAgentFeedZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor fails closed on
// synthetic Go files containing swallowed errors, unmanaged goroutines, oversized functions,
// and duplicated bodies so the zero-debt guard cannot pass vacuously.
func TestAgentFeedZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "agentfeed_neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package agentfeedneg\n\nfunc dispatchFeed() error { return nil }\n\nfunc ignoreDispatch() {\n\t_ = dispatchFeed()\n}\n",
		},
		{
			name:     "unmanaged goroutine",
			fileName: "agentfeed_neg_goroutine.go",
			wantType: "concurrency_violation",
			src:      "package agentfeedneg\n\nfunc runWorker() {}\n\nfunc spawnUnchecked() {\n\tgo runWorker()\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "agentfeed_neg_godfunc.go",
			wantType: "abstraction_violation",
			src:      agentFeedQABuildLongFuncSnippet(105),
		},
		{
			name:     "long conditional chain",
			fileName: "agentfeed_neg_condchain.go",
			wantType: "abstraction_violation",
			src:      "package agentfeedneg\n\nfunc classify(x int) string {\n\tif x == 1 {\n\t\treturn \"a\"\n\t} else if x == 2 {\n\t\treturn \"b\"\n\t} else if x == 3 {\n\t\treturn \"c\"\n\t} else {\n\t\treturn \"d\"\n\t}\n}\n",
		},
		{
			name:     "identical body duplication",
			fileName: "agentfeed_neg_duplicate.go",
			wantType: ViolationTypeDuplication,
			src:      "package agentfeedneg\n\nfunc ackAlpha(x int) int {\n\ta := x + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n\nfunc ackBeta(x int) int {\n\ta := x + 1\n\tb := a * 2\n\tc := b - 3\n\treturn c\n}\n",
		},
	}

	auditor := NewASTAuditor()
	tmpDir := t.TempDir()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fixturePath := filepath.Join(tmpDir, tc.fileName)
			if err := fileutil.WriteFile(fixturePath, []byte(tc.src), paths.FilePerm644); err != nil {
				t.Fatalf("WriteFile(%s) failed: %v", tc.fileName, err)
			}
			violations, err := auditor.AuditFile(fixturePath)
			if err != nil {
				t.Fatalf("AuditFile(%s) failed: %v", tc.fileName, err)
			}
			for _, v := range violations {
				if v.Type == tc.wantType && isBlockingASTSeverity(v.Severity) {
					return
				}
			}
			t.Fatalf("expected blocking %s finding for %s, got %+v", tc.wantType, tc.name, violations)
		})
	}
}
