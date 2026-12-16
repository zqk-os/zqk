package keystore

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/authcred"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func isolateAuditorEnv(t *testing.T) string {
	t.Helper()
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("ZQK_TRAY_SIGNING_KEY", "")
	return fakeHome
}

func findAuditFindings(report AuditReport, check string) []AuditFinding {
	var out []AuditFinding
	for _, f := range report.Findings {
		if f.Check == check {
			out = append(out, f)
		}
	}
	return out
}

func TestKeystoreAuditParseMaxAge(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		raw     string
		want    time.Duration
		wantErr bool
	}{
		{name: "default days", raw: "90d", want: 90 * 24 * time.Hour},
		{name: "single day", raw: "1d", want: 24 * time.Hour},
		{name: "go hours", raw: "2160h", want: 2160 * time.Hour},
		{name: "go minutes", raw: "30m", want: 30 * time.Minute},
		{name: "trimmed", raw: "  14d ", want: 14 * 24 * time.Hour},
		{name: "empty", raw: "", wantErr: true},
		{name: "zero days", raw: "0d", wantErr: true},
		{name: "negative days", raw: "-5d", wantErr: true},
		{name: "excessive days", raw: "36501d", wantErr: true},
		{name: "zero duration", raw: "0h", wantErr: true},
		{name: "negative duration", raw: "-10m", wantErr: true},
		{name: "invalid string", raw: "invalid", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseAuditMaxAge(tc.raw)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestKeystoreAuditEvaluatePosture_CleanPass(t *testing.T) {
	fakeHome := isolateAuditorEnv(t)
	projectRoot := t.TempDir()
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	// External auditor.priv with 0600 permissions
	extKeyPath := filepath.Join(fakeHome, ".config", "zqk", "auditor.priv")
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(extKeyPath), paths.DirPerm700))
	require.NoError(t, fileutil.WriteFile(extKeyPath, []byte("PRIVATE-KEY-SECRET-MATERIAL"), paths.FilePerm600))

	// Seating credential file with 0600 permissions
	credDir := filepath.Join(projectRoot, paths.ProjectDataDir, authcred.SeatingCredentialsDir)
	require.NoError(t, fileutil.MkdirAll(credDir, paths.DirPerm700))
	credPath := filepath.Join(credDir, "ACC-WORKER-001")
	require.NoError(t, fileutil.WriteFile(credPath, []byte("zqk_ak_secret_seat_token"), paths.FilePerm600))

	entries := []map[string]any{
		{
			objects.FieldKeyID:             "KEY-FRESH-001",
			objects.FieldKeyStatus:         objects.ObjectStatusActive,
			objects.FieldKeyRevoked:        false,
			objects.FieldKeyCredentialHash: "sha256:supersecrethashvalue",
			objects.FieldKeySalt:           "supersecretsaltvalue",
			objects.FieldKeyCreatedAt:      now.Add(-10 * 24 * time.Hour).Format(time.RFC3339),
			objects.FieldKeyExpiresAt:      now.Add(180 * 24 * time.Hour).Format(time.RFC3339),
		},
	}

	report, err := EvaluateKeystorePosture(AuditOptions{
		ProjectRoot: projectRoot,
		MaxAgeRaw:   "90d",
		Strict:      true,
		Now:         now,
		Entries:     entries,
	})
	require.NoError(t, err)

	assert.Equal(t, AuditStatusPass, report.Status)
	assert.False(t, report.ShouldFail())
	assert.Equal(t, 0, report.Summary.Warn)
	assert.Equal(t, 0, report.Summary.Fail)
	assert.GreaterOrEqual(t, report.Summary.Pass, 4)

	// Secret redaction invariant across table and JSON encodings
	tableOut := string(formatAuditTable(report))
	jsonBytes, err := json.Marshal(report)
	require.NoError(t, err)
	for _, rendered := range []string{tableOut, string(jsonBytes)} {
		assert.NotContains(t, rendered, "PRIVATE-KEY-SECRET-MATERIAL")
		assert.NotContains(t, rendered, "zqk_ak_secret_seat_token")
		assert.NotContains(t, rendered, "supersecrethashvalue")
		assert.NotContains(t, rendered, "supersecretsaltvalue")
	}
}

