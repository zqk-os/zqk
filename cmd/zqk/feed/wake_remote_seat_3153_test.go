package feed_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/cmd/zqk/app"
	"github.com/zqk-os/zqk/cmd/zqk/feed"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/authcred"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	wake3153FeedID       = "FEED-REMOTE-WAKE-3153"
	wake3153SeatAccount  = "ACC-AGENT-WAKE-SEAT-A"
	wake3153ValidKey     = "zqk_ak_remote_wake_3153_valid_seat"
	wake3153RevokedKey   = "zqk_ak_remote_wake_3153_revoked_seat"
	wake3153InactiveKey  = "zqk_ak_remote_wake_3153_inactive_seat"
	wake3153ExpiredKey   = "zqk_ak_remote_wake_3153_expired_seat"
	wake3153UnknownKey   = "zqk_ak_remote_wake_3153_unknown_seat"
	wake3153SenderSeatID = "remote-seat-alpha"
	wake3153PeerSeatID   = "peer-seat-beta"
)

type wake3153CommandSpec struct {
	Name                   string `yaml:"name"`
	RequiresStorage        *bool  `yaml:"requires_storage"`
	RequiresSession        *bool  `yaml:"requires_session"`
	RequiresSchedulerCheck *bool  `yaml:"requires_scheduler_check"`
}

