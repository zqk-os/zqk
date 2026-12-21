package community

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestReleaseCoverageExtraRaftVotes(t *testing.T) {
	if _, err := NewRaftLeaderEngine(RaftLeaderConfig{}); err == nil {
		t.Fatal("blank raft configuration was accepted")
	}
	if _, err := NewRaftLeaderEngine(RaftLeaderConfig{NodeID: "node-1", ClusterID: "cluster", ClusterSize: 0}); !errors.Is(err, ErrInvalidRaftClusterSize) {
		t.Fatalf("invalid cluster size error = %v", err)
	}

	engine, err := NewRaftLeaderEngine(RaftLeaderConfig{NodeID: "node-1", ClusterID: "cluster", ClusterSize: 3})
	if err != nil {
		t.Fatal(err)
	}

	invalid := []struct {
		req  RaftVoteRequest
		want error
	}{
		{RaftVoteRequest{Term: 1, ClusterID: "cluster"}, ErrBlankCandidateID},
		{RaftVoteRequest{Term: 1, CandidateID: "node-2"}, ErrBlankRaftClusterID},
		{RaftVoteRequest{CandidateID: "node-2", ClusterID: "cluster"}, ErrZeroTerm},
	}
	for _, tc := range invalid {
		if _, err := engine.HandleVoteRequest(tc.req); !errors.Is(err, tc.want) {
			t.Errorf("vote request %+v error = %v, want %v", tc.req, err, tc.want)
		}
	}

	granted, err := engine.HandleVoteRequest(RaftVoteRequest{Term: 2, CandidateID: "node-2", ClusterID: "cluster"})
	if err != nil || !granted.VoteGranted || granted.Term != 2 || granted.VoterID != "node-1" {
		t.Fatalf("granted vote = %+v, err %v", granted, err)
	}
	repeated, err := engine.HandleVoteRequest(RaftVoteRequest{Term: 2, CandidateID: "node-2", ClusterID: "cluster"})
	if err != nil || !repeated.VoteGranted {
		t.Fatalf("repeated vote for same candidate = %+v, err %v", repeated, err)
	}
	rejected, err := engine.HandleVoteRequest(RaftVoteRequest{Term: 2, CandidateID: "node-3", ClusterID: "cluster"})
	if err != nil || rejected.VoteGranted || !strings.Contains(rejected.Reason, "already voted") {
		t.Fatalf("competing vote = %+v, err %v", rejected, err)
	}
	behind, err := engine.HandleVoteRequest(RaftVoteRequest{Term: 1, CandidateID: "node-3", ClusterID: "cluster"})
	if err != nil || behind.VoteGranted || !strings.Contains(behind.Reason, "behind") {
		t.Fatalf("stale vote = %+v, err %v", behind, err)
	}

	request, err := engine.StartElection()
	if err != nil || request.Term != 3 || request.CandidateID != "node-1" {
		t.Fatalf("election request = %+v, err %v", request, err)
	}
	if _, err := engine.ClaimLeadership([]RaftVoteResponse{{Term: 3}}, time.Now()); err == nil {
		t.Fatal("leadership was claimed without quorum")
	}
	lease, err := engine.ClaimLeadership([]RaftVoteResponse{{Term: 3, VoteGranted: true, VoterID: "node-2"}}, time.Now())
	if err != nil || lease == nil || lease.LeaderID != "node-1" {
		t.Fatalf("leadership lease = %+v, err %v", lease, err)
	}
	if _, ok := engine.ActiveLease(time.Now()); !ok {
		t.Fatal("leader lease is not active")
	}
	if _, err := engine.ClaimLeadership([]RaftVoteResponse{{Term: 9, VoteGranted: true}}, time.Now()); !errors.Is(err, ErrHigherTermObserved) {
		t.Fatalf("higher term error = %v", err)
	}

	engine.StepDown(12)
	term, role, node := engine.State()
	if term != 12 || role != RoleFollower || node != "node-1" {
		t.Fatalf("state after step down = %d %s %s", term, role, node)
	}
	if _, ok := engine.ActiveLease(time.Now()); ok {
		t.Fatal("lease remained active after step down")
	}
	engine.StepDown(4)
	if term, _, _ := engine.State(); term != 12 {
		t.Fatalf("older observed term changed current term to %d", term)
	}
}

