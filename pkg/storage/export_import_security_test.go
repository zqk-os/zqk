package storage_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/storage"
)

func TestImportObjects_RejectsHostileIDFormats_Issue1847(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	st := setupFileStorageForExportImport(t)

	hostileIDs := []struct {
		name string
		id   string
	}{
		{name: "trailing_newline", id: "BLI-123\n"},
		{name: "trailing_space", id: "BLI-123 "},
		{name: "leading_space", id: " BLI-123"},
		{name: "cyrillic_homoglyph", id: "BLI-\u0410DMIN-001"},
		{name: "shell_command_sub", id: "BLI-$(id)-001"},
		{name: "shell_backtick", id: "BLI-`id`-001"},
		{name: "shell_semicolon", id: "BLI-a;rm-rf"},
		{name: "leading_dot", id: ".BLI-001"},
		{name: "path_traversal", id: "BLI-../escape"},
	}

	modes := []storage.ImportOptions{
		{Mode: storage.ImportModeCreateOnly},
		{Mode: storage.ImportModeUpsert},
		{ValidateOnly: true},
	}

	for _, tc := range hostileIDs {
		for _, opts := range modes {
			payload, err := json.Marshal([]map[string]any{
				{
					"id":             tc.id,
					"kind":           "backlog_item",
					"title":          "Hostile ID repro",
					"status":         "originated",
					"schema_version": "2.0.0",
				},
			})
			require.NoError(t, err)

			res, err := storage.ImportObjects(ctx, st, secCtx, payload, storage.ExportFormatJSON, opts)
			require.Errorf(t, err, "expected hostile ID %s (%q) to be rejected under %+v", tc.name, tc.id, opts)
			require.NotNil(t, res)
			assert.Equal(t, 0, res.Created)
			assert.Equal(t, 0, res.Updated)
			assert.Equal(t, 1, res.Failed)
		}
	}
}

func TestImportObjects_RefusesPrivilegedSecurityKinds_Issue1848(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	st := setupFileStorageForExportImport(t)

	privileged := []string{
		"account",
		"ACCOUNT",
		"role",
		"permission",
		"capability",
		"api_key",
		"credential",
		"secret",
		"token",
		"identity",
		"rbac_binding",
	}

	modes := []storage.ImportOptions{
		{Mode: storage.ImportModeCreateOnly},
		{Mode: storage.ImportModeUpsert},
		{ValidateOnly: true},
	}

	for _, kind := range privileged {
		for _, opts := range modes {
			payload, err := json.Marshal([]map[string]any{
				{
					"id":             "ACC-EVIL-001",
					"kind":           kind,
					"title":          "Evil privileged object",
					"status":         "active",
					"schema_version": "2.0.0",
					"roles":          []string{"admin"},
				},
			})
			require.NoError(t, err)

			res, err := storage.ImportObjects(ctx, st, secCtx, payload, storage.ExportFormatJSON, opts)
			require.Errorf(t, err, "expected privileged kind %q to be refused under %+v", kind, opts)
			assert.Contains(t, err.Error(), "privileged identity/security kind")
			require.NotNil(t, res)
			assert.Equal(t, 0, res.Created)
			assert.Equal(t, 0, res.Updated)
			assert.Equal(t, 1, res.Failed)
		}
	}

	// Positive control: dry-run validates clean ASCII backlog_item and allows privileged opt-in.
	validPayload, err := json.Marshal([]map[string]any{
		{
			"id":             "BLI-1796528128419130000-abf67065",
			"kind":           "backlog_item",
			"title":          "Valid item",
			"status":         "originated",
			"schema_version": "2.0.0",
		},
	})
	require.NoError(t, err)
	res, err := storage.ImportObjects(ctx, st, secCtx, validPayload, storage.ExportFormatJSON, storage.ImportOptions{ValidateOnly: true})
	require.NoError(t, err)
	assert.Equal(t, 1, res.Skipped)
	assert.Equal(t, 0, res.Failed)

	// Missing kind must also be rejected.
	noKindPayload := []byte(`[{"id":"BLI-001","title":"No kind"}]`)
	res, err = storage.ImportObjects(ctx, st, secCtx, noKindPayload, storage.ExportFormatJSON, storage.ImportOptions{ValidateOnly: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing required field")
	assert.Equal(t, 1, res.Failed)

	// Even with AllowPrivilegedKinds opt-in, account objects missing required username must be rejected.
	missingUsernamePayload := []byte(`[{"id":"ACC-PRIV-001","kind":"account","title":"Missing username","status":"active","schema_version":"2.0.0"}]`)
	res, err = storage.ImportObjects(ctx, st, secCtx, missingUsernamePayload, storage.ExportFormatJSON, storage.ImportOptions{
		Mode:                 storage.ImportModeUpsert,
		AllowPrivilegedKinds: true,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `missing required field "username"`)
	assert.Equal(t, 0, res.Created)
	assert.Equal(t, 1, res.Failed)
}
