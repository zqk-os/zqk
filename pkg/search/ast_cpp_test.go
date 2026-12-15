package search

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCCppASTExtractor_MetadataAndRegistry(t *testing.T) {
	t.Parallel()

	ext := NewCCppASTExtractor()
	assert.Equal(t, astLangCCpp, ext.Language())

	exts := ext.Extensions()
	assert.ElementsMatch(t, []string{".c", ".h", ".cpp", ".cc", ".cxx", ".hpp", ".hh", ".hxx"}, exts)
	// Mutating returned slice must not mutate extractor state.
	exts[0] = ".mutated"
	assert.Contains(t, ext.Extensions(), ".c")

	reg := DefaultASTRegistry()
	for _, sample := range []string{"a.c", "a.h", "a.cpp", "a.hpp", "a.cc", "a.cxx", "a.hh", "a.hxx"} {
		got, ok := reg.ForPath(sample)
		require.True(t, ok, "expected registry match for %s", sample)
		assert.Equal(t, astLangCCpp, got.Language(), "file=%s", sample)
	}
}

func TestCCppASTExtractor_AllSymbolKindsAndTemplates(t *testing.T) {
	t.Parallel()

	src := `
#include <cstdint>
#define FAKE_MACRO(x) \
    class IgnoredMacroClass { \
        void ignoredMacroFn() {} \
    };

typedef unsigned long ulong_t;
typedef int (*SignalHandler)(int code);

typedef struct {
    int fd;
} SocketHandle;

typedef union {
    int i;
    float f;
} NumberUnion;

typedef enum {
    STATE_IDLE = 0,
    STATE_BUSY = 1
} WorkerState;

namespace kernel::net
{
namespace fs = std::filesystem;

namespace {
int anonHelper(int x) {
    return x + 1;
}
}

class ForwardDeclared;
enum ForwardEnum;

enum class PacketKind {
    Ping,
    Pong
};

union Payload
{
    uint64_t raw;
    double dbl;
};

template<typename T>
class RingQueue
{
public:
    RingQueue() {}
    ~RingQueue() {}
    virtual bool push(const T& item) {
        if (true) {
            return true;
        }
        return false;
    }
    using value_type = T;
    typedef T elem_t;
};

template<typename T>
bool RingQueue<T>::pop(T& out) {
    return true;
}

extern "C" int c_entry_point(int argc) {
    return argc;
}

template<typename T>
T clampValue(T v) {
    return v;
}

} // namespace kernel::net
`

	extractor := NewCCppASTExtractor()
	matches, err := extractor.Extract("net/queue.hpp", []byte(src), SearchOptions{Mode: ModeAST})
	require.NoError(t, err)

	byName := make(map[string]Match, len(matches))
	byKindName := make(map[string]Match, len(matches))
	for _, m := range matches {
		if _, exists := byName[m.SymbolName]; !exists {
			byName[m.SymbolName] = m
		}
		byKindName[m.SymbolKind+":"+m.SymbolName] = m
	}

	assert.Equal(t, cppSymKindTypedef, byName["ulong_t"].SymbolKind)
	assert.Equal(t, cppSymKindTypedef, byName["SignalHandler"].SymbolKind)
	assert.Equal(t, cppSymKindStruct, byName["SocketHandle"].SymbolKind)
	assert.Equal(t, cppSymKindUnion, byName["NumberUnion"].SymbolKind)
	assert.Equal(t, cppSymKindEnum, byName["WorkerState"].SymbolKind)
	assert.Equal(t, cppSymKindNamespace, byName["kernel::net"].SymbolKind)
	assert.Equal(t, cppSymKindFunc, byName["anonHelper"].SymbolKind)
	assert.Equal(t, cppSymKindEnum, byName["PacketKind"].SymbolKind)
	assert.Equal(t, cppSymKindUnion, byName["Payload"].SymbolKind)
	assert.Equal(t, cppSymKindClass, byKindName["class:RingQueue"].SymbolKind)
	assert.Equal(t, cppSymKindMethod, byKindName["method:RingQueue"].SymbolKind)
	assert.Equal(t, cppSymKindMethod, byName["push"].SymbolKind)
	assert.Equal(t, "RingQueue", byName["push"].Receiver)
	assert.Equal(t, cppSymKindMethod, byName["pop"].SymbolKind)
	assert.Equal(t, "RingQueue", byName["pop"].Receiver)
	assert.Equal(t, cppSymKindMethod, byName["~RingQueue"].SymbolKind)
	assert.Equal(t, cppSymKindFunc, byName["c_entry_point"].SymbolKind)
	assert.Equal(t, cppSymKindFunc, byName["clampValue"].SymbolKind)

	// Ignored items: macros, forward declarations, namespace aliases.
	assert.NotContains(t, byName, "IgnoredMacroClass")
	assert.NotContains(t, byName, "ignoredMacroFn")
	assert.NotContains(t, byName, "ForwardDeclared")
	assert.NotContains(t, byName, "ForwardEnum")
	assert.NotContains(t, byName, "fs")

	// Verify --kind typedef and --kind type both match typedefs.
	tdMatches, err := extractor.Extract("net/queue.hpp", []byte(src), SearchOptions{Mode: ModeAST, ASTKind: "typedef"})
	require.NoError(t, err)
	tdNames := make([]string, 0, len(tdMatches))
	for _, m := range tdMatches {
		tdNames = append(tdNames, m.SymbolName)
	}
	assert.ElementsMatch(t, []string{"ulong_t", "SignalHandler", "elem_t"}, tdNames)

	typeMatches, err := extractor.Extract("net/queue.hpp", []byte(src), SearchOptions{Mode: ModeAST, ASTKind: "type"})
	require.NoError(t, err)
	typeNames := make([]string, 0, len(typeMatches))
	for _, m := range typeMatches {
		typeNames = append(typeNames, m.SymbolName)
	}
	assert.Contains(t, typeNames, "ulong_t")
	assert.Contains(t, typeNames, "RingQueue")
	assert.Contains(t, typeNames, "PacketKind")
}

