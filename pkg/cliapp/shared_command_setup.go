package cli

import (
	"context"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/errfmt"
)

const sharedCommandEmptyValue = ""

// ResolveContextProjectRoot returns the project root from the command context,
// falling back to the project discovered from the current directory.
func ResolveContextProjectRoot(cmd *cobra.Command) (string, error) {
	if ctx := GetContext(cmd); ctx != nil && strings.TrimSpace(ctx.ProjectRoot) != sharedCommandEmptyValue {
		return strings.TrimSpace(ctx.ProjectRoot), nil
	}
	root := ResolveProjectRoot(".")
	if strings.TrimSpace(root) == sharedCommandEmptyValue {
		return sharedCommandEmptyValue, errfmt.Errorf("project root not found; run inside a ZQK project")
	}
	return root, nil
}

// ProcessorWithProjectRoot initializes a command processor and resolves its project root.
// fallback supplies the project root when the processor does not have one.
func ProcessorWithProjectRoot(cmd *cobra.Command, fallback func(*cobra.Command) (string, error)) (*Processor, string, error) {
	proc, err := NewProcessor(cmd)
	if err != nil {
		return nil, "", errfmt.Newf("initialize processor").Wrap(err)
	}
	projectRoot := proc.ProjectRoot()
	if strings.TrimSpace(projectRoot) == sharedCommandEmptyValue {
		projectRoot, err = fallback(cmd)
		if err != nil {
			return nil, "", err
		}
	}
	return proc, projectRoot, nil
}

// JSONOutputAndProjectRoot reads the json flag and resolves the command project root.
func JSONOutputAndProjectRoot(cmd *cobra.Command, resolve func(*cobra.Command) (string, error)) (bool, string, error) {
	jsonOut, _ := cmd.Flags().GetBool("json")
	projectRoot, err := resolve(cmd)
	return jsonOut, projectRoot, err
}

// ParseExpiresInDuration parses a positive --expires-in duration.
// An empty value returns a zero duration and no error.
func ParseExpiresInDuration(expiresInStr string) (time.Duration, error) {
	if strings.TrimSpace(expiresInStr) == sharedCommandEmptyValue {
		return 0, nil
	}
	d, err := time.ParseDuration(strings.TrimSpace(expiresInStr))
	if err != nil || d <= 0 {
		return 0, errfmt.Errorf("invalid --expires-in duration %q", expiresInStr)
	}
	return d, nil
}

// AttestationSelectionFlags reads the staged, range, and attestation flags.
func AttestationSelectionFlags(cmd *cobra.Command) (staged bool, commitRange, attestID string) {
	staged, _ = cmd.Flags().GetBool("staged")
	commitRange, _ = cmd.Flags().GetString("range")
	attestID, _ = cmd.Flags().GetString("attestation")
	return staged, commitRange, attestID
}

// CommandContext returns the command context, or context.Background when it is nil.
func CommandContext(cmd *cobra.Command) context.Context {
	return concurrency.ContextOrBackground(cmd.Context())
}

// RequireNoSessionOrStorage marks a command as independent of session and storage.
func RequireNoSessionOrStorage(cmd *cobra.Command) {
	RequireSession(cmd, false)
	RequireStorage(cmd, false)
}

// CheckedBoolFlag reads a boolean flag and returns any flag lookup error.
func CheckedBoolFlag(cmd *cobra.Command, name string) (bool, error) {
	return cmd.Flags().GetBool(name)
}

// CheckedStringFlag reads a string flag and returns any flag lookup error.
func CheckedStringFlag(cmd *cobra.Command, name string) (string, error) {
	return cmd.Flags().GetString(name)
}

// SkillSealVersionAndIssuer reads the version and issuer flags used by skill sealing.
func SkillSealVersionAndIssuer(cmd *cobra.Command) (version, issuer string, err error) {
	version, err = cmd.Flags().GetString("version")
	if err != nil {
		return "", "", err
	}
	issuer, err = cmd.Flags().GetString("issuer")
	if err != nil {
		return "", "", err
	}
	return version, issuer, nil
}

// WithExpiresInDuration parses --expires-in and invokes fn with the parsed duration.
func WithExpiresInDuration(expiresInStr string, fn func(expiresIn time.Duration) error) error {
	expiresIn, err := ParseExpiresInDuration(expiresInStr)
	if err != nil {
		return err
	}
	return fn(expiresIn)
}
