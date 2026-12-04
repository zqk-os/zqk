package sync

import (
	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/bootstrap"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	bldr "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
)

// SyncAllResult is the unified summary emitted by `zqk sync all`.
type SyncAllResult struct {
	DryRun         bool     `json:"dry_run" yaml:"dry_run"`
	SpecsUpdated   int      `json:"specs_updated" yaml:"specs_updated"`
	SpecsOutdated  int      `json:"specs_outdated,omitempty" yaml:"specs_outdated,omitempty"`
	SpecsUpToDate  int      `json:"specs_up_to_date" yaml:"specs_up_to_date"`
	HooksUpdated   int      `json:"hooks_updated" yaml:"hooks_updated"`
	HooksOutOfSync int      `json:"hooks_out_of_sync,omitempty" yaml:"hooks_out_of_sync,omitempty"`
	UpdatedSpecs   []string `json:"updated_specs,omitempty" yaml:"updated_specs,omitempty"`
	UpdatedHooks   []string `json:"updated_hooks,omitempty" yaml:"updated_hooks,omitempty"`
	OK             bool     `json:"ok" yaml:"ok"`
}

func newSyncAllCmd() *cobra.Command {
	cmd := bldr.NewSyncAllCommandBuilder()
	cli.RequireSession(cmd, false)
	cli.RequireStorage(cmd, false)
	cmd.RunE = runSyncAll
	return cmd
}

func runSyncAll(cmd *cobra.Command, _ []string) error {
	projectRoot, err := resolveSyncProjectRoot(cmd)
	if err != nil {
		return err
	}

	var flags clipkg.FlagBag
	dryRun := flags.Bool(cmd, FlagDryRun)
	if err := flags.Err(); err != nil {
		return err
	}

	specsRes, err := bootstrap.SyncBuiltinSpecs(projectRoot, bootstrap.SyncSpecsOptions{
		DryRun: dryRun,
	})
	if err != nil {
		return errfmt.Newf("sync built-in specs").Wrap(err)
	}

	hooksRes, hooksErr := executeSyncHooks(projectRoot, syncHooksOptions{
		dryRun: dryRun,
	})

	specsOutOfSync := dryRun && len(specsRes.Outdated) > 0
	hooksOutOfSync := hooksErr != nil
	ok := !specsOutOfSync && !hooksOutOfSync

	summary := SyncAllResult{
		DryRun:         dryRun,
		SpecsUpdated:   len(specsRes.Updated),
		SpecsOutdated:  len(specsRes.Outdated),
		SpecsUpToDate:  len(specsRes.UpToDate),
		HooksUpdated:   len(hooksRes.Updated),
		HooksOutOfSync: len(hooksRes.OutOfSync),
		UpdatedSpecs:   specsRes.Updated,
		UpdatedHooks:   hooksRes.Updated,
		OK:             ok,
	}

	if format := cli.GetFormat(cmd); isStructuredFormat(format) {
		if fmtErr := writeStructuredSyncOutput(cmd, format, summary); fmtErr != nil {
			return fmtErr
		}
	} else {
		mode := "sync"
		if dryRun {
			mode = "dry-run"
		}
		cmd.Printf("Unified %s summary: specs_updated=%d hooks_updated=%d ok=%t\n",
			mode, summary.SpecsUpdated, summary.HooksUpdated, summary.OK)
		if specsOutOfSync {
			cmd.Printf("  specs out of date: %d (run '%s')\n", summary.SpecsOutdated, paths.CLIInvocation("sync all"))
		}
		if hooksOutOfSync {
			cmd.Printf("  hooks out of sync: %d (run '%s')\n", summary.HooksOutOfSync, paths.CLIInvocation("sync all"))
		}
	}

	if specsOutOfSync && hooksOutOfSync {
		return errfmt.Errorf("%d built-in spec file(s) out of date and git hooks out of sync", len(specsRes.Outdated))
	}
	if specsOutOfSync {
		return errfmt.Errorf("%d built-in spec file(s) out of date", len(specsRes.Outdated))
	}
	if hooksOutOfSync {
		return hooksErr
	}
	return nil
}
