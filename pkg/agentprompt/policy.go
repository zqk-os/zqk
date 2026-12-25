package agentprompt

import (
	"context"
	"fmt"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
)

// PolicyEnforcement represents the compiled policy constraints for an agent.
type PolicyEnforcement struct {
	ActivePolicies  []map[string]any
	CatalogFallback bool
	OmittedCount    int
}

const maxFallbackPolicies = 10

func preparePolicyContext(ctx context.Context, sp storage.ObjectStorageProvider) (context.Context, bool) {
	if sp == nil {
		return ctx, false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return ctx, true
}

// LoadActivePolicies fetches all active policy objects from the Knowledge Kernel.
// Prefer LoadBoundPolicies for task prompts — the full catalog must not be inlined.
func LoadActivePolicies(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext) (*PolicyEnforcement, error) {
	var ok bool
	if ctx, ok = preparePolicyContext(ctx, sp); !ok {
		return &PolicyEnforcement{}, nil
	}
	storageCtx := &pkgctx.StorageContext{}
	filter := storage.ListFilter{
		Kind: objects.KindPolicy,
		Filters: map[string]any{
			objects.FieldKeyStatus: objects.ObjectStatusActive,
		},
		Limit: 0,
	}

	result, err := sp.List(ctx, secCtx, storageCtx, filter)
	if err != nil {
		return nil, err
	}

	return &PolicyEnforcement{
		ActivePolicies: result.Objects,
	}, nil
}

// LoadBoundPolicies loads standing + persona-bound policies by ID (not the whole catalog).
func LoadBoundPolicies(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, personaID string) (*PolicyEnforcement, error) {
	var ok bool
	if ctx, ok = preparePolicyContext(ctx, sp); !ok {
		return &PolicyEnforcement{}, nil
	}
	var ids []string
	if pid := strings.TrimSpace(personaID); pid != "" && strings.HasPrefix(strings.ToUpper(pid), "PER-") {
		if persona, err := sp.Read(ctx, secCtx, pid); err == nil && persona != nil {
			ids = uniqueIDs(ids, objects.CollectPersonaInteractionPolicyRefs(persona))
		}
	}
	// Check candidate IDs from legacy standing refs if they exist in storage
	for _, standingID := range StandingPolicyRefs() {
		if obj, err := sp.Read(ctx, secCtx, standingID); err == nil && obj != nil {
			ids = uniqueIDs(ids, []string{standingID})
		}
	}

	var policies []map[string]any
	for _, id := range ids {
		obj, err := sp.Read(ctx, secCtx, id)
		if err != nil || obj == nil {
			continue
		}
		policies = append(policies, obj)
	}

	// If no bound policies were found by ID, dynamically discover active policies from the kernel.
	catalogFallback := false
	if len(policies) == 0 {
		if activeEnf, err := LoadActivePolicies(ctx, sp, secCtx); err == nil && activeEnf != nil {
			policies = activeEnf.ActivePolicies
			catalogFallback = true
		}
	}

	return &PolicyEnforcement{
		ActivePolicies:  policies,
		CatalogFallback: catalogFallback,
	}, nil
}

// FilterForWorkClass scopes policies to the task's work class (Issues #2757, #2718).
//   - For read-only / audit, document, and planning tasks: coding, PR, branch-mutation,
//     commit, TDD, and TPM-only orchestration policies are excluded.
//   - For coding tasks: TPM-only orchestration policies (groom-ahead, three-plan runway,
//     trace pipeline) are excluded.
//   - For catalog-fallback lists (when the persona has no explicit interaction_policy_refs),
//     output is capped to maxFallbackPolicies with OmittedCount recorded so prompts never
//     dump dozens of unrelated project policies.
func (p *PolicyEnforcement) FilterForWorkClass(workClass WorkClass) *PolicyEnforcement {
	if p == nil {
		return p
	}
	filtered := make([]map[string]any, 0, len(p.ActivePolicies))
	for _, pol := range p.ActivePolicies {
		switch {
		case workClass.IsReadOnly() || workClass.IsDocsEval() || workClass.IsPlanning():
			if isCodingMutationPolicy(pol) || isTPMOnlyPolicy(pol) {
				continue
			}
		case workClass.IsCode():
			if isTPMOnlyPolicy(pol) {
				continue
			}
		}
		filtered = append(filtered, pol)
	}
	omitted := p.OmittedCount
	if p.CatalogFallback && len(filtered) > maxFallbackPolicies {
		omitted += len(filtered) - maxFallbackPolicies
		filtered = filtered[:maxFallbackPolicies]
	}
	return &PolicyEnforcement{
		ActivePolicies:  filtered,
		CatalogFallback: p.CatalogFallback,
		OmittedCount:    omitted,
	}
}

func isTPMOnlyPolicy(policy map[string]any) bool {
	if policy == nil {
		return false
	}
	id := strings.ToUpper(strings.TrimSpace(objects.GetString(policy, objects.FieldKeyID)))
	for _, marker := range []string{
		"POL-AGENT-TPM-",
		"POL-AGENT-THREE-PLAN-RUNWAY",
		"POL-AGENT-ORCH-HOURGLASS",
	} {
		if strings.Contains(id, marker) {
			return true
		}
	}
	title := strings.ToLower(strings.TrimSpace(objects.GetString(policy, objects.FieldKeyTitle)))
	for _, kw := range []string{
		"groom-ahead",
		"groom ahead",
		"three-plan runway",
		"three plan runway",
		"trace pipeline",
		"tpm process-admin",
		"tpm process admin",
	} {
		if strings.Contains(title, kw) {
			return true
		}
	}
	return false
}

func isCodingMutationPolicy(policy map[string]any) bool {
	if policy == nil {
		return false
	}
	id := strings.ToUpper(strings.TrimSpace(objects.GetString(policy, objects.FieldKeyID)))
	if id == StandingPolicyTDD || id == StandingPolicyFlywheel || id == StandingPolicyCASCommit {
		return true
	}
	for _, prefix := range []string{"POL-CODE-", "POL-GIT-", "POL-PR-", "POL-BRANCH-"} {
		if strings.HasPrefix(id, prefix) {
			return true
		}
	}

	cat := strings.ToLower(strings.TrimSpace(objects.GetString(policy, objects.FieldKeyCategory)))
	switch cat {
	case "coding", "testing", "tdd", "git", "branching", "code_quality", "development":
		return true
	}

	title := strings.ToLower(strings.TrimSpace(objects.GetString(policy, objects.FieldKeyTitle)))
	for _, kw := range []string{
		"pull request",
		"plan-scoped branch",
		"integration branch",
		"branching",
		"test-driven development",
		"tdd",
		"cas commit",
		"commit process cas",
		"code mutation",
		"source edit",
		"flywheel",
		"anti-idleness",
		"auto-merge",
		"merge policy",
	} {
		if strings.Contains(title, kw) {
			return true
		}
	}
	return false
}

// GeneratePromptSection lists bound policies as ID+title refs. Bodies stay in the kernel.
func (p *PolicyEnforcement) GeneratePromptSection() string {
	return p.GeneratePromptSectionRefs()
}

// GeneratePromptSectionRefs is the default policy section: links, not copied bodies.
func (p *PolicyEnforcement) GeneratePromptSectionRefs() string {
	if p == nil || len(p.ActivePolicies) == 0 {
		return paths.RewriteCanonicalCLIInvocations("## Policy Compliance\nBound by the active policy catalog (`zqk object list policy --filter status=active`).\n")
	}

	var sb strings.Builder
	sb.WriteString("## Policy Compliance\n")
	sb.WriteString("You are bound by these policies:\n\n")

	for _, policy := range p.ActivePolicies {
		title, _ := policy[objects.FieldKeyTitle].(string)
		id, _ := policy[objects.FieldKeyID].(string)
		if title == "" {
			title = "Unnamed Policy"
		}
		fmt.Fprintf(&sb, "- `%s` — %s\n", id, title)
	}
	if p.OmittedCount > 0 {
		sb.WriteString(paths.RewriteCanonicalCLIInvocations(fmt.Sprintf(
			"- _... and %d additional active project policy/policies omitted for scope (`zqk object list policy --filter status=active`)._\n",
			p.OmittedCount,
		)))
	}
	sb.WriteString("\n")
	return sb.String()
}

// GeneratePromptSectionBodies inlines policy descriptions. Do not persist this on agent_task.
func (p *PolicyEnforcement) GeneratePromptSectionBodies() string {
	if p == nil || len(p.ActivePolicies) == 0 {
		return "## Policy Compliance\nNo active policies found.\n"
	}

	var sb strings.Builder
	sb.WriteString("## Policy Compliance\n")
	sb.WriteString("You are bound by the following active project policies. You MUST adhere to these constraints during execution:\n\n")

	for _, policy := range p.ActivePolicies {
		title, _ := policy[objects.FieldKeyTitle].(string)
		desc, _ := policy[objects.FieldKeyDescription].(string)
		id, _ := policy[objects.FieldKeyID].(string)

		if title == "" {
			title = "Unnamed Policy"
		}

		fmt.Fprintf(&sb, "### %s (%s)\n", title, id)
		if desc != "" {
			fmt.Fprintf(&sb, "%s\n\n", desc)
		}
	}

	return sb.String()
}

func mergePolicyEnforcements(primary, extra *PolicyEnforcement) *PolicyEnforcement {
	seen := make(map[string]struct{})
	var merged []map[string]any
	addAll := func(src *PolicyEnforcement) {
		if src == nil {
			return
		}
		for _, pol := range src.ActivePolicies {
			if pol == nil {
				continue
			}
			id := strings.TrimSpace(objects.GetString(pol, objects.FieldKeyID))
			if id != "" {
				if _, ok := seen[id]; ok {
					continue
				}
				seen[id] = struct{}{}
			}
			merged = append(merged, pol)
		}
	}
	addAll(primary)
	addAll(extra)
	return &PolicyEnforcement{ActivePolicies: merged}
}

func collectPolicyIDs(p *PolicyEnforcement) []string {
	if p == nil || len(p.ActivePolicies) == 0 {
		return nil
	}
	ids := make([]string, 0, len(p.ActivePolicies))
	for _, pol := range p.ActivePolicies {
		if id := strings.TrimSpace(objects.GetString(pol, objects.FieldKeyID)); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}