func TestFeedWake_RemoteSeatAuth3153(t *testing.T) {
	t.Run("static_floor_spec_and_builder_session_optional_contract", func(t *testing.T) {
		assertWakeSessionOptional := func(t *testing.T, label string, cmd *cobra.Command) {
			t.Helper()
			if cmd == nil {
				t.Fatalf("%s: command is nil", label)
			}
			if !cli.SessionOptional(cmd) {
				t.Fatalf("%s: expected cli.SessionOptional=true", label)
			}
			for key, want := range map[string]string{
				cli.AnnRequiresSession:        "false",
				cli.AnnRequiresStorage:        "false",
				cli.AnnRequiresSchedulerCheck: "false",
			} {
				if got := cmd.Annotations[key]; got != want {
					t.Fatalf("%s: annotation %s = %q, want %q", label, key, got, want)
				}
			}
		}

		assertWakeSessionOptional(t, "feed.NewWakeCmd", feed.NewWakeCmd())
		assertWakeSessionOptional(t, "bldr_cli_cmd_v1.NewFeedWakeCommandBuilder", bldr_cli_cmd_v1.NewFeedWakeCommandBuilder())
		assertWakeSessionOptional(t, "bldr_cli_cmd_v1.NewAgentFeedWakeCommandBuilder", bldr_cli_cmd_v1.NewAgentFeedWakeCommandBuilder())

		feedCmd := feed.NewFeedCmd()
		wakeSub, _, err := feedCmd.Find([]string{"wake"})
		if err != nil || wakeSub == nil || wakeSub.Name() != "wake" {
			t.Fatalf("NewFeedCmd missing wake subcommand: cmd=%v err=%v", wakeSub, err)
		}
		assertWakeSessionOptional(t, "feed.NewFeedCmd/wake", wakeSub)

		steerSub, _, err := feedCmd.Find([]string{"steer"})
		if err != nil || steerSub == nil || steerSub.Name() != "steer" {
			t.Fatalf("NewFeedCmd missing steer subcommand: cmd=%v err=%v", steerSub, err)
		}
		if cli.SessionOptional(steerSub) {
			t.Fatal("feed steer must remain session-required")
		}

		root := app.NewRootCommand()
		for _, pathArgs := range [][]string{{"feed", "wake"}, {"agent", "feed", "wake"}} {
			cmd, _, findErr := root.Find(pathArgs)
			if findErr != nil || cmd == nil {
				t.Fatalf("root.Find(%v): cmd=%v err=%v", pathArgs, cmd, findErr)
			}
			assertWakeSessionOptional(t, strings.Join(pathArgs, " "), cmd)
			req := cli.GetCommandRequirements(root, pathArgs)
			if req.RequiresSession || req.RequiresStorage || req.RequiresSchedulerCheck {
				t.Fatalf("GetCommandRequirements(%v) = %+v, want all false", pathArgs, req)
			}
		}

		for _, protectedPath := range [][]string{{"feed", "steer"}, {"mutate"}} {
			cmd, _, findErr := root.Find(protectedPath)
			if findErr != nil || cmd == nil {
				t.Fatalf("root.Find(%v): cmd=%v err=%v", protectedPath, cmd, findErr)
			}
			if cli.SessionOptional(cmd) {
				t.Fatalf("%v must not opt out of session auth", protectedPath)
			}
		}

		repoRoot := wake3153RepoRoot(t)
		for _, relSpec := range []string{
			".zqk/cli/specs/feed/wake_command.yaml",
			".zqk/cli/specs/agent/feed/wake_command.yaml",
		} {
			raw, readErr := fileutil.ReadFile(filepath.Join(repoRoot, relSpec))
			if readErr != nil {
				t.Fatalf("read %s: %v", relSpec, readErr)
			}
			var spec wake3153CommandSpec
			if unmarshalErr := yaml.Unmarshal(raw, &spec); unmarshalErr != nil {
				t.Fatalf("unmarshal %s: %v", relSpec, unmarshalErr)
			}
			if spec.Name != "wake" {
				t.Fatalf("%s: name = %q, want wake", relSpec, spec.Name)
			}
			if spec.RequiresSession == nil || *spec.RequiresSession {
				t.Fatalf("%s: requires_session must be explicitly false", relSpec)
			}
			if spec.RequiresStorage == nil || *spec.RequiresStorage {
				t.Fatalf("%s: requires_storage must be explicitly false", relSpec)
			}
			if spec.RequiresSchedulerCheck == nil || *spec.RequiresSchedulerCheck {
				t.Fatalf("%s: requires_scheduler_check must be explicitly false", relSpec)
			}
		}
	})

	t.Run("operational_dynamic_proof_second_env_keyless_foreign_and_seat_key", func(t *testing.T) {
		projectRoot := setupWake3153Project(t)

		// (a) Second environment with NO out-of-tree signing key (empty HOME).
		emptyHome := t.TempDir()
		t.Setenv(zqkenv.OSHome().Name(), emptyHome)
		t.Setenv(zqkenv.APIKey().Name(), "")
		if authcred.HasCredentialSigningKey() {
			t.Fatal("empty second-host HOME must not have a signing key")
		}
		if _, _, credErr := authcred.ResolveFileCredential(paths.CredentialsPath(projectRoot), projectRoot); credErr == nil || !strings.Contains(credErr.Error(), authcred.ErrSigningKeyUnavailable.Error()) {
			t.Fatalf("expected signing-key-unavailable on key-less host, got: %v", credErr)
		}

		assertWakeModesSucceed(t, projectRoot, "keyless")
		if authcred.HasCredentialSigningKey() {
			t.Fatal("key-less feed wake must not synthesize a signing key")
		}

		// (b) Second environment with a FOREIGN host keystore (different signing key).
		foreignHome := t.TempDir()
		t.Setenv(zqkenv.OSHome().Name(), foreignHome)
		t.Setenv(zqkenv.APIKey().Name(), "")
		foreignProject := t.TempDir()
		if err := authcred.WriteSignedCredential(paths.CredentialsPath(foreignProject), foreignProject, pkgctx.SystemAccountID, 0); err != nil {
			t.Fatalf("seed foreign host keystore: %v", err)
		}
		if !authcred.HasCredentialSigningKey() {
			t.Fatal("foreign host fixture must have its own signing key")
		}
		if _, _, credErr := authcred.ResolveFileCredential(paths.CredentialsPath(projectRoot), projectRoot); credErr == nil || !strings.Contains(credErr.Error(), "invalid credential signature") {
			t.Fatalf("expected foreign-keystore signature mismatch, got: %v", credErr)
		}

		assertWakeModesSucceed(t, projectRoot, "foreign-keystore")

		// (c) Explicit valid per-seat ZQK_API_KEY stored in CAS keystore_entries/ works on both key-less and foreign-keystore hosts.
		for _, tc := range []struct {
			name string
			home string
		}{
			{name: "seat_key_on_keyless_host", home: t.TempDir()},
			{name: "seat_key_on_foreign_host", home: foreignHome},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Setenv(zqkenv.OSHome().Name(), tc.home)
				t.Setenv(zqkenv.APIKey().Name(), wake3153ValidKey)
				res := runRootWakeJSON(t, projectRoot,
					"feed", "wake",
					"--agent-id", wake3153SenderSeatID,
					"--to-agent-id", wake3153PeerSeatID,
					"--await-peer-ack",
					"--no-wake",
					"--message", "valid seat key wake "+tc.name,
					"-f", "json",
				)
				if res["status"] != "success" {
					t.Fatalf("expected success, got %#v", res)
				}
				if eventID, _ := res["event_id"].(string); eventID == "" {
					t.Fatalf("missing event_id in %#v", res)
				}
				if awaitID, _ := res["peer_ack_await_id"].(string); awaitID == "" {
					t.Fatalf("missing peer_ack_await_id in %#v", res)
				}
			})
		}
	})

	t.Run("negative_adversarial_boundary_explicit_bad_key_and_protected_commands", func(t *testing.T) {
		projectRoot := setupWake3153Project(t)

		// Move to a key-less second host.
		emptyHome := t.TempDir()
		t.Setenv(zqkenv.OSHome().Name(), emptyHome)

		eventsPath := datacell.AgentChatChannelEventsJSONLPath(projectRoot)
		beforeCount := countJSONLRows(t, eventsPath)

		badKeyCases := []struct {
			name   string
			apiKey string
		}{
			{name: "unknown_api_key", apiKey: wake3153UnknownKey},
			{name: "revoked_api_key", apiKey: wake3153RevokedKey},
			{name: "inactive_api_key", apiKey: wake3153InactiveKey},
			{name: "expired_api_key", apiKey: wake3153ExpiredKey},
			{name: "bare_account_id", apiKey: pkgctx.SystemAccountID},
			{name: "blank_whitespace_key", apiKey: "   "},
		}
		for _, tc := range badKeyCases {
			t.Run(tc.name, func(t *testing.T) {
				t.Setenv(zqkenv.APIKey().Name(), tc.apiKey)
				out, err := execRootCommand(t, projectRoot,
					"feed", "wake",
					"--no-wake",
					"--message", "must fail closed "+tc.name,
					"-f", "json",
				)
				if err == nil {
					t.Fatalf("explicit %s must fail closed on feed wake, output=%s", tc.name, out)
				}
				if !strings.Contains(strings.ToLower(err.Error()), "unauthorized") {
					t.Fatalf("explicit %s error must report unauthorized, got: %v", tc.name, err)
				}
			})
		}

		// Directed wake without --await-peer-ack still enforces hourglass policy even without signing key.
		t.Setenv(zqkenv.APIKey().Name(), "")
		if _, err := execRootCommand(t, projectRoot,
			"feed", "wake",
			"--agent-id", wake3153SenderSeatID,
			"--to-agent-id", wake3153PeerSeatID,
			"--no-wake",
			"--message", "missing await-peer-ack",
			"-f", "json",
		); err == nil {
			t.Fatal("directed feed wake without --await-peer-ack must still fail closed")
		}

		// Protected commands (feed steer, mutate) must remain fail-closed on both key-less and foreign-keystore hosts.
		foreignHome := t.TempDir()
		t.Setenv(zqkenv.OSHome().Name(), foreignHome)
		foreignProject := t.TempDir()
		if err := authcred.WriteSignedCredential(paths.CredentialsPath(foreignProject), foreignProject, pkgctx.SystemAccountID, 0); err != nil {
			t.Fatalf("seed foreign host keystore: %v", err)
		}

		root := app.NewRootCommand()
		steerCmd, _, err := root.Find([]string{"feed", "steer"})
		if err != nil || steerCmd == nil {
			t.Fatalf("find feed steer: %v", err)
		}
		mutateCmd, _, err := root.Find([]string{"mutate"})
		if err != nil || mutateCmd == nil {
			t.Fatalf("find mutate: %v", err)
		}

		for _, envCase := range []struct {
			name        string
			home        string
			wantErrPart string
		}{
			{name: "keyless_host", home: emptyHome, wantErrPart: authcred.ErrSigningKeyUnavailable.Error()},
			{name: "foreign_keystore_host", home: foreignHome, wantErrPart: "invalid credential signature"},
		} {
			t.Run(envCase.name, func(t *testing.T) {
				t.Setenv(zqkenv.OSHome().Name(), envCase.home)
				t.Setenv(zqkenv.APIKey().Name(), "")

				steerCmd.SetContext(context.Background())
				if mwErr := app.AuthMiddleware(steerCmd, projectRoot); mwErr == nil || !strings.Contains(mwErr.Error(), envCase.wantErrPart) {
					t.Fatalf("feed steer AuthMiddleware on %s = %v, want substring %q", envCase.name, mwErr, envCase.wantErrPart)
				}

				mutateCmd.SetContext(context.Background())
				if mwErr := app.AuthMiddleware(mutateCmd, projectRoot); mwErr == nil || !strings.Contains(mwErr.Error(), envCase.wantErrPart) {
					t.Fatalf("mutate AuthMiddleware on %s = %v, want substring %q", envCase.name, mwErr, envCase.wantErrPart)
				}

				if out, execErr := execRootCommand(t, projectRoot,
					"feed", "steer",
					"--no-wake",
					"--message", "protected steer must fail",
					"-f", "json",
				); execErr == nil || !strings.Contains(execErr.Error(), envCase.wantErrPart) {
					t.Fatalf("feed steer root execute on %s = (%v, out=%s), want substring %q", envCase.name, execErr, out, envCase.wantErrPart)
				}
			})
		}

		if afterCount := countJSONLRows(t, eventsPath); afterCount != beforeCount {
			t.Fatalf("negative boundary checks appended %d unexpected feed rows (before=%d after=%d)", afterCount-beforeCount, beforeCount, afterCount)
		}
	})
}

