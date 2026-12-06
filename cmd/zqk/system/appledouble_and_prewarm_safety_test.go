package system

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	storageaudit "github.com/zqk-os/zqk/pkg/storage/audit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestLoadYAMLTemplatesSkipsAppleDoubleAndNilEmbedded(t *testing.T) {
	root := t.TempDir()
	relDir := filepath.Join("scripts", "custom_seating")
	fullDir := filepath.Join(root, relDir)
	if err := fileutil.MkdirAll(fullDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	// Binary AppleDouble sidecar that would fail yaml.Unmarshal if not skipped.
	if err := fileutil.WriteFile(filepath.Join(fullDir, "._persona.yaml"), []byte{0x00, 0x05, 0x16, 0x07, 0xff}, paths.FilePerm644); err != nil {
		t.Fatalf("write sidecar: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(fullDir, "operator.yaml"), []byte("id: PER-TEST-OP\nname: Test Operator\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write template: %v", err)
	}

	got, err := loadYAMLTemplates(root, relDir, nil)
	if err != nil {
		t.Fatalf("loadYAMLTemplates returned unexpected error with AppleDouble sidecar: %v", err)
	}
	if len(got) != 1 || objects.GetString(got[0], objects.FieldKeyID) != "PER-TEST-OP" {
		t.Fatalf("unexpected templates: %#v", got)
	}

	// Missing directory + nil embedded callback must not panic.
	emptyTemplates, err := loadYAMLTemplates(root, "scripts/does_not_exist_at_all", nil)
	if err != nil {
		t.Fatalf("unexpected error for missing dir with nil embedded: %v", err)
	}
	if emptyTemplates != nil {
		t.Fatalf("expected nil templates, got %#v", emptyTemplates)
	}
}

func TestLoadDefaultPolicyTemplatesSkipsAppleDouble(t *testing.T) {
	root := t.TempDir()
	policyDir := filepath.Join(root, defaultPoliciesRelDir)
	if err := fileutil.MkdirAll(policyDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	// Binary AppleDouble sidecar that would fail yaml.Unmarshal if not skipped.
	if err := fileutil.WriteFile(filepath.Join(policyDir, "._policy.yaml"), []byte{0x00, 0x05, 0x16, 0x07, 0xff}, paths.FilePerm644); err != nil {
		t.Fatalf("write sidecar: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(policyDir, "sample.yaml"), []byte("title: Sample Policy\nstatus: active\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write policy: %v", err)
	}

	got, err := loadDefaultPolicyTemplates(root)
	if err != nil {
		t.Fatalf("loadDefaultPolicyTemplates returned unexpected error with AppleDouble sidecar: %v", err)
	}
	if len(got) != 1 || objects.GetString(got[0], objects.FieldKeyTitle) != "Sample Policy" {
		t.Fatalf("unexpected policy templates: %#v", got)
	}
}

func TestPrewarmSpecCacheNilGuards(t *testing.T) {
	if err := prewarmCommonSpecsByName(nil, nil); err != nil {
		t.Fatalf("prewarmCommonSpecsByName(nil, nil) error: %v", err)
	}
	if err := prewarmSpecCacheForValidation(nil); err != nil {
		t.Fatalf("prewarmSpecCacheForValidation(nil) error: %v", err)
	}
}

func TestAuditEventBufferFindExistingSkipsAppleDoubleAndDirs(t *testing.T) {
	root := t.TempDir()
	now := time.Now().UTC()
	auditDir := storageaudit.MonthlyDir(root, now)
	if err := fileutil.MkdirAll(auditDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir auditDir: %v", err)
	}

	// Subdirectory whose name ends with .yaml and an AppleDouble sidecar.
	if err := fileutil.MkdirAll(filepath.Join(auditDir, "nested.yaml"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir nested.yaml: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(auditDir, "._AUD-001.yaml"), []byte("target_id: OBJ-1\nevent_type: check\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write sidecar: %v", err)
	}
	realPath := filepath.Join(auditDir, "AUD-002.yaml")
	if err := fileutil.WriteFile(realPath, []byte("target_id: OBJ-1\nevent_type: check\noccurrence_count: 2\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write real audit event: %v", err)
	}

	buf := &AuditEventBuffer{projectRoot: root}
	ev, foundPath, err := buf.findExistingAuditEvent("OBJ-1", "check")
	if err != nil {
		t.Fatalf("findExistingAuditEvent failed: %v", err)
	}
	if foundPath != realPath {
		t.Fatalf("expected %q, got %q", realPath, foundPath)
	}
	if objects.GetString(ev, objects.FieldKeyTargetID) != "OBJ-1" {
		t.Fatalf("unexpected event: %#v", ev)
	}
}
