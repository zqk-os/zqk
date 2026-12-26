package feed

import (
	"context"
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type feedMCPClientTarget struct {
	tcpAddr  string
	tlsOpts  mcp.ClientTLSOptions
	explicit bool
}

func resolveFeedMCPTCP(raw string) string {
	return mcp.ResolveDaemonTCP(raw)
}

func resolveFeedMCPClientTarget(cmd *cobra.Command, flags *clipkg.FlagBag) (feedMCPClientTarget, error) {
	var rawTCP, certFlag, keyFlag, caFlag string
	tcpChanged := false
	if cmd != nil && cmd.Flags().Lookup("tcp") != nil {
		tcpChanged = cmd.Flags().Changed("tcp")
		if tcpChanged {
			rawTCP = strings.TrimSpace(flags.String(cmd, "tcp"))
		} else if def := strings.TrimSpace(cmd.Flags().Lookup("tcp").DefValue); def == "" {
			rawTCP = strings.TrimSpace(flags.String(cmd, "tcp"))
		}
	}
	if cmd != nil && cmd.Flags().Lookup("tls-cert") != nil {
		certFlag = strings.TrimSpace(flags.String(cmd, "tls-cert"))
	}
	if cmd != nil && cmd.Flags().Lookup("tls-key") != nil {
		keyFlag = strings.TrimSpace(flags.String(cmd, "tls-key"))
	}
	if cmd != nil && cmd.Flags().Lookup("tls-ca") != nil {
		caFlag = strings.TrimSpace(flags.String(cmd, "tls-ca"))
	}
	if err := flags.Err(); err != nil {
		return feedMCPClientTarget{}, err
	}

	tcpAddr := mcp.ResolveDaemonTCPWithEnv(rawTCP)
	tlsOpts := mcp.ResolveClientTLSOptions(certFlag, keyFlag, caFlag)
	explicit := tcpChanged || rawTCP != "" || strings.TrimSpace(zqkenv.MCPTCP().Get()) != "" || tlsOpts.Enabled()
	return feedMCPClientTarget{
		tcpAddr:  tcpAddr,
		tlsOpts:  tlsOpts,
		explicit: explicit,
	}, nil
}

func (t feedMCPClientTarget) strictRemoteOrTLS() bool {
	return t.tlsOpts.Enabled() || (t.tcpAddr != "" && !mcp.IsLoopbackAddr(t.tcpAddr))
}

func newFeedMCPProxyDaemon(tcpAddr string, tlsOpts mcp.ClientTLSOptions, projectRoot string, logger logging.Logger) *mcp.ProxyDaemon {
	addr := resolveFeedMCPTCP(tcpAddr)
	pd := mcp.NewProxyDaemon(addr, logger).WithTLS(tlsOpts)
	if projectRoot != "" && !tlsOpts.HasClientCert() {
		pd.SetProjectRoot(projectRoot)
	}
	return pd
}

func queryMCPSubscriberCount(ctx context.Context, tcpAddr string, logger logging.Logger) (int, error) {
	return queryMCPSubscriberCountWithTLS(ctx, tcpAddr, mcp.ClientTLSOptions{}, "", logger)
}

func queryMCPSubscriberCountWithTLS(ctx context.Context, tcpAddr string, tlsOpts mcp.ClientTLSOptions, projectRoot string, logger logging.Logger) (int, error) {
	pd := newFeedMCPProxyDaemon(tcpAddr, tlsOpts, projectRoot, logger)
	qCtx, cancel := context.WithTimeout(ctx, mcp.DefaultFeedSteerMCPProbeTimeout)
	defer cancel()
	return pd.QueryEventsSubscriberCount(qCtx)
}

func publishMCPDaemonEvent(ctx context.Context, tcpAddr, message, agentID, eventID string, logger logging.Logger) error {
	return publishMCPDaemonEventWithTLS(ctx, tcpAddr, mcp.ClientTLSOptions{}, "", message, agentID, eventID, logger)
}

func publishMCPDaemonEventWithTLS(ctx context.Context, tcpAddr string, tlsOpts mcp.ClientTLSOptions, projectRoot, message, agentID, eventID string, logger logging.Logger) error {
	pd := newFeedMCPProxyDaemon(tcpAddr, tlsOpts, projectRoot, logger)
	pCtx, cancel := context.WithTimeout(ctx, mcp.DefaultFeedSteerMCPProbeTimeout)
	defer cancel()
	return pd.PublishDaemonEvent(pCtx, message, agentID, eventID)
}
