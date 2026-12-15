package container

import (
	"context"
	"crypto/ed25519"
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
