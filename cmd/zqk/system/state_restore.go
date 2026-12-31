package system

import (
	"context"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"

	"github.com/zqk-os/zqk/pkg/paths"
	"gopkg.in/yaml.v3"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/authcred"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/kernelcas"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// NewStateRestoreCmd creates the state-restore command
func NewStateRestoreCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"Restore the Knowledge Kernel state from a compressed artifact",
		"Expands a state snapshot (.csnap) and writes it back to the process directory.",
		"",
		"This enforces the policy of treating the compressed snapshot as the",
		"only committable artifact, allowing full system restoration from it.",
	).
		AddExample("Restore system state", "%s system state-restore").
		ExcludeCommonFlags()

	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSystemStateRestoreCommandBuilder(), &cobra.Command{
		Use:  "state-restore",
		RunE: runStateRestore,
	})

	helpBuilder.ApplyToCommand(cmd)
	cli.AddCommonFlags(cmd)
	if cmd.Flags().Lookup("input") == nil {
		cmd.Flags().String("input", filepath.Join(paths.DefaultProjectStateDir, "system-state.csnap"), "Path to read the compressed snapshot")
	}
	if cmd.Flags().Lookup(cli.FlagDryRun) == nil {
		cmd.Flags().Bool(cli.FlagDryRun, false, "Preview created, updated, skipped, and conflicting objects without modifying storage")
	}
	if f := cmd.Flags().Lookup("on-conflict"); f != nil {
		f.DefValue = string(storage.ConflictPolicySkip)
		if err := f.Value.Set(string(storage.ConflictPolicySkip)); err != nil {
			logging.LogSwallowedError(err)
		}
	} else {
		cmd.Flags().String("on-conflict", string(storage.ConflictPolicySkip), "Conflict policy for existing objects: skip, overwrite, or error")
	}
	if cmd.Flags().Lookup("allow-unsigned") == nil {
		cmd.Flags().Bool("allow-unsigned", false, "Allow restoring unsigned or untrusted snapshots without signature verification")
	}
	// Default false: prune=true wiped core process YAML (workstreams/criteria/…) when the
	// snapshot lagged the live tree. Prefer restore-merge; opt into prune explicitly.
	if cmd.Flags().Lookup("prune") == nil {
		cmd.Flags().Bool("prune", false, "Prune YAML under "+paths.ProcessDir+" not present in the snapshot (skips core kernel kinds; default off)")
	}
	if cmd.Flags().Lookup("confirm-prune") == nil {
		cmd.Flags().Bool("confirm-prune", false, "Required with --prune to actually delete non-core orphans (Kernel Mutation Pipeline)")
	}

	return cmd
}

func acquireSkipIndexUpdateWait() func() {
	return storage.AcquireSkipIndexUpdateWait()
}

