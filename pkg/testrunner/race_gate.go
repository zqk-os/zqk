package testrunner

import (
	"bytes"
	"context"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/gotestparse"
)

const (
	defaultRaceGateTimeout = 2 * time.Minute
	asciiPrintableMin      = 0x20
	asciiDEL               = 0x7f
	goFlagPrefix           = "-"
	goFlagAssignSep        = "="
)

var disallowedGoTestFlags = map[string]struct{}{
	"exec":     {},
	"toolexec": {},
	"overlay":  {},
	"pkgdir":   {},
	"c":        {},
	"o":        {},
}

func containsControlChar(s string) bool {
	for _, r := range s {
		if r < asciiPrintableMin || r == asciiDEL {
			return true
		}
	}
	return false
}

func validateGoTestPackagePath(pkgPath string) error {
	if strings.TrimSpace(pkgPath) == "" {
		return errfmt.Errorf("package_path is required for race gate")
	}
	if containsControlChar(pkgPath) {
		return errfmt.Errorf("invalid package_path: contains control characters or NUL bytes")
	}
	if strings.HasPrefix(strings.TrimSpace(pkgPath), goFlagPrefix) {
		return errfmt.Errorf("invalid package_path %q: must not start with flag prefix %q", pkgPath, goFlagPrefix)
	}
	return nil
}

// validateExtraGoTestArgs fails closed on dangerous go test flags and control characters.
func validateExtraGoTestArgs(args []string) error {
	for _, arg := range args {
		if containsControlChar(arg) {
			return errfmt.Errorf("invalid go test argument: contains control characters or NUL bytes")
		}
		trimmed := strings.TrimSpace(arg)
		if !strings.HasPrefix(trimmed, goFlagPrefix) {
			continue
		}
		stripped := strings.TrimLeft(trimmed, goFlagPrefix)
		flagName, _, hasAssign := strings.Cut(stripped, goFlagAssignSep)
		if !hasAssign {
			flagName = stripped
		}
		flagName = strings.ToLower(flagName)
		if _, blocked := disallowedGoTestFlags[flagName]; blocked {
			return errfmt.Errorf("disallowed go test flag %q: code-execution and binary-output flags are forbidden", arg)
		}
	}
	return nil
}

// RaceGateConfig configures an isolated race gate execution.
type RaceGateConfig struct {
	PackagePath string        `json:"package_path"`
	Timeout     time.Duration `json:"timeout"`
	ProjectRoot string        `json:"project_root"`
	ExtraArgs   []string      `json:"extra_args,omitempty"`
	Env         []string      `json:"env,omitempty"`
}

// RaceGateResult contains the structured outcome of a race gate execution.
type RaceGateResult struct {
	Passed            bool                           `json:"passed"`
	HasDataRace       bool                           `json:"has_data_race"`
	ExitCode          int                            `json:"exit_code"`
	Output            string                         `json:"output"`
	Duration          time.Duration                  `json:"duration"`
	Error             string                         `json:"error,omitempty"`
	DataRaceCount     int                            `json:"data_race_count"`
	DataRaceIncidents []gotestparse.DataRaceIncident `json:"data_race_incidents,omitempty"`
}

// RunRaceGate executes package tests under go test -race with strict isolation and timeout guarantees.
func RunRaceGate(ctx context.Context, cfg RaceGateConfig) (*RaceGateResult, error) {
	if err := validateGoTestPackagePath(cfg.PackagePath); err != nil {
		return nil, err
	}
	if err := validateExtraGoTestArgs(cfg.ExtraArgs); err != nil {
		return nil, err
	}

	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultRaceGateTimeout
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	res := &RaceGateResult{}

	args := []string{"test", "-race", "-v"}
	if len(cfg.ExtraArgs) > 0 {
		args = append(args, cfg.ExtraArgs...)
	}
	args = append(args, cfg.PackagePath)

	cmd := execwrap.CommandContext(runCtx, "go", args...)
	if cfg.ProjectRoot != "" {
		cmd.Dir = cfg.ProjectRoot
	}

	// Provision ephemeral TMPDIR and configure PGID isolation and sandbox environment
	tmpDir, cleanup := createEphemeralTmpDir("zqk-racegate-")
	defer cleanup()

	setupIsolatedCommandEnv(cmd, tmpDir, nil, cfg.Env)

	var combinedBuf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &combinedBuf, &combinedBuf

	runErr := cmd.Run()
	res.Duration = time.Since(start)
	res.Output = combinedBuf.String()

	if runErr != nil {
		res.ExitCode = 1
		if exitErr, ok := runErr.(interface{ ExitCode() int }); ok {
			res.ExitCode = exitErr.ExitCode()
		} else {
			res.Error = runErr.Error()
		}
	}

	// Parse test output with gotestparse
	summary, parseErr := gotestparse.ParseGoTestOutput(res.Output)
	if parseErr == nil && summary != nil {
		if summary.HasDataRace {
			res.HasDataRace = true
			res.DataRaceCount = summary.DataRaceCount
			res.DataRaceIncidents = summary.DataRaceIncidents
		}
	}

	// Pass condition: exit code 0 AND no data races detected
	if res.ExitCode == 0 && !res.HasDataRace {
		res.Passed = true
	} else {
		res.Passed = false
		if res.HasDataRace && res.Error == "" {
			res.Error = "data race detected"
		}
	}

	return res, nil
}
