package system

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type systemWave2FakeCAS struct {
	idx         *storage.IDIndex
	filePath    string
	filePathErr error
	createErr   error
	hash        string
	hashErr     error
}

func (f *systemWave2FakeCAS) GetIndex() *storage.IDIndex { return f.idx }
func (f *systemWave2FakeCAS) GetFilePathForID(string) (string, error) {
	return f.filePath, f.filePathErr
}
func (f *systemWave2FakeCAS) Create(string, []byte, ...string) error { return f.createErr }
func (f *systemWave2FakeCAS) GetHashForID(string) (string, error)    { return f.hash, f.hashErr }

func newWave2AutoFixGoalDir(t *testing.T) (logging.Logger, string, string) {
	t.Helper()
	logger := logging.GetLoggerFromProfile(systemProfileSystem)
	root := t.TempDir()
	kindDir := filepath.Join(datacell.ProcessPrimaryDir(root), objects.GetDirectoryFromKind(objects.KindGoal))
	return logger, root, kindDir
}

func TestWave2SystemAutoFixCAS_RemoveOldScanLocateAndStaleCleanup(t *testing.T) {
	logger, root, kindDir := newWave2AutoFixGoalDir(t)
	bucketDir := filepath.Join(kindDir, "ab")
	if err := fileutil.MkdirAll(bucketDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir bucket: %v", err)
	}
	oldFile := filepath.Join(kindDir, "GOAL-1.yaml")
	newFile := filepath.Join(kindDir, strings.Repeat("a", 64)+".yaml")
	content := []byte("id: GOAL-1\nkind: goal\ntitle: Demo\n")
	if err := fileutil.WriteFile(oldFile, content, 0600); err != nil {
		t.Fatalf("write oldFile: %v", err)
	}

	// removeOldKindFileIfCASReplacementExists: empty/equal, missing replacement, outside kindDir, valid removal
	removeOldKindFileIfCASReplacementExists(logger, "GOAL-1", "", newFile, kindDir)
	removeOldKindFileIfCASReplacementExists(logger, "GOAL-1", oldFile, oldFile, kindDir)
	removeOldKindFileIfCASReplacementExists(logger, "GOAL-1", oldFile, newFile, kindDir)
	if !fileutil.Exists(oldFile) {
		t.Fatal("oldFile must not be removed when replacement is missing")
	}
	if err := fileutil.WriteFile(newFile, content, 0600); err != nil {
		t.Fatalf("write newFile: %v", err)
	}
	outsideFile := filepath.Join(root, "outside.yaml")
	if err := fileutil.WriteFile(outsideFile, content, 0600); err != nil {
		t.Fatalf("write outsideFile: %v", err)
	}
	removeOldKindFileIfCASReplacementExists(logger, "GOAL-1", outsideFile, newFile, kindDir)
	if !fileutil.Exists(outsideFile) {
		t.Fatal("outsideFile must not be removed")
	}
	removeOldKindFileIfCASReplacementExists(logger, "GOAL-1", oldFile, newFile, kindDir)
	if fileutil.Exists(oldFile) {
		t.Fatal("expected oldFile removed once replacement exists")
	}
	if !isHashBasedCASFilename(newFile) || isHashBasedCASFilename(oldFile) {
		t.Fatal("unexpected isHashBasedCASFilename result")
	}

	// scanCASBucketDirsForObject + locateMissingCASObjectFile + cleanupMissingCASIndexEntry
	if _, _, ok := scanCASBucketDirsForObject(filepath.Join(root, "missing"), "GOAL-1"); ok {
		t.Fatal("expected false for missing kindDir")
	}
	bucketFile := filepath.Join(bucketDir, "item.yaml")
	if err := fileutil.WriteFile(bucketFile, content, 0600); err != nil {
		t.Fatalf("write bucketFile: %v", err)
	}
	if foundPath, data, ok := scanCASBucketDirsForObject(kindDir, "GOAL-1"); !ok || foundPath != bucketFile || len(data) == 0 {
		t.Fatalf("scanCASBucketDirsForObject failed: ok=%v path=%q", ok, foundPath)
	}
	fixCtx := &AutoFixContext{Ctx: cli.ContextForProjectRoot(root), Obj: &parser.ParsedObject{ID: "GOAL-1"}, Logger: logger}
	if _, ok := locateMissingCASObjectFile(root, fixCtx, "unknown_kind_xyz"); ok {
		t.Fatal("expected false for unknown kind")
	}
	if data, ok := locateMissingCASObjectFile(root, fixCtx, objects.KindGoal); !ok || len(data) == 0 {
		t.Fatal("expected locateMissingCASObjectFile to find bucket file")
	}
	fixCtxMissing := &AutoFixContext{Ctx: cli.ContextForProjectRoot(root), Obj: &parser.ParsedObject{ID: "GOAL-NONE"}, Logger: logger}
	if ok, msg := cleanupMissingCASIndexEntry(root, fixCtxMissing, objects.KindGoal); !ok || !strings.Contains(msg, "Skipped") {
		t.Fatalf("unexpected cleanupMissingCASIndexEntry: ok=%v msg=%q", ok, msg)
	}
}

