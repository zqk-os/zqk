package objects

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var canonicalKernelSpecSubdirs = []string{"kernel", "platform"}

type kernelRefSpecAudit struct {
	banned            []string
	missingGroup      []string
	listedIndividuals []string
	sensitiveQuery    []string
	scanned           int
}

func auditKernelRefSpecs(t *testing.T, specsDir string) kernelRefSpecAudit {
	t.Helper()
	queryIndividuals := map[string]struct{}{}
	for _, tname := range kernelRefQueryTraitIndividuals {
		if tname == "readable" {
			continue
		}
		queryIndividuals[tname] = struct{}{}
	}
	var out kernelRefSpecAudit
	for _, sub := range canonicalKernelSpecSubdirs {
		subDir := filepath.Join(specsDir, sub)
		entries, err := os.ReadDir(subDir)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			t.Fatal(err)
		}
		for _, ent := range entries {
			if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".yaml") {
				continue
			}
			out.scanned++
			auditKernelRefSpecFile(t, filepath.Join(subDir, ent.Name()), filepath.Join(sub, ent.Name()), queryIndividuals, &out)
		}
	}
	return out
}

func auditKernelRefSpecFile(t *testing.T, fullPath, label string, queryIndividuals map[string]struct{}, out *kernelRefSpecAudit) {
	t.Helper()
	raw, err := fileutil.ReadFile(filepath.Clean(fullPath)) // #nosec G304
	if err != nil {
		t.Fatal(err)
	}
	var spec Spec
	if err := yaml.Unmarshal(raw, &spec); err != nil {
		t.Fatalf("%s: %v", label, err)
	}
	for fname, fdef := range spec.Fields {
		if _, bannedName := nonKernelRefFieldNames[fname]; bannedName {
			out.banned = append(out.banned, label+":"+fname)
			continue
		}
		if !IsKernelObjectRefField(fname) {
			continue
		}
		fieldMap, _ := fdef.(map[string]any)
		traits := ExtractFieldTraits(fieldMap)
		sensitive := FieldChecklistSecurityIsSensitive(fieldSecurity(fieldMap))
		hasGroup, hasQuery := false, false
		for _, tr := range traits {
			if tr == TraitFieldReferenceGroup {
				hasGroup = true
			}
			if _, ok := queryIndividuals[tr]; ok {
				hasQuery = true
			}
		}
		key := label + ":" + fname
		if sensitive {
			if hasGroup || hasQuery {
				out.sensitiveQuery = append(out.sensitiveQuery, key)
			}
			continue
		}
		if !hasGroup {
			out.missingGroup = append(out.missingGroup, key)
		}
		if hasQuery {
			out.listedIndividuals = append(out.listedIndividuals, key)
		}
	}
}

func TestKernelRefSpecsDeclareReferenceGroup(t *testing.T) {
	t.Parallel()
	specsDir := objectSpecsDirForTest(t)
	res := auditKernelRefSpecs(t, specsDir)
	if res.scanned == 0 {
		t.Fatalf("expected canonical kernel/platform specs under %s, scanned 0", specsDir)
	}
	if len(res.banned) > 0 {
		t.Errorf("non-kernel _ref suffixes still in object_specs: %s", strings.Join(res.banned, ", "))
	}
	if len(res.missingGroup) > 0 {
		t.Errorf("kernel refs missing %s: %s", TraitFieldReferenceGroup, strings.Join(res.missingGroup, ", "))
	}
	if len(res.listedIndividuals) > 0 {
		t.Errorf("kernel refs list query traits instead of %s: %s", TraitFieldReferenceGroup, strings.Join(res.listedIndividuals, ", "))
	}
	if len(res.sensitiveQuery) > 0 {
		t.Errorf("sensitive refs must not be queryable via %s: %s", TraitFieldReferenceGroup, strings.Join(res.sensitiveQuery, ", "))
	}
}

