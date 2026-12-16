// Package refactorcmd implements `zqk refactor` and `zqk impact`, the CLI surface
// of the native AST refactor and impact engine in pkg/refactor.
package refactorcmd

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	bldr "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/refactor"
	"github.com/zqk-os/zqk/pkg/strutil"
	"gopkg.in/yaml.v3"
)

const (
	formatJSON  = "json"
	formatYAML  = "yaml"
	formatTable = "table"

	flagApply  = "apply"
	flagDir    = "dir"
	flagLang   = "lang"
	flagFormat = "format"

	errFormatUnsupported = "unsupported --format %q (use json, yaml or table)"
	errDirRequired       = "--dir must not be blank"
	errActionUnsupported = "unsupported --action %q (use replace or append)"
	tableMinWidth        = 0
	tableTabWidth        = 2
	tablePadding         = 2
	jsonIndent           = "  "
)

// ImpactSummary is the blast-radius rollup for a symbol.
type ImpactSummary struct {
	Declarations int      `json:"declarations" yaml:"declarations"`
	References   int      `json:"references" yaml:"references"`
	CallSites    int      `json:"call_sites" yaml:"call_sites"`
	Files        []string `json:"files" yaml:"files"`
	FileCount    int      `json:"file_count" yaml:"file_count"`
}

// ImpactReport is the structured output of `zqk impact`.
type ImpactReport struct {
	*refactor.ImpactResult `yaml:",inline"`
	BlastRadius            ImpactSummary `json:"blast_radius" yaml:"blast_radius"`
}

// ErrorEnvelope is emitted on stdout (json/yaml) when an operation fails with a typed diagnostic.
type ErrorEnvelope struct {
	Error refactor.Diagnostic `json:"error" yaml:"error"`
}

// NewRefactorCmd creates the `refactor` command group (rename, move, edit).
func NewRefactorCmd() *cobra.Command {
	cmd := bldr.NewRefactorCommandBuilder()
	cmd.AddCommand(newRenameCmd(), newMoveCmd(), newEditCmd())
	return cmd
}

// NewImpactCmd creates the top-level `impact` command.
func NewImpactCmd() *cobra.Command {
	cmd := bldr.NewImpactCommandBuilder()
	cmd.RunE = runImpact
	return cmd
}

func newRenameCmd() *cobra.Command {
	cmd := bldr.NewRefactorRenameCommandBuilder()
	cmd.RunE = runRename
	return cmd
}

func newMoveCmd() *cobra.Command {
	cmd := bldr.NewRefactorMoveCommandBuilder()
	cmd.RunE = runMove
	return cmd
}

func newEditCmd() *cobra.Command {
	cmd := bldr.NewRefactorEditCommandBuilder()
	cmd.RunE = runEdit
	return cmd
}

type commonOpts struct {
	root   string
	lang   string
	format string
	apply  bool
}

func readCommon(cmd *cobra.Command) (commonOpts, error) {
	var o commonOpts
	var fb clipkg.FlagBag
	dir := fb.String(cmd, flagDir)
	o.lang = fb.String(cmd, flagLang)
	o.format = fb.String(cmd, flagFormat)
	if f := cmd.Flags().Lookup(flagApply); f != nil {
		o.apply = fb.Bool(cmd, flagApply)
	}
	if err := fb.Err(); err != nil {
		return o, err
	}
	if err := strutil.ErrorOnBlank(dir, errDirRequired); err != nil {
		return o, err
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return o, err
	}
	o.root = abs
	o.format = strings.ToLower(strings.TrimSpace(o.format))
	if o.format == "" {
		o.format = formatJSON
	}
	switch o.format {
	case formatJSON, formatYAML, formatTable:
	default:
		return o, fmt.Errorf(errFormatUnsupported, o.format)
	}
	return o, nil
}

func readCommonAndStringFlags(cmd *cobra.Command, keys ...string) (commonOpts, []string, error) {
	o, err := readCommon(cmd)
	if err != nil {
		return o, nil, err
	}
	var fb clipkg.FlagBag
	vals := make([]string, len(keys))
	for i, key := range keys {
		vals[i] = fb.String(cmd, key)
	}
	if err := fb.Err(); err != nil {
		return o, nil, err
	}
	return o, vals, nil
}

func runRename(cmd *cobra.Command, args []string) error {
	o, vals, err := readCommonAndStringFlags(cmd, "decl-file", "kind")
	if err != nil {
		return err
	}
	plan, err := refactor.DefaultRegistry().ExecuteRename(cmd.Context(), refactor.RenameRequest{
		Root: o.root, Symbol: args[0], NewName: args[1], DeclFile: vals[0],
		SymbolKind: vals[1], Language: o.lang, Apply: o.apply,
	})
	return finishPlan(cmd, o, plan, err)
}

func runMove(cmd *cobra.Command, args []string) error {
	o, _, err := readCommonAndStringFlags(cmd)
	if err != nil {
		return err
	}
	plan, err := refactor.DefaultRegistry().ExecuteMove(cmd.Context(), refactor.MoveRequest{
		Root: o.root, Symbol: args[0], FromFile: args[1], ToFile: args[2],
		Language: o.lang, Apply: o.apply,
	})
	return finishPlan(cmd, o, plan, err)
}

