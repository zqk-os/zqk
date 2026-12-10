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
	"gopkg.in/yaml.v3"
)

const flagDocmanVerifyPath = "path"

// NewVerifyCmd creates a new verify command for docman
func NewVerifyCmd() *cobra.Command {
	verifyCmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewDocmanVerifyCommandBuilder(), &cobra.Command{
		RunE: withDocmanEnv(runVerify),
	})
	verifyCmd.Flags().StringArray(flagDocmanVerifyPath, nil, "Specific documentation file paths to verify (comma-separated or repeatable)")
	return verifyCmd
}

func runVerify(cmd *cobra.Command, env *docmanEnv) error {

	rawIDs, err := cmd.Flags().GetStringArray("ids")
	if err != nil {
		return errfmt.Newf("failed to get ids flag").Wrap(err)
	}
	rawPaths, err := cmd.Flags().GetStringArray(flagDocmanVerifyPath)
	if err != nil {
		return errfmt.Newf("failed to get path flag").Wrap(err)
	}
	ids := clipkg.ExpandCommaSeparatedIDs(rawIDs...)
	targetPaths := clipkg.ExpandCommaSeparatedIDs(rawPaths...)
	autoSeal, _ := cmd.Flags().GetBool(bldr_cli_cmd_v1.FlagDocmanVerifyAutoSeal)
	strict, _ := cmd.Flags().GetBool(bldr_cli_cmd_v1.FlagDocmanVerifyStrict)
	includeArchived, _ := cmd.Flags().GetBool(bldr_cli_cmd_v1.FlagDocmanVerifyIncludeArchived)
	archiveMissing, _ := cmd.Flags().GetBool(bldr_cli_cmd_v1.FlagDocmanVerifyArchiveMissing)
	dryRun, _ := cmd.Flags().GetBool(bldr_cli_cmd_v1.FlagDocmanVerifyDryRun)
	format, _ := cmd.Flags().GetString("format")

	verifier := docman.NewVerifier(env.storageProvider, env.projectRoot)

	opts := docman.VerifyOptions{
		IDs:             ids,
		Paths:           targetPaths,
		Subtrees:        env.subtrees,
		ShippedOnly:     env.shippedOnly,
		AutoSeal:        autoSeal,
		Strict:          strict,
		IncludeArchived: includeArchived,
		ArchiveMissing:  archiveMissing,
		DryRun:          dryRun,
	}

	logging.Fluent(env.logger).Info("Running doc_entry cryptographic verification").
		Int("ids_count", len(ids)).
		Int("paths_count", len(targetPaths)).
		Int("subtrees_count", len(env.subtrees)).
		Bool("shipped_only", env.shippedOnly).
		Bool("auto_seal", autoSeal).
		Bool("include_archived", includeArchived).
		Bool("archive_missing", archiveMissing).
		Bool("dry_run", dryRun).
		Log()

	res, err := verifier.Verify(env.ctx, env.profile, opts)
	if err != nil {
		return errfmt.Newf("verification failed").Wrap(err)
	}

	switch strings.ToLower(strings.TrimSpace(format)) {
	case "json":
		raw, marshalErr := json.MarshalIndent(res, "", "  ")
		if marshalErr != nil {
			return errfmt.Newf("failed to marshal verification result as json").Wrap(marshalErr)
		}
		_ = cli.WriteOutput(cmd, append(raw, '\n'))
		if strict && len(res.Violations) > 0 {
			return errfmt.Errorf("doc_entry verification failed: %d violation(s) detected", len(res.Violations))
		}
		return nil
	case "yaml":
		raw, marshalErr := yaml.Marshal(res)
		if marshalErr != nil {
			return errfmt.Newf("failed to marshal verification result as yaml").Wrap(marshalErr)
		}
		_ = cli.WriteOutput(cmd, raw)
		if strict && len(res.Violations) > 0 {
			return errfmt.Errorf("doc_entry verification failed: %d violation(s) detected", len(res.Violations))
		}
		return nil
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Scanned %d doc_entry object(s):\n", res.TotalChecked))
	sb.WriteString(fmt.Sprintf("  - Passed: %d\n", res.Passed))
	sb.WriteString(fmt.Sprintf("  - Drifted: %d\n", res.Drifted))
	sb.WriteString(fmt.Sprintf("  - Unsealed: %d\n", res.Unsealed))
	sb.WriteString(fmt.Sprintf("  - Missing target: %d\n", res.Missing))
	if res.SkippedArchived > 0 {
		sb.WriteString(fmt.Sprintf("  - Skipped (archived): %d\n", res.SkippedArchived))
	}
	if autoSeal {
		sb.WriteString(fmt.Sprintf("  - Auto-sealed: %d\n", res.AutoSealed))
	}
	if archiveMissing {
		if dryRun {
			sb.WriteString(fmt.Sprintf("  - Would archive (missing, dry-run): %d\n", len(res.DryRunArchiveIDs)))
		} else {
			sb.WriteString(fmt.Sprintf("  - Archived (missing): %d\n", res.ArchivedMissing))
		}
	}

	if len(res.DryRunArchiveIDs) > 0 {
		sb.WriteString("\nDry-run archive candidates (no changes made):\n")
		for _, id := range res.DryRunArchiveIDs {
			sb.WriteString(fmt.Sprintf("  - %s\n", id))
		}
	}

	if len(res.ArchivedMissingIDs) > 0 {
		sb.WriteString("\nArchived missing doc_entry object(s):\n")
		for _, id := range res.ArchivedMissingIDs {
			sb.WriteString(fmt.Sprintf("  - %s\n", id))
		}
	}

	if len(res.Violations) > 0 {
		sb.WriteString("\nViolations:\n")
		for _, v := range res.Violations {
			sb.WriteString(fmt.Sprintf("  [%s] %s (%s): %s\n", v.Severity, v.ObjectID, v.Path, v.Message))
		}
	}

	_ = cli.WriteOutput(cmd, []byte(sb.String()))

	if strict && len(res.Violations) > 0 {
		return errfmt.Errorf("doc_entry verification failed: %d violation(s) detected", len(res.Violations))
	}

	if len(res.Violations) == 0 {
		_ = cli.WriteOutput(cmd, []byte("\n✓ All checked doc_entry objects cryptographically verified with 0 drift violations.\n"))
	}

	return nil
}
