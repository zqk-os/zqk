package system

import (
	"context"

	"github.com/spf13/cobra"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/storage"
	snapshotsvc "github.com/zqk-os/zqk/pkg/systemservice/snapshot"
)

// VerificationStats tracks snapshot verification statistics.
type VerificationStats = snapshotsvc.VerificationStats

func setupStorageForVerification(cmd *cobra.Command) (storage.ObjectStorageProvider, context.Context, error) {
	projectRoot := ""
	if cliCtx := cli.GetContext(cmd); cliCtx != nil {
		projectRoot = cliCtx.ProjectRoot
	}
	projectRoot = ProjectRootOrResolve(projectRoot)
	if projectRoot == emptyValue {
		return nil, nil, errfmt.Errorf("project root not found")
	}

	ctx := pkgctx.NewSystemContext()
	storageFactory, err := storage.NewStorageFactory(ctx, projectRoot)
	if err != nil {
		return nil, nil, errfmt.Newf("failed to create storage factory").Wrap(err)
	}
	return storageFactory.GetStorage(), ctx, nil
}
