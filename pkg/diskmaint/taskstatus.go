package diskmaint

import (
	"context"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

// objectReader is the part of the object store the task lookup needs.
type objectReader interface {
	Read(ctx context.Context, secCtx *storage.SecurityContext, id string) (map[string]any, error)
}

// StorageTaskStatus looks tasks up in the kernel object store. A task has
// ended when its lifecycle marks the status terminal or archived. Unknown
// tasks are errors, so their worktrees are kept.
func StorageTaskStatus(store objectReader, secCtx *storage.SecurityContext) TaskStatusFunc {
	checker := objects.GetGlobalStatusChecker()
	return func(ctx context.Context, taskID string) (string, bool, error) {
		if store == nil {
			return "", false, errfmt.Errorf("no object store")
		}
		obj, err := store.Read(ctx, secCtx, taskID)
		if err != nil {
			return "", false, err
		}
		if obj == nil {
			return "", false, errfmt.Errorf("task %s not found", taskID)
		}
		status := objects.GetString(obj, objects.FieldKeyStatus)
		kind := objects.GetString(obj, objects.FieldKeyKind)
		if kind == "" {
			kind = objects.KindAgentTask
		}
		if status == "" {
			return "", false, errfmt.Errorf("task %s has no status", taskID)
		}
		return status, checker.IsTerminal(kind, status) || checker.IsArchive(kind, status), nil
	}
}
