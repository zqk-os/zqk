package agent

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/agentonboard"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/vendorregistry"
	"github.com/zqk-os/zqk/pkg/zqksession"
)

// newHostHookCmds builds the agent-host hook settings commands (#3571).
func newHostHookCmds() []*cobra.Command {
	cmds := []*cobra.Command{
		clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewAgentHookListCommandBuilder(), &cobra.Command{RunE: runAgentHookList}),
		clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewAgentHookShowCommandBuilder(), &cobra.Command{RunE: runAgentHookShow}),
		clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewAgentHookAddCommandBuilder(), &cobra.Command{RunE: hostHookEditRunE(agentonboard.HostHookActionAdd)}),
		clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewAgentHookRemoveCommandBuilder(), &cobra.Command{RunE: hostHookEditRunE(agentonboard.HostHookActionRemove)}),
		clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewAgentHookEnableCommandBuilder(), &cobra.Command{RunE: hostHookEditRunE(agentonboard.HostHookActionEnable)}),
		clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewAgentHookDisableCommandBuilder(), &cobra.Command{RunE: hostHookEditRunE(agentonboard.HostHookActionDisable)}),
		clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewAgentHookDoctorCommandBuilder(), &cobra.Command{RunE: runAgentHookDoctor}),
	}
	for _, c := range cmds {
		cli.RequireSession(c, false)
		cli.RequireStorage(c, false)
	}
	return cmds
}

// hostHookVendorList resolves --vendor (aliases allowed) to managed hosts; "" means all.
func hostHookVendorList(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return agentonboard.HostHookVendors(), nil
	}
	canonical := vendorregistry.Normalize(raw)
	for _, v := range agentonboard.HostHookVendors() {
		if v == canonical {
			return []string{v}, nil
		}
	}
	return nil, errfmt.Errorf("--vendor %q is not a managed agent host (want %s)", raw, strings.Join(agentonboard.HostHookVendors(), ", "))
}

func hostHookPaths(cmd *cobra.Command) (agentonboard.HostHookPaths, error) {
	root := ""
	if ctx := cli.GetContext(cmd); ctx != nil {
		root = ctx.ProjectRoot
	}
	if root == "" {
		root = cli.ResolveProjectRoot(".")
	}
	if root == "" {
		return agentonboard.HostHookPaths{}, errfmt.Errorf("project root not found")
	}
	home, err := fileutil.UserHomeDir()
	if err != nil {
		return agentonboard.HostHookPaths{}, errfmt.Errorf("resolve home directory: %w", err)
	}
	return agentonboard.HostHookPaths{ProjectRoot: root, HomeDir: home}, nil
}

func isStructuredHostHookFormat(cmd *cobra.Command) bool {
	switch cli.GetFormat(cmd) {
	case cli.FormatJSON, cli.FormatYAML, cli.FormatJSONL:
		return true
	default:
		return false
	}
}

// emitHostHookOutput writes data for structured formats, otherwise the text body.
func emitHostHookOutput(cmd *cobra.Command, data any, text func() ([]byte, error)) error {
	if isStructuredHostHookFormat(cmd) {
		return cli.FormatOutput(cmd, data)
	}
	body, err := text()
	if err != nil {
		return err
	}
	return cli.WriteOutput(cmd, body)
}

// tabulate renders the tab-separated lines written by render as aligned columns.
// A line without tabs ends the column block, as it did under text/tabwriter.
func tabulate(render func(w io.Writer)) func() ([]byte, error) {
	return func() ([]byte, error) {
		var buf strings.Builder
		render(&buf)
		if buf.Len() == 0 {
			return nil, nil
		}
		lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
		rows := make([][]string, len(lines))
		for i, line := range lines {
			rows[i] = strings.Split(line, "\t")
		}
		return []byte(strutil.Table{Rows: rows}.String()), nil
	}
}

type hostHookCmdInput struct {
	vendors []string
	scope   string
	verbose bool
	paths   agentonboard.HostHookPaths
}

