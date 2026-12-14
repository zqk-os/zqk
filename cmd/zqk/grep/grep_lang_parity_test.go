package grep

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/search"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestExtensionsForLanguages_ShellAndRuby(t *testing.T) {
	t.Parallel()

	shellAliases := []string{"shell", "sh", "bash", "zsh"}
	for _, alias := range shellAliases {
		exts, err := extensionsForLanguages([]string{alias})
		require.NoError(t, err, "alias=%s", alias)
		assert.Equal(t, []string{".sh", ".bash", ".zsh"}, exts, "alias=%s", alias)
	}

	rubyAliases := []string{"ruby", "rb"}
	for _, alias := range rubyAliases {
		exts, err := extensionsForLanguages([]string{alias})
		require.NoError(t, err, "alias=%s", alias)
		assert.Equal(t, []string{".rb"}, exts, "alias=%s", alias)
	}

	combined, err := extensionsForLanguages([]string{"shell,ruby"})
	require.NoError(t, err)
	assert.Equal(t, []string{".sh", ".bash", ".zsh", ".rb"}, combined)
}

func TestExtensionsForLanguages_UnsupportedListsShellAndRuby(t *testing.T) {
	t.Parallel()

	_, err := extensionsForLanguages([]string{"cobol"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `unsupported language "cobol"`)
	assert.Contains(t, err.Error(), "shell")
	assert.Contains(t, err.Error(), "ruby")
}

func TestNewGrepCmd_HelpListsAll13PolyglotLanguages(t *testing.T) {
	t.Parallel()

	const wantLanguages = "Go, C, C++, Rust, Java, Kotlin, Swift, Python, TypeScript, Vue.js, React, Shell, Ruby"

	cmd := NewGrepCmd()
	normalizedLong := strings.Join(strings.Fields(cmd.Long), " ")
	assert.Contains(t, normalizedLong, "polyglot AST structural queries ("+wantLanguages+")")
	assert.Contains(t, normalizedLong, "Enable polyglot AST structural query mode ("+wantLanguages+")")

	astFlag := cmd.Flags().Lookup("ast")
	require.NotNil(t, astFlag)
	assert.Contains(t, astFlag.Usage, wantLanguages)
}

func TestExtensionsForLanguages_KotlinAndSwift(t *testing.T) {
	t.Parallel()

	for _, alias := range []string{"kotlin", "kt", "kts"} {
		exts, err := extensionsForLanguages([]string{alias})
		require.NoError(t, err, "alias=%s", alias)
		assert.Equal(t, []string{".kt", ".kts"}, exts, "alias=%s", alias)
	}

	exts, err := extensionsForLanguages([]string{"swift"})
	require.NoError(t, err)
	assert.Equal(t, []string{".swift"}, exts)
}

func TestGrepCmd_AST_LangShellAndRuby(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	files := map[string]string{
		"scripts/deploy.sh": `#!/usr/bin/env bash
deploy_release() {
	echo "deploying"
}

function rollback_release {
	echo "rolling back"
}
`,
		"lib/worker.rb": `module Pipeline
  class JobRunner
    def execute_job(id)
      id
    end
  end
end
`,
	}

	for rel, content := range files {
		full := filepath.Join(dir, rel)
		require.NoError(t, fileutil.EnsureDir(filepath.Dir(full)))
		require.NoError(t, fileutil.WriteFile(full, []byte(content), paths.FilePerm644))
	}

	t.Run("shell AST extraction via --lang shell", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--ast", "--lang", "shell", "--path", dir, "-f", "json"})

		require.NoError(t, cmd.Execute())

		var res search.SearchResult
		require.NoError(t, json.Unmarshal(buf.Bytes(), &res))
		require.NotEmpty(t, res.Matches)

		names := make([]string, 0, len(res.Matches))
		for _, m := range res.Matches {
			assert.Equal(t, ".sh", filepath.Ext(m.File))
			names = append(names, m.SymbolName)
		}
		assert.Contains(t, names, "deploy_release")
		assert.Contains(t, names, "rollback_release")
		assert.NotContains(t, names, "JobRunner")
	})

	t.Run("ruby AST extraction via --lang ruby", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetArgs([]string{"--ast", "--lang", "ruby", "--path", dir, "-f", "json"})

		require.NoError(t, cmd.Execute())

		var res search.SearchResult
		require.NoError(t, json.Unmarshal(buf.Bytes(), &res))
		require.NotEmpty(t, res.Matches)

		names := make([]string, 0, len(res.Matches))
		for _, m := range res.Matches {
			assert.Equal(t, ".rb", filepath.Ext(m.File))
			names = append(names, m.SymbolName)
		}
		assert.Contains(t, names, "Pipeline")
		assert.Contains(t, names, "JobRunner")
		assert.Contains(t, names, "execute_job")
		assert.NotContains(t, names, "deploy_release")
	})
}

