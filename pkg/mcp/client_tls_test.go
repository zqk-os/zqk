package mcp

import (
	"context"
	"crypto/tls"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestClientTLSOptions_ResolutionAndFailClosedBoundaries(t *testing.T) {
	t.Run("env_fallback_and_flag_precedence", func(t *testing.T) {
		t.Setenv(zqkenv.MCPTCP().Key, "10.1.2.3:9443")
		t.Setenv(zqkenv.MCPTLSCert().Key, "/env/client.crt")
		t.Setenv(zqkenv.MCPTLSKey().Key, "/env/client.key")
		t.Setenv(zqkenv.MCPTLSCA().Key, "/env/ca.crt")

		assert.Equal(t, "10.1.2.3:9443", ResolveDaemonTCPWithEnv(""))
		assert.Equal(t, "127.0.0.1:9555", ResolveDaemonTCPWithEnv("127.0.0.1:9555"))

		fromEnv := ResolveClientTLSOptions("", "", "")
		assert.Equal(t, "/env/client.crt", fromEnv.CertFile)
		assert.Equal(t, "/env/client.key", fromEnv.KeyFile)
		assert.Equal(t, "/env/ca.crt", fromEnv.CAFile)
		assert.True(t, fromEnv.HasFullMTLS())

		fromFlags := ResolveClientTLSOptions("/flag/c.crt", "/flag/c.key", "/flag/ca.crt")
		assert.Equal(t, "/flag/c.crt", fromFlags.CertFile)
		assert.Equal(t, "/flag/c.key", fromFlags.KeyFile)
		assert.Equal(t, "/flag/ca.crt", fromFlags.CAFile)
	})

	t.Run("loopback_without_tls_returns_nil_config", func(t *testing.T) {
		cfg, err := (ClientTLSOptions{}).BuildTLSConfig("127.0.0.1:8443")
		require.NoError(t, err)
		assert.Nil(t, cfg)
	})

	t.Run("non_loopback_without_full_mtls_fails_closed", func(t *testing.T) {
		for _, addr := range []string{"host.docker.internal:8443", "10.0.0.5:8443", "0.0.0.0:8443"} {
			cfg, err := (ClientTLSOptions{}).BuildTLSConfig(addr)
			require.Error(t, err)
			assert.Nil(t, cfg)
			assert.Contains(t, err.Error(), "--tls-cert")
			assert.Contains(t, err.Error(), "--tls-key")
			assert.Contains(t, err.Error(), "--tls-ca")
		}
	})

	t.Run("partial_cert_or_key_fails_closed", func(t *testing.T) {
		_, err := (ClientTLSOptions{CertFile: "/tmp/client.crt"}).BuildTLSConfig("127.0.0.1:8443")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--tls-cert")

		_, err = (ClientTLSOptions{KeyFile: "/tmp/client.key"}).BuildTLSConfig("127.0.0.1:8443")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--tls-key")
	})

	t.Run("invalid_or_missing_pem_fails_closed", func(t *testing.T) {
		dir := t.TempDir()
		badCA := filepath.Join(dir, "bad_ca.crt")
		require.NoError(t, fileutil.WriteFile(badCA, []byte("not-valid-pem"), paths.FilePerm644))

		_, err := (ClientTLSOptions{CAFile: badCA}).BuildTLSConfig("127.0.0.1:8443")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no valid PEM")

		_, err = (ClientTLSOptions{
			CertFile: filepath.Join(dir, "missing.crt"),
			KeyFile:  filepath.Join(dir, "missing.key"),
			CAFile:   badCA,
		}).BuildTLSConfig("127.0.0.1:8443")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "load MCP client TLS key pair")
	})

	t.Run("valid_mtls_builds_tls13_config_with_server_name", func(t *testing.T) {
		dir := t.TempDir()
		ca := newMTLSTestCA(t, dir, "ClientTLS Unit CA")
		certFile, keyFile := ca.issueServerCertFiles(t, dir)

		cfg, err := (ClientTLSOptions{
			CertFile: certFile,
			KeyFile:  keyFile,
			CAFile:   ca.certFile,
		}).BuildTLSConfig("host.docker.internal:8443")
		require.NoError(t, err)
		require.NotNil(t, cfg)
		assert.Equal(t, uint16(tls.VersionTLS13), cfg.MinVersion)
		assert.Equal(t, "host.docker.internal", cfg.ServerName)
		assert.Len(t, cfg.Certificates, 1)
		assert.NotNil(t, cfg.RootCAs)
	})

	t.Run("dial_fails_closed_before_network_on_invalid_config", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		conn, err := DialTCP(ctx, "10.20.30.40:8443", ClientTLSOptions{})
		require.Error(t, err)
		assert.Nil(t, conn)
	})
}