// readHostHookCmdInput reads --vendor (plus --scope and -v when defined) and, when
// withPaths is set, resolves the project and home directories.
func readHostHookCmdInput(cmd *cobra.Command, withPaths bool) (hostHookCmdInput, error) {
	var flags clipkg.FlagBag
	var in hostHookCmdInput
	vendorFlag := flags.StringTrimmed(cmd, "vendor")
	if cmd.Flags().Lookup("scope") != nil {
		in.scope = flags.StringTrimmed(cmd, "scope")
	}
	if cmd.Flags().Lookup(cli.FlagVerbose) != nil {
		in.verbose = flags.Bool(cmd, cli.FlagVerbose)
	}
	if err := flags.Err(); err != nil {
		return in, err
	}
	vendors, err := hostHookVendorList(vendorFlag)
	if err != nil {
		return in, err
	}
	in.vendors = vendors
	if withPaths {
		in.paths, err = hostHookPaths(cmd)
	}
	return in, err
}

// HostHookListOutput is the `agent hook list` payload.
type HostHookListOutput struct {
	Hooks  []agentonboard.HostHookCatalogEntry `json:"hooks" yaml:"hooks"`
	Events map[string][]string                 `json:"events" yaml:"events"`
}

func runAgentHookList(cmd *cobra.Command, _ []string) error {
	in, err := readHostHookCmdInput(cmd, false)
	if err != nil {
		return err
	}
	out := HostHookListOutput{Hooks: []agentonboard.HostHookCatalogEntry{}, Events: map[string][]string{}}
	for _, v := range in.vendors {
		out.Hooks = append(out.Hooks, agentonboard.HostHookCatalog(v)...)
		out.Events[v] = agentonboard.HostHookKnownEvents(v)
	}
	return emitHostHookOutput(cmd, out, tabulate(func(w io.Writer) {
		fmt.Fprintln(w, "VENDOR\tNAME\tEVENT\tMATCHER\tRUNS\tDESCRIPTION")
		for _, e := range out.Hooks {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\tagent hook %s\t%s\n", e.Vendor, e.Name, e.Event, dashIfEmpty(e.Matcher), e.Subcommand, e.Description)
		}
		fmt.Fprintln(w)
		for _, v := range in.vendors {
			fmt.Fprintf(w, "%s events: %s\n", v, strings.Join(out.Events[v], ", "))
		}
	}))
}