func TestGrepCmd_AST_LangPolyglotFilterMatrix(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	files := map[string]string{
		"main.go":      "package main\nfunc GoRunner() {}\n",
		"app.ts":       "export function tsRunner(): void {}\n",
		"util.js":      "function jsHelper() {}\n",
		"engine.cpp":   "namespace core {\nclass CppEngine {\npublic:\n  void runCpp() {}\n};\n}\n",
		"worker.rb":    "class RubyWorker\n  def self.run_ruby\n  end\nend\n",
		"task.py":      "def py_runner():\n    pass\n",
		"lib.rs":       "pub fn rust_runner() {}\n",
		"Service.java": "public class JavaService { public void runJava() {} }\n",
		"Handler.cs":   "public class CSharpHandler { public void RunCSharp() {} }\n",
	}
	for rel, content := range files {
		full := filepath.Join(dir, rel)
		require.NoError(t, fileutil.WriteFile(full, []byte(content), paths.FilePerm644))
	}

	cases := []struct {
		name        string
		langFlag    string
		wantSymbols []string
		denySymbols []string
	}{
		{
			name:        "single --lang go",
			langFlag:    "go",
			wantSymbols: []string{"GoRunner"},
			denySymbols: []string{"CppEngine", "RubyWorker", "tsRunner"},
		},
		{
			name:        "comma-separated --lang ts,js",
			langFlag:    "ts,js",
			wantSymbols: []string{"tsRunner", "jsHelper"},
			denySymbols: []string{"GoRunner", "CppEngine", "RubyWorker"},
		},
		{
			name:        "single --lang cpp",
			langFlag:    "cpp",
			wantSymbols: []string{"core", "CppEngine", "runCpp"},
			denySymbols: []string{"GoRunner", "RubyWorker", "CSharpHandler"},
		},
		{
			name:        "single --lang ruby",
			langFlag:    "ruby",
			wantSymbols: []string{"RubyWorker", "run_ruby"},
			denySymbols: []string{"CppEngine", "py_runner", "rust_runner"},
		},
		{
			name:        "single --lang python",
			langFlag:    "python",
			wantSymbols: []string{"py_runner"},
			denySymbols: []string{"rust_runner", "JavaService"},
		},
		{
			name:        "single --lang rust",
			langFlag:    "rust",
			wantSymbols: []string{"rust_runner"},
			denySymbols: []string{"py_runner", "JavaService"},
		},
		{
			name:        "single --lang java",
			langFlag:    "java",
			wantSymbols: []string{"JavaService"},
			denySymbols: []string{"CSharpHandler", "GoRunner"},
		},
		{
			name:        "single --lang csharp",
			langFlag:    "csharp",
			wantSymbols: []string{"CSharpHandler"},
			denySymbols: []string{"JavaService", "CppEngine"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := NewGrepCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetArgs([]string{"--ast", "--lang", tc.langFlag, "--path", dir, "-f", "json"})

			require.NoError(t, cmd.Execute())

			var res search.SearchResult
			require.NoError(t, json.Unmarshal(buf.Bytes(), &res))
			names := make([]string, 0, len(res.Matches))
			for _, m := range res.Matches {
				names = append(names, m.SymbolName)
			}
			for _, want := range tc.wantSymbols {
				assert.Contains(t, names, want)
			}
			for _, deny := range tc.denySymbols {
				assert.NotContains(t, names, deny)
			}
		})
	}
}
