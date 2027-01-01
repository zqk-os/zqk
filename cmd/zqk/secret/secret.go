package secret

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/zqk-os/zqk/pkg/authcred"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/secretstore"
)

// Options configures dependencies for the secret command group, enabling
// deterministic unit testing with in-memory or temporary vault stores.
type Options struct {
	ResolveProject func(cmd *cobra.Command) (projectRoot, projectID string, err error)
	OpenStore      func(projectRoot, projectID string) (secretstore.Store, error)
	Stdin          io.Reader
	IsStdinTTY     func() bool
	ReadPassword   func() (string, error)
}

func defaultOptions() Options {
	return Options{
		ResolveProject: defaultResolveProject,
		OpenStore:      defaultOpenStore,
		Stdin:          os.Stdin,
		IsStdinTTY: func() bool {
			return term.IsTerminal(int(os.Stdin.Fd())) //nolint:gosec // G115: file descriptor fits in int on supported platforms
		},
		ReadPassword: func() (string, error) {
			raw, err := term.ReadPassword(int(os.Stdin.Fd())) //nolint:gosec // G115: file descriptor fits in int on supported platforms
			if err != nil {
				return "", err
			}
			return string(raw), nil
		},
	}
}

func normalizeOptions(opts Options) Options {
	def := defaultOptions()
	if opts.ResolveProject == nil {
		opts.ResolveProject = def.ResolveProject
	}
	if opts.OpenStore == nil {
		opts.OpenStore = def.OpenStore
	}
	if opts.Stdin == nil {
		opts.Stdin = def.Stdin
	}
	if opts.IsStdinTTY == nil {
		opts.IsStdinTTY = def.IsStdinTTY
	}
	if opts.ReadPassword == nil {
		opts.ReadPassword = def.ReadPassword
	}
	return opts
}

// NewSecretCmd creates the 'secret' command group for managing project-scoped secrets.
func NewSecretCmd() *cobra.Command {
	return NewSecretCmdWithOptions(defaultOptions())
}

// NewSecretCmdWithOptions creates the 'secret' command group with custom dependency overrides.
func NewSecretCmdWithOptions(opts Options) *cobra.Command {
	opts = normalizeOptions(opts)
	cmd := bldr_cli_cmd_v1.NewSecretCommandBuilder()
	cmd.AddCommand(newSetCmd(opts))
	cmd.AddCommand(newGetCmd(opts))
	cmd.AddCommand(newDeleteCmd(opts))
	cmd.AddCommand(newListCmd(opts))
	return cmd
}

func defaultResolveProject(cmd *cobra.Command) (string, string, error) {
	var projectRoot string
	if cliCtx := cli.GetContext(cmd); cliCtx != nil && cliCtx.Context != nil {
		projectRoot = strings.TrimSpace(cliCtx.ProjectRoot)
	}
	if projectRoot == "" {
		projectRoot = strings.TrimSpace(cli.ResolveProjectRoot("."))
	}
	if projectRoot == "" {
		return "", "", errfmt.Errorf("project root not found")
	}
	projectID, err := authcred.EnsureProjectID(projectRoot)
	if err != nil {
		return "", "", errfmt.Newf("failed to resolve project id").Wrap(err)
	}
	if projectID == "" {
		return "", "", errfmt.Errorf("project id is empty for %s", projectRoot)
	}
	return projectRoot, projectID, nil
}

func defaultOpenStore(_, projectID string) (secretstore.Store, error) {
	return secretstore.ResolveBackend(secretstore.BackendConfig{
		ProjectID: projectID,
	})
}

func resolveScopedStore(cmd *cobra.Command, opts Options) (string, secretstore.Store, error) {
	projectRoot, projectID, err := opts.ResolveProject(cmd)
	if err != nil {
		return "", nil, err
	}
	store, err := opts.OpenStore(projectRoot, projectID)
	if err != nil {
		return "", nil, errfmt.Newf("failed to open secret store").Wrap(err)
	}
	return projectID, store, nil
}

func maskSecretPreview(val string) string {
	if val == "" {
		return ""
	}
	if len(val) <= 6 {
		return "****"
	}
	return fmt.Sprintf("%s****%s", val[:2], val[len(val)-2:])
}
