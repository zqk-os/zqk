package matrix

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// CommandCheckRunner executes an external command or linter (e.g. eslint, flake8, shellcheck) for a file.
type CommandCheckRunner struct {
	CheckID       string
	Command       string
	Timeout       time.Duration
	TargetClasses []FileClass
}

// NewCommandCheckRunner instantiates a new command check runner.
func NewCommandCheckRunner(checkID string, command string, targetClasses []FileClass) *CommandCheckRunner {
	return &CommandCheckRunner{
		CheckID:       checkID,
		Command:       command,
		Timeout:       30 * time.Second,
		TargetClasses: targetClasses,
	}
}

// Run executes the command substitution against the target file.
func (r *CommandCheckRunner) Run(ctx context.Context, repoRoot string, entry *FileEntry) (CheckResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if r.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.Timeout)
		defer cancel()
	}
	if entry == nil {
		return CheckResult{
			CheckID:     r.CheckID,
			Status:      CheckStatusSkipped,
			Evaluator:   "runner:command",
			EvaluatedAt: time.Now().UTC(),
			Feedback:    "Nil file entry",
		}, nil
	}

	// Tokenize template first, then substitute {{file}}/{{path}} per argv element
	// so filenames containing spaces cannot split into extra CLI flags/arguments.
	parts := strings.Fields(r.Command)
	if len(parts) == 0 {
		return CheckResult{
			CheckID:     r.CheckID,
			Status:      CheckStatusSkipped,
			Evaluator:   "runner:command",
			EvaluatedAt: time.Now().UTC(),
			Feedback:    "Empty command definition",
		}, nil
	}
	for i, p := range parts {
		p = strings.ReplaceAll(p, "{{file}}", entry.Path)
		p = strings.ReplaceAll(p, "{{path}}", entry.Path)
		parts[i] = p
	}
	cmdStr := strings.Join(parts, " ")

	combinedOutput, err := runCommandCaptured(ctx, repoRoot, parts)
	evaluatedAt := time.Now().UTC()

	if err != nil {
		return CheckResult{
			CheckID:      r.CheckID,
			Status:       CheckStatusFailed,
			DiamondScore: ScoreFailing,
			Evaluator:    "runner:command:" + parts[0],
			EvaluatedAt:  evaluatedAt,
			Feedback:     fmt.Sprintf("Command %q failed: %v\nOutput: %s", cmdStr, err, combinedOutput),
			Findings: []Finding{
				{
					RuleID:   r.CheckID,
					Message:  combinedOutput,
					Severity: "error",
				},
			},
		}, nil
	}

	return CheckResult{
		CheckID:      r.CheckID,
		Status:       CheckStatusPassed,
		DiamondScore: ScoreFlawless,
		Evaluator:    "runner:command:" + parts[0],
		EvaluatedAt:  evaluatedAt,
		Feedback:     fmt.Sprintf("Command %q completed successfully", cmdStr),
	}, nil
}

func runCommandCaptured(ctx context.Context, dir string, args []string) (string, error) {
	stdout := new(bytes.Buffer)
	stderr := new(bytes.Buffer)
	cmd := exec.CommandContext(ctx, args[0], args[1:]...) //nolint:gosec // G204: subprocess arguments come from configured service or verification commands and run without a shell
	cmd.Dir = dir
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err := cmd.Run()
	return strings.TrimSpace(stdout.String() + "\n" + stderr.String()), err
}
