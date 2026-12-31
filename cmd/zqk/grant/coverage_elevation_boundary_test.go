package grant

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func runGrantOutsideProject(t *testing.T, args ...string) error {
	t.Helper()
	emptyDir := t.TempDir()
	t.Chdir(emptyDir)
	t.Setenv("HOME", emptyDir)
	t.Setenv("XDG_CONFIG_HOME", emptyDir)
	t.Setenv(zqkenv.ProjectRoot().Name(), "")

	root := NewGrantCmd()
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetErr(&buf)
	cli.SetContext(root, cli.ContextForProjectRoot(""))
	root.SetArgs(args)
	return root.Execute()
}

func TestGrant_FlagBagAndRootErrorBranches(t *testing.T) {
	bare := &cobra.Command{Use: "bare"}

	// FlagBag error paths on direct command entrypoints.
	require.Error(t, runIssueGrantCmd(bare, nil))
	require.Error(t, runRevokeGrantCmd(bare, []string{"GRT-1"}))
	_, err := parseCapabilityGrantFlags(bare, false)
	require.Error(t, err)

	// Approve command missing --key flag after capability flags parse cleanly.
	noKeyCmd := &cobra.Command{Use: "approve"}
	noKeyCmd.Flags().String("capability", "docker.build", "")
	noKeyCmd.Flags().String("account", "ACC-1", "")
	noKeyCmd.Flags().String("role", "", "")
	noKeyCmd.Flags().String("persona", "", "")
	noKeyCmd.Flags().String("lifetime", "once", "")
	noKeyCmd.Flags().String("expires-in", "", "")
	noKeyCmd.Flags().StringSlice("constraint", nil, "")
	noKeyCmd.Flags().String("reason", "test", "")
	noKeyCmd.Flags().Bool("json", false, "")
	require.Error(t, newApproveCmd().RunE(noKeyCmd, nil))

	// Blocked project root forces ProcessorWithProjectRoot failure inside runIssueGrantCmd.
	blockingRoot := filepath.Join(t.TempDir(), "file-not-dir")
	require.NoError(t, fileutil.WriteFile(blockingRoot, []byte("x"), paths.FilePerm600))
	_, err = runGrantCmd(t, blockingRoot, "issue", "--paths", ".cursor/hooks.json", "--to-account", "ACC-1", "--to-session", "S-1", "--one-time", "--reason", "r", "--key", "/tmp/k")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "initialize processor")

	// Outside-project project root errors across request and approve.
	err = runGrantOutsideProject(t, "request", "--capability", "docker.build", "--account", "ACC-1", "--reason", "r")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project root not found")

	err = runGrantOutsideProject(t, "approve", "--capability", "docker.build", "--account", "ACC-1", "--reason", "r", "--key", "/tmp/k")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project root not found")
}

func TestGrant_CapabilityRequestAndApproveTextBranches(t *testing.T) {
	projectRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projectRoot, ".zqk", "process"), paths.DirPerm755))
	pub, pemPath, _, seedPath := setupEd25519KeyFiles(t)
	require.NotEmpty(t, seedPath)
	registerTrustedApproverKey(t, projectRoot, "boundary-1", pub)
	t.Setenv(zqkenv.AccountID().Name(), "ACC-APPROVER")

	// Request text output exercising Persona, Role, and ExpiresIn print branches + buildApproveCommandHint persona branch.
	reqOut, err := runGrantCmd(t, projectRoot, "request",
		"--capability", "release.cut",
		"--persona", "PER-RELEASE",
		"--role", "release-mgr",
		"--lifetime", "until",
		"--expires-in", "45m",
		"--reason", "Cut release candidate",
	)
	require.NoError(t, err)
	assert.Contains(t, reqOut, "Persona:    PER-RELEASE")
	assert.Contains(t, reqOut, "Role:       release-mgr")
	assert.Contains(t, reqOut, "Expires In: 45m0s")
	assert.Contains(t, reqOut, "--persona PER-RELEASE")

	// Approve text output exercising Persona, Role, and ExpiresAt print branches.
	appOut, err := runGrantCmd(t, projectRoot, "approve",
		"--capability", "release.cut",
		"--persona", "PER-RELEASE",
		"--role", "release-mgr",
		"--lifetime", "until",
		"--expires-in", "45m",
		"--reason", "Cut release candidate",
		"--key", pemPath,
	)
	require.NoError(t, err)
	assert.Contains(t, appOut, "Capability grant approved: CGR-")
	assert.Contains(t, appOut, "Persona:    PER-RELEASE")
	assert.Contains(t, appOut, "Role:       release-mgr")
	assert.Contains(t, appOut, "Expires At:")

	// Approve validation failure from parseCapabilityGrantFlags (missing --reason).
	_, err = runGrantCmd(t, projectRoot, "approve", "--capability", "release.cut", "--account", "ACC-1", "--key", pemPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--reason is required")
}

