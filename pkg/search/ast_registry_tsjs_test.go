package search

import (
	"context"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubASTExtractor struct {
	lang string
	exts []string
}

func (s *stubASTExtractor) Language() string     { return s.lang }
func (s *stubASTExtractor) Extensions() []string { return s.exts }
func (s *stubASTExtractor) Extract(filePath string, _ []byte, _ SearchOptions) ([]Match, error) {
	return []Match{{File: filePath, Line: 1, Column: 1, SymbolKind: "func", SymbolName: s.lang + "Sym"}}, nil
}

func TestASTExtractorRegistry_RegisterLookupAndThreadSafety(t *testing.T) {
	t.Parallel()

	// Nil receiver safety
	var nilReg *ASTExtractorRegistry
	nilReg.Register(&stubASTExtractor{lang: "demo", exts: []string{".demo"}})
	_, ok := nilReg.ForPath("a.demo")
	assert.False(t, ok)
	assert.Nil(t, nilReg.SupportedExtensions())

	reg := NewASTExtractorRegistry()
	// Nil extractor and empty extensions are ignored safely
	reg.Register(nil)
	reg.Register(&stubASTExtractor{lang: "empty", exts: nil})
	reg.Register(&stubASTExtractor{lang: "blank", exts: []string{"", "   "}})
	assert.Empty(t, reg.SupportedExtensions())

	// Extension normalization (uppercase, missing leading dot)
	stub := &stubASTExtractor{lang: "custom", exts: []string{"ZZZ", " .AAA "}}
	reg.Register(stub)

	got, ok := reg.ForPath("dir/file.aaa")
	require.True(t, ok)
	assert.Equal(t, "custom", got.Language())

	got, ok = reg.ForPath("dir/FILE.ZZZ")
	require.True(t, ok)
	assert.Equal(t, "custom", got.Language())

	_, ok = reg.ForPath("noext")
	assert.False(t, ok)
	_, ok = reg.ForPath("dir/file.unknown")
	assert.False(t, ok)

	exts := reg.SupportedExtensions()
	assert.Equal(t, []string{".aaa", ".zzz"}, exts)
	assert.True(t, sort.StringsAreSorted(exts))

	// Concurrent Register / ForPath / SupportedExtensions under -race
	var wg sync.WaitGroup
	const workers = 8
	for i := 0; i < workers; i++ {
		wg.Add(1)
		idx := i
		goroutinelabels.NewGoroutine("ast_registry_race_test", "verify ASTExtractorRegistry thread safety").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				if idx%2 == 0 {
					reg.Register(&stubASTExtractor{lang: "worker", exts: []string{".w1", ".w2"}})
				} else {
					_, _ = reg.ForPath("sample.w1")
					_ = reg.SupportedExtensions()
				}
			}
		})
	}
	wg.Wait()

	// Default registry checks
	def := DefaultASTRegistry()
	goExtObj, ok := def.ForPath("main.go")
	require.True(t, ok)
	assert.Equal(t, "go", goExtObj.Language())
	assert.Equal(t, []string{".go"}, goExtObj.Extensions())

	tsExtObj, ok := def.ForPath("component.tsx")
	require.True(t, ok)
	assert.Equal(t, "typescript", tsExtObj.Language())
	assert.ElementsMatch(t, []string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs"}, tsExtObj.Extensions())

	pyExtObj, ok := def.ForPath("script.py")
	require.True(t, ok)
	assert.Equal(t, "python", pyExtObj.Language())
	assert.ElementsMatch(t, []string{".py", ".pyi"}, pyExtObj.Extensions())

	assert.False(t, isPolyglotASTExt(".go"))
	assert.False(t, isPolyglotASTExt(""))
	assert.True(t, isPolyglotASTExt(".ts"))
	assert.True(t, isPolyglotASTExt(".TSX"))
}

