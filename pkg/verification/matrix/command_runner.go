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
	if r == nil {
		return CheckResult{}, fmt.Errorf("command check runner is nil")
	}
	if entry == nil {
		return CheckResult{}, fmt.Errorf("file entry is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if r.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.Timeout)
		defer cancel()
	}

	parts := buildCommandArgv(r.Command, entry.Path)
	if len(parts) == 0 {
		return CheckResult{
			CheckID:     r.CheckID,
			Status:      CheckStatusSkipped,
			Evaluator:   "runner:command",
			EvaluatedAt: time.Now().UTC(),
			Feedback:    "Empty command definition",
		}, nil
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

// buildCommandArgv tokenizes command before substituting {{file}}/{{path}}
// so paths containing whitespace cannot split into extra CLI arguments or flags.
func buildCommandArgv(command, filePath string) []string {
	rawParts := strings.Fields(command)
	if len(rawParts) == 0 {
		return nil
	}
	parts := make([]string, len(rawParts))
	for i, tok := range rawParts {
		tok = strings.ReplaceAll(tok, "{{file}}", filePath)
		tok = strings.ReplaceAll(tok, "{{path}}", filePath)
		parts[i] = tok
	}
	return parts
}

func runCommandCaptured(ctx context.Context, dir string, args []string) (string, error) {
	if len(args) == 0 {
		return "", fmt.Errorf("empty command arguments")
	}
	stdout := new(bytes.Buffer)
	stderr := new(bytes.Buffer)
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = dir
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err := cmd.Run()
	return strings.TrimSpace(stdout.String() + "\n" + stderr.String()), err
}
