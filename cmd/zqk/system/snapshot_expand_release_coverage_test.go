package system

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/projecttemp"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"gopkg.in/yaml.v3"
)

func runSnapshotExpandCommand(t *testing.T, root string, args ...string) error {
	t.Helper()
	cmd := NewSnapshotExpandCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	cmd.SetArgs(args)
	return cmd.ExecuteContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
}

func TestSnapshotExpandReleaseCoverage_VerifiesShowsAndWritesObjects(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.snapshot.expand",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(project.Root) })
	t.Setenv(zqkenv.ProjectRoot().Name(), project.Root)

	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	objs := []map[string]any{
		{
			objects.FieldKeyID:     "BLI-SNAP-001",
			objects.FieldKeyKind:   objects.KindBacklogItem,
			objects.FieldKeyTitle:  "Snapshot backlog item",
			objects.FieldKeyStatus: "originated",
		},
		{
			objects.FieldKeyID:     "GOAL-SNAP-001",
			objects.FieldKeyKind:   objects.KindGoal,
			objects.FieldKeyTitle:  "Snapshot goal",
			objects.FieldKeyStatus: "originated",
		},
		{
			objects.FieldKeyKind:  objects.KindBacklogItem,
			objects.FieldKeyTitle: "Missing ID",
		},
		{
			objects.FieldKeyID:    "UNK-SNAP-001",
			objects.FieldKeyKind:  "unknown_snapshot_kind",
			objects.FieldKeyTitle: "Unknown kind",
		},
		{
			objects.FieldKeyID:    "NOKIND-SNAP-001",
			objects.FieldKeyTitle: "Missing kind",
		},
	}
	cs, err := storage.CreateCompressedSnapshot(objs, time.Now().UTC(), logger)
	if err != nil {
		t.Fatalf("create snapshot: %v", err)
	}
	snapPath := filepath.Join(project.Root, "coverage.csnap")
	if err := storage.WriteCompressedSnapshot(cs, snapPath); err != nil {
		t.Fatalf("write snapshot: %v", err)
	}

	if err := runSnapshotExpandCommand(t, project.Root, filepath.Join(project.Root, "missing.csnap")); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("missing snapshot error = %v", err)
	}
	corrupt := filepath.Join(project.Root, "corrupt.csnap")
	if err := fileutil.WriteStandardFile(corrupt, []byte("not a snapshot")); err != nil {
		t.Fatal(err)
	}
	if err := runSnapshotExpandCommand(t, project.Root, corrupt); err == nil || !strings.Contains(err.Error(), "failed to read compressed snapshot") {
		t.Errorf("corrupt snapshot error = %v", err)
	}

	if err := runSnapshotExpandCommand(t, project.Root, snapPath, "--verify-only"); err != nil {
		t.Errorf("verify snapshot: %v", err)
	}
	if err := runSnapshotExpandCommand(t, project.Root, snapPath); err != nil {
		t.Errorf("expand summary: %v", err)
	}
	if err := runSnapshotExpandCommand(t, project.Root, snapPath, "--show-object", "0"); err != nil {
		t.Errorf("show object: %v", err)
	}
	if err := runSnapshotExpandCommand(t, project.Root, snapPath, "--show-object", "99"); err == nil || !strings.Contains(err.Error(), "out of range") {
		t.Errorf("out-of-range object error = %v", err)
	}

	outDir := filepath.Join(project.Root, "expanded")
	if err := runSnapshotExpandCommand(t, project.Root, snapPath, "--output-dir", outDir); err != nil {
		t.Fatalf("expand to directory: %v", err)
	}
	for id, kind := range map[string]string{"BLI-SNAP-001": objects.KindBacklogItem, "GOAL-SNAP-001": objects.KindGoal} {
		path := filepath.Join(outDir, objects.GetDirectoryFromKind(kind), id+".yaml")
		data, err := fileutil.ReadFile(path)
		if err != nil {
			t.Errorf("expanded file for %s: %v", id, err)
			continue
		}
		var obj map[string]any
		if err := yaml.Unmarshal(data, &obj); err != nil {
			t.Errorf("parse %s: %v", path, err)
			continue
		}
		if obj[objects.FieldKeyID] != id {
			t.Errorf("%s content id = %v", path, obj[objects.FieldKeyID])
		}
	}
}
