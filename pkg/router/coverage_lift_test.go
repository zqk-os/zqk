package router

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/pipeline"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAdaptiveRouter_EdgeCasesAndValidation(t *testing.T) {
	t.Parallel()

	t.Run("routing_rule_validate", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name    string
			rule    RoutingRule
			wantErr error
		}{
			{
				name:    "blank scenario",
				rule:    RoutingRule{ScenarioID: "  ", MinPassRate: 0.8, MaxVariance: 0.1, MaxLatencyMs: 100},
				wantErr: ErrInvalidRule,
			},
			{
				name:    "pass rate below zero",
				rule:    RoutingRule{ScenarioID: "s1", MinPassRate: -0.1, MaxVariance: 0.1, MaxLatencyMs: 100},
				wantErr: ErrInvalidRule,
			},
			{
				name:    "pass rate above one",
				rule:    RoutingRule{ScenarioID: "s1", MinPassRate: 1.1, MaxVariance: 0.1, MaxLatencyMs: 100},
				wantErr: ErrInvalidRule,
			},
			{
				name:    "negative variance",
				rule:    RoutingRule{ScenarioID: "s1", MinPassRate: 0.8, MaxVariance: -0.01, MaxLatencyMs: 100},
				wantErr: ErrInvalidRule,
			},
			{
				name:    "non-positive latency",
				rule:    RoutingRule{ScenarioID: "s1", MinPassRate: 0.8, MaxVariance: 0.1, MaxLatencyMs: 0},
				wantErr: ErrInvalidRule,
			},
			{
				name:    "valid rule",
				rule:    RoutingRule{ScenarioID: "s1", MinPassRate: 0.8, MaxVariance: 0.1, MaxLatencyMs: 500},
				wantErr: nil,
			},
		}
		for _, tc := range cases {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				err := tc.rule.Validate()
				if tc.wantErr != nil {
					require.ErrorIs(t, err, tc.wantErr)
				} else {
					require.NoError(t, err)
				}
			})
		}
	})

	t.Run("register_errors_and_fallback_paths", func(t *testing.T) {
		t.Parallel()
		ar, err := NewAdaptiveRouter(1000, TierStandard, "fallback-model")
		require.NoError(t, err)

		require.ErrorIs(t, ar.RegisterRule(RoutingRule{ScenarioID: ""}), ErrInvalidRule)
		require.ErrorIs(t, ar.RegisterModelCost(ModelCostProfile{ModelID: "   ", CostPer1k: 1.0}), ErrEmptyModel)
		require.ErrorIs(t, ar.RegisterModelCost(ModelCostProfile{ModelID: "m1", CostPer1k: -1.0}), ErrInvalidRule)

		// Register cost profile for fallback model without telemetry so fallback path uses profile cost & tier.
		require.NoError(t, ar.RegisterModelCost(ModelCostProfile{
			ModelID:   "fallback-model",
			Tier:      TierHeavy,
			CostPer1k: 2.0,
		}))

		// EstimatedTokens <= 0 defaults to 500.
		resp, err := ar.RouteSession(context.Background(), AdaptiveSessionRequest{
			SessionID:       "sess-1",
			ScenarioID:      "unmatched",
			EstimatedTokens: 0,
		})
		require.NoError(t, err)
		assert.True(t, resp.FallbackUsed)
		assert.Equal(t, "fallback-model", resp.SelectedModel)
		assert.Equal(t, TierHeavy, resp.SelectedTier)
		assert.Equal(t, 500, resp.TokensUsed)
		assert.InDelta(t, 1.0, resp.Cost, 1e-9)
		assert.Equal(t, 500, ar.BudgetRemaining())

		// Force negative remaining clamp check.
		ar.mu.Lock()
		ar.tokensUsed = 1500
		ar.mu.Unlock()
		assert.Equal(t, 0, ar.BudgetRemaining())

		// No viable model and empty fallback returns ErrNoViableModel.
		arNoFallback, err := NewAdaptiveRouter(1000, TierFast, "")
		require.NoError(t, err)
		_, err = arNoFallback.RouteSession(context.Background(), AdaptiveSessionRequest{
			SessionID:       "sess-2",
			EstimatedTokens: 100,
		})
		require.ErrorIs(t, err, ErrNoViableModel)
	})
}

