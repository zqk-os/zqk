package broker

import (
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	pkgbroker "github.com/zqk-os/zqk/pkg/broker"
	"github.com/zqk-os/zqk/pkg/broker/container"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	serveStatusListening     = "listening"
	serveSocketModeLabel     = "0600"
	serveDefaultDrainTimeout = 5 * time.Second
	serveTrustedKeysDirName  = "trusted_keys"
	servePubKeyFileExt       = ".pub"

	outputFormatJSON  = "json"
	outputFormatYAML  = "yaml"
	outputFormatTable = "table"
	outputFormatText  = "text"

	ed25519PubKeyHexLen = ed25519.PublicKeySize * 2
)

// ServeOptions configures the local privileged capability broker Unix-socket listener.
type ServeOptions struct {
	ProjectRoot     string
	SocketPath      string
	Runtime         string
	TrustedKeyPaths []string
	DrainTimeout    time.Duration
}

// ServeReadyReport describes the active local broker listener once bound and ready.
type ServeReadyReport struct {
	Status       string   `json:"status" yaml:"status"`
	ProjectRoot  string   `json:"project_root" yaml:"project_root"`
	SocketPath   string   `json:"socket_path" yaml:"socket_path"`
	Permissions  string   `json:"permissions" yaml:"permissions"`
	PeerUID      int      `json:"peer_uid" yaml:"peer_uid"`
	Runtime      string   `json:"runtime" yaml:"runtime"`
	Capabilities []string `json:"capabilities" yaml:"capabilities"`
	AuditLogPath string   `json:"audit_log_path" yaml:"audit_log_path"`
	TrustedKeys  int      `json:"trusted_keys" yaml:"trusted_keys"`
}

func newServeCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewBrokerServeCommandBuilder()
	cmd.RunE = executeServeCmd
	return cmd
}

func executeServeCmd(cmd *cobra.Command, _ []string) error {
	return withBrokerProjectRoot(cmd, func(projectRoot string) error {
		socketOverride, err := cmd.Flags().GetString("socket")
		if err != nil {
			return err
		}
		runtimeRaw, err := cmd.Flags().GetString("runtime")
		if err != nil {
			return err
		}
		trustedKeyPaths, err := clipkg.GetStringList(cmd, "trusted-key")
		if err != nil {
			return err
		}
		quiet, err := isBrokerQuiet(cmd)
		if err != nil {
			return err
		}

		baseCtx := cmd.Context()
		if baseCtx == nil {
			baseCtx = context.Background()
		}
		sigCtx, stop := signal.NotifyContext(baseCtx, os.Interrupt, syscall.SIGTERM)
		defer stop()

		var emitErr error
		serveErr := RunServe(sigCtx, ServeOptions{
			ProjectRoot:     projectRoot,
			SocketPath:      strings.TrimSpace(socketOverride),
			Runtime:         strings.TrimSpace(runtimeRaw),
			TrustedKeyPaths: trustedKeyPaths,
		}, func(ready ServeReadyReport) {
			if quiet {
				return
			}
			emitErr = emitStructuredBrokerReport(cmd, ready, func() {
				printServeReadyHuman(cmd, ready)
			})
		})
		if emitErr != nil {
			return emitErr
		}
		return serveErr
	})
}

