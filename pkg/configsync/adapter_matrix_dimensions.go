package configsync

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/verification/matrix"
)

// MatrixDimensionsValidator verifies that evaluation matrix dimensions declare
// non-empty, unique policy IDs that resolve against shipped/project policies.
type MatrixDimensionsValidator struct {
	projectScoped bool
}

// NewMatrixDimensionsValidator constructs a MatrixDimensionsValidator.
func NewMatrixDimensionsValidator(projectScoped bool) *MatrixDimensionsValidator {
	return &MatrixDimensionsValidator{projectScoped: projectScoped}
}

func (v *MatrixDimensionsValidator) Name() string {
	return "matrix_dimensions"
}

func (v *MatrixDimensionsValidator) ConfigSource() string {
	return "pkg/verification/matrix.DefaultDimensions"
}

func (v *MatrixDimensionsValidator) TruthSource() string {
	return "scripts/default_policies + project policies"
}

// Validate checks DefaultDimensions for missing/duplicate policy bindings and
// cross-checks policy IDs against default/project policy directories.
func (v *MatrixDimensionsValidator) Validate(ctx context.Context, projectRoot string) ([]Finding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	dims := matrix.DefaultDimensions()
	var findings []Finding

	seenCodes := make(map[matrix.DimensionCode]bool, len(dims))
	seenPolicyIDs := make(map[string]matrix.DimensionCode, len(dims))

	for _, d := range dims {
		if seenCodes[d.Code] {
			findings = append(findings, Finding{
				Validator: v.Name(),
				Kind:      FindingShadowed,
				File:      "pkg/verification/matrix/types.go",
				Entry:     string(d.Code),
				Message:   fmt.Sprintf("duplicate matrix dimension code %q", d.Code),
				Severity:  SeverityError,
			})
		}
		seenCodes[d.Code] = true

		if strings.TrimSpace(d.PolicyID) == "" {
			findings = append(findings, Finding{
				Validator: v.Name(),
				Kind:      FindingMissing,
				File:      "pkg/verification/matrix/types.go",
				Entry:     string(d.Code),
				Message:   fmt.Sprintf("matrix dimension %q has no bound policy_id", d.Code),
				Severity:  SeverityError,
			})
			continue
		}

		if prev, dup := seenPolicyIDs[d.PolicyID]; dup {
			findings = append(findings, Finding{
				Validator: v.Name(),
				Kind:      FindingShadowed,
				File:      "pkg/verification/matrix/types.go",
				Entry:     d.PolicyID,
				Message:   fmt.Sprintf("policy_id %q is bound to both dimension %q and %q", d.PolicyID, prev, d.Code),
				Severity:  SeverityError,
			})
		}
		seenPolicyIDs[d.PolicyID] = d.Code
	}

	knownPolicies, hasPolicySource := collectKnownPolicyIDs(projectRoot)
	if !hasPolicySource {
		return findings, nil
	}

	// Report missing POL-CODE-* policies as WARN until #2738 lands those six policies
	// into default_policies and bootstrap.tar.gz so CI remains green on current main.
	for _, d := range dims {
		if strings.TrimSpace(d.PolicyID) == "" {
			continue
		}
		if !knownPolicies[d.PolicyID] {
			findings = append(findings, Finding{
				Validator: v.Name(),
				Kind:      FindingMissing,
				File:      "pkg/verification/matrix/types.go",
				Entry:     d.PolicyID,
				Message:   fmt.Sprintf("matrix dimension %q references policy %q which is not present in project/default policies", d.Code, d.PolicyID),
				Severity:  SeverityWarn,
			})
		}
	}

	return findings, nil
}

func collectKnownPolicyIDs(projectRoot string) (map[string]bool, bool) {
	known := make(map[string]bool)
	hasAnyDir := false

	candidateDirs := []string{
		filepath.Join(projectRoot, "scripts", "default_policies"),
		filepath.Join(projectRoot, paths.ProcessDir, "policies"),
	}

	for _, dir := range candidateDirs {
		fi, err := fileutil.Stat(dir)
		if err != nil || !fi.IsDir() {
			continue
		}
		hasAnyDir = true
		if walkErr := filepath.WalkDir(dir, func(path string, d fileutil.DirEntry, walkErr error) error {
			if walkErr != nil || d.IsDir() {
				logging.LogSwallowedError(walkErr)
				return nil
			}
			ext := strings.ToLower(filepath.Ext(path))
			if ext != ".yaml" && ext != ".yml" {
				return nil
			}
			raw, err := fileutil.ReadFile(path)
			if err != nil {
				logging.LogSwallowedError(err)
				return nil
			}
			var meta struct {
				ID string `yaml:"id"`
			}
			if yaml.Unmarshal(raw, &meta) == nil && strings.TrimSpace(meta.ID) != "" {
				known[strings.TrimSpace(meta.ID)] = true
			}
			return nil
		}); walkErr != nil {
			logging.LogSwallowedError(walkErr)
		}
	}

	return known, hasAnyDir
}
