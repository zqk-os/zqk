package system

import (
	"context"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/storage/migration"
)

// NewMigrateDsiaCmd creates the DSIA migration command
func NewMigrateDsiaCmd() *cobra.Command {
	var removeOldFiles bool

	builder := clipkg.NewCommandBuilder("migrate-dsia")
	builder.WithShort("Migrate legacy hash-based files to object ID files with embedded checksums (DSIA Migration)")
	builder.WithCommonFlags(false, nil)
	cmd := builder.Build()
	cmd.Flags().BoolVar(&removeOldFiles, "remove-old-files", true, "Remove old CAS hash-based files after migration")

	cli.BindAsyncProgress(cmd, func(cmd *cobra.Command, args []string) error {
		return runMigrateDsia(cmd, removeOldFiles)
	})

	return cmd
}

func runMigrateDsia(cmd *cobra.Command, removeOldFiles bool) error {
	return runStorageMigration(cmd, "DSIA", "No legacy CAS objects found to migrate.", removeOldFiles, func(fileStorage *storage.FileObjectStorage, ctx context.Context, secCtx *pkgctx.SecurityContext) (map[string]int, map[string][]error) {
		return migration.NewDSIAMigrationUtility(fileStorage).MigrateAllToDSIA(ctx, secCtx, removeOldFiles)
	})
}
