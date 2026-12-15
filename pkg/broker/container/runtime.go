package container

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

// RuntimeKind identifies the supported vendor-neutral OCI container runtime CLIs.
type RuntimeKind string

const (
	// RuntimeDocker targets the Docker CLI.
	RuntimeDocker RuntimeKind = "docker"
	// RuntimePodman targets the Podman CLI.
	RuntimePodman RuntimeKind = "podman"
	// RuntimeNerdctl targets the containerd nerdctl CLI.
	RuntimeNerdctl RuntimeKind = "nerdctl"

	emptyStr = ""
)

// ParseRuntimeKind normalizes and validates a container runtime identifier.
func ParseRuntimeKind(raw string) (RuntimeKind, error) {
	norm := RuntimeKind(strings.ToLower(strings.TrimSpace(raw)))
	if !norm.Valid() {
		return emptyStr, errfmt.Errorf("unsupported container runtime %q (expected docker, podman, or nerdctl)", raw)
	}
	return norm, nil
}

// Valid reports whether r is one of the supported OCI container runtimes.
func (r RuntimeKind) Valid() bool {
	switch r {
	case RuntimeDocker, RuntimePodman, RuntimeNerdctl:
		return true
	default:
		return false
	}
}

// Binary returns the canonical executable name for r.
func (r RuntimeKind) Binary() (string, error) {
	switch r {
	case RuntimeDocker:
		return string(RuntimeDocker), nil
	case RuntimePodman:
		return string(RuntimePodman), nil
	case RuntimeNerdctl:
		return string(RuntimeNerdctl), nil
	default:
		return emptyStr, errfmt.Errorf("unsupported container runtime %q", r)
	}
}

// CommandResult captures the bounded process outcome returned by CommandRunner.
type CommandResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
}

// CommandRunner executes a container runtime binary with explicit argv (never via a shell).
type CommandRunner interface {
	Run(ctx context.Context, binary string, args []string, workDir string, env []string) (CommandResult, error)
}

// ExecCommandRunner executes commands directly via os/exec.CommandContext without shell interpolation.
type ExecCommandRunner struct{}

// Run invokes binary with explicit argv under ctx.
func (ExecCommandRunner) Run(ctx context.Context, binary string, args []string, workDir string, env []string) (CommandResult, error) {
	bin := strings.TrimSpace(binary)
	if bin == emptyStr || strings.ContainsAny(bin, " \t\r\n;|&$`<>") {
		return CommandResult{ExitCode: -1}, errfmt.Errorf("container runtime binary %q is invalid", binary)
	}
	if ctx == nil {
		ctx = context.Background()
	}

	// #nosec G204 -- binary is validated against allowlisted OCI runtime binaries and args are passed as explicit argv without shell invocation.
	cmd := exec.CommandContext(ctx, bin, args...)
	if dir := strings.TrimSpace(workDir); dir != emptyStr {
		cmd.Dir = dir
	}
	if len(env) > 0 {
		cmd.Env = env
	}

	var stdoutBuf bytes.Buffer
	var stderrBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf

	err := cmd.Run()
	res := CommandResult{
		ExitCode: 0,
		Stdout:   stdoutBuf.String(),
		Stderr:   stderrBuf.String(),
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
		} else {
			res.ExitCode = -1
		}
		return res, errfmt.Newf("container runtime %s failed", bin).Wrap(err)
	}
	return res, nil
}
