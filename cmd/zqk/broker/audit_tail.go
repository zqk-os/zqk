package broker

import (
	"strings"
	"time"

	"github.com/spf13/cobra"

	pkgbroker "github.com/zqk-os/zqk/pkg/broker"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
)

const (
	defaultAuditTailLimit = 20
	maxAuditTailLimit     = 1000
)

// AuditTailInput captures the validated CLI inputs for `zqk broker audit tail`.
type AuditTailInput struct {
	Limit      int
	Subject    string
	Capability string
	Since      string
}

// AuditTailEntry is one redacted broker audit invocation in structured tail output.
type AuditTailEntry struct {
	Timestamp  time.Time `json:"timestamp" yaml:"timestamp"`
	RequestID  string    `json:"request_id" yaml:"request_id"`
	Principal  string    `json:"principal" yaml:"principal"`
	PersonaRef string    `json:"persona_ref,omitempty" yaml:"persona_ref,omitempty"`
	Role       string    `json:"role,omitempty" yaml:"role,omitempty"`
	Capability string    `json:"capability" yaml:"capability"`
	Operation  string    `json:"operation,omitempty" yaml:"operation,omitempty"`
	GrantID    string    `json:"grant_id,omitempty" yaml:"grant_id,omitempty"`
	Decision   string    `json:"decision" yaml:"decision"`
	Reason     string    `json:"reason,omitempty" yaml:"reason,omitempty"`
	ExitCode   int       `json:"exit_code" yaml:"exit_code"`
	DurationMS int64     `json:"duration_ms" yaml:"duration_ms"`
	EntryHash  string    `json:"entry_hash" yaml:"entry_hash"`
}

// AuditTailReport is the structured output of `zqk broker audit tail`.
type AuditTailReport struct {
	ProjectRoot  string           `json:"project_root" yaml:"project_root"`
	LogPath      string           `json:"log_path" yaml:"log_path"`
	Count        int              `json:"count" yaml:"count"`
	TotalMatched int              `json:"total_matched" yaml:"total_matched"`
	Limit        int              `json:"limit" yaml:"limit"`
	Subject      string           `json:"subject,omitempty" yaml:"subject,omitempty"`
	Capability   string           `json:"capability,omitempty" yaml:"capability,omitempty"`
	Since        *time.Time       `json:"since,omitempty" yaml:"since,omitempty"`
	Entries      []AuditTailEntry `json:"entries" yaml:"entries"`
}

func newAuditTailCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewBrokerAuditTailCommandBuilder()
	cmd.RunE = executeAuditTailCmd
	return cmd
}

func executeAuditTailCmd(cmd *cobra.Command, _ []string) error {
	return withBrokerProjectRoot(cmd, func(projectRoot string) error {
		in, err := readAuditTailFlags(cmd)
		if err != nil {
			return err
		}
		report, err := BuildAuditTailReport(projectRoot, in, time.Now().UTC())
		if err != nil {
			return err
		}
		return emitStructuredBrokerReport(cmd, report, func() {
			printAuditTailHuman(cmd, report)
		})
	})
}

func readAuditTailFlags(cmd *cobra.Command) (AuditTailInput, error) {
	limit, err := cmd.Flags().GetInt("limit")
	if err != nil {
		return AuditTailInput{}, err
	}
	subject, err := cmd.Flags().GetString("subject")
	if err != nil {
		return AuditTailInput{}, err
	}
	capability, err := cmd.Flags().GetString("capability")
	if err != nil {
		return AuditTailInput{}, err
	}
	since, err := cmd.Flags().GetString("since")
	if err != nil {
		return AuditTailInput{}, err
	}
	return AuditTailInput{
		Limit:      limit,
		Subject:    subject,
		Capability: capability,
		Since:      since,
	}, nil
}