func dashIfEmpty(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// HostHookShowOutput is the `agent hook show` payload.
type HostHookShowOutput struct {
	ProjectRoot string                        `json:"project_root" yaml:"project_root"`
	Sources     []agentonboard.HostHookSource `json:"sources" yaml:"sources"`
}

func runAgentHookShow(cmd *cobra.Command, _ []string) error {
	in, err := readHostHookCmdInput(cmd, true)
	if err != nil {
		return err
	}
	sources, err := agentonboard.LoadHostHooks(in.paths, in.vendors)
	if err != nil {
		return err
	}
	out := HostHookShowOutput{ProjectRoot: in.paths.ProjectRoot, Sources: []agentonboard.HostHookSource{}}
	for _, s := range sources {
		if in.scope == "" || s.Scope == in.scope {
			out.Sources = append(out.Sources, s)
		}
	}
	return emitHostHookOutput(cmd, out, tabulate(func(w io.Writer) {
		for _, s := range out.Sources {
			renderHostHookSource(w, s, in.verbose)
		}
	}))
}

func renderHostHookSource(w io.Writer, s agentonboard.HostHookSource, verbose bool) {
	label := s.Vendor + " " + s.Scope + " " + s.File
	if s.CompatOf != "" {
		label += " (" + s.CompatOf + " file, loaded for compatibility)"
	}
	label += ":"
	switch {
	case !s.Exists:
		fmt.Fprintf(w, "%s not present\n", label)
		return
	case s.Error != "":
		fmt.Fprintf(w, "%s ERROR: %s\n", label, s.Error)
	default:
		fmt.Fprintf(w, "%s %d handler(s)\n", label, len(s.Handlers))
	}
	if s.DisableAllHooks {
		fmt.Fprintln(w, "  disableAllHooks: true (the host skips every hook)")
	}
	if len(s.EnvKeys) > 0 {
		fmt.Fprintf(w, "  env keys (values hidden): %s\n", strings.Join(s.EnvKeys, ", "))
	}
	for _, h := range s.Handlers {
		fmt.Fprintf(w, "  %s\t%s\t%s\t%s\t%s\n", hostHookEventLabel(h), dashIfEmpty(h.Name), hostHookState(h), hostHookTimeoutLabel(h), hostHookCommandLabel(h, verbose))
	}
}

func hostHookEventLabel(h agentonboard.HostHookHandler) string {
	if h.Matcher == "" {
		return h.Event
	}
	return h.Event + " [" + h.Matcher + "]"
}

func hostHookState(h agentonboard.HostHookHandler) string {
	if h.Disabled {
		return "disabled"
	}
	return "enabled"
}

func hostHookTimeoutLabel(h agentonboard.HostHookHandler) string {
	if h.Timeout == nil {
		return "no timeout"
	}
	return fmt.Sprintf("timeout %gs", *h.Timeout)
}

const hostHookCommandPreview = 96

func hostHookCommandLabel(h agentonboard.HostHookHandler, verbose bool) string {
	if verbose {
		return h.Command
	}
	if h.Summary != "" {
		return h.Summary
	}
	return hostHookCommandTruncation.Apply(h.Command, hostHookCommandPreview)
}

var hostHookCommandTruncation = strutil.Truncation{Marker: strutil.EllipsisASCII, Bytes: true}

// HostHookEditOutput is the add/remove/enable/disable payload.
type HostHookEditOutput struct {
	*agentonboard.HostHookEditPlan `yaml:",inline"`
	DryRun                         bool `json:"dry_run" yaml:"dry_run"`
	Applied                        bool `json:"applied" yaml:"applied"`
}

func hostHookEditRunE(action string) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		in, err := readHostHookCmdInput(cmd, true)
		if err != nil {
			return err
		}
		req, dryRun, err := hostHookEditRequestFromFlags(cmd, action, in, args)
		if err != nil {
			return err
		}
		plan, err := agentonboard.PlanHostHookEdit(in.paths, req)
		if err != nil {
			return err
		}
		out := HostHookEditOutput{HostHookEditPlan: plan, DryRun: dryRun}
		if !dryRun && plan.Changed {
			if err := authorizeHostHookWrites(cmd.Context(), in.paths.ProjectRoot, plan); err != nil {
				return err
			}
			if err := agentonboard.ApplyHostHookEdit(plan); err != nil {
				return err
			}
			out.Applied = true
		}
		return emitHostHookOutput(cmd, out, func() ([]byte, error) { return []byte(renderHostHookEdit(out)), nil })
	}
}

func hostHookEditRequestFromFlags(cmd *cobra.Command, action string, in hostHookCmdInput, args []string) (agentonboard.HostHookEditRequest, bool, error) {
	if len(in.vendors) != 1 {
		return agentonboard.HostHookEditRequest{}, false, errfmt.Errorf("--vendor is required (want %s)", strings.Join(agentonboard.HostHookVendors(), ", "))
	}
	var flags clipkg.FlagBag
	req := agentonboard.HostHookEditRequest{
		Action:  action,
		Vendor:  in.vendors[0],
		Scope:   in.scope,
		Event:   flags.StringTrimmed(cmd, "event"),
		Matcher: flags.String(cmd, "matcher"),
		Command: flags.String(cmd, "command"),
	}
	dryRun := flags.Bool(cmd, "dry-run")
	if cmd.Flags().Lookup("hook-timeout") != nil {
		req.Timeout = float64(flags.Int(cmd, "hook-timeout"))
	}
	if len(args) == 1 {
		req.Name = strings.TrimSpace(args[0])
	}
	return req, dryRun, flags.Err()
}

