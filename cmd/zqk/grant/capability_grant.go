package grant

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	capabilityGrantIDPrefix       = "CGR-"
	capabilityRequestIDPrefix     = "CGRQ"
	capabilityRequestsDirName     = "capability_requests"
	capabilityRequestFileExt      = ".json"
	capabilityRequestRandBytes    = 4
	journalEventCapabilityRequest = "capability_grant_request"
	capabilityStatusActive        = "active"
	capabilityStatusRevoked       = "revoked"
	capabilityStatusConsumed      = "consumed"
	capabilityStatusExpired       = "expired"
	capabilityStatusInvalid       = "invalid"
	capabilityStatusSpentAlias    = "spent"
	capabilityJSONIndent          = "  "
)

// CapabilityGrantRequestRecord represents a persisted operator-reviewable capability grant request.
type CapabilityGrantRequestRecord struct {
	ID             string                        `json:"id"`
	Capability     string                        `json:"capability"`
	Principal      string                        `json:"principal,omitempty"`
	PersonaRef     string                        `json:"persona_ref,omitempty"`
	Role           string                        `json:"role,omitempty"`
	Lifetime       guard.CapabilityGrantLifetime `json:"lifetime"`
	ExpiresIn      string                        `json:"expires_in,omitempty"`
	Constraints    map[string]any                `json:"constraints,omitempty"`
	Reason         string                        `json:"reason"`
	RequestedBy    string                        `json:"requested_by"`
	RequestedAt    time.Time                     `json:"requested_at"`
	ApproveCommand string                        `json:"approve_command"`
}

// CapabilityGrantListItem pairs a signed CapabilityGrant with its computed lifecycle status.
type CapabilityGrantListItem struct {
	*guard.CapabilityGrant
	Status string `json:"status"`
}

func capabilityRequestsDir(projectRoot string) string {
	return filepath.Join(guard.GuardDir(projectRoot), capabilityRequestsDirName)
}

type parsedCapabilityGrantInput struct {
	capability      string
	account         string
	role            string
	persona         string
	lifetime        guard.CapabilityGrantLifetime
	expiresIn       time.Duration
	constraintSlice []string
	constraints     map[string]any
	reason          string
	jsonOut         bool
}

func parseCapabilityGrantFlags(cmd *cobra.Command, allowEnvDefaultAccount bool) (*parsedCapabilityGrantInput, error) {
	var flags clipkg.FlagBag
	capability := flags.String(cmd, "capability")
	account := flags.String(cmd, "account")
	role := flags.String(cmd, "role")
	persona := flags.String(cmd, "persona")
	lifetimeStr := flags.String(cmd, "lifetime")
	expiresInStr := flags.String(cmd, "expires-in")
	constraintSlice := flags.StringSlice(cmd, "constraint")
	reason := flags.String(cmd, "reason")
	jsonOut := flags.Bool(cmd, "json")
	if err := flags.Err(); err != nil {
		return nil, err
	}

	capability = strings.TrimSpace(capability)
	if capability == emptyValue || strings.ContainsAny(capability, " \t\r\n") {
		return nil, errfmt.Errorf("valid non-blank --capability is required")
	}
	reason = strings.TrimSpace(reason)
	if reason == emptyValue {
		return nil, errfmt.Errorf("--reason is required")
	}

	account = strings.TrimSpace(account)
	role = strings.TrimSpace(role)
	persona = strings.TrimSpace(persona)
	if account == emptyValue && role == emptyValue && persona == emptyValue {
		if allowEnvDefaultAccount {
			if envAcct := strings.TrimSpace(zqkenv.AccountID().Get()); envAcct != emptyValue {
				account = envAcct
			}
		}
		if account == emptyValue && role == emptyValue && persona == emptyValue {
			return nil, errfmt.Errorf("at least one of --account, --persona, or --role is required")
		}
	}

	lifetime, expiresIn, err := parseCapabilityLifetimeAndExpiry(lifetimeStr, expiresInStr)
	if err != nil {
		return nil, err
	}
	constraints, err := parseCapabilityConstraints(constraintSlice)
	if err != nil {
		return nil, err
	}
	return &parsedCapabilityGrantInput{
		capability:      capability,
		account:         account,
		role:            role,
		persona:         persona,
		lifetime:        lifetime,
		expiresIn:       expiresIn,
		constraintSlice: constraintSlice,
		constraints:     constraints,
		reason:          reason,
		jsonOut:         jsonOut,
	}, nil
}

func newRequestCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewGrantRequestCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		in, err := parseCapabilityGrantFlags(cmd, true)
		if err != nil {
			return err
		}

		return withGrantProjectRoot(cmd, func(projectRoot string) error {
			reqID, err := generateCapabilityRequestID()
			if err != nil {
				return err
			}

			actor := resolveGrantActor()
			now := time.Now().UTC()
			expiresFormatted := emptyValue
			if in.expiresIn > 0 {
				expiresFormatted = in.expiresIn.String()
			}

			record := &CapabilityGrantRequestRecord{
				ID:             reqID,
				Capability:     in.capability,
				Principal:      in.account,
				PersonaRef:     in.persona,
				Role:           in.role,
				Lifetime:       in.lifetime,
				ExpiresIn:      expiresFormatted,
				Constraints:    in.constraints,
				Reason:         in.reason,
				RequestedBy:    actor,
				RequestedAt:    now,
				ApproveCommand: buildApproveCommandHint(in.capability, in.account, in.persona, in.role, in.lifetime, expiresFormatted, in.constraintSlice, in.reason),
			}

			if err := saveCapabilityGrantRequest(projectRoot, record); err != nil {
				return err
			}

			if _, jErr := guard.AppendJournalEntry(projectRoot, journalEventCapabilityRequest, actor, map[string]any{
				"request_id":  record.ID,
				"capability":  record.Capability,
				"principal":   record.Principal,
				"persona_ref": record.PersonaRef,
				"role":        record.Role,
				"lifetime":    string(record.Lifetime),
				"expires_in":  record.ExpiresIn,
				"reason":      record.Reason,
			}); jErr != nil {
				return errfmt.Newf("journal capability grant request").Wrap(jErr)
			}

			if in.jsonOut {
				return cli.PrintJSON(cmd, record)
			}
			cmd.Printf("Capability grant request recorded: %s\n", record.ID)
			cmd.Printf("  Capability: %s\n", record.Capability)
			if record.Principal != emptyValue {
				cmd.Printf("  Account:    %s\n", record.Principal)
			}
			if record.PersonaRef != emptyValue {
				cmd.Printf("  Persona:    %s\n", record.PersonaRef)
			}
			if record.Role != emptyValue {
				cmd.Printf("  Role:       %s\n", record.Role)
			}
			cmd.Printf("  Lifetime:   %s\n", record.Lifetime)
			if record.ExpiresIn != emptyValue {
				cmd.Printf("  Expires In: %s\n", record.ExpiresIn)
			}
			cmd.Printf("  Reason:     %s\n", record.Reason)
			cmd.Printf("  Approve:    %s\n", record.ApproveCommand)
			return nil
		})
	}
	return cmd
}

func parseGrantKeyJSONFlags(flags *clipkg.FlagBag, cmd *cobra.Command) (string, bool, error) {
	keyPath := flags.String(cmd, "key")
	jsonOut := flags.Bool(cmd, "json")
	if err := flags.Err(); err != nil {
		return emptyValue, false, err
	}
	return keyPath, jsonOut, nil
}

func resolveApproverSigner(cmd *cobra.Command, keyPath string) (string, string, *guard.CapabilityGrantSigner, ed25519.PrivateKey, error) {
	projectRoot, err := resolveProjectRoot(cmd)
	if err != nil {
		return emptyValue, emptyValue, nil, nil, err
	}
	resolvedKey := guard.ResolveApproverKeyPath(keyPath)
	if resolvedKey == emptyValue {
		return emptyValue, emptyValue, nil, nil, errfmt.Errorf("ed25519 signing key is required (pass --key or set %s)", zqkenv.ApproverKey().Name())
	}
	if err := guard.EnsureExternalKeyPath(projectRoot, resolvedKey); err != nil {
		return emptyValue, emptyValue, nil, nil, err
	}
	privKey, err := guard.LoadEd25519PrivateKeyFile(resolvedKey)
	if err != nil {
		return emptyValue, emptyValue, nil, nil, err
	}
	actor := resolveGrantActor()
	signer, err := guard.NewCapabilityGrantSigner(emptyValue, actor, privKey)
	if err != nil {
		return emptyValue, emptyValue, nil, nil, err
	}
	return projectRoot, actor, signer, privKey, nil
}

func newApproveCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewGrantApproveCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		in, err := parseCapabilityGrantFlags(cmd, false)
		if err != nil {
			return err
		}
		keyPath, err := cmd.Flags().GetString("key")
		if err != nil {
			return err
		}

		projectRoot, _, signer, privKey, err := resolveApproverSigner(cmd, keyPath)
		if err != nil {
			return err
		}

		pub, ok := privKey.Public().(ed25519.PublicKey)
		if !ok {
			return errfmt.Errorf("failed to derive ed25519 public key from signing key")
		}
		trustedKeys, err := guard.LoadTrustedEd25519Keys(projectRoot, nil)
		if err != nil {
			return err
		}
		regPub, registered := trustedKeys[signer.KeyID]
		if !registered || subtle.ConstantTimeCompare(regPub, pub) != 1 {
			return errfmt.Errorf("approver signing key %s is not registered in %s", signer.KeyID, guard.TrustedKeysDir(projectRoot))
		}
		store, err := guard.NewCapabilityGrantStore(projectRoot, trustedKeys)
		if err != nil {
			return err
		}

		issued, err := store.IssueCapabilityGrant(guard.IssueCapabilityGrantRequest{
			Capability:  in.capability,
			Principal:   in.account,
			PersonaRef:  in.persona,
			Role:        in.role,
			Lifetime:    in.lifetime,
			Constraints: in.constraints,
			Reason:      in.reason,
			ExpiresIn:   in.expiresIn,
		}, signer)
		if err != nil {
			return err
		}

		if in.jsonOut {
			return cli.PrintJSON(cmd, issued)
		}
		cmd.Printf("Capability grant approved: %s\n", issued.ID)
		cmd.Printf("  Capability: %s\n", issued.Capability)
		if issued.Principal != emptyValue {
			cmd.Printf("  Account:    %s\n", issued.Principal)
		}
		if issued.PersonaRef != emptyValue {
			cmd.Printf("  Persona:    %s\n", issued.PersonaRef)
		}
		if issued.Role != emptyValue {
			cmd.Printf("  Role:       %s\n", issued.Role)
		}
		cmd.Printf("  Lifetime:   %s\n", issued.Lifetime)
		if issued.ExpiresAt != nil {
			cmd.Printf("  Expires At: %s\n", issued.ExpiresAt.UTC().Format(time.RFC3339))
		}
		cmd.Printf("  Key ID:     %s\n", issued.KeyID)
		cmd.Printf("  Issued By:  %s\n", issued.IssuedBy)
		return nil
	}
	return cmd
}

func runListCapabilityGrants(cmd *cobra.Command, projectRoot, capFilter, statusFilter string, jsonOut bool) error {
	trustedKeys, err := guard.LoadTrustedEd25519Keys(projectRoot, nil)
	if err != nil {
		return err
	}
	store, err := guard.NewCapabilityGrantStore(projectRoot, trustedKeys)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	grants, err := store.ListCapabilityGrants(guard.CapabilityGrantFilter{
		Capability:      strings.TrimSpace(capFilter),
		IncludeRevoked:  true,
		IncludeExpired:  true,
		IncludeConsumed: true,
		Now:             now,
	})
	if err != nil {
		return err
	}

	normalizedStatus := strings.ToLower(strings.TrimSpace(statusFilter))
	if normalizedStatus == capabilityStatusSpentAlias {
		normalizedStatus = capabilityStatusConsumed
	}

	items := make([]CapabilityGrantListItem, 0, len(grants))
	for _, g := range grants {
		st := computeCapabilityGrantStatus(store, g, now)
		if guard.VerifyCapabilityGrant(g, projectRoot, trustedKeys) != nil {
			st = capabilityStatusInvalid
		}
		if normalizedStatus != emptyValue && st != normalizedStatus {
			continue
		}
		items = append(items, CapabilityGrantListItem{
			CapabilityGrant: g,
			Status:          st,
		})
	}

	if jsonOut {
		return cli.PrintJSON(cmd, items)
	}
	if len(items) == 0 {
		cmd.Println("No capability grants found.")
		return nil
	}
	for _, item := range items {
		target := formatCapabilityGrantTarget(item.CapabilityGrant)
		cmd.Printf("%s  [%s]  capability=%s lifetime=%s %s\n",
			item.ID, item.Status, item.Capability, item.Lifetime, target)
	}
	return nil
}

func runRevokeCapabilityGrant(cmd *cobra.Command, projectRoot, grantID, actor, reason string, jsonOut bool) error {
	store, err := guard.NewCapabilityGrantStore(projectRoot, nil)
	if err != nil {
		return err
	}
	rev, err := store.RevokeCapabilityGrant(grantID, actor, reason)
	if err != nil {
		return err
	}
	if jsonOut {
		return cli.PrintJSON(cmd, rev)
	}
	cmd.Printf("Capability grant revoked: %s (revoked_by=%s)\n", rev.GrantID, rev.RevokedBy)
	return nil
}

func computeCapabilityGrantStatus(store *guard.CapabilityGrantStore, g *guard.CapabilityGrant, now time.Time) string {
	return string(store.CapabilityGrantStatusOf(g, now))
}

func formatCapabilityGrantTarget(g *guard.CapabilityGrant) string {
	parts := make([]string, 0, 3)
	if g.Principal != emptyValue {
		parts = append(parts, "account="+g.Principal)
	}
	if g.PersonaRef != emptyValue {
		parts = append(parts, "persona="+g.PersonaRef)
	}
	if g.Role != emptyValue {
		parts = append(parts, "role="+g.Role)
	}
	return strings.Join(parts, " ")
}

