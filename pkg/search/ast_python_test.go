package search

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPythonASTExtractor_RegistrationAndExtraction(t *testing.T) {
	t.Parallel()

	// Verify init() registered PythonASTExtractor for both .py and .pyi.
	reg := DefaultASTRegistry()
	for _, path := range []string{"app/service.py", "stubs/service.pyi", "UPPER.PY"} {
		ext, ok := reg.ForPath(path)
		require.True(t, ok, "expected extractor for %s", path)
		assert.Equal(t, astLangPython, ext.Language())
		assert.ElementsMatch(t, []string{".py", ".pyi"}, ext.Extensions())
	}

	root := t.TempDir()
	pySrc := `
class OuterService:
    class InnerWorker:
        def run_inner(self) -> None:
            pass

    def handle_request(self, payload: str) -> bool:
        return True

    async def flush_async(self) -> None:
        return None

class TabbedService:
	def tab_method(self):
		return 1

async def bootstrap_runtime(env: str) -> OuterService:
    return OuterService()

def helper_util(x: int) -> int:
    return x + 1
`
	pyiSrc := `
class StubClient:
    def fetch(self, url: str) -> bytes: ...

def create_stub() -> StubClient: ...
`
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "service.py"), []byte(pySrc), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "service.pyi"), []byte(pyiSrc), paths.FilePerm644))

	engine := NewEngine(root)
	ctx := context.Background()

	// All symbols across .py and .pyi
	resAll, err := engine.Search(ctx, SearchOptions{Mode: ModeAST})
	require.NoError(t, err)

	byName := make(map[string]Match, len(resAll.Matches))
	for _, m := range resAll.Matches {
		byName[m.SymbolName] = m
	}

	assert.Equal(t, pySymKindClass, byName["OuterService"].SymbolKind)
	assert.Equal(t, pySymKindClass, byName["InnerWorker"].SymbolKind)
	assert.Equal(t, pySymKindMethod, byName["run_inner"].SymbolKind)
	assert.Equal(t, "InnerWorker", byName["run_inner"].Receiver)
	assert.Equal(t, pySymKindMethod, byName["handle_request"].SymbolKind)
	assert.Equal(t, "OuterService", byName["handle_request"].Receiver)
	assert.Equal(t, pySymKindMethod, byName["flush_async"].SymbolKind)
	assert.Equal(t, "OuterService", byName["flush_async"].Receiver)
	assert.Equal(t, pySymKindClass, byName["TabbedService"].SymbolKind)
	assert.Equal(t, pySymKindMethod, byName["tab_method"].SymbolKind)
	assert.Equal(t, "TabbedService", byName["tab_method"].Receiver)
	assert.Equal(t, pySymKindFunc, byName["bootstrap_runtime"].SymbolKind)
	assert.Empty(t, byName["bootstrap_runtime"].Receiver)
	assert.Equal(t, pySymKindFunc, byName["helper_util"].SymbolKind)
	assert.Equal(t, pySymKindClass, byName["StubClient"].SymbolKind)
	assert.Equal(t, pySymKindMethod, byName["fetch"].SymbolKind)
	assert.Equal(t, "StubClient", byName["fetch"].Receiver)
	assert.Equal(t, pySymKindFunc, byName["create_stub"].SymbolKind)

	// Filter by --kind class
	resClasses, err := engine.Search(ctx, SearchOptions{Mode: ModeAST, ASTKind: "class"})
	require.NoError(t, err)
	assert.Len(t, resClasses.Matches, 4)

	// Filter by --kind method and --recv OuterService
	resRecv, err := engine.Search(ctx, SearchOptions{
		Mode:        ModeAST,
		ASTKind:     "method",
		ASTReceiver: "OuterService",
	})
	require.NoError(t, err)
	require.Len(t, resRecv.Matches, 2)

	// Pattern filter (substring via Engine.Search + regex via Extract)
	resSubstr, err := engine.Search(ctx, SearchOptions{
		Mode:    ModeAST,
		ASTKind: "func",
		Query:   "bootstrap_",
	})
	require.NoError(t, err)
	require.Len(t, resSubstr.Matches, 1)
	assert.Equal(t, "bootstrap_runtime", resSubstr.Matches[0].SymbolName)

	resRegex, err := NewPythonASTExtractor().Extract("service.py", []byte(pySrc), SearchOptions{
		Mode:    ModeAST,
		ASTKind: "func",
		Query:   `^bootstrap_`,
		Regex:   true,
	})
	require.NoError(t, err)
	require.Len(t, resRegex, 1)
	assert.Equal(t, "bootstrap_runtime", resRegex[0].SymbolName)
}

