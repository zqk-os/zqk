package feed

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/objects"
)

const (
	feedClientFlagServer       = "server"
	defaultRemoteHTTPTimeout   = 15 * time.Second
	maxRemoteHTTPResponseBytes = 2 << 20 // 2 MiB
)

type feedHTTPClientTarget struct {
	baseURL  string
	tlsOpts  mcp.ClientTLSOptions
	explicit bool
}

func resolveFeedClientTLSOptions(cmd *cobra.Command, flags *clipkg.FlagBag) (mcp.ClientTLSOptions, error) {
	var certFlag, keyFlag, caFlag string
	if cmd != nil {
		if cmd.Flags().Lookup("tls-cert") != nil {
			certFlag = strings.TrimSpace(flags.String(cmd, "tls-cert"))
		}
		if cmd.Flags().Lookup("tls-key") != nil {
			keyFlag = strings.TrimSpace(flags.String(cmd, "tls-key"))
		}
		if cmd.Flags().Lookup("tls-ca") != nil {
			caFlag = strings.TrimSpace(flags.String(cmd, "tls-ca"))
		}
	}
	if err := flags.Err(); err != nil {
		return mcp.ClientTLSOptions{}, err
	}
	return mcp.ResolveClientTLSOptions(certFlag, keyFlag, caFlag), nil
}

func resolveFeedHTTPClientTarget(cmd *cobra.Command, flags *clipkg.FlagBag) (feedHTTPClientTarget, error) {
	var serverURL string
	if cmd != nil && cmd.Flags().Lookup(feedClientFlagServer) != nil {
		serverURL = strings.TrimSpace(flags.String(cmd, feedClientFlagServer))
	}
	tlsOpts, err := resolveFeedClientTLSOptions(cmd, flags)
	if err != nil {
		return feedHTTPClientTarget{}, err
	}
	return feedHTTPClientTarget{
		baseURL:  strings.TrimRight(serverURL, "/"),
		tlsOpts:  tlsOpts,
		explicit: serverURL != "",
	}, nil
}

func dispatchRemoteOrLocalFeed(
	cmd *cobra.Command,
	remoteFn func(cmd *cobra.Command, flags *clipkg.FlagBag, target feedHTTPClientTarget) error,
	localFn func() error,
) error {
	var preFlags clipkg.FlagBag
	httpTarget, err := resolveFeedHTTPClientTarget(cmd, &preFlags)
	if err != nil {
		return err
	}
	if httpTarget.explicit {
		return remoteFn(cmd, &preFlags, httpTarget)
	}
	return localFn()
}

func executeRemotePeerEventPost(
	cmd *cobra.Command,
	flags *clipkg.FlagBag,
	httpTarget feedHTTPClientTarget,
	opName string,
	endpoint string,
	buildPayload func(p peerEventFlags) (map[string]any, error),
) error {
	p, err := parsePeerEventFlags(cmd, flags)
	if err != nil {
		return err
	}
	if strings.TrimSpace(p.message) == "" {
		return errfmt.Errorf("missing required parameter: message")
	}
	payload, err := buildPayload(p)
	if err != nil {
		return err
	}
	resp, err := doRemoteFeedJSON(cmd.Context(), httpTarget, http.MethodPost, endpoint, payload)
	if err != nil {
		return errfmt.Newf("%s", opName).Wrap(err)
	}
	return cli.FormatOutput(cmd, resp)
}

func (t feedHTTPClientTarget) buildHTTPClient() (*http.Client, string, error) {
	u, err := url.Parse(t.baseURL)
	if err != nil {
		return nil, "", errfmt.Newf("invalid --server URL %q", t.baseURL).Wrap(err)
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return nil, "", errfmt.Errorf("invalid --server URL %q: scheme must be http or https", t.baseURL)
	}
	if strings.TrimSpace(u.Host) == "" {
		return nil, "", errfmt.Errorf("invalid --server URL %q: host is required", t.baseURL)
	}
	hostPort := u.Host
	if _, _, splitErr := net.SplitHostPort(hostPort); splitErr != nil {
		defaultPort := "80"
		if scheme == "https" {
			defaultPort = "443"
		}
		hostPort = net.JoinHostPort(strings.Trim(u.Hostname(), "[]"), defaultPort)
	}
	if scheme == "http" && !mcp.IsLoopbackAddr(hostPort) {
		return nil, "", errfmt.Errorf("refusing plain HTTP --server %q for non-loopback host; use https:// with mTLS", t.baseURL)
	}
	if scheme == "http" && t.tlsOpts.Enabled() {
		return nil, "", errfmt.Errorf("TLS flags (--tls-cert/--tls-key/--tls-ca) require an https:// --server URL, got %q", t.baseURL)
	}

	var tlsCfg *tls.Config
	if scheme == "https" {
		tlsCfg, err = t.tlsOpts.BuildTLSConfig(hostPort)
		if err != nil {
			return nil, "", err
		}
		if tlsCfg == nil {
			// Loopback https:// without explicit TLS options still uses TLS 1.3.
			tlsCfg = &tls.Config{MinVersion: tls.VersionTLS13}
		}
	}
	tr := &http.Transport{TLSClientConfig: tlsCfg}
	client := &http.Client{
		Transport: tr,
		Timeout:   defaultRemoteHTTPTimeout,
	}
	return client, strings.TrimRight(u.String(), "/"), nil
}

func doRemoteFeedJSON(ctx context.Context, target feedHTTPClientTarget, method, path string, body any) (map[string]any, error) {
	client, baseURL, err := target.buildHTTPClient()
	if err != nil {
		return nil, err
	}
	if tr, ok := client.Transport.(*http.Transport); ok && tr != nil {
		defer tr.CloseIdleConnections()
	}

	var reqBody io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, errfmt.Newf("marshal remote feed request").Wrap(err)
		}
		reqBody = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, baseURL+path, reqBody)
	if err != nil {
		return nil, errfmt.Newf("build remote feed request").Wrap(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, errfmt.Newf("remote feed %s %s", method, path).Wrap(err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxRemoteHTTPResponseBytes))
	if err != nil {
		return nil, errfmt.Newf("read remote feed response").Wrap(err)
	}
	var parsed map[string]any
	var parseErr error
	if len(bytes.TrimSpace(raw)) > 0 {
		parseErr = json.Unmarshal(raw, &parsed)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errMsg := strings.TrimSpace(string(raw))
		if msg := strings.TrimSpace(objects.GetString(parsed, "error")); msg != "" {
			errMsg = msg
		}
		return nil, errfmt.Errorf("remote feed %s %s returned HTTP %d: %s", method, path, resp.StatusCode, errMsg)
	}
	if parseErr != nil {
		return nil, errfmt.Newf("decode remote feed response").Wrap(parseErr)
	}
	if parsed == nil {
		parsed = map[string]any{}
	}
	return parsed, nil
}