func TestCatalogue_NilGuardsSpecsLoadingAndGenericRules(t *testing.T) {
	t.Parallel()

	t.Run("nil_catalogue_guards", func(t *testing.T) {
		t.Parallel()
		var nilCat *Catalogue
		nilCat.Register(CapabilityRule{ID: "r1"})
		assert.Nil(t, nilCat.Rules())
		_, ok := nilCat.RuleByID("r1")
		assert.False(t, ok)
		_, ok = nilCat.MatchCommandWord("cat")
		assert.False(t, ok)
		m, reason, matched := nilCat.MatchCommand("cat foo", "", "")
		assert.Nil(t, m)
		assert.Empty(t, reason)
		assert.False(t, matched)
		exp := nilCat.ExplainTask("search code")
		assert.False(t, exp.HasEquivalent)
		assert.Equal(t, NoZQKEquivalent, exp.Rationale)
	})

	t.Run("register_update_and_blank_id", func(t *testing.T) {
		t.Parallel()
		cat := &Catalogue{}
		cat.Register(CapabilityRule{ID: "  "})
		assert.Empty(t, cat.Rules())

		cat.Register(CapabilityRule{ID: "custom.rule", ZQKCommand: "zqk custom", CommandWords: []string{"mytool"}})
		cat.Register(CapabilityRule{ID: "custom.rule", ZQKCommand: "zqk custom-v2", CommandWords: []string{"mytool"}})
		assert.Len(t, cat.Rules(), 1)
		rule, ok := cat.RuleByID("custom.rule")
		require.True(t, ok)
		assert.Equal(t, "zqk custom-v2", rule.ZQKCommand)

		_, ok = cat.RuleByID("does-not-exist")
		assert.False(t, ok)

		_, ok = cat.MatchCommandWord("   ")
		assert.False(t, ok)
		_, ok = cat.MatchCommandWord("unknown-bin")
		assert.False(t, ok)
		matchedRule, ok := cat.MatchCommandWord("MYTOOL")
		require.True(t, ok)
		assert.Equal(t, "custom.rule", matchedRule.ID)
	})

	t.Run("load_catalogue_from_specs_dir", func(t *testing.T) {
		t.Parallel()
		cat, err := LoadCatalogueFromSpecsDir("")
		require.NoError(t, err)
		assert.NotEmpty(t, cat.Rules())

		cat, err = LoadCatalogueFromSpecsDir(filepath.Join(t.TempDir(), "missing"))
		require.NoError(t, err)
		assert.NotEmpty(t, cat.Rules())

		specsDir := t.TempDir()
		subDir := filepath.Join(specsDir, "nested")
		require.NoError(t, fileutil.MkdirAll(subDir, 0o755))

		// Invalid YAML should be skipped gracefully.
		require.NoError(t, fileutil.WriteFile(filepath.Join(specsDir, "bad.yaml"), []byte(":::not-yaml::: ["), 0o644))
		// Non-YAML file should be ignored.
		require.NoError(t, fileutil.WriteFile(filepath.Join(specsDir, "notes.txt"), []byte("ignore me"), 0o644))
		// Valid .yml with one incomplete rule (skipped) and one valid custom rule.
		validYAML := `router_capabilities:
  - id: ""
    zqk_command: "zqk noop"
  - id: "custom.lint"
    summary: "Run custom linter"
    zqk_command: "zqk lint"
    command_words: ["mylint"]
    keywords: ["lint code", "style check"]
    path_scopes: ["pkg"]
`
		require.NoError(t, fileutil.WriteFile(filepath.Join(subDir, "custom.yml"), []byte(validYAML), 0o644))

		loaded, err := LoadCatalogueFromSpecsDir(specsDir)
		require.NoError(t, err)
		rule, ok := loaded.RuleByID("custom.lint")
		require.True(t, ok)
		assert.Equal(t, "zqk lint", rule.ZQKCommand)
	})

	t.Run("match_generic_rule_and_builtin_edge_cases", func(t *testing.T) {
		t.Parallel()
		projectRoot := t.TempDir()
		cat := DefaultCatalogue()
		cat.Register(CapabilityRule{
			ID:           "custom.scoped",
			ZQKCommand:   "zqk scoped",
			CommandWords: []string{"scopedtool"},
			PathScopes:   []string{"pkg"},
			Rationale:    "Use zqk scoped",
		})
		cat.Register(CapabilityRule{
			ID:              "custom.unscoped",
			ZQKCommand:      "zqk unscoped",
			RewriteTemplate: "zqk unscoped --fast",
			CommandWords:    []string{"unscopedtool"},
			Summary:         "Unscoped summary fallback",
		})

		cases := []struct {
			name        string
			cmd         string
			wantMatched bool
			wantReason  string
			wantRewrite string
		}{
			{
				name:        "empty command",
				cmd:         "   ",
				wantMatched: false,
				wantReason:  ReasonEmptyRequest,
			},
			{
				name:        "unquoted pipe",
				cmd:         "cat a.txt | grep foo",
				wantMatched: false,
				wantReason:  ReasonStreamPipeline,
			},
			{
				name:        "dot executable ignored",
				cmd:         ".",
				wantMatched: false,
			},
			{
				name:        "generic scoped rule matches in scope",
				cmd:         "scopedtool -v pkg/router/catalogue.go",
				wantMatched: true,
				wantRewrite: "zqk scoped",
			},
			{
				name:        "generic scoped rule rejects external path",
				cmd:         "scopedtool /etc/passwd",
				wantMatched: false,
				wantReason:  ReasonExternalPath,
			},
			{
				name:        "generic scoped rule ignores out of scope inside repo",
				cmd:         "scopedtool cmd/main.go",
				wantMatched: false,
			},
			{
				name:        "generic unscoped rule uses rewrite template",
				cmd:         "unscopedtool --flag",
				wantMatched: true,
				wantRewrite: "zqk unscoped --fast",
			},
			{
				name:        "sed without -i not intercepted as edit",
				cmd:         "sed 's/a/b/' .zqk/process/requirements/REQ-1.yaml",
				wantMatched: false,
			},
			{
				name:        "tar not targeting process scope",
				cmd:         "tar -czf out.tar.gz pkg/",
				wantMatched: false,
			},
			{
				name:        "curl POST not intercepted",
				cmd:         "curl -X POST https://docs.example.com/api",
				wantMatched: false,
			},
			{
				name:        "curl --data not intercepted",
				cmd:         "curl --data 'a=b' https://docs.example.com/api",
				wantMatched: false,
			},
			{
				name:        "curl localhost not intercepted",
				cmd:         "curl http://127.0.0.1:8080/health",
				wantMatched: false,
			},
			{
				name:        "curl GET doc URL intercepted",
				cmd:         "curl -X GET https://docs.example.com/guide",
				wantMatched: true,
				wantRewrite: "zqk io fetch https://docs.example.com/guide",
			},
			{
				name:        "shasum with no file args not intercepted",
				cmd:         "shasum -a 256",
				wantMatched: false,
			},
			{
				name:        "shasum with external path bypassed",
				cmd:         "shasum -a 256 /etc/hosts",
				wantMatched: false,
				wantReason:  ReasonExternalPath,
			},
			{
				name:        "direct script with usage and cost markers",
				cmd:         "./scripts/report.py --usage --cost",
				wantMatched: true,
				wantRewrite: "zqk agent usage",
			},
		}

		for _, tc := range cases {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				m, reason, ok := cat.MatchCommand(tc.cmd, projectRoot, projectRoot)
				assert.Equal(t, tc.wantMatched, ok)
				assert.Equal(t, tc.wantReason, reason)
				if tc.wantMatched {
					require.NotNil(t, m)
					assert.Equal(t, tc.wantRewrite, m.RewrittenCommand)
				}
			})
		}
	})

	t.Run("helper_edge_cases", func(t *testing.T) {
		t.Parallel()

		assert.False(t, hasUnquotedPipe(`echo "a|b" || echo 'c|d' && echo e\|f`))
		assert.True(t, hasUnquotedPipe(`echo a | cat`))

		toks := tokenizeCommandLine(`FOO=1 env "hello world" 'single\' a\ b`)
		assert.Equal(t, []string{"FOO=1", "env", "hello world", `single\`, "a b"}, toks)

		exe, idx := extractCommandExecutable([]string{"", "FOO=bar", "env", "command", "exec", "nohup", "/usr/bin/cat"})
		assert.Equal(t, "cat", exe)
		assert.Equal(t, 6, idx)

		exe, idx = extractCommandExecutable([]string{"FOO=bar"})
		assert.Empty(t, exe)
		assert.Equal(t, -1, idx)

		exe, idx = extractCommandExecutable([]string{"/"})
		assert.Empty(t, exe)
		assert.Equal(t, -1, idx)

		projectRoot := t.TempDir()
		assert.False(t, isPathOutsideProject("", projectRoot, projectRoot))
		assert.False(t, isPathOutsideProject("https://example.com/doc", projectRoot, projectRoot))
		assert.True(t, isPathOutsideProject("~", projectRoot, projectRoot))
		assert.True(t, isPathOutsideProject("~/somefile", projectRoot, projectRoot))
		assert.False(t, isPathOutsideProject("pkg/router", "", projectRoot))

		assert.Equal(t, "zqk object update <kind> <id> --field <key>=<value>", buildProcessObjectRewrite("zqk object update", ".zqk/process", true))
		assert.Equal(t, "zqk object get <kind> <id>", buildProcessObjectRewrite("zqk object get", ".zqk/process", false))

		assert.False(t, isDocumentationURL("not-a-url"))
		assert.False(t, isDocumentationURL("http://localhost:3000/docs"))
		assert.True(t, isDocumentationURL("https://golang.org/doc"))

		assert.False(t, isUsageCountingCommand("ls", []string{"ls", "-la"}))
		assert.False(t, isUsageCountingCommand("python3", []string{"python3", "app.py"}))
	})

	t.Run("explain_task_scoring_and_fallbacks", func(t *testing.T) {
		t.Parallel()
		cat := NewCatalogue(
			CapabilityRule{
				ID:           "r.alpha",
				Summary:      "Alpha summary",
				ZQKCommand:   "zqk alpha run",
				Keywords:     []string{"", "multi word phrase"},
				PathScopes:   []string{".zqk/process"},
				CommandWords: []string{"alpha"},
			},
			CapabilityRule{
				ID:           "r.beta",
				Summary:      "Beta summary",
				ZQKCommand:   "zqk beta run",
				Keywords:     []string{"multi word phrase"},
				CommandWords: []string{"beta"},
			},
		)

		// Empty query.
		res := cat.ExplainTask("   ")
		assert.False(t, res.HasEquivalent)

		// Unmatched query.
		res = cat.ExplainTask("completely unrelated banana spaceship")
		assert.False(t, res.HasEquivalent)

		// Partial multi-word overlap + path scope + subcommand bonus + summary fallback when Rationale is empty.
		res = cat.ExplainTask("please run phrase word multi under .zqk/process using alpha run")
		assert.True(t, res.HasEquivalent)
		assert.Equal(t, "zqk alpha run", res.SuggestedCommand)
		assert.Equal(t, "Alpha summary", res.Rationale)
		assert.NotEmpty(t, res.MatchedRules)
	})
}

func TestDecisionLogAndSuggestions_EdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("extract_command_word", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			in   string
			want string
		}{
			{"", ""},
			{"   ", ""},
			{"FOO=bar env command exec nohup /usr/local/bin/rg pattern", "rg"},
			{`""`, ""},
			{"/", ""},
			{".", ""},
			{"FOO=bar", ""},
		}
		for _, tc := range cases {
			assert.Equal(t, tc.want, ExtractCommandWord(tc.in), "input=%q", tc.in)
		}
	})

	t.Run("record_summarize_read_analyze_edge_cases", func(t *testing.T) {
		t.Parallel()
		// Blank projectRoot no-ops.
		require.NoError(t, RecordDecision("", DecisionLogEntry{CommandWord: "cat"}))
		stats, err := SummarizeDecisions("")
		require.NoError(t, err)
		assert.Equal(t, uint64(0), stats.RouteRequestsTotal)

		entries, err := ReadDecisionLog("")
		require.NoError(t, err)
		assert.Nil(t, entries)

		// Missing log file returns empty without error.
		emptyRoot := t.TempDir()
		entries, err = ReadDecisionLog(emptyRoot)
		require.NoError(t, err)
		assert.Nil(t, entries)

		sugg, err := AnalyzeDecisionLog(emptyRoot)
		require.NoError(t, err)
		assert.Nil(t, sugg)

		// Record with empty command word defaults to "unknown".
		root := t.TempDir()
		require.NoError(t, RecordDecision(root, DecisionLogEntry{
			CommandWord: "",
			Action:      ActionPassthrough,
			TargetTool:  "system",
			Reason:      ReasonStreamPipeline,
		}))
		// Append blank line and malformed JSON line + tie-breaking fallback entries.
		logPath := DecisionLogPath(root)
		f, err := fileutil.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o644)
		require.NoError(t, err)
		_, err = f.WriteString("\nnot-valid-json\n")
		require.NoError(t, err)
		require.NoError(t, f.Close())

		require.NoError(t, RecordDecision(root, DecisionLogEntry{CommandWord: "zeta", Action: ActionFallback}))
		require.NoError(t, RecordDecision(root, DecisionLogEntry{CommandWord: "alpha", Action: ActionFallback}))
		require.NoError(t, RecordDecision(root, DecisionLogEntry{CommandWord: "cat", Action: ActionIntercept, TargetTool: "zqk object get"}))

		stats, err = SummarizeDecisions(root)
		require.NoError(t, err)
		assert.Equal(t, uint64(4), stats.RouteRequestsTotal)
		assert.Equal(t, uint64(1), stats.ToolCallsIntercepted)
		assert.Equal(t, uint64(3), stats.ToolCallsPassthrough)
		assert.Equal(t, uint64(2), stats.FallbackEventsTotal)
		assert.Equal(t, uint64(1), stats.CommandWords["unknown"])
		require.Len(t, stats.FallenThroughCommands, 2)
		assert.Equal(t, "alpha", stats.FallenThroughCommands[0].CommandWord)
		assert.Equal(t, "zeta", stats.FallenThroughCommands[1].CommandWord)

		readEntries, err := ReadDecisionLog(root)
		require.NoError(t, err)
		assert.Len(t, readEntries, 4)

		// Directory in place of log file returns error on RecordDecision, SummarizeDecisions, ReadDecisionLog, AnalyzeDecisionLog.
		badRoot := t.TempDir()
		require.NoError(t, fileutil.MkdirAll(DecisionLogPath(badRoot), 0o755))
		assert.Error(t, RecordDecision(badRoot, DecisionLogEntry{CommandWord: "cat"}))
		_, err = SummarizeDecisions(badRoot)
		assert.Error(t, err)
		_, err = ReadDecisionLog(badRoot)
		assert.Error(t, err)
		_, err = AnalyzeDecisionLog(badRoot)
		assert.Error(t, err)
	})

	t.Run("sequence_suggestion_helpers", func(t *testing.T) {
		t.Parallel()
		assert.Nil(t, DetectSequenceSuggestions([]DecisionLogEntry{{CommandWord: "cat"}}))
		assert.False(t, isSearchCommandWord("echo"))
		assert.True(t, isImportCommandEntry(DecisionLogEntry{CommandWord: "custom", Reason: "import objects"}))
		assert.False(t, isMutatingCommandWord("ls"))

		// Trigger multiple suggestion rules with different occurrence counts and equal counts to cover sort comparator.
		entries := []DecisionLogEntry{
			{CommandWord: "cat"}, {CommandWord: "head"}, {CommandWord: "rg"},
			{CommandWord: "tar"}, {CommandWord: "sed"},
			{CommandWord: "yq"}, {CommandWord: "vim"}, {CommandWord: "custom", TargetTool: "zqk import"},
		}
		suggs := DetectSequenceSuggestions(entries)
		require.Len(t, suggs, 3)
	})
}

func TestGradientRouter_CatalogueExplainAndPipelineErrors(t *testing.T) {
	t.Parallel()

	var nilGR *GradientRouter
	assert.Nil(t, nilGR.Catalogue())

	projectRoot := t.TempDir()
	gr := NewGradientRouter(nil, NewToolScope(projectRoot))
	assert.NotNil(t, gr.Catalogue())

	// Nil request returns ErrNilRouteRequest.
	_, err := gr.Route(context.Background(), nil)
	require.ErrorIs(t, err, ErrNilRouteRequest)

	// Empty request triggers ReasonEmptyRequest.
	dec, err := gr.Route(context.Background(), &RouteRequest{})
	require.NoError(t, err)
	assert.Equal(t, ReasonEmptyRequest, dec.Reason)

	// Explain edge cases.
	exp := gr.Explain(context.Background(), "   ", projectRoot, projectRoot)
	assert.False(t, exp.HasEquivalent)
	assert.Equal(t, "Empty query provided.", exp.Rationale)

	exp = gr.Explain(context.Background(), "zqk query status", projectRoot, projectRoot)
	assert.True(t, exp.HasEquivalent)
	assert.Equal(t, "command", exp.InputKind)

	exp = gr.Explain(context.Background(), "cat foo | grep bar", projectRoot, projectRoot)
	assert.False(t, exp.HasEquivalent)
	assert.Contains(t, exp.Rationale, ReasonStreamPipeline)

	exp = gr.Explain(context.Background(), "shasum -a 256 /etc/hosts", projectRoot, projectRoot)
	assert.False(t, exp.HasEquivalent)
	assert.Contains(t, exp.Rationale, ReasonExternalPath)

	exp = gr.Explain(context.Background(), "completely unknown command xyzzy123", projectRoot, projectRoot)
	assert.False(t, exp.HasEquivalent)
	assert.Equal(t, "No zqk equivalent found.", exp.Rationale)

	// Custom rule with empty rationale and empty summary exercises Explain rationale fallbacks.
	customCat := NewCatalogue(
		CapabilityRule{
			ID:           "custom.no_rationale",
			ZQKCommand:   "zqk custom",
			CommandWords: []string{"mybin"},
		},
	)
	gr.SetCatalogue(customCat)
	exp = gr.Explain(context.Background(), "mybin arg", projectRoot, projectRoot)
	assert.True(t, exp.HasEquivalent)
	assert.Contains(t, exp.Rationale, "Command maps to")

	// Nil catalogue fallback inside Explain.
	gr.catalogue = nil
	exp = gr.Explain(context.Background(), "zqk status", projectRoot, projectRoot)
	assert.True(t, exp.HasEquivalent)

	// Pipeline stage invalid payload error branches.
	pctx := pipeline.NewContext(context.Background())
	_, err = stageFunnelFilter(pctx, "wrong")
	assert.Error(t, err)
	_, err = stageInRepoFilter(pctx, "wrong")
	assert.Error(t, err)
	_, err = stageTokenBudgetGuard(pctx, "wrong")
	assert.Error(t, err)
	_, err = stageSpecializedToolSelector(pctx, "wrong")
	assert.Error(t, err)
	_, err = stageExternalFallback(pctx, "wrong")
	assert.Error(t, err)

	// Halted state passthrough on stageFunnelFilter.
	halted := &routingState{halt: true}
	out, err := stageFunnelFilter(pctx, halted)
	require.NoError(t, err)
	assert.Same(t, halted, out)

	// bindHandler nil handler guard.
	var mu sync.RWMutex
	m := make(map[string]any)
	bindHandler(&mu, m, "k", any(nil))
	assert.Empty(t, m)

	// incCounter empty key no-op.
	gr.incCounter(gr.routesChosen, "")
}

func TestModelTier_EdgeCases(t *testing.T) {
	t.Parallel()

	assert.Equal(t, TierStandard, ClassifyModelTier("   "))
	assert.Equal(t, 0, countSentences("   "))
	assert.Equal(t, 2, countSentences("First sentence. Second sentence!"))
}
