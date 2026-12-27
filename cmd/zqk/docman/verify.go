package docman

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/docman"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/strutil"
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
	opts, format, err := parseVerifyOptions(cmd, env)
	if err != nil {
		return err
	}

	verifier := docman.NewVerifier(env.storageProvider, env.projectRoot)

	logging.Fluent(env.logger).Info("Running doc_entry cryptographic verification").
		Int("ids_count", len(opts.IDs)).
		Int("paths_count", len(opts.Paths)).
		Int("subtrees_count", len(env.subtrees)).
		Bool("shipped_only", env.shippedOnly).
		Bool("auto_seal", opts.AutoSeal).
		Bool("include_archived", opts.IncludeArchived).
		Bool("archive_missing", opts.ArchiveMissing).
		Bool("dry_run", opts.DryRun).
		Log()

	res, err := verifier.Verify(env.ctx, env.profile, opts)
	if err != nil {
		return errfmt.Newf("verification failed").Wrap(err)
	}

	return renderVerifyOutput(cmd, format, opts, res)
}

func parseVerifyOptions(cmd *cobra.Command, env *docmanEnv) (docman.VerifyOptions, string, error) {
	rawIDs, err := clipkg.GetStringList(cmd, "ids")
	if err != nil {
		return docman.VerifyOptions{}, emptyValue, errfmt.Newf("failed to get ids flag").Wrap(err)
	}
	rawPaths, err := clipkg.GetStringList(cmd, flagDocmanVerifyPath)
	if err != nil {
		return docman.VerifyOptions{}, emptyValue, errfmt.Newf("failed to get path flag").Wrap(err)
	}

	var flags clipkg.FlagBag
	opts := docman.VerifyOptions{
		IDs:             clipkg.ExpandCommaSeparatedIDs(rawIDs...),
		Paths:           clipkg.ExpandCommaSeparatedIDs(rawPaths...),
		Subtrees:        env.subtrees,
		ShippedOnly:     env.shippedOnly,
		AutoSeal:        readOptionalBoolFlag(&flags, cmd, bldr_cli_cmd_v1.FlagDocmanVerifyAutoSeal),
		Strict:          readOptionalBoolFlag(&flags, cmd, bldr_cli_cmd_v1.FlagDocmanVerifyStrict),
		IncludeArchived: readOptionalBoolFlag(&flags, cmd, bldr_cli_cmd_v1.FlagDocmanVerifyIncludeArchived),
		ArchiveMissing:  readOptionalBoolFlag(&flags, cmd, bldr_cli_cmd_v1.FlagDocmanVerifyArchiveMissing),
		DryRun:          readOptionalBoolFlag(&flags, cmd, bldr_cli_cmd_v1.FlagDocmanVerifyDryRun),
	}
	format := readOptionalStringFlag(&flags, cmd, "format")
	if err := flags.Err(); err != nil {
		return docman.VerifyOptions{}, emptyValue, err
	}
	return opts, format, nil
}

func renderVerifyOutput(cmd *cobra.Command, format string, opts docman.VerifyOptions, res *docman.VerificationResult) error {
	var payload []byte
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "json":
		raw, marshalErr := json.MarshalIndent(res, "", "  ")
		if marshalErr != nil {
			return errfmt.Newf("failed to marshal verification result as json").Wrap(marshalErr)
		}
		payload = append(raw, '\n')
	case "yaml":
		raw, marshalErr := yaml.Marshal(res)
		if marshalErr != nil {
			return errfmt.Newf("failed to marshal verification result as yaml").Wrap(marshalErr)
		}
		payload = raw
	default:
		payload = []byte(formatVerifySummary(opts, res))
	}

	if err := cli.WriteOutput(cmd, payload); err != nil {
		return err
	}
	if opts.Strict && len(res.Violations) > 0 {
		return errfmt.Errorf("doc_entry verification failed: %d violation(s) detected", len(res.Violations))
	}
	return nil
}

func formatVerifySummary(opts docman.VerifyOptions, res *docman.VerificationResult) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Scanned %d doc_entry object(s):\n", res.TotalChecked)
	fmt.Fprintf(&sb, "  - Passed: %d\n", res.Passed)
	fmt.Fprintf(&sb, "  - Drifted: %d\n", res.Drifted)
	fmt.Fprintf(&sb, "  - Unsealed: %d\n", res.Unsealed)
	fmt.Fprintf(&sb, "  - Missing target: %d\n", res.Missing)
	if res.SkippedArchived > 0 {
		fmt.Fprintf(&sb, "  - Skipped (archived): %d\n", res.SkippedArchived)
	}
	if opts.AutoSeal {
		fmt.Fprintf(&sb, "  - Auto-sealed: %d\n", res.AutoSealed)
	}
	if opts.ArchiveMissing {
		if opts.DryRun {
			fmt.Fprintf(&sb, "  - Would archive (missing, dry-run): %d\n", len(res.DryRunArchiveIDs))
		} else {
			fmt.Fprintf(&sb, "  - Archived (missing): %d\n", res.ArchivedMissing)
		}
	}

	appendIDSection(&sb, "\nDry-run archive candidates (no changes made):\n", res.DryRunArchiveIDs)
	appendIDSection(&sb, "\nArchived missing doc_entry object(s):\n", res.ArchivedMissingIDs)

	if len(res.Violations) > 0 {
		sb.WriteString("\nViolations:\n")
		for _, v := range res.Violations {
			fmt.Fprintf(&sb, "  [%s] %s (%s): %s\n", v.Severity, v.ObjectID, v.Path, v.Message)
		}
	} else {
		sb.WriteString("\n" + strutil.GlyphSuccess + " All checked doc_entry objects cryptographically verified with 0 drift violations.\n")
	}
	return sb.String()
}

func appendIDSection(sb *strings.Builder, header string, ids []string) {
	if len(ids) == 0 {
		return
	}
	sb.WriteString(header)
	for _, id := range ids {
		fmt.Fprintf(sb, "  - %s\n", id)
	}
}
