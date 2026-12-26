// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package scanners

import (
	"context"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/verification/matrix"
)

func TestCoverageElevation_DefaultCheckIDsAndCommandNilRunner(t *testing.T) {
	t.Parallel()

	agent := NewAgentScanner("", "rubric", nil, nil)
	if agent.checkID != "agent-rubric" {
		t.Fatalf("expected default checkID 'agent-rubric', got %q", agent.checkID)
	}
	res, err := agent.Run(context.Background(), t.TempDir(), &matrix.FileEntry{Path: "a.go", Class: matrix.ClassSource})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.CheckID != "agent-rubric" || res.Status != matrix.CheckStatusPending {
		t.Fatalf("unexpected agent result: %+v", res)
	}

	pat := NewPatternScanner("")
	if pat.checkID != "pattern-scanner" {
		t.Fatalf("expected default checkID 'pattern-scanner', got %q", pat.checkID)
	}

	cmdNilRunner := &CommandScanner{}
	if got := cmdNilRunner.WithTimeout(time.Second); got != cmdNilRunner {
		t.Fatal("expected WithTimeout on CommandScanner with nil runner to return receiver")
	}
}

func TestCoverageElevation_HardcodedCustomRulesAndZeroInit(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	targetPath := filepath.Join(root, "service.go")
	src := "package svc\nconst forbidden = \"LEGACY_TOKEN_42\"\n"
	if err := fileutil.WriteFile(targetPath, []byte(src), paths.FilePerm600); err != nil {
		t.Fatalf("write service.go: %v", err)
	}

	// Zero-value HardcodedLogicScanner initializes underlying scanner in WithCustomRules.
	zeroHard := &HardcodedLogicScanner{}
	if _, err := zeroHard.Run(context.Background(), root, &matrix.FileEntry{Path: "service.go", Class: matrix.ClassSource}); err == nil {
		t.Fatal("expected error when running HardcodedLogicScanner with nil underlying scanner")
	}

	custom := []CustomRule{
		{
			ID:               "no-legacy-token",
			Message:          "Forbidden legacy token constant",
			Severity:         "critical",
			Regex:            regexp.MustCompile(`LEGACY_TOKEN_\d+`),
			TargetClasses:    []matrix.FileClass{matrix.ClassSource},
			IgnoreIfContains: []string{"allow_legacy"},
		},
	}
	zeroHard.WithCustomRules(custom)
	if zeroHard.Scanner() == nil {
		t.Fatal("expected non-nil underlying PatternScanner after WithCustomRules")
	}

	res, err := zeroHard.Run(context.Background(), root, &matrix.FileEntry{Path: "service.go", Class: matrix.ClassSource})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Status != matrix.CheckStatusFailed {
		t.Fatalf("expected failed status for critical custom rule, got %v", res.Status)
	}
	if len(res.Findings) == 0 || res.Findings[0].RuleID != "no-legacy-token" {
		t.Fatalf("expected finding no-legacy-token, got %+v", res.Findings)
	}

	// Verify Scanner() accessor on standard constructor as well.
	stdHard := NewHardcodedLogicScanner()
	if stdHard.Scanner() == nil {
		t.Fatal("expected non-nil Scanner() from NewHardcodedLogicScanner")
	}
}

func TestCoverageElevation_PatternCompileInvalidNilRegexAndLineTooLong(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	// Invalid regex pattern fails Compile and is logged & skipped cleanly via nil-regex guard.
	badRule := PatternRule{
		ID:       "bad-regex",
		Message:  "broken pattern",
		Severity: "error",
		Pattern:  `[unclosed`,
	}
	if err := badRule.Compile(); err == nil {
		t.Fatal("expected error compiling invalid regex pattern")
	}

	// Empty pattern & nil regex returns nil from Compile and is skipped by appliesToEntry.
	emptyRule := PatternRule{ID: "empty-rule", Message: "noop", Severity: "info"}
	if err := emptyRule.Compile(); err != nil {
		t.Fatalf("expected nil error for empty rule Compile, got %v", err)
	}

	scanner := NewPatternScanner("boundary-pat", badRule, emptyRule, PatternRule{
		ID:            "src-only",
		Message:       "source-only violation",
		Severity:      "error",
		Pattern:       `FORBIDDEN_MARKER`,
		TargetClasses: []matrix.FileClass{matrix.ClassSource},
	})

	// File with comment/skippable lines and mismatched TargetClass (ClassTest) should pass cleanly.
	normalPath := filepath.Join(root, "normal_test.go")
	normalSrc := "\n// comment\n# hash\n/* block */\n* star\n-- sql\n; ini\nFORBIDDEN_MARKER\n"
	if err := fileutil.WriteFile(normalPath, []byte(normalSrc), paths.FilePerm600); err != nil {
		t.Fatalf("write normal_test.go: %v", err)
	}
	resTest, err := scanner.Run(context.Background(), root, &matrix.FileEntry{Path: "normal_test.go", Class: matrix.ClassTest})
	if err != nil {
		t.Fatalf("unexpected error on normal_test.go: %v", err)
	}
	if resTest.Status != matrix.CheckStatusPassed || len(resTest.Findings) != 0 {
		t.Fatalf("expected pass with 0 findings for mismatched class and nil regex rules, got %+v", resTest)
	}

	// Oversized single line exceeding patternScannerMaxBufBytes deterministically triggers scanner.Err().
	oversizedPath := filepath.Join(root, "oversized.txt")
	oversizedData := strings.Repeat("x", patternScannerMaxBufBytes+1024)
	if err := fileutil.WriteFile(oversizedPath, []byte(oversizedData), paths.FilePerm600); err != nil {
		t.Fatalf("write oversized.txt: %v", err)
	}
	resErr, err := scanner.Run(context.Background(), root, &matrix.FileEntry{Path: "oversized.txt", Class: matrix.ClassSource})
	if err == nil || resErr.Status != matrix.CheckStatusFailed {
		t.Fatalf("expected scanner error and failed status for >4MiB single line, got res=%+v err=%v", resErr, err)
	}
}
