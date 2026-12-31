package state

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/storage"
)

func newJournalCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewStateJournalCommandBuilder()
	cmd.Aliases = []string{"log", "history"}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		var flags clipkg.FlagBag
		limit := flags.Int(cmd, "limit")
		verify := flags.Bool(cmd, "verify")
		acknowledgeBreak := flags.Bool(cmd, "acknowledge-break")
		reason := flags.String(cmd, "reason")
		accountFilter := flags.String(cmd, "account")
		personaFilter := flags.String(cmd, "persona")
		sessionFilter := flags.String(cmd, "session")
		hostSessionFilter := flags.String(cmd, "host-session")
		format := flags.String(cmd, "format")
		if err := flags.Err(); err != nil {
			return err
		}
		if verify && acknowledgeBreak {
			return errfmt.Errorf("--verify and --acknowledge-break cannot be used together")
		}
		return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
			projectRoot := resolveStateProjectRoot(proc)

			if verify {
				return runStateJournalVerify(cmd, projectRoot, format)
			}
			if acknowledgeBreak {
				return runStateJournalAcknowledgeBreak(cmd, projectRoot, reason, format)
			}

			hasFilter := accountFilter != "" || personaFilter != "" || sessionFilter != "" || hostSessionFilter != ""
			readLimit := limit
			if hasFilter {
				readLimit = 10000
			}
			mutations := readRecentJournalMutations(projectRoot, readLimit)
			if hasFilter {
				mutations = filterJournalMutations(mutations, accountFilter, personaFilter, sessionFilter, hostSessionFilter, limit)
			}

			if outFmt, ok := parseStateStructuredFormat(format); ok {
				return cli.FormatOutputAs(cmd, outFmt, map[string]any{
					"count":     len(mutations),
					"mutations": mutations,
				})
			}

			var buf strings.Builder
			fmt.Fprintf(&buf, "\n📜 Recent Change Journal Mutations (Total: %d)\n", len(mutations))
			buf.WriteString("──────────────────────────────────────────────────────────────────────────────────────────\n")
			fmt.Fprintf(&buf, "%-12s %-8s %-36s %s\n", "ID", "TYPE", "OBJECT REF", "DIFF / SUMMARY")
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
				fmt.Fprintf(&buf, "%-12s %-8s %-36s %s (%s)\n", m.ID, m.ChangeType, ref, diff, timeStr)
			}
			buf.WriteString("──────────────────────────────────────────────────────────────────────────────────────────\n\n")

			return cli.WriteOutput(cmd, []byte(buf.String()))
		})(cmd, args)
	}
	return cmd
}

func filterJournalMutations(mutations []JournalMutation, account, persona, session, hostSession string, limit int) []JournalMutation {
	account = strings.TrimSpace(account)
	persona = strings.TrimSpace(persona)
	session = strings.TrimSpace(session)
	hostSession = strings.TrimSpace(hostSession)
	out := make([]JournalMutation, 0, len(mutations))
	for _, m := range mutations {
		if account != "" && m.AccountID != account && m.CreatedBy != account && m.Actor != account {
			continue
		}
		if persona != "" && m.PersonaID != persona && m.NewPersonaID != persona && m.OldPersonaID != persona {
			continue
		}
		if session != "" && m.SessionID != session {
			continue
		}
		if hostSession != "" && m.HostSessionID != hostSession {
			continue
		}
		out = append(out, m)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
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

func runStateJournalVerify(cmd *cobra.Command, projectRoot, format string) error {
	res, err := storage.VerifyStreamChains(projectRoot, trackedStreamKinds...)
	if err != nil {
		return err
	}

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
		fmt.Fprintf(&buf, "Journal chain verification PASSED (%d entries across %d file(s)).\n", res.EntriesVerified, res.FilesChecked)
		return cli.WriteOutput(cmd, []byte(buf.String()))
	}

	fmt.Fprintf(&buf, "Journal chain verification FAILED (%d violation(s) across %d file(s)):\n", len(res.Violations), res.FilesChecked)
	for _, v := range res.Violations {
		if v.Line > 0 {
			fmt.Fprintf(&buf, "  - [%s] %s:%d (%s): %s\n", v.StreamKind, v.File, v.Line, v.EntryID, v.Reason)
		} else {
			fmt.Fprintf(&buf, "  - [%s] %s: %s\n", v.StreamKind, v.File, v.Reason)
		}
	}
	if wErr := cli.WriteOutput(cmd, []byte(buf.String())); wErr != nil {
		return wErr
	}
	return errfmt.Errorf("journal chain verification failed (%d violation(s))", len(res.Violations))
}

func runStateJournalAcknowledgeBreak(cmd *cobra.Command, projectRoot, reason, format string) error {
	secCtx := pkgctx.GetSecurityContext(cmd.Context())
	if secCtx == nil {
		secCtx = pkgctx.NewSystemSecurityContext()
	}
	res, err := storage.AcknowledgeStreamChainBreaks(cmd.Context(), secCtx, storage.StreamChainAcknowledgeOptions{
		ProjectRoot: projectRoot,
		StreamKinds: trackedStreamKinds,
		Reason:      reason,
	})
	if outFmt, ok := parseStateStructuredFormat(format); ok && res != nil {
		if fmtErr := cli.FormatOutputAs(cmd, outFmt, res); fmtErr != nil {
			return fmtErr
		}
		return err
	}
	if err != nil {
		return err
	}

	var buf strings.Builder
	if res.CheckpointsCreated == 0 {
		fmt.Fprintf(&buf, "No journal chain breaks found to acknowledge (%d valid file(s) checked).\n", res.SkippedValidFiles)
		return cli.WriteOutput(cmd, []byte(buf.String()))
	}
	fmt.Fprintf(&buf, "Acknowledged %d journal file(s) with audited checkpoint(s) (audit_event=%v):\n",
		res.CheckpointsCreated, res.AuditEventRecorded)
	for _, f := range res.FilesAcknowledged {
		fmt.Fprintf(&buf, "  - %s\n", f)
	}
	return cli.WriteOutput(cmd, []byte(buf.String()))
}
