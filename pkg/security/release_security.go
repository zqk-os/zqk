package security

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/security/secretpatterns"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var (
	// ErrSecurityGateViolation indicates one or more security or leak violations occurred.
	ErrSecurityGateViolation = errors.New("security gate violation")

	// Regular expression for studio ID detection
	studioIDRegex = regexp.MustCompile(`\b(BLI|REQ|DEC|PRI|ATK|CRIT|TEST|GOAL|CVS)-[0-9]{13,}-[a-f0-9]{6,}\b`)

	// vulnCountRegex matches both singular ("1 vulnerability") and plural ("N vulnerabilities") govulncheck summaries.
	vulnCountRegex = regexp.MustCompile(`Your code is affected by (\d+) vulnerabilit(?:y|ies)`)
)

// Violation represents a specific security rule breach in a release candidate payload.
type Violation struct {
	Rule     string `json:"rule"`
	Path     string `json:"path"`
	Line     int    `json:"line,omitempty"`
	Evidence string `json:"evidence,omitempty"`
}

// AuditOptions configures payload auditing behavior.
type AuditOptions struct {
	CheckSecrets      bool
	CheckStudioLitter bool
	CheckStudioIDs    bool
	CheckScriptBudget bool
	MaxProductScripts int
	IgnorePrefixes    []string
}

// DefaultAuditOptions returns standard strict options for public candidate releases.
func DefaultAuditOptions() AuditOptions {
	return AuditOptions{
		CheckSecrets:      true,
		CheckStudioLitter: true,
		CheckStudioIDs:    true,
		CheckScriptBudget: true,
		MaxProductScripts: 2,
		IgnorePrefixes: []string{
			".git",
			"vendor",
			".oc-sun-quarantine",
			paths.ProjectDataDir,
		},
	}
}

// AuditReport aggregates all findings from a payload audit.
type AuditReport struct {
	ScannedFiles int         `json:"scanned_files"`
	Violations   []Violation `json:"violations"`
	Passed       bool        `json:"passed"`
}

// AuditPayload inspects a directory tree for leaked secrets, forbidden studio artifacts,
// and excessive script budgets according to fail-closed release candidate policies.
func AuditPayload(root string, opts AuditOptions) (*AuditReport, error) {
	if err := strutil.ErrorOnBlank(root, "target root cannot be blank"); err != nil {
		return nil, err
	}
	cleanRoot := filepath.Clean(root)
	info, err := fileutil.Stat(cleanRoot)
	if err != nil {
		return nil, fmt.Errorf("stat target root %q: %w", cleanRoot, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("target root %q is not a directory", cleanRoot)
	}

	report := &AuditReport{
		Violations: make([]Violation, 0),
		Passed:     true,
	}

	checkForbiddenStudioPaths(cleanRoot, report)

	// Script budget check (G11): same extras rule as scripts/open-core/police-community-tree.sh.
	// TRACK: keep AuditPayload extras in lockstep with police.
	if opts.CheckScriptBudget {
		checkScriptBudget(cleanRoot, opts.MaxProductScripts, report)
	}

	// Recursive file scan
	err = filepath.WalkDir(cleanRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		return auditPayloadEntry(cleanRoot, path, d, opts, report)
	})
	if err != nil {
		return nil, fmt.Errorf("walk payload %q: %w", cleanRoot, err)
	}

	report.Passed = len(report.Violations) == 0
	return report, nil
}

func checkForbiddenStudioPaths(cleanRoot string, report *AuditReport) {
	forbiddenPaths := []string{
		"cmd/zqk-admin",
		"cmd/codegen_runner",
		"cmd/pattern-cli",
		".cursor",
		".agents",
	}

	for _, rel := range forbiddenPaths {
		target := filepath.Join(cleanRoot, rel)
		if _, err := fileutil.Stat(target); err == nil {
			report.Violations = append(report.Violations, Violation{
				Rule:     "FORBIDDEN_STUDIO_PATH",
				Path:     rel,
				Evidence: "studio-only artifact present in release payload",
			})
		}
	}
}

