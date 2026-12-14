package grep

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/search"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
	"gopkg.in/yaml.v3"
)

func TestNewGrepCmd(t *testing.T) {
	t.Parallel()

	cmd := NewGrepCmd()
	require.NotNil(t, cmd)
	assert.Equal(t, "grep [query] [path]", cmd.Use)
	assert.Contains(t, cmd.Aliases, "zgrep")
	assert.NotNil(t, cmd.Flags().Lookup("ignore-case"))
	assert.NotNil(t, cmd.Flags().Lookup("ast"))
	assert.NotNil(t, cmd.Flags().Lookup("max-tokens"))
	assert.NotNil(t, cmd.Flags().Lookup("format"))
	assert.NotNil(t, cmd.Flags().Lookup("compact"))
	assert.NotNil(t, cmd.Flags().Lookup("files-with-matches"))
	assert.NotNil(t, cmd.Flags().Lookup("count"))
	assert.NotContains(t, cmd.Long, "sub-15ms")
}

func TestAuditGrep(t *testing.T) {
	auditor := qa.NewASTAuditor()
	violations, err := auditor.AuditFile("grep.go")
	require.NoError(t, err)
	for _, v := range violations {
		if v.Severity == "high" || v.Severity == "medium" || v.Severity == "error" {
			t.Errorf("Prohibited violation [%s] %s at line %d: %s", v.Severity, v.Type, v.Pos.Line, v.Message)
		}
	}
}

func setupTestCodebase(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()

	goCode := `package sample

// Engine performs quantum orchestration.
type Engine struct {
	ID string
}

// Start initiates the engine loop.
func (e *Engine) Start() error {
	return nil
}

// StopEngine halts the engine.
func StopEngine() bool {
	return true
}
`
	txtContent := "Quantum engine notes and Engine documentation.\n"

	err := fileutil.WriteFile(filepath.Join(dir, "engine.go"), []byte(goCode), paths.FilePerm644)
	require.NoError(t, err)

	err = fileutil.WriteFile(filepath.Join(dir, "notes.txt"), []byte(txtContent), paths.FilePerm644)
	require.NoError(t, err)

	return dir
}

// TestGrepCmd_FunctionalAcceptance satisfies CRIT-1791580891099223000-6d0fbb45:
// AST indexing, trigram candidate search, receiver queries, and token budgeting.
func TestGrepCmd_FunctionalAcceptance(t *testing.T) {
	dir := setupTestCodebase(t)

	t.Run("literal text search", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"Engine", dir})

		err := cmd.Execute()
		require.NoError(t, err)
		output := buf.String()
		assert.Contains(t, output, "engine.go")
		assert.Contains(t, output, "notes.txt")
	})

	t.Run("case-insensitive search", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--ignore-case", "quantum", dir})

		err := cmd.Execute()
		require.NoError(t, err)
		output := buf.String()
		assert.Contains(t, output, "engine.go")
		assert.Contains(t, output, "notes.txt")
	})

	t.Run("ast mode - struct search", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--ast", "--kind", "struct", dir})

		err := cmd.Execute()
		require.NoError(t, err)
		output := buf.String()
		assert.Contains(t, output, "engine.go")
		assert.Contains(t, output, "[struct]")
		assert.Contains(t, output, "Engine")
		assert.NotContains(t, output, "notes.txt")
	})

	t.Run("ast mode - receiver search", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--ast", "--recv", "Engine", dir})

		err := cmd.Execute()
		require.NoError(t, err)
		output := buf.String()
		assert.Contains(t, output, "engine.go")
		assert.Contains(t, output, "(Engine)")
		assert.Contains(t, output, "Start")
		assert.NotContains(t, output, "StopEngine")
	})

	t.Run("ast mode - function search", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--ast", "--kind", "func", dir})

		err := cmd.Execute()
		require.NoError(t, err)
		output := buf.String()
		assert.Contains(t, output, "Start")
		assert.Contains(t, output, "StopEngine")
	})

	t.Run("token budgeted json output", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"Engine", dir, "-f", "json", "--max-tokens", "2000"})

		err := cmd.Execute()
		require.NoError(t, err)

		var res search.SearchResult
		err = json.Unmarshal(buf.Bytes(), &res)
		require.NoError(t, err)
		assert.NotEmpty(t, res.Matches)
		assert.Greater(t, res.EstimatedTokens, 0)
		assert.GreaterOrEqual(t, res.EstimatedTokens, buf.Len()/search.BytesPerToken)
		assert.False(t, res.Truncated)
	})

	t.Run("compact grouped output via -f compact and --compact", func(t *testing.T) {
		var jsonBuf bytes.Buffer
		cmdJSON := NewGrepCmd()
		cmdJSON.SetOut(&jsonBuf)
		cmdJSON.SetArgs([]string{"Engine", dir, "-f", "json", "--max-tokens", "2000"})
		require.NoError(t, cmdJSON.Execute())

		for _, args := range [][]string{
			{"Engine", dir, "-f", "compact", "--max-tokens", "2000"},
			{"Engine", dir, "--compact", "--max-tokens", "2000"},
		} {
			cmd := NewGrepCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetArgs(args)

			err := cmd.Execute()
			require.NoError(t, err)
			out := buf.String()
			assert.Contains(t, out, "engine.go\n")
			assert.Contains(t, out, "  4:type Engine struct {")
			assert.NotContains(t, out, `"line_content"`)
			assert.NotContains(t, out, "# ... truncated")
			assert.Less(t, len(out), jsonBuf.Len())
		}
	})

	t.Run("yaml output format", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"Engine", dir, "-f", "yaml"})

		err := cmd.Execute()
		require.NoError(t, err)

		var res search.SearchResult
		err = yaml.Unmarshal(buf.Bytes(), &res)
		require.NoError(t, err)
		assert.NotEmpty(t, res.Matches)
	})

	t.Run("reindex trigram cache", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--reindex", dir})

		err := cmd.Execute()
		require.NoError(t, err)
		assert.Contains(t, buf.String(), "Trigram index successfully rebuilt")
	})
}

