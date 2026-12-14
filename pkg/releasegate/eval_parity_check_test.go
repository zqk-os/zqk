// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package releasegate

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/eval"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func passingPreflightOpts(root string) PreflightOptions {
	return PreflightOptions{
		ProjectRoot:          root,
		Version:              "v0.13.0",
		RequireCleanWorktree: true,
		CheckSkills: func(string) (bool, string, error) {
			return true, "all skills valid", nil
		},
		CheckGitStatus: func(string) (bool, string, error) {
			return true, "git worktree is clean", nil
		},
	}
}

func TestRunPreflight_AutoDiscoveredPassingEvalParityAndReductionPass(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeTestReleaseNotes(t, root, "v0.13.0", "# Release v0.13.0\n\nClean release notes.\n")

	_, err := eval.SaveParityGateRecord(root, eval.NewParityGateRecord(eval.ObjectParityResult{
		ObjectID:         "SKILL-REVIEW",
		ObjectKind:       "agent_skill",
		Verdict:          eval.ParityVerdictAtLeastAsGood,
		ParityShown:      true,
		OriginalPassRate: 0.92,
		KernelPassRate:   0.95,
		SampleSize:       5,
	}))
	if err != nil {
		t.Fatalf("save parity gate record: %v", err)
	}

	_, err = eval.SaveReductionRecord(root, eval.SkillReductionResult{
		SkillID:                 "SKILL-REVIEW",
		Accepted:                true,
		Recommendation:          eval.RecommendationAcceptReduction,
		OriginalWords:           400,
		CandidateWords:          220,
		WordsSaved:              180,
		HeldOutScenariosCount:   4,
		OriginalHeldOutPassRate: 0.92,
		CandidateHeldOutRate:    0.94,
		CandidateCriticalFails:  0,
	})
	if err != nil {
		t.Fatalf("save reduction record: %v", err)
	}

	report, err := RunPreflight(passingPreflightOpts(root))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !report.Passed {
		t.Fatalf("expected Passed=true, got false: %+v", report)
	}
	if len(report.Checks) != 6 {
		t.Fatalf("expected 6 checks (5 core + eval_parity_gate), got %d", len(report.Checks))
	}

	chk := findPreflightCheck(t, report, EvalParityCheckName)
	if chk.Status != PreflightStatusPass {
		t.Fatalf("expected %s pass, got %q (%s)", EvalParityCheckName, chk.Status, chk.Detail)
	}
	if !strings.Contains(chk.Detail, "1 eval parity record(s)") || !strings.Contains(chk.Detail, "1 reduction record(s)") {
		t.Fatalf("expected detail to report verified parity and reduction counts, got %q", chk.Detail)
	}
}

func TestRunPreflight_FailingParityRegressionFailsClosedWithDiagnostics(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeTestReleaseNotes(t, root, "v0.13.0", "# Release v0.13.0\n\nClean release notes.\n")

	_, err := eval.SaveParityGateRecord(root, eval.NewParityGateRecord(eval.ObjectParityResult{
		ObjectID:         "SKILL-CODER",
		ObjectKind:       "agent_skill",
		Verdict:          eval.ParityVerdictWorse,
		ParityShown:      false,
		OriginalPassRate: 0.95,
		KernelPassRate:   0.60,
		SampleSize:       5,
		DifferingItems: []eval.ParityItemDiff{
			{
				ScenarioID:       "SCN-01",
				ItemID:           "i-safety",
				Critical:         true,
				OriginalPassRate: 1.0,
				KernelPassRate:   0.4,
				Delta:            -0.6,
			},
		},
		CauseNotes: []string{"linked skill omitted from prepared context"},
	}))
	if err != nil {
		t.Fatalf("save parity gate record: %v", err)
	}

	report, err := RunPreflight(passingPreflightOpts(root))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if report.Passed {
		t.Fatalf("expected Passed=false on parity regression")
	}

	chk := findPreflightCheck(t, report, EvalParityCheckName)
	if chk.Status != PreflightStatusFail {
		t.Fatalf("expected %s fail, got %q", EvalParityCheckName, chk.Status)
	}
	for _, want := range []string{"SKILL-CODER", "worse", "SCN-01/i-safety", "linked skill omitted"} {
		if !strings.Contains(chk.Detail, want) {
			t.Fatalf("expected diagnostic detail %q to contain %q", chk.Detail, want)
		}
	}
	if !strings.Contains(chk.Remediation, "eval parity") {
		t.Fatalf("expected actionable remediation mentioning eval parity, got %q", chk.Remediation)
	}
}

