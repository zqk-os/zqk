package broker

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	constraintKeyImagePrefix = "image_prefix"
	constraintKeyNetworkMode = "network_mode"
	forbiddenNetworkModeHost = "host"

	ed25519PrivateKeyHexLen = ed25519.PrivateKeySize * 2
	ed25519SeedHexLen       = ed25519.SeedSize * 2
)

// GrantIssueInput holds the validated inputs for issuing a signed CGR-* capability grant.
type GrantIssueInput struct {
	Subject     string
	PersonaRef  string
	Role        string
	Capability  string
	Lifetime    string
	Expires     string
	ImagePrefix string
	NetworkMode string
	Reason      string
	KeyPath     string
	IssuedBy    string
}

// GrantIssueReport is the structured output of `zqk broker grants issue`.
// Private signing keys and raw signatures are intentionally omitted.
type GrantIssueReport struct {
	ID          string         `json:"id" yaml:"id"`
	Status      string         `json:"status" yaml:"status"`
	Capability  string         `json:"capability" yaml:"capability"`
	Subject     string         `json:"subject,omitempty" yaml:"subject,omitempty"`
	PersonaRef  string         `json:"persona_ref,omitempty" yaml:"persona_ref,omitempty"`
	Role        string         `json:"role,omitempty" yaml:"role,omitempty"`
	Lifetime    string         `json:"lifetime" yaml:"lifetime"`
	Constraints map[string]any `json:"constraints,omitempty" yaml:"constraints,omitempty"`
	Reason      string         `json:"reason,omitempty" yaml:"reason,omitempty"`
	IssuedBy    string         `json:"issued_by" yaml:"issued_by"`
	IssuedAt    time.Time      `json:"issued_at" yaml:"issued_at"`
	ExpiresAt   *time.Time     `json:"expires_at,omitempty" yaml:"expires_at,omitempty"`
	KeyID       string         `json:"key_id" yaml:"key_id"`
}

func newGrantsIssueCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewBrokerGrantsIssueCommandBuilder()
	cmd.RunE = executeGrantsIssueCmd
	return cmd
}

func executeGrantsIssueCmd(cmd *cobra.Command, _ []string) error {
	return withBrokerProjectRoot(cmd, func(projectRoot string) error {
		in, err := readGrantIssueFlags(cmd)
		if err != nil {
			return err
		}
		report, err := IssueBrokerCapabilityGrant(projectRoot, in, time.Now().UTC())
		if err != nil {
			return err
		}
		return emitStructuredBrokerReport(cmd, report, func() {
			printGrantIssueHuman(cmd, report)
		})
	})
}

func readGrantIssueFlags(cmd *cobra.Command) (GrantIssueInput, error) {
	subject, err := cmd.Flags().GetString("subject")
	if err != nil {
		return GrantIssueInput{}, err
	}
	persona, err := cmd.Flags().GetString("persona")
	if err != nil {
		return GrantIssueInput{}, err
	}
	role, err := cmd.Flags().GetString("role")
	if err != nil {
		return GrantIssueInput{}, err
	}
	capability, err := cmd.Flags().GetString("capability")
	if err != nil {
		return GrantIssueInput{}, err
	}
	lifetime, err := cmd.Flags().GetString("lifetime")
	if err != nil {
		return GrantIssueInput{}, err
	}
	expires, err := cmd.Flags().GetString("expires")
	if err != nil {
		return GrantIssueInput{}, err
	}
	imagePrefix, err := cmd.Flags().GetString("image-prefix")
	if err != nil {
		return GrantIssueInput{}, err
	}
	networkMode, err := cmd.Flags().GetString("network-mode")
	if err != nil {
		return GrantIssueInput{}, err
	}
	reason, err := cmd.Flags().GetString("reason")
	if err != nil {
		return GrantIssueInput{}, err
	}
	keyPath, err := cmd.Flags().GetString("key")
	if err != nil {
		return GrantIssueInput{}, err
	}

	return GrantIssueInput{
		Subject:     subject,
		PersonaRef:  persona,
		Role:        role,
		Capability:  capability,
		Lifetime:    lifetime,
		Expires:     expires,
		ImagePrefix: imagePrefix,
		NetworkMode: networkMode,
		Reason:      reason,
		KeyPath:     keyPath,
		IssuedBy:    resolveRevokeActor(),
	}, nil
}

