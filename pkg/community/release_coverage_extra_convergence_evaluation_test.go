package community

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func stageMetric(step, outcome string, duration time.Duration) PipelineStageMetric {
	return PipelineStageMetric{
		PipelineID: "release",
		JobID:      "job-" + step,
		StepName:   step,
		Outcome:    outcome,
		Duration:   duration,
	}
}

func TestReleaseCoverageExtraConvergenceEvaluationPolicies(t *testing.T) {
	if _, err := NewRepoResolverConvergenceSession(" ", "", nil); !errors.Is(err, ErrInvalidSessionID) {
		t.Fatalf("blank session id error = %v", err)
	}
	if _, err := NewRepoResolverConvergenceSession("CVS-invalid", "", []ConvergencePolicyOption{{PolicyID: "p", Name: "n", Weight: 2}}); err == nil {
		t.Fatal("policy with invalid weight was accepted")
	}

	var nilSession *RepoResolverConvergenceSession
	if _, err := nilSession.EvaluateConvergence(); !errors.Is(err, ErrNilConvergenceSession) {
		t.Fatalf("nil session evaluation error = %v", err)
	}
	if err := nilSession.Validate(); !errors.Is(err, ErrNilConvergenceSession) {
		t.Fatalf("nil session validation error = %v", err)
	}
	if err := nilSession.RegisterPolicy(ConvergencePolicyOption{}); !errors.Is(err, ErrNilConvergenceSession) {
		t.Fatalf("nil session policy registration error = %v", err)
	}
	if err := nilSession.IngestMetric(PipelineStageMetric{}); !errors.Is(err, ErrNilConvergenceSession) {
		t.Fatalf("nil session metric ingestion error = %v", err)
	}
	if err := nilSession.IngestMetrics(nil); !errors.Is(err, ErrNilConvergenceSession) {
		t.Fatalf("nil session metrics ingestion error = %v", err)
	}
	if summary := nilSession.ExportSessionSummary(); summary["status"] != "nil_session" {
		t.Fatalf("nil session summary = %v", summary)
	}

	pending, err := NewRepoResolverConvergenceSession("CVS-pending", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := pending.Validate(); err != nil {
		t.Fatalf("session validation: %v", err)
	}
	evaluation, err := pending.EvaluateConvergence()
	if err != nil || evaluation.Status != ConvergenceStatusPending || evaluation.RecommendedAction != PolicyActionNone {
		t.Fatalf("pending evaluation = %+v, err %v", evaluation, err)
	}
	if err := pending.IngestGitHubIssue(GitHubIssue{IssueNumber: 7, Title: "Critical release failure", State: "open", Labels: []string{"critical"}}); err != nil {
		t.Fatalf("ingest issue: %v", err)
	}
	evaluation, err = pending.EvaluateConvergence()
	if err != nil {
		t.Fatal(err)
	}
	if pending.CountPendingCriticalIssues() > 0 && evaluation.Status != ConvergenceStatusActionRequired {
		t.Fatalf("evaluation with critical issue = %+v", evaluation)
	}

	converged, err := NewRepoResolverConvergenceSession("CVS-converged", "persona", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := converged.IngestMetrics([]PipelineStageMetric{
		stageMetric("lint", OutcomeSuccess, time.Second),
		stageMetric("unit-test", OutcomeSuccess, time.Second),
	}); err != nil {
		t.Fatalf("ingest successful metrics: %v", err)
	}
	evaluation, err = converged.SteerPipelineConvergence()
	if err != nil || evaluation.RecommendedAction != PolicyActionAdvanceCycle || evaluation.Status != ConvergenceStatusConverged {
		t.Fatalf("converged evaluation = %+v, err %v", evaluation, err)
	}
	summary := converged.ExportSessionSummary()
	if summary["evaluations_count"] != 1 || summary["latest_action"] != PolicyActionAdvanceCycle || summary["total_steps"] == nil {
		t.Fatalf("session summary = %v", summary)
	}

	failing, err := NewRepoResolverConvergenceSession("CVS-failing", "", append(DefaultConvergencePolicies(),
		ConvergencePolicyOption{PolicyID: "pol-disabled", Name: "Disabled", Action: PolicyActionNone, Enabled: false},
		ConvergencePolicyOption{PolicyID: "pol-parallel", Name: "Parallelize", Action: PolicyActionParallelize, Enabled: true, Weight: 0.5},
	))
	if err != nil {
		t.Fatal(err)
	}
	if err := failing.RegisterPolicy(ConvergencePolicyOption{PolicyID: "pol-parallel", Name: "Parallelize updated", Action: PolicyActionParallelize, Enabled: true, Weight: 0.4}); err != nil {
		t.Fatalf("update policy: %v", err)
	}
	if err := failing.RegisterPolicy(ConvergencePolicyOption{PolicyID: "pol-timeout", Name: "Adjust timeout", Action: PolicyActionAdjustTimeout, Enabled: true, Weight: 0.3}); err != nil {
		t.Fatalf("register policy: %v", err)
	}
	if err := failing.RegisterPolicy(ConvergencePolicyOption{PolicyID: "bad", Name: "Bad", Impact: "unknown"}); err == nil {
		t.Fatal("policy with unknown impact was registered")
	}
	if err := failing.IngestMetrics([]PipelineStageMetric{
		stageMetric("unit-test", OutcomeFailed, 2*time.Second),
		stageMetric("unit-test", OutcomeFailed, 2*time.Second),
		stageMetric("unit-test", OutcomeSuccess, 2*time.Second),
		stageMetric("build", OutcomeFailed, 30*time.Second),
		stageMetric("build", OutcomeSuccess, 30*time.Second),
		stageMetric("lint", OutcomeFailed, time.Second),
	}); err != nil {
		t.Fatalf("ingest failing metrics: %v", err)
	}
	evaluation, err = failing.EvaluateConvergence()
	if err != nil {
		t.Fatal(err)
	}
	if evaluation.SelectedPolicy == nil || len(evaluation.EvaluatedPolicies) == 0 {
		t.Fatalf("failing evaluation selected no policy: %+v", evaluation)
	}
	if len(evaluation.TargetSteps) == 0 || len(evaluation.Bottlenecks) == 0 {
		t.Fatalf("failing evaluation missed failing steps or bottlenecks: %+v", evaluation)
	}
	if evaluation.Status == ConvergenceStatusConverged {
		t.Fatalf("failing pipeline reported converged: %+v", evaluation)
	}

	slow, err := NewRepoResolverConvergenceSession("CVS-slow", "", []ConvergencePolicyOption{
		{PolicyID: "pol-advance-converged", Name: "Advance", Action: PolicyActionAdvanceCycle, Weight: 1, Enabled: true},
		{PolicyID: "pol-optimize", Name: "Optimize", Action: PolicyActionOptimizeBottleneck, Weight: 0.7, Enabled: true},
		{PolicyID: "pol-cache", Name: "Cache", Action: PolicyActionCacheArtifacts, Weight: 0.65, Enabled: true},
		{PolicyID: "pol-quarantine", Name: "Quarantine", Action: PolicyActionQuarantineTest, Weight: 0.8, Enabled: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := slow.IngestMetrics([]PipelineStageMetric{
		stageMetric("build", OutcomeSuccess, 20*time.Second),
		stageMetric("lint", OutcomeSuccess, time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	evaluation, err = slow.EvaluateConvergence()
	if err != nil || evaluation.SelectedPolicy == nil {
		t.Fatalf("slow evaluation = %+v, err %v", evaluation, err)
	}
	if evaluation.Status != ConvergenceStatusDegraded {
		t.Fatalf("slow pipeline status = %s", evaluation.Status)
	}
}

func TestReleaseCoverageExtraConvergencePolicyValidationAndParsing(t *testing.T) {
	cases := []ConvergencePolicyOption{
		{Name: "missing id"},
		{PolicyID: "p"},
		{PolicyID: "p", Name: "n", Weight: -0.1},
		{PolicyID: "p", Name: "n", Impact: "extreme"},
		{PolicyID: "p", Name: "n", Action: "unknown"},
	}
	for _, policy := range cases {
		if err := policy.Validate(); err == nil {
			t.Errorf("invalid policy %+v was accepted", policy)
		}
	}
	var nilPolicy *ConvergencePolicyOption
	if err := nilPolicy.Validate(); !errors.Is(err, ErrInvalidPolicyConfig) {
		t.Fatalf("nil policy error = %v", err)
	}
	if err := (&ConvergencePolicyOption{PolicyID: "p", Name: "n", Impact: PolicyImpactSafe, Action: PolicyActionRetryFlaky}).Validate(); err != nil {
		t.Fatalf("valid policy: %v", err)
	}

	if _, err := ParseConvergenceSessionBytes(nil); !errors.Is(err, ErrMalformedPayload) {
		t.Fatalf("empty payload error = %v", err)
	}
	if _, err := ParseConvergenceSessionBytes([]byte("{not valid")); err == nil {
		t.Fatal("malformed payload was parsed")
	}
	if _, err := ParseConvergenceSessionBytes([]byte(`{"persona_ref":"x"}`)); !errors.Is(err, ErrInvalidSessionID) {
		t.Fatalf("missing session id error = %v", err)
	}
	session, err := ParseConvergenceSessionBytes([]byte(`{"session_id":"CVS-json"}`))
	if err != nil || session.Schema != RepoResolverConvergenceSchema || session.TelemetryEngine == nil {
		t.Fatalf("JSON session = %+v, err %v", session, err)
	}
	session, err = ParseConvergenceSessionBytes([]byte("session_id: CVS-yaml\nschema: custom\n"))
	if err != nil || session.SessionID != "CVS-yaml" || session.Schema != "custom" {
		t.Fatalf("YAML session = %+v, err %v", session, err)
	}
	if _, err := ParseConvergenceSessionBytes([]byte(strings.Repeat("a", DefaultMaxMetricPayloadBytes+1))); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("oversized payload error = %v", err)
	}
}
