package agent

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/adapters"
	"github.com/zqk-os/zqk/pkg/adapters/golang"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/swarm"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// seatWorkerMaxRepairs is how many extra turns the model gets to fix work
	// the gate rejected.
	seatWorkerMaxRepairs = 2
)

// seatWorkerCompletionGate is the Go toolchain adapter. Other languages
// implement adapters.CompletionGate; seating does not hard-code .go / go test.
var seatWorkerCompletionGate adapters.CompletionGate = golang.CompletionGate{}

// sanitizeSeatWritePath resolves a seat-reported relative path within root,
// rejecting blank paths, absolute paths, and lexical traversal outside root.
func sanitizeSeatWritePath(absRoot, rawFile string) (relSlash string, absTarget string, err error) {
	trimmed := strings.TrimSpace(rawFile)
	if trimmed == "" {
		return "", "", errfmt.Errorf("empty path")
	}
	if strings.Contains(trimmed, `\`) || filepath.IsAbs(trimmed) {
		return "", "", errfmt.Errorf("path %q escapes workspace root", rawFile)
	}
	candidate := filepath.Join(absRoot, filepath.Clean(trimmed))
	rel, err := filepath.Rel(absRoot, candidate)
	if err != nil {
		return "", "", errfmt.Errorf("path %q cannot be resolved against root: %w", rawFile, err)
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", "", errfmt.Errorf("path %q escapes workspace root", rawFile)
	}
	return filepath.ToSlash(rel), candidate, nil
}

func isKernelDataRelPath(relSlash string) bool {
	return relSlash == paths.ProcessDir ||
		strings.HasPrefix(relSlash, paths.ProcessDir+"/") ||
		relSlash == paths.ProjectDataDir ||
		strings.HasPrefix(relSlash, paths.ProjectDataDir+"/")
}

// revertSeatWrites undoes the files a rejected run wrote so a seat cannot
// leave the tree broken for the next agent or human. Tracked files go back to
// HEAD; files the run created are removed.
func revertSeatWrites(ctx context.Context, root string, files []string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	root = strings.TrimSpace(root)
	if root == "" {
		return errfmt.Errorf("revert seat writes: workspace root is empty")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return errfmt.Errorf("revert seat writes: resolve root: %w", err)
	}

	var failures []string
	for _, file := range files {
		if strings.TrimSpace(file) == "" {
			continue
		}
		relSlash, absTarget, pathErr := sanitizeSeatWritePath(absRoot, file)
		if pathErr != nil {
			failures = append(failures, pathErr.Error())
			continue
		}
		// Kernel CAS instance data is never reverted through git.
		if isKernelDataRelPath(relSlash) {
			continue
		}
		tracked := execwrap.CommandContext(ctx, "git", "ls-files", "--error-unmatch", "--", relSlash)
		tracked.Dir = absRoot
		if err := tracked.Run(); err == nil {
			restore := execwrap.CommandContext(ctx, "git", "checkout", "--", relSlash)
			restore.Dir = absRoot
			if out, err := restore.CombinedOutput(); err != nil {
				failures = append(failures, fmt.Sprintf("%s: %s", relSlash, strings.TrimSpace(string(out))))
			}
			continue
		}
		if err := fileutil.Remove(absTarget); err != nil && !fileutil.IsNotExist(err) {
			failures = append(failures, fmt.Sprintf("%s: %v", relSlash, err))
		}
	}
	if len(failures) > 0 {
		return errfmt.Errorf("revert seat writes: %s", strings.Join(failures, "; "))
	}
	return nil
}

// verifyWorkAsCompletion is the seat-worker completion gate: a coding ATK
// cannot complete on narrative. A successful write tool call is the minimum
// evidence; language adapters decide compile/test for the files they own.
func verifyWorkAsCompletion(ctx context.Context, root string, history []swarm.ToolCallRecord) (string, error) {
	if !swarm.HistoryHasMutationWrite(history) {
		return "No mutation tool evidence. Successfully invoke write_code or write_file before completing. Narrative is not execution evidence.", nil
	}
	return seatWorkerCompletionGate.Verify(ctx, root, history)
}
