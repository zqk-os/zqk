package doctor

import (
	"context"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

const (
	// StatusPass indicates a healthy diagnostic check.
	StatusPass = "pass"
	// StatusWarn indicates a non-fatal warning condition.
	StatusWarn = "warn"
	// StatusFail indicates a failing diagnostic check.
	StatusFail = "fail"
	// StatusUnknown indicates a check that could not be inspected in the current environment.
	StatusUnknown = "unknown"

	// CheckDaemons identifies the overseer and daemon binary freshness check.
	CheckDaemons = "daemons"
	// CheckMCP identifies the project-local MCP configuration check.
	CheckMCP = "mcp"
	// CheckSkills identifies the workspace skill seal verification check.
	CheckSkills = "skills"
	// CheckAlignment identifies the ambient alignment cache check.
	CheckAlignment = "alignment"
	// CheckHygiene identifies lock/temp hygiene and in-project auditor key checks.
	CheckHygiene = "hygiene"
	// CheckDisk identifies the workspace disk-space check.
	CheckDisk = "disk"
	// CheckBroker identifies the local privileged broker diagnostic check.
	CheckBroker = "broker"
	// CheckFeed identifies the agent feed log and bridge DLQ check.
	CheckFeed = "feed"
	// CheckDocs identifies the shipped documentation seal verification check.
	CheckDocs = "docs"

	// OverseerIPCTimeout bounds overseer IPC status queries.
	OverseerIPCTimeout = 2 * time.Second
	// MCPProbeTimeout bounds MCP doctor checks.
	MCPProbeTimeout = 5 * time.Second
	// AlignmentMaxAge bounds accepted alignment cache staleness.
	AlignmentMaxAge = 30 * time.Minute
	// AlignmentMinScore is the minimum passing alignment score percentage.
	AlignmentMinScore = 90.0
)

// Check captures the diagnostic result for a single pre-flight dimension.
type Check struct {
	Name        string `json:"name" yaml:"name"`
	Status      string `json:"status" yaml:"status"`
	Detail      string `json:"detail" yaml:"detail"`
	Remediation string `json:"remediation,omitempty" yaml:"remediation,omitempty"`
}

// Report is the structured output of system doctor.
type Report struct {
	ProjectRoot   string   `json:"project_root" yaml:"project_root"`
	OverallStatus string   `json:"overall_status" yaml:"overall_status"`
	Passed        int      `json:"passed" yaml:"passed"`
	Warned        int      `json:"warned" yaml:"warned"`
	Failed        int      `json:"failed" yaml:"failed"`
	Unknown       int      `json:"unknown,omitempty" yaml:"unknown,omitempty"`
	Checks        []Check  `json:"checks" yaml:"checks"`
	Remediations  []string `json:"remediations,omitempty" yaml:"remediations,omitempty"`
}

// BrokerProbeResult decouples broker doctor inspection from cmd/zqk/broker.
type BrokerProbeResult struct {
	SocketExists bool
	GrantsDetail string
	Failures     []string
	Warnings     []string
}

// CheckFunc runs a single diagnostic check against projectRoot.
type CheckFunc func(ctx context.Context, projectRoot string) Check

// RemediationFunc applies a single project-local remediation and returns a summary.
type RemediationFunc func(ctx context.Context, projectRoot string) (string, error)

// BrokerProbeFunc runs the broker diagnostic probe injected by the CLI adapter.
type BrokerProbeFunc func(ctx context.Context, projectRoot string) BrokerProbeResult

// Deps holds injectable checks, probes, and remediations for system doctor.
type Deps struct {
	CheckDaemons       CheckFunc
	CheckMCP           CheckFunc
	CheckSkills        CheckFunc
	CheckAlignment     CheckFunc
	CheckHygiene       CheckFunc
	CheckDisk          CheckFunc
	CheckBroker        CheckFunc
	CheckFeed          CheckFunc
	CheckDocs          CheckFunc
	ProbeBroker        BrokerProbeFunc
	RemediateHygiene   RemediationFunc
	RemediateAlignment RemediationFunc
	RemediateDaemons   RemediationFunc
	RemediateDocs      RemediationFunc
	MigrateAuditorKey  RemediationFunc
}

// RunOptions configures a doctor diagnostic run.
type RunOptions struct {
	ProjectRoot       string
	RawChecks         []string
	Strict            bool
	Fix               bool
	MigrateAuditorKey bool
}

// RunResult returns the evaluated report and any remediation errors collected during --fix.
type RunResult struct {
	Report            *Report
	RemediationErrors []string
}

// DefaultDeps returns the standard project-local doctor dependencies.
// ProbeBroker is intentionally nil so cmd/zqk/system injects cmd/zqk/broker without upward imports.
func DefaultDeps() Deps {
	return Deps{
		CheckDaemons:       CheckDaemonsFunc,
		CheckMCP:           CheckMCPFunc,
		CheckSkills:        CheckSkillsFunc,
		CheckAlignment:     CheckAlignmentFunc,
		CheckHygiene:       CheckHygieneFunc,
		CheckDisk:          CheckDiskFunc,
		CheckBroker:        nil,
		CheckFeed:          CheckFeedFunc,
		CheckDocs:          CheckDocsFunc,
		RemediateHygiene:   RemediateHygieneFunc,
		RemediateAlignment: RemediateAlignmentFunc,
		RemediateDaemons:   RemediateDaemonsFunc,
		RemediateDocs:      RemediateDocsFunc,
		MigrateAuditorKey:  RemediateMigrateAuditorKeyFunc,
	}
}

// ResolveDeps fills unset dependency callbacks with defaults.
func ResolveDeps(deps Deps) Deps {
	defaults := DefaultDeps()
	if deps.CheckDaemons == nil {
		deps.CheckDaemons = defaults.CheckDaemons
	}
	if deps.CheckMCP == nil {
		deps.CheckMCP = defaults.CheckMCP
	}
	if deps.CheckSkills == nil {
		deps.CheckSkills = defaults.CheckSkills
	}
	if deps.CheckAlignment == nil {
		deps.CheckAlignment = defaults.CheckAlignment
	}
	if deps.CheckHygiene == nil {
		deps.CheckHygiene = defaults.CheckHygiene
	}
	if deps.CheckDisk == nil {
		deps.CheckDisk = defaults.CheckDisk
	}
	if deps.CheckBroker == nil {
		probe := deps.ProbeBroker
		deps.CheckBroker = func(ctx context.Context, projectRoot string) Check {
			return CheckBrokerWithProbe(ctx, projectRoot, probe)
		}
	}
	if deps.CheckFeed == nil {
		deps.CheckFeed = defaults.CheckFeed
	}
	if deps.CheckDocs == nil {
		deps.CheckDocs = defaults.CheckDocs
	}
	resolveRemediationDeps(&deps, defaults)
	return deps
}

func resolveRemediationDeps(deps *Deps, defaults Deps) {
	if deps.RemediateHygiene == nil {
		deps.RemediateHygiene = defaults.RemediateHygiene
	}
	if deps.RemediateAlignment == nil {
		deps.RemediateAlignment = defaults.RemediateAlignment
	}
	if deps.RemediateDaemons == nil {
		deps.RemediateDaemons = defaults.RemediateDaemons
	}
	if deps.RemediateDocs == nil {
		deps.RemediateDocs = defaults.RemediateDocs
	}
	if deps.MigrateAuditorKey == nil {
		deps.MigrateAuditorKey = defaults.MigrateAuditorKey
	}
}

// CanonicalChecks returns all supported doctor check names in deterministic display order.
func CanonicalChecks() []string {
	return []string{
		CheckDaemons,
		CheckMCP,
		CheckSkills,
		CheckAlignment,
		CheckHygiene,
		CheckDisk,
		CheckBroker,
		CheckFeed,
		CheckDocs,
	}
}

// ParseChecks parses comma-separated check filters and preserves canonical ordering.
func ParseChecks(rawValues []string) ([]string, error) {
	canonical := CanonicalChecks()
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
			if name == "" {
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
