package system

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	bldr_cli_cmd_v1 "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/nodesovereignty"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/resourcehygiene"
	pkgskill "github.com/zqk-os/zqk/pkg/skill"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/swarm"
	pkgsystem "github.com/zqk-os/zqk/pkg/system"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

const (
	doctorFlagCheck             = "check"
	doctorFlagStrict            = "strict"
	doctorFlagFix               = "fix"
	doctorFlagMigrateAuditorKey = "migrate-auditor-key"

	// DoctorStatusPass indicates a healthy diagnostic check.
	DoctorStatusPass = "pass"
	// DoctorStatusWarn indicates a non-fatal warning condition.
	DoctorStatusWarn = "warn"
	// DoctorStatusFail indicates a failing diagnostic check.
	DoctorStatusFail = "fail"
	// DoctorStatusUnknown indicates a check that could not be inspected in the current environment (e.g. OS sandbox).
	DoctorStatusUnknown = "unknown"

	doctorCheckDaemons   = "daemons"
	doctorCheckMCP       = "mcp"
	doctorCheckSkills    = "skills"
	doctorCheckAlignment = "alignment"
	doctorCheckHygiene   = "hygiene"
	doctorCheckDisk      = "disk"

	doctorOverseerIPCTimeout = 2 * time.Second
	doctorMCPProbeTimeout    = 5 * time.Second
	doctorAlignmentMaxAge    = 30 * time.Minute
	doctorAlignmentMinScore  = 90.0
)

// DoctorCheck captures the diagnostic result for a single pre-flight dimension.
type DoctorCheck struct {
	Name        string `json:"name" yaml:"name"`
	Status      string `json:"status" yaml:"status"`
	Detail      string `json:"detail" yaml:"detail"`
	Remediation string `json:"remediation,omitempty" yaml:"remediation,omitempty"`
}

// DoctorReport is the structured output of `system doctor`.
type DoctorReport struct {
	ProjectRoot   string        `json:"project_root" yaml:"project_root"`
	OverallStatus string        `json:"overall_status" yaml:"overall_status"`
	Passed        int           `json:"passed" yaml:"passed"`
	Warned        int           `json:"warned" yaml:"warned"`
	Failed        int           `json:"failed" yaml:"failed"`
	Unknown       int           `json:"unknown,omitempty" yaml:"unknown,omitempty"`
	Checks        []DoctorCheck `json:"checks" yaml:"checks"`
	Remediations  []string      `json:"remediations,omitempty" yaml:"remediations,omitempty"`
}

type doctorCheckFunc func(ctx context.Context, projectRoot string) DoctorCheck
type doctorRemediationFunc func(ctx context.Context, projectRoot string) (string, error)

type doctorDeps struct {
	checkDaemons       doctorCheckFunc
	checkMCP           doctorCheckFunc
	checkSkills        doctorCheckFunc
	checkAlignment     doctorCheckFunc
	checkHygiene       doctorCheckFunc
	checkDisk          doctorCheckFunc
	checkBroker        doctorCheckFunc
	checkFeed          doctorCheckFunc
	checkDocs          doctorCheckFunc
	remediateHygiene   doctorRemediationFunc
	remediateAlignment doctorRemediationFunc
	remediateDaemons   doctorRemediationFunc
	remediateDocs      doctorRemediationFunc
	migrateAuditorKey  doctorRemediationFunc
}

func defaultDoctorDeps() doctorDeps {
	return doctorDeps{
		checkDaemons:       checkDoctorDaemons,
		checkMCP:           checkDoctorMCP,
		checkSkills:        checkDoctorSkills,
		checkAlignment:     checkDoctorAlignment,
		checkHygiene:       checkDoctorHygiene,
		checkDisk:          checkDoctorDisk,
		checkBroker:        checkDoctorBroker,
		checkFeed:          checkDoctorFeed,
		checkDocs:          checkDoctorDocs,
		remediateHygiene:   remediateDoctorHygiene,
		remediateAlignment: remediateDoctorAlignment,
		remediateDaemons:   remediateDoctorDaemons,
		remediateDocs:      remediateDoctorDocs,
		migrateAuditorKey:  remediateDoctorMigrateAuditorKey,
	}
}

// NewDoctorCmd creates the unified read-only pre-flight diagnostics command.
func NewDoctorCmd() *cobra.Command {
	return configureStandaloneSystemCmd(bldr_cli_cmd_v1.NewSystemDoctorCommandBuilder(), runSystemDoctor)
}

