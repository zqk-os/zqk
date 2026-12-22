package system

import (
	"context"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/projecttemp"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestSystemCheckDiscoveryIncludesSchedulerJobsAndAgentInstructions(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.check.scope",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(project.Root) })

	provider, err := storage.NewFileObjectStorageForTest(project.Root)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, project.Root, provider)

	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	jobID := "SCH-scope-discovery"
	if err := provider.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:            jobID,
		objects.FieldKeyKind:          objects.KindSchedulerJob,
		objects.FieldKeyTitle:         "Scope discovery job",
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyJobType:       "cache_prewarm",
		objects.FieldKeyTriggerType:   "timer",
		"schedule_expression":         "*/5 * * * *",
		"category":                    "maintenance",
		"execution_mode":              "reusable",
		"enabled":                     true,
		objects.FieldKeyCreatedAt:     "2030-01-01T00:00:00Z",
		objects.FieldKeyCreatedBy:     "ACC-SYSTEM",
	}); err != nil {
		t.Fatalf("create scheduler job: %v", err)
	}
	instructionID := "AGI-1786000000000000099-scope001"
	if err := provider.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:            instructionID,
		objects.FieldKeyKind:          objects.KindAgentInstruction,
		objects.FieldKeyStatus:        objects.ObjectStatusProposed,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		"instruction":                 "Drive the queued work.",
		objects.FieldKeyCreatedAt:     "2030-01-01T00:00:00Z",
		objects.FieldKeyCreatedBy:     "ACC-SYSTEM",
	}); err != nil {
		t.Fatalf("create agent instruction: %v", err)
	}

	checkCtx := &AsyncCheckContext{ProjectRoot: project.Root, StorageProvider: provider}
	kinds := supplementalSystemCheckKinds(checkCtx)
	files := discoverSupplementalSystemCheckObjects(ctx, checkCtx, provider, kinds)
	found := map[string]string{}
	for _, file := range files {
		found[file.ObjectID] = file.Kind
		if file.Path == "" {
			t.Errorf("%s has no validation path", file.ObjectID)
		}
		if storage.IsEphemeralSystemKind(file.Kind) {
			t.Errorf("supplemental discovery included ephemeral kind %s", file.Kind)
		}
	}
	if found[jobID] != objects.KindSchedulerJob {
		t.Errorf("scheduler job %s missing from system check discovery: %v", jobID, found)
	}
	if found[instructionID] != objects.KindAgentInstruction {
		t.Errorf("agent instruction %s missing from system check discovery: %v", instructionID, found)
	}

	targeted := supplementalSystemCheckKinds(&AsyncCheckContext{TargetKind: objects.KindAuditEvent})
	if len(targeted) != 0 {
		t.Errorf("explicit audit_event check added unrelated kinds: %v", targeted)
	}
}
