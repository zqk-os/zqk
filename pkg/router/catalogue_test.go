package router

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestGradientRouter_CatalogueCoverage_Issue2732(t *testing.T) {
	t.Parallel()

	projectRoot := t.TempDir()
	gr := NewGradientRouter(nil, NewToolScope(projectRoot))

	t.Run("intercepts_zqk_provided_operations", func(t *testing.T) {
		cases := []struct {
			name            string
			cmdLine         string
			wantTarget      string
			wantRuleID      string
			wantRewriteSub  string
			wantForbidden   bool
			wantNoteContain string
		}{
			{
				name:           "grep recursive",
				cmdLine:        `grep -rn "pattern" pkg/`,
				wantTarget:     "zqk grep",
				wantRuleID:     RuleIDCodeSearch,
				wantRewriteSub: "zqk grep",
			},
			{
				name:           "ripgrep",
				cmdLine:        `rg "pattern" pkg/`,
				wantTarget:     "zqk grep",
				wantRuleID:     RuleIDCodeSearch,
				wantRewriteSub: "zqk grep",
			},
			{
				name:           "git grep",
				cmdLine:        `git grep "pattern" pkg/`,
				wantTarget:     "zqk grep",
				wantRuleID:     RuleIDCodeSearch,
				wantRewriteSub: "zqk grep",
			},
			{
				name:           "tar of .zqk/process",
				cmdLine:        `tar -czf /tmp/backup.tar.gz .zqk/process`,
				wantTarget:     "zqk system state-commit",
				wantRuleID:     RuleIDProcessStateSnapshot,
				wantRewriteSub: "zqk system state-commit",
			},
			{
				name:           "cp -r of .zqk/process",
				cmdLine:        `cp -r .zqk/process .zqk/process.bak`,
				wantTarget:     "zqk system state-commit",
				wantRuleID:     RuleIDProcessStateSnapshot,
				wantRewriteSub: "zqk system state-commit",
			},
			{
				name:           "cat file under .zqk/process",
				cmdLine:        `cat .zqk/process/requirements/REQ-001.yaml`,
				wantTarget:     "zqk object get",
				wantRuleID:     RuleIDProcessObjectRead,
				wantRewriteSub: "zqk object get requirements REQ-001",
			},
			{
				name:           "less file under .zqk/process",
				cmdLine:        `less .zqk/process/backlog/BLI-042.yaml`,
				wantTarget:     "zqk object get",
				wantRuleID:     RuleIDProcessObjectRead,
				wantRewriteSub: "zqk object get backlog BLI-042",
			},
			{
				name:           "head file under .zqk/process",
				cmdLine:        `head -n 20 .zqk/process/plan.yaml`,
				wantTarget:     "zqk object get",
				wantRuleID:     RuleIDProcessObjectRead,
				wantRewriteSub: "zqk object get",
			},
			{
				name:           "tail file under .zqk/process",
				cmdLine:        `tail -n 10 .zqk/process/plan.yaml`,
				wantTarget:     "zqk object get",
				wantRuleID:     RuleIDProcessObjectRead,
				wantRewriteSub: "zqk object get",
			},
			{
				name:            "sed -i on file under .zqk/process",
				cmdLine:         `sed -i '' 's/open/done/g' .zqk/process/requirements/REQ-001.yaml`,
				wantTarget:      "zqk object update",
				wantRuleID:      RuleIDProcessObjectEdit,
				wantRewriteSub:  "zqk object update requirements REQ-001",
				wantForbidden:   true,
				wantNoteContain: "forbidden",
			},
			{
				name:            "vim on file under .zqk/process",
				cmdLine:         `vim .zqk/process/requirements/REQ-001.yaml`,
				wantTarget:      "zqk object update",
				wantRuleID:      RuleIDProcessObjectEdit,
				wantRewriteSub:  "zqk object update requirements REQ-001",
				wantForbidden:   true,
				wantNoteContain: "forbidden",
			},
			{
				name:           "curl documentation URL",
				cmdLine:        `curl -sL https://go.dev/doc/effective_go`,
				wantTarget:     "zqk io fetch",
				wantRuleID:     RuleIDDocURLFetch,
				wantRewriteSub: "zqk io fetch https://go.dev/doc/effective_go",
			},
			{
				name:           "wget documentation URL",
				cmdLine:        `wget https://docs.python.org/3/library/json.html`,
				wantTarget:     "zqk io fetch",
				wantRuleID:     RuleIDDocURLFetch,
				wantRewriteSub: "zqk io fetch https://docs.python.org/3/library/json.html",
			},
			{
				name:           "shasum registered document",
				cmdLine:        `shasum -a 256 docs/architecture.md`,
				wantTarget:     "zqk docman verify",
				wantRuleID:     RuleIDDocChecksumVerify,
				wantRewriteSub: "zqk docman verify docs/architecture.md",
			},
			{
				name:           "sha256sum registered document",
				cmdLine:        `sha256sum README.md`,
				wantTarget:     "zqk docman verify",
				wantRuleID:     RuleIDDocChecksumVerify,
				wantRewriteSub: "zqk docman verify README.md",
			},
			{
				name:           "python token usage script",
				cmdLine:        `python3 scripts/count_tokens.py --dir logs/`,
				wantTarget:     "zqk agent usage",
				wantRuleID:     RuleIDAgentUsageMetrics,
				wantRewriteSub: "zqk agent usage",
			},
			{
				name:           "shell model usage script",
				cmdLine:        `./scripts/model_usage.sh`,
				wantTarget:     "zqk agent usage",
				wantRuleID:     RuleIDAgentUsageMetrics,
				wantRewriteSub: "zqk agent usage",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				dec, err := gr.Route(context.Background(), &RouteRequest{
					CommandLine: tc.cmdLine,
					ProjectRoot: projectRoot,
					Cwd:         projectRoot,
				})
				require.NoError(t, err)
				assert.True(t, dec.Intercepted, "expected intercept for %q", tc.cmdLine)
				assert.Equal(t, ActionIntercept, dec.Action)
				assert.Equal(t, tc.wantTarget, dec.TargetTool)
				assert.Equal(t, tc.wantRuleID, dec.MatchedRuleID)
				assert.Contains(t, dec.RewrittenCommand, tc.wantRewriteSub)
				assert.Equal(t, tc.wantForbidden, dec.ForbiddenRaw)
				if tc.wantNoteContain != "" {
					assert.Contains(t, dec.Note, tc.wantNoteContain)
				}
			})
		}
	})

	t.Run("passthrough_and_fallback_invariants", func(t *testing.T) {
		cases := []struct {
			name       string
			cmdLine    string
			wantAction string
			wantReason string
		}{
			{"find", "find . -name '*.go'", ActionFallback, ReasonPassthroughFallback},
			{"ls", "ls -la", ActionFallback, ReasonPassthroughFallback},
			{"head non-process file", "head -n 20 README.md", ActionFallback, ReasonPassthroughFallback},
			{"wc", "wc -l README.md", ActionFallback, ReasonPassthroughFallback},
			{"awk", "awk '{print $1}' README.md", ActionFallback, ReasonPassthroughFallback},
			{"jq", "jq . package.json", ActionFallback, ReasonPassthroughFallback},
			{"ps", "ps aux", ActionFallback, ReasonPassthroughFallback},
			{"git log", "git log -n 5", ActionFallback, ReasonPassthroughFallback},
			{"git status", "git status", ActionFallback, ReasonPassthroughFallback},
			{"cat non-process file", "cat README.md", ActionFallback, ReasonPassthroughFallback},
			{"curl localhost POST", `curl -X POST http://localhost:8080/api -d '{"k":"v"}'`, ActionFallback, ReasonPassthroughFallback},
			{"pipeline grep", "ps aux | grep zqk", ActionFallback, ReasonStreamPipeline},
			{"pipeline process cat", "cat .zqk/process/plan.yaml | jq .", ActionFallback, ReasonStreamPipeline},
			{"pipeline curl", "curl https://go.dev/doc/ | head -n 5", ActionFallback, ReasonStreamPipeline},
			{"external path shasum", "shasum /tmp/outside.md", ActionFallback, ReasonExternalPath},
			{"external path grep", "grep foo /tmp/outside.log", ActionFallback, ReasonExternalPath},
			{"native zqk command", "zqk system state-commit -m 'checkpoint'", ActionPassthrough, ReasonNativeZQKCommand},
			{"native zqk grep", "zqk grep 'func main' pkg/", ActionPassthrough, ReasonNativeZQKCommand},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				dec, err := gr.Route(context.Background(), &RouteRequest{
					CommandLine: tc.cmdLine,
					ProjectRoot: projectRoot,
					Cwd:         projectRoot,
				})
				require.NoError(t, err)
				assert.False(t, dec.Intercepted, "expected no intercept for %q", tc.cmdLine)
				assert.Equal(t, tc.wantAction, dec.Action)
				assert.Equal(t, tc.wantReason, dec.Reason)
			})
		}
	})
}

