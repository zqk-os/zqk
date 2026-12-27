package agent

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/ossharness"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const launchServerPollInterval = 500 * time.Millisecond

// launchStartOllamaServer starts the installed `ollama serve`. Tests replace it.
var launchStartOllamaServer = startOllamaServe

// discoverLaunchTarget health-checks the endpoint and selects a tools-capable model.
// With --start-server, a down local Ollama endpoint is started and polled until it
// answers or the probe timeout expires; every other failure fails closed.
func discoverLaunchTarget(ctx context.Context, projectRoot string, target ossharness.Target, opts launchOptions) (ossharness.HealthReport, bool, error) {
	probeCtx, cancel := context.WithTimeout(ctx, opts.probeTimeout)
	defer cancel()
	prober := ossharness.NewProber(opts.probeTimeout)
	discover := ossharness.DiscoverOptions{Warm: opts.warm}

	report, err := ossharness.Discover(probeCtx, prober, target, discover)
	if err == nil || !opts.startServer || !errors.Is(err, ossharness.ErrEndpointUnreachable) {
		return report, false, err
	}
	if target.Provider != ossharness.ProviderOllama || !isLoopbackEndpoint(target.Endpoint) {
		return report, false, errfmt.Newf("--start-server only starts a local Ollama endpoint; %s must already be running", target.Endpoint).Wrap(err)
	}
	if startErr := launchStartOllamaServer(projectRoot, target.Endpoint); startErr != nil {
		return report, false, startErr
	}
	report, err = waitForLaunchEndpoint(probeCtx, prober, target, discover)
	return report, true, err
}

func waitForLaunchEndpoint(ctx context.Context, prober *ossharness.Prober, target ossharness.Target, opts ossharness.DiscoverOptions) (ossharness.HealthReport, error) {
	ticker := time.NewTicker(launchServerPollInterval)
	defer ticker.Stop()
	for {
		report, err := ossharness.Discover(ctx, prober, target, opts)
		if err == nil || !errors.Is(err, ossharness.ErrEndpointUnreachable) {
			return report, err
		}
		select {
		case <-ctx.Done():
			return report, errfmt.Newf("started ollama serve but %s did not become healthy before --probe-timeout (fail-closed)", target.Endpoint).Wrap(err)
		case <-ticker.C:
		}
	}
}

func isLoopbackEndpoint(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil {
		return false
	}
	host := u.Hostname()
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// startOllamaServe starts the operator's installed ollama binary in its own process
// group and leaves it running; zqk never installs ollama or downloads models.
func startOllamaServe(projectRoot, endpoint string) error {
	bin, err := exec.LookPath("ollama")
	if err != nil {
		return errfmt.Errorf("--start-server: ollama is not installed on PATH; install it yourself (zqk never installs runtimes or downloads models)")
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return errfmt.Newf("--start-server: invalid endpoint %s", endpoint).Wrap(err)
	}
	logDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.LogsDir, "agent-launch")
	if err := fileutil.EnsureDir(logDir); err != nil {
		return errfmt.Newf("--start-server: create %s", logDir).Wrap(err)
	}
	logPath := filepath.Join(logDir, "ollama-serve.log")
	logFile, err := fileutil.OpenAppend(logPath)
	if err != nil {
		return errfmt.Newf("--start-server: open %s", logPath).Wrap(err)
	}
	defer func() {
		if closeErr := logFile.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
	}()

	serve := execwrap.Command(bin, "serve")
	serve.Env = append(os.Environ(), "OLLAMA_HOST="+u.Host)
	serve.Stdout, serve.Stderr = logFile, logFile
	execwrap.SetProcessGroup(serve)
	if err := serve.Start(); err != nil {
		return errfmt.Newf("--start-server: start %s serve", bin).Wrap(err)
	}
	return serve.Process.Release()
}