func TestPythonASTExtractor_CommentsDocstringsAndMalformedSyntax(t *testing.T) {
	t.Parallel()

	src := `
# def fake_comment_func():
# class FakeCommentClass:

"""
class FakeTripleDoubleClass:
    def fake_triple_double_method(self):
        pass
\"\"\" still inside triple double quotes:
def fake_escaped_triple_double():
    pass
"""

'''
async def fake_triple_single_func():
    pass
'''

class RealProcessor:  # trailing comment with def fake_trailing():
    """Single-line docstring with def fake_inline_doc(): pass"""
    def process(self, text: str) -> str:
        s1 = "def fake_in_double_str(): escaped \" still string"
        s2 = 'class FakeInSingleStr: escaped \' still string'
        return s1 + s2

def real_after_strings() -> None:
    pass
`

	ext := NewPythonASTExtractor()
	matches, err := ext.Extract("processor.py", []byte(src), SearchOptions{Mode: ModeAST})
	require.NoError(t, err)

	got := make(map[string]Match, len(matches))
	for _, m := range matches {
		got[m.SymbolName] = m
	}

	assert.Contains(t, got, "RealProcessor")
	assert.Equal(t, pySymKindClass, got["RealProcessor"].SymbolKind)
	assert.Contains(t, got, "process")
	assert.Equal(t, pySymKindMethod, got["process"].SymbolKind)
	assert.Equal(t, "RealProcessor", got["process"].Receiver)
	assert.Contains(t, got, "real_after_strings")
	assert.Equal(t, pySymKindFunc, got["real_after_strings"].SymbolKind)

	for _, fake := range []string{
		"fake_comment_func",
		"FakeCommentClass",
		"FakeTripleDoubleClass",
		"fake_triple_double_method",
		"fake_escaped_triple_double",
		"fake_triple_single_func",
		"fake_trailing",
		"fake_inline_doc",
		"fake_in_double_str",
		"FakeInSingleStr",
	} {
		assert.NotContains(t, got, fake, "fake symbol %q must not be extracted", fake)
	}

	// Malformed UTF-8, unclosed triple quotes, and unclosed strings must not panic.
	malformedInputs := [][]byte{
		[]byte("\"\"\"unclosed triple quote\ndef hidden():\n    pass\n"),
		[]byte("x = \"unclosed string\ndef visible_next_line():\n    pass\n"),
		append([]byte("def valid_utf8_neighbor():\n    # "), 0xff, 0xfe, 0xfd, '\n'),
	}
	for _, input := range malformedInputs {
		_, extractErr := ext.Extract("malformed.py", input, SearchOptions{Mode: ModeAST})
		require.NoError(t, extractErr)
	}

	// Invalid regex returns an error cleanly.
	_, err = ext.Extract("bad_regex.py", []byte("def ok():\n    pass\n"), SearchOptions{
		Mode:  ModeAST,
		Query: "[unclosed",
		Regex: true,
	})
	require.Error(t, err)
}

func TestPythonASTExtractor_NegativeBoundariesAndConcurrency(t *testing.T) {
	t.Parallel()

	ext := NewPythonASTExtractor()

	// Empty file fails closed.
	matches, err := ext.Extract("empty.py", nil, SearchOptions{Mode: ModeAST})
	require.NoError(t, err)
	assert.Nil(t, matches)

	// Path-traversal and NUL-byte paths fail closed.
	for _, badPath := range []string{"", "   ", "../escape.py", "a/../../secret.py", "sub\\..\\escape.py", "bad\x00.py"} {
		matches, err = ext.Extract(badPath, []byte("def hidden():\n    pass\n"), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		assert.Nil(t, matches, "unsafe path %q must fail closed", badPath)
	}

	// Binary NUL byte fails closed.
	matches, err = ext.Extract("bin.py", []byte("\x00def hidden():\n    pass\n"), SearchOptions{Mode: ModeAST})
	require.NoError(t, err)
	assert.Nil(t, matches)

	// Oversized file fails closed.
	oversized := make([]byte, DefaultMaxASTFileBytes+1)
	for i := range oversized {
		oversized[i] = ' '
	}
	matches, err = ext.Extract("huge.py", oversized, SearchOptions{Mode: ModeAST})
	require.NoError(t, err)
	assert.Nil(t, matches)

	// Oversized single line is skipped safely while normal lines still extract.
	hugeLine := "def skipped_huge(" + strings.Repeat("a", DefaultMaxASTLineBytes+16) + "):\n    pass\ndef kept_normal():\n    pass\n"
	matches, err = ext.Extract("longline.py", []byte(hugeLine), SearchOptions{Mode: ModeAST})
	require.NoError(t, err)
	require.Len(t, matches, 1)
	assert.Equal(t, "kept_normal", matches[0].SymbolName)

	// Non-existent file returns error via ASTSearchFile.
	_, err = ASTSearchFile(filepath.Join(t.TempDir(), "does_not_exist.py"), nil, SearchOptions{Mode: ModeAST})
	require.Error(t, err)

	// Symlink pointing outside workspace is not followed by Engine.Search.
	ws := t.TempDir()
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.py")
	require.NoError(t, fileutil.WriteFile(outsideFile, []byte("def secret_outside():\n    pass\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(ws, "inside.py"), []byte("def inside_ok():\n    pass\n"), paths.FilePerm644))
	require.NoError(t, os.Symlink(outsideFile, filepath.Join(ws, "escape.py")))

	res, err := NewEngine(ws).Search(context.Background(), SearchOptions{Mode: ModeAST})
	require.NoError(t, err)
	names := make(map[string]bool, len(res.Matches))
	for _, m := range res.Matches {
		names[m.SymbolName] = true
	}
	assert.True(t, names["inside_ok"])
	assert.False(t, names["secret_outside"], "symlink outside workspace must not be traversed")

	// Concurrent -race safety across goroutines.
	sample := []byte("class Worker:\n    async def run(self):\n        pass\ndef standalone():\n    pass\n")
	var wg sync.WaitGroup
	const workers = 8
	for i := 0; i < workers; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("python_ast_race_test", "verify PythonASTExtractor race safety").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				got, extractErr := ext.Extract("worker.py", sample, SearchOptions{Mode: ModeAST})
				assert.NoError(t, extractErr)
				assert.Len(t, got, 3)
			}
		})
	}
	wg.Wait()
}
