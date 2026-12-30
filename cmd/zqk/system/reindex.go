package system

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// NewReindexCmd creates a command to rebuild missing or stale .index and .hashes
// files from existing CAS YAML files without running system init.
func NewReindexCmd() *cobra.Command {
	var kind string
	var dryRun bool

	cmdLong := fmt.Sprintf(`Rebuild missing or stale .<kind>.index and .<kind>.hashes files by scanning
existing content-addressed YAML files under %s/.
Does not seed starter objects, install policies, or modify any CAS YAML files.

Examples:
  # Rebuild .index and .hashes for all kinds under %s/
  %s system reindex
  # Rebuild .index and .hashes for a single kind
  %s system reindex --kind backlog_item
  # Preview without writing files
  %s system reindex --dry-run`,
		paths.ProcessDir, paths.ProcessDir, paths.CLICommandName, paths.CLICommandName, paths.CLICommandName)

	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSystemReindexCommandBuilder(), &cobra.Command{
		Use:   "reindex",
		Short: "Rebuild .index and .hashes files from existing CAS YAML without re-init",
		Long:  cmdLong,
	})
	cli.RequireSession(cmd, false)
	cli.BindAsyncProgress(cmd, func(cmd *cobra.Command, _ []string) error {
		projectRoot, err := resolveSystemCASProjectRoot(cmd)
		if err != nil {
			return err
		}
		return runSystemReindex(cmd, projectRoot, strings.TrimSpace(kind), dryRun)
	})
	cmd.Flags().StringVar(&kind, "kind", "", "Rebuild .index and .hashes for this object kind only (default: all existing kinds)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Scan CAS YAML files and report counts without writing .index or .hashes")
	cli.AddCommonFlags(cmd)
	return cmd
}

func resolveSystemCASProjectRoot(cmd *cobra.Command) (string, error) {
	projectRoot, err := resolveCommandProjectRoot(cmd)
	if err != nil {
		projectRoot = ProjectRootOrResolve("")
	}
	if projectRoot == emptyValue {
		return "", cli.Guard(cmd).Require(false, "project root not found (run from repo root or set ZQK_PROJECT_ROOT)").Return()
	}
	return projectRoot, nil
}

type reindexTarget struct {
	kind    string
	kindDir string
}

type reindexSummary struct {
	DryRun       bool                              `json:"dry_run"`
	KindsCount   int                               `json:"kinds_count"`
	TotalIndexed int                               `json:"total_indexed"`
	TotalHashes  int                               `json:"total_hashes"`
	CorruptCount int                               `json:"corrupt_count"`
	Results      []*storage.RebuildKindIndexResult `json:"results"`
}

func runSystemReindex(cmd *cobra.Command, projectRoot, kind string, dryRun bool) error {
	processDir := filepath.Join(projectRoot, paths.ProcessDir)
	if _, statErr := fileutil.Stat(processDir); statErr != nil {
		return cli.Guard(cmd).Err(errfmt.Newf("process directory %s not found; nothing to reindex", processDir).Wrap(statErr)).Return()
	}

	targets, err := resolveReindexTargets(processDir, kind)
	if err != nil {
		return cli.Guard(cmd).Err(err).Return()
	}

	summary := reindexSummary{
		DryRun:  dryRun,
		Results: make([]*storage.RebuildKindIndexResult, 0, len(targets)),
	}
	var corruptErrors []string
	ctx := cmd.Context()

	for _, target := range targets {
		res, rebuildErr := storage.RebuildCASKindIndexAndHashes(ctx, target.kindDir, target.kind, dryRun)
		if res != nil {
			summary.Results = append(summary.Results, res)
			summary.TotalIndexed += res.IndexedCount
			summary.TotalHashes += res.HashesCount
			summary.CorruptCount += len(res.CorruptFiles)
		}
		if rebuildErr != nil {
			corruptErrors = append(corruptErrors, rebuildErr.Error())
		}
	}
	summary.KindsCount = len(summary.Results)

	if err := writeReindexOutput(cmd, summary); err != nil {
		return cli.Guard(cmd).Err(err).Return()
	}
	if len(corruptErrors) > 0 {
		return cli.Guard(cmd).Err(errfmt.Errorf("reindex completed with %d error(s): %s", len(corruptErrors), strings.Join(corruptErrors, "; "))).Return()
	}
	return nil
}

func resolveReindexTargets(processDir, kind string) ([]reindexTarget, error) {
	if kind != emptyValue {
		dirName := objects.GetDirectoryFromKind(kind)
		if dirName == emptyValue {
			return nil, errfmt.Errorf("unknown object kind %q", kind)
		}
		return []reindexTarget{{
			kind:    kind,
			kindDir: filepath.Join(processDir, dirName),
		}}, nil
	}

	entries, err := fileutil.ReadDir(processDir)
	if err != nil {
		return nil, errfmt.Newf("read process directory %s", processDir).Wrap(err)
	}
	targets := make([]reindexTarget, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		k := objects.GetKindFromDirectory(entry.Name())
		if k == emptyValue {
			continue
		}
		targets = append(targets, reindexTarget{
			kind:    k,
			kindDir: filepath.Join(processDir, entry.Name()),
		})
	}
	sort.Slice(targets, func(i, j int) bool {
		return targets[i].kind < targets[j].kind
	})
	return targets, nil
}

func writeReindexOutput(cmd *cobra.Command, summary reindexSummary) error {
	if formatFlag, err := cmd.Flags().GetString("format"); err == nil && strings.EqualFold(strings.TrimSpace(formatFlag), "json") {
		payload, marshalErr := json.MarshalIndent(summary, "", "  ")
		if marshalErr != nil {
			return marshalErr
		}
		return cli.WriteOutput(cmd, append(payload, '\n'))
	}
	prefix := "Reindexed"
	if summary.DryRun {
		prefix = "DRY RUN: would reindex"
	}
	msg := fmt.Sprintf("%s %d kind(s): %d object mapping(s), %d hash entry(ies), %d corrupt file(s)\n",
		prefix, summary.KindsCount, summary.TotalIndexed, summary.TotalHashes, summary.CorruptCount)
	return cli.WriteOutput(cmd, []byte(msg))
}
