package keystore

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/authcred"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

const (
	// AuditStatusPass indicates a posture check succeeded with no issues.
	AuditStatusPass = "pass"
	// AuditStatusWarn indicates a non-critical hygiene or rotation warning.
	AuditStatusWarn = "warn"
	// AuditStatusFail indicates a security boundary violation or expired key.
	AuditStatusFail = "fail"

	// AuditCheckAuditorKeyPlacement checks whether auditor.priv resides inside the project root.
	AuditCheckAuditorKeyPlacement = "auditor_key_placement"
	// AuditCheckAuditorKeyPermissions checks Unix permissions (0600) on auditor.priv files.
	AuditCheckAuditorKeyPermissions = "auditor_key_permissions"
	// AuditCheckSeatingCredentialPermissions checks Unix permissions (0600) on seating credential files.
	AuditCheckSeatingCredentialPermissions = "seating_credential_permissions"
	// AuditCheckKeystoreEntryExpiry checks active keystore entries for expiry and rotation age.
	AuditCheckKeystoreEntryExpiry = "keystore_entry_expiry"

	// DefaultAuditMaxAge is the default rotation age threshold (90 days / 2160h).
	DefaultAuditMaxAge = 90 * 24 * time.Hour
	// DefaultAuditMaxAgeRaw is the default CLI flag representation for --max-age.
	DefaultAuditMaxAgeRaw = "90d"

	auditGroupOtherMask os.FileMode = 0o077
	auditMaxAgeDaysMax  int64       = 36500
	auditHoursPerDay                = 24
	auditWindowsGOOS                = "windows"

	flagAuditMaxAge = "max-age"
	flagAuditStrict = "strict"
)

// NewAuditCmd creates the `zqk keystore audit` subcommand for read-only security posture inspection.
func NewAuditCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"Audit keystore security posture, file permissions, and key rotation age",
		"Performs a deterministic, read-only security posture audit across:",
		"  - auditor.priv placement (warns if stored inside the project root)",
		"  - Unix 0600 permissions on auditor.priv and .zqk/seating/credentials/* files",
		"  - Active keystore entry expiry and rotation age against --max-age",
		"",
		"Findings never expose raw credential values, hashes, salts, or private key bytes.",
		"Exits non-zero on any failure finding (or any warning finding when --strict is set).",
	).
		AddExample("Run a standard keystore posture audit", "%s keystore audit").
		AddExample("Audit in JSON format with a 30-day rotation threshold", "%s keystore audit --max-age 30d --format json").
		AddExample("Enforce strict mode (fail on warnings) for CI gates", "%s keystore audit --strict --format yaml")

	auditCmd := &cobra.Command{
		Use:  "audit",
		Args: cobra.NoArgs,
		RunE: runAudit,
	}

	helpBuilder.ApplyToCommand(auditCmd)
	cli.AddCommonFlags(auditCmd)
	auditCmd.Flags().String(flagAuditMaxAge, DefaultAuditMaxAgeRaw, "Maximum rotation age for active keystore entries before warning (e.g. 90d, 2160h)")
	auditCmd.Flags().Bool(flagAuditStrict, false, "Fail (exit non-zero) on warning findings in addition to failures")

	return auditCmd
}

func runAudit(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		var flags clipkg.FlagBag
		maxAgeRaw := flags.String(cmd, flagAuditMaxAge)
		strict := flags.Bool(cmd, flagAuditStrict)
		if err := flags.Err(); err != nil {
			return err
		}

		var entries []map[string]any
		if sp := proc.Storage(); sp != nil {
			result, err := sp.List(proc.OperationContext(), proc.SecurityContext(), proc.StorageContext(), storage.ListFilter{
				Kind: objects.KindKeystoreEntry,
			})
			if err != nil {
				proc.Logger().LogError("Failed to list keystore entries for audit", err)
				return errfmt.Newf("failed to list keystore entries").Wrap(err)
			}
			entries = result.Objects
		}

		report, err := EvaluateKeystorePosture(AuditOptions{
			ProjectRoot: proc.ProjectRoot(),
			MaxAgeRaw:   maxAgeRaw,
			Strict:      strict,
			Entries:     entries,
		})
		if err != nil {
			return err
		}

		var writeErr error
		switch proc.Format() {
		case cli.FormatJSON, cli.FormatJSONL, cli.FormatYAML:
			writeErr = cli.FormatOutput(cmd, report)
		default:
			writeErr = cli.WriteOutput(cmd, formatAuditTable(report))
		}
		if writeErr != nil {
			return writeErr
		}

		if report.ShouldFail() {
			return errfmt.Newf("keystore security posture audit failed (%d fail, %d warn, strict=%t)",
				report.Summary.Fail, report.Summary.Warn, report.Strict)
		}
		return nil
	})(cmd, args)
}

