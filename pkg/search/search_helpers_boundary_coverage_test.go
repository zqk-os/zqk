package search

import (
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/strutil"
)

func TestImpactHelpers_Boundaries(t *testing.T) {
	if got := extractImpactQuerySymbol("   ", ""); got != "" {
		t.Fatalf("expected empty symbol, got %q", got)
	}
	if got := extractImpactQuerySymbol("DoWork", ""); got != "DoWork" {
		t.Fatalf("expected DoWork, got %q", got)
	}
	if got := extractImpactQuerySymbol("Server.Handle", "method"); got != "Handle" {
		t.Fatalf("expected Handle, got %q", got)
	}
	if got := extractImpactQuerySymbol("Widget.constructor", "constructor"); got != "Widget" {
		t.Fatalf("expected Widget for constructor, got %q", got)
	}
	if got := extractImpactQuerySymbol("OnlyReceiver.", "method"); got != "OnlyReceiver" {
		t.Fatalf("expected OnlyReceiver fallback when member empty, got %q", got)
	}

	nodes := []ImpactNode{
		{Depth: 2, File: "b.go", Line: 10, Symbol: "B"},
		{Depth: 1, File: "b.go", Line: 10, Symbol: "B"},
		{Depth: 1, File: "a.go", Line: 20, Symbol: "Z"},
		{Depth: 1, File: "a.go", Line: 10, Symbol: "B"},
		{Depth: 1, File: "a.go", Line: 10, Symbol: "A"},
	}
	sortImpactNodes(nodes)
	if nodes[0].Symbol != "A" || nodes[1].Symbol != "B" || nodes[2].Line != 20 || nodes[3].File != "b.go" || nodes[4].Depth != 2 {
		t.Fatalf("unexpected sort order: %+v", nodes)
	}

	if exts, err := extensionsForImpactLang("  "); err != nil || exts != nil {
		t.Fatalf("expected nil, nil for empty lang, got %v, %v", exts, err)
	}
	exts, err := extensionsForImpactLang("go, , .custom, c, cpp, rust, java, python, ts, js, go")
	if err != nil {
		t.Fatalf("extensionsForImpactLang failed: %v", err)
	}
	if len(exts) < 8 {
		t.Fatalf("expected expanded extensions, got %v", exts)
	}
	if _, err := extensionsForImpactLang("definitely_unknown_lang_xyz"); err == nil {
		t.Fatal("expected error for unknown impact language")
	}
}

func TestIndexStatsHelpers_Boundaries(t *testing.T) {
	if got := strutil.FormatBytesIECUpToMiB(512); got != "512 B" {
		t.Fatalf("expected 512 B, got %q", got)
	}
	if got := strutil.FormatBytesIECUpToMiB(2048); !strings.Contains(got, "KiB") {
		t.Fatalf("expected KiB format, got %q", got)
	}
	if got := strutil.FormatBytesIECUpToMiB(2 * 1024 * 1024); !strings.Contains(got, "MiB") {
		t.Fatalf("expected MiB format, got %q", got)
	}

	if got := normalizeLanguageFilter(nil); got != nil {
		t.Fatalf("expected nil filter for empty slice, got %v", got)
	}
	flt := normalizeLanguageFilter([]string{"", "  ", "ts", "py"})
	if !flt["typescript"] || !flt["python"] {
		t.Fatalf("expected normalized aliases typescript & python, got %v", flt)
	}

	if _, _, ok := classifyStatsLanguage("Makefile"); ok {
		t.Fatal("expected extensionless file not classified")
	}
	if _, _, ok := classifyStatsLanguage("archive.zip"); ok {
		t.Fatal("expected ignored extension not classified")
	}
	if lang, astOK, ok := classifyStatsLanguage("main.go"); !ok || !astOK || lang != "go" {
		t.Fatalf("expected go AST classification, got lang=%q ast=%v ok=%v", lang, astOK, ok)
	}
	if _, _, ok := classifyStatsLanguage("notes.unknownext"); ok {
		t.Fatal("expected unknown extension not classified")
	}
}

