package matrix

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/verification/matrix"
)

type matrixInventoryOutput struct {
	TotalUniqueLiterals int                     `json:"total_unique_literals" yaml:"total_unique_literals"`
	DuplicateCount      int                     `json:"duplicate_count" yaml:"duplicate_count"`
	DuplicatesOnly      bool                    `json:"duplicates_only" yaml:"duplicates_only"`
	Duplicates          []*matrix.LiteralRecord `json:"duplicates" yaml:"duplicates"`
	Literals            []*matrix.LiteralRecord `json:"literals,omitempty" yaml:"literals,omitempty"`
}

// NewMatrixInventoryCmd creates the matrix inventory CLI command.
func NewMatrixInventoryCmd() *cobra.Command {
	builder := clipkg.NewCommandBuilder("inventory")
	builder.WithShort("Inspect the repository-wide string literal inventory and deduplication status")
	builder.WithLong(`Queries the Global String Literal Inventory to detect duplicated literals across
the codebase. Identifies strings violating the single-occurrence tolerance policy (>=2 occurrences).`)
	builder.WithRunE(runMatrixInventory)

	cmd := builder.Build()
	cmd.Example = paths.RewriteCanonicalCLIInvocations(`  zqk matrix inventory
  zqk matrix inventory --duplicates-only
  zqk matrix inventory --all
  zqk matrix inventory -f json`)
	cmd.Flags().Bool("duplicates-only", true, "Show only string literals with >= 2 occurrences")
	cmd.Flags().Bool("all", false, "Show all recorded string literals")
	cmd.Flags().Bool("json", false, "Output literal inventory in JSON format")
	cmd.Flags().StringP("format", "f", "table", "Output format: table | json | yaml")
	return cmd
}

func runMatrixInventory(cmd *cobra.Command, _ []string) error {
	projectRoot, err := resolveProjectRoot(cmd)
	if err != nil {
		return err
	}

	var flags clipkg.FlagBag
	duplicatesOnly := flags.Bool(cmd, "duplicates-only")
	showAll := flags.Bool(cmd, "all")
	if err := flags.Err(); err != nil {
		return err
	}
	if showAll {
		duplicatesOnly = false
	}
	formatNorm, err := resolveMatrixOutputFormat(cmd)
	if err != nil {
		return err
	}

	invPath := filepath.Join(projectRoot, paths.ProjectDataDir, "literal_inventory.json")
	inv, err := matrix.NewLiteralInventory(invPath)
	if err != nil {
		return errfmt.Errorf("failed to load literal inventory: %w", err)
	}

	total := inv.TotalCount()
	dups := inv.FindDuplicates()
	if dups == nil {
		dups = []*matrix.LiteralRecord{}
	}

	out := cmd.OutOrStdout()

	if formatNorm == "json" || formatNorm == "yaml" || formatNorm == "yml" {
		payload := matrixInventoryOutput{
			TotalUniqueLiterals: total,
			DuplicateCount:      len(dups),
			DuplicatesOnly:      duplicatesOnly,
			Duplicates:          dups,
		}
		if !duplicatesOnly {
			allRecs := make([]*matrix.LiteralRecord, 0, len(inv.Literals))
			for _, rec := range inv.Literals {
				allRecs = append(allRecs, rec)
			}
			sort.Slice(allRecs, func(i, j int) bool {
				return allRecs[i].Literal < allRecs[j].Literal
			})
			payload.Literals = allRecs
		}
		if formatNorm == "json" {
			data, err := json.MarshalIndent(payload, "", "  ")
			if err != nil {
				return errfmt.Errorf("failed to format json: %w", err)
			}
			fmt.Fprintln(out, string(data))
			return nil
		}
		data, err := yaml.Marshal(payload)
		if err != nil {
			return errfmt.Errorf("failed to format yaml: %w", err)
		}
		fmt.Fprint(out, string(data))
		return nil
	}

	fmt.Fprintln(out, "================================================================================")
	fmt.Fprintln(out, "  Global String Literal Inventory & Deduplication Report")
	fmt.Fprintln(out, "================================================================================")
	fmt.Fprintf(out, "Total Unique Literals Indexed : %d\n", total)
	fmt.Fprintf(out, "Deduplication Violations (N>=2): %d\n", len(dups))
	fmt.Fprintln(out, "--------------------------------------------------------------------------------")

	if len(dups) == 0 && duplicatesOnly {
		fmt.Fprintln(out, strutil.GlyphSuccess+" Zero duplicate string literals found. Repository conforms to single-occurrence policy.")
		fmt.Fprintln(out, "================================================================================")
		return nil
	}

	if duplicatesOnly {
		fmt.Fprintln(out, "Violating Literals (Require extraction to package constants):")
		for i, rec := range dups {
			fmt.Fprintf(out, "\n[%d] %q (Count: %d)\n", i+1, rec.Literal, rec.Count)
			for _, loc := range rec.Locations {
				fmt.Fprintf(out, "     - %s:%d\n", loc.Path, loc.Line)
			}
		}
	}

	fmt.Fprintln(out, "================================================================================")
	return nil
}
