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
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func TestRustASTExtractor_RegistrationAndExtraction(t *testing.T) {
	t.Parallel()

	// Verify init() registered RustASTExtractor for .rs.
	reg := DefaultASTRegistry()
	for _, path := range []string{"src/lib.rs", "MAIN.RS"} {
		ext, ok := reg.ForPath(path)
		require.True(t, ok, "expected extractor for %s", path)
		assert.Equal(t, astLangRust, ext.Language())
		assert.Equal(t, []string{".rs"}, ext.Extensions())
	}

	root := t.TempDir()
	rsSrc := `
pub struct EngineConfig {
    pub workers: usize,
}

pub(crate) enum RunState {
    Idle,
    Running,
}

pub trait Executor {
    fn execute(&self) -> bool;
}

pub type EngineResult<T> = Result<T, String>;

impl EngineConfig {
    pub fn new(workers: usize) -> Self {
        Self { workers }
    }

    pub async fn validate<'a>(&'a self, label: &'a str) -> bool {
        let _ = label;
        self.workers > 0
    }
}

impl<T> Executor for EngineConfig
where
    T: Clone,
{
    fn execute(&self) -> bool {
        true
    }
}

pub const fn default_workers() -> usize {
    4
}

pub extern "C" fn ffi_entry() {}
`
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "engine.rs"), []byte(rsSrc), paths.FilePerm644))

	engine := NewEngine(root)
	ctx := context.Background()

	resAll, err := engine.Search(ctx, SearchOptions{Mode: ModeAST})
	require.NoError(t, err)

	byKey := make(map[string]Match, len(resAll.Matches))
	for _, m := range resAll.Matches {
		byKey[m.SymbolKind+":"+m.SymbolName] = m
	}

	assert.Contains(t, byKey, "struct:EngineConfig")
	assert.Contains(t, byKey, "enum:RunState")
	assert.Contains(t, byKey, "trait:Executor")
	assert.Contains(t, byKey, "type:EngineResult")
	assert.Contains(t, byKey, "method:new")
	assert.Equal(t, "EngineConfig", byKey["method:new"].Receiver)
	assert.Contains(t, byKey, "method:validate")
	assert.Equal(t, "EngineConfig", byKey["method:validate"].Receiver)
	assert.Contains(t, byKey, "method:execute")
	assert.Equal(t, "EngineConfig", byKey["method:execute"].Receiver)
	assert.Contains(t, byKey, "func:default_workers")
	assert.Empty(t, byKey["func:default_workers"].Receiver)
	assert.Contains(t, byKey, "func:ffi_entry")

	// Filter by --kind trait and --kind interface alias
	for _, kind := range []string{"trait", "interface"} {
		resTrait, searchErr := engine.Search(ctx, SearchOptions{Mode: ModeAST, ASTKind: kind})
		require.NoError(t, searchErr)
		require.Len(t, resTrait.Matches, 1)
		assert.Equal(t, "Executor", resTrait.Matches[0].SymbolName)
	}

	// Filter by --kind enum
	resEnum, err := engine.Search(ctx, SearchOptions{Mode: ModeAST, ASTKind: "enum"})
	require.NoError(t, err)
	require.Len(t, resEnum.Matches, 1)
	assert.Equal(t, "RunState", resEnum.Matches[0].SymbolName)

	// Filter by --kind method --recv EngineConfig
	resRecv, err := engine.Search(ctx, SearchOptions{
		Mode:        ModeAST,
		ASTKind:     "method",
		ASTReceiver: "EngineConfig",
	})
	require.NoError(t, err)
	assert.Len(t, resRecv.Matches, 3)

	// Filter by substring query via Engine.Search and regex query via Extract
	resSubstr, err := engine.Search(ctx, SearchOptions{
		Mode:    ModeAST,
		ASTKind: "func",
		Query:   "ffi_",
	})
	require.NoError(t, err)
	require.Len(t, resSubstr.Matches, 1)
	assert.Equal(t, "ffi_entry", resSubstr.Matches[0].SymbolName)

	resRegex, err := NewRustASTExtractor().Extract("engine.rs", []byte(rsSrc), SearchOptions{
		Mode:    ModeAST,
		ASTKind: "func",
		Query:   `^ffi_`,
		Regex:   true,
	})
	require.NoError(t, err)
	require.Len(t, resRegex, 1)
	assert.Equal(t, "ffi_entry", resRegex[0].SymbolName)
}