func TestCompactFormatHelpers_Boundaries(t *testing.T) {
	if got := formatCompactTruncationFooter(nil); got != "" {
		t.Fatalf("expected empty footer for nil result, got %q", got)
	}
	if got := formatCompactTruncationFooter(&SearchResult{Truncated: false}); got != "" {
		t.Fatalf("expected empty footer when not truncated, got %q", got)
	}
	cases := []struct {
		res  SearchResult
		want string
	}{
		{
			res:  SearchResult{Truncated: true, TotalMatches: 10, Matches: make([]Match, 2), TruncateReason: "max_tokens"},
			want: "showing 2 of 10 matches; max_tokens",
		},
		{
			res:  SearchResult{Truncated: true, TotalMatches: 10, Matches: make([]Match, 2)},
			want: "showing 2 of 10 matches)",
		},
		{
			res:  SearchResult{Truncated: true, TotalMatches: 2, Matches: make([]Match, 2), TruncateReason: "budget"},
			want: "showing 2 matches; budget",
		},
		{
			res:  SearchResult{Truncated: true, TotalMatches: 2, Matches: make([]Match, 2)},
			want: "showing 2 matches)",
		},
	}
	for _, tc := range cases {
		got := formatCompactTruncationFooter(&tc.res)
		if !strings.Contains(got, tc.want) {
			t.Fatalf("footer %q missing %q", got, tc.want)
		}
	}

	var b strings.Builder
	formatCompactMatch(&b, Match{
		Line:          10,
		RefRole:       RefRoleDefinition,
		Receiver:      "*Srv",
		SymbolName:    "Run",
		LineContent:   "func (s *Srv) Run() {}",
		ContextBefore: []string{"// Run starts server"},
	})
	formatCompactMatch(&b, Match{
		Line:        12,
		RefRole:     RefRoleDefinition,
		SymbolKind:  "func",
		SymbolName:  "Init",
		LineContent: "func Init() {}",
	})
	formatCompactMatch(&b, Match{
		Line:            20,
		RefRole:         RefRoleReference,
		EnclosingSymbol: "main",
		LineContent:     "Init()",
	})
	formatCompactMatch(&b, Match{
		Line:        25,
		RefRole:     RefRoleReference,
		LineContent: "Run()",
	})
	out := b.String()
	for _, want := range []string{"[definition symbol] (*Srv) Run:", "[definition func] Init:", "[reference] (in main) Init()", "[reference] Run()"} {
		if !strings.Contains(out, want) {
			t.Fatalf("compact output missing %q:\n%s", want, out)
		}
	}
}

func TestBudgetAndCallerHelpers_Boundaries(t *testing.T) {
	n := estimateTextMatchBytes(Match{
		File:            "pkg/search/budget.go",
		LineContent:     "func estimateTextMatchBytes(m Match) int {",
		RefRole:         RefRoleReference,
		EnclosingSymbol: "Run",
		SymbolKind:      "func",
		SymbolName:      "estimateTextMatchBytes",
		Receiver:        "*Engine",
		ContextBefore:   []string{"// before"},
		ContextAfter:    []string{"// after"},
	})
	if n <= 0 {
		t.Fatalf("expected positive estimated text match bytes, got %d", n)
	}

	if !isInlineBodyColumn(".py", []byte("def f(): return 1"), 12) {
		t.Fatal("expected python inline body after colon to be true")
	}
	if isInlineBodyColumn(".py", []byte("def f():"), 2) {
		t.Fatal("expected python column before colon to be false")
	}
	if !isInlineBodyColumn(".ts", []byte("const f = () => run()"), 17) {
		t.Fatal("expected arrow function inline body to be true")
	}
	if !isInlineBodyColumn(".go", []byte("func f() { run() }"), 12) {
		t.Fatal("expected brace inline body to be true")
	}
	if isInlineBodyColumn(".go", []byte("func f()"), 3) {
		t.Fatal("expected non-inline declaration column to be false")
	}

	for ext, want := range map[string]string{
		".go": "go", ".c": "c", ".cpp": "cpp", ".rs": "rust", ".java": "java",
		".kt": "kotlin", ".swift": "swift", ".py": "python", ".ts": "typescript",
		".tsx": "react", ".js": "javascript", ".vue": "vue", ".rb": "ruby",
		".sh": "shell", ".cs": "cs", ".php": "php", ".unknown": "unknown",
	} {
		if got := languageForExtension(ext); got != want {
			t.Fatalf("languageForExtension(%q) = %q, want %q", ext, got, want)
		}
	}
}
