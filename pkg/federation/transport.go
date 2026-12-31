package federation

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/zqkenv"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
)

// Transport defines the communication channel for federation protocols.
type Transport interface {
	// SendHandshake sends a handshake request to a remote endpoint.
	SendHandshake(ctx context.Context, endpoint string, req HandshakeRequest) (*HandshakeResponse, error)

	// SendHeartbeat sends a heartbeat signal to a remote endpoint.
	SendHeartbeat(ctx context.Context, endpoint string, kernelID string) error

	// ExecuteTool calls a specialized tool on a remote kernel using the MCP protocol.
	ExecuteTool(ctx context.Context, endpoint string, toolName string, arguments map[string]any) (json.RawMessage, error)
}

var (
	defaultTransportMu sync.RWMutex
	defaultTransport   Transport
)

// SetDefaultTransport allows application-level injection of the preferred mesh transport.
func SetDefaultTransport(t Transport) {
	defaultTransportMu.Lock()
	defer defaultTransportMu.Unlock()
	defaultTransport = t
}

// GetDefaultTransport returns the configured transport, falling back to LocalCLITransport.
func GetDefaultTransport() Transport {
	defaultTransportMu.RLock()
	t := defaultTransport
	defaultTransportMu.RUnlock()
	if t != nil {
		return t
	}
	return NewLocalCLITransport("")
}

// LocalCLITransport implements Transport by executing the local 'zqk' binary.
// This is used for simulation, testing, and in-process kernel federation.
type LocalCLITransport struct {
	// BinaryPath is the path to the zqk binary. Defaults to zqkenv.Bin().Get().
	BinaryPath string
}

// NewLocalCLITransport creates a new LocalCLITransport.
func NewLocalCLITransport(binaryPath string) *LocalCLITransport {
	if binaryPath == "" {
		binaryPath = zqkenv.Bin().Get()
	}
	return &LocalCLITransport{
		BinaryPath: binaryPath,
	}
}

func (t *LocalCLITransport) SendHandshake(ctx context.Context, endpoint string, req HandshakeRequest) (*HandshakeResponse, error) {
	trimmed := strings.TrimSpace(endpoint)
	if strings.Contains(trimmed, "://") {
		return sendRemoteHandshake(ctx, trimmed, req)
	}

	reqBytes, err := json.Marshal(req)
	if err != nil {
		return nil, errfmt.Newf("failed to marshal handshake request").Wrap(err)
	}

	// Local directory simulation: Execute system federate handshake locally.
	cmd := execwrap.CommandContext(ctx, t.BinaryPath, "system", "federate", "handshake", string(reqBytes), "--format", "json")
	cmd.Env = os.Environ()
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, errfmt.Newf("remote handshake simulation failed: %s\nOutput:\n%s", err, string(output)).Wrap(err)
	}

	var resp HandshakeResponse
	if err := json.Unmarshal(output, &resp); err != nil {
		return nil, errfmt.Newf("failed to parse simulated handshake response").Wrap(err)
	}

	return &resp, nil
}

func sendRemoteHandshake(ctx context.Context, endpoint string, req HandshakeRequest) (*HandshakeResponse, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, errfmt.Newf("invalid peer endpoint URL %q", endpoint).Wrap(err)
	}

	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		if strings.TrimSpace(u.Host) == "" {
			return nil, errfmt.Errorf("invalid peer endpoint URL %q: missing host", endpoint)
		}
		targetURL := endpoint
		if u.Path == "" || u.Path == "/" {
			u.Path = "/federation/handshake"
			targetURL = u.String()
		}
		reqBytes, mErr := json.Marshal(req)
		if mErr != nil {
			return nil, errfmt.Newf("failed to marshal handshake request").Wrap(mErr)
		}
		httpReq, rErr := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(reqBytes))
		if rErr != nil {
			return nil, errfmt.Newf("failed to build handshake HTTP request").Wrap(rErr)
		}
		httpReq.Header.Set("Content-Type", "application/json")
		client := &http.Client{Timeout: 10 * time.Second}
		httpResp, doErr := client.Do(httpReq)
		if doErr != nil {
			return nil, errfmt.Newf("failed to connect to peer %s", endpoint).Wrap(doErr)
		}
		defer func() {
			if closeErr := httpResp.Body.Close(); closeErr != nil {
				logging.LogSwallowedError(closeErr)
			}
		}()

		body, readErr := io.ReadAll(io.LimitReader(httpResp.Body, 1<<20))
		if readErr != nil {
			return nil, errfmt.Newf("failed to read handshake response from %s", endpoint).Wrap(readErr)
		}
		if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
			return nil, errfmt.Errorf("peer %s rejected handshake with HTTP %d: %s", endpoint, httpResp.StatusCode, strings.TrimSpace(string(body)))
		}
		var resp HandshakeResponse
		if uErr := json.Unmarshal(body, &resp); uErr != nil {
			return nil, errfmt.Newf("invalid handshake response from peer %s", endpoint).Wrap(uErr)
		}
		return validateRemoteHandshakeResponse(endpoint, &resp)

	case "tcp":
		addr := strings.TrimSpace(u.Host)
		if addr == "" {
			return nil, errfmt.Errorf("invalid tcp peer endpoint %q: missing host:port", endpoint)
		}
		dialer := net.Dialer{Timeout: 5 * time.Second}
		conn, dErr := dialer.DialContext(ctx, "tcp", addr)
		if dErr != nil {
			return nil, errfmt.Newf("failed to connect to tcp peer %s", addr).Wrap(dErr)
		}
		defer func() {
			if closeErr := conn.Close(); closeErr != nil {
				logging.LogSwallowedError(closeErr)
			}
		}()
		if dlErr := conn.SetDeadline(time.Now().Add(10 * time.Second)); dlErr != nil {
			return nil, errfmt.Newf("failed to set handshake deadline for tcp peer %s", addr).Wrap(dlErr)
		}

		reqBytes, mErr := json.Marshal(req)
		if mErr != nil {
			return nil, errfmt.Newf("failed to marshal handshake request").Wrap(mErr)
		}
		reqBytes = append(reqBytes, '\n')
		if _, wErr := conn.Write(reqBytes); wErr != nil {
			return nil, errfmt.Newf("failed to send handshake to tcp peer %s", addr).Wrap(wErr)
		}
		line, rErr := bufio.NewReader(io.LimitReader(conn, 1<<20)).ReadBytes('\n')
		if rErr != nil && len(line) == 0 {
			return nil, errfmt.Newf("failed to read handshake response from tcp peer %s", addr).Wrap(rErr)
		}
		var resp HandshakeResponse
		if uErr := json.Unmarshal(bytes.TrimSpace(line), &resp); uErr != nil {
			return nil, errfmt.Newf("invalid handshake response from tcp peer %s", addr).Wrap(uErr)
		}
		return validateRemoteHandshakeResponse(endpoint, &resp)

	default:
		return nil, errfmt.Errorf("unsupported peer endpoint scheme %q (expected http, https, or tcp)", u.Scheme)
	}
}

