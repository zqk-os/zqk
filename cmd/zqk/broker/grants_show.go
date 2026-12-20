package broker

import (
	"crypto/ed25519"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/paths"
)

const (
	sigAlgorithmEd25519       = "ed25519"
	sigStatusVerified         = "verified"
	sigStatusUnverifiedNoKeys = "unverified_no_trusted_keys"
)

// GrantShowReport is the structured output of `zqk broker grants show <CGR-ID>`.
// Private key material is never loaded or emitted.
type GrantShowReport struct {
	ID                 string         `json:"id" yaml:"id"`
	Version            int            `json:"version" yaml:"version"`
	Status             string         `json:"status" yaml:"status"`
	Capability         string         `json:"capability" yaml:"capability"`
	Subject            string         `json:"subject,omitempty" yaml:"subject,omitempty"`
	PersonaRef         string         `json:"persona_ref,omitempty" yaml:"persona_ref,omitempty"`
	Role               string         `json:"role,omitempty" yaml:"role,omitempty"`
	Lifetime           string         `json:"lifetime" yaml:"lifetime"`
	Constraints        map[string]any `json:"constraints,omitempty" yaml:"constraints,omitempty"`
	Reason             string         `json:"reason,omitempty" yaml:"reason,omitempty"`
	IssuedBy           string         `json:"issued_by" yaml:"issued_by"`
	IssuedAt           time.Time      `json:"issued_at" yaml:"issued_at"`
	ExpiresAt          *time.Time     `json:"expires_at,omitempty" yaml:"expires_at,omitempty"`
	KeyID              string         `json:"key_id" yaml:"key_id"`
	SignatureAlgorithm string         `json:"signature_algorithm" yaml:"signature_algorithm"`
	SignatureVerified  bool           `json:"signature_verified" yaml:"signature_verified"`
	SignatureStatus    string         `json:"signature_status" yaml:"signature_status"`
	SignatureDetail    string         `json:"signature_detail,omitempty" yaml:"signature_detail,omitempty"`
}

func newGrantsShowCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewBrokerGrantsShowCommandBuilder()
	cmd.RunE = executeGrantsShowCmd
	return cmd
}

func executeGrantsShowCmd(cmd *cobra.Command, args []string) error {
	return withBrokerProjectRoot(cmd, func(projectRoot string) error {
		trustedKeyPaths, err := clipkg.GetStringList(cmd, "trusted-key")
		if err != nil {
			return err
		}
		report, err := InspectCapabilityGrant(projectRoot, args[0], trustedKeyPaths, time.Now().UTC())
		if err != nil {
			return err
		}
		return emitStructuredBrokerReport(cmd, report, func() {
			printGrantShowHuman(cmd, report)
		})
	})
}

// InspectCapabilityGrant loads a single signed CGR-* capability grant, computes its
// lifecycle status, and verifies its Ed25519 signature fail-closed.
func InspectCapabilityGrant(projectRoot, rawID string, trustedKeyPaths []string, now time.Time) (GrantShowReport, error) {
	grantID, err := validateGrantShowID(rawID)
	if err != nil {
		return GrantShowReport{}, err
	}

	trustedKeys, err := loadTrustedEd25519Keys(projectRoot, trustedKeyPaths)
	if err != nil {
		return GrantShowReport{}, errfmt.Newf("load trusted ed25519 keys").Wrap(err)
	}

	store, err := guard.NewCapabilityGrantStore(projectRoot, trustedKeys)
	if err != nil {
		return GrantShowReport{}, errfmt.Newf("open capability grant store; run '%s' to inspect broker health", paths.CLIUsage("broker", "doctor")).Wrap(err)
	}

	grants, err := store.ListCapabilityGrants(guard.CapabilityGrantFilter{
		IncludeRevoked:  true,
		IncludeExpired:  true,
		IncludeConsumed: true,
		Now:             now,
	})
	if err != nil {
		return GrantShowReport{}, errfmt.Newf("load capability grants; run '%s' to inspect broker health", paths.CLIUsage("broker", "doctor")).Wrap(err)
	}

	var target *guard.CapabilityGrant
	for _, g := range grants {
		if g.ID == grantID {
			target = g
			break
		}
	}
	if target == nil {
		return GrantShowReport{}, errfmt.Errorf("capability grant %s not found; list ids with '%s'", grantID, paths.CLIUsage("broker", "grants", "list"))
	}

	sigVerified, sigStatus, sigDetail, err := verifyGrantSignatureForShow(target, trustedKeys)
	if err != nil {
		return GrantShowReport{}, err
	}

	return GrantShowReport{
		ID:                 target.ID,
		Version:            target.Version,
		Status:             string(store.CapabilityGrantStatusOf(target, now)),
		Capability:         target.Capability,
		Subject:            target.Principal,
		PersonaRef:         target.PersonaRef,
		Role:               target.Role,
		Lifetime:           string(target.Lifetime),
		Constraints:        target.Constraints,
		Reason:             target.Reason,
		IssuedBy:           target.IssuedBy,
		IssuedAt:           target.IssuedAt.UTC(),
		ExpiresAt:          target.ExpiresAt,
		KeyID:              target.KeyID,
		SignatureAlgorithm: sigAlgorithmEd25519,
		SignatureVerified:  sigVerified,
		SignatureStatus:    sigStatus,
		SignatureDetail:    sigDetail,
	}, nil
}

