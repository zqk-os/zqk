package acronyms

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mutation"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
)

// KernelAcronymsSchemeID is the canonical ID of the acronym vocabulary scheme.
const KernelAcronymsSchemeID = "VOC-KERNEL-ACRONYMS"

// CLICommandTitlePrefix is the legacy redundant title prefix formerly prepended
// to VOC-KERNEL-CLI glossary_term titles during sync-glossary-from-specs.
const CLICommandTitlePrefix = "CLI Command: "

// CanonicalVocabularySchemeIDs are the four parent VOC schemas agents and CLI
// surfaces must treat as always-valid fail-closed listing and population anchors.
var CanonicalVocabularySchemeIDs = []string{
	"VOC-KERNEL-ARCHITECTURE",
	"VOC-KERNEL-CLI",
	"VOC-KERNEL-PROCESS",
	KernelAcronymsSchemeID,
}

// ListSchemeIDsFromStore returns sorted vocabulary_scheme IDs from storage,
// falling back to CanonicalVocabularySchemeIDs when the store is empty or unavailable.
func ListSchemeIDsFromStore(ctx context.Context, secCtx *pkgctx.SecurityContext, store storage.ObjectStorageProvider) []string {
	collector := strutil.NewUniqueTrimmedCollector(len(CanonicalVocabularySchemeIDs))

	add := func(id string) {
		collector.Add(id)
	}

	for _, id := range CanonicalVocabularySchemeIDs {
		add(id)
	}

	if store == nil {
		out := collector.Values()
		sort.Strings(out)
		return out
	}
	if secCtx == nil {
		secCtx = pkgctx.NewSystemSecurityContext()
	}
	if ctx == nil {
		ctx = context.Background()
	}

	res, err := store.List(ctx, secCtx, nil, storage.ListFilter{Kind: objects.KindVocabularyScheme})
	if err == nil && res != nil {
		for _, obj := range res.Objects {
			id, _ := obj[objects.FieldKeyID].(string)
			add(id)
		}
	}

	out := collector.Values()
	sort.Strings(out)
	return out
}

// CLIGlossaryTitle returns the canonical glossary title for a CLI command name.
// Titles are the command name alone — never a redundant "CLI Command:" prefix.
func CLIGlossaryTitle(commandName string) string {
	return StripCLICommandTitlePrefix(strings.TrimSpace(commandName))
}

// StripCLICommandTitlePrefix removes a leading "CLI Command:" prefix when present.
func StripCLICommandTitlePrefix(title string) string {
	trimmed := strings.TrimSpace(title)
	if strings.HasPrefix(trimmed, CLICommandTitlePrefix) {
		return strings.TrimSpace(strings.TrimPrefix(trimmed, CLICommandTitlePrefix))
	}
	// Tolerate legacy titles without the trailing space after the colon.
	const barePrefix = "CLI Command:"
	if strings.HasPrefix(trimmed, barePrefix) {
		return strings.TrimSpace(strings.TrimPrefix(trimmed, barePrefix))
	}
	return trimmed
}

// StripCLICommandTitlePrefixesInStore rewrites glossary_term titles that still
// carry the redundant CLI Command: prefix. Returns the number of titles updated.
func StripCLICommandTitlePrefixesInStore(ctx context.Context, secCtx *pkgctx.SecurityContext, store storage.ObjectStorageProvider) (int, error) {
	ctx, secCtx, err := prepareAcronymStoreContext(ctx, secCtx, store)
	if err != nil {
		return 0, err
	}

	res, err := store.List(ctx, secCtx, nil, storage.ListFilter{Kind: objects.KindGlossaryTerm, Limit: 0})
	if err != nil {
		return 0, fmt.Errorf("list glossary_term for CLI title strip: %w", err)
	}

	rewritten := 0
	for _, obj := range res.Objects {
		title, _ := obj[objects.FieldKeyTitle].(string)
		stripped := StripCLICommandTitlePrefix(title)
		if stripped == strings.TrimSpace(title) {
			continue
		}
		id, _ := obj[objects.FieldKeyID].(string)
		if strings.TrimSpace(id) == "" {
			continue
		}
		updates := map[string]any{
			objects.FieldKeyTitle: stripped,
		}
		if err := store.Update(ctx, secCtx, id, updates); err != nil {
			return rewritten, fmt.Errorf("strip CLI title prefix on %s: %w", id, err)
		}
		rewritten++
	}
	return rewritten, nil
}

