package system

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/appledouble"
	"github.com/zqk-os/zqk/pkg/bootstrap"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	defaultPoliciesRelDir   = "scripts/default_policies"
	seedPackIndexFlushLimit = 30 * time.Second
)

// SeedDefaultPolicyPack creates curated default policy objects after greenfield init
// (core-backlog / core-backlog).
// Sources YAML from scripts/default_policies (project or source repo), falling back to
// an embedded minimal pack when the directory is absent.
// Idempotent: skips when a policy with the same stable title already exists.
func SeedDefaultPolicyPack(projectRoot string, logger logging.Logger) (created int, err error) {
	ctx := pkgctx.NewSystemContext()
	sp, secCtx, err := initSeedingStorage(ctx, projectRoot, "default policy pack")
	if err != nil {
		return 0, err
	}
	defer func() { wave9ShutdownBestEffort(ctx, sp, logger, "seed_default_policy_pack") }()

	releaseSkipWait := storage.AcquireSkipIndexUpdateWait()
	defer releaseSkipWait()

	created, err = seedDefaultPolicyPackWithStorage(ctx, projectRoot, sp, secCtx, logger)
	if created > 0 {
		if flushErr := caspkg.GetListingIndexWriteQueueForProjectRoot(projectRoot).FlushKindContext(ctx, objects.KindPolicy, seedPackIndexFlushLimit); flushErr != nil {
			return created, errfmt.Newf("flush policy listing index after seeding default policy pack").Wrap(flushErr)
		}
		storage.FlushPendingAuditEvents(ctx, projectRoot, sp, secCtx)
	}
	return created, err
}

func seedDefaultPolicyPackWithStorage(
	ctx context.Context,
	projectRoot string,
	sp storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	logger logging.Logger,
) (created int, err error) {
	bulkCtx := storage.WithDeferAuditEvents(storage.WithBulkCreateDeferFlushAll(ctx))

	existingTitles, lerr := listExistingPolicyTitles(ctx, sp, secCtx)
	if lerr != nil {
		logging.Fluent(logger).Warn("Could not list existing policies before seeding; will attempt creates").
			WithError(lerr).
			Log()
		existingTitles = map[string]bool{}
	}

	templates, terr := loadDefaultPolicyTemplates(projectRoot)
	if terr != nil {
		return 0, terr
	}
	if len(templates) == 0 {
		return 0, errfmt.Errorf("no default policy templates found under %s", defaultPoliciesRelDir)
	}

	now := time.Now().UTC().Format(time.RFC3339)
	for _, tmpl := range templates {
		title, _ := tmpl[objects.FieldKeyTitle].(string)
		if title == emptyValue {
			continue
		}
		if existingTitles[strings.ToLower(title)] {
			continue
		}
		if storage.DraftPlaneHasTitle(projectRoot, objects.KindPolicy, title) {
			continue
		}
		obj := map[string]any{}
		for k, v := range tmpl {
			obj[k] = v
		}
		obj[objects.FieldKeyKind] = objects.KindPolicy
		ensureDefaultPolicyDescription(obj)
		if objects.GetString(obj, objects.FieldKeySchemaVersion) == emptyValue {
			obj[objects.FieldKeySchemaVersion] = objects.DefaultSchemaVersion
		}
		if objects.GetString(obj, objects.FieldKeyStatus) == emptyValue {
			obj[objects.FieldKeyStatus] = objects.ObjectStatusActive
		}
		if objects.GetString(obj, objects.FieldKeyID) == emptyValue {
			obj[objects.FieldKeyID] = stableDefaultPolicyID(title)
		}
		if objects.GetString(obj, objects.FieldKeyCreatedAt) == emptyValue {
			obj[objects.FieldKeyCreatedAt] = now
		}
		if objects.GetString(obj, objects.FieldKeyUpdatedAt) == emptyValue {
			obj[objects.FieldKeyUpdatedAt] = now
		}
		if objects.GetString(obj, objects.FieldKeyCreatedBy) == emptyValue {
			obj[objects.FieldKeyCreatedBy] = pkgctx.SystemAccountID
		}
		if objects.GetString(obj, objects.FieldKeyUpdatedBy) == emptyValue {
			obj[objects.FieldKeyUpdatedBy] = pkgctx.SystemAccountID
		}
		if id := objects.GetString(obj, objects.FieldKeyID); id != emptyValue {
			if exists, existsErr := sp.Exists(ctx, secCtx, id); existsErr == nil && exists {
				continue
			}
		}
		if cerr := sp.Create(bulkCtx, secCtx, obj); cerr != nil {
			errLower := strings.ToLower(cerr.Error())
			if strings.Contains(errLower, "already exists") || strings.Contains(errLower, "duplicate") {
				continue
			}
			return created, errfmt.Newf("create default policy %q", title).Wrap(cerr)
		}
		created++
		existingTitles[strings.ToLower(title)] = true
	}
	if logger != nil {
		if created > 0 {
			logging.Fluent(logger).Info("Seeded default policy pack").
				Int("created", created).
				Log()
		} else if len(templates) > 0 {
			logging.Fluent(logger).Info("Default policy pack already satisfied; zero policies created").
				Int("existing", len(existingTitles)).
				Log()
		}
	}
	return created, nil
}