func assertWakeModesSucceed(t *testing.T, projectRoot, label string) {
	t.Helper()
	eventsPath := datacell.AgentChatChannelEventsJSONLPath(projectRoot)

	// 1. Broadcast wake (default self-ACK enabled, no --to-agent-id).
	broadcastRes := runRootWakeJSON(t, projectRoot,
		"feed", "wake",
		"--message", label+" broadcast wake",
		"-f", "json",
	)
	broadcastID := requireWakeEventID(t, broadcastRes, label+" broadcast")
	assertJSONLEventPresent(t, eventsPath, broadcastID, agentfeed.FeedEventTypeWake, "")
	assertKernelAckCountForEvent(t, eventsPath, broadcastID, 1)

	// 2. --no-ack (broadcast without kernel self-ACK).
	noAckRes := runRootWakeJSON(t, projectRoot,
		"feed", "wake",
		"--no-ack",
		"--message", label+" no-ack wake",
		"-f", "json",
	)
	noAckID := requireWakeEventID(t, noAckRes, label+" --no-ack")
	assertJSONLEventPresent(t, eventsPath, noAckID, agentfeed.FeedEventTypeWake, "")
	assertKernelAckCountForEvent(t, eventsPath, noAckID, 0)

	// 3. --no-wake (append only, no peer wake dispatch).
	noWakeRes := runRootWakeJSON(t, projectRoot,
		"feed", "wake",
		"--no-wake",
		"--message", label+" no-wake stamp",
		"-f", "json",
	)
	noWakeID := requireWakeEventID(t, noWakeRes, label+" --no-wake")
	assertJSONLEventPresent(t, eventsPath, noWakeID, agentfeed.FeedEventTypeWake, "")

	// 4. Directed wake (--agent-id + --to-agent-id + --await-peer-ack).
	directedRes := runRootWakeJSON(t, projectRoot,
		"feed", "wake",
		"--agent-id", wake3153SenderSeatID,
		"--to-agent-id", wake3153PeerSeatID,
		"--await-peer-ack",
		"--no-wake",
		"--message", label+" directed wake",
		"-f", "json",
	)
	directedID := requireWakeEventID(t, directedRes, label+" directed")
	if awaitID, _ := directedRes["peer_ack_await_id"].(string); awaitID == "" {
		t.Fatalf("%s directed wake missing peer_ack_await_id: %#v", label, directedRes)
	}
	assertJSONLEventPresent(t, eventsPath, directedID, agentfeed.FeedEventTypeWake, wake3153PeerSeatID)

	awaits, err := agentfeed.ListOpenPeerAckAwaits(projectRoot, wake3153SenderSeatID)
	if err != nil {
		t.Fatalf("ListOpenPeerAckAwaits: %v", err)
	}
	foundAwait := false
	for _, a := range awaits {
		if a.EventID == directedID && a.ToAgentID == wake3153PeerSeatID {
			foundAwait = true
			break
		}
	}
	if !foundAwait {
		t.Fatalf("%s directed wake did not persist open peer-ack await for %s (awaits=%+v)", label, directedID, awaits)
	}
}

