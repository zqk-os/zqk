// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package releasegate

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/zqk-os/zqk/pkg/eval"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

const (
	// EvalParityCheckName is the canonical pre-flight check name for eval parity and reduction gates.
	EvalParityCheckName = "eval_parity_gate"

	evalSubdirName       = "eval"
	evalParitySubdir     = "parity"
	evalReductionsSubdir = "reductions"
	evalParityRecordKind = "skill_parity_record"
)

// EvalParityOptions configures deterministic verification of persisted `zqk eval parity`
// gate records, `zqk eval reduce` records, and standalone eval report files.
type EvalParityOptions struct {
	ProjectRoot    string
	EvalDir        string
	EvalReportPath string
	Required       bool
}

type evalCheckAccumulator struct {
	parityChecked     int
	reductionsChecked int
	failures          []string
}

// VerifyEvalParityAndReductions validates persisted eval parity gate records, skill reduction
// records, and/or an explicit eval report file. It returns the check result and a boolean
// indicating whether the check should be included in the pre-flight report.
//
// Auto-discovery semantics:
//   - When EvalDir and EvalReportPath are empty and Required is false, the check is omitted
//     if <ProjectRoot>/.zqk/eval contains no parity or reduction artifacts.
//   - When artifacts exist under <ProjectRoot>/.zqk/eval, regressions or malformed records
//     fail closed automatically.
//   - When EvalDir or EvalReportPath is explicitly provided, missing, empty, unreadable,
//     malformed, or failing artifacts fail closed.
//   - When Required is true and neither EvalDir nor EvalReportPath is set, an absent eval
//     bundle emits a non-blocking skip with actionable diagnostics.
func VerifyEvalParityAndReductions(opts EvalParityOptions) (PreflightCheck, bool) {
	explicitDir := strings.TrimSpace(opts.EvalDir)
	explicitReport := strings.TrimSpace(opts.EvalReportPath)
	projectRoot := strings.TrimSpace(opts.ProjectRoot)

	var acc evalCheckAccumulator

	if explicitReport != "" {
		verifyStandaloneEvalReport(explicitReport, &acc)
	}

	if explicitDir != "" {
		verifyEvalDirectory(explicitDir, true, &acc)
	} else if explicitReport == "" && projectRoot != "" {
		defaultDir := filepath.Join(projectRoot, paths.ProjectDataDir, evalSubdirName)
		found := verifyEvalDirectory(defaultDir, false, &acc)
		if !found && len(acc.failures) == 0 {
			if !opts.Required {
				return PreflightCheck{}, false
			}
			return PreflightCheck{
				Name:   EvalParityCheckName,
				Status: PreflightStatusSkip,
				Detail: fmt.Sprintf("no eval parity or reduction artifacts found under %s; skipping eval parity gate", filepath.Join(paths.ProjectDataDir, evalSubdirName)),
				Remediation: fmt.Sprintf(
					"Run %s or %s to generate eval artifacts, or pass --eval-report <path> / --eval-dir <path>.",
					paths.CLIUsage("eval", "parity"),
					paths.CLIUsage("eval", "reduce"),
				),
			}, true
		}
	}

	if len(acc.failures) > 0 {
		sort.Strings(acc.failures)
		return PreflightCheck{
			Name:   EvalParityCheckName,
			Status: PreflightStatusFail,
			Detail: fmt.Sprintf("eval parity/reduction gate failed (%d issue(s)): %s", len(acc.failures), strings.Join(acc.failures, "; ")),
			Remediation: fmt.Sprintf(
				"Resolve blind skill evaluation regressions and re-run %s / %s before releasing.",
				paths.CLIUsage("eval", "parity"),
				paths.CLIUsage("eval", "reduce"),
			),
		}, true
	}

	totalChecked := acc.parityChecked + acc.reductionsChecked
	if totalChecked == 0 {
		if explicitDir != "" || explicitReport != "" {
			return PreflightCheck{
				Name:   EvalParityCheckName,
				Status: PreflightStatusFail,
				Detail: "no eval parity or reduction records were verified from the configured eval path",
				Remediation: fmt.Sprintf(
					"Provide a valid report from %s or %s, or point --eval-dir to a directory containing parity/ or reductions/ records.",
					paths.CLIUsage("eval", "parity"),
					paths.CLIUsage("eval", "reduce"),
				),
			}, true
		}
		if !opts.Required {
			return PreflightCheck{}, false
		}
		return PreflightCheck{
			Name:   EvalParityCheckName,
			Status: PreflightStatusSkip,
			Detail: "no eval parity or reduction artifacts found; skipping eval parity gate",
			Remediation: fmt.Sprintf(
				"Run %s or %s to generate eval artifacts.",
				paths.CLIUsage("eval", "parity"),
				paths.CLIUsage("eval", "reduce"),
			),
		}, true
	}

	return PreflightCheck{
		Name:   EvalParityCheckName,
		Status: PreflightStatusPass,
		Detail: fmt.Sprintf(
			"verified %d eval parity record(s) and %d reduction record(s) with zero regressions",
			acc.parityChecked,
			acc.reductionsChecked,
		),
	}, true
}

