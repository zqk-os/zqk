package matrix

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/verification/matrix"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// ZQKRemediationHook implements matrix.RemediationHook by minting ZQK Knowledge Kernel objects
// (technical_debt and backlog_item) when policy thresholds fail in ZQK CLI runs.
type ZQKRemediationHook struct {
	repoRoot string
}

// NewZQKRemediationHook creates a new ZQK remediation hook.
func NewZQKRemediationHook(repoRoot string) *ZQKRemediationHook {
	return &ZQKRemediationHook{repoRoot: repoRoot}
}

// OnPolicyFailure materializes technical_debt and backlog_item into the ZQK kernel.
func (h *ZQKRemediationHook) OnPolicyFailure(ctx context.Context, sc *matrix.FileScorecard, failures []string) (*matrix.RemediationBlock, error) {
	if sc == nil {
		return nil, fmt.Errorf("scorecard must not be nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	dimCode := strings.TrimSpace(string(sc.Dimension))
	if dimCode == "" {
		dimCode = "HCODE"
	}

	execCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	// Resolve zqk executable; never re-exec a Go *.test binary as zqk.
	exe := filepath.Join(h.repoRoot, "bin", "zqk")
	if _, err := fileutil.Stat(exe); err != nil {
		var execErr error
		exe, execErr = fileutil.Executable()
		if execErr != nil || exe == "" || zqkenv.IsTestBinaryPath(exe) {
			exe = "zqk"
		}
	}

	// 1. Build Technical Debt Payload
	findingsMd := strings.Builder{}
	for _, fail := range failures {
		fmt.Fprintf(&findingsMd, "- %s\n", fail)
	}
	for _, f := range sc.Findings {
		fmt.Fprintf(&findingsMd, "- Line %d: [%s] %s (%s)\n", f.Line, f.Severity, f.Message, f.RuleID)
	}

	tdeTitle := fmt.Sprintf("Remediate %s policy violations in %s", dimCode, sc.FilePath)
	tdeDesc := fmt.Sprintf(`### Continuous Verification Policy Violation: %s
**File**: %s
**Evidence SHA**: %s
**Evaluator**: %s
**Policy ID**: %s
**Score**: %s

#### Observed Failures:
%s

#### Actionable Remediation Guidance:
1. Examine %s at the flagged line numbers.
2. Extract all hardcoded strings, release tags, and permissions into canonical constants or configuration.
3. Validate fixes by running:
   `+"`"+`%s`+"`"+`
`, dimCode, sc.FilePath, sc.ContentHash, sc.Evaluator, sc.PolicyID, sc.DiamondLabel, findingsMd.String(), sc.FilePath, paths.CLIInvocation("matrix verify --file "+sc.FilePath))

	targetDate := time.Now().UTC().AddDate(0, 0, 14).Format("2006-01-02")
	tdeYamlBytes, err := marshalRemediationTDE(tdeTitle, tdeDesc, targetDate, sc.FilePath, dimCode)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal technical_debt yaml: %w", err)
	}

	tmpDir := filepath.Join(h.repoRoot, paths.ProjectDataDir)
	if err := fileutil.MkdirAll(tmpDir, paths.DirPerm755); err != nil {
		return nil, fmt.Errorf("failed to ensure temp yaml directory: %w", err)
	}

	tdeID, err := h.createRemediationObject(execCtx, exe, tmpDir, "technical_debt", "tde", tdeYamlBytes)
	if err != nil {
		return nil, err
	}

	// 2. Build Backlog Item Payload
	bliTitle := fmt.Sprintf("[Fixer] Remediate %s violations in %s", dimCode, sc.FilePath)
	bliDesc := fmt.Sprintf("Remediate hardcoded literals and policy violations in %s as specced in %s.", sc.FilePath, tdeID)

	bliYamlBytes, err := marshalRemediationBLI(bliTitle, bliDesc)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal backlog_item yaml: %w", err)
	}

	bliID, err := h.createRemediationObject(execCtx, exe, tmpDir, "backlog_item", "bli", bliYamlBytes)
	if err != nil {
		return nil, err
	}

	return &matrix.RemediationBlock{
		TechnicalDebtID: tdeID,
		BacklogItemID:   bliID,
		AssignedPersona: "PER-COMMUNITY-SOFTWARE-ENGINEER",
		MintedAt:        time.Now().UTC(),
		Status:          "pending",
	}, nil
}

func (h *ZQKRemediationHook) createRemediationObject(execCtx context.Context, exe, tmpDir, kind, shortLabel string, payload []byte) (string, error) {
	tmpFile, err := fileutil.CreateTemp(tmpDir, "tmp-"+shortLabel+"-*.yaml")
	if err != nil {
		return "", fmt.Errorf("failed to create temp %s yaml: %w", shortLabel, err)
	}
	tmpPath := tmpFile.Name()
	if closeErr := tmpFile.Close(); closeErr != nil {
		logging.LogSwallowedError(closeErr)
	}
	defer func() {
		if rmErr := fileutil.Remove(tmpPath); rmErr != nil {
			logging.LogSwallowedError(rmErr)
		}
	}()
	if err := fileutil.WriteSecureFile(tmpPath, payload); err != nil {
		return "", fmt.Errorf("failed to write temp %s yaml: %w", shortLabel, err)
	}

	objCmd := exec.CommandContext(execCtx, exe, "object", "create", kind, "--file", tmpPath, "--promote")
	objCmd.Dir = h.repoRoot
	var outBuf, errBuf bytes.Buffer
	objCmd.Stdout = &outBuf
	objCmd.Stderr = &errBuf
	if err := objCmd.Run(); err != nil {
		return "", fmt.Errorf("failed to create %s: %w, out: %s, err: %s", kind, err, outBuf.String(), errBuf.String())
	}

	return extractObjectIDFromOutput(outBuf.String()), nil
}

func marshalRemediationTDE(title, desc, targetDate, filePath, dimCode string) ([]byte, error) {
	payload := map[string]any{
		"kind":                   "technical_debt",
		"title":                  title,
		"description":            desc,
		"debt_type":              "maintainability",
		"impact_assessment":      "critical",
		"target_resolution_date": targetDate,
		"file_path":              filePath,
		"goal_refs":              []string{"GOAL-LAUNCH-SURFACE-COMPLETENESS"},
		"tags":                   []string{"matrix-failure", dimCode, "auto-minted-remediation"},
	}
	return yaml.Marshal(payload)
}

func marshalRemediationBLI(title, desc string) ([]byte, error) {
	payload := map[string]any{
		"kind":         "backlog_item",
		"title":        title,
		"description":  desc,
		"goal_refs":    []string{"GOAL-LAUNCH-SURFACE-COMPLETENESS"},
		"persona_refs": []string{"PER-COMMUNITY-SOFTWARE-ENGINEER"},
	}
	return yaml.Marshal(payload)
}

func extractObjectIDFromOutput(out string) string {
	lines := strings.Split(out, "\n")
	for _, l := range lines {
		fields := strings.Fields(l)
		for _, f := range fields {
			if strings.HasPrefix(f, "TDE-") || strings.HasPrefix(f, "BLI-") {
				return strings.Trim(f, ",.:;\"'")
			}
		}
	}
	return ""
}
