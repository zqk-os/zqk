package docman

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingDocStorage struct {
	*mockDocStorageProvider
	onCreate func() error
	onUpdate func() error
}

func (f *failingDocStorage) Create(ctx context.Context, sec *pkgctx.SecurityContext, obj map[string]any) error {
	if f.onCreate != nil {
		return f.onCreate()
	}
	return f.mockDocStorageProvider.Create(ctx, sec, obj)
}

func (f *failingDocStorage) Update(ctx context.Context, sec *pkgctx.SecurityContext, id string, obj map[string]any) error {
	if f.onUpdate != nil {
		return f.onUpdate()
	}
	return f.mockDocStorageProvider.Update(ctx, sec, id, obj)
}

func TestDiscovererBoundaryPaths(t *testing.T) {
	t.Parallel()

	missingRoot := filepath.Join(t.TempDir(), "does-not-exist")
	files, err := NewDiscoverer(missingRoot).Discover()
	if err != nil || len(files) != 0 {
		t.Fatalf("Discover(missingRoot) = (%v, %v), want empty nil", files, err)
	}

	root := t.TempDir()
	guidesDir := filepath.Join(root, "docs", "guides")
	if err := fileutil.MkdirAll(guidesDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	// Regular file whose basename matches an excluded segment ("archive").
	if err := fileutil.WriteFile(filepath.Join(guidesDir, "archive"), []byte("ignored"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	// Broken symlink inside docs/ should be skipped gracefully.
	if err := fileutil.Symlink(filepath.Join(root, "docs", "no-such-target.md"), filepath.Join(guidesDir, "broken.md")); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(guidesDir, "valid.md"), []byte("# Valid\n\nBody.\n"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}

	discovered, err := NewDiscoverer(root).Discover()
	if err != nil {
		t.Fatalf("Discover failed: %v", err)
	}
	if len(discovered) != 1 || discovered[0].RelPath != "docs/guides/valid.md" {
		t.Fatalf("unexpected discovered files: %+v", discovered)
	}
}

func TestRegistryPathResolutionAndCancelBoundaries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	mock := newMockDocStorageProvider()
	if _, _, err := NewRegistry(mock, "   ").RegisterPaths(ctx, "debug", []string{"docs/a.md"}, true); err == nil {
		t.Fatal("expected error for blank projectRoot")
	}

	missingRoot := filepath.Join(t.TempDir(), "missing-root")
	if _, _, err := NewRegistry(mock, missingRoot).RegisterPaths(ctx, "debug", []string{"docs/a.md"}, true); err == nil {
		t.Fatal("expected error for nonexistent projectRoot")
	}

	base := t.TempDir()
	realRoot := filepath.Join(base, "real-root")
	linkRoot := filepath.Join(base, "link-root")
	docAbs := filepath.Join(realRoot, "docs", "spec.md")
	if err := fileutil.MkdirAll(filepath.Dir(docAbs), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(docAbs, []byte("# Spec\n\nDetails.\n"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.Symlink(realRoot, linkRoot); err != nil {
		t.Fatal(err)
	}
	realResolved, err := filepath.EvalSymlinks(docAbs)
	if err != nil {
		t.Fatal(err)
	}
	regCount, skipCount, err := NewRegistry(mock, linkRoot).RegisterPaths(ctx, "debug", []string{realResolved}, true)
	if err != nil || regCount != 1 || skipCount != 0 {
		t.Fatalf("RegisterPaths via symlinked root = (%d, %d, %v), want (1, 0, nil)", regCount, skipCount, err)
	}

	cancelCtx, cancel := context.WithCancel(ctx)
	failStore := &failingDocStorage{
		mockDocStorageProvider: newMockDocStorageProvider(),
		onCreate: func() error {
			cancel()
			return errors.New("canceled during create")
		},
	}
	_, _, err = NewRegistry(failStore, realRoot).RegisterPaths(cancelCtx, "debug", []string{"docs/spec.md"}, false)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from RegisterPaths, got: %v", err)
	}
}

func TestRegisterShippedDocsFactoryAndCancelErrors(t *testing.T) {
	orig := defaultStorageFactoryProvider
	t.Cleanup(func() { defaultStorageFactoryProvider = orig })

	logger := logging.GetLoggerFromProfile("debug")
	root := t.TempDir()

	defaultStorageFactoryProvider = func(_ context.Context, _ string) (*storage.StorageFactory, error) {
		return nil, errors.New("factory unavailable")
	}
	if _, _, err := RegisterShippedDocs(context.Background(), root, logger); err == nil || !strings.Contains(err.Error(), "factory unavailable") {
		t.Fatalf("expected storage factory error, got: %v", err)
	}

	archDoc := filepath.Join(root, "docs", "architecture", "sample.md")
	if err := fileutil.MkdirAll(filepath.Dir(archDoc), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(archDoc, []byte("# Sample\n\nBody.\n"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defaultStorageFactoryProvider = func(fctx context.Context, projRoot string) (*storage.StorageFactory, error) {
		factory, err := orig(fctx, projRoot)
		cancel()
		return factory, err
	}
	if _, _, err := RegisterShippedDocs(ctx, root, logger); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from RegisterShippedDocs, got: %v", err)
	}
}

func TestVerifierBoundaryCases(t *testing.T) {
	t.Parallel()

	if got := normalizeTargetPaths([]string{" , , "}); got != nil {
		t.Fatalf("normalizeTargetPaths(blank) = %v, want nil", got)
	}

	hasMissing, hasTargetMissing, hasDrift, hasUnsealed := classifyDocViolations([]storage.DocIntegrityViolation{
		{Code: storage.DocIntegrityCodeTargetUnreadable},
	})
	if !hasMissing || hasTargetMissing || hasDrift || hasUnsealed {
		t.Fatalf("unexpected classifyDocViolations for unreadable: missing=%v targetMissing=%v drift=%v unsealed=%v",
			hasMissing, hasTargetMissing, hasDrift, hasUnsealed)
	}

	root := t.TempDir()
	failStore := &failingDocStorage{
		mockDocStorageProvider: newMockDocStorageProvider(),
		onUpdate:               func() error { return errors.New("update refused") },
	}
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	logger := logging.GetLoggerFromProfile("debug")
	verifier := NewVerifier(failStore, root)

	res := &VerificationResult{}
	if ok := verifier.archiveMissingDocEntry(ctx, secCtx, logger, "DOC-900", "docs/missing.md", false, res); ok {
		t.Fatal("expected archiveMissingDocEntry to return false on update error")
	}

	if ok := verifier.autoSealDocEntry(ctx, secCtx, logger, "DOC-901", "../outside.md", res); ok {
		t.Fatal("expected autoSealDocEntry to refuse escaping path")
	}

	if ok := verifier.autoSealDocEntry(ctx, secCtx, logger, "DOC-902", "docs/missing.md", res); ok {
		t.Fatal("expected autoSealDocEntry to return false when ComputeFileIntegrity fails")
	}
}
