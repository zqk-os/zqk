package storage

import (
	"context"
	"regexp"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func comprehensiveIDTestRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv(zqkenv.TestRoot().Name(), root)
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	setupTestRootLikeSetupTestEnvironmentWithSpecsOrSkip(t, root)
	return root
}

func TestGenerateComprehensiveTestID_UsesKindSpecificPrefixes(t *testing.T) {
	comprehensiveIDTestRoot(t)
	cases := map[string]string{
		"api_spec":                             "API-002",
		objects.KindPolicy:                     "POL-CODE-002",
		objects.KindAgentArchitecture:          "AGENT-ARCH-002",
		objects.KindAgentFeed:                  "AGF-002",
		objects.KindAgentOnboardingPreparation: "AGENT-PREP-002",
		objects.KindRollbackReport:             "RBR-002",
		kindPromptTemplate:                     "PROMPT-002",
	}
	for kind, want := range cases {
		if got := generateComprehensiveTestID(kind, 2); got != want {
			t.Errorf("generateComprehensiveTestID(%q) = %q, want %q", kind, got, want)
		}
	}

	validator := validation.GetIDValidator()
	if err := validator.LoadPatterns(); err != nil {
		t.Fatalf("load ID patterns: %v", err)
	}
	prefixes := validator.GetValidPrefixes(objects.KindBacklogItem)
	if len(prefixes) == 0 {
		t.Fatal("backlog_item has no registered ID prefix")
	}
	want := strings.TrimSuffix(prefixes[0], "-") + "-007"
	if got := generateComprehensiveTestID(objects.KindBacklogItem, 7); got != want {
		t.Errorf("backlog item test ID = %q, want %q", got, want)
	}

	unknown := generateComprehensiveTestID("kind_without_registered_prefix_xyz", 4)
	if !regexp.MustCompile(`^[A-Z]+-004$`).MatchString(unknown) {
		t.Errorf("unknown kind test ID = %q, want PREFIX-004", unknown)
	}
}

func TestGenerateComprehensiveTestIDFallback_DerivesPrefixesFromKindNames(t *testing.T) {
	cases := map[string]string{
		"alpha_beta_gamma_delta": "ABG-003",
		"ab_c":                   "AC-003",
		"widget":                 "WIDG-003",
		"ab":                     "AB-003",
	}
	for kind, want := range cases {
		if got := generateComprehensiveTestIDFallback(kind, 3); got != want {
			t.Errorf("fallback ID for %q = %q, want %q", kind, got, want)
		}
	}
	if again := generateComprehensiveTestIDFallback("widget", 5); again != "WIDG-005" {
		t.Errorf("cached fallback prefix produced %q, want WIDG-005", again)
	}
}

func TestCreateTestObjectsForKind_CreatesReadableObjectsWithValidFields(t *testing.T) {
	root := comprehensiveIDTestRoot(t)
	store, err := NewFileObjectStorageForTest(root)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	t.Cleanup(func() { _ = store.Shutdown(context.Background()) })
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	registry := objects.GetGlobalFieldRegistry()
	if err := registry.LoadFields(); err != nil {
		t.Fatalf("load fields: %v", err)
	}

	for _, kind := range []string{objects.KindBacklogItem, objects.KindAuditEvent, objects.KindCriteria} {
		fields, err := registry.GetFieldsForKind(kind)
		if err != nil {
			t.Fatalf("fields for %s: %v", kind, err)
		}
		created := createTestObjectsForKind(t, store, ctx, secCtx, kind, fields)
		if len(created) == 0 {
			t.Errorf("no %s test objects were created", kind)
			continue
		}
		seen := map[string]bool{}
		for _, obj := range created {
			id, _ := obj[objects.FieldKeyID].(string)
			if id == "" || seen[id] {
				t.Errorf("%s object has missing or duplicate id %q", kind, id)
			}
			seen[id] = true
			if obj[objects.FieldKeyKind] != kind {
				t.Errorf("%s object kind = %v", kind, obj[objects.FieldKeyKind])
			}
			stored, err := store.Read(ctx, secCtx, id)
			if err != nil {
				t.Errorf("created %s object %s is not readable: %v", kind, id, err)
				continue
			}
			if stored[objects.FieldKeyID] != id {
				t.Errorf("stored object id = %v, want %s", stored[objects.FieldKeyID], id)
			}
		}
		if kind == objects.KindAuditEvent {
			allowed := map[string]bool{"pending": true, "completed": true, "failed": true, "reverted": true}
			for _, obj := range created {
				if status, _ := obj[objects.FieldKeyStatus].(string); !allowed[status] {
					t.Errorf("audit event status %q is not allowed", status)
				}
			}
		}
	}
}