func parseCapabilityLifetimeAndExpiry(lifetimeStr, expiresInStr string) (guard.CapabilityGrantLifetime, time.Duration, error) {
	trimmedLifetime := strings.ToLower(strings.TrimSpace(lifetimeStr))
	if trimmedLifetime == emptyValue {
		trimmedLifetime = string(guard.LifetimeOnce)
	}
	lifetime := guard.CapabilityGrantLifetime(trimmedLifetime)
	if !lifetime.IsValid() {
		return emptyValue, 0, errfmt.Errorf("invalid --lifetime %q (must be once, until, or standing)", lifetimeStr)
	}

	var expiresIn time.Duration
	if strings.TrimSpace(expiresInStr) != emptyValue {
		d, err := time.ParseDuration(strings.TrimSpace(expiresInStr))
		if err != nil || d <= 0 {
			return emptyValue, 0, errfmt.Errorf("invalid --expires-in duration %q", expiresInStr)
		}
		expiresIn = d
	}
	if lifetime == guard.LifetimeUntil && expiresIn <= 0 {
		return emptyValue, 0, errfmt.Errorf("--lifetime %q requires a positive --expires-in duration", guard.LifetimeUntil)
	}
	return lifetime, expiresIn, nil
}

func parseCapabilityConstraints(entries []string) (map[string]any, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	out := make(map[string]any, len(entries))
	for _, raw := range entries {
		idx := strings.IndexByte(raw, '=')
		if idx <= 0 {
			return nil, errfmt.Errorf("invalid --constraint %q (expected key=value)", raw)
		}
		key := strings.TrimSpace(raw[:idx])
		valRaw := strings.TrimSpace(raw[idx+1:])
		if key == emptyValue {
			return nil, errfmt.Errorf("invalid --constraint %q (empty key)", raw)
		}
		parsedVal := parseConstraintScalar(valRaw)
		if existing, exists := out[key]; exists {
			switch slice := existing.(type) {
			case []any:
				out[key] = append(slice, parsedVal)
			default:
				out[key] = []any{existing, parsedVal}
			}
		} else {
			out[key] = parsedVal
		}
	}
	return out, nil
}

func parseConstraintScalar(raw string) any {
	switch strings.ToLower(raw) {
	case "true":
		return true
	case "false":
		return false
	}
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return n
	}
	return raw
}

func resolveGrantActor() string {
	actor := strings.TrimSpace(zqkenv.AccountID().Get())
	if actor == emptyValue {
		return pkgctx.SystemAccountID
	}
	return actor
}

func generateCapabilityRequestID() (string, error) {
	buf := make([]byte, capabilityRequestRandBytes)
	if _, err := rand.Read(buf); err != nil {
		return emptyValue, errfmt.Newf("generate capability request id").Wrap(err)
	}
	return fmt.Sprintf("%s-%d-%s", capabilityRequestIDPrefix, time.Now().UTC().UnixNano(), hex.EncodeToString(buf)), nil
}

func saveCapabilityGrantRequest(projectRoot string, rec *CapabilityGrantRequestRecord) error {
	dir := capabilityRequestsDir(projectRoot)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		return errfmt.Newf("create capability requests dir").Wrap(err)
	}
	data, err := json.MarshalIndent(rec, emptyValue, capabilityJSONIndent)
	if err != nil {
		return errfmt.Newf("marshal capability grant request %s", rec.ID).Wrap(err)
	}
	target := filepath.Join(dir, rec.ID+capabilityRequestFileExt)
	return fileutil.WriteFileAtomic(target, data, paths.FilePerm600)
}

func buildApproveCommandHint(
	capability, account, persona, role string,
	lifetime guard.CapabilityGrantLifetime,
	expiresIn string,
	constraints []string,
	reason string,
) string {
	parts := []string{"zqk grant approve", "--capability", capability}
	if account != emptyValue {
		parts = append(parts, "--account", account)
	}
	if persona != emptyValue {
		parts = append(parts, "--persona", persona)
	}
	if role != emptyValue {
		parts = append(parts, "--role", role)
	}
	parts = append(parts, "--lifetime", string(lifetime))
	if expiresIn != emptyValue {
		parts = append(parts, "--expires-in", expiresIn)
	}
	sortedConstraints := append([]string(nil), constraints...)
	sort.Strings(sortedConstraints)
	for _, c := range sortedConstraints {
		parts = append(parts, "--constraint", c)
	}
	parts = append(parts, "--reason", strconv.Quote(reason), "--key", "<approver-ed25519-key>")
	return strings.Join(parts, " ")
}