// TestGrepCmd_BoundaryAndErrorHandling satisfies CRIT-1791580891099224000-1e96aac4:
// Missing queries, regex syntax errors, invalid paths, and budgeting caps.
func TestGrepCmd_BoundaryAndErrorHandling(t *testing.T) {
	dir := setupTestCodebase(t)

	t.Run("missing search query error", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{})

		err := cmd.Execute()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "search query required")
	})

	t.Run("path flag specified explicitly", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"Engine", "--path", dir})

		err := cmd.Execute()
		require.NoError(t, err)
		assert.Contains(t, buf.String(), "engine.go")
	})

	t.Run("non-existent directory", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"Engine", filepath.Join(dir, "nonexistent-subpath-xyz")})

		err := cmd.Execute()
		require.Error(t, err)
	})

	t.Run("valid regex search", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--regex", "func.*Start", dir})

		err := cmd.Execute()
		require.NoError(t, err)
		assert.Contains(t, buf.String(), "func (e *Engine) Start()")
	})

	t.Run("invalid regex returns error", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--regex", "[unclosed-bracket(", dir})

		err := cmd.Execute()
		require.Error(t, err)
	})

	t.Run("word match ignores substrings", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--word-regexp", "Eng", dir})

		err := cmd.Execute()
		require.NoError(t, err)
		assert.Empty(t, buf.String())
	})

	t.Run("file extension filter", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--ext", "txt", "Engine", dir})

		err := cmd.Execute()
		require.NoError(t, err)
		output := buf.String()
		assert.Contains(t, output, "notes.txt")
		assert.NotContains(t, output, "engine.go")
	})

	t.Run("max token truncation with small token budget", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		// Set token budget low enough to force truncation
		cmd.SetArgs([]string{"Engine", dir, "-f", "json", "--max-tokens", "10"})

		err := cmd.Execute()
		require.NoError(t, err)

		var res search.SearchResult
		err = json.Unmarshal(buf.Bytes(), &res)
		require.NoError(t, err)
		assert.True(t, res.Truncated)
		assert.Equal(t, "max_tokens", res.TruncateReason)
	})

	t.Run("compact output emits truncation marker when truncated by max-tokens", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"Engine", dir, "-f", "compact", "--max-tokens", "25"})

		err := cmd.Execute()
		require.NoError(t, err)

		out := buf.String()
		assert.Contains(t, out, "# ... truncated")
		assert.Contains(t, out, "max_tokens")
	})

	t.Run("empty matches result is clean exit", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"NonExistentTokenPattern12345XYZ", dir})

		err := cmd.Execute()
		require.NoError(t, err)
		assert.Empty(t, buf.String())
	})

	t.Run("negative max-tokens returns validation error", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"Engine", dir, "--max-tokens", "-5"})

		err := cmd.Execute()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--max-tokens must be >= 0")
	})
}

