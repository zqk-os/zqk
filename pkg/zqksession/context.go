package zqksession

import (
	"context"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
)

type sessionIDKey struct{}

// GetIDFromContext returns the session ID attached to ctx.
func GetIDFromContext(ctx context.Context) string {
	return pkgctx.GetSessionID(ctx)
}

// WithID attaches sessionID to ctx.
func WithID(ctx context.Context, sessionID string) context.Context {
	return pkgctx.WithSessionID(ctx, sessionID)
}
