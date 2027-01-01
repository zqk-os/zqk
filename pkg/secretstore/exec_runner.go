package secretstore

import (
	"context"
	"strings"

	"github.com/zqk-os/zqk/pkg/execwrap"
)

// CmdRunner abstracts external OS CLI execution so keychain backends use
// pkg/execwrap in production and deterministic fakes in unit tests.
type CmdRunner interface {
	Run(ctx context.Context, stdin string, name string, args ...string) (stdout, stderr string, err error)
}

type execwrapRunner struct{}

func (execwrapRunner) Run(ctx context.Context, stdin string, name string, args ...string) (string, string, error) {
	cmd := execwrap.CommandContext(ctx, name, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	return execwrap.RunWithBuffers(cmd)
}
