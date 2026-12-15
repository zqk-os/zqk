package container

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/zqk-os/zqk/pkg/broker"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/guard"
)

// Config configures a vendor-neutral ContainerRuntimeAdapter.
type Config struct {
	// Runtime selects the underlying OCI CLI driver (docker, podman, or nerdctl).
	// Defaults to RuntimeDocker when empty.
	Runtime RuntimeKind
	// BinaryPath optionally overrides the executable path for Runtime.
	BinaryPath string
	// Runner executes container runtime commands with explicit argv. Defaults to ExecCommandRunner.
	Runner CommandRunner
	// RequireDigest enforces @sha256:<64 hex> image references. Defaults to true when nil (fail-closed).
	RequireDigest *bool
	// AllowedRegistries restricts image pulls/runs/builds to the listed registry hosts.
	AllowedRegistries []string
	// AllowedBindRoots restricts all bind mounts (and build contexts when set) to these root directories.
	AllowedBindRoots []string
}

// BoolPtr returns a pointer to v for Config.RequireDigest.
func BoolPtr(v bool) *bool {
	return &v
}

// DefaultConfig returns a fail-closed Config for the given runtime.
func DefaultConfig(runtime RuntimeKind) Config {
	return Config{
		Runtime:       runtime,
		RequireDigest: BoolPtr(true),
		Runner:        ExecCommandRunner{},
	}
}

func (c Config) requireDigestEnabled() bool {
	if c.RequireDigest == nil {
		return true
	}
	return *c.RequireDigest
}

// ContainerRuntimeAdapter implements broker.CapabilityAdapter for vendor-neutral
// container.pull, container.build, and container.run operations across Docker, Podman, and nerdctl.
type ContainerRuntimeAdapter struct {
	capability string
	cfg        Config
	binary     string
	runner     CommandRunner
}

// Compile-time interface assertion.
var _ broker.CapabilityAdapter = (*ContainerRuntimeAdapter)(nil)

// NewAdapter constructs a ContainerRuntimeAdapter bound to one canonical container capability.
func NewAdapter(capability string, cfg Config) (*ContainerRuntimeAdapter, error) {
	capName := strings.TrimSpace(capability)
	if !isSupportedCapability(capName) {
		return nil, errfmt.Errorf("container adapter: unsupported capability %q", capability)
	}

	rt := cfg.Runtime
	if strings.TrimSpace(string(rt)) == emptyStr {
		rt = RuntimeDocker
	} else {
		parsed, err := ParseRuntimeKind(string(rt))
		if err != nil {
			return nil, errfmt.Newf("container adapter").Wrap(err)
		}
		rt = parsed
	}

	binary := strings.TrimSpace(cfg.BinaryPath)
	if binary == emptyStr {
		defaultBin, err := rt.Binary()
		if err != nil {
			return nil, err
		}
		binary = defaultBin
	} else if strings.ContainsAny(binary, " \t\r\n;|&$`<>") {
		return nil, errfmt.Errorf("container adapter: invalid binary path %q", binary)
	}

	runner := cfg.Runner
	if runner == nil {
		runner = ExecCommandRunner{}
	}

	normalizedCfg := cfg
	normalizedCfg.Runtime = rt
	normalizedCfg.BinaryPath = binary
	normalizedCfg.Runner = runner

	return &ContainerRuntimeAdapter{
		capability: capName,
		cfg:        normalizedCfg,
		binary:     binary,
		runner:     runner,
	}, nil
}

// RegisterAll constructs and registers container.pull, container.build, and container.run
// adapters on the provided PrivilegedBroker.
func RegisterAll(b *broker.PrivilegedBroker, cfg Config) error {
	if b == nil {
		return errfmt.Errorf("container adapter: privileged broker is required")
	}
	caps := []string{
		CapabilityContainerPull,
		CapabilityContainerBuild,
		CapabilityContainerRun,
	}
	for _, capName := range caps {
		adapter, err := NewAdapter(capName, cfg)
		if err != nil {
			return err
		}
		if err := b.RegisterAdapter(adapter); err != nil {
			return err
		}
	}
	return nil
}

// Capability returns the canonical capability handled by this adapter.
func (a *ContainerRuntimeAdapter) Capability() string {
	if a == nil {
		return emptyStr
	}
	return a.capability
}

// Runtime returns the configured OCI runtime kind.
func (a *ContainerRuntimeAdapter) Runtime() RuntimeKind {
	if a == nil {
		return emptyStr
	}
	return a.cfg.Runtime
}

// ValidateConstraints enforces broker constraints plus unconditional container security guardrails.
func (a *ContainerRuntimeAdapter) ValidateConstraints(req broker.BrokerRequest, constraints map[string]any) error {
	if a == nil {
		return errfmt.Errorf("container adapter is nil")
	}
	return validateContainerPolicy(a.capability, a.cfg, req, constraints)
}

