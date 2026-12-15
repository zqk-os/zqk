package search

import (
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestDefaultASTRegistry_JavaAndCSharpRegistration(t *testing.T) {
	t.Parallel()

	reg := DefaultASTRegistry()

	javaExt, ok := reg.ForPath("src/main/java/App.java")
	require.True(t, ok)
	assert.Equal(t, astLangJava, javaExt.Language())
	assert.Equal(t, []string{".java"}, javaExt.Extensions())
	// Verify Extensions returns a defensive copy.
	jExts := javaExt.Extensions()
	jExts[0] = ".mutated"
	assert.Equal(t, []string{".java"}, javaExt.Extensions())

	csExt, ok := reg.ForPath("src/Services/Kernel.CS")
	require.True(t, ok)
	assert.Equal(t, astLangCSharp, csExt.Language())
	assert.Equal(t, []string{".cs"}, csExt.Extensions())
	cExts := csExt.Extensions()
	cExts[0] = ".mutated"
	assert.Equal(t, []string{".cs"}, csExt.Extensions())
}

func TestJavaASTExtractor_DeclarationsNestingGenericsAndAnnotations(t *testing.T) {
	t.Parallel()

	src := `package dev.zqk.engine;

import java.util.List;
import java.util.Map;

@Retention(RetentionPolicy.RUNTIME)
public @interface Audited {
    String value();
}

public interface GateContract<T> {
    boolean verify(T item);
}

public record AuditReceipt(String id, long seq) {
    public String summary() {
        return id;
    }
}

public enum GateMode {
    STRICT,
    ADVISORY
}

@Deprecated
public sealed class PolicyCoordinator<T extends Comparable<T>>
{
    public static final int MAX_RETRIES = 3;
    private final static String DEFAULT_TAG = "kernel";
    private final List<T> items;
    protected volatile boolean active = true;

    public PolicyCoordinator(List<T> items) {
        this.items = items;
    }

    @Override
    public <R> R execute(T payload) {
        if (payload == null) {
            return null;
        }
        for (int i = 0; i < MAX_RETRIES; i++) {
            switch (i) {
                default:
                    break;
            }
        }
        return null;
    }

    public static class NestedPolicy
    {
        private String scope;

        public String describe() {
            return scope;
        }
    }
}

@Deprecated public class InlineAnnotatedService {
    public void ping() {}
}
`

	ext := NewJavaASTExtractor()
	matches, err := ext.Extract("PolicyCoordinator.java", []byte(src), SearchOptions{Mode: ModeAST})
	require.NoError(t, err)

	byKey := make(map[string]Match, len(matches))
	for _, m := range matches {
		byKey[m.SymbolKind+":"+m.SymbolName] = m
	}

	assert.Equal(t, "interface", byKey["interface:Audited"].SymbolKind)
	assert.Equal(t, 7, byKey["interface:Audited"].Line)
	assert.Equal(t, "method", byKey["method:value"].SymbolKind)
	assert.Equal(t, "Audited", byKey["method:value"].Receiver)

	assert.Equal(t, "interface", byKey["interface:GateContract"].SymbolKind)
	assert.Equal(t, "method", byKey["method:verify"].SymbolKind)
	assert.Equal(t, "GateContract", byKey["method:verify"].Receiver)

	assert.Equal(t, "record", byKey["record:AuditReceipt"].SymbolKind)
	assert.Equal(t, "method", byKey["method:summary"].SymbolKind)
	assert.Equal(t, "AuditReceipt", byKey["method:summary"].Receiver)

	assert.Equal(t, "enum", byKey["enum:GateMode"].SymbolKind)

	assert.Equal(t, "class", byKey["class:PolicyCoordinator"].SymbolKind)
	assert.Equal(t, "method", byKey["method:PolicyCoordinator"].SymbolKind)
	assert.Equal(t, "PolicyCoordinator", byKey["method:PolicyCoordinator"].Receiver)
	assert.Equal(t, "const", byKey["const:MAX_RETRIES"].SymbolKind)
	assert.Equal(t, "PolicyCoordinator", byKey["const:MAX_RETRIES"].Receiver)
	assert.Equal(t, "const", byKey["const:DEFAULT_TAG"].SymbolKind)
	assert.Equal(t, "PolicyCoordinator", byKey["const:DEFAULT_TAG"].Receiver)
	assert.Equal(t, "field", byKey["field:items"].SymbolKind)
	assert.Equal(t, "PolicyCoordinator", byKey["field:items"].Receiver)
	assert.Equal(t, "field", byKey["field:active"].SymbolKind)
	assert.Equal(t, "PolicyCoordinator", byKey["field:active"].Receiver)
	assert.Equal(t, "method", byKey["method:execute"].SymbolKind)
	assert.Equal(t, "PolicyCoordinator", byKey["method:execute"].Receiver)

	assert.Equal(t, "class", byKey["class:NestedPolicy"].SymbolKind)
	assert.Equal(t, "field", byKey["field:scope"].SymbolKind)
	assert.Equal(t, "NestedPolicy", byKey["field:scope"].Receiver)
	assert.Equal(t, "method", byKey["method:describe"].SymbolKind)
	assert.Equal(t, "NestedPolicy", byKey["method:describe"].Receiver)

	assert.Equal(t, "class", byKey["class:InlineAnnotatedService"].SymbolKind)
	assert.Equal(t, "method", byKey["method:ping"].SymbolKind)
	assert.Equal(t, "InlineAnnotatedService", byKey["method:ping"].Receiver)

	// Control keywords must never leak as methods.
	for _, kw := range []string{"if", "for", "switch", "default"} {
		assert.NotContains(t, byKey, "method:"+kw)
	}

	// Receiver & kind filtering check.
	nestedMethods, err := ext.Extract("PolicyCoordinator.java", []byte(src), SearchOptions{
		Mode:        ModeAST,
		ASTKind:     "method",
		ASTReceiver: "NestedPolicy",
	})
	require.NoError(t, err)
	require.Len(t, nestedMethods, 1)
	assert.Equal(t, "describe", nestedMethods[0].SymbolName)

	consts, err := ext.Extract("PolicyCoordinator.java", []byte(src), SearchOptions{
		Mode:    ModeAST,
		ASTKind: "const",
	})
	require.NoError(t, err)
	require.Len(t, consts, 2)
}

func TestJavaASTExtractor_AdversarialCommentsStringsAndBoundaries(t *testing.T) {
	t.Parallel()

	src := `// public class FakeSingleLineComment {}
/*
public class FakeBlockNoStar {
    public void fakeBlockMethod() {}
}
*/
/* inline javadoc */ public class RealService {
    public void realMethod() {
        String s1 = "public class FakeInString { { {";
        String s2 = "escaped \" still string: public void fakeEscaped() {}";
        char c1 = '{';
        char c2 = '\'';
        String tb = """
            public class FakeInTextBlock {
                public void fakeTextBlockMethod() {}
                escaped \" quote inside text block
            }
            """;
    }
}

}}}} // extra closing braces on malformed input

public class AfterMalformed {
    // public void fakeCommentedMethod() {}
    public void validMethod() {}
}
`

	ext := NewJavaASTExtractor()
	matches, err := ext.Extract("Adversarial.java", []byte(src), SearchOptions{Mode: ModeAST})
	require.NoError(t, err)

	got := make(map[string]Match, len(matches))
	for _, m := range matches {
		got[m.SymbolName] = m
	}

	assert.Contains(t, got, "RealService")
	assert.Contains(t, got, "realMethod")
	assert.Equal(t, "RealService", got["realMethod"].Receiver)
	assert.Contains(t, got, "AfterMalformed")
	assert.Contains(t, got, "validMethod")
	assert.Equal(t, "AfterMalformed", got["validMethod"].Receiver)

	for _, fake := range []string{
		"FakeSingleLineComment",
		"FakeBlockNoStar",
		"fakeBlockMethod",
		"FakeInString",
		"fakeEscaped",
		"FakeInTextBlock",
		"fakeTextBlockMethod",
		"fakeCommentedMethod",
	} {
		assert.NotContains(t, got, fake, "fake Java symbol %q must not be extracted", fake)
	}

	// Table-driven adversarial boundary inputs must fail safely without panicking.
	oversized := make([]byte, DefaultMaxASTFileBytes+1)
	for i := range oversized {
		oversized[i] = ' '
	}
	hugeLine := []byte("public class " + strings.Repeat("A", javaMaxLineBytes+64) + " {}\npublic class SmallAfterHuge {}\n")

	cases := []struct {
		name      string
		data      []byte
		wantEmpty bool
		wantSym   string
	}{
		{name: "empty", data: nil, wantEmpty: true},
		{name: "binary_nul_start", data: []byte("\x00public class Hidden {}"), wantEmpty: true},
		{name: "binary_nul_late", data: append([]byte(strings.Repeat(" ", 600)), []byte("\x00public class Hidden {}")...), wantEmpty: true},
		{name: "oversized", data: oversized, wantEmpty: true},
		{name: "unclosed_block_comment", data: []byte("/* unclosed\npublic class Hidden {}"), wantEmpty: true},
		{name: "unclosed_string", data: []byte("public class A {\nString s = \"unclosed\npublic void nextLine() {}\n}"), wantSym: "A"},
		{name: "unclosed_text_block", data: []byte("public class A {\nString s = \"\"\"\npublic void hidden() {}\n"), wantSym: "A"},
		{name: "huge_line_skipped_safely", data: hugeLine, wantSym: "SmallAfterHuge"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, extractErr := ext.Extract(tc.name+".java", tc.data, SearchOptions{Mode: ModeAST})
			require.NoError(t, extractErr)
			if tc.wantEmpty {
				assert.Empty(t, res)
			}
			if tc.wantSym != "" {
				found := false
				for _, m := range res {
					if m.SymbolName == tc.wantSym {
						found = true
						break
					}
				}
				assert.True(t, found, "expected symbol %q in %s", tc.wantSym, tc.name)
			}
		})
	}

	// Invalid regex returns an error cleanly.
	_, err = ext.Extract("BadRegex.java", []byte("public class Ok {}"), SearchOptions{
		Mode:  ModeAST,
		Query: "[unclosed",
		Regex: true,
	})
	require.Error(t, err)
}

