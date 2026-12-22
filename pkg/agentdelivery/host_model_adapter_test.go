package agentdelivery_test

import (
	"context"
	"testing"

	"github.com/zqk-os/zqk/pkg/agentdelivery"
	"github.com/zqk-os/zqk/pkg/agentdelivery/adapter"
	"github.com/zqk-os/zqk/pkg/router"
)

func TestHostModelAdapterRegistry_BuiltInMappings(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		host     string
		tier     router.ModelTier
		expected string
	}{
		// claude_code
		{"claude_code_fast", "claude_code", router.TierFast, "haiku"},
		{"claude_code_standard", "claude_code", router.TierStandard, "sonnet"},
		{"claude_code_heavy", "claude_code", router.TierHeavy, "opus"},
		{"claude_code_inherit", "claude_code", router.TierInherit, "inherit"},
		{"claude_code_local", "claude_code", router.TierLocal, "inherit"},
		{"claude_code_alias_hyphen", "claude-code", router.TierHeavy, "opus"},
		{"claude_code_alias_short", "claude", router.TierFast, "haiku"},

		// antigravity
		{"antigravity_fast", "antigravity", router.TierFast, "flash"},
		{"antigravity_standard", "antigravity", router.TierStandard, "inherit"},
		{"antigravity_heavy", "antigravity", router.TierHeavy, "pro"},
		{"antigravity_inherit", "antigravity", router.TierInherit, "inherit"},
		{"antigravity_local", "antigravity", router.TierLocal, "inherit"},
		{"antigravity_alias_agent", "agent", router.TierHeavy, "pro"},

		// cursor & grok_build
		{"cursor_fast", "cursor", router.TierFast, "inherit"},
		{"grok_fast", "grok", router.TierFast, "inherit"},
		{"grok_build_hyphen_standard", "grok-build", router.TierStandard, "inherit"},
		{"grok_build_heavy", "grok_build", router.TierHeavy, "inherit"},

		// generic & unknown hosts
		{"generic_fast", "generic", router.TierFast, "inherit"},
		{"generic_standard", "generic", router.TierStandard, "inherit"},
		{"generic_heavy", "generic", router.TierHeavy, "inherit"},
		{"empty_host_defaults_inherit", "", router.TierHeavy, "inherit"},
		{"unknown_host_defaults_inherit", "custom_unknown_ide", router.TierFast, "inherit"},
		{"unknown_tier_defaults_inherit", "claude_code", router.ModelTier("nonexistent"), "inherit"},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := agentdelivery.ResolveHostModelAlias(tc.host, tc.tier)
			if got != tc.expected {
				t.Errorf("ResolveHostModelAlias(%q, %q) = %q, expected %q", tc.host, tc.tier, got, tc.expected)
			}
		})
	}
}

func TestHostModelAdapterRegistry_CustomRegistration(t *testing.T) {
	t.Parallel()

	reg := agentdelivery.NewHostModelAdapterRegistry()
	reg.Register(agentdelivery.NewStaticHostModelAdapter("local_ollama", map[router.ModelTier]string{
		router.TierFast:     "qwen2.5-coder:7b",
		router.TierStandard: "qwen2.5-coder:14b",
		router.TierHeavy:    "qwen2.5-coder:32b",
	}, "qwen2.5-coder:14b"))

	if got := reg.Resolve("local_ollama", router.TierFast); got != "qwen2.5-coder:7b" {
		t.Fatalf("expected qwen2.5-coder:7b, got %q", got)
	}
	if got := reg.Resolve("local_ollama", router.TierHeavy); got != "qwen2.5-coder:32b" {
		t.Fatalf("expected qwen2.5-coder:32b, got %q", got)
	}
	if got := reg.Resolve("local_ollama", router.TierInherit); got != "qwen2.5-coder:14b" {
		t.Fatalf("expected fallback qwen2.5-coder:14b, got %q", got)
	}
}