func listExistingPolicyTitles(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext) (map[string]bool, error) {
	out := map[string]bool{}
	res, err := sp.List(ctx, secCtx, pkgctx.GetStorageContext(), storage.ListFilter{Kind: objects.KindPolicy})
	if err != nil {
		return nil, err
	}
	if res == nil {
		return out, nil
	}
	for _, obj := range res.Objects {
		if t := objects.GetString(obj, objects.FieldKeyTitle); t != emptyValue {
			out[strings.ToLower(t)] = true
		}
	}
	return out, nil
}

func loadDefaultPolicyTemplates(projectRoot string) ([]map[string]any, error) {
	candidates := []string{
		filepath.Join(projectRoot, defaultPoliciesRelDir),
	}
	if src := bootstrap.FindSourceProjectRoot(); src != emptyValue && src != projectRoot {
		candidates = append(candidates, filepath.Join(src, defaultPoliciesRelDir))
	}

	var dir string
	for _, c := range candidates {
		if st, err := fileutil.Stat(c); err == nil && st.IsDir() {
			dir = c
			break
		}
	}
	if dir == emptyValue {
		return embeddedDefaultPolicyTemplates(), nil
	}

	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		return nil, errfmt.Newf("read default policies dir").Wrap(err)
	}
	var templates []map[string]any
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if appledouble.SkipNameInReadDir(name) {
			continue
		}
		if !strings.HasSuffix(name, ".yaml") && !strings.HasSuffix(name, ".yml") {
			continue
		}
		data, rerr := fileutil.ReadFile(filepath.Join(dir, name))
		if rerr != nil {
			return nil, errfmt.Newf("read %s", name).Wrap(rerr)
		}
		var obj map[string]any
		if uerr := yaml.Unmarshal(data, &obj); uerr != nil {
			return nil, errfmt.Newf("parse %s", name).Wrap(uerr)
		}
		templates = append(templates, obj)
	}
	if len(templates) == 0 {
		return embeddedDefaultPolicyTemplates(), nil
	}
	return templates, nil
}

func stableDefaultPolicyID(title string) string {
	sum := sha256.Sum256([]byte("default-policy:" + strings.ToLower(strings.TrimSpace(title))))
	return "POL-DEFAULT-" + hex.EncodeToString(sum[:8])
}

// ensureDefaultPolicyDescription guarantees every seeded default policy carries
// a non-empty description (#2711), falling back to the first paragraph of body
// or the title if a template omits description.
func ensureDefaultPolicyDescription(obj map[string]any) {
	if obj == nil || strings.TrimSpace(objects.GetString(obj, objects.FieldKeyDescription)) != emptyValue {
		return
	}
	if body := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyBody)); body != emptyValue {
		firstPara := strings.SplitN(body, "\n\n", 2)[0]
		firstPara = strings.Join(strings.Fields(firstPara), " ")
		if firstPara != emptyValue {
			obj[objects.FieldKeyDescription] = firstPara
			return
		}
	}
	if title := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyTitle)); title != emptyValue {
		obj[objects.FieldKeyDescription] = title
	}
}

// embeddedDefaultPolicyTemplates is a minimal fallback when scripts/default_policies is unavailable.
func embeddedDefaultPolicyTemplates() []map[string]any {
	templates := make([]map[string]any, 0, 20)
	templates = append(templates, embeddedCoreWorkflowPolicyTemplates()...)
	templates = append(templates, embeddedExecutionSafetyPolicyTemplates()...)
	templates = append(templates, embeddedCodeQualityPolicyTemplates()...)
	return templates
}

