package ca

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/authcred"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/pki"
	"github.com/zqk-os/zqk/pkg/secretstore"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	flagProject = "project"
	flagForce   = "force"
	flagFormat  = "format"

	formatText  = "text"
	formatTable = "table"
	formatJSON  = "json"
	formatYAML  = "yaml"
)

type secretStoreOpener func(ctx context.Context) (secretstore.Store, error)

func defaultSecretStoreOpener(_ context.Context) (secretstore.Store, error) {
	return secretstore.ResolveBackend(secretstore.BackendConfig{})
}

type caInitPayload struct {
	ProjectID   string `json:"project_id" yaml:"project_id"`
	CertPath    string `json:"cert_path" yaml:"cert_path"`
	Subject     string `json:"subject" yaml:"subject"`
	Serial      string `json:"serial" yaml:"serial"`
	Fingerprint string `json:"fingerprint_sha256" yaml:"fingerprint_sha256"`
	NotBefore   string `json:"not_before" yaml:"not_before"`
	NotAfter    string `json:"not_after" yaml:"not_after"`
	KeyStored   bool   `json:"key_stored" yaml:"key_stored"`
}

type caStatusPayload struct {
	Initialized     bool   `json:"initialized" yaml:"initialized"`
	ProjectID       string `json:"project_id,omitempty" yaml:"project_id,omitempty"`
	CertPath        string `json:"cert_path" yaml:"cert_path"`
	Subject         string `json:"subject,omitempty" yaml:"subject,omitempty"`
	Serial          string `json:"serial,omitempty" yaml:"serial,omitempty"`
	Fingerprint     string `json:"fingerprint_sha256,omitempty" yaml:"fingerprint_sha256,omitempty"`
	NotBefore       string `json:"not_before,omitempty" yaml:"not_before,omitempty"`
	NotAfter        string `json:"not_after,omitempty" yaml:"not_after,omitempty"`
	Expired         bool   `json:"expired,omitempty" yaml:"expired,omitempty"`
	KeychainPresent bool   `json:"keychain_present" yaml:"keychain_present"`
}

// NewCACmd creates the top-level `zqk ca` command group.
func NewCACmd() *cobra.Command {
	return newCACmdWithStore(defaultSecretStoreOpener)
}

func newCACmdWithStore(openStore secretStoreOpener) *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewCaCommandBuilder()
	cmd.AddCommand(newInitCmdWithStore(openStore))
	cmd.AddCommand(newStatusCmdWithStore(openStore))
	return cmd
}

// NewInitCmd creates the `zqk ca init` subcommand.
func NewInitCmd() *cobra.Command {
	return newInitCmdWithStore(defaultSecretStoreOpener)
}

func newInitCmdWithStore(openStore secretStoreOpener) *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewCaInitCommandBuilder()
	cmd.RunE = cli.WithProcessor(func(c *cobra.Command, _ []string, proc *cli.Processor) error {
		return runCAInit(c, proc, openStore)
	})
	return cmd
}

// NewStatusCmd creates the `zqk ca status` subcommand.
func NewStatusCmd() *cobra.Command {
	return newStatusCmdWithStore(defaultSecretStoreOpener)
}

func newStatusCmdWithStore(openStore secretStoreOpener) *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewCaStatusCommandBuilder()
	cmd.RunE = cli.WithProcessor(func(c *cobra.Command, _ []string, proc *cli.Processor) error {
		return runCAStatus(c, proc, openStore)
	})
	return cmd
}

func resolveCAInputs(cmd *cobra.Command, proc *cli.Processor) (projectRoot, projectID, format string, flags clipkg.FlagBag, err error) {
	if proc == nil || strings.TrimSpace(proc.ProjectRoot()) == "" {
		return "", "", "", flags, errfmt.Errorf("project root is required")
	}
	projectID = strings.TrimSpace(flags.String(cmd, flagProject))
	format, err = normalizeFormat(flags.String(cmd, flagFormat))
	if err != nil {
		return "", "", "", flags, err
	}
	return proc.ProjectRoot(), projectID, format, flags, nil
}

func runCAInit(cmd *cobra.Command, proc *cli.Processor, openStore secretStoreOpener) error {
	projectRoot, projectID, format, flags, err := resolveCAInputs(cmd, proc)
	if err != nil {
		return err
	}
	force := flags.Bool(cmd, flagForce)

	certPath := pki.ProjectCACertPath(projectRoot)
	if !force {
		if _, statErr := fileutil.Stat(certPath); statErr == nil {
			return errfmt.Errorf("project CA already initialized at %s (use --force to overwrite)", certPath)
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return errfmt.Errorf("check existing project CA: %w", statErr)
		}
	}

	if projectID == "" {
		projectID, err = authcred.EnsureProjectID(projectRoot)
		if err != nil {
			return errfmt.Errorf("resolve project ID: %w", err)
		}
	}

	ctx := proc.OperationContext()
	store, err := openStore(ctx)
	if err != nil {
		return errfmt.Errorf("open secret store: %w", err)
	}

	caCert, err := pki.InitProjectCA(ctx, store, projectRoot, projectID)
	if err != nil {
		return errfmt.Errorf("initialize project CA: %w", err)
	}

	sum := sha256.Sum256(caCert.Raw)
	payload := caInitPayload{
		ProjectID:   projectID,
		CertPath:    certPath,
		Subject:     caCert.Subject.String(),
		Serial:      caCert.SerialNumber.String(),
		Fingerprint: hex.EncodeToString(sum[:]),
		NotBefore:   caCert.NotBefore.UTC().Format(time.RFC3339),
		NotAfter:    caCert.NotAfter.UTC().Format(time.RFC3339),
		KeyStored:   true,
	}

	return writeCAInitOutput(cmd.OutOrStdout(), format, payload)
}

