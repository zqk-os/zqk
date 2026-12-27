package attest

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/authcred"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	clictx "github.com/zqk-os/zqk/pkg/cliapp/context"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/precommit"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := testkit.ManagedCommand(t, context.Background(), "git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v failed: %s", args, string(out))
	return string(out)
}

func initAttestGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.email", "test@example.com")
	runGit(t, dir, "config", "user.name", "Test User")
	require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "README.md"), []byte("# test\n"), 0o644))
	runGit(t, dir, "add", "README.md")
	runGit(t, dir, "commit", "-m", "initial")
	return dir
}

func writeAccountIndex(t *testing.T, projectRoot string, accountIDs ...string) {
	t.Helper()
	indexPath := paths.AccountIndexPath(projectRoot)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(indexPath), 0o755))
	mappings := make(map[string]string, len(accountIDs))
	for _, id := range accountIDs {
		mappings[id] = "stub-hash-" + id
	}
	payload, err := json.Marshal(map[string]any{"mappings": mappings})
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(indexPath, payload, 0o644))
}

func clearIdentityEnv(t *testing.T) {
	t.Helper()
	t.Setenv(zqkenv.AccountID().Name(), "")
	t.Setenv(zqkenv.AgentID().Name(), "")
	t.Setenv(zqkenv.Persona().Name(), "")
	t.Setenv(zqkenv.SessionID().Name(), "")
	t.Setenv(zqkenv.APIKey().Name(), "")
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
}

func executeAttest(t *testing.T, projectRoot string, ctx context.Context, args ...string) (string, error) {
	t.Helper()
	cmd := NewAttestCmd()
	var outBuf, errBuf bytes.Buffer
	if ctx == nil {
		ctx = context.Background()
	}
	cmd.SetContext(ctx)
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)

	cliCtx := &cli.Context{
		Context: &clictx.Context{
			ProjectRoot: projectRoot,
			Profile:     "debug",
		},
	}
	cli.SetContext(cmd, cliCtx)
	for _, sub := range cmd.Commands() {
		cli.SetContext(sub, cliCtx)
	}
	cmd.SetArgs(args)
	err := cmd.Execute()
	return outBuf.String(), err
}

func setupExternalApprover(t *testing.T, projectRoot, accountID string, roles []string) string {
	t.Helper()
	keyPath := filepath.Join(t.TempDir(), "approver.priv")
	_, pubHex, err := guard.GenerateExternalKeyPair(keyPath)
	require.NoError(t, err)
	require.NoError(t, guard.SaveApproversConfig(projectRoot, []guard.ApproverBinding{
		{
			AccountID: accountID,
			Roles:     roles,
			PublicKey: pubHex,
		},
	}))
	return keyPath
}

func TestNewAttestCmd_StructureAndFlags(t *testing.T) {
	t.Parallel()
	cmd := NewAttestCmd()
	require.NotNil(t, cmd)
	assert.Equal(t, "attest", cmd.Use)

	subs := make(map[string]*cobra.Command)
	for _, sub := range cmd.Commands() {
		subs[sub.Name()] = sub
	}
	require.Contains(t, subs, "record")
	require.Contains(t, subs, "verify")
	require.Contains(t, subs, "disparity")

	// Verify record flags
	for _, flag := range []string{"files", "reason", "json"} {
		assert.NotNil(t, subs["record"].Flags().Lookup(flag), "record missing flag --%s", flag)
	}
	// Verify verify flags
	for _, flag := range []string{"staged", "range", "attestation", "override", "pub-key-ref", "protected-paths-ref", "write-precommit", "json"} {
		assert.NotNil(t, subs["verify"].Flags().Lookup(flag), "verify missing flag --%s", flag)
	}
	// Verify disparity flags
	for _, flag := range []string{"staged", "range", "attestation", "reason", "expires-in", "json"} {
		assert.NotNil(t, subs["disparity"].Flags().Lookup(flag), "disparity missing flag --%s", flag)
	}

	// Extra positional args must be rejected by cobra.NoArgs.
	for _, name := range []string{"record", "verify", "disparity"} {
		root := NewAttestCmd()
		var buf bytes.Buffer
		root.SetOut(&buf)
		root.SetErr(&buf)
		root.SetArgs([]string{name, "unexpected-arg"})
		err := root.Execute()
		require.Error(t, err, "subcommand %s should reject positional args", name)
	}
}

