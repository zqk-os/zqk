package eval

import (
	"context"
	"time"

	"github.com/spf13/cobra"
	cliapp "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/eval"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

// kernelRemediationMinter persists eval remediations as technical_debt objects in the project kernel.
type kernelRemediationMinter struct {
	cmd  *cobra.Command
	root string
}

func newKernelRemediationMinter(cmd *cobra.Command, root string) *kernelRemediationMinter {
	return &kernelRemediationMinter{cmd: cmd, root: root}
}

// MintRemediation creates the technical_debt and returns its id only after reading it back from storage.
func (m *kernelRemediationMinter) MintRemediation(ctx context.Context, tmpl *eval.EvalTemplate, result *eval.EvalResult) (string, error) {
	st, err := cliapp.GetObjectStorageForCommand(m.cmd, m.root)
	if err != nil {
		return "", errfmt.Errorf("%w: open kernel storage: %w", eval.ErrRemediationNotRecorded, err)
	}
	ctx = pkgctx.WithPromoteOnCreate(concurrency.ContextOrBackground(ctx))
	ctx = storage.WithCLIOperation(storage.WithSkipWriteBehind(ctx))
	secCtx := evalSecurityContext(ctx)

	obj := eval.BuildRemediationTechnicalDebt(tmpl, result, time.Now())
	if err := st.Create(ctx, secCtx, obj); err != nil {
		return "", errfmt.Errorf("%w: create technical_debt: %w", eval.ErrRemediationNotRecorded, err)
	}
	id := objects.GetString(obj, objects.FieldKeyID)
	if id == "" {
		return "", errfmt.Errorf("%w: storage assigned no technical_debt id", eval.ErrRemediationNotRecorded)
	}
	stored, err := st.Read(ctx, secCtx, id)
	if err != nil {
		return "", errfmt.Errorf("%w: technical_debt %s not readable after create: %w", eval.ErrRemediationNotRecorded, id, err)
	}
	if stored == nil {
		return "", errfmt.Errorf("%w: technical_debt %s not found after create", eval.ErrRemediationNotRecorded, id)
	}
	return id, nil
}

func evalSecurityContext(ctx context.Context) *pkgctx.SecurityContext {
	if secCtx := pkgctx.GetSecurityContext(ctx); secCtx != nil {
		return secCtx
	}
	return pkgctx.NewSecurityContext(pkgctx.SystemAccountID, []string{"system"}, []string{"*"})
}
