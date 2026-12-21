package system

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func runMigrateLegacyCommand(t *testing.T, provider storage.ObjectStorageProvider, args ...string) (string, error) {
	t.Helper()
	root := &cobra.Command{Use: "zqk"}
	root.PersistentFlags().StringP("format", "f", "", "Output format")
	systemCmd := &cobra.Command{Use: "system"}
	migrateCmd := NewMigrateLegacyToStreamCmd()
	// The generated builder does not declare the migration flags that the handler reads.
	for _, flag := range []struct {
		name  string
		usage string
	}{
		{"kind", "Object kind to migrate"},
	} {
		if migrateCmd.Flags().Lookup(flag.name) == nil {
			migrateCmd.Flags().String(flag.name, "", flag.usage)
		}
	}
	for _, name := range []string{"dry-run", "remove-legacy"} {
		if migrateCmd.Flags().Lookup(name) == nil {
			migrateCmd.Flags().Bool(name, false, name)
		}
	}
	systemCmd.AddCommand(migrateCmd)
	root.AddCommand(systemCmd)
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetErr(&buf)
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)
	if provider != nil {
		ctx = cli.WithStorageProvider(ctx, provider)
	}
	root.SetContext(ctx)
	root.SetArgs(append([]string{"system", "migrate"}, args...))
	err := root.Execute()
	return buf.String(), err
}

func legacyKindDir(t *testing.T, root, kind string) string {
	t.Helper()
	dir := objects.GetDirectoryFromKind(kind)
	if dir == "" {
		t.Fatalf("no directory for kind %s", kind)
	}
	return datacell.CellCASPrimaryDir(root, dir)
}

func TestMigrateLegacyToStream_DryRunCountsLegacyFilesWithoutChangingThem(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.migrate.dryrun",
		SeedSchemaPlane: true,
	})
	dir := legacyKindDir(t, project.Root, "audit_event")
	if err := fileutil.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"AUD-LEGACY-001.yaml": "id: AUD-LEGACY-001\nkind: audit_event\n",
		"AUD-LEGACY-002.yaml": "id: AUD-LEGACY-002\nkind: audit_event\n",
		"broken.yaml":         "id: [unterminated\n",
		"noid.yaml":           "kind: audit_event\n",
		"notes.txt":           "ignored\n",
	}
	for name, content := range files {
		if err := fileutil.WriteStandardFile(filepath.Join(dir, name), []byte(content)); err != nil {
			t.Fatal(err)
		}
	}

	out, err := runMigrateLegacyCommand(t, project.FileStorage, "--kind", "audit_event", "--dry-run", "--format", "json")
	if err != nil {
		t.Fatalf("dry-run migration failed: %v\n%s", err, out)
	}
	var result migrateLegacyToStreamResult
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &result); err != nil {
		t.Fatalf("dry-run output is not JSON: %v\n%s", err, out)
	}
	if result.Kind != "audit_event" || !result.DryRun || result.Migrated != 2 || result.Errors != 2 {
		t.Errorf("dry-run result = %+v", result)
	}
	joined := strings.Join(result.ErrorMessages, "\n")
	if !strings.Contains(joined, "unmarshal") || !strings.Contains(joined, "missing or invalid id") {
		t.Errorf("dry-run error messages = %v", result.ErrorMessages)
	}
	for name := range files {
		if _, err := fileutil.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("dry run removed %s: %v", name, err)
		}
	}
}

func TestMigrateLegacyToStream_MigratesAndRemovesLegacyFiles(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.migrate.apply",
		SeedSchemaPlane: true,
	})
	dir := legacyKindDir(t, project.Root, "audit_event")
	if err := fileutil.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(dir, "AUD-LEGACY-010.yaml")
	if err := fileutil.WriteStandardFile(legacy, []byte("id: AUD-LEGACY-010\nkind: audit_event\ntitle: Legacy audit event\n")); err != nil {
		t.Fatal(err)
	}

	out, err := runMigrateLegacyCommand(t, project.FileStorage, "--kind", "audit_event", "--remove-legacy")
	if err != nil {
		t.Fatalf("migration failed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "kind: audit_event") || !strings.Contains(out, "dry_run: false") {
		t.Errorf("migration text output = %s", out)
	}

	obj, readErr := project.FileStorage.Read(context.Background(), pkgctx.NewSystemSecurityContext(), "AUD-LEGACY-010")
	if strings.Contains(out, "migrated: 1") {
		if readErr != nil {
			t.Errorf("migrated object is not readable: %v", readErr)
		} else if obj[objects.FieldKeyID] != "AUD-LEGACY-010" {
			t.Errorf("migrated object = %#v", obj)
		}
		if _, statErr := fileutil.Stat(legacy); statErr == nil {
			t.Error("--remove-legacy should remove the migrated legacy file")
		}
	} else if !strings.Contains(out, "errors: 1") {
		t.Errorf("migration neither migrated nor reported an error:\n%s", out)
	}

	again, err := runMigrateLegacyCommand(t, project.FileStorage, "--kind", "audit_event")
	if err != nil {
		t.Fatalf("second migration failed: %v\n%s", err, again)
	}
	if !strings.Contains(again, "kind: audit_event") {
		t.Errorf("second migration output = %s", again)
	}
}

func TestMigrateLegacyToStream_RejectsUnsupportedKindsAndReportsMissingDirectory(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.migrate.errors",
		SeedSchemaPlane: true,
	})

	out, err := runMigrateLegacyCommand(t, project.FileStorage, "--kind", "backlog_item")
	if err == nil || !strings.Contains(err.Error(), "is not stream-backed") {
		t.Errorf("non-stream kind error = %v\n%s", err, out)
	}

	if _, err := runMigrateLegacyCommand(t, project.FileStorage, "--kind", "kind_that_does_not_exist"); err == nil {
		t.Error("unknown kind should fail")
	}

	if _, err := runMigrateLegacyCommand(t, project.FileStorage); err == nil {
		t.Error("missing required --kind should fail")
	}

	dir := legacyKindDir(t, project.Root, "command_metric")
	if _, statErr := fileutil.Stat(dir); statErr == nil {
		if err := fileutil.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	out, err = runMigrateLegacyCommand(t, project.FileStorage, "--kind", "command_metric", "--format", "yaml")
	if err != nil {
		t.Fatalf("missing directory should be reported as nothing to migrate: %v\n%s", err, out)
	}
	if !strings.Contains(out, "kind: command_metric") || !strings.Contains(out, "migrated: 0") {
		t.Errorf("missing directory output = %s", out)
	}
}

func TestOutputMigrateLegacyResult_TextIncludesRemovedFilesAndErrors(t *testing.T) {
	var buf bytes.Buffer
	cmd := &cobra.Command{Use: "migrate"}
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	err := outputMigrateLegacyResult(cmd, migrateLegacyToStreamResult{
		Kind:          "audit_event",
		Migrated:      3,
		FilesRemoved:  2,
		Errors:        1,
		ErrorMessages: []string{"AUD-1: invalid"},
	})
	if err != nil {
		t.Fatalf("output failed: %v", err)
	}
	for _, want := range []string{"migrated: 3", "files_removed: 2", "errors: 1", "  - AUD-1: invalid"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("output missing %q:\n%s", want, buf.String())
		}
	}
}
