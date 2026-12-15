package container

import (
	"context"
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/broker"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	testDigestHex      = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	testValidAlpineRef = "alpine@sha256:" + testDigestHex
	testValidGHCRRef   = "ghcr.io/zqk-os/builder@sha256:" + testDigestHex
	testApproverID     = "ACC-APPROVER-CONTAINER-01"
	testPrincipalAlice = "SEAT-ALICE"
)

type recordedCommand struct {
	Binary  string
	Args    []string
	WorkDir string
	Env     []string
}

type mockCommandRunner struct {
	mu    sync.Mutex
	calls []recordedCommand
	count atomic.Int64
	runFn func(ctx context.Context, binary string, args []string, workDir string, env []string) (CommandResult, error)
}

func (m *mockCommandRunner) Run(ctx context.Context, binary string, args []string, workDir string, env []string) (CommandResult, error) {
	m.count.Add(1)
	argsCopy := append([]string(nil), args...)
	envCopy := append([]string(nil), env...)
	m.mu.Lock()
	m.calls = append(m.calls, recordedCommand{
		Binary:  binary,
		Args:    argsCopy,
		WorkDir: workDir,
		Env:     envCopy,
	})
	m.mu.Unlock()

	if m.runFn != nil {
		return m.runFn(ctx, binary, argsCopy, workDir, envCopy)
	}
	return CommandResult{ExitCode: 0, Stdout: "ok:" + binary}, nil
}

func (m *mockCommandRunner) Calls() []recordedCommand {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]recordedCommand, len(m.calls))
	copy(out, m.calls)
	return out
}

func newTestContainerBroker(t *testing.T, cfg Config) (string, *broker.PrivilegedBroker, *guard.CapabilityGrantStore, *guard.CapabilityGrantSigner) {
	t.Helper()
	root := t.TempDir()

	pub, priv, err := guard.GenerateEd25519KeyPair()
	require.NoError(t, err)
	keyID := guard.Ed25519KeyID(pub)

	signer, err := guard.NewCapabilityGrantSigner(keyID, testApproverID, priv)
	require.NoError(t, err)

	store, err := guard.NewCapabilityGrantStore(root, map[string]ed25519.PublicKey{
		keyID: pub,
	})
	require.NoError(t, err)

	auditLog, err := broker.NewAuditLog(root)
	require.NoError(t, err)

	brk, err := broker.NewPrivilegedBroker(store, auditLog)
	require.NoError(t, err)

	require.NoError(t, RegisterAll(brk, cfg))
	return root, brk, store, signer
}

func issueTestGrant(
	t *testing.T,
	store *guard.CapabilityGrantStore,
	signer *guard.CapabilityGrantSigner,
	principal, capability string,
	constraints map[string]any,
) {
	t.Helper()
	_, err := store.IssueCapabilityGrant(guard.IssueCapabilityGrantRequest{
		Capability:  capability,
		Principal:   principal,
		Lifetime:    guard.LifetimeStanding,
		Reason:      "test container capability grant",
		Constraints: constraints,
	}, signer)
	require.NoError(t, err)
}