func TestKernelRefSpecsDeclareReferenceGroup_HermeticIgnoresUntrackedFlatSpecs(t *testing.T) {
	t.Parallel()
	tmpSpecs := filepath.Join(t.TempDir(), paths.ProcessInternalObjectSpecsDir)
	kernelDir := filepath.Join(tmpSpecs, "kernel")
	extraSubDir := filepath.Join(tmpSpecs, "extra_pack")
	if err := fileutil.MkdirAll(kernelDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir kernel: %v", err)
	}
	if err := fileutil.MkdirAll(extraSubDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir extra_pack: %v", err)
	}

	validKernelSpec := "schema_version: 2.0.0\nontology: sample_kernel\nfields:\n  goal_refs:\n    traits:\n      - field_reference_group\n  owner_ref:\n    checklist:\n      security: sensitive\n    traits:\n      - readable\n"
	if err := fileutil.WriteFile(filepath.Join(kernelDir, "sample_kernel.yaml"), []byte(validKernelSpec), paths.FilePerm644); err != nil {
		t.Fatalf("write valid kernel spec: %v", err)
	}

	// Simulate untracked synced flat specs in live workspace .zqk/specs/objects/ and non-canonical subdirs.
	pollutedFlat := "schema_version: 2.0.0\nontology: glossary_term\nfields:\n  scheme_ref:\n    traits:\n      - field_reference_group\n      - filterable\n      - groupable\n  branch_ref:\n    traits:\n      - readable\n"
	if err := fileutil.WriteFile(filepath.Join(tmpSpecs, "glossary_term.yaml"), []byte(pollutedFlat), paths.FilePerm644); err != nil {
		t.Fatalf("write flat polluted spec: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(extraSubDir, "nested_pack.yaml"), []byte(pollutedFlat), paths.FilePerm644); err != nil {
		t.Fatalf("write nested polluted spec: %v", err)
	}

	clean := auditKernelRefSpecs(t, tmpSpecs)
	if clean.scanned != 1 {
		t.Fatalf("expected 1 canonical kernel spec scanned, got %d", clean.scanned)
	}
	if len(clean.banned) != 0 || len(clean.missingGroup) != 0 || len(clean.listedIndividuals) != 0 || len(clean.sensitiveQuery) != 0 {
		t.Fatalf("expected zero violations when only untracked flat/extra specs are polluted, got %+v", clean)
	}

	// Negative boundary: violations inside canonical kernel/ must be caught fail-closed.
	badKernelSpec := "schema_version: 2.0.0\nontology: bad_kernel\nfields:\n  branch_ref:\n    traits:\n      - readable\n  goal_refs:\n    traits:\n      - readable\n  parent_ref:\n    traits:\n      - field_reference_group\n      - filterable\n  secret_ref:\n    checklist:\n      security: sensitive\n    traits:\n      - field_reference_group\n"
	if err := fileutil.WriteFile(filepath.Join(kernelDir, "bad_kernel.yaml"), []byte(badKernelSpec), paths.FilePerm644); err != nil {
		t.Fatalf("write bad kernel spec: %v", err)
	}
	bad := auditKernelRefSpecs(t, tmpSpecs)
	if bad.scanned != 2 {
		t.Fatalf("expected 2 canonical specs scanned, got %d", bad.scanned)
	}
	if len(bad.banned) != 1 || len(bad.missingGroup) != 1 || len(bad.listedIndividuals) != 1 || len(bad.sensitiveQuery) != 1 {
		t.Fatalf("expected all 4 violation classes caught, got %+v", bad)
	}
}

func TestGenerateFilterableFields_KernelRefsExpandFromGroup(t *testing.T) {
	t.Parallel()
	registry := GetGlobalFieldRegistry()
	if err := registry.LoadFields(); err != nil {
		t.Fatalf("LoadFields: %v", err)
	}
	filterable, err := GenerateFilterableFields("priority_plan")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, f := range filterable {
		got[f] = true
	}
	for _, want := range []string{FieldKeyWorkstreamRefs, FieldKeyReleaseRef} {
		if !got[want] {
			t.Errorf("priority_plan filterable missing %s (field_reference_group should expand)", want)
		}
	}
	bli, err := GenerateFilterableFields("backlog_item")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range bli {
		if f == FieldKeyOwnerRef {
			t.Errorf("backlog_item owner_ref is PII and must not be filterable")
		}
	}
}

func objectSpecsDirForTest(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller")
	}
	dir := filepath.Dir(thisFile)
	for {
		specs := filepath.Join(dir, paths.ProcessInternalObjectSpecsDir)
		if st, err := os.Stat(specs); err == nil && st.IsDir() {
			return specs
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("object_specs not found")
		}
		dir = parent
	}
}

func fieldSecurity(fieldMap map[string]any) string {
	if fieldMap == nil {
		return ""
	}
	checklist, _ := fieldMap["checklist"].(map[string]any)
	if checklist == nil {
		return ""
	}
	sec, _ := checklist["security"].(string)
	return sec
}
