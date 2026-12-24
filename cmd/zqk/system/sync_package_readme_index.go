package system

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/packagereadme"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	syncPackageReadmeIndexResultSchema = "zqk_system_sync_package_readme_index_result_v1"
	goModMarkerFile                    = "go.mod"
)

// SyncPackageReadmeIndexResult is the structured FormatOutput payload.
type SyncPackageReadmeIndexResult struct {
	Schema      string   `json:"schema" yaml:"schema"`
	DryRun      bool     `json:"dry_run" yaml:"dry_run"`
	Target      string   `json:"target" yaml:"target"`
	Updated     []string `json:"updated,omitempty" yaml:"updated,omitempty"`
	WouldUpdate []string `json:"would_update,omitempty" yaml:"would_update,omitempty"`
	Unchanged   []string `json:"unchanged,omitempty" yaml:"unchanged,omitempty"`
	NextSteps   []string `json:"next_steps,omitempty" yaml:"next_steps,omitempty"`
}

// NewSyncPackageReadmeIndexCmd wires system sync-package-readme-index.
func NewSyncPackageReadmeIndexCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSystemSyncPackageReadmeIndexCommandBuilder()
	cli.RequireSession(cmd, false)
	cli.RequireStorage(cmd, false)
	cmd.RunE = runSyncPackageReadmeIndex
	return cmd
}

func runSyncPackageReadmeIndex(cmd *cobra.Command, _ []string) error {
	dryRun, err := cmd.Flags().GetBool("dry-run")
	if err != nil {
		return err
	}
	target, err := cmd.Flags().GetString("target")
	if err != nil {
		return err
	}
	targets, err := packagereadme.NormalizeTargets([]string{target})
	if err != nil {
		return cli.Guard(cmd).Err(err).Return()
	}

	projectRoot := resolveSyncPackageReadmeRoot()
	if projectRoot == emptyValue {
		return cli.Guard(cmd).Require(false, "project root not found (run from repo root or set ZQK_PROJECT_ROOT)").Return()
	}
	if err := validatePackageCatalogRoot(projectRoot, targets); err != nil {
		return cli.Guard(cmd).Err(err).Return()
	}

	res, err := packagereadme.Sync(projectRoot, packagereadme.SyncOptions{
		Targets: targets,
		DryRun:  dryRun,
	})
	if err != nil {
		return cli.Guard(cmd).Err(errfmt.Newf("sync-package-readme-index").Wrap(err)).Return()
	}

	out := &SyncPackageReadmeIndexResult{
		Schema:      syncPackageReadmeIndexResultSchema,
		DryRun:      res.DryRun,
		Target:      strings.Join(targets, ","),
		Updated:     res.Updated,
		WouldUpdate: res.WouldUpdate,
		Unchanged:   res.Unchanged,
	}
	if dryRun && len(res.WouldUpdate) > 0 {
		out.NextSteps = []string{
			fmt.Sprintf("Re-run without --dry-run to rewrite: %s", paths.CLIUsage("system", "sync-package-readme-index")),
			"Verify with: zqk-vet -suite docs",
		}
	}

	format := cli.GetFormat(cmd)
	if format == cli.FormatJSON || format == cli.FormatYAML || format == cli.FormatJSONL {
		return cli.FormatOutput(cmd, out)
	}
	return cli.WriteOutput(cmd, []byte(formatSyncPackageReadmeIndexHuman(out)))
}

func formatSyncPackageReadmeIndexHuman(res *SyncPackageReadmeIndexResult) string {
	var b strings.Builder
	mode := "applied"
	if res.DryRun {
		mode = "dry-run"
	}
	fmt.Fprintf(&b, "Package README catalog sync (%s) target=%s\n", mode, res.Target)
	if len(res.WouldUpdate) > 0 {
		b.WriteString("Would update:\n")
		for _, p := range res.WouldUpdate {
			b.WriteString("  • " + p + "\n")
		}
	}
	if len(res.Updated) > 0 {
		b.WriteString("Updated:\n")
		for _, p := range res.Updated {
			b.WriteString("  • " + p + "\n")
		}
	}
	if len(res.Unchanged) > 0 {
		b.WriteString("Unchanged:\n")
		for _, p := range res.Unchanged {
			b.WriteString("  • " + p + "\n")
		}
	}
	for _, step := range res.NextSteps {
		b.WriteString("Next: " + step + "\n")
	}
	return b.String()
}