func TestRustASTExtractor_CommentsStringsCharLiteralsAndMalformedSyntax(t *testing.T) {
	t.Parallel()

	src := `
// pub fn fake_line_comment() {}
/*
pub struct FakeBlockStruct;
/* nested block comment
pub fn fake_nested_block_fn() {}
*/
pub enum FakeStillInOuterBlock { A }
*/
/* inline */ pub fn real_after_block<'a>(s: &'a str) -> char {
    let fake_str = "pub fn fake_in_string() { { \"escaped\" }";
    let open_brace = '{';
    let close_brace = '}';
    let escaped_quote = '\'';
    let _ = (fake_str, s, open_brace, close_brace, escaped_quote);
    'a'
}

}}}} // extra closing braces on malformed syntax

pub struct RealNode;

impl RealNode {
    // fn fake_commented_method(&self) {}
    pub fn real_method(&self) {
        let braces = "}}}";
        let _ = braces;
    }
}

pub fn real_after_impl() {}
`

	ext := NewRustASTExtractor()
	matches, err := ext.Extract("adversarial.rs", []byte(src), SearchOptions{Mode: ModeAST})
	require.NoError(t, err)

	got := make(map[string]Match, len(matches))
	for _, m := range matches {
		got[m.SymbolKind+":"+m.SymbolName] = m
	}

	assert.Contains(t, got, "func:real_after_block")
	assert.Contains(t, got, "struct:RealNode")
	assert.Contains(t, got, "method:real_method")
	assert.Equal(t, "RealNode", got["method:real_method"].Receiver)
	assert.Contains(t, got, "func:real_after_impl")
	assert.Empty(t, got["func:real_after_impl"].Receiver)

	for _, fake := range []string{
		"func:fake_line_comment",
		"struct:FakeBlockStruct",
		"func:fake_nested_block_fn",
		"enum:FakeStillInOuterBlock",
		"func:fake_in_string",
		"method:fake_commented_method",
		"func:fake_commented_method",
	} {
		assert.NotContains(t, got, fake, "fake symbol %q must not be extracted", fake)
	}

	// Unclosed comments, unclosed strings, malformed UTF-8, and unbalanced braces must not panic.
	malformedInputs := [][]byte{
		[]byte("/* unclosed block comment\npub fn hidden() {}\n"),
		[]byte("let s = \"unclosed string\npub fn visible_next() {}\n"),
		[]byte("impl Broken {\n    fn m(&self) { {{{\n"),
		append([]byte("pub fn valid_utf8_neighbor() {\n    // "), 0xff, 0xfe, '\n', '}', '\n'),
	}
	for _, input := range malformedInputs {
		_, extractErr := ext.Extract("malformed.rs", input, SearchOptions{Mode: ModeAST})
		require.NoError(t, extractErr)
	}

	// Invalid regex returns an error cleanly.
	_, err = ext.Extract("bad_regex.rs", []byte("pub fn ok() {}"), SearchOptions{
		Mode:  ModeAST,
		Query: "[unclosed",
		Regex: true,
	})
	require.Error(t, err)
}

