package processhygiene

import (
	"context"
	"path/filepath"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// listScope aliases pkgctx.StorageContext so test stubs implement storage.ObjectStorageProvider cleanly.
type listScope = pkgctx.StorageContext

// stubObjectStorage implements [storage.ObjectStorageProvider] with a configurable List for tests.
type stubObjectStorage struct {
	storage.NoopObjectStorage
	listObjs  []map[string]any
	listErr   error
	nilResult bool
}

func (s *stubObjectStorage) List(_ context.Context, _ *storage.SecurityContext, _ *listScope, filter storage.ListFilter) (*storage.QueryResult, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	if s.nilResult {
		return nil, nil
	}
	if filter.Kind != kindProcessHygieneRule {
		return &storage.QueryResult{}, nil
	}
	return &storage.QueryResult{Objects: s.listObjs}, nil
}

func resolveRulesWithStubStorage(t *testing.T, listObjs []map[string]any) ([]Rule, string) {
	t.Helper()
	rules, src, err := ResolveRulesWithOptions(ResolveRulesOptions{
		ProjectRoot:     t.TempDir(),
		RulesFile:       "",
		StorageProvider: &stubObjectStorage{listObjs: listObjs},
		SecCtx:          pkgctx.NewSystemSecurityContext(),
		ListCtx:         context.Background(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return rules, src
}

func TestLoadRulesFromStorage_SkipDisabledAndSortOrder(t *testing.T) {
	ctx := context.Background()
	sec := pkgctx.NewSystemSecurityContext()
	st := &stubObjectStorage{listObjs: []map[string]any{
		{
			objects.FieldKeyRuleID: "z_second", objects.FieldKeyMatchField: objects.FieldKeyTitle,
			objects.FieldKeyMatchPrefix: "Z", objects.FieldKeySortOrder: 2, objects.FieldKeyEnabled: true,
		},
		{
			objects.FieldKeyRuleID: "a_first", objects.FieldKeyMatchField: objects.FieldKeyTitle,
			objects.FieldKeyMatchPrefix: "A", objects.FieldKeySortOrder: 1, objects.FieldKeyEnabled: true,
		},
		{
			objects.FieldKeyRuleID: "disabled", objects.FieldKeyMatchField: objects.FieldKeyTitle,
			objects.FieldKeyMatchPrefix: "D", objects.FieldKeyEnabled: false,
		},
	}}
	rules, err := loadRulesFromStorage(ctx, st, sec)
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 2 {
		t.Fatalf("want 2 rules, got %d", len(rules))
	}
	if rules[0].ID() != "a_first" || rules[1].ID() != "z_second" {
		t.Fatalf("order: got %s then %s", rules[0].ID(), rules[1].ID())
	}
}

func TestResolveRulesWithOptions_StorageNonEmpty(t *testing.T) {
	rules, src := resolveRulesWithStubStorage(t, []map[string]any{
		{
			objects.FieldKeyRuleID: "stor_only", objects.FieldKeyMatchField: objects.FieldKeyTitle,
			objects.FieldKeyMatchEquals: "hello", objects.FieldKeyEnabled: true,
		},
	})
	if src != "storage:process_hygiene_rule" {
		t.Fatalf("src: %q", src)
	}
	if len(rules) != 1 || rules[0].ID() != "stor_only" {
		t.Fatalf("rules: %+v", rules)
	}
}

func TestResolveRulesWithOptions_StorageEmptyFallsBackToEmbedded(t *testing.T) {
	rules, src := resolveRulesWithStubStorage(t, nil)
	if src != "embedded:default_rules.yaml" {
		t.Fatalf("want embedded fallback, got src %q", src)
	}
	if len(rules) < 1 {
		t.Fatalf("expected embedded rules")
	}
}

func TestResolveRulesWithOptions_RulesFileOverrides(t *testing.T) {
	ctx := context.Background()
	sec := pkgctx.NewSystemSecurityContext()
	dir := t.TempDir()
	path := filepath.Join(dir, "rules.yaml")
	data := `rules:
  - id: file_rule
    description: x
    match:
      field: title
      equals: "only-from-file"
`
	if err := fileutil.WriteSecureFile(path, []byte(data)); err != nil {
		t.Fatal(err)
	}
	st := &stubObjectStorage{listObjs: []map[string]any{
		{
			objects.FieldKeyRuleID: "from_storage", objects.FieldKeyMatchField: objects.FieldKeyTitle,
			objects.FieldKeyMatchEquals: "x", objects.FieldKeyEnabled: true,
		},
	}}
	rules, src, err := ResolveRulesWithOptions(ResolveRulesOptions{
		ProjectRoot:     dir,
		RulesFile:       path,
		StorageProvider: st,
		SecCtx:          sec,
		ListCtx:         ctx,
	})
	if err != nil {
		t.Fatal(err)
	}
	if src != path {
		t.Fatalf("src: %q", src)
	}
	if len(rules) != 1 || rules[0].ID() != "file_rule" {
		t.Fatalf("got %+v", rules)
	}
}