func newDoctorCmdWithDeps(deps doctorDeps) *cobra.Command {
	return configureStandaloneSystemCmd(
		bldr_cli_cmd_v1.NewSystemDoctorCommandBuilder(),
		func(cmd *cobra.Command, args []string) error {
			return runSystemDoctorWithDeps(cmd, args, deps)
		},
	)
}

func runSystemDoctor(cmd *cobra.Command, args []string) error {
	return runSystemDoctorWithDeps(cmd, args, defaultDoctorDeps())
}

func runSystemDoctorWithDeps(cmd *cobra.Command, _ []string, deps doctorDeps) error {
	rawChecks, err := cmd.Flags().GetStringArray(doctorFlagCheck)
	if err != nil {
		return err
	}
	selectedChecks, err := parseDoctorChecks(rawChecks)
	if err != nil {
		return err
	}

	projectRoot, err := requireInitializedSystemProjectRoot(cmd)
	if err != nil {
		return err
	}

	strict, err := cmd.Flags().GetBool(doctorFlagStrict)
	if err != nil {
		return err
	}
	fix, err := cmd.Flags().GetBool(doctorFlagFix)
	if err != nil {
		return err
	}
	migrateAuditor, err := cli.CheckedBoolFlag(cmd, doctorFlagMigrateAuditorKey)
	if err != nil {
		return err
	}
	ctx := concurrency.ContextOrBackground(cmd.Context())

	resolvedDeps := resolveDoctorDeps(deps)
	var preRemediations []string
	var remediationErrors []string
	if migrateAuditor {
		summary, merr := resolvedDeps.migrateAuditorKey(ctx, projectRoot)
		if merr != nil {
			errMsg := fmt.Sprintf("hygiene: auditor key migration failed: %v", merr)
			preRemediations = append(preRemediations, errMsg)
			remediationErrors = append(remediationErrors, errMsg)
		} else if strings.TrimSpace(summary) != emptyValue {
			preRemediations = append(preRemediations, strings.TrimSpace(summary))
		}
	}

	report := evaluateDoctorReport(ctx, projectRoot, resolvedDeps, selectedChecks)

	if fix {
		var applied []string
		var fixErrs []string
		applied, fixErrs = applyDoctorRemediations(ctx, projectRoot, report, resolvedDeps)
		remediationErrors = append(remediationErrors, fixErrs...)
		if len(applied) > 0 {
			report = evaluateDoctorReport(ctx, projectRoot, resolvedDeps, selectedChecks)
			report.Remediations = append(preRemediations, applied...)
		} else if len(preRemediations) > 0 {
			report.Remediations = preRemediations
		}
	} else if len(preRemediations) > 0 {
		report.Remediations = preRemediations
	}

	format := cli.GetFormat(cmd)
	if format == cli.FormatJSON || format == cli.FormatYAML || format == cli.FormatJSONL {
		if err := cli.FormatOutput(cmd, report); err != nil {
			return err
		}
	} else {
		if err := cli.WriteOutput(cmd, []byte(formatDoctorReportTable(report))); err != nil {
			return err
		}
	}

	if len(remediationErrors) > 0 {
		return errfmt.Errorf("system doctor --fix encountered %d remediation error(s): %s", len(remediationErrors), strings.Join(remediationErrors, "; "))
	}
	if report.Failed > 0 {
		return errfmt.Errorf("system doctor failed (%d failed, %d warned)", report.Failed, report.Warned)
	}
	if strict && (report.Warned > 0 || report.Unknown > 0) {
		switch {
		case report.Warned > 0 && report.Unknown > 0:
			return errfmt.Errorf("system doctor strict mode failed (%d warning(s), %d unknown)", report.Warned, report.Unknown)
		case report.Unknown > 0:
			return errfmt.Errorf("system doctor strict mode failed (%d unknown check(s))", report.Unknown)
		default:
			return errfmt.Errorf("system doctor strict mode failed (%d warning(s))", report.Warned)
		}
	}
	return nil
}