func TestGrepCmd_TrigramCacheAutoRefresh_Issue1627(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	// Create >50 filler files so the persistent trigram index cache is activated.
	fillerDir := filepath.Join(dir, "filler")
	require.NoError(t, fileutil.EnsureDir(fillerDir))
	for i := 0; i < 55; i++ {
		p := filepath.Join(fillerDir, fmt.Sprintf("item_%03d.txt", i))
		require.NoError(t, fileutil.WriteFile(p, []byte(fmt.Sprintf("filler content %d\n", i)), paths.FilePerm644))
	}
	editPath := filepath.Join(dir, "edit.txt")
	newPath := filepath.Join(dir, "new.txt")
	require.NoError(t, fileutil.WriteFile(editPath, []byte("needle_v1\n"), paths.FilePerm644))

	runGrep := func(query string) string {
		t.Helper()
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{query, dir, "-f", "compact"})
		require.NoError(t, cmd.Execute())
		return buf.String()
	}

	// 1. Initial search builds and caches the trigram index.
	outV1 := runGrep("needle_v1")
	assert.Contains(t, outV1, "edit.txt")

	// 2. Add new.txt and overwrite edit.txt with same-length needle_v2 without --reindex.
	require.NoError(t, fileutil.WriteFile(newPath, []byte("brand_new\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(editPath, []byte("needle_v2\n"), paths.FilePerm644))

	outNew := runGrep("brand_new")
	assert.Contains(t, outNew, "new.txt")

	outV2 := runGrep("needle_v2")
	assert.Contains(t, outV2, "edit.txt")

	outOld := runGrep("needle_v1")
	assert.NotContains(t, outOld, "edit.txt")

	// 3. Deleting new.txt removes it cleanly from subsequent searches.
	require.NoError(t, fileutil.Remove(newPath))
	assert.NotContains(t, runGrep("brand_new"), "new.txt")

	// 4. Symlink pointing outside repo root is NOT followed during incremental refresh.
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "external.txt")
	require.NoError(t, fileutil.WriteFile(outsideFile, []byte("external_symlink_secret\n"), paths.FilePerm644))
	require.NoError(t, os.Symlink(outsideFile, filepath.Join(dir, "escape.txt")))
	assert.NotContains(t, runGrep("external_symlink_secret"), "escape.txt")
}

// TestGrepCmd_DeterministicUnderMaxTokens_Issue2866 verifies the acceptance criteria
// from issue #2866: running the same zqk grep query 20 times on an unchanged multi-file
// tree with --max-tokens 300 produces byte-identical output on every run and reports
// total matches and total files in the truncation note.
func TestGrepCmd_DeterministicUnderMaxTokens_Issue2866(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	subdirs := []string{"a_docs", "b_docs", "c_docs", "d_docs"}
	for _, sd := range subdirs {
		require.NoError(t, fileutil.EnsureDir(filepath.Join(dir, sd)))
	}

	const totalFiles = 19
	totalMatches := 0
	for i := 0; i < totalFiles; i++ {
		sd := subdirs[i%len(subdirs)]
		linesInFile := 18
		if i < 14 {
			linesInFile = 19 // 14*19 + 5*18 = 356 matches across 19 files
		}
		var b bytes.Buffer
		fmt.Fprintf(&b, "# Doc %02d\n", i)
		for l := 1; l <= linesInFile; l++ {
			fmt.Fprintf(&b, "SRT entry %02d in document %02d with alignment context\n", l, i)
			totalMatches++
		}
		require.NoError(t, fileutil.WriteFile(filepath.Join(dir, sd, fmt.Sprintf("doc_%02d.md", i)), b.Bytes(), paths.FilePerm644))
	}
	require.Equal(t, 356, totalMatches)

	runOnce := func(args ...string) string {
		t.Helper()
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs(args)
		require.NoError(t, cmd.Execute())
		return buf.String()
	}

	t.Run("compact format 20 runs byte-identical with total counts", func(t *testing.T) {
		baseline := runOnce("SRT", dir, "-f", "compact", "--max-tokens", "300")
		assert.Contains(t, baseline, "# ... truncated (showing ")
		assert.Contains(t, baseline, fmt.Sprintf(" of %d matches in ", totalMatches))
		assert.Contains(t, baseline, fmt.Sprintf(" of %d files; max_tokens)", totalFiles))

		for i := 1; i < 20; i++ {
			got := runOnce("SRT", dir, "-f", "compact", "--max-tokens", "300")
			require.Equal(t, baseline, got, "compact run %d differed from baseline", i)
		}
	})

	t.Run("default lines format 20 runs byte-identical with total counts", func(t *testing.T) {
		baseline := runOnce("SRT", dir, "--max-tokens", "300")
		assert.Contains(t, baseline, "# ... truncated (showing ")
		assert.Contains(t, baseline, fmt.Sprintf(" of %d matches in ", totalMatches))
		assert.Contains(t, baseline, fmt.Sprintf(" of %d files; max_tokens)", totalFiles))

		for i := 1; i < 20; i++ {
			got := runOnce("SRT", dir, "--max-tokens", "300")
			require.Equal(t, baseline, got, "default format run %d differed from baseline", i)
		}
	})

	t.Run("untruncated compact format 12 runs byte-identical", func(t *testing.T) {
		baseline := runOnce("SRT", dir, "-f", "compact", "-m", "500", "--max-tokens", "20000")
		assert.NotContains(t, baseline, "# ... truncated")

		for i := 1; i < 12; i++ {
			got := runOnce("SRT", dir, "-f", "compact", "-m", "500", "--max-tokens", "20000")
			require.Equal(t, baseline, got, "untruncated run %d differed from baseline", i)
		}
	})
}