func TestASTSearchFile_FailClosedBoundaries(t *testing.T) {
	t.Parallel()

	// Unsupported extension returns nil, nil
	matches, err := ASTSearchFile("notes.txt", []byte("function fake() {}"), SearchOptions{Mode: ModeAST})
	require.NoError(t, err)
	assert.Nil(t, matches)

	// Binary NUL byte at start fails closed
	matches, err = ASTSearchFile("bin.ts", []byte("\x00export function hidden() {}"), SearchOptions{Mode: ModeAST})
	require.NoError(t, err)
	assert.Nil(t, matches)

	// Binary NUL byte past first 512 bytes also fails closed
	padded := append([]byte(strings.Repeat(" ", 600)), 0)
	padded = append(padded, []byte("\nexport function hiddenLate() {}\n")...)
	matches, err = ASTSearchFile("late_bin.ts", padded, SearchOptions{Mode: ModeAST})
	require.NoError(t, err)
	assert.Nil(t, matches)

	// Oversized file fails closed on both Go and TS/JS extractors and polyglot adapter
	oversized := make([]byte, DefaultMaxASTFileBytes+1)
	for i := range oversized {
		oversized[i] = ' '
	}
	matches, err = ASTSearchFile("huge.ts", oversized, SearchOptions{Mode: ModeAST})
	require.NoError(t, err)
	assert.Nil(t, matches)

	goMatches, err := NewGoASTExtractor().Extract("huge.go", oversized, SearchOptions{Mode: ModeAST})
	require.NoError(t, err)
	assert.Nil(t, goMatches)

	tsMatches, err := NewTypeScriptJSExtractor().Extract("huge.ts", oversized, SearchOptions{Mode: ModeAST})
	require.NoError(t, err)
	assert.Nil(t, tsMatches)

	pyExt, ok := DefaultASTRegistry().ForPath("huge.py")
	require.True(t, ok)
	pyMatches, err := pyExt.Extract("huge.py", oversized, SearchOptions{Mode: ModeAST})
	require.NoError(t, err)
	assert.Nil(t, pyMatches)
}

func TestTypeScriptJSExtractor_AllExtensionsAndSymbolKinds(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	files := map[string]string{
		"service.ts": `
export interface ServiceConfig {
  timeoutMs: number;
}

export type ServiceID<T> = string | T;

export const enum ServiceState {
  Idle = 0,
  Running = 1,
}

export abstract class BaseService
{
  private readonly serviceLabel: string = "ok";

  public static async createDefault(): Promise<void> {
    if (true) {
      return;
    }
  }

  protected handleRequest<T>(payload: T): T {
    for (let i = 0; i < 1; i++) {}
    return payload;
  }
}

export async function startService(cfg: ServiceConfig): Promise<void> {
  return;
}

export const computeHash = async (input: string): Promise<string> => {
  return input;
};

let legacyHelper = function(x: number) {
  return x + 1;
};
`,
		"view.tsx": `
import React, { memo } from 'react';
export interface ViewProps { title: string; }
export const StatusCard = memo((props: ViewProps) => {
  return <div>{props.title}</div>;
});
`,
		"util.js": `
class Formatter {
  format(val) {
    return String(val);
  }
}
function parseValue(raw) {
  return raw.trim();
}
const normalizeKey = (k) => k.toLowerCase();
const groupedExpr = (1 + 2);
`,
		"button.jsx": `
export function PrimaryButton(props) {
  return <button>{props.label}</button>;
}
`,
		"esm.mjs": `
export function loadModule() { return true; }
`,
		"cjs.cjs": `
function loadCommonJS() { return true; }
`,
	}

	for name, content := range files {
		require.NoError(t, fileutil.WriteFile(filepath.Join(root, name), []byte(content), paths.FilePerm644))
	}

	engine := NewEngine(root)
	ctx := context.Background()

	// All symbols
	resAll, err := engine.Search(ctx, SearchOptions{Mode: ModeAST})
	require.NoError(t, err)
	byName := make(map[string]Match)
	for _, m := range resAll.Matches {
		byName[m.SymbolName] = m
	}

	assert.Equal(t, "interface", byName["ServiceConfig"].SymbolKind)
	assert.Equal(t, "type", byName["ServiceID"].SymbolKind)
	assert.Equal(t, "enum", byName["ServiceState"].SymbolKind)
	assert.Equal(t, "class", byName["BaseService"].SymbolKind)
	assert.Equal(t, "method", byName["createDefault"].SymbolKind)
	assert.Equal(t, "BaseService", byName["createDefault"].Receiver)
	assert.Equal(t, "method", byName["handleRequest"].SymbolKind)
	assert.Equal(t, "BaseService", byName["handleRequest"].Receiver)
	assert.Equal(t, "func", byName["startService"].SymbolKind)
	assert.Equal(t, "func", byName["computeHash"].SymbolKind)
	assert.Equal(t, "func", byName["legacyHelper"].SymbolKind)
	assert.Equal(t, "interface", byName["ViewProps"].SymbolKind)
	assert.Equal(t, "func", byName["StatusCard"].SymbolKind)
	assert.Equal(t, "class", byName["Formatter"].SymbolKind)
	assert.Equal(t, "method", byName["format"].SymbolKind)
	assert.Equal(t, "Formatter", byName["format"].Receiver)
	assert.Equal(t, "func", byName["parseValue"].SymbolKind)
	assert.Equal(t, "func", byName["normalizeKey"].SymbolKind)
	assert.Equal(t, "func", byName["PrimaryButton"].SymbolKind)
	assert.Equal(t, "func", byName["loadModule"].SymbolKind)
	assert.Equal(t, "func", byName["loadCommonJS"].SymbolKind)

	// Control keywords and parenthesized non-arrow assignments must never be extracted
	assert.NotContains(t, byName, "if")
	assert.NotContains(t, byName, "for")
	assert.NotContains(t, byName, "groupedExpr")

	// --kind function alias matches func and method
	resFuncAlias, err := engine.Search(ctx, SearchOptions{
		Mode:    ModeAST,
		ASTKind: "function",
	})
	require.NoError(t, err)
	aliasNames := make(map[string]bool)
	for _, m := range resFuncAlias.Matches {
		aliasNames[m.SymbolName] = true
	}
	assert.True(t, aliasNames["startService"])
	assert.True(t, aliasNames["computeHash"])
	assert.True(t, aliasNames["createDefault"])
	assert.False(t, aliasNames["ServiceConfig"])
	assert.False(t, aliasNames["BaseService"])

	// --kind enum
	resEnum, err := engine.Search(ctx, SearchOptions{
		Mode:    ModeAST,
		ASTKind: "enum",
	})
	require.NoError(t, err)
	require.Len(t, resEnum.Matches, 1)
	assert.Equal(t, "ServiceState", resEnum.Matches[0].SymbolName)

	// --max-tokens truncation preserves deterministic ordering
	resTrunc, err := engine.Search(ctx, SearchOptions{
		Mode:      ModeAST,
		MaxTokens: 35,
	})
	require.NoError(t, err)
	assert.True(t, resTrunc.Truncated)
	assert.Equal(t, "max_tokens", resTrunc.TruncateReason)
}