func TestContainerRuntimeAdapter_VendorNeutralArgvAcrossRuntimes(t *testing.T) {
	t.Parallel()

	runtimes := []RuntimeKind{RuntimeDocker, RuntimePodman, RuntimeNerdctl}
	for _, rt := range runtimes {
		rt := rt
		t.Run(string(rt), func(t *testing.T) {
			t.Parallel()
			workRoot := t.TempDir()
			srcDir := filepath.Join(workRoot, "src")
			require.NoError(t, fileutil.MkdirAll(srcDir, 0o750))

			runner := &mockCommandRunner{}
			cfg := Config{
				Runtime:           rt,
				Runner:            runner,
				AllowedRegistries: []string{"docker.io", "ghcr.io"},
				AllowedBindRoots:  []string{workRoot},
			}
			_, brk, store, signer := newTestContainerBroker(t, cfg)

			assert.Equal(t, []string{
				CapabilityContainerBuild,
				CapabilityContainerPull,
				CapabilityContainerRun,
			}, brk.RegisteredCapabilities())

			for _, capName := range []string{CapabilityContainerPull, CapabilityContainerBuild, CapabilityContainerRun} {
				issueTestGrant(t, store, signer, testPrincipalAlice, capName, map[string]any{
					"require_digest":     true,
					"allowed_registries": []string{"docker.io", "ghcr.io"},
					"allowed_bind_roots": []string{workRoot},
				})
			}

			// 1. container.pull
			pullRes, err := brk.Execute(context.Background(), broker.BrokerRequest{
				RequestID:  "BREQ-PULL-01",
				Capability: CapabilityContainerPull,
				Principal:  testPrincipalAlice,
				Arguments: map[string]any{
					ArgImage: testValidGHCRRef,
				},
			})
			require.NoError(t, err)
			assert.Equal(t, 0, pullRes.ExitCode)

			// 2. container.build
			buildRes, err := brk.Execute(context.Background(), broker.BrokerRequest{
				RequestID:  "BREQ-BUILD-01",
				Capability: CapabilityContainerBuild,
				Principal:  testPrincipalAlice,
				Arguments: map[string]any{
					ArgContextDir: srcDir,
					ArgBaseImage:  testValidAlpineRef,
					ArgDockerfile: "Dockerfile",
					ArgTag:        "zqk-local-test:dev",
					ArgBuildArgs: map[string]string{
						"GO_VERSION": "1.24",
						"CGO":        "0",
					},
				},
			})
			require.NoError(t, err)
			assert.Equal(t, 0, buildRes.ExitCode)

			// 3. container.run
			runRes, err := brk.Execute(context.Background(), broker.BrokerRequest{
				RequestID:  "BREQ-RUN-01",
				Capability: CapabilityContainerRun,
				Principal:  testPrincipalAlice,
				Arguments: map[string]any{
					ArgImage:     testValidAlpineRef,
					ArgNetwork:   "none",
					ArgWorkDir:   "/workspace",
					ArgBindMount: srcDir + ":/workspace:ro",
					ArgEnv: map[string]string{
						"MODE": "ci",
					},
					ArgCommand: []string{"echo", "hello"},
				},
			})
			require.NoError(t, err)
			assert.Equal(t, 0, runRes.ExitCode)

			calls := runner.Calls()
			require.Len(t, calls, 3)

			// Pull argv
			assert.Equal(t, string(rt), calls[0].Binary)
			assert.Equal(t, []string{"pull", testValidGHCRRef}, calls[0].Args)

			// Build argv with request-ID labels and sorted build-args
			assert.Equal(t, string(rt), calls[1].Binary)
			assert.Equal(t, []string{
				"build",
				"--label", LabelRequestID + "=BREQ-BUILD-01",
				"--label", LabelPrincipal + "=" + testPrincipalAlice,
				"--label", LabelCapability + "=" + CapabilityContainerBuild,
				"-f", "Dockerfile",
				"-t", "zqk-local-test:dev",
				"--build-arg", "CGO=0",
				"--build-arg", "GO_VERSION=1.24",
				srcDir,
			}, calls[1].Args)

			// Run argv with request-ID labels, clamped resource limits, root-confined mount, and explicit command argv
			assert.Equal(t, string(rt), calls[2].Binary)
			assert.Equal(t, []string{
				"run", "--rm",
				"--label", LabelRequestID + "=BREQ-RUN-01",
				"--label", LabelPrincipal + "=" + testPrincipalAlice,
				"--label", LabelCapability + "=" + CapabilityContainerRun,
				"--cpus", "2",
				"--memory", "1g",
				"--pids-limit", "256",
				"--network", "none",
				"--workdir", "/workspace",
				"-v", srcDir + ":/workspace:ro",
				"-e", "MODE=ci",
				testValidAlpineRef,
				"echo", "hello",
			}, calls[2].Args)
		})
	}
}