func validateRemoteHandshakeResponse(endpoint string, resp *HandshakeResponse) (*HandshakeResponse, error) {
	if resp == nil {
		return nil, errfmt.Errorf("empty handshake response from peer %s", endpoint)
	}
	if !resp.Accepted {
		return resp, nil
	}
	if strings.TrimSpace(resp.KernelID) == "" {
		return nil, errfmt.Errorf("peer %s returned accepted handshake without kernel_id", endpoint)
	}
	if strings.TrimSpace(resp.PublicKey) == "" {
		return nil, errfmt.Errorf("peer %s returned accepted handshake without public_key", endpoint)
	}
	return resp, nil
}

func (t *LocalCLITransport) SendHeartbeat(ctx context.Context, endpoint string, kernelID string) error {
	// Simulation: No-op for now.
	return nil
}

func (t *LocalCLITransport) ExecuteTool(ctx context.Context, endpoint string, toolName string, arguments map[string]any) (json.RawMessage, error) {
	// Simulation: Execute zqk command locally based on tool name
	// This is a proof-of-concept for the Federated Execute model.

	// Map MCP tool names to CLI commands
	var cmdArgs []string
	switch toolName {
	case "object_list":
		kind, _ := arguments[objects.FieldKeyKind].(string)
		kind = strings.TrimSpace(kind)
		if kind == "" || strings.HasPrefix(kind, "-") {
			return nil, errfmt.Errorf("invalid object_list kind argument: %q", kind)
		}
		cmdArgs = []string{"object", "list", kind, "--format", "json"}
		// Map filters deterministically if any
		if filters, ok := arguments["filters"].(map[string]any); ok && len(filters) > 0 {
			keys := make([]string, 0, len(filters))
			for k := range filters {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				if strings.TrimSpace(k) == "" || strings.HasPrefix(strings.TrimSpace(k), "-") {
					return nil, errfmt.Errorf("invalid object_list filter key: %q", k)
				}
				cmdArgs = append(cmdArgs, "--filter", fmt.Sprintf("%s=%v", k, filters[k]))
			}
		}
	case "object_read":
		id, _ := arguments[objects.FieldKeyID].(string)
		id = strings.TrimSpace(id)
		if id == "" || strings.HasPrefix(id, "-") {
			return nil, errfmt.Errorf("invalid object_read id argument: %q", id)
		}
		cmdArgs = []string{"object", "get", id, "--format", "json"}
	default:
		return nil, errfmt.Errorf("unsupported mesh tool: %s", toolName)
	}

	cmd := execwrap.CommandContext(ctx, t.BinaryPath, cmdArgs...)
	// In simulation, endpoint IS the project root path
	if endpoint != "" {
		cmd.Env = append(os.Environ(), zqkenv.ProjectRoot().Name()+"="+endpoint)
	}
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, errfmt.Newf("remote tool execution simulation failed: %s (args: %v)", err, cmdArgs).Wrap(err)
	}

	// Wrap output in RawMessage to mimic MCP response
	return json.RawMessage(output), nil
}