func TestRustASTExtractor_NegativeBoundariesAndConcurrency(t *testing.T) {
	t.Parallel()

	ext := NewRustASTExtractor()

	// Empty file fails closed.
	matches, err := ext.Extract("empty.rs", nil, SearchOptions{Mode: ModeAST})
	require.NoError(t, err)
	assert.Nil(t, matches)

	// Path-traversal and NUL-byte paths fail closed.
	for _, badPath := range []string{"", "   ", "../escape.rs", "a/../../secret.rs", "sub\\..\\escape.rs", "bad\x00.rs"} {
		matches, err = ext.Extract(badPath, []byte("pub fn hidden() {}\n"), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		assert.Nil(t, matches, "unsafe path %q must fail closed", badPath)
	}

	// Binary NUL byte fails closed.
	matches, err = ext.Extract("bin.rs", []byte("\x00pub fn hidden() {}\n"), SearchOptions{Mode: ModeAST})
	require.NoError(t, err)
	assert.Nil(t, matches)

	// Oversized file fails closed.
	oversized := make([]byte, DefaultMaxASTFileBytes+1)
	for i := range oversized {
		oversized[i] = ' '
	}
	matches, err = ext.Extract("huge.rs", oversized, SearchOptions{Mode: ModeAST})
	require.NoError(t, err)
	assert.Nil(t, matches)

	// Oversized single line is skipped safely while normal lines still extract.
	hugeLine := "pub fn skipped_huge(" + strings.Repeat("a", DefaultMaxASTLineBytes+16) + ") {}\npub fn kept_normal() {}\n"
	matches, err = ext.Extract("longline.rs", []byte(hugeLine), SearchOptions{Mode: ModeAST})
	require.NoError(t, err)
	require.Len(t, matches, 1)
	assert.Equal(t, "kept_normal", matches[0].SymbolName)

	// Non-existent file returns error via ASTSearchFile.
	_, err = ASTSearchFile(filepath.Join(t.TempDir(), "does_not_exist.rs"), nil, SearchOptions{Mode: ModeAST})
	require.Error(t, err)

	// Symlink pointing outside workspace is not followed by Engine.Search.
	ws := t.TempDir()
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.rs")
	require.NoError(t, fileutil.WriteFile(outsideFile, []byte("pub fn secret_outside() {}\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(ws, "inside.rs"), []byte("pub fn inside_ok() {}\n"), paths.FilePerm644))
	require.NoError(t, os.Symlink(outsideFile, filepath.Join(ws, "escape.rs")))

	res, err := NewEngine(ws).Search(context.Background(), SearchOptions{Mode: ModeAST})
	require.NoError(t, err)
	names := make(map[string]bool, len(res.Matches))
	for _, m := range res.Matches {
		names[m.SymbolName] = true
	}
	assert.True(t, names["inside_ok"])
	assert.False(t, names["secret_outside"], "symlink outside workspace must not be traversed")

	// Concurrent -race safety across goroutines.
	sample := []byte("pub struct Worker;\nimpl Worker {\n    pub async fn run(&self) {}\n}\npub fn standalone() {}\n")
	var wg sync.WaitGroup
	const workers = 8
	for i := 0; i < workers; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("rust_ast_race_test", "verify RustASTExtractor race safety").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				got, extractErr := ext.Extract("worker.rs", sample, SearchOptions{Mode: ModeAST})
				assert.NoError(t, extractErr)
				assert.Len(t, got, 3)
			}
		})
	}
	wg.Wait()
}

