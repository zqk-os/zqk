package scheduler

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"
	bldr_cli_cmd_v1 "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	clicontext "github.com/zqk-os/zqk/pkg/cliapp/context"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	jobStateEnabled  = "enabled"
	jobStateDisabled = "disabled"
)

type jobToggleResult struct {
	ID              string `json:"id" yaml:"id"`
	PreviousEnabled bool   `json:"previous_enabled" yaml:"previous_enabled"`
	Enabled         bool   `json:"enabled" yaml:"enabled"`
	PreviousState   string `json:"previous_state" yaml:"previous_state"`
	State           string `json:"state" yaml:"state"`
	Transition      string `json:"transition" yaml:"transition"`
	Changed         bool   `json:"changed" yaml:"changed"`
}

// NewToggleCmd creates the scheduler toggle command.
func NewToggleCmd() *cobra.Command {
	toggleCmd := bldr_cli_cmd_v1.NewSchedulerToggleCommandBuilder()
	toggleCmd.Args = cobra.ExactArgs(1)
	cli.RequireSchedulerCheck(toggleCmd, false)
	cli.BindAsyncProgress(toggleCmd, runToggle)
	cli.AddCommonFlags(toggleCmd)
	return toggleCmd
}

// NewEnableCmd creates the scheduler enable command.
func NewEnableCmd() *cobra.Command {
	enableCmd := bldr_cli_cmd_v1.NewSchedulerEnableCommandBuilder()
	enableCmd.Args = cobra.ExactArgs(1)
	cli.RequireSchedulerCheck(enableCmd, false)
	cli.BindAsyncProgress(enableCmd, runEnable)
	cli.AddCommonFlags(enableCmd)
	return enableCmd
}

// NewDisableCmd creates the scheduler disable command.
func NewDisableCmd() *cobra.Command {
	disableCmd := bldr_cli_cmd_v1.NewSchedulerDisableCommandBuilder()
	disableCmd.Args = cobra.ExactArgs(1)
	cli.RequireSchedulerCheck(disableCmd, false)
	cli.BindAsyncProgress(disableCmd, runDisable)
	cli.AddCommonFlags(disableCmd)
	return disableCmd
}

func runToggle(cmd *cobra.Command, args []string) error {
	var flags optionalFlagBag
	enableFlag := flags.Bool(cmd, "enable")
	disableFlag := flags.Bool(cmd, "disable")
	if flagErr := flags.Err(); flagErr != nil {
		return flagErr
	}
	if enableFlag && disableFlag {
		return errfmt.Errorf("cannot specify both --enable and --disable")
	}

	var desired *bool
	if enableFlag {
		v := true
		desired = &v
	} else if disableFlag {
		v := false
		desired = &v
	}
	return setSchedulerJobEnabled(cmd, args[0], desired)
}

func runEnable(cmd *cobra.Command, args []string) error {
	desired := true
	return setSchedulerJobEnabled(cmd, args[0], &desired)
}

func runDisable(cmd *cobra.Command, args []string) error {
	desired := false
	return setSchedulerJobEnabled(cmd, args[0], &desired)
}

func setSchedulerJobEnabled(cmd *cobra.Command, jobID string, desired *bool) error {
	ctx := cli.GetContext(cmd)
	projectRoot, err := resolveJobControlProjectRoot(ctx)
	if err != nil {
		return err
	}

	storageCtx, cancel, storageProvider, secCtx, err := openSchedulerStorage(projectRoot, schedulerCoordinatorTimeout)
	if err != nil {
		return err
	}
	defer cancel()

	raw, err := storageProvider.Read(storageCtx, secCtx, jobID)
	if err != nil {
		return errfmt.Newf("scheduler job %s not found", jobID).Wrap(err)
	}
	if raw == nil {
		return errfmt.Errorf("scheduler job %s not found", jobID)
	}
	if kind := getString(raw, objects.FieldKeyKind); kind != emptyValue && kind != schedulerKindJob {
		return errfmt.Errorf("object %s is %s, expected %s", jobID, kind, schedulerKindJob)
	}

	previousEnabled := getBool(raw, objects.FieldKeyEnabled)
	nextEnabled := !previousEnabled
	if desired != nil {
		nextEnabled = *desired
	}

	changed := nextEnabled != previousEnabled
	if changed {
		updates := map[string]any{
			objects.FieldKeyEnabled: nextEnabled,
		}
		if err := storageProvider.Update(storageCtx, secCtx, jobID, updates); err != nil {
			return errfmt.Newf("failed to update scheduler job %s", jobID).Wrap(err)
		}
	}

	prevState := enabledStateLabel(previousEnabled)
	nextState := enabledStateLabel(nextEnabled)
	result := jobToggleResult{
		ID:              jobID,
		PreviousEnabled: previousEnabled,
		Enabled:         nextEnabled,
		PreviousState:   prevState,
		State:           nextState,
		Transition:      fmt.Sprintf("%s -> %s", prevState, nextState),
		Changed:         changed,
	}
	return formatJobToggleOutput(cmd, result)
}

func openSchedulerStorage(projectRoot string, timeout time.Duration) (context.Context, context.CancelFunc, storagepkg.ObjectStorageProvider, *storagepkg.SecurityContext, error) {
	storageCtx, cancel := context.WithTimeout(pkgctx.NewSystemContext(), timeout)
	storageProvider, err := storagepkg.GetGlobalStorageProviderCache().GetOrCreate(storageCtx, projectRoot)
	if err != nil {
		cancel()
		return nil, nil, nil, nil, errfmt.Newf("failed to get storage").Wrap(err)
	}
	return storageCtx, cancel, storageProvider, pkgctx.NewSystemSecurityContext(), nil
}

func resolveJobControlProjectRoot(ctx *cli.Context) (string, error) {
	if zqkenv.TestRoot().Get() != emptyValue && ctx != nil && ctx.ProjectRoot != emptyValue {
		return ctx.ProjectRoot, nil
	}
	projectRoot, _, err := clicontext.ResolveProjectRootFromSettings(".")
	if err != nil || projectRoot == emptyValue {
		projectRoot = cli.ResolveProjectRoot(".")
	}
	if projectRoot == emptyValue && ctx != nil {
		projectRoot = ctx.ProjectRoot
	}
	if projectRoot == emptyValue {
		return "", errfmt.Errorf("project root is required (run from project directory or set ZQK_PROJECT_ROOT)")
	}
	return projectRoot, nil
}

func formatJobToggleOutput(cmd *cobra.Command, res jobToggleResult) error {
	switch cli.GetFormat(cmd) {
	case cli.FormatJSON, cli.FormatJSONL, cli.FormatYAML:
		return cli.FormatOutput(cmd, res)
	default:
		msg := fmt.Sprintf("Scheduler job %s: %s\n", res.ID, res.Transition)
		if !res.Changed {
			msg = fmt.Sprintf("Scheduler job %s: %s (unchanged)\n", res.ID, res.Transition)
		}
		return cli.WriteOutput(cmd, []byte(msg))
	}
}

func enabledStateLabel(enabled bool) string {
	if enabled {
		return jobStateEnabled
	}
	return jobStateDisabled
}