// Acronym represents a typed projection of a glossary_term object
// belonging to the "VOC-KERNEL-ACRONYMS" vocabulary scheme.
type Acronym struct {
	ID          string   `json:"id,omitempty" yaml:"id,omitempty"`
	Code        string   `json:"code" yaml:"code"`
	FullName    string   `json:"full_name" yaml:"full_name"`
	SchemeRef   string   `json:"scheme_ref,omitempty" yaml:"scheme_ref,omitempty"`
	Category    string   `json:"category" yaml:"category"`
	Definition  string   `json:"definition" yaml:"definition"`
	Context     string   `json:"context" yaml:"context"`
	RelatedRefs []string `json:"related_refs,omitempty" yaml:"related_refs,omitempty"`
}

// ToGlossaryTerm converts an Acronym projection into a full spec-compliant glossary_term object map.
func (a Acronym) ToGlossaryTerm() map[string]any {
	scheme := a.SchemeRef
	if scheme == "" {
		scheme = KernelAcronymsSchemeID
	}
	hints, err := json.Marshal(map[string]any{
		"acronym":      a.Code,
		"scheme_ref":   scheme,
		"full_name":    a.FullName,
		"related_refs": a.RelatedRefs,
	})
	if err != nil {
		logging.LogSwallowedError(err)
		hints = []byte("{}")
	}
	now := time.Now().UTC().Format(time.RFC3339)
	return map[string]any{
		objects.FieldKeyID:            fmt.Sprintf("GLS-ACRONYM-%s", a.Code),
		objects.FieldKeyKind:          "glossary_term",
		objects.FieldKeyTitle:         fmt.Sprintf("%s (%s)", a.Code, a.FullName),
		objects.FieldKeyStatus:        "active",
		objects.FieldKeySchemeRef:     scheme,
		"category":                    a.Category,
		"context_scope":               "operational",
		"definition":                  a.Definition,
		"description":                 a.Definition,
		"agent_prompts":               fmt.Sprintf("Expanded meaning: %s. Use for progressive disclosure.", a.FullName),
		"machine_hints":               string(hints),
		objects.FieldKeyNamespaceID:   "zqk:kernel",
		objects.FieldKeySchemaVersion: "2.0.0",
		objects.FieldKeySourceType:    "internal",
		objects.FieldKeyCreatedAt:     now,
		objects.FieldKeyUpdatedAt:     now,
	}
}

// FromGlossaryTerm creates an Acronym projection from a glossary_term object map.
// All vocabulary schemes are supported so list/filter can group and disambiguate
// homonyms (e.g. CEF) across VOC-* schemas.
func FromGlossaryTerm(obj map[string]any) (Acronym, bool) {
	if obj == nil || obj[objects.FieldKeyKind] != "glossary_term" {
		return Acronym{}, false
	}
	scheme, _ := obj[objects.FieldKeySchemeRef].(string)
	id, _ := obj[objects.FieldKeyID].(string)
	cat, _ := obj["category"].(string)

	code, _ := obj["acronym"].(string)
	fullName, _ := obj["full_name"].(string)
	def, _ := obj["definition"].(string)
	ctxScope, _ := obj["context_scope"].(string)
	var relatedRefs []string
	var hintScheme string

	if hintsStr := objects.GetString(obj, "machine_hints"); hintsStr != "" {
		var hints map[string]any
		if err := json.Unmarshal([]byte(hintsStr), &hints); err == nil {
			if refs, ok := hints["related_refs"].([]any); ok {
				for _, r := range refs {
					if s, ok := r.(string); ok {
						relatedRefs = append(relatedRefs, s)
					}
				}
			}
			if fn := objects.GetString(hints, "full_name"); fn != "" {
				fullName = fn
			}
			if c := objects.GetString(hints, "acronym"); c != "" {
				code = c
			}
			if code == "" {
				if cmdName := objects.GetString(hints, "command_name"); cmdName != "" {
					code = cmdName
				}
			}
			if sr := objects.GetString(hints, "scheme_ref"); sr != "" {
				hintScheme = sr
			}
		}
	}

	if code == "" && strings.HasPrefix(id, "GLS-ACRONYM-") {
		code = strings.TrimPrefix(id, "GLS-ACRONYM-")
	}
	if fullName == "" {
		title, _ := obj[objects.FieldKeyTitle].(string)
		if idx := strings.Index(title, "("); idx != -1 {
			end := strings.Index(title, ")")
			if end > idx {
				fullName = strings.TrimSpace(title[idx+1 : end])
			}
		}
		if fullName == "" {
			fullName = title
		}
	}
	if code == "" {
		title, _ := obj[objects.FieldKeyTitle].(string)
		// Strip common vocabulary prefixes before deriving a short code.
		for _, prefix := range []string{"CLI Command:", "Object kind:", "Process:"} {
			if strings.HasPrefix(title, prefix) {
				title = strings.TrimSpace(strings.TrimPrefix(title, prefix))
				break
			}
		}
		if idx := strings.Index(title, " "); idx != -1 {
			code = title[:idx]
		} else {
			code = title
		}
	}
	if code == "" {
		return Acronym{}, false
	}

	if scheme == "" {
		scheme = hintScheme
	}
	if scheme == "" && strings.HasPrefix(id, "GLS-ACRONYM-") {
		scheme = KernelAcronymsSchemeID
	}
	if scheme == "" {
		scheme = KernelAcronymsSchemeID
	}

	return Acronym{
		ID:          id,
		Code:        strings.ToUpper(strings.TrimSpace(code)),
		FullName:    fullName,
		SchemeRef:   scheme,
		Category:    cat,
		Definition:  def,
		Context:     ctxScope,
		RelatedRefs: relatedRefs,
	}, true
}