func resolveDoctorDeps(deps doctorDeps) doctorDeps {
	defaults := defaultDoctorDeps()
	if deps.checkDaemons == nil {
		deps.checkDaemons = defaults.checkDaemons
	}
	if deps.checkMCP == nil {
		deps.checkMCP = defaults.checkMCP
	}
	if deps.checkSkills == nil {
		deps.checkSkills = defaults.checkSkills
	}
	if deps.checkAlignment == nil {
		deps.checkAlignment = defaults.checkAlignment
	}
	if deps.checkHygiene == nil {
		deps.checkHygiene = defaults.checkHygiene
	}
	if deps.checkDisk == nil {
		deps.checkDisk = defaults.checkDisk
	}
	if deps.checkBroker == nil {
		deps.checkBroker = defaults.checkBroker
	}
	if deps.checkFeed == nil {
		deps.checkFeed = defaults.checkFeed
	}
	if deps.checkDocs == nil {
		deps.checkDocs = defaults.checkDocs
	}
	if deps.remediateHygiene == nil {
		deps.remediateHygiene = defaults.remediateHygiene
	}
	if deps.remediateAlignment == nil {
		deps.remediateAlignment = defaults.remediateAlignment
	}
	if deps.remediateDaemons == nil {
		deps.remediateDaemons = defaults.remediateDaemons
	}
	if deps.remediateDocs == nil {
		deps.remediateDocs = defaults.remediateDocs
	}
	if deps.migrateAuditorKey == nil {
		deps.migrateAuditorKey = defaults.migrateAuditorKey
	}
	return deps
}

func canonicalDoctorChecks() []string {
	return []string{
		doctorCheckDaemons,
		doctorCheckMCP,
		doctorCheckSkills,
		doctorCheckAlignment,
		doctorCheckHygiene,
		doctorCheckDisk,
		doctorCheckBroker,
		doctorCheckFeed,
		doctorCheckDocs,
	}
}

func parseDoctorChecks(rawValues []string) ([]string, error) {
	canonical := canonicalDoctorChecks()
	if len(rawValues) == 0 {
		return canonical, nil
	}

	valid := make(map[string]struct{}, len(canonical))
	for _, name := range canonical {
		valid[name] = struct{}{}
	}

	selected := make(map[string]bool, len(canonical))
	unknownSeen := make(map[string]struct{})
	var unknown []string

	for _, raw := range rawValues {
		for _, part := range strings.Split(raw, ",") {
			name := strings.ToLower(strings.TrimSpace(part))
			if name == emptyValue {
				continue
			}
			if _, ok := valid[name]; !ok {
				if _, seen := unknownSeen[name]; !seen {
					unknownSeen[name] = struct{}{}
					unknown = append(unknown, name)
				}
				continue
			}
			selected[name] = true
		}
	}

	if len(unknown) > 0 {
		if len(unknown) == 1 {
			return nil, errfmt.Errorf("unknown doctor check %q; valid checks: %s", unknown[0], strings.Join(canonical, ", "))
		}
		return nil, errfmt.Errorf("unknown doctor checks: %s; valid checks: %s", strings.Join(unknown, ", "), strings.Join(canonical, ", "))
	}
	if len(selected) == 0 {
		return nil, errfmt.Errorf("no valid doctor checks specified; valid checks: %s", strings.Join(canonical, ", "))
	}

	ordered := make([]string, 0, len(selected))
	for _, name := range canonical {
		if selected[name] {
			ordered = append(ordered, name)
		}
	}
	return ordered, nil
}

func evaluateDoctorReport(ctx context.Context, projectRoot string, deps doctorDeps, selectedChecks []string) *DoctorReport {
	deps = resolveDoctorDeps(deps)
	if len(selectedChecks) == 0 {
		selectedChecks = canonicalDoctorChecks()
	}

	checkFns := map[string]doctorCheckFunc{
		doctorCheckDaemons:   deps.checkDaemons,
		doctorCheckMCP:       deps.checkMCP,
		doctorCheckSkills:    deps.checkSkills,
		doctorCheckAlignment: deps.checkAlignment,
		doctorCheckHygiene:   deps.checkHygiene,
		doctorCheckDisk:      deps.checkDisk,
		doctorCheckBroker:    deps.checkBroker,
		doctorCheckFeed:      deps.checkFeed,
		doctorCheckDocs:      deps.checkDocs,
	}

	checks := make([]DoctorCheck, 0, len(selectedChecks))
	for _, name := range selectedChecks {
		if fn, ok := checkFns[name]; ok {
			checks = append(checks, fn(ctx, projectRoot))
		}
	}

	report := &DoctorReport{
		ProjectRoot: projectRoot,
		Checks:      checks,
	}
	for _, chk := range checks {
		switch chk.Status {
		case DoctorStatusPass:
			report.Passed++
		case DoctorStatusWarn:
			report.Warned++
		case DoctorStatusFail:
			report.Failed++
		case DoctorStatusUnknown:
			report.Unknown++
		default:
			report.Failed++
		}
	}

	switch {
	case report.Failed > 0:
		report.OverallStatus = DoctorStatusFail
	case report.Unknown > 0:
		report.OverallStatus = DoctorStatusUnknown
	case report.Warned > 0:
		report.OverallStatus = DoctorStatusWarn
	default:
		report.OverallStatus = DoctorStatusPass
	}
	return report
}

