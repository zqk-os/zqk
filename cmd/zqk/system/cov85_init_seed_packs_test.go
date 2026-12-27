package system

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

func TestCov85Init_SeedDefaultPromptTemplatesPack_EmptyRootFails(t *testing.T) {
	created, err := SeedDefaultPromptTemplatesPack("", nil)
	if err == nil || !strings.Contains(err.Error(), "project root is empty") {
		t.Fatalf("SeedDefaultPromptTemplatesPack(\"\") error = %v, want project root is empty", err)
	}
	if created != 0 {
		t.Errorf("created = %d, want 0", created)
	}
}

func TestCov85Init_PromptTemplates_NoTemplatesInstallsCacheHandler(t *testing.T) {
	cov85InitClearCacheOperationHandler(t)
	t.Chdir(t.TempDir())
	store := newCov85InitFakeStore()

	created, err := seedDefaultPromptTemplatesPackWithStorage(context.Background(), t.TempDir(), store, pkgctx.NewSystemSecurityContext(), cov85InitLogger())
	if err != nil || created != 0 {
		t.Fatalf("seed with no templates = (%d, %v), want (0, nil)", created, err)
	}
	if len(store.objs) != 0 {
		t.Errorf("no templates should create nothing, store has %d objects", len(store.objs))
	}
	handler := storage.GetCacheOperationHandler()
	if handler == nil {
		t.Fatal("seeding should install a cache operation handler when none is set")
	}
	if err := handler(&pkgctx.CacheContext{Operation: pkgctx.CacheOperationInvalidate, NewID: "PRM-COV85"}); err != nil {
		t.Errorf("installed handler on invalidate-only operation = %v, want nil", err)
	}
}

func TestCov85Init_PromptTemplates_ProjectTemplates(t *testing.T) {
	cases := []struct {
		name, file, content, wantErr string
		wantCreated                  int
	}{
		{name: "unparseable", file: "bad.yaml", content: "title: [unclosed\n", wantErr: "parse bad.yaml"},
		{name: "missing id", file: "orphan.yaml", content: "title: Orphan prompt\n", wantErr: "missing id"},
		{name: "seeds active", file: "ok.yaml", content: "id: PROMPT-COV85-OK\ntitle: Coverage prompt\n", wantCreated: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			cov85InitWriteFile(t, filepath.Join(root, defaultPromptTemplatesRelDir, tc.file), tc.content)
			store := newCov85InitFakeStore()
			created, err := seedDefaultPromptTemplatesPackWithStorage(context.Background(), root, store, pkgctx.NewSystemSecurityContext(), cov85InitLogger())
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || created != tc.wantCreated {
				t.Fatalf("seed = (%d, %v), want (%d, nil)", created, err, tc.wantCreated)
			}
			obj := store.objs["PROMPT-COV85-OK"]
			if objects.GetString(obj, objects.FieldKeyKind) != objects.KindPromptTemplate || objects.GetString(obj, objects.FieldKeyStatus) != objects.ObjectStatusActive {
				t.Errorf("seeded prompt = %#v, want active prompt_template", obj)
			}
		})
	}
}

func TestCov85Init_SeedKindTemplates_ReadFallbackSkipsExistingAndDuplicates(t *testing.T) {
	store := newCov85InitFakeStore(map[string]any{objects.FieldKeyID: "PER-COV85-EXISTING", objects.FieldKeyKind: objects.KindPersona})
	store.listErr = errors.New("list unavailable")
	store.createErrs["PER-COV85-DUP"] = errors.New("duplicate object id")
	templates := []map[string]any{
		{objects.FieldKeyID: "PER-COV85-NEW", objects.FieldKeyTitle: "New persona"},
		{objects.FieldKeyID: "PER-COV85-EXISTING", objects.FieldKeyTitle: "Already seeded"},
		{objects.FieldKeyID: "PER-COV85-DUP", objects.FieldKeyTitle: "Raced duplicate"},
		{objects.FieldKeyName: "no id and no title"},
	}

	created, err := seedKindTemplates(context.Background(), store, pkgctx.NewSystemSecurityContext(), templates, objects.KindPersona, "approved", "2026-12-27T00:00:00Z", cov85InitLogger())
	if err != nil || created != 1 {
		t.Fatalf("seedKindTemplates = (%d, %v), want (1, nil)", created, err)
	}
	obj := store.objs["PER-COV85-NEW"]
	for field, want := range map[string]string{
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyStatus:        "approved",
		objects.FieldKeyCreatedBy:     pkgctx.SystemAccountID,
		objects.FieldKeyUpdatedAt:     "2026-12-27T00:00:00Z",
	} {
		if got := objects.GetString(obj, field); got != want {
			t.Errorf("%s = %q, want %q", field, got, want)
		}
	}
	if _, ok := store.objs["PER-COV85-DUP"]; ok {
		t.Error("duplicate create error should not store the object")
	}
}