func setupWake3153Project(t *testing.T) string {
	t.Helper()
	ownerHome := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), ownerHome)
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Setenv(zqkenv.APIKey().Name(), "")
	t.Setenv(zqkenv.AccountID().Name(), "")
	t.Setenv(zqkenv.AgentID().Name(), "")
	t.Setenv(zqkenv.Persona().Name(), "")
	t.Setenv(zqkenv.SessionID().Name(), "")

	projectRoot := t.TempDir()
	t.Cleanup(func() {
		if closeErr := logging.CloseGlobalRouterForProjectRoot(projectRoot); closeErr != nil {
			t.Errorf("CloseGlobalRouterForProjectRoot(%s): %v", projectRoot, closeErr)
		}
	})
	t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)

	// Seed minimal RBAC specs so AuthMiddleware treats this workspace as initialized.
	specsDir := filepath.Join(projectRoot, paths.ProcessInternalObjectSpecsDir, "kernel")
	if err := fileutil.EnsureDir(specsDir); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(specsDir, "account.yaml"), []byte("schema: account\n")); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(specsDir, "role.yaml"), []byte("schema: role\n")); err != nil {
		t.Fatal(err)
	}

	// Owner signs project-wide .zqk/credentials with ownerHome's out-of-tree signing key.
	if err := authcred.WriteSignedCredential(paths.CredentialsPath(projectRoot), projectRoot, pkgctx.SystemAccountID, 0); err != nil {
		t.Fatalf("WriteSignedCredential: %v", err)
	}

	// Seed agent_chat_channel lite config (notify delivery mode).
	if err := datacell.WriteAgentChatChannelConfig(projectRoot, datacell.AgentChatChannelConfig{
		SchemaVersion: datacell.AgentChatChannelSchemaVersion,
		Enabled:       true,
		DeliveryMode:  datacell.DeliveryModeNotify,
		FeedID:        wake3153FeedID,
	}); err != nil {
		t.Fatalf("WriteAgentChatChannelConfig: %v", err)
	}

	// Seed seat account + role + CAS keystore_entries/ fixtures (active, revoked, inactive, expired).
	accountsDir := filepath.Join(projectRoot, paths.ProcessDir, "accounts")
	if err := fileutil.EnsureDir(accountsDir); err != nil {
		t.Fatal(err)
	}
	seatAccountYAML := "id: " + wake3153SeatAccount + "\nkind: account\nstatus: active\nroles:\n  - ROL-AGENT-SEAT\n"
	if err := fileutil.WriteStandardFile(filepath.Join(accountsDir, "seat-wake-a.yaml"), []byte(seatAccountYAML)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(accountsDir, ".account.index"), []byte(`{"mappings":{"`+wake3153SeatAccount+`":"seat-wake-a"}}`)); err != nil {
		t.Fatal(err)
	}

	rolesDir := paths.RolesDirPath(projectRoot)
	if err := fileutil.EnsureDir(rolesDir); err != nil {
		t.Fatal(err)
	}
	roleYAML := "id: ROL-AGENT-SEAT\nkind: role\nname: agent_seat\nslug: agent_seat\nstatus: active\npermissions:\n  - \"read:*\"\n  - \"write:agent_feed\"\n"
	if err := fileutil.WriteStandardFile(filepath.Join(rolesDir, "rol-agent-seat.yaml"), []byte(roleYAML)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(rolesDir, ".role.index"), []byte(`{"mappings":{"ROL-AGENT-SEAT":"rol-agent-seat"}}`)); err != nil {
		t.Fatal(err)
	}

	writeCASKeystoreEntries(t, projectRoot, []casKeyFixture{
		{keyID: "KEY-WAKE-VALID", accountID: wake3153SeatAccount, rawKey: wake3153ValidKey, revoked: false, status: "active"},
		{keyID: "KEY-WAKE-REVOKED", accountID: wake3153SeatAccount, rawKey: wake3153RevokedKey, revoked: true, status: "active"},
		{keyID: "KEY-WAKE-INACTIVE", accountID: wake3153SeatAccount, rawKey: wake3153InactiveKey, revoked: false, status: "inactive"},
		{keyID: "KEY-WAKE-EXPIRED", accountID: wake3153SeatAccount, rawKey: wake3153ExpiredKey, revoked: false, status: "active", expiresAt: time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)},
	})

	return projectRoot
}

