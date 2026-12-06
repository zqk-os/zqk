package scanners

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/verification/matrix"
)

func TestPatternScanner_BlocksPathTraversalAndScansLongLines(t *testing.T) {
	root := t.TempDir()
	s := NewPatternScanner("test-sec", DefaultPatternRules()...)

	// Path traversal outside repoRoot must fail closed.
	res, err := s.Run(context.Background(), root, &matrix.FileEntry{
		Path:  "../../etc/passwd",
		Class: matrix.ClassSource,
	})
	if err == nil || res.Status != matrix.CheckStatusFailed {
		t.Fatalf("expected traversal error and failed status, got res=%+v err=%v", res, err)
	}

	// File with >64 KiB line followed by a violation must be scanned without silent truncation.
	longLine := strings.Repeat("a", 80*1024) + "\nconst p = \"/Users/alice/secret\"\n"
	target := filepath.Join(root, "big.go")
	if err := fileutil.WriteFile(target, []byte(longLine), paths.FilePerm600); err != nil {
		t.Fatalf("write big.go: %v", err)
	}
	res, err = s.Run(context.Background(), root, &matrix.FileEntry{
		Path:  "big.go",
		Class: matrix.ClassSource,
	})
	if err != nil {
		t.Fatalf("Run big.go: %v", err)
	}
	if res.Status != matrix.CheckStatusFailed || len(res.Findings) == 0 {
		t.Fatalf("expected violation after >64KiB line to be detected, got status=%s findings=%d", res.Status, len(res.Findings))
	}

	// Canceled context must fail closed promptly.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Run(cctx, root, &matrix.FileEntry{Path: "big.go", Class: matrix.ClassSource}); err == nil {
		t.Fatal("expected error for canceled context")
	}
}

func TestScanners_NilReceiverAndEntryGuards(t *testing.T) {
	var nilRule *PatternRule
	if err := nilRule.Compile(); err == nil {
		t.Fatal("expected error for nil PatternRule.Compile")
	}

	var nilPat *PatternScanner
	if nilPat.AddRules(DefaultPatternRules()...) != nil {
		t.Fatal("expected nil return from nil PatternScanner.AddRules")
	}
	if nilPat.Rules() != nil {
		t.Fatal("expected nil return from nil PatternScanner.Rules")
	}
	if _, err := nilPat.Run(context.Background(), t.TempDir(), &matrix.FileEntry{Path: "a.go"}); err == nil {
		t.Fatal("expected error for nil PatternScanner.Run")
	}

	pat := NewPatternScanner("p")
	if _, err := pat.Run(context.Background(), t.TempDir(), nil); err == nil {
		t.Fatal("expected error for nil FileEntry in PatternScanner.Run")
	}

	var nilFn AgentEvaluatorFunc
	if _, _, _, err := nilFn.EvaluateRubric(context.Background(), t.TempDir(), nil, "r"); err == nil {
		t.Fatal("expected error for nil AgentEvaluatorFunc")
	}

	var nilAgent *AgentScanner
	if _, err := nilAgent.Run(context.Background(), t.TempDir(), &matrix.FileEntry{Path: "a.go"}); err == nil {
		t.Fatal("expected error for nil AgentScanner.Run")
	}
	agent := NewAgentScanner("a", "rubric", nil, nil)
	if _, err := agent.Run(context.Background(), t.TempDir(), nil); err == nil {
		t.Fatal("expected error for nil FileEntry in AgentScanner.Run")
	}

	var nilHard *HardcodedLogicScanner
	if nilHard.WithCustomRules(nil) != nil || nilHard.Scanner() != nil {
		t.Fatal("expected nil returns from nil HardcodedLogicScanner")
	}
	if _, err := nilHard.Run(context.Background(), t.TempDir(), &matrix.FileEntry{Path: "a.go"}); err == nil {
		t.Fatal("expected error for nil HardcodedLogicScanner.Run")
	}
}
