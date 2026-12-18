package swarm

import (
	"context"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/tui"
)

type tuiSwarmPort struct{}

// NewTUIPort returns a SwarmStatusPort adapter backed by cmd/zqk/swarm.
func NewTUIPort() tui.SwarmStatusPort {
	return tuiSwarmPort{}
}

func (tuiSwarmPort) BuildSwarmStatus(ctx context.Context, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext) (map[string]any, error) {
	return BuildSwarmStatus(ctx, sp, sec)
}