func TestReleaseCoverageExtraPipelineNotification(t *testing.T) {
	configs := []struct {
		cfg  PipelineNotificationConfig
		want error
	}{
		{PipelineNotificationConfig{HMACSecret: "secret"}, ErrEmptyWebhookURL},
		{PipelineNotificationConfig{WebhookURL: "http://example.com"}, ErrEmptyHMACSecret},
		{PipelineNotificationConfig{WebhookURL: "http://example.com", HMACSecret: "secret", Timeout: -time.Second}, ErrInvalidTimeout},
	}
	for _, tc := range configs {
		cfg := tc.cfg
		if err := cfg.Validate(); !errors.Is(err, tc.want) {
			t.Errorf("config %+v error = %v, want %v", tc.cfg, err, tc.want)
		}
	}
	cfg := PipelineNotificationConfig{WebhookURL: "http://example.com", HMACSecret: "secret"}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if cfg.Timeout != DefaultNotificationTimeout || cfg.MaxRetries != DefaultNotificationRetries || cfg.RetryBackoff != DefaultNotificationBackoff {
		t.Fatalf("config defaults = %+v", cfg)
	}

	payloads := []struct {
		payload PipelineStatusPayload
		want    error
	}{
		{PipelineStatusPayload{Stage: "build", Status: StageStatusSuccess}, ErrEmptySHA},
		{PipelineStatusPayload{SHA: "abc", Status: StageStatusSuccess}, ErrEmptyStage},
		{PipelineStatusPayload{SHA: "abc", Stage: "build"}, ErrEmptyStatus},
	}
	for _, tc := range payloads {
		payload := tc.payload
		if _, err := payload.ToJSON(); !errors.Is(err, tc.want) {
			t.Errorf("payload %+v error = %v, want %v", tc.payload, err, tc.want)
		}
	}
	payload := PipelineStatusPayload{SHA: "abc123", Stage: "build", Status: StageStatusSuccess, ExitCode: 0}
	data, err := payload.ToJSON()
	if err != nil || payload.Timestamp.IsZero() {
		t.Fatalf("payload JSON = %s, err %v", data, err)
	}
	signature := ComputePipelineHMAC("secret", data)
	if !VerifyPipelineHMAC("secret", data, " "+signature+" ") || VerifyPipelineHMAC("other", data, signature) {
		t.Fatal("pipeline HMAC verification returned an unexpected result")
	}

	var nilDispatcher *PipelineNotificationDispatcher
	if err := nilDispatcher.Dispatch(context.Background(), payload); err == nil {
		t.Fatal("nil dispatcher succeeded")
	}
	if _, err := NewPipelineNotificationDispatcher(PipelineNotificationConfig{}, nil); !errors.Is(err, ErrEmptyWebhookURL) {
		t.Fatalf("invalid dispatcher error = %v", err)
	}

	var calls atomic.Int32
	var receivedSignature string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		receivedSignature = r.Header.Get(HeaderPipelineSignature)
		if r.Header.Get(HeaderPipelineStage) != "build" || !VerifyPipelineHMAC("secret", body, receivedSignature) {
			t.Errorf("unexpected notification headers or signature")
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	dispatcher, err := NewPipelineNotificationDispatcher(PipelineNotificationConfig{
		WebhookURL:   server.URL,
		HMACSecret:   "secret",
		MaxRetries:   2,
		RetryBackoff: time.Millisecond,
	}, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	var nilCtx context.Context
	if err := dispatcher.Dispatch(nilCtx, payload); err != nil {
		t.Fatalf("dispatch after retry: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("dispatch attempts = %d, want 2", calls.Load())
	}

	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer failing.Close()
	failDispatcher, err := NewPipelineNotificationDispatcher(PipelineNotificationConfig{
		WebhookURL:   failing.URL,
		HMACSecret:   "secret",
		MaxRetries:   1,
		RetryBackoff: time.Millisecond,
	}, failing.Client())
	if err != nil {
		t.Fatal(err)
	}
	if err := failDispatcher.Dispatch(context.Background(), payload); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("failed dispatch error = %v", err)
	}
	if err := failDispatcher.Dispatch(context.Background(), PipelineStatusPayload{}); !errors.Is(err, ErrEmptySHA) {
		t.Fatalf("invalid payload dispatch error = %v", err)
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	slowRetry, err := NewPipelineNotificationDispatcher(PipelineNotificationConfig{
		WebhookURL:   failing.URL,
		HMACSecret:   "secret",
		MaxRetries:   2,
		RetryBackoff: time.Hour,
	}, failing.Client())
	if err != nil {
		t.Fatal(err)
	}
	if err := slowRetry.Dispatch(cancelled, payload); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled retry error = %v", err)
	}

	closed := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closedURL := closed.URL
	closed.Close()
	unreachable, err := NewPipelineNotificationDispatcher(PipelineNotificationConfig{
		WebhookURL: closedURL, HMACSecret: "secret", MaxRetries: 1, RetryBackoff: time.Millisecond,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := unreachable.Dispatch(context.Background(), payload); err == nil {
		t.Fatal("unreachable webhook succeeded")
	}

	dispatcher.DispatchAsync(context.Background(), payload)
	dispatcher.Drain()
}
