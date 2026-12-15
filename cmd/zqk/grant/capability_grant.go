package grant

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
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
	capabilityStatusSpentAlias    = "spent"
	capabilityJSONIndent          = "  "
	ed25519PrivateKeyHexLen       = ed25519.PrivateKeySize * 2
	ed25519SeedHexLen             = ed25519.SeedSize * 2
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
	capability, _ := cmd.Flags().GetString("capability")
	account, _ := cmd.Flags().GetString("account")
	role, _ := cmd.Flags().GetString("role")
	persona, _ := cmd.Flags().GetString("persona")
	lifetimeStr, _ := cmd.Flags().GetString("lifetime")
	expiresInStr, _ := cmd.Flags().GetString("expires-in")
	constraintSlice, _ := cmd.Flags().GetStringSlice("constraint")
	reason, _ := cmd.Flags().GetString("reason")
	jsonOut, _ := cmd.Flags().GetBool("json")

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

		projectRoot, err := resolveProjectRoot(cmd)
		if err != nil {
			return err
		}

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
			return printJSON(cmd, record)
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
	}
	return cmd
}

func newApproveCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewGrantApproveCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		in, err := parseCapabilityGrantFlags(cmd, false)
		if err != nil {
			return err
		}
		keyPath, _ := cmd.Flags().GetString("key")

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

		privKey, err := loadEd25519PrivateKey(resolvedKey)
		if err != nil {
			return err
		}

		actor := resolveGrantActor()
		signer, err := guard.NewCapabilityGrantSigner(emptyValue, actor, privKey)
		if err != nil {
			return err
		}

		pub, ok := privKey.Public().(ed25519.PublicKey)
		if !ok {
			return errfmt.Errorf("failed to derive ed25519 public key from signing key")
		}
		store, err := guard.NewCapabilityGrantStore(projectRoot, map[string]ed25519.PublicKey{
			signer.KeyID: pub,
		})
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
			return printJSON(cmd, issued)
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
	store, err := guard.NewCapabilityGrantStore(projectRoot, nil)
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
		if normalizedStatus != emptyValue && st != normalizedStatus {
			continue
		}
		items = append(items, CapabilityGrantListItem{
			CapabilityGrant: g,
			Status:          st,
		})
	}

	if jsonOut {
		return printJSON(cmd, items)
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
		return printJSON(cmd, rev)
	}
	cmd.Printf("Capability grant revoked: %s (revoked_by=%s)\n", rev.GrantID, rev.RevokedBy)
	return nil
}

func computeCapabilityGrantStatus(store *guard.CapabilityGrantStore, g *guard.CapabilityGrant, now time.Time) string {
	if store.IsRevoked(g.ID) {
		return capabilityStatusRevoked
	}
	if g.Lifetime == guard.LifetimeOnce && store.IsConsumed(g.ID) {
		return capabilityStatusConsumed
	}
	if g.ExpiresAt != nil && !g.ExpiresAt.IsZero() && !now.Before(g.ExpiresAt.UTC()) {
		return capabilityStatusExpired
	}
	return capabilityStatusActive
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

func loadEd25519PrivateKey(keyPath string) (ed25519.PrivateKey, error) {
	data, err := fileutil.ReadFile(keyPath)
	if err != nil {
		return nil, errfmt.Newf("read ed25519 private key %s", keyPath).Wrap(err)
	}

	if block, _ := pem.Decode(data); block != nil {
		parsed, parseErr := x509.ParsePKCS8PrivateKey(block.Bytes)
		if parseErr != nil {
			return nil, errfmt.Newf("parse PKCS8 ed25519 private key %s", keyPath).Wrap(parseErr)
		}
		priv, ok := parsed.(ed25519.PrivateKey)
		if !ok || len(priv) != ed25519.PrivateKeySize {
			return nil, errfmt.Errorf("key %s is not an Ed25519 private key", keyPath)
		}
		return priv, nil
	}

	trimmed := strings.TrimSpace(string(data))
	if len(trimmed) == ed25519PrivateKeyHexLen {
		raw, decErr := hex.DecodeString(trimmed)
		if decErr == nil && len(raw) == ed25519.PrivateKeySize {
			return ed25519.PrivateKey(raw), nil
		}
	}
	if len(trimmed) == ed25519SeedHexLen {
		seed, decErr := hex.DecodeString(trimmed)
		if decErr == nil && len(seed) == ed25519.SeedSize {
			return ed25519.NewKeyFromSeed(seed), nil
		}
	}
	if len(data) == ed25519.PrivateKeySize {
		keyCopy := make(ed25519.PrivateKey, ed25519.PrivateKeySize)
		copy(keyCopy, data)
		return keyCopy, nil
	}

	return nil, errfmt.Errorf("unsupported ed25519 private key format in %s (expected PKCS8 PEM, 128-char hex key, 64-char hex seed, or raw 64-byte key)", keyPath)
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
