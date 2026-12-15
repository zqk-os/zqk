package search

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRubyASTExtractor_MetadataAndRegistry(t *testing.T) {
	t.Parallel()

	ext := NewRubyASTExtractor()
	assert.Equal(t, astLangRuby, ext.Language())
	assert.Equal(t, []string{".rb"}, ext.Extensions())

	got, ok := DefaultASTRegistry().ForPath("lib/worker.rb")
	require.True(t, ok)
	assert.Equal(t, astLangRuby, got.Language())
}

func TestRubyASTExtractor_AllSymbolKindsAndReceivers(t *testing.T) {
	t.Parallel()

	src := `
TOP_LEVEL_VERSION = "1.0.0"

module Billing
  MAX_RETRIES = 3

  class InvoiceProcessor < BaseProcessor
    attr_reader :id, :amount
    attr_writer :status
    attr_accessor :currency

    def initialize(id)
      @id = id
    end

    def self.batch_process(items)
      items.map(&:id)
    end

    def valid?
      MAX_RETRIES == 3
    end

    def charge!
      true
    end

    def label=(val)
      @label = val
    end
  end
end

def standalone_formatter(raw)
  raw.strip
end
`

	extractor := NewRubyASTExtractor()
	matches, err := extractor.Extract("lib/billing.rb", []byte(src), SearchOptions{Mode: ModeAST})
	require.NoError(t, err)

	byName := make(map[string]Match, len(matches))
	for _, m := range matches {
		byName[m.SymbolName] = m
	}

	assert.Equal(t, rubySymKindConst, byName["TOP_LEVEL_VERSION"].SymbolKind)
	assert.Equal(t, "", byName["TOP_LEVEL_VERSION"].Receiver)
	assert.Equal(t, rubySymKindModule, byName["Billing"].SymbolKind)
	assert.Equal(t, rubySymKindConst, byName["MAX_RETRIES"].SymbolKind)
	assert.Equal(t, "Billing", byName["MAX_RETRIES"].Receiver)
	assert.Equal(t, rubySymKindClass, byName["InvoiceProcessor"].SymbolKind)

	for _, attrName := range []string{"id", "amount", "status", "currency"} {
		assert.Equal(t, rubySymKindAttr, byName[attrName].SymbolKind, "attr=%s", attrName)
		assert.Equal(t, "InvoiceProcessor", byName[attrName].Receiver, "attr=%s", attrName)
	}

	for _, methodName := range []string{"initialize", "batch_process", "valid?", "charge!", "label="} {
		assert.Equal(t, rubySymKindMethod, byName[methodName].SymbolKind, "method=%s", methodName)
		assert.Equal(t, "InvoiceProcessor", byName[methodName].Receiver, "method=%s", methodName)
	}

	assert.Equal(t, rubySymKindFunc, byName["standalone_formatter"].SymbolKind)
	assert.Equal(t, "", byName["standalone_formatter"].Receiver)

	// Receiver filter check
	recvMatches, err := extractor.Extract("lib/billing.rb", []byte(src), SearchOptions{
		Mode:        ModeAST,
		ASTKind:     "method",
		ASTReceiver: "InvoiceProcessor",
	})
	require.NoError(t, err)
	assert.Len(t, recvMatches, 5)
}