func TestTypeScriptJSExtractor_AdversarialCommentsStringsAndMalformedSyntax(t *testing.T) {
	t.Parallel()

	src := `
// export function fakeSingleLineComment() {}
/*
export function fakeMultilineBlockNoStar() {}
class FakeBlockClass {
  fakeMethod() {}
}
*/
/* inline doc */ export function realAfterInlineBlock(x: string): string {
  const s1 = "export function fakeInDoubleQuote() { { {";
  const s2 = 'export class FakeInSingleQuote { escaped \' quote }';
  const s3 = "escaped \\\" still string function fakeEscaped() {}";
  const tpl = ` + "`" + `
export function fakeInTemplateLiteral() {}
export interface FakeTemplateInterface {}
escaped \` + "`" + ` still inside template: class FakeTemplateClass { {
` + "`" + `;
  return s1 + s2 + s3 + tpl;
}

}}}} // extra closing braces on malformed syntax

export class RealClass {
  // fakeMethodInComment() {}
  realMethod(): void {
    const bracesInStr = "}}}";
  }
}

export function realAfterClass() {}
`

	ext := NewTypeScriptJSExtractor()
	matches, err := ext.Extract("adversarial.ts", []byte(src), SearchOptions{Mode: ModeAST})
	require.NoError(t, err)

	got := make(map[string]Match)
	for _, m := range matches {
		got[m.SymbolName] = m
	}

	assert.Contains(t, got, "realAfterInlineBlock")
	assert.Equal(t, "func", got["realAfterInlineBlock"].SymbolKind)
	assert.Contains(t, got, "RealClass")
	assert.Equal(t, "class", got["RealClass"].SymbolKind)
	assert.Contains(t, got, "realMethod")
	assert.Equal(t, "method", got["realMethod"].SymbolKind)
	assert.Equal(t, "RealClass", got["realMethod"].Receiver)
	assert.Contains(t, got, "realAfterClass")
	assert.Equal(t, "func", got["realAfterClass"].SymbolKind)

	// Verify NONE of the fake symbols inside comments/strings/templates leaked
	for _, fake := range []string{
		"fakeSingleLineComment",
		"fakeMultilineBlockNoStar",
		"FakeBlockClass",
		"fakeMethod",
		"fakeInDoubleQuote",
		"FakeInSingleQuote",
		"fakeEscaped",
		"fakeInTemplateLiteral",
		"FakeTemplateInterface",
		"FakeTemplateClass",
		"fakeMethodInComment",
	} {
		assert.NotContains(t, got, fake, "fake symbol %q must not be extracted", fake)
	}

	// Unclosed comments, unclosed strings, and unclosed template literals must not panic
	malformedInputs := []string{
		"/* unclosed block comment\nexport function hidden() {}",
		"const s = \"unclosed string\nexport function visibleNextLine() {}",
		"const t = `unclosed template\nexport function hiddenInTemplate() {}",
		"export class Broken {\n  method() { {{{",
	}
	for _, input := range malformedInputs {
		_, extractErr := ext.Extract("malformed.ts", []byte(input), SearchOptions{Mode: ModeAST})
		require.NoError(t, extractErr)
	}

	// Invalid regex returns an error cleanly
	_, err = ext.Extract("bad_regex.ts", []byte("export function ok() {}"), SearchOptions{
		Mode:  ModeAST,
		Query: "[unclosed",
		Regex: true,
	})
	require.Error(t, err)
}