func runStateRestore(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		// Detach from the default 30s CLI timeout since restoring state can take longer
		ctx := context.WithoutCancel(proc.OperationContext())

		rawConflictPolicy := wave9OptionalStringFlag(cmd, "on-conflict", proc.Logger())
		conflictPolicy, err := storage.ParseConflictPolicy(rawConflictPolicy)
		if err != nil {
			return err
		}
		dryRun := cli.IsDryRun(cmd)
		allowUnsigned := wave9OptionalBoolFlag(cmd, "allow-unsigned", proc.Logger())
		prune := wave9OptionalBoolFlag(cmd, "prune", proc.Logger())
		if prune && !dryRun {
			confirmPrune := wave9OptionalBoolFlag(cmd, "confirm-prune", proc.Logger())
			if !confirmPrune {
				return errfmt.Errorf("--prune requires --confirm-prune (refuses silent process YAML deletion; see KERNEL_MUTATION_PIPELINE.md)")
			}
		}

		expanded, err := loadAndVerifySnapshotFromProcessor(cmd, proc, allowUnsigned)
		if err != nil {
			return err
		}

		projectRoot := proc.ProjectRoot()

		// StorageFactory-backed provider; unwrap for WriteObjectRaw + CAS.
		// Processor wraps storage in SemanticStorageDecorator — Unwrap must pierce it
		// (UnderlyingObjectStorageProvider); fall back to a fresh factory tip.
		storageProvider := storage.UnwrapToFileObjectStorage(proc.Storage())
		if storageProvider == nil {
			if f := proc.StorageFactory(); f != nil {
				storageProvider = storage.UnwrapToFileObjectStorage(f.GetStorage())
			}
		}
		if storageProvider == nil {
			return errfmt.Errorf("failed to obtain FileObjectStorage from StorageFactory (proc.Storage returned nil or non-file provider)")
		}

		if dryRun {
			plan, planErr := storage.PlanSelectiveImport(ctx, storageProvider, expanded, conflictPolicy)
			if planErr != nil {
				return planErr
			}
			return renderStateRestoreDryRun(cmd, plan)
		}

		releaseSkipWait := acquireSkipIndexUpdateWait()
		defer releaseSkipWait()

		plan, stats, expectedPaths, err := applySelectiveSnapshotToStorage(ctx, projectRoot, storageProvider, expanded, conflictPolicy, cmd)
		if err != nil {
			return err
		}

		if prune {
			if err := pruneOrphans(ctx, projectRoot, expectedPaths, cmd); err != nil {
				return errfmt.Newf("failed to prune orphaned files").Wrap(err)
			}
		}

		totalSkipped := len(plan.Skipped) + plan.InvalidCount + stats.Skipped
		cmd.Printf(strutil.GlyphSuccessEmoji+" Restore complete. %d objects written (%d created, %d updated), %d skipped.\n",
			stats.Written, len(plan.Created), len(plan.Updated), totalSkipped)
		if len(plan.ResolvedInTargetRefs) > 0 {
			cmd.Printf(strutil.GlyphInfo+"  Resolved %d external reference(s) already present in target kernel.\n", len(plan.ResolvedInTargetRefs))
		}
		if len(plan.MissingRefs) > 0 {
			cmd.Printf(strutil.GlyphWarning+"  Warning: %d unresolved reference(s) in restored objects: %s (run '%s' for full integrity details)\n",
				len(plan.MissingRefs), formatBoundedIDList(plan.MissingRefs, 10), paths.CLIUsage("system", "check"))
		}
		return nil
	})(cmd, args)
}

func loadAndVerifySnapshotFromProcessor(cmd *cobra.Command, proc *cli.Processor, allowUnsigned bool) ([]map[string]any, error) {
	cs, expanded, err := loadAndExpandSnapshotWithHeader(cmd, proc.ProjectRoot())
	if err != nil {
		return nil, err
	}

	if !allowUnsigned {
		inputPath := wave9OptionalStringFlag(cmd, "input", proc.Logger())
		if strings.TrimSpace(cs.Header.Signature) == "" {
			return nil, errfmt.Errorf("refusing to restore unsigned snapshot %s (pass --allow-unsigned to override)", inputPath)
		}
		key, keyErr := authcred.EnsureCredentialSigningKey()
		if keyErr != nil {
			return nil, errfmt.Newf("refusing to restore snapshot %s: signing key unavailable (pass --allow-unsigned to override)", inputPath).Wrap(keyErr)
		}
		if sigErr := storage.VerifyCompressedSnapshotSignature(cs, key); sigErr != nil {
			return nil, errfmt.Newf("refusing to restore untrusted snapshot %s (pass --allow-unsigned to override)", inputPath).Wrap(sigErr)
		}
	}

	return expanded, nil
}