// AuditFinding describes the outcome of a single keystore security posture check.
// Findings never include raw credential values, hashes, or private key bytes.
type AuditFinding struct {
	Check       string `json:"check" yaml:"check"`
	Status      string `json:"status" yaml:"status"`
	Target      string `json:"target,omitempty" yaml:"target,omitempty"`
	Message     string `json:"message" yaml:"message"`
	Remediation string `json:"remediation,omitempty" yaml:"remediation,omitempty"`
}

// AuditSummary aggregates finding counts by severity status.
type AuditSummary struct {
	Pass int `json:"pass" yaml:"pass"`
	Warn int `json:"warn" yaml:"warn"`
	Fail int `json:"fail" yaml:"fail"`
}

// AuditReport is the structured result of a keystore security posture audit.
type AuditReport struct {
	Status      string         `json:"status" yaml:"status"`
	Strict      bool           `json:"strict" yaml:"strict"`
	MaxAge      string         `json:"max_age" yaml:"max_age"`
	ProjectRoot string         `json:"project_root" yaml:"project_root"`
	EvaluatedAt string         `json:"evaluated_at" yaml:"evaluated_at"`
	Summary     AuditSummary   `json:"summary" yaml:"summary"`
	Findings    []AuditFinding `json:"findings" yaml:"findings"`
}

// ShouldFail reports whether the audit outcome should exit non-zero.
func (r AuditReport) ShouldFail() bool {
	if r.Summary.Fail > 0 {
		return true
	}
	return r.Strict && r.Summary.Warn > 0
}

// AuditOptions configures a read-only keystore security posture evaluation.
type AuditOptions struct {
	ProjectRoot string
	MaxAge      time.Duration
	MaxAgeRaw   string
	Strict      bool
	Now         time.Time
	Entries     []map[string]any
}

// parseAuditMaxAge parses a positive rotation age duration supporting either
// standard Go duration syntax (e.g. "2160h", "30m") or day suffix (e.g. "90d").
func parseAuditMaxAge(raw string) (time.Duration, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, fmt.Errorf("invalid --max-age: value must be a positive duration (e.g. 90d, 2160h)")
	}
	if strings.HasSuffix(trimmed, "d") && !strings.ContainsAny(trimmed, "hmsµun") {
		numStr := strings.TrimSuffix(trimmed, "d")
		days, err := strconv.ParseInt(numStr, 10, 64)
		if err != nil || days <= 0 || days > auditMaxAgeDaysMax {
			return 0, fmt.Errorf("invalid --max-age %q: days must be a positive integer up to %d", raw, auditMaxAgeDaysMax)
		}
		return time.Duration(days) * auditHoursPerDay * time.Hour, nil
	}
	dur, err := time.ParseDuration(trimmed)
	if err != nil {
		return 0, fmt.Errorf("invalid --max-age %q: %w", raw, err)
	}
	if dur <= 0 {
		return 0, fmt.Errorf("invalid --max-age %q: duration must be positive", raw)
	}
	return dur, nil
}

