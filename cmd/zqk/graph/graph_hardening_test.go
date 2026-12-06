package graph

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestGraphQuery_ValidationAndLimitHardening(t *testing.T) {
	testRoot := setupGraphIsolatedProject(t)

	// Whitespace-only query must fail
	_, err := executeGraphCmd(t, NewQueryCmd(), testRoot, "   \t\n ")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "query string required")

	// Unsupported language must fail closed
	_, err = executeGraphCmd(t, NewQueryCmd(), testRoot, "--language", "sql", "MATCH (n) RETURN n")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported query language")

	// Negative limit must fail closed
	_, err = executeGraphCmd(t, NewQueryCmd(), testRoot, "--limit", "-1", "MATCH (n) RETURN n")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--limit must be >= 0")

	// applyQueryLimit must truncate objects while preserving Meta/Groups and tolerate nil
	assert.Nil(t, applyQueryLimit(nil, 5))
	orig := &storage.QueryResult{
		Objects: []map[string]any{
			{objects.FieldKeyID: "A"},
			{objects.FieldKeyID: "B"},
			{objects.FieldKeyID: "C"},
		},
		Meta: map[string]any{"source": "test"},
	}
	limited := applyQueryLimit(orig, 2)
	require.Len(t, limited.Objects, 2)
	assert.Equal(t, "A", limited.Objects[0][objects.FieldKeyID])
	assert.Equal(t, "B", limited.Objects[1][objects.FieldKeyID])
	assert.Equal(t, "test", limited.Meta["source"])
	assert.Len(t, applyQueryLimit(orig, 0).Objects, 3)

	// outputQueryResults must tolerate nil result without panicking
	buf := new(bytes.Buffer)
	cmd := NewQueryCmd()
	cmd.SetContext(pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), buf))
	cli.SetContext(cmd, cli.ContextForProjectRoot(testRoot))
	cmd.SetOut(buf)
	proc, err := cli.NewProcessor(cmd)
	require.NoError(t, err)
	require.NoError(t, outputQueryResults(cmd, proc, nil))
	assert.Contains(t, buf.String(), "No results found.")
}

func TestGraphDiscover_InputValidationAndNilRender(t *testing.T) {
	testRoot := setupGraphIsolatedProject(t)

	// Blank ID rejected
	_, err := executeGraphCmd(t, NewDiscoverCmd(), testRoot, "   ")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "object id must not be empty")

	// Negative depth rejected
	_, err = executeGraphCmd(t, NewDiscoverCmd(), testRoot, "BLI-1", "--depth", "-2")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--depth must be >= 0")

	// Nil node render must be a safe no-op
	var sb strings.Builder
	renderTree(&sb, nil, "", true, true)
	assert.Empty(t, sb.String())
}

func TestGraphExport_CaseInsensitiveFormatAtomicAndNulPath(t *testing.T) {
	testRoot := setupGraphIsolatedProject(t)

	// Case-insensitive format ("TTL", "JSON-LD") and default format label on file write
	outFile := filepath.Join(t.TempDir(), "graph.jsonld")
	out, err := executeGraphCmd(t, NewExportCmd(), testRoot, "--kind", "goal", "--format", " JSON-LD ", "--output", outFile)
	require.NoError(t, err)
	assert.Contains(t, out, "(format: json-ld)")
	raw, readErr := fileutil.ReadFile(outFile)
	require.NoError(t, readErr)
	assert.Contains(t, string(raw), "@context")

	// Empty format writes default "databook" label
	outFile2 := filepath.Join(t.TempDir(), "graph-default.jsonld")
	out2, err := executeGraphCmd(t, NewExportCmd(), testRoot, "--kind", "goal", "--format", "", "--output", outFile2)
	require.NoError(t, err)
	assert.Contains(t, out2, "(format: databook)")

	// NUL byte in output path rejected
	_, err = executeGraphCmd(t, NewExportCmd(), testRoot, "--kind", "goal", "--output", filepath.Join(t.TempDir(), "bad\x00.json"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "NUL byte")
}