func validateGrantShowID(rawID string) (string, error) {
	grantID := strings.TrimSpace(rawID)
	listHint := paths.CLIUsage("broker", "grants", "list")
	switch {
	case grantID == emptyValue:
		return emptyValue, errfmt.Errorf("grant id is required; usage: %s", paths.CLIUsage("broker", "grants", "show", "<CGR-id>"))
	case strings.HasPrefix(grantID, writeGrantIDPrefix):
		return emptyValue, errfmt.Errorf("%q is a protected-path write grant, not a capability grant; use '%s'", grantID, paths.CLIUsage("grant", "list"))
	case !strings.HasPrefix(grantID, capabilityGrantIDPrefix):
		return emptyValue, errfmt.Errorf("invalid capability grant id %q (expected %s...); list ids with '%s'", grantID, capabilityGrantIDPrefix, listHint)
	default:
		return grantID, nil
	}
}

func verifyGrantSignatureForShow(g *guard.CapabilityGrant, trustedKeys map[string]ed25519.PublicKey) (bool, string, string, error) {
	if strings.TrimSpace(g.KeyID) == emptyValue {
		return false, emptyValue, emptyValue, errfmt.Errorf("capability grant %s is missing key_id (fail-closed)", g.ID)
	}
	sigHex := strings.TrimSpace(g.Signature)
	if sigHex == emptyValue {
		return false, emptyValue, emptyValue, errfmt.Errorf("capability grant %s is unsigned (fail-closed)", g.ID)
	}
	sigBytes, err := hex.DecodeString(sigHex)
	if err != nil {
		return false, emptyValue, emptyValue, errfmt.Newf("capability grant %s has corrupt signature hex (fail-closed)", g.ID).Wrap(err)
	}
	if len(sigBytes) != ed25519.SignatureSize {
		return false, emptyValue, emptyValue, errfmt.Errorf("capability grant %s has invalid ed25519 signature length %d (want %d; fail-closed)", g.ID, len(sigBytes), ed25519.SignatureSize)
	}

	if len(trustedKeys) > 0 {
		if verifyErr := guard.VerifyCapabilityGrantSignature(g, trustedKeys); verifyErr != nil {
			return false, emptyValue, emptyValue, errfmt.Newf("ed25519 signature verification failed for %s (fail-closed)", g.ID).Wrap(verifyErr)
		}
		return true, sigStatusVerified, "verified against trusted Ed25519 public key", nil
	}

	return false, sigStatusUnverifiedNoKeys, "signature format valid (64-byte Ed25519); no trusted public keys configured (pass --trusted-key <pub> or populate .zqk/guard/trusted_keys/ to verify cryptographically)", nil
}

func printGrantShowHuman(cmd *cobra.Command, r GrantShowReport) {
	cmd.Printf("Capability Grant: %s\n", r.ID)
	cmd.Printf("  Status:       %s\n", r.Status)
	cmd.Printf("  Capability:   %s\n", r.Capability)
	if r.Subject != emptyValue {
		cmd.Printf("  Subject:      %s\n", r.Subject)
	}
	if r.PersonaRef != emptyValue {
		cmd.Printf("  Persona:      %s\n", r.PersonaRef)
	}
	if r.Role != emptyValue {
		cmd.Printf("  Role:         %s\n", r.Role)
	}
	cmd.Printf("  Lifetime:     %s\n", r.Lifetime)
	cmd.Printf("  Issued By:    %s\n", r.IssuedBy)
	cmd.Printf("  Issued At:    %s\n", r.IssuedAt.UTC().Format(time.RFC3339))
	if r.ExpiresAt != nil {
		cmd.Printf("  Expires At:   %s\n", r.ExpiresAt.UTC().Format(time.RFC3339))
	}
	if r.Reason != emptyValue {
		cmd.Printf("  Reason:       %s\n", r.Reason)
	}
	if len(r.Constraints) > 0 {
		keys := make([]string, 0, len(r.Constraints))
		for k := range r.Constraints {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s=%v", k, r.Constraints[k]))
		}
		cmd.Printf("  Constraints:  %s\n", strings.Join(parts, ", "))
	}
	cmd.Printf("  Key ID:       %s\n", r.KeyID)
	cmd.Printf("  Signature:    %s (%s, verified=%v)\n", r.SignatureStatus, r.SignatureAlgorithm, r.SignatureVerified)
	if r.SignatureDetail != emptyValue {
		cmd.Printf("  Sig Detail:   %s\n", r.SignatureDetail)
	}
}
