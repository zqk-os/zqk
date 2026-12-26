package agentfeed

import (
	"errors"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
)

func TestFeedAuth_ValidateAndAuthorizeSeat(t *testing.T) {
	t.Parallel()

	t.Run("static_floor_rejects_unauthenticated_identities", func(t *testing.T) {
		cases := []struct {
			name      string
			accountID string
			roles     []string
		}{
			{"empty", "", nil},
			{"whitespace", "   ", nil},
			{"acc_guest", pkgctx.GuestAccountID, []string{"guest"}},
			{"guest_literal", "guest", nil},
			{"anonymous", "anonymous", nil},
			{"unknown", "unknown", nil},
			{"guest_only_role", "ACC-FAKE", []string{"guest"}},
			{"path_traversal", "../ACC-SYSTEM", nil},
			{"newline", "ACC-A\nACC-B", nil},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				err := ValidateAuthenticatedFeedCaller(tc.accountID, tc.roles)
				if !errors.Is(err, ErrFeedUnauthenticated) {
					t.Fatalf("ValidateAuthenticatedFeedCaller(%q, %v) = %v, want ErrFeedUnauthenticated", tc.accountID, tc.roles, err)
				}
			})
		}
	})

	t.Run("operational_dynamic_authorized_seat_and_privileged_actors", func(t *testing.T) {
		if err := AuthorizeFeedSeat("ACC-AGENT-WORKER-A", []string{"developer"}, []string{"read:backlog_item"}, "worker-a"); err != nil {
			t.Fatalf("own seat denied: %v", err)
		}
		if err := AuthorizeFeedSeat("ACC-AGENT-WORKER-A", []string{"developer"}, []string{"read:backlog_item"}, "ACC-AGENT-WORKER-A"); err != nil {
			t.Fatalf("own account id denied: %v", err)
		}
		if err := AuthorizeFeedSeat(pkgctx.SystemAccountID, []string{"admin"}, []string{"read:*", "write:*"}, "worker-b"); err != nil {
			t.Fatalf("system actor cross-seat denied: %v", err)
		}
		if err := AuthorizeFeedSeat("ACC-TPM", []string{"planner"}, []string{"agent:orchestrate"}, "worker-b"); err != nil {
			t.Fatalf("planner cross-seat denied: %v", err)
		}
		if err := AuthorizeFeedTail("ACC-AGENT-WORKER-A", []string{"developer"}, nil, "worker-a", ""); err != nil {
			t.Fatalf("own tail agent_id denied: %v", err)
		}
		if err := AuthorizeFeedTail("ACC-AGENT-WORKER-A", []string{"developer"}, nil, "", "worker-a"); err != nil {
			t.Fatalf("own tail to_agent_id denied: %v", err)
		}
		if err := AuthorizeFeedTail(pkgctx.SystemAccountID, []string{"admin"}, []string{"read:*", "write:*"}, "", ""); err != nil {
			t.Fatalf("privileged unscoped tail denied: %v", err)
		}
	})

	t.Run("negative_adversarial_boundary_cross_seat_and_unscoped_tail_denied", func(t *testing.T) {
		err := AuthorizeFeedSeat("ACC-AGENT-WORKER-A", []string{"developer"}, []string{"read:backlog_item"}, "worker-b")
		if !errors.Is(err, ErrFeedSeatUnauthorized) {
			t.Fatalf("cross-seat access = %v, want ErrFeedSeatUnauthorized", err)
		}
		err = AuthorizeFeedSeat("ACC-AGENT-WORKER-A", []string{"developer"}, nil, "kernel")
		if !errors.Is(err, ErrReservedAgentIdentity) {
			t.Fatalf("reserved seat kernel = %v, want ErrReservedAgentIdentity", err)
		}
		err = AuthorizeFeedTail("ACC-AGENT-WORKER-A", []string{"developer"}, nil, "", "")
		if !errors.Is(err, ErrFeedSeatUnauthorized) {
			t.Fatalf("unscoped non-privileged tail = %v, want ErrFeedSeatUnauthorized", err)
		}
		err = AuthorizeFeedTail("ACC-AGENT-WORKER-A", []string{"developer"}, nil, "worker-b", "")
		if !errors.Is(err, ErrFeedSeatUnauthorized) {
			t.Fatalf("cross-seat tail = %v, want ErrFeedSeatUnauthorized", err)
		}
		err = AuthorizeFeedTail("", nil, nil, "worker-a", "")
		if !errors.Is(err, ErrFeedUnauthenticated) {
			t.Fatalf("unauthenticated tail = %v, want ErrFeedUnauthenticated", err)
		}
	})
}