var (
	registryMu sync.RWMutex
	registry   = make(map[string]Acronym)
	// Registry is kept populated for direct map lookups across tests and tools.
	Registry = registry
)

func init() {
	populateFallbackSeed()
}

func populateFallbackSeed() {
	registryMu.Lock()
	defer registryMu.Unlock()
	for _, a := range CanonicalSeedTerms() {
		registry[a.Code] = a
	}
}

// CanonicalSeedTerms returns the canonical bootstrap acronym definitions.
// These serve as initial seed data and offline fallback when kernel storage is uninitialized.
func CanonicalSeedTerms() []Acronym {
	out := append([]Acronym(nil), canonicalWorkAndOrgSeedTerms()...)
	out = append(out, canonicalQueryAndStorageSeedTerms()...)
	out = append(out, canonicalGovernanceAndQualitySeedTerms()...)
	return out
}

func canonicalWorkAndOrgSeedTerms() []Acronym {
	return []Acronym{
		{
			Code:        "BLI",
			FullName:    "Backlog Item",
			SchemeRef:   KernelAcronymsSchemeID,
			Category:    "work",
			Definition:  "A discrete, tracked work package or deliverable scheduled within a Priority Plan.",
			Context:     "operational",
			RelatedRefs: []string{"PRI", "REQ", "CRIT", "ATK"},
		},
		{
			Code:        "PRI",
			FullName:    "Priority Plan",
			SchemeRef:   KernelAcronymsSchemeID,
			Category:    "work",
			Definition:  "A time-bounded execution plan defining prioritized work packages and delivery horizons.",
			Context:     "operational",
			RelatedRefs: []string{"BLI", "MIL", "PPLAN"},
		},
		{
			Code:        "REQ",
			FullName:    "Requirement",
			SchemeRef:   KernelAcronymsSchemeID,
			Category:    "specification",
			Definition:  "A formal system invariant, capability, or architectural specification. Proven by at least three orthogonal criteria.",
			Context:     "operational",
			RelatedRefs: []string{"CRIT", "BLI", "GOAL"},
		},
		{
			Code:        "CRIT",
			FullName:    "Criterion",
			SchemeRef:   KernelAcronymsSchemeID,
			Category:    "verification",
			Definition:  "An objective, verifiable acceptance condition proving a requirement (Static Floor, Operational Proof, Negative Boundary).",
			Context:     "operational",
			RelatedRefs: []string{"REQ", "TST", "VDS"},
		},
		{
			Code:        "VDS",
			FullName:    "Verification & Verifiable Decomposition Spine",
			SchemeRef:   KernelAcronymsSchemeID,
			Category:    "verification",
			Definition:  "The 5-layer unbroken verification lineage connecting Vision, Goals, Plans, Requirements/Criteria, and Backlog Items to ensure fail-closed execution.",
			Context:     "operational",
			RelatedRefs: []string{"CRIT", "REQ", "BLI"},
		},
		{
			Code:        "TCFG",
			FullName:    "Team Configuration",
			SchemeRef:   KernelAcronymsSchemeID,
			Category:    "organization",
			Definition:  "Approved team composition, agent roster, and operational permissions.",
			Context:     "operational",
			RelatedRefs: []string{"PER", "ACC", "ATK"},
		},
		{
			Code:        "SEATING",
			FullName:    "Agent Seating & Persona Assignment",
			SchemeRef:   KernelAcronymsSchemeID,
			Category:    "organization",
			Definition:  "Binding an agent or operator session to a kernel persona (e.g. PER-COMMUNITY-*) and account (ACC-SYSTEM) for feed correspondence and work claiming. Seeded idempotently during project init or seed-default-agent-seating; pass --agent-id <id> to enable seat correspondence in whats-next.",
			Context:     "operational",
			RelatedRefs: []string{"PER", "ACC", "TCFG"},
		},
	}
}

