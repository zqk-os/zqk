package system

import (
	"context"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
)

const (
	supervisedDaemonNameAmbient = "ambient"
	overseerIPCActionStart      = "start"
	overseerIPCStartTimeout     = 3 * time.Second
)

// ensureSupervisedDaemonRegistry seeds the project-scoped overseer daemon registry
// without spawning an unsupervised standalone ambient daemon. If the project-scoped
// overseer is already running and ambient is desired-enabled, it asks the overseer
// to ensure ambient is running under unified supervision.
func ensureSupervisedDaemonRegistry(ctx context.Context, projectRoot string, logger logging.Logger) error {
	projectRoot = strings.TrimSpace(projectRoot)
	if projectRoot == "" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	reg := overseer.NewRegistry(overseer.DefaultRegistryPath(projectRoot))
	if err := reg.Load(); err != nil {
		return errfmt.Newf("seed overseer daemon registry").Wrap(err)
	}

	client := overseer.NewIPCClient(overseer.SocketPath(projectRoot))
	if !client.IsRunning() {
		if logger != nil {
			logging.Fluent(logger).Debug("Overseer daemon registry seeded; skipping standalone ambient spawn").
				String("project_root", projectRoot).
				Log()
		}
		return nil
	}

	spec, ok := reg.Get(supervisedDaemonNameAmbient)
	if !ok || spec == nil || spec.DesiredState != overseer.DesiredStateEnabled {
		return nil
	}

	reqCtx, cancel := context.WithTimeout(ctx, overseerIPCStartTimeout)
	defer cancel()
	resp, err := client.Send(reqCtx, overseer.IPCRequest{
		Action: overseerIPCActionStart,
		Target: supervisedDaemonNameAmbient,
	})
	if err != nil {
		return errfmt.Newf("ensure %s daemon via overseer", supervisedDaemonNameAmbient).Wrap(err)
	}
	if resp != nil && !resp.Success {
		return errfmt.Errorf("overseer failed to start %s daemon: %s", supervisedDaemonNameAmbient, resp.Error)
	}
	return nil
}
