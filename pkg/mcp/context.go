package mcp

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"sync"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
)

type mcpConnectionStateKey struct{}

// mcpConnectionState stores per-connection identity and authorization state for
// a single MessageProcessor connection loop so concurrent multi-client sessions
// cannot clobber each other via shared Server fields.
type mcpConnectionState struct {
	mu             sync.RWMutex
	secCtx         *pkgctx.SecurityContext
	clientID       string
	sessionID      string
	allowedFormats []string
	tlsState       *tls.ConnectionState
}

func newMCPConnectionState() *mcpConnectionState {
	return &mcpConnectionState{}
}

func withMCPConnectionState(ctx context.Context, cs *mcpConnectionState) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if cs == nil {
		return ctx
	}
	return context.WithValue(ctx, mcpConnectionStateKey{}, cs)
}

func getMCPConnectionState(ctx context.Context) *mcpConnectionState {
	if ctx == nil {
		return nil
	}
	cs, _ := ctx.Value(mcpConnectionStateKey{}).(*mcpConnectionState)
	return cs
}

func (cs *mcpConnectionState) getSecurityContext() *pkgctx.SecurityContext {
	if cs == nil {
		return nil
	}
	return concurrency.WithRLocked(&cs.mu, func() *pkgctx.SecurityContext {
		return cs.secCtx
	})
}

func (cs *mcpConnectionState) setSecurityContext(secCtx *pkgctx.SecurityContext) {
	if cs == nil {
		return
	}
	concurrency.DoLocked(&cs.mu, func() {
		cs.secCtx = secCtx
	})
}

func (cs *mcpConnectionState) getClientID() string {
	if cs == nil {
		return emptyValue
	}
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	return cs.clientID
}

func (cs *mcpConnectionState) setClientID(clientID string) {
	if cs == nil {
		return
	}
	concurrency.DoLocked(&cs.mu, func() {
		cs.clientID = clientID
	})
}

func (cs *mcpConnectionState) setSessionID(sessionID string) {
	if cs == nil {
		return
	}
	concurrency.DoLocked(&cs.mu, func() {
		cs.sessionID = sessionID
	})
}

func (cs *mcpConnectionState) getSessionID() string {
	if cs == nil {
		return ""
	}
	return concurrency.WithRLocked(&cs.mu, func() string {
		return cs.sessionID
	})
}

func (cs *mcpConnectionState) getAllowedFormats() []string {
	if cs == nil {
		return nil
	}
	return concurrency.WithRLocked(&cs.mu, func() []string {
		if len(cs.allowedFormats) == 0 {
			return nil
		}
		out := make([]string, len(cs.allowedFormats))
		copy(out, cs.allowedFormats)
		return out
	})
}

func (cs *mcpConnectionState) setAllowedFormats(formats []string) {
	if cs == nil {
		return
	}
	concurrency.DoLocked(&cs.mu, func() {
		if len(formats) == 0 {
			cs.allowedFormats = nil
			return
		}
		copied := make([]string, len(formats))
		copy(copied, formats)
		cs.allowedFormats = copied
	})
}

func (cs *mcpConnectionState) getTLSConnectionState() *tls.ConnectionState {
	if cs == nil {
		return nil
	}
	return concurrency.WithRLocked(&cs.mu, func() *tls.ConnectionState {
		return cs.tlsState
	})
}

func (cs *mcpConnectionState) setTLSConnectionState(state *tls.ConnectionState) {
	if cs == nil {
		return
	}
	concurrency.DoLocked(&cs.mu, func() {
		cs.tlsState = state
	})
}

// ExtractActorContext extracts actor information (SecurityContext) from MCP request parameters
// if a "_meta" field is present. It returns a new context with the security context embedded,
// or the original context if no actor information is found.
func ExtractActorContext(ctx context.Context, params json.RawMessage) context.Context {
	if len(params) == 0 {
		return ctx
	}

	var paramsMap map[string]any
	if err := json.Unmarshal(params, &paramsMap); err != nil {
		return ctx
	}

	return ExtractActorContextFromArgs(ctx, paramsMap)
}

// ExtractActorContextFromArgs extracts actor information from a map of arguments.
func ExtractActorContextFromArgs(ctx context.Context, args map[string]any) context.Context {
	if args == nil {
		return ctx
	}

	metaRaw, exists := args["_meta"]
	if !exists {
		return ctx
	}

	metaMap, ok := metaRaw.(map[string]any)
	if !ok {
		return ctx
	}

	secCtx := InitializeSecurityContextFromMCP(metaMap)
	if secCtx != nil && secCtx.AccountID != "" {
		return pkgctx.WithSecurityContext(ctx, secCtx)
	}

	return ctx
}
