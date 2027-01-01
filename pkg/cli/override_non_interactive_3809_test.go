//go:build darwin || linux

package cli

import (
	"context"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func setupOverrideDelegation(t *testing.T, root, seat string, classes, exclusions []string) string {
	t.Helper()
	pub, priv, err := guard.GenerateEd25519KeyPair()
	if err != nil {
		t.Fatalf("GenerateEd25519KeyPair: %v", err)
	}
	signer, err := guard.NewCapabilityGrantSigner("", "operator-alice", priv)
	if err != nil {
		t.Fatalf("NewCapabilityGrantSigner: %v", err)
	}
	if _, err := guard.RegisterTrustAnchor(root, "", hex.EncodeToString(pub), "primary-operator", "operator-alice"); err != nil {
		t.Fatalf("RegisterTrustAnchor: %v", err)
	}
	store, err := guard.NewDelegationGrantStore(root)
	if err != nil {
		t.Fatalf("NewDelegationGrantStore: %v", err)
	}
	grant, err := store.IssueDelegationGrant(guard.IssueDelegationGrantRequest{
		Delegator:                 "operator-alice",
		DelegateSeat:              seat,
		AllowedInstructionClasses: classes,
		Exclusions:                exclusions,
		Reason:                    "Authorize agent non-interactive override",
		ExpiresIn:                 time.Hour,
		Now:                       time.Now().UTC(),
	}, signer)
	if err != nil {
		t.Fatalf("IssueDelegationGrant: %v", err)
	}
	return grant.ID
}

func TestEnforceGuardOverride_NonInteractiveWithNoGrantActionableError_3809(t *testing.T) {
	useNonTTYStdin(t)
	root := t.TempDir()
	t.Setenv(zqkenv.AgentID().Name(), "seat-agent-no-grant")
	cmd, _ := newOverrideCommand()
	store := &recordingOverrideStorage{debtID: "TDE-3809-1"}

	req := lifecycleOverrideRequest()
	req.ProjectRoot = root

	err := EnforceGuardOverride(cmd, context.Background(), &pkgctx.SecurityContext{AccountID: "ACC-AGENT"}, store, req)

	var blocked *OverrideBlockedError
	if !errors.As(err, &blocked) {
		t.Fatalf("expected *OverrideBlockedError, got %T: %v", err, err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "delegation grant") {
		t.Fatalf("blocked error should explain how to obtain authority via delegation grant, got: %s", msg)
	}
	if !strings.Contains(msg, "allow_non_interactive_override") {
		t.Fatalf("blocked error should mention project policy option, got: %s", msg)
	}
}

func TestEnforceGuardOverride_NonInteractiveWithDelegationGrantAppliesAndAudits_3809(t *testing.T) {
	useNonTTYStdin(t)
	root := t.TempDir()
	seat := "seat-agent-override"
	t.Setenv(zqkenv.AgentID().Name(), seat)
	grantID := setupOverrideDelegation(t, root, seat, []string{"lifecycle:override"}, nil)

	cmd, errOut := newOverrideCommand()
	store := &recordingOverrideStorage{debtID: "TDE-3809-2"}

	req := lifecycleOverrideRequest()
	req.ProjectRoot = root

	err := EnforceGuardOverride(cmd, context.Background(), &pkgctx.SecurityContext{AccountID: "ACC-AGENT"}, store, req)
	if err != nil {
		t.Fatalf("expected authorized non-interactive override to succeed, got: %v (stderr: %s)", err, errOut.String())
	}

	if store.lastObj == nil {
		t.Fatal("expected technical_debt to be recorded for applied override")
	}
	debtText := objects.GetString(store.lastObj, objects.FieldKeyTitle) + " " + objects.GetString(store.lastObj, objects.FieldKeyDescription)
	if strings.Contains(strings.ToLower(debtText), "blocked") || strings.Contains(strings.ToLower(debtText), "refused") {
		t.Fatalf("recorded debt should describe an applied override, not a blocked attempt: %s", debtText)
	}
	if !strings.Contains(debtText, "applied") || !strings.Contains(debtText, seat) {
		t.Fatalf("recorded debt should state override was applied by seat %q: %s", seat, debtText)
	}

	entries, err := guard.ReadJournalEntries(root)
	if err != nil {
		t.Fatalf("ReadJournalEntries: %v", err)
	}
	var found bool
	for _, entry := range entries {
		if entry["event_type"] == "guard_override" && entry["seat"] == seat && entry["grant_id"] == grantID {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected guard_override audit journal entry naming seat %q and grant %q; got %+v", seat, grantID, entries)
	}
}

func TestEnforceGuardOverride_NonInteractiveWithProjectPolicyAppliesAndAudits_3809(t *testing.T) {
	useNonTTYStdin(t)
	root := t.TempDir()
	seat := "seat-policy-override"
	t.Setenv(zqkenv.AgentID().Name(), seat)

	cfgDir := filepath.Join(root, "config")
	if err := fileutil.MkdirAll(cfgDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(cfgDir, "zqk.yaml"), []byte("cli:\n  allow_non_interactive_override: true\n"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	cmd, errOut := newOverrideCommand()
	store := &recordingOverrideStorage{debtID: "TDE-3809-3"}

	req := lifecycleOverrideRequest()
	req.ProjectRoot = root

	err := EnforceGuardOverride(cmd, context.Background(), &pkgctx.SecurityContext{AccountID: "ACC-AGENT"}, store, req)
	if err != nil {
		t.Fatalf("expected policy-authorized non-interactive override to succeed, got: %v (stderr: %s)", err, errOut.String())
	}

	if store.lastObj == nil {
		t.Fatal("expected technical_debt to be recorded for applied override")
	}
	entries, err := guard.ReadJournalEntries(root)
	if err != nil {
		t.Fatalf("ReadJournalEntries: %v", err)
	}
	var found bool
	for _, entry := range entries {
		if entry["event_type"] == "guard_override" && entry["seat"] == seat && entry["policy"] == "cli.allow_non_interactive_override" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected guard_override audit journal entry naming seat %q and policy; got %+v", seat, entries)
	}
}

func TestEnforceGuardOverride_NonInteractiveExcludedGrantStillBlocked_3809(t *testing.T) {
	useNonTTYStdin(t)
	root := t.TempDir()
	seat := "seat-excluded"
	t.Setenv(zqkenv.AgentID().Name(), seat)
	_ = setupOverrideDelegation(t, root, seat, []string{"*"}, []string{"override"})

	cmd, _ := newOverrideCommand()
	store := &recordingOverrideStorage{debtID: "TDE-3809-4"}

	req := lifecycleOverrideRequest()
	req.ProjectRoot = root

	err := EnforceGuardOverride(cmd, context.Background(), &pkgctx.SecurityContext{AccountID: "ACC-AGENT"}, store, req)
	var blocked *OverrideBlockedError
	if !errors.As(err, &blocked) {
		t.Fatalf("expected excluded override grant to be blocked, got %T: %v", err, err)
	}
}

func TestEnforceGuardOverride_NonInteractiveShortReasonStillRefusedWithGrant_3809(t *testing.T) {
	useNonTTYStdin(t)
	root := t.TempDir()
	seat := "seat-short-reason"
	t.Setenv(zqkenv.AgentID().Name(), seat)
	_ = setupOverrideDelegation(t, root, seat, []string{"override"}, nil)

	cmd, _ := newOverrideCommand()
	store := &recordingOverrideStorage{debtID: "TDE-3809-5"}

	req := lifecycleOverrideRequest()
	req.ProjectRoot = root
	req.ReasonCode = "too short"

	if err := EnforceGuardOverride(cmd, context.Background(), &pkgctx.SecurityContext{AccountID: "ACC-AGENT"}, store, req); err == nil {
		t.Fatal("expected short reason-code to be refused even with valid delegation grant")
	}
	if store.lastObj != nil {
		t.Fatal("short reason-code must not record technical debt")
	}
}

func TestPreviewGuardOverrideWithContext_3809(t *testing.T) {
	useNonTTYStdin(t)
	root := t.TempDir()
	seat := "seat-dryrun"
	t.Setenv(zqkenv.AgentID().Name(), seat)

	req := lifecycleOverrideRequest()
	req.ProjectRoot = root

	// Without grant: returns actionable refusal.
	err := PreviewGuardOverrideWithContext(context.Background(), &pkgctx.SecurityContext{AccountID: "ACC-AGENT"}, root, req)
	if err == nil || !strings.Contains(err.Error(), "delegation grant") {
		t.Fatalf("expected actionable dry-run refusal without grant, got: %v", err)
	}

	// With grant: dry-run succeeds without recording anything.
	_ = setupOverrideDelegation(t, root, seat, []string{"lifecycle:override"}, nil)
	if err := PreviewGuardOverrideWithContext(context.Background(), &pkgctx.SecurityContext{AccountID: "ACC-AGENT"}, root, req); err != nil {
		t.Fatalf("expected dry-run to succeed with valid grant, got: %v", err)
	}
}
