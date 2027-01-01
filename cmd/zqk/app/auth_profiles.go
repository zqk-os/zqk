package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/authprofile"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/secretstore"
)

// ProfileAuthOptions configures dependencies for OAuth profile login and
// profile listing commands, enabling deterministic testing with in-memory
// secret stores and mock OAuth servers.
type ProfileAuthOptions struct {
	OpenStore    func() (secretstore.Store, error)
	ProfilesPath func() (string, error)
	OpenBrowser  func(authURL string) error
	HTTPClient   *http.Client
	LookupEnv    func(string) (string, bool)
	GOOS         string
}

func defaultProfileAuthOptions() ProfileAuthOptions {
	return ProfileAuthOptions{
		OpenStore: func() (secretstore.Store, error) {
			return secretstore.ResolveBackend(secretstore.BackendConfig{})
		},
		ProfilesPath: authprofile.DefaultProfilesPath,
	}
}

func normalizeProfileAuthOptions(opts ProfileAuthOptions) ProfileAuthOptions {
	def := defaultProfileAuthOptions()
	if opts.OpenStore == nil {
		opts.OpenStore = def.OpenStore
	}
	if opts.ProfilesPath == nil {
		opts.ProfilesPath = def.ProfilesPath
	}
	return opts
}

// NewAuthProfilesCmd returns the 'auth profiles' command.
func NewAuthProfilesCmd() *cobra.Command {
	return NewAuthProfilesCmdWithOptions(defaultProfileAuthOptions())
}

// NewAuthProfilesCmdWithOptions returns the 'auth profiles' command with injectable options.
func NewAuthProfilesCmdWithOptions(opts ProfileAuthOptions) *cobra.Command {
	opts = normalizeProfileAuthOptions(opts)
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewAuthProfilesCommandBuilder(), &cobra.Command{
		Use: "profiles",
	})
	cli.RequireStorage(cmd, false)
	cli.RequireSession(cmd, false)
	cli.BindAsyncProgress(cmd, func(c *cobra.Command, _ []string) error {
		return runAuthProfiles(c, opts)
	})
	cli.AddCommonFlags(cmd)
	return cmd
}

func readStringFlag(cmd *cobra.Command, name string) (string, error) {
	v, err := cmd.Flags().GetString(name)
	if err != nil {
		return "", errfmt.Errorf("read --%s: %w", name, err)
	}
	return v, nil
}

func runProfileLogin(cmd *cobra.Command, opts ProfileAuthOptions) error {
	opts = normalizeProfileAuthOptions(opts)

	providerRaw, err := readStringFlag(cmd, "provider")
	if err != nil {
		return err
	}
	profileName, err := readStringFlag(cmd, "profile")
	if err != nil {
		return err
	}
	scopes, err := cmd.Flags().GetStringSlice("scopes")
	if err != nil {
		return errfmt.Errorf("read --scopes: %w", err)
	}
	clientID, err := readStringFlag(cmd, "client-id")
	if err != nil {
		return err
	}
	issuer, err := readStringFlag(cmd, "issuer")
	if err != nil {
		return err
	}
	authURL, err := readStringFlag(cmd, "auth-url")
	if err != nil {
		return err
	}
	tokenURL, err := readStringFlag(cmd, "token-url")
	if err != nil {
		return err
	}
	deviceAuthURL, err := readStringFlag(cmd, "device-auth-url")
	if err != nil {
		return err
	}
	deviceFlow, err := cmd.Flags().GetBool("device-flow")
	if err != nil {
		return errfmt.Errorf("read --device-flow: %w", err)
	}

	if strings.TrimSpace(providerRaw) == "" {
		return errfmt.Errorf("--provider is required when --profile is specified (google, github, microsoft, sso)")
	}
	provider, err := authprofile.ParseProvider(providerRaw)
	if err != nil {
		return err
	}
	if strings.TrimSpace(profileName) == "" {
		profileName = string(provider)
	}
	if err := authprofile.ValidateProfileName(profileName); err != nil {
		return err
	}

	profilesPath, err := opts.ProfilesPath()
	if err != nil {
		return errfmt.Newf("failed to resolve profiles path").Wrap(err)
	}
	store, err := opts.OpenStore()
	if err != nil {
		return errfmt.Newf("failed to open OS keychain secret store").Wrap(err)
	}

	ctx := concurrency.ContextOrBackground(cmd.Context())
	out := cmd.ErrOrStderr()

	res, err := authprofile.Login(ctx, authprofile.LoginOptions{
		Provider:    provider,
		ProfileName: profileName,
		Overrides: authprofile.ProviderOverrides{
			ClientID:      clientID,
			Issuer:        issuer,
			AuthURL:       authURL,
			TokenURL:      tokenURL,
			DeviceAuthURL: deviceAuthURL,
			Scopes:        scopes,
		},
		DeviceFlow:   deviceFlow,
		HTTPClient:   opts.HTTPClient,
		OpenBrowser:  opts.OpenBrowser,
		Out:          out,
		Store:        store,
		ProfilesPath: profilesPath,
		LookupEnv:    opts.LookupEnv,
		GOOS:         opts.GOOS,
	})
	if err != nil {
		return err
	}

	return renderProfileLoginOutput(cmd, res)
}

