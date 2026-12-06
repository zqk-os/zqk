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