// RunServe validates workspace initialization, wires the PrivilegedBroker and container
// adapters, binds the 0600 Unix domain socket with peer UID enforcement, announces
// readiness via onReady, and drains gracefully when ctx is cancelled.
func RunServe(ctx context.Context, opts ServeOptions, onReady func(ServeReadyReport)) error {
	if ctx == nil {
		ctx = context.Background()
	}

	projectRoot, err := validateInitializedWorkspace(opts.ProjectRoot)
	if err != nil {
		return err
	}

	rt, err := resolveServeRuntime(opts.Runtime)
	if err != nil {
		return err
	}

	trustedKeys, err := loadTrustedEd25519Keys(projectRoot, opts.TrustedKeyPaths)
	if err != nil {
		return err
	}

	store, err := guard.NewCapabilityGrantStore(projectRoot, trustedKeys)
	if err != nil {
		return errfmt.Newf("broker serve: initialize capability grant store").Wrap(err)
	}

	auditLog, err := pkgbroker.NewAuditLog(projectRoot)
	if err != nil {
		return errfmt.Newf("broker serve: initialize audit log").Wrap(err)
	}
	if verifyErr := auditLog.VerifyChain(); verifyErr != nil {
		return errfmt.Newf("broker serve: existing audit hash chain failed verification").Wrap(verifyErr)
	}

	pb, err := pkgbroker.NewPrivilegedBroker(store, auditLog)
	if err != nil {
		return errfmt.Newf("broker serve: initialize privileged broker").Wrap(err)
	}

	containerCfg := container.DefaultConfig(rt)
	containerCfg.AllowedBindRoots = []string{projectRoot}
	if regErr := container.RegisterAll(pb, containerCfg); regErr != nil {
		return errfmt.Newf("broker serve: register container adapters").Wrap(regErr)
	}

	sockPath := strings.TrimSpace(opts.SocketPath)
	if sockPath != emptyValue {
		if sockErr := validateServeSocketOverride(sockPath); sockErr != nil {
			return sockErr
		}
	}

	srv, err := pkgbroker.NewSocketServer(pb, pkgbroker.SocketServerConfig{
		ProjectRoot: projectRoot,
		SocketPath:  sockPath,
	})
	if err != nil {
		return errfmt.Newf("broker serve: start unix socket listener").Wrap(err)
	}

	ready := ServeReadyReport{
		Status:       serveStatusListening,
		ProjectRoot:  projectRoot,
		SocketPath:   srv.SocketPath(),
		Permissions:  serveSocketModeLabel,
		PeerUID:      os.Getuid(),
		Runtime:      string(rt),
		Capabilities: pb.RegisteredCapabilities(),
		AuditLogPath: auditLog.Path(),
		TrustedKeys:  len(trustedKeys),
	}
	if onReady != nil {
		onReady(ready)
	}

	<-ctx.Done()

	drainTimeout := opts.DrainTimeout
	if drainTimeout <= 0 {
		drainTimeout = serveDefaultDrainTimeout
	}
	drainCtx, cancel := context.WithTimeout(context.Background(), drainTimeout)
	defer cancel()
	if closeErr := srv.Close(drainCtx); closeErr != nil {
		return errfmt.Newf("broker serve: graceful shutdown failed").Wrap(closeErr)
	}
	return nil
}

func validateInitializedWorkspace(rawRoot string) (string, error) {
	root := strings.TrimSpace(rawRoot)
	if root == emptyValue {
		return emptyValue, errfmt.Errorf("broker serve: project root is required; run inside an initialized ZQK workspace")
	}
	dataDir := filepath.Join(root, paths.ProjectDataDir)
	info, err := fileutil.Stat(dataDir)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return emptyValue, errfmt.Errorf("broker serve: workspace %s is not initialized (missing %s directory); run '%s' first", root, paths.ProjectDataDir, paths.CLIUsage("init"))
		}
		return emptyValue, errfmt.Newf("broker serve: stat workspace data dir %s", dataDir).Wrap(err)
	}
	if !info.IsDir() {
		return emptyValue, errfmt.Errorf("broker serve: %s exists but is not a directory", dataDir)
	}
	return root, nil
}

func resolveServeRuntime(raw string) (container.RuntimeKind, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == emptyValue {
		return container.RuntimeDocker, nil
	}
	rt, err := container.ParseRuntimeKind(trimmed)
	if err != nil {
		return emptyValue, errfmt.Newf("broker serve: invalid --runtime").Wrap(err)
	}
	return rt, nil
}

func validateServeSocketOverride(sockPath string) error {
	if strings.ContainsAny(sockPath, "\x00\r\n") {
		return errfmt.Errorf("broker serve: invalid --socket path %q", sockPath)
	}
	info, err := fileutil.Lstat(sockPath)
	if err == nil && info.IsDir() {
		return errfmt.Errorf("broker serve: --socket path %s is a directory", sockPath)
	}
	return nil
}

func loadTrustedEd25519Keys(projectRoot string, extraPaths []string) (map[string]ed25519.PublicKey, error) {
	keys := make(map[string]ed25519.PublicKey)

	keysDir := filepath.Join(guard.GuardDir(projectRoot), serveTrustedKeysDirName)
	entries, err := fileutil.ReadDir(keysDir)
	if err != nil && !fileutil.IsNotExist(err) {
		return nil, errfmt.Newf("broker serve: read trusted keys directory %s", keysDir).Wrap(err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), servePubKeyFileExt) {
			continue
		}
		keyPath := filepath.Join(keysDir, entry.Name())
		pub, loadErr := loadEd25519PublicKey(keyPath)
		if loadErr != nil {
			return nil, loadErr
		}
		keys[guard.Ed25519KeyID(pub)] = pub
	}

	for _, rawPath := range extraPaths {
		p := strings.TrimSpace(rawPath)
		if p == emptyValue {
			continue
		}
		pub, loadErr := loadEd25519PublicKey(p)
		if loadErr != nil {
			return nil, loadErr
		}
		keys[guard.Ed25519KeyID(pub)] = pub
	}
	return keys, nil
}

