package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
)

// requireAuthenticatedFeedCallerFromArgs extracts optional agent_id from args
// and delegates to requireAuthenticatedFeedCaller.
func requireAuthenticatedFeedCallerFromArgs(ctx context.Context, server *Server, args map[string]any) (string, *pkgctx.SecurityContext, error) {
	requestedAgentID, _ := args[objects.FieldKeyAgentID].(string)
	return requireAuthenticatedFeedCaller(ctx, server, requestedAgentID)
}

// requireAuthenticatedFeedCaller enforces fail-closed authentication and seat
// authorization for MCP agent feed read and write tools. It always resolves the
// caller via server.effectiveSecurityContext(ctx) so multi-client TCP/mTLS
// connections can never inherit a shared server SecurityContext.
func requireAuthenticatedFeedCaller(ctx context.Context, server *Server, requestedAgentID string) (string, *pkgctx.SecurityContext, error) {
	secCtx := server.effectiveSecurityContext(ctx)
	if secCtx == nil {
		return emptyValue, nil, NewUnauthenticatedError("agent_feed")
	}
	if err := agentfeed.ValidateAuthenticatedFeedCaller(secCtx.AccountID, secCtx.Roles); err != nil {
		return emptyValue, nil, NewUnauthenticatedError("agent_feed")
	}
	agentID := strings.TrimSpace(requestedAgentID)
	if agentID == emptyValue {
		agentID = strings.TrimSpace(secCtx.AccountID)
	}
	if err := agentfeed.AuthorizeFeedSeat(secCtx.AccountID, secCtx.Roles, secCtx.Permissions, agentID); err != nil {
		if errors.Is(err, agentfeed.ErrFeedUnauthenticated) {
			return emptyValue, nil, NewUnauthenticatedError("agent_feed")
		}
		if errors.Is(err, agentfeed.ErrFeedSeatUnauthorized) {
			reason := fmt.Sprintf("%s (omit agent_id to use caller account %q, or authenticate as that seat / admin / planner)", err.Error(), secCtx.AccountID)
			return emptyValue, nil, NewPermissionDeniedError("agent_feed", reason)
		}
		return emptyValue, nil, err
	}
	return agentID, secCtx, nil
}