func TestWave2SystemAutoFixCAS_IndexMigrateAndDriftErrorPaths(t *testing.T) {
	logger, root, kindDir := newWave2AutoFixGoalDir(t)
	if err := fileutil.MkdirAll(kindDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir kindDir: %v", err)
	}
	content := []byte("id: GOAL-9\nkind: goal\ntitle: Migrate\n")
	sum := sha256.Sum256(content)
	hash := hex.EncodeToString(sum[:])
	srcPath := filepath.Join(kindDir, "GOAL-9.yaml")
	if err := fileutil.WriteFile(srcPath, content, 0600); err != nil {
		t.Fatalf("write srcPath: %v", err)
	}
	fixCtx := &AutoFixContext{Ctx: cli.ContextForProjectRoot(root), Obj: &parser.ParsedObject{ID: "GOAL-9"}, FilePath: srcPath, Logger: logger}

	// removeStaleCASIndexEntry (nil index) + readFileForCASIndexing (fallback + miss)
	if ok, msg := removeStaleCASIndexEntry(fixCtx, &systemWave2FakeCAS{}, objects.KindGoal, "GOAL-9"); !ok || !strings.Contains(msg, "stale index") {
		t.Fatalf("unexpected removeStaleCASIndexEntry: ok=%v msg=%q", ok, msg)
	}
	missCtx := &AutoFixContext{Ctx: fixCtx.Ctx, Obj: fixCtx.Obj, FilePath: filepath.Join(root, "nope.yaml"), Logger: logger}
	if _, ok := readFileForCASIndexing(missCtx, &systemWave2FakeCAS{filePathErr: errors.New("miss")}); ok {
		t.Fatal("expected readFileForCASIndexing to fail when both paths missing")
	}
	if data, ok := readFileForCASIndexing(missCtx, &systemWave2FakeCAS{filePath: srcPath}); !ok || len(data) == 0 {
		t.Fatal("expected readFileForCASIndexing fallback to succeed")
	}

	// migrateIDBasedFileToCAS: already-exists + create error + happy path
	if ok, msg := migrateIDBasedFileToCAS(fixCtx, &systemWave2FakeCAS{createErr: errors.New("already exists"), hash: hash}, objects.KindGoal, kindDir, content); !ok || !strings.Contains(msg, "already exists in CAS") {
		t.Fatalf("expected already-exists success, got ok=%v msg=%q", ok, msg)
	}
	if ok, msg := migrateIDBasedFileToCAS(fixCtx, &systemWave2FakeCAS{createErr: errors.New("disk full")}, objects.KindGoal, kindDir, content); ok || msg != "" {
		t.Fatalf("expected create error to fail migration, got ok=%v msg=%q", ok, msg)
	}
	if ok, msg := migrateIDBasedFileToCAS(fixCtx, &systemWave2FakeCAS{hash: hash}, objects.KindGoal, kindDir, content); !ok || !strings.Contains(msg, "Migrated") {
		t.Fatalf("expected happy-path migration, got ok=%v msg=%q", ok, msg)
	}

	// indexExistingHashBasedCASFile with unsupported fake handle exercises enqueue error branch
	if ok, msg := indexExistingHashBasedCASFile(fixCtx, &systemWave2FakeCAS{}, objects.KindGoal, strings.Repeat("b", 64), hash); ok || msg != "" {
		t.Fatalf("expected enqueue error for non-CAS handle, got ok=%v msg=%q", ok, msg)
	}
	// fixCASIndexOutOfSync & fixCASMissingHash empty-file and missing-file guard branches
	emptyPath := filepath.Join(kindDir, "empty.yaml")
	if err := fileutil.WriteFile(emptyPath, nil, 0600); err != nil {
		t.Fatalf("write emptyPath: %v", err)
	}
	emptyCtx := &AutoFixContext{Ctx: fixCtx.Ctx, Obj: &parser.ParsedObject{ID: "GOAL-EMPTY"}, FilePath: emptyPath, Logger: logger}
	if ok, msg := fixCASIndexOutOfSync(emptyCtx, objects.KindGoal, nil); ok || msg != "" {
		t.Fatalf("expected false for empty file in fixCASIndexOutOfSync, got ok=%v msg=%q", ok, msg)
	}
	if ok, msg := fixCASMissingHash(emptyCtx, objects.KindGoal, nil); ok || msg != "" {
		t.Fatalf("expected false for empty file in fixCASMissingHash, got ok=%v msg=%q", ok, msg)
	}
	if casFromStorageProvider(nil, objects.KindGoal) != nil {
		t.Fatal("expected nil CAS for nil storage provider")
	}
}

