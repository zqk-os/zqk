package system

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func setupShippedDocDoctorWorkspace(t *testing.T, relPath, content string) (string, string) {
	t.Helper()
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		SkipSetupTestEnvironment: false,
		SkipFileStorage:          false,
	})
	root := proj.Root
	t.Setenv(zqkenv.ProjectRoot().Name(), root)
	t.Setenv(zqkenv.TestRoot().Name(), root)

	fullPath := filepath.Join(root, relPath)
	writeDoctorTestFile(t, fullPath, content, paths.FilePerm644)

	hash, size, err := storage.ComputeFileIntegrity(fullPath)
	require.NoError(t, err)

	docObj := map[string]any{
		objects.FieldKeyID:            "DOC-TEST-001",
		objects.FieldKeyKind:          objects.KindDocEntry,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyTitle:         "Sample Shipped Doc",
		objects.FieldKeyDescription:   "Sample shipped documentation entry for system doctor tests",
		objects.FieldKeyStatus:        "active",
		objects.FieldKeyPath:          relPath,
		objects.FieldKeySummary:       "Sample shipped documentation entry",
		"content_hash":                hash,
		"content_size":                size,
	}
	require.NoError(t, proj.FileStorage.Create(context.Background(), pkgctx.NewSystemSecurityContext(), docObj))

	return root, fullPath
}

func TestSystemDoctor_RealDocsCheck_CleanDriftStrictAndFixAutoSeal(t *testing.T) {
	ctx := context.Background()

	// 1. Fresh workspace with no CAS process directory -> PASS (graceful degradation).
	emptyRoot := setupInitializedDoctorProject(t)
	emptyChk := checkDoctorDocs(ctx, emptyRoot)
	assert.Equal(t, doctorCheckDocs, emptyChk.Name)
	assertDoctorCheckVerdict(t, emptyChk, DoctorStatusPass, "no CAS doc_entry objects", "")

	// 2. Registered & sealed shipped doc -> PASS.
	root, docFullPath := setupShippedDocDoctorWorkspace(
		t,
		"docs/architecture/sample_spec.md",
		"---\ntitle: Sample Spec\ndescription: Sample architecture specification for doctor verification\n---\n# Sample Spec\nInitial sealed content.\n",
	)
	assertDoctorCheckVerdict(t, checkDoctorDocs(ctx, root), DoctorStatusPass, "1 shipped doc_entry seal(s) verified", "")

	// 3. Modify shipped doc on disk to introduce seal drift -> WARN with docman verify --auto-seal hint.
	writeDoctorTestFile(
		t,
		docFullPath,
		"---\ntitle: Sample Spec\ndescription: Sample architecture specification for doctor verification\n---\n# Sample Spec\nUpdated content causing seal drift.\n",
		paths.FilePerm644,
	)
	driftChk := checkDoctorDocs(ctx, root)
	assertDoctorCheckVerdict(t, driftChk, DoctorStatusWarn, "1 drifted", "docman verify --auto-seal")

	// 4. --check docs --strict exits non-zero on drifted doc warning.
	strictOut, strictErr := runDoctorCmdForTestWithFlagPairs(t, root, defaultDoctorDeps(), [][2]string{
		{doctorFlagCheck, doctorCheckDocs},
		{doctorFlagStrict, "true"},
		{"format", "json"},
	})
	require.Error(t, strictErr)
	assert.Contains(t, strictErr.Error(), "strict mode")
	var strictReport DoctorReport
	require.NoError(t, json.Unmarshal([]byte(strictOut), &strictReport))
	assert.Equal(t, DoctorStatusWarn, strictReport.OverallStatus)
	assert.Equal(t, 1, strictReport.Warned)

	// 5. --check docs --fix auto-seals drifted shipped doc and re-verifies to PASS.
	fixOut, fixErr := runDoctorCmdForTestWithFlagPairs(t, root, defaultDoctorDeps(), [][2]string{
		{doctorFlagCheck, doctorCheckDocs},
		{doctorFlagFix, "true"},
		{"format", "json"},
	})
	require.NoError(t, fixErr)
	var fixReport DoctorReport
	require.NoError(t, json.Unmarshal([]byte(fixOut), &fixReport))
	assert.Equal(t, DoctorStatusPass, fixReport.OverallStatus)
	assert.Equal(t, 1, fixReport.Passed)
	assert.Equal(t, 0, fixReport.Warned)
	assert.Equal(t, 0, fixReport.Failed)
	require.Len(t, fixReport.Remediations, 1)
	assert.Contains(t, fixReport.Remediations[0], "auto-sealed 1 shipped doc_entry")

	// 6. Subsequent read-only check passes cleanly.
	assertDoctorCheckVerdict(t, checkDoctorDocs(ctx, root), DoctorStatusPass, "1 shipped doc_entry seal(s) verified", "")
}

func TestSystemDoctor_RealDocsCheck_MissingTargetFailsClosed(t *testing.T) {
	ctx := context.Background()

	root, docFullPath := setupShippedDocDoctorWorkspace(t, "docs/onboarding/temp_doc.md", "# Onboarding\nOriginal body.\n")
	require.NoError(t, fileutil.RemoveAll(docFullPath))

	missingChk := checkDoctorDocs(ctx, root)
	assertDoctorCheckVerdict(t, missingChk, DoctorStatusFail, "1 missing target(s)", "docman verify --auto-seal")

	// --check docs --fix must fail closed when target file is missing.
	_, fixErr := runDoctorCmdForTestWithFlagPairs(t, root, defaultDoctorDeps(), [][2]string{
		{doctorFlagCheck, doctorCheckDocs},
		{doctorFlagFix, "true"},
		{"format", "json"},
	})
	require.Error(t, fixErr)
	assert.Contains(t, fixErr.Error(), "missing target")
}

func TestSystemDoctor_DocsFilesASTAuditorClean(t *testing.T) {
	t.Parallel()
	assertDoctorFilesASTAuditorClean(t, "doctor.go", "doctor_docs.go", "doctor_docs_test.go")
}