type casKeyFixture struct {
	keyID     string
	accountID string
	rawKey    string
	revoked   bool
	status    string
	expiresAt string
}

func writeCASKeystoreEntries(t *testing.T, projectRoot string, fixtures []casKeyFixture) {
	t.Helper()
	dir := authcred.KeystoreEntriesDirPath(projectRoot)
	if err := fileutil.EnsureDir(dir); err != nil {
		t.Fatal(err)
	}
	mappings := make(map[string]string, len(fixtures))
	for _, f := range fixtures {
		revokedVal := "false"
		if f.revoked {
			revokedVal = "true"
		}
		var b strings.Builder
		b.WriteString("id: " + f.keyID + "\n")
		b.WriteString("kind: keystore_entry\n")
		b.WriteString("account_id: " + f.accountID + "\n")
		b.WriteString("key_type: api_key\n")
		b.WriteString("credential_hash: " + authcred.HashAPIKey(f.rawKey) + "\n")
		b.WriteString("revoked: " + revokedVal + "\n")
		b.WriteString("status: " + f.status + "\n")
		if f.expiresAt != "" {
			b.WriteString("expires_at: \"" + f.expiresAt + "\"\n")
		}
		content := []byte(b.String())
		sum := sha256.Sum256(content)
		hashHex := hex.EncodeToString(sum[:])
		if err := fileutil.WriteSecureFile(filepath.Join(dir, hashHex+".yaml"), content); err != nil {
			t.Fatal(err)
		}
		mappings[f.keyID] = hashHex
	}
	idxBytes, err := json.Marshal(map[string]any{"mappings": mappings})
	if err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(dir, ".keystore_entry.index"), idxBytes); err != nil {
		t.Fatal(err)
	}
	authcred.InvalidateKeystore(projectRoot)
}

