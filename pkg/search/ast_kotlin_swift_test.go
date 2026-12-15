package search

import (
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func TestKotlinAndSwiftASTExtractors_MetadataAndRegistry(t *testing.T) {
	t.Parallel()

	kt := NewKotlinASTExtractor()
	assert.Equal(t, astLangKotlin, kt.Language())
	ktExts := kt.Extensions()
	assert.ElementsMatch(t, []string{".kt", ".kts"}, ktExts)
	ktExts[0] = ".mutated"
	assert.Contains(t, kt.Extensions(), ".kt")

	sw := NewSwiftASTExtractor()
	assert.Equal(t, astLangSwift, sw.Language())
	swExts := sw.Extensions()
	assert.Equal(t, []string{".swift"}, swExts)
	swExts[0] = ".mutated"
	assert.Equal(t, []string{".swift"}, sw.Extensions())

	reg := DefaultASTRegistry()
	for _, path := range []string{"src/Main.kt", "build.gradle.kts", "SCRIPTS/INIT.KTS"} {
		got, ok := reg.ForPath(path)
		require.True(t, ok, "expected registry match for %s", path)
		assert.Equal(t, astLangKotlin, got.Language(), "file=%s", path)
	}
	for _, path := range []string{"Sources/App.swift", "Sources/CORE.SWIFT"} {
		got, ok := reg.ForPath(path)
		require.True(t, ok, "expected registry match for %s", path)
		assert.Equal(t, astLangSwift, got.Language(), "file=%s", path)
	}
}

func TestKotlinASTExtractor_AllSymbolKindsAndReceivers(t *testing.T) {
	t.Parallel()

	src := `package dev.zqk.mobile

public typealias KernelID = String

enum class SyncState {
    IDLE,
    RUNNING
}

@Suppress("UNUSED")
sealed class SyncEvent {
    data class Started(val id: KernelID) : SyncEvent()
    inner class InnerTracker {
        fun track(): Boolean = true
    }
}

@JvmInline
value class TokenHash(val raw: String)

annotation class Auditable

object EmptyMarker {}

fun interface PolicyPredicate {
    fun evaluate(id: KernelID): Boolean
}

class SyncService(
    val name: String
) {
    @JvmStatic
    suspend fun pushDelta(id: KernelID) {
        println(id)
    }
}

object SyncRegistry {
    fun register(service: SyncService) {
        println(service)
    }
}

fun SyncService.normalizedName(): String = name.trim()

fun <T> List<T>.secondOrNull(): T? = if (size >= 2) this[1] else null

fun String?.orEmptySafe(): String = this ?: ""

fun bootstrapSync() {
    println("ready")
}
`

	ext := NewKotlinASTExtractor()
	matches, err := ext.Extract("src/Sync.kt", []byte(src), SearchOptions{Mode: ModeAST})
	require.NoError(t, err)

	byKey := make(map[string]Match, len(matches))
	for _, m := range matches {
		byKey[m.SymbolKind+":"+m.SymbolName] = m
	}

	assert.Contains(t, byKey, "type:KernelID")
	assert.Contains(t, byKey, "enum:SyncState")
	assert.Contains(t, byKey, "class:SyncEvent")
	assert.Contains(t, byKey, "class:Started")
	assert.Contains(t, byKey, "class:InnerTracker")
	assert.Contains(t, byKey, "method:track")
	assert.Equal(t, "InnerTracker", byKey["method:track"].Receiver)
	assert.Contains(t, byKey, "class:TokenHash")
	assert.Contains(t, byKey, "class:Auditable")
	assert.Contains(t, byKey, "class:EmptyMarker")
	assert.Contains(t, byKey, "interface:PolicyPredicate")
	assert.Contains(t, byKey, "method:evaluate")
	assert.Equal(t, "PolicyPredicate", byKey["method:evaluate"].Receiver)
	assert.Contains(t, byKey, "class:SyncService")
	assert.Contains(t, byKey, "method:pushDelta")
	assert.Equal(t, "SyncService", byKey["method:pushDelta"].Receiver)
	assert.Contains(t, byKey, "class:SyncRegistry")
	assert.Contains(t, byKey, "method:register")
	assert.Equal(t, "SyncRegistry", byKey["method:register"].Receiver)
	assert.Contains(t, byKey, "method:normalizedName")
	assert.Equal(t, "SyncService", byKey["method:normalizedName"].Receiver)
	assert.Contains(t, byKey, "method:secondOrNull")
	assert.Equal(t, "List", byKey["method:secondOrNull"].Receiver)
	assert.Contains(t, byKey, "method:orEmptySafe")
	assert.Equal(t, "String", byKey["method:orEmptySafe"].Receiver)
	assert.Contains(t, byKey, "func:bootstrapSync")
	assert.Empty(t, byKey["func:bootstrapSync"].Receiver)

	// Receiver filter matches both member and extension functions on SyncService.
	recvMatches, err := ext.Extract("src/Sync.kt", []byte(src), SearchOptions{
		Mode:        ModeAST,
		ASTKind:     "method",
		ASTReceiver: "SyncService",
	})
	require.NoError(t, err)
	assert.Len(t, recvMatches, 2)
}

func TestSwiftASTExtractor_AllSymbolKindsAndReceivers(t *testing.T) {
	t.Parallel()

	src := `import Foundation

public typealias ObjectKey = String

public enum SyncStatus {
    case idle
    case active
}

public protocol CacheBackend {
    func fetch(key: ObjectKey) -> Data?
}

@MainActor
public actor SyncCoordinator {
    public func coordinate(key: ObjectKey) async {
        print(key)
    }
}

public final class EngineSession {
    @discardableResult
    public func start<T>(_ item: T) async throws -> Bool {
        return true
    }
}

public struct EmptyTag {}

public struct KernelNode {
    public func validate() -> Bool {
        return true
    }
}

extension KernelNode
{
    public func summary() -> String {
        return "ok"
    }
}

public func bootRuntime() {
    print("boot")
}
`

	ext := NewSwiftASTExtractor()
	matches, err := ext.Extract("Sources/Runtime.swift", []byte(src), SearchOptions{Mode: ModeAST})
	require.NoError(t, err)

	byKey := make(map[string]Match, len(matches))
	kernelNodeTypeCount := 0
	for _, m := range matches {
		byKey[m.SymbolKind+":"+m.SymbolName] = m
		if m.SymbolName == "KernelNode" {
			kernelNodeTypeCount++
		}
	}

	assert.Equal(t, 1, kernelNodeTypeCount, "extension KernelNode must not emit a duplicate type symbol")
	assert.Contains(t, byKey, "type:ObjectKey")
	assert.Contains(t, byKey, "enum:SyncStatus")
	assert.Contains(t, byKey, "interface:CacheBackend")
	assert.Contains(t, byKey, "method:fetch")
	assert.Equal(t, "CacheBackend", byKey["method:fetch"].Receiver)
	assert.Contains(t, byKey, "class:SyncCoordinator")
	assert.Contains(t, byKey, "method:coordinate")
	assert.Equal(t, "SyncCoordinator", byKey["method:coordinate"].Receiver)
	assert.Contains(t, byKey, "class:EngineSession")
	assert.Contains(t, byKey, "method:start")
	assert.Equal(t, "EngineSession", byKey["method:start"].Receiver)
	assert.Contains(t, byKey, "struct:EmptyTag")
	assert.Contains(t, byKey, "struct:KernelNode")
	assert.Contains(t, byKey, "method:validate")
	assert.Equal(t, "KernelNode", byKey["method:validate"].Receiver)
	assert.Contains(t, byKey, "method:summary")
	assert.Equal(t, "KernelNode", byKey["method:summary"].Receiver)
	assert.Contains(t, byKey, "func:bootRuntime")
	assert.Empty(t, byKey["func:bootRuntime"].Receiver)

	recvMatches, err := ext.Extract("Sources/Runtime.swift", []byte(src), SearchOptions{
		Mode:        ModeAST,
		ASTKind:     "method",
		ASTReceiver: "KernelNode",
	})
	require.NoError(t, err)
	assert.Len(t, recvMatches, 2)
}

func TestKotlinASTExtractor_CommentsStringsAndAdversarialBoundaries(t *testing.T) {
	t.Parallel()

	ext := NewKotlinASTExtractor()

	t.Run("ignores nested block comments, raw strings, normal strings, and char literals", func(t *testing.T) {
		src := `
// class FakeSingleLine { fun bad1() {} }
/*
class FakeOuterBlock {
    /* nested block comment
    fun fakeNestedFun() {}
    */
    interface FakeStillInOuter
}
*/
/* inline */ class RealKotlinClass {
    val rawDoc = """
        class FakeInRawString {
            fun fakeRawFun() {}
        }
        trailing quote handled: """"
    val normalStr = "fun fakeInNormalString() { \"escaped\" }"
    val openBrace = '{'
    val closeBrace = '}'
    val escapedQuote = '\''

    fun realMember() {
        val fake = "}}}"
        println(fake)
    }
}

}}}} // stray unbalanced braces

fun realAfterAll() {}
`
		matches, err := ext.Extract("tricky.kt", []byte(src), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)

		names := make(map[string]Match, len(matches))
		for _, m := range matches {
			names[m.SymbolName] = m
		}

		assert.Contains(t, names, "RealKotlinClass")
		assert.Contains(t, names, "realMember")
		assert.Equal(t, "RealKotlinClass", names["realMember"].Receiver)
		assert.Contains(t, names, "realAfterAll")
		assert.Empty(t, names["realAfterAll"].Receiver)

		for _, forbidden := range []string{
			"FakeSingleLine", "bad1", "FakeOuterBlock", "fakeNestedFun",
			"FakeStillInOuter", "FakeInRawString", "fakeRawFun", "fakeInNormalString",
		} {
			assert.NotContains(t, names, forbidden)
		}
	})

	t.Run("unterminated comments, raw strings, and normal strings fail safely", func(t *testing.T) {
		m1, err := ext.Extract("u1.kt", []byte("fun beforeBlock() {}\n/* unterminated\nclass NeverParsed {}\n"), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		require.Len(t, m1, 1)
		assert.Equal(t, "beforeBlock", m1[0].SymbolName)

		m2, err := ext.Extract("u2.kt", []byte("fun beforeRaw() {}\nval s = \"\"\"\nclass NeverRaw {}\n"), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		require.Len(t, m2, 1)
		assert.Equal(t, "beforeRaw", m2[0].SymbolName)

		m3, err := ext.Extract("u3.kt", []byte("val s = \"unterminated fun fake()\nfun afterBroken() {}\n"), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		require.Len(t, m3, 1)
		assert.Equal(t, "afterBroken", m3[0].SymbolName)
	})

	t.Run("unsafe paths, NUL bytes, oversized files, oversized lines, empty input, invalid regex", func(t *testing.T) {
		assertExtractorFailClosedBoundaries(t, ext, "sample.kt", "fun keptNormal() {}\n", "fun skippedHuge(")
	})
}

func TestSwiftASTExtractor_CommentsStringsAndAdversarialBoundaries(t *testing.T) {
	t.Parallel()

	ext := NewSwiftASTExtractor()

	t.Run("ignores nested block comments, multiline strings with escapes, and normal strings", func(t *testing.T) {
		src := `
// struct FakeSingleLine { func bad1() {} }
/*
struct FakeOuterBlock {
    /* nested block comment
    func fakeNestedFunc() {}
    */
    protocol FakeStillInOuter {}
}
*/
/* inline */ struct RealSwiftStruct {
    let multiline = """
        struct FakeInMultiline {
            func fakeMultiFunc() {}
        }
        escaped triple quote: \"\"\"
        class FakeAfterEscapedTriple {}
    """
    let normalStr = "func fakeInNormalString() { \"escaped\" }"

    func realMember() {
        let fake = "}}}"
        print(fake)
    }
}

}}}} // stray unbalanced braces

func realAfterAll() {}
`
		matches, err := ext.Extract("tricky.swift", []byte(src), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)

		names := make(map[string]Match, len(matches))
		for _, m := range matches {
			names[m.SymbolName] = m
		}

		assert.Contains(t, names, "RealSwiftStruct")
		assert.Contains(t, names, "realMember")
		assert.Equal(t, "RealSwiftStruct", names["realMember"].Receiver)
		assert.Contains(t, names, "realAfterAll")
		assert.Empty(t, names["realAfterAll"].Receiver)

		for _, forbidden := range []string{
			"FakeSingleLine", "bad1", "FakeOuterBlock", "fakeNestedFunc",
			"FakeStillInOuter", "FakeInMultiline", "fakeMultiFunc",
			"FakeAfterEscapedTriple", "fakeInNormalString",
		} {
			assert.NotContains(t, names, forbidden)
		}
	})

	t.Run("unterminated comments, multiline strings, and normal strings fail safely", func(t *testing.T) {
		m1, err := ext.Extract("u1.swift", []byte("func beforeBlock() {}\n/* unterminated\nstruct NeverParsed {}\n"), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		require.Len(t, m1, 1)
		assert.Equal(t, "beforeBlock", m1[0].SymbolName)

		m2, err := ext.Extract("u2.swift", []byte("func beforeMulti() {}\nlet s = \"\"\"\nstruct NeverMulti {}\n"), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		require.Len(t, m2, 1)
		assert.Equal(t, "beforeMulti", m2[0].SymbolName)

		m3, err := ext.Extract("u3.swift", []byte("let s = \"unterminated func fake()\nfunc afterBroken() {}\n"), SearchOptions{Mode: ModeAST})
		require.NoError(t, err)
		require.Len(t, m3, 1)
		assert.Equal(t, "afterBroken", m3[0].SymbolName)
	})

	t.Run("unsafe paths, NUL bytes, oversized files, oversized lines, empty input, invalid regex", func(t *testing.T) {
		assertExtractorFailClosedBoundaries(t, ext, "sample.swift", "func keptNormal() {}\n", "func skippedHuge(")
	})
}

func assertExtractorFailClosedBoundaries(t *testing.T, ext ASTExtractor, validPath, validDecl, hugePrefix string) {
	t.Helper()

	mEmpty, err := ext.Extract(validPath, nil, SearchOptions{Mode: ModeAST})
	require.NoError(t, err)
	assert.Nil(t, mEmpty)

	for _, badPath := range []string{"", "   ", "../escape", "a/../../secret", "sub\\..\\escape", "bad\x00path"} {
		mBad, pathErr := ext.Extract(badPath, []byte(validDecl), SearchOptions{Mode: ModeAST})
		require.NoError(t, pathErr)
		assert.Nil(t, mBad, "unsafe path %q must fail closed", badPath)
	}

	mBin, err := ext.Extract(validPath, append([]byte{0}, []byte(validDecl)...), SearchOptions{Mode: ModeAST})
	require.NoError(t, err)
	assert.Nil(t, mBin)

	oversized := make([]byte, DefaultMaxASTFileBytes+1)
	for i := range oversized {
		oversized[i] = ' '
	}
	mBig, err := ext.Extract(validPath, oversized, SearchOptions{Mode: ModeAST})
	require.NoError(t, err)
	assert.Nil(t, mBig)

	hugeLine := hugePrefix + strings.Repeat("a", DefaultMaxASTLineBytes+16) + ") {}\n" + validDecl
	mLine, err := ext.Extract(validPath, []byte(hugeLine), SearchOptions{Mode: ModeAST})
	require.NoError(t, err)
	require.Len(t, mLine, 1)
	assert.Equal(t, "keptNormal", mLine[0].SymbolName)

	_, err = ext.Extract(validPath, []byte(validDecl), SearchOptions{Mode: ModeAST, Regex: true, Query: "[unclosed"})
	require.Error(t, err)
}

func TestKotlinAndSwiftASTExtractors_RaceSafety(t *testing.T) {
	t.Parallel()

	kt := NewKotlinASTExtractor()
	sw := NewSwiftASTExtractor()
	ktSample := []byte("class Worker {\n    fun run() {}\n}\nfun standalone() {}\n")
	swSample := []byte("struct Worker {\n    func run() {}\n}\nfunc standalone() {}\n")

	var wg sync.WaitGroup
	const workers = 8
	const iterations = 20
	for i := 0; i < workers; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("kotlin_swift_ast_race_test", "verify Kotlin and Swift ASTExtractor race safety").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				ktMatches, ktErr := kt.Extract("worker.kt", ktSample, SearchOptions{Mode: ModeAST})
				assert.NoError(t, ktErr)
				assert.Len(t, ktMatches, 3)

				swMatches, swErr := sw.Extract("worker.swift", swSample, SearchOptions{Mode: ModeAST})
				assert.NoError(t, swErr)
				assert.Len(t, swMatches, 3)
			}
		})
	}
	wg.Wait()
}

func TestAuditKotlinAndSwiftASTExtractors(t *testing.T) {
	t.Parallel()

	auditor := qa.NewASTAuditor()
	for _, target := range []string{"ast_kotlin.go", "ast_swift.go"} {
		violations, err := auditor.AuditFile(target)
		require.NoError(t, err, "audit failed for %s", target)
		for _, v := range violations {
			if v.Severity == "high" || v.Severity == "medium" || v.Severity == "error" {
				t.Errorf("Prohibited violation in %s [%s] %s at line %d: %s", target, v.Severity, v.Type, v.Pos.Line, v.Message)
			}
		}
	}
}