func TestCatalogue_LoadFromSpecsDir(t *testing.T) {
	t.Parallel()

	specsDir := t.TempDir()
	specYAML := `name: custom
short: Custom command
description: Custom spec with declarative router capability
router_capabilities:
  - id: custom_lint_rule
    zqk_command: zqk system lint
    summary: Run project linter via zqk
    command_words:
      - mylint
    rewrite_template: zqk system lint
    keywords:
      - lint
      - static analysis
    rationale: Use zqk system lint for unified checks.
`
	require.NoError(t, fileutil.WriteFile(filepath.Join(specsDir, "custom.yaml"), []byte(specYAML), 0o600))

	cat, err := LoadCatalogueFromSpecsDir(specsDir)
	require.NoError(t, err)

	rule, ok := cat.RuleByID("custom_lint_rule")
	require.True(t, ok)
	assert.Equal(t, "zqk system lint", rule.ZQKCommand)

	gr := NewGradientRouter(nil, nil).SetCatalogue(cat)
	dec, err := gr.Route(context.Background(), &RouteRequest{
		CommandLine: "mylint ./...",
		ProjectRoot: t.TempDir(),
	})
	require.NoError(t, err)
	assert.True(t, dec.Intercepted)
	assert.Equal(t, "zqk system lint", dec.TargetTool)
	assert.Equal(t, "custom_lint_rule", dec.MatchedRuleID)
}

