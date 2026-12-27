package system

import (
	"context"
	"maps"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/projecttemp"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// cov85InitListScope names the provider List scope parameter so the fake can satisfy
// storage.ObjectStorageProvider; it is the same type as storage.StorageContext.
type cov85InitListScope = storage.StorageContext

// cov85InitFakeStore is an in-memory provider for the seeding paths.
// Methods outside List/Read/Create/Update are deliberately unimplemented.
type cov85InitFakeStore struct {
	storage.ObjectStorageProvider
	objs       map[string]map[string]any
	listErr    error
	createErrs map[string]error
}

func newCov85InitFakeStore(seed ...map[string]any) *cov85InitFakeStore {
	s := &cov85InitFakeStore{objs: map[string]map[string]any{}, createErrs: map[string]error{}}
	for _, obj := range seed {
		s.objs[objects.GetString(obj, objects.FieldKeyID)] = obj
	}
	return s
}

func (s *cov85InitFakeStore) List(_ context.Context, _ *pkgctx.SecurityContext, _ *cov85InitListScope, filter storage.ListFilter) (*storage.QueryResult, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	var out []map[string]any
	for _, obj := range s.objs {
		if filter.Kind != "" && objects.GetString(obj, objects.FieldKeyKind) != filter.Kind {
			continue
		}
		if cov85InitMatchesFilters(obj, filter.Filters) {
			out = append(out, obj)
		}
	}
	return &storage.QueryResult{Objects: out}, nil
}

func cov85InitMatchesFilters(obj map[string]any, filters map[string]any) bool {
	for key, want := range filters {
		if got, ok := obj[key]; !ok || got != want {
			return false
		}
	}
	return true
}

func (s *cov85InitFakeStore) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	obj, ok := s.objs[id]
	if !ok {
		return nil, storage.ErrObjectNotFound
	}
	return maps.Clone(obj), nil
}

func (s *cov85InitFakeStore) Create(_ context.Context, _ *pkgctx.SecurityContext, obj map[string]any) error {
	id := objects.GetString(obj, objects.FieldKeyID)
	if err := s.createErrs[id]; err != nil {
		return err
	}
	s.objs[id] = maps.Clone(obj)
	return nil
}

func (s *cov85InitFakeStore) Update(_ context.Context, _ *pkgctx.SecurityContext, id string, updates map[string]any) error {
	obj, ok := s.objs[id]
	if !ok {
		return storage.ErrObjectNotFound
	}
	maps.Copy(obj, updates)
	return nil
}

// cov85InitProject binds an isolated temp project as both test and project root and
// tears down storage, caches, and daemons it may start.
func cov85InitProject(t *testing.T, kind string) string {
	t.Helper()
	return cov85InitBindProject(t, kind, true)
}

// cov85InitSeededProject is cov85InitProject with the schema plane (specs, lifecycles,
// traits, configs) copied in so real storage can validate and persist objects.
func cov85InitSeededProject(t *testing.T, kind string) string {
	t.Helper()
	return cov85InitBindProject(t, kind, false)
}

func cov85InitBindProject(t *testing.T, kind string, skipSetup bool) string {
	t.Helper()
	isolateSystemTestHostEnv(t)
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:                     kind,
		SkipSetupTestEnvironment: skipSetup,
		SeedSchemaPlane:          !skipSetup,
		SkipFileStorage:          true,
	})
	registerInitTestCleanup(t, proj.Root)
	t.Cleanup(func() {
		if err := projecttemp.RunIsolatedRootStrip(proj.Root); err != nil {
			t.Logf("strip isolated root %s: %v", proj.Root, err)
		}
	})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)
	return proj.Root
}

// cov85InitUnboundRoots clears project/test root env and moves into an empty directory so
// root discovery falls back to the working directory.
func cov85InitUnboundRoots(t *testing.T) string {
	t.Helper()
	isolateSystemTestHostEnv(t)
	t.Setenv(zqkenv.TestRoot().Name(), "")
	dir := t.TempDir()
	t.Chdir(dir)
	return dir
}

// cov85InitClearCacheOperationHandler removes the process-wide cache handler for one test so
// seeding installs its own, then restores the previous handler.
func cov85InitClearCacheOperationHandler(t *testing.T) {
	t.Helper()
	prev := storage.GetCacheOperationHandler()
	storage.SetCacheOperationHandler(nil)
	t.Cleanup(func() { storage.SetCacheOperationHandler(prev) })
}

func cov85InitWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := fileutil.WriteStandardFile(path, []byte(content)); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func cov85InitMkdir(t *testing.T, dir string) {
	t.Helper()
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
}

func cov85InitReadFile(t *testing.T, path string) string {
	t.Helper()
	data, err := fileutil.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func cov85InitAssertContains(t *testing.T, got string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(got, want) {
			t.Errorf("output missing %q:\n%s", want, got)
		}
	}
}

func cov85InitLogger() logging.Logger {
	return logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
}