func runRootWakeJSON(t *testing.T, projectRoot string, args ...string) map[string]any {
	t.Helper()
	out, err := execRootCommand(t, projectRoot, args...)
	if err != nil {
		t.Fatalf("execRootCommand(%v) failed: %v\noutput:\n%s", args, err, out)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &payload); err != nil {
		t.Fatalf("unmarshal wake JSON output (%v): %v\nraw:\n%s", args, err, out)
	}
	return payload
}

func execRootCommand(t *testing.T, projectRoot string, args ...string) (string, error) {
	t.Helper()
	origDir, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	t.Cleanup(func() { _ = fileutil.Chdir(origDir) })
	if err := fileutil.Chdir(projectRoot); err != nil {
		t.Fatalf("chdir %s: %v", projectRoot, err)
	}

	origArgs := os.Args
	t.Cleanup(func() { os.Args = origArgs })
	os.Args = append([]string{"zqk"}, args...)

	root := app.NewRootCommand()
	var outBuf, errBuf bytes.Buffer
	execCtx := pkgctx.WithCommandOutputWriter(context.Background(), &outBuf)
	prepareTargetCommand(root, args, execCtx)

	root.SetOut(&outBuf)
	root.SetErr(&errBuf)
	t.Cleanup(func() {
		root.SetOut(nil)
		root.SetErr(nil)
	})
	root.SetArgs(args)

	execErr := root.ExecuteContext(execCtx)
	if outBuf.Len() > 0 {
		return outBuf.String(), execErr
	}
	return errBuf.String(), execErr
}

