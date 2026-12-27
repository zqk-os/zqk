package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	mcppkg "github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/when"
	"gopkg.in/yaml.v3"
)

const doctorBudgetBuffer = 30 * time.Second

type mcpOutputWriter struct {
	out io.Writer
	err error
}

func (w *mcpOutputWriter) printf(format string, args ...any) {
	if w.err != nil {
		return
	}
	_, w.err = fmt.Fprintf(w.out, format, args...)
}

func (w *mcpOutputWriter) println(args ...any) {
	if w.err != nil {
		return
	}
	_, w.err = fmt.Fprintln(w.out, args...)
}

// NewDoctorCmd creates the `mcp doctor` diagnostic command (#1342).
func NewDoctorCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewMcpDoctorCommandBuilder()
	cmd.SilenceUsage = true
	cmd.RunE = runDoctor
	return cmd
}

func runDoctor(cmd *cobra.Command, args []string) error {
	var flags clipkg.FlagBag
	host := strings.TrimSpace(flags.String(cmd, "host"))
	probes := flags.Int(cmd, "probes")
	probeTimeout := flags.Duration(cmd, "probe-timeout")
	sideEffects := flags.Bool(cmd, "side-effects")
	format, err := parseMCPReportFormat(cmd, &flags)
	if err != nil {
		return err
	}
	if probes < 0 {
		return errfmt.Errorf("--probes must be >= 0")
	}

	projectRoot := cli.ResolveProjectRoot(".")
	if projectRoot == "" {
		return errfmt.Errorf("%s must be run inside a project (no project root detected)", paths.CLIUsage("mcp", "doctor"))
	}

	var sideEffectCmd []string
	if sideEffects {
		if dashIdx := cmd.ArgsLenAtDash(); dashIdx >= 0 && dashIdx < len(args) {
			sideEffectCmd = args[dashIdx:]
		} else if len(args) > 0 {
			sideEffectCmd = args
		}
		if len(sideEffectCmd) == 0 {
			return errfmt.Errorf("--side-effects requires a command after '--'")
		}
	}

	opts := mcppkg.DoctorOptions{
		ProjectRoot:   projectRoot,
		Host:          host,
		Probes:        probes,
		ProbesSet:     cmd.Flags().Changed("probes"),
		ProbeTimeout:  probeTimeout,
		SideEffects:   sideEffects,
		SideEffectCmd: sideEffectCmd,
	}

	doctorCtx, cancel := resolveDoctorContext(cmd, opts)
	defer cancel()

	report, err := mcppkg.RunDoctor(doctorCtx, opts)
	if err != nil {
		return err
	}

	out := cmd.OutOrStdout()
	handled, wErr := writeStructuredMCPReport(out, format, report, "doctor report")
	if wErr != nil {
		return wErr
	}
	if !handled {
		if rErr := renderDoctorHuman(out, report); rErr != nil {
			return rErr
		}
	}

	if !report.OK {
		return errfmt.Errorf("mcp doctor detected issues (host=%s)", report.Host)
	}
	return nil
}

func parseMCPReportFormat(cmd *cobra.Command, flags *clipkg.FlagBag) (string, error) {
	raw := flags.String(cmd, "format")
	if err := flags.Err(); err != nil {
		return "", err
	}
	format := strings.ToLower(strings.TrimSpace(raw))
	if format == "" {
		return "table", nil
	}
	if format != "table" && format != "human" && format != "json" && format != "yaml" {
		return "", errfmt.Errorf("unsupported --format %q (expected table, json, or yaml)", format)
	}
	return format, nil
}

func writeStructuredMCPReport(out io.Writer, format string, report any, label string) (bool, error) {
	switch format {
	case "json":
		b, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return true, errfmt.Newf("marshal %s", label).Wrap(err)
		}
		if _, writeErr := io.WriteString(out, string(b)+"\n"); writeErr != nil {
			return true, writeErr
		}
		return true, nil
	case "yaml":
		b, err := yaml.Marshal(report)
		if err != nil {
			return true, errfmt.Newf("marshal %s", label).Wrap(err)
		}
		if _, writeErr := out.Write(b); writeErr != nil {
			return true, writeErr
		}
		return true, nil
	default:
		return false, nil
	}
}

func doctorOverallBudget(opts mcppkg.DoctorOptions) time.Duration {
	if opts.SideEffects {
		seTimeout := opts.SideEffectTimeout
		if seTimeout <= 0 {
			seTimeout = mcppkg.DefaultDoctorSideEffectTimeout
		}
		return seTimeout + doctorBudgetBuffer
	}
	probeCount := opts.Probes
	if !opts.ProbesSet && probeCount == 0 {
		probeCount = mcppkg.DefaultDoctorProbes
	}
	probeTimeout := opts.ProbeTimeout
	if probeTimeout <= 0 {
		probeTimeout = mcppkg.DefaultDoctorProbeTimeout
	}
	if probeCount <= 0 {
		return doctorBudgetBuffer
	}
	return time.Duration(probeCount)*probeTimeout + doctorBudgetBuffer
}