func verifyEvalDirectory(evalDir string, explicit bool, acc *evalCheckAccumulator) bool {
	info, err := fileutil.Stat(evalDir)
	if err != nil {
		if fileutil.IsNotExist(err) && !explicit {
			return false
		}
		acc.failures = append(acc.failures, fmt.Sprintf("eval directory %s unreadable: %v", evalDir, err))
		return true
	}
	if !info.IsDir() {
		acc.failures = append(acc.failures, fmt.Sprintf("eval path %s is not a directory", evalDir))
		return true
	}

	parityFiles, parityErr := collectEvalFiles(filepath.Join(evalDir, evalParitySubdir), false)
	if parityErr != nil {
		acc.failures = append(acc.failures, fmt.Sprintf("read parity directory under %s: %v", evalDir, parityErr))
	}

	reductionFiles, redErr := collectEvalFiles(filepath.Join(evalDir, evalReductionsSubdir), true)
	if redErr != nil {
		acc.failures = append(acc.failures, fmt.Sprintf("read reductions directory under %s: %v", evalDir, redErr))
	}

	if len(parityFiles) == 0 && len(reductionFiles) == 0 {
		if explicit && len(acc.failures) == 0 {
			acc.failures = append(acc.failures, fmt.Sprintf("eval directory %s contains no parity or reduction records", evalDir))
			return true
		}
		return len(acc.failures) > 0
	}

	for _, path := range parityFiles {
		verifyParityGateFile(path, evalDir, acc)
	}
	for _, path := range reductionFiles {
		verifyReductionRecordFile(path, evalDir, acc)
	}

	return true
}

func collectEvalFiles(dir string, nestedReductions bool) ([]string, error) {
	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var files []string
	for _, entry := range entries {
		name := entry.Name()
		full := filepath.Join(dir, name)
		if entry.IsDir() {
			if !nestedReductions {
				continue
			}
			subEntries, subErr := fileutil.ReadDir(full)
			if subErr != nil {
				return nil, subErr
			}
			for _, sub := range subEntries {
				if sub.IsDir() {
					continue
				}
				if isStructuredEvalFile(sub.Name()) {
					files = append(files, filepath.Join(full, sub.Name()))
				}
			}
			continue
		}
		if isStructuredEvalFile(name) {
			files = append(files, full)
		}
	}

	sort.Strings(files)
	return files, nil
}

func isStructuredEvalFile(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".yaml", ".yml", ".json":
		return true
	default:
		return false
	}
}

func verifyParityGateFile(path, baseDir string, acc *evalCheckAccumulator) {
	withStructuredEvalFile(path, baseDir, acc, func(label string, data []byte) {

		var rec eval.ParityGateRecord
		if err := unmarshalStructuredEval(path, data, &rec); err != nil {
			acc.failures = append(acc.failures, fmt.Sprintf("%s: invalid parity gate record: %v", label, err))
			return
		}

		acc.parityChecked++
		if failure := validateParityGateRecord(label, rec); failure != "" {
			acc.failures = append(acc.failures, failure)
		}
	})
}

func verifyReductionRecordFile(path, baseDir string, acc *evalCheckAccumulator) {
	withStructuredEvalFile(path, baseDir, acc, func(label string, data []byte) {

		var rec eval.SkillReductionResult
		if err := unmarshalStructuredEval(path, data, &rec); err != nil {
			acc.failures = append(acc.failures, fmt.Sprintf("%s: invalid reduction record: %v", label, err))
			return
		}

		acc.reductionsChecked++
		if failure := validateSkillReductionResult(label, rec); failure != "" {
			acc.failures = append(acc.failures, failure)
		}
	})
}

