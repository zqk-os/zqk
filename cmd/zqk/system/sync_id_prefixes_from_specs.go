package system

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/flagutil"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"gopkg.in/yaml.v3"
)

type syncIDPrefixesFromSpecsReport struct {
	DryRun         bool               `json:"dry_run" yaml:"dry_run"`
	SpecsDir       string             `json:"specs_dir" yaml:"specs_dir"`
	ConfigFile     string             `json:"config_file" yaml:"config_file"`
	TotalSpecs     int                `json:"total_specs" yaml:"total_specs"`
	PrefixUpdates  int                `json:"prefix_updates" yaml:"prefix_updates"`
	SynonymUpdates int                `json:"synonym_updates" yaml:"synonym_updates"`
	Details        []syncPrefixDetail `json:"details,omitempty" yaml:"details,omitempty"`
}

type syncPrefixDetail struct {
	Ontology string   `json:"ontology" yaml:"ontology"`
	Type     string   `json:"type" yaml:"type"` // "prefix" or "synonym"
	Action   string   `json:"action" yaml:"action"`
	From     []string `json:"from" yaml:"from"`
	To       []string `json:"to" yaml:"to"`
}

// NewSyncIDPrefixesFromSpecsCmd builds the admin-only sync-id-prefixes-from-specs command.
func NewSyncIDPrefixesFromSpecsCmd() *cobra.Command {
	builder := clipkg.NewCommandBuilder("sync-id-prefixes-from-specs")
	builder.WithShort("Sync and reconcile ID prefixes in configuration with object specifications")
	help := clipkg.DynamicHelpBuilder("Sync and reconcile ID prefixes in configuration with object specifications")
	help.WithDescriptionLines(
		"Synchronize and reconcile object ID prefixes in kernel configuration",
		"against definitions parsed from schema and object specifications.",
	)
	builder.WithHelpBuilder(help)
	builder.AddBoolFlag("apply", "", false, "Apply changes")
	builder.AddBoolFlag("dry-run", "", false, "Dry run mode")
	builder.AddStringFlag("specs-dir", "", "", "Directory with object specs")
	builder.AddStringFlag("config-file", "", "", "Path to config file")
	builder.WithCommonFlags(false, nil)
	cmd := builder.Build()
	cli.RequireSession(cmd, false)
	cli.AddCommonFlags(cmd)
	cmd.Args = cobra.NoArgs
	cmd.RunE = runSyncIDPrefixesFromSpecs
	return cmd
}

func runSyncIDPrefixesFromSpecs(cmd *cobra.Command, _ []string) error {
	root := cli.ResolveProjectRoot(".")
	if root == emptyValue {
		return errfmt.Errorf("project root not found")
	}

	specsDir := flagutil.String(cmd, "specs-dir")
	configFile := flagutil.String(cmd, "config-file")
	dryRun := flagutil.Bool(cmd, "dry-run")
	apply := flagutil.Bool(cmd, "apply")

	if specsDir == emptyValue {
		specsDir = paths.ProcessInternalObjectSpecsDir
	}
	if configFile == emptyValue {
		configFile = filepath.Join(root, paths.ProcessInternalConfigsDir, paths.IdPrefixesConfigFile)
	}

	specsDir = toAbs(root, specsDir)
	configFile = toAbs(root, configFile)

	cfg, err := validation.LoadIDPrefixesConfig(configFile)
	if err != nil {
		return errfmt.Newf("failed to load ID prefixes config").Wrap(err)
	}
	if cfg.KindToPrefixes == nil {
		cfg.KindToPrefixes = make(map[string][]string)
	}
	if cfg.KindToSynonyms == nil {
		cfg.KindToSynonyms = make(map[string][]string)
	}

	loader := objects.NewSpecLoader(specsDir)
	ontologies, err := loader.DiscoverOntologies()
	if err != nil {
		return errfmt.Newf("failed to discover ontologies").Wrap(err)
	}

	rep := syncIDPrefixesFromSpecsReport{
		DryRun:     dryRun || !apply,
		SpecsDir:   specsDir,
		ConfigFile: configFile,
		TotalSpecs: len(ontologies),
	}

	syncIDPrefixesFromLoadedSpecs(loader, ontologies, cfg.KindToPrefixes, cfg.KindToSynonyms, &rep)

	if rep.PrefixUpdates == 0 && rep.SynonymUpdates == 0 {
		return outputSyncIDPrefixesReport(cmd, rep)
	}

	if !rep.DryRun {
		if err := persistSyncedIDPrefixesConfig(configFile, cfg); err != nil {
			return err
		}
	}

	return outputSyncIDPrefixesReport(cmd, rep)
}

