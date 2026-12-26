package domain

import (
	"context"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func setupDomainBoundaryStorage(t *testing.T, name string) (string, storagepkg.ObjectStorageProvider) {
	t.Helper()
	testRoot, projectRoot := setupIntegrationTestWithSpecsDomain(t, name)
	require.NotEmpty(t, projectRoot)
	store, err := storagepkg.GetFileObjectStorageForTest(testRoot)
	require.NoError(t, err)
	testkit.RegisterStorageTestCleanup(t, testRoot, store)
	t.Cleanup(func() {
		if teardownErr := storagepkg.RunProjectTestTeardown(storagepkg.TempProjectTeardown(testRoot, store)); teardownErr != nil {
			t.Logf("project test teardown: %v", teardownErr)
		}
	})
	return testRoot, store
}

func TestListDomainRegistries_NilStorageFailsClosed(t *testing.T) {
	res, err := listDomainRegistries(&cli.Processor{}, 10)
	require.Error(t, err)
	assert.Nil(t, res)
	assert.Contains(t, err.Error(), "storage provider unavailable")
}

func TestExtractDomainEntries_TypeBoundaries(t *testing.T) {
	anySlice := []any{map[string]any{"id": "d1"}}
	gotAny := extractDomainEntries(anySlice)
	require.Len(t, gotAny, 1)
	anySlice[0] = map[string]any{"id": "mutated"}
	assert.Equal(t, map[string]any{"id": "d1"}, gotAny[0], "must return a defensive copy")

	mapSlice := []map[string]any{{"id": "d2"}, {"id": "d3"}}
	gotMaps := extractDomainEntries(mapSlice)
	require.Len(t, gotMaps, 2)
	assert.Equal(t, map[string]any{"id": "d2"}, gotMaps[0])
	assert.Equal(t, map[string]any{"id": "d3"}, gotMaps[1])

	assert.Empty(t, extractDomainEntries(nil))
	assert.Empty(t, extractDomainEntries("unexpected-type"))
}

func TestRunRegister_MissingFlagErrors(t *testing.T) {
	testRoot, store := setupDomainBoundaryStorage(t, "domain-register-missing-flags")

	cases := []struct {
		name      string
		setupCmd  func(*cobra.Command)
		wantError string
	}{
		{
			name:      "missing domain-id",
			setupCmd:  func(_ *cobra.Command) {},
			wantError: "failed to get domain-id flag",
		},
		{
			name: "missing namespace",
			setupCmd: func(c *cobra.Command) {
				c.Flags().String("domain-id", "dom-1", "")
			},
			wantError: "failed to get namespace flag",
		},
		{
			name: "missing spec-file",
			setupCmd: func(c *cobra.Command) {
				c.Flags().String("domain-id", "dom-1", "")
				c.Flags().String(objects.KindNamespace, "ns", "")
			},
			wantError: "failed to get spec-file flag",
		},
		{
			name: "missing dry-run",
			setupCmd: func(c *cobra.Command) {
				c.Flags().String("domain-id", "dom-1", "")
				c.Flags().String(objects.KindNamespace, "ns", "")
				c.Flags().String("spec-file", "spec.yaml", "")
			},
			wantError: "failed to get dry-run flag",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := &cobra.Command{Use: "register"}
			tc.setupCmd(cmd)
			cli.SetContext(cmd, cli.ContextForProjectRoot(testRoot))
			cmd.SetContext(cli.WithStorageProvider(context.Background(), store))

			err := runRegister(cmd, nil)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantError)
		})
	}
}

func TestRunDiscover_SortsMultipleRegistries(t *testing.T) {
	testRoot, store := setupDomainBoundaryStorage(t, "domain-discover-sort")
	secCtx := pkgctx.NewSystemSecurityContext()

	for _, reg := range []struct {
		id    string
		title string
	}{
		{id: "DOMAIN-REG-002", title: "Second Registry"},
		{id: "DOMAIN-REG-001", title: "First Registry"},
	} {
		err := store.Create(context.Background(), secCtx, map[string]any{
			objects.FieldKeyID:            reg.id,
			objects.FieldKeyKind:          objects.KindDomainRegistry,
			objects.FieldKeyTitle:         reg.title,
			objects.FieldKeyDomains:       []any{},
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		})
		require.NoError(t, err)
	}

	cmd := NewDiscoverCmd()
	cmd.SetArgs([]string{})
	cli.SetContext(cmd, cli.ContextForProjectRoot(testRoot))
	cmd.SetContext(cli.WithStorageProvider(context.Background(), store))

	out := captureStdoutDomain(t, func() {
		require.NoError(t, cmd.Execute())
	})

	assert.Contains(t, out, "Discovered 2 domain registr(y/ies):")
	idx1 := strings.Index(out, "DOMAIN-REG-001")
	idx2 := strings.Index(out, "DOMAIN-REG-002")
	require.NotEqual(t, -1, idx1)
	require.NotEqual(t, -1, idx2)
	assert.Less(t, idx1, idx2, "DOMAIN-REG-001 should appear before DOMAIN-REG-002")
}
