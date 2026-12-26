package cli

import (
	"bufio"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// EvaluateCommandSchedulerState resolves the project root, checks scheduler running state, and queries the allow-degraded flag.
func EvaluateCommandSchedulerState(cmd *cobra.Command, resolveRoot func(string) string, checkRunning func(string) bool) (projectRoot string, running bool, allowDegraded bool) {
	root := resolveRoot(".")
	running = checkRunning(root)
	if v, err := cmd.Flags().GetBool("allow-degraded"); err != nil {
		logging.LogSwallowedError(err)
	} else {
		allowDegraded = v
	}
	return root, running, allowDegraded
}

// SchedulerGuardConfig configures EnforceSchedulerGuard for a command group.
type SchedulerGuardConfig struct {
	ResolveRoot   func(string) string
	CheckRunning  func(string) bool
	EvaluateGuard func(running, allowDegraded bool) (block bool, warn bool)
	BlockedMsg    string
	OnWarn        func(cmd *cobra.Command)
}

// EnforceSchedulerGuard evaluates scheduler availability for cmd and enforces
// blocking (with optional interactive auto-restart) or degraded-mode warnings.
func EnforceSchedulerGuard(cmd *cobra.Command, cfg SchedulerGuardConfig) error {
	projectRoot, running, allowDegraded := EvaluateCommandSchedulerState(cmd, cfg.ResolveRoot, cfg.CheckRunning)
	block, warn := cfg.EvaluateGuard(running, allowDegraded)
	if block {
		if Confirm("Scheduler daemon is down. Attempt auto-restart? [y/N]") {
			if err := AutoRestartDaemon(projectRoot); err != nil {
				return errfmt.Errorf("failed to auto-restart daemon: %v", err)
			}
			return nil
		}
		return errfmt.Errorf("%s", paths.RewriteCanonicalCLIInvocations(cfg.BlockedMsg))
	}
	if warn && cfg.OnWarn != nil {
		cfg.OnWarn(cmd)
	}
	return nil
}

// Confirm prompts the user for a yes/no confirmation.
func Confirm(prompt string) bool {
	// If stdin is not a terminal, or we are in a test environment, we can't reliably prompt.
	if strings.HasSuffix(os.Args[0], ".test") {
		return false
	}
	if _, err := os.Stderr.WriteString(prompt + " "); err != nil {
		logging.LogSwallowedError(err)
	}
	reader := bufio.NewReader(os.Stdin)
	response, err := reader.ReadString('\n')
	if err != nil {
		return false
	}
	response = strings.ToLower(strings.TrimSpace(response))
	return response == "y" || response == "yes"
}

// AutoRestartDaemon attempts to automatically start the ZQK scheduler in the background.
func AutoRestartDaemon(projectRoot string) error {
	exe, err := fileutil.Executable()
	if err != nil {
		return err
	}
	cmd := execwrap.Command(exe, "scheduler", "start", "--background")
	cmd.Dir = projectRoot
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
