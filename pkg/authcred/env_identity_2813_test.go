package authcred

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestSeatAccountIDForAgent_GH2813(t *testing.T) {
	if got := SeatAccountIDForAgent("worker-a"); got != "ACC-AGENT-WORKER-A" {
		t.Fatalf("SeatAccountIDForAgent(worker-a) = %q, want ACC-AGENT-WORKER-A", got)
	}
	if got := SeatAccountIDForAgent("worker_b"); got != "ACC-AGENT-WORKER-B" {
		t.Fatalf("SeatAccountIDForAgent(worker_b) = %q, want ACC-AGENT-WORKER-B", got)
	}
	if got := SeatAccountIDForAgent("ACC-AGENT-CUSTOM"); got != "ACC-AGENT-CUSTOM" {
		t.Fatalf("SeatAccountIDForAgent(ACC-AGENT-CUSTOM) = %q, want ACC-AGENT-CUSTOM", got)
	}
}

func TestResolveActiveAccountFromEnv_GH2813(t *testing.T) {
	t.Setenv(zqkenv.APIKey().Name(), "")
	t.Setenv(zqkenv.AccountID().Name(), "ACC-AGENT-WORKER-A")
	t.Setenv(zqkenv.AgentID().Name(), "")

	got, ok := ResolveActiveAccountFromEnv("")
	if !ok || got != "ACC-AGENT-WORKER-A" {
		t.Fatalf("ResolveActiveAccountFromEnv() = (%q, %v), want (ACC-AGENT-WORKER-A, true)", got, ok)
	}

	// Well-known ACC-SWARM-WORKER via ZQK_API_KEY resolves via index lookup without echoing raw env.
	t.Setenv(zqkenv.APIKey().Name(), DefaultSwarmWorkerAccount)
	got, ok = ResolveActiveAccountFromEnv(t.TempDir())
	if !ok || got != DefaultSwarmWorkerAccount {
		t.Fatalf("ResolveActiveAccountFromEnv() = (%q, %v), want (%s, true)", got, ok, DefaultSwarmWorkerAccount)
	}
}
