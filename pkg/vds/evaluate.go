package vds

import (
	"context"
	"strings"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
)

const (
	// VerdictPass indicates all structural and predicate checks passed (with commands executed if applicable).
	VerdictPass = "PASS"
	// VerdictFail indicates one or more structural checks or predicates failed.
	VerdictFail = "FAIL"
	// VerdictWaived indicates a human-authored waiver covers this evaluation.
	VerdictWaived = "WAIVED"
	// VerdictPassEvidenceOnly indicates command-based predicates matched evidence references only while run_commands=false.
	VerdictPassEvidenceOnly = "PASS_EVIDENCE_ONLY"
)

// CheckItem is one fluent checklist row agents can scan quickly.
type CheckItem struct {
	ID     string `json:"id"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

// ChunkResult is evaluation for one chunk.
type ChunkResult struct {
	ChunkID      string            `json:"chunk_id"`
	Stage        string            `json:"stage"`
	Claim        string            `json:"claim"`
	Verdict      string            `json:"verdict"` // PASS | PASS_EVIDENCE_ONLY | FAIL | WAIVED
	Checklist    []CheckItem       `json:"checklist"`
	Predicates   []PredicateResult `json:"predicates"`
	NextActions  []string          `json:"next_actions,omitempty"`
	WaiverRef    string            `json:"waiver_ref,omitempty"`
	RubricRef    string            `json:"rubric_ref,omitempty"`
	EvidenceRefs []string          `json:"evidence_refs,omitempty"`
}

// Report is the fluent agent-facing evaluate payload.
type Report struct {
	Schema                 string        `json:"schema"`
	PolicyID               string        `json:"policy_id"`
	GlossaryCanonicalTitle string        `json:"glossary_canonical_title"`
	GlossaryTermRef        string        `json:"glossary_term_ref,omitempty"`
	GlossaryAcronymRef     string        `json:"glossary_acronym_ref,omitempty"`
	GlossaryResolvedBy     string        `json:"glossary_resolved_by,omitempty"`
	Verdict                string        `json:"verdict"` // PASS | PASS_EVIDENCE_ONLY | FAIL | WAIVED
	Tone                   string        `json:"tone"`
	Culture                []string      `json:"culture"`
	Warnings               []string      `json:"warnings,omitempty"`
	SpineProfileID         string        `json:"spine_profile_id,omitempty"`
	CustomizationID        string        `json:"customization_profile_id,omitempty"`
	TestMode               string        `json:"test_execution_mode,omitempty"`
	Chunks                 []ChunkResult `json:"chunks"`
	FailedChunkIDs         []string      `json:"failed_chunk_ids,omitempty"`
	NextActions            []string      `json:"next_actions,omitempty"`
	AgentBrief             string        `json:"agent_brief"`
	RunCommands            bool          `json:"run_commands"`
}

// Evaluate runs VDS gates over chunks.
func Evaluate(ctx context.Context, chunks []Chunk, spine *SpineProfile, cust *Customization, opt EvalOptions) *Report {
	if cust != nil {
		opt.Customization = cust
	}
	gls := ResolveGlossary(ctx, cust, opt.TitleLookup)
	rep := &Report{
		Schema:                 SchemaEvaluate,
		PolicyID:               PolicyID,
		GlossaryCanonicalTitle: GlossaryCanonicalTitle,
		GlossaryTermRef:        gls.TermRef,
		GlossaryAcronymRef:     gls.AcronymRef,
		GlossaryResolvedBy:     gls.ResolvedBy,
		Tone:                   "Done means re-runnable evidence. Narrative is never a gate.",
		Culture: []string{
			CultureGlossaryLine(gls),
			"Name stage + chunk_id before claiming progress.",
			"Every done claim needs rubric_ref, dsl_checks, evidence_refs, independent_verify.",
			"Customization changes how checks run — never whether gates exist.",
			"Waivers are human-authored objects only; agents must not self-waive.",
		},
		RunCommands: opt.RunCommands,
	}
	if spine != nil {
		rep.SpineProfileID = spine.ProfileID
	}
	if cust != nil {
		rep.CustomizationID = cust.ProfileID
		rep.TestMode = cust.TestExecution.Mode
	}

	doneVals := []string{"yes", "na"}
	if spine != nil && len(spine.Completion.DoneValues) > 0 {
		doneVals = spine.Completion.DoneValues
	}

	allPass := true
	anyWaived := false
	anyEvidenceOnly := false
	var globalNext []string

	for _, ch := range chunks {
		cr := evaluateChunk(ctx, ch, spine, doneVals, opt)
		rep.Chunks = append(rep.Chunks, cr)
		switch cr.Verdict {
		case VerdictPass:
			// ok
		case VerdictPassEvidenceOnly:
			anyEvidenceOnly = true
			globalNext = append(globalNext, cr.NextActions...)
		case VerdictWaived:
			anyWaived = true
		default:
			allPass = false
			rep.FailedChunkIDs = append(rep.FailedChunkIDs, cr.ChunkID)
			globalNext = append(globalNext, cr.NextActions...)
		}
	}

	switch {
	case !allPass:
		rep.Verdict = VerdictFail
	case anyWaived:
		rep.Verdict = VerdictWaived
	case anyEvidenceOnly:
		rep.Verdict = VerdictPassEvidenceOnly
		rep.Warnings = append(rep.Warnings, "run_commands=false: command-based predicates matched evidence references only and were not executed; re-run with --run-commands for an unqualified PASS")
	default:
		rep.Verdict = VerdictPass
	}
	rep.NextActions = uniqStrings(globalNext)
	rep.AgentBrief = RenderAgentBrief(rep)
	return rep
}

func evaluateChunk(ctx context.Context, ch Chunk, spine *SpineProfile, doneVals []string, opt EvalOptions) ChunkResult {
	ch.DSLChecks = NormalizeDSLChecks(ch.DSLChecks)
	cr := ChunkResult{
		ChunkID:      ch.ChunkID,
		Stage:        ch.Stage,
		Claim:        ch.Claim,
		RubricRef:    ch.RubricRef,
		EvidenceRefs: ch.EvidenceRefs,
		WaiverRef:    ch.WaiverRef,
	}

	checks, pass := validateChunkContract(ch, doneVals)
	waiver := strings.TrimSpace(ch.WaiverRef) != ""
	iv := strings.ToLower(strings.TrimSpace(ch.IndependentVerify))

	preds, predPass, evidenceOnly := evaluateChunkPredicates(ctx, ch, opt, waiver)
	cr.Predicates = preds

	if len(ch.DSLChecks) > 0 {
		switch {
		case !predPass && !waiver:
			pass = false
			checks = append(checks, CheckItem{ID: "predicates", OK: false, Detail: "one or more dsl_checks failed — see predicates[]"})
		case evidenceOnly && !waiver:
			checks = append(checks, CheckItem{ID: "predicates", OK: true, Detail: "command-based dsl_checks matched evidence only (run_commands=false)"})
		default:
			checks = append(checks, CheckItem{ID: "predicates", OK: true, Detail: "all dsl_checks passed (or waived)"})
		}
	}

	ivCheck, ivPass := evaluateIndependentVerify(ch.WaiverRef, iv, waiver, predPass)
	checks = append(checks, ivCheck)
	if !ivPass {
		pass = false
	}

	resolveChunkVerdict(ch, &cr, pass, predPass, waiver, evidenceOnly, iv, opt)
	_ = spine // reserved for future contract validation
	cr.Checklist = checks
	return cr
}

func validateChunkContract(ch Chunk, doneVals []string) ([]CheckItem, bool) {
	var checks []CheckItem
	pass := true
	record := func(id string, ok bool, okDetail, failDetail string) {
		if !ok {
			pass = false
			checks = append(checks, CheckItem{ID: id, OK: false, Detail: failDetail})
			return
		}
		checks = append(checks, CheckItem{ID: id, OK: true, Detail: okDetail})
	}

	record("chunk_id", strings.TrimSpace(ch.ChunkID) != "", ch.ChunkID, "required")
	record("stage", KnownStage(ch.Stage), ch.Stage, "must be one of: "+strings.Join(StageIDs, ", "))
	record("claim", strings.TrimSpace(ch.Claim) != "", truncate(ch.Claim, 80), "required — one independently verifiable sentence")
	record("rubric_ref", strings.TrimSpace(ch.RubricRef) != "", ch.RubricRef, "required — criteria id, matrix row, or rubric anchor")
	record("dsl_checks", len(ch.DSLChecks) > 0, strings.Join(ch.DSLChecks, "; "), "required — at least one machine predicate")
	record("evidence_refs", len(ch.EvidenceRefs) > 0, strings.Join(ch.EvidenceRefs, "; "), "required — re-runnable footprints (ids, job ids, log paths)")

	gateOK, gateDetail := stageGateOK(ch, doneVals)
	record("stage_gate", gateOK, gateDetail, gateDetail)
	return checks, pass
}

func evaluateChunkPredicates(ctx context.Context, ch Chunk, opt EvalOptions, waiver bool) ([]PredicateResult, bool, bool) {
	preds := make([]PredicateResult, 0, len(ch.DSLChecks))
	predPass := true
	evidenceOnly := false
	for _, p := range ch.DSLChecks {
		pr := EvalPredicate(ctx, p, ch, opt)
		switch {
		case pr.Skipped && pr.OK && !opt.RunCommands:
			switch {
			case isDeferredCommandPredicate(pr.Predicate):
				pr.OK = false
				pr.Detail = pr.Detail + " (cannot pass vds evaluate while run_commands=false)"
				if !waiver {
					predPass = false
				}
			case isEvidenceOnlyCommandPredicate(pr.Predicate):
				evidenceOnly = true
			}
		case pr.Skipped && !pr.OK:
			if !waiver {
				predPass = false
			}
		case !pr.OK:
			predPass = false
		}
		preds = append(preds, pr)
	}
	return preds, predPass, evidenceOnly
}

func evaluateIndependentVerify(waiverRef, iv string, waiver, predPass bool) (CheckItem, bool) {
	switch {
	case waiver:
		return CheckItem{ID: "independent_verify", OK: true, Detail: "human waiver_ref=" + waiverRef}, true
	case !predPass:
		return CheckItem{ID: "independent_verify", OK: false, Detail: "cannot verify while dsl_checks fail"}, false
	case iv == "yes":
		return CheckItem{ID: "independent_verify", OK: true, Detail: "yes — confirmed by this evaluate run"}, true
	case iv == "" || iv == "pending" || iv == "no":
		// Evaluate run itself satisfies independent verification when predicates pass.
		return CheckItem{ID: "independent_verify", OK: true, Detail: "verified_by_this_run — persist independent_verify=yes on the chunk"}, true
	default:
		return CheckItem{ID: "independent_verify", OK: false, Detail: "invalid value " + iv + " (use yes|no|pending or waiver_ref)"}, false
	}
}

func resolveChunkVerdict(ch Chunk, cr *ChunkResult, pass, predPass, waiver, evidenceOnly bool, iv string, opt EvalOptions) {
	switch {
	case !pass || (!predPass && !waiver):
		cr.Verdict = VerdictFail
		cr.NextActions = suggestNext(ch, cr.Predicates, opt)
	case waiver:
		cr.Verdict = VerdictWaived
	case evidenceOnly:
		cr.Verdict = VerdictPassEvidenceOnly
		cr.NextActions = append(cr.NextActions, "Re-run with --run-commands to execute command-based predicates for chunk "+ch.ChunkID)
	default:
		cr.Verdict = VerdictPass
		if iv != "yes" {
			cr.NextActions = append(cr.NextActions, "Persist independent_verify=yes for chunk "+ch.ChunkID)
		}
	}
}

func predicateName(pred string) string {
	trimmed := strings.TrimSpace(pred)
	name, _, found := strings.Cut(trimmed, ":")
	if !found {
		return trimmed
	}
	return strings.TrimSpace(name)
}

func isDeferredCommandPredicate(pred string) bool {
	return predicateName(pred) == "command_exit_code"
}

func isEvidenceOnlyCommandPredicate(pred string) bool {
	switch predicateName(pred) {
	case "tests_ok_per_customization", "security_gate_ok_or_na", "performance_gate_ok_or_na":
		return true
	default:
		return false
	}
}

func stageGateOK(ch Chunk, doneVals []string) (bool, string) {
	var cell string
	switch ch.Stage {
	case "intent_capture":
		cell = ch.GateIntent
	case "design":
		cell = ch.GateDesign
	case "implement":
		cell = ch.GateImplement
	case "integrate_verify":
		cell = ch.GateIntegrate
	case "operate_release":
		cell = ch.GateOperate
	default:
		return false, "unknown stage"
	}
	if strings.TrimSpace(cell) == "" {
		// Allow omit if independent_verify path is used — still recommend setting gate_*
		return true, "gate_* omitted (allowed); prefer setting stage gate to yes"
	}
	if IsDoneValue(cell, doneVals) {
		return true, "gate=" + strings.TrimSpace(cell)
	}
	return false, "stage gate must be yes|na, got " + cell
}

func suggestNext(ch Chunk, preds []PredicateResult, opt EvalOptions) []string {
	var out []string
	if strings.TrimSpace(ch.ChunkID) == "" {
		out = append(out, "Set chunk_id")
	}
	if !KnownStage(ch.Stage) {
		out = append(out, "Set stage to one of "+strings.Join(StageIDs, "|"))
	}
	for _, p := range preds {
		if !p.OK {
			out = append(out, "Fix "+p.Predicate+": "+p.Detail)
		}
	}
	if opt.Customization != nil && strings.EqualFold(opt.Customization.TestExecution.Mode, "scheduler") {
		ex := opt.Customization.TestExecution.SchedulerSubmitExample
		if ex != "" {
			out = append(out, "For tests: "+ex+" then put job id + log path in evidence_refs")
		}
	}
	out = append(out, "Re-run: "+paths.CLIUsage("workflow", "vds", "evaluate", "--file", "<chunks.yaml>", "--format", "json"))
	return uniqStrings(out)
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return strutil.CutUTF8Bytes(s, n-1) + "…"
}

func uniqStrings(in []string) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

// Passed reports whether the report is an acceptable done signal.
func (r *Report) Passed() bool {
	return r != nil && (r.Verdict == VerdictPass || r.Verdict == VerdictWaived || r.Verdict == VerdictPassEvidenceOnly)
}

// PassedChunkIDs returns chunk ids with verdict PASS or WAIVED (for --apply-verify).
func (r *Report) PassedChunkIDs() []string {
	if r == nil {
		return nil
	}
	var out []string
	for _, c := range r.Chunks {
		if c.Verdict == VerdictPass || c.Verdict == VerdictWaived {
			out = append(out, c.ChunkID)
		}
	}
	return out
}