func verifyStandaloneEvalReport(reportPath string, acc *evalCheckAccumulator) {
	label := filepath.Base(reportPath)
	data, err := readStructuredEvalBytes(reportPath)
	if err != nil {
		acc.failures = append(acc.failures, fmt.Sprintf("eval report %s: %v", reportPath, err))
		return
	}

	var raw map[string]any
	if err := unmarshalStructuredEval(reportPath, data, &raw); err != nil {
		acc.failures = append(acc.failures, fmt.Sprintf("eval report %s: malformed JSON/YAML: %v", reportPath, err))
		return
	}
	if len(raw) == 0 {
		acc.failures = append(acc.failures, fmt.Sprintf("eval report %s is empty", reportPath))
		return
	}

	switch detectEvalReportKind(raw) {
	case "parity_report":
		var rep eval.ParityEvalReport
		if err := unmarshalStructuredEval(reportPath, data, &rep); err != nil {
			acc.failures = append(acc.failures, fmt.Sprintf("eval report %s: invalid parity report: %v", reportPath, err))
			return
		}
		if len(rep.Results) == 0 {
			acc.failures = append(acc.failures, fmt.Sprintf("eval report %s: parity report contains 0 results", label))
			return
		}
		failedAny := false
		for _, res := range rep.Results {
			acc.parityChecked++
			if failure := validateObjectParityResult(label, res); failure != "" {
				failedAny = true
				acc.failures = append(acc.failures, failure)
			}
		}
		if !rep.AllParityPass && !failedAny {
			acc.failures = append(acc.failures, fmt.Sprintf("%s: parity report marked all_parity_pass=false", label))
		}
	case "parity_gate_record":
		var rec eval.ParityGateRecord
		if err := unmarshalStructuredEval(reportPath, data, &rec); err != nil {
			acc.failures = append(acc.failures, fmt.Sprintf("eval report %s: invalid parity gate record: %v", reportPath, err))
			return
		}
		acc.parityChecked++
		if failure := validateParityGateRecord(label, rec); failure != "" {
			acc.failures = append(acc.failures, failure)
		}
	case "reduction_result":
		var res eval.SkillReductionResult
		if err := unmarshalStructuredEval(reportPath, data, &res); err != nil {
			acc.failures = append(acc.failures, fmt.Sprintf("eval report %s: invalid reduction report: %v", reportPath, err))
			return
		}
		acc.reductionsChecked++
		if failure := validateSkillReductionResult(label, res); failure != "" {
			acc.failures = append(acc.failures, failure)
		}
	default:
		acc.failures = append(acc.failures, fmt.Sprintf("eval report %s: unrecognized eval report schema (expected ParityEvalReport, ParityGateRecord, or SkillReductionResult)", label))
	}
}

func detectEvalReportKind(raw map[string]any) string {
	if _, hasResults := raw["results"]; hasResults {
		return "parity_report"
	}
	if _, hasAllPass := raw["all_parity_pass"]; hasAllPass {
		return "parity_report"
	}
	if objects.GetString(raw, "kind") == evalParityRecordKind {
		return "parity_gate_record"
	}
	if _, hasObjID := raw["object_id"]; hasObjID {
		if _, hasVerdict := raw["verdict"]; hasVerdict {
			return "parity_gate_record"
		}
	}
	if _, hasSkillID := raw["skill_id"]; hasSkillID {
		_, hasAccepted := raw["accepted"]
		_, hasRec := raw["recommendation"]
		_, hasHeldOut := raw["held_out_scenarios_count"]
		if hasAccepted || hasRec || hasHeldOut {
			return "reduction_result"
		}
	}
	return ""
}

func validateParityGateRecord(source string, rec eval.ParityGateRecord) string {
	objID := strings.TrimSpace(rec.ObjectID)
	if objID == "" {
		return fmt.Sprintf("%s: missing object_id in parity gate record", source)
	}
	if rec.ParityShown && rec.Status == eval.ParityStatusShown && rec.Verdict == eval.ParityVerdictAtLeastAsGood {
		return ""
	}

	var parts []string
	parts = append(parts, fmt.Sprintf(
		"%s (%s): verdict=%q status=%q parity_shown=%v (original=%.2f kernel=%.2f)",
		source, objID, rec.Verdict, rec.Status, rec.ParityShown, rec.OriginalPassRate, rec.KernelPassRate,
	))
	if detail := summarizeParityDiagnostics(rec.DifferingItems, rec.CauseNotes); detail != "" {
		parts = append(parts, detail)
	}
	return strings.Join(parts, " ")
}

