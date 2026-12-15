package search

import (
	"context"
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

func TestPHPASTExtractor_MetadataAndRegistry(t *testing.T) {
	t.Parallel()

	ext := NewPHPASTExtractor()
	assert.Equal(t, astLangPHP, ext.Language())
	exts := ext.Extensions()
	assert.Equal(t, []string{".php"}, exts)
	exts[0] = ".mutated"
	assert.Equal(t, []string{".php"}, ext.Extensions())

	reg := DefaultASTRegistry()
	for _, sample := range []string{"src/Controller.php", "INDEX.PHP"} {
		got, ok := reg.ForPath(sample)
		require.True(t, ok, "expected registry match for %s", sample)
		assert.Equal(t, astLangPHP, got.Language())
		_, isDedicated := got.(*PHPASTExtractor)
		assert.True(t, isDedicated, "expected dedicated *PHPASTExtractor for %s", sample)
	}
}

func TestPHPASTExtractor_AllSymbolKindsAndReceivers(t *testing.T) {
	t.Parallel()

	src := `<?php

declare(strict_types=1);

#[Attribute]
interface Dispatchable
{
    public function dispatch(string $id): bool;
}

trait Timestamped
{
    protected function touchedAt(): int
    {
        return 0;
    }
}

enum JobState: string
{
    case Queued = 'queued';

    public function label(): string
    {
        return $this->value;
    }
}

abstract class BaseWorker
{
    abstract public function run(): void;
}

readonly class EmptyPayload {}

#[Route('/jobs')]
final class JobRunner extends BaseWorker implements Dispatchable
{
    public function dispatch(string $id): bool
    {
        return $id !== '';
    }

    public static function &instance(): self
    {
        return new self();
    }

    public function run(): void
    {
    }
}

function bootstrap_jobs(string $env): void
{
}
?>
`

	ext := NewPHPASTExtractor()
	matches, err := ext.Extract("src/JobRunner.php", []byte(src), SearchOptions{Mode: ModeAST})
	require.NoError(t, err)

	byKey := make(map[string]Match, len(matches))
	for _, m := range matches {
		byKey[m.SymbolKind+":"+m.SymbolName] = m
	}

	assert.Contains(t, byKey, "interface:Dispatchable")
	assert.Contains(t, byKey, "interface:Timestamped")
	assert.Contains(t, byKey, "enum:JobState")
	assert.Contains(t, byKey, "class:BaseWorker")
	assert.Contains(t, byKey, "class:EmptyPayload")
	assert.Contains(t, byKey, "class:JobRunner")
	assert.Contains(t, byKey, "func:bootstrap_jobs")
	assert.Empty(t, byKey["func:bootstrap_jobs"].Receiver)

	assert.Equal(t, "Timestamped", byKey["method:touchedAt"].Receiver)
	assert.Equal(t, "JobState", byKey["method:label"].Receiver)
	assert.Equal(t, "JobRunner", byKey["method:dispatch"].Receiver)
	assert.Equal(t, "JobRunner", byKey["method:instance"].Receiver)
	assert.Equal(t, "JobRunner", byKey["method:run"].Receiver)

	// Verify receiver filtering
	recvMatches, err := ext.Extract("src/JobRunner.php", []byte(src), SearchOptions{
		Mode:        ModeAST,
		ASTKind:     "method",
		ASTReceiver: "JobRunner",
	})
	require.NoError(t, err)
	assert.Len(t, recvMatches, 3)

	// Verify trait/interface alias filtering
	traitMatches, err := ext.Extract("src/JobRunner.php", []byte(src), SearchOptions{
		Mode:    ModeAST,
		ASTKind: "trait",
	})
	require.NoError(t, err)
	assert.Len(t, traitMatches, 2)
}

func TestPHPASTExtractor_NegativeAdversarialBoundaries(t *testing.T) {
	t.Parallel()

	ext := NewPHPASTExtractor()

	t.Run("ignores fake declarations in comments strings heredocs and nowdocs", func(t *testing.T) {
		src := `<?php
// class FakeSlashComment { public function badSlash() {} }
# class FakeHashComment { public function badHash() {} }
/*
class FakeBlockComment {
    public function badBlock() {}
}
*/

/* inline comment */ class RealService {
    public function realMethod(): void {
        $s1 = "class FakeDoubleString { function badDouble() {} }";
        $s2 = 'class FakeSingleString { function badSingle() {} \'escaped\' }';
        $s3 = "escaped \"function badEscaped() {}\"";
        $h1 = <<<EOT
class FakeHeredocClass {
    public function badHeredoc() {}
}
EOT;
        $h2 = <<<'NOWDOC'
interface FakeNowdocInterface {
    public function badNowdoc();
}
        NOWDOC;
        $h3 = <<< "QUOTED"
enum FakeQuotedHeredoc {
    case A;
}
        QUOTED,
        $notHeredoc = <<<123;
        $badQuote = <<<'UNCLOSED
        $inline = "}}}}}";
    }
}

function realAfterAll(): void {}
`
		matches, err := ext.Extract("src/Service.php", []byte(src), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)

		names := make([]string, 0, len(matches))
		for _, m := range matches {
			names = append(names, m.SymbolName)
		}

		assert.Contains(t, names, "RealService")
		assert.Contains(t, names, "realMethod")
		assert.Contains(t, names, "realAfterAll")

		for _, forbidden := range []string{
			"FakeSlashComment", "badSlash", "FakeHashComment", "badHash",
			"FakeBlockComment", "badBlock", "FakeDoubleString", "badDouble",
			"FakeSingleString", "badSingle", "badEscaped", "FakeHeredocClass",
			"badHeredoc", "FakeNowdocInterface", "badNowdoc", "FakeQuotedHeredoc",
		} {
			assert.NotContains(t, names, forbidden)
		}
	})

	t.Run("unterminated block comment heredoc and strings fail safely", func(t *testing.T) {
		untermBlock := "<?php\nfunction beforeBlock() {}\n/* unterminated\nclass NeverParsed {}\n"
		m1, err := ext.Extract("u1.php", []byte(untermBlock), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		require.Len(t, m1, 1)
		assert.Equal(t, "beforeBlock", m1[0].SymbolName)

		untermHeredoc := "<?php\nfunction beforeHeredoc() {}\n$x = <<<EOT\nclass NeverParsedHeredoc {}\n"
		m2, err := ext.Extract("u2.php", []byte(untermHeredoc), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		require.Len(t, m2, 1)
		assert.Equal(t, "beforeHeredoc", m2[0].SymbolName)

		untermStr := "<?php\n$s = \"unterminated function fakeInUnterm() {}\nfunction afterUnterm() {}\n"
		m3, err := ext.Extract("u3.php", []byte(untermStr), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		require.Len(t, m3, 1)
		assert.Equal(t, "afterUnterm", m3[0].SymbolName)

		heredocPrefixNoMatch := "<?php\n$s = <<<EOT\nEOT_NOT_END\nfunction hiddenInHeredoc() {}\nEOT\nfunction afterEOT() {}\n"
		m4, err := ext.Extract("u4.php", []byte(heredocPrefixNoMatch), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		require.Len(t, m4, 1)
		assert.Equal(t, "afterEOT", m4[0].SymbolName)
	})

	t.Run("unbalanced braces oversized line oversized file NUL bytes path traversal and invalid regex", func(t *testing.T) {
		nested := "<?php\n" + strings.Repeat("{", 128) + "\n" + strings.Repeat("}", 200) + "\nfunction survives() {}\n"
		matches, err := ext.Extract("nested.php", []byte(nested), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		require.Len(t, matches, 1)
		assert.Equal(t, "survives", matches[0].SymbolName)

		hugeLine := "<?php\nfunction skipped_huge(" + strings.Repeat("a", DefaultMaxASTLineBytes+16) + ") {}\nfunction kept_normal() {}\n"
		mHuge, err := ext.Extract("huge_line.php", []byte(hugeLine), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		require.Len(t, mHuge, 1)
		assert.Equal(t, "kept_normal", mHuge[0].SymbolName)

		for _, badPath := range []string{"", "   ", "../escape.php", "a/../../secret.php", "sub\\..\\escape.php", "bad\x00.php"} {
			mBad, badErr := ext.Extract(badPath, []byte("<?php\nfunction hidden() {}\n"), SearchOptions{Mode: ModeAST})
			require.NoError(t, badErr)
			assert.Nil(t, mBad, "unsafe path %q must fail closed", badPath)
		}

		mBin, err := ext.Extract("bin.php", []byte("<?php\nfunction a() {}\x00function b() {}\n"), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		assert.Nil(t, mBin)

		oversized := make([]byte, DefaultMaxASTFileBytes+1)
		mBig, err := ext.Extract("big.php", oversized, SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		assert.Nil(t, mBig)

		mEmpty, err := ext.Extract("empty.php", nil, SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		assert.Nil(t, mEmpty)

		_, err = ext.Extract("badre.php", []byte("<?php\nfunction ok() {}\n"), SearchOptions{Mode: ModeAST, Regex: true, Query: "[unclosed"})
		require.Error(t, err)
	})
}

func TestShellASTExtractor_MetadataAndRegistry(t *testing.T) {
	t.Parallel()

	ext := NewShellASTExtractor()
	assert.Equal(t, astLangShell, ext.Language())
	exts := ext.Extensions()
	assert.ElementsMatch(t, []string{".sh", ".bash", ".zsh"}, exts)
	exts[0] = ".mutated"
	assert.Contains(t, ext.Extensions(), ".sh")

	reg := DefaultASTRegistry()
	for _, sample := range []string{"scripts/deploy.sh", "scripts/build.bash", "scripts/env.zsh", "RUN.SH"} {
		got, ok := reg.ForPath(sample)
		require.True(t, ok, "expected registry match for %s", sample)
		assert.Equal(t, astLangShell, got.Language())
		_, isDedicated := got.(*ShellASTExtractor)
		assert.True(t, isDedicated, "expected dedicated *ShellASTExtractor for %s", sample)
	}
}

func TestShellASTExtractor_AllFormsAndKeywords(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	shSrc := `#!/usr/bin/env bash
set -euo pipefail

function deploy_app() {
  echo "deploy"
}

function verify-release {
  echo "verify"
}

ns:sync_assets() # inline comment after header
{
  local count=${#BASH_VERSINFO[@]}
  echo "$count"
}

if() {
  echo "keyword ignored"
}

while() {
  echo "keyword ignored"
}
`
	zshSrc := `#!/usr/bin/env zsh
function reload_prompt {
  echo "reloaded"
}
`
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "deploy.sh"), []byte(shSrc), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "prompt.zsh"), []byte(zshSrc), paths.FilePerm644))

	res, err := NewEngine(root).Search(context.Background(), SearchOptions{Mode: ModeAST, ASTKind: "func"})
	require.NoError(t, err)

	byName := make(map[string]Match, len(res.Matches))
	for _, m := range res.Matches {
		byName[m.SymbolName] = m
	}

	assert.Equal(t, shellSymKindFunc, byName["deploy_app"].SymbolKind)
	assert.Equal(t, shellSymKindFunc, byName["verify-release"].SymbolKind)
	assert.Equal(t, shellSymKindFunc, byName["ns:sync_assets"].SymbolKind)
	assert.Equal(t, shellSymKindFunc, byName["reload_prompt"].SymbolKind)
	assert.NotContains(t, byName, "if")
	assert.NotContains(t, byName, "while")
}

func TestShellASTExtractor_NegativeAdversarialBoundaries(t *testing.T) {
	t.Parallel()

	ext := NewShellASTExtractor()

	t.Run("ignores fake declarations in comments strings heredocs and here-strings", func(t *testing.T) {
		src := `#!/usr/bin/env bash
# function fake_comment_kw { echo no; }
# fake_comment_posix() { echo no; }

real_before() {
  echo "function fake_double_quote() { echo no; }"
  echo 'fake_single_quote() { echo no; }'
  echo 'single quote with trailing backslash\' ; echo "escaped \"fake_escaped() {}\""
  echo \# not_a_comment
  cat <<EOF
function fake_heredoc_plain() {
  echo "inside heredoc"
}
EOF
  cat <<- 'IND_EOF'
    fake_heredoc_indented() {
      echo "inside indented heredoc"
    }
	IND_EOF
  cat <<"DBL_EOF"
function fake_heredoc_double {
  echo "inside double quoted heredoc"
}
DBL_EOF
  cat <<\ESC_EOF
fake_heredoc_escaped() {
  echo "inside escaped heredoc"
}
ESC_EOF
  grep foo <<< "function fake_herestring() {}"
  cat << 'UNCLOSED
}

real_after() {
  echo "ok"
}
`
		matches, err := ext.Extract("scripts/tricky.sh", []byte(src), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)

		names := make([]string, 0, len(matches))
		for _, m := range matches {
			names = append(names, m.SymbolName)
		}

		assert.ElementsMatch(t, []string{"real_before", "real_after"}, names)
	})

	t.Run("unterminated heredoc strings oversized inputs path traversal and invalid regex", func(t *testing.T) {
		untermHeredoc := "before_heredoc() {\n  cat <<EOF\nnever_parsed() {\n"
		m1, err := ext.Extract("u1.sh", []byte(untermHeredoc), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		require.Len(t, m1, 1)
		assert.Equal(t, "before_heredoc", m1[0].SymbolName)

		untermSingle := "echo 'unterminated fake_single() {}\nafter_single() {\n  echo ok\n}\n"
		m2, err := ext.Extract("u2.sh", []byte(untermSingle), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		require.Len(t, m2, 1)
		assert.Equal(t, "after_single", m2[0].SymbolName)

		badHeredoc := "cat <<\ncat <<-\ncat << 123$\nafter_bad_heredoc() {\n  echo ok\n}\n"
		m3, err := ext.Extract("u3.sh", []byte(badHeredoc), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		require.Len(t, m3, 1)
		assert.Equal(t, "after_bad_heredoc", m3[0].SymbolName)

		hugeLine := "skipped_huge() { echo " + strings.Repeat("a", DefaultMaxASTLineBytes+16) + "; }\nkept_normal() {\n  echo ok\n}\n"
		mHuge, err := ext.Extract("huge_line.sh", []byte(hugeLine), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		require.Len(t, mHuge, 1)
		assert.Equal(t, "kept_normal", mHuge[0].SymbolName)

		for _, badPath := range []string{"", "   ", "../escape.sh", "a/../../secret.sh", "sub\\..\\escape.sh", "bad\x00.sh"} {
			mBad, badErr := ext.Extract(badPath, []byte("hidden() {}\n"), SearchOptions{Mode: ModeAST})
			require.NoError(t, badErr)
			assert.Nil(t, mBad, "unsafe path %q must fail closed", badPath)
		}

		mBin, err := ext.Extract("bin.sh", []byte("a() {}\x00b() {}\n"), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		assert.Nil(t, mBin)

		oversized := make([]byte, DefaultMaxASTFileBytes+1)
		mBig, err := ext.Extract("big.sh", oversized, SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		assert.Nil(t, mBig)

		mEmpty, err := ext.Extract("empty.sh", nil, SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		assert.Nil(t, mEmpty)

		_, err = ext.Extract("badre.sh", []byte("ok() {}\n"), SearchOptions{Mode: ModeAST, Regex: true, Query: "[unclosed"})
		require.Error(t, err)
	})
}

func TestPHPAndShellASTExtractors_RaceSafetyAndASTAudit(t *testing.T) {
	t.Parallel()

	phpExt := NewPHPASTExtractor()
	shellExt := NewShellASTExtractor()
	phpSample := []byte("<?php\nfinal class Worker {\n    public function run(): void {}\n}\nfunction boot(): void {}\n")
	shellSample := []byte("#!/usr/bin/env bash\nfunction boot() {\n  echo ok\n}\nrun_job() {\n  echo ok\n}\n")

	var wg sync.WaitGroup
	const workers = 8
	for i := 0; i < workers; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("php_shell_ast_race_test", "verify PHP and Shell AST extractors under -race").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				phpGot, phpErr := phpExt.Extract("worker.php", phpSample, SearchOptions{Mode: ModeAST})
				assert.NoError(t, phpErr)
				assert.Len(t, phpGot, 3)

				shGot, shErr := shellExt.Extract("worker.sh", shellSample, SearchOptions{Mode: ModeAST})
				assert.NoError(t, shErr)
				assert.Len(t, shGot, 2)
			}
		})
	}
	wg.Wait()

	auditor := qa.NewASTAuditor()
	for _, f := range []string{"ast_php.go", "ast_shell.go"} {
		violations, err := auditor.AuditFile(f)
		require.NoError(t, err)
		for _, v := range violations {
			if v.Severity == "high" || v.Severity == "medium" {
				t.Errorf("[%s] %s:%d: %s (%s)", v.Severity, f, v.Pos.Line, v.Message, v.Type)
			}
		}
	}
}