func TestRubyASTExtractor_NegativeAdversarialBoundaries(t *testing.T) {
	t.Parallel()

	extractor := NewRubyASTExtractor()

	t.Run("ignores fake declarations in comments block comments strings and heredocs", func(t *testing.T) {
		src := `
# class FakeHashComment
# def fake_comment_def; end

=begin doc comment
module FakeBlockModule
  class FakeBlockClass
    def fake_block_method
    end
  end
end
=end doc comment

class RealService
  QUERY = <<~SQL
    class FakeHeredocClass
      def fake_heredoc_def
      end
    end
  SQL

  RAW_TEMPLATE = <<'EOF'
    def fake_single_quoted_heredoc
    end
EOF

  IND_TEMPLATE = <<-"END_DOC"
    module FakeDoubleQuotedHeredoc
    end
  END_DOC

  def real_method
    items = []
    items << "def fake_append_string"
    s1 = "class FakeDoubleString # not a comment"
    s2 = 'def fake_single_string \'escaped\''
    s3 = "escaped \"def fake_escaped_quote\""
    items << s1
    s2 + s3
  end
end
`
		matches, err := extractor.Extract("lib/service.rb", []byte(src), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)

		names := make([]string, 0, len(matches))
		for _, m := range matches {
			names = append(names, m.SymbolName)
		}

		assert.Contains(t, names, "RealService")
		assert.Contains(t, names, "QUERY")
		assert.Contains(t, names, "RAW_TEMPLATE")
		assert.Contains(t, names, "IND_TEMPLATE")
		assert.Contains(t, names, "real_method")

		for _, forbidden := range []string{
			"FakeHashComment", "fake_comment_def", "FakeBlockModule",
			"FakeBlockClass", "fake_block_method", "FakeHeredocClass",
			"fake_heredoc_def", "fake_single_quoted_heredoc",
			"FakeDoubleQuotedHeredoc", "fake_append_string",
			"FakeDoubleString", "fake_single_string", "fake_escaped_quote",
		} {
			assert.NotContains(t, names, forbidden)
		}
	})

	t.Run("unterminated block comment heredoc and strings fail safely", func(t *testing.T) {
		untermBlock := "def before_block\nend\n=begin\nclass NeverParsed\n"
		m1, err := extractor.Extract("u1.rb", []byte(untermBlock), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		require.Len(t, m1, 1)
		assert.Equal(t, "before_block", m1[0].SymbolName)

		untermHeredoc := "def before_heredoc\n  x = <<~EOF\n  class NeverParsedHeredoc\n"
		m2, err := extractor.Extract("u2.rb", []byte(untermHeredoc), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		require.Len(t, m2, 1)
		assert.Equal(t, "before_heredoc", m2[0].SymbolName)

		untermStr := "x = \"unterminated def fake_in_unterm\ndef after_unterm\nend\n"
		m3, err := extractor.Extract("u3.rb", []byte(untermStr), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		require.Len(t, m3, 1)
		assert.Equal(t, "after_unterm", m3[0].SymbolName)

		badHeredoc := "x = <<'UNCLOSED\ndef after_bad_heredoc\nend\n"
		m4, err := extractor.Extract("u4.rb", []byte(badHeredoc), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		require.Len(t, m4, 1)
		assert.Equal(t, "after_bad_heredoc", m4[0].SymbolName)
	})

	t.Run("deeply nested modules and stray ends never panic or loop", func(t *testing.T) {
		var sb strings.Builder
		for i := 0; i < 64; i++ {
			sb.WriteString(strings.Repeat("  ", i))
			sb.WriteString("module M\n")
		}
		for i := 0; i < 80; i++ {
			sb.WriteString("end\n")
		}
		sb.WriteString("def survives_nesting\nend\n")

		matches, err := extractor.Extract("deep.rb", []byte(sb.String()), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		names := make([]string, 0, len(matches))
		for _, m := range matches {
			names = append(names, m.SymbolName)
		}
		assert.Contains(t, names, "survives_nesting")
	})

	t.Run("binary NUL byte, oversized input, empty input, and invalid regex", func(t *testing.T) {
		mBin, err := extractor.Extract("bin.rb", []byte("def a\nend\x00def b\nend"), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		assert.Nil(t, mBin)

		oversized := make([]byte, DefaultMaxASTFileBytes+1)
		mBig, err := extractor.Extract("big.rb", oversized, SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		assert.Nil(t, mBig)

		mEmpty, err := extractor.Extract("empty.rb", nil, SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		assert.Empty(t, mEmpty)

		_, err = extractor.Extract("badre.rb", []byte("def ok\nend"), SearchOptions{Mode: ModeAST, Regex: true, Query: "[unclosed"})
		require.Error(t, err)
	})
}