func TestCSharpASTExtractor_DeclarationsPropertiesDelegatesAndNesting(t *testing.T) {
	t.Parallel()

	src := `using System;
using System.Threading.Tasks;

#region CoreTypes
namespace Zqk.Kernel
{
    public delegate Task<bool> PolicyHandler<T>(string id, T payload);

    public interface IPolicyRunner
    {
        Task<bool> RunAsync(string id);
    }

    public readonly record struct TelemetrySample(string Metric, double Value);

    public record class AuditEnvelope(string Hash);

    public record ShortSnapshot(string Id);

    public enum RunnerStatus
    {
        Idle,
        Running
    }

    [Serializable]
    public sealed class PolicyRunner<T> : IPolicyRunner
    {
        public delegate void LocalCallback(int code);

        public string RunnerName { get; set; }
        public required int MaxConcurrency { get; init; }
        public bool IsReady => true;

        public PolicyRunner(string name)
        {
            RunnerName = name;
        }

        public async Task<bool> RunAsync(string id)
        {
            if (string.IsNullOrEmpty(id))
            {
                return false;
            }
            return true;
        }

        private static TResult Transform<TResult>(T input)
        {
            return default;
        }

        public struct InnerMetric
        {
            public double Score { get; set; }

            public double Normalize()
            {
                return Score;
            }
        }
    }
}
#endregion
`

	ext := NewCSharpASTExtractor()
	matches, err := ext.Extract("PolicyRunner.cs", []byte(src), SearchOptions{Mode: ModeAST})
	require.NoError(t, err)

	byKey := make(map[string]Match, len(matches))
	for _, m := range matches {
		byKey[m.SymbolKind+":"+m.SymbolName] = m
	}

	assert.Equal(t, "delegate", byKey["delegate:PolicyHandler"].SymbolKind)
	assert.Empty(t, byKey["delegate:PolicyHandler"].Receiver)

	assert.Equal(t, "interface", byKey["interface:IPolicyRunner"].SymbolKind)
	assert.Equal(t, "struct", byKey["struct:TelemetrySample"].SymbolKind)
	assert.Equal(t, "class", byKey["class:AuditEnvelope"].SymbolKind)
	assert.Equal(t, "class", byKey["class:ShortSnapshot"].SymbolKind)
	assert.Equal(t, "enum", byKey["enum:RunnerStatus"].SymbolKind)

	assert.Equal(t, "class", byKey["class:PolicyRunner"].SymbolKind)
	assert.Equal(t, "method", byKey["method:PolicyRunner"].SymbolKind)
	assert.Equal(t, "PolicyRunner", byKey["method:PolicyRunner"].Receiver)
	assert.Equal(t, "delegate", byKey["delegate:LocalCallback"].SymbolKind)
	assert.Equal(t, "PolicyRunner", byKey["delegate:LocalCallback"].Receiver)

	assert.Equal(t, "property", byKey["property:RunnerName"].SymbolKind)
	assert.Equal(t, "PolicyRunner", byKey["property:RunnerName"].Receiver)
	assert.Equal(t, "property", byKey["property:MaxConcurrency"].SymbolKind)
	assert.Equal(t, "PolicyRunner", byKey["property:MaxConcurrency"].Receiver)
	assert.Equal(t, "property", byKey["property:IsReady"].SymbolKind)
	assert.Equal(t, "PolicyRunner", byKey["property:IsReady"].Receiver)

	assert.Equal(t, "method", byKey["method:RunAsync"].SymbolKind)
	assert.Equal(t, "PolicyRunner", byKey["method:RunAsync"].Receiver)
	assert.Equal(t, "method", byKey["method:Transform"].SymbolKind)
	assert.Equal(t, "PolicyRunner", byKey["method:Transform"].Receiver)

	assert.Equal(t, "struct", byKey["struct:InnerMetric"].SymbolKind)
	assert.Equal(t, "property", byKey["property:Score"].SymbolKind)
	assert.Equal(t, "InnerMetric", byKey["property:Score"].Receiver)
	assert.Equal(t, "method", byKey["method:Normalize"].SymbolKind)
	assert.Equal(t, "InnerMetric", byKey["method:Normalize"].Receiver)

	// Interface method RunAsync must also be extracted with IPolicyRunner receiver.
	ifaceMethods, err := ext.Extract("PolicyRunner.cs", []byte(src), SearchOptions{
		Mode:        ModeAST,
		ASTKind:     "method",
		ASTReceiver: "IPolicyRunner",
	})
	require.NoError(t, err)
	require.Len(t, ifaceMethods, 1)
	assert.Equal(t, "RunAsync", ifaceMethods[0].SymbolName)

	// Properties filter check.
	props, err := ext.Extract("PolicyRunner.cs", []byte(src), SearchOptions{
		Mode:        ModeAST,
		ASTKind:     "property",
		ASTReceiver: "PolicyRunner",
	})
	require.NoError(t, err)
	require.Len(t, props, 3)

	// Delegates filter check.
	delegates, err := ext.Extract("PolicyRunner.cs", []byte(src), SearchOptions{
		Mode:    ModeAST,
		ASTKind: "delegate",
	})
	require.NoError(t, err)
	require.Len(t, delegates, 2)
}