func renderHostHookEdit(out HostHookEditOutput) string {
	var b strings.Builder
	target := out.Name
	if target == "" {
		target = hostHookEventLabelFor(out.Event, out.Matcher)
	}
	switch {
	case !out.Changed:
		fmt.Fprintf(&b, "%s %s (%s %s): no change", out.Action, target, out.Vendor, out.Scope)
		if out.Note != "" {
			fmt.Fprintf(&b, ", %s", out.Note)
		}
		b.WriteString("\n")
	case out.DryRun:
		fmt.Fprintf(&b, "dry run: %s %s (%s %s) would change %d file(s); nothing written\n", out.Action, target, out.Vendor, out.Scope, len(out.Changes))
		for _, c := range out.Changes {
			b.WriteString(c.Diff)
		}
	default:
		var files []string
		for _, c := range out.Changes {
			files = append(files, c.File)
		}
		fmt.Fprintf(&b, "%s %s (%s %s): updated %s\n", out.Action, target, out.Vendor, out.Scope, strings.Join(files, ", "))
	}
	return b.String()
}

func hostHookEventLabelFor(event, matcher string) string {
	return hostHookEventLabel(agentonboard.HostHookHandler{Event: event, Matcher: matcher})
}

// authorizeHostHookWrites applies the pre-edit protected-path contract to agent
// processes: a CLI write to a protected settings file needs the same live grant an
// Edit tool call would.
func authorizeHostHookWrites(ctx context.Context, root string, plan *agentonboard.HostHookEditPlan) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if !zqksession.IsAgentProcess(ctx) {
		return nil
	}
	var rels []string
	for _, c := range plan.Changes {
		if c.Scope != agentonboard.HostHookScopeUser {
			rels = append(rels, c.File)
		}
	}
	if len(rels) == 0 {
		return nil
	}
	patterns, err := guard.LoadProtectedPaths(root)
	if err != nil {
		return errfmt.Errorf("protected-path config unreadable (fail-closed): %w", err)
	}
	account := resolveHookAccountID(root, nil)
	session := resolveHookSessionID("", root)
	for _, rel := range rels {
		if matched, pattern := guard.MatchProtectedPath(rel, patterns); matched && pattern != "" {
			if _, err := guard.AuthorizeProtectedWrite(root, rel, account, session, time.Now().UTC()); err != nil {
				return err
			}
		}
	}
	return nil
}

func runAgentHookDoctor(cmd *cobra.Command, _ []string) error {
	in, err := readHostHookCmdInput(cmd, true)
	if err != nil {
		return err
	}
	report, err := agentonboard.DiagnoseHostHooks(agentonboard.HostHookDoctorOptions{Paths: in.paths, Vendors: in.vendors})
	if err != nil {
		return err
	}
	for _, msg := range zqksession.DetectSeatBindingAmbiguities(in.paths.ProjectRoot) {
		report.Findings = append(report.Findings, agentonboard.HostHookFinding{
			Code:     "ambiguous_seat_binding",
			Severity: "error",
			Vendor:   "zqk",
			Summary:  "ambiguous seat session binding",
			Message:  msg,
		})
	}
	if err := emitHostHookOutput(cmd, report, tabulate(func(w io.Writer) { renderHostHookDoctor(w, report) })); err != nil {
		return err
	}
	if n := len(report.Findings); n > 0 {
		return errfmt.Errorf("agent hook doctor: %d finding(s)", n)
	}
	return nil
}

func renderHostHookDoctor(w io.Writer, r *agentonboard.HostHookDoctorReport) {
	if len(r.Findings) == 0 {
		fmt.Fprintf(w, "no problems found in %d source(s), %d handler(s)\n", r.Sources, r.Handlers)
		return
	}
	fmt.Fprintln(w, "SEVERITY\tVENDOR\tCODE\tWHERE\tPROBLEM")
	for _, f := range r.Findings {
		where := strings.Join(f.Files, ", ")
		if f.Event != "" {
			where += " " + hostHookEventLabelFor(f.Event, f.Matcher)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", f.Severity, f.Vendor, f.Code, where, f.Message)
	}
	fmt.Fprintf(w, "\n%d finding(s) in %d source(s), %d handler(s)\n", len(r.Findings), r.Sources, r.Handlers)
}