func runEdit(cmd *cobra.Command, args []string) error {
	o, vals, err := readCommonAndStringFlags(cmd, "action", "target", "template")
	if err != nil {
		return err
	}
	action := strings.ToLower(strings.TrimSpace(vals[0]))
	switch refactor.EditAction(action) {
	case refactor.EditActionReplace, refactor.EditActionAppend:
	default:
		return fmt.Errorf(errActionUnsupported, action)
	}
	plan, err := refactor.DefaultRegistry().ExecuteEdit(cmd.Context(), refactor.EditRequest{
		Root: o.root, Language: o.lang, Apply: o.apply,
		Edits: []refactor.EditInstruction{{
			File: args[0], Action: refactor.EditAction(action), Target: vals[1],
			Template: vals[2],
		}},
	})
	return finishPlan(cmd, o, plan, err)
}

func runImpact(cmd *cobra.Command, args []string) error {
	o, vals, err := readCommonAndStringFlags(cmd, "decl-path")
	if err != nil {
		return err
	}
	res, err := refactor.DefaultRegistry().AnalyzeImpact(cmd.Context(), refactor.ImpactRequest{
		Root: o.root, Symbol: args[0], DeclPath: vals[0], Language: o.lang,
	})
	if err != nil {
		return failWithDiagnostic(cmd, o, err)
	}
	report := &ImpactReport{ImpactResult: res, BlastRadius: summarizeImpact(res)}
	out := cmd.OutOrStdout()
	if o.format == formatTable {
		return renderImpactTable(out, report)
	}
	return renderStructured(out, o.format, report)
}

func summarizeImpact(res *refactor.ImpactResult) ImpactSummary {
	seen := map[string]struct{}{}
	collect := func(ms []refactor.Match) {
		for _, m := range ms {
			seen[m.File] = struct{}{}
		}
	}
	collect(res.Declarations)
	collect(res.References)
	collect(res.CallSites)
	files := make([]string, 0, len(seen))
	for f := range seen {
		files = append(files, f)
	}
	sort.Strings(files)
	return ImpactSummary{
		Declarations: len(res.Declarations),
		References:   len(res.References),
		CallSites:    len(res.CallSites),
		Files:        files,
		FileCount:    len(files),
	}
}

func finishPlan(cmd *cobra.Command, o commonOpts, plan *refactor.Plan, err error) error {
	if err != nil {
		return failWithDiagnostic(cmd, o, err)
	}
	out := cmd.OutOrStdout()
	if o.format == formatTable {
		return renderPlanTable(out, plan)
	}
	return renderStructured(out, o.format, plan)
}

// failWithDiagnostic prints a typed diagnostic envelope (json/yaml) and returns the
// original typed error so the process exits non-zero.
func failWithDiagnostic(cmd *cobra.Command, o commonOpts, err error) error {
	diag := refactor.ToDiagnostic(err)
	if o.format != formatTable {
		if renderErr := renderStructured(cmd.OutOrStdout(), o.format, ErrorEnvelope{Error: diag}); renderErr != nil {
			cmd.SilenceUsage = true
			return fmt.Errorf("%w (render diagnostic: %v)", err, renderErr)
		}
	}
	cmd.SilenceUsage = true
	return err
}

func renderStructured(w io.Writer, format string, v any) error {
	if format == formatYAML {
		data, err := yaml.Marshal(v)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", jsonIndent)
	return enc.Encode(v)
}

func newTable(w io.Writer) *tabwriter.Writer {
	return tabwriter.NewWriter(w, tableMinWidth, tableTabWidth, tablePadding, ' ', 0)
}

func renderPlanTable(w io.Writer, p *refactor.Plan) error {
	mode := "dry-run"
	if p.Applied {
		mode = "applied"
	}
	fmt.Fprintf(w, "%s %s (%s, root %s)\n", p.Language, p.Operation, mode, p.Root)
	tw := newTable(w)
	fmt.Fprintln(tw, "FILE\tKIND\tDESCRIPTION")
	for _, c := range p.Changes {
		fmt.Fprintf(tw, "%s\t%s\t%s\n", c.File, c.Kind, c.Description)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	for _, c := range p.Changes {
		if c.DiffPreview != "" {
			fmt.Fprintf(w, "\n--- %s\n%s\n", c.File, c.DiffPreview)
		}
	}
	for _, d := range p.Diagnostics {
		fmt.Fprintf(w, "%s [%s] %s\n", d.Severity, d.Code, d.Message)
	}
	return nil
}

func renderImpactTable(w io.Writer, r *ImpactReport) error {
	fmt.Fprintf(w, "impact of %s (%s): %d declaration(s), %d reference(s), %d call site(s) across %d file(s)\n",
		r.Symbol, r.Language, r.BlastRadius.Declarations, r.BlastRadius.References,
		r.BlastRadius.CallSites, r.BlastRadius.FileCount)
	tw := newTable(w)
	fmt.Fprintln(tw, "ROLE\tLOCATION\tCONTENT")
	row := func(role string, ms []refactor.Match) {
		for _, m := range ms {
			fmt.Fprintf(tw, "%s\t%s:%d:%d\t%s\n", role, m.File, m.Line, m.Column, strings.TrimSpace(m.Content))
		}
	}
	row("declaration", r.Declarations)
	row("reference", r.References)
	row("call", r.CallSites)
	return tw.Flush()
}
