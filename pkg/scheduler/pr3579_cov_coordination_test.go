package scheduler

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

const (
	pr3579CoordJobID       = "SCH-PR3579-COORD"
	pr3579CoordExecutionID = "exec-pr3579"
	pr3579CoordReason      = "pr3579 policy reason"
)

// pr3579RejectingChannel records every published event and reports each publish as failed.
type pr3579RejectingChannel struct {
	CoordinationChannelInterface
	events []Event
}

func (c *pr3579RejectingChannel) PublishEvent(ev Event) error {
	c.events = append(c.events, ev)
	return errfmt.Errorf("coordination channel closed")
}

type pr3579FixedPolicy struct {
	PolicyEngineInterface
	decision *ExecutionDecision
	err      error
}

func (p pr3579FixedPolicy) Evaluate(string, *ScheduledJob) (*ExecutionDecision, error) {
	return p.decision, p.err
}

// pr3579RejectingRegistry records completions and deferrals and reports each write as failed.
type pr3579RejectingRegistry struct {
	JobStateRegistryInterface
	completed []string
	deferred  []string
}

func (r *pr3579RejectingRegistry) CompleteExecution(_, executionID, result string) error {
	r.completed = append(r.completed, executionID+":"+result)
	return errfmt.Errorf("state registry read-only")
}

func (r *pr3579RejectingRegistry) DeferExecution(jobID, reason string, _ *time.Time) error {
	r.deferred = append(r.deferred, jobID+":"+reason)
	return errfmt.Errorf("state registry read-only")
}

func pr3579CoordinatedScheduler(policy pr3579FixedPolicy) (*Scheduler, *pr3579RejectingChannel, *pr3579RejectingRegistry) {
	s := pr3579BareScheduler()
	channel := &pr3579RejectingChannel{}
	registry := &pr3579RejectingRegistry{}
	s.coordinationChannel = channel
	s.stateRegistry = registry
	s.policyEngine = policy
	return s, channel, registry
}

func TestEvaluateJobCoordinationPolicy_DecisionsGateExecution(t *testing.T) {
	t.Parallel()
	job := &ScheduledJob{ID: pr3579CoordJobID, JobType: jobTypeRunWrapper}
	for name, tc := range map[string]struct {
		policy   pr3579FixedPolicy
		proceed  bool
		deferred int
	}{
		"evaluation error fails open": {pr3579FixedPolicy{err: errfmt.Errorf("policy store unreadable")}, true, 0},
		"no decision fails open":      {pr3579FixedPolicy{}, true, 0},
		"execute proceeds":            {pr3579FixedPolicy{decision: &ExecutionDecision{Action: "execute"}}, true, 0},
		"skip blocks":                 {pr3579FixedPolicy{decision: &ExecutionDecision{Action: decisionSkip, Reason: pr3579CoordReason}}, false, 0},
		"defer blocks":                {pr3579FixedPolicy{decision: &ExecutionDecision{Action: decisionDefer, Reason: pr3579CoordReason}}, false, 1},
	} {
		s, channel, registry := pr3579CoordinatedScheduler(tc.policy)
		assert.Equal(t, tc.proceed, s.evaluateJobCoordinationPolicy(job), name)
		require.NotEmpty(t, channel.events, name)
		assert.Equal(t, jobExecEventRequested, channel.events[0].Type, name)
		assert.Len(t, registry.deferred, tc.deferred, name)
	}
}

func TestEvaluateJobCoordinationPolicy_SkipAndDeferAreRecorded(t *testing.T) {
	t.Parallel()
	job := &ScheduledJob{ID: pr3579CoordJobID, JobType: jobTypeRunWrapper}

	s, channel, registry := pr3579CoordinatedScheduler(pr3579FixedPolicy{decision: &ExecutionDecision{Action: decisionSkip, Reason: pr3579CoordReason}})
	require.False(t, s.evaluateJobCoordinationPolicy(job))
	require.Len(t, channel.events, 2)
	assert.Equal(t, jobExecEventSkipped, channel.events[1].Type)
	assert.Equal(t, pr3579CoordReason, channel.events[1].Metadata["reason"])
	assert.Empty(t, registry.deferred, "a skip is not a deferral")

	s, channel, registry = pr3579CoordinatedScheduler(pr3579FixedPolicy{decision: &ExecutionDecision{Action: decisionScheduledDefer, Reason: pr3579CoordReason}})
	require.False(t, s.evaluateJobCoordinationPolicy(job))
	assert.Len(t, channel.events, 1, "a deferral publishes only the request")
	assert.Equal(t, []string{pr3579CoordJobID + ":" + pr3579CoordReason}, registry.deferred)
}

func TestFailExecutionInCoordination_RecordsFailureWhereTracked(t *testing.T) {
	t.Parallel()
	s, channel, registry := pr3579CoordinatedScheduler(pr3579FixedPolicy{})

	s.failExecutionInCoordination(pr3579CoordJobID, emptyValue, "boom")
	assert.Empty(t, registry.completed, "an untracked execution has nothing to fail")

	s.failExecutionInCoordination(pr3579CoordJobID, pr3579CoordExecutionID, "boom")
	assert.Equal(t, []string{pr3579CoordExecutionID + ":" + jobExecStateFailed}, registry.completed)
	require.Len(t, channel.events, 1)
	assert.Equal(t, jobExecEventFailed, channel.events[0].Type)
	assert.Equal(t, "boom", channel.events[0].Metadata["error"])

	s.coordinationChannel = nil
	s.failExecutionInCoordination(pr3579CoordJobID, pr3579CoordExecutionID, "boom")
	assert.Len(t, registry.completed, 2, "the registry is still told without a coordination channel")
	assert.Len(t, channel.events, 1)
}