func TestWave2SystemCheckReferencesHelpers_ParseExtractAndCachePaths(t *testing.T) {
	root := t.TempDir()
	obj := &parser.ParsedObject{
		ID:         "REQ-1",
		Properties: map[string]any{"goal_refs": []any{"GOAL-1"}, "branch_ref": "main"},
	}
	refCtx := initializeReferenceCheckContext(cli.ContextForProjectRoot(root), obj, objects.KindRequirement, nil)
	if refCtx == nil || len(refCtx.RefFields) == 0 {
		t.Fatal("expected non-empty ReferenceCheckContext")
	}
	if !shouldSkipReferenceField(objects.KindRequirement, "commit_refs") ||
		!shouldSkipReferenceField(objects.KindRequirement, objects.FieldKeyBranchRef) ||
		!shouldSkipReferenceField(objects.KindChangeJournalEntry, "object_ref") ||
		shouldSkipReferenceField(objects.KindRequirement, "goal_refs") {
		t.Fatal("unexpected shouldSkipReferenceField behavior")
	}
	if !isReferencePlaceholder("TBD") || !isReferencePlaceholder("  ") || isReferencePlaceholder("GOAL-1") {
		t.Fatal("unexpected isReferencePlaceholder behavior")
	}
	if got := extractReferenceIDs("GOAL-1"); len(got) != 1 || got[0] != "GOAL-1" {
		t.Fatalf("unexpected string extract: %v", got)
	}
	if got := extractReferenceIDs([]any{"GOAL-1", "", 123}); len(got) != 1 {
		t.Fatalf("unexpected []any extract: %v", got)
	}
	if got := extractReferenceIDs([]string{"A", "B"}); len(got) != 2 {
		t.Fatalf("unexpected []string extract: %v", got)
	}

	// parseReferenceID & getCacheKeyForReference
	if k, id := parseReferenceID("account:ACC-1"); k != objects.KindAccount || id != "ACC-1" {
		t.Fatalf("unexpected account ref parse: %q %q", k, id)
	}
	if k, id := parseReferenceID("domain:organizational:department:DEP-1"); k != "department" || id != "DEP-1" {
		t.Fatalf("unexpected org domain ref parse: %q %q", k, id)
	}
	if k, id := parseReferenceID("goal:GOAL-1"); k != objects.KindGoal || id != "GOAL-1" {
		t.Fatalf("unexpected colon ref parse: %q %q", k, id)
	}
	if getCacheKeyForReference("ACC-1", "x") != "ACC-1" || getCacheKeyForReference("account:alice", "alice") != "account:alice" || getCacheKeyForReference("GOAL-1", "GOAL-1") != "GOAL-1" {
		t.Fatal("unexpected getCacheKeyForReference")
	}

	// validateReferenceWithCache: unknown kind, well-known account, kind mismatch, valid cache hit
	cache := NewObjectIDCache()
	cache.Set("GOAL-1", &ObjectIDCacheEntry{ID: "GOAL-1", Kind: objects.KindGoal, FilePath: filepath.Join(root, "g1.yaml"), Exists: true})
	cache.Set("GOAL-BAD", &ObjectIDCacheEntry{ID: "GOAL-BAD", Kind: objects.KindRequirement, FilePath: filepath.Join(root, "r1.yaml"), Exists: true})
	if iss := validateReferenceWithCache(refCtx, "UNKNOWN-999", "goal_refs", cache); len(iss) != 1 || iss[0].Tier != 2 {
		t.Fatalf("expected unknown-kind issue, got %+v", iss)
	}
	if iss := validateReferenceWithCache(refCtx, "ACC-SYSTEM", "created_by", cache); len(iss) != 0 {
		t.Fatalf("expected well-known ACC-SYSTEM to pass, got %+v", iss)
	}
	if iss := validateReferenceWithCache(refCtx, "GOAL-BAD", "goal_refs", cache); len(iss) != 1 || !strings.Contains(iss[0].Message, "inferred kind") {
		t.Fatalf("expected kind mismatch issue, got %+v", iss)
	}
	if iss := validateReferenceWithCache(refCtx, "GOAL-1", "goal_refs", cache); len(iss) != 0 {
		t.Fatalf("expected valid cache hit to pass, got %+v", iss)
	}
}
