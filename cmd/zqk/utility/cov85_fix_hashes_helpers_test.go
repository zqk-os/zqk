package utility

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var errCov85WriterClosed = errors.New("cov85 writer closed")

// cov85CountingWriter accepts the first okWrites writes and fails every later one.
type cov85CountingWriter struct {
	buf      bytes.Buffer
	okWrites int
	calls    int
}

func (w *cov85CountingWriter) Write(p []byte) (int, error) {
	w.calls++
	if w.calls > w.okWrites {
		return 0, errCov85WriterClosed
	}
	return w.buf.Write(p)
}

func newCov85FixHashesCmd(w *cov85CountingWriter) *cobra.Command {
	cmd := &cobra.Command{Use: "fix-hashes"}
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), w))
	return cmd
}

func TestCov85OutputSummary_StopsAfterDryRunWriteFails(t *testing.T) {
	t.Parallel()
	w := &cov85CountingWriter{okWrites: 1}
	outputSummary(newCov85FixHashesCmd(w), &FixHashesResult{
		FixedCount: 1, TotalFiles: 1, DryRun: true, Errors: []string{"never printed"},
	})
	assert.Equal(t, 2, w.calls)
	assert.Contains(t, w.buf.String(), "1 would be fixed")
	assert.NotContains(t, w.buf.String(), "never printed")
}

func TestCov85OutputSummary_StopsAfterErrorListWriteFails(t *testing.T) {
	t.Parallel()
	w := &cov85CountingWriter{okWrites: 1}
	outputSummary(newCov85FixHashesCmd(w), &FixHashesResult{
		FixedCount: 1, ErrorCount: 1, TotalFiles: 2, Errors: []string{"bad hash"},
	})
	assert.Equal(t, 2, w.calls)
	assert.Contains(t, w.buf.String(), "1 fixed, 0 skipped, 1 errors (total: 2 objects)")
	assert.NotContains(t, w.buf.String(), "All hashes fixed successfully")
}

func TestCov85OutputSummary_SuccessLineWriteFailure(t *testing.T) {
	t.Parallel()
	w := &cov85CountingWriter{okWrites: 1}
	outputSummary(newCov85FixHashesCmd(w), &FixHashesResult{FixedCount: 2, TotalFiles: 2})
	assert.Equal(t, 2, w.calls)
	assert.NotContains(t, w.buf.String(), "All hashes fixed successfully")
}

func TestCov85OutputSummary_FirstWriteFailureSkipsRest(t *testing.T) {
	t.Parallel()
	w := &cov85CountingWriter{okWrites: 0}
	outputSummary(newCov85FixHashesCmd(w), &FixHashesResult{
		FixedCount: 1, TotalFiles: 1, DryRun: true, Errors: []string{"e"},
	})
	assert.Equal(t, 1, w.calls)
	assert.Empty(t, w.buf.String())
}

func TestCov85OutputSummary_QuietSuppressesSuccessLine(t *testing.T) {
	t.Parallel()
	w := &cov85CountingWriter{okWrites: 10}
	outputSummary(newCov85FixHashesCmd(w), &FixHashesResult{FixedCount: 1, TotalFiles: 1, Quiet: true})
	assert.Equal(t, 1, w.calls)
	assert.Contains(t, w.buf.String(), "1 fixed, 0 skipped, 0 errors")
}

func TestCov85ShowProgress_WriteFailuresAreTolerated(t *testing.T) {
	t.Parallel()
	w := &cov85CountingWriter{okWrites: 0}
	cmd := newCov85FixHashesCmd(w)
	showProgress(cmd, false, 0, 150)
	showProgress(cmd, false, 100, 150)
	showProgress(cmd, false, 50, 150)
	assert.Equal(t, 2, w.calls)
	assert.Empty(t, w.buf.String())
}

func TestCov85CollectFilesFromArgs_RecursiveFiltersAndSkipsAppleDouble(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	nested := filepath.Join(root, "nested")
	require.NoError(t, fileutil.MkdirAll(nested, paths.DirPerm755))
	for name, body := range map[string]string{
		"a.yaml":        "id: A\n",
		"._a.yaml":      "appledouble",
		"notes.md":      "# notes\n",
		"nested/b.yml":  "id: B\n",
		"nested/c.json": "{}",
	} {
		require.NoError(t, fileutil.WriteFile(filepath.Join(root, name), []byte(body), paths.FilePerm644))
	}

	files, errs := collectFilesFromArgs([]string{root}, true, false)
	assert.Empty(t, errs)
	assert.ElementsMatch(t, []string{filepath.Join(root, "a.yaml"), filepath.Join(nested, "b.yml")}, files)
}

func TestCov85CollectFilesFromArgs_MixedArgsKeepGoing(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	single := filepath.Join(root, "one.yml")
	require.NoError(t, fileutil.WriteFile(single, []byte("id: ONE\n"), paths.FilePerm644))
	missing := filepath.Join(root, "missing.yaml")

	files, errs := collectFilesFromArgs([]string{missing, root, single}, false, false)
	assert.Equal(t, []string{single}, files)
	require.Len(t, errs, 2)
	assert.Contains(t, errs[0], "Error accessing "+missing)
	assert.Contains(t, errs[1], "is a directory (use --recursive")
}

func TestCov85ValidateFixHashesFlags_AcceptsValidCombinations(t *testing.T) {
	t.Parallel()
	require.NoError(t, validateFixHashesFlags(&FixHashesFlags{Kind: "goal"}, nil))
	require.NoError(t, validateFixHashesFlags(&FixHashesFlags{Internal: true}, nil))
	require.NoError(t, validateFixHashesFlags(&FixHashesFlags{}, []string{"a.yaml", "b.yaml"}))
}