func TestRunPreflight_FailingReductionVerdictFailsClosedWithDiagnostics(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		rec          eval.SkillReductionResult
		wantContains []string
	}{
		{
			name: "rejected_held_out_regression",
			rec: eval.SkillReductionResult{
				SkillID:                 "SKILL-COMPACT",
				Accepted:                false,
				Recommendation:          eval.RecommendationRejectHeldOutRegression,
				OriginalHeldOutPassRate: 0.90,
				CandidateHeldOutRate:    0.70,
				CandidateCriticalFails:  1,
				Reasons:                 []string{"held-out pass rate dropped by 0.20"},
			},
			wantContains: []string{"SKILL-COMPACT", "reject_held_out_regression", "critical_failures=1", "held-out pass rate dropped"},
		},
		{
			name: "ambiguity_flagged_fails_closed",
			rec: eval.SkillReductionResult{
				SkillID:                 "SKILL-AMBIG",
				Accepted:                true,
				Recommendation:          eval.RecommendationAcceptReduction,
				OriginalHeldOutPassRate: 0.90,
				CandidateHeldOutRate:    0.90,
				CandidateCriticalFails:  0,
				Ambiguity: &eval.AmbiguityCheckReport{
					RepeatsEvaluated:      3,
					OriginalDisagreement:  0.02,
					CandidateDisagreement: 0.25,
					AmbiguityFlagged:      true,
				},
			},
			wantContains: []string{"SKILL-AMBIG", "ambiguity_flagged=true"},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			writeTestReleaseNotes(t, root, "v0.13.0", "# Release v0.13.0\n\nClean notes.\n")

			if _, err := eval.SaveReductionRecord(root, tc.rec); err != nil {
				t.Fatalf("save reduction record: %v", err)
			}

			report, err := RunPreflight(passingPreflightOpts(root))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if report.Passed {
				t.Fatalf("expected Passed=false for failing reduction record")
			}

			chk := findPreflightCheck(t, report, EvalParityCheckName)
			if chk.Status != PreflightStatusFail {
				t.Fatalf("expected %s fail, got %q", EvalParityCheckName, chk.Status)
			}
			for _, want := range tc.wantContains {
				if !strings.Contains(chk.Detail, want) {
					t.Fatalf("expected detail %q to contain %q", chk.Detail, want)
				}
			}
		})
	}
}

func TestRunPreflight_StandaloneEvalReportFiles(t *testing.T) {
	t.Parallel()

	t.Run("passing_parity_eval_report_json", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		writeTestReleaseNotes(t, root, "v0.13.0", "# Release v0.13.0\n\nClean notes.\n")

		rep := eval.ParityEvalReport{
			ScenarioSetID: "SET-CORE",
			AllParityPass: true,
			Results: []eval.ObjectParityResult{
				{
					ObjectID:         "SKILL-ALPHA",
					ObjectKind:       "agent_skill",
					Verdict:          eval.ParityVerdictAtLeastAsGood,
					ParityShown:      true,
					OriginalPassRate: 0.88,
					KernelPassRate:   0.92,
				},
			},
		}
		data, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			t.Fatalf("marshal parity report: %v", err)
		}
		reportPath := filepath.Join(root, "parity-report.json")
		if err := fileutil.WriteFile(reportPath, data, paths.FilePerm644); err != nil {
			t.Fatalf("write parity report: %v", err)
		}

		opts := passingPreflightOpts(root)
		opts.EvalReportPath = reportPath
		report, err := RunPreflight(opts)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !report.Passed {
			t.Fatalf("expected passing parity report to pass preflight: %+v", report)
		}
		chk := findPreflightCheck(t, report, EvalParityCheckName)
		if chk.Status != PreflightStatusPass {
			t.Fatalf("expected pass, got %q (%s)", chk.Status, chk.Detail)
		}
	})

	t.Run("failing_parity_eval_report_json", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		writeTestReleaseNotes(t, root, "v0.13.0", "# Release v0.13.0\n\nClean notes.\n")

		rep := eval.ParityEvalReport{
			ScenarioSetID: "SET-CORE",
			AllParityPass: false,
			Results: []eval.ObjectParityResult{
				{
					ObjectID:                 "SKILL-BETA",
					ObjectKind:               "agent_skill",
					Verdict:                  eval.ParityVerdictWorse,
					ParityShown:              false,
					OriginalPassRate:         0.95,
					KernelPassRate:           0.70,
					OriginalCriticalFailures: 0,
					KernelCriticalFailures:   2,
				},
			},
		}
		data, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			t.Fatalf("marshal parity report: %v", err)
		}
		reportPath := filepath.Join(root, "parity-fail.json")
		if err := fileutil.WriteFile(reportPath, data, paths.FilePerm644); err != nil {
			t.Fatalf("write parity report: %v", err)
		}

		opts := passingPreflightOpts(root)
		opts.EvalReportPath = reportPath
		report, err := RunPreflight(opts)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if report.Passed {
			t.Fatalf("expected failing parity report to fail preflight")
		}
		chk := findPreflightCheck(t, report, EvalParityCheckName)
		if chk.Status != PreflightStatusFail {
			t.Fatalf("expected fail, got %q", chk.Status)
		}
		if !strings.Contains(chk.Detail, "SKILL-BETA") || !strings.Contains(chk.Detail, "crit_fail=2") {
			t.Fatalf("expected actionable diagnostic in %q", chk.Detail)
		}
	})

	t.Run("missing_or_malformed_report_fails_closed", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		writeTestReleaseNotes(t, root, "v0.13.0", "# Release v0.13.0\n\nClean notes.\n")

		// Missing report file
		optsMissing := passingPreflightOpts(root)
		optsMissing.EvalReportPath = filepath.Join(root, "nonexistent.json")
		repMissing, err := RunPreflight(optsMissing)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if repMissing.Passed {
			t.Fatalf("expected missing explicit eval report to fail closed")
		}
		if findPreflightCheck(t, repMissing, EvalParityCheckName).Status != PreflightStatusFail {
			t.Fatalf("expected fail status for missing eval report")
		}

		// Malformed JSON report file
		badPath := filepath.Join(root, "corrupt.json")
		if err := fileutil.WriteFile(badPath, []byte("{not valid json"), paths.FilePerm644); err != nil {
			t.Fatalf("write corrupt report: %v", err)
		}
		optsBad := passingPreflightOpts(root)
		optsBad.EvalReportPath = badPath
		repBad, err := RunPreflight(optsBad)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if repBad.Passed {
			t.Fatalf("expected malformed eval report to fail closed")
		}
		if findPreflightCheck(t, repBad, EvalParityCheckName).Status != PreflightStatusFail {
			t.Fatalf("expected fail status for malformed eval report")
		}
	})
}

