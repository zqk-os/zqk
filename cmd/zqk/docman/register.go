package docman

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/docman"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"gopkg.in/yaml.v3"
)

// RegisterResult captures structured output for `zqk docman register` (-f json|yaml).
type RegisterResult struct {
	Created int      `json:"created" yaml:"created"`
	Skipped int      `json:"skipped" yaml:"skipped"`
	Updated int      `json:"updated,omitempty" yaml:"updated,omitempty"`
	DryRun  bool     `json:"dry_run" yaml:"dry_run"`
	Paths   []string `json:"paths,omitempty" yaml:"paths,omitempty"`
}

// NewRegisterCmd creates a new register command
func NewRegisterCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"Discover and register documentation files as doc_entry objects",
		"Discover all markdown files in the docs directory and register them as doc_entry objects.",
		"",
		"This command:",
		"  - Scans the docs/ directory for markdown files",
		"  - Extracts metadata (title, summary, group, category) from each file",
		"  - Creates doc_entry objects for files that don't already have entries",
		"  - Skips files that already have registered doc_entry objects",
	).
		AddExample("Register all documentation files", "%s docman register").
		AddExample("Register a single documentation file", "%s docman register --path docs/releases/v0.11.8.md").
		AddExample("Output registration summary as JSON", "%s docman register --dry-run -f json").
		AddExample("Dry run to see what would be registered", "%s docman register --dry-run").
		ExcludeCommonFlags()

	registerCmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewDocmanRegisterCommandBuilder(

	// Apply help builder to command
	), &cobra.Command{
		Use:  "register",
		RunE: withDocmanEnv(runRegister),
	})

	helpBuilder.ApplyToCommand(registerCmd)

	// Add flags
	registerCmd.Flags().Bool("dry-run", false, "Show what would be registered without actually creating objects")
	registerCmd.Flags().Bool("update-existing", false, "Update existing doc_entries to include missing reference fields per spec")
	registerCmd.Flags().StringSlice("subtrees", nil, "Specific subtrees to scan and register (defaults to all docs/)")
	registerCmd.Flags().Bool("shipped-only", false, "Only scan and register shipped documentation subtrees (architecture, best-practices, onboarding)")
	registerCmd.Flags().StringArray("path", nil, "Specific documentation file path(s) to register (comma-separated or repeatable)")

	// Add common flags
	cli.AddCommonFlags(registerCmd)

	return registerCmd
}

func runRegister(cmd *cobra.Command, env *docmanEnv) error {

	dryRun, _ := cmd.Flags().GetBool("dry-run")
	updateExisting, _ := cmd.Flags().GetBool("update-existing")
	format, _ := cmd.Flags().GetString("format")
	pathFilters, err := cmd.Flags().GetStringArray("path")
	if err != nil {
		return errfmt.Newf("failed to get path flag").Wrap(err)
	}

	subtrees := env.subtrees
	if env.shippedOnly && len(subtrees) == 0 {
		subtrees = docman.ShippedInitDocSubtrees
	}

	// Create registry
	registry := docman.NewRegistry(env.storageProvider, env.projectRoot)

	// Update existing entries if requested
	updated := 0
	if updateExisting {
		logging.Fluent(env.logger).Info("Updating existing doc_entries to include missing reference fields").Log()
		updated, err = registry.UpdateExistingEntries(env.ctx, env.profile)
		if err != nil {
			return errfmt.Newf("failed to update existing entries").Wrap(err)
		}
		if !dryRun {
			return renderRegisterOutput(cmd, format, RegisterResult{
				Updated: updated,
				DryRun:  false,
				Paths:   pathFilters,
			}, true)
		}
	}

	// Register documentation
	logging.Fluent(env.logger).Info("Starting documentation registration").
		String("dry_run", fmt.Sprintf("%v", dryRun)).
		Log()

	var created, skipped int
	if len(pathFilters) > 0 {
		created, skipped, err = registry.RegisterPaths(env.ctx, env.profile, pathFilters, dryRun)
	} else {
		created, skipped, err = registry.RegisterSubtrees(env.ctx, env.profile, subtrees, dryRun)
	}
	if err != nil {
		if !dryRun && created > 0 {
			msg := fmt.Sprintf("Created %d doc_entry objects before interruption\nSkipped %d files (already registered)\n", created, skipped)
			//nolint:errcheck // Output errors are non-critical
			_ = cli.WriteOutput(cmd, []byte(msg))
		}
		return errfmt.Newf("failed to register documentation (created %d, skipped %d)", created, skipped).Wrap(err)
	}

	return renderRegisterOutput(cmd, format, RegisterResult{
		Created: created,
		Skipped: skipped,
		Updated: updated,
		DryRun:  dryRun,
		Paths:   pathFilters,
	}, false)
}

func renderRegisterOutput(cmd *cobra.Command, format string, res RegisterResult, updateOnly bool) error {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "json":
		raw, err := json.MarshalIndent(res, "", "  ")
		if err != nil {
			return errfmt.Newf("failed to marshal registration result as json").Wrap(err)
		}
		//nolint:errcheck // Output errors are non-critical
		_ = cli.WriteOutput(cmd, append(raw, '\n'))
		return nil
	case "yaml":
		raw, err := yaml.Marshal(res)
		if err != nil {
			return errfmt.Newf("failed to marshal registration result as yaml").Wrap(err)
		}
		//nolint:errcheck // Output errors are non-critical
		_ = cli.WriteOutput(cmd, raw)
		return nil
	}

	var sb strings.Builder
	if res.Updated > 0 || updateOnly {
		sb.WriteString(fmt.Sprintf("Updated %d doc_entry objects with missing reference fields (content hashes unchanged; run `%s` to re-seal edited docs)\n", res.Updated, paths.CLIUsage("docman", "verify", "--auto-seal")))
	}
	if !updateOnly {
		if res.DryRun {
			sb.WriteString(fmt.Sprintf("Would create %d doc_entry objects\nWould skip %d files (already registered)\n", res.Created, res.Skipped))
		} else {
			sb.WriteString(fmt.Sprintf("Created %d doc_entry objects\nSkipped %d files (already registered)\n", res.Created, res.Skipped))
		}
	}
	//nolint:errcheck // Output errors are non-critical
	_ = cli.WriteOutput(cmd, []byte(sb.String()))
	return nil
}