func TestContainerRuntimeAdapter_AdversarialBoundaryRefusals(t *testing.T) {
	t.Parallel()

	workRoot := t.TempDir()
	allowedSubdir := filepath.Join(workRoot, "repo")
	require.NoError(t, fileutil.MkdirAll(allowedSubdir, 0o750))

	outsideRoot := t.TempDir()
	symlinkEscape := filepath.Join(allowedSubdir, "escape-link")
	require.NoError(t, os.Symlink(outsideRoot, symlinkEscape))

	runner := &mockCommandRunner{}
	cfg := Config{
		Runtime:           RuntimeDocker,
		Runner:            runner,
		AllowedRegistries: []string{"docker.io", "ghcr.io"},
		AllowedBindRoots:  []string{workRoot},
	}
	_, brk, store, signer := newTestContainerBroker(t, cfg)

	// Issue broad grants (deliberately omitting forbid_privileged) to prove adapter
	// enforces hard invariants unconditionally fail-closed.
	for _, capName := range []string{CapabilityContainerPull, CapabilityContainerBuild, CapabilityContainerRun} {
		issueTestGrant(t, store, signer, testPrincipalAlice, capName, map[string]any{})
	}

	cases := []struct {
		name       string
		capability string
		args       map[string]any
		wantSubstr string
	}{
		{
			name:       "privileged mode refused",
			capability: CapabilityContainerRun,
			args: map[string]any{
				ArgImage:      testValidAlpineRef,
				ArgPrivileged: true,
			},
			wantSubstr: "privileged",
		},
		{
			name:       "host network namespace refused",
			capability: CapabilityContainerRun,
			args: map[string]any{
				ArgImage:   testValidAlpineRef,
				ArgNetwork: "host",
			},
			wantSubstr: "namespace",
		},
		{
			name:       "host pid namespace refused",
			capability: CapabilityContainerRun,
			args: map[string]any{
				ArgImage: testValidAlpineRef,
				ArgPID:   "host",
			},
			wantSubstr: "namespace",
		},
		{
			name:       "host ipc namespace refused",
			capability: CapabilityContainerRun,
			args: map[string]any{
				ArgImage: testValidAlpineRef,
				ArgIPC:   "host",
			},
			wantSubstr: "namespace",
		},
		{
			name:       "host uts namespace refused",
			capability: CapabilityContainerRun,
			args: map[string]any{
				ArgImage: testValidAlpineRef,
				ArgUTS:   "host",
			},
			wantSubstr: "namespace",
		},
		{
			name:       "host userns namespace refused",
			capability: CapabilityContainerRun,
			args: map[string]any{
				ArgImage:  testValidAlpineRef,
				ArgUserNS: "host",
			},
			wantSubstr: "namespace",
		},
		{
			name:       "CAP_SYS_ADMIN refused",
			capability: CapabilityContainerRun,
			args: map[string]any{
				ArgImage:  testValidAlpineRef,
				ArgCapAdd: []string{"CAP_SYS_ADMIN"},
			},
			wantSubstr: "cap_add",
		},
		{
			name:       "CAP_SYS_PTRACE refused",
			capability: CapabilityContainerRun,
			args: map[string]any{
				ArgImage:  testValidAlpineRef,
				ArgCapAdd: []string{"SYS_PTRACE"},
			},
			wantSubstr: "cap_add",
		},
		{
			name:       "CAP ALL refused",
			capability: CapabilityContainerRun,
			args: map[string]any{
				ArgImage:  testValidAlpineRef,
				ArgCapAdd: []string{"ALL"},
			},
			wantSubstr: "cap_add",
		},
		{
			name:       "docker.sock mount refused",
			capability: CapabilityContainerRun,
			args: map[string]any{
				ArgImage:     testValidAlpineRef,
				ArgBindMount: "/var/run/docker.sock:/var/run/docker.sock",
			},
			wantSubstr: "socket_mount",
		},
		{
			name:       "podman.sock mount refused",
			capability: CapabilityContainerRun,
			args: map[string]any{
				ArgImage:     testValidAlpineRef,
				ArgBindMount: "/run/user/1000/podman/podman.sock:/run/podman.sock",
			},
			wantSubstr: "socket_mount",
		},
		{
			name:       "containerd.sock mount refused",
			capability: CapabilityContainerRun,
			args: map[string]any{
				ArgImage:     testValidAlpineRef,
				ArgBindMount: "/run/containerd/containerd.sock:/run/containerd.sock",
			},
			wantSubstr: "socket_mount",
		},
		{
			name:       "zqk broker socket mount refused",
			capability: CapabilityContainerRun,
			args: map[string]any{
				ArgImage:     testValidAlpineRef,
				ArgBindMount: filepath.Join(workRoot, "zqk-privileged-broker.sock") + ":/tmp/broker.sock",
			},
			wantSubstr: "socket_mount",
		},
		{
			name:       "path traversal outside allowed_bind_roots refused",
			capability: CapabilityContainerRun,
			args: map[string]any{
				ArgImage:     testValidAlpineRef,
				ArgBindMount: allowedSubdir + "/../../etc/passwd:/etc/passwd:ro",
			},
			wantSubstr: "traversal",
		},
		{
			name:       "symlink escape outside allowed_bind_roots refused",
			capability: CapabilityContainerRun,
			args: map[string]any{
				ArgImage:     testValidAlpineRef,
				ArgBindMount: symlinkEscape + ":/workspace:ro",
			},
			wantSubstr: "outside",
		},
		{
			name:       "tag-only image ref refused on pull",
			capability: CapabilityContainerPull,
			args: map[string]any{
				ArgImage: "alpine:latest",
			},
			wantSubstr: "digest",
		},
		{
			name:       "tag-only image ref refused on run",
			capability: CapabilityContainerRun,
			args: map[string]any{
				ArgImage: "ubuntu:22.04",
			},
			wantSubstr: "digest",
		},
		{
			name:       "malformed sha256 digest refused",
			capability: CapabilityContainerPull,
			args: map[string]any{
				ArgImage: "alpine@sha256:deadbeef",
			},
			wantSubstr: "digest",
		},
		{
			name:       "unapproved registry refused",
			capability: CapabilityContainerPull,
			args: map[string]any{
				ArgImage: "evil.registry.example/tool@sha256:" + testDigestHex,
			},
			wantSubstr: "registry",
		},
		{
			name:       "extra_args flag smuggling refused",
			capability: CapabilityContainerRun,
			args: map[string]any{
				ArgImage:     testValidAlpineRef,
				ArgExtraArgs: []string{"--privileged"},
			},
			wantSubstr: "extra_args",
		},
		{
			name:       "unknown capability refused",
			capability: "container.exec",
			args: map[string]any{
				ArgImage: testValidAlpineRef,
			},
			wantSubstr: "unknown capability",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			_, err := brk.Execute(context.Background(), broker.BrokerRequest{
				Capability: tc.capability,
				Principal:  testPrincipalAlice,
				Arguments:  tc.args,
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantSubstr)
		})
	}

	// Zero runtime invocations must have occurred across all adversarial attempts.
	assert.Equal(t, int64(0), runner.count.Load())
}

