package system

import (
	"fmt"

	"github.com/fatih/color"
	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	clicontext "github.com/zqk-os/zqk/pkg/cliapp/context"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// NewVetConfigCmd creates the vet-config command using the generated builder
func NewVetConfigCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(clipkg.NewCommandBuilder("vet-config").WithShort("Validate workspace and brand configuration files").Build(), &cobra.Command{Use: "vet-config"})
	cli.BindAsyncProgress(cmd, runVetConfig)
	return cmd
}

// runVetConfig executes the vet-config command
func runVetConfig(cmd *cobra.Command, args []string) error {
	projectRoot := cli.ResolveProjectRoot(".")
	if projectRoot == "" {
		return fmt.Errorf("project root not found")
	}

	issues := 0
	if err := cli.WriteOutput(cmd, []byte(color.New(color.FgCyan, color.Bold).Sprint("Vetting Configuration State...\n"))); err != nil {
		return err
	}

	// 1. Check brand settings
	settingsPath := clicontext.BrandSettingsPath(projectRoot)
	if _, err := fileutil.Stat(settingsPath); err != nil {
		if writeErr := cli.WriteOutput(cmd, []byte(color.New(color.FgRed).Sprintf("✗ Missing critical brand settings file: %s\n", settingsPath))); writeErr != nil {
			return writeErr
		}
		issues++
	} else {
		if _, _, err := clicontext.LoadBrandSettingsFromFile(settingsPath); err != nil {
			if writeErr := cli.WriteOutput(cmd, []byte(color.New(color.FgRed).Sprintf("✗ Invalid brand settings file: %s (%v)\n", settingsPath, err))); writeErr != nil {
				return writeErr
			}
			issues++
		} else {
			if writeErr := cli.WriteOutput(cmd, []byte(color.New(color.FgGreen).Sprintf("✓ Brand settings valid: %s\n", settingsPath))); writeErr != nil {
				return writeErr
			}
		}
	}

	// Add other critical files as needed here.

	if issues > 0 {
		return fmt.Errorf("found %d configuration issues", issues)
	}

	return cli.WriteOutput(cmd, []byte(color.New(color.FgGreen, color.Bold).Sprint("\nConfiguration state is clean.\n")))
}