// prepareTargetCommand restores default flag values and refreshes the command
// context on the resolved leaf chain so consecutive in-process executions on
// the shared root command singleton do not leak flag or output-writer state.
func prepareTargetCommand(root *cobra.Command, args []string, execCtx context.Context) {
	resetFlagSet := func(fs *pflag.FlagSet) {
		if fs == nil {
			return
		}
		fs.VisitAll(func(f *pflag.Flag) {
			_ = f.Value.Set(f.DefValue)
			f.Changed = false
		})
	}
	resetFlagSet(root.PersistentFlags())
	resetFlagSet(root.Flags())
	root.SetContext(execCtx)
	if target, _, err := root.Find(args); err == nil && target != nil {
		for c := target; c != nil && c != root; c = c.Parent() {
			resetFlagSet(c.Flags())
			resetFlagSet(c.PersistentFlags())
			c.SetContext(execCtx)
		}
	}
}

func requireWakeEventID(t *testing.T, payload map[string]any, label string) string {
	t.Helper()
	if payload["status"] != "success" {
		t.Fatalf("%s: status = %v, want success (%#v)", label, payload["status"], payload)
	}
	eventID, _ := payload["event_id"].(string)
	if eventID == "" {
		t.Fatalf("%s: missing event_id (%#v)", label, payload)
	}
	return eventID
}

func readJSONLRows(t *testing.T, path string) []map[string]any {
	t.Helper()
	raw, err := fileutil.ReadFile(path)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil
		}
		t.Fatalf("read %s: %v", path, err)
	}
	var rows []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var row map[string]any
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatalf("parse JSONL row in %s: %v (%s)", path, err, line)
		}
		rows = append(rows, row)
	}
	return rows
}

func countJSONLRows(t *testing.T, path string) int {
	t.Helper()
	return len(readJSONLRows(t, path))
}

func assertJSONLEventPresent(t *testing.T, path, eventID, wantType, wantToAgent string) {
	t.Helper()
	for _, row := range readJSONLRows(t, path) {
		if row[agentfeed.JSONFieldEventID] != eventID {
			continue
		}
		if gotType, _ := row["event_type"].(string); gotType != wantType {
			t.Fatalf("event %s event_type = %q, want %q", eventID, gotType, wantType)
		}
		if gotTo, _ := row[agentfeed.JSONFieldToAgentID].(string); gotTo != wantToAgent {
			t.Fatalf("event %s to_agent_id = %q, want %q", eventID, gotTo, wantToAgent)
		}
		return
	}
	t.Fatalf("event %s not found in %s", eventID, path)
}

func assertKernelAckCountForEvent(t *testing.T, path, parentEventID string, wantCount int) {
	t.Helper()
	got := 0
	for _, row := range readJSONLRows(t, path) {
		if row["event_type"] == agentfeed.FeedEventTypeKernelAck && row[agentfeed.JSONFieldInReplyTo] == parentEventID {
			got++
		}
	}
	if got != wantCount {
		t.Fatalf("kernel_ack count for %s = %d, want %d", parentEventID, got, wantCount)
	}
}

func wake3153RepoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "../../.."))
}
