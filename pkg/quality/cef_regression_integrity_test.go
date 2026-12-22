package quality

import (
	"bufio"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type cycle3Scorecard struct {
	CEFVersion         string                `json:"cef_version"`
	RunID              string                `json:"run_id"`
	AssessedAt         string                `json:"assessed_at"`
	FreezeSHA          string                `json:"freeze_sha"`
	RepoFingerprint    string                `json:"repo_fingerprint"`
	Integrator         string                `json:"integrator"`
	Notes              string                `json:"notes"`
	OverallGrade       float64               `json:"overall_grade"`
	EnvelopeMin        float64               `json:"envelope_min"`
	OverallEnvelopeMin float64               `json:"overall_envelope_min"`
	Axes               map[string]cycle3Axis `json:"axes"`
	Lenses             map[string]cycle3Lens `json:"lenses"`
	Summary            cycle3Summary         `json:"summary"`
}

type cycle3Axis struct {
	Grade                 float64        `json:"grade"`
	Confidence            float64        `json:"confidence"`
	Drivers               []string       `json:"drivers"`
	Notes                 string         `json:"notes"`
	StandingFindingsCount map[string]int `json:"standing_findings_count"`
}

type cycle3Lens struct {
	Grade                 float64        `json:"grade"`
	Confidence            float64        `json:"confidence"`
	Drivers               []string       `json:"drivers"`
	Notes                 string         `json:"notes"`
	StandingFindingsCount map[string]int `json:"standing_findings_count"`
}

type cycle3Summary struct {
	TotalFindings     int            `json:"total_findings"`
	SeverityCounts    map[string]int `json:"severity_counts"`
	RemediatedInCycle int            `json:"remediated_in_cycle"`
	RemainingOpen     int            `json:"remaining_open"`
}

func qualityRepoRoot(t *testing.T) string {
	t.Helper()
	wd, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	return filepath.Clean(filepath.Join(wd, "../.."))
}

func assertDiamondAxesFloor(t *testing.T, label string, axes map[string]cycle3Axis, minGrade float64) {
	t.Helper()
	requiredAxes := []string{"RDB", "MNT", "TST", "REL", "OBS", "RCV", "SEC", "ROB"}
	for _, axis := range requiredAxes {
		entry, ok := axes[axis]
		if !ok {
			t.Errorf("[%s] missing required diamond axis %s", label, axis)
			continue
		}
		if entry.Grade < minGrade {
			t.Errorf("[%s] axis %s grade %f is below floor %f", label, axis, entry.Grade, minGrade)
		}
		if entry.Confidence <= 0 {
			t.Errorf("[%s] axis %s confidence must be positive, got %f", label, axis, entry.Confidence)
		}
		if entry.StandingFindingsCount != nil {
			if crit := entry.StandingFindingsCount["critical"]; crit > 0 {
				t.Errorf("[%s] axis %s has %d standing critical findings", label, axis, crit)
			}
			if high := entry.StandingFindingsCount["high"]; high > 0 {
				t.Errorf("[%s] axis %s has %d standing high findings", label, axis, high)
			}
		}
	}
}

func verifyFindingsRemediationAttestations(t *testing.T, findingsPath string, expectedIDs []string) {
	t.Helper()
	file, err := fileutil.Open(findingsPath)
	if err != nil {
		t.Fatalf("open findings.jsonl: %v", err)
	}
	defer file.Close()

	expectedRemediated := make(map[string]bool, len(expectedIDs))
	for _, id := range expectedIDs {
		expectedRemediated[id] = false
	}

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var finding struct {
			FindingID         string `json:"finding_id"`
			RemediationStatus string `json:"remediation_status"`
			VerificationProof string `json:"verification_proof"`
		}
		if err := json.Unmarshal([]byte(line), &finding); err != nil {
			t.Fatalf("unmarshal finding JSON line %q: %v", line, err)
		}
		if _, exists := expectedRemediated[finding.FindingID]; exists {
			if finding.RemediationStatus != "verified_remediated" {
				t.Errorf("finding %s has unexpected remediation_status: %q", finding.FindingID, finding.RemediationStatus)
			}
			if finding.VerificationProof == "" {
				t.Errorf("finding %s has empty verification_proof", finding.FindingID)
			}
			expectedRemediated[finding.FindingID] = true
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scanner error: %v", err)
	}
	for id, found := range expectedRemediated {
		if !found {
			t.Errorf("expected finding %s to be attested in findings.jsonl, but was not found", id)
		}
	}
}

// TestCEFCycle3RegressionAndScorecardIntegrity verifies the live CEF matrix registry
// and committed CEF v0.2.0 post-hardening scorecard integrity without skipping.
func TestCEFCycle3RegressionAndScorecardIntegrity(t *testing.T) {
	root := qualityRepoRoot(t)

	res, err := ValidateMatrixRegistry(root, "cef_diamond_scorecard", "docs/quality/matrix_registry.yaml")
	if err != nil {
		t.Fatalf("ValidateMatrixRegistry: %v", err)
	}
	if !res.AllOK() {
		t.Fatalf("matrix registry not OK: %#v", res.Entries)
	}

	mRes, err := ResolveMatrixForCLI(root, "cef_diamond_scorecard", "docs/quality/matrix_registry.yaml", "", "")
	if err != nil {
		t.Fatalf("ResolveMatrixForCLI: %v", err)
	}
	prof, doneVals, err := LoadMatrixProfileYAML(mRes.ProfilePath)
	if err != nil {
		t.Fatalf("LoadMatrixProfileYAML: %v", err)
	}
	summary, err := SummarizeMatrixCSV(mRes.CSVPath, prof, doneVals, false, mRes.SessionRefColumn)
	if err != nil {
		t.Fatalf("SummarizeMatrixCSV: %v", err)
	}
	if summary.RowTotal < 22 {
		t.Errorf("expected at least 22 rows in CEF matrix, got %d", summary.RowTotal)
	}
	if summary.FullyDoneRows != summary.RowTotal {
		t.Errorf("expected all rows fully done, got %d/%d", summary.FullyDoneRows, summary.RowTotal)
	}

	// Validate the committed CEF v0.2.0 scorecard fail-closed.
	scRelPath := "docs/quality/CEF_V0_2_0_POST_HARDENING_SCORECARD.json"
	data, err := fileutil.ReadFile(filepath.Join(root, scRelPath))
	if err != nil {
		t.Fatalf("failed to read scorecard %s: %v", scRelPath, err)
	}
	var sc cycle3Scorecard
	if err := json.Unmarshal(data, &sc); err != nil {
		t.Fatalf("failed to unmarshal scorecard %s: %v", scRelPath, err)
	}
	if sc.CEFVersion != "0.2.0" {
		t.Errorf("[%s] expected CEF version 0.2.0, got %q", scRelPath, sc.CEFVersion)
	}
	if strings.TrimSpace(sc.RepoFingerprint) == "" {
		t.Errorf("[%s] expected non-empty repo_fingerprint", scRelPath)
	}
	assertDiamondAxesFloor(t, scRelPath, sc.Axes, 3.0)
}

// TestCEFCycle3_HistoricalRemediationProof verifies the JSONL finding remediation proof parser
// against a hermetic findings.jsonl fixture (project-specific cef-runs are untracked in open-core).
func TestCEFCycle3_HistoricalRemediationProof(t *testing.T) {
	t.Parallel()
	expectedIDs := []string{
		"F-TREE-POLICE-LINT-GAP-001",
		"F-LIFECYCLE-QA-COMPLETION-MAP-001",
		"F-SECURITY-AUDITOR-KEY-FALLBACK-001",
		"F-TEST-RUNNER-GO-BUILD-HEURISTIC-001",
	}
	lines := []string{
		`# Hermetic remediation attestation fixture`,
		`{"finding_id":"F-TREE-POLICE-LINT-GAP-001","remediation_status":"verified_remediated","verification_proof":"zqk-vet tree_police passes"}`,
		`{"finding_id":"F-LIFECYCLE-QA-COMPLETION-MAP-001","remediation_status":"verified_remediated","verification_proof":"lifecycle state map verified"}`,
		`{"finding_id":"F-SECURITY-AUDITOR-KEY-FALLBACK-001","remediation_status":"verified_remediated","verification_proof":"fail-closed key discovery"}`,
		`{"finding_id":"F-TEST-RUNNER-GO-BUILD-HEURISTIC-001","remediation_status":"verified_remediated","verification_proof":"explicit unbound test failure"}`,
	}
	findingsPath := filepath.Join(t.TempDir(), "findings.jsonl")
	if err := fileutil.WriteSecureFile(findingsPath, []byte(strings.Join(lines, "\n")+"\n")); err != nil {
		t.Fatalf("write findings.jsonl fixture: %v", err)
	}
	verifyFindingsRemediationAttestations(t, findingsPath, expectedIDs)
}

// TestCEFCycle3_PackBuilderPromptTemplates verifies that ConvertCEFPrompts generates all 25
// prompt templates cleanly without banned stubs.
func TestCEFCycle3_PackBuilderPromptTemplates(t *testing.T) {
	root := qualityRepoRoot(t)
	cefSourceDir := filepath.Join(root, "docs/quality/codebase_evaluation")

	if _, err := fileutil.Stat(cefSourceDir); err != nil {
		t.Fatalf("CEF source dir not present at %s: %v", cefSourceDir, err)
	}

	tempOut := t.TempDir()
	templates, err := ConvertCEFPrompts(cefSourceDir, tempOut)
	if err != nil {
		t.Fatalf("ConvertCEFPrompts failed: %v", err)
	}
	if len(templates) != 25 {
		t.Errorf("expected 25 converted prompt templates, got %d", len(templates))
	}
	for _, tpl := range templates {
		if len(tpl.Variables) == 0 {
			t.Errorf("template %s has zero variables", tpl.ID)
		}
	}
}