func TestKeystoreAuditEvaluatePosture_InRepoAuditorKeyWarns(t *testing.T) {
	isolateAuditorEnv(t)
	projectRoot := t.TempDir()
	localKey := qa.DefaultAuditorPrivKeyPath(projectRoot)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(localKey), paths.DirPerm700))
	require.NoError(t, fileutil.WriteFile(localKey, []byte("in-repo-priv"), paths.FilePerm600))

	reportNonStrict, err := EvaluateKeystorePosture(AuditOptions{
		ProjectRoot: projectRoot,
		Strict:      false,
	})
	require.NoError(t, err)
	assert.Equal(t, AuditStatusWarn, reportNonStrict.Status)
	assert.False(t, reportNonStrict.ShouldFail())
	assert.Equal(t, 1, reportNonStrict.Summary.Warn)
	assert.Equal(t, 0, reportNonStrict.Summary.Fail)

	placement := findAuditFindings(reportNonStrict, AuditCheckAuditorKeyPlacement)
	require.Len(t, placement, 1)
	assert.Equal(t, AuditStatusWarn, placement[0].Status)
	assert.Contains(t, placement[0].Remediation, "migrate-auditor")

	reportStrict, err := EvaluateKeystorePosture(AuditOptions{
		ProjectRoot: projectRoot,
		Strict:      true,
	})
	require.NoError(t, err)
	assert.Equal(t, AuditStatusWarn, reportStrict.Status)
	assert.True(t, reportStrict.ShouldFail())
}

func TestKeystoreAuditEvaluatePosture_PermissiveFilesFail(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file mode check is skipped on windows")
	}

	fakeHome := isolateAuditorEnv(t)
	projectRoot := t.TempDir()

	extKeyPath := filepath.Join(fakeHome, ".config", "zqk", "auditor.priv")
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(extKeyPath), paths.DirPerm700))
	require.NoError(t, fileutil.WriteFile(extKeyPath, []byte("ext-priv"), paths.FilePerm600))
	require.NoError(t, os.Chmod(extKeyPath, 0o644))

	credDir := filepath.Join(projectRoot, paths.ProjectDataDir, authcred.SeatingCredentialsDir)
	require.NoError(t, fileutil.MkdirAll(credDir, paths.DirPerm700))
	credPath := filepath.Join(credDir, "ACC-LEAKY-001")
	require.NoError(t, fileutil.WriteFile(credPath, []byte("zqk_ak_leaky"), paths.FilePerm600))
	require.NoError(t, os.Chmod(credPath, 0o644))

	report, err := EvaluateKeystorePosture(AuditOptions{
		ProjectRoot: projectRoot,
		Strict:      false,
	})
	require.NoError(t, err)
	assert.Equal(t, AuditStatusFail, report.Status)
	assert.True(t, report.ShouldFail())
	assert.Equal(t, 2, report.Summary.Fail)

	auditorPermFindings := findAuditFindings(report, AuditCheckAuditorKeyPermissions)
	require.Len(t, auditorPermFindings, 1)
	assert.Equal(t, AuditStatusFail, auditorPermFindings[0].Status)
	assert.Contains(t, auditorPermFindings[0].Remediation, "chmod 0600")

	seatingPermFindings := findAuditFindings(report, AuditCheckSeatingCredentialPermissions)
	require.Len(t, seatingPermFindings, 1)
	assert.Equal(t, AuditStatusFail, seatingPermFindings[0].Status)
	assert.Contains(t, seatingPermFindings[0].Remediation, "chmod 0600")
}

