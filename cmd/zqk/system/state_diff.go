package system

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"

	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/systemcheck/snapshot"
)

// NewStateDiffCmd creates the state-diff command
func NewStateDiffCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"Compare two system state snapshots or a snapshot against live state",
		"Calculate and display the differences between two .csnap files, or between one .csnap file and the current live system state.",
		"",
		"This tool helps visualize administrative velocity and object mutation across time boundaries.",
	).
		AddExample("Diff two csnap files", "%s system state-diff before.csnap after.csnap").
		AddExample("Diff a csnap against current live system state", "%s system state-diff .zqk-state/system-state.csnap").
		ExcludeCommonFlags()

	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSystemStateDiffCommandBuilder(), &cobra.Command{
		Use:  "state-diff <snapshot-a> [snapshot-b]",
		Args: cobra.RangeArgs(1, 2),
		RunE: runStateDiff,
	})

	helpBuilder.ApplyToCommand(cmd)
	cli.AddCommonFlags(cmd)

	cmd.Flags().Bool("brief", false, "Only show counts, do not show detailed field changes")

	return cmd
}

func runStateDiff(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		ctx, secCtx, projectRoot := processorContexts(proc)
		brief := wave9OptionalBoolFlag(cmd, "brief", proc.Logger())

		pathA := resolveStateDiffSnapshotPath(projectRoot, args[0])
		cmd.Printf("Loading snapshot A: %s\n", pathA)
		objsA, err := snapshot.ReadAndExpandSnapshot(pathA)
		if err != nil {
			return errfmt.Newf("failed to read snapshot A").Wrap(err)
		}

		objsB, err := loadStateDiffComparisonObjects(cmd, ctx, secCtx, projectRoot, args)
		if err != nil {
			return err
		}

		added, removed, modified := computeStateDiffEntries(objsA, objsB, brief)
		printStateDiffResults(cmd, len(objsA), len(objsB), added, removed, modified, brief)
		return nil
	})(cmd, args)
}

func resolveStateDiffSnapshotPath(projectRoot, rawPath string) string {
	if filepath.IsAbs(rawPath) {
		return rawPath
	}
	return filepath.Join(projectRoot, rawPath)
}

func loadStateDiffComparisonObjects(
	cmd *cobra.Command,
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	projectRoot string,
	args []string,
) ([]map[string]any, error) {
	if len(args) == 2 {
		pathB := resolveStateDiffSnapshotPath(projectRoot, args[1])
		cmd.Printf("Loading snapshot B: %s\n", pathB)
		objsB, err := snapshot.ReadAndExpandSnapshot(pathB)
		if err != nil {
			return nil, errfmt.Newf("failed to read snapshot B").Wrap(err)
		}
		return objsB, nil
	}

	cmd.Printf("Extracting live system state for comparison...\n")
	sf, err := openWave9StorageFactory(ctx, projectRoot)
	if err != nil {
		return nil, errfmt.Newf("failed to initialize storage").Wrap(err)
	}
	storageProvider := sf.GetStorage()
	if storageProvider == nil {
		return nil, errfmt.Errorf("failed to get storage provider")
	}
	storageCtx := &pkgctx.StorageContext{}

	kinds, kindsErr := stateCommitKindsForProject(projectRoot)
	if kindsErr != nil {
		cmd.Printf("Warning: could not resolve state commit kinds: %v\n", kindsErr)
	}
	var objsB []map[string]any
	for _, kind := range kinds {
		filter := storage.ListFilter{Kind: kind}
		result, listErr := storageProvider.List(context.Background(), secCtx, storageCtx, filter) // Background: request-or-shutdown derived
		if listErr == nil && len(result.Objects) > 0 {
			objsB = append(objsB, result.Objects...)
		}
	}
	return objsB, nil
}

func indexStateDiffObjectsByID(objs []map[string]any) map[string]map[string]any {
	byID := make(map[string]map[string]any, len(objs))
	for _, obj := range objs {
		if id := objects.GetString(obj, objects.FieldKeyID); id != "" {
			byID[id] = obj
		}
	}
	return byID
}

func computeStateDiffEntries(objsA, objsB []map[string]any, brief bool) (added, removed, modified []string) {
	mapA := indexStateDiffObjectsByID(objsA)
	mapB := indexStateDiffObjectsByID(objsB)

	for id, objB := range mapB {
		objA, exists := mapA[id]
		if !exists {
			kind := objects.GetString(objB, objects.FieldKeyKind)
			added = append(added, fmt.Sprintf("+ %s (%s)", id, kind))
			continue
		}
		match, diffs := compareObjects(objA, objB, nil)
		if !match {
			kind := objects.GetString(objB, objects.FieldKeyKind)
			modStr := fmt.Sprintf("~ %s (%s)", id, kind)
			if !brief {
				diffKeys := make([]string, 0, len(diffs))
				for k := range diffs {
					diffKeys = append(diffKeys, k)
				}
				sort.Strings(diffKeys)
				for _, k := range diffKeys {
					modStr += fmt.Sprintf("\n    %s: %s", k, diffs[k])
				}
			}
			modified = append(modified, modStr)
		}
	}

	for id, objA := range mapA {
		if _, exists := mapB[id]; !exists {
			kind := objects.GetString(objA, objects.FieldKeyKind)
			removed = append(removed, fmt.Sprintf("- %s (%s)", id, kind))
		}
	}

	sort.Strings(added)
	sort.Strings(removed)
	sort.Strings(modified)
	return added, removed, modified
}

func printStateDiffResults(cmd *cobra.Command, countA, countB int, added, removed, modified []string, brief bool) {
	cmd.Printf("\n=== Diff Results ===\n")
	cmd.Printf("Objects in A: %d\n", countA)
	cmd.Printf("Objects in B: %d\n", countB)
	cmd.Printf("\nSummary: %d added, %d removed, %d modified\n", len(added), len(removed), len(modified))

	if len(added) > 0 && !brief {
		cmd.Printf("\n[Added Objects]\n")
		for _, s := range added {
			cmd.Println(s)
		}
	}
	if len(removed) > 0 && !brief {
		cmd.Printf("\n[Removed Objects]\n")
		for _, s := range removed {
			cmd.Println(s)
		}
	}
	if len(modified) > 0 {
		cmd.Printf("\n[Modified Objects]\n")
		for _, s := range modified {
			cmd.Println(s)
		}
	}
}