func embeddedCoreWorkflowPolicyTemplates() []map[string]any {
	return []map[string]any{
		{
			objects.FieldKeyTitle:       "Policy Coverage Required (Meta)",
			objects.FieldKeyDescription: "Meta-policy requiring the project to maintain active policies covering workflow, agent_guidance, documentation, and code_quality/testing categories.",
			objects.FieldKeyStatus:      objects.ObjectStatusActive,
			objects.FieldKeyCategory:    "workflow",
			objects.FieldKeyPolicyType:  "requirement",
			objects.FieldKeyBody: paths.RewriteCanonicalCLIInvocations(`This project must maintain an active policy set covering at least these categories:
workflow, agent_guidance, documentation, and (when code exists) code_quality / testing.

Near-term: A default pack is seeded at init. Do not delete the last policy in a required
category without replacing it.

Check: zqk object list policy and verify category coverage before major delivery.`),
			objects.FieldKeyEffectiveDate: "2026-07-25",
		},
		{
			objects.FieldKeyTitle:       "Operational Philosophy - Object-First, Discoverable, Auditable",
			objects.FieldKeyDescription: "Establishes the object-first operating model where substantive work starts as indexable, discoverable, and auditable kernel objects aligned to mission and goals.",
			objects.FieldKeyStatus:      objects.ObjectStatusActive,
			objects.FieldKeyCategory:    "workflow",
			objects.FieldKeyPolicyType:  "standard",
			objects.FieldKeyBody: `Everything substantive in this system starts from a system object so it can be indexed,
made visible and discoverable, and routinely audited. Work is shaped toward user-defined
mission, vision, and goals.`,
		},
		{
			objects.FieldKeyTitle:       "Multi-Agent Collaboration - Shared Kernel, Shared Constraints",
			objects.FieldKeyDescription: "Requires all agents to share one knowledge kernel, orient via whats-next, read active policies, and track work as kernel objects rather than chat prose.",
			objects.FieldKeyStatus:      objects.ObjectStatusActive,
			objects.FieldKeyCategory:    "agent_guidance",
			objects.FieldKeyPolicyType:  "requirement",
			objects.FieldKeyBody: paths.RewriteCanonicalCLIInvocations(`All agents share one knowledge kernel. Orient with zqk workflow whats-next, read active
policies, and create work as objects — not only chat prose.`),
			objects.FieldKeyEffectiveDate: "2026-07-25",
		},
		{
			objects.FieldKeyTitle:       "CLI or MCP for Object Operations",
			objects.FieldKeyDescription: "Requires all process object creates, updates, listings, and transitions to flow through the zqk CLI or MCP server rather than hand-editing .zqk/process YAML.",
			objects.FieldKeyStatus:      objects.ObjectStatusActive,
			objects.FieldKeyCategory:    "workflow",
			objects.FieldKeyPolicyType:  "standard",
			objects.FieldKeyBody: `Create, update, list, and transition process objects via zqk CLI or MCP.
Do not hand-edit hash YAML under .zqk/process/ as the primary write path.`,
			objects.FieldKeyEffectiveDate: "2026-07-25",
		},
		{
			objects.FieldKeyTitle:       "For New Agents and Users - Start Here (Tutorial)",
			objects.FieldKeyDescription: "Step-by-step onboarding guide introducing new agents and users to the object-first model, mission/goals, policy index, priority plans, and system health.",
			objects.FieldKeyStatus:      objects.ObjectStatusActive,
			objects.FieldKeyCategory:    "documentation",
			objects.FieldKeyPolicyType:  "guideline",
			objects.FieldKeyBody: `Tutorial: read Operational Philosophy policy, then list mission/vision/goals and policies.
Use objects as the indexable source of truth.`,
		},
		{
			objects.FieldKeyTitle:       "Traceable Work - Plans, Backlog, and Relationships",
			objects.FieldKeyDescription: "Requires substantive delivery work to be traceable across priority plans, ordered backlog items, goals, and linked requirements/criteria.",
			objects.FieldKeyStatus:      objects.ObjectStatusActive,
			objects.FieldKeyCategory:    "workflow",
			objects.FieldKeyPolicyType:  "requirement",
			objects.FieldKeyBody: `Substantive delivery work must be traceable: prefer an active priority plan with ordered
backlog items; link work to goals/milestones; keep status honest via object updates.`,
			objects.FieldKeyEffectiveDate: "2026-07-25",
		},
		{
			objects.FieldKeyTitle:       "Maintenance Policy - System Behavior Toward Stated Goals",
			objects.FieldKeyDescription: "Defines maintenance goals driving system efficiency, reliability, robustness, and observability via scheduled retention jobs and health checks.",
			objects.FieldKeyStatus:      objects.ObjectStatusActive,
			objects.FieldKeyCategory:    "workflow",
			objects.FieldKeyPolicyType:  "standard",
			objects.FieldKeyBody: paths.RewriteCanonicalCLIInvocations(`Maintenance goals drive efficiency, reliability, robustness, and observability.
Use zqk system init --with-maintenance-jobs and zqk system ensure-retention-jobs.`),
		},
	}
}