func TestCSharpASTExtractor_AdversarialCommentsVerbatimStringsAndBoundaries(t *testing.T) {
	t.Parallel()

	src := `// public class FakeSingleLine {}
/// <summary>public class FakeXmlDoc {}</summary>
/*
public class FakeBlockComment
{
    public void FakeBlockMethod() {}
}
*/
/* inline doc */ public class RealCSharpService
{
    public void RealMethod()
    {
        var s1 = "public class FakeNormalString { { {";
        var s2 = "escaped \" still string: public void FakeEscaped() {}";
        char c1 = '{';
        char c2 = '\'';
        var v1 = @"
public class FakeVerbatimClass {
    public void FakeVerbatimMethod() {}
    escaped "" quote still inside verbatim: public delegate void FakeVerbatimDelegate();
}";
        var v2 = $@"
public interface IFakeInterpolatedVerbatim {{ }}
";
        var v3 = @$"
public struct FakeAltInterpolatedVerbatim {{ }}
";
    }
}

}}}} // extra closing braces on malformed syntax

public class RealAfterMalformed
{
    // public void FakeCommentMethod() {}
    public string RealProp { get; set; }
    public void RealAfterMethod() {}
}
`

	ext := NewCSharpASTExtractor()
	matches, err := ext.Extract("Adversarial.cs", []byte(src), SearchOptions{Mode: ModeAST})
	require.NoError(t, err)

	got := make(map[string]Match, len(matches))
	for _, m := range matches {
		got[m.SymbolName] = m
	}

	assert.Contains(t, got, "RealCSharpService")
	assert.Contains(t, got, "RealMethod")
	assert.Equal(t, "RealCSharpService", got["RealMethod"].Receiver)
	assert.Contains(t, got, "RealAfterMalformed")
	assert.Contains(t, got, "RealProp")
	assert.Equal(t, "property", got["RealProp"].SymbolKind)
	assert.Equal(t, "RealAfterMalformed", got["RealProp"].Receiver)
	assert.Contains(t, got, "RealAfterMethod")
	assert.Equal(t, "RealAfterMalformed", got["RealAfterMethod"].Receiver)

	for _, fake := range []string{
		"FakeSingleLine",
		"FakeXmlDoc",
		"FakeBlockComment",
		"FakeBlockMethod",
		"FakeNormalString",
		"FakeEscaped",
		"FakeVerbatimClass",
		"FakeVerbatimMethod",
		"FakeVerbatimDelegate",
		"IFakeInterpolatedVerbatim",
		"FakeAltInterpolatedVerbatim",
		"FakeCommentMethod",
	} {
		assert.NotContains(t, got, fake, "fake C# symbol %q must not be extracted", fake)
	}

	oversized := make([]byte, DefaultMaxASTFileBytes+1)
	for i := range oversized {
		oversized[i] = ' '
	}
	hugeLine := []byte("public class " + strings.Repeat("B", csharpMaxLineBytes+64) + " {}\npublic class SmallAfterHuge {}\n")

	cases := []struct {
		name      string
		data      []byte
		wantEmpty bool
		wantSym   string
	}{
		{name: "empty", data: nil, wantEmpty: true},
		{name: "binary_nul_start", data: []byte("\x00public class Hidden {}"), wantEmpty: true},
		{name: "binary_nul_late", data: append([]byte(strings.Repeat(" ", 600)), []byte("\x00public class Hidden {}")...), wantEmpty: true},
		{name: "oversized", data: oversized, wantEmpty: true},
		{name: "unclosed_block_comment", data: []byte("/* unclosed\npublic class Hidden {}"), wantEmpty: true},
		{name: "unclosed_verbatim_string", data: []byte("public class A {\nvar s = @\"\npublic void Hidden() {}\n"), wantSym: "A"},
		{name: "unclosed_normal_string", data: []byte("public class A {\nvar s = \"unclosed\npublic void Visible() {}\n}"), wantSym: "A"},
		{name: "huge_line_skipped_safely", data: hugeLine, wantSym: "SmallAfterHuge"},
		{name: "namespace_with_unbalanced_close", data: []byte("namespace Foo }\npublic class SafeClass {}\n"), wantSym: "SafeClass"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, extractErr := ext.Extract(tc.name+".cs", tc.data, SearchOptions{Mode: ModeAST})
			require.NoError(t, extractErr)
			if tc.wantEmpty {
				assert.Empty(t, res)
			}
			if tc.wantSym != "" {
				found := false
				for _, m := range res {
					if m.SymbolName == tc.wantSym {
						found = true
						break
					}
				}
				assert.True(t, found, "expected symbol %q in %s", tc.wantSym, tc.name)
			}
		})
	}

	_, err = ext.Extract("BadRegex.cs", []byte("public class Ok {}"), SearchOptions{
		Mode:  ModeAST,
		Query: "[unclosed",
		Regex: true,
	})
	require.Error(t, err)
}

func TestJavaAndCSharpExtractors_ConcurrentRaceSafety(t *testing.T) {
	t.Parallel()

	javaExt := NewJavaASTExtractor()
	csExt := NewCSharpASTExtractor()

	javaSrc := []byte("public class ConcurrentJava {\n  public static final int N = 1;\n  public void run() {}\n}\n")
	csSrc := []byte("public class ConcurrentCS {\n  public int Count { get; set; }\n  public void Run() {}\n}\n")

	var wg sync.WaitGroup
	const workers = 8
	for i := 0; i < workers; i++ {
		wg.Add(1)
		idx := i
		goroutinelabels.NewGoroutine("ast_javacs_race_test", "verify Java and C# ASTExtractor concurrency safety").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				if idx%2 == 0 {
					matches, err := javaExt.Extract("ConcurrentJava.java", javaSrc, SearchOptions{Mode: ModeAST})
					assert.NoError(t, err)
					assert.Len(t, matches, 3)
				} else {
					matches, err := csExt.Extract("ConcurrentCS.cs", csSrc, SearchOptions{Mode: ModeAST})
					assert.NoError(t, err)
					assert.Len(t, matches, 3)
				}
			}
		})
	}
	wg.Wait()
}
