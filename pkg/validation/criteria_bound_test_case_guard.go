package validation

import (
	"bufio"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	ruleCriteriaBoundTestCaseFailing = "criteria_bound_test_case_failing"
	healthScanInitialBufBytes        = 64 * 1024
	healthScanMaxTokenBytes          = 1024 * 1024
)

// ValidateCriteriaBoundTestCasesPassing blocks promoting a criteria object to
// 'validated' when any bound test_case is failing (either status=error/failed
// or its latest recorded test-bundle health outcome is not passing).
func ValidateCriteriaBoundTestCasesPassing(
	kind, status, currentState string,
	obj map[string]any,
	options *ValidationOptions,
) *ValidationError {
	if !isCriteriaTransitioningToValidated(kind, status, currentState) {
		return nil
	}

	tcIDs := collectBoundTestCaseIDs(obj, options)
	if len(tcIDs) == 0 {
		return nil
	}

	var latestOutcomes map[string]string
	if options != nil && strings.TrimSpace(options.ProjectRoot) != emptyValue {
		latestOutcomes = loadLatestTestCaseHealthOutcomes(options.ProjectRoot)
	}

	for _, tcID := range tcIDs {
		if options != nil && options.ObjectStatusLookup != nil {
			if tcStatus, err := options.ObjectStatusLookup(tcID); err == nil {
				if isFailingTestCaseStatus(tcStatus) {
					return &ValidationError{
						Field:   objects.FieldKeyStatus,
						Message: fmt.Sprintf("cannot promote criteria to 'validated': bound test_case %q is in failing status %q", tcID, tcStatus),
						Rule:    ruleCriteriaBoundTestCaseFailing,
					}
				}
			}
		}
		if outcome, ok := latestOutcomes[strings.ToUpper(tcID)]; ok && isFailingTestOutcome(outcome) {
			return &ValidationError{
				Field:   objects.FieldKeyStatus,
				Message: fmt.Sprintf("cannot promote criteria to 'validated': bound test_case %q latest run outcome is %q", tcID, outcome),
				Rule:    ruleCriteriaBoundTestCaseFailing,
			}
		}
	}

	return nil
}

func collectBoundTestCaseIDs(obj map[string]any, options *ValidationOptions) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == emptyValue || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, id)
	}

	if obj != nil {
		for _, field := range []string{objects.FieldKeyTestCaseRefs, "test_case_ref"} {
			for _, id := range extractRefIDsFromAny(obj[field]) {
				add(id)
			}
		}
	}

	if options != nil && options.DependentsLookup != nil && obj != nil {
		if critID := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyID)); critID != emptyValue {
			for _, depID := range options.DependentsLookup(critID) {
				if isTestCaseDependent(depID, options) {
					add(depID)
				}
			}
		}
	}
	return out
}

func extractRefIDsFromAny(raw any) []string {
	switch v := raw.(type) {
	case string:
		if s := strings.TrimSpace(v); s != emptyValue {
			return []string{s}
		}
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != emptyValue {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	}
	return nil
}

func isTestCaseDependent(depID string, options *ValidationOptions) bool {
	if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(depID)), "TST-") {
		return true
	}
	if options != nil && options.ObjectLookup != nil {
		if depObj, err := options.ObjectLookup(depID); err == nil && depObj != nil {
			return strings.EqualFold(objects.GetString(depObj, objects.FieldKeyKind), objects.KindTestCase)
		}
	}
	return false
}

func isFailingTestCaseStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case objects.ObjectStatusError, "failed", "failing":
		return true
	default:
		return false
	}
}

func isFailingTestOutcome(outcome string) bool {
	switch strings.ToLower(strings.TrimSpace(outcome)) {
	case "", "pass", "ok":
		return false
	default:
		return true
	}
}

func loadLatestTestCaseHealthOutcomes(projectRoot string) map[string]string {
	healthPath := filepath.Join(
		projectRoot,
		paths.ProjectDataDir,
		paths.LogsDir,
		paths.SchedulerJobLogsSubdir,
		paths.SchedulerCVSSubdir,
		paths.SchedulerTestBundlesSubdir,
		"health.jsonl",
	)
	f, err := fileutil.Open(healthPath)
	if err != nil {
		return nil
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
	}()

	outcomes := make(map[string]string)
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, healthScanInitialBufBytes), healthScanMaxTokenBytes)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == emptyValue {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			continue
		}
		outcome := strings.TrimSpace(objects.GetString(entry, "test_outcome"))
		if outcome == emptyValue {
			continue
		}
		if tcID := strings.TrimSpace(objects.GetString(entry, "test_case_id")); tcID != emptyValue {
			outcomes[strings.ToUpper(tcID)] = outcome
		}
		if jobID := strings.TrimSpace(objects.GetString(entry, "job_id")); jobID != emptyValue {
			outcomes[strings.ToUpper(jobID)] = outcome
		}
	}
	return outcomes
}