func validateObjectParityResult(source string, res eval.ObjectParityResult) string {
	objID := strings.TrimSpace(res.ObjectID)
	if objID == "" {
		return fmt.Sprintf("%s: missing object_id in parity result", source)
	}
	critRegression := res.KernelCriticalFailures > res.OriginalCriticalFailures
	if res.ParityShown && res.Verdict == eval.ParityVerdictAtLeastAsGood && !critRegression {
		return ""
	}

	var parts []string
	parts = append(parts, fmt.Sprintf(
		"%s (%s): verdict=%q parity_shown=%v (original=%.2f crit_fail=%d -> kernel=%.2f crit_fail=%d)",
		source, objID, res.Verdict, res.ParityShown,
		res.OriginalPassRate, res.OriginalCriticalFailures,
		res.KernelPassRate, res.KernelCriticalFailures,
	))
	if detail := summarizeParityDiagnostics(res.DifferingItems, res.CauseNotes); detail != "" {
		parts = append(parts, detail)
	}
	return strings.Join(parts, " ")
}

func validateSkillReductionResult(source string, res eval.SkillReductionResult) string {
	skillID := strings.TrimSpace(res.SkillID)
	if skillID == "" {
		return fmt.Sprintf("%s: missing skill_id in reduction record", source)
	}
	ambiguityFlagged := res.Ambiguity != nil && res.Ambiguity.AmbiguityFlagged
	if res.Accepted && res.CandidateCriticalFails == 0 && !ambiguityFlagged {
		return ""
	}

	var details []string
	details = append(details, fmt.Sprintf(
		"%s (%s): accepted=%v recommendation=%q held_out=%.2f->%.2f critical_failures=%d",
		source, skillID, res.Accepted, res.Recommendation,
		res.OriginalHeldOutPassRate, res.CandidateHeldOutRate, res.CandidateCriticalFails,
	))
	if ambiguityFlagged {
		details = append(details, fmt.Sprintf(
			"ambiguity_flagged=true (disagreement=%.3f->%.3f)",
			res.Ambiguity.OriginalDisagreement, res.Ambiguity.CandidateDisagreement,
		))
	}
	if len(res.Reasons) > 0 {
		details = append(details, fmt.Sprintf("reasons=[%s]", strings.Join(res.Reasons, "; ")))
	}
	return strings.Join(details, " ")
}

func summarizeParityDiagnostics(diffs []eval.ParityItemDiff, notes []string) string {
	var parts []string
	if len(diffs) > 0 {
		limit := len(diffs)
		if limit > 3 {
			limit = 3
		}
		itemSummaries := make([]string, 0, limit)
		for _, d := range diffs[:limit] {
			itemSummaries = append(itemSummaries, fmt.Sprintf("%s/%s(%+.2f)", d.ScenarioID, d.ItemID, d.Delta))
		}
		parts = append(parts, "diffs=["+strings.Join(itemSummaries, ", ")+"]")
	}
	if len(notes) > 0 {
		limit := len(notes)
		if limit > 2 {
			limit = 2
		}
		parts = append(parts, "notes=["+strings.Join(notes[:limit], "; ")+"]")
	}
	return strings.Join(parts, " ")
}

func readStructuredEvalBytes(path string) ([]byte, error) {
	info, err := fileutil.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("expected file, got directory")
	}
	data, err := fileutil.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if err := strutil.ErrorOnBlank(string(data), "file is empty"); err != nil {
		return nil, err
	}
	return data, nil
}

func unmarshalStructuredEval(path string, data []byte, out any) error {
	if strings.EqualFold(filepath.Ext(path), ".json") {
		return json.Unmarshal(data, out)
	}
	return yaml.Unmarshal(data, out)
}

func relativeEvalLabel(baseDir, path string) string {
	if rel, err := filepath.Rel(baseDir, path); err == nil {
		return filepath.ToSlash(rel)
	}
	return filepath.Base(path)
}

func withStructuredEvalFile(path, baseDir string, acc *evalCheckAccumulator, fn func(label string, data []byte)) {
	label := relativeEvalLabel(baseDir, path)
	data, err := readStructuredEvalBytes(path)
	if err != nil {
		acc.failures = append(acc.failures, fmt.Sprintf("%s: %v", label, err))
		return
	}
	fn(label, data)
}
