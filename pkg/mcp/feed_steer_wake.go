package mcp

import (
	"context"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
)

// DefaultFeedSteerMCPProbeTimeout bounds ActionRequired publish + events/list
// probes used by feed steer / feed serve (CRIT-COMMS-003, GH-3025).
// Sized at 3s so cold-start first-connection MCP initialize under heavy CAS load
// succeeds instead of timing out while repeat multi-client probes complete in <5ms.
const DefaultFeedSteerMCPProbeTimeout = 3 * time.Second

// ResolveDaemonTCP returns DefaultDaemonTCP when raw is empty/whitespace.
func ResolveDaemonTCP(raw string) string {
	addr := strings.TrimSpace(raw)
	if addr == "" {
		return DefaultDaemonTCP
	}
	return addr
}

// FeedSteerMCPWakeResult is the MCP interrupt evidence attached to PeerWakeOptions.
type FeedSteerMCPWakeResult struct {
	IPCDelivered      bool
	SubscriberCount   int
	SubscribersProbed bool
	PublishErr        error
	QueryErr          error
}

// ProbeFeedSteerMCPWake publishes ActionRequired and queries subscriber count.
// shared by CLI steer and HTTP serve.
func ProbeFeedSteerMCPWake(ctx context.Context, tcpAddr, message, agentID, eventID string, logger logging.Logger) FeedSteerMCPWakeResult {
	return ProbeFeedSteerMCPWakeWithTLS(ctx, tcpAddr, ClientTLSOptions{}, "", message, agentID, eventID, logger)
}

// ProbeFeedSteerMCPWakeWithTLS publishes ActionRequired and queries subscriber count over TCP or mTLS.
func ProbeFeedSteerMCPWakeWithTLS(
	ctx context.Context,
	tcpAddr string,
	tlsOpts ClientTLSOptions,
	projectRoot string,
	message string,
	agentID string,
	eventID string,
	logger logging.Logger,
) FeedSteerMCPWakeResult {
	addr := ResolveDaemonTCP(tcpAddr)
	out := FeedSteerMCPWakeResult{SubscriberCount: -1}
	if err := ValidateClientDialConfig(addr, tlsOpts); err != nil {
		out.PublishErr = err
		out.QueryErr = err
		return out
	}

	pd := NewProxyDaemon(addr, logger).WithTLS(tlsOpts)
	if projectRoot != "" && !tlsOpts.HasClientCert() {
		pd.SetProjectRoot(projectRoot)
	}

	pCtx, pCancel := context.WithTimeout(ctx, DefaultFeedSteerMCPProbeTimeout)
	out.PublishErr = pd.PublishDaemonEvent(pCtx, message, agentID, eventID)
	pCancel()
	if out.PublishErr == nil {
		out.IPCDelivered = true
	}

	qCtx, qCancel := context.WithTimeout(ctx, DefaultFeedSteerMCPProbeTimeout)
	n, qErr := pd.QueryEventsSubscriberCount(qCtx)
	qCancel()
	out.QueryErr = qErr
	if qErr == nil {
		out.SubscriberCount = n
		out.SubscribersProbed = true
	}
	return out
}