func renderStateRestoreDryRun(cmd *cobra.Command, plan *storage.SelectiveImportPlan) error {
	format := cli.GetFormat(cmd)
	if format == cli.FormatJSON || format == cli.FormatYAML {
		return cli.FormatOutput(cmd, plan)
	}

	cmd.Printf("[dry-run] Selective import preview (policy=%s, input=%d objects, no files modified)\n", plan.Policy, plan.TotalInput)
	if len(plan.Created) > 0 {
		cmd.Printf("  Created (%d): %s\n", len(plan.Created), formatBoundedIDList(plan.Created, 20))
	} else {
		cmd.Println("  Created (0)")
	}
	if len(plan.Updated) > 0 {
		cmd.Printf("  Updated (%d): %s\n", len(plan.Updated), formatBoundedIDList(plan.Updated, 20))
	} else {
		cmd.Println("  Updated (0)")
	}
	if len(plan.Skipped) > 0 {
		cmd.Printf("  Skipped (%d): %s\n", len(plan.Skipped), formatBoundedIDList(plan.Skipped, 20))
	} else {
		cmd.Println("  Skipped (0)")
	}
	if len(plan.Conflicts) > 0 {
		cmd.Printf("  Conflicts (%d, would abort under policy=error): %s\n", len(plan.Conflicts), formatBoundedIDList(plan.Conflicts, 20))
	}
	if plan.InvalidCount > 0 {
		cmd.Printf("  Invalid (%d): missing id or kind\n", plan.InvalidCount)
	}
	if len(plan.ResolvedInTargetRefs) > 0 {
		cmd.Printf("  External refs resolved in target (%d): %s\n", len(plan.ResolvedInTargetRefs), formatBoundedIDList(plan.ResolvedInTargetRefs, 10))
	}
	if len(plan.MissingRefDiagnostics) > 0 {
		cmd.Printf("  "+strutil.GlyphWarning+"  Missing external refs (%d):\n", len(plan.MissingRefDiagnostics))
		limit := len(plan.MissingRefDiagnostics)
		if limit > 20 {
			limit = 20
		}
		for _, diag := range plan.MissingRefDiagnostics[:limit] {
			cmd.Printf("    - %s (referenced by: %s)\n", diag.RefID, formatBoundedIDList(diag.ReferencedBy, 5))
		}
		if len(plan.MissingRefDiagnostics) > limit {
			cmd.Printf("    ... (+%d more)\n", len(plan.MissingRefDiagnostics)-limit)
		}
	}
	return nil
}

// selectiveRestoreTarget is the storage surface selective restore needs: provider
// reads for import planning, raw CAS writes, and CAS path resolution for prune
// bookkeeping. *storage.FileObjectStorage satisfies it.
type selectiveRestoreTarget interface {
	storage.ObjectStorageProvider
	WriteObjectRaw(ctx context.Context, kind, id string, data []byte) error
	GetContentAddressableStorage(kind string) (*filecas.ContentAddressableStorage, error)
}

func applySelectiveSnapshotToStorage(
	ctx context.Context,
	projectRoot string,
	storageProvider selectiveRestoreTarget,
	expanded []map[string]any,
	conflictPolicy storage.ConflictPolicy,
	cmd *cobra.Command,
) (*storage.SelectiveImportPlan, expandedObjectProcessStats, map[string]bool, error) {
	plan, err := storage.PlanSelectiveImport(ctx, storageProvider, expanded, conflictPolicy)
	if err != nil {
		return nil, expandedObjectProcessStats{}, nil, err
	}
	if err := plan.ConflictError(); err != nil {
		return plan, expandedObjectProcessStats{}, nil, err
	}

	var expectedPathsMutex sync.Mutex
	expectedPaths := make(map[string]bool)

	stats, err := processExpandedSnapshotParallel(
		ctx,
		plan.ObjectsToApply,
		expandedObjectProcessorConfig{
			NumWorkers:   16,
			RoutineLabel: "state_restore",
			Timeout:      30 * time.Minute,
		},
		func(kind, id string, obj map[string]any) error {
			data, marshalErr := yaml.Marshal(obj)
			if marshalErr != nil {
				return marshalErr
			}

			if mutErr := kernelcas.RunRestoreMerge(ctx, nil, &kernelcas.Mutation{
				Kind:   kind,
				ID:     id,
				Intent: kernelcas.IntentRestoreMerge,
				Reason: "system state-restore merge",
				CommitFn: func(c context.Context) error {
					return storageProvider.WriteObjectRaw(c, kind, id, data)
				},
			}); mutErr != nil {
				return mutErr
			}

			cas, casErr := storageProvider.GetContentAddressableStorage(kind)
			if casErr == nil && cas != nil {
				if filePath, fpErr := cas.GetFilePathForID(id); fpErr == nil && filePath != "" {
					return concurrency.RunInLock(&expectedPathsMutex, func() error {
						expectedPaths[filePath] = true
						return nil
					})
				}
			}
			return nil
		},
	)
	if err != nil {
		if cmd != nil {
			cmd.Printf("STATE RESTORE ERROR: %+v\n", err)
		}
		return plan, stats, expectedPaths, errfmt.Newf("failed to write some objects").Wrap(err)
	}

	// Preserve existing CAS paths for skipped objects so --prune --confirm-prune does not erase them.
	for _, item := range plan.Items {
		if item.Action != storage.ImportActionSkip {
			continue
		}
		cas, casErr := storageProvider.GetContentAddressableStorage(item.Kind)
		if casErr == nil && cas != nil {
			if filePath, fpErr := cas.GetFilePathForID(item.ID); fpErr == nil && filePath != "" {
				expectedPaths[filePath] = true
			}
		}
	}

	if cmd != nil {
		cmd.Println("Flushing index write queues...")
	}
	if err := caspkg.FlushAllListingIndexesForProjectRootWithTimeout(projectRoot, 1800*time.Second); err != nil {
		return plan, stats, expectedPaths, errfmt.Newf("failed to flush index write queues").Wrap(err)
	}

	// Bulk CAS rewrite: next system check must not trust stale validation /
	// object-id caches (Layer-1 false missing-ref).
	if stats.Written > 0 {
		storage.NoteSignificantCacheChangeDetail(projectRoot, "system_state_restore", 0, stats.Written)
	}
	return plan, stats, expectedPaths, nil
}

