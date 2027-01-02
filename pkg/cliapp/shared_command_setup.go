package cli

import (
	"context"
	"strings"
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
)

const sharedCommandEmptyValue = ""

// RequireInitializedProjectRoot resolves the active project root and verifies that
// an initialized kernel directory (.zqk) exists, refusing before any storage or
// processor initialization can create a stray .zqk directory in a non-project dir.
func RequireInitializedProjectRoot(cmd *cobra.Command) (string, error) {
	if cmd != nil {
		if ctx := GetContext(cmd); ctx != nil {
			if explicit := strings.TrimSpace(ctx.ProjectRoot); explicit != sharedCommandEmptyValue && explicit != "." {
				if paths.IsValidProjectRoot(explicit) {
					return explicit, nil
				}
				return sharedCommandEmptyValue, errfmt.Errorf("kernel not initialized: run '%s' to initialize project kernel (project root %q has no %s directory)", paths.CLIUsage("system", "init"), explicit, paths.ProjectDataDir)
			}
		}
	}
	root := strings.TrimSpace(ResolveProjectRoot("."))
	if root == sharedCommandEmptyValue || !paths.IsValidProjectRoot(root) {
		return sharedCommandEmptyValue, errfmt.Errorf("kernel not initialized: run '%s' to initialize project kernel (project root not found; run inside a ZQK project)", paths.CLIUsage("system", "init"))
	}
	return root, nil
}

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

// WithInitializedProcessor verifies an initialized project root (.zqk) before
// constructing a Processor, preventing non-project directories from being polluted
// with .zqk/wal, .zqk/state, or .zqk/process.
func WithInitializedProcessor(handler func(cmd *cobra.Command, args []string, proc *Processor) error) func(cmd *cobra.Command, args []string) error {
	return func(cmd *cobra.Command, args []string) error {
		if _, err := RequireInitializedProjectRoot(cmd); err != nil {
			return err
		}
		return WithProcessor(handler)(cmd, args)
	}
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
	jsonOut := OptionalBoolFlag(cmd, "json")
	projectRoot, err := resolve(cmd)
	return jsonOut, projectRoot, err
}

// JSONOutputAndProjectRootAfterFlags validates a prior flag-read error before reading
// the json flag and resolving the command project root.
func JSONOutputAndProjectRootAfterFlags(cmd *cobra.Command, flagErr error, resolve func(*cobra.Command) (string, error)) (bool, string, error) {
	if flagErr != nil {
		return false, sharedCommandEmptyValue, flagErr
	}
	return JSONOutputAndProjectRoot(cmd, resolve)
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
	staged = OptionalBoolFlag(cmd, "staged")
	commitRange = optionalStringFlag(cmd, "range")
	attestID = optionalStringFlag(cmd, "attestation")
	return staged, commitRange, attestID
}

// OptionalBoolFlag reads a boolean flag, returning false when cmd is nil,
// the flag is undefined, or reading the flag fails.
func OptionalBoolFlag(cmd *cobra.Command, name string) bool {
	if cmd == nil || cmd.Flags().Lookup(name) == nil {
		return false
	}
	val, err := cmd.Flags().GetBool(name)
	if err != nil {
		logging.LogSwallowedError(err)
		return false
	}
	return val
}

// RequireContextAndLogger returns the command CLI context and its profile logger,
// or an error when the command context has not been initialized.
func RequireContextAndLogger(cmd *cobra.Command) (*Context, logging.Logger, error) {
	ctx := GetContext(cmd)
	if ctx == nil {
		return nil, nil, errfmt.Errorf("failed to get context")
	}
	return ctx, logging.GetLoggerFromProfile(ctx.Profile), nil
}

func optionalStringFlag(cmd *cobra.Command, name string) string {
	val, err := cmd.Flags().GetString(name)
	if err != nil {
		logging.LogSwallowedError(err)
		return sharedCommandEmptyValue
	}
	return val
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

// BuildWorkflowCheckCommand constructs a workflow adherence check command with standard
// help metadata, zero-arg validation, storage requirement, and async progress binding.
func BuildWorkflowCheckCommand(use string, runE func(*cobra.Command, []string) error) *cobra.Command {
	builder := clipkg.NewCommandBuilder(use)
	builder.WithShort("Validates adherence to the prescriptive workflow")
	help := clipkg.DynamicHelpBuilder("Validates adherence to the prescriptive workflow")
	help.WithDescriptionLines("Validates branch naming, active item in current plan, git state, and branch base.")
	builder.WithHelpBuilder(help)
	builder.WithArgs(cobra.ExactArgs(0))
	builder.WithCommonFlagsExcluding(AddCommonFlagsExcluding, []string{"format", "output", "verbose", "quiet", "timeout", "columns"})

	return BindAsyncStorageCommand(builder.Build(), runE)
}

// BindAsyncStorageCommand binds async progress tracking and marks storage required on cmd.
func BindAsyncStorageCommand(cmd *cobra.Command, runE func(*cobra.Command, []string) error) *cobra.Command {
	BindAsyncProgress(cmd, runE)
	RequireStorage(cmd, true)
	return cmd
}
