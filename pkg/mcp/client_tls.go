package mcp

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const defaultClientDialTimeout = 5 * time.Second

// ClientTLSOptions configures TLS / mutual TLS client authentication when dialing an MCP TCP daemon.
type ClientTLSOptions struct {
	CertFile string
	KeyFile  string
	CAFile   string
}

// Normalized returns a copy with surrounding whitespace trimmed from all paths.
func (o ClientTLSOptions) Normalized() ClientTLSOptions {
	return ClientTLSOptions{
		CertFile: strings.TrimSpace(o.CertFile),
		KeyFile:  strings.TrimSpace(o.KeyFile),
		CAFile:   strings.TrimSpace(o.CAFile),
	}
}

// Enabled reports whether any TLS / mTLS client option is configured.
func (o ClientTLSOptions) Enabled() bool {
	n := o.Normalized()
	return n.CertFile != "" || n.KeyFile != "" || n.CAFile != ""
}

// HasClientCert reports whether both a client certificate and private key are configured.
func (o ClientTLSOptions) HasClientCert() bool {
	n := o.Normalized()
	return n.CertFile != "" && n.KeyFile != ""
}

// HasFullMTLS reports whether client certificate, client key, and CA bundle are all configured.
func (o ClientTLSOptions) HasFullMTLS() bool {
	n := o.Normalized()
	return n.CertFile != "" && n.KeyFile != "" && n.CAFile != ""
}

// ResolveDaemonTCPWithEnv resolves the MCP daemon TCP address using explicit flag value,
// then ZQK_MCP_TCP environment fallback, then DefaultDaemonTCP.
func ResolveDaemonTCPWithEnv(flagValue string) string {
	if addr := strings.TrimSpace(flagValue); addr != "" {
		return addr
	}
	if envAddr := strings.TrimSpace(zqkenv.MCPTCP().Get()); envAddr != "" {
		return envAddr
	}
	return DefaultDaemonTCP
}

// ResolveClientTLSOptions resolves client TLS/mTLS file paths with CLI flag precedence over
// ZQK_MCP_TLS_CERT, ZQK_MCP_TLS_KEY, and ZQK_MCP_TLS_CA environment variables.
func ResolveClientTLSOptions(certFlag, keyFlag, caFlag string) ClientTLSOptions {
	resolve := func(flagVal string, env zqkenv.EnvVar) string {
		if trimmed := strings.TrimSpace(flagVal); trimmed != "" {
			return trimmed
		}
		return strings.TrimSpace(env.Get())
	}
	return ClientTLSOptions{
		CertFile: resolve(certFlag, zqkenv.MCPTLSCert()),
		KeyFile:  resolve(keyFlag, zqkenv.MCPTLSKey()),
		CAFile:   resolve(caFlag, zqkenv.MCPTLSCA()),
	}
}

// ValidateClientDialConfig validates tcpAddr and TLS/mTLS options fail-closed before dialing.
func ValidateClientDialConfig(tcpAddr string, opts ClientTLSOptions) error {
	_, err := opts.BuildTLSConfig(tcpAddr)
	return err
}

// BuildTLSConfig validates client TLS/mTLS options against tcpAddr and returns a TLS 1.3
// client configuration when TLS/mTLS is enabled, or (nil, nil) for plaintext loopback TCP.
// Non-loopback addresses without full mTLS credentials, partial cert/key pairs, or unreadable/invalid
// PEM files always fail closed with an actionable error.
func (o ClientTLSOptions) BuildTLSConfig(tcpAddr string) (*tls.Config, error) {
	addr := strings.TrimSpace(tcpAddr)
	if addr == "" {
		return nil, errfmt.Errorf("MCP daemon TCP address is empty")
	}
	host, port, splitErr := net.SplitHostPort(addr)
	if splitErr != nil || strings.TrimSpace(host) == "" || strings.TrimSpace(port) == "" {
		return nil, errfmt.Errorf("invalid MCP daemon TCP address %q (expected host:port)", addr)
	}

	opts := o.Normalized()
	if (opts.CertFile != "") != (opts.KeyFile != "") {
		return nil, errfmt.Errorf(
			"both --tls-cert (%s) and --tls-key (%s) are required for mTLS client authentication",
			zqkenv.MCPTLSCert().Key,
			zqkenv.MCPTLSKey().Key,
		)
	}

	if !IsLoopbackAddr(addr) && !opts.HasFullMTLS() {
		return nil, errfmt.Errorf(
			"remote MCP TCP address %q requires mutual TLS credentials: set --tls-cert (%s), --tls-key (%s), and --tls-ca (%s)",
			addr,
			zqkenv.MCPTLSCert().Key,
			zqkenv.MCPTLSKey().Key,
			zqkenv.MCPTLSCA().Key,
		)
	}

	if !opts.Enabled() {
		return nil, nil
	}

	tlsCfg := &tls.Config{
		MinVersion: tls.VersionTLS13,
		ServerName: strings.Trim(strings.TrimSpace(host), "[]"),
	}

	if opts.HasClientCert() {
		cert, err := tls.LoadX509KeyPair(opts.CertFile, opts.KeyFile)
		if err != nil {
			return nil, errfmt.Newf("load MCP client TLS key pair (%s, %s)", opts.CertFile, opts.KeyFile).Wrap(err)
		}
		tlsCfg.Certificates = []tls.Certificate{cert}
	}

	if opts.CAFile != "" {
		caPEM, err := fileutil.ReadFile(opts.CAFile)
		if err != nil {
			return nil, errfmt.Newf("read MCP TLS CA certificate %q", opts.CAFile).Wrap(err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, errfmt.Errorf("parse MCP TLS CA certificate %q: no valid PEM certificates found", opts.CAFile)
		}
		tlsCfg.RootCAs = pool
	}

	return tlsCfg, nil
}

// DialTCP dials an MCP TCP daemon with fail-closed TLS/mTLS enforcement using the default timeout.
func DialTCP(ctx context.Context, tcpAddr string, opts ClientTLSOptions) (net.Conn, error) {
	return DialTCPWithTimeout(ctx, tcpAddr, defaultClientDialTimeout, opts)
}

// DialTCPWithTimeout dials an MCP TCP daemon with fail-closed TLS/mTLS enforcement.
func DialTCPWithTimeout(ctx context.Context, tcpAddr string, timeout time.Duration, opts ClientTLSOptions) (net.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	tlsCfg, err := opts.BuildTLSConfig(tcpAddr)
	if err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = defaultClientDialTimeout
	}
	netDialer := &net.Dialer{Timeout: timeout}
	if tlsCfg == nil {
		return netDialer.DialContext(ctx, "tcp", tcpAddr)
	}
	tlsDialer := &tls.Dialer{
		NetDialer: netDialer,
		Config:    tlsCfg,
	}
	return tlsDialer.DialContext(ctx, "tcp", tcpAddr)
}
