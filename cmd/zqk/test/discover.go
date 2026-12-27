package test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	bldr "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/testdiscovery"
	"gopkg.in/yaml.v3"
)

type discoverOptions struct {
	langFilter   string
	syncToKernel bool
	dryRun       bool
	incremental  bool
	workers      int
	verbose      bool
	format       string
}

// NewDiscoverCmd creates the `zqk test discover` command.
func NewDiscoverCmd() *cobra.Command {
	cmd := bldr.NewTestDiscoverCommandBuilder()
	cmd.RunE = cli.WithProcessor(runDiscoverCmd)
	return cmd
}

func parseDiscoverOptions(cmd *cobra.Command) (discoverOptions, error) {
	var flags clipkg.FlagBag
	opts := discoverOptions{
		langFilter:   flags.String(cmd, "lang"),
		syncToKernel: flags.Bool(cmd, "sync"),
		dryRun:       flags.Bool(cmd, "dry-run"),
		incremental:  flags.Bool(cmd, "incremental"),
		workers:      flags.Int(cmd, "workers"),
		verbose:      flags.Bool(cmd, "verbose"),
		format:       flags.String(cmd, "format"),
	}
	if err := flags.Err(); err != nil {
		return discoverOptions{}, err
	}
	return opts, nil
}

func parseDiscoverLanguages(langFilter string) []string {
	if langFilter == "" {
		return nil
	}
	var languages []string
	for _, l := range strings.Split(langFilter, ",") {
		l = strings.TrimSpace(l)
		if l != "" {
			languages = append(languages, l)
		}
	}
	return languages
}

func resolveDiscoverPaths(projectRoot string, args []string) []string {
	if len(args) == 0 {
		return []string{"."}
	}
	paths := append([]string(nil), args...)
	for i, p := range paths {
		if filepath.IsAbs(p) {
			rel, err := filepath.Rel(projectRoot, p)
			if err == nil && !strings.HasPrefix(rel, "..") {
				paths[i] = rel
			}
		}
	}
	return paths
}

func runDiscoverCmd(cmd *cobra.Command, args []string, proc *cli.Processor) error {
	clipkg.ResetTimeout()

	opts, err := parseDiscoverOptions(cmd)
	if err != nil {
		return err
	}

	discoveryOpts := testdiscovery.DiscoveryOptions{
		ProjectRoot: proc.ProjectRoot(),
		Paths:       resolveDiscoverPaths(proc.ProjectRoot(), args),
		Languages:   parseDiscoverLanguages(opts.langFilter),
		Workers:     opts.workers,
		Incremental: opts.incremental,
	}

	start := time.Now()
	engine := testdiscovery.NewEngine()
	ctx := cmd.Context()

	targets, err := engine.Discover(ctx, discoveryOpts)
	if err != nil {
		return errfmt.Newf("test discovery failed").Wrap(err)
	}
	duration := time.Since(start)

	out := cmd.OutOrStdout()
	switch strings.ToLower(strings.TrimSpace(opts.format)) {
	case "json":
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(targets)
	case "yaml":
		enc := yaml.NewEncoder(out)
		return enc.Encode(targets)
	case "markdown", "md":
		_, writeErr := fmt.Fprint(out, testdiscovery.FormatDiscoveredTargetsMarkdown(targets))
		return writeErr
	}

	renderDiscoveredTargetsTable(out, discoveryOpts.ProjectRoot, targets, duration, opts.verbose)

	if opts.syncToKernel && !opts.dryRun {
		syncDiscoveredTargetsToKernel(ctx, out, proc, engine, targets)
	}

	return nil
}

func renderDiscoveredTargetsTable(out io.Writer, projectRoot string, targets []testdiscovery.DiscoveredTarget, duration time.Duration, verbose bool) {
	fmt.Fprintf(out, "🔍 Discovered %d test target(s) across %s in %v\n\n",
		len(targets), projectRoot, duration.Round(time.Millisecond))

	// Group by language in deterministic alphabetical order
	byLang := make(map[string][]testdiscovery.DiscoveredTarget)
	for _, t := range targets {
		byLang[t.Language] = append(byLang[t.Language], t)
	}
	langs := make([]string, 0, len(byLang))
	for lang := range byLang {
		langs = append(langs, lang)
	}
	sort.Strings(langs)

	for _, lang := range langs {
		list := byLang[lang]
		fmt.Fprintf(out, "── %s (%d tests) ──\n", strings.ToUpper(lang), len(list))
		for _, t := range list {
			fmt.Fprintf(out, "  • %s:%d  [%s]\n", t.Path, t.Line, t.Function)
			if verbose {
				if len(t.CriteriaRefs) > 0 {
					fmt.Fprintf(out, "      Criteria: %s\n", strings.Join(t.CriteriaRefs, ", "))
				}
				if len(t.Tags) > 0 {
					fmt.Fprintf(out, "      Tags: %s\n", strings.Join(t.Tags, ", "))
				}
				if t.ExecutionCommand != "" {
					fmt.Fprintf(out, "      Cmd: %s\n", t.ExecutionCommand)
				}
			}
		}
		fmt.Fprintln(out)
	}
}

func syncDiscoveredTargetsToKernel(ctx context.Context, out io.Writer, proc *cli.Processor, engine *testdiscovery.Engine, targets []testdiscovery.DiscoveredTarget) {
	fmt.Fprintf(out, "⚡ Synchronizing %d test_case object(s) to Knowledge Kernel CAS...\n", len(targets))
	sp := proc.Storage()
	secCtx := proc.SecurityContext()

	createdCount := 0
	for _, target := range targets {
		tcObj, err := engine.GenerateTestCaseObject(target, proc.ProjectRoot())
		if err != nil {
			continue
		}
		id := objects.GetString(tcObj, objects.FieldKeyID)
		if id == "" {
			continue
		}
		exists, existsErr := sp.Exists(ctx, secCtx, id)
		if existsErr != nil {
			logDashboardBestEffort("check discovered test_case existence", existsErr)
			continue
		}
		if !exists {
			if createErr := sp.Create(ctx, secCtx, tcObj); createErr == nil {
				createdCount++
			}
		}
	}
	fmt.Fprintf(out, strutil.GlyphSuccess+" Successfully synchronized %d new test_case object(s) to CAS.\n", createdCount)
}