// IssueBrokerCapabilityGrant validates all inputs fail-closed, loads the external Ed25519
// signing key, signs and persists the CGR-* capability grant, and returns a structured report.
func IssueBrokerCapabilityGrant(projectRoot string, in GrantIssueInput, now time.Time) (GrantIssueReport, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}

	subject := strings.TrimSpace(in.Subject)
	persona := strings.TrimSpace(in.PersonaRef)
	role := strings.TrimSpace(in.Role)
	if subject == emptyValue && persona == emptyValue && role == emptyValue {
		return GrantIssueReport{}, errfmt.Errorf("a non-blank --subject (or --persona/--role) is required; example: %s",
			paths.CLIUsage("broker", "grants", "issue", "--subject", "agent-seat-1", "--capability", "container.build", "--lifetime", "once", "--key", "<approver-key>"))
	}

	capability, err := validateGrantIssueCapability(in.Capability)
	if err != nil {
		return GrantIssueReport{}, err
	}

	lifetime, err := parseGrantIssueLifetime(in.Lifetime)
	if err != nil {
		return GrantIssueReport{}, err
	}

	expiresAt, err := parseGrantIssueExpiry(in.Expires, lifetime, now)
	if err != nil {
		return GrantIssueReport{}, err
	}

	constraints, err := buildGrantIssueConstraints(in.ImagePrefix, in.NetworkMode)
	if err != nil {
		return GrantIssueReport{}, err
	}

	privKey, pubKey, err := resolveAndLoadGrantSigningKey(projectRoot, in.KeyPath)
	if err != nil {
		return GrantIssueReport{}, err
	}

	issuer := strings.TrimSpace(in.IssuedBy)
	if issuer == emptyValue {
		issuer = resolveRevokeActor()
	}
	signer, err := guard.NewCapabilityGrantSigner(emptyValue, issuer, privKey)
	if err != nil {
		return GrantIssueReport{}, errfmt.Newf("initialize capability grant signer").Wrap(err)
	}

	store, err := guard.NewCapabilityGrantStore(projectRoot, map[string]ed25519.PublicKey{
		signer.KeyID: pubKey,
	})
	if err != nil {
		return GrantIssueReport{}, errfmt.Newf("open capability grant store; run '%s' to inspect broker health", paths.CLIUsage("broker", "doctor")).Wrap(err)
	}

	issued, err := store.IssueCapabilityGrant(guard.IssueCapabilityGrantRequest{
		Capability:  capability,
		Principal:   subject,
		PersonaRef:  persona,
		Role:        role,
		Lifetime:    lifetime,
		Constraints: constraints,
		Reason:      strings.TrimSpace(in.Reason),
		ExpiresAt:   expiresAt,
		Now:         now,
	}, signer)
	if err != nil {
		return GrantIssueReport{}, errfmt.Newf("issue capability grant").Wrap(err)
	}

	return GrantIssueReport{
		ID:          issued.ID,
		Status:      string(store.CapabilityGrantStatusOf(issued, now)),
		Capability:  issued.Capability,
		Subject:     issued.Principal,
		PersonaRef:  issued.PersonaRef,
		Role:        issued.Role,
		Lifetime:    string(issued.Lifetime),
		Constraints: issued.Constraints,
		Reason:      issued.Reason,
		IssuedBy:    issued.IssuedBy,
		IssuedAt:    issued.IssuedAt,
		ExpiresAt:   issued.ExpiresAt,
		KeyID:       issued.KeyID,
	}, nil
}

func validateGrantIssueCapability(raw string) (string, error) {
	capName := strings.TrimSpace(raw)
	if capName == emptyValue || strings.ContainsAny(capName, " \t\r\n") {
		return emptyValue, errfmt.Errorf("valid non-blank --capability is required (for example container.build, container.run, or container.pull)")
	}
	parts := strings.Split(capName, ".")
	if len(parts) < 2 {
		return emptyValue, errfmt.Errorf("invalid --capability %q (expected <domain>.<action>, for example container.build)", raw)
	}
	for _, part := range parts {
		if part == emptyValue || !isValidCapabilitySegment(part) {
			return emptyValue, errfmt.Errorf("invalid --capability %q (segments must contain only letters, digits, '_' or '-')", raw)
		}
	}
	return capName, nil
}

func isValidCapabilitySegment(segment string) bool {
	for i := 0; i < len(segment); i++ {
		c := segment[i]
		isLower := c >= 'a' && c <= 'z'
		isUpper := c >= 'A' && c <= 'Z'
		isDigit := c >= '0' && c <= '9'
		isSep := c == '_' || c == '-'
		if !isLower && !isUpper && !isDigit && !isSep {
			return false
		}
	}
	return true
}

func parseGrantIssueLifetime(raw string) (guard.CapabilityGrantLifetime, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == emptyValue {
		return guard.LifetimeOnce, nil
	}
	lifetime := guard.CapabilityGrantLifetime(trimmed)
	if !lifetime.IsValid() {
		return emptyValue, errfmt.Errorf("invalid --lifetime %q (must be once, until, or standing)", raw)
	}
	return lifetime, nil
}