func canonicalQueryAndStorageSeedTerms() []Acronym {
	return []Acronym{
		{
			Code:        "CVS",
			FullName:    "Convergence Session",
			SchemeRef:   KernelAcronymsSchemeID,
			Category:    "coordination",
			Definition:  "A structured cybernetic feedback session that closes deltas between projected and actual system state.",
			Context:     "operational",
			RelatedRefs: []string{"CAP", "PRI", "BLI"},
		},
		{
			Code:        "ATK",
			FullName:    "Agent Task",
			SchemeRef:   KernelAcronymsSchemeID,
			Category:    "execution",
			Definition:  "A granular, autonomous unit of work assigned to and executed by an agent persona.",
			Context:     "operational",
			RelatedRefs: []string{"BLI", "PER", "TCFG"},
		},
		{
			Code:        "PPLAN",
			FullName:    "Priority Plan Verb",
			SchemeRef:   KernelAcronymsSchemeID,
			Category:    "cli",
			Definition:  "CLI command shortcut group for inspecting active priority plans and current workloads.",
			Context:     "operational",
			RelatedRefs: []string{"PRI", "BLI"},
		},
		{
			Code:        "ZPARQL",
			FullName:    "ZQK Pattern Query Language",
			SchemeRef:   KernelAcronymsSchemeID,
			Category:    "graph",
			Definition:  "Declarative graph pattern matching and query engine for traversing kernel object relationships.",
			Context:     "operational",
			RelatedRefs: []string{"ZQL", "CAS"},
		},
		{
			Code:        "ZQL",
			FullName:    "ZQK Query Language",
			SchemeRef:   KernelAcronymsSchemeID,
			Category:    "query",
			Definition:  "Declarative object query, mutation, and filtering expression language.",
			Context:     "operational",
			RelatedRefs: []string{"ZPARQL", "CAS"},
		},
		{
			Code:        "CAS",
			FullName:    "Content-Addressable Storage",
			SchemeRef:   KernelAcronymsSchemeID,
			Category:    "storage",
			Definition:  "Immutable, cryptographic hash-indexed object storage layer forming the kernel membrane.",
			Context:     "operational",
			RelatedRefs: []string{"WAL", "ZQL"},
		},
		{
			Code:        "WAL",
			FullName:    "Write-Ahead Log",
			SchemeRef:   KernelAcronymsSchemeID,
			Category:    "storage",
			Definition:  "Append-only sequential ledger guaranteeing atomic state mutations and crash recovery.",
			Context:     "operational",
			RelatedRefs: []string{"CAS", "ZQL"},
		},
	}
}