func checkScriptBudget(cleanRoot string, maxProductScripts int, report *AuditReport) {
	scriptsDir := filepath.Join(cleanRoot, "scripts")
	sInfo, err := fileutil.Stat(scriptsDir)
	if err != nil || !sInfo.IsDir() {
		return
	}
	count := 0
	logging.LogSwallowedError(filepath.WalkDir(scriptsDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			logging.LogSwallowedError(walkErr)
			return nil
		}
		ext := filepath.Ext(p)
		if ext != ".sh" && ext != ".py" {
			return nil
		}
		rel, relErr := filepath.Rel(scriptsDir, p)
		if relErr != nil {
			rel = d.Name()
		}
		if g11AllowlistedScript(rel) {
			return nil
		}
		count++
		return nil
	}))
	if count > maxProductScripts {
		report.Violations = append(report.Violations, Violation{
			Rule:     "SCRIPT_BUDGET_EXCEEDED",
			Path:     "scripts",
			Evidence: fmt.Sprintf("scripts/ contains %d extra product scripts (budget cap is %d)", count, maxProductScripts),
		})
	}
}

func shouldIgnorePayloadPath(rel string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if rel == prefix || strings.HasPrefix(rel, prefix+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func auditPayloadEntry(cleanRoot, path string, d fs.DirEntry, opts AuditOptions, report *AuditReport) error {
	rel, err := filepath.Rel(cleanRoot, path)
	if err != nil {
		rel = path
	}

	if shouldIgnorePayloadPath(rel, opts.IgnorePrefixes) {
		if d.IsDir() {
			return filepath.SkipDir
		}
		return nil
	}
	if d.IsDir() {
		return nil
	}

	report.ScannedFiles++

	// Disallow compiled test binaries
	if strings.HasSuffix(d.Name(), ".test") {
		report.Violations = append(report.Violations, Violation{
			Rule:     "TRACKED_TEST_BINARY",
			Path:     rel,
			Evidence: "compiled test binary detected",
		})
		return nil
	}

	// Skip binary files and vendor
	data, err := fileutil.ReadFile(path)
	if err != nil {
		logging.LogSwallowedError(err)
		return nil
	}
	if isBinary(data) {
		return nil
	}

	scanPayloadContent(rel, data, opts, report)
	return nil
}

func scanPayloadContent(rel string, data []byte, opts AuditOptions, report *AuditReport) {
	lines := strings.Split(string(data), "\n")
	for idx, line := range lines {
		lineNum := idx + 1

		// Secret detections
		if opts.CheckSecrets {
			for _, def := range secretpatterns.Definitions {
				if def.Regex.MatchString(line) {
					report.Violations = append(report.Violations, Violation{
						Rule:     def.Rule,
						Path:     rel,
						Line:     lineNum,
						Evidence: def.Description,
					})
				}
			}
		}

		// Studio ID leaks (long-form kernel ids)
		if opts.CheckStudioIDs && studioIDRegex.MatchString(line) {
			report.Violations = append(report.Violations, Violation{
				Rule:     "LONG_STUDIO_ID_LEAK",
				Path:     rel,
				Line:     lineNum,
				Evidence: "long studio kernel-ID in product source",
			})
		}
	}
}

// VerifyLicenseIntegrity asserts that LICENSE exists, is non-empty, and matches recognized open-source requirements.
func VerifyLicenseIntegrity(root string) error {
	if err := strutil.ErrorOnBlank(root, "project root cannot be blank"); err != nil {
		return err
	}
	cleanRoot := filepath.Clean(root)
	licPath := filepath.Join(cleanRoot, "LICENSE")
	data, err := fileutil.ReadFile(licPath)
	if err != nil {
		return fmt.Errorf("read LICENSE: %w", err)
	}

	if len(bytes.TrimSpace(data)) == 0 {
		return errors.New("LICENSE file is empty")
	}

	// Must contain standard open source copyright or terms
	content := string(data)
	if !strings.Contains(content, "Apache License") && !strings.Contains(content, "MIT License") {
		return errors.New("LICENSE does not declare Apache or MIT license")
	}

	noticePath := filepath.Join(cleanRoot, "NOTICE")
	if nData, err := fileutil.ReadFile(noticePath); err == nil {
		if len(bytes.TrimSpace(nData)) == 0 {
			return errors.New("NOTICE file exists but is empty")
		}
	}

	return nil
}

// VulnAuditResult represents the summary of a static vulnerability scan.
type VulnAuditResult struct {
	VulnerabilitiesCount int           `json:"vulnerabilities_count"`
	Executed             bool          `json:"executed"`
	Duration             time.Duration `json:"duration"`
	Output               string        `json:"output"`
}

// AuditStaticVulnerabilities invokes govulncheck if available on system, ensuring 0 symbol-level CVEs.
func AuditStaticVulnerabilities(ctx context.Context, projectRoot, targetPkg string) (*VulnAuditResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := strutil.ErrorOnBlank(projectRoot, "project root cannot be blank"); err != nil {
		return nil, err
	}
	if err := strutil.ErrorOnBlank(targetPkg, "target package cannot be blank"); err != nil {
		return nil, err
	}
	trimmedPkg := strings.TrimSpace(targetPkg)
	if strings.HasPrefix(trimmedPkg, "-") {
		return nil, fmt.Errorf("invalid target package %q: leading dash is not allowed", trimmedPkg)
	}

	var binPath string
	candidates := []string{
		"govulncheck",
		filepath.Join(os.Getenv("HOME"), "go", "bin", "govulncheck"),
	}

	for _, cand := range candidates {
		if p, err := exec.LookPath(cand); err == nil {
			binPath = p
			break
		}
		if _, err := fileutil.Stat(cand); err == nil {
			binPath = cand
			break
		}
	}

	if binPath == "" {
		return &VulnAuditResult{
			Executed: false,
			Output:   "govulncheck binary not found on PATH or ~/go/bin",
		}, nil
	}

	start := time.Now()
	cmd := execwrap.CommandContext(ctx, binPath, "--", trimmedPkg)
	cmd.Dir = projectRoot

	stdout, stderr, runErr := execwrap.RunWithBuffers(cmd)
	duration := time.Since(start)
	combined := stdout + "\n" + stderr

	res := &VulnAuditResult{
		Executed: true,
		Duration: duration,
		Output:   combined,
	}

	if runErr != nil {
		return res, fmt.Errorf("govulncheck failed: %w (output: %s)", runErr, combined)
	}

	if count := parseAffectedVulnerabilities(combined); count > 0 {
		res.VulnerabilitiesCount = count
		return res, fmt.Errorf("affected by %d vulnerabilities", count)
	}

	return res, nil
}

func parseAffectedVulnerabilities(output string) int {
	m := vulnCountRegex.FindStringSubmatch(output)
	if len(m) < 2 {
		return 0
	}
	count, err := strconv.Atoi(m[1])
	if err != nil {
		return 0
	}
	return count
}

// g11AllowlistedScript reports whether rel (path under scripts/) is a living
// community SKU script, matching police-community-tree.sh MUST_NOT extras.
func g11AllowlistedScript(rel string) bool {
	base := filepath.Base(rel)
	switch base {
	case "check-public-release-payload.sh",
		"install-public-push-guard.sh",
		"package-community.sh",
		"install.sh",
		"generate-openvex.sh",
		"build-bootstrap-archive.sh":
		return true
	}
	n := filepath.ToSlash(rel)
	for _, prefix := range []string{
		"open-core/",
		"starter_kernel_graph/",
		"onboarding_roadmap/",
		"default_agent_skills/",
		"default_policies/",
		"demos/",
	} {
		if strings.HasPrefix(n, prefix) {
			return true
		}
	}
	return false
}

func isBinary(data []byte) bool {
	if len(data) > 1024 {
		data = data[:1024]
	}
	return bytes.IndexByte(data, 0) != -1
}
