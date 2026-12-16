package bundle

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/bundle"
	"github.com/zqk-os/zqk/pkg/strutil"
	"gopkg.in/yaml.v3"
)

const (
	bundleFormatTable = "table"
	bundleFormatJSON  = "json"
	bundleFormatYAML  = "yaml"
	bundleFormatYML   = "yml"

	bundleFlagFile   = "file"
	bundleFlagFormat = "format"

	digestShortLen = 12
	tabPadding     = 3
)

func newValidateCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:          "validate",
		Short:        "Validate a language bundle manifest file before installation",
		SilenceUsage: true,
		RunE:         runBundleValidate,
	}
	cmd.Flags().StringP(bundleFlagFile, "b", "", "Path to language bundle manifest (YAML/JSON)")
	cmd.Flags().StringP(bundleFlagFormat, "f", bundleFormatTable, "Output format (table, json, yaml)")
	return cmd
}

func newVerifyCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:          "verify",
		Short:        "Verify integrity and SHA-256 digests of all installed language bundles",
		SilenceUsage: true,
		RunE:         runBundleVerify,
	}
	cmd.Flags().StringP(bundleFlagFormat, "f", bundleFormatTable, "Output format (table, json, yaml)")
	return cmd
}

func normalizeBundleFormat(raw string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(raw))
	switch normalized {
	case "", bundleFormatTable:
		return bundleFormatTable, nil
	case bundleFormatJSON:
		return bundleFormatJSON, nil
	case bundleFormatYAML, bundleFormatYML:
		return bundleFormatYAML, nil
	default:
		return "", fmt.Errorf("unsupported --format %q: expected table, json, or yaml", raw)
	}
}

func runBundleValidate(cmd *cobra.Command, _ []string) error {
	filePath, err := cmd.Flags().GetString(bundleFlagFile)
	if err != nil {
		return fmt.Errorf("read --%s flag: %w", bundleFlagFile, err)
	}
	if err := strutil.ErrorOnBlank(filePath, "--file flag is required"); err != nil {
		return err
	}

	rawFormat, err := cmd.Flags().GetString(bundleFlagFormat)
	if err != nil {
		return fmt.Errorf("read --%s flag: %w", bundleFlagFormat, err)
	}
	format, err := normalizeBundleFormat(rawFormat)
	if err != nil {
		return err
	}

	report, validationErr := bundle.ValidateManifestFile(filePath)
	if renderErr := renderManifestValidationReport(cmd.OutOrStdout(), format, report); renderErr != nil {
		return renderErr
	}
	if validationErr != nil {
		return fmt.Errorf("bundle manifest validation failed: %w", validationErr)
	}
	return nil
}

func runBundleVerify(cmd *cobra.Command, _ []string) error {
	rawFormat, err := cmd.Flags().GetString(bundleFlagFormat)
	if err != nil {
		return fmt.Errorf("read --%s flag: %w", bundleFlagFormat, err)
	}
	format, err := normalizeBundleFormat(rawFormat)
	if err != nil {
		return err
	}

	reg := bundle.NewRegistry(resolveRoot(cmd))
	audit, err := reg.VerifyInstalled()
	if err != nil {
		return fmt.Errorf("verify installed bundles: %w", err)
	}

	if renderErr := renderWorkspaceBundleAudit(cmd.OutOrStdout(), format, audit); renderErr != nil {
		return renderErr
	}
	if audit.Failed > 0 {
		return fmt.Errorf("bundle verification failed: %d of %d installed bundle(s) failed integrity checks", audit.Failed, audit.Total)
	}
	return nil
}

func renderStructuredPayload(out io.Writer, format string, payload any) (bool, error) {
	switch format {
	case bundleFormatJSON:
		data, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			return true, fmt.Errorf("marshal json report: %w", err)
		}
		if _, err := fmt.Fprintln(out, string(data)); err != nil {
			return true, err
		}
		return true, nil
	case bundleFormatYAML:
		data, err := yaml.Marshal(payload)
		if err != nil {
			return true, fmt.Errorf("marshal yaml report: %w", err)
		}
		if _, err := fmt.Fprint(out, string(data)); err != nil {
			return true, err
		}
		return true, nil
	default:
		return false, nil
	}
}

func renderManifestValidationReport(out io.Writer, format string, report *bundle.ManifestValidationReport) error {
	if handled, err := renderStructuredPayload(out, format, report); handled {
		return err
	}

	w := tabwriter.NewWriter(out, 0, 0, tabPadding, ' ', 0)
	if _, err := fmt.Fprintln(w, "NAME\tLANGUAGE\tVERSION\tSTATUS\tSHA256"); err != nil {
		return err
	}
	name := defaultPlaceholder(report.Name)
	lang := defaultPlaceholder(report.Language)
	version := defaultPlaceholder(report.Version)
	digest := truncateDigest(report.SHA256)
	if _, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", name, lang, version, report.Status, digest); err != nil {
		return err
	}
	if err := w.Flush(); err != nil {
		return err
	}
	for _, issue := range report.Errors {
		if _, err := fmt.Fprintf(out, "error: %s\n", issue); err != nil {
			return err
		}
	}
	return nil
}

func renderWorkspaceBundleAudit(out io.Writer, format string, audit *bundle.WorkspaceBundleAudit) error {
	if handled, err := renderStructuredPayload(out, format, audit); handled {
		return err
	}

	if audit.Total == 0 {
		_, err := fmt.Fprintln(out, "No language bundles currently installed in this workspace.")
		return err
	}

	w := tabwriter.NewWriter(out, 0, 0, tabPadding, ' ', 0)
	if _, err := fmt.Fprintln(w, "NAME\tLANGUAGE\tVERSION\tSTATUS\tSHA256\tERROR"); err != nil {
		return err
	}
	for _, b := range audit.Bundles {
		if _, err := fmt.Fprintf(
			w,
			"%s\t%s\t%s\t%s\t%s\t%s\n",
			defaultPlaceholder(b.Name),
			defaultPlaceholder(b.Language),
			defaultPlaceholder(b.Version),
			b.Status,
			truncateDigest(b.SHA256),
			b.Error,
		); err != nil {
			return err
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	_, err := fmt.Fprintf(out, "\nSummary: %d total, %d valid, %d failed\n", audit.Total, audit.Valid, audit.Failed)
	return err
}

func defaultPlaceholder(val string) string {
	if strings.TrimSpace(val) == "" {
		return "-"
	}
	return val
}

func truncateDigest(digest string) string {
	if digest == "" {
		return "-"
	}
	if len(digest) <= digestShortLen {
		return digest
	}
	return digest[:digestShortLen]
}