func canonicalGovernanceAndQualitySeedTerms() []Acronym {
	return []Acronym{
		{
			Code:        "CAP",
			FullName:    "Continuous Autonomous Protocol",
			SchemeRef:   KernelAcronymsSchemeID,
			Category:    "governance",
			Definition:  "The self-driving cybernetic feedback loop steering agents without human intervention.",
			Context:     "operational",
			RelatedRefs: []string{"CAP_LOOP_CONTRACT", "CVS", "ATK"},
		},
		{
			Code:        "CAP_LOOP_CONTRACT",
			FullName:    "Continuous Autonomous Protocol Loop Contract",
			SchemeRef:   KernelAcronymsSchemeID,
			Category:    "governance",
			Definition:  "Canonical 8-stage CAP execution contract (planning -> design -> grooming -> orchestrating -> review -> metrics -> self_improvement -> sentinel), stage entry/exit artifacts, Stage 1 Council of Personas strategic planning meeting, 3-plan runway discipline (POL-AGENT-THREE-PLAN-RUNWAY-001, POL-AGENT-TPM-GROOM-AHEAD-001), TPM process-admin vs. peer execution altitude (POL-AGENT-TPM-PROCESS-ADMIN-001), hourglass ack discipline (POL-AGENT-ORCH-HOURGLASS-001), and zero-trust verification gates. See docs/architecture/CAP_LOOP_CONTRACT.md.",
			Context:     "operational",
			RelatedRefs: []string{"CAP", "COUNCIL_OF_PERSONAS", "STRATEGIC_PLANNING", "CVS", "PRI", "BLI", "VDS"},
		},
		{
			Code:        "COUNCIL_OF_PERSONAS",
			FullName:    "Council of Personas Strategic Planning Meeting",
			SchemeRef:   KernelAcronymsSchemeID,
			Category:    "governance",
			Definition:  "Stage 1 (cap_stage_planning) strategic alignment forum convened by the TPM across PER-COMMUNITY-TPM, PER-COMMUNITY-SYSTEM-ARCHITECT, PER-COMMUNITY-SOFTWARE-ENGINEER, PER-COMMUNITY-QA-AUDITOR, and PER-DEFAULT-OPERATOR before minting or prioritizing the 3-plan runway (or when runway depth <= 1) to evaluate current state, surface marketplace viability and user-adoption gaps, and align on target state. See docs/architecture/CAP_LOOP_CONTRACT.md.",
			Context:     "operational",
			RelatedRefs: []string{"CAP_LOOP_CONTRACT", "STRATEGIC_PLANNING", "CAP", "PRI"},
		},
		{
			Code:        "STRATEGIC_PLANNING",
			FullName:    "CAP Stage 1 Strategic Planning",
			SchemeRef:   KernelAcronymsSchemeID,
			Category:    "governance",
			Definition:  "CAP Stage 1 (cap_stage_planning / PROMPT-CAP-STAGE-PLANNING) process combining inbox-aware orientation (`" + paths.CLIInvocation("workflow whats-next --format json --agent-id <seat>") + "`), the Council of Personas Strategic Planning Meeting, and 3-plan runway synthesis (`POL-AGENT-THREE-PLAN-RUNWAY-001`, `POL-AGENT-TPM-GROOM-AHEAD-001`) to keep upcoming priority plans aligned with mission, goals, and marketplace adoption needs.",
			Context:     "operational",
			RelatedRefs: []string{"CAP_LOOP_CONTRACT", "COUNCIL_OF_PERSONAS", "CAP", "PRI"},
		},
		{
			Code:        "CEF",
			FullName:    "Community Evaluation Framework",
			SchemeRef:   KernelAcronymsSchemeID,
			Category:    "evaluation",
			Definition:  "Comprehensive quality scorecard, testing pyramid, and Diamond Scale grading rubric.",
			Context:     "operational",
			RelatedRefs: []string{"VDS", "CRIT"},
		},
		{
			Code:        "TDE",
			FullName:    "Technical Debt Entry",
			SchemeRef:   KernelAcronymsSchemeID,
			Category:    "hygiene",
			Definition:  "An objectified defect, architectural smell, or maintainability liability tracked for resolution.",
			Context:     "operational",
			RelatedRefs: []string{"BLI", "REQ"},
		},
	}
}

func exprToValue(expr mutation.ZQLExpression) any {
	if expr == nil {
		return nil
	}
	switch v := expr.(type) {
	case mutation.LiteralExpr:
		return v.Value
	case *mutation.LiteralExpr:
		return v.Value
	default:
		return nil
	}
}

// LoadFromZQLSeed parses a declarative ZQL seed script and registers glossary_term objects.
func LoadFromZQLSeed(script string) error {
	prog, err := mutation.ParseZQL(script)
	if err != nil {
		return err
	}
	registryMu.Lock()
	defer registryMu.Unlock()

	for _, stmt := range prog.Statements {
		if stmt.NodeType != mutation.StmtUpsert || stmt.Upsert == nil {
			continue
		}
		if stmt.Upsert.Kind != "glossary_term" {
			continue
		}
		objMap := make(map[string]any)
		objMap["kind"] = "glossary_term"
		if val := exprToValue(stmt.Upsert.ID); val != nil {
			objMap["id"] = val
		}
		for k, expr := range stmt.Upsert.Payload.Fields {
			if val := exprToValue(expr); val != nil {
				objMap[k] = val
			}
		}
		if a, ok := FromGlossaryTerm(objMap); ok {
			registry[a.Code] = a
		}
	}
	return nil
}

// ListFromStore dynamically queries live glossary_term objects under the given schemeRef from storage.
// Same-scheme code duplicates are collapsed; use ListAllSensesFromStore or LookupAllInStore to
// retain all polysemous senses within a scheme.
func ListFromStore(ctx context.Context, secCtx *pkgctx.SecurityContext, store storage.ObjectStorageProvider, schemeRef string) ([]Acronym, error) {
	return listFromStore(ctx, secCtx, store, schemeRef, false)
}

// ListAllSensesFromStore queries live glossary_term objects under schemeRef without collapsing
// distinct glossary_term IDs that share a code within the same vocabulary scheme.
func ListAllSensesFromStore(ctx context.Context, secCtx *pkgctx.SecurityContext, store storage.ObjectStorageProvider, schemeRef string) ([]Acronym, error) {
	return listFromStore(ctx, secCtx, store, schemeRef, true)
}

