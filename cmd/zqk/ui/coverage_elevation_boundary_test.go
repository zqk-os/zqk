package ui

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/testkit"
)

type failingOutputWriter struct {
	err error
}

func (w failingOutputWriter) Write([]byte) (int, error) {
	return 0, w.err
}

func newIsolatedUIRoot(t *testing.T) string {
	t.Helper()
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SeedSchemaPlane: true})
	testkit.RegisterStorageTestCleanup(t, proj.Root, nil)
	t.Cleanup(func() {
		cleanupIsolatedProject(t, proj.Root)
	})
	return proj.Root
}

func runUIWithResetFlags(root string, configure func(*cobra.Command)) error {
	cmd := NewUICmd()
	cmd.ResetFlags()
	configure(cmd)
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	cmd.SetContext(context.Background())
	return cmd.RunE(cmd, nil)
}

func TestUICmd_FlagTypeLookupErrors(t *testing.T) {
	root := newIsolatedUIRoot(t)

	cases := []struct {
		name      string
		configure func(*cobra.Command)
	}{
		{
			name: "web_flag_type_mismatch",
			configure: func(cmd *cobra.Command) {
				cmd.Flags().String("web", "true", "")
			},
		},
		{
			name: "port_flag_type_mismatch",
			configure: func(cmd *cobra.Command) {
				cmd.Flags().Bool("web", true, "")
				cmd.Flags().String("port", "8080", "")
			},
		},
		{
			name: "tab_flag_type_mismatch",
			configure: func(cmd *cobra.Command) {
				cmd.Flags().Bool("web", false, "")
				cmd.Flags().Int("tab", 1, "")
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := runUIWithResetFlags(root, tc.configure)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "trying to get")
		})
	}
}

func TestUICmd_Web_OutputWriteFailureShutsDownServerCleanly(t *testing.T) {
	root := newIsolatedUIRoot(t)

	// Reserve and release an ephemeral port for deterministic explicit-port startup.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, ln.Close())

	cmd := NewUICmd()
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), failingOutputWriter{err: errors.New("broken stdout")})
	cmd.SetArgs([]string{"--web", "--port", fmt.Sprintf("%d", port)})

	err = cmd.ExecuteContext(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "broken stdout")

	// Verify the server shuts down and releases its listener port on write failure.
	assertPortReleased(t, port)
}

func assertPortReleased(t *testing.T, port int) {
	t.Helper()
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	require.Eventually(t, func() bool {
		rebound, bindErr := net.Listen("tcp", addr)
		if bindErr != nil {
			return false
		}
		assert.NoError(t, rebound.Close())
		return true
	}, 2*time.Second, 10*time.Millisecond, "listener on %s must be released after WriteOutput failure", addr)
}

func TestUICmd_Web_FallbackNoticeOutputWriteFailure(t *testing.T) {
	root := newIsolatedUIRoot(t)

	// Occupy default port 8080 so StartWithPortFallback picks 8081 and attempts fallback notice output.
	l8080, err := net.Listen("tcp", "127.0.0.1:8080")
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, l8080.Close())
	})

	cmd := NewUICmd()
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), failingOutputWriter{err: errors.New("fallback write boom")})
	cmd.SetArgs([]string{"--web"})

	err = cmd.ExecuteContext(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "fallback write boom")

	// Verify fallback port 8081 is cleanly released on early exit.
	assertPortReleased(t, 8081)
}
