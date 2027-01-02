package feed

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/secretstore"
)

const (
	bridgeSecretFlagFromStdin = "from-stdin"
	bridgeSecretFlagEnv       = "env"
	bridgeSecretFlagChannel   = "channel"
	maxBridgeSecretInputBytes = 64 * 1024
)

type bridgeSecretOptions struct {
	OpenStore    func() secretstore.Store
	Getenv       func(string) string
	Stdin        io.Reader
	IsStdinTTY   func() bool
	ReadPassword func() (string, error)
}

func defaultBridgeSecretOptions() bridgeSecretOptions {
	return bridgeSecretOptions{
		OpenStore: openDefaultBridgeSecretStore,
		Getenv:    os.Getenv,
		Stdin:     os.Stdin,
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

func normalizeBridgeSecretOptions(opts bridgeSecretOptions) bridgeSecretOptions {
	def := defaultBridgeSecretOptions()
	if opts.OpenStore == nil {
		opts.OpenStore = def.OpenStore
	}
	if opts.Getenv == nil {
		opts.Getenv = def.Getenv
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

// NewBridgeSecretCmd creates the `zqk feed bridge-secret` command group.
func NewBridgeSecretCmd() *cobra.Command {
	return newBridgeSecretCmdWithOptions(defaultBridgeSecretOptions())
}

func newBridgeSecretCmdWithOptions(opts bridgeSecretOptions) *cobra.Command {
	opts = normalizeBridgeSecretOptions(opts)
	cmd := bldr_cli_cmd_v1.NewFeedBridgeSecretCommandBuilder()
	cmd.AddCommand(newBridgeSecretSetCmdWithOptions(opts))
	cmd.AddCommand(newBridgeSecretDeleteCmdWithOptions(opts))
	cmd.AddCommand(newBridgeSecretStatusCmdWithOptions(opts))
	return cmd
}

func newBridgeSecretSetCmdWithOptions(opts bridgeSecretOptions) *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedBridgeSecretSetCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return runBridgeSecretSet(cmd, args, opts)
	}
	return cmd
}

func newBridgeSecretDeleteCmdWithOptions(opts bridgeSecretOptions) *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedBridgeSecretDeleteCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return runBridgeSecretDelete(cmd, args, opts)
	}
	return cmd
}

func newBridgeSecretStatusCmdWithOptions(opts bridgeSecretOptions) *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedBridgeSecretStatusCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return runBridgeSecretStatus(cmd, args, opts)
	}
	return cmd
}

func resolveBridgeCredentialSpec(keyOrName string) (bridgeCredentialSpec, error) {
	needle := strings.TrimSpace(keyOrName)
	for _, spec := range omnichannelBridgeCredentialSpecs {
		if strings.EqualFold(needle, spec.secretKey) || strings.EqualFold(needle, spec.name) {
			return spec, nil
		}
		for _, envVar := range spec.envVars {
			if strings.EqualFold(needle, envVar) {
				return spec, nil
			}
		}
	}
	validKeys := make([]string, 0, len(omnichannelBridgeCredentialSpecs))
	for _, spec := range omnichannelBridgeCredentialSpecs {
		validKeys = append(validKeys, spec.secretKey)
	}
	return bridgeCredentialSpec{}, errfmt.Errorf("unknown bridge credential %q (valid keys: %s)", keyOrName, strings.Join(validKeys, ", "))
}

func readBridgeSecretInput(cmd *cobra.Command, spec bridgeCredentialSpec, fromStdin bool, envName string, opts bridgeSecretOptions) (string, error) {
	if fromStdin && envName != "" {
		return "", errfmt.Errorf("cannot specify both --%s and --%s", bridgeSecretFlagFromStdin, bridgeSecretFlagEnv)
	}
	if envName != "" {
		val := strings.TrimSpace(opts.Getenv(envName))
		if val == "" {
			return "", errfmt.Errorf("environment variable %s is unset or empty", envName)
		}
		return val, nil
	}
	if fromStdin || !opts.IsStdinTTY() {
		raw, err := io.ReadAll(io.LimitReader(opts.Stdin, maxBridgeSecretInputBytes+1))
		if err != nil {
			return "", errfmt.Newf("read secret from stdin").Wrap(err)
		}
		if len(raw) > maxBridgeSecretInputBytes {
			return "", errfmt.Errorf("secret input exceeds maximum size of %d bytes", maxBridgeSecretInputBytes)
		}
		val := strings.TrimSpace(strings.TrimRight(string(raw), "\r\n"))
		if val == "" {
			return "", errfmt.Errorf("secret value from stdin must not be empty")
		}
		return val, nil
	}
	if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "Enter secret value for %s (%s): ", spec.secretKey, spec.name); err != nil {
		return "", err
	}
	raw, err := opts.ReadPassword()
	if _, printErr := fmt.Fprintln(cmd.ErrOrStderr()); printErr != nil {
		logging.LogSwallowedError(printErr)
	}
	if err != nil {
		return "", errfmt.Newf("read secret from terminal").Wrap(err)
	}
	val := strings.TrimSpace(strings.TrimRight(raw, "\r\n"))
	if val == "" {
		return "", errfmt.Errorf("secret value must not be empty")
	}
	return val, nil
}