// EvaluateKeystorePosture performs a deterministic, read-only security posture audit
// across auditor.priv placement, private key & seating credential file modes, and
// active keystore entry expiry/rotation age.
func EvaluateKeystorePosture(opts AuditOptions) (AuditReport, error) {
	projectRoot := strings.TrimSpace(opts.ProjectRoot)
	if projectRoot == "" {
		return AuditReport{}, fmt.Errorf("project root is required for keystore audit")
	}

	maxAge, maxAgeLabel, err := resolveAuditMaxAge(opts)
	if err != nil {
		return AuditReport{}, err
	}

	now := opts.Now.UTC()
	if opts.Now.IsZero() {
		now = time.Now().UTC()
	}

	findings := make([]AuditFinding, 0, 8)
	findings = append(findings, checkAuditorKeyPlacement(projectRoot))
	findings = append(findings, checkAuditorKeyPermissions(projectRoot)...)
	findings = append(findings, checkSeatingCredentialPermissions(projectRoot)...)
	findings = append(findings, checkKeystoreEntryExpiry(opts.Entries, now, maxAge)...)

	summary := summarizeAuditFindings(findings)
	return AuditReport{
		Status:      overallAuditStatus(summary),
		Strict:      opts.Strict,
		MaxAge:      maxAgeLabel,
		ProjectRoot: projectRoot,
		EvaluatedAt: now.Format(time.RFC3339),
		Summary:     summary,
		Findings:    findings,
	}, nil
}

func resolveAuditMaxAge(opts AuditOptions) (time.Duration, string, error) {
	if opts.MaxAgeRaw != "" {
		parsed, err := parseAuditMaxAge(opts.MaxAgeRaw)
		if err != nil {
			return 0, "", err
		}
		return parsed, strings.TrimSpace(opts.MaxAgeRaw), nil
	}
	if opts.MaxAge < 0 {
		return 0, "", fmt.Errorf("invalid --max-age: duration must be positive")
	}
	if opts.MaxAge == 0 {
		return DefaultAuditMaxAge, DefaultAuditMaxAgeRaw, nil
	}
	return opts.MaxAge, opts.MaxAge.String(), nil
}

func summarizeAuditFindings(findings []AuditFinding) AuditSummary {
	var summary AuditSummary
	for _, f := range findings {
		switch f.Status {
		case AuditStatusFail:
			summary.Fail++
		case AuditStatusWarn:
			summary.Warn++
		default:
			summary.Pass++
		}
	}
	return summary
}

func overallAuditStatus(summary AuditSummary) string {
	if summary.Fail > 0 {
		return AuditStatusFail
	}
	if summary.Warn > 0 {
		return AuditStatusWarn
	}
	return AuditStatusPass
}

func checkAuditorKeyPlacement(projectRoot string) AuditFinding {
	localPath := qa.DefaultAuditorPrivKeyPath(projectRoot)
	if localPath != "" && fileutil.IsRegularFile(localPath) {
		return AuditFinding{
			Check:       AuditCheckAuditorKeyPlacement,
			Status:      AuditStatusWarn,
			Target:      localPath,
			Message:     "auditor.priv is stored inside the project root; migrate outside the repository",
			Remediation: paths.CLIUsage("keystore", "migrate-auditor"),
		}
	}

	resolvedPath := qa.ResolveAuditorPrivKeyPath(projectRoot)
	if resolvedPath != "" && fileutil.IsRegularFile(resolvedPath) {
		return AuditFinding{
			Check:   AuditCheckAuditorKeyPlacement,
			Status:  AuditStatusPass,
			Target:  resolvedPath,
			Message: "auditor.priv is stored outside the project root",
		}
	}

	return AuditFinding{
		Check:   AuditCheckAuditorKeyPlacement,
		Status:  AuditStatusPass,
		Message: "no in-repo auditor.priv present",
	}
}

func collectPresentAuditorKeyPaths(projectRoot string) []string {
	seen := make(map[string]struct{})
	var present []string

	addIfPresent := func(p string) {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			return
		}
		clean := filepath.Clean(trimmed)
		if _, dup := seen[clean]; dup {
			return
		}
		if fileutil.IsRegularFile(clean) {
			seen[clean] = struct{}{}
			present = append(present, clean)
		}
	}

	addIfPresent(qa.DefaultAuditorPrivKeyPath(projectRoot))
	addIfPresent(qa.ResolveAuditorPrivKeyPath(projectRoot))
	if extPath, err := qa.DefaultExternalAuditorPrivKeyPath(); err == nil {
		addIfPresent(extPath)
	}
	sort.Strings(present)
	return present
}

