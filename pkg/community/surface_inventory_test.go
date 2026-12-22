package community_test

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const maxApprovedCommunityProductionFiles = 10

// approvedCommunityProductionFiles is the fail-closed manifest of audited live
// non-test Go files in pkg/community with verified external callers.
var approvedCommunityProductionFiles = []string{
	"cap_governor.go",
	"coverage_rollup.go",
	"distribution.go",
	"export_gate.go",
}

func validateCommunityProductionSurface(files []string, allowed map[string]struct{}) error {
	if len(files) > maxApprovedCommunityProductionFiles {
		return fmt.Errorf("pkg/community production surface exceeded ceiling: got %d files, max %d", len(files), maxApprovedCommunityProductionFiles)
	}

	seen := make(map[string]struct{}, len(files))
	var unapproved []string
	for _, f := range files {
		seen[f] = struct{}{}
		if _, ok := allowed[f]; !ok {
			unapproved = append(unapproved, f)
		}
	}
	if len(unapproved) > 0 {
		sort.Strings(unapproved)
		return fmt.Errorf("unapproved non-test production file(s) in pkg/community: %s", strings.Join(unapproved, ", "))
	}

	var missing []string
	for f := range allowed {
		if _, ok := seen[f]; !ok {
			missing = append(missing, f)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return fmt.Errorf("missing approved production file(s) in pkg/community: %s", strings.Join(missing, ", "))
	}

	return nil
}

func approvedProductionFileSet() map[string]struct{} {
	allowed := make(map[string]struct{}, len(approvedCommunityProductionFiles))
	for _, name := range approvedCommunityProductionFiles {
		allowed[name] = struct{}{}
	}
	return allowed
}

func listCommunityProductionFiles(t *testing.T) []string {
	t.Helper()

	repoRoot := findRepoRoot(t)
	communityDir := filepath.Join(repoRoot, "pkg", "community")
	entries, err := fileutil.ReadDir(communityDir)
	require.NoError(t, err)

	var prodFiles []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") {
			prodFiles = append(prodFiles, name)
		}
	}
	sort.Strings(prodFiles)
	return prodFiles
}

// TestCommunityProductionSurfaceInventory enforces the static floor for
// F-ARCH-006: pkg/community must contain only the audited live production Go
// files (<= 10), preventing re-introduction of zero-caller speculative code.
func TestCommunityProductionSurfaceInventory(t *testing.T) {
	t.Parallel()

	prodFiles := listCommunityProductionFiles(t)
	assert.LessOrEqual(t, len(prodFiles), maxApprovedCommunityProductionFiles,
		"pkg/community non-test Go file count must stay <= %d", maxApprovedCommunityProductionFiles)
	assert.Equal(t, approvedCommunityProductionFiles, prodFiles,
		"pkg/community non-test Go files must match the audited live production manifest")

	err := validateCommunityProductionSurface(prodFiles, approvedProductionFileSet())
	require.NoError(t, err)
}

// TestCommunityProductionSurfaceInventory_RejectsUnapprovedFile enforces the
// negative adversarial boundary: unapproved prototype files or missing live
// files are rejected fail-closed with an actionable error.
func TestCommunityProductionSurfaceInventory_RejectsUnapprovedFile(t *testing.T) {
	t.Parallel()

	allowed := approvedProductionFileSet()

	withProto := append([]string(nil), approvedCommunityProductionFiles...)
	withProto = append(withProto, "speculative_bft_proto.go")
	err := validateCommunityProductionSurface(withProto, allowed)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "speculative_bft_proto.go")

	missingOne := approvedCommunityProductionFiles[1:]
	err = validateCommunityProductionSurface(missingOne, allowed)
	require.Error(t, err)
	assert.Contains(t, err.Error(), approvedCommunityProductionFiles[0])

	tooMany := make([]string, 0, maxApprovedCommunityProductionFiles+1)
	for i := 0; i < maxApprovedCommunityProductionFiles+1; i++ {
		tooMany = append(tooMany, fmt.Sprintf("proto_%02d.go", i))
	}
	err = validateCommunityProductionSurface(tooMany, allowed)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeded ceiling")
}