func runCAStatus(cmd *cobra.Command, proc *cli.Processor, openStore secretStoreOpener) error {
	projectRoot, projectID, format, _, err := resolveCAInputs(cmd, proc)
	if err != nil {
		return err
	}

	certPath := pki.ProjectCACertPath(projectRoot)
	caCert, _, err := pki.LoadProjectCA(projectRoot)
	if err != nil {
		if errors.Is(err, pki.ErrMissingProjectCA) {
			payload := caStatusPayload{
				Initialized:     false,
				ProjectID:       firstNonEmpty(projectID, authcred.ReadProjectID(projectRoot)),
				CertPath:        certPath,
				KeychainPresent: false,
			}
			return writeCAStatusOutput(cmd.OutOrStdout(), format, payload)
		}
		return errfmt.Errorf("load project CA: %w", err)
	}

	if projectID == "" && len(caCert.Subject.OrganizationalUnit) > 0 {
		projectID = strings.TrimSpace(caCert.Subject.OrganizationalUnit[0])
	}
	if projectID == "" {
		projectID = authcred.ReadProjectID(projectRoot)
	}

	keyPresent := false
	if projectID != "" && openStore != nil {
		ctx := proc.OperationContext()
		if store, storeErr := openStore(ctx); storeErr == nil && store != nil {
			if secretKey, keyErr := secretstore.FormatKey(projectID, pki.SecretNamespacePKI, pki.SecretKeyProjectCAKey); keyErr == nil {
				if val, getErr := store.Get(ctx, secretKey); getErr == nil && val != "" {
					keyPresent = true
				}
			}
		}
	}

	sum := sha256.Sum256(caCert.Raw)
	payload := caStatusPayload{
		Initialized:     true,
		ProjectID:       projectID,
		CertPath:        certPath,
		Subject:         caCert.Subject.String(),
		Serial:          caCert.SerialNumber.String(),
		Fingerprint:     hex.EncodeToString(sum[:]),
		NotBefore:       caCert.NotBefore.UTC().Format(time.RFC3339),
		NotAfter:        caCert.NotAfter.UTC().Format(time.RFC3339),
		Expired:         time.Now().UTC().After(caCert.NotAfter),
		KeychainPresent: keyPresent,
	}

	return writeCAStatusOutput(cmd.OutOrStdout(), format, payload)
}

func normalizeFormat(raw string) (string, error) {
	f := strings.ToLower(strings.TrimSpace(raw))
	if f == "" {
		return formatText, nil
	}
	switch f {
	case formatText, formatTable, formatJSON, formatYAML:
		return f, nil
	default:
		return "", errfmt.Errorf("unsupported format %q (expected text, table, json, or yaml)", raw)
	}
}

func writeCAInitOutput(w io.Writer, format string, payload caInitPayload) error {
	switch format {
	case formatJSON:
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(payload)
	case formatYAML:
		data, err := yaml.Marshal(payload)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	case formatTable, formatText:
		_, err := fmt.Fprintf(
			w,
			"Project CA initialized\n  Project ID:  %s\n  Cert Path:   %s\n  Subject:     %s\n  Serial:      %s\n  Fingerprint: %s\n  Valid Until: %s\n  Key Stored:  %t\n",
			payload.ProjectID,
			payload.CertPath,
			payload.Subject,
			payload.Serial,
			payload.Fingerprint,
			payload.NotAfter,
			payload.KeyStored,
		)
		return err
	default:
		return errfmt.Errorf("unsupported format %q", format)
	}
}

func writeCAStatusOutput(w io.Writer, format string, payload caStatusPayload) error {
	switch format {
	case formatJSON:
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(payload)
	case formatYAML:
		data, err := yaml.Marshal(payload)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	case formatTable, formatText:
		if !payload.Initialized {
			_, err := fmt.Fprintf(w, "Project CA: not initialized (expected at %s)\n", payload.CertPath)
			return err
		}
		_, err := fmt.Fprintf(
			w,
			"Project CA Status\n  Initialized:      %t\n  Project ID:       %s\n  Cert Path:        %s\n  Subject:          %s\n  Serial:           %s\n  Fingerprint:      %s\n  Valid From:       %s\n  Valid Until:      %s\n  Expired:          %t\n  Keychain Present: %t\n",
			payload.Initialized,
			payload.ProjectID,
			payload.CertPath,
			payload.Subject,
			payload.Serial,
			payload.Fingerprint,
			payload.NotBefore,
			payload.NotAfter,
			payload.Expired,
			payload.KeychainPresent,
		)
		return err
	default:
		return errfmt.Errorf("unsupported format %q", format)
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