func TestContainerRuntimeAdapter_EmptyBindRootsFailClosed(t *testing.T) {
	t.Parallel()

	runner := &mockCommandRunner{}
	cfg := Config{
		Runtime:          RuntimePodman,
		Runner:           runner,
		AllowedBindRoots: nil, // empty -> any bind mount must fail closed
	}
	_, brk, store, signer := newTestContainerBroker(t, cfg)
	issueTestGrant(t, store, signer, testPrincipalAlice, CapabilityContainerRun, nil)

	_, err := brk.Execute(context.Background(), broker.BrokerRequest{
		Capability: CapabilityContainerRun,
		Principal:  testPrincipalAlice,
		Arguments: map[string]any{
			ArgImage:     testValidAlpineRef,
			ArgBindMount: "/tmp/work:/work:ro",
		},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "allowed_bind_roots is empty")
	assert.Equal(t, int64(0), runner.count.Load())
}

func TestContainerRuntimeAdapter_InvalidConstructorInputs(t *testing.T) {
	t.Parallel()

	_, err := NewAdapter("container.exec", Config{Runtime: RuntimeDocker})
	require.Error(t, err)

	_, err = NewAdapter(CapabilityContainerRun, Config{Runtime: RuntimeKind("rkt")})
	require.Error(t, err)

	_, err = NewAdapter(CapabilityContainerRun, Config{Runtime: RuntimeDocker, BinaryPath: "docker; rm -rf /"})
	require.Error(t, err)

	err = RegisterAll(nil, DefaultConfig(RuntimeDocker))
	require.Error(t, err)
}

func TestRuntimeKind_BinaryAndExecCommandRunner(t *testing.T) {
	t.Parallel()

	bin, err := RuntimeKind("unknown").Binary()
	require.Error(t, err)
	assert.Empty(t, bin)

	runner := ExecCommandRunner{}

	// Invalid binary names refused before exec.
	invalidBins := []string{"", "   ", "docker; id", "podman|cat", "nerdctl$IFS"}
	for _, bad := range invalidBins {
		res, runErr := runner.Run(context.Background(), bad, nil, "", nil)
		require.Error(t, runErr)
		assert.Equal(t, -1, res.ExitCode)
	}

	// Successful execution with nil context, workDir, and env.
	dir := t.TempDir()
	res, err := runner.Run(context.Background(), "echo", []string{"zqk-runtime-ok"}, dir, []string{"ZQK_TEST_VAR=1"})
	require.NoError(t, err)
	assert.Equal(t, 0, res.ExitCode)
	assert.Contains(t, res.Stdout, "zqk-runtime-ok")

	// Nil context defaults to background.
	resNilCtx, err := runner.Run(nil, "echo", []string{"nil-ctx"}, "", nil) //nolint:staticcheck // intentionally testing nil context fallback
	require.NoError(t, err)
	assert.Equal(t, 0, resNilCtx.ExitCode)
	assert.Contains(t, resNilCtx.Stdout, "nil-ctx")

	// Non-zero exit code captured via exec.ExitError.
	resFail, err := runner.Run(context.Background(), "false", nil, "", nil)
	require.Error(t, err)
	assert.Equal(t, 1, resFail.ExitCode)

	// Missing binary returns ExitCode -1.
	resMissing, err := runner.Run(context.Background(), "/nonexistent-zqk-oci-binary-99999", nil, "", nil)
	require.Error(t, err)
	assert.Equal(t, -1, resMissing.ExitCode)
}

func TestContainerRuntimeAdapter_NilReceiverDefaultsAndRegisterAllErrors(t *testing.T) {
	t.Parallel()

	// Nil receiver safety checks.
	var nilAdapter *ContainerRuntimeAdapter
	assert.Empty(t, nilAdapter.Capability())
	assert.Empty(t, nilAdapter.Runtime())
	require.Error(t, nilAdapter.ValidateConstraints(broker.BrokerRequest{}, nil))
	out, err := nilAdapter.Execute(context.Background(), broker.BrokerRequest{}, guard.CapabilityGrant{})
	require.Error(t, err)
	assert.Equal(t, -1, out.ExitCode)

	// Empty Runtime defaults to docker; nil Runner defaults to ExecCommandRunner; custom BinaryPath preserved.
	adapter, err := NewAdapter(CapabilityContainerRun, Config{
		BinaryPath: "/usr/local/bin/docker",
	})
	require.NoError(t, err)
	assert.Equal(t, RuntimeDocker, adapter.Runtime())
	assert.Equal(t, CapabilityContainerRun, adapter.Capability())
	assert.Equal(t, "/usr/local/bin/docker", adapter.binary)
	assert.NotNil(t, adapter.runner)

	// RegisterAll fails on invalid config.
	_, brk, _, _ := newTestContainerBroker(t, Config{Runtime: RuntimeDocker, Runner: &mockCommandRunner{}})
	require.Error(t, RegisterAll(brk, Config{Runtime: RuntimeKind("invalid-rt")}))
}

func TestContainerRuntimeAdapter_DirectExecuteBuildArgvAndAutoCleanupBranches(t *testing.T) {
	t.Parallel()

	workRoot := t.TempDir()
	srcDir := filepath.Join(workRoot, "ctx")
	require.NoError(t, fileutil.MkdirAll(srcDir, 0o750))

	runner := &mockCommandRunner{}
	buildAdapter, err := NewAdapter(CapabilityContainerBuild, Config{
		Runtime:          RuntimeDocker,
		Runner:           runner,
		AllowedBindRoots: []string{workRoot},
	})
	require.NoError(t, err)

	// Direct Execute rejects policy violations fail-closed without invoking runner.
	out, err := buildAdapter.Execute(context.Background(), broker.BrokerRequest{
		RequestID:  "BREQ-DIRECT-BAD",
		Capability: CapabilityContainerBuild,
		Principal:  testPrincipalAlice,
		Arguments:  map[string]any{}, // missing context_dir
	}, guard.CapabilityGrant{})
	require.Error(t, err)
	assert.Equal(t, -1, out.ExitCode)
	assert.Equal(t, int64(0), runner.count.Load())

	// container.build with ArgContext alias and ArgTarget.
	out, err = buildAdapter.Execute(context.Background(), broker.BrokerRequest{
		RequestID:  "BREQ-BUILD-TARGET",
		Capability: CapabilityContainerBuild,
		Principal:  testPrincipalAlice,
		Arguments: map[string]any{
			ArgContext: srcDir,
			ArgTarget:  "release",
			ArgBuildArgs: map[string]any{
				"VERSION": 2,
				"EMPTY":   nil,
			},
		},
	}, guard.CapabilityGrant{})
	require.NoError(t, err)
	assert.Equal(t, 0, out.ExitCode)
	calls := runner.Calls()
	require.Len(t, calls, 1)
	assert.Contains(t, calls[0].Args, "--target")
	assert.Contains(t, calls[0].Args, "release")
	assert.Contains(t, calls[0].Args, "VERSION=2")

	// buildArgv direct edge cases.
	badCapAdapter := &ContainerRuntimeAdapter{capability: "container.unknown"}
	_, err = badCapAdapter.buildArgv(broker.BrokerRequest{}, nil)
	require.Error(t, err)

	pullAdapter, err := NewAdapter(CapabilityContainerPull, Config{Runtime: RuntimeDocker, Runner: runner})
	require.NoError(t, err)
	_, err = pullAdapter.buildPullArgv(broker.BrokerRequest{Arguments: map[string]any{}})
	require.Error(t, err)

	_, err = buildAdapter.buildBuildArgv(broker.BrokerRequest{Arguments: map[string]any{}})
	require.Error(t, err)

	runAdapter, err := NewAdapter(CapabilityContainerRun, Config{
		Runtime:          RuntimeDocker,
		Runner:           runner,
		AllowedBindRoots: []string{workRoot},
	})
	require.NoError(t, err)
	_, err = runAdapter.buildRunArgv(broker.BrokerRequest{Arguments: map[string]any{}}, nil)
	require.Error(t, err)

	// Bind mount with source-only and :rw mode.
	runArgv, err := runAdapter.buildRunArgv(broker.BrokerRequest{
		RequestID: "BREQ-MOUNTS",
		Principal: testPrincipalAlice,
		Arguments: map[string]any{
			ArgImage:      testValidAlpineRef,
			ArgBindMounts: []any{srcDir, srcDir + ":/data:rw"},
			ArgEnv:        map[string]any{"NUM": 42},
		},
	}, nil)
	require.NoError(t, err)
	assert.Contains(t, runArgv, srcDir)
	assert.Contains(t, runArgv, srcDir+":/data")
	assert.Contains(t, runArgv, "NUM=42")

	// shouldAutoCleanupOnCancel branches.
	noAutoAdapter, err := NewAdapter(CapabilityContainerRun, Config{
		Runtime:             RuntimeDocker,
		Runner:              runner,
		AutoCleanupOnCancel: BoolPtr(false),
	})
	require.NoError(t, err)
	assert.False(t, noAutoAdapter.shouldAutoCleanupOnCancel(context.Background(), context.Canceled))
	assert.False(t, pullAdapter.shouldAutoCleanupOnCancel(context.Background(), context.Canceled))
	assert.False(t, runAdapter.shouldAutoCleanupOnCancel(context.Background(), errors.New("exit 1")))

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	assert.True(t, runAdapter.shouldAutoCleanupOnCancel(canceledCtx, errors.New("killed")))
}

func TestContainerPolicy_DigestRegistryMountsBuildPathsAndHelpers(t *testing.T) {
	t.Parallel()

	// ValidateDigestImageRef edge cases.
	digestCases := []struct {
		name    string
		ref     string
		wantErr string
	}{
		{name: "empty", ref: "   ", wantErr: "required"},
		{name: "whitespace", ref: "alpine @sha256:" + testDigestHex, wantErr: "whitespace"},
		{name: "non-hex digest", ref: "alpine@sha256:" + "zzzz" + testDigestHex[4:], wantErr: "invalid sha256"},
		{name: "valid uppercase hex", ref: "alpine@sha256:0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF", wantErr: ""},
	}
	for _, tc := range digestCases {
		err := ValidateDigestImageRef(tc.ref)
		if tc.wantErr == "" {
			require.NoError(t, err, tc.name)
		} else {
			require.Error(t, err, tc.name)
			assert.Contains(t, err.Error(), tc.wantErr, tc.name)
		}
	}

	// RegistryHost edge cases.
	assert.Equal(t, "", RegistryHost("  "))
	assert.Equal(t, "docker.io", RegistryHost("library/alpine@sha256:"+testDigestHex))
	assert.Equal(t, "localhost", RegistryHost("LOCALHOST/app@sha256:"+testDigestHex))
	assert.Equal(t, "registry:5000", RegistryHost("registry:5000/org/app@sha256:"+testDigestHex))

	// validateSingleImage: requireDigest=false with whitespace vs valid tag, and grant registry rejection.
	require.Error(t, validateSingleImage("alpine :latest", false, nil, nil))
	require.NoError(t, validateSingleImage("alpine:latest", false, []string{"docker.io"}, nil))
	err := validateSingleImage(testValidGHCRRef, true, []string{"docker.io", "ghcr.io"}, []string{"docker.io"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "grant allowed_registries")

	// validateContainerPolicy: unsupported capability, require_digest via boolConstraint, build image/base_image/dockerfile checks.
	require.Error(t, validateContainerPolicy("container.bad", Config{}, broker.BrokerRequest{}, nil))

	workRoot := t.TempDir()
	allowedSub := filepath.Join(workRoot, "sub")
	require.NoError(t, fileutil.MkdirAll(allowedSub, 0o750))
	fakeSock := filepath.Join(allowedSub, "docker.sock")
	require.NoError(t, fileutil.WriteFile(fakeSock, []byte("sock"), 0o600))
	symlinkToSock := filepath.Join(allowedSub, "innocent-link")
	require.NoError(t, os.Symlink(fakeSock, symlinkToSock))

	cfgNoDigest := Config{
		Runtime:          RuntimeDocker,
		RequireDigest:    BoolPtr(false),
		AllowedBindRoots: []string{workRoot},
	}

	// Grant constraint require_digest="true" forces digest even when adapter RequireDigest=false.
	err = validateContainerPolicy(CapabilityContainerPull, cfgNoDigest, broker.BrokerRequest{
		Arguments: map[string]any{ArgImage: "alpine:latest"},
	}, map[string]any{"require_digest": "true"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "digest")

	// Missing image on pull and run.
	err = validateContainerPolicy(CapabilityContainerPull, DefaultConfig(RuntimeDocker), broker.BrokerRequest{
		Arguments: map[string]any{},
	}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "image is required")

	// container.build invalid image, invalid base_image, dockerfile traversal, dockerfile socket, symlink to socket, grant bind root.
	buildErrCases := []struct {
		name        string
		args        map[string]any
		constraints map[string]any
		wantSubstr  string
	}{
		{
			name:       "build invalid image",
			args:       map[string]any{ArgContextDir: allowedSub, ArgImage: "alpine:latest"},
			wantSubstr: "digest",
		},
		{
			name:       "build invalid base_image",
			args:       map[string]any{ArgContextDir: allowedSub, ArgBaseImage: "alpine:latest"},
			wantSubstr: "digest",
		},
		{
			name:       "build missing context_dir",
			args:       map[string]any{},
			wantSubstr: "context_dir is required",
		},
		{
			name:       "build context outside root",
			args:       map[string]any{ArgContextDir: t.TempDir()},
			wantSubstr: "outside adapter allowed_bind_roots",
		},
		{
			name:        "build context outside grant root",
			args:        map[string]any{ArgContextDir: allowedSub},
			constraints: map[string]any{"allowed_bind_roots": []string{t.TempDir()}},
			wantSubstr:  "outside grant allowed_bind_roots",
		},
		{
			name:       "build dockerfile traversal",
			args:       map[string]any{ArgContextDir: allowedSub, ArgDockerfile: "../Dockerfile"},
			wantSubstr: "traversal",
		},
		{
			name:       "build dockerfile socket",
			args:       map[string]any{ArgContextDir: allowedSub, ArgDockerfile: "/var/run/docker.sock"},
			wantSubstr: "socket",
		},
	}
	cfgStrict := Config{
		Runtime:          RuntimeDocker,
		AllowedBindRoots: []string{workRoot},
	}
	for _, tc := range buildErrCases {
		err := validateContainerPolicy(CapabilityContainerBuild, cfgStrict, broker.BrokerRequest{
			Arguments: tc.args,
		}, tc.constraints)
		require.Error(t, err, tc.name)
		assert.Contains(t, err.Error(), tc.wantSubstr, tc.name)
	}

	// Symlink resolving to forbidden socket refused via canonical path check.
	err = validateHostPath(symlinkToSock, "bind_mount", []string{workRoot}, nil, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "socket")

	// Empty host path refused.
	err = validateHostPath("   ", "bind_mount", []string{workRoot}, nil, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must not be empty")

	// isForbiddenSocketPath empty string and pathWithinAnyRoot skipping blank root.
	assert.False(t, isForbiddenSocketPath("   "))
	canonAllowedSub, err := canonicalizeHostPath(allowedSub)
	require.NoError(t, err)
	assert.True(t, pathWithinAnyRoot(canonAllowedSub, []string{"  ", workRoot}))

	// parseBindMountSpec edge cases.
	_, err = parseBindMountSpec("   ")
	require.Error(t, err)
	specRW, err := parseBindMountSpec("/a:/b:rw")
	require.NoError(t, err)
	assert.False(t, specRW.ReadOnly)
	_, err = parseBindMountSpec("/a:/b:z")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported bind mount option")
	_, err = parseBindMountSpec("/a:/b:ro:extra")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid bind mount syntax")

	// Helper type coercion edge cases.
	assert.Equal(t, "", stringArg(nil, "k"))
	assert.Equal(t, "123", stringArg(map[string]any{"k": 123}, "k"))
	assert.False(t, boolArg(nil, "k"))
	assert.True(t, boolArg(map[string]any{"k": "true"}, "k"))
	assert.False(t, boolArg(map[string]any{"k": 123}, "k"))
	assert.False(t, boolConstraint(nil, "k"))
	assert.False(t, boolConstraint(map[string]any{}, "k"))
	assert.True(t, boolConstraint(map[string]any{"k": true}, "k"))
	assert.True(t, boolConstraint(map[string]any{"k": "true"}, "k"))
	assert.False(t, boolConstraint(map[string]any{"k": 123}, "k"))
	assert.Nil(t, stringSliceArg(nil, "k"))
	assert.Equal(t, []string{"a", "1"}, toStringSlice([]any{"a", nil, "  ", 1}))
	assert.Equal(t, []string{"single"}, toStringSlice("single"))
	assert.Nil(t, toStringSlice("   "))
	assert.Nil(t, toStringSlice(42))
	assert.Nil(t, stringMapArg(nil, "k"))
	assert.Nil(t, stringMapArg(map[string]any{"k": 42}, "k"))
}
