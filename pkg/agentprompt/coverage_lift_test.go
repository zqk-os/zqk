package agentprompt

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestFormatModelRoutingLine(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		tier      string
		model     string
		source    string
		host      string
		hostModel string
		want      string
	}{
		{
			name: "blank tier and model returns empty",
			tier: "   ", model: "", source: "cli_model", host: "cursor", hostModel: "claude-opus",
			want: "",
		},
		{
			name: "recommended without source or hostModel",
			tier: "standard", model: "gpt-5", source: "", host: "cursor", hostModel: "",
			want: "Model Routing: tier=standard, model=gpt-5 (host: cursor)",
		},
		{
			name: "recommended with source without hostModel",
			tier: " heavy ", model: " claude-opus ", source: " task_field ", host: " claude_code ", hostModel: "",
			want: "Model Routing: tier=heavy, model=claude-opus, source=task_field (host: claude_code)",
		},
		{
			name: "advisory with explicit host dispatch model and source",
			tier: "fast", model: "claude-haiku", source: "heuristic", host: "claude_code", hostModel: "claude-sonnet-4-6",
			want: "Model Routing (advisory; host dispatch model=claude-sonnet-4-6): tier=fast, model=claude-haiku, source=heuristic (host: claude_code)",
		},
		{
			name: "advisory with explicit host dispatch model without source",
			tier: "standard", model: "sonnet", source: "", host: "cursor", hostModel: "opus",
			want: "Model Routing (advisory; host dispatch model=opus): tier=standard, model=sonnet (host: cursor)",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := FormatModelRoutingLine(tc.tier, tc.model, tc.source, tc.host, tc.hostModel)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestConstraints_ParsingMergingAndFormatting(t *testing.T) {
	t.Parallel()

	t.Run("parse_block_precedence", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			raw  string
			want BlockPrecedence
		}{
			{"override", PrecedenceOverride},
			{"  OVERRIDE ", PrecedenceOverride},
			{"merge", PrecedenceMerge},
			{"advisory", PrecedenceAdvisory},
			{"isolate", PrecedenceAdvisory},
			{"isolated", PrecedenceAdvisory},
			{"", PrecedenceAdvisory},
			{"unknown", PrecedenceAdvisory},
		}
		for _, tc := range cases {
			assert.Equal(t, tc.want, ParseBlockPrecedence(tc.raw), "raw=%q", tc.raw)
		}
	})

	t.Run("merge_deduplicates_and_combines_flags", func(t *testing.T) {
		t.Parallel()
		a := SeatConstraints{
			ReadOnly: true,
			Explicit: []string{"  stay in pkg/router ", "", "no-network"},
		}
		b := SeatConstraints{
			NoKernelWrites:   true,
			NoExternalWrites: true,
			Explicit:         []string{"STAY IN PKG/ROUTER", "no-db-migrations"},
		}
		merged := a.Merge(b)
		assert.True(t, merged.ReadOnly)
		assert.True(t, merged.NoKernelWrites)
		assert.True(t, merged.NoExternalWrites)
		assert.Equal(t, []string{"stay in pkg/router", "no-network", "no-db-migrations"}, merged.Explicit)
	})

	t.Run("parse_seat_constraints_all_types", func(t *testing.T) {
		t.Parallel()
		assert.False(t, ParseSeatConstraints(nil).Any())

		fromStr := ParseSeatConstraints("read-only, no_external_writes, , custom-boundary")
		assert.True(t, fromStr.ReadOnly)
		assert.True(t, fromStr.NoKernelWrites)
		assert.True(t, fromStr.NoExternalWrites)
		assert.Equal(t, []string{"custom-boundary"}, fromStr.Explicit)

		fromSlice := ParseSeatConstraints([]string{"kernel_read_only", "keep-minimal"})
		assert.False(t, fromSlice.ReadOnly)
		assert.True(t, fromSlice.NoKernelWrites)
		assert.Equal(t, []string{"keep-minimal"}, fromSlice.Explicit)

		fromAnySlice := ParseSeatConstraints([]any{"no_external_write", 42, "audit-scope"})
		assert.True(t, fromAnySlice.NoExternalWrites)
		assert.Equal(t, []string{"audit-scope"}, fromAnySlice.Explicit)

		fromMap := ParseSeatConstraints(map[string]any{
			"read_only":          true,
			"no_kernel_writes":   true,
			"no_external_writes": true,
			"constraints":        []string{"alpha"},
			"seat_constraints":   "beta, alpha",
		})
		assert.True(t, fromMap.ReadOnly)
		assert.True(t, fromMap.NoKernelWrites)
		assert.True(t, fromMap.NoExternalWrites)
		assert.Equal(t, []string{"alpha", "beta"}, fromMap.Explicit)
	})

	t.Run("detect_brief_constraints", func(t *testing.T) {
		t.Parallel()
		assert.False(t, DetectBriefConstraints("   ").Any())

		c := DetectBriefConstraints("This is a read-only audit. Parent session is the only kernel writer. Do not push or comment on GitHub.")
		assert.True(t, c.ReadOnly)
		assert.True(t, c.NoKernelWrites)
		assert.True(t, c.NoExternalWrites)
	})

	t.Run("build_precedence_section", func(t *testing.T) {
		t.Parallel()
		plain := BuildPrecedenceSection(SeatConstraints{})
		assert.Contains(t, plain, "## Context Precedence")
		assert.NotContains(t, plain, "Active Seat Constraints")

		full := BuildPrecedenceSection(SeatConstraints{
			ReadOnly:         true,
			NoKernelWrites:   true,
			NoExternalWrites: true,
			Explicit:         []string{"no-schema-changes"},
		})
		assert.Contains(t, full, "`read_only`")
		assert.Contains(t, full, "`no_kernel_writes`")
		assert.Contains(t, full, "`no_external_writes`")
		assert.Contains(t, full, "`no-schema-changes`")
	})
}

