// Copyright (c) 2026 ZQK Authors.
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package system

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objectidcache"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestCheckLifecycleWALConsistency_StaleCacheSelfHealsAndGenuineMismatchStillFails_Issue2912
// reproduces GH-2912:
//  1. When a stale cache entry points to a retained CAS blob with status "originated" while
//     the live on-disk CAS index + blob and the lifecycle WAL both have status "active",
//     system check performs a fresh direct CAS read, passes with 0 blockers, and updates
//     the stale object-id-cache entry to the live CAS blob path.
//  2. Negative boundary: when the live on-disk CAS blob genuinely diverges from the WAL
//     (disk CAS status "originated" vs WAL status "active"), system check still reports a
//     Tier 1 non-autofixable Lifecycle WAL mismatch blocker.
func TestCheckLifecycleWALConsistency_StaleCacheSelfHealsAndGenuineMismatchStillFails_Issue2912(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ZQK_TEST_ROOT", root)
	objectidcache.StopObjectIDCachePersistForTest("")
	if meta := GetGlobalObjectIDCache().GetMetadata(); meta != nil {
		GetGlobalObjectIDCache().ClearInMemoryCache(meta.ProjectRoot)
	}
	t.Cleanup(func() {
		objectidcache.TeardownObjectIDCacheTestRoot(root)
	})
	defer lifecycle.InvalidateWALStatusCache(root)

	kind := objects.KindSchedulerJob
	kindDir := filepath.Join(root, paths.ProcessDir, "scheduler_jobs")
	if err := fileutil.MkdirAll(kindDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll scheduler_jobs: %v", err)
	}

	wal, err := lifecycle.NewLifecycleEventWAL(root)
	if err != nil {
		t.Fatalf("NewLifecycleEventWAL: %v", err)
	}
	defer func() { _ = wal.Close() }()

	// --- Case 1: Stale cache (originated) vs live disk CAS (active) + WAL (active) ---
	staleJobID := "SCH-2912-STALE-001"
	staleContent := []byte("id: " + staleJobID + "\nkind: scheduler_job\ntitle: Stale Cached Job\nstatus: originated\n")
	staleHash := storage.CalculateSHA256Hash(staleContent)
	stalePath := filepath.Join(kindDir, staleHash+".yaml")
	if err := fileutil.WriteFile(stalePath, staleContent, paths.FilePerm644); err != nil {
		t.Fatalf("write stale CAS blob: %v", err)
	}

	activeContent := []byte("id: " + staleJobID + "\nkind: scheduler_job\ntitle: Stale Cached Job\nstatus: active\n")
	activeHash := storage.CalculateSHA256Hash(activeContent)
	activePath := filepath.Join(kindDir, activeHash+".yaml")
	if err := fileutil.WriteFile(activePath, activeContent, paths.FilePerm644); err != nil {
		t.Fatalf("write active CAS blob: %v", err)
	}

	// On-disk CAS index points to the active blob.
	diskCAS := storage.NewContentAddressableStorage(kindDir, kind)
	if err := diskCAS.GetIndex().SetMapping(staleJobID, activeHash); err != nil {
		t.Fatalf("SetMapping active: %v", err)
	}
	if err := diskCAS.GetIndex().Save(); err != nil {
		t.Fatalf("Save active index: %v", err)
	}

	// WAL records originated -> active.
	if err := wal.Append(&lifecycle.LifecycleEvent{
		EventType:  lifecycle.EventTypeStatusTransition,
		Kind:       kind,
		ID:         staleJobID,
		FromStatus: "originated",
		ToStatus:   "active",
		Ts:         time.Now().UTC(),
	}); err != nil {
		t.Fatalf("Append WAL active transition: %v", err)
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("Sync WAL: %v", err)
	}

	// Seed the global object-id-cache directly with a stale entry pointing to the old "originated" blob.
	if err := GetGlobalObjectIDCache().Update(staleJobID, kind, stalePath); err != nil {
		t.Fatalf("seed stale cache entry: %v", err)
	}
	defer InvalidateObjectIDCache(staleJobID)

	staleParsed := &parser.ParsedObject{ID: staleJobID, Kind: kind, Status: "originated"}
	issues := checkLifecycleWALConsistency(root, staleParsed, kind, staleJobID, kindDir, stalePath, staleContent, nil)
	if len(issues) != 0 {
		t.Fatalf("expected 0 blockers when fresh disk CAS matches WAL, got %+v", issues)
	}

	// For high-volume kinds (scheduler_job), any stale object-id-cache entry must be invalidated
	// so subsequent checks never re-hit the stale path.
	if entry, ok := GetGlobalObjectIDCache().Get(staleJobID); ok && entry != nil {
		t.Fatalf("expected stale high-volume cache entry for %s to be invalidated, got %+v", staleJobID, entry)
	}

	// --- Case 1b: Non-HV kind (goal) with stale object-id-cache heals directly to active CAS path ---
	goalKind := objects.KindGoal
	goalDir := filepath.Join(root, paths.ProcessDir, "goals")
	if err := fileutil.MkdirAll(goalDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll goals: %v", err)
	}
	goalID := "GOAL-2912-STALE-001"
	goalStaleContent := []byte("id: " + goalID + "\nkind: goal\ntitle: Stale Cached Goal\nstatus: originated\n")
	goalStaleHash := storage.CalculateSHA256Hash(goalStaleContent)
	goalStalePath := filepath.Join(goalDir, goalStaleHash+".yaml")
	if err := fileutil.WriteFile(goalStalePath, goalStaleContent, paths.FilePerm644); err != nil {
		t.Fatalf("write stale goal CAS blob: %v", err)
	}
	goalActiveContent := []byte("id: " + goalID + "\nkind: goal\ntitle: Stale Cached Goal\nstatus: active\n")
	goalActiveHash := storage.CalculateSHA256Hash(goalActiveContent)
	goalActivePath := filepath.Join(goalDir, goalActiveHash+".yaml")
	if err := fileutil.WriteFile(goalActivePath, goalActiveContent, paths.FilePerm644); err != nil {
		t.Fatalf("write active goal CAS blob: %v", err)
	}
	goalCAS := storage.NewContentAddressableStorage(goalDir, goalKind)
	if err := goalCAS.GetIndex().SetMapping(goalID, goalActiveHash); err != nil {
		t.Fatalf("SetMapping goal active: %v", err)
	}
	if err := goalCAS.GetIndex().Save(); err != nil {
		t.Fatalf("Save goal active index: %v", err)
	}
	if err := wal.Append(&lifecycle.LifecycleEvent{
		EventType:  lifecycle.EventTypeStatusTransition,
		Kind:       goalKind,
		ID:         goalID,
		FromStatus: "originated",
		ToStatus:   "active",
		Ts:         time.Now().UTC(),
	}); err != nil {
		t.Fatalf("Append WAL goal transition: %v", err)
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("Sync WAL goal: %v", err)
	}
	if err := UpdateObjectIDCache(goalID, goalKind, goalStalePath); err != nil {
		t.Fatalf("UpdateObjectIDCache goal stale seed: %v", err)
	}
	defer InvalidateObjectIDCache(goalID)

	goalStaleParsed := &parser.ParsedObject{ID: goalID, Kind: goalKind, Status: "originated"}
	goalIssues := checkLifecycleWALConsistency(root, goalStaleParsed, goalKind, goalID, goalDir, goalStalePath, goalStaleContent, nil)
	if len(goalIssues) != 0 {
		t.Fatalf("expected 0 blockers when fresh disk CAS matches WAL for goal, got %+v", goalIssues)
	}
	healedEntry, ok := GetGlobalObjectIDCache().Get(goalID)
	if !ok || healedEntry == nil {
		t.Fatalf("expected healed object-id-cache entry for %s", goalID)
	}
	if filepath.Base(healedEntry.FilePath) != filepath.Base(goalActivePath) {
		t.Fatalf("expected object-id-cache to be healed to %q, got %q", filepath.Base(goalActivePath), healedEntry.FilePath)
	}

	// --- Case 2 (Negative boundary): Genuine disk CAS (originated) vs WAL (active) mismatch ---
	genuineJobID := "SCH-2912-GENUINE-001"
	genuineContent := []byte("id: " + genuineJobID + "\nkind: scheduler_job\ntitle: Diverged Job\nstatus: originated\n")
	genuineHash := storage.CalculateSHA256Hash(genuineContent)
	genuinePath := filepath.Join(kindDir, genuineHash+".yaml")
	if err := fileutil.WriteFile(genuinePath, genuineContent, paths.FilePerm644); err != nil {
		t.Fatalf("write genuine diverged CAS blob: %v", err)
	}
	if err := diskCAS.GetIndex().SetMapping(genuineJobID, genuineHash); err != nil {
		t.Fatalf("SetMapping genuine: %v", err)
	}
	if err := diskCAS.GetIndex().Save(); err != nil {
		t.Fatalf("Save genuine index: %v", err)
	}
	if err := wal.Append(&lifecycle.LifecycleEvent{
		EventType:  lifecycle.EventTypeStatusTransition,
		Kind:       kind,
		ID:         genuineJobID,
		FromStatus: "originated",
		ToStatus:   "active",
		Ts:         time.Now().UTC(),
	}); err != nil {
		t.Fatalf("Append WAL genuine transition: %v", err)
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("Sync WAL: %v", err)
	}

	genuineParsed := &parser.ParsedObject{ID: genuineJobID, Kind: kind, Status: "originated"}
	genuineIssues := checkLifecycleWALConsistency(root, genuineParsed, kind, genuineJobID, kindDir, genuinePath, genuineContent, nil)
	if len(genuineIssues) != 1 {
		t.Fatalf("expected 1 Tier 1 WAL mismatch issue for genuine CAS/WAL divergence, got %+v", genuineIssues)
	}
	iss := genuineIssues[0]
	if iss.Tier != 1 || iss.Category != "integrity" || iss.AutoFixable {
		t.Fatalf("expected non-autofixable Tier 1 integrity issue, got %+v", iss)
	}
	if !strings.Contains(iss.Message, lifecycle.WALMismatchMessagePrefix) ||
		!strings.Contains(iss.Message, `"originated"`) ||
		!strings.Contains(iss.Message, `"active"`) {
		t.Fatalf("unexpected WAL mismatch message: %s", iss.Message)
	}
}