func TestGrant_CapabilityStorageAndJournalErrorBranches(t *testing.T) {
	t.Run("request fails when capability_requests path is a file", func(t *testing.T) {
		projectRoot := t.TempDir()
		reqDir := capabilityRequestsDir(projectRoot)
		require.NoError(t, fileutil.MkdirAll(filepath.Dir(reqDir), paths.DirPerm755))
		require.NoError(t, fileutil.WriteFile(reqDir, []byte("blocker"), paths.FilePerm600))

		_, err := runGrantCmd(t, projectRoot, "request", "--capability", "docker.build", "--account", "ACC-1", "--reason", "blocked dir")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "create capability requests dir")
	})

	t.Run("request fails when guard journal is corrupt", func(t *testing.T) {
		projectRoot := t.TempDir()
		journalPath := guard.GuardJournalPath(projectRoot)
		require.NoError(t, fileutil.MkdirAll(filepath.Dir(journalPath), paths.DirPerm755))
		require.NoError(t, fileutil.WriteFile(journalPath, []byte("{corrupt-json\n"), paths.FilePerm600))

		_, err := runGrantCmd(t, projectRoot, "request", "--capability", "docker.build", "--account", "ACC-1", "--reason", "corrupt journal")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "journal capability grant request")
	})

	t.Run("approve and list fail when capability grants dir is blocked by file", func(t *testing.T) {
		projectRoot := t.TempDir()
		_, pemPath, _, seedPath := setupEd25519KeyFiles(t)
		require.NotEmpty(t, seedPath)
		grantsDir := guard.CapabilityGrantsDir(projectRoot)
		require.NoError(t, fileutil.MkdirAll(filepath.Dir(grantsDir), paths.DirPerm755))
		require.NoError(t, fileutil.WriteFile(grantsDir, []byte("file-not-dir"), paths.FilePerm600))

		_, err := runGrantCmd(t, projectRoot, "approve", "--capability", "docker.build", "--account", "ACC-1", "--reason", "blocked", "--key", pemPath)
		require.Error(t, err)

		_, err = runGrantCmd(t, projectRoot, "list", "--capability")
		require.Error(t, err)
	})

	t.Run("list and revoke store init errors on empty project root", func(t *testing.T) {
		bare := &cobra.Command{Use: "test"}
		require.Error(t, runListCapabilityGrants(bare, "", "", "", false))
		require.Error(t, runRevokeCapabilityGrant(bare, "", "CGR-1", "actor", "r", false))
	})

	t.Run("saveCapabilityGrantRequest marshal error", func(t *testing.T) {
		rec := &CapabilityGrantRequestRecord{
			ID:          "CGRQ-BAD-JSON",
			Constraints: map[string]any{"bad": make(chan int)},
		}
		err := saveCapabilityGrantRequest(t.TempDir(), rec)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "marshal capability grant request")
	})
}

func TestGrant_CapabilityStatusAndParserBoundaries(t *testing.T) {
	projectRoot := t.TempDir()
	pub, pemPath, _, seedPath := setupEd25519KeyFiles(t)
	require.NotEmpty(t, seedPath)
	keyID := guard.Ed25519KeyID(pub)
	registerTrustedApproverKey(t, projectRoot, "boundary-2", pub)

	// Approve a one-time grant, consume it via store.Authorize, then query with --status spent alias.
	out, err := runGrantCmd(t, projectRoot, "approve",
		"--capability", "docker.build",
		"--account", "ACC-DEV",
		"--lifetime", "once",
		"--reason", "single use",
		"--key", pemPath,
		"--json",
	)
	require.NoError(t, err)
	var onceGrant guard.CapabilityGrant
	require.NoError(t, json.Unmarshal([]byte(out), &onceGrant))

	store, err := guard.NewCapabilityGrantStore(projectRoot, map[string]ed25519.PublicKey{keyID: pub})
	require.NoError(t, err)
	dec, err := store.VerifyAndAuthorize(context.Background(), guard.CapabilityAuthRequest{
		Capability: "docker.build",
		Principal:  "ACC-DEV",
		RequestID:  "REQ-CONSUME-1",
		Now:        time.Now().UTC(),
	})
	require.NoError(t, err)
	assert.True(t, dec.Consumed)

	spentJSON, err := runGrantCmd(t, projectRoot, "list", "--capability", "--status", "spent", "--json")
	require.NoError(t, err)
	var spentItems []CapabilityGrantListItem
	require.NoError(t, json.Unmarshal([]byte(spentJSON), &spentItems))
	require.Len(t, spentItems, 1)
	assert.Equal(t, capabilityStatusConsumed, spentItems[0].Status)

	// Expired status computation path.
	past := time.Now().UTC().Add(-time.Hour)
	expiredStatus := computeCapabilityGrantStatus(store, &guard.CapabilityGrant{
		ID:        "CGR-EXPIRED-1",
		Lifetime:  guard.LifetimeUntil,
		ExpiresAt: &past,
	}, time.Now().UTC())
	assert.Equal(t, capabilityStatusExpired, expiredStatus)

	// Parser edge cases: empty lifetime default, invalid expires-in, empty key constraint, 3+ values, false scalar.
	lt, exp, err := parseCapabilityLifetimeAndExpiry("", "")
	require.NoError(t, err)
	assert.Equal(t, guard.LifetimeOnce, lt)
	assert.Zero(t, exp)

	_, _, err = parseCapabilityLifetimeAndExpiry("until", "bad-dur")
	require.Error(t, err)
	_, _, err = parseCapabilityLifetimeAndExpiry("until", "-5m")
	require.Error(t, err)

	_, err = parseCapabilityConstraints([]string{"   =val"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty key")

	cMap, err := parseCapabilityConstraints([]string{"tag=a", "tag=b", "tag=c", "flag=false"})
	require.NoError(t, err)
	assert.Equal(t, []any{"a", "b", "c"}, cMap["tag"])
	assert.Equal(t, false, cMap["flag"])
}