func listFromStore(ctx context.Context, secCtx *pkgctx.SecurityContext, store storage.ObjectStorageProvider, schemeRef string, preserveSameSchemeSenses bool) ([]Acronym, error) {
	if store == nil {
		return ListAll(), nil
	}
	if secCtx == nil {
		secCtx = pkgctx.NewSystemSecurityContext()
	}

	filter := storage.ListFilter{
		Kind: "glossary_term",
	}

	res, err := store.List(ctx, secCtx, nil, filter)
	if err != nil {
		return nil, fmt.Errorf("failed to query glossary terms: %w", err)
	}

	targetScheme, wildcard := resolveAcronymSchemeFilter(schemeRef)

	var items []Acronym
	seen := make(map[string]bool)

	for _, obj := range res.Objects {
		sRef, _ := obj[objects.FieldKeySchemeRef].(string)
		id, _ := obj[objects.FieldKeyID].(string)

		// Filter by scheme unless wildcard requested. Preserve legacy acronym IDs
		// that omit scheme_ref when querying VOC-KERNEL-ACRONYMS.
		if !wildcard {
			if sRef != targetScheme {
				legacyAcronym := targetScheme == KernelAcronymsSchemeID &&
					sRef == "" && strings.HasPrefix(id, "GLS-ACRONYM-")
				if !legacyAcronym {
					continue
				}
			}
		}

		if a, ok := FromGlossaryTerm(obj); ok {
			seenKey := a.SchemeRef + "\x00" + a.Code
			if preserveSameSchemeSenses {
				seenKey = acronymDedupeKey(a)
			}
			if !seen[seenKey] {
				seen[seenKey] = true
				items = append(items, a)
			}
		}
	}

	if len(items) == 0 && (targetScheme == KernelAcronymsSchemeID || wildcard) {
		return ListAll(), nil
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].SchemeRef != items[j].SchemeRef {
			return items[i].SchemeRef < items[j].SchemeRef
		}
		if items[i].Code != items[j].Code {
			return items[i].Code < items[j].Code
		}
		return items[i].ID < items[j].ID
	})

	return items, nil
}

// LookupInStore dynamically looks up an acronym/term in kernel storage.
// When multiple scheme-scoped hits exist, the first deterministic match is returned;
// use LookupAllInStore for CEF-style homonym disambiguation.
func LookupInStore(ctx context.Context, secCtx *pkgctx.SecurityContext, store storage.ObjectStorageProvider, query string, schemeRef string) (Acronym, bool, error) {
	hits, err := LookupAllInStore(ctx, secCtx, store, query, schemeRef)
	if err != nil {
		return Acronym{}, false, err
	}
	if len(hits) == 0 {
		return Acronym{}, false, nil
	}
	return hits[0], true, nil
}

