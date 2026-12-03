package storage

import (
	"context"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// TestFileObjectStorage_OutOfProcessMutationsRefreshListCountRead verifies GH-1403:
// a long-running storage instance (such as zqk mcp serve) immediately sees objects
// created, updated/promoted, and deleted by an independent storage instance (out-of-process CLI),
// and Count() and List() always agree with each other even inside mcpListCacheTTL.
func TestFileObjectStorage_OutOfProcessMutationsRefreshListCountRead(t *testing.T) {
	t.Setenv(zqkenv.MCPAccountID().Name(), "ACC-test-gh1403")
	InvalidateListCache()
	defer InvalidateListCache()

	projectRoot := t.TempDir()
	t.Setenv(zqkenv.TestRoot().Name(), projectRoot)
	t.Cleanup(func() {
		if err := RunProjectTestTeardown(TempProjectTeardown(projectRoot, nil)); err != nil {
			t.Logf("project test teardown: %v", err)
		}
	})
	setupTestRootLikeSetupTestEnvironmentWithSpecsOrSkip(t, projectRoot)

	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.NewStorageContext()

	// Storage #1: simulates long-running `zqk mcp serve`.
	serverStore, err := NewFileObjectStorageForTest(projectRoot)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest(server): %v", err)
	}
	// Storage #2: simulates an independent out-of-process CLI invocation.
	cliStore, err := NewFileObjectStorageForTest(projectRoot)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest(cli): %v", err)
	}

	// Step 1: Seed initial state via serverStore (post-membrane CAS status=planned + description) and warm both CAS index + list cache.
	obj1 := minimalBacklogItemForWriteBehind("BLI-14031")
	obj1[objects.FieldKeyTitle] = "Initial BLI"
	obj1[objects.FieldKeyDescription] = "Initial post-membrane backlog item for GH-1403"
	obj1[objects.FieldKeyStatus] = objects.ObjectStatusPlanned
	if err := serverStore.Create(ctx, secCtx, obj1); err != nil {
		t.Fatalf("serverStore.Create(BLI-14031): %v", err)
	}

	listFilter := ListFilter{Kind: "backlog_item", Limit: 100}
	countFilter := ListFilter{Kind: "backlog_item"}

	c0, err := serverStore.Count(ctx, secCtx, countFilter)
	if err != nil {
		t.Fatalf("initial Count: %v", err)
	}
	l0, err := serverStore.List(ctx, secCtx, storageCtx, listFilter)
	if err != nil {
		t.Fatalf("initial List: %v", err)
	}
	if c0 != 1 || len(l0.Objects) != 1 {
		t.Fatalf("expected initial count=1 list=1, got count=%d list=%d", c0, len(l0.Objects))
	}

	// Also prime a negative miss on BLI-14032 in serverStore before out-of-process creation.
	if _, err := serverStore.Read(ctx, secCtx, "BLI-14032"); err == nil {
		t.Fatalf("expected BLI-14032 not found before creation")
	}

	// Step 2: Out-of-process CLI creates BLI-14032 and updates/promotes BLI-14031.
	obj2 := minimalBacklogItemForWriteBehind("BLI-14032")
	obj2[objects.FieldKeyTitle] = "Created Out Of Process"
	obj2[objects.FieldKeyDescription] = "Out-of-process post-membrane backlog item for GH-1403"
	obj2[objects.FieldKeyStatus] = objects.ObjectStatusPlanned
	if err := cliStore.Create(ctx, secCtx, obj2); err != nil {
		t.Fatalf("cliStore.Create(BLI-14032): %v", err)
	}
	obj1Updated := map[string]any{
		objects.FieldKeyTitle:       "Initial BLI Updated Out Of Process",
		objects.FieldKeyDescription: "Updated out-of-process backlog item for GH-1403",
	}
	if err := cliStore.Update(ctx, secCtx, "BLI-14031", obj1Updated); err != nil {
		t.Fatalf("cliStore.Update(BLI-14031): %v", err)
	}

	// Step 3: Immediately query the SAME serverStore (well within mcpListCacheTTL).
	c1, err := serverStore.Count(ctx, secCtx, countFilter)
	if err != nil {
		t.Fatalf("Count after out-of-process create/update: %v", err)
	}
	l1, err := serverStore.List(ctx, secCtx, storageCtx, listFilter)
	if err != nil {
		t.Fatalf("List after out-of-process create/update: %v", err)
	}
	if c1 != 2 || len(l1.Objects) != 2 {
		t.Fatalf("expected count=2 list=2 after out-of-process create, got count=%d list=%d", c1, len(l1.Objects))
	}
	if c1 != len(l1.Objects) {
		t.Fatalf("count (%d) and list (%d) disagreed", c1, len(l1.Objects))
	}

	// Verify Read sees both the newly created object (clearing negativeMisses) and the updated title.
	got1, err := serverStore.Read(ctx, secCtx, "BLI-14031")
	if err != nil {
		t.Fatalf("Read(BLI-14031) after update: %v", err)
	}
	if got1[objects.FieldKeyTitle] != "Initial BLI Updated Out Of Process" {
		t.Fatalf("expected BLI-14031 updated title, got %v", got1[objects.FieldKeyTitle])
	}
	got2, err := serverStore.Read(ctx, secCtx, "BLI-14032")
	if err != nil {
		t.Fatalf("Read(BLI-14032) after out-of-process create: %v", err)
	}
	if got2[objects.FieldKeyTitle] != "Created Out Of Process" {
		t.Fatalf("expected BLI-14032 title='Created Out Of Process', got %v", got2[objects.FieldKeyTitle])
	}

	// Step 4: Out-of-process CLI deletes BLI-14032.
	if err := cliStore.Delete(WithTestHardDelete(ctx), secCtx, "BLI-14032", true); err != nil {
		t.Fatalf("cliStore.Delete(BLI-14032): %v", err)
	}

	c2, err := serverStore.Count(ctx, secCtx, countFilter)
	if err != nil {
		t.Fatalf("Count after out-of-process delete: %v", err)
	}
	l2, err := serverStore.List(ctx, secCtx, storageCtx, listFilter)
	if err != nil {
		t.Fatalf("List after out-of-process delete: %v", err)
	}
	if c2 != 1 || len(l2.Objects) != 1 {
		t.Fatalf("expected count=1 list=1 after out-of-process delete, got count=%d list=%d", c2, len(l2.Objects))
	}
	if _, err := serverStore.Read(ctx, secCtx, "BLI-14032"); err == nil {
		t.Fatalf("expected BLI-14032 not found after out-of-process delete")
	}
}
