package sync

import (
	"bytes"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	systemcmd "github.com/zqk-os/zqk/cmd/zqk/system"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	bldr "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
)

// SyncHooksResult captures the structured outcome of git hook synchronization.
type SyncHooksResult struct {
	DryRun    bool     `json:"dry_run" yaml:"dry_run"`
	Updated   []string `json:"updated,omitempty" yaml:"updated,omitempty"`
	OutOfSync []string `json:"out_of_sync,omitempty" yaml:"out_of_sync,omitempty"`
	Skipped   []string `json:"skipped,omitempty" yaml:"skipped,omitempty"`
	UpToDate  bool     `json:"up_to_date" yaml:"up_to_date"`
	OK        bool     `json:"ok" yaml:"ok"`
	Output    string   `json:"output,omitempty" yaml:"output,omitempty"`
}

type syncHooksOptions struct {
	dryRun        bool
	source        string
	sourceChanged bool
	target        string
	targetChanged bool
	list          bool
	disable       string
	enable        string
	fromBuiltin   bool
	force         bool
}

func newSyncHooksCmd() *cobra.Command {
	return configureSyncSubcommand(bldr.NewSyncHooksCommandBuilder(), runSyncHooks)
}

func runSyncHooks(cmd *cobra.Command, _ []string) error {
	projectRoot, err := resolveSyncProjectRoot(cmd)
	if err != nil {
		return err
	}

	var flags clipkg.FlagBag
	dryRun := flags.Bool(cmd, FlagDryRun)
	source := flags.String(cmd, FlagSource)
	target := flags.String(cmd, FlagTarget)
	listHooks := flags.Bool(cmd, FlagList)
	disableHook := flags.String(cmd, FlagDisable)
	enableHook := flags.String(cmd, FlagEnable)
	fromBuiltin := flags.Bool(cmd, FlagFromBuiltin)
	force := flags.Bool(cmd, FlagForce)
	if err := flags.Err(); err != nil {
		return err
	}

	opts := syncHooksOptions{
		dryRun:        dryRun,
		source:        source,
		sourceChanged: cmd.Flags().Changed(FlagSource),
		target:        target,
		targetChanged: cmd.Flags().Changed(FlagTarget),
		list:          listHooks,
		disable:       disableHook,
		enable:        enableHook,
		fromBuiltin:   fromBuiltin,
		force:         force,
	}

	res, runErr := executeSyncHooks(projectRoot, opts)
	if format := cli.GetFormat(cmd); isStructuredFormat(format) && !listHooks && disableHook == "" && enableHook == "" {
		if fmtErr := writeStructuredSyncOutput(cmd, format, res); fmtErr != nil {
			return fmtErr
		}
		return runErr
	}

	if res.Output != "" {
		cmd.Print(res.Output)
	}
	return runErr
}

func executeSyncHooks(projectRoot string, opts syncHooksOptions) (*SyncHooksResult, error) {
	hookCmd := systemcmd.NewSyncGitHooksCmd()
	var buf bytes.Buffer
	hookCmd.SetOut(&buf)
	hookCmd.SetErr(&buf)

	emptyRes := &SyncHooksResult{DryRun: opts.dryRun}
	setFlag := func(name, val string) error {
		if err := hookCmd.Flags().Set(name, val); err != nil {
			return errfmt.Newf("set hook sync flag %s", name).Wrap(err)
		}
		return nil
	}

	if opts.dryRun {
		if err := setFlag(FlagDryRun, strconv.FormatBool(opts.dryRun)); err != nil {
			return emptyRes, err
		}
	}

	defaultRoot := cli.ResolveProjectRoot(".")
	rootOverride := projectRoot != "" && filepath.Clean(projectRoot) != filepath.Clean(defaultRoot)

	if opts.sourceChanged || rootOverride {
		src := opts.source
		if src == "" {
			src = "tools/git-hooks"
		}
		if !filepath.IsAbs(src) && projectRoot != "" {
			src = filepath.Join(projectRoot, src)
		}
		if err := setFlag(FlagSource, src); err != nil {
			return emptyRes, err
		}
	}
	if opts.targetChanged || rootOverride {
		tgt := opts.target
		if tgt == "" {
			tgt = ".git/hooks"
		}
		if !filepath.IsAbs(tgt) && projectRoot != "" {
			tgt = filepath.Join(projectRoot, tgt)
		}
		if err := setFlag(FlagTarget, tgt); err != nil {
			return emptyRes, err
		}
	}
	if opts.list {
		if err := setFlag(FlagList, "true"); err != nil {
			return emptyRes, err
		}
	}
	if opts.disable != "" {
		if err := setFlag(FlagDisable, opts.disable); err != nil {
			return emptyRes, err
		}
	}
	if opts.enable != "" {
		if err := setFlag(FlagEnable, opts.enable); err != nil {
			return emptyRes, err
		}
	}
	if opts.fromBuiltin {
		if err := setFlag(FlagFromBuiltin, "true"); err != nil {
			return emptyRes, err
		}
	}
	if opts.force {
		if err := setFlag(FlagForce, "true"); err != nil {
			return emptyRes, err
		}
	}

	runErr := hookCmd.RunE(hookCmd, nil)
	output := buf.String()
	res := parseSyncHooksOutput(output, opts.dryRun, runErr == nil)
	return res, runErr
}

func parseSyncHooksOutput(output string, dryRun, ok bool) *SyncHooksResult {
	res := &SyncHooksResult{
		DryRun: dryRun,
		OK:     ok,
		Output: output,
	}
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		switch {
		case strings.Contains(line, "Installed "), strings.Contains(line, "Updated "), strings.Contains(line, "Repaired "):
			res.Updated = append(res.Updated, extractHookName(line))
		case strings.Contains(line, "Hook out of sync:"):
			after := strings.TrimSpace(strings.SplitN(line, "Hook out of sync:", 2)[1])
			fields := strings.Fields(after)
			if len(fields) > 0 {
				res.OutOfSync = append(res.OutOfSync, fields[0])
			}
		case strings.Contains(line, "template is older than this"),
			strings.Contains(line, "template is missing"),
			strings.Contains(line, "template differs from built-in template"):
			if !slices.Contains(res.OutOfSync, "pre-commit") {
				res.OutOfSync = append(res.OutOfSync, "pre-commit")
			}
		case strings.Contains(line, "Skipping "):
			res.Skipped = append(res.Skipped, extractHookName(line))
		}
	}
	res.UpToDate = ok && len(res.Updated) == 0 && len(res.OutOfSync) == 0
	return res
}

func extractHookName(line string) string {
	for _, verb := range []string{"Installed ", "Updated ", "Repaired ", "Skipping "} {
		if idx := strings.Index(line, verb); idx >= 0 {
			rest := strings.TrimSpace(line[idx+len(verb):])
			fields := strings.Fields(rest)
			if len(fields) > 0 {
				return fields[0]
			}
		}
	}
	return line
}