func checkAuditorKeyPermissions(projectRoot string) []AuditFinding {
	keyPaths := collectPresentAuditorKeyPaths(projectRoot)
	if len(keyPaths) == 0 {
		return []AuditFinding{{
			Check:   AuditCheckAuditorKeyPermissions,
			Status:  AuditStatusPass,
			Message: "no auditor.priv file present on disk",
		}}
	}

	findings := make([]AuditFinding, 0, len(keyPaths))
	for _, keyPath := range keyPaths {
		findings = append(findings, auditFileMode0600(AuditCheckAuditorKeyPermissions, keyPath, "auditor private key"))
	}
	return findings
}

func checkSeatingCredentialPermissions(projectRoot string) []AuditFinding {
	credDir := filepath.Join(projectRoot, paths.ProjectDataDir, authcred.SeatingCredentialsDir)
	entries, err := fileutil.ReadDir(credDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []AuditFinding{{
				Check:   AuditCheckSeatingCredentialPermissions,
				Status:  AuditStatusPass,
				Target:  credDir,
				Message: "seating credentials directory not present",
			}}
		}
		return []AuditFinding{{
			Check:       AuditCheckSeatingCredentialPermissions,
			Status:      AuditStatusFail,
			Target:      credDir,
			Message:     fmt.Sprintf("unable to read seating credentials directory: %v", err),
			Remediation: fmt.Sprintf("chmod 0700 %s", credDir),
		}}
	}

	var failures []AuditFinding
	checked := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		checked++
		fullPath := filepath.Join(credDir, entry.Name())
		f := auditFileMode0600(AuditCheckSeatingCredentialPermissions, fullPath, "seating credential file")
		if f.Status != AuditStatusPass {
			failures = append(failures, f)
		}
	}

	if len(failures) > 0 {
		return failures
	}
	return []AuditFinding{{
		Check:   AuditCheckSeatingCredentialPermissions,
		Status:  AuditStatusPass,
		Target:  credDir,
		Message: fmt.Sprintf("all %d seating credential file(s) enforce 0600 permissions", checked),
	}}
}

func auditFileMode0600(checkName, filePath, label string) AuditFinding {
	info, err := fileutil.Stat(filePath)
	if err != nil {
		return AuditFinding{
			Check:       checkName,
			Status:      AuditStatusFail,
			Target:      filePath,
			Message:     fmt.Sprintf("failed to stat %s: %v", label, err),
			Remediation: fmt.Sprintf("chmod 0600 %s", filePath),
		}
	}
	if runtime.GOOS == auditWindowsGOOS {
		return AuditFinding{
			Check:   checkName,
			Status:  AuditStatusPass,
			Target:  filePath,
			Message: fmt.Sprintf("%s permission check skipped on windows", label),
		}
	}
	perm := info.Mode().Perm()
	if perm&auditGroupOtherMask != 0 {
		return AuditFinding{
			Check:       checkName,
			Status:      AuditStatusFail,
			Target:      filePath,
			Message:     fmt.Sprintf("%s has overly permissive mode %04o (must be 0600)", label, perm),
			Remediation: fmt.Sprintf("chmod 0600 %s", filePath),
		}
	}
	return AuditFinding{
		Check:   checkName,
		Status:  AuditStatusPass,
		Target:  filePath,
		Message: fmt.Sprintf("%s permissions verified (%04o)", label, perm),
	}
}

func checkKeystoreEntryExpiry(entries []map[string]any, now time.Time, maxAge time.Duration) []AuditFinding {
	sorted := sortEntriesByID(entries)
	var findings []AuditFinding
	activeCount := 0

	for _, obj := range sorted {
		if isRevokedEntry(obj) {
			continue
		}
		activeCount++
		entryFindings := auditSingleKeystoreEntry(obj, now, maxAge)
		findings = append(findings, entryFindings...)
	}

	if len(findings) > 0 {
		return findings
	}
	return []AuditFinding{{
		Check:   AuditCheckKeystoreEntryExpiry,
		Status:  AuditStatusPass,
		Message: fmt.Sprintf("all %d active keystore entry(s) are unexpired and within max-age", activeCount),
	}}
}