func TestKeystoreAuditEvaluatePosture_EntryExpiryAndRotationAge(t *testing.T) {
	isolateAuditorEnv(t)
	projectRoot := t.TempDir()
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	entries := []map[string]any{
		{
			objects.FieldKeyID:        "KEY-EXPIRED-001",
			objects.FieldKeyStatus:    objects.ObjectStatusActive,
			objects.FieldKeyRevoked:   false,
			objects.FieldKeyCreatedAt: now.Add(-10 * 24 * time.Hour).Format(time.RFC3339),
			objects.FieldKeyExpiresAt: now.Add(-2 * time.Hour).Format(time.RFC3339),
		},
		{
			objects.FieldKeyID:        "KEY-STALE-002",
			objects.FieldKeyStatus:    objects.ObjectStatusActive,
			objects.FieldKeyRevoked:   false,
			objects.FieldKeyCreatedAt: now.Add(-120 * 24 * time.Hour).Format(time.RFC3339),
			objects.FieldKeyExpiresAt: now.Add(60 * 24 * time.Hour).Format(time.RFC3339),
		},
		{
			objects.FieldKeyID:        "KEY-BADEXP-003",
			objects.FieldKeyStatus:    objects.ObjectStatusActive,
			objects.FieldKeyRevoked:   false,
			objects.FieldKeyCreatedAt: now.Add(-5 * 24 * time.Hour).Format(time.RFC3339),
			objects.FieldKeyExpiresAt: "not-a-timestamp",
		},
		{
			// Revoked entries are excluded from expiry & age checks
			objects.FieldKeyID:        "KEY-REVOKED-004",
			objects.FieldKeyStatus:    "revoked",
			objects.FieldKeyRevoked:   true,
			objects.FieldKeyCreatedAt: now.Add(-400 * 24 * time.Hour).Format(time.RFC3339),
			objects.FieldKeyExpiresAt: now.Add(-100 * 24 * time.Hour).Format(time.RFC3339),
		},
	}

	report, err := EvaluateKeystorePosture(AuditOptions{
		ProjectRoot: projectRoot,
		MaxAgeRaw:   "90d",
		Now:         now,
		Entries:     entries,
	})
	require.NoError(t, err)
	assert.Equal(t, AuditStatusFail, report.Status)
	assert.True(t, report.ShouldFail())
	assert.Equal(t, 1, report.Summary.Fail)
	assert.Equal(t, 2, report.Summary.Warn)

	expiryFindings := findAuditFindings(report, AuditCheckKeystoreEntryExpiry)
	require.Len(t, expiryFindings, 3)

	byTarget := make(map[string]AuditFinding, len(expiryFindings))
	for _, f := range expiryFindings {
		byTarget[f.Target] = f
	}
	assert.Equal(t, AuditStatusFail, byTarget["KEY-EXPIRED-001"].Status)
	assert.Contains(t, byTarget["KEY-EXPIRED-001"].Remediation, "--revoke")
	assert.Equal(t, AuditStatusWarn, byTarget["KEY-STALE-002"].Status)
	assert.Contains(t, byTarget["KEY-STALE-002"].Remediation, "--new-credential")
	assert.Equal(t, AuditStatusWarn, byTarget["KEY-BADEXP-003"].Status)
	_, hasRevoked := byTarget["KEY-REVOKED-004"]
	assert.False(t, hasRevoked, "revoked entries must not produce findings")
}