func embeddedExecutionSafetyPolicyTemplates() []map[string]any {
	return []map[string]any{
		{
			objects.FieldKeyTitle:       "Fail-Closed Safety and Invariant Gate Enforcement",
			objects.FieldKeyDescription: "Requires all operational gates, security checks, and invariant validations to fail closed and reject state mutations on ambiguous or failed checks.",
			objects.FieldKeyStatus:      objects.ObjectStatusActive,
			objects.FieldKeyCategory:    "workflow",
			objects.FieldKeyPolicyType:  "requirement",
			objects.FieldKeyBody: `All operational gates, security checks, and invariant validations must fail-closed.
If an invariant cannot be evaluated or yields an ambiguous result, execution must halt.`,
			objects.FieldKeyEffectiveDate: "2026-09-14",
		},
		{
			objects.FieldKeyTitle:       "Pull Request-Only Development and Plan-Scoped Branches",
			objects.FieldKeyDescription: "Prohibits direct commits or unreviewed pushes to main and requires all changes to land through verified pull requests from plan-scoped branches.",
			objects.FieldKeyStatus:      objects.ObjectStatusActive,
			objects.FieldKeyCategory:    "workflow",
			objects.FieldKeyPolicyType:  "requirement",
			objects.FieldKeyBody: `All codebase evolution must proceed via plan-scoped integration branches and verified
pull requests. Direct commits or unreviewed pushes to main are prohibited.`,
			objects.FieldKeyEffectiveDate: "2026-09-14",
		},
		{
			objects.FieldKeyTitle:       "Test-Driven Development and Continuous Verification",
			objects.FieldKeyDescription: "Mandates test-driven development with deterministic automated test suites executed before and after every feature or structural code change.",
			objects.FieldKeyStatus:      objects.ObjectStatusActive,
			objects.FieldKeyCategory:    "testing",
			objects.FieldKeyPolicyType:  "requirement",
			objects.FieldKeyBody: `All feature code and structural changes must follow Test-Driven Development (TDD).
A deterministic automated test suite must run and pass before and after every modification.`,
			objects.FieldKeyEffectiveDate: "2026-09-14",
		},
		{
			objects.FieldKeyTitle:       "Atomic Work Claiming and Swarm Concurrency",
			objects.FieldKeyDescription: "Requires tasks to be explicitly claimed before execution to prevent duplicate work and race conditions across concurrent multi-agent swarms.",
			objects.FieldKeyStatus:      objects.ObjectStatusActive,
			objects.FieldKeyCategory:    "agent_guidance",
			objects.FieldKeyPolicyType:  "requirement",
			objects.FieldKeyBody: `To prevent duplicate work and race conditions across multi-agent swarms, all tasks
must be explicitly claimed before execution.`,
			objects.FieldKeyEffectiveDate: "2026-09-14",
		},
		{
			objects.FieldKeyTitle:       "Transactional Plane Isolation - Draft vs Promoted",
			objects.FieldKeyDescription: "Isolates speculative and in-flight agent mutations in PlaneDraft until invariant gates clear and state is promoted to PlanePromoted.",
			objects.FieldKeyStatus:      objects.ObjectStatusActive,
			objects.FieldKeyCategory:    "workflow",
			objects.FieldKeyPolicyType:  "requirement",
			objects.FieldKeyBody: `All speculative or in-flight agent mutations must occur within isolated scratchpad
planes (PlaneDraft) with zero blast radius to authoritative runtime state.`,
			objects.FieldKeyEffectiveDate: "2026-09-14",
		},
		{
			objects.FieldKeyTitle:       "Resource Hygiene and Goroutine Lifecycle Safety",
			objects.FieldKeyDescription: "Mandates strict resource cleanup, bounded concurrency, and explicit goroutine lifecycle management to prevent memory, goroutine, and FD leaks.",
			objects.FieldKeyStatus:      objects.ObjectStatusActive,
			objects.FieldKeyCategory:    "code_quality",
			objects.FieldKeyPolicyType:  "standard",
			objects.FieldKeyBody: `Long-running kernel daemons and CLI executions must practice strict resource hygiene
to eliminate memory leaks, goroutine leaks, and file descriptor starvation.`,
			objects.FieldKeyEffectiveDate: "2026-09-14",
		},
	}
}