// resolveSyncPackageReadmeRoot resolves the active git worktree/checkout root
// from the current working directory before falling back to the seated kernel
// project root (POL-AGENT-KERNEL-ROOT-BINDING-001 three-plane separation).
func resolveSyncPackageReadmeRoot() string {
	if cwd, err := os.Getwd(); err == nil {
		if checkoutRoot := findCheckoutRoot(cwd); checkoutRoot != emptyValue {
			return checkoutRoot
		}
	}
	return ProjectRootOrResolve("")
}

func findCheckoutRoot(startDir string) string {
	dir := strings.TrimSpace(startDir)
	if dir == emptyValue {
		return emptyValue
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	for {
		if !isIgnoredCheckoutRoot(dir) && hasCheckoutMarker(dir) {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return emptyValue
		}
		dir = parent
	}
}

func hasCheckoutMarker(dir string) bool {
	if _, err := fileutil.Stat(filepath.Join(dir, paths.GitWorktreeMetadataEntry)); err == nil {
		return true
	}
	info, err := fileutil.Stat(filepath.Join(dir, goModMarkerFile))
	return err == nil && !info.IsDir()
}

func isIgnoredCheckoutRoot(dir string) bool {
	clean := filepath.Clean(dir)
	if clean == string(filepath.Separator) || clean == "." {
		return true
	}
	if isPathOrAncestor(clean, os.TempDir()) {
		return true
	}
	if home, err := os.UserHomeDir(); err == nil && home != emptyValue {
		if matchesPathOrSymlink(clean, home) {
			return true
		}
	}
	return false
}

func isPathOrAncestor(candidate, target string) bool {
	if matchesPathOrSymlink(candidate, target) {
		return true
	}
	for _, root := range uniqueResolvedPaths(target) {
		for p := root; p != filepath.Dir(p); p = filepath.Dir(p) {
			if candidate == p {
				return true
			}
		}
	}
	return false
}

func uniqueResolvedPaths(target string) []string {
	cleanTarget := filepath.Clean(target)
	if et, err := filepath.EvalSymlinks(cleanTarget); err == nil {
		evalTarget := filepath.Clean(et)
		if evalTarget != cleanTarget {
			return []string{cleanTarget, evalTarget}
		}
	}
	return []string{cleanTarget}
}

func matchesPathOrSymlink(candidate, target string) bool {
	cleanTarget := filepath.Clean(target)
	if candidate == cleanTarget {
		return true
	}
	evalCand := candidate
	if ec, err := filepath.EvalSymlinks(candidate); err == nil {
		evalCand = filepath.Clean(ec)
	}
	evalTarget := cleanTarget
	if et, err := filepath.EvalSymlinks(cleanTarget); err == nil {
		evalTarget = filepath.Clean(et)
	}
	return evalCand == evalTarget || candidate == evalTarget || evalCand == cleanTarget
}

func validatePackageCatalogRoot(root string, targets []string) error {
	found := false
	for _, target := range targets {
		baseDir := filepath.Join(root, target)
		info, err := fileutil.Lstat(baseDir)
		if err != nil {
			if fileutil.IsNotExist(err) {
				continue
			}
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errfmt.Errorf("refusing symlinked package catalog directory %s", baseDir)
		}
		if !info.IsDir() {
			return errfmt.Errorf("%s is not a directory", baseDir)
		}
		found = true
	}
	if !found {
		return errfmt.Errorf("no package catalog directory (%s) found under %s", strings.Join(targets, ", "), root)
	}
	return nil
}