func parseGrantIssueExpiry(raw string, lifetime guard.CapabilityGrantLifetime, now time.Time) (*time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == emptyValue {
		if lifetime == guard.LifetimeUntil {
			return nil, errfmt.Errorf("--lifetime %q requires a future --expires value (RFC3339 timestamp or positive duration such as 2h)", guard.LifetimeUntil)
		}
		return nil, nil
	}

	if ts, err := time.Parse(time.RFC3339, trimmed); err == nil {
		utc := ts.UTC()
		if !utc.After(now) {
			return nil, errfmt.Errorf("--expires timestamp %s must be in the future (after %s)", utc.Format(time.RFC3339), now.UTC().Format(time.RFC3339))
		}
		return &utc, nil
	}

	if d, err := time.ParseDuration(trimmed); err == nil {
		if d <= 0 {
			return nil, errfmt.Errorf("--expires duration %q must be positive", raw)
		}
		exp := now.Add(d).UTC()
		return &exp, nil
	}

	return nil, errfmt.Errorf("invalid --expires %q (expected RFC3339 timestamp like 2027-01-01T00:00:00Z or Go duration like 2h)", raw)
}

func buildGrantIssueConstraints(imagePrefix, networkMode string) (map[string]any, error) {
	constraints := make(map[string]any)

	if prefix := strings.TrimSpace(imagePrefix); prefix != emptyValue {
		if strings.ContainsAny(prefix, " \t\r\n") {
			return nil, errfmt.Errorf("invalid --image-prefix %q (must not contain whitespace)", imagePrefix)
		}
		constraints[constraintKeyImagePrefix] = prefix
	}

	if netMode := strings.TrimSpace(networkMode); netMode != emptyValue {
		if strings.EqualFold(netMode, forbiddenNetworkModeHost) {
			return nil, errfmt.Errorf("--network-mode %q is forbidden; host networking is unconditionally denied by the broker", netMode)
		}
		if strings.ContainsAny(netMode, " \t\r\n") {
			return nil, errfmt.Errorf("invalid --network-mode %q (must not contain whitespace)", networkMode)
		}
		constraints[constraintKeyNetworkMode] = netMode
	}

	if len(constraints) == 0 {
		return nil, nil
	}
	return constraints, nil
}

func resolveAndLoadGrantSigningKey(projectRoot, keyFlag string) (ed25519.PrivateKey, ed25519.PublicKey, error) {
	resolvedKey := guard.ResolveApproverKeyPath(keyFlag)
	if resolvedKey == emptyValue {
		return nil, nil, errfmt.Errorf("ed25519 signing key is required (pass --key <path> or set %s)", zqkenv.ApproverKey().Name())
	}
	if err := guard.EnsureExternalKeyPath(projectRoot, resolvedKey); err != nil {
		return nil, nil, err
	}
	privKey, err := loadEd25519PrivateKeyForBroker(resolvedKey)
	if err != nil {
		return nil, nil, err
	}
	pubKey, ok := privKey.Public().(ed25519.PublicKey)
	if !ok || len(pubKey) != ed25519.PublicKeySize {
		return nil, nil, errfmt.Errorf("failed to derive ed25519 public key from signing key %s", resolvedKey)
	}
	return privKey, pubKey, nil
}

func loadEd25519PrivateKeyForBroker(keyPath string) (ed25519.PrivateKey, error) {
	data, err := fileutil.ReadFile(keyPath)
	if err != nil {
		return nil, errfmt.Newf("read ed25519 private key %s (pass --key <path> or set %s)", keyPath, zqkenv.ApproverKey().Name()).Wrap(err)
	}

	if block, rest := pem.Decode(data); block != nil && len(rest) >= 0 {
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

func printGrantIssueHuman(cmd *cobra.Command, r GrantIssueReport) {
	cmd.Printf("Capability grant issued: %s\n", r.ID)
	cmd.Printf("  Status:      %s\n", r.Status)
	cmd.Printf("  Capability:  %s\n", r.Capability)
	if r.Subject != emptyValue {
		cmd.Printf("  Subject:     %s\n", r.Subject)
	}
	if r.PersonaRef != emptyValue {
		cmd.Printf("  Persona:     %s\n", r.PersonaRef)
	}
	if r.Role != emptyValue {
		cmd.Printf("  Role:        %s\n", r.Role)
	}
	cmd.Printf("  Lifetime:    %s\n", r.Lifetime)
	if r.ExpiresAt != nil {
		cmd.Printf("  Expires At:  %s\n", r.ExpiresAt.UTC().Format(time.RFC3339))
	}
	if r.Reason != emptyValue {
		cmd.Printf("  Reason:      %s\n", r.Reason)
	}
	cmd.Printf("  Key ID:      %s\n", r.KeyID)
	cmd.Printf("  Issued By:   %s\n", r.IssuedBy)
}