func TestRustLineSanitizer_LifetimesRawStringsAndByteLiterals(t *testing.T) {
	t.Parallel()

	s := NewRustLineSanitizer()
	lines := []string{
		`pub fn parse<'a, 'static_ref>(input: &'a str, raw_id: usize) -> &'a str {`,
		`    let c1 = 'x'; let c2 = '\''; let c3 = '\x7b'; let c4 = '\u{1F600}'; let c5 = '🦀';`,
		`    let b1 = b'a'; let b2 = b'\''; let b3 = b'\x7f'; let bs = b"pub fn fake() {}"; let cs = c"fn nope()";`,
		`    let r1 = r#"fn fake_raw() { /* not a comment */ 'a "nested" "#;`,
		`    let r2 = br##"multi-line raw "# start`,
		`pub fn hidden_in_multiline_raw() {}`,
		`/* unclosed inside raw "##;`,
		`    'outer: loop { break 'outer; }`,
		`    let r#type = 1;`,
		`    input`,
		`}`,
	}

	got := make([]string, len(lines))
	for i, line := range lines {
		got[i] = s.SanitizeLine([]byte(line))
		assert.Equal(t, len(line), len(got[i]), "byte length must be preserved on line %d", i+1)
	}

	assert.Contains(t, got[0], "<'a, 'static_ref>(input: &'a str")
	assert.NotContains(t, got[1], "'x'")
	assert.NotContains(t, got[1], "'\\''")
	assert.NotContains(t, got[1], "{")
	assert.NotContains(t, got[1], "🦀")
	assert.NotContains(t, got[2], "b'a'")
	assert.NotContains(t, got[2], "b'\\''")
	assert.NotContains(t, got[2], "b'\\x7f'")
	assert.NotContains(t, got[2], "fake")
	assert.NotContains(t, got[2], "nope")
	assert.NotContains(t, got[3], "fake_raw")
	assert.NotContains(t, got[4], "start")
	assert.Empty(t, strings.TrimSpace(got[5]))
	assert.NotContains(t, got[6], "/*")
	assert.Contains(t, got[6], ";")
	assert.Contains(t, got[7], "'outer: loop { break 'outer; }")
	assert.Contains(t, got[8], "r#type")

	// Extractor handles modules, lifetime-parameterized trait impls, and ignores raw-string decoys.
	modSrc := `
pub mod network {
    pub fn connect<'a>(host: &'a str) -> &'a str {
        let _decoy = r#"
pub fn fake_inside_raw() {}
"#;
        host
    }
}

pub trait Codec<'a> {
    fn decode(&self, buf: &'a [u8]) -> &'a str;
}

pub struct Frame<'a> {
    pub data: &'a str,
}

impl<'a> Codec<'a> for Frame<'a> {
    fn decode(&self, _buf: &'a [u8]) -> &'a str {
        self.data
    }
}
`
	matches, err := NewRustASTExtractor().Extract("net.rs", []byte(modSrc), SearchOptions{Mode: ModeAST})
	require.NoError(t, err)
	keys := make(map[string]Match, len(matches))
	for _, m := range matches {
		keys[m.SymbolKind+":"+m.SymbolName] = m
	}
	assert.Contains(t, keys, "module:network")
	assert.Contains(t, keys, "func:connect")
	assert.Contains(t, keys, "trait:Codec")
	assert.Contains(t, keys, "struct:Frame")
	assert.Contains(t, keys, "method:decode")
	assert.Equal(t, "Frame", keys["method:decode"].Receiver)
	assert.NotContains(t, keys, "func:fake_inside_raw")

	// Concurrent sanitizer instances are race-free.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("rust_sanitizer_race_test", "verify NewRustLineSanitizer race safety").StartSimple(func() {
			defer wg.Done()
			local := NewRustLineSanitizer()
			for _, l := range lines {
				_ = local.SanitizeLine([]byte(l))
			}
		})
	}
	wg.Wait()
}

func TestRustAST_ASTAuditorZeroHighMedium(t *testing.T) {
	t.Parallel()
	auditor := qa.NewASTAuditor()
	violations, err := auditor.AuditFile("ast_rust.go")
	require.NoError(t, err, "AuditFile(ast_rust.go) failed")
	for _, v := range violations {
		sev := strings.ToLower(v.Severity)
		if sev == "high" || sev == "medium" || sev == "error" {
			t.Errorf("ASTAuditor violation in ast_rust.go:%d [%s/%s]: %s", v.Pos.Line, v.Severity, v.Type, v.Message)
		}
	}
}
