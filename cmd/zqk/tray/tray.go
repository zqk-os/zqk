// Package tray implements the zqk tray command group — named shortcuts over zqk argv (veneer layer).
package tray

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	traypkg "github.com/zqk-os/zqk/pkg/tray"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const emptyValue = ""

// NewTrayCmd returns the tray command group (list, show, explain, run).
func NewTrayCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"Tray — configurable named shortcuts to zqk subcommands",
		"Loads embedded defaults plus optional .zqk/tray.yaml. Each entry is a name, description, and argv slice.",
		"",
		"Use list/show to discover entries; explain prints the resolved command line; run executes the same binary with those args.",
	).
		AddExample("List entries", "%s tray list").
		AddExample("Show one entry", "%s tray show scheduler-status").
		AddExample("Explain resolved argv", "%s tray explain scheduler-status").
		AddExample("Run (dry run)", "%s tray run scheduler-status --dry-run")

	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewServiceTrayCommandBuilder(), &cobra.Command{
		Use: "tray",
	})
	helpBuilder.ApplyToCommand(cmd)

	cmd.AddCommand(newListCmd())
	cmd.AddCommand(newShowCmd())
	cmd.AddCommand(newExplainCmd())
	cmd.AddCommand(newRunCmd())
	cmd.AddCommand(newSignCmd())

	return cmd
}

func resolveRoot(cmd *cobra.Command) (string, error) {
	ctx := cli.GetContext(cmd)
	if ctx == nil {
		return "", errfmt.Errorf("failed to get context")
	}
	projectRoot := strings.TrimSpace(ctx.ProjectRoot)
	if projectRoot == emptyValue {
		projectRoot = cli.ResolveProjectRoot(".")
	}
	if strings.TrimSpace(projectRoot) == emptyValue {
		return "", errfmt.Errorf("project root not found (run from a zqk project or set project root)")
	}
	return projectRoot, nil
}

func loadTrayEntries(cmd *cobra.Command) (string, []traypkg.Entry, error) {
	projectRoot, err := resolveRoot(cmd)
	if err != nil {
		return "", nil, err
	}
	entries, err := traypkg.Load(projectRoot)
	if err != nil {
		return "", nil, err
	}
	return projectRoot, entries, nil
}

func findTrayEntry(cmd *cobra.Command, name string) (string, *traypkg.Entry, error) {
	projectRoot, entries, err := loadTrayEntries(cmd)
	if err != nil {
		return "", nil, err
	}
	entry := traypkg.Find(entries, name)
	if entry == nil {
		return "", nil, errfmt.Errorf("%s", paths.RewriteCanonicalCLIInvocations(fmt.Sprintf("unknown tray entry %q (see: zqk tray list)", name)))
	}
	return projectRoot, entry, nil
}

func newListCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewServiceTrayListCommandBuilder(), &cobra.Command{
		Use:   "list",
		Short: "List tray entry names and descriptions",
		RunE:  runList,
	})
	cli.AddCommonFlags(cmd)
	return cmd
}

func runList(cmd *cobra.Command, _ []string) error {
	projectRoot, entries, err := loadTrayEntries(cmd)
	if err != nil {
		return err
	}
	rows := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		rows = append(rows, map[string]any{
			objects.FieldKeyName:        e.Name,
			objects.FieldKeyDescription: e.Description,
		})
	}
	return cli.FormatOutput(cmd, map[string]any{
		objects.FieldKeyEntries: rows,
		"meta": map[string]any{
			"project_root": projectRoot,
			"count":        len(rows),
		},
	})
}

func newShowCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewServiceTrayShowCommandBuilder(), &cobra.Command{
		Use:   "show <name>",
		Short: "Show one tray entry (name, description, argv)",
		Args:  cobra.ExactArgs(1),
		RunE:  runShow,
	})
	cli.AddCommonFlags(cmd)
	return cmd
}

func runShow(cmd *cobra.Command, args []string) error {
	projectRoot, e, err := findTrayEntry(cmd, args[0])
	if err != nil {
		return err
	}
	return cli.FormatOutput(cmd, map[string]any{
		objects.FieldKeyName:        e.Name,
		objects.FieldKeyDescription: e.Description,
		"argv":                      e.Argv,
		"project_root":              projectRoot,
	})
}

func newExplainCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewServiceTrayExplainCommandBuilder(), &cobra.Command{
		Use:   "explain <name>",
		Short: "Print the shell-style command line for a tray entry",
		Args:  cobra.ExactArgs(1),
		RunE:  runExplain,
	})
	cli.AddCommonFlags(cmd)
	return cmd
}

func runExplain(cmd *cobra.Command, args []string) error {
	_, e, err := findTrayEntry(cmd, args[0])
	if err != nil {
		return err
	}
	bin := filepath.Base(os.Args[0])
	line := traypkg.FormatExplainLine(bin, e.Argv)
	return cli.FormatOutput(cmd, map[string]any{
		objects.FieldKeyName:        e.Name,
		objects.FieldKeyDescription: e.Description,
		"argv":                      e.Argv,
		"command_line":              line,
		"binary":                    bin,
	})
}

func newRunCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewServiceTrayRunCommandBuilder(), &cobra.Command{
		Use:   "run <name> [args...]",
		Short: "Run the zqk binary with the tray entry argv and optional additional arguments",
		Args:  cobra.MinimumNArgs(1),
		RunE:  runRun,
	})
	cmd.Flags().Bool(cli.FlagDryRun, false, "Print argv and exit without executing")
	cli.AddCommonFlags(cmd)
	return cmd
}

func runRun(cmd *cobra.Command, args []string) error {
	projectRoot, e, err := findTrayEntry(cmd, args[0])
	if err != nil {
		return err
	}
	dryRun, err := cmd.Flags().GetBool(cli.FlagDryRun)
	if err != nil {
		return err
	}
	bin := os.Args[0]
	runCtx := cli.CommandContextOr(cmd, context.Background()) // Background: request-or-shutdown derived
	ictx := cli.GetContext(cmd)
	profile := ""
	if ictx != nil {
		profile = ictx.Profile
	}
	logger := logging.GetLoggerFromProfile(profile)

	fullArgv := append(append([]string{}, e.Argv...), args[1:]...)

	isPriv, token := traypkg.IsPrivilegedArgv(fullArgv)
	if isPriv {
		// Reject privileged arguments smuggled or escalated through appended runtime arguments.
		if len(args) > 1 {
			entryPriv, entryToken := traypkg.IsPrivilegedArgv(e.Argv)
			isAppendedPriv, appToken := traypkg.IsPrivilegedArgv(args[1:])
			if !entryPriv && entryToken == "" && (!isAppendedPriv || token != appToken) {
				return errfmt.Errorf("%s", paths.RewriteCanonicalCLIInvocations(fmt.Sprintf("access denied: appended arguments escalate tray entry %q into a privileged command (%s)", e.Name, token)))
			}
			if isAppendedPriv {
				return errfmt.Errorf("%s", paths.RewriteCanonicalCLIInvocations(fmt.Sprintf("access denied: appended arguments to tray entry %q contain restricted flag/command (%s)", e.Name, appToken)))
			}
			return errfmt.Errorf("%s", paths.RewriteCanonicalCLIInvocations(fmt.Sprintf("access denied: appended arguments are not permitted on privileged tray entry %q (%s)", e.Name, token)))
		}

		if e.Signature == "" {
			return errfmt.Errorf("%s", paths.RewriteCanonicalCLIInvocations(fmt.Sprintf("access denied: tray entry %q contains restricted flag/command (%s) and is not cryptographically signed. Use 'zqk tray sign %s' to authorize, or execute directly.", e.Name, token, e.Name)))
		}

		pubHex, err := resolveAuditorPublicKey(projectRoot)
		if err != nil {
			return errfmt.Errorf("access denied: tray entry %q requires signature verification, but failed to load auditor key: %w", e.Name, err)
		}
		if err := traypkg.VerifyEntry(e, pubHex); err != nil {
			return errfmt.Errorf("access denied: tray entry %q signature verification failed: %w", e.Name, err)
		}
	}

	if dryRun {
		logging.Fluent(logger).Info("tray dry-run").
			String("entry", e.Name).
			String("binary", bin).
			String("argv", strings.Join(fullArgv, " ")).
			Log()
		return cli.FormatOutput(cmd, map[string]any{
			"dry_run":      true,
			"entry":        e.Name,
			"binary":       bin,
			"argv":         fullArgv,
			"command_line": traypkg.FormatExplainLine(filepath.Base(bin), fullArgv),
			"project_root": projectRoot,
		})
	}

	c := execwrap.CommandContext(runCtx, bin, fullArgv...) //nolint:gosec // argv from tray manifest (schema-validated); same trust as invoking zqk subcommands manually.
	zqkenv.WireExecForIsolatedProject(c, projectRoot)
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	c.Stdin = os.Stdin
	env := os.Environ()
	if len(c.Env) > 0 {
		env = c.Env
	}
	c.Env = append(env, zqkenv.ExecSource().Name()+"=tray")
	if err := c.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return errfmt.Errorf("tray run: subprocess exited with code %d", exitErr.ExitCode())
		}
		return errfmt.Newf("tray run").Wrap(err)
	}
	return nil
}

func newSignCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewTraySignCommandBuilder()
	cmd.RunE = runSign
	return cmd
}

func runSign(cmd *cobra.Command, args []string) error {
	projectRoot, err := resolveRoot(cmd)
	if err != nil {
		return err
	}
	userPath := datacell.TrayYAMLPath(projectRoot)
	userCfg, targetEntry, err := loadTrayEntryForSigning(userPath, args[0])
	if err != nil {
		return err
	}

	keyPath, err := resolveTraySignKeyPath(cmd, projectRoot)
	if err != nil {
		return err
	}
	signer, err := qa.NewAuditorSigner(keyPath)
	if err != nil {
		return errfmt.Errorf("load auditor signer: %w", err)
	}
	if err := ensureTrayAuditorPublicKeys(projectRoot, keyPath, signer); err != nil {
		return err
	}

	accountID := qa.AuditorAccountID
	if secCtx := pkgctx.GetSecurityContext(cmd.Context()); secCtx != nil && secCtx.AccountID != "" {
		accountID = secCtx.AccountID
	}
	if err := traypkg.SignEntry(targetEntry, signer.PrivateKey(), accountID); err != nil {
		return errfmt.Errorf("sign tray entry %q: %w", strings.TrimSpace(args[0]), err)
	}
	if err := writeSignedTrayManifest(userPath, userCfg); err != nil {
		return err
	}

	return cli.FormatOutput(cmd, map[string]any{
		"status":    "signed",
		"name":      targetEntry.Name,
		"signed_by": targetEntry.SignedBy,
		"signature": targetEntry.Signature,
		"key_path":  keyPath,
	})
}

func loadTrayEntryForSigning(userPath, rawName string) (*traypkg.Config, *traypkg.Entry, error) {
	data, err := fileutil.ReadFile(userPath)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil, nil, errfmt.Errorf("user tray manifest %s does not exist", userPath)
		}
		return nil, nil, errfmt.Errorf("read %s: %w", userPath, err)
	}
	var userCfg traypkg.Config
	if err := yaml.Unmarshal(data, &userCfg); err != nil {
		return nil, nil, errfmt.Newf("parse %s", userPath).Wrap(err)
	}
	name := strings.TrimSpace(rawName)
	for i := range userCfg.Entries {
		if userCfg.Entries[i].Name == name {
			return &userCfg, &userCfg.Entries[i], nil
		}
	}
	return nil, nil, errfmt.Errorf("tray entry %q not found in %s", name, userPath)
}

func resolveTraySignKeyPath(cmd *cobra.Command, projectRoot string) (string, error) {
	var keyPath string
	if cmd.Flags().Lookup("key") != nil {
		val, err := cmd.Flags().GetString("key")
		if err != nil {
			return "", err
		}
		keyPath = strings.TrimSpace(val)
	}
	if keyPath == "" {
		val, err := cmd.Flags().GetString("key-path")
		if err != nil {
			return "", err
		}
		keyPath = strings.TrimSpace(val)
	}
	if keyPath == "" {
		keyPath = strings.TrimSpace(zqkenv.TraySigningKey().Get())
	}
	if strings.HasPrefix(keyPath, "~/") {
		if home, homeErr := fileutil.UserHomeDir(); homeErr == nil && home != "" {
			keyPath = filepath.Join(home, strings.TrimPrefix(keyPath, "~/"))
		}
	}
	if keyPath == "" {
		return qa.ResolveAuditorPrivKeyPath(projectRoot), nil
	}
	if !filepath.IsAbs(keyPath) {
		return filepath.Join(projectRoot, keyPath), nil
	}
	return keyPath, nil
}