func TestResolveProjectRoot(t *testing.T) {
	clearIdentityEnv(t)

	t.Run("from cli context", func(t *testing.T) {
		cmd := &cobra.Command{Use: "test"}
		cli.SetContext(cmd, &cli.Context{
			Context: &clictx.Context{ProjectRoot: "  /tmp/custom-root  "},
		})
		got, err := resolveProjectRoot(cmd)
		require.NoError(t, err)
		assert.Equal(t, "/tmp/custom-root", got)
	})

	t.Run("fallback to ResolveProjectRoot env", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, fileutil.MkdirAll(filepath.Join(dir, paths.ProjectDataDir), 0o755))
		t.Setenv(zqkenv.ProjectRoot().Name(), dir)

		cmd := &cobra.Command{Use: "test"}
		cli.SetContext(cmd, &cli.Context{
			Context: &clictx.Context{ProjectRoot: ""},
		})
		got, err := resolveProjectRoot(cmd)
		require.NoError(t, err)
		assert.Equal(t, dir, got)
	})

	t.Run("error when project root cannot be resolved", func(t *testing.T) {
		emptyDir := t.TempDir()
		t.Chdir(emptyDir)
		t.Setenv(zqkenv.ProjectRoot().Name(), "")

		cmd := &cobra.Command{Use: "test"}
		cli.SetContext(cmd, &cli.Context{
			Context: &clictx.Context{ProjectRoot: ""},
		})
		got, err := resolveProjectRoot(cmd)
		require.Error(t, err)
		assert.Empty(t, got)
		assert.Contains(t, err.Error(), "project root not found")
	})
}

func TestResolveIdentity(t *testing.T) {
	tests := []struct {
		name           string
		envAccountID   string
		envAgentID     string
		envAPIKey      string
		envPersona     string
		envSessionID   string
		secAccountID   string
		ctxSessionID   string
		registerSeats  []string
		seedKeystore   bool
		wantAccountID  string
		wantSessionID  string
		wantAgentID    string
		wantPersonaRef string
	}{
		{
			name:           "explicit ZQK_ACCOUNT_ID takes precedence",
			envAccountID:   "  ACC-EXPLICIT  ",
			envAgentID:     "worker-a",
			envPersona:     "PER-DEV",
			envSessionID:   "ZQK-ENV-1",
			secAccountID:   "ACC-SEC",
			registerSeats:  []string{"ACC-AGENT-WORKER-A"},
			wantAccountID:  "ACC-EXPLICIT",
			wantSessionID:  "ZQK-ENV-1",
			wantAgentID:    "worker-a",
			wantPersonaRef: "PER-DEV",
		},
		{
			name:          "non-system SecurityContext account used when env account empty",
			secAccountID:  "ACC-HUMAN-DEV",
			ctxSessionID:  "ZQK-CTX-2",
			wantAccountID: "ACC-HUMAN-DEV",
			wantSessionID: "ZQK-CTX-2",
		},
		{
			name:          "system SecurityContext overridden by registered seat account from ZQK_AGENT_ID (#2813)",
			envAgentID:    "worker-a",
			secAccountID:  pkgctx.SystemAccountID,
			ctxSessionID:  "ZQK-CTX-3",
			registerSeats: []string{authcred.SeatAccountIDForAgent("worker-a")},
			wantAccountID: "ACC-AGENT-WORKER-A",
			wantSessionID: "ZQK-CTX-3",
			wantAgentID:   "worker-a",
		},
		{
			name:          "system SecurityContext retained when ZQK_AGENT_ID seat is not registered",
			envAgentID:    "unregistered-seat",
			secAccountID:  pkgctx.SystemAccountID,
			ctxSessionID:  "ZQK-CTX-4",
			wantAccountID: pkgctx.SystemAccountID,
			wantSessionID: "ZQK-CTX-4",
			wantAgentID:   "unregistered-seat",
		},
		{
			name:          "nil SecurityContext resolves registered seat account from ZQK_AGENT_ID (#2813)",
			envAgentID:    "worker_b",
			registerSeats: []string{authcred.SeatAccountIDForAgent("worker_b")},
			wantAccountID: "ACC-AGENT-WORKER-B",
			wantAgentID:   "worker_b",
		},
		{
			name:          "issued seat API key resolves account via keystore (#2881)",
			envAPIKey:     "zqk_ak_attest_seat_key_2881",
			secAccountID:  pkgctx.SystemAccountID,
			wantAccountID: "ACC-AGENT-WORKER-A",
			seedKeystore:  true,
		},
		{
			name:          "falls back to GuestAccountID when no env, security context, or seat account",
			wantAccountID: pkgctx.GuestAccountID,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clearIdentityEnv(t)
			root := t.TempDir()
			if len(tc.registerSeats) > 0 {
				writeAccountIndex(t, root, tc.registerSeats...)
			}
			if tc.seedKeystore {
				writeAccountIndex(t, root, tc.wantAccountID)
				dir := filepath.Join(root, paths.ProcessKeystoreDir)
				require.NoError(t, fileutil.EnsureDir(dir))
				entry := "account_id: " + tc.wantAccountID +
					"\ncredential_hash: " + authcred.HashAPIKey(tc.envAPIKey) +
					"\nid: KEY-ATTEST-2881\nkey_type: api_key\nrevoked: false\nstatus: active\n"
				require.NoError(t, fileutil.WriteSecureFile(filepath.Join(dir, "seat-key.yaml"), []byte(entry)))
			}
			if tc.envAccountID != "" {
				t.Setenv(zqkenv.AccountID().Name(), tc.envAccountID)
			}
			if tc.envAgentID != "" {
				t.Setenv(zqkenv.AgentID().Name(), tc.envAgentID)
			}
			if tc.envAPIKey != "" {
				t.Setenv(zqkenv.APIKey().Name(), tc.envAPIKey)
			}
			if tc.envPersona != "" {
				t.Setenv(zqkenv.Persona().Name(), tc.envPersona)
			}
			if tc.envSessionID != "" {
				t.Setenv(zqkenv.SessionID().Name(), tc.envSessionID)
			}

			ctx := context.Background()
			if tc.secAccountID != "" {
				ctx = pkgctx.WithSecurityContext(ctx, &pkgctx.SecurityContext{
					AccountID: tc.secAccountID,
				})
			}
			if tc.ctxSessionID != "" {
				ctx = pkgctx.WithSessionID(ctx, tc.ctxSessionID)
			}

			cmd := &cobra.Command{Use: "record"}
			cmd.SetContext(ctx)

			got := resolveIdentity(cmd, root)
			assert.Equal(t, tc.wantAccountID, got.AccountID)
			assert.Equal(t, tc.wantSessionID, got.SessionID)
			assert.Equal(t, tc.wantAgentID, got.AgentID)
			assert.Equal(t, tc.wantPersonaRef, got.PersonaRef)
		})
	}
}