func checkDoctorDaemons(ctx context.Context, projectRoot string) DoctorCheck {
	currentBin := overseer.CurrentBinaryFingerprint()
	probeCtx, cancel := context.WithTimeout(ctx, doctorOverseerIPCTimeout)
	probe := overseer.ProbeOverseerStatus(probeCtx, projectRoot, "")
	cancel()

	if probe.State == overseer.OverseerStateUnverifiable {
		return DoctorCheck{
			Name:   doctorCheckDaemons,
			Status: DoctorStatusUnknown,
			Detail: fmt.Sprintf("unknown: cannot inspect overseer from this environment (%s)", probe.InspectionReason),
		}
	}

	staleSeen := make(map[string]struct{})
	var staleNames []string
	recordStale := func(name string) {
		if _, exists := staleSeen[name]; !exists {
			staleSeen[name] = struct{}{}
			staleNames = append(staleNames, name)
		}
	}

	var notRunning []string
	runningCount := 0
	supervisedSeen := make(map[string]struct{})

	if probe.State == overseer.OverseerStateRunning {
		if probe.IPCError != "" {
			return DoctorCheck{
				Name:        doctorCheckDaemons,
				Status:      DoctorStatusWarn,
				Detail:      fmt.Sprintf("overseer IPC status query failed: %s", probe.IPCError),
				Remediation: paths.CLIUsage("daemon", "recycle"),
			}
		}
		for i := range probe.Daemons {
			overseer.EnrichDaemonStatus(projectRoot, &probe.Daemons[i], currentBin)
			d := probe.Daemons[i]
			supervisedSeen[d.Name] = struct{}{}
			if d.StaleBinary {
				recordStale(d.Name)
			}
			if d.DesiredState == overseer.DesiredStateEnabled {
				if d.ActualState == overseer.ActualStateRunning {
					runningCount++
				} else {
					notRunning = append(notRunning, d.Name)
				}
			}
		}
	}

	if activePIDs, err := singleton.ActiveDaemonPIDs(projectRoot); err == nil {
		collectUnsupervisedStaleDaemons(projectRoot, activePIDs, supervisedSeen, currentBin, recordStale)
	}

	sort.Strings(staleNames)
	sort.Strings(notRunning)
	return buildDaemonDoctorVerdict(probe, staleNames, notRunning, runningCount)
}

func collectUnsupervisedStaleDaemons(
	projectRoot string,
	activePIDs map[string]int,
	supervisedSeen map[string]struct{},
	currentBin overseer.BinaryFingerprint,
	recordStale func(string),
) {
	for name := range activePIDs {
		if _, ok := supervisedSeen[name]; ok {
			continue
		}
		st := overseer.DaemonStatus{
			Name:        name,
			ActualState: overseer.ActualStateStopped,
		}
		overseer.EnrichDaemonStatus(projectRoot, &st, currentBin)
		if st.StaleBinary {
			recordStale(name)
		}
	}
}

func buildDaemonDoctorVerdict(probe overseer.OverseerProbeResult, staleNames, notRunning []string, runningCount int) DoctorCheck {
	if len(staleNames) > 0 {
		return DoctorCheck{
			Name:        doctorCheckDaemons,
			Status:      DoctorStatusFail,
			Detail:      fmt.Sprintf("%d daemon(s) running on stale binary: %s", len(staleNames), strings.Join(staleNames, ", ")),
			Remediation: paths.CLIUsage("daemon", "recycle"),
		}
	}
	if probe.State != overseer.OverseerStateRunning {
		return DoctorCheck{
			Name:        doctorCheckDaemons,
			Status:      DoctorStatusWarn,
			Detail:      "overseer daemon is not running",
			Remediation: paths.CLIUsage("daemon", "recycle"),
		}
	}
	if len(notRunning) > 0 {
		return DoctorCheck{
			Name:        doctorCheckDaemons,
			Status:      DoctorStatusWarn,
			Detail:      fmt.Sprintf("%d enabled daemon(s) not running: %s", len(notRunning), strings.Join(notRunning, ", ")),
			Remediation: paths.CLIUsage("daemon", "recycle"),
		}
	}
	detail := fmt.Sprintf("overseer running; %d enabled daemon(s) healthy on current binary", runningCount)
	if probe.Source == "heartbeat_file" {
		detail = fmt.Sprintf("overseer running (verified via heartbeat file, pid=%d); %d enabled daemon(s) healthy on current binary", probe.OverseerPID, runningCount)
	}
	return DoctorCheck{
		Name:   doctorCheckDaemons,
		Status: DoctorStatusPass,
		Detail: detail,
	}
}