func TestSubagentTools_FrontmatterAndReadOnlyDetection(t *testing.T) {
	t.Parallel()

	t.Run("parse_agent_frontmatter_tools", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name    string
			content string
			want    []string
			wantOK  bool
		}{
			{
				name:    "comma separated with leading html comment",
				content: "<!-- header -->\n---\nname: qa\ntools: Read, Grep, Glob\n---\nbody",
				want:    []string{"Read", "Grep", "Glob"},
				wantOK:  true,
			},
			{
				name:    "yaml list",
				content: "---\ntools:\n  - Read\n  - Bash\n---\n",
				want:    []string{"Read", "Bash"},
				wantOK:  true,
			},
			{
				name:    "no frontmatter",
				content: "# Just markdown",
				want:    nil,
				wantOK:  false,
			},
			{
				name:    "unclosed frontmatter",
				content: "---\ntools: Read\n",
				want:    nil,
				wantOK:  false,
			},
			{
				name:    "invalid yaml frontmatter",
				content: "---\n: : : [\n---\n",
				want:    nil,
				wantOK:  false,
			},
		}
		for _, tc := range cases {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				got, ok := ParseAgentFrontmatterTools(tc.content)
				assert.Equal(t, tc.wantOK, ok)
				assert.Equal(t, tc.want, got)
			})
		}
	})

	t.Run("parse_tool_field_direct_types", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"Read", "Grep"}, parseToolField([]string{" Read ", "", "Grep"}))
		assert.Equal(t, []string{"Bash"}, parseToolField([]any{"Bash", 123, " "}))
		assert.Nil(t, parseToolField(12345))
	})

	t.Run("is_subagent_read_only_with_agent_files_and_names", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		agentsDir := filepath.Join(root, ".claude", "agents")
		require.NoError(t, fileutil.MkdirAll(agentsDir, 0o755))

		require.NoError(t, fileutil.WriteFile(filepath.Join(agentsDir, "disallowed-ro.md"), []byte("---\ndisallowedTools: Edit, Write\n---\n"), 0o644))
		require.NoError(t, fileutil.WriteFile(filepath.Join(agentsDir, "mutating.md"), []byte("---\ntools: Read, Edit\n---\n"), 0o644))

		assert.False(t, IsSubagentReadOnly(root, "   "))
		assert.True(t, IsSubagentReadOnly(root, "disallowed-ro"))
		assert.False(t, IsSubagentReadOnly(root, "mutating"))
		assert.True(t, IsSubagentReadOnly(root, "security-auditor"))
		assert.True(t, IsSubagentReadOnly(root, "code_reviewer"))
		assert.False(t, IsSubagentReadOnly(root, "../escape"))
		assert.False(t, IsSubagentReadOnly(root, "go-craftsman"))
	})
}