func TestGradientRouter_Explain_CommandsAndTasks(t *testing.T) {
	t.Parallel()

	projectRoot := t.TempDir()
	gr := NewGradientRouter(nil, NewToolScope(projectRoot))

	taskCases := []struct {
		query         string
		wantEquiv     bool
		wantSuggested string
		wantRuleID    string
	}{
		{
			query:         "snapshot process state before risky change",
			wantEquiv:     true,
			wantSuggested: "zqk system state-commit",
			wantRuleID:    RuleIDProcessStateSnapshot,
		},
		{
			query:         "verify document checksum",
			wantEquiv:     true,
			wantSuggested: "zqk docman verify",
			wantRuleID:    RuleIDDocChecksumVerify,
		},
		{
			query:         "check agent token usage",
			wantEquiv:     true,
			wantSuggested: "zqk agent usage",
			wantRuleID:    RuleIDAgentUsageMetrics,
		},
		{
			query:         "fetch documentation from url",
			wantEquiv:     true,
			wantSuggested: "zqk io fetch",
			wantRuleID:    RuleIDDocURLFetch,
		},
		{
			query:         "cat .zqk/process/requirements/REQ-001.yaml",
			wantEquiv:     true,
			wantSuggested: "zqk object get requirements REQ-001",
			wantRuleID:    RuleIDProcessObjectRead,
		},
		{
			query:         "sed -i '' 's/a/b/' .zqk/process/requirements/REQ-001.yaml",
			wantEquiv:     true,
			wantSuggested: "zqk object update requirements REQ-001 --field <key>=<value>",
			wantRuleID:    RuleIDProcessObjectEdit,
		},
		{
			query:     "git status",
			wantEquiv: false,
		},
	}

	for _, tc := range taskCases {
		t.Run(tc.query, func(t *testing.T) {
			res := gr.Explain(context.Background(), tc.query, projectRoot, projectRoot)
			require.NotNil(t, res)
			assert.Equal(t, tc.wantEquiv, res.HasEquivalent)
			if tc.wantEquiv {
				assert.Equal(t, tc.wantSuggested, res.SuggestedCommand)
				require.NotEmpty(t, res.MatchedRules)
				assert.Equal(t, tc.wantRuleID, res.MatchedRules[0].ID)
				assert.NotEmpty(t, res.RewriteTemplate)
				assert.NotEmpty(t, res.Rationale)
			}
		})
	}
}