// parseAuditSince parses a --since filter value as either an RFC3339 timestamp
// or a positive Go duration subtracted from now.
func parseAuditSince(raw string, now time.Time) (*time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == emptyValue {
		return nil, nil
	}
	if ts, err := time.Parse(time.RFC3339Nano, s); err == nil {
		utc := ts.UTC()
		return &utc, nil
	}
	if d, err := time.ParseDuration(s); err == nil {
		if d <= 0 {
			return nil, errfmt.Errorf("invalid --since %q: duration must be positive (for example 1h or 24h); usage: %s",
				raw, paths.CLIUsage("broker", "audit", "tail", "--since", "1h"))
		}
		utc := now.UTC().Add(-d)
		return &utc, nil
	}
	return nil, errfmt.Errorf("invalid --since %q: expected positive Go duration (for example 1h, 24h) or RFC3339 timestamp; usage: %s",
		raw, paths.CLIUsage("broker", "audit", "tail", "--since", "1h"))
}

// BuildAuditTailReport queries the broker audit log and returns the newest matching
// entries in deterministic newest-first order. Fails closed on invalid limit,
// malformed --since, or corrupt JSONL audit log lines.
func BuildAuditTailReport(projectRoot string, in AuditTailInput, now time.Time) (AuditTailReport, error) {
	if in.Limit <= 0 || in.Limit > maxAuditTailLimit {
		return AuditTailReport{}, errfmt.Errorf("invalid --limit %d: must be between 1 and %d; usage: %s",
			in.Limit, maxAuditTailLimit, paths.CLIUsage("broker", "audit", "tail", "--limit", "20"))
	}

	sinceTime, err := parseAuditSince(in.Since, now)
	if err != nil {
		return AuditTailReport{}, err
	}

	subject := strings.TrimSpace(in.Subject)
	capability := strings.TrimSpace(in.Capability)

	auditLog, err := pkgbroker.NewAuditLog(projectRoot)
	if err != nil {
		return AuditTailReport{}, errfmt.Newf("audit log initialization failed").Wrap(err)
	}

	// Query without limit so we obtain all matching entries chronologically, then
	// select the newest `in.Limit` entries in reverse (newest-first) order.
	matched, err := auditLog.Query(pkgbroker.AuditQueryFilter{
		Principal:  subject,
		Capability: capability,
		Since:      sinceTime,
	})
	if err != nil {
		return AuditTailReport{}, errfmt.Newf("query broker audit log; run '%s' to diagnose integrity issues",
			paths.CLIUsage("broker", "audit", "--verify")).Wrap(err)
	}

	total := len(matched)
	take := total
	if take > in.Limit {
		take = in.Limit
	}
	entries := make([]AuditTailEntry, 0, take)
	for i := total - 1; i >= total-take; i-- {
		e := matched[i]
		entries = append(entries, AuditTailEntry{
			Timestamp:  e.Timestamp.UTC(),
			RequestID:  e.RequestID,
			Principal:  e.Principal,
			PersonaRef: e.PersonaRef,
			Role:       e.Role,
			Capability: e.Capability,
			Operation:  e.Operation,
			GrantID:    e.GrantID,
			Decision:   e.Decision,
			Reason:     pkgbroker.RedactCredentials(e.Reason, nil),
			ExitCode:   e.ExitCode,
			DurationMS: e.DurationMS,
			EntryHash:  e.EntryHash,
		})
	}

	return AuditTailReport{
		ProjectRoot:  projectRoot,
		LogPath:      auditLog.Path(),
		Count:        len(entries),
		TotalMatched: total,
		Limit:        in.Limit,
		Subject:      subject,
		Capability:   capability,
		Since:        sinceTime,
		Entries:      entries,
	}, nil
}

func printAuditTailHuman(cmd *cobra.Command, r AuditTailReport) {
	if r.Count == 0 {
		cmd.Println("No broker audit entries found.")
		return
	}
	for _, e := range r.Entries {
		line := e.Timestamp.UTC().Format(time.RFC3339) + "  [" + e.Decision + "]  capability=" + e.Capability +
			" subject=" + nonEmptyOr(e.Principal, "-") + " request_id=" + nonEmptyOr(e.RequestID, "-")
		if e.GrantID != emptyValue {
			line += " grant_id=" + e.GrantID
		}
		if e.Operation != emptyValue {
			line += " op=" + e.Operation
		}
		cmd.Printf("%s exit=%d duration_ms=%d\n", line, e.ExitCode, e.DurationMS)
	}
	cmd.Printf("%d entry/entries shown (of %d matched, limit=%d)\n", r.Count, r.TotalMatched, r.Limit)
}
