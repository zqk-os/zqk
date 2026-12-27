package bundle

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/bundle"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cliapp "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/strutil"
)

var bundleListHeaders = []string{"NAME", "LANGUAGE", "VERSION", "DESCRIPTION"}

// NewBundleCmd returns the root 'bundle' command suite.
func NewBundleCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewBundleCommandBuilder(), &cobra.Command{})

	cmd.AddCommand(newListCmd())
	cmd.AddCommand(newInfoCmd())
	cmd.AddCommand(newInstallCmd())
	cmd.AddCommand(newRemoveCmd())
	cmd.AddCommand(newValidateCmd())
	cmd.AddCommand(newVerifyCmd())

	return cmd
}

func resolveRoot(cmd *cobra.Command) string {
	root, err := cliapp.ResolveCommandProjectRoot(cmd)
	if err != nil || root == "" {
		root = cliapp.ResolveProjectRoot(".")
	}
	if root == "" {
		root = "."
	}
	return root
}

func openBundleContext(cmd *cobra.Command) (*bundle.Registry, string, error) {
	format := ""
	if cmd.Flags().Lookup("format") != nil {
		var err error
		format, err = cmd.Flags().GetString("format")
		if err != nil {
			return nil, "", err
		}
	}
	return bundle.NewRegistry(resolveRoot(cmd)), format, nil
}

func newListCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewBundleListCommandBuilder(), &cobra.Command{
		RunE: func(cmd *cobra.Command, args []string) error {
			reg, format, err := openBundleContext(cmd)
			if err != nil {
				return err
			}
			bundles, err := reg.ListInstalled()
			if err != nil {
				return err
			}

			switch format {
			case "json":
				return cliapp.WriteJSON(cmd.OutOrStdout(), bundles)
			case "yaml":
				return cliapp.WriteYAML(cmd.OutOrStdout(), bundles)
			default:
				if len(bundles) == 0 {
					fmt.Fprintln(cmd.OutOrStdout(), "No language bundles currently installed in this workspace.")
					return nil
				}
				rows := make([][]string, len(bundles))
				for i, b := range bundles {
					rows[i] = []string{b.Name, b.Language, b.Version, b.Description}
				}
				return strutil.Table{Headers: bundleListHeaders, Rows: rows, Separator: strutil.WideColumnSeparator}.Render(cmd.OutOrStdout())
			}
		},
	})
	return cmd
}

func newInfoCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewBundleInfoCommandBuilder(), &cobra.Command{
		RunE: func(cmd *cobra.Command, args []string) error {
			reg, format, err := openBundleContext(cmd)
			if err != nil {
				return err
			}
			b, err := reg.Get(args[0])
			if err != nil {
				return err
			}

			if format == "yaml" {
				return cliapp.WriteYAML(cmd.OutOrStdout(), b)
			}
			return cliapp.WriteJSON(cmd.OutOrStdout(), b)
		},
	})
	return cmd
}

func newInstallCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewBundleAddCommandBuilder(), &cobra.Command{
		RunE: func(cmd *cobra.Command, args []string) error {
			file, err := cmd.Flags().GetString("file")
			if err != nil {
				return err
			}
			if file == "" {
				return fmt.Errorf("--file flag is required")
			}
			m, err := bundle.LoadManifestFile(file)
			if err != nil {
				return fmt.Errorf("load manifest: %w", err)
			}

			root := resolveRoot(cmd)
			reg := bundle.NewRegistry(root)
			if err := reg.Install(m); err != nil {
				return fmt.Errorf("install bundle: %w", err)
			}

			fmt.Fprintf(cmd.OutOrStdout(), strutil.GlyphSuccess+" Language bundle %q (%s v%s) installed successfully.\n", m.Name, m.Language, m.Version)
			return nil
		},
	})
	return cmd
}

func newRemoveCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewBundleRemoveCommandBuilder(), &cobra.Command{
		RunE: func(cmd *cobra.Command, args []string) error {
			root := resolveRoot(cmd)
			reg := bundle.NewRegistry(root)
			if err := reg.Remove(args[0]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), strutil.GlyphSuccess+" Language bundle %q uninstalled.\n", args[0])
			return nil
		},
	})
	return cmd
}
