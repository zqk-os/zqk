package newcmd

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
)

// TestNewCAS_EnforcesSchemaRequiredFields_Issue2890 verifies that `zqk new <kind> --cas`
// enforces the same schema-required field checks as promotion to `originated`, failing
// early with actionable field errors and leaving zero unpromoted/broken objects in CAS.
func TestNewCAS_EnforcesSchemaRequiredFields_Issue2890(t *testing.T) {
	testRoot := setupTestProjectRoot(t)
	require.NotEmpty(t, testRoot)

	// 1. `zqk new technical_debt --cas` missing debt_type and target_resolution_date (no template default) must
	// fail early; impact_assessment is filled from its template default `low` (GH #3559) and is not reported.
	var outBuf bytes.Buffer
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &outBuf)
	cmd := NewNewCmd()
	cmd.SetContext(ctx)
	cmd.SetArgs([]string{
		"technical_debt",
		"--title", "Scratch debt missing required fields",
		"--description", "Detailed description of technical debt without required schema fields",
		"--cas",
	})
	err := cmd.Execute()
	require.Error(t, err, "expected zqk new technical_debt --cas without schema-required fields to fail")

	errMsg := err.Error()
	for _, field := range []string{"debt_type", "target_resolution_date"} {
		require.True(t, strings.Contains(errMsg, field), "expected error to mention missing required field %q, got: %s", field, errMsg)
	}
	require.False(t, strings.Contains(errMsg, "impact_assessment"), "impact_assessment has a template default and must not be reported missing, got: %s", errMsg)

	// Verify nothing was written to technical_debt CAS storage.
	tdeDir := filepath.Join(testRoot, paths.ProcessDir, objects.GetDirectoryFromKind(objects.KindTechnicalDebt))
	cas := filecas.NewContentAddressableStorage(tdeDir, objects.KindTechnicalDebt)
	require.NotNil(t, cas)
	_ = cas.EnsureIndexPopulated()
	require.Equal(t, 0, cas.GetIndex().Len(), "failed --cas mint must not leave an object in CAS")

	// 2. Draft-plane mint WITHOUT --cas must still succeed so operators can populate fields before promote.
	var draftOut bytes.Buffer
	draftCtx := pkgctx.WithCommandOutputWriter(context.Background(), &draftOut)
	draftCmd := NewNewCmd()
	draftCmd.SetContext(draftCtx)
	draftCmd.SetArgs([]string{
		"technical_debt",
		"--title", "Scratch debt draft route",
		"--description", "Detailed description of technical debt on the draft plane",
	})
	require.NoError(t, draftCmd.Execute(), "draft-plane mint without --cas should still succeed")

	// 3. Valid --cas mint with all schema-required fields satisfied (e.g. goal) must still succeed.
	var goalOut bytes.Buffer
	goalCtx := pkgctx.WithCommandOutputWriter(context.Background(), &goalOut)
	goalCmd := NewNewCmd()
	goalCmd.SetContext(goalCtx)
	goalCmd.SetArgs([]string{
		"goal",
		"--title", "Valid CAS Goal",
		"--description", "Detailed strategic goal description satisfying all schema required fields",
		"--cas",
	})
	require.NoError(t, goalCmd.Execute(), "valid --cas mint with all required fields should succeed")
}