func ensureTrayAuditorPublicKeys(projectRoot, keyPath string, signer *qa.AuditorSigner) error {
	// Persist matching public key file alongside private key if not already present.
	pubPath := strings.TrimSuffix(keyPath, ".priv") + ".pub"
	if !fileutil.Exists(pubPath) {
		if writeErr := fileutil.WriteFile(pubPath, []byte(signer.PublicKey()+"\n"), paths.FilePerm644); writeErr != nil {
			return errfmt.Errorf("persist public key: %w", writeErr)
		}
	}
	// When using an external private key, also ensure .zqk/keystore/auditor.pub exists
	// inside the project so verification works without keeping the private key in-repo.
	projectPubPath := filepath.Join(projectRoot, paths.ProjectDataDir, "keystore", "auditor.pub")
	if filepath.Clean(pubPath) != filepath.Clean(projectPubPath) && !fileutil.Exists(projectPubPath) {
		if mkErr := fileutil.MkdirAll(filepath.Dir(projectPubPath), paths.DirPerm755); mkErr == nil {
			if writeErr := fileutil.WriteFile(projectPubPath, []byte(signer.PublicKey()+"\n"), paths.FilePerm644); writeErr != nil {
				logging.LogSwallowedError(writeErr)
			}
		}
	}
	return nil
}

func writeSignedTrayManifest(userPath string, userCfg *traypkg.Config) error {
	var buf bytes.Buffer
	encoder := yaml.NewEncoder(&buf)
	encoder.SetIndent(2)
	if encodeErr := encoder.Encode(userCfg); encodeErr != nil {
		return errfmt.Errorf("encode %s: %w", userPath, encodeErr)
	}
	if err := fileutil.WriteFile(userPath, buf.Bytes(), paths.FilePerm644); err != nil {
		return errfmt.Errorf("write %s: %w", userPath, err)
	}
	return nil
}

// resolveAuditorPublicKey resolves the auditor public key for signature verification without
// requiring the private key or creating unauthenticated keys on disk.
func resolveAuditorPublicKey(projectRoot string) (string, error) {
	// 1. Prefer explicit public key file auditor.pub
	pubPath := filepath.Join(projectRoot, paths.ProjectDataDir, "keystore", "auditor.pub")
	if data, err := fileutil.ReadFile(pubPath); err == nil {
		block, unparsed := pem.Decode(data)
		if len(unparsed) >= 0 && block != nil {
			pubInterface, err := x509.ParsePKIXPublicKey(block.Bytes)
			if err == nil {
				if ecPub, ok := pubInterface.(*ecdsa.PublicKey); ok {
					if encoded, ok := ecdsaPublicKeyCoordinatesHex(ecPub); ok {
						return encoded, nil
					}
				}
			}
		}
		str := strings.TrimSpace(string(data))
		if len(str) >= 64 {
			return str, nil
		}
	}

	// 2. Fall back to existing auditor.priv WITHOUT creating a new key on disk
	privPath := filepath.Join(projectRoot, paths.ProjectDataDir, "keystore", "auditor.priv")
	if data, err := fileutil.ReadFile(privPath); err == nil {
		block, unparsed := pem.Decode(data)
		if len(unparsed) >= 0 && block != nil && (block.Type == "EC PRIVATE KEY" || strings.Contains(block.Type, "PRIVATE KEY")) {
			if priv, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
				pub := priv.PublicKey
				if encoded, ok := ecdsaPublicKeyCoordinatesHex(&pub); ok {
					return encoded, nil
				}
			}
			if privInterface, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
				if ecPriv, ok := privInterface.(*ecdsa.PrivateKey); ok {
					pub := ecPriv.PublicKey
					if encoded, ok := ecdsaPublicKeyCoordinatesHex(&pub); ok {
						return encoded, nil
					}
				}
			}
		}
	}

	return "", errfmt.Errorf("auditor public key not found (neither auditor.pub nor auditor.priv exists in keystore)")
}

// ecdsaPublicKeyCoordinatesHex encodes an ECDSA public key as lowercase hex of X followed by Y.
// The encoding uses the uncompressed SEC 1 representation, whose coordinates are padded to the curve size.
func ecdsaPublicKeyCoordinatesHex(pub *ecdsa.PublicKey) (string, bool) {
	if pub == nil {
		return "", false
	}
	encoded, err := pub.Bytes()
	if err != nil || len(encoded) < 1 || encoded[0] != 0x04 || (len(encoded)-1)%2 != 0 {
		return "", false
	}
	return hex.EncodeToString(encoded[1:]), true
}
