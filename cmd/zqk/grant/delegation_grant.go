package grant

import (
	"crypto/ed25519"
	"encoding/json"
	"strings"
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const delegationGrantIDPrefix = "DGR-"

// DelegationGrantListItem pairs a signed DelegationGrant with its verification status.
type DelegationGrantListItem struct {
	*guard.DelegationGrant
	Status   string `json:"status"`
	Verified bool   `json:"verified"`
}

func newDelegateCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewGrantDelegateCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		var flags clipkg.FlagBag
		delegator := flags.String(cmd, "delegator")
		delegateSeat := flags.String(cmd, "delegate-seat")
		delegatePersona := flags.String(cmd, "delegate-persona")
		allowSlice := flags.StringSlice(cmd, "allow")
		excludeSlice := flags.StringSlice(cmd, "exclude")
		expiresInStr := flags.String(cmd, "expires-in")
		reason := flags.String(cmd, "reason")
		keyPath := flags.String(cmd, "key")
		jsonOut := flags.Bool(cmd, "json")
		if err := flags.Err(); err != nil {
			return err
		}

		var expiresIn time.Duration
		if strings.TrimSpace(expiresInStr) != emptyValue {
			d, err := time.ParseDuration(strings.TrimSpace(expiresInStr))
			if err != nil || d <= 0 {
				return errfmt.Errorf("invalid --expires-in duration %q", expiresInStr)
			}
			expiresIn = d
		}

		projectRoot, err := resolveProjectRoot(cmd)
		if err != nil {
			return err
		}

		resolvedKey := guard.ResolveApproverKeyPath(keyPath)
		if resolvedKey == emptyValue {
			return errfmt.Errorf("ed25519 signing key is required (pass --key or set %s)", zqkenv.ApproverKey().Name())
		}
		if err := guard.EnsureExternalKeyPath(projectRoot, resolvedKey); err != nil {
			return err
		}

		privKey, err := guard.LoadEd25519PrivateKeyFile(resolvedKey)
		if err != nil {
			return err
		}

		actor := resolveGrantActor()
		if strings.TrimSpace(delegator) == emptyValue {
			delegator = actor
		}
		signer, err := guard.NewCapabilityGrantSigner(emptyValue, actor, privKey)
		if err != nil {
			return err
		}

		store, err := guard.NewDelegationGrantStore(projectRoot)
		if err != nil {
			return err
		}

		issued, err := store.IssueDelegationGrant(guard.IssueDelegationGrantRequest{
			Delegator:                 delegator,
			DelegateSeat:              delegateSeat,
			DelegatePersona:           delegatePersona,
			AllowedInstructionClasses: allowSlice,
			Exclusions:                excludeSlice,
			Reason:                    reason,
			ExpiresIn:                 expiresIn,
		}, signer)
		if err != nil {
			return err
		}

		if jsonOut {
			return cli.PrintJSON(cmd, issued)
		}
		cmd.Printf("Delegation grant issued: %s\n", issued.ID)
		cmd.Printf("  Delegator:  %s\n", issued.Delegator)
		if issued.DelegateSeat != emptyValue {
			cmd.Printf("  Seat:       %s\n", issued.DelegateSeat)
		}
		if issued.DelegatePersona != emptyValue {
			cmd.Printf("  Persona:    %s\n", issued.DelegatePersona)
		}
		cmd.Printf("  Allow:      %s\n", strings.Join(issued.AllowedInstructionClasses, ", "))
		if len(issued.Exclusions) > 0 {
			cmd.Printf("  Exclude:    %s\n", strings.Join(issued.Exclusions, ", "))
		}
		if issued.ExpiresAt != nil {
			cmd.Printf("  Expires At: %s\n", issued.ExpiresAt.UTC().Format(time.RFC3339))
		}
		cmd.Printf("  Key ID:     %s\n", issued.KeyID)
		return nil
	}
	return cmd
}

func newVerifyCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewGrantVerifyCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		var flags clipkg.FlagBag
		seat := flags.String(cmd, "seat")
		persona := flags.String(cmd, "persona")
		instructionClass := flags.String(cmd, "instruction-class")
		jsonOut, projectRoot, err := cli.JSONOutputAndProjectRootAfterFlags(cmd, flags.Err(), resolveProjectRoot)
		if err != nil {
			return err
		}

		store, err := guard.NewDelegationGrantStore(projectRoot)
		if err != nil {
			return err
		}

		res, verErr := store.VerifyDelegationGrant(guard.VerifyDelegationRequest{
			GrantID:          args[0],
			Seat:             seat,
			Persona:          persona,
			InstructionClass: instructionClass,
		})
		if jsonOut && res != nil {
			if printErr := cli.PrintJSON(cmd, res); printErr != nil {
				return printErr
			}
			return verErr
		}
		if verErr != nil {
			cmd.PrintErrf("Delegation verification failed (%s, exit=%d): %s\n", res.Status, res.ExitCode, res.Reason)
			return verErr
		}
		cmd.Printf("Delegation grant verified: %s (status=%s)\n", res.Grant.ID, res.Status)
		cmd.Printf("  Delegator: %s\n", res.Grant.Delegator)
		if res.Grant.DelegateSeat != emptyValue {
			cmd.Printf("  Seat:      %s\n", res.Grant.DelegateSeat)
		}
		if res.Grant.DelegatePersona != emptyValue {
			cmd.Printf("  Persona:   %s\n", res.Grant.DelegatePersona)
		}
		cmd.Printf("  Allow:     %s\n", strings.Join(res.Grant.AllowedInstructionClasses, ", "))
		if len(res.Grant.Exclusions) > 0 {
			cmd.Printf("  Exclude:   %s\n", strings.Join(res.Grant.Exclusions, ", "))
		}
		cmd.Printf("  Key ID:    %s\n", res.Grant.KeyID)
		return nil
	}
	return cmd
}

func newExportCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewGrantExportCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		var flags clipkg.FlagBag
		outPath := flags.String(cmd, "out")
		sourceKernel := flags.String(cmd, "source-kernel")
		jsonOut, projectRoot, err := cli.JSONOutputAndProjectRootAfterFlags(cmd, flags.Err(), resolveProjectRoot)
		if err != nil {
			return err
		}

		store, err := guard.NewDelegationGrantStore(projectRoot)
		if err != nil {
			return err
		}
		bundle, err := store.ExportDelegationBundle(args[0], sourceKernel)
		if err != nil {
			return err
		}

		if strings.TrimSpace(outPath) != emptyValue {
			data, mErr := json.MarshalIndent(bundle, emptyValue, capabilityJSONIndent)
			if mErr != nil {
				return errfmt.Newf("marshal delegation bundle").Wrap(mErr)
			}
			if wErr := fileutil.WriteFileAtomic(strings.TrimSpace(outPath), data, paths.FilePerm600); wErr != nil {
				return errfmt.Newf("write delegation bundle %s", outPath).Wrap(wErr)
			}
			if jsonOut {
				return cli.PrintJSON(cmd, map[string]any{
					"exported": true,
					"grant_id": bundle.Grant.ID,
					"out":      strings.TrimSpace(outPath),
				})
			}
			cmd.Printf("Exported delegation bundle %s -> %s\n", bundle.Grant.ID, strings.TrimSpace(outPath))
			return nil
		}
		return cli.PrintJSON(cmd, bundle)
	}
	return cmd
}

func newImportCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewGrantImportCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		jsonOut, projectRoot, err := cli.JSONOutputAndProjectRoot(cmd, resolveProjectRoot)
		if err != nil {
			return err
		}

		rawPath := strings.TrimSpace(args[0])
		var data []byte
		if rawPath == "-" {
			data, err = fileutil.ReadFile("/dev/stdin")
		} else {
			data, err = fileutil.ReadFile(rawPath)
		}
		if err != nil {
			return errfmt.Newf("read delegation bundle %s", rawPath).Wrap(err)
		}

		var bundle guard.DelegationBundle
		if err := json.Unmarshal(data, &bundle); err != nil {
			return errfmt.Newf("parse delegation bundle %s", rawPath).Wrap(err)
		}
		if bundle.Grant == nil {
			// Also allow importing a raw signed DelegationGrant JSON directly.
			var rawGrant guard.DelegationGrant
			if gErr := json.Unmarshal(data, &rawGrant); gErr == nil && strings.HasPrefix(rawGrant.ID, delegationGrantIDPrefix) {
				bundle = guard.DelegationBundle{
					Schema: guard.DelegationBundleSchema,
					Grant:  &rawGrant,
				}
			}
		}

		store, err := guard.NewDelegationGrantStore(projectRoot)
		if err != nil {
			return err
		}
		imported, err := store.ImportDelegationBundle(&bundle, resolveGrantActor(), time.Now().UTC())
		if err != nil {
			return err
		}

		if jsonOut {
			return cli.PrintJSON(cmd, imported)
		}
		cmd.Printf("Imported delegation grant: %s (key_id=%s)\n", imported.ID, imported.KeyID)
		return nil
	}
	return cmd
}

func newTrustAnchorCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewGrantTrustAnchorCommandBuilder()
	cmd.AddCommand(newTrustAnchorAddCmd())
	cmd.AddCommand(newTrustAnchorListCmd())
	cmd.AddCommand(newTrustAnchorRemoveCmd())
	return cmd
}

func newTrustAnchorAddCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewGrantTrustAnchorAddCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		var flags clipkg.FlagBag
		pubKeyInput := flags.String(cmd, "public-key")
		keyID := flags.String(cmd, "key-id")
		label := flags.String(cmd, "label")
		jsonOut, projectRoot, err := cli.JSONOutputAndProjectRootAfterFlags(cmd, flags.Err(), resolveProjectRoot)
		if err != nil {
			return err
		}

		trimmedInput := strings.TrimSpace(pubKeyInput)
		if fileutil.Exists(trimmedInput) {
			rawBytes, readErr := fileutil.ReadFile(trimmedInput)
			if readErr != nil {
				return errfmt.Newf("read public key file %s", trimmedInput).Wrap(readErr)
			}
			trimmedInput = string(rawBytes)
		}

		anchor, err := guard.RegisterTrustAnchor(projectRoot, keyID, trimmedInput, label, resolveGrantActor())
		if err != nil {
			return err
		}
		if jsonOut {
			return cli.PrintJSON(cmd, anchor)
		}
		cmd.Printf("Trust anchor registered: %s\n", anchor.KeyID)
		if anchor.Label != emptyValue {
			cmd.Printf("  Label:      %s\n", anchor.Label)
		}
		cmd.Printf("  Public Key: %s\n", anchor.PublicKey)
		return nil
	}
	return cmd
}

func newTrustAnchorListCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewGrantTrustAnchorListCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		jsonOut, projectRoot, err := cli.JSONOutputAndProjectRoot(cmd, resolveProjectRoot)
		if err != nil {
			return err
		}
		anchors, err := guard.ListTrustAnchors(projectRoot)
		if err != nil {
			return err
		}
		if jsonOut {
			return cli.PrintJSON(cmd, anchors)
		}
		if len(anchors) == 0 {
			cmd.Println("No trust anchors registered.")
			return nil
		}
		for _, a := range anchors {
			cmd.Printf("%s  label=%q  registered_by=%s\n", a.KeyID, a.Label, a.RegisteredBy)
		}
		return nil
	}
	return cmd
}

func newTrustAnchorRemoveCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewGrantTrustAnchorRemoveCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		jsonOut, projectRoot, err := cli.JSONOutputAndProjectRoot(cmd, resolveProjectRoot)
		if err != nil {
			return err
		}
		if err := guard.RemoveTrustAnchor(projectRoot, args[0], resolveGrantActor()); err != nil {
			return err
		}
		if jsonOut {
			return cli.PrintJSON(cmd, map[string]any{"removed": true, "key_id": strings.TrimSpace(args[0])})
		}
		cmd.Printf("Trust anchor removed: %s\n", strings.TrimSpace(args[0]))
		return nil
	}
	return cmd
}

func runListDelegationGrants(cmd *cobra.Command, projectRoot, seatFilter, statusFilter string, jsonOut bool) error {
	store, err := guard.NewDelegationGrantStore(projectRoot)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	grants, err := store.ListDelegationGrants(guard.DelegationGrantFilter{
		DelegateSeat:   strings.TrimSpace(seatFilter),
		IncludeRevoked: true,
		IncludeExpired: true,
		Now:            now,
	})
	if err != nil {
		return err
	}

	normalizedStatus := strings.ToLower(strings.TrimSpace(statusFilter))
	items := make([]DelegationGrantListItem, 0, len(grants))
	for _, g := range grants {
		res, _ := store.VerifyDelegationGrant(guard.VerifyDelegationRequest{
			GrantID: g.ID,
			Now:     now,
		})
		st := guard.DelegationStatusInvalid
		verified := false
		if res != nil {
			st = res.Status
			verified = res.Valid
		}
		if normalizedStatus != emptyValue && st != normalizedStatus {
			continue
		}
		items = append(items, DelegationGrantListItem{
			DelegationGrant: g,
			Status:          st,
			Verified:        verified,
		})
	}

	if jsonOut {
		return cli.PrintJSON(cmd, items)
	}
	if len(items) == 0 {
		cmd.Println("No delegation grants found.")
		return nil
	}
	for _, item := range items {
		target := item.DelegateSeat
		if target == emptyValue {
			target = item.DelegatePersona
		}
		cmd.Printf("%s  [%s]  verified=%v delegator=%s delegate=%s allow=%s\n",
			item.ID, item.Status, item.Verified, item.Delegator, target, strings.Join(item.AllowedInstructionClasses, ","))
	}
	return nil
}

func runRevokeDelegationGrant(cmd *cobra.Command, projectRoot, grantID, actor, reason string, jsonOut bool) error {
	store, err := guard.NewDelegationGrantStore(projectRoot)
	if err != nil {
		return err
	}
	rev, err := store.RevokeDelegationGrant(grantID, actor, reason)
	if err != nil {
		return err
	}
	if jsonOut {
		return cli.PrintJSON(cmd, rev)
	}
	cmd.Printf("Delegation grant revoked: %s (revoked_by=%s)\n", rev.GrantID, rev.RevokedBy)
	return nil
}

// Unused import guard for ed25519 if needed by future helpers.
var _ = ed25519.PublicKeySize