// systemDoctorMCPHost selects the project-local MCP configuration that system doctor
// should validate. The MCP doctor defaults to the host inferred from the calling
// process environment, so a Cursor session would otherwise require .cursor/mcp.json
// even when the project only has the portable .mcp.json accepted above.
// When the inferred host's configuration is absent, validate the project-local
// configuration that is present.
func systemDoctorMCPHost(projectRoot, mcpJSON, cursorMCP string) string {
	detected := nodesovereignty.DetectActiveHost(projectRoot)
	switch detected {
	case nodesovereignty.HostCursor:
		if fileutil.IsRegularFile(cursorMCP) {
			return nodesovereignty.HostCursor
		}
		if fileutil.IsRegularFile(mcpJSON) {
			return nodesovereignty.HostClaudeCode
		}
		return nodesovereignty.HostCursor
	case nodesovereignty.HostClaudeCode, nodesovereignty.HostAntigravity:
		if fileutil.IsRegularFile(mcpJSON) {
			return detected
		}
		if fileutil.IsRegularFile(cursorMCP) {
			return nodesovereignty.HostCursor
		}
		return detected
	default:
		if fileutil.IsRegularFile(mcpJSON) {
			return nodesovereignty.HostClaudeCode
		}
		if fileutil.IsRegularFile(cursorMCP) {
			return nodesovereignty.HostCursor
		}
		return ""
	}
}

func checkDoctorMCP(ctx context.Context, projectRoot string) DoctorCheck {
	mcpJSON := filepath.Join(projectRoot, ".mcp.json")
	cursorMCP := filepath.Join(projectRoot, ".cursor", "mcp.json")
	if !fileutil.IsRegularFile(mcpJSON) && !fileutil.IsRegularFile(cursorMCP) {
		return DoctorCheck{
			Name:        doctorCheckMCP,
			Status:      DoctorStatusWarn,
			Detail:      "project-local MCP config (.mcp.json) not found",
			Remediation: paths.CLIUsage("mcp", "doctor"),
		}
	}

	report, err := mcp.RunDoctor(ctx, mcp.DoctorOptions{
		ProjectRoot:  projectRoot,
		Host:         systemDoctorMCPHost(projectRoot, mcpJSON, cursorMCP),
		Probes:       0,
		ProbesSet:    true,
		ProbeTimeout: doctorMCPProbeTimeout,
	})
	if err != nil {
		return DoctorCheck{
			Name:        doctorCheckMCP,
			Status:      DoctorStatusFail,
			Detail:      fmt.Sprintf("MCP doctor failed: %v", err),
			Remediation: paths.CLIUsage("mcp", "doctor"),
		}
	}
	if !report.OK {
		var failedDetails []string
		for _, chk := range report.Checks {
			if chk.Status == DoctorStatusFail {
				failedDetails = append(failedDetails, fmt.Sprintf("%s: %s", chk.Name, chk.Detail))
			}
		}
		detail := "MCP configuration check reported failures"
		if len(failedDetails) > 0 {
			detail = strings.Join(failedDetails, "; ")
		}
		return DoctorCheck{
			Name:        doctorCheckMCP,
			Status:      DoctorStatusFail,
			Detail:      detail,
			Remediation: paths.CLIUsage("mcp", "doctor"),
		}
	}
	return DoctorCheck{
		Name:   doctorCheckMCP,
		Status: DoctorStatusPass,
		Detail: fmt.Sprintf("MCP static config valid (%s; config-only check, probes=0 — run `%s` for live stdio probes)", report.ConfigPath, paths.CLIUsage("mcp", "doctor")),
	}
}