// LookupAllInStore returns every scheme-scoped glossary match for query.
// Pass schemeRef "all" / "*" to search across vocabulary schemes (homonym discovery).
func LookupAllInStore(ctx context.Context, secCtx *pkgctx.SecurityContext, store storage.ObjectStorageProvider, query string, schemeRef string) ([]Acronym, error) {
	upper := strings.ToUpper(strings.TrimSpace(query))
	if upper == "" {
		return nil, nil
	}
	if store == nil {
		if a, found := Lookup(query); found {
			return []Acronym{a}, nil
		}
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if secCtx == nil {
		secCtx = pkgctx.NewSystemSecurityContext()
	}

	targetScheme, wildcard := resolveAcronymSchemeFilter(schemeRef)

	var hits []Acronym
	seen := make(map[string]bool)

	appendHit := func(a Acronym) {
		key := acronymDedupeKey(a)
		if seen[key] {
			return
		}
		seen[key] = true
		hits = append(hits, a)
	}

	// 1. Direct ID lookup for canonical acronym objects
	directID := upper
	if !strings.HasPrefix(directID, "GLS-") {
		directID = fmt.Sprintf("GLS-ACRONYM-%s", upper)
	}
	if obj, err := store.Read(ctx, secCtx, directID); err == nil && obj != nil {
		if a, ok := FromGlossaryTerm(obj); ok {
			if wildcard || a.SchemeRef == targetScheme || a.SchemeRef == "" {
				appendHit(a)
			}
		}
	}

	// 2. Query terms in scheme (or all schemes for homonym disambiguation)
	listScheme := targetScheme
	if wildcard {
		listScheme = "all"
	}
	all, err := ListAllSensesFromStore(ctx, secCtx, store, listScheme)
	if err != nil {
		return hits, err
	}
	for _, a := range all {
		if strings.EqualFold(a.Code, upper) || strings.EqualFold(a.FullName, query) || (a.ID != "" && strings.EqualFold(a.ID, query)) {
			appendHit(a)
		}
	}

	sort.Slice(hits, func(i, j int) bool {
		if hits[i].SchemeRef != hits[j].SchemeRef {
			return hits[i].SchemeRef < hits[j].SchemeRef
		}
		if hits[i].Code != hits[j].Code {
			return hits[i].Code < hits[j].Code
		}
		return hits[i].ID < hits[j].ID
	})
	return hits, nil
}

func acronymDedupeKey(a Acronym) string {
	key := a.SchemeRef + "\x00" + a.Code
	if a.ID != "" {
		key += "\x00" + a.ID
	}
	return key
}

// FindClosestInStore suggests similar terms from live kernel storage.
func FindClosestInStore(ctx context.Context, secCtx *pkgctx.SecurityContext, store storage.ObjectStorageProvider, query string, schemeRef string) ([]string, error) {
	upper := strings.ToUpper(strings.TrimSpace(query))
	if upper == "" {
		return nil, nil
	}
	all, err := ListFromStore(ctx, secCtx, store, schemeRef)
	if err != nil {
		logging.LogSwallowedError(err)
		return FindClosest(query), nil
	}

	var matches []string
	for _, a := range all {
		if strings.HasPrefix(a.Code, upper) || strings.Contains(a.Code, upper) {
			matches = append(matches, a.Code)
		}
	}

	if len(matches) == 0 {
		for _, a := range all {
			if levenshtein(a.Code, upper) <= 2 {
				matches = append(matches, a.Code)
			}
		}
	}

	sort.Strings(matches)
	return matches, nil
}

func cloneAcronym(a Acronym) Acronym {
	if len(a.RelatedRefs) > 0 {
		cloned := make([]string, len(a.RelatedRefs))
		copy(cloned, a.RelatedRefs)
		a.RelatedRefs = cloned
	}
	return a
}

// LoadFromKernel queries live glossary_term objects under VOC-KERNEL-ACRONYMS
// from storage, augmenting the registry dynamically from Knowledge Kernel state.
func LoadFromKernel(ctx context.Context, secCtx *pkgctx.SecurityContext, store storage.ObjectStorageProvider) error {
	items, err := ListFromStore(ctx, secCtx, store, KernelAcronymsSchemeID)
	if err != nil {
		return err
	}

	registryMu.Lock()
	for _, a := range items {
		registry[a.Code] = cloneAcronym(a)
	}
	registryMu.Unlock()
	return nil
}

// Lookup finds an acronym by case-insensitive key from memory/fallback cache.
func Lookup(key string) (Acronym, bool) {
	upper := strings.ToUpper(strings.TrimSpace(key))
	if upper == "" {
		return Acronym{}, false
	}
	registryMu.RLock()
	defer registryMu.RUnlock()
	acronym, found := registry[upper]
	if !found {
		return Acronym{}, false
	}
	return cloneAcronym(acronym), true
}

// ListAll returns all documented acronyms sorted alphabetically by code from memory/fallback cache.
func ListAll() []Acronym {
	registryMu.RLock()
	defer registryMu.RUnlock()
	list := make([]Acronym, 0, len(registry))
	for _, a := range registry {
		list = append(list, cloneAcronym(a))
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].Code < list[j].Code
	})
	return list
}

// FindClosest suggests acronyms that are similar to an unknown query string.
func FindClosest(query string) []string {
	upper := strings.ToUpper(strings.TrimSpace(query))
	if upper == "" {
		return nil
	}
	registryMu.RLock()
	defer registryMu.RUnlock()
	var matches []string

	for code := range registry {
		if strings.HasPrefix(code, upper) || strings.Contains(code, upper) {
			matches = append(matches, code)
		}
	}

	if len(matches) == 0 {
		for code := range registry {
			if levenshtein(code, upper) <= 2 {
				matches = append(matches, code)
			}
		}
	}

	sort.Strings(matches)
	return matches
}

func levenshtein(a, b string) int {
	return strutil.LevenshteinDistance(a, b)
}

const acronymTableRuleWidth = 100

var (
	acronymTableHeaders = []string{"CODE", "FULL NAME", "CATEGORY", "DEFINITION"}
	acronymTableWidths  = []int{8, 32, 16}
)