func TestBuilderHelpersAndCapStageAndObserverAndWorkClass(t *testing.T) {
	t.Parallel()

	t.Run("builder_format_helpers", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, formatMissionObj(map[string]any{}))
		assert.Equal(t, "**MIS-1**: Fallback Title\n", formatMissionObj(map[string]any{
			objects.FieldKeyID:    "MIS-1",
			objects.FieldKeyTitle: "Fallback Title",
		}))
		assert.Empty(t, formatListObj(map[string]any{}))
		assert.Equal(t, "- **OBJ-1**: Item\n", formatListObj(map[string]any{
			objects.FieldKeyID:    "OBJ-1",
			objects.FieldKeyTitle: "Item",
		}))
	})

	t.Run("cap_stage_coverage_and_unknown_fallback", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, CapStageTemplateCoverage())
		body := fallbackCapStageBody("cap_stage_custom_unknown")
		assert.Contains(t, body, "STAGE: cap_stage_custom_unknown")
	})

	t.Run("observer_host_and_error_paths", func(t *testing.T) {
		t.Parallel()
		goRoot := t.TempDir()
		require.NoError(t, fileutil.WriteFile(filepath.Join(goRoot, "go.mod"), []byte("module example.com/test\n"), 0o644))
		nonGoRoot := t.TempDir()

		secGo := ObserverToolAccessSectionForHost(HostClaudeCode, goRoot)
		assert.Contains(t, secGo, "observer_search")
		secNonGo := ObserverToolAccessSectionForHost(HostClaudeCode, nonGoRoot)
		assert.Contains(t, secNonGo, "native search and file-read tools")
		secDefault := ObserverToolAccessSectionForHost(HostGeneric, goRoot)
		assert.Contains(t, secDefault, "read_code")

		_, err := ExtractObserverContext(context.Background(), filepath.Join(t.TempDir(), "does-not-exist"))
		assert.Error(t, err)

		// Empty projectRoot returns tool access section only.
		assert.Equal(t, ObserverToolAccessSection(), RelevantObserverSection(context.Background(), "", "title", "extra"))
	})

	t.Run("parse_work_class", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			raw  string
			want WorkClass
		}{
			{"coding", WorkClassCoding},
			{"code", WorkClassCoding},
			{"docs_eval", WorkClassDocsEval},
			{"writer", WorkClassDocsEval},
			{"read_only", WorkClassReadOnly},
			{"qa_audit", WorkClassReadOnly},
			{"process_admin", WorkClassProcessAdmin},
			{"tpm", WorkClassProcessAdmin},
			{"planning", WorkClassPlanning},
			{"architecture", WorkClassPlanning},
			{"unknown", ""},
			{"", ""},
		}
		for _, tc := range cases {
			assert.Equal(t, tc.want, ParseWorkClass(tc.raw), "raw=%q", tc.raw)
		}
	})

	t.Run("envelope_error_and_nil_guards", func(t *testing.T) {
		t.Parallel()
		_, err := FormatHTMLCommentLine(Envelope{Schema: "bad-->schema"})
		assert.Error(t, err)
		_, err = FormatHTMLCommentLine(Envelope{AttentionMode: "<!--bad"})
		assert.Error(t, err)

		var nilEnv *Envelope
		assert.False(t, nilEnv.IgnoreAsOperationalDirective())
		assert.False(t, nilEnv.InterruptPlumbingDryRun())

		e1 := &Envelope{AttentionMode: AttentionTestNonDirective}
		assert.True(t, e1.IgnoreAsOperationalDirective())
		assert.False(t, e1.InterruptPlumbingDryRun())

		e2 := &Envelope{AttentionMode: AttentionInterruptPlumbing}
		assert.True(t, e2.InterruptPlumbingDryRun())
		assert.False(t, e2.IgnoreAsOperationalDirective())
	})

	t.Run("context_scope_validation_and_hash", func(t *testing.T) {
		t.Parallel()
		assert.NoError(t, ValidateContextScope("narrow"))
		assert.Error(t, ValidateContextScope("invalid_scope"))
		assert.Empty(t, ExtractContextHash("no hash marker here"))
	})
}