func checkDoctorSkills(_ context.Context, projectRoot string) DoctorCheck {
	summary, err := pkgskill.VerifyWorkspaceSkillSeals(projectRoot)
	if err != nil {
		return DoctorCheck{
			Name:        doctorCheckSkills,
			Status:      DoctorStatusFail,
			Detail:      fmt.Sprintf("read skills directory failed: %v", err),
			Remediation: paths.CLIUsage("skill", "verify", "--all"),
		}
	}
	if !summary.DirFound {
		return DoctorCheck{
			Name:        doctorCheckSkills,
			Status:      DoctorStatusWarn,
			Detail:      fmt.Sprintf("skills directory %s not found", filepath.Join(paths.ProjectDataDir, paths.SkillsSubdir)),
			Remediation: paths.CLIUsage("skill", "verify", "--all"),
		}
	}
	if len(summary.SkillNames) == 0 {
		return DoctorCheck{
			Name:        doctorCheckSkills,
			Status:      DoctorStatusWarn,
			Detail:      fmt.Sprintf("no skill packs found under %s", filepath.Join(paths.ProjectDataDir, paths.SkillsSubdir)),
			Remediation: paths.CLIUsage("skill", "verify", "--all"),
		}
	}
	if len(summary.Failed) > 0 {
		return DoctorCheck{
			Name:        doctorCheckSkills,
			Status:      DoctorStatusFail,
			Detail:      fmt.Sprintf("%d of %d skill(s) failed seal verification: %s", len(summary.Failed), len(summary.SkillNames), strings.Join(summary.FailedNames, ", ")),
			Remediation: paths.CLIUsage("skill", "verify", "--all"),
		}
	}
	return DoctorCheck{
		Name:   doctorCheckSkills,
		Status: DoctorStatusPass,
		Detail: fmt.Sprintf("all %d workspace skill(s) verified", len(summary.SkillNames)),
	}
}

type doctorAlignCachePayload struct {
	AlignmentScore *float64 `json:"alignment_score"`
	ComputedAt     string   `json:"computed_at"`
	Alignment      *struct {
		AlignmentScore *float64 `json:"alignment_score"`
	} `json:"alignment"`
}

func alignCacheMeasuredAt(computedAt string, fallback time.Time) time.Time {
	if raw := strings.TrimSpace(computedAt); raw != emptyValue {
		if ts, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			return ts
		}
	}
	return fallback
}

func checkDoctorAlignment(_ context.Context, projectRoot string) DoctorCheck {
	cachePath := filepath.Join(projectRoot, paths.ProjectDataDir, pkgsystem.AlignLatestRelPath)
	info, err := fileutil.Stat(cachePath)
	if err != nil {
		return DoctorCheck{
			Name:        doctorCheckAlignment,
			Status:      DoctorStatusWarn,
			Detail:      "alignment cache (.zqk/state/ambient/align-latest.json) not found",
			Remediation: paths.CLIUsage("system", "align"),
		}
	}

	raw, err := fileutil.ReadFile(cachePath)
	if err != nil {
		return DoctorCheck{
			Name:        doctorCheckAlignment,
			Status:      DoctorStatusWarn,
			Detail:      fmt.Sprintf("failed to read alignment cache: %v", err),
			Remediation: paths.CLIUsage("system", "align"),
		}
	}

	var payload doctorAlignCachePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return DoctorCheck{
			Name:        doctorCheckAlignment,
			Status:      DoctorStatusWarn,
			Detail:      "alignment cache is malformed JSON",
			Remediation: paths.CLIUsage("system", "align"),
		}
	}

	var score float64
	switch {
	case payload.AlignmentScore != nil:
		score = *payload.AlignmentScore
	case payload.Alignment != nil && payload.Alignment.AlignmentScore != nil:
		score = *payload.Alignment.AlignmentScore
	default:
		return DoctorCheck{
			Name:        doctorCheckAlignment,
			Status:      DoctorStatusWarn,
			Detail:      "alignment cache missing alignment_score field",
			Remediation: paths.CLIUsage("system", "align"),
		}
	}

	measuredAt := alignCacheMeasuredAt(payload.ComputedAt, info.ModTime())
	age := time.Since(measuredAt)
	if age < 0 {
		age = 0
	}
	if age > doctorAlignmentMaxAge {
		return DoctorCheck{
			Name:        doctorCheckAlignment,
			Status:      DoctorStatusWarn,
			Detail:      fmt.Sprintf("alignment cache is stale (%s old; score %.1f%%)", age.Truncate(time.Minute), score),
			Remediation: paths.CLIUsage("system", "align"),
		}
	}
	if score < doctorAlignmentMinScore {
		return DoctorCheck{
			Name:        doctorCheckAlignment,
			Status:      DoctorStatusWarn,
			Detail:      fmt.Sprintf("alignment score %.1f%% is below %.0f%% threshold", score, doctorAlignmentMinScore),
			Remediation: paths.CLIUsage("system", "align"),
		}
	}
	return DoctorCheck{
		Name:   doctorCheckAlignment,
		Status: DoctorStatusPass,
		Detail: fmt.Sprintf("alignment score %.1f%% (fresh)", score),
	}
}

