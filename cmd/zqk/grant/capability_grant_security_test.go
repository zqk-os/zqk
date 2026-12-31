package grant

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/authcred"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func registerTrustedApproverKey(t *testing.T, projectRoot, name string, pub ed25519.PublicKey) {
	t.Helper()
	dir := guard.TrustedKeysDir(projectRoot)
	require.NoError(t, fileutil.MkdirAll(dir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(dir, name+".pub"), []byte(hex.EncodeToString(pub)+"\n"), paths.FilePerm600))
}

func TestGrantApprove_RejectsUnregisteredApproverKey(t *testing.T) {
	projectRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projectRoot, ".zqk", "process"), paths.DirPerm755))
	_, pemPath, _, _ := setupEd25519KeyFiles(t)

	t.Setenv(zqkenv.AccountID().Name(), "ACC-APPROVER")
	_, err := runGrantCmd(t, projectRoot, "approve",
		"--capability", "docker.build",
		"--account", "ACC-DEV",
		"--lifetime", "once",
		"--reason", "Unregistered key should fail closed",
		"--key", pemPath,
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not registered")
}

func TestGrantList_DetectsTamperedCapabilityAsInvalid(t *testing.T) {
	projectRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projectRoot, ".zqk", "process"), paths.DirPerm755))
	_, err := authcred.EnsureProjectID(projectRoot)
	require.NoError(t, err)

	pub, pemPath, _, _ := setupEd25519KeyFiles(t)
	registerTrustedApproverKey(t, projectRoot, "approver", pub)

	t.Setenv(zqkenv.AccountID().Name(), "ACC-APPROVER")
	out, err := runGrantCmd(t, projectRoot, "approve",
		"--capability", "docker.build",
		"--account", "ACC-DEV",
		"--lifetime", "standing",
		"--reason", "Legitimate build grant",
		"--key", pemPath,
		"--json",
	)
	require.NoError(t, err)

	var approved guard.CapabilityGrant
	require.NoError(t, json.Unmarshal([]byte(out), &approved))

	// Tamper with capability in the persisted grant JSON file without re-signing.
	grantFile := filepath.Join(guard.CapabilityGrantsDir(projectRoot), approved.ID+".json")
	raw, err := fileutil.ReadFile(grantFile)
	require.NoError(t, err)
	var diskGrant map[string]any
	require.NoError(t, json.Unmarshal(raw, &diskGrant))
	diskGrant["capability"] = "secret.exfiltrate"
	tamperedBytes, err := json.MarshalIndent(diskGrant, "", "  ")
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFileAtomic(grantFile, tamperedBytes, paths.FilePerm600))

	// `zqk grant list --capability --json` must report status="invalid" (never "active").
	listOut, err := runGrantCmd(t, projectRoot, "list", "--capability", "--json")
	require.NoError(t, err)
	var items []CapabilityGrantListItem
	require.NoError(t, json.Unmarshal([]byte(listOut), &items))
	require.Len(t, items, 1)
	assert.Equal(t, capabilityStatusInvalid, items[0].Status)
	assert.NotEqual(t, capabilityStatusActive, items[0].Status)

	// VerifyAndAuthorize must also reject the tampered grant.
	trustedKeys, err := guard.LoadTrustedEd25519Keys(projectRoot, nil)
	require.NoError(t, err)
	store, err := guard.NewCapabilityGrantStore(projectRoot, trustedKeys)
	require.NoError(t, err)
	_, authErr := store.VerifyAndAuthorize(context.Background(), guard.CapabilityAuthRequest{
		Capability: "secret.exfiltrate",
		Principal:  "ACC-DEV",
	})
	require.Error(t, authErr)
}

func TestGrantList_RejectsCrossKernelGrantAsInvalid(t *testing.T) {
	kernelA := t.TempDir()
	kernelB := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(kernelA, ".zqk", "process"), paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(kernelB, ".zqk", "process"), paths.DirPerm755))
	idA, err := authcred.EnsureProjectID(kernelA)
	require.NoError(t, err)
	idB, err := authcred.EnsureProjectID(kernelB)
	require.NoError(t, err)
	require.NotEqual(t, idA, idB)

	pub, pemPath, _, _ := setupEd25519KeyFiles(t)
	registerTrustedApproverKey(t, kernelA, "approver", pub)
	registerTrustedApproverKey(t, kernelB, "approver", pub)

	t.Setenv(zqkenv.AccountID().Name(), "ACC-APPROVER")
	out, err := runGrantCmd(t, kernelA, "approve",
		"--capability", "docker.build",
		"--account", "ACC-DEV",
		"--lifetime", "standing",
		"--reason", "Kernel A grant",
		"--key", pemPath,
		"--json",
	)
	require.NoError(t, err)

	var approved guard.CapabilityGrant
	require.NoError(t, json.Unmarshal([]byte(out), &approved))
	require.Equal(t, idA, approved.ProjectID)

	// Copy signed grant file from kernelA into kernelB.
	srcFile := filepath.Join(guard.CapabilityGrantsDir(kernelA), approved.ID+".json")
	dstDir := guard.CapabilityGrantsDir(kernelB)
	require.NoError(t, fileutil.MkdirAll(dstDir, paths.DirPerm755))
	raw, err := fileutil.ReadFile(srcFile)
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFileAtomic(filepath.Join(dstDir, approved.ID+".json"), raw, paths.FilePerm600))

	// Kernel B must report it as "invalid", not "active".
	listOut, err := runGrantCmd(t, kernelB, "list", "--capability", "--json")
	require.NoError(t, err)
	var items []CapabilityGrantListItem
	require.NoError(t, json.Unmarshal([]byte(listOut), &items))
	require.Len(t, items, 1)
	assert.Equal(t, capabilityStatusInvalid, items[0].Status)
	assert.NotEqual(t, capabilityStatusActive, items[0].Status)

	// VerifyAndAuthorize on kernelB must reject it.
	trustedB, err := guard.LoadTrustedEd25519Keys(kernelB, nil)
	require.NoError(t, err)
	storeB, err := guard.NewCapabilityGrantStore(kernelB, trustedB)
	require.NoError(t, err)
	_, authErr := storeB.VerifyAndAuthorize(context.Background(), guard.CapabilityAuthRequest{
		Capability: "docker.build",
		Principal:  "ACC-DEV",
	})
	require.Error(t, authErr)
}