func loadEd25519PublicKey(keyPath string) (ed25519.PublicKey, error) {
	data, err := fileutil.ReadFile(keyPath)
	if err != nil {
		return nil, errfmt.Newf("read ed25519 public key %s", keyPath).Wrap(err)
	}

	if block, rest := pem.Decode(data); block != nil && len(rest) >= 0 {
		parsed, parseErr := x509.ParsePKIXPublicKey(block.Bytes)
		if parseErr != nil {
			return nil, errfmt.Newf("parse PKIX ed25519 public key %s", keyPath).Wrap(parseErr)
		}
		pub, ok := parsed.(ed25519.PublicKey)
		if !ok || len(pub) != ed25519.PublicKeySize {
			return nil, errfmt.Errorf("key %s is not an Ed25519 public key", keyPath)
		}
		return pub, nil
	}

	trimmed := strings.TrimSpace(string(data))
	if len(trimmed) == ed25519PubKeyHexLen {
		raw, decErr := hex.DecodeString(trimmed)
		if decErr == nil && len(raw) == ed25519.PublicKeySize {
			return ed25519.PublicKey(raw), nil
		}
	}
	if len(data) == ed25519.PublicKeySize {
		pubCopy := make(ed25519.PublicKey, ed25519.PublicKeySize)
		copy(pubCopy, data)
		return pubCopy, nil
	}

	return nil, errfmt.Errorf("unsupported ed25519 public key format in %s (expected PKIX PEM, 64-char hex, or raw 32-byte key)", keyPath)
}

func printServeReadyHuman(cmd *cobra.Command, r ServeReadyReport) {
	cmd.Printf("Privileged broker listening on %s\n", r.SocketPath)
	cmd.Printf("  Project Root:  %s\n", r.ProjectRoot)
	cmd.Printf("  Permissions:   %s (owner uid=%d)\n", r.Permissions, r.PeerUID)
	cmd.Printf("  Runtime:       %s\n", r.Runtime)
	cmd.Printf("  Capabilities:  %s\n", strings.Join(r.Capabilities, ", "))
	cmd.Printf("  Audit Log:     %s\n", r.AuditLogPath)
	cmd.Printf("  Trusted Keys:  %d\n", r.TrustedKeys)
}

func isBrokerQuiet(cmd *cobra.Command) (bool, error) {
	if f := cmd.Flags().Lookup(cli.FlagQuiet); f != nil {
		return cmd.Flags().GetBool(cli.FlagQuiet)
	}
	return cli.IsQuiet(cmd), nil
}

func resolveBrokerOutputFormat(cmd *cobra.Command) (string, error) {
	if f := cmd.Flags().Lookup("json"); f != nil {
		jsonOut, err := cmd.Flags().GetBool("json")
		if err != nil {
			return emptyValue, err
		}
		if jsonOut {
			return outputFormatJSON, nil
		}
	}
	if f := cmd.Flags().Lookup(cli.FlagFormat); f != nil && f.Changed {
		formatVal, err := cmd.Flags().GetString(cli.FlagFormat)
		if err != nil {
			return emptyValue, err
		}
		return strings.ToLower(strings.TrimSpace(formatVal)), nil
	}
	return outputFormatTable, nil
}

func emitStructuredBrokerReport(cmd *cobra.Command, report any, human func()) error {
	format, err := resolveBrokerOutputFormat(cmd)
	if err != nil {
		return err
	}
	switch format {
	case outputFormatJSON:
		return printJSON(cmd, report)
	case outputFormatYAML:
		return printYAML(cmd, report)
	case emptyValue, outputFormatTable, outputFormatText:
		human()
		return nil
	default:
		return errfmt.Errorf("unsupported output format %q (expected table, json, or yaml)", format)
	}
}

func printYAML(cmd *cobra.Command, v any) error {
	out, err := yaml.Marshal(v)
	if err != nil {
		return errfmt.Newf("marshal yaml").Wrap(err)
	}
	cmd.Print(string(out))
	return nil
}