func TestCov85Init_SeedKindTemplates_CreateFailureIsReturned(t *testing.T) {
	store := newCov85InitFakeStore()
	store.createErrs["PER-COV85-FAIL"] = errors.New("disk full")
	templates := []map[string]any{{objects.FieldKeyID: "PER-COV85-FAIL", objects.FieldKeyTitle: "Failing persona"}}

	created, err := seedKindTemplates(context.Background(), store, pkgctx.NewSystemSecurityContext(), templates, objects.KindPersona, "approved", "now", nil)
	if err == nil || !strings.Contains(err.Error(), "create default persona PER-COV85-FAIL") {
		t.Fatalf("error = %v, want create default persona failure", err)
	}
	if created != 0 {
		t.Errorf("created = %d, want 0", created)
	}
}

func TestCov85Init_AgentSeating_ProjectPersonasAndEmbeddedSkills(t *testing.T) {
	cov85InitClearCacheOperationHandler(t)
	root := t.TempDir()
	personas := filepath.Join(root, defaultPersonasRelDir)
	cov85InitWriteFile(t, filepath.Join(personas, "operator.yaml"), "id: PER-COV85-OPERATOR\ntitle: Coverage operator\n")
	cov85InitWriteFile(t, filepath.Join(personas, "README.md"), "not a template\n")
	cov85InitMkdir(t, filepath.Join(personas, "nested"))
	cov85InitWriteFile(t, filepath.Join(root, defaultSkillsRelDir, "notes.txt"), "no yaml here\n")
	cov85InitWriteFile(t, filepath.Join(root, ".agent"), "a file blocks .agent/skills\n")
	store := newCov85InitFakeStore()

	created, err := seedDefaultAgentSeatingPackWithStorage(context.Background(), root, store, pkgctx.NewSystemSecurityContext(), cov85InitLogger())
	if err != nil {
		t.Fatalf("seed seating: %v", err)
	}
	wantIDs := []string{"PER-COV85-OPERATOR", "ASK-DEFAULT-FEED-CORRESPONDENCE", "ASK-COMMUNITY-ZQK-EXPERT"}
	if created != len(wantIDs) {
		t.Errorf("created = %d, want %d", created, len(wantIDs))
	}
	for _, id := range wantIDs {
		if _, ok := store.objs[id]; !ok {
			t.Errorf("expected %s to be seeded", id)
		}
	}
	if _, ok := store.objs[objects.ConstPersonaDefaultOperator]; ok {
		t.Error("project persona templates should replace the embedded persona defaults")
	}
}

func TestCov85Init_AgentSeating_TemplateErrors(t *testing.T) {
	cases := []struct {
		name, personas, skills, wantErr string
	}{
		{name: "bad persona yaml", personas: "id: [unclosed\n", skills: "id: ASK-COV85\ntitle: Skill\n", wantErr: "parse"},
		{name: "bad skill yaml", personas: "id: PER-COV85\ntitle: Persona\n", skills: "id: [unclosed\n", wantErr: "parse"},
		{name: "skill missing id", personas: "id: PER-COV85\ntitle: Persona\n", skills: "title: Nameless skill\n", wantErr: "default agent_skill template missing id"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			cov85InitWriteFile(t, filepath.Join(root, defaultPersonasRelDir, "p.yaml"), tc.personas)
			cov85InitWriteFile(t, filepath.Join(root, defaultSkillsRelDir, "s.yaml"), tc.skills)
			_, err := seedDefaultAgentSeatingPackWithStorage(context.Background(), root, newCov85InitFakeStore(), pkgctx.NewSystemSecurityContext(), nil)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

func TestCov85Init_LoadYAMLTemplates_NonYAMLDirWithoutEmbeddedFallback(t *testing.T) {
	root := t.TempDir()
	cov85InitWriteFile(t, filepath.Join(root, "templates", "README.md"), "docs only\n")

	got, err := loadYAMLTemplates(root, "templates", nil)
	if err != nil || got != nil {
		t.Fatalf("loadYAMLTemplates = (%v, %v), want (nil, nil)", got, err)
	}
}
