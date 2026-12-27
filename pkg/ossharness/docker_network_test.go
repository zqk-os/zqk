package ossharness_test

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/ossharness"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// dockerNetworkEnv opts into the docker-backed network endpoint test. It uses the
// locally cached python image and never pulls.
const (
	dockerNetworkEnv   = "ZQK_TEST_OSS_DOCKER"
	dockerNetworkImage = "python:3.12-slim"
	dockerNetworkToken = "docker-test-token"
)

const dockerFakeServer = `
import json
from http.server import BaseHTTPRequestHandler, HTTPServer

class H(BaseHTTPRequestHandler):
    def _send(self, code, body):
        raw = json.dumps(body).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def _authorized(self):
        if self.headers.get("Authorization") == "Bearer %s":
            return True
        self._send(401, {"error": "unauthorized"})
        return False

    def do_GET(self):
        if self._authorized():
            self._send(200, {"object": "list", "data": [{"id": "net-coder:14b", "object": "model"}]})

    def do_POST(self):
        length = int(self.headers.get("Content-Length", 0))
        self.rfile.read(length)
        if self._authorized():
            self._send(200, {"choices": [{"index": 0, "finish_reason": "stop",
                                          "message": {"role": "assistant", "content": "pong"}}]})

    def log_message(self, *args):
        pass

HTTPServer(("0.0.0.0", 8000), H).serve_forever()
`

func TestDiscover_DockerNetworkEndpoint(t *testing.T) {
	if zqkenv.Get(dockerNetworkEnv).OrDefault("") != "1" {
		t.Skipf("set %s=1 to run the docker-backed network endpoint test", dockerNetworkEnv)
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	name := fmt.Sprintf("zqk-oss-harness-%d", time.Now().UnixNano())
	run := testkit.ManagedCommand(t, ctx, "docker", "run", "--rm", "-d", "--pull=never", "--name", name,
		"-p", "127.0.0.1::8000", dockerNetworkImage, "python", "-c", fmt.Sprintf(dockerFakeServer, dockerNetworkToken))
	if out, err := run.CombinedOutput(); err != nil {
		t.Skipf("cannot start %s locally (no pull is attempted): %v: %s", dockerNetworkImage, err, out)
	}
	t.Cleanup(func() {
		rm := testkit.ManagedCommand(t, context.Background(), "docker", "rm", "-f", name)
		if out, err := rm.CombinedOutput(); err != nil {
			t.Logf("docker rm -f %s: %v: %s", name, err, out)
		}
	})
	portOut, err := testkit.ManagedCommand(t, ctx, "docker", "port", name, "8000").Output()
	if err != nil {
		t.Fatalf("docker port: %v", err)
	}
	hostPort := strings.TrimSpace(strings.SplitN(string(portOut), "\n", 2)[0])

	root, apiBase, err := ossharness.ResolveEndpoint(ossharness.ProviderOpenAICompatible, "http://"+hostPort+"/v1", "")
	if err != nil {
		t.Fatalf("ResolveEndpoint: %v", err)
	}
	target := ossharness.Target{Provider: ossharness.ProviderOpenAICompatible, Endpoint: root, APIBaseURL: apiBase}
	prober := ossharness.NewProber(5 * time.Second)

	if _, err := waitForDockerEndpoint(ctx, prober, target); !errors.Is(err, ossharness.ErrEndpointUnauthorized) {
		t.Fatalf("keyless probe err = %v, want ErrEndpointUnauthorized", err)
	}
	target.APIKey = dockerNetworkToken
	report, err := waitForDockerEndpoint(ctx, prober, target)
	if err != nil {
		t.Fatalf("Discover over the docker network: %v", err)
	}
	if report.Model != "net-coder:14b" || !report.Warmed {
		t.Fatalf("report = %+v, want warmed net-coder:14b", report)
	}
}

func waitForDockerEndpoint(ctx context.Context, prober *ossharness.Prober, target ossharness.Target) (ossharness.HealthReport, error) {
	for {
		report, err := ossharness.Discover(ctx, prober, target, ossharness.DiscoverOptions{Warm: true})
		if !errors.Is(err, ossharness.ErrEndpointUnreachable) || ctx.Err() != nil {
			return report, err
		}
		select {
		case <-ctx.Done():
			return report, err
		case <-time.After(300 * time.Millisecond):
		}
	}
}
