package system

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/flagutil"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/migration"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// NewMigrateCmd creates the migrate command
func NewMigrateCmd() *cobra.Command {
	var (
		dryRun  bool
		force   bool
		spec    string
		backend string
	)

	helpBuilder := clipkg.DynamicHelpBuilder(
		"Execute migration specs",
		"Execute migration specs to transform system state from A to B.",
		"",
		"Migrations are spec-driven and automatically create snapshots for rollback capability.",
		"Migrations maintain system coherence and support efficient system copying (spores).",
	).
		AddExample("Run a migration spec", "%s system migrate lifecycle-files-to-objects.yaml").
		AddExample("Migrate to graph backend explicitly", "%s system migrate file-to-graph.yaml --backend graph").
		AddExample("Dry run (preview changes)", "%s system migrate lifecycle-files-to-objects.yaml --dry-run").
		AddExample("Force (skip validation, overwrite existing)", "%s system migrate lifecycle-files-to-objects.yaml --force").
		AddExample("List available migration specs", "%s system migrate --list").
		ExcludeCommonFlags()

	cmd := clipkg.ApplyBuilder(clipkg.NewCommandBuilder("migrate [spec-file]").WithShort("Execute migration specs").Build(), &cobra.Command{
		Use:  "migrate [spec-file]",
		Args: cobra.MaximumNArgs(1),
	})
	cli.BindAsyncProgress(cmd, func(cmd *cobra.Command, args []string) error {
		if flagutil.Bool(cmd, "list") {
			return listMigrationSpecs(cmd)
		}
		specFile, err := resolveMigrateSpecFileArg(args, spec)
		if err != nil {
			return err
		}
		return runMigrate(cmd, specFile, dryRun, force, backend)
	})

	// Apply help builder to command
	helpBuilder.ApplyToCommand(cmd)

	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Show what would be migrated without actually migrating")
	cmd.Flags().BoolVar(&force, "force", false, "Force migration (skip validation, overwrite existing)")
	cmd.Flags().StringVar(&spec, "spec", "", "Migration spec file (alternative to positional argument)")
	cmd.Flags().StringVar(&backend, "backend", "", "Target storage backend (e.g., 'graph', 'file', 'hybrid')")
	cmd.Flags().Bool("list", false, "List available migration specs")

	return cmd
}

func resolveMigrateSpecFileArg(args []string, spec string) (string, error) {
	switch {
	case len(args) > 0:
		return args[0], nil
	case spec != emptyValue:
		return spec, nil
	default:
		return "", errfmt.Errorf("migration spec file required (use --spec or provide as argument)")
	}
}

func resolveMigrationSpecPath(projectRoot, specFile string) (string, error) {
	if filepath.IsAbs(specFile) {
		return specFile, nil
	}
	migrationsPath := filepath.Join(projectRoot, paths.ProcessInternalDir, "migrations", specFile)
	if _, err := fileutil.Stat(migrationsPath); err == nil {
		return migrationsPath, nil
	}
	if _, err := fileutil.Stat(specFile); err != nil {
		return "", errfmt.Errorf("migration spec file not found: %s", specFile)
	}
	return specFile, nil
}

func resolveMigrationStorage(ctx context.Context, projectRoot, backend string) (storage.ObjectStorageProvider, error) {
	factory, err := wave8StorageFactoryProvider(ctx, projectRoot)
	if err != nil {
		return nil, errfmt.Newf("failed to create storage factory").Wrap(err)
	}

	switch strings.ToLower(backend) {
	case "graph":
		storageForKind := factory.GetStorageForKind(objects.KindBacklogItem)
		if hybrid, ok := storageForKind.(*storage.HybridObjectStorage); ok {
			return hybrid.GetPrimary(), nil
		}
		return storageForKind, nil
	case "file":
		return factory.GetStorage(), nil
	default:
		return wave8RoutingStorageProvider(factory), nil
	}
}

func formatMigrationExecutionResult(result *migration.ExecutionResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\nMigration completed: %s\n", result.Status)
	fmt.Fprintf(&b, "Steps: %d/%d completed\n", result.StepsCompleted, result.StepsTotal)
	fmt.Fprintf(&b, "Duration: %v\n", result.Duration)
	if result.PreSnapshotID != emptyValue {
		fmt.Fprintf(&b, "Pre-migration snapshot: %s\n", result.PreSnapshotID)
	}
	if result.PostSnapshotID != emptyValue {
		fmt.Fprintf(&b, "Post-migration snapshot: %s\n", result.PostSnapshotID)
	}

	if len(result.StepResults) > 0 {
		fmt.Fprintf(&b, "\nStep Results:\n")
		for _, stepResult := range result.StepResults {
			status := strutil.GlyphSuccess
			if !stepResult.Success {
				status = strutil.GlyphFailure
			}
			fmt.Fprintf(&b, "  %s %s", status, stepResult.StepID)
			formatMigrationStepMetadata(&b, stepResult.Metadata)
			fmt.Fprintf(&b, "\n")
			if stepResult.Error != nil {
				fmt.Fprintf(&b, "    Error: %v\n", stepResult.Error)
			}
		}
	}

	if len(result.Errors) > 0 {
		fmt.Fprintf(&b, "\nErrors: %d\n", len(result.Errors))
		for _, err := range result.Errors {
			fmt.Fprintf(&b, "  - %v\n", err)
		}
	}
	return b.String()
}

