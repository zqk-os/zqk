package graph

import (
	"bytes"
	"context"
	"errors"
	"math"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type failingGraphConnectionProvider struct {
	err error
}

func (p *failingGraphConnectionProvider) IsEnabled() bool {
	return true
}

func (p *failingGraphConnectionProvider) GetPool(context.Context) (provider.ConnectionPool, error) {
	return nil, p.err
}

func TestParseFilterQuery_EdgeCasesAndKindOverride(t *testing.T) {
	t.Parallel()

	kind, params, err := parseFilterQuery("")
	require.NoError(t, err)
	assert.Equal(t, objects.KindBacklogItem, kind)
	assert.Empty(t, params)

	kind, params, err = parseFilterQuery("  *  ")
	require.NoError(t, err)
	assert.Equal(t, objects.KindBacklogItem, kind)
	assert.Empty(t, params)

	kind, params, err = parseFilterQuery("kind=goal, status=active priority=high")
	require.NoError(t, err)
	assert.Equal(t, "goal", kind)
	assert.Equal(t, map[string]any{"status": "active", "priority": "high"}, params)

	// Empty kind value preserves default kind and does not leak into params.
	kind, params, err = parseFilterQuery("kind= status=planned")
	require.NoError(t, err)
	assert.Equal(t, objects.KindBacklogItem, kind)
	assert.Equal(t, map[string]any{"status": "planned"}, params)

	// Malformed expressions fail closed.
	for _, bad := range []string{"missing_equals", "=empty_key"} {
		_, _, err = parseFilterQuery(bad)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid filter expression")
	}
}

func newFileAsProjectRoot(t *testing.T) string {
	t.Helper()
	notADir := filepath.Join(t.TempDir(), "not-a-directory")
	require.NoError(t, fileutil.WriteStandardFile(notADir, []byte("not a directory")))
	return notADir
}

func TestRunDiscoverAndExport_ProcessorAndFlagErrors(t *testing.T) {
	t.Parallel()

	notADir := newFileAsProjectRoot(t)

	// Unusable project root triggers NewProcessor storage error in runDiscover.
	cmdDiscover := NewDiscoverCmd()
	cli.SetContext(cmdDiscover, cli.ContextForProjectRoot(notADir))
	err := runDiscover(cmdDiscover, "BLI-1", 1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get storage")

	// Unusable project root triggers NewProcessor storage error in runExport.
	cmdExport := NewExportCmd()
	cli.SetContext(cmdExport, cli.ContextForProjectRoot(notADir))
	err = runExport(cmdExport, "databook", "goal", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get storage")

	// Type-mismatched flag triggers FlagBag error in NewExportCmd RunE.
	badCmd := NewExportCmd()
	badCmd.ResetFlags()
	badCmd.Flags().Int("format", 1, "")
	badCmd.Flags().String("kind", "", "")
	badCmd.Flags().String("output", "", "")
	err = badCmd.RunE(badCmd, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "trying to get string")
}

func TestRunExport_AllKindsSkipsListErrorsAndJSONLDFailure(t *testing.T) {
	t.Parallel()

	// All-kinds mode skips kinds that error or return nil results and exports remaining objects.
	mockSkip := &mockElevationStorage{
		listFn: func(filter storage.ListFilter) (*storage.QueryResult, error) {
			switch filter.Kind {
			case objects.KindGoal:
				return &storage.QueryResult{
					Objects: []map[string]any{
						{
							objects.FieldKeyID:    "GOAL-SKIP-001",
							objects.FieldKeyKind:  objects.KindGoal,
							objects.FieldKeyTitle: "Surviving Goal",
						},
					},
				}, nil
			case objects.KindBacklogItem:
				return nil, errors.New("transient kind list error")
			default:
				return nil, nil
			}
		},
	}
	cmd := NewExportCmd()
	_, buf := setupElevationCmdWithMockStorage(t, cmd, mockSkip)
	require.NoError(t, runExport(cmd, "databook", "", ""))
	assert.Contains(t, buf.String(), "GOAL-SKIP-001")

	// Unmarshalable property triggers ExportToJSONLD serialization error.
	mockBadJSON := &mockElevationStorage{
		listFn: func(filter storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{
				Objects: []map[string]any{
					{
						objects.FieldKeyID:    "GOAL-NAN-001",
						objects.FieldKeyKind:  objects.KindGoal,
						objects.FieldKeyTitle: "Bad Float Property",
						"invalid_float":       math.NaN(),
					},
				},
			}, nil
		},
	}
	cmdBad := NewExportCmd()
	setupElevationCmdWithMockStorage(t, cmdBad, mockBadJSON)
	err := runExport(cmdBad, "json-ld", "goal", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to serialize JSON-LD DataBook")
}

func TestRunQuery_BoundaryErrors(t *testing.T) {
	notADir := newFileAsProjectRoot(t)

	// Unusable project root without mock storage triggers NewProcessor error.
	cmdProcErr := NewQueryCmd()
	cli.SetContext(cmdProcErr, cli.ContextForProjectRoot(notADir))
	err := runQuery(cmdProcErr, "status=planned", "filter", 0)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get storage")

	// Invalid filter syntax propagates parseFilterQuery error through runQuery.
	testRoot := setupGraphIsolatedProject(t)
	cmdParse := NewQueryCmd()
	cli.SetContext(cmdParse, cli.ContextForProjectRoot(testRoot))
	cmdParse.SetContext(pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), new(bytes.Buffer)))
	err = runQuery(cmdParse, "not_a_valid_predicate", "filter", 0)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid filter expression")

	// Blank language defaults to cypher and surfaces file-backend guidance error.
	cmdBlankLang := NewQueryCmd()
	cli.SetContext(cmdBlankLang, cli.ContextForProjectRoot(testRoot))
	cmdBlankLang.SetContext(pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), new(bytes.Buffer)))
	err = runQuery(cmdBlankLang, "MATCH (n) RETURN n", "   ", 0)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Cypher requires an external graph backend")

	// With injected mock storage, NewProcessor succeeds while StorageFactory fails on file root and returns nil.
	cmdNoFactory := NewQueryCmd()
	sysCtx := pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), new(bytes.Buffer))
	cmdNoFactory.SetContext(cli.WithStorageProvider(sysCtx, &mockElevationStorage{}))
	cli.SetContext(cmdNoFactory, cli.ContextForProjectRoot(notADir))
	err = runQuery(cmdNoFactory, "status=planned", "filter", 0)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "storage factory unavailable")
}

func TestRunQuery_HybridPrimaryAndGenericQueryError(t *testing.T) {
	testRoot := setupGraphIsolatedProject(t)

	storage.SetGraphConnectionProvider(&failingGraphConnectionProvider{
		err: errors.New("synthetic graph pool offline"),
	})
	t.Cleanup(func() {
		storage.SetGraphConnectionProvider(nil)
	})
	t.Setenv(zqkenv.StorageMode().Name(), "hybrid_legacy")
	t.Setenv(zqkenv.MCPAccountID().Name(), "plan-283-test-account")

	cmd := NewQueryCmd()
	buf := new(bytes.Buffer)
	cmd.SetOut(buf)
	cmd.SetErr(buf)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), buf))
	cli.SetContext(cmd, cli.ContextForProjectRoot(testRoot))

	err := runQuery(cmd, "MATCH (n:BacklogItem) RETURN n", "cypher", 0)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "query execution failed")
	assert.Contains(t, err.Error(), "synthetic graph pool offline")
}