func TestPrintJSON(t *testing.T) {
	t.Parallel()

	t.Run("formats indented JSON", func(t *testing.T) {
		cmd := &cobra.Command{Use: "test"}
		var buf bytes.Buffer
		cmd.SetOut(&buf)

		err := cli.PrintJSON(cmd, map[string]string{"status": "ok"})
		require.NoError(t, err)
		assert.Contains(t, buf.String(), "{\n  \"status\": \"ok\"\n}")
	})

	t.Run("returns wrapped error on unmarshalable value", func(t *testing.T) {
		cmd := &cobra.Command{Use: "test"}
		var buf bytes.Buffer
		cmd.SetOut(&buf)

		err := cli.PrintJSON(cmd, make(chan int))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "marshal json")
	})
}

func TestAttestRecord_HumanAndJSONAndSeatIdentity(t *testing.T) {
	clearIdentityEnv(t)
	root := initAttestGitRepo(t)
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "alpha.go"), []byte("package alpha\n"), 0o644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "beta.go"), []byte("package beta\n"), 0o644))

	// Register per-seat account for worker-a (#2813) and bind system security context.
	writeAccountIndex(t, root, "ACC-AGENT-WORKER-A")
	t.Setenv(zqkenv.AgentID().Name(), "worker-a")
	t.Setenv(zqkenv.Persona().Name(), "PER-DEV")
	t.Setenv(zqkenv.SessionID().Name(), "ZQK-REC-1")

	ctx := pkgctx.WithSecurityContext(context.Background(), pkgctx.NewSystemSecurityContext())

	// 1. Human-readable output
	out, err := executeAttest(t, root, ctx, "record", "--files", "alpha.go,beta.go", "--reason", "Add packages")
	require.NoError(t, err, "record failed: %s", out)
	assert.Contains(t, out, "Attestation recorded:")
	assert.Contains(t, out, "Account: ACC-AGENT-WORKER-A")
	assert.Contains(t, out, "Session: ZQK-REC-1")
	assert.Contains(t, out, "Files:   alpha.go, beta.go")

	// 2. JSON output
	jsonOut, err := executeAttest(t, root, ctx, "record", "--files", "alpha.go", "--reason", "JSON check", "--json")
	require.NoError(t, err, "record --json failed: %s", jsonOut)
	var att guard.Attestation
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &att), "invalid JSON: %s", jsonOut)
	assert.NotEmpty(t, att.ID)
	assert.Equal(t, []string{"alpha.go"}, att.Files)
	assert.Equal(t, "ACC-AGENT-WORKER-A", att.Identity.AccountID)
	assert.Equal(t, "ZQK-REC-1", att.Identity.SessionID)
	assert.Equal(t, "worker-a", att.Identity.AgentID)
	assert.Equal(t, "PER-DEV", att.Identity.PersonaRef)

	// 3. Error path: missing --files
	_, err = executeAttest(t, root, ctx, "record", "--reason", "No files provided")
	require.Error(t, err)
}

