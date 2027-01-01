package qa

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/safepath"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var (
	// ErrMissingDeliverables is returned when a deliverable-bearing object has no artifacts declared.
	ErrMissingDeliverables = errors.New(missingDeliverablesMessage())
)

// ExtractArtifactList parses an arbitrary value (string, []string, []any, map) into a cleaned slice of strings.
func ExtractArtifactList(value any) []string {
	var paths []string
	switch items := value.(type) {
	case []any:
		for _, item := range items {
			switch item := item.(type) {
			case string:
				if trimmed := strings.TrimSpace(item); trimmed != "" {
					paths = append(paths, trimmed)
				}
			case map[string]any:
				paths = append(paths, extractPathsFromMap(item)...)
			case map[any]any:
				paths = append(paths, extractPathsFromUntypedMap(item)...)
			}
		}
	case []string:
		for _, s := range items {
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				paths = append(paths, trimmed)
			}
		}
	case string:
		if trimmed := strings.TrimSpace(items); trimmed != "" {
			paths = append(paths, trimmed)
		}
	case map[string]any:
		paths = append(paths, extractPathsFromMap(items)...)
	case map[any]any:
		paths = append(paths, extractPathsFromUntypedMap(items)...)
	}
	return paths
}

func extractPathsFromMap(m map[string]any) []string {
	var paths []string
	if cp, ok := m[objects.FieldKeyChangedPaths]; ok {
		paths = append(paths, ExtractArtifactList(cp)...)
	}
	for _, key := range []string{"path", "artifact", "file"} {
		if trimmed := strings.TrimSpace(objects.GetString(m, key)); trimmed != "" {
			paths = append(paths, trimmed)
		}
	}
	return paths
}

func extractPathsFromUntypedMap(m map[any]any) []string {
	strMap := make(map[string]any, len(m))
	for k, v := range m {
		if ks, ok := k.(string); ok {
			strMap[ks] = v
		}
	}
	return extractPathsFromMap(strMap)
}

// extractArtifactPaths is maintained for package-internal backward compatibility.
func extractArtifactPaths(value any) []string {
	return ExtractArtifactList(value)
}

// ExtractObjectArtifacts extracts all declared artifact paths for an object,
// falling back to outputs and code_location if artifacts is empty.
func ExtractObjectArtifacts(obj map[string]any) []string {
	if obj == nil {
		return nil
	}
	paths := ExtractArtifactList(obj[objects.FieldKeyArtifacts])
	if len(paths) == 0 {
		paths = ExtractArtifactList(obj[objects.FieldKeyOutputs])
	}
	if len(paths) == 0 {
		paths = ExtractArtifactList(obj[objects.FieldKeyCodeLocation])
	}
	return paths
}

// IsDeliverableBearingKind reports whether the given object kind is required to produce deliverable code/artifacts.
func IsDeliverableBearingKind(kind string) bool {
	return kind == objects.KindBacklogItem || kind == objects.KindAgentTask
}

// ValidateArtifactFiles verifies that all artifact paths exist on disk, are regular files, and are readable.
// If projectRoot is non-empty, relative paths are resolved against it.
func ValidateArtifactFiles(paths []string, projectRoot string) error {
	return validateArtifactFilesWithGitFallback(paths, projectRoot, nil)
}

func validateArtifactFilesWithGitFallback(paths []string, projectRoot string, gitRefs []string) error {
	for _, p := range paths {
		targetPath := p
		if !filepath.IsAbs(targetPath) && projectRoot != "" {
			safe, err := safepath.JoinUnderRoot(projectRoot, targetPath)
			if err != nil {
				return fmt.Errorf("artifact file escapes project root: %s: %w", p, err)
			}
			targetPath = safe
		}
		info, err := fileutil.Stat(targetPath)
		if err != nil || info.IsDir() {
			if !filepath.IsAbs(p) && projectRoot != "" && len(gitRefs) > 0 && artifactExistsInGitRefs(projectRoot, p, gitRefs) {
				continue
			}
			return fmt.Errorf("artifact file does not exist or cannot be read: %s", p)
		}
		f, openErr := fileutil.Open(targetPath)
		if openErr != nil {
			return fmt.Errorf("artifact file cannot be read: %s", p)
		}
		if closeErr := f.Close(); closeErr != nil {
			return fmt.Errorf("failed to close artifact file: %w", closeErr)
		}
	}
	return nil
}

func artifactExistsInGitRefs(projectRoot, relPath string, refs []string) bool {
	cleanRel := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(relPath)), "./")
	if cleanRel == "" || cleanRel == "." || strings.HasPrefix(cleanRel, "../") {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, ref := range refs {
		r := strings.TrimSpace(ref)
		if r == "" || strings.HasPrefix(r, "-") {
			continue
		}
		cmd := exec.CommandContext(ctx, "git", "-C", projectRoot, "cat-file", "-e", r+":"+cleanRel)
		if err := cmd.Run(); err == nil {
			return true
		}
	}
	return false
}

func collectArtifactGitFallbackRefs(obj map[string]any) []string {
	var refs []string
	seen := make(map[string]struct{})
	add := func(r string) {
		r = strings.TrimSpace(r)
		if r == "" {
			return
		}
		if _, ok := seen[r]; ok {
			return
		}
		seen[r] = struct{}{}
		refs = append(refs, r)
	}
	for _, h := range ExtractArtifactList(obj[objects.FieldKeyCommitHashes]) {
		add(h)
	}
	for _, branchRef := range []string{"origin/HEAD", "origin/main", "origin/master", "main", "master"} {
		add(branchRef)
	}
	return refs
}

// ValidateDeliverableArtifacts verifies that all artifacts declared on the object exist on disk
// (or at cited commit_hashes / default branch refs in git) and are readable.
// For deliverable-bearing kinds (backlog_item, agent_task), at least one artifact is required.
// If projectRoot is non-empty, relative artifact paths are resolved against projectRoot.
func ValidateDeliverableArtifacts(obj map[string]any, projectRoot string) ([]string, error) {
	if obj == nil {
		return nil, nil
	}
	paths := ExtractObjectArtifacts(obj)
	kind, _ := obj[objects.FieldKeyKind].(string)
	id, _ := obj[objects.FieldKeyID].(string)

	if len(paths) == 0 && IsDeliverableBearingKind(kind) {
		if id != "" {
			return nil, fmt.Errorf("%w for %s", ErrMissingDeliverables, id)
		}
		return nil, ErrMissingDeliverables
	}

	if err := validateArtifactFilesWithGitFallback(paths, projectRoot, collectArtifactGitFallbackRefs(obj)); err != nil {
		return paths, err
	}

	return paths, nil
}

// IsCompleteStatus reports whether a lifecycle status represents a completed state.
func IsCompleteStatus(status string) bool {
	norm := strings.ToLower(strings.TrimSpace(status))
	return norm == objects.ObjectStatusComplete ||
		norm == objects.ObjectStatusCompleted ||
		norm == "complete" ||
		norm == "completed"
}

// IsCompletedStatus is an alias for IsCompleteStatus.
func IsCompletedStatus(status string) bool {
	return IsCompleteStatus(status)
}

// HasStringEvidence reports whether the value contains at least one non-empty string reference.
func HasStringEvidence(value any) bool {
	return len(ExtractArtifactList(value)) > 0
}

func missingDeliverablesMessage() string {
	message := ReasonMissingArtifacts
	return message
}
