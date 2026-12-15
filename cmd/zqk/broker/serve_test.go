package broker

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	pkgbroker "github.com/zqk-os/zqk/pkg/broker"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func initBrokerTestWorkspace(t *testing.T) string {
	t.Helper()
	projectRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projectRoot, paths.ProjectDataDir), paths.DirPerm755))
	return projectRoot
}

func makeShortTempSocketPath(t *testing.T, name string) string {
	t.Helper()
	sockDir, err := fileutil.MkdirTemp("/tmp", "zqkserve-")
	require.NoError(t, err)
	t.Cleanup(func() {
		if rmErr := fileutil.RemoveAll(sockDir); rmErr != nil {
			t.Logf("cleanup temp socket dir %s: %v", sockDir, rmErr)
		}
	})
	return filepath.Join(sockDir, name)
}

func TestBrokerServe_LiveListenerPermissionsDoctorAndGracefulShutdown(t *testing.T) {
	projectRoot := initBrokerTestWorkspace(t)

	ctx, cancel := context.WithCancel(context.Background())
	readyCh := make(chan ServeReadyReport, 1)
	errCh := make(chan error, 1)

	goroutinelabels.NewGoroutine("test_broker_serve", "run broker serve listener in test").
		StartSimple(func() {
			errCh <- RunServe(ctx, ServeOptions{
				ProjectRoot: projectRoot,
			}, func(ready ServeReadyReport) {
				readyCh <- ready
			})
		})

	var ready ServeReadyReport
	select {
	case ready = <-readyCh:
	case err := <-errCh:
		t.Fatalf("RunServe exited before ready: %v", err)
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("timed out waiting for broker serve readiness")
	}

	assert.Equal(t, serveStatusListening, ready.Status)
	assert.Equal(t, projectRoot, ready.ProjectRoot)
	assert.Equal(t, pkgbroker.ResolveBrokerSocketPath(projectRoot), ready.SocketPath)
	assert.Equal(t, serveSocketModeLabel, ready.Permissions)
	assert.Equal(t, os.Getuid(), ready.PeerUID)
	assert.Equal(t, "docker", ready.Runtime)
	assert.ElementsMatch(t, []string{"container.build", "container.pull", "container.run"}, ready.Capabilities)

	// Verify 0600 permissions directly on the Unix socket file.
	info, err := fileutil.Lstat(ready.SocketPath)
	require.NoError(t, err)
	assert.NotZero(t, info.Mode()&os.ModeSocket)
	assert.Equal(t, paths.FilePerm600, info.Mode().Perm())

	// Verify live RunDoctor reports healthy/pass against the running listener.
	report := RunDoctor(context.Background(), projectRoot, "")
	assert.Equal(t, statusHealthy, report.Status)
	assert.Equal(t, checkPass, report.Socket.Status)
	assert.Equal(t, reachabilityHealthy, report.Socket.Reachability)
	assert.True(t, report.Socket.Exists)
	assert.True(t, report.Socket.IsSocket)
	assert.True(t, report.Socket.PermissionsOK)
	assert.Equal(t, serveSocketModeLabel, report.Socket.Mode)
	assert.True(t, report.Socket.OwnerMatches)
	assert.True(t, report.AuditChain.IntegrityOK)
	assert.Empty(t, report.Failures)
	assert.Empty(t, report.Warnings)

	// Verify live SocketClient.Ping succeeds with peer UID verification.
	client := pkgbroker.NewSocketClient(ready.SocketPath)
	pingCtx, pingCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer pingCancel()
	require.NoError(t, client.Ping(pingCtx))

	// Cancel context and verify graceful drain + socket file removal.
	cancel()
	select {
	case serveErr := <-errCh:
		require.NoError(t, serveErr)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for RunServe graceful shutdown")
	}

	_, statErr := fileutil.Lstat(ready.SocketPath)
	assert.True(t, fileutil.IsNotExist(statErr), "socket file should be removed after graceful shutdown")
}

