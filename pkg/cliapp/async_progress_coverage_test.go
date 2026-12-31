package cli

import (
	"context"
	"errors"
	"testing"

	"github.com/spf13/cobra"

	pkgcli "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/ux"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/coordination"
)

func TestRunWithAsyncProgress_InteractiveTrackerAndFormat(t *testing.T) {
	coord := coordination.NewCoordinator(coordination.CoordinatorConfig{})
	old := coordination.GetCoordinator()
	coordination.SetGlobalCoordinator(coord)
	t.Cleanup(func() { coordination.SetGlobalCoordinator(old) })

	oldInteractive := ux.IsInteractive()
	ux.SetInteractive(true)
	t.Cleanup(func() { ux.SetInteractive(oldInteractive) })

	// 1. Interactive success with stage+message and stage-only updates
	cmd := pkgcli.NewCommandBuilder("async_interactive_ok").Build()
	cmd.Flags().String("format", string(FormatTable), "")
	cmd.SetContext(context.Background())

	err := RunWithAsyncProgress(cmd, nil, "interactive_ok", func(c *cobra.Command, _ []string) error {
		if cb := pkgctx.GetValidationProgress(c.Context()); cb != nil {
			cb("spec", "validating")
			cb("lifecycle", "")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// 2. Interactive failure triggers tracker.Fail
	cmdFail := pkgcli.NewCommandBuilder("async_interactive_fail").Build()
	cmdFail.SetContext(context.Background())
	wantErr := errors.New("boom")
	err = RunWithAsyncProgress(cmdFail, nil, "interactive_fail", func(*cobra.Command, []string) error {
		return wantErr
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("expected %v, got %v", wantErr, err)
	}

	// 3. Non-table format disables interactive tracker even when ux.IsInteractive() is true
	cmdJSON := pkgcli.NewCommandBuilder("async_json").Build()
	cmdJSON.Flags().String("format", "json", "")
	cmdJSON.SetContext(context.Background())
	if err := RunWithAsyncProgress(cmdJSON, nil, "json_op", func(*cobra.Command, []string) error { return nil }); err != nil {
		t.Fatalf("unexpected error for json format: %v", err)
	}
}