// FormatTable formats a slice of acronyms into a clean ASCII table.
func FormatTable(items []Acronym) string {
	rows := make([][]string, len(items))
	for i, item := range items {
		rows[i] = []string{item.Code, item.FullName, item.Category, item.Definition}
	}
	return strutil.Table{
		Headers:         acronymTableHeaders,
		HeaderRule:      "-",
		HeaderRuleWidth: acronymTableRuleWidth,
		Rows:            rows,
		Separator:       strutil.NarrowColumnSeparator,
		Widths:          acronymTableWidths,
	}.String()
}

// FormatTableGroupedByScheme renders terms under vocabulary-scheme section headers
// so homonyms (e.g. CEF) remain disambiguated by schema.
func FormatTableGroupedByScheme(items []Acronym) string {
	if len(items) == 0 {
		return FormatTable(items)
	}

	grouped := make(map[string][]Acronym)
	var schemeOrder []string
	for _, item := range items {
		scheme := item.SchemeRef
		if scheme == "" {
			scheme = KernelAcronymsSchemeID
		}
		if _, ok := grouped[scheme]; !ok {
			schemeOrder = append(schemeOrder, scheme)
		}
		grouped[scheme] = append(grouped[scheme], item)
	}
	sort.Strings(schemeOrder)

	var b strings.Builder
	for i, scheme := range schemeOrder {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "## %s\n", scheme)
		b.WriteString(FormatTable(grouped[scheme]))
	}
	return b.String()
}

// SyncToKernel synchronizes all registered acronyms into the storage provider
// as glossary_term objects linked to VOC-KERNEL-ACRONYMS.
func SyncToKernel(ctx context.Context, secCtx *pkgctx.SecurityContext, store storage.ObjectStorageProvider) (int, error) {
	ctx, secCtx, err := prepareAcronymStoreContext(ctx, secCtx, store)
	if err != nil {
		return 0, err
	}

	// Ensure the parent vocabulary_scheme exists
	schemeObj := map[string]any{
		objects.FieldKeyID:            KernelAcronymsSchemeID,
		objects.FieldKeyKind:          "vocabulary_scheme",
		objects.FieldKeyTitle:         "Kernel Acronym & Jargon Taxonomy",
		objects.FieldKeyStatus:        "active",
		"context_scope":               "operational",
		"purpose":                     "mixed",
		"summary":                     "Core system acronyms across architecture, process, and data planes.",
		"machine_hints":               `{"glossary_type":"acronyms","cli_command":"zqk explain"}`,
		objects.FieldKeyNamespaceID:   "zqk:kernel",
		objects.FieldKeySchemaVersion: "2.0.0",
		objects.FieldKeySourceType:    "internal",
	}
	if err := store.Create(ctx, secCtx, schemeObj); err != nil {
		delete(schemeObj, objects.FieldKeyCreatedAt)
		delete(schemeObj, objects.FieldKeyUpdatedAt)
		if updateErr := store.Update(ctx, secCtx, KernelAcronymsSchemeID, schemeObj); updateErr != nil {
			logging.LogSwallowedError(updateErr)
		}
	}

	synced := 0
	for _, item := range CanonicalSeedTerms() {
		objMap := item.ToGlossaryTerm()
		glossaryID := objMap[objects.FieldKeyID].(string)

		if err := store.Create(ctx, secCtx, objMap); err != nil {
			delete(objMap, objects.FieldKeyCreatedAt)
			delete(objMap, objects.FieldKeyUpdatedAt)
			if updateErr := store.Update(ctx, secCtx, glossaryID, objMap); updateErr != nil {
				return synced, fmt.Errorf("failed to create (%v) or update (%v) glossary term %s", err, updateErr, glossaryID)
			}
		}
		synced++
	}
	return synced, nil
}

func resolveAcronymSchemeFilter(schemeRef string) (targetScheme string, wildcard bool) {
	targetScheme = schemeRef
	if targetScheme == "" {
		targetScheme = KernelAcronymsSchemeID
	}
	wildcard = targetScheme == "*" || strings.EqualFold(targetScheme, "all")
	return targetScheme, wildcard
}

func prepareAcronymStoreContext(ctx context.Context, secCtx *pkgctx.SecurityContext, store storage.ObjectStorageProvider) (context.Context, *pkgctx.SecurityContext, error) {
	if store == nil {
		return ctx, secCtx, fmt.Errorf("storage provider is nil")
	}
	ctx = concurrency.ContextOrBackground(ctx)
	if err := ctx.Err(); err != nil {
		return ctx, secCtx, err
	}
	if secCtx == nil {
		secCtx = pkgctx.NewSystemSecurityContext()
	}
	return ctx, secCtx, nil
}