func renderProfileLoginOutput(cmd *cobra.Command, res *authprofile.LoginResult) error {
	format, err := readStringFlag(cmd, "format")
	if err != nil {
		return err
	}
	if strings.EqualFold(strings.TrimSpace(format), "json") {
		payload, err := json.MarshalIndent(res, "", "  ")
		if err != nil {
			return err
		}
		return cli.WriteOutput(cmd, append(payload, '\n'))
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Authenticated profile %q (%s via %s)\n", res.Profile.Name, res.Profile.Provider, res.Flow)
	if res.Profile.Email != "" {
		fmt.Fprintf(&b, "  email: %s\n", res.Profile.Email)
	}
	if res.Profile.Subject != "" {
		fmt.Fprintf(&b, "  subject: %s\n", res.Profile.Subject)
	}
	fmt.Fprintf(&b, "  keychain_key_ref: %s\n", res.KeychainKeyRef)
	fmt.Fprintf(&b, "  profiles_path: %s\n", res.ProfilesPath)
	return cli.WriteOutput(cmd, []byte(b.String()))
}

func runAuthProfiles(cmd *cobra.Command, opts ProfileAuthOptions) error {
	opts = normalizeProfileAuthOptions(opts)
	profilesPath, err := opts.ProfilesPath()
	if err != nil {
		return errfmt.Newf("failed to resolve profiles path").Wrap(err)
	}
	store, err := authprofile.LoadProfiles(profilesPath)
	if err != nil {
		return err
	}

	format, err := readStringFlag(cmd, "format")
	if err != nil {
		return err
	}
	if strings.EqualFold(strings.TrimSpace(format), "json") {
		payload, err := json.MarshalIndent(store, "", "  ")
		if err != nil {
			return err
		}
		return cli.WriteOutput(cmd, append(payload, '\n'))
	}

	profiles := store.SortedProfiles()
	if len(profiles) == 0 {
		return cli.WriteOutput(cmd, []byte("No authentication profiles configured.\n"))
	}

	var b strings.Builder
	for _, p := range profiles {
		marker := " "
		if p.Name == store.Active {
			marker = "*"
		}
		fmt.Fprintf(&b, "%s %s\tprovider=%s\tkeychain=%s", marker, p.Name, p.Provider, p.KeychainKeyRef)
		if p.Email != "" {
			fmt.Fprintf(&b, "\temail=%s", p.Email)
		}
		if !p.ExpiresAt.IsZero() {
			fmt.Fprintf(&b, "\texpires=%s", p.ExpiresAt.Format(cliTimeFormat))
		}
		b.WriteByte('\n')
	}
	return cli.WriteOutput(cmd, []byte(b.String()))
}

const cliTimeFormat = "2006-01-02T15:04:05Z07:00"

// NewLoginCmdWithProfileOptions returns the login command with injectable
// OAuth profile dependencies for testing.
func NewLoginCmdWithProfileOptions(opts ProfileAuthOptions) *cobra.Command {
	loginCmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewAuthLoginCommandBuilder(), &cobra.Command{
		Use: "login",
	})
	cli.RequireStorage(loginCmd, false)
	cli.RequireSession(loginCmd, false)
	cli.BindAsyncProgress(loginCmd, func(cmd *cobra.Command, _ []string) error {
		return runLoginWithProfileOptions(cmd, opts)
	})
	cli.AddCommonFlags(loginCmd)
	return loginCmd
}

func runLogin(cmd *cobra.Command, _ []string) error {
	return runLoginWithProfileOptions(cmd, defaultProfileAuthOptions())
}

func runLoginWithProfileOptions(cmd *cobra.Command, opts ProfileAuthOptions) error {
	provider, err := readStringFlag(cmd, "provider")
	if err != nil {
		return err
	}
	profile, err := readStringFlag(cmd, "profile")
	if err != nil {
		return err
	}
	if strings.TrimSpace(provider) != "" || strings.TrimSpace(profile) != "" {
		return runProfileLogin(cmd, opts)
	}
	return runSessionLogin(cmd)
}