func auditSingleKeystoreEntry(obj map[string]any, now time.Time, maxAge time.Duration) []AuditFinding {
	id := stringField(obj, objects.FieldKeyID)
	var findings []AuditFinding

	if expRaw := stringField(obj, objects.FieldKeyExpiresAt); expRaw != "" {
		expTime, err := parseAuditTimestamp(expRaw)
		if err != nil {
			findings = append(findings, AuditFinding{
				Check:       AuditCheckKeystoreEntryExpiry,
				Status:      AuditStatusWarn,
				Target:      id,
				Message:     fmt.Sprintf("keystore entry has unparseable expires_at timestamp %q", expRaw),
				Remediation: paths.CLIUsage("keystore", "rotate", id, "--revoke"),
			})
		} else if !expTime.After(now) {
			findings = append(findings, AuditFinding{
				Check:       AuditCheckKeystoreEntryExpiry,
				Status:      AuditStatusFail,
				Target:      id,
				Message:     fmt.Sprintf("keystore entry expired at %s", expTime.UTC().Format(time.RFC3339)),
				Remediation: paths.CLIUsage("keystore", "rotate", id, "--revoke"),
			})
		}
	}

	ageRaw := stringField(obj, objects.FieldKeyUpdatedAt)
	if ageRaw == "" {
		ageRaw = stringField(obj, objects.FieldKeyCreatedAt)
	}
	if ageRaw != "" {
		refTime, err := parseAuditTimestamp(ageRaw)
		if err == nil && now.Sub(refTime) > maxAge {
			ageDays := int(now.Sub(refTime).Hours() / auditHoursPerDay)
			findings = append(findings, AuditFinding{
				Check:       AuditCheckKeystoreEntryExpiry,
				Status:      AuditStatusWarn,
				Target:      id,
				Message:     fmt.Sprintf("keystore entry age (%dd) exceeds rotation threshold (%s)", ageDays, maxAge),
				Remediation: paths.CLIUsage("keystore", "rotate", id, "--new-credential", "<new-secret>"),
			})
		}
	}
	return findings
}

func sortEntriesByID(entries []map[string]any) []map[string]any {
	sorted := make([]map[string]any, len(entries))
	copy(sorted, entries)
	sort.Slice(sorted, func(i, j int) bool {
		return stringField(sorted[i], objects.FieldKeyID) < stringField(sorted[j], objects.FieldKeyID)
	})
	return sorted
}

func isRevokedEntry(obj map[string]any) bool {
	if raw, ok := obj[objects.FieldKeyRevoked]; ok {
		if b, isBool := raw.(bool); isBool && b {
			return true
		}
	}
	return strings.EqualFold(stringField(obj, objects.FieldKeyStatus), "revoked")
}

func stringField(obj map[string]any, key string) string {
	raw, ok := obj[key]
	if !ok {
		return ""
	}
	s, ok := raw.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

func parseAuditTimestamp(raw string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC(), nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

// formatAuditTable renders a human-readable posture audit table without secret material.
func formatAuditTable(report AuditReport) []byte {
	var buf strings.Builder
	fmt.Fprintf(&buf, "Keystore Security Posture Audit (%s)\n", strings.ToUpper(report.Status))
	fmt.Fprintf(&buf, "Project Root: %s\n", report.ProjectRoot)
	fmt.Fprintf(&buf, "Max Age:      %s (strict=%t)\n", report.MaxAge, report.Strict)
	fmt.Fprintf(&buf, "Summary:      %d pass, %d warn, %d fail\n\n",
		report.Summary.Pass, report.Summary.Warn, report.Summary.Fail)

	for _, f := range report.Findings {
		fmt.Fprintf(&buf, "[%s] %s", strings.ToUpper(f.Status), f.Check)
		if f.Target != "" {
			fmt.Fprintf(&buf, " (%s)", f.Target)
		}
		fmt.Fprintf(&buf, ": %s\n", f.Message)
		if f.Remediation != "" {
			fmt.Fprintf(&buf, "  Remediation: %s\n", f.Remediation)
		}
	}
	return []byte(buf.String())
}