// Execute re-validates policy fail-closed, constructs explicit runtime argv with request-ID labels,
// and executes the operation via the configured CommandRunner.
func (a *ContainerRuntimeAdapter) Execute(ctx context.Context, req broker.BrokerRequest, grant guard.CapabilityGrant) (broker.AdapterOutput, error) {
	if a == nil {
		return broker.AdapterOutput{ExitCode: -1}, errfmt.Errorf("container adapter is nil")
	}
	if err := validateContainerPolicy(a.capability, a.cfg, req, grant.Constraints); err != nil {
		return broker.AdapterOutput{ExitCode: -1}, err
	}

	argv, err := a.buildArgv(req)
	if err != nil {
		return broker.AdapterOutput{ExitCode: -1}, err
	}

	res, runErr := a.runner.Run(ctx, a.binary, argv, emptyStr, nil)
	return broker.AdapterOutput{
		ExitCode: res.ExitCode,
		Stdout:   res.Stdout,
		Stderr:   res.Stderr,
	}, runErr
}

func (a *ContainerRuntimeAdapter) buildArgv(req broker.BrokerRequest) ([]string, error) {
	switch a.capability {
	case CapabilityContainerPull:
		return a.buildPullArgv(req)
	case CapabilityContainerBuild:
		return a.buildBuildArgv(req)
	case CapabilityContainerRun:
		return a.buildRunArgv(req)
	default:
		return nil, errfmt.Errorf("unsupported container capability %q", a.capability)
	}
}

func (a *ContainerRuntimeAdapter) buildPullArgv(req broker.BrokerRequest) ([]string, error) {
	image := stringArg(req.Arguments, ArgImage)
	if image == emptyStr {
		return nil, &broker.ConstraintViolationError{
			Constraint: "image",
			Detail:     "image is required for container.pull",
		}
	}
	return []string{"pull", image}, nil
}

func (a *ContainerRuntimeAdapter) buildBuildArgv(req broker.BrokerRequest) ([]string, error) {
	ctxDir := buildContextDir(req.Arguments)
	if ctxDir == emptyStr {
		return nil, &broker.ConstraintViolationError{
			Constraint: "context_dir",
			Detail:     "context_dir is required for container.build",
		}
	}

	argv := []string{"build"}
	argv = append(argv, requestLabels(req, a.capability)...)

	if df := stringArg(req.Arguments, ArgDockerfile); df != emptyStr {
		argv = append(argv, "-f", df)
	}
	if tag := stringArg(req.Arguments, ArgTag); tag != emptyStr {
		argv = append(argv, "-t", tag)
	}
	if target := stringArg(req.Arguments, ArgTarget); target != emptyStr {
		argv = append(argv, "--target", target)
	}

	buildArgs := stringMapArg(req.Arguments, ArgBuildArgs)
	if len(buildArgs) > 0 {
		keys := make([]string, 0, len(buildArgs))
		for k := range buildArgs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			argv = append(argv, "--build-arg", fmt.Sprintf("%s=%s", k, buildArgs[k]))
		}
	}

	argv = append(argv, ctxDir)
	return argv, nil
}

func (a *ContainerRuntimeAdapter) buildRunArgv(req broker.BrokerRequest) ([]string, error) {
	image := stringArg(req.Arguments, ArgImage)
	if image == emptyStr {
		return nil, &broker.ConstraintViolationError{
			Constraint: "image",
			Detail:     "image is required for container.run",
		}
	}

	argv := []string{"run", "--rm"}
	argv = append(argv, requestLabels(req, a.capability)...)

	if netMode := stringArg(req.Arguments, ArgNetwork); netMode != emptyStr {
		argv = append(argv, "--network", netMode)
	}
	if workDir := stringArg(req.Arguments, ArgWorkDir); workDir != emptyStr {
		argv = append(argv, "--workdir", workDir)
	}

	mounts, err := extractBindMounts(req.Arguments)
	if err != nil {
		return nil, err
	}
	for _, m := range mounts {
		spec := m.Source
		if m.Target != emptyStr {
			spec = fmt.Sprintf("%s:%s", m.Source, m.Target)
			if m.ReadOnly {
				spec += ":ro"
			}
		}
		argv = append(argv, "-v", spec)
	}

	envMap := stringMapArg(req.Arguments, ArgEnv)
	if len(envMap) > 0 {
		keys := make([]string, 0, len(envMap))
		for k := range envMap {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			argv = append(argv, "-e", fmt.Sprintf("%s=%s", k, envMap[k]))
		}
	}

	argv = append(argv, image)
	argv = append(argv, stringSliceArg(req.Arguments, ArgCommand)...)
	return argv, nil
}

func requestLabels(req broker.BrokerRequest, capability string) []string {
	return []string{
		"--label", fmt.Sprintf("%s=%s", LabelRequestID, strings.TrimSpace(req.RequestID)),
		"--label", fmt.Sprintf("%s=%s", LabelPrincipal, strings.TrimSpace(req.Principal)),
		"--label", fmt.Sprintf("%s=%s", LabelCapability, strings.TrimSpace(capability)),
	}
}