func TestKeystoreAuditCmd_TableJSONYAMLParity(t *testing.T) {
	isolateAuditorEnv(t)
	tmpDir, storageProvider, systemCtx := setupKeystoreTest(t)
	t.Setenv("ZQK_PROJECT_ROOT", tmpDir)

	ctx := pkgctx.NewSystemContext()
	entry := map[string]any{
		objects.FieldKeyKind:           objects.KindKeystoreEntry,
		objects.FieldKeyTitle:          "Audit Active Key",
		objects.FieldKeyAccountID:      "ACC-1785920548450214003-23d25bd5",
		objects.FieldKeyKeyType:        "api_key",
		objects.FieldKeyCredentialHash: "sha256:never-display-this-hash",
		objects.FieldKeyRevoked:        false,
		objects.FieldKeyStatus:         objects.ObjectStatusActive,
		objects.FieldKeyExpiresAt:      time.Now().UTC().Add(365 * 24 * time.Hour).Format(time.RFC3339),
		objects.FieldKeySchemaVersion:  objects.DefaultSchemaVersion,
		objects.FieldKeyOriginProject:  validation.DefaultOriginProject,
		objects.FieldKeyOriginSystem:   validation.DefaultOriginSystem,
	}
	require.NoError(t, storageProvider.Create(ctx, systemCtx, entry))
	id, _ := entry[objects.FieldKeyID].(string)
	promoteKeystoreEntryOffDraft(t, storageProvider, ctx, systemCtx, id)

	// 1. Table output (default)
	tablePath := filepath.Join(tmpDir, "audit.txt")
	tableCmd := NewKeystoreCmd()
	tableCmd.SetErr(new(bytes.Buffer))
	tableCmd.SetArgs([]string{"audit", "--max-age", "90d", "--output", tablePath})
	require.NoError(t, tableCmd.Execute())
	tableBytes, err := fileutil.ReadFile(tablePath)
	require.NoError(t, err)
	assert.Contains(t, string(tableBytes), "Keystore Security Posture Audit (PASS)")
	assert.NotContains(t, string(tableBytes), "never-display-this-hash")

	// 2. JSON output
	jsonPath := filepath.Join(tmpDir, "audit.json")
	jsonCmd := NewKeystoreCmd()
	jsonCmd.SetErr(new(bytes.Buffer))
	jsonCmd.SetArgs([]string{"audit", "--max-age", "90d", "--format", "json", "--output", jsonPath})
	require.NoError(t, jsonCmd.Execute())
	jsonBytes, err := fileutil.ReadFile(jsonPath)
	require.NoError(t, err)
	var jsonReport AuditReport
	require.NoError(t, json.Unmarshal(jsonBytes, &jsonReport))
	assert.Equal(t, AuditStatusPass, jsonReport.Status)
	assert.Equal(t, "90d", jsonReport.MaxAge)
	assert.Equal(t, 0, jsonReport.Summary.Fail)
	assert.Equal(t, 0, jsonReport.Summary.Warn)
	assert.NotContains(t, string(jsonBytes), "never-display-this-hash")

	// 3. YAML output
	yamlPath := filepath.Join(tmpDir, "audit.yaml")
	yamlCmd := NewKeystoreCmd()
	yamlCmd.SetErr(new(bytes.Buffer))
	yamlCmd.SetArgs([]string{"audit", "--max-age", "90d", "--format", "yaml", "--output", yamlPath})
	require.NoError(t, yamlCmd.Execute())
	yamlBytes, err := fileutil.ReadFile(yamlPath)
	require.NoError(t, err)
	var yamlReport AuditReport
	require.NoError(t, yaml.Unmarshal(yamlBytes, &yamlReport))
	assert.Equal(t, jsonReport.Status, yamlReport.Status)
	assert.Equal(t, jsonReport.Summary, yamlReport.Summary)
	assert.Equal(t, len(jsonReport.Findings), len(yamlReport.Findings))
	assert.NotContains(t, string(yamlBytes), "never-display-this-hash")
}

func TestKeystoreAuditCmd_StrictAndFailureExit(t *testing.T) {
	isolateAuditorEnv(t)
	tmpDir, _, _ := setupKeystoreTest(t)
	t.Setenv("ZQK_PROJECT_ROOT", tmpDir)

	// Place in-repo auditor.priv (0600) -> produces a warning
	localKey := qa.DefaultAuditorPrivKeyPath(tmpDir)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(localKey), paths.DirPerm700))
	require.NoError(t, fileutil.WriteFile(localKey, []byte("local-auditor-key"), paths.FilePerm600))

	// Without --strict: warning exits 0
	warnPath := filepath.Join(tmpDir, "warn.json")
	warnCmd := NewKeystoreCmd()
	warnCmd.SetErr(new(bytes.Buffer))
	warnCmd.SetArgs([]string{"audit", "--format", "json", "--output", warnPath})
	require.NoError(t, warnCmd.Execute())
	warnBytes, err := fileutil.ReadFile(warnPath)
	require.NoError(t, err)
	var warnReport AuditReport
	require.NoError(t, json.Unmarshal(warnBytes, &warnReport))
	assert.Equal(t, AuditStatusWarn, warnReport.Status)
	assert.Equal(t, 1, warnReport.Summary.Warn)

	// With --strict: warning returns error AND still writes structured JSON report
	strictPath := filepath.Join(tmpDir, "strict.json")
	strictCmd := NewKeystoreCmd()
	strictCmd.SetErr(new(bytes.Buffer))
	strictCmd.SetArgs([]string{"audit", "--strict", "--format", "json", "--output", strictPath})
	err = strictCmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "keystore security posture audit failed")
	strictBytes, readErr := fileutil.ReadFile(strictPath)
	require.NoError(t, readErr)
	var strictReport AuditReport
	require.NoError(t, json.Unmarshal(strictBytes, &strictReport))
	assert.True(t, strictReport.Strict)
	assert.Equal(t, AuditStatusWarn, strictReport.Status)

	// Invalid --max-age fails immediately
	badAgeCmd := NewKeystoreCmd()
	badAgeCmd.SetOut(new(bytes.Buffer))
	badAgeCmd.SetErr(new(bytes.Buffer))
	badAgeCmd.SetArgs([]string{"audit", "--max-age", "0d"})
	err = badAgeCmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid --max-age")
}