func checkDoctorHygiene(ctx context.Context, projectRoot string) DoctorCheck {
	telemetry, err := resourcehygiene.InspectIOResources(ctx, projectRoot)
	if err != nil {
		return DoctorCheck{
			Name:        doctorCheckHygiene,
			Status:      DoctorStatusWarn,
			Detail:      fmt.Sprintf("resource hygiene inspection failed: %v", err),
			Remediation: paths.CLIUsage("system", "resource-hygiene", "--dry-run"),
		}
	}
	var issues []string
	var remediations []string
	if telemetry.StaleLocksCount > 0 || telemetry.OrphanedTempCount > 0 {
		issues = append(issues, fmt.Sprintf("%d stale lock(s), %d orphaned temp file(s)", telemetry.StaleLocksCount, telemetry.OrphanedTempCount))
		remediations = append(remediations, paths.CLIUsage("system", "resource-hygiene"))
	}
	if isReadableInProjectAuditorPrivKey(projectRoot) {
		issues = append(issues, fmt.Sprintf("signing key %s exists inside project root and is readable by the current account", filepath.Join(paths.ProjectDataDir, "keystore", "auditor.priv")))
		remediations = append(remediations, fmt.Sprintf("run `%s` (or `%s`) to move auditor.priv outside the project directory (~/.config/zqk/auditor.priv) and keep only auditor.pub in .zqk/keystore/", paths.CLIUsage("keystore", "migrate-auditor"), paths.CLIUsage("system", "doctor", "--migrate-auditor-key")))
	}
	if len(issues) > 0 {
		return DoctorCheck{
			Name:        doctorCheckHygiene,
			Status:      DoctorStatusWarn,
			Detail:      strings.Join(issues, "; "),
			Remediation: strings.Join(remediations, "; "),
		}
	}
	return DoctorCheck{
		Name:   doctorCheckHygiene,
		Status: DoctorStatusPass,
		Detail: "no stale locks or orphaned temp files",
	}
}

func isReadableInProjectAuditorPrivKey(projectRoot string) bool {
	privPath := filepath.Join(projectRoot, paths.ProjectDataDir, "keystore", "auditor.priv")
	if !fileutil.IsRegularFile(privPath) {
		return false
	}
	f, err := fileutil.Open(privPath)
	if err != nil {
		return false
	}
	if cerr := f.Close(); cerr != nil {
		return false
	}
	return true
}

func checkDoctorDisk(_ context.Context, projectRoot string) DoctorCheck {
	report, err := pkgsystem.ProbeDiskSpace(projectRoot, pkgsystem.DefaultDiskSpaceThresholds())
	if err != nil {
		return DoctorCheck{
			Name:   doctorCheckDisk,
			Status: DoctorStatusWarn,
			Detail: fmt.Sprintf("unable to probe workspace disk space: %v", err),
		}
	}
	return mapDiskReportToDoctorCheck(report)
}

func mapDiskReportToDoctorCheck(report pkgsystem.DiskSpaceReport) DoctorCheck {
	status := DoctorStatusWarn
	switch report.Status {
	case pkgsystem.DiskStatusPass:
		status = DoctorStatusPass
	case pkgsystem.DiskStatusWarn:
		status = DoctorStatusWarn
	case pkgsystem.DiskStatusFail:
		status = DoctorStatusFail
	}
	return DoctorCheck{
		Name:        doctorCheckDisk,
		Status:      status,
		Detail:      report.Detail,
		Remediation: report.Remediation,
	}
}