func TestNormalizeHostVendor_CursorAndGrokBuild(t *testing.T) {
	t.Parallel()

	cases := []struct {
		raw  string
		want string
	}{
		{"cursor", "cursor"},
		{" CURSOR ", "cursor"},
		{"grok", "grok_build"},
		{"GROK", "grok_build"},
		{"grok-build", "grok_build"},
		{"  Grok-Build  ", "grok_build"},
		{"grok_build", "grok_build"},
	}
	for _, tc := range cases {
		if got := agentdelivery.NormalizeHostVendor(tc.raw); got != tc.want {
			t.Errorf("NormalizeHostVendor(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	reg := agentdelivery.NewHostModelAdapterRegistry()
	reg.Register(agentdelivery.NewStaticHostModelAdapter("cursor", map[router.ModelTier]string{
		router.TierHeavy: "cursor-heavy",
	}, "inherit"))
	reg.Register(agentdelivery.NewStaticHostModelAdapter("grok-build", map[router.ModelTier]string{
		router.TierFast:  "grok-fast",
		router.TierHeavy: "grok-heavy",
	}, "inherit"))

	if got := reg.Resolve("cursor", router.TierHeavy); got != "cursor-heavy" {
		t.Fatalf("Resolve(cursor, heavy) = %q, want cursor-heavy", got)
	}
	for _, alias := range []string{"grok", "grok-build", "grok_build", " GROK-BUILD "} {
		if got := reg.Resolve(alias, router.TierFast); got != "grok-fast" {
			t.Fatalf("Resolve(%q, fast) = %q, want grok-fast", alias, got)
		}
		if got := reg.Resolve(alias, router.TierHeavy); got != "grok-heavy" {
			t.Fatalf("Resolve(%q, heavy) = %q, want grok-heavy", alias, got)
		}
	}
}

func TestSubagentDeliverer_ModelRoutingViaTierAndExplicitOverride(t *testing.T) {
	t.Parallel()

	t.Run("tier_resolved_for_antigravity_invoker", func(t *testing.T) {
		t.Parallel()
		var calledModel string
		agAdapter := adapter.NewAntigravityAdapter(func(ctx context.Context, typeName, role, prompt, model, workspace string) (string, error) {
			calledModel = model
			return "conv-heavy", nil
		})
		deliverer := agentdelivery.NewSubagentDeliverer(agAdapter)

		_, err := deliverer.Deliver(context.Background(), agentdelivery.Prompt{
			Markdown: []byte("# Architecture Review"),
			Tier:     router.TierHeavy,
		})
		if err != nil {
			t.Fatalf("unexpected deliver error: %v", err)
		}
		if calledModel != "pro" {
			t.Fatalf("expected antigravity heavy tier -> pro, got %q", calledModel)
		}
	})

	t.Run("tier_resolved_for_explicit_claude_code_host", func(t *testing.T) {
		t.Parallel()
		var captured agentdelivery.SubagentInvocation
		invoker := agentdelivery.SubagentInvokerFunc(func(ctx context.Context, invocation agentdelivery.SubagentInvocation) (agentdelivery.Result, error) {
			captured = invocation
			return agentdelivery.Result{DeliveredTo: "claude_code:ok"}, nil
		})
		deliverer := agentdelivery.NewSubagentDeliverer(invoker)

		_, err := deliverer.Deliver(context.Background(), agentdelivery.Prompt{
			Markdown: []byte("# Implement feature"),
			Host:     "claude_code",
			Tier:     router.TierStandard,
		})
		if err != nil {
			t.Fatalf("unexpected deliver error: %v", err)
		}
		if captured.Model != "sonnet" {
			t.Fatalf("expected claude_code standard tier -> sonnet, got %q", captured.Model)
		}
		if captured.Tier != router.TierStandard {
			t.Fatalf("expected TierStandard, got %q", captured.Tier)
		}
		if captured.Metadata["model_tier"] != "standard" {
			t.Fatalf("expected metadata model_tier=standard, got %v", captured.Metadata["model_tier"])
		}
	})

	t.Run("explicit_model_overrides_tier", func(t *testing.T) {
		t.Parallel()
		var captured agentdelivery.SubagentInvocation
		invoker := agentdelivery.SubagentInvokerFunc(func(ctx context.Context, invocation agentdelivery.SubagentInvocation) (agentdelivery.Result, error) {
			captured = invocation
			return agentdelivery.Result{DeliveredTo: "claude_code:ok"}, nil
		})
		deliverer := agentdelivery.NewSubagentDeliverer(invoker)

		_, err := deliverer.Deliver(context.Background(), agentdelivery.Prompt{
			Markdown: []byte("# Override test"),
			Host:     "claude_code",
			Tier:     router.TierFast,
			Model:    "opus",
		})
		if err != nil {
			t.Fatalf("unexpected deliver error: %v", err)
		}
		if captured.Model != "opus" {
			t.Fatalf("expected explicit model override opus, got %q", captured.Model)
		}
	})
}