func TestAttestRecord_EmptyProjectRootFallbackError(t *testing.T) {
	clearIdentityEnv(t)
	emptyDir := t.TempDir()
	t.Chdir(emptyDir)

	_, err := executeAttest(t, "", context.Background(), "record", "--files", "a.go")
	require.Error(t, err)
}

func TestAttestVerify_PassFailJSONOverrideAndPreCommit(t *testing.T) {
	clearIdentityEnv(t)
	root := initAttestGitRepo(t)
	approverKey := setupExternalApprover(t, root, "ACC-APPROVER", []string{"approver"})

	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n"), 0o644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "b.go"), []byte("package b\n"), 0o644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "missing.go"), []byte("package missing\n"), 0o644))

	// Stage a.go only and record attestation for a.go.
	runGit(t, root, "add", "a.go")
	t.Setenv(zqkenv.AccountID().Name(), "ACC-DEV")
	t.Setenv(zqkenv.SessionID().Name(), "ZQK-VER-1")

	recOut, err := executeAttest(t, root, context.Background(), "record", "--files", "a.go", "--reason", "Exact match", "--json")
	require.NoError(t, err, "record failed: %s", recOut)
	var exactAtt guard.Attestation
	require.NoError(t, json.Unmarshal([]byte(recOut), &exactAtt))

	// 1. Verify PASSED (human output)
	passOut, err := executeAttest(t, root, context.Background(), "verify", "--staged", "--attestation", exactAtt.ID)
	require.NoError(t, err, "verify should pass: %s", passOut)
	assert.Contains(t, passOut, "Attestation verification PASSED")
	assert.Contains(t, passOut, exactAtt.ID)

	// 2. Verify PASSED (--json + --write-precommit)
	passJSON, err := executeAttest(t, root, context.Background(), "verify", "--staged", "--json", "--write-precommit")
	require.NoError(t, err, "verify --json should pass: %s", passJSON)
	var passRes guard.VerifyAttestationResult
	require.NoError(t, json.Unmarshal([]byte(passJSON), &passRes))
	assert.True(t, passRes.Valid)
	agg, err := precommit.ReadAggregated(root)
	require.NoError(t, err)
	assert.False(t, agg.Block)

	// 3. Create mismatch in both directions:
	//    Attest a.go + missing.go, but stage a.go + b.go.
	_, err = executeAttest(t, root, context.Background(), "record", "--files", "a.go,missing.go", "--reason", "Mismatch test")
	require.NoError(t, err)
	runGit(t, root, "add", "b.go")

	// 3a. Verify FAILED (human output shows both UnattestedFiles, MissingFiles, and Remediation)
	failOut, err := executeAttest(t, root, context.Background(), "verify", "--staged", "--write-precommit")
	require.Error(t, err)
	assert.Contains(t, failOut, "Attestation verification FAILED:")
	assert.Contains(t, failOut, "Unattested files in change: b.go")
	assert.Contains(t, failOut, "Attested files missing from change: missing.go")
	assert.Contains(t, failOut, "Remediation:")

	agg, err = precommit.ReadAggregated(root)
	require.NoError(t, err)
	assert.True(t, agg.Block)

	// 3b. Verify FAILED (--json still prints structured result AND returns error)
	failJSON, err := executeAttest(t, root, context.Background(), "verify", "--staged", "--json")
	require.Error(t, err)
	var failRes guard.VerifyAttestationResult
	require.NoError(t, json.Unmarshal([]byte(failJSON), &failRes), "expected valid JSON on failed verify: %s", failJSON)
	assert.False(t, failRes.Valid)
	assert.Equal(t, []string{"b.go"}, failRes.UnattestedFiles)
	assert.Equal(t, []string{"missing.go"}, failRes.MissingFiles)

	// 4. Create disparity via CLI (human output shows both Added Files and Missing Files)
	dispOut, err := executeAttest(t, root, context.Background(), "disparity", "--staged", "--reason", "Formatter added b.go", "--expires-in", "20m")
	require.NoError(t, err, "disparity failed: %s", dispOut)
	assert.Contains(t, dispOut, "Disparity request created:")
	assert.Contains(t, dispOut, "Attestation:")
	assert.Contains(t, dispOut, "Journal Head:")
	assert.Contains(t, dispOut, "Expires At:")
	assert.Contains(t, dispOut, "Added Files:  b.go")
	assert.Contains(t, dispOut, "Missing Files: missing.go")
	assert.Contains(t, dispOut, "Approve with: zqk gate approve")

	// 5. Create disparity via CLI (--json) and approve it, then verify with --override.
	dispJSON, err := executeAttest(t, root, context.Background(), "disparity", "--staged", "--reason", "Override JSON", "--json")
	require.NoError(t, err, "disparity --json failed: %s", dispJSON)
	var disp guard.DisparityRequest
	require.NoError(t, json.Unmarshal([]byte(dispJSON), &disp))
	assert.Equal(t, []string{"b.go"}, disp.AddedFiles)
	assert.Equal(t, []string{"missing.go"}, disp.MissingFiles)

	tok, err := guard.ApproveDisparity(context.Background(), nil, root, disp.ID, approverKey)
	require.NoError(t, err)

	overrideOut, err := executeAttest(t, root, context.Background(), "verify", "--staged", "--override", guard.OverrideFilePath(root, tok.DisparityID))
	require.NoError(t, err, "verify with override should pass: %s", overrideOut)
	assert.Contains(t, overrideOut, "Attestation verification PASSED")
}