func TestBrokerServe_CLISocketOverrideAndOutputFormats(t *testing.T) {
	tests := []struct {
		name   string
		args   []string
		verify func(t *testing.T, out string, sockPath string)
	}{
		{
			name: "json format via --format json",
			args: []string{"--format", "json"},
			verify: func(t *testing.T, out string, sockPath string) {
				var ready ServeReadyReport
				require.NoError(t, json.Unmarshal([]byte(out), &ready))
				assert.Equal(t, serveStatusListening, ready.Status)
				assert.Equal(t, sockPath, ready.SocketPath)
				assert.Equal(t, serveSocketModeLabel, ready.Permissions)
			},
		},
		{
			name: "json format via --json",
			args: []string{"--json"},
			verify: func(t *testing.T, out string, sockPath string) {
				var ready ServeReadyReport
				require.NoError(t, json.Unmarshal([]byte(out), &ready))
				assert.Equal(t, serveStatusListening, ready.Status)
				assert.Equal(t, sockPath, ready.SocketPath)
			},
		},
		{
			name: "yaml format via --format yaml",
			args: []string{"--format", "yaml"},
			verify: func(t *testing.T, out string, sockPath string) {
				var ready ServeReadyReport
				require.NoError(t, yaml.Unmarshal([]byte(out), &ready))
				assert.Equal(t, serveStatusListening, ready.Status)
				assert.Equal(t, sockPath, ready.SocketPath)
			},
		},
		{
			name: "human text output by default",
			args: nil,
			verify: func(t *testing.T, out string, sockPath string) {
				assert.Contains(t, out, "Privileged broker listening on "+sockPath)
				assert.Contains(t, out, "Permissions:   0600")
				assert.Contains(t, out, "container.build")
			},
		},
		{
			name: "quiet suppresses readiness announcement",
			args: []string{"--quiet"},
			verify: func(t *testing.T, out string, _ string) {
				assert.Empty(t, out)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			projectRoot := initBrokerTestWorkspace(t)
			sockPath := makeShortTempSocketPath(t, "custom.sock")

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			root := NewBrokerCmd()
			var stdout, stderr bytes.Buffer
			root.SetOut(&stdout)
			root.SetErr(&stderr)
			cli.SetContext(root, cli.ContextForProjectRoot(projectRoot))

			cmdArgs := append([]string{"serve", "--socket", sockPath, "--runtime", "podman"}, tc.args...)
			root.SetArgs(cmdArgs)

			errCh := make(chan error, 1)
			goroutinelabels.NewGoroutine("test_broker_serve_cli", "execute broker serve cobra command").
				StartSimple(func() {
					errCh <- root.ExecuteContext(ctx)
				})

			// Poll socket Ping until listener is active (bounded).
			client := pkgbroker.NewSocketClient(sockPath)
			client.DialTimeout = 200 * time.Millisecond
			deadline := time.Now().Add(5 * time.Second)
			for {
				if time.Now().After(deadline) {
					cancel()
					t.Fatalf("timed out waiting for CLI broker serve on %s (stderr=%s)", sockPath, stderr.String())
				}
				pingCtx, pingCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
				pingErr := client.Ping(pingCtx)
				pingCancel()
				if pingErr == nil {
					break
				}
				time.Sleep(15 * time.Millisecond)
			}

			cancel()
			select {
			case execErr := <-errCh:
				require.NoError(t, execErr)
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for CLI broker serve shutdown")
			}

			tc.verify(t, stdout.String(), sockPath)
			_, statErr := fileutil.Lstat(sockPath)
			assert.True(t, fileutil.IsNotExist(statErr))
		})
	}
}

func TestBrokerServe_LoadsTrustedEd25519PublicKeys(t *testing.T) {
	projectRoot := initBrokerTestWorkspace(t)
	keysDir := filepath.Join(guard.GuardDir(projectRoot), serveTrustedKeysDirName)
	require.NoError(t, fileutil.MkdirAll(keysDir, paths.DirPerm755))

	// 1. PKIX PEM key in .zqk/guard/trusted_keys/
	pub1, _, err := guard.GenerateEd25519KeyPair()
	require.NoError(t, err)
	der1, err := x509.MarshalPKIXPublicKey(pub1)
	require.NoError(t, err)
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der1})
	require.NoError(t, fileutil.WriteFile(filepath.Join(keysDir, "approver1.pub"), pemBytes, paths.FilePerm600))

	// 2. Hex key passed via --trusted-key
	pub2, _, err := guard.GenerateEd25519KeyPair()
	require.NoError(t, err)
	hexKeyPath := filepath.Join(t.TempDir(), "approver2.pub")
	require.NoError(t, fileutil.WriteFile(hexKeyPath, []byte(hex.EncodeToString(pub2)), paths.FilePerm600))

	// 3. Raw 32-byte key passed via --trusted-key
	pub3, _, err := guard.GenerateEd25519KeyPair()
	require.NoError(t, err)
	rawKeyPath := filepath.Join(t.TempDir(), "approver3.pub")
	require.NoError(t, fileutil.WriteFile(rawKeyPath, pub3, paths.FilePerm600))

	ctx, cancel := context.WithCancel(context.Background())
	readyCh := make(chan ServeReadyReport, 1)
	errCh := make(chan error, 1)

	goroutinelabels.NewGoroutine("test_broker_serve_keys", "run broker serve with trusted keys").
		StartSimple(func() {
			errCh <- RunServe(ctx, ServeOptions{
				ProjectRoot:     projectRoot,
				SocketPath:      makeShortTempSocketPath(t, "keys.sock"),
				TrustedKeyPaths: []string{hexKeyPath, rawKeyPath},
			}, func(ready ServeReadyReport) {
				readyCh <- ready
			})
		})

	select {
	case ready := <-readyCh:
		assert.Equal(t, 3, ready.TrustedKeys)
	case serveErr := <-errCh:
		t.Fatalf("RunServe failed unexpectedly: %v", serveErr)
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("timed out waiting for broker serve")
	}

	cancel()
	require.NoError(t, <-errCh)
}