// resolveDoctorContext ensures `mcp doctor` is not prematurely cut off by the
// CLI's auto-calculated command deadline (~12s) when running multi-probe checks
// (e.g. `--probes 30`), while still honoring an explicit global `--timeout`
// flag and OS interrupt signals (#1342).
func resolveDoctorContext(cmd *cobra.Command, opts mcppkg.DoctorOptions) (context.Context, context.CancelFunc) {
	parent := cmd.Context()
	if parent == nil {
		parent = context.Background()
	}
	if f := cmd.Flag("timeout"); f != nil && f.Changed {
		return parent, func() {}
	}

	budget := doctorOverallBudget(opts)
	if deadline, hasDeadline := parent.Deadline(); !hasDeadline {
		return context.WithTimeout(parent, budget)
	} else if time.Until(deadline) >= budget {
		return parent, func() {}
	}

	sigCtx, sigCancel := signal.NotifyContext(context.WithoutCancel(parent), os.Interrupt, syscall.SIGTERM)
	ctx, timeoutCancel := context.WithTimeout(sigCtx, budget)
	return ctx, func() {
		timeoutCancel()
		sigCancel()
	}
}

func formatDoctorProbeLine(p mcppkg.DoctorProbeResult) string {
	return when.Result[string]().
		When(func() bool { return p.OK }).
		Then(func() string {
			return fmt.Sprintf("  "+strutil.GlyphPassASCII+" probe #%d: %dms, tools=%d, schema=%dB (~%d tokens) (%s %s)\n",
				p.ProbeIndex, p.DurationMS, p.ToolCount, p.SchemaBytes, p.EstimatedTokens, p.ServerName, p.ServerVersion)
		}).
		OrElseWhen(func() bool { return p.Skipped }).
		Then(func() string {
			return fmt.Sprintf("  "+strutil.GlyphSkipASCII+" probe #%d: %s\n", p.ProbeIndex, p.Error)
		}).
		OrElse(func() string {
			return fmt.Sprintf("  "+strutil.GlyphFailASCII+" probe #%d: %dms, error=%s\n",
				p.ProbeIndex, p.DurationMS, p.Error)
		}).
		Run()
}

func renderDoctorHuman(out io.Writer, r *mcppkg.DoctorReport) error {
	w := &mcpOutputWriter{out: out}
	statusText := "PASS"
	if !r.OK {
		statusText = "FAIL"
	}
	w.printf("MCP Doctor [%s] host=%s root=%s\n", statusText, r.Host, r.ProjectRoot)
	if r.ConfigPath != "" {
		w.printf("Config: %s (server=%s)\n", r.ConfigPath, r.ServerKey)
	}
	if r.ToolCount > 0 || r.SchemaBytes > 0 {
		w.printf("Tools: %d (schema_bytes=%d, estimated_tokens=~%d)\n", r.ToolCount, r.SchemaBytes, r.EstimatedTokens)
	}

	if r.SideEffects != nil {
		se := r.SideEffects
		w.printf("\nSide-Effects Guard: cmd=%q exit=%d watched=%d changes=%d\n",
			strings.Join(se.Command, " "), se.ExitCode, se.WatchedConfigs, len(se.Changes))
		if se.CommandError != "" {
			w.printf("  "+strutil.GlyphFailASCII+" command error: %s\n", se.CommandError)
		}
		for _, ch := range se.Changes {
			w.printf("  "+strutil.GlyphFailASCII+" %s %s (%s)\n", ch.ChangeType, ch.Path, ch.Label)
		}
		if len(se.Changes) == 0 && se.CommandError == "" {
			w.printf("  " + strutil.GlyphPassASCII + " zero host-global config mutations detected\n")
		}
		return w.err
	}

	if len(r.Checks) > 0 {
		w.println("\nChecks:")
		for _, c := range r.Checks {
			w.printf("  [%s] %-26s %s\n", strings.ToUpper(c.Status), c.Name, c.Detail)
		}
	}

	if len(r.Probes) > 0 {
		w.println("\nStdio Handshake Probes:")
		for _, p := range r.Probes {
			w.printf("%s", formatDoctorProbeLine(p))
		}
	}

	if len(r.CrossRootAudit.ForeignProjectPins) > 0 {
		w.println("\nForeign Project Pins:")
		for _, pin := range r.CrossRootAudit.ForeignProjectPins {
			w.printf("  "+strutil.GlyphFailASCII+" %s (%s) -> %s\n", pin.Label, pin.Path, pin.PinnedRoot)
		}
	}

	if len(r.CrossRootAudit.HostGlobalPins) > 0 {
		w.println("\nHost-Global Pins:")
		for _, pin := range r.CrossRootAudit.HostGlobalPins {
			tag := "OTHER"
			if pin.Matches {
				tag = "MATCH"
			}
			w.printf("  [%s] %s (%s) -> %s\n", tag, pin.Label, pin.Path, pin.PinnedRoot)
		}
	}
	return w.err
}