func withAuthenticatedBridgeSecretSpec(
	cmd *cobra.Command,
	args []string,
	opts bridgeSecretOptions,
	fn func(cmd *cobra.Command, spec bridgeCredentialSpec, store secretstore.Store) error,
) error {
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		if _, err := requireAuthenticatedFeedProcessor(proc); err != nil {
			return err
		}
		spec, err := resolveBridgeCredentialSpec(args[0])
		if err != nil {
			return err
		}
		store := opts.OpenStore()
		if store == nil {
			return errfmt.Errorf("bridge secret store unavailable or locked")
		}
		return fn(cmd, spec, store)
	})(cmd, nil)
}

func runBridgeSecretSet(cmd *cobra.Command, args []string, opts bridgeSecretOptions) error {
	return withAuthenticatedBridgeSecretSpec(cmd, args, opts, func(cmd *cobra.Command, spec bridgeCredentialSpec, store secretstore.Store) error {
		var flags clipkg.FlagBag
		fromStdin := flags.Bool(cmd, bridgeSecretFlagFromStdin)
		envName := strings.TrimSpace(flags.String(cmd, bridgeSecretFlagEnv))
		if err := flags.Err(); err != nil {
			return err
		}
		val, err := readBridgeSecretInput(cmd, spec, fromStdin, envName, opts)
		if err != nil {
			return err
		}
		if err := store.Set(cmd.Context(), spec.secretKey, val); err != nil {
			return errfmt.Errorf("store bridge secret %q: %s", spec.secretKey, redactBridgeSecretsInError(err, val))
		}
		return cli.FormatOutput(cmd, map[string]any{
			"status":                       "stored",
			"name":                         spec.name,
			"key":                          spec.secretKey,
			bridgeFieldCredentialsRedacted: true,
		})
	})
}

func runBridgeSecretDelete(cmd *cobra.Command, args []string, opts bridgeSecretOptions) error {
	return withAuthenticatedBridgeSecretSpec(cmd, args, opts, func(cmd *cobra.Command, spec bridgeCredentialSpec, store secretstore.Store) error {
		if err := store.Delete(cmd.Context(), spec.secretKey); err != nil {
			return errfmt.Errorf("delete bridge secret %q: %s", spec.secretKey, redactSecretStoreBackendError(err))
		}
		return cli.FormatOutput(cmd, map[string]any{
			"status":                       "deleted",
			"name":                         spec.name,
			"key":                          spec.secretKey,
			bridgeFieldCredentialsRedacted: true,
		})
	})
}

type bridgeSecretStatusEntry struct {
	Name       string   `json:"name" yaml:"name"`
	SecretKey  string   `json:"secret_key" yaml:"secret_key"`
	EnvVars    []string `json:"env_vars" yaml:"env_vars"`
	Source     string   `json:"source" yaml:"source"`
	Configured bool     `json:"configured" yaml:"configured"`
}

func filterBridgeSpecsByChannel(channel string) ([]bridgeCredentialSpec, error) {
	ch := strings.ToLower(strings.TrimSpace(channel))
	if ch == "" {
		return omnichannelBridgeCredentialSpecs, nil
	}
	var out []bridgeCredentialSpec
	prefix := "bridge/" + ch + "/"
	for _, spec := range omnichannelBridgeCredentialSpecs {
		if strings.HasPrefix(spec.secretKey, prefix) {
			out = append(out, spec)
		}
	}
	if len(out) == 0 {
		return nil, errfmt.Errorf("unknown bridge channel %q (expected discord, slack, telegram, signal, twilio, sms, or generic)", channel)
	}
	return out, nil
}

func runBridgeSecretStatus(cmd *cobra.Command, _ []string, opts bridgeSecretOptions) error {
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		if _, err := requireAuthenticatedFeedProcessor(proc); err != nil {
			return err
		}
		var flags clipkg.FlagBag
		channel := flags.String(cmd, bridgeSecretFlagChannel)
		if err := flags.Err(); err != nil {
			return err
		}
		specs, err := filterBridgeSpecsByChannel(channel)
		if err != nil {
			return err
		}
		store := opts.OpenStore()
		entries := make([]bridgeSecretStatusEntry, 0, len(specs))
		var ssCount, envCount, missingCount int
		for _, spec := range specs {
			_, src, resErr := resolveCredentialSourceWithAliases(cmd.Context(), store, spec.secretKey, opts.Getenv, spec.envVars...)
			if resErr != nil {
				src = "error"
			}
			switch src {
			case discordSourceSecretStore:
				ssCount++
			case discordSourceEnv:
				envCount++
			case discordSourceMissing:
				missingCount++
			}
			entries = append(entries, bridgeSecretStatusEntry{
				Name:       spec.name,
				SecretKey:  spec.secretKey,
				EnvVars:    spec.envVars,
				Source:     src,
				Configured: src == discordSourceSecretStore || src == discordSourceEnv,
			})
		}
		return cli.FormatOutput(cmd, map[string]any{
			"secretstore_available":        store != nil,
			bridgeFieldCredentialsRedacted: true,
			"secretstore_count":            ssCount,
			"env_count":                    envCount,
			"missing_count":                missingCount,
			"credentials":                  entries,
		})
	})(cmd, nil)
}