func TestBrokerServe_FailClosedErrors(t *testing.T) {
	t.Run("uninitialized workspace missing .zqk fails closed", func(t *testing.T) {
		err := RunServe(context.Background(), ServeOptions{
			ProjectRoot: t.TempDir(),
		}, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not initialized")
	})

	t.Run("empty project root fails closed", func(t *testing.T) {
		err := RunServe(context.Background(), ServeOptions{}, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "project root is required")
	})

	t.Run("non-directory .zqk fails closed", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, fileutil.WriteFile(filepath.Join(root, paths.ProjectDataDir), []byte("file"), paths.FilePerm600))
		err := RunServe(context.Background(), ServeOptions{ProjectRoot: root}, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not a directory")
	})

	t.Run("invalid socket path pointing to directory fails closed", func(t *testing.T) {
		root := initBrokerTestWorkspace(t)
		err := RunServe(context.Background(), ServeOptions{
			ProjectRoot: root,
			SocketPath:  t.TempDir(),
		}, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "is a directory")
	})

	t.Run("invalid socket path under regular file fails closed", func(t *testing.T) {
		root := initBrokerTestWorkspace(t)
		blocker := filepath.Join(t.TempDir(), "blocker")
		require.NoError(t, fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm600))
		err := RunServe(context.Background(), ServeOptions{
			ProjectRoot: root,
			SocketPath:  filepath.Join(blocker, "broker.sock"),
		}, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "start unix socket listener")
	})

	t.Run("invalid runtime fails closed", func(t *testing.T) {
		root := initBrokerTestWorkspace(t)
		err := RunServe(context.Background(), ServeOptions{
			ProjectRoot: root,
			Runtime:     "not-a-runtime",
		}, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid --runtime")
	})

	t.Run("tampered audit chain fails closed before listening", func(t *testing.T) {
		root := initBrokerTestWorkspace(t)
		auditLog, err := pkgbroker.NewAuditLog(root)
		require.NoError(t, err)
		_, err = auditLog.Record(pkgbroker.AuditEntry{
			RequestID:  "BREQ-1",
			Principal:  "agent-1",
			Capability: "container.build",
			Decision:   pkgbroker.DecisionAllowed,
		})
		require.NoError(t, err)
		require.NoError(t, fileutil.WriteFile(auditLog.Path(), []byte(`{"request_id":"tampered"}`+"\n"), paths.FilePerm600))

		err = RunServe(context.Background(), ServeOptions{
			ProjectRoot: root,
			SocketPath:  makeShortTempSocketPath(t, "tampered.sock"),
		}, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "audit hash chain failed verification")
	})

	t.Run("invalid trusted public key fails closed", func(t *testing.T) {
		root := initBrokerTestWorkspace(t)
		badKey := filepath.Join(t.TempDir(), "bad.pub")
		require.NoError(t, fileutil.WriteFile(badKey, []byte("not-a-valid-key"), paths.FilePerm600))
		err := RunServe(context.Background(), ServeOptions{
			ProjectRoot:     root,
			TrustedKeyPaths: []string{badKey},
		}, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported ed25519 public key format")
	})

	t.Run("unsupported output format fails closed", func(t *testing.T) {
		root := initBrokerTestWorkspace(t)
		sockPath := makeShortTempSocketPath(t, "badfmt.sock")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		cmd := NewBrokerCmd()
		var stdout, stderr bytes.Buffer
		cmd.SetOut(&stdout)
		cmd.SetErr(&stderr)
		cli.SetContext(cmd, cli.ContextForProjectRoot(root))
		cmd.SetArgs([]string{"serve", "--socket", sockPath, "--format", "xml"})

		errCh := make(chan error, 1)
		goroutinelabels.NewGoroutine("test_broker_serve_badfmt", "run broker serve with invalid format").
			StartSimple(func() {
				errCh <- cmd.ExecuteContext(ctx)
			})

		// Wait until socket appears then cancel so serve returns emitErr.
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := fileutil.Lstat(sockPath); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
		err := <-errCh
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported output format")
	})

	t.Run("non-ed25519 PEM public key fails closed", func(t *testing.T) {
		badPEM := filepath.Join(t.TempDir(), "bad-pem.pub")
		pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: []byte("corrupt-der")})
		require.NoError(t, fileutil.WriteFile(badPEM, pemBytes, paths.FilePerm600))
		_, err := loadEd25519PublicKey(badPEM)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "parse PKIX")
	})

	t.Run("NewBrokerCmd registers serve subcommand", func(t *testing.T) {
		cmd := NewBrokerCmd()
		found := false
		for _, sub := range cmd.Commands() {
			if sub.Name() == "serve" {
				found = true
				break
			}
		}
		assert.True(t, found)
	})
}