func TestAttestVerify_RangeAndErrorPaths(t *testing.T) {
	clearIdentityEnv(t)

	t.Run("resolveProjectRoot error", func(t *testing.T) {
		emptyDir := t.TempDir()
		t.Chdir(emptyDir)
		_, err := executeAttest(t, "", context.Background(), "verify", "--staged")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "project root not found")
	})

	t.Run("verify commit range with trusted refs", func(t *testing.T) {
		root := initAttestGitRepo(t)
		_ = setupExternalApprover(t, root, "ACC-TRUSTED", []string{"approver"})
		require.NoError(t, guard.SaveProtectedPaths(root, []string{"CLAUDE.md"}))
		runGit(t, root, "add", ".zqk/config/approvers.yaml", ".zqk/config/protected_paths.yaml")
		runGit(t, root, "commit", "-m", "commit policy")

		require.NoError(t, fileutil.WriteFile(filepath.Join(root, "feat.go"), []byte("package feat\n"), 0o644))
		runGit(t, root, "add", "feat.go")
		runGit(t, root, "commit", "-m", "add feat.go")

		t.Setenv(zqkenv.AccountID().Name(), "ACC-DEV")
		t.Setenv(zqkenv.SessionID().Name(), "ZQK-RNG-1")
		_, err := executeAttest(t, root, context.Background(), "record", "--files", "feat.go", "--reason", "Add feat")
		require.NoError(t, err)

		out, err := executeAttest(t, root, context.Background(),
			"verify",
			"--range", "HEAD~1..HEAD",
			"--pub-key-ref", "HEAD~1",
			"--protected-paths-ref", "HEAD~1",
		)
		require.NoError(t, err, "range verify failed: %s", out)
		assert.Contains(t, out, "Attestation verification PASSED")
	})
}

func TestAttestDisparity_ValidationAndErrorPaths(t *testing.T) {
	clearIdentityEnv(t)

	t.Run("invalid expires-in durations", func(t *testing.T) {
		root := initAttestGitRepo(t)
		cases := []string{"not-a-duration", "0s", "-5m"}
		for _, val := range cases {
			_, err := executeAttest(t, root, context.Background(), "disparity", "--staged", "--expires-in", val)
			require.Error(t, err, "expected error for --expires-in=%q", val)
			assert.Contains(t, err.Error(), "invalid --expires-in duration")
		}
	})

	t.Run("resolveProjectRoot error", func(t *testing.T) {
		emptyDir := t.TempDir()
		t.Chdir(emptyDir)
		_, err := executeAttest(t, "", context.Background(), "disparity", "--staged", "--expires-in", "15m")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "project root not found")
	})

	t.Run("CreateDisparityRequest error when no attestation exists", func(t *testing.T) {
		root := initAttestGitRepo(t)
		_, err := executeAttest(t, root, context.Background(), "disparity", "--staged", "--expires-in", "")
		require.Error(t, err)
		assert.NotContains(t, strings.ToLower(err.Error()), "invalid --expires-in")
	})
}