func syncIDPrefixesFromLoadedSpecs(
	loader *objects.SpecLoader,
	ontologies []string,
	kindToPrefixes map[string][]string,
	kindToSynonyms map[string][]string,
	rep *syncIDPrefixesFromSpecsReport,
) {
	for _, ontology := range ontologies {
		spec, err := loader.LoadSpec(ontology)
		if err != nil {
			continue // Skip invalid specs
		}

		if len(spec.IDPrefixes) > 0 {
			existing := kindToPrefixes[ontology]
			if !slices.Equal(existing, spec.IDPrefixes) {
				rep.Details = append(rep.Details, syncPrefixDetail{
					Ontology: ontology,
					Type:     "prefix",
					Action:   "update",
					From:     existing,
					To:       spec.IDPrefixes,
				})
				kindToPrefixes[ontology] = spec.IDPrefixes
				rep.PrefixUpdates++
			}
		}

		if len(spec.IDSynonyms) > 0 {
			existing := kindToSynonyms[ontology]
			if !slices.Equal(existing, spec.IDSynonyms) {
				rep.Details = append(rep.Details, syncPrefixDetail{
					Ontology: ontology,
					Type:     "synonym",
					Action:   "update",
					From:     existing,
					To:       spec.IDSynonyms,
				})
				kindToSynonyms[ontology] = spec.IDSynonyms
				rep.SynonymUpdates++
			}
		}
	}
}

func persistSyncedIDPrefixesConfig(configFile string, cfg any) error {
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return errfmt.Newf("failed to marshal config").Wrap(err)
	}

	output := []byte("$schema: \"../../../" + paths.CLICommandSpecsDir + "/schemas/id_prefixes_config.schema.json\"\n\n" + string(data))
	if err := fileutil.WriteSecureFile(configFile, output); err != nil {
		return errfmt.Newf("failed to write config file").Wrap(err)
	}
	validation.ResetGlobalIDPrefixesConfig()
	return nil
}

func outputSyncIDPrefixesReport(cmd *cobra.Command, rep syncIDPrefixesFromSpecsReport) error {
	switch cli.GetFormat(cmd) {
	case cli.FormatJSON, cli.FormatJSONL, cli.FormatYAML:
		return cli.FormatOutput(cmd, rep)
	default:
		var b strings.Builder
		b.WriteString("sync-id-prefixes-from-specs\n")
		b.WriteString("---------------------------\n")
		fmt.Fprintf(&b, "dry_run: %v\n", rep.DryRun)
		fmt.Fprintf(&b, "config_file: %s\n", rep.ConfigFile)
		fmt.Fprintf(&b, "total_specs_scanned: %d\n", rep.TotalSpecs)
		fmt.Fprintf(&b, "prefix_updates: %d\n", rep.PrefixUpdates)
		fmt.Fprintf(&b, "synonym_updates: %d\n", rep.SynonymUpdates)

		if len(rep.Details) > 0 {
			b.WriteString("\nChanges:\n")
			for _, d := range rep.Details {
				fmt.Fprintf(&b, "  - %s (%s): %v -> %v\n", d.Ontology, d.Type, d.From, d.To)
			}
			if rep.DryRun {
				b.WriteString("\nApply:\n")
				b.WriteString(paths.RewriteCanonicalCLIInvocations("  zqk system sync-id-prefixes-from-specs --apply --dry-run=false\n"))
			}
		} else {
			b.WriteString("\nNo changes detected.\n")
		}
		return cli.WriteOutput(cmd, []byte(b.String()))
	}
}
