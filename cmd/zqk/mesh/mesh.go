package mesh

import (
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/federation"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
)

// NewMeshCmd creates the mesh command group
func NewMeshCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewMeshCommandBuilder()

	cmd.AddCommand(NewMarketCmd())
	cmd.AddCommand(NewAdvertiseCmd())
	cmd.AddCommand(NewLeaseCmd())
	cmd.AddCommand(NewQuorumCmd())
	cmd.AddCommand(NewReconcileCmd())

	return cmd
}

func resolveLocalKernelID(projectRoot string) (string, error) {
	return federation.ResolveKernelID(projectRoot)
}

// meshKindSpecInstalled reports whether a spec YAML for kind exists under <projectRoot>/.zqk/specs.
func meshKindSpecInstalled(projectRoot, kind string) bool {
	if projectRoot == "" || kind == "" {
		return false
	}
	specsRoot := filepath.Join(projectRoot, paths.ProjectDataDir, "specs")
	targetYAML := kind + ".yaml"
	targetYML := kind + ".yml"
	found := false
	if walkErr := filepath.WalkDir(specsRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			logging.LogSwallowedError(err)
			return nil
		}
		name := d.Name()
		if strings.EqualFold(name, targetYAML) || strings.EqualFold(name, targetYML) {
			found = true
			return fs.SkipAll
		}
		return nil
	}); walkErr != nil {
		logging.LogSwallowedError(walkErr)
	}
	return found
}