func TestRunPreflight_AbsentEvalDirBehavesCleanly(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeTestReleaseNotes(t, root, "v0.13.0", "# Release v0.13.0\n\nClean notes.\n")

	// 1. Default (CheckEvalParity=false, no .zqk/eval): preserves exact 5 core checks.
	defaultRep, err := RunPreflight(passingPreflightOpts(root))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !defaultRep.Passed {
		t.Fatalf("expected Passed=true when eval dir absent, got %+v", defaultRep)
	}
	if len(defaultRep.Checks) != 5 {
		t.Fatalf("expected 5 checks when eval dir absent and not opted in, got %d", len(defaultRep.Checks))
	}

	// 2. Explicit opt-in (CheckEvalParity=true, no .zqk/eval): passes with non-blocking skip diagnostic.
	optIn := passingPreflightOpts(root)
	optIn.CheckEvalParity = true
	optInRep, err := RunPreflight(optIn)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !optInRep.Passed {
		t.Fatalf("expected Passed=true with skip when CheckEvalParity=true and no eval artifacts exist, got %+v", optInRep)
	}
	chk := findPreflightCheck(t, optInRep, EvalParityCheckName)
	if chk.Status != PreflightStatusSkip {
		t.Fatalf("expected skip status, got %q (%s)", chk.Status, chk.Detail)
	}
	if !strings.Contains(optInRep.Summary, "1 skipped") {
		t.Fatalf("expected summary to mention skipped check, got %q", optInRep.Summary)
	}

	// 3. Explicit EvalDir pointing to missing directory fails closed.
	explicitMissing := passingPreflightOpts(root)
	explicitMissing.EvalDir = filepath.Join(root, "missing-eval-bundle")
	missingRep, err := RunPreflight(explicitMissing)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if missingRep.Passed {
		t.Fatalf("expected Passed=false when explicit EvalDir does not exist")
	}
	if findPreflightCheck(t, missingRep, EvalParityCheckName).Status != PreflightStatusFail {
		t.Fatalf("expected fail status for missing explicit EvalDir")
	}
}

func TestRunPreflight_EvalParityConcurrentRaceSafety(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	writeTestReleaseNotes(t, root, "v0.13.0", "# Release v0.13.0\n\nClean notes.\n")

	if _, err := eval.SaveParityGateRecord(root, eval.NewParityGateRecord(eval.ObjectParityResult{
		ObjectID:         "SKILL-RACE",
		ObjectKind:       "agent_skill",
		Verdict:          eval.ParityVerdictAtLeastAsGood,
		ParityShown:      true,
		OriginalPassRate: 0.90,
		KernelPassRate:   0.95,
	})); err != nil {
		t.Fatalf("save parity record: %v", err)
	}

	const workers = 8
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		goroutinelabels.NewGoroutine("preflight-eval-race-worker", "verify RunPreflight eval parity race safety").StartSimple(func() {
			defer wg.Done()
			rep, err := RunPreflight(passingPreflightOpts(root))
			if err != nil {
				t.Errorf("concurrent RunPreflight error: %v", err)
				return
			}
			if !rep.Passed {
				t.Errorf("expected concurrent RunPreflight to pass")
			}
		})
	}
	wg.Wait()
}
