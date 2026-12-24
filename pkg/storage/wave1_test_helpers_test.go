package storage

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/testenvroot"
	"github.com/zqk-os/zqk/pkg/validation"
)

type wave1TestEnv struct {
	root        string
	fos         *FileObjectStorage
	ctx         context.Context
	cliCtx      context.Context
	secCtx      *pkgctx.SecurityContext
	storageCtx  *listStorageContext
	eventLogger *logging.EventLogger
}

func newWave1TestEnv(t *testing.T) *wave1TestEnv {
	t.Helper()
	root, fos := newWave1FileStorage(t)
	ctx := context.Background()
	return &wave1TestEnv{
		root:        root,
		fos:         fos,
		ctx:         ctx,
		cliCtx:      WithCLIOperation(ctx),
		secCtx:      pkgctx.NewSystemSecurityContext(),
		storageCtx:  &pkgctx.StorageContext{MaxGroupSize: 100},
		eventLogger: logging.NewEventLogger(ctx),
	}
}

func (e *wave1TestEnv) withStubValidator(t *testing.T, v *wave1StubValidator) {
	t.Helper()
	if existing, ok := e.fos.validator.(*wave1StubValidator); ok {
		existing.setFn(v.validateFn)
		return
	}
	e.fos.validator = v
}

func newWave1FileStorage(t *testing.T) (string, *FileObjectStorage) {
	t.Helper()
	rawRoot := t.TempDir()
	absRoot, err := filepath.Abs(rawRoot)
	if err != nil {
		t.Fatalf("resolve temp dir abs path: %v", err)
	}
	modRoot := moduleRootFromGoEnvTB(t)
	if err := testenvroot.BootstrapRoot(absRoot, modRoot); err != nil {
		t.Fatalf("bootstrap test root: %v", err)
	}

	ctx := context.Background()
	prov, err := GetGlobalStorageProviderCache().GetOrCreate(ctx, absRoot)
	if err != nil {
		t.Fatalf("get or create storage provider: %v", err)
	}
	fos := unwrapWave1FileStorage(t, prov)
	t.Cleanup(func() {
		GetGlobalStorageProviderCache().Delete(absRoot)
		if teardownErr := RunProjectTestTeardown(TempProjectTeardown(absRoot, fos)); teardownErr != nil {
			t.Logf("wave1 project teardown note: %v", teardownErr)
		}
	})
	return absRoot, fos
}

func unwrapWave1FileStorage(t *testing.T, prov ObjectStorageProvider) *FileObjectStorage {
	t.Helper()
	current := prov
	if batching, ok := current.(*BatchingObjectStorage); ok {
		current = batching.ObjectStorageProvider
	}
	if routing, ok := current.(*RoutingObjectStorage); ok {
		if factory := routing.GetStorageFactory(); factory != nil {
			current = factory.defaultStorage
		}
	}
	fos, ok := current.(*FileObjectStorage)
	if !ok || fos == nil {
		t.Fatalf("expected underlying *FileObjectStorage, got %T", current)
	}
	return fos
}

func wave1AdminSecCtx(accountID string) *pkgctx.SecurityContext {
	return &pkgctx.SecurityContext{
		AccountID:   accountID,
		Roles:       []string{"admin"},
		Permissions: []string{"read:*", "write:*"},
	}
}

type wave1StubValidator struct {
	mu         sync.RWMutex
	validateFn func(ctx context.Context, obj map[string]any, kind string, options *validation.ValidationOptions) (*validation.ValidationResult, error)
}

func (v *wave1StubValidator) setFn(fn func(ctx context.Context, obj map[string]any, kind string, options *validation.ValidationOptions) (*validation.ValidationResult, error)) {
	v.mu.Lock()
	v.validateFn = fn
	v.mu.Unlock()
}

func (v *wave1StubValidator) Validate(ctx context.Context, obj map[string]any, kind string, options *validation.ValidationOptions) (*validation.ValidationResult, error) {
	v.mu.RLock()
	fn := v.validateFn
	v.mu.RUnlock()
	if fn != nil {
		return fn(ctx, obj, kind, options)
	}
	return &validation.ValidationResult{IsValid: true}, nil
}

func (v *wave1StubValidator) Name() string {
	return "wave1_stub"
}

func (v *wave1StubValidator) SupportsFeature(_ string) bool {
	return true
}

type wave1GraphConn struct {
	mockGraphConnection
	getNodeFn func(ctx context.Context, id string, labels []string) (*provider.Node, error)
}

func (c *wave1GraphConn) GetNode(ctx context.Context, id string, labels []string) (*provider.Node, error) {
	if c.getNodeFn != nil {
		return c.getNodeFn(ctx, id, labels)
	}
	return c.mockGraphConnection.GetNode(ctx, id, labels)
}

func wave1CreateGoalObject(t *testing.T, fos *FileObjectStorage, ctx context.Context, secCtx *pkgctx.SecurityContext, id, title string) {
	t.Helper()
	CreateCASVisible(t, fos, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            id,
		objects.FieldKeyKind:          objects.KindGoal,
		objects.FieldKeyTitle:         title,
		objects.FieldKeyDescription:   "Wave 1 hermetic goal fixture",
		objects.FieldKeyStatus:        "originated",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, "active")
}