func formatMigrationStepMetadata(b *strings.Builder, metadata map[string]any) {
	if metadata == nil {
		return
	}
	if count, ok := metadata["count"].(int); ok {
		fmt.Fprintf(b, " (count: %d)", count)
	}
	if created, ok := metadata["created"].(int); ok {
		fmt.Fprintf(b, " (created: %d)", created)
	}
	if skipped, ok := metadata[objects.FieldKeySkipped].(int); ok {
		fmt.Fprintf(b, " (skipped: %d)", skipped)
	}
	if errs, ok := metadata["errors"].(int); ok && errs > 0 {
		fmt.Fprintf(b, " (errors: %d)", errs)
	}
}

// runMigrate executes a migration spec
func runMigrate(cmd *cobra.Command, specFile string, dryRun, force bool, backend string) error {
	return withSystemProjectRoot(func(projectRoot string) error {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))

		specPath, err := resolveMigrationSpecPath(projectRoot, specFile)
		if err != nil {
			return err
		}

		spec, err := migration.LoadSpec(specPath)
		if err != nil {
			return errfmt.Newf("failed to load migration spec").Wrap(err)
		}

		logging.Fluent(logger).Info("Loaded migration spec").
			String("id", spec.ID).
			String("name", spec.Name).
			File(specPath).
			Log()

		mainStorage, err := resolveMigrationStorage(cmd.Context(), projectRoot, backend)
		if err != nil {
			return err
		}

		executor := migration.NewExecutor(mainStorage, projectRoot, logger)
		if spec.SnapshotCompatible {
			executor.SetSnapshotCreator(NewMigrationSnapshotCreator(projectRoot, logger))
		}

		ctx := pkgctx.NewSystemContext()
		options := migration.ExecutionOptions{
			DryRun: &dryRun,
			Force:  &force,
		}

		result, err := executor.Execute(ctx, spec, options)
		if err != nil {
			return errfmt.Newf("migration failed").Wrap(err)
		}

		// Output results (POL-CODE-007: command output via cli.WriteOutput)
		return cli.WriteOutput(cmd, []byte(formatMigrationExecutionResult(result)))
	})
}

// listMigrationSpecs lists available migration specs and their run status from history.
func listMigrationSpecs(cmd *cobra.Command) error {
	return withSystemProjectRoot(func(projectRoot string) error {

		specs, err := migration.ListSpecs(projectRoot)
		if err != nil {
			return errfmt.Newf("list migration specs").Wrap(err)
		}
		if len(specs) == 0 {
			return cli.WriteOutput(cmd, []byte(fmt.Sprintf(
				"No migration specs found in %s\n",
				filepath.Join(paths.ProcessInternalDir, "migrations"),
			)))
		}

		history, histErr := migration.LoadHistory(projectRoot)
		if histErr != nil {
			logging.LogSwallowedError(histErr)
		}
		if history == nil {
			history = &migration.MigrationHistory{}
		}
		hasRun := make(map[string]bool)
		for _, e := range history.Entries {
			hasRun[e.MigrationID] = true
		}

		var lb strings.Builder
		fmt.Fprintf(&lb, "Available migration specs:\n\n")
		for _, s := range specs {
			status := "pending"
			if hasRun[s.ID] {
				status = "run"
			}
			fmt.Fprintf(&lb, "  %s - %s [%s]\n", filepath.Base(s.Path), s.Name, status)
			if s.Description != emptyValue {
				fmt.Fprintf(&lb, "    %s\n", s.Description)
			}
		}
		return cli.WriteOutput(cmd, []byte(lb.String()))
	})
}

// requireSystemProjectRoot resolves the project root and fails when it cannot be found.
func requireSystemProjectRoot() (string, error) {
	projectRoot := ProjectRootOrResolve("")
	if projectRoot == emptyValue {
		return "", errfmt.Errorf("project root not found")
	}
	return projectRoot, nil
}

func withSystemProjectRoot(fn func(projectRoot string) error) error {
	projectRoot, err := requireSystemProjectRoot()
	if err != nil {
		return err
	}
	return fn(projectRoot)
}