func applyDoctorRemediations(ctx context.Context, projectRoot string, report *DoctorReport, deps doctorDeps) ([]string, []string) {
	deps = resolveDoctorDeps(deps)

	needsFix := make(map[string]bool, len(report.Checks))
	for _, chk := range report.Checks {
		if chk.Status == DoctorStatusWarn || chk.Status == DoctorStatusFail {
			needsFix[chk.Name] = true
		}
	}

	type remediationStep struct {
		name string
		fn   doctorRemediationFunc
	}
	// Strictly project-local remediations only; never mutate global user IDE configs or skill seals.
	steps := []remediationStep{
		{name: doctorCheckHygiene, fn: deps.remediateHygiene},
		{name: doctorCheckAlignment, fn: deps.remediateAlignment},
		{name: doctorCheckDaemons, fn: deps.remediateDaemons},
		{name: doctorCheckDocs, fn: deps.remediateDocs},
	}

	var applied []string
	var errs []string
	for _, step := range steps {
		if !needsFix[step.name] {
			continue
		}
		summary, err := step.fn(ctx, projectRoot)
		if err != nil {
			errMsg := fmt.Sprintf("%s: remediation failed: %v", step.name, err)
			applied = append(applied, errMsg)
			errs = append(errs, errMsg)
			continue
		}
		summary = strings.TrimSpace(summary)
		if summary == emptyValue {
			summary = fmt.Sprintf("%s: remediated", step.name)
		}
		applied = append(applied, summary)
	}
	return applied, errs
}

func remediateDoctorHygiene(_ context.Context, projectRoot string) (string, error) {
	opts := resourcehygiene.DefaultHygieneOptions()
	opts.ReapLocks = true
	opts.ReapTemp = true
	opts.ReapProcesses = false
	opts.EnforceRetention = false
	opts.ReapScorecards = false
	opts.ReapMetrics = false
	opts.DryRun = false

	res, err := resourcehygiene.ExecuteHygiene(projectRoot, opts)
	if err != nil {
		return emptyValue, err
	}
	if len(res.Errors) > 0 {
		return emptyValue, errfmt.Errorf("resource hygiene errors: %s", strings.Join(res.Errors, "; "))
	}
	return fmt.Sprintf("hygiene: reaped %d stale lock(s) and %d orphaned temp file(s)", res.LocksReaped, res.TempReaped), nil
}

func remediateDoctorMigrateAuditorKey(_ context.Context, projectRoot string) (string, error) {
	res, err := qa.MigrateAuditorPrivKey(qa.MigrateAuditorKeyOptions{
		ProjectRoot: projectRoot,
	})
	if err != nil {
		return emptyValue, err
	}
	return fmt.Sprintf("hygiene: %s (%s)", res.Status, res.Detail), nil
}

func remediateDoctorAlignment(ctx context.Context, projectRoot string) (string, error) {
	store, err := storage.GetFileObjectStorage(projectRoot)
	if err != nil {
		return emptyValue, errfmt.Newf("open storage for alignment refresh").Wrap(err)
	}
	pulse, err := swarm.RunAlignmentPulse(ctx, projectRoot, store, pkgctx.NewSystemSecurityContext(), false)
	if err != nil {
		return emptyValue, err
	}
	return fmt.Sprintf("alignment: refreshed alignment cache (score %.1f%%)", pulse.AlignmentScore), nil
}

func remediateDoctorDaemons(ctx context.Context, projectRoot string) (string, error) {
	res, err := overseer.RecycleProjectDaemons(ctx, overseer.RecycleOptions{
		ProjectRoot: projectRoot,
	})
	if err != nil {
		return emptyValue, err
	}
	return fmt.Sprintf("daemons: recycled project daemons (stopped %d, overseer_started=%t)", len(res.StoppedDaemons), res.OverseerStarted), nil
}

func formatDoctorReportTable(report *DoctorReport) string {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "System Doctor Diagnostics (%s)\n", strings.ToUpper(report.OverallStatus))
	buf.WriteString("=================================\n")

	tw := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "CHECK\tSTATUS\tDETAIL\tREMEDIATION"); err != nil {
		return buf.String()
	}
	for _, chk := range report.Checks {
		remediation := chk.Remediation
		if remediation == emptyValue {
			remediation = "-"
		}
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", chk.Name, strings.ToUpper(chk.Status), chk.Detail, remediation); err != nil {
			return buf.String()
		}
	}
	if err := tw.Flush(); err != nil {
		return buf.String()
	}

	if len(report.Remediations) > 0 {
		buf.WriteString("\nRemediations Applied:\n")
		for _, item := range report.Remediations {
			fmt.Fprintf(&buf, "  - %s\n", item)
		}
	}

	if report.Unknown > 0 {
		fmt.Fprintf(&buf, "\nSummary: %d passed, %d warned, %d failed, %d unknown\n", report.Passed, report.Warned, report.Failed, report.Unknown)
	} else {
		fmt.Fprintf(&buf, "\nSummary: %d passed, %d warned, %d failed\n", report.Passed, report.Warned, report.Failed)
	}
	return buf.String()
}