func TestCCppASTExtractor_NegativeAdversarialBoundaries(t *testing.T) {
	t.Parallel()

	extractor := NewCCppASTExtractor()

	t.Run("ignores fake declarations in comments strings raw strings and chars", func(t *testing.T) {
		src := `
// class FakeSingleLineComment { void bad1() {} };
/*
class FakeBlockComment {
    void bad2() {}
};
*/
struct RealStruct {
    const char* s1 = "class FakeInString { void bad3() {} }";
    const char* s2 = "\"struct FakeEscaped { }\"";
    char c1 = '{';
    char c2 = '\'';
    const char* r1 = R"(
class FakeRawDefault {
    void bad4() {}
};
)";
    const char* r2 = u8R"DELIM(
namespace FakeRawDelim {
    struct FakeRawStruct {};
}
)DELIM";
    const char* r3 = LR"(enum FakeWideRaw { A };)";
    void realMethod() {}
};

int realAfterAll() {
    int myR = 0; // not a raw string
    const char* badRaw = R"has space(not raw)";
    return myR;
}
`
		matches, err := extractor.Extract("tricky.cpp", []byte(src), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)

		names := make([]string, 0, len(matches))
		for _, m := range matches {
			names = append(names, m.SymbolName)
		}
		assert.Contains(t, names, "RealStruct")
		assert.Contains(t, names, "realMethod")
		assert.Contains(t, names, "realAfterAll")

		for _, forbidden := range []string{
			"FakeSingleLineComment", "bad1", "FakeBlockComment", "bad2",
			"FakeInString", "bad3", "FakeEscaped", "FakeRawDefault", "bad4",
			"FakeRawDelim", "FakeRawStruct", "FakeWideRaw",
		} {
			assert.NotContains(t, names, forbidden)
		}
	})

	t.Run("unterminated block comment and raw string fail safely", func(t *testing.T) {
		untermBlock := "int beforeBlock() { return 1; }\n/* unterminated\nclass NeverParsed {}\n"
		m1, err := extractor.Extract("unterm1.cpp", []byte(untermBlock), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		require.Len(t, m1, 1)
		assert.Equal(t, "beforeBlock", m1[0].SymbolName)

		untermRaw := "int beforeRaw() { return 1; }\nconst char* s = R\"TAG(\nclass NeverParsedRaw {}\n"
		m2, err := extractor.Extract("unterm2.cpp", []byte(untermRaw), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		require.Len(t, m2, 1)
		assert.Equal(t, "beforeRaw", m2[0].SymbolName)

		untermStr := "const char* broken = \"unterminated string with class Fake {}\nint afterBroken() { return 0; }\n"
		m3, err := extractor.Extract("unterm3.cpp", []byte(untermStr), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		require.Len(t, m3, 1)
		assert.Equal(t, "afterBroken", m3[0].SymbolName)
	})

	t.Run("deeply nested and unbalanced braces never panic or loop", func(t *testing.T) {
		nested := strings.Repeat("{", 256) + "\n" + strings.Repeat("}", 300) + "\nint survives() { return 0; }\n"
		matches, err := extractor.Extract("nested.cpp", []byte(nested), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		require.Len(t, matches, 1)
		assert.Equal(t, "survives", matches[0].SymbolName)
	})

	t.Run("binary NUL byte, oversized input, empty input, and invalid regex", func(t *testing.T) {
		mBin, err := extractor.Extract("bin.cpp", []byte("int a() {}\x00int b() {}"), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		assert.Nil(t, mBin)

		oversized := make([]byte, DefaultMaxASTFileBytes+1)
		mBig, err := extractor.Extract("big.cpp", oversized, SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		assert.Nil(t, mBig)

		mEmpty, err := extractor.Extract("empty.cpp", nil, SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		assert.Empty(t, mEmpty)

		_, err = extractor.Extract("badre.cpp", []byte("int ok() {}"), SearchOptions{Mode: ModeAST, Regex: true, Query: "[unclosed"})
		require.Error(t, err)
	})
}

func TestEngine_ASTSearch_LanguagesFilter(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "math.cpp"), []byte("int cppAdd(int a, int b) { return a + b; }\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "helper.rb"), []byte("def ruby_add(a, b)\n  a + b\nend\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "main.go"), []byte("package main\nfunc GoAdd(a, b int) int { return a + b }\n"), paths.FilePerm644))

	engine := NewEngine(root)
	ctx := context.Background()

	res, err := engine.Search(ctx, SearchOptions{
		Mode:      ModeAST,
		Languages: []string{"cpp,ruby"},
	})
	require.NoError(t, err)
	names := make([]string, 0, len(res.Matches))
	for _, m := range res.Matches {
		names = append(names, m.SymbolName)
	}
	assert.Contains(t, names, "cppAdd")
	assert.Contains(t, names, "ruby_add")
	assert.NotContains(t, names, "GoAdd")

	_, err = engine.Search(ctx, SearchOptions{
		Mode:      ModeAST,
		Languages: []string{"nonexistent_lang"},
	})
	require.Error(t, err)
}