func findUnresolvedRestoredReferences(ctx context.Context, storageProvider storage.ObjectStorageProvider, expanded []map[string]any) []string {
	if storageProvider == nil || len(expanded) == 0 {
		return nil
	}
	restoredIDs := make(map[string]bool, len(expanded))
	for _, obj := range expanded {
		if id := objects.GetString(obj, objects.FieldKeyID); id != "" {
			restoredIDs[id] = true
		}
	}
	externalRefs := make(map[string]bool)
	for _, obj := range expanded {
		for _, refID := range storage.GetReferencedObjectIDs(obj) {
			if refID != "" && !restoredIDs[refID] {
				externalRefs[refID] = true
			}
		}
	}
	if len(externalRefs) == 0 {
		return nil
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	var unresolved []string
	for refID := range externalRefs {
		if obj, err := storageProvider.Read(ctx, secCtx, refID); err != nil || obj == nil {
			unresolved = append(unresolved, refID)
		}
	}
	sort.Strings(unresolved)
	return unresolved
}

func pruneOrphans(ctx context.Context, projectRoot string, expectedPaths map[string]bool, cmd *cobra.Command) error {
	processDir := filepath.Join(projectRoot, paths.ProcessDir)
	orphanedCount := 0
	deletedCount := 0
	skippedCore := 0

	err := filepath.Walk(processDir, func(path string, info fileutil.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			name := info.Name()
			if name == "_internal" || name == "command_specs" || name == "audit" || name == "change_journal" || name == "mcp_sessions" || name == "metrics" {
				return filepath.SkipDir
			}
			// Never walk-delete under core kernel kind dirs (workstreams, criteria, …).
			if kind := objects.GetKindFromDirectory(name); storage.IsCoreKernelKind(kind) {
				return filepath.SkipDir
			}
			return nil
		}

		if !strings.HasSuffix(info.Name(), ".yaml") && !strings.HasSuffix(info.Name(), ".yml") {
			return nil
		}

		if !expectedPaths[path] {
			orphanedCount++
			parent := filepath.Base(filepath.Dir(path))
			kind := objects.GetKindFromDirectory(parent)
			if storage.IsCoreKernelKind(kind) {
				skippedCore++
				return nil
			}
			// Non-core prune still enters kernel.cas_object_erase (COMMIT = os.Remove).
			id := strings.TrimSuffix(strings.TrimSuffix(info.Name(), ".yaml"), ".yml")
			removePath := path
			if kind == "" {
				if err := fileutil.Remove(removePath); err != nil {
					cmd.Printf("Failed to delete orphaned file %s: %v\n", path, err)
				} else {
					deletedCount++
				}
				return nil
			}
			if err := kernelcas.RunErase(ctx, nil, &kernelcas.Mutation{
				Kind:   kind,
				ID:     id,
				Intent: kernelcas.IntentEraseLogical,
				Reason: "state-restore --prune --confirm-prune",
				CommitFn: func(_ context.Context) error {
					return fileutil.Remove(removePath)
				},
			}); err != nil {
				cmd.Printf("Failed to delete orphaned file %s: %v\n", path, err)
			} else {
				deletedCount++
			}
		}
		return nil
	})

	if err != nil {
		return err
	}

	if orphanedCount > 0 {
		cmd.Printf("Pruned %d orphaned files from process directory", deletedCount)
		if skippedCore > 0 {
			cmd.Printf(" (skipped %d core-kind candidates)", skippedCore)
		}
		cmd.Printf(".\n")
	}
	return nil
}
