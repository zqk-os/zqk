package refactor

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// ApplyPlan atomically writes all planned file buffers to disk with full rollback on error.
func ApplyPlan(plan *Plan) error {
	if plan == nil {
		return &RefactorError{
			Kind:    KindInternalInvariant,
			Code:    CodeUnclassified,
			Message: "cannot apply nil refactor plan",
		}
	}
	if len(plan.Buffers) == 0 {
		plan.DryRun = false
		plan.Applied = true
		return nil
	}
	if err := applyBuffersWithRollback(plan.Buffers); err != nil {
		return err
	}
	plan.DryRun = false
	plan.Applied = true
	return nil
}

func applyBuffersWithRollback(buffers map[string][]byte) error {
	files := make([]string, 0, len(buffers))
	for file := range buffers {
		files = append(files, file)
	}
	slices.Sort(files)

	original := make(map[string][]byte, len(files))
	modes := make(map[string]fileutil.FileMode, len(files))
	for _, file := range files {
		info, err := fileutil.Stat(file)
		if err != nil {
			return &RefactorError{
				Kind:    KindIOError,
				Code:    CodeUnclassified,
				Message: "failed to stat target file before atomic write",
				File:    file,
				Cause:   err,
			}
		}
		b, err := fileutil.ReadFile(file)
		if err != nil {
			return &RefactorError{
				Kind:    KindIOError,
				Code:    CodeUnclassified,
				Message: "failed to read target file before atomic write",
				File:    file,
				Cause:   err,
			}
		}
		original[file] = b
		modes[file] = info.Mode()
	}

	applied := make([]string, 0, len(files))
	for _, file := range files {
		mode := modes[file]
		if mode == 0 {
			mode = fileutil.StandardFilePerm
		}
		if err := fileutil.WriteDurableFile(file, buffers[file], mode); err != nil {
			rbErr := rollbackFiles(original, modes, applied)
			msg := "atomic write failed; rolled back previously written files"
			if rbErr != nil {
				msg = fmt.Sprintf("atomic write failed; rollback also encountered error: %v", rbErr)
			}
			return &RefactorError{
				Kind:    KindIOError,
				Code:    CodeUnclassified,
				Message: msg,
				File:    file,
				Cause:   err,
			}
		}
		applied = append(applied, file)
	}
	return nil
}

func rollbackFiles(original map[string][]byte, modes map[string]fileutil.FileMode, files []string) error {
	var firstErr error
	for _, file := range files {
		mode := modes[file]
		if mode == 0 {
			mode = fileutil.StandardFilePerm
		}
		if err := fileutil.WriteDurableFile(file, original[file], mode); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// resolveContainedPath ensures relOrAbs resolves strictly within root, failing closed on traversal.
func resolveContainedPath(root, target string) (string, string, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", "", &RefactorError{
			Kind:    KindIOError,
			Code:    CodePathOutsideRoot,
			Message: "failed to resolve repository root path",
			File:    root,
			Cause:   err,
		}
	}
	absRoot = filepath.Clean(absRoot)

	candidate := target
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(absRoot, candidate)
	}
	absTarget, err := filepath.Abs(candidate)
	if err != nil {
		return "", "", &RefactorError{
			Kind:    KindIOError,
			Code:    CodePathOutsideRoot,
			Message: "failed to resolve target path",
			File:    target,
			Cause:   err,
		}
	}
	absTarget = filepath.Clean(absTarget)

	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", "", &RefactorError{
			Kind:     KindPolicyViolation,
			Code:     CodePathOutsideRoot,
			Message:  fmt.Sprintf("target path %q escapes repository root", target),
			File:     target,
			Evidence: absTarget,
			Remediation: []string{
				"Provide a file path contained within the repository root.",
			},
		}
	}
	return absTarget, filepath.ToSlash(rel), nil
}