func embeddedCodeQualityPolicyTemplates() []map[string]any {
	return []map[string]any{
		{
			objects.FieldKeyID:            "POL-CODE-HARDCODING-001",
			objects.FieldKeyTitle:         "Hardcoded Logic and Literal Eradication",
			objects.FieldKeyDescription:   "Prohibits hardcoded paths, versions, raw Unix permissions, ports, and duplicate string literals across production source files (Verification Matrix dimension HCODE).",
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeyCategory:      "code_quality",
			objects.FieldKeyPolicyType:    "requirement",
			objects.FieldKeyBody:          "Zero hardcoded paths, versions, raw permissions, ports, and duplicate string literals.",
			objects.FieldKeyEffectiveDate: "2026-12-10",
		},
		{
			objects.FieldKeyID:            "POL-CODE-EFFPERF-001",
			objects.FieldKeyTitle:         "Efficiency, Complexity, and Resource Hygiene",
			objects.FieldKeyDescription:   "Mandates bounded algorithmic complexity, pre-sized or bounded buffer allocations, and explicit resource limits to prevent quadratic blowups and memory exhaustion (Verification Matrix dimension EFFPERF).",
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeyCategory:      "code_quality",
			objects.FieldKeyPolicyType:    "requirement",
			objects.FieldKeyBody:          "Zero unbounded O(N^2) loops, bounded buffer allocations, and resource limits.",
			objects.FieldKeyEffectiveDate: "2026-12-10",
		},
		{
			objects.FieldKeyID:            "POL-CODE-ERRHYG-001",
			objects.FieldKeyTitle:         "Error Hygiene, Wrapping, and Fail-Closed Resilience",
			objects.FieldKeyDescription:   "Requires explicit error handling, structured error wrapping with context, and fail-closed behavior whenever invariants or I/O operations fail (Verification Matrix dimension ERRHYG).",
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeyCategory:      "code_quality",
			objects.FieldKeyPolicyType:    "requirement",
			objects.FieldKeyBody:          "Zero swallowed errors, structured error wrapping, and fail-closed safety.",
			objects.FieldKeyEffectiveDate: "2026-12-10",
		},
		{
			objects.FieldKeyID:            "POL-CODE-CONCURRENCY-001",
			objects.FieldKeyTitle:         "Concurrency Lifecycle and Resource Safety",
			objects.FieldKeyDescription:   "Requires explicit goroutine lifecycle management, context cancellation, race-free synchronization, and clean shutdown with zero leaked background workers (Verification Matrix dimension CONCURR).",
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeyCategory:      "code_quality",
			objects.FieldKeyPolicyType:    "requirement",
			objects.FieldKeyBody:          "Zero leaked background workers, explicit lifecycle management, and clean shutdown.",
			objects.FieldKeyEffectiveDate: "2026-12-10",
		},
		{
			objects.FieldKeyID:            "POL-CODE-SECOBS-001",
			objects.FieldKeyTitle:         "Zero-PII Security and Structured Observability",
			objects.FieldKeyDescription:   "Prohibits hardcoded credentials and PII leakage in logs while requiring structured, auditable logging and secure input handling (Verification Matrix dimension SECOBS).",
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeyCategory:      "security",
			objects.FieldKeyPolicyType:    "requirement",
			objects.FieldKeyBody:          "Zero hardcoded credentials, zero PII in logs, and structured audit logs.",
			objects.FieldKeyEffectiveDate: "2026-12-10",
		},
		{
			objects.FieldKeyID:            "POL-CODE-DOCSIG-001",
			objects.FieldKeyTitle:         "API Signatures, Documentation, and Contracts",
			objects.FieldKeyDescription:   "Requires complete documentation on exported APIs, clear function signatures, and synchronization between implementation behavior and published contracts (Verification Matrix dimension DOCSIG).",
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeyCategory:      "documentation",
			objects.FieldKeyPolicyType:    "standard",
			objects.FieldKeyBody:          "100% exported API documentation coverage and contract synchronization.",
			objects.FieldKeyEffectiveDate: "2026-12-10",
		},
		{
			objects.FieldKeyID:            "POL-ARCH-RESILIENCE-001",
			objects.FieldKeyTitle:         "Outbound Call Resilience - Circuit Breakers, Retries, Backoff, and Deadlines",
			objects.FieldKeyDescription:   "Requires all outbound network and model provider calls to enforce per-endpoint circuit breakers, bounded retries with exponential backoff and jitter, Retry-After respect, concurrency limits, explicit deadlines, and fail-closed error handling.",
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeyCategory:      "code_quality",
			objects.FieldKeyPolicyType:    "requirement",
			objects.FieldKeyBody:          "All outbound calls must enforce per-endpoint circuit breakers, exponential backoff with jitter, Retry-After respect, bounded concurrency, context deadlines, and fail-closed fallback.",
			objects.FieldKeyEffectiveDate: "2026-12-11",
		},
	}
}
