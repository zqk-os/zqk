package state

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/storage"
)

func newJournalCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewStateJournalCommandBuilder()
	cmd.Aliases = []string{"log", "history"}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		limit, _ := cmd.Flags().GetInt("limit")
		verify, _ := cmd.Flags().GetBool("verify")
		return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
			projectRoot := proc.ProjectRoot()
			if projectRoot == "" {
				projectRoot = cli.ResolveProjectRoot(".")
			}

			if verify {
				return runStateJournalVerify(cmd, projectRoot)
			}

			mutations := readRecentJournalMutations(projectRoot, limit)

			format, _ := cmd.Flags().GetString("format")
			if outFmt, ok := parseStateStructuredFormat(format); ok {
				return cli.FormatOutputAs(cmd, outFmt, map[string]any{
					"count":     len(mutations),
					"mutations": mutations,
				})
			}

			var buf strings.Builder
			buf.WriteString(fmt.Sprintf("\n📜 Recent Change Journal Mutations (Total: %d)\n", len(mutations)))
			buf.WriteString("──────────────────────────────────────────────────────────────────────────────────────────\n")
			buf.WriteString(fmt.Sprintf("%-12s %-8s %-36s %s\n", "ID", "TYPE", "OBJECT REF", "DIFF / SUMMARY"))
			buf.WriteString("──────────────────────────────────────────────────────────────────────────────────────────\n")

			for _, m := range mutations {
				diff := m.DiffSummary
				if diff == "" {
					diff = m.ChangeType
				}
				if len([]rune(diff)) > 40 {
					diff = truncateRunes(diff, 40)
				}
				timeStr := ""
				if m.CreatedAt > 0 {
					t := time.Unix(m.CreatedAt, 0)
					timeStr = t.Format("15:04:05")
				}
				ref := m.ObjectRef
				if len([]rune(ref)) > 35 {
					ref = truncateRunes(ref, 35)
				}
				buf.WriteString(fmt.Sprintf("%-12s %-8s %-36s %s (%s)\n", m.ID, m.ChangeType, ref, diff, timeStr))
			}
			buf.WriteString("──────────────────────────────────────────────────────────────────────────────────────────\n\n")

			return cli.WriteOutput(cmd, []byte(buf.String()))
		})(cmd, args)
	}
	return cmd
}

func parseStateStructuredFormat(format string) (cli.OutputFormat, bool) {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "json":
		return cli.FormatJSON, true
	case "yaml", "yml":
		return cli.FormatYAML, true
	default:
		return "", false
	}
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}

func runStateJournalVerify(cmd *cobra.Command, projectRoot string) error {
	res, err := storage.VerifyStreamChains(projectRoot, trackedStreamKinds...)
	if err != nil {
		return err
	}

	format, _ := cmd.Flags().GetString("format")
	if outFmt, ok := parseStateStructuredFormat(format); ok {
		if fmtErr := cli.FormatOutputAs(cmd, outFmt, res); fmtErr != nil {
			return fmtErr
		}
		if !res.Valid {
			return errfmt.Errorf("journal chain verification failed (%d violation(s) across %d file(s))", len(res.Violations), res.FilesChecked)
		}
		return nil
	}

	var buf strings.Builder
	if res.Valid {
		buf.WriteString(fmt.Sprintf("Journal chain verification PASSED (%d entries across %d file(s)).\n", res.EntriesVerified, res.FilesChecked))
		return cli.WriteOutput(cmd, []byte(buf.String()))
	}

	buf.WriteString(fmt.Sprintf("Journal chain verification FAILED (%d violation(s) across %d file(s)):\n", len(res.Violations), res.FilesChecked))
	for _, v := range res.Violations {
		if v.Line > 0 {
			buf.WriteString(fmt.Sprintf("  - [%s] %s:%d (%s): %s\n", v.StreamKind, v.File, v.Line, v.EntryID, v.Reason))
		} else {
			buf.WriteString(fmt.Sprintf("  - [%s] %s: %s\n", v.StreamKind, v.File, v.Reason))
		}
	}
	if wErr := cli.WriteOutput(cmd, []byte(buf.String())); wErr != nil {
		return wErr
	}
	return errfmt.Errorf("journal chain verification failed (%d violation(s))", len(res.Violations))
}
